package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestIndexUserFileKeepsOwnership checks that the account list round trips the
// ownership column and that a file without the column marks every playlist
// owned.
//
// TestIndexUserFileKeepsOwnership 检查账号列表往返保留归属列，
// 缺列的旧文件把每个歌单记为可修改。
func TestIndexUserFileKeepsOwnership(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ix := newOnlineIndex()
	ix.userName = "u"
	ix.userID = 7
	ix.playlists = []idxPlaylist{
		{id: 1, name: "own", count: 2, owned: true},
		{id: 2, name: "sub", count: 3, owned: false},
	}
	ix.byID = map[int64]int{1: 0, 2: 1}
	ix.saveUser()

	reloaded := newOnlineIndex()
	if len(reloaded.playlists) != 2 {
		t.Fatalf("reloaded %d playlists, want 2", len(reloaded.playlists))
	}
	if !reloaded.playlists[0].owned || reloaded.playlists[1].owned {
		t.Fatalf("ownership did not round trip: %+v", reloaded.playlists)
	}

	path := filepath.Join(newOnlineIndex().dir, indexUserFile)
	if err := os.WriteFile(path, []byte("u\t7\n1\town\t2\n2\tsub\t3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	oldFormat := newOnlineIndex()
	for _, pl := range oldFormat.playlists {
		if !pl.owned {
			t.Fatalf("an old format row is not owned: %+v", pl)
		}
	}
}
