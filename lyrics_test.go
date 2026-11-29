package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"bm-online/ncm"
)

// TestParseLyric checks LRC parsing: time tags with fractions, several tags on
// one row, merged translations and the plain text fallback.
//
// TestParseLyric 检查 LRC 解析：带小数的时间标签、一行多标签、
// 翻译合并与纯文本回退。
func TestParseLyric(t *testing.T) {
	lrc := "[00:01.5]first\n[00:05.25][00:10]chorus\n"
	trans := "[00:01.500]primera\n[00:05.250]coro\n"
	doc := ncm.ParseLyric(lrc, trans)

	if !doc.Synced {
		t.Fatal("document reported as unsynced")
	}
	if len(doc.Lines) != 3 {
		t.Fatalf("lines %d, want 3", len(doc.Lines))
	}
	if doc.Lines[0].Start != 1500*time.Millisecond || doc.Lines[0].Text != "first" || doc.Lines[0].Trans != "primera" {
		t.Fatalf("first line %+v", doc.Lines[0])
	}
	if doc.Lines[1].Start != 5250*time.Millisecond || doc.Lines[1].Text != "chorus" || doc.Lines[1].Trans != "coro" {
		t.Fatalf("second line %+v", doc.Lines[1])
	}
	if doc.Lines[2].Start != 10*time.Second || doc.Lines[2].Text != "chorus" {
		t.Fatalf("third line %+v", doc.Lines[2])
	}
}

// TestParseLyricPlain checks that a document without time tags keeps its rows
// in order and reports itself unsynced.
//
// TestParseLyricPlain 检查无时间标签的文档按原序保留各行并报告未同步。
func TestParseLyricPlain(t *testing.T) {
	doc := ncm.ParseLyric("one\ntwo\n", "")
	if doc.Synced {
		t.Fatal("plain document reported as synced")
	}
	if len(doc.Lines) != 2 || doc.Lines[1].Text != "two" {
		t.Fatalf("lines %+v", doc.Lines)
	}
}

// TestFlattenLyricRowsTranslationToggle checks that the translation rows
// follow their originals only while the translation display is on.
//
// TestFlattenLyricRowsTranslationToggle 检查翻译行只在翻译显示开启时
// 跟在原文行下。
func TestFlattenLyricRowsTranslationToggle(t *testing.T) {
	lines := []ncm.LyricLine{
		{Start: time.Second, Text: "first", Trans: "primera"},
		{Start: 2 * time.Second, Text: "second"},
	}
	on := flattenLyricRows(lines, true)
	if len(on) != 3 || on[1].text != "primera" {
		t.Fatalf("translated rows %+v", on)
	}
	off := flattenLyricRows(lines, false)
	if len(off) != 2 || !off[0].original || !off[1].original {
		t.Fatalf("untranslated rows %+v", off)
	}
}

// TestLyricWindow checks the active row lookup and the priority window: a
// narrow window keeps the current line and its translation first, a taller
// one adds the context, and the rows keep the playback order.
//
// TestLyricWindow 检查当前行定位与优先级窗口：窗口窄时优先保留当前行及其
// 翻译，窗口更高时补上下文，各行保持播放顺序。
func TestLyricWindow(t *testing.T) {
	lines := []ncm.LyricLine{
		{Start: 0, Text: "l0"},
		{Start: 1 * time.Second, Text: "l1", Trans: "t1"},
		{Start: 2 * time.Second, Text: "l2", Trans: "t2"},
		{Start: 3 * time.Second, Text: "l3"},
	}
	rows := flattenLyricRows(lines, true)
	active := lyricActiveRow(rows, 2500*time.Millisecond, true)
	if active < 0 || rows[active].text != "l2" {
		t.Fatalf("active row %+v, want the original of l2", rows[max(active, 0)])
	}
	if !lyricRowActive(rows[active], rows[active].line) {
		t.Fatal("active original is not active")
	}

	// The four row arrangement: 上一句 / 这一句 / 这一句翻译 / 下一句
	four := lyricWindowRows(rows, active, 4)
	want := []string{"l1", "l2", "t2", "l3"}
	if len(four) != 4 {
		t.Fatalf("window %d rows, want 4", len(four))
	}
	for i, name := range want {
		if four[i].text != name {
			t.Fatalf("row %d = %q, want %q", i, four[i].text, name)
		}
	}

	// Narrower drops by importance: 上一句 goes before 上下句翻译
	three := lyricWindowRows(rows, active, 3)
	if len(three) != 3 || three[0].text != "l2" || three[1].text != "t2" || three[2].text != "l3" {
		t.Fatalf("three row window %+v", three)
	}
	one := lyricWindowRows(rows, active, 1)
	if len(one) != 1 || one[0].text != "l2" {
		t.Fatalf("one row window %+v", one)
	}

	if got := lyricActiveRow(rows, 0, false); got != -1 {
		t.Fatalf("unsynced active %d, want -1", got)
	}
}

// TestLyricCacheRoundTrip checks that a cached lyric document survives the
// store and the load unchanged.
//
// TestLyricCacheRoundTrip 检查缓存歌词文档存取一致。
func TestLyricCacheRoundTrip(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	doc := ncm.Lyrics{
		Synced: true,
		Lines: []ncm.LyricLine{
			{Start: 1500 * time.Millisecond, Text: "first", Trans: "primera"},
			{Start: 2 * time.Second, Text: "second"},
		},
	}
	saveCachedLyrics(42, doc)
	got, ok := loadCachedLyrics(42)
	if !ok {
		t.Fatal("cache miss after save")
	}
	if !got.Synced || len(got.Lines) != 2 {
		t.Fatalf("loaded %+v", got)
	}
	if got.Lines[0].Start != 1500*time.Millisecond || got.Lines[0].Trans != "primera" {
		t.Fatalf("first line %+v", got.Lines[0])
	}
	if _, err := os.Stat(filepath.Dir(lyricCachePath(42))); err != nil {
		t.Fatalf("lyric cache dir missing: %v", err)
	}
}

// TestLocalSongIdentityFallsBackToName checks that a local song without tags
// takes its identity from the file name split.
//
// TestLocalSongIdentityFallsBackToName 检查无标签的本地歌从文件名拆出身份。
func TestLocalSongIdentityFallsBackToName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Versutus - fuzzy wuzzy +3.mp3")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	meta := localSongIdentity(path, 132)
	if meta.artist != "Versutus" || meta.title != "fuzzy wuzzy +3" {
		t.Fatalf("identity %q %q, want the name split", meta.artist, meta.title)
	}
	if meta.seconds != 132 {
		t.Fatalf("seconds %d, want 132", meta.seconds)
	}
}

// TestScoreLyricMatchRatesIdentity checks the candidate scoring: the artist
// and the title carry two points each, the album one and a close length one.
//
// TestScoreLyricMatchRatesIdentity 检查候选打分：歌手与歌名各两分，
// 专辑一分，秒长接近加一分。
func TestScoreLyricMatchRatesIdentity(t *testing.T) {
	meta := localSongMeta{artist: "versutus", title: "fuzzy wuzzy +3", album: "fuzzy wuzzy", seconds: 132}
	song := ncm.SongItem{Name: "fuzzy wuzzy +3", Artists: "Versutus", Album: "fuzzy wuzzy", Duration: 132000}
	if got := scoreLyricMatch(meta, song); got != 6 {
		t.Fatalf("full match scored %d, want 6", got)
	}
	other := ncm.SongItem{Name: "something else", Artists: "someone"}
	if got := scoreLyricMatch(meta, other); got != 0 {
		t.Fatalf("a stranger scored %d, want 0", got)
	}
}

// TestLocalLyricMapRoundTrip checks that a matched song id survives a restart
// so the next play reads the cache without a new search.
//
// TestLocalLyricMapRoundTrip 检查命中的歌曲 id 活过重启，
// 下次播放直接读缓存不再重搜。
func TestLocalLyricMapRoundTrip(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := "/music/artist - title.mp3"
	if _, ok := loadLocalLyricID(path); ok {
		t.Fatal("an unknown path reported a match")
	}
	saveLocalLyricID(path, 42)
	id, ok := loadLocalLyricID(path)
	if !ok || id != 42 {
		t.Fatalf("the remembered match is %d %v, want 42", id, ok)
	}
}
