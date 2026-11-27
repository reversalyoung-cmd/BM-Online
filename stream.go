package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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
// per-request retry count, and the stall limits. The stall timeout is the
// longest pause without any byte before a fetch attempt fails; every byte
// received resets it.
//
// 范围流调优参数：缓存块粒度、抓取器在读位置前方填充的距离、
// 块在读位置后方保留的距离、每条请求的重试次数，以及停顿限制。
// 停顿时限是抓取尝试失败前允许的最长无字节间隔，每收到字节就重置。
const (
	streamChunkSize    = 256 * 1024
	streamReadAhead    = 96 * streamChunkSize
	streamKeepBehind   = 128 * streamChunkSize
	streamWarmAhead    = 4 * streamChunkSize
	streamFetchRetries = 3
	streamStallTimeout = 10 * time.Second
	streamDialTimeout  = 10 * time.Second
	streamHeaderLimit  = 15 * time.Second
)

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

// errStreamStall reports that no byte arrived within the stall timeout.
//
// errStreamStall 报告停顿时限内没有字节到达。
var errStreamStall = errors.New("stream stalled without data\n\n流停顿且无数据")

// streamPrerollTimeout bounds how long a start or a seek waits for the first
// buffered chunk before playback falls back to silence.
//
// streamPrerollTimeout 限制开始播放或跳转时等待第一个缓冲块的最长时间，
// 超时后回退到静音。
const streamPrerollTimeout = 400 * time.Millisecond

// streamStopWait bounds how long a stop or a reposition waits for the fill
// goroutine before it hands the work to a reaper, so a stalled network never
// freezes the caller.
//
// streamStopWait 限制停止或重定位等待填充协程的时长，超时后把工作交给收割
// 协程，使停顿的网络不会冻住调用方。
const streamStopWait = 50 * time.Millisecond

// httpRangeStream reads a remote file with open-ended HTTP range requests and
// caches the chunks inside a moving window in memory, so playback never
// touches the disk. One request streams continuously instead of one request
// per chunk; a seek re-anchors the stream when its target is not cached.
//
// httpRangeStream 用开放式 HTTP 范围请求读取远程文件，只在内存的滑动窗口里
// 缓存数据块，播放全程不落盘。一条请求连续流式传输，不再是每块一条请求；
// 跳转目标未缓存时重新锚定流。
type httpRangeStream struct {
	url  string
	size int64

	mu          sync.Mutex
	cond        *sync.Cond
	chunks      map[int64][]byte
	pos         int64
	playing     bool
	reposition  bool
	err         error
	closed      bool
	cancelFetch context.CancelFunc
}

// newHTTPRangeStream opens a range stream over the given URL. total is the
// file size reported by the API and must be positive.
//
// newHTTPRangeStream 在给定 URL 上打开范围流。total 是接口给出的文件大小，
// 必须为正数。
func newHTTPRangeStream(url string, total int64) *httpRangeStream {
	s := &httpRangeStream{
		url:    url,
		size:   total,
		chunks: make(map[int64][]byte),
	}
	s.cond = sync.NewCond(&s.mu)
	go s.fetchLoop()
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
		s.reposition = true
		if s.cancelFetch != nil {
			s.cancelFetch()
		}
	}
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
	if s.cancelFetch != nil {
		s.cancelFetch()
	}
	s.cond.Broadcast()
	return nil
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

// windowEndLocked returns the end of the byte window the fetcher fills ahead
// of the read position. A warm stream that nobody plays yet fetches only the
// opening bytes; the first read opens the full window. The caller must hold
// s.mu.
//
// windowEndLocked 返回抓取器在读位置前方填充的字节窗口末端。还没人播放的
// 预热流只抓开头字节，第一次读取才放开完整窗口。调用方必须持有 s.mu。
func (s *httpRangeStream) windowEndLocked() int64 {
	ahead := int64(streamReadAhead)
	if !s.playing {
		ahead = streamWarmAhead
	}
	return min(s.pos+ahead, s.size)
}

// fetchStartLocked reports the offset of the first incomplete chunk inside
// the window around the read position. The caller must hold s.mu.
//
// fetchStartLocked 返回读位置窗口内第一个未完成块的偏移。调用方必须持有 s.mu。
func (s *httpRangeStream) fetchStartLocked() (int64, bool) {
	lo := int64(0)
	if s.pos > streamKeepBehind {
		lo = (s.pos - streamKeepBehind) / streamChunkSize
	}
	hi := s.windowEndLocked()/streamChunkSize + 1
	last := (s.size + streamChunkSize - 1) / streamChunkSize
	if hi > last {
		hi = last
	}
	for idx := lo; idx < hi; idx++ {
		if !s.chunkDoneLocked(idx) {
			return idx * streamChunkSize, true
		}
	}
	return 0, false
}

// storeLocked appends streamed bytes into the chunk cache at the given
// offset. One chunk may be filled by several appends when a stream resumes.
// The caller must hold s.mu.
//
// storeLocked 把流式字节追加到块缓存的指定偏移。流恢复后同一块可由多次追加
// 填满。调用方必须持有 s.mu。
func (s *httpRangeStream) storeLocked(at int64, data []byte) {
	if s.closed || s.chunks == nil {
		return
	}
	for len(data) > 0 {
		idx := at / streamChunkSize
		off := at - idx*streamChunkSize
		chunk := s.chunks[idx]
		if int64(len(chunk)) < off {
			chunk = append(chunk, make([]byte, off-int64(len(chunk)))...)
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
}

// fetchLoop keeps the chunk window around the read position filled with one
// open-ended range request at a time. The request streams continuously from
// the first incomplete chunk, so a song costs a handful of requests instead
// of one per chunk.
//
// fetchLoop 用一条接一条的开放式范围请求填满读位置周围的块窗口。
// 请求从第一个未完成块起连续流式传输，一首歌只需少数几次请求，
// 而不是每块一次。
func (s *httpRangeStream) fetchLoop() {
	for {
		s.mu.Lock()
		var from int64
		for {
			if s.closed || s.err != nil {
				s.mu.Unlock()
				return
			}
			at, ok := s.fetchStartLocked()
			if ok {
				from = at
				break
			}
			s.cond.Wait()
		}
		s.reposition = false
		ctx, cancel := context.WithCancel(context.Background())
		s.cancelFetch = cancel
		s.mu.Unlock()

		_, err := s.streamRange(ctx, from)

		cancel()
		s.mu.Lock()
		s.cancelFetch = nil
		if err != nil && !errors.Is(err, context.Canceled) {
			s.err = err
			s.cond.Broadcast()
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
}

// streamRange streams into the chunk cache from the given offset and retries
// transient failures from where they stopped. It reports the failure that
// finally stopped it.
//
// streamRange 从给定偏移把数据流式写入块缓存，瞬时失败从停止处重试。
// 返回最终终止它的失败。
func (s *httpRangeStream) streamRange(ctx context.Context, from int64) (int64, error) {
	at := from
	var lastErr error
	for range streamFetchRetries {
		next, err := s.streamOnce(ctx, at)
		at = next
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
			return at, nil
		}
		lastErr = err
		s.mu.Lock()
		stop := s.closed || s.reposition || at >= s.size
		s.mu.Unlock()
		if stop {
			return at, nil
		}
	}
	return at, lastErr
}

// streamOnce runs one open-ended range request and stores its bytes into the
// chunk cache until the window ahead of the read position is complete, the
// stream is repositioned or the request is cancelled.
//
// streamOnce 执行一条开放式范围请求，把字节存入块缓存，直到读位置前方的窗口
// 填满、流被重定位或请求取消。
func (s *httpRangeStream) streamOnce(ctx context.Context, from int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return from, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	resp, err := streamHTTPClient.Do(req)
	if err != nil {
		return from, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && !(resp.StatusCode == http.StatusOK && from == 0) {
		return from, fmt.Errorf("stream failed: http %d\n\n流失败: http %d", resp.StatusCode, resp.StatusCode)
	}
	at := from
	buf := make([]byte, 32*1024)
	for {
		s.mu.Lock()
		stop := s.closed || s.reposition || at >= s.windowEndLocked()
		s.mu.Unlock()
		if stop {
			return at, nil
		}
		n, err := readStalled(resp.Body, buf)
		if n > 0 {
			s.mu.Lock()
			if !s.closed {
				s.storeLocked(at, buf[:n])
				s.cond.Broadcast()
			}
			s.mu.Unlock()
			at += int64(n)
		}
		if err != nil {
			return at, err
		}
	}
}

// readStalled fills one buffer from the body and aborts when no byte arrives
// within the stall timeout. Every byte received resets the timeout, so a slow
// but progressing network is never cut off while a true stall fails fast. A
// timed out read leaves its goroutine behind until the caller closes the
// body, which releases it immediately.
//
// readStalled 从响应体填充一个缓冲区，停顿时限内无字节到达时中止。每收到字节
// 就重置时限，慢但有进展的网络不会被切断，真停顿则快速失败。超时的读取会留下
// 一个协程，调用方关闭响应体后它立即退出。
func readStalled(body io.Reader, buf []byte) (int, error) {
	type readResult struct {
		n   int
		err error
	}
	total := 0
	for total < len(buf) {
		ch := make(chan readResult, 1)
		go func(off int) {
			n, err := body.Read(buf[off:])
			ch <- readResult{n, err}
		}(total)
		var res readResult
		select {
		case res = <-ch:
		case <-time.After(streamStallTimeout):
			return total, errStreamStall
		}
		total += res.n
		if res.err != nil {
			return total, res.err
		}
		if res.n == 0 {
			return total, io.ErrUnexpectedEOF
		}
	}
	return total, nil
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
	stopped   bool
	srcMu     sync.Mutex
}

// streamResumeBuffer is how much audio the buffer must hold again before
// playback resumes after a stall.
//
// streamResumeBuffer 是停顿后恢复播放所需的缓冲量。
const streamResumeBuffer = 2 * time.Second

// newBufferedStream starts buffering the given decoded stream and waits
// briefly for the first samples.
//
// newBufferedStream 开始缓冲给定的已解码流，并短暂等待第一批采样。
func newBufferedStream(src beep.StreamSeekCloser, rate beep.SampleRate) *bufferedStream {
	s := &bufferedStream{src: src, resumeAt: int64(rate.N(streamResumeBuffer))}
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
	deadline := time.Now().Add(streamPrerollTimeout)
	for {
		select {
		case chunk, ok := <-s.ch:
			if ok {
				s.cur = chunk
				s.curOff = 0
			}
			return
		default:
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(2 * time.Millisecond)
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
	go s.fill(s.quit, s.done, s.ch)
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
				s.buffering = true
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
		}
		take := copy(samples[n:], s.cur[s.curOff:])
		s.curOff += take
		s.passed += take
		s.queued.Add(-int64(take))
		n += take
	}
	return n, true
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

// Seek repositions the stream. The wait for the fill goroutine is bounded:
// when a stalled network keeps it blocked, a reaper finishes the reposition
// later and the stream plays silence until the new position is in place. The
// last requested position wins.
//
// Seek 重定位流。等待填充协程的时长有限：网络停顿卡住它时，收割协程稍后完成
// 重定位，落地之前流输出静音。最后一次请求的位置生效。
func (s *bufferedStream) Seek(p int) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return fmt.Errorf("stream is closed\n\n流已关闭")
	}
	quit := s.quit
	done := s.done
	s.quit = nil
	s.ch = nil
	s.cur = nil
	s.curOff = 0
	s.buffering = false
	s.passed = p
	s.wantPos = p
	s.mu.Unlock()

	if quit != nil {
		close(quit)
	}
	if done == nil || waitDone(done, streamStopWait) {
		s.finishSeek()
		return nil
	}
	go func() {
		<-done
		s.finishSeek()
	}()
	return nil
}

// finishSeek repositions the source and restarts the fill. Source access is
// serialized with the fill goroutine and it always targets the newest
// requested position.
//
// finishSeek 重定位源并重启填充。源访问与填充协程串行化，
// 目标始终是最新请求的位置。
func (s *bufferedStream) finishSeek() {
	s.mu.Lock()
	pos := s.wantPos
	s.mu.Unlock()
	s.srcMu.Lock()
	err := s.src.Seek(pos)
	s.srcMu.Unlock()
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.ch != nil {
		return
	}
	s.queued.Store(0)
	s.startFillLocked()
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
	close(quit)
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
// through the in-memory range stream, so the audio never touches the disk.
// The caller must run off the main thread: resolving the URL and opening the
// decoder both hit the network.
//
// openSongStream 解析一首在线歌曲的可播放地址，经由内存范围流解码，
// 音频不落盘。调用方不能在主线程上：解析地址与打开解码器都要访问网络。
func openSongStream(song ncm.SongItem, client *ncm.Client) (beep.StreamSeekCloser, beep.Format, error) {
	level := ncm.BestLevel(client, song.ID)
	info, err := client.SongURL(song.ID, level)
	if err != nil {
		return nil, beep.Format{}, err
	}
	if info.URL == "" || info.Size <= 0 {
		return nil, beep.Format{}, fmt.Errorf("song %d has no streamable url\n\n歌曲 %d 没有可串流的地址", song.ID, song.ID)
	}
	raw := newHTTPRangeStream(info.URL, info.Size)
	var streamer beep.StreamSeekCloser
	var format beep.Format
	if strings.ToLower(info.Type) == "flac" {
		streamer, format, err = flac.Decode(raw)
	} else {
		streamer, format, err = decodeMP3Gapless(raw)
	}
	if err != nil {
		raw.Close()
		return nil, beep.Format{}, err
	}
	return newBufferedStream(streamer, format.SampleRate), format, nil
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
			return openSongStream(song, a.ncmClient)
		}
	}
	return decodeAudioFile(path)
}
