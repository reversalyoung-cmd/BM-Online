package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeCoverFixture creates a cover file with the given size and an
// artificially old modification time.
//
// writeCoverFixture 创建给定大小和指定旧修改时间的封面文件。
func writeCoverFixture(t *testing.T, dir, name string, size int, age time.Duration) {
	t.Helper()
	data := make([]byte, size)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(dir, name), when, when); err != nil {
		t.Fatal(err)
	}
}

// TestTrimCoverCacheEvictsOldest checks that the trim keeps the newest covers
// inside the size limit and deletes the least recently used ones first.
//
// TestTrimCoverCacheEvictsOldest 检查清理在大小上限内保留最新的封面，
// 并最先删除最久未使用的封面。
func TestTrimCoverCacheEvictsOldest(t *testing.T) {
	dir := t.TempDir()
	writeCoverFixture(t, dir, "old.jpg", 400*1024, 3*time.Hour)
	writeCoverFixture(t, dir, "mid.jpg", 400*1024, 2*time.Hour)
	writeCoverFixture(t, dir, "new.jpg", 400*1024, 1*time.Hour)

	trimCoverCache(dir, 1)

	if _, err := os.Stat(filepath.Join(dir, "old.jpg")); !os.IsNotExist(err) {
		t.Error("oldest cover survived the trim")
	}
	if _, err := os.Stat(filepath.Join(dir, "mid.jpg")); err != nil {
		t.Error("middle cover was deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "new.jpg")); err != nil {
		t.Error("newest cover was deleted")
	}
}

// TestTrimCoverCacheDisabled checks that a non-positive limit deletes nothing.
//
// TestTrimCoverCacheDisabled 检查非正数上限不删除任何文件。
func TestTrimCoverCacheDisabled(t *testing.T) {
	dir := t.TempDir()
	writeCoverFixture(t, dir, "keep.jpg", 400*1024, time.Hour)
	trimCoverCache(dir, 0)
	if _, err := os.Stat(filepath.Join(dir, "keep.jpg")); err != nil {
		t.Error("disabled trim deleted a cover")
	}
}

// TestCleanupOrphans checks that index files of playlists outside the account
// structure are deleted while the account, daily and radar files survive.
//
// TestCleanupOrphans 检查账号结构之外的歌单索引文件被删除，
// 账号、每日推荐与雷达的文件保留。
func TestCleanupOrphans(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	GlobalConfig.Online.RadarPlaylistID = 42
	defer func() { GlobalConfig = old }()

	ix := &onlineIndex{
		dir:        t.TempDir(),
		playlists:  []idxPlaylist{{id: 1001}, {id: 1002}},
		standalone: map[int64]*idxPlaylist{7: {}},
	}
	for _, name := range []string{"p_1001.txt", "p_1002.txt", "p_7.txt", "p_42.txt", "p_9999.txt", "user.txt", "daily.txt", "boot_id"} {
		if err := os.WriteFile(filepath.Join(ix.dir, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(ix.dir, "cover"), 0755); err != nil {
		t.Fatal(err)
	}

	ix.CleanupOrphans()

	if _, err := os.Stat(filepath.Join(ix.dir, "p_9999.txt")); !os.IsNotExist(err) {
		t.Error("orphan playlist file survived the cleanup")
	}
	for _, name := range []string{"p_1001.txt", "p_1002.txt", "p_7.txt", "p_42.txt", "user.txt", "daily.txt", "boot_id"} {
		if _, err := os.Stat(filepath.Join(ix.dir, name)); err != nil {
			t.Errorf("kept file %s was deleted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(ix.dir, "cover")); err != nil {
		t.Error("cover directory was deleted")
	}
}

// TestCleanupOrphansSkipsWithoutAccount checks that no account list means no
// deletion at all.
//
// TestCleanupOrphansSkipsWithoutAccount 检查没有账号列表时不做任何删除。
func TestCleanupOrphansSkipsWithoutAccount(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	ix := &onlineIndex{dir: t.TempDir(), standalone: map[int64]*idxPlaylist{}}
	if err := os.WriteFile(filepath.Join(ix.dir, "p_9999.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	ix.CleanupOrphans()

	if _, err := os.Stat(filepath.Join(ix.dir, "p_9999.txt")); err != nil {
		t.Error("cleanup ran without an account list")
	}
}
