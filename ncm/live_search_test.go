package ncm

import (
	"os"
	"testing"
)

func TestLiveSearch(t *testing.T) {
	if os.Getenv("NCM_LIVE") == "" {
		t.Skip("set NCM_LIVE=1 to run the live network test")
	}
	c := NewClient()
	for _, limit := range []int{300} {
		songs, total, err := c.SearchSongs("海阔天空", limit, 0)
		t.Logf("songs limit=%d n=%d total=%d err=%v", limit, len(songs), total, err)
		if len(songs) > 0 {
			t.Logf("first=%s - %s", songs[0].Artists, songs[0].Name)
		}
	}
	lyrics, total, err := c.SearchLyrics("海阔天空", 30, 0)
	t.Logf("lyrics n=%d total=%d err=%v", len(lyrics), total, err)
	albums, total, err := c.SearchAlbums("海阔天空", 30, 0)
	t.Logf("albums n=%d total=%d err=%v", len(albums), total, err)
}
