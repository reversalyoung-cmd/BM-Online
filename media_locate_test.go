package main

import (
	"os"
	"path/filepath"
	"testing"

	"bm-online/ncm"
)

// TestLocateSongAlwaysTempRow checks that a song with a recorded tree level
// still lands on one temporary root row: tracking the playlist it came from
// costs a network wait, so the locate never walks the tree.
//
// TestLocateSongAlwaysTempRow 检查有树层记录的歌也落在根层临时行上：
// 追查它来自哪个歌单要等网络，定位因此永不走树。
func TestLocateSongAlwaysTempRow(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	pl := media.index.storeTracks(dailyPlaylistID, "daily", []ncm.SongItem{
		{ID: 6, Name: "other", Artists: "bb"},
		{ID: 7, Name: "hit", Artists: "aa"},
	})
	track := pl.tracks[1]
	RememberSongSource(track.path, songSource{PlaylistID: dailyPlaylistID})

	media.locateSong(track.path)

	if !media.editMode {
		t.Fatal("the locate did not open the edit mode")
	}
	if len(media.levels) != 1 {
		t.Fatalf("the locate kept %d levels, want the root alone", len(media.levels))
	}
	root := media.levels[0]
	entry, ok := entryAtCursor(&root)
	if !ok || entry.kind != mediaEntrySong || entry.track.path != track.path {
		t.Fatalf("the cursor sits on %v, want the temporary row", entry)
	}
	if !media.editSel[editMarkKey(root, entry)] {
		t.Fatal("the temporary row lost its selection mark")
	}
	if len(media.editClip.entries) != 1 || media.editClip.entries[0].track.path != track.path {
		t.Fatalf("the clipboard holds %v, want the temporary row", media.editClip.entries)
	}
	if media.editClip.cut {
		t.Fatal("the clipboard holds a cut, want a copy")
	}
}

// TestLocateSongParksOnLiked checks that the cursor lands on My Liked Music
// while the clipboard already holds the temporary row, so one paste key
// saves the song.
//
// TestLocateSongParksOnLiked 检查光标落在「我喜欢的音乐」上，剪贴板里已装着
// 临时行，按一次粘贴键即可把歌收藏进去。
func TestLocateSongParksOnLiked(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.index.mu.Lock()
	media.index.playlists = []idxPlaylist{{id: 100, name: "我喜欢的音乐", owned: true}}
	media.index.byID = map[int64]int{100: 0}
	media.index.mu.Unlock()
	track := media.index.Register(idxTrack{id: 9, title: "lost", artists: "cc", path: "lost.mp3"})

	media.locateSong(track.path)

	if !media.editMode {
		t.Fatal("the locate did not open the edit mode")
	}
	level := media.levels[0]
	entry, ok := entryAtCursor(&level)
	if !ok || entry.kind != mediaEntryPlaylist || entry.trackID != 100 {
		t.Fatalf("the cursor sits on %v, want My Liked Music", entry)
	}
	if len(media.editClip.entries) != 1 || media.editClip.entries[0].track.path != track.path {
		t.Fatalf("the clipboard holds %v, want the temporary row", media.editClip.entries)
	}
	if media.editClip.cut {
		t.Fatal("the clipboard holds a cut, want a copy")
	}
}

// TestLocateSongTempRow checks that a song without a recorded tree level lands
// on a temporary root row with its selection mark and that leaving the edit
// mode drops the row again.
//
// TestLocateSongTempRow 检查来源丢失的歌落在根层临时行上且带选中标记，
// 退出编辑模式后该行移除。
func TestLocateSongTempRow(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	track := media.index.Register(idxTrack{id: 9, title: "lost", artists: "cc", path: "lost.mp3"})

	media.locateSong(track.path)

	if !media.editMode {
		t.Fatal("the locate did not open the edit mode")
	}
	if len(media.levels) != 1 {
		t.Fatalf("the locate kept %d levels, want the root alone", len(media.levels))
	}
	root := media.levels[0]
	entry, ok := entryAtCursor(&root)
	if !ok || entry.kind != mediaEntrySong || entry.track.path != track.path {
		t.Fatalf("the cursor sits on %v, want the temporary row", entry)
	}
	if !media.editSel[editMarkKey(root, entry)] {
		t.Fatal("the temporary row lost its selection mark")
	}

	media.exitEditMode()

	if media.tempLocate != nil {
		t.Fatal("the temporary row survived the edit mode")
	}
	if entry, ok := entryAtCursor(&media.levels[0]); ok && entry.track.path == track.path {
		t.Fatal("the temporary row is still in the root")
	}
}

// TestLocateSongLocalFileTempRow checks that a local song also lands on one
// temporary root row, so the edit mode saves it into a directory at once.
//
// TestLocateSongLocalFileTempRow 检查本地歌也落在根层临时行上，
// 编辑模式因此可立即把它存进目录。
func TestLocateSongLocalFileTempRow(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	lib := t.TempDir()
	media.app.LibraryPath = lib
	sub := filepath.Join(lib, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "hit.mp3")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	media.locateSong(file)

	if !media.editMode {
		t.Fatal("the locate did not open the edit mode")
	}
	if len(media.levels) != 1 {
		t.Fatalf("the locate kept %d levels, want the root alone", len(media.levels))
	}
	root := media.levels[0]
	entry, ok := entryAtCursor(&root)
	if !ok || entry.kind != mediaEntryLocalFile || entry.path != file {
		t.Fatalf("the cursor sits on %v, want the temporary row", entry)
	}
	if !media.editSel[editMarkKey(root, entry)] {
		t.Fatal("the temporary row lost its selection mark")
	}
}

// TestLocateSongMissingFile checks that a local song whose file vanished lands
// on the temporary root row like a song without a source does.
//
// TestLocateSongMissingFile 检查文件消失的本地歌与来源丢失的歌一样落在临时根行上。
func TestLocateSongMissingFile(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.app.LibraryPath = t.TempDir()
	missing := filepath.Join(media.app.LibraryPath, "gone.mp3")

	media.locateSong(missing)

	if !media.editMode {
		t.Fatal("the locate did not open the edit mode")
	}
	root := media.levels[0]
	entry, ok := entryAtCursor(&root)
	if !ok || entry.kind != mediaEntryLocalFile || entry.path != missing {
		t.Fatalf("the cursor sits on %v, want the temporary row", entry)
	}
}

// TestSongSourceTracking checks the source bookkeeping: one record per
// playlist path, an empty source keeps the old record and paths that leave
// the playlist lose their record.
//
// TestSongSourceTracking 检查来源记账：每个播放列表路径一条记录，
// 空来源保留旧记录，离开播放列表的路径丢掉记录。
func TestSongSourceTracking(t *testing.T) {
	PruneSongSources(nil)
	defer PruneSongSources(nil)

	RememberSongSource("a.mp3", songSource{PlaylistID: 5})
	RememberSongSource("b.mp3", songSource{DirPath: "/music/sub"})
	RememberSongSource("a.mp3", songSource{})
	if got, ok := SongSourceFor("a.mp3"); !ok || got.PlaylistID != 5 {
		t.Fatalf("source of a.mp3 = %+v %v, want the kept playlist record", got, ok)
	}
	if got, ok := SongSourceFor("b.mp3"); !ok || got.DirPath != "/music/sub" {
		t.Fatalf("source of b.mp3 = %+v %v, want the directory record", got, ok)
	}
	PruneSongSources([]string{"b.mp3"})
	if _, ok := SongSourceFor("a.mp3"); ok {
		t.Fatal("a.mp3 kept its record after it left the playlist")
	}
}

// TestSongSourceStorageRoundTrip checks that the recorded tree levels survive
// a save and a load with the same relative path handling as the playlist.
//
// TestSongSourceStorageRoundTrip 检查来源记录经保存与加载后恢复，
// 相对路径处理与播放列表一致。
func TestSongSourceStorageRoundTrip(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{App: AppConfig{Storage: filepath.Join(t.TempDir(), "storage.json"), SessionMemory: 2}}
	defer func() {
		flushStorageWrites()
		PruneSongSources(nil)
		GlobalConfig = old
	}()
	PruneSongSources(nil)

	lib := t.TempDir()
	song := filepath.Join(lib, "sub", "hit.mp3")
	RememberSongSource(song, songSource{PlaylistID: 5})
	SavePlaylist([]string{song}, lib)
	flushStorageWrites()
	PruneSongSources(nil)

	LoadSongSources(lib)
	got, ok := SongSourceFor(song)
	if !ok || got.PlaylistID != 5 {
		t.Fatalf("source after the round trip = %+v %v, want the playlist record", got, ok)
	}
}
