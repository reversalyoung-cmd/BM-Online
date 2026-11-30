package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopxl/beep/v2"
)

// buildPatternFile returns deterministic bytes where every offset maps to one
// byte value, so a wrong range shows up immediately.
//
// buildPatternFile 返回确定性字节，每个偏移对应一个字节值，
// 范围取错会立刻暴露。
func buildPatternFile(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 251)
	}
	return data
}

// patternServer serves the pattern file and counts range requests.
//
// patternServer 提供模式文件并统计范围请求数。
func patternServer(t *testing.T, data []byte) (*httptest.Server, *int) {
	t.Helper()
	requests := 0
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		http.ServeContent(w, r, "song.mp3", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

// TestHTTPRangeStreamReadsAndSeeks checks that the range stream reproduces the
// remote file through chunked reads and after arbitrary seeks.
//
// TestHTTPRangeStreamReadsAndSeeks 检查范围流经分块读取和任意跳转后
// 能完整还原远程文件。
func TestHTTPRangeStreamReadsAndSeeks(t *testing.T) {
	data := buildPatternFile(streamChunkSize*3 + 1234)
	server, _ := patternServer(t, data)

	s := newHTTPRangeStream(server.URL, int64(len(data)), false, nil)
	defer s.Close()

	all, err := readStreamAll(s, len(data))
	if err != nil {
		t.Fatalf("read all: %v", err)
	}
	if !bytes.Equal(all, data) {
		t.Fatal("sequential read mismatch")
	}

	if _, err := s.Seek(0, 0); err != nil {
		t.Fatalf("seek start: %v", err)
	}
	head := make([]byte, 100)
	if _, err := s.Read(head); err != nil {
		t.Fatalf("read head: %v", err)
	}
	if !bytes.Equal(head, data[:100]) {
		t.Fatal("head mismatch after rewind")
	}

	if _, err := s.Seek(-50, 2); err != nil {
		t.Fatalf("seek end: %v", err)
	}
	tail := make([]byte, 50)
	if _, err := s.Read(tail); err != nil {
		t.Fatalf("read tail: %v", err)
	}
	if !bytes.Equal(tail, data[len(data)-50:]) {
		t.Fatal("tail mismatch")
	}

	if _, err := s.Seek(streamChunkSize*2+7, 0); err != nil {
		t.Fatalf("seek middle: %v", err)
	}
	mid := make([]byte, 4096)
	if _, err := s.Read(mid); err != nil {
		t.Fatalf("read middle: %v", err)
	}
	if !bytes.Equal(mid, data[streamChunkSize*2+7:streamChunkSize*2+7+4096]) {
		t.Fatal("middle mismatch after seek")
	}
}

// readStreamAll drains a reader and reports the bytes.
//
// readStreamAll 排干一个读取方并返回字节。
func readStreamAll(s *httpRangeStream, size int) ([]byte, error) {
	out := make([]byte, 0, size)
	buf := make([]byte, 32*1024)
	for len(out) < size {
		n, err := s.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}
	return out, nil
}

// TestCloseDuringStore checks that bytes arriving after the stream closed are
// dropped instead of crashing on the released chunk map.
//
// TestCloseDuringStore 检查流关闭后到达的字节被丢弃，
// 不会因写入已释放的块缓存而崩溃。
func TestCloseDuringStore(t *testing.T) {
	s := newHTTPRangeStream("http://127.0.0.1:0", streamChunkSize*4, true, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1000 {
			s.mu.Lock()
			s.storeLocked(0, make([]byte, 1024))
			s.mu.Unlock()
		}
	}()
	time.Sleep(time.Millisecond)
	s.Close()
	<-done
}

// TestHTTPRangeStreamFetchesInParallel checks that several points of one
// song buffer at the same time: the served requests overlap instead of
// following each other.
//
// TestHTTPRangeStreamFetchesInParallel 检查同一首歌的多个位置同时缓冲：
// 服务端看到的请求相互重叠，而不是串行相接。
func TestHTTPRangeStreamFetchesInParallel(t *testing.T) {
	data := buildPatternFile(streamChunkSize*8 + 7)
	var mu sync.Mutex
	live, peak := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		live++
		peak = max(peak, live)
		mu.Unlock()
		time.Sleep(60 * time.Millisecond)
		http.ServeContent(w, r, "song.mp3", time.Time{}, bytes.NewReader(data))
		mu.Lock()
		live--
		mu.Unlock()
	}))
	defer server.Close()

	s := newHTTPRangeStream(server.URL, int64(len(data)), false, nil)
	defer s.Close()

	done := make(chan []byte, 1)
	go func() {
		out, err := readStreamAll(s, len(data))
		if err != nil {
			done <- nil
			return
		}
		done <- out
	}()

	select {
	case out := <-done:
		if out == nil {
			t.Fatal("read failed")
		}
		if !bytes.Equal(out, data) {
			t.Fatal("parallel read mismatch")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("parallel read timed out")
	}
	mu.Lock()
	got := peak
	mu.Unlock()
	if got < 2 {
		t.Fatalf("peak %d concurrent requests, want at least 2", got)
	}
}

// TestUpcomingYieldsToPlaying checks that an upcoming stream pauses its
// fetches while a playing stream reports a thin buffer.
//
// TestUpcomingYieldsToPlaying 检查正在播的流报告缓冲不足时预取流暂停抓取。
func TestUpcomingYieldsToPlaying(t *testing.T) {
	playbackBandwidth.setThin(1)
	defer playbackBandwidth.setThin(-1)

	s := &httpRangeStream{cancels: make(map[int]context.CancelFunc)}
	done := make(chan struct{})
	go func() {
		s.waitBandwidth(0)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("upstream wait returned while the buffer was thin")
	case <-time.After(300 * time.Millisecond):
	}
	playbackBandwidth.setThin(-1)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream wait did not resume after the buffer recovered")
	}
}

// TestFinishedPlayingStreamReleasesBandwidth checks that a playing stream
// that read to its end stops holding the bandwidth gate, so an upcoming
// stream fetches at once instead of waiting for a release that only the
// handoff of the next song could give.
//
// TestFinishedPlayingStreamReleasesBandwidth 检查读到文件尾的正在播的流不再占住
// 带宽闸，预取流因此立刻抓取，而不必等只有下一首交接才能给出的释放。
func TestFinishedPlayingStreamReleasesBandwidth(t *testing.T) {
	data := buildPatternFile(streamChunkSize * 3)
	server, _ := patternServer(t, data)

	playing := newHTTPRangeStream(server.URL, int64(len(data)), false, nil)
	defer playing.Close()
	if _, err := readStreamAll(playing, len(data)); err != nil {
		t.Fatalf("playing read: %v", err)
	}
	if playbackBandwidth.thinNow() {
		t.Fatal("finished playing stream still holds the bandwidth gate")
	}

	upcoming := newHTTPRangeStream(server.URL, int64(len(data)), true, nil)
	defer upcoming.Close()
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		_, err := upcoming.Read(buf)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("upcoming read: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("upcoming read blocked on a finished playing stream")
	}
}

// stubStreamer is a sample source with a fixed pattern for the buffered
// stream tests.
//
// stubStreamer 是缓冲层测试用的固定模式采样源。
type stubStreamer struct {
	mu   sync.Mutex
	pos  int
	len  int
	fail bool
}

func (s *stubStreamer) Stream(samples [][2]float64) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return 0, false
	}
	n := 0
	for i := range samples {
		if s.pos+n >= s.len {
			break
		}
		value := float64(s.pos + n + 1)
		samples[i] = [2]float64{value, value}
		n++
	}
	s.pos += n
	return n, s.pos < s.len
}

func (s *stubStreamer) Err() error    { return nil }
func (s *stubStreamer) Len() int      { return s.len }
func (s *stubStreamer) Position() int { s.mu.Lock(); defer s.mu.Unlock(); return s.pos }
func (s *stubStreamer) Seek(p int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pos = p
	return nil
}
func (s *stubStreamer) Close() error { return nil }

// TestBufferedStreamPlaysThrough checks that the buffered stream forwards
// every sample in order and reports the end of the source.
//
// TestBufferedStreamPlaysThrough 检查缓冲层按序转发全部采样并报告源结束。
func TestBufferedStreamPlaysThrough(t *testing.T) {
	src := &stubStreamer{len: 10000}
	s := newBufferedStream(src, beep.SampleRate(44100), false)
	defer s.Close()

	got := make([][2]float64, 0, 10000)
	buf := make([][2]float64, 777)
	for {
		n, ok := s.Stream(buf)
		for _, sample := range buf[:n] {
			if sample[0] != 0 {
				got = append(got, sample)
			}
		}
		if !ok {
			break
		}
		if len(got) > 20000 {
			t.Fatal("stream never ends")
		}
	}
	if len(got) != 10000 {
		t.Fatalf("played %d samples, want 10000", len(got))
	}
	for i, sample := range got {
		if sample[0] != float64(i+1) {
			t.Fatalf("sample %d out of order", i)
		}
	}
	if s.Position() > 10000 {
		t.Fatalf("position %d beyond the source length", s.Position())
	}
}

// TestBufferedStreamSeek checks that a seek restarts the fill at the new
// sample position.
//
// TestBufferedStreamSeek 检查跳转后从新采样位置重新填充。
func TestBufferedStreamSeek(t *testing.T) {
	src := &stubStreamer{len: 10000}
	s := newBufferedStream(src, beep.SampleRate(44100), false)
	defer s.Close()

	buf := make([][2]float64, 10)
	s.Stream(buf)
	if err := s.Seek(500); err != nil {
		t.Fatalf("seek: %v", err)
	}
	if s.Position() != 500 {
		t.Fatalf("position %d, want 500", s.Position())
	}
	// The reposition lands without a preroll wait, so the first pulls may be
	// silence while the fill goroutine restarts.
	deadline := time.Now().Add(2 * time.Second)
	for {
		n, ok := s.Stream(buf)
		if n > 0 && buf[0][0] == 501 {
			break
		}
		if !ok {
			t.Fatal("stream reported end after seek")
		}
		if time.Now().After(deadline) {
			t.Fatal("no data after seek")
		}
		time.Sleep(time.Millisecond)
	}
}

// stalledSource is a decoded stream whose Stream call blocks until Close
// unblocks it, so a buffered stream can be held mid fill the way a dead
// network holds it.
//
// stalledSource 是一个 Stream 调用阻塞到 Close 才返回的解码流，
// 用于像断网那样把缓冲流卡在填充中。
type stalledSource struct {
	release chan struct{}
	once    sync.Once
}

func (s *stalledSource) Stream(samples [][2]float64) (int, bool) {
	<-s.release
	return 0, false
}

func (s *stalledSource) Err() error {
	return nil
}

func (s *stalledSource) Len() int {
	return 1000
}

func (s *stalledSource) Position() int {
	return 0
}

func (s *stalledSource) Seek(p int) error {
	return nil
}

func (s *stalledSource) Close() error {
	s.once.Do(func() { close(s.release) })
	return nil
}

// chunkReader hands out fixed size chunks so read progress is predictable,
// and fails after a chosen number of them.
//
// chunkReader 按固定大小发块，读取进度可预测，到选定的块数后失败。
type chunkReader struct {
	chunk     int
	failAfter int
	served    int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.failAfter > 0 && r.served >= r.failAfter {
		return 0, errors.New("source failed")
	}
	if r.chunk <= 0 {
		return 0, nil
	}
	n := min(r.chunk, len(p))
	for i := range n {
		p[i] = byte(i)
	}
	r.served++
	return n, nil
}

// TestReadStalledProgressAndErrors checks that the stall reader fills the
// buffer, keeps the bytes it already read when the source fails, and reports
// a read that returned nothing at all.
//
// TestReadStalledProgressAndErrors 检查停顿读取器会填满缓冲区，源失败时保留
// 已读到的字节，并上报一次什么都没读到的读取。
func TestReadStalledProgressAndErrors(t *testing.T) {
	buf := make([]byte, 8)
	reader := newStallReader(&chunkReader{chunk: 3})
	n, err := reader.next(buf, streamStallTimeout)
	reader.close()
	if err != nil || n != len(buf) {
		t.Fatalf("fill: got %d %v, want %d nil", n, err, len(buf))
	}

	buf = make([]byte, 8)
	reader = newStallReader(&chunkReader{chunk: 3, failAfter: 2})
	n, err = reader.next(buf, streamStallTimeout)
	reader.close()
	if err == nil || n != 6 {
		t.Fatalf("partial: got %d %v, want 6 with an error", n, err)
	}

	buf = make([]byte, 8)
	reader = newStallReader(&chunkReader{})
	n, err = reader.next(buf, streamStallTimeout)
	reader.close()
	if err == nil || n != 0 {
		t.Fatalf("empty read: got %d %v, want 0 with an error", n, err)
	}
}

// TestBufferedStreamCloseAfterStalledSeek checks that stopping a stream whose
// fill goroutine is stuck behind a seek survives: the seek times out and hands
// the work to a reaper, and the close must not close the quit channel the seek
// already took away.
//
// TestBufferedStreamCloseAfterStalledSeek 检查填充协程被跳转卡住时停止流能
// 存活：跳转超时后交给收割协程，关闭不得关闭已被跳转拿走的 quit 通道。
func TestBufferedStreamCloseAfterStalledSeek(t *testing.T) {
	src := &stalledSource{release: make(chan struct{})}
	s := newBufferedStream(src, beep.SampleRate(44100), false)
	if err := s.Seek(10); err != nil {
		t.Fatalf("seek: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestStallEpisodeReportsOnce checks that one wait episode of the playing
// stream reports once and the next byte ends it, so a stutter never stacks
// notifications and a healthy buffer never speaks at all.
//
// TestStallEpisodeReportsOnce 检查播放串流的一个等待回合只报告一次，
// 下一个字节结束回合，卡顿不堆叠通知，健康缓冲从不发声。
func TestStallEpisodeReportsOnce(t *testing.T) {
	old := notifySendAvailable
	notifySendAvailable = false
	t.Cleanup(func() { notifySendAvailable = old })

	s := &httpRangeStream{}
	if !s.noteStall() {
		t.Fatal("the first stall of an episode did not report")
	}
	if s.noteStall() {
		t.Fatal("the same episode reported twice")
	}
	s.stallSince.Store(0)
	if !s.noteStall() {
		t.Fatal("a new episode did not report")
	}
}

// TestOnCachedFiresOnce checks that the cache completion hook of one song
// fires once when the cached bytes reach the end of the song, so the next
// song prepares early and a second completion never double triggers.
//
// TestOnCachedFiresOnce 检查一首歌的缓存完成钩子在缓存字节抵达歌尾时只触发一次，
// 下一首提前准备，二次完成不重复触发。
func TestOnCachedFiresOnce(t *testing.T) {
	payload := make([]byte, 4*streamChunkSize+7)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "song.mp3", time.Unix(0, 0), bytes.NewReader(payload))
	}))
	defer server.Close()

	var fired atomic.Int32
	s := newHTTPRangeStream(server.URL, int64(len(payload)), true, func() { fired.Add(1) })
	deadline := time.Now().Add(2 * time.Second)
	for fired.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	s.Close()
	if fired.Load() != 1 {
		t.Fatalf("the hook fired %d times, want 1", fired.Load())
	}
}

// TestStallGraceSuppressesBriefGaps checks that a gap that closes inside the
// grace period never reaches the desktop and one that stays open does.
//
// TestStallGraceSuppressesBriefGaps 检查宽限期内闭合的缺口不到桌面，
// 持续的缺口才报告。
func TestStallGraceSuppressesBriefGaps(t *testing.T) {
	old := notifySendAvailable
	notifySendAvailable = false
	t.Cleanup(func() { notifySendAvailable = old })

	s := &httpRangeStream{}
	s.noteStall()
	s.stallSince.Store(0)
	if s.notifyStallIfStillWaiting() {
		t.Fatal("a gap that closed inside the grace reported anyway")
	}
	s.noteStall()
	if !s.notifyStallIfStillWaiting() {
		t.Fatal("a gap still open at the end of the grace stayed silent")
	}
}

// fakeSeekSrc is an in-memory seekable stream whose samples carry their own
// position, so a test reads where the stream really restarted.
//
// fakeSeekSrc 是内存里的可跳转流，采样携带自身位置，测试因此能读出流真正
// 从哪里重启。
type fakeSeekSrc struct {
	mu    sync.Mutex
	pos   int
	size  int
	delay time.Duration
}

func (f *fakeSeekSrc) Stream(samples [][2]float64) (int, bool) {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for n < len(samples) && f.pos+n < f.size {
		samples[n] = [2]float64{float64(f.pos + n), float64(f.pos + n)}
		n++
	}
	f.pos += n
	if n == 0 {
		return 0, false
	}
	return n, true
}

func (f *fakeSeekSrc) Err() error    { return nil }
func (f *fakeSeekSrc) Len() int      { return f.size }
func (f *fakeSeekSrc) Position() int { f.mu.Lock(); defer f.mu.Unlock(); return f.pos }

func (f *fakeSeekSrc) Seek(p int) error {
	f.mu.Lock()
	f.pos = p
	f.mu.Unlock()
	return nil
}

func (f *fakeSeekSrc) Close() error { return nil }

// TestBufferedStreamSeekBurstLastWins checks that a burst of seeks settles at
// the last requested position with one fill running: the first sample the
// stream plays carries that position, so no stale round ever wins.
//
// TestBufferedStreamSeekBurstLastWins 检查一阵跳转后流停在最后请求的位置且
// 只有一个填充在跑：流播出的第一个采样携带该位置，旧的一轮永远不会胜出。
func TestBufferedStreamSeekBurstLastWins(t *testing.T) {
	src := &fakeSeekSrc{size: 200000}
	s := newBufferedStream(src, 44100, false)
	defer s.Close()
	for i := 1; i <= 20; i++ {
		if err := s.Seek(i * 137); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Seek(50000); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	first := 0.0
	found := false
	for time.Now().Before(deadline) && !found {
		buf := make([][2]float64, 256)
		n, _ := s.Stream(buf)
		for i := range n {
			if buf[i][0] != 0 {
				first = buf[i][0]
				found = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatal("the stream stayed silent after the seek burst")
	}
	if first != 50000 {
		t.Fatalf("the first played sample is %v, want 50000 (the last seek position)", first)
	}
}

// TestBufferedStreamSeekNeverBlocks checks that a seek returns at once even
// while the fill goroutine is stuck inside a slow source read, so the seek
// keys stay instant on a dead network.
//
// TestBufferedStreamSeekNeverBlocks 检查填充协程卡在慢源读取里时跳转也立即
// 返回，网络断开时跳转键依旧瞬时。
func TestBufferedStreamSeekNeverBlocks(t *testing.T) {
	src := &fakeSeekSrc{size: 100000, delay: 200 * time.Millisecond}
	s := newBufferedStream(src, 44100, false)
	defer s.Close()
	start := time.Now()
	if err := s.Seek(12345); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("the seek blocked for %v", elapsed)
	}
}

// TestStoreLockedDropsGapWrites checks that a write starting past the end of
// a missing chunk never zero fills the hole: the chunk stays incomplete so
// the fetcher refetches it, and the decoder never reads a garbage chunk that
// reports complete. A contiguous refill still completes the chunk.
//
// TestStoreLockedDropsGapWrites 检查从缺失块中间开始的写入永不补零填洞：
// 块保持未完成，抓取器重抓，解码器永远读不到报告完成的垃圾块。
// 从块首的连续重填仍能完成该块。
func TestStoreLockedDropsGapWrites(t *testing.T) {
	s := &httpRangeStream{chunks: make(map[int64][]byte), size: 4 * streamChunkSize}
	s.cond = sync.NewCond(&s.mu)
	s.storeLocked(streamChunkSize/2, make([]byte, streamChunkSize/2))
	if s.chunkDoneLocked(0) {
		t.Fatal("a gap write completed the chunk with a zero padded hole")
	}
	s.storeLocked(0, make([]byte, streamChunkSize))
	if !s.chunkDoneLocked(0) {
		t.Fatal("a contiguous refill did not complete the chunk")
	}
}

// failSeekSrc is an in-memory stream whose Seek always fails, standing in for
// a decoder that rejects a boundary position.
//
// failSeekSrc 是 Seek 总是失败的内存流，代表拒绝边界位置的解码器。
type failSeekSrc struct {
	fakeSeekSrc
}

func (f *failSeekSrc) Seek(int) error { return errors.New("seek rejected") }

// TestBufferedStreamSeekFailureKeepsPlaying checks that a rejected seek never
// silences the stream forever: the fill restarts on the source's current
// position and samples keep flowing, so the song plays on and a later seek can
// try again.
//
// TestBufferedStreamSeekFailureKeepsPlaying 检查被拒绝的跳转永不把流永久
// 静音：填充在源当前位置重启，采样继续流动，歌曲继续播，之后的跳转仍可重试。
func TestBufferedStreamSeekFailureKeepsPlaying(t *testing.T) {
	src := &failSeekSrc{fakeSeekSrc{size: 400000}}
	s := newBufferedStream(src, 44100, false)
	defer s.Close()
	if err := s.Seek(1234); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		buf := make([][2]float64, 256)
		n, _ := s.Stream(buf)
		for i := range n {
			if buf[i][0] != 0 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the stream stayed silent after a rejected seek")
}
