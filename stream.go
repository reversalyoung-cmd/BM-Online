package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/flac"
	"github.com/gopxl/beep/v2/mp3"

	"bm-online/ncm"
)

// Range stream tuning: chunk size of one HTTP request, how many chunks are
// fetched ahead of the read position and how many chunks stay behind it, plus
// the per-chunk retry count.
//
// 范围流调优参数：一次 HTTP 请求的块大小、读位置之前预取的块数、
// 读位置之后保留的块数，以及每块的重试次数。
const (
	streamChunkSize      = 256 * 1024
	streamReadAhead      = 96
	streamKeepBehind     = 128
	streamFetchRetries   = 3
	streamRequestTimeout = 30 * time.Second
)

// streamPrerollTimeout bounds how long a start or a seek waits for the first
// buffered chunk before playback falls back to silence.
//
// streamPrerollTimeout 限制开始播放或跳转时等待第一个缓冲块的最长时间，
// 超时后回退到静音。
const streamPrerollTimeout = 400 * time.Millisecond

// httpRangeStream reads a remote file over HTTP range requests and caches the
// chunks inside a moving window in memory, so playback never touches the disk.
// Reads block only while the wanted chunk is still in flight; a background
// fetcher keeps the window filled ahead of the read position and restarts
// ahead of a new position after a seek.
//
// httpRangeStream 用 HTTP 范围请求读取远程文件，只在内存的滑动窗口里缓存
// 数据块，播放全程不落盘。读取仅在所需块尚未到达时阻塞；后台抓取协程始终
// 在读位置之前填满窗口，跳转后从新位置继续预取。
type httpRangeStream struct {
	url  string
	size int64

	mu      sync.Mutex
	cond    *sync.Cond
	chunks  map[int64][]byte
	pending map[int64]bool
	pos     int64
	nextSeq int64
	err     error
	closed  bool
}

// newHTTPRangeStream opens a range stream over the given URL. total is the
// file size reported by the API and must be positive.
//
// newHTTPRangeStream 在给定 URL 上打开范围流。total 是接口给出的文件大小，
// 必须为正数。
func newHTTPRangeStream(url string, total int64) *httpRangeStream {
	s := &httpRangeStream{
		url:     url,
		size:    total,
		chunks:  make(map[int64][]byte),
		pending: make(map[int64]bool),
	}
	s.cond = sync.NewCond(&s.mu)
	go s.fetchLoop()
	return s
}

// Read copies the bytes at the current position, fetching the chunk on first
// touch. It reports io.EOF at the end of the file.
//
// Read 复制当前位置的字节，块未缓存时先抓取。文件末尾报告 io.EOF。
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
		idx := s.pos / streamChunkSize
		chunk, ok := s.chunks[idx]
		if ok {
			off := s.pos - idx*streamChunkSize
			n := copy(p, chunk[off:])
			s.pos += int64(n)
			if idx+1 > s.nextSeq {
				s.nextSeq = idx + 1
			}
			s.evictLocked(idx)
			return n, nil
		}
		s.pending[idx] = true
		last := (s.size + streamChunkSize - 1) / streamChunkSize
		for ahead := idx + 1; ahead <= idx+streamReadAhead && ahead < last; ahead++ {
			if _, have := s.chunks[ahead]; !have {
				s.pending[ahead] = true
			}
		}
		s.cond.Broadcast()
		s.cond.Wait()
	}
}

// Seek moves the read position and drops fetch demands that no longer sit
// inside the window around it.
//
// Seek 移动读位置，丢弃已不在新位置窗口内的抓取需求。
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
	idx := abs / streamChunkSize
	for pending := range s.pending {
		if pending < idx-streamKeepBehind || pending > idx+streamReadAhead {
			delete(s.pending, pending)
		}
	}
	if idx > s.nextSeq || idx+streamKeepBehind < s.nextSeq {
		s.nextSeq = idx
	}
	s.evictLocked(idx)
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
	s.pending = nil
	s.cond.Broadcast()
	return nil
}

// evictLocked drops cached chunks outside the window around the active chunk.
// The caller must hold s.mu.
//
// evictLocked 丢弃活动块窗口之外的缓存块。调用方必须持有 s.mu。
func (s *httpRangeStream) evictLocked(active int64) {
	for idx := range s.chunks {
		if idx < active-streamKeepBehind || idx > active+streamReadAhead {
			delete(s.chunks, idx)
		}
	}
}

// pickChunkLocked chooses the next chunk to fetch: the nearest demanded chunk,
// or the sequential prefetch head when nothing is demanded. The caller must
// hold s.mu.
//
// pickChunkLocked 选出下一个要抓取的块：优先取最近的需求块，无需求时取
// 顺序预取的头块。调用方必须持有 s.mu。
func (s *httpRangeStream) pickChunkLocked() (int64, bool) {
	posChunk := s.pos / streamChunkSize
	best := int64(-1)
	bestDist := int64(0)
	for pending := range s.pending {
		dist := pending - posChunk
		if dist < 0 {
			dist = -dist
		}
		if best < 0 || dist < bestDist {
			best = pending
			bestDist = dist
		}
	}
	if best >= 0 {
		delete(s.pending, best)
		return best, true
	}
	last := (s.size + streamChunkSize - 1) / streamChunkSize
	if s.nextSeq < last && s.nextSeq <= posChunk+streamReadAhead && s.nextSeq+streamKeepBehind >= posChunk {
		idx := s.nextSeq
		s.nextSeq++
		return idx, true
	}
	return 0, false
}

// fetchLoop stores fetched chunks until the stream closes.
//
// fetchLoop 持续抓取并保存数据块，直到流被关闭。
func (s *httpRangeStream) fetchLoop() {
	for {
		s.mu.Lock()
		for {
			if s.closed || s.err != nil {
				s.mu.Unlock()
				return
			}
			idx, ok := s.pickChunkLocked()
			if ok {
				s.mu.Unlock()
				data, err := fetchChunk(s.url, idx, s.size)
				s.mu.Lock()
				if err != nil {
					s.err = err
					s.cond.Broadcast()
					s.mu.Unlock()
					return
				}
				if !s.closed && s.chunks != nil {
					s.chunks[idx] = data
				}
				s.cond.Broadcast()
				s.mu.Unlock()
				break
			}
			s.cond.Wait()
		}
	}
}

// fetchChunk downloads one chunk of the file with range requests and retries.
//
// fetchChunk 用范围请求下载文件的一个块并带重试。
func fetchChunk(url string, idx, size int64) ([]byte, error) {
	start := idx * streamChunkSize
	end := min(start+streamChunkSize, size) - 1
	client := &http.Client{Timeout: streamRequestTimeout}
	var lastErr error
	for range streamFetchRetries {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusPartialContent && !(resp.StatusCode == http.StatusOK && start == 0) {
			resp.Body.Close()
			lastErr = fmt.Errorf("stream chunk failed: http %d\n\n流数据块失败: http %d", resp.StatusCode, resp.StatusCode)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, streamChunkSize))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		return data, nil
	}
	return nil, lastErr
}

// bufferedStream wraps a decoded stream and fills sample chunks on a
// background goroutine. Stream serves from the buffer and emits silence while
// the source is starved, so a network stall pauses the sound instead of
// blocking the audio thread and the interface.
//
// bufferedStream 在后台协程里为已解码流填充采样块。Stream 从缓冲取数据，
// 源断流时输出静音——网络停顿只让声音暂停，不阻塞音频线程和界面。
type bufferedStream struct {
	src beep.StreamSeekCloser

	mu      sync.Mutex
	ch      chan [][2]float64
	cur     [][2]float64
	curOff  int
	passed  int
	quit    chan struct{}
	done    chan struct{}
	stopped bool
}

// newBufferedStream starts buffering the given decoded stream and waits
// briefly for the first samples.
//
// newBufferedStream 开始缓冲给定的已解码流，并短暂等待第一批采样。
func newBufferedStream(src beep.StreamSeekCloser) *bufferedStream {
	s := &bufferedStream{src: src}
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
	s.ch = make(chan [][2]float64, 128)
	go s.fill(s.quit, s.done, s.ch)
}

// stopFillLocked stops the fill goroutine and waits for it to exit. The caller
// must hold s.mu.
//
// stopFillLocked 停止填充协程并等待其退出。调用方必须持有 s.mu。
func (s *bufferedStream) stopFillLocked() {
	close(s.quit)
	<-s.done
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
		n, ok := s.src.Stream(buf)
		if n > 0 {
			chunk := make([][2]float64, n)
			copy(chunk, buf[:n])
			select {
			case ch <- chunk:
			case <-quit:
				return
			}
		}
		if !ok {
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
				for i := n; i < len(samples); i++ {
					samples[i] = [2]float64{}
				}
				return len(samples), true
			}
			continue
		}
		take := copy(samples[n:], s.cur[s.curOff:])
		s.curOff += take
		s.passed += take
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

// Seek restarts the buffering at another sample position.
//
// Seek 在另一个采样位置重新开始缓冲。
func (s *bufferedStream) Seek(p int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return fmt.Errorf("stream is closed\n\n流已关闭")
	}
	s.stopFillLocked()
	s.cur = nil
	s.curOff = 0
	if err := s.src.Seek(p); err != nil {
		s.startFillLocked()
		return err
	}
	s.passed = p
	s.startFillLocked()
	s.prerollLocked()
	return nil
}

// Err reports the last decode error of the source.
//
// Err 返回源的最近一次解码错误。
func (s *bufferedStream) Err() error {
	return s.src.Err()
}

// Close stops the fill goroutine and closes the source stream.
//
// Close 停止填充协程并关闭源流。
func (s *bufferedStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	s.stopped = true
	s.stopFillLocked()
	s.cur = nil
	return s.src.Close()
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
		streamer, format, err = mp3.Decode(raw)
	}
	if err != nil {
		raw.Close()
		return nil, beep.Format{}, err
	}
	return newBufferedStream(streamer), format, nil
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
