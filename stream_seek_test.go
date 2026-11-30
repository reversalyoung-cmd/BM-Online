package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// rateLimitedFile serves one response body at a fixed byte rate, so a test
// sees the transfer cost a slow link pays.
//
// rateLimitedFile 以固定字节速率提供响应体，测试因此看到慢链路付出的传输代价。
type rateLimitedFile struct {
	reader *bytes.Reader
	rate   int64
}

func (f *rateLimitedFile) Read(p []byte) (int, error) {
	n, err := f.reader.Read(p)
	if n > 0 {
		time.Sleep(time.Duration(int64(n) * int64(time.Second) / f.rate))
	}
	return n, err
}

func (f *rateLimitedFile) Seek(off int64, whence int) (int64, error) {
	return f.reader.Seek(off, whence)
}

// rateLimitedServer serves the payload with range support at the given byte
// rate per response.
//
// rateLimitedServer 以给定单响应字节速率提供带范围支持的数据。
func rateLimitedServer(payload []byte, rate int64) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := &rateLimitedFile{reader: bytes.NewReader(payload), rate: rate}
		http.ServeContent(w, r, "song.flac", time.Unix(0, 0), file)
	}))
}

// TestRangeStreamSeekServesTargetFirst checks that a seek to a far position
// in an unplayed file delivers its first byte from the target area: the
// fetchers split the read-ahead window around the read position, so a seek
// never waits for a segment head far behind it. The payload holds forty
// chunks at a slow link rate and the seek lands in the middle of the third
// quarter, where the old file-wide split had to stream five chunks from its
// segment head first.
//
// TestRangeStreamSeekServesTargetFirst 检查跳到未播放文件的远处时首字节来自
// 目标附近：抓取器围绕读位置切分预读窗口，seek 不再等远在后面的段头。
// 数据四十个块，链路速率较低，跳转落在第三个四分区的中间，旧的整文件切分
// 要先从段头传五个块。
func TestRangeStreamSeekServesTargetFirst(t *testing.T) {
	const chunks = 40
	payload := make([]byte, chunks*streamChunkSize)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	server := rateLimitedServer(payload, 600*1024)
	defer server.Close()

	s := newHTTPRangeStream(server.URL, int64(len(payload)), false, nil)
	defer s.Close()
	buf := make([]byte, streamReadBlock)
	if _, err := s.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}

	off := int64(25) * streamChunkSize
	start := time.Now()
	if _, err := s.Seek(off, io.SeekStart); err != nil {
		t.Fatalf("seek: %v", err)
	}
	n, err := s.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("read after seek: %d bytes, %v", n, err)
	}
	waited := time.Since(start)
	if waited > 1500*time.Millisecond {
		t.Fatalf("the first byte after the seek waited %v, want under 1.5s", waited)
	}
	got := s.pos
	if got < off || got > off+int64(streamReadBlock) {
		t.Fatalf("the read position is %d after the seek, want it near %d", got, off)
	}
}

// TestRangeStreamSeekBurstStaysMatched checks that ten seeks to new positions
// each start serving from their own target, so a held key does not stack
// transfers of old targets.
//
// TestRangeStreamSeekBurstStaysMatched 检查连续十次跳转各自从目标位置开始供数，
// 长按按键不会堆起旧目标的传输。
func TestRangeStreamSeekBurstStaysMatched(t *testing.T) {
	payload := make([]byte, 40*streamChunkSize)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	server := rateLimitedServer(payload, 600*1024)
	defer server.Close()

	s := newHTTPRangeStream(server.URL, int64(len(payload)), false, nil)
	defer s.Close()
	buf := make([]byte, streamReadBlock)
	if _, err := s.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}

	start := time.Now()
	for i := range 10 {
		off := int64(20+i) * streamChunkSize
		if _, err := s.Seek(off, io.SeekStart); err != nil {
			t.Fatalf("seek %d: %v", i, err)
		}
		if _, err := s.Read(buf); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	if waited := time.Since(start); waited > 4*time.Second {
		t.Fatalf("ten seeks took %v, want under 4s", waited)
	}
}
