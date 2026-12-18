package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/flac"

	"bm-online/ncm"
)

// Range stream tuning: the cache chunk granularity, how far the fetcher
// fills ahead of the read position and how far chunks stay behind it, the
// retry interval of a failed range request and its cap, the server failure
// budget, and the stall limits. The read ahead is the buffering depth that
// keeps the sound alive through an outage, so it stays large; the keep
// behind only serves backward seeks and stays small. The stall timeout is
// the longest pause without any byte before a fetch attempt fails; every
// byte received resets it.
//
// 范围流调优参数：缓存块粒度、抓取器在读位置前方填充的距离、
// 块在读位置后方保留的距离、失败请求的重试间隔与其上限、服务端故障的
// 等待预算，以及停顿限制。前方填充是撑过断网的缓冲深度，因此保持较大；
// 后方保留只服务向后跳转，保持较小。
// 停顿时限是抓取尝试失败前允许的最长无字节间隔，每收到字节就重置。
const (
	streamChunkSize         = 256 * 1024
	streamReadAhead         = 96 * streamChunkSize
	streamKeepBehind        = 32 * streamChunkSize
	streamWarmAhead         = 16 * streamChunkSize
	streamRetryBackoff      = 1 * time.Second
	streamRetryBackoffCap   = 10 * time.Second
	streamServerRetryBudget = 40 * time.Second
	streamStallTimeout      = 10 * time.Second
	streamDialTimeout       = 10 * time.Second
	streamHeaderLimit       = 15 * time.Second
)

// streamParallelFetchers is how many range requests fill one song from
// different points at the same time. Each fetcher owns one contiguous
// segment of the file, so one song still costs a handful of requests.
//
// streamParallelFetchers 是同时从不同位置填充一首歌的范围请求数。
// 每个抓取器负责文件的一个连续段，一首歌仍只需少数请求。
const streamParallelFetchers = 4

// streamPriorityThreshold is how far the continuous buffer ahead of the read
// position may drop before the playing stream reports a thin buffer and the
// upcoming streams pause their fetches.
//
// streamPriorityThreshold 是读位置前方连续缓冲允许下降到的限度，低于它时
// 正在播的流报告缓冲不足，预取流暂停抓取。
const streamPriorityThreshold = 8 * streamChunkSize

// streamPriorityPause is how long an upcoming fetcher waits before it
// rechecks the buffer state of the playing streams.
//
// streamPriorityPause 是预取抓取器复查正在播的流的缓冲状态前等待的时长。
const streamPriorityPause = 100 * time.Millisecond

// streamBandwidth arbitrates the bandwidth between the song that plays and
// the songs that prefetch. While a playing stream reports a thin buffer the
// upcoming streams pause, so the playing song always refills first.
//
// streamBandwidth 在正在播的歌与预取的歌之间仲裁带宽。正在播的流报告缓冲不足
// 期间预取流暂停，让正在播的歌始终先补足。
type streamBandwidth struct {
	mu   sync.Mutex
	thin int
}

// playbackBandwidth is the gate shared by every stream of the program.
//
// playbackBandwidth 是程序内所有流共用的带宽闸。
var playbackBandwidth = &streamBandwidth{}

// setThin adjusts the thin counter of the playing side.
//
// setThin 调整正在播一侧的缓冲不足计数。
func (b *streamBandwidth) setThin(delta int) {
	b.mu.Lock()
	b.thin += delta
	b.mu.Unlock()
}

// thinNow reports whether any playing stream currently reports a thin
// buffer.
//
// thinNow 报告当前是否有正在播的流报告缓冲不足。
func (b *streamBandwidth) thinNow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.thin > 0
}

// streamHTTPClient fetches the range streams. The transport bounds the dial
// and the response headers; the body read uses the stall timeout.
//
// streamHTTPClient 抓取范围流。transport 限制拨号与响应头，响应体读取
// 使用停顿时限。
var streamHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: streamDialTimeout}).DialContext,
		ResponseHeaderTimeout: streamHeaderLimit,
	},
}

// streamOpenTimeout bounds opening one stream: the decoder must read its first
// blocks within this time, so a dead link never leaves the advance marker taken
// forever.
//
// streamOpenTimeout 限制打开一条流：解码器必须在这段时间内读出开头几块，
// 断开的链路不会让推进标记永远被占用。
const streamOpenTimeout = 10 * time.Second

// streamOpenTotalTimeout bounds opening one online stream across all quality
// levels, so a stuck SongURL request or a slow decode never holds the advance
// marker for long.
//
// streamOpenTotalTimeout 限制在线流跨全部音质档的打开总时长，
// 卡住的 SongURL 请求或慢解码不会长时间占住推进标记。
const streamOpenTotalTimeout = 15 * time.Second

// errStreamOpenTimeout reports that the decoder could not read its first
// blocks within the open timeout.
//
// errStreamOpenTimeout 报告解码器没能在打开时限内读出开头几块。
var errStreamOpenTimeout = errors.New("stream open timed out\n\n打开流超时")

// errStreamStall reports that no byte arrived within the stall timeout.
//
// errStreamStall 报告停顿时限内没有字节到达。
var errStreamStall = errors.New("stream stalled without data\n\n流停顿且无数据")

// httpStatusError reports a range request the server answered with a status
// code instead of audio bytes, so the retry policy can tell a server failure
// from a broken link.
//
// httpStatusError 报告服务端用状态码而非音频字节应答的范围请求，
// 重试策略据此区分服务端故障与链路故障。
type httpStatusError struct {
	code       int
	retryAfter time.Duration
}

// Error returns the bilingual message the upper layers show.
//
// Error 返回上层展示的双语文案。
func (e *httpStatusError) Error() string {
	return "the server refused the stream\n\n服务繁忙，请稍后再试"
}

// retryAfterFromHeader parses a Retry-After header: either delta seconds or an
// HTTP date. A missing or invalid value reports zero, so the caller keeps its
// own backoff.
//
// retryAfterFromHeader 解析 Retry-After 头：或为秒数，或为 HTTP 日期。
// 缺失或无效时返回零，调用方沿用自身退避。
func retryAfterFromHeader(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		if wait := time.Until(at); wait > 0 {
			return wait
		}
	}
	return 0
}

// isServerError reports whether a fetch failure is a server answer that may
// clear up on its own: a request timeout, a rate limit or any 5xx. Such a
// failure waits out the budget instead of waiting forever the way a transport
// failure does.
//
// isServerError 报告抓取失败是否为可能自行恢复的服务端应答：请求超时、限流
// 或任意 5xx。这类失败在预算内等待，而不是像传输故障那样一直等。
func isServerError(err error) bool {
	var statusErr *httpStatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	return statusErr.code == http.StatusRequestTimeout ||
		statusErr.code == http.StatusTooManyRequests ||
		statusErr.code >= 500
}

// streamPrerollTimeout bounds how long a start or a seek waits for the first
// buffered chunk before playback falls back to silence.
//
// streamPrerollTimeout 限制开始播放或跳转时等待第一个缓冲块的最长时间，
// 超时后回退到静音。
const streamPrerollTimeout = 400 * time.Millisecond

// streamStopWait bounds how long a stop waits for the fill goroutine before
// it gives up on it, so a stalled network never freezes the caller. A
// reposition does not wait at all; see bufferedStream.Seek.
//
// streamStopWait 限制停止时等待填充协程的时长，超时就不再等，
// 使停顿的网络不会冻住调用方。重定位完全不等待，见 bufferedStream.Seek。
const streamStopWait = 50 * time.Millisecond

// httpRangeStream reads a remote file with parallel HTTP range requests and
// caches the chunks inside a moving window in memory, so playback never
// touches the disk. Several fetchers fill one song from different points at
// the same time and each request streams continuously to its segment end; a
// seek re-anchors the fetchers when the target is not cached.
//
// httpRangeStream 用并行的 HTTP 范围请求读取远程文件，只在内存的滑动窗口里
// 缓存数据块，播放全程不落盘。多个抓取器同时从不同位置填充一首歌，每条请求
// 连续传到自己的段末；跳转目标未缓存时重新锚定抓取器。
type httpRangeStream struct {
	url      string
	size     int64
	upcoming bool

	mu           sync.Mutex
	cond         *sync.Cond
	chunks       map[int64][]byte
	pos          int64
	playing      bool
	epoch        uint64
	err          error
	closed       bool
	cancels      map[int]context.CancelFunc
	thinReported bool
	waitSince    atomic.Int64
	onCached     func()
}

// newHTTPRangeStream opens a range stream over the given URL. total is the
// file size reported by the API and must be positive. An upcoming stream
// prefetches for a song that is not playing yet and yields the bandwidth to
// the playing song while its buffer is thin. onCached runs once when the
// cache holds every remaining byte of the song; the fetchers read it, so it
// is fixed before they start.
//
// newHTTPRangeStream 在给定 URL 上打开范围流。total 是接口给出的文件大小，
// 必须为正数。预取流为尚未播放的歌预下载，正在播的歌缓冲不足时让出带宽。
// onCached 在缓存装满剩余字节时运行一次；抓取协程会读它，因此在启动前定下。
func newHTTPRangeStream(url string, total int64, upcoming bool, onCached func()) *httpRangeStream {
	s := &httpRangeStream{
		url:      url,
		size:     total,
		upcoming: upcoming,
		chunks:   make(map[int64][]byte),
		cancels:  make(map[int]context.CancelFunc),
		onCached: onCached,
	}
	s.cond = sync.NewCond(&s.mu)
	for lane := range streamParallelFetchers {
		goSafe("stream fetcher", func() { s.fetchWorker(lane) })
	}
	return s
}

// Read copies the bytes at the current position and blocks while the wanted
// chunk is still in flight. It reports io.EOF at the end of the file.
//
// Read 复制当前位置的字节，所需块未到达时阻塞。文件末尾报告 io.EOF。
func (s *httpRangeStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.closed {
			return 0, io.ErrClosedPipe
		}
		if s.err != nil {
			return 0, s.err
		}
		if s.pos >= s.size {
			return 0, io.EOF
		}
		s.playing = true
		idx := s.pos / streamChunkSize
		chunk, ok := s.chunks[idx]
		off := s.pos - idx*streamChunkSize
		if ok && int64(len(chunk)) > off {
			n := copy(p, chunk[off:])
			s.pos += int64(n)
			s.evictLocked()
			s.refreshPriorityLocked()
			s.cond.Broadcast()
			return n, nil
		}
		s.cond.Broadcast()
		s.cond.Wait()
	}
}

// Seek moves the read position and re-anchors the fetch stream when the
// target is not cached.
//
// Seek 移动读位置，目标未缓存时重新锚定抓取流。
func (s *httpRangeStream) Seek(offset int64, whence int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = s.pos + offset
	case io.SeekEnd:
		abs = s.size + offset
	default:
		return 0, fmt.Errorf("invalid seek whence\n\n无效的 seek whence")
	}
	if abs < 0 {
		return 0, fmt.Errorf("negative stream position\n\n流位置为负")
	}
	s.pos = abs
	s.evictLocked()
	if !s.chunkDoneLocked(abs / streamChunkSize) {
		s.epoch++
		s.cancelFetchersLocked()
	}
	s.refreshPriorityLocked()
	s.cond.Broadcast()
	return abs, nil
}

// Close stops the fetcher and releases every cached chunk.
//
// Close 停止抓取协程并释放全部缓存块。
func (s *httpRangeStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.chunks = nil
	s.cancelFetchersLocked()
	if s.thinReported {
		s.thinReported = false
		playbackBandwidth.setThin(-1)
	}
	s.cond.Broadcast()
	return nil
}

// cancelFetchersLocked stops every in-flight range request of this stream.
// The caller must hold s.mu.
//
// cancelFetchersLocked 停止本流的全部在途范围请求。调用方必须持有 s.mu。
func (s *httpRangeStream) cancelFetchersLocked() {
	for lane, cancel := range s.cancels {
		cancel()
		delete(s.cancels, lane)
	}
}

// refreshPriorityLocked reports the buffer state of a playing stream to the
// bandwidth gate so the upcoming streams yield while it refills. A stream in
// its last threshold worth of bytes never reports thin: it has no refill to
// win, and holding the gate would starve the next song that a finished song
// cannot release before the handoff. The caller must hold s.mu.
//
// refreshPriorityLocked 向带宽闸报告正在播的流的缓冲状态，使其补足期间预取流
// 让行。剩余字节不足一个阈值时从不报告缓冲不足：它没有补足可争，占住闸会让
// 下一首挨饿，而播完的歌在交接前无法释放闸。调用方必须持有 s.mu。
func (s *httpRangeStream) refreshPriorityLocked() {
	if s.upcoming {
		return
	}
	thin := s.bufferedAheadLocked() < streamPriorityThreshold && s.size-s.pos > streamPriorityThreshold
	if thin == s.thinReported {
		return
	}
	s.thinReported = thin
	if thin {
		playbackBandwidth.setThin(1)
	} else {
		playbackBandwidth.setThin(-1)
	}
}

// bufferedAheadLocked measures the complete bytes from the read position up
// to the first gap. The caller must hold s.mu.
//
// bufferedAheadLocked 测量从读位置到第一个缺口之间的完整字节数。调用方必须持有 s.mu。
func (s *httpRangeStream) bufferedAheadLocked() int64 {
	total := int64(0)
	idx := s.pos / streamChunkSize
	for {
		chunk, ok := s.chunks[idx]
		if !ok {
			return total
		}
		want := min(streamChunkSize, s.size-idx*streamChunkSize)
		if int64(len(chunk)) < want {
			return total
		}
		total += want
		idx++
		if idx*streamChunkSize >= s.pos+streamReadAhead {
			return total
		}
	}
}

// waitBandwidth blocks this upcoming stream while a playing stream reports a
// thin buffer. It returns early when the stream closed or repositioned. The
// caller must not hold s.mu.
//
// waitBandwidth 在正在播的流报告缓冲不足期间阻塞这个预取流。流关闭或重定位时
// 提前返回。调用方不得持有 s.mu。
func (s *httpRangeStream) waitBandwidth(epoch uint64) {
	for playbackBandwidth.thinNow() {
		s.mu.Lock()
		dead := s.closed || s.epoch != epoch
		s.mu.Unlock()
		if dead {
			return
		}
		time.Sleep(streamPriorityPause)
	}
}

// evictLocked drops cached chunks outside the window around the read
// position. The caller must hold s.mu.
//
// evictLocked 丢弃读位置窗口之外的缓存块。调用方必须持有 s.mu。
func (s *httpRangeStream) evictLocked() {
	lo := int64(0)
	if s.pos > streamKeepBehind {
		lo = (s.pos - streamKeepBehind) / streamChunkSize
	}
	hi := (s.pos + streamReadAhead) / streamChunkSize
	for idx := range s.chunks {
		if idx < lo || idx > hi {
			delete(s.chunks, idx)
		}
	}
}

// chunkDoneLocked reports whether a chunk is completely stored. The caller
// must hold s.mu.
//
// chunkDoneLocked 报告一个块是否完整存储。调用方必须持有 s.mu。
func (s *httpRangeStream) chunkDoneLocked(idx int64) bool {
	chunk, ok := s.chunks[idx]
	if !ok {
		return false
	}
	want := min(streamChunkSize, s.size-idx*streamChunkSize)
	return int64(len(chunk)) >= want
}

// fetchAheadLocked returns how many bytes the fetchers fill ahead of the
// read position. A warm stream that nobody plays yet fetches only the
// opening bytes; the first read opens the full window. The caller must hold
// s.mu.
//
// fetchAheadLocked 返回抓取器在读位置前方填充的字节数。还没人播放的预热流
// 只抓开头字节，第一次读取才放开完整窗口。调用方必须持有 s.mu。
func (s *httpRangeStream) fetchAheadLocked() int64 {
	if !s.playing {
		return streamWarmAhead
	}
	return streamReadAhead
}

// windowEndLocked returns the end of the byte window the fetcher fills ahead
// of the read position. The caller must hold s.mu.
//
// windowEndLocked 返回抓取器在读位置前方填充的字节窗口末端。调用方必须持有 s.mu。
func (s *httpRangeStream) windowEndLocked() int64 {
	return min(s.pos+s.fetchAheadLocked(), s.size)
}

// windowStartLocked returns the first byte the chunk window keeps around the
// read position. The caller must hold s.mu.
//
// windowStartLocked 返回块窗口在读位置后方保留的首字节。调用方必须持有 s.mu。
func (s *httpRangeStream) windowStartLocked() int64 {
	if s.pos > streamKeepBehind {
		return s.pos - streamKeepBehind
	}
	return 0
}

// laneSpanLocked returns the byte span one fetcher fills ahead of the read
// position. Lane 0 starts at the read position and the rest split the
// read-ahead window behind it, so the fetchers always work around the place
// that plays now and a seek serves the sound from its target at once instead
// of streaming from a segment head far behind it. The caller must hold s.mu.
//
// laneSpanLocked 返回一个抓取器在读位置前方填充的字节区间。第 0 条从读位置
// 开始，其余几条平分其后的预读窗口，抓取器因此总在当前播放处附近工作，
// seek 立即从目标位置供数，而不是从远在后面的段头一路传过来。
// 调用方必须持有 s.mu。
func (s *httpRangeStream) laneSpanLocked(lane int) (int64, int64) {
	from := s.pos
	to := s.windowEndLocked()
	if from >= to {
		return to, to
	}
	span := (to - from + streamParallelFetchers - 1) / streamParallelFetchers
	lo := from + int64(lane)*span
	hi := min(lo+span, to)
	if lo >= hi {
		return to, to
	}
	return lo, hi
}

// behindSpanLocked returns the byte span one fetcher fills inside the window
// kept behind the read position. Only the read-ahead window matters while a
// song plays, so the fetchers turn to this part once nothing ahead waits, and
// a backward seek then replays from the cache. The caller must hold s.mu.
//
// behindSpanLocked 返回一个抓取器在读位置后方保留窗口内的字节区间。播放期间
// 只有预读窗口要紧，前方没有待抓数据后抓取器才转向这一段，向后跳转因此能
// 从缓存重播。调用方必须持有 s.mu。
func (s *httpRangeStream) behindSpanLocked(lane int) (int64, int64) {
	from := s.windowStartLocked()
	to := s.pos
	if from >= to {
		return to, to
	}
	span := (to - from + streamParallelFetchers - 1) / streamParallelFetchers
	lo := from + int64(lane)*span
	hi := min(lo+span, to)
	if lo >= hi {
		return to, to
	}
	return lo, hi
}

// claimSpanLocked reports the first incomplete chunk of one byte span, so a
// fetcher streams from the head of its span and stops at the span end. The
// caller must hold s.mu.
//
// claimSpanLocked 报告一个字节区间里第一个未完成的块，抓取器从其区间头部
// 开始传输并在区间末端停下。调用方必须持有 s.mu。
func (s *httpRangeStream) claimSpanLocked(from, to int64) (int64, int64, bool) {
	if from >= to {
		return 0, 0, false
	}
	lo := from / streamChunkSize
	hi := (to + streamChunkSize - 1) / streamChunkSize
	for idx := lo; idx < hi; idx++ {
		if !s.chunkDoneLocked(idx) {
			return idx * streamChunkSize, min((idx+1)*streamChunkSize, s.size), true
		}
	}
	return 0, 0, false
}

// claimSegmentLocked reports the byte range one fetcher streams next: the
// first incomplete chunk of its read-ahead span, then of its kept-behind span
// once nothing ahead waits. Several points of the same song buffer at once,
// all of them around the current read position. The caller must hold s.mu.
//
// claimSegmentLocked 报告一个抓取器接下来传输的字节范围：其预读区间内第一个
// 未完成的块；前方没有待抓数据后转向后方区间。同一首歌从多个位置同时缓冲，
// 且都在当前读位置附近。调用方必须持有 s.mu。
func (s *httpRangeStream) claimSegmentLocked(lane int) (int64, int64, bool) {
	if from, to, ok := s.claimSpanLocked(s.laneSpanLocked(lane)); ok {
		return from, to, true
	}
	return s.claimSpanLocked(s.behindSpanLocked(lane))
}

// storeLocked appends streamed bytes into the chunk cache at the given
// offset. One chunk may be filled by several appends when a stream resumes,
// but only contiguously from the chunk start: a write that would leave a gap
// is dropped instead of zero filling the hole, because a zero padded chunk
// reports complete while carrying garbage that stalls the decoder. The
// caller must hold s.mu.
//
// storeLocked 把流式字节追加到块缓存的指定偏移。流恢复后同一块可由多次追加
// 填满，但只接受从块首开始的连续追加：会留洞的写入直接丢弃而不用零填充，
// 因为补零的块会报告完成却携带垃圾数据，使解码器停摆。调用方必须持有 s.mu。
func (s *httpRangeStream) storeLocked(at int64, data []byte) {
	if s.closed || s.chunks == nil {
		return
	}
	for len(data) > 0 {
		idx := at / streamChunkSize
		off := at - idx*streamChunkSize
		chunk := s.chunks[idx]
		if int64(len(chunk)) < off {
			skip := min(int64(len(data)), streamChunkSize-off)
			at += skip
			data = data[skip:]
			continue
		}
		take := min(int64(len(data)), streamChunkSize-off)
		need := int(off + take)
		if len(chunk) < need {
			chunk = append(chunk, make([]byte, need-len(chunk))...)
		}
		copy(chunk[off:need], data[:take])
		s.chunks[idx] = chunk
		at += take
		data = data[take:]
	}
	if s.onCached != nil && s.bufferedAheadLocked() >= s.size-s.pos {
		hook := s.onCached
		s.onCached = nil
		goSafe("cached hook", hook)
	}
}

// fetchWorker keeps the chunks of one file segment filled with one range
// request at a time. The request streams continuously to the segment end, so
// one song costs a handful of requests while several segments buffer in
// parallel.
//
// fetchWorker 用一条接一条的范围请求填满一个文件段的块。请求连续传到段末，
// 一首歌只需少数请求，同时多个段并行缓冲。
func (s *httpRangeStream) fetchWorker(lane int) {
	for {
		s.mu.Lock()
		var from, to int64
		for {
			if s.closed || s.err != nil {
				s.mu.Unlock()
				return
			}
			var ok bool
			from, to, ok = s.claimSegmentLocked(lane)
			if ok {
				break
			}
			s.cond.Wait()
		}
		epoch := s.epoch
		ctx, cancel := context.WithCancel(context.Background())
		s.cancels[lane] = cancel
		s.mu.Unlock()

		_, err := s.streamRange(ctx, from, to, epoch)

		cancel()
		s.mu.Lock()
		delete(s.cancels, lane)
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
			s.err = err
			s.cond.Broadcast()
			s.mu.Unlock()
			return
		}
		s.cond.Broadcast()
		s.mu.Unlock()
	}
}

// streamRange streams into the chunk cache inside one segment. A network
// failure retries from where it stopped until the segment fills, so a
// temporary outage only pauses the sound. A server failure retries only until
// the wait budget runs out, then the song skips. A failure that is neither
// stops the segment at once and reaches the caller.
//
// streamRange 在一个文件段内把数据流式写入块缓存。网络失败从停止处重试，
// 直到段填满，临时断网只会让声音暂停。服务端故障只重试到等待预算用尽，
// 随后歌曲跳过。两者都不是的失败立即中止该段并返回给调用方。
func (s *httpRangeStream) streamRange(ctx context.Context, from, to int64, epoch uint64) (int64, error) {
	at := from
	backoff := streamRetryBackoff
	for {
		next, err := s.streamOnce(ctx, at, to, epoch)
		at = next
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
			return at, nil
		}
		server := isServerError(err)
		if !server && !isNetworkFailure(err) {
			return at, err
		}
		s.mu.Lock()
		stop := s.closed || s.epoch != epoch || at >= s.size
		s.mu.Unlock()
		if stop {
			return at, nil
		}
		s.noteWait()
		if s.waitExpired() {
			return at, err
		}
		wait := backoff
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.retryAfter > wait {
			wait = min(statusErr.retryAfter, streamRetryBackoffCap*6)
		}
		select {
		case <-ctx.Done():
			return at, nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, streamRetryBackoffCap)
	}
}

// noteWait records that the fetcher began waiting for the network or the
// server, so the server failure budget measures the episode. The wait itself
// never pings the desktop: a fetcher waiting behind a healthy buffer is not
// the listener stalling.
//
// noteWait 记录抓取器开始等待网络或服务端，服务端故障预算据此计量回合。
// 等待本身不发桌面通知：抓取器在健康缓冲后面等待不是听者停顿。
func (s *httpRangeStream) noteWait() {
	s.waitSince.CompareAndSwap(0, time.Now().UnixNano())
}

// waitExpired reports whether this wait episode has already run past the
// budget a server failure gets, so a permanently broken source stops waiting
// and the song skips instead.
//
// waitExpired 报告本等待回合是否已超出服务端故障的预算，
// 永久损坏的来源不再等待，歌曲转为跳过。
func (s *httpRangeStream) waitExpired() bool {
	since := s.waitSince.Load()
	return since != 0 && time.Since(time.Unix(0, since)) >= streamServerRetryBudget
}

// streamOnce runs one range request and stores its bytes into the chunk
// cache until the segment ends, the window ahead of the read position is
// complete, the stream repositions or the request is cancelled. An upcoming
// stream pauses its reads while a playing stream reports a thin buffer.
//
// streamOnce 执行一条范围请求，把字节存入块缓存，直到段结束、读位置前方的
// 窗口填满、流被重定位或请求取消。正在播的流报告缓冲不足时预取流暂停读取。
func (s *httpRangeStream) streamOnce(ctx context.Context, from, to int64, epoch uint64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return from, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	ncm.NetEaseHeaders(req)
	resp, err := streamHTTPClient.Do(req)
	if err != nil {
		return from, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && !(resp.StatusCode == http.StatusOK && from == 0) {
		return from, &httpStatusError{code: resp.StatusCode, retryAfter: retryAfterFromHeader(resp.Header.Get("Retry-After"))}
	}
	at := from
	reader := newStallReader(resp.Body)
	defer reader.close()
	buf := make([]byte, streamReadBlock)
	for {
		s.mu.Lock()
		stop := s.closed || s.epoch != epoch || at >= to || at >= s.windowEndLocked() || at < s.windowStartLocked()
		s.mu.Unlock()
		if stop {
			return at, nil
		}
		if s.upcoming {
			s.waitBandwidth(epoch)
		}
		n, err := reader.next(buf, streamStallTimeout)
		if n > 0 {
			s.mu.Lock()
			if !s.closed {
				s.storeLocked(at, buf[:n])
				s.refreshPriorityLocked()
				s.cond.Broadcast()
				s.waitSince.Store(0)
			}
			s.mu.Unlock()
			at += int64(n)
		}
		if err != nil {
			return at, err
		}
	}
}

// streamReadBlock is the size of one buffered read from a range response.
//
// streamReadBlock 是从范围响应读入缓冲区的一次读取大小。
const streamReadBlock = 32 * 1024

// stallRead is one chunk the reading goroutine hands to the caller.
//
// stallRead 是读取协程交给调用方的一个数据块。
type stallRead struct {
	data []byte
	err  error
}

// stallReader reads one response body on a single helper goroutine and
// reports every read it made, so the caller can put a stall timeout on each
// of them without starting a goroutine per call. Every byte received resets
// the timeout, so a slow but progressing network is never cut off while a
// true stall fails fast.
//
// stallReader 在单个辅助协程上读一个响应体并逐次上报，调用方因此能给每次读
// 加停顿时限，而不必每次调用都起一个协程。每收到字节就重置时限，
// 慢但有进展的网络不会被切断，真停顿则快速失败。
type stallReader struct {
	body      io.Reader
	results   chan stallRead
	abandoned chan struct{}
	pending   []byte
	once      sync.Once
}

// newStallReader starts the reading goroutine of one response body.
//
// newStallReader 启动一个响应体的读取协程。
func newStallReader(body io.Reader) *stallReader {
	r := &stallReader{
		body:      body,
		results:   make(chan stallRead, 1),
		abandoned: make(chan struct{}),
	}
	goSafe("stream read", r.loop)
	return r
}

// loop reads the body until it ends and reports each read.
//
// loop 读到响应体结束，并上报每次读取。
func (r *stallReader) loop() {
	buf := make([]byte, streamReadBlock)
	for {
		n, err := r.body.Read(buf)
		if n == 0 && err == nil {
			err = io.ErrUnexpectedEOF
		}
		if n > 0 {
			data := make([]byte, n)
			copy(data, buf[:n])
			select {
			case r.results <- stallRead{data: data}:
			case <-r.abandoned:
				return
			}
		}
		if err != nil {
			select {
			case r.results <- stallRead{err: err}:
			case <-r.abandoned:
			}
			return
		}
	}
}

// next fills buf from the body and reports a stall when no byte arrives
// within the timeout.
//
// next 从响应体填满 buf，超时内无字节到达时报告停顿。
func (r *stallReader) next(buf []byte, timeout time.Duration) (int, error) {
	total := 0
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for total < len(buf) {
		if len(r.pending) > 0 {
			n := copy(buf[total:], r.pending)
			r.pending = r.pending[n:]
			total += n
			continue
		}
		select {
		case res := <-r.results:
			if res.err != nil {
				return total, res.err
			}
			r.pending = res.data
			timer.Reset(timeout)
		case <-timer.C:
			return total, errStreamStall
		}
	}
	return total, nil
}

// close releases the reading goroutine. A read still blocked on the body ends
// when the caller closes the body.
//
// close 释放读取协程。仍阻塞在响应体上的读在调用方关闭响应体后结束。
func (r *stallReader) close() {
	r.once.Do(func() { close(r.abandoned) })
}

// bufferedStream wraps a decoded stream and fills sample chunks on a
// background goroutine. Stream serves from the buffer and emits silence while
// the source is starved, so a network stall pauses the sound instead of
// blocking the audio thread and the interface. After a stall the silence
// holds until resumeAt samples are buffered again, so a thin network shows a
// buffering pause instead of a stutter.
//
// bufferedStream 在后台协程里为已解码流填充采样块。Stream 从缓冲取数据，
// 源断流时输出静音——网络停顿只让声音暂停，不阻塞音频线程和界面。
// 停顿后的静音会保持到重新积攒 resumeAt 个采样，网络慢时表现为一次缓冲停顿，
// 而不是断续。
type bufferedStream struct {
	src      beep.StreamSeekCloser
	resumeAt int64

	primeTable  bool
	primeAfter  int
	primeQueued int64
	primed      bool

	mu        sync.Mutex
	ch        chan [][2]float64
	cur       [][2]float64
	curOff    int
	passed    int
	queued    atomic.Int64
	srcDone   atomic.Bool
	buffering bool
	quit      chan struct{}
	done      chan struct{}
	wantPos   int
	fillPos   int
	seeking   bool
	finishMu  sync.Mutex
	stopped   bool
	srcMu     sync.Mutex
}

// streamResumeBuffer is how much audio the buffer must hold again before
// playback resumes after a stall. A seek keeps the same threshold, so this is
// also how much audio a jump answers with.
//
// streamResumeBuffer 是停顿后恢复播放所需的缓冲量。seek 用同一个阈值，
// 因此它也是跳转后重新出声所需的音频量。
const streamResumeBuffer = 500 * time.Millisecond

// streamSeekWait bounds how long a seek waits for the fill goroutine of the
// old position to stop. A fill parked on the network would otherwise hold the
// hand lock forever and swallow every later seek.
//
// streamSeekWait 限制一次跳转等待旧位置填充协程停下的时长。卡在网络上的填充
// 否则会永久占着交接锁，吞掉之后的所有跳转。
const streamSeekWait = 500 * time.Millisecond

// primeSeekTableDelay is how much audio plays before the decoder builds its
// seek table in the background. A FLAC stream without a seek table otherwise
// re-reads the whole song on its first seek.
//
// 这是播放多久之后解码器在后台预建定位表。没有定位表的 FLAC 流
// 第一次跳转时本来要重读整首歌。
const primeSeekTableDelay = 3 * time.Second

// primeSeekTableBuffered is how much audio must already wait in the buffer
// before the table build starts. The build reads the whole song, so the sound
// needs a deep cushion to play from meanwhile.
//
// 这是开始预建定位表前缓冲里必须已积压的音频量。建表会读整首歌，
// 声音因此需要足够深的垫底。
const primeSeekTableBuffered = 8 * time.Second

// newBufferedStream starts buffering the given decoded stream and waits
// briefly for the first samples. primeTable asks for the seek table of a
// source that pays for it on every seek, which is FLAC without one.
//
// newBufferedStream 开始缓冲给定的已解码流，并短暂等待第一批采样。
// primeTable 表示该源的定位表值得预建；没有定位表的 FLAC 每次跳转都要重扫全曲。
func newBufferedStream(src beep.StreamSeekCloser, rate beep.SampleRate, primeTable bool) *bufferedStream {
	s := &bufferedStream{
		src:         src,
		resumeAt:    int64(rate.N(streamResumeBuffer)),
		primeTable:  primeTable,
		primeAfter:  int(rate.N(primeSeekTableDelay)),
		primeQueued: int64(rate.N(primeSeekTableBuffered)),
	}
	s.startFillLocked()
	s.mu.Lock()
	s.prerollLocked()
	s.mu.Unlock()
	return s
}

// prerollLocked waits briefly for the first buffered chunk so a start or a
// seek begins with data instead of silence. The caller must hold s.mu.
//
// prerollLocked 短暂等待第一个缓冲块，使开始播放或跳转后以数据开场而非静音。
// 调用方必须持有 s.mu。
func (s *bufferedStream) prerollLocked() {
	timer := time.NewTimer(streamPrerollTimeout)
	defer timer.Stop()
	select {
	case chunk, ok := <-s.ch:
		if ok {
			s.cur = chunk
			s.curOff = 0
		}
	case <-timer.C:
	}
}

// startFillLocked launches the fill goroutine of the current generation. The
// caller must hold s.mu and no fill goroutine may be running.
//
// startFillLocked 启动当前代的填充协程。调用方必须持有 s.mu，
// 且不能有填充协程在运行。
func (s *bufferedStream) startFillLocked() {
	s.quit = make(chan struct{})
	s.done = make(chan struct{})
	s.ch = make(chan [][2]float64, 512)
	quit, done, ch := s.quit, s.done, s.ch
	goSafe("stream fill", func() { s.fill(quit, done, ch) })
}

// fill pulls fixed size sample chunks from the source and queues them until
// the generation is cancelled or the source ends.
//
// fill 从源拉取固定大小的采样块并排入队列，直到本代被取消或源结束。
func (s *bufferedStream) fill(quit chan struct{}, done chan struct{}, ch chan [][2]float64) {
	defer close(done)
	buf := make([][2]float64, 2048)
	for {
		select {
		case <-quit:
			return
		default:
		}
		s.srcMu.Lock()
		n, ok := s.src.Stream(buf)
		s.srcMu.Unlock()
		if n > 0 {
			chunk := make([][2]float64, n)
			copy(chunk, buf[:n])
			select {
			case ch <- chunk:
				s.queued.Add(int64(n))
			case <-quit:
				return
			}
		}
		if !ok {
			s.srcDone.Store(true)
			close(ch)
			return
		}
	}
}

// Stream copies buffered samples, emitting silence when the source has not
// caught up yet. Silence does not advance the reported position.
//
// Stream 复制缓冲的采样，源未跟上时输出静音。静音不推进报告的播放位置。
func (s *bufferedStream) Stream(samples [][2]float64) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return 0, false
	}
	n := 0
	for n < len(samples) {
		if s.curOff >= len(s.cur) {
			select {
			case chunk, ok := <-s.ch:
				if !ok {
					if n == 0 {
						return 0, false
					}
					return n, true
				}
				s.cur = chunk
				s.curOff = 0
			default:
				if !s.buffering {
					s.buffering = true
					noteSilenceStart()
				}
				for i := n; i < len(samples); i++ {
					samples[i] = [2]float64{}
				}
				return len(samples), true
			}
			continue
		}
		if s.buffering {
			if !s.srcDone.Load() && s.queued.Load() < s.resumeAt {
				for i := n; i < len(samples); i++ {
					samples[i] = [2]float64{}
				}
				return len(samples), true
			}
			s.buffering = false
			noteSilenceEnd()
		}
		take := copy(samples[n:], s.cur[s.curOff:])
		s.curOff += take
		s.passed += take
		s.queued.Add(-int64(take))
		n += take
	}
	s.startPrimingLocked()
	return n, true
}

// startPrimingLocked starts the background seek-table build once the sound has
// been playing long enough and the buffer holds a deep cushion. The caller
// must hold s.mu.
//
// startPrimingLocked 在声音已播够时长且缓冲足够深之后启动后台定位表构建。
// 调用方必须持有 s.mu。
func (s *bufferedStream) startPrimingLocked() {
	if !s.primeTable || s.primed || s.stopped || s.seeking {
		return
	}
	if s.passed < s.primeAfter || s.queued.Load() < s.primeQueued {
		return
	}
	s.primed = true
	goSafe("prime seek table", s.primeSeekTable)
}

// primeSeekTable builds the seek table of the source while playback runs from
// the buffer. It runs inside the hand lock and takes the source away from the
// fill goroutine for the length of the build, so the first real seek lands
// without re-reading the whole song. A seek that arrives meanwhile waits for
// the build to end and then wins.
//
// primeSeekTable 在播放从缓冲里继续的同时构建源定位表。它在交接锁内运行，
// 建表期间把源从填充协程手里拿走，第一次真正的跳转因此不必重读整首歌。
// 期间到达的跳转等建表结束后生效。
func (s *bufferedStream) primeSeekTable() {
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	s.mu.Lock()
	if s.stopped || s.seeking {
		s.mu.Unlock()
		return
	}
	pos := s.passed + int(s.queued.Load())
	s.mu.Unlock()

	s.srcMu.Lock()
	err := s.src.Seek(pos)
	s.srcMu.Unlock()
	if err != nil {
		l.Warnf("定位表预建失败：%v", err)
	}
}

// Len returns the total number of samples of the source stream.
//
// Len 返回源流的采样总数。
func (s *bufferedStream) Len() int {
	return s.src.Len()
}

// Position returns the number of samples played so far.
//
// Position 返回已播放的采样数。
func (s *bufferedStream) Position() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.passed
}

// Seek repositions the stream and never blocks the caller. The background
// hand repositions the source and restarts the fill, and the stream plays
// silence until the new position is in place, so a seek held inside the
// speaker lock costs microseconds even on a dead network. Only one hand runs:
// a seek that arrives while it works updates the wanted position, and the
// hand loops until the newest position is installed, so holding the key never
// piles up goroutines.
//
// Seek 重定位流，绝不阻塞调用方。后台交接重定位源并重启填充，落地之前流
// 输出静音，因此在 speaker 锁内跳转只花微秒，网络断开也一样。同一时刻只有
// 一个交接在跑：它工作期间到达的跳转只更新目标位置，交接循环到最新位置装上
// 为止，长按跳转不会堆起协程。
func (s *bufferedStream) Seek(p int) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return fmt.Errorf("stream is closed\n\n流已关闭")
	}
	s.ch = nil
	s.cur = nil
	s.curOff = 0
	if s.buffering {
		s.buffering = false
		noteSilenceEnd()
	}
	s.passed = p
	s.wantPos = p
	start := !s.seeking
	s.seeking = true
	s.mu.Unlock()

	if start {
		goSafe("stream seek", s.finishSeek)
	}
	return nil
}

// finishSeek repositions the source and restarts the fill. The rounds run
// serialized with the fill goroutine, and each round stops the fill of a
// stale position first, so a burst of seeks leaves the source at the newest
// position with exactly one fill running.
//
// finishSeek 重定位源并重启填充。各轮与填充协程串行，每轮先停掉旧位置的填充，
// 因此一阵跳转后源停在最新位置且只有一个填充在跑。
func (s *bufferedStream) finishSeek() {
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	for {
		s.mu.Lock()
		if s.stopped {
			s.seeking = false
			s.mu.Unlock()
			return
		}
		pos := s.wantPos
		if s.ch != nil && s.fillPos == pos {
			s.seeking = false
			s.mu.Unlock()
			return
		}
		quit := s.quit
		done := s.done
		s.quit = nil
		s.done = nil
		s.ch = nil
		s.mu.Unlock()

		if quit != nil {
			close(quit)
		}
		if done != nil && !waitDone(done, streamSeekWait) {
			// The fill of the old position is parked on the network and
			// cannot stop now. Release the hand lock so a later seek retries
			// at once, and let the stall watch rebuild the chain if nothing
			// moves. The old fill keeps its own quit and drain channels, so
			// it leaves on its own once the network answers.
			//
			// 旧位置的填充协程卡在网络上，现在停不下来。释放交接锁，
			// 让后续跳转马上重试；什么都不动时由停摆监视重建整条链。
			// 旧填充协程持有自己的 quit 与 done 通道，网络响应后自行退出。
			s.mu.Lock()
			s.seeking = false
			s.mu.Unlock()
			return
		}
		s.srcMu.Lock()
		err := s.src.Seek(pos)
		s.srcMu.Unlock()

		s.mu.Lock()
		if s.stopped {
			s.seeking = false
			s.mu.Unlock()
			return
		}
		if err != nil {
			s.queued.Store(0)
			s.fillPos = pos
			s.startFillLocked()
			s.seeking = false
			s.mu.Unlock()
			l.Warnf("跳转失败 pos=%d: %v", pos, err)
			return
		}
		if s.wantPos != pos {
			s.mu.Unlock()
			continue
		}
		s.queued.Store(0)
		s.fillPos = pos
		s.startFillLocked()
		s.seeking = false
		s.mu.Unlock()
		return
	}
}

// Err reports the last decode error of the source.
//
// Err 返回源的最近一次解码错误。
func (s *bufferedStream) Err() error {
	return s.src.Err()
}

// Close stops the fill goroutine and closes the source stream. The source
// closes first so a fill blocked on the network returns at once, and the wait
// is bounded so a stalled network never freezes the caller.
//
// Close 停止填充协程并关闭源流。先关源使阻塞在网络上的填充立即返回，
// 等待时长有限，停顿的网络不会冻住调用方。
func (s *bufferedStream) Close() error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	quit := s.quit
	done := s.done
	s.cur = nil
	s.mu.Unlock()

	s.src.Close()
	if quit != nil {
		close(quit)
	}
	waitDone(done, streamStopWait)
	return nil
}

// waitDone waits for a goroutine to finish at most the given duration and
// reports whether it did.
//
// waitDone 等待协程结束最多给定时长，并报告它是否结束。
func waitDone(done <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// openSongStream resolves the playable URL of one online song and decodes it
// through the in-memory range stream, so the audio never touches the disk. It
// opens the best level the account may play and falls level by level to
// standard when a host refuses the bytes, so a master quality URL that
// rejects the fetch never keeps the song silent. The onCached hook runs once
// when the cache holds every remaining byte of the song. The caller must run
// off the main thread: resolving the URL and opening the decoder both hit the
// network.
//
// openSongStream 解析一首在线歌曲的可播放地址，经由内存范围流解码，
// 音频不落盘。它先开账号可播的最佳音质，主机拒给字节时逐级降到
// standard，母带地址拒绝抓取不再让歌哑掉。调用方不能在主线程上：
// 解析地址与打开解码器都要访问网络。
func openSongStream(song ncm.SongItem, client *ncm.Client, upcoming bool, onCached func()) (beep.StreamSeekCloser, beep.Format, error) {
	var lastErr error
	for _, level := range ncm.QualityLevelsBelow(ncm.BestLevel(client, song.ID)) {
		info, err := client.SongURL(song.ID, level)
		if err != nil {
			lastErr = err
			continue
		}
		if info.URL == "" || info.Size <= 0 {
			lastErr = fmt.Errorf("song %d has no streamable url\n\n歌曲 %d 没有可串流的地址", song.ID, song.ID)
			continue
		}
		raw := newHTTPRangeStream(info.URL, info.Size, upcoming, onCached)
		var timedOut atomic.Bool
		timer := time.AfterFunc(streamOpenTimeout, func() {
			timedOut.Store(true)
			raw.Close()
		})
		var streamer beep.StreamSeekCloser
		var format beep.Format
		isFLAC := strings.ToLower(info.Type) == "flac"
		if isFLAC {
			streamer, format, err = flac.Decode(raw)
		} else if lazy, lazyFormat, lazyErr := decodeMP3Lazy(raw); lazyErr == nil {
			streamer, format = lazy, lazyFormat
		} else {
			if _, seekErr := raw.Seek(0, io.SeekStart); seekErr != nil {
				raw.Close()
				lastErr = seekErr
				continue
			}
			streamer, format, err = decodeMP3Gapless(raw)
		}
		timer.Stop()
		if err != nil {
			raw.Close()
			if timedOut.Load() {
				lastErr = errStreamOpenTimeout
			} else {
				lastErr = err
			}
			continue
		}
		return newBufferedStream(streamer, format.SampleRate, isFLAC), format, nil
	}
	return nil, beep.Format{}, lastErr
}

// openSongStreamWithTimeout opens one online stream with a total time limit.
// The work runs off the main thread; a stream that lands after the limit is
// closed at once, so a slow level never leaks a decoder.
//
// openSongStreamWithTimeout 带总时限打开一条在线流。工作在后台运行，
// 超时后到达的流立即关闭，慢档不会泄漏解码器。
func openSongStreamWithTimeout(song ncm.SongItem, client *ncm.Client, upcoming bool, onCached func()) (beep.StreamSeekCloser, beep.Format, error) {
	type result struct {
		streamer beep.StreamSeekCloser
		format   beep.Format
		err      error
	}
	done := make(chan result, 1)
	goSafe("open song stream", func() {
		streamer, format, err := openSongStream(song, client, upcoming, onCached)
		select {
		case done <- result{streamer: streamer, format: format, err: err}:
		default:
			if streamer != nil {
				streamer.Close()
			}
		}
	})
	select {
	case r := <-done:
		return r.streamer, r.format, r.err
	case <-time.After(streamOpenTotalTimeout):
		return nil, beep.Format{}, errStreamOpenTimeout
	}
}

// LenExact reports whether the stream length is exact rather than estimated.
//
// LenExact 报告流长度是精确值还是估算值。
func (s *bufferedStream) LenExact() bool {
	if e, ok := s.src.(interface{ LenExact() bool }); ok {
		return e.LenExact()
	}
	return true
}

// rateStream resamples a decoder to the device sample rate and translates the
// position bookkeeping to the same unit. Every member of the playback chain
// then speaks one rate, so song switches never reopen the audio device.
//
// rateStream 把解码器重采样到设备采样率，并把位置换算到同一单位。
// 播放链成员因此统一采样率，切歌不再重开音频设备。
type rateStream struct {
	src     beep.StreamSeekCloser
	res     *beep.Resampler
	srcRate beep.SampleRate
	outRate beep.SampleRate
}

// newRateStream wraps a decoder so its output plays at the device rate.
//
// newRateStream 包装解码器，使其输出按设备采样率播放。
func newRateStream(src beep.StreamSeekCloser, srcRate, outRate beep.SampleRate) *rateStream {
	return &rateStream{
		src:     src,
		res:     beep.ResampleRatio(4, float64(srcRate)/float64(outRate), src),
		srcRate: srcRate,
		outRate: outRate,
	}
}

// wrapDeviceRate converts a decoded song to the fixed device sample rate.
//
// wrapDeviceRate 把解码歌曲转换到固定的设备采样率。
func (a *App) wrapDeviceRate(dec beep.StreamSeekCloser, format beep.Format) beep.StreamSeekCloser {
	if format.SampleRate == a.sampleRate {
		return dec
	}
	return newRateStream(dec, format.SampleRate, a.sampleRate)
}

// Stream plays the resampled samples.
//
// Stream 输出重采样后的采样。
func (r *rateStream) Stream(samples [][2]float64) (int, bool) {
	return r.res.Stream(samples)
}

// Err returns the last decode error of the source.
//
// Err 返回源的最近一次解码错误。
func (r *rateStream) Err() error {
	return r.res.Err()
}

// Len returns the source length in device rate samples.
//
// Len 返回设备采样率单位的源长度。
func (r *rateStream) Len() int {
	return r.scale(r.src.Len())
}

// Position returns the played amount in device rate samples.
//
// Position 返回设备采样率单位的已播放量。
func (r *rateStream) Position() int {
	return r.scale(r.src.Position())
}

// Seek moves to a device rate sample position and drops the resampler state
// collected before the seek.
//
// Seek 跳到设备采样率单位的采样位置，并丢弃跳转前积累的重采样状态。
func (r *rateStream) Seek(p int) error {
	if err := r.src.Seek(r.unscale(p)); err != nil {
		return err
	}
	r.res.Reset()
	return nil
}

// Close closes the source decoder.
//
// Close 关闭源解码器。
func (r *rateStream) Close() error {
	return r.src.Close()
}

// scale converts source samples to device rate samples.
//
// scale 把源采样换算为设备采样率采样。
func (r *rateStream) scale(n int) int {
	return int(float64(n) * float64(r.outRate) / float64(r.srcRate))
}

// unscale converts device rate samples to source samples.
//
// LenExact reports whether the wrapped source length is exact.
//
// LenExact 报告被包装源的长度是否为精确值。
func (r *rateStream) LenExact() bool {
	if e, ok := r.src.(interface{ LenExact() bool }); ok {
		return e.LenExact()
	}
	return true
}

// unscale 把设备采样率采样换算为源采样。
func (r *rateStream) unscale(n int) int {
	return int(float64(n) * float64(r.srcRate) / float64(r.outRate))
}

// decodeAudioSource decodes one playlist entry into a playback streamer.
// Online placeholder paths resolve over the network, so the caller must run
// off the main thread for them; local files decode straight from disk.
//
// decodeAudioSource 把一个播放列表条目解码成播放流。在线占位路径要访问网络
// 解析，调用方必须不在主线程上；本地文件直接从磁盘解码。
func (a *App) decodeAudioSource(path string) (beep.StreamSeekCloser, beep.Format, error) {
	if !fileExists(path) {
		if song, ok := a.onlineSongFor(path); ok {
			return openSongStreamWithTimeout(song, a.ncmClient, true, nil)
		}
	}
	return decodeAudioFile(path)
}
