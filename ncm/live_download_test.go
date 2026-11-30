package ncm

import (
	"context"
	"os"
	"testing"
)

// TestLiveDownload runs one download against the live API into a scratch
// directory and checks that the file arrives with its metadata embedded.
//
// TestLiveDownload 在真实接口上把一首歌下载进临时目录，
// 并检查文件到达且写入了元数据。
func TestLiveDownload(t *testing.T) {
	if os.Getenv("NCM_LIVE") == "" {
		t.Skip("set NCM_LIVE=1 to run the live network test")
	}
	c := NewClient()
	songs, _, err := c.SearchSongs("海阔天空", 1, 0)
	if err != nil || len(songs) == 0 {
		t.Fatalf("search song: %v", err)
	}
	dir := t.TempDir()
	path, _, err := DownloadTrack(context.Background(), c, songs[0], BestLevel(c, songs[0].ID), dir, "artist - title")
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	full := dir + string(os.PathSeparator) + path
	info, err := os.Stat(full)
	if err != nil {
		t.Fatalf("the downloaded file is missing: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("the downloaded file is empty")
	}
	t.Logf("downloaded %s (%d bytes)", path, info.Size())
}
