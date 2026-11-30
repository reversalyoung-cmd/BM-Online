package ncm

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFetchBytesDropsOversizedResponse checks that a response larger than
// MaxCoverBytes is dropped instead of read into memory.
//
// TestFetchBytesDropsOversizedResponse 检查大于 MaxCoverBytes 的响应被丢弃，
// 不读进内存。
func TestFetchBytesDropsOversizedResponse(t *testing.T) {
	small := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer small.Close()
	if got := FetchBytes(small.URL); string(got) != "0123456789" {
		t.Fatalf("small response %q, want the body", got)
	}

	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 64*1024)
		for range MaxCoverBytes/64/1024 + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer big.Close()
	if got := FetchBytes(big.URL); got != nil {
		t.Fatalf("oversized response returned %d bytes, want nil", len(got))
	}
}

// TestQualityLevelsBelowFallsToStandard checks that the fallback order starts
// at the requested level and ends at standard, so a refused stream always has
// a lower level to try.
//
// TestQualityLevelsBelowFallsToStandard 检查回退顺序从请求级别开始、以
// standard 收尾，被拒的串流总有下一级可试。
func TestQualityLevelsBelowFallsToStandard(t *testing.T) {
	levels := QualityLevelsBelow("jymaster")
	if len(levels) == 0 || levels[0] != "jymaster" || levels[len(levels)-1] != "standard" {
		t.Fatalf("the chain from jymaster is %v, want jymaster first and standard last", levels)
	}
	if got := QualityLevelsBelow("nope"); len(got) != 1 || got[0] != "nope" {
		t.Fatalf("an unknown level gives %v, want itself", got)
	}
}

// TestNetEaseHeadersWearsBrowserIdentity checks that every media fetch carries
// the browser identity the master quality hosts demand.
//
// TestNetEaseHeadersWearsBrowserIdentity 检查每次媒体抓取都带母带主机要求的
// 浏览器身份。
func TestNetEaseHeadersWearsBrowserIdentity(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)
	NetEaseHeaders(req)
	if req.Header.Get("User-Agent") == "" || req.Header.Get("Referer") != "https://music.126.net/" {
		t.Fatalf("headers %v, want a user agent and the music referer", req.Header)
	}
}

// TestFetchToFileWritesEveryPart checks that the parallel parts of one
// download reassemble the whole file at their own offsets.
//
// TestFetchToFileWritesEveryPart 检查一次下载的并行分片按各自偏移拼回完整文件。
func TestFetchToFileWritesEveryPart(t *testing.T) {
	payload := make([]byte, 4*64*1024+13)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "song.mp3", time.Unix(0, 0), bytes.NewReader(payload))
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "out.bin")
	if err := FetchToFile(context.Background(), server.URL, path, int64(len(payload))); err != nil {
		t.Fatalf("download: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("the assembled file is %d bytes, want %d", len(got), len(payload))
	}
}
