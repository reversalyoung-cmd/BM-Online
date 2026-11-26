package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestEvictKeepsProtectedFile checks that eviction deletes the least recently
// used file and never touches a protected one.
func TestEvictKeepsProtectedFile(t *testing.T) {
	dir := t.TempDir()
	protected := filepath.Join(dir, "old.flac")
	victim := filepath.Join(dir, "new.flac")
	if err := os.WriteFile(protected, []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("b"), 0644); err != nil {
		t.Fatal(err)
	}

	cache := &onlineCache{
		dir:      dir,
		index:    map[int64]cachedSong{1: {File: "old.flac", Added: 1}, 2: {File: "new.flac", Added: 2}},
		inflight: map[string]bool{},
		limit:    1,
	}
	cache.cond = sync.NewCond(&cache.mu)

	cache.mu.Lock()
	cache.evictLocked(func(path string) bool { return path == protected })
	cache.mu.Unlock()

	if _, err := os.Stat(protected); err != nil {
		t.Errorf("protected file was deleted: %v", err)
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Errorf("least recently used file was not deleted")
	}
	if len(cache.index) != 1 {
		t.Errorf("index size = %d, want 1", len(cache.index))
	}
}

// TestEvictSavesIndexToDisk checks that the index file on disk matches the
// memory index after an eviction, so no entry points at a deleted file.
func TestEvictSavesIndexToDisk(t *testing.T) {
	dir := t.TempDir()
	index := make(map[int64]cachedSong)
	for i := 1; i <= 21; i++ {
		name := fmt.Sprintf("song_%02d.flac", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		index[int64(i)] = cachedSong{File: name, Added: int64(i)}
	}
	cache := &onlineCache{
		dir:      dir,
		index:    index,
		inflight: map[string]bool{},
		limit:    20,
	}
	cache.cond = sync.NewCond(&cache.mu)
	cache.save()

	cache.mu.Lock()
	cache.evictLocked(nil)
	cache.mu.Unlock()

	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk map[int64]cachedSong
	if err := json.Unmarshal(data, &disk); err != nil {
		t.Fatal(err)
	}
	if len(disk) != 20 {
		t.Errorf("disk index has %d entries, want 20", len(disk))
	}
	if _, err := os.Stat(filepath.Join(dir, "song_01.flac")); !os.IsNotExist(err) {
		t.Errorf("oldest file was not deleted")
	}
	for id, entry := range disk {
		if _, err := os.Stat(filepath.Join(dir, entry.File)); err != nil {
			t.Errorf("entry %d points at missing file %s", id, entry.File)
		}
	}
}

// TestStoredPathKeepsOutsideFilesAbsolute checks that files outside the music
// library keep their absolute path in storage.
func TestStoredPathKeepsOutsideFilesAbsolute(t *testing.T) {
	library := "/music/library"
	inside := storedPath(library, "/music/library/artist/song.flac")
	if inside != filepath.Join("artist", "song.flac") {
		t.Errorf("inside path = %q, want relative", inside)
	}
	outside := storedPath(library, "/home/user/.cache/BM-online/online/song.flac")
	if outside != "/home/user/.cache/BM-online/online/song.flac" {
		t.Errorf("outside path = %q, want absolute", outside)
	}
	if strings.HasPrefix(outside, "..") {
		t.Errorf("outside path escaped as relative: %q", outside)
	}
}

// TestLookupMatchesOnlyCacheDir checks that a library file with the same name
// never resolves to a cache entry.
func TestLookupMatchesOnlyCacheDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "song.flac"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "song.low.mp3"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	cache := &onlineCache{
		dir:      dir,
		index:    map[int64]cachedSong{7: {File: "song.flac", Low: "song.low.mp3"}},
		inflight: map[string]bool{},
	}
	cache.cond = sync.NewCond(&cache.mu)

	if id, _, isHigh := cache.Lookup(filepath.Join(dir, "song.flac")); id != 7 || !isHigh {
		t.Errorf("Lookup high = (%d, %v), want (7, true)", id, isHigh)
	}
	if id, _, isHigh := cache.Lookup(filepath.Join(dir, "song.low.mp3")); id != 7 || isHigh {
		t.Errorf("Lookup low = (%d, %v), want (7, false)", id, isHigh)
	}
	if id, song, _ := cache.Lookup("/music/song.flac"); id != 0 || song != nil {
		t.Errorf("Lookup outside cache matched: id=%d song=%v", id, song)
	}
}

// TestFinalizeUpgradeRemovesLowFile checks that the prebuffer copy is dropped
// once the high quality file took over.
func TestFinalizeUpgradeRemovesLowFile(t *testing.T) {
	dir := t.TempDir()
	high := filepath.Join(dir, "song.flac")
	low := filepath.Join(dir, "song.low.mp3")
	for _, path := range []string{high, low} {
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cache := &onlineCache{
		dir:      dir,
		index:    map[int64]cachedSong{7: {File: "song.flac", Low: "song.low.mp3"}},
		inflight: map[string]bool{},
	}
	cache.cond = sync.NewCond(&cache.mu)

	cache.FinalizeUpgrade(7, low)

	if _, err := os.Stat(low); !os.IsNotExist(err) {
		t.Errorf("prebuffer file was not deleted")
	}
	if _, err := os.Stat(high); err != nil {
		t.Errorf("high quality file missing: %v", err)
	}
	entry := cache.index[7]
	if entry.Low != "" {
		t.Errorf("index still holds low file %q", entry.Low)
	}
}

// TestLoadKeepsLowWhenHighMissing checks that a missing high quality file
// keeps the prebuffer copy in place instead of promoting it. A promotion would
// make the player treat the prebuffer path as the final file.
func TestLoadKeepsLowWhenHighMissing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "song.low.mp3"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	saved := map[int64]cachedSong{7: {File: "song.flac", Low: "song.low.mp3", Added: 1}}
	writeIndex(t, dir, saved)

	cache := newTestCache(dir)
	cache.load()

	entry, ok := cache.index[7]
	if !ok {
		t.Fatalf("entry was dropped")
	}
	if entry.File != "song.flac" || entry.Low != "song.low.mp3" {
		t.Errorf("entry = %+v, want both names kept", entry)
	}
}

// TestLoadMigratesPromotedLow checks that an entry whose final name points
// into the low subdirectory is rewritten back to the prebuffer field.
func TestLoadMigratesPromotedLow(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "low"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "low", "song.mp3"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	saved := map[int64]cachedSong{7: {File: "low/song.mp3", Added: 1}}
	writeIndex(t, dir, saved)

	cache := newTestCache(dir)
	cache.load()

	entry, ok := cache.index[7]
	if !ok {
		t.Fatalf("entry was dropped")
	}
	if entry.File != "" || entry.Low != "low/song.mp3" {
		t.Errorf("entry = %+v, want the low name moved into Low", entry)
	}
}

// writeIndex stores an index file in a cache directory.
//
// writeIndex 把索引文件写入缓存目录。
func writeIndex(t *testing.T, dir string, index map[int64]cachedSong) {
	t.Helper()
	data, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// newTestCache builds an unloaded cache around an existing directory.
//
// newTestCache 围绕已存在的目录构建未加载的缓存。
func newTestCache(dir string) *onlineCache {
	cache := &onlineCache{
		dir:      dir,
		index:    map[int64]cachedSong{},
		inflight: map[string]bool{},
		limit:    20,
	}
	cache.cond = sync.NewCond(&cache.mu)
	return cache
}

// TestEvictRemovesLowFileToo checks that eviction removes both copies of an
// entry.
func TestEvictRemovesLowFileToo(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"old.flac", "old.low.mp3", "new.flac"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cache := &onlineCache{
		dir: dir,
		index: map[int64]cachedSong{
			1: {File: "old.flac", Low: "old.low.mp3", Added: 1},
			2: {File: "new.flac", Added: 2},
		},
		inflight: map[string]bool{},
		limit:    1,
	}
	cache.cond = sync.NewCond(&cache.mu)

	cache.mu.Lock()
	cache.evictLocked(nil)
	cache.mu.Unlock()

	for _, name := range []string{"old.flac", "old.low.mp3"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s was not deleted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "new.flac")); err != nil {
		t.Errorf("kept file missing: %v", err)
	}
}
