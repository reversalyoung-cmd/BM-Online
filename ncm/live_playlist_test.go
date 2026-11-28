package ncm

import (
	"os"
	"slices"
	"testing"
)

// TestLivePlaylistEdit runs one playlist edit cycle against the live API: it
// creates a private scratch playlist, renames it, adds and removes one song and
// deletes the playlist again.
//
// TestLivePlaylistEdit 在真实接口上跑一遍歌单编辑流程：新建隐私临时歌单，
// 改名，加入并移除一首歌，最后删除歌单。
func TestLivePlaylistEdit(t *testing.T) {
	if os.Getenv("NCM_LIVE") == "" {
		t.Skip("set NCM_LIVE=1 to run the live network test")
	}
	c := NewClient()
	if !c.LoggedIn() {
		t.Skip("login required")
	}
	id, err := c.PlaylistCreate("bm-online 临时歌单", true)
	if err != nil {
		t.Fatalf("create playlist: %v", err)
	}
	defer func() {
		if err := c.PlaylistDelete(id); err != nil {
			t.Errorf("delete playlist: %v", err)
		}
	}()
	if err := c.PlaylistRename(id, "bm-online 临时歌单 2"); err != nil {
		t.Fatalf("rename playlist: %v", err)
	}
	songs, _, err := c.SearchSongs("海阔天空", 1, 0)
	if err != nil || len(songs) == 0 {
		t.Fatalf("search song: %v", err)
	}
	songID := songs[0].ID
	if err := c.PlaylistTracksAdd(id, []int64{songID}); err != nil {
		t.Fatalf("add track: %v", err)
	}
	_, ids, err := c.PlaylistDetail(id)
	if err != nil {
		t.Fatalf("playlist detail: %v", err)
	}
	if !playlistHasTrack(ids, songID) {
		t.Fatal("the added song is missing from the playlist")
	}
	if err := c.PlaylistTracksRemove(id, []int64{songID}); err != nil {
		t.Fatalf("remove track: %v", err)
	}
	_, ids, err = c.PlaylistDetail(id)
	if err != nil {
		t.Fatalf("playlist detail: %v", err)
	}
	if playlistHasTrack(ids, songID) {
		t.Fatal("the removed song is still in the playlist")
	}
}

// TestLivePlaylistSubscribe subscribes to one public playlist and unsubscribes
// from it again against the live API. It skips a playlist the account has
// already collected so the run never drops an existing subscription.
//
// TestLivePlaylistSubscribe 在真实接口上收藏一个公开歌单，再取消收藏。
// 如果账号已收藏该歌单则跳过，避免误删已有收藏。
func TestLivePlaylistSubscribe(t *testing.T) {
	if os.Getenv("NCM_LIVE") == "" {
		t.Skip("set NCM_LIVE=1 to run the live network test")
	}
	c := NewClient()
	if !c.LoggedIn() {
		t.Skip("login required")
	}
	playlists, _, err := c.SearchPlaylists("官方", 10, 0)
	if err != nil || len(playlists) == 0 {
		t.Fatalf("search playlist: %v", err)
	}
	mine, err := c.UserPlaylists()
	if err != nil {
		t.Fatalf("user playlists: %v", err)
	}
	target := playlists[0].ID
	for _, pl := range mine {
		if pl.ID == target {
			t.Skip("the playlist is already in the account collection")
		}
	}
	if err := c.PlaylistSubscribe(target, true); err != nil {
		t.Fatalf("subscribe playlist: %v", err)
	}
	if err := c.PlaylistSubscribe(target, false); err != nil {
		t.Fatalf("unsubscribe playlist: %v", err)
	}
}

// playlistHasTrack reports whether one song id is inside an ordered track id
// list.
//
// playlistHasTrack 判断一首歌的 ID 是否在有序曲目 ID 列表里。
func playlistHasTrack(ids []int64, target int64) bool {
	return slices.Contains(ids, target)
}
