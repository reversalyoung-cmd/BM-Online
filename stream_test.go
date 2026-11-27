package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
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

	s := newHTTPRangeStream(server.URL, int64(len(data)), false)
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
	s := newHTTPRangeStream("http://127.0.0.1:0", streamChunkSize*4, true)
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

	s := newHTTPRangeStream(server.URL, int64(len(data)), false)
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
	s := newBufferedStream(src, beep.SampleRate(44100))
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
	s := newBufferedStream(src, beep.SampleRate(44100))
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
