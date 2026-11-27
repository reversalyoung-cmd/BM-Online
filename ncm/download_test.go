package ncm

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
