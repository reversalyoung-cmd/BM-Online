package main

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"

	"bm-online/ncm"
)

// TestMediaEntryRowPinnedAccount checks that the account entry draws on the
// bottom row of a pinned level while the other entries fill the top rows.
//
// TestMediaEntryRowPinnedAccount 检查固定层里账号条目画在最后一行，
// 其余条目从顶部依次排列。
func TestMediaEntryRowPinnedAccount(t *testing.T) {
	col := mediaLevel{
		pinAccount: true,
		entries: []mediaEntry{
			{kind: mediaEntryPlaylist},
			{kind: mediaEntryFolder},
			{kind: mediaEntryLocalRoot},
			{kind: mediaEntryAccount},
		},
	}
	want := []int{0, 1, 2, -1, -1, 3}
	for row, expect := range want {
		if got := mediaEntryRow(col, row, len(want)); got != expect {
			t.Errorf("row %d maps to %d, want %d", row, got, expect)
		}
	}
}

// TestMediaEntryRowAccountInTheMiddle checks the pinned mapping when the
// account entry does not sit last in the slice.
//
// TestMediaEntryRowAccountInTheMiddle 检查账号条目不在末尾时的固定映射。
func TestMediaEntryRowAccountInTheMiddle(t *testing.T) {
	col := mediaLevel{
		pinAccount: true,
		entries: []mediaEntry{
			{kind: mediaEntryPlaylist},
			{kind: mediaEntryAccount},
			{kind: mediaEntryFolder},
		},
	}
	want := []int{0, 2, 1}
	for row, expect := range want {
		if got := mediaEntryRow(col, row, len(want)); got != expect {
			t.Errorf("row %d maps to %d, want %d", row, got, expect)
		}
	}
}

// TestMediaEntryRowPlain checks the ordinary list order mapping.
//
// TestMediaEntryRowPlain 检查普通列表顺序映射。
func TestMediaEntryRowPlain(t *testing.T) {
	col := mediaLevel{offset: 2, entries: make([]mediaEntry, 5)}
	if got := mediaEntryRow(col, 0, 3); got != 2 {
		t.Errorf("row 0 maps to %d, want 2", got)
	}
}

// TestAccountDisplayName checks that a long account name is cut to the
// display width limit with an ellipsis.
//
// TestAccountDisplayName 检查超长账号名被截断到显示宽度上限并加省略号。
func TestAccountDisplayName(t *testing.T) {
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	name := accountDisplayName(strings.Repeat("n", 40))
	if got := runewidth.StringWidth(name); got > accountNameMaxWidth {
		t.Fatalf("display width %d, want at most %d", got, accountNameMaxWidth)
	}
	if !strings.HasSuffix(name, "...") {
		t.Fatalf("name %q has no ellipsis", name)
	}
	if short := accountDisplayName("alice"); !strings.Contains(short, "alice") {
		t.Fatalf("short name %q lost the account", short)
	}
}

// TestCycleSortModeTogglesOnlineOrder checks that the sort key on an online
// level switches between the playlist order and name order and back.
//
// TestCycleSortModeTogglesOnlineOrder 检查在线层上排序键在歌单顺序与名称序
// 之间来回切换。
func TestCycleSortModeTogglesOnlineOrder(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	inner := mediaLevel{title: "songs"}
	inner.setLevelEntries([]mediaEntry{
		{name: "b", kind: mediaEntrySong},
		{name: "a", kind: mediaEntrySong},
	})
	media.levels = append(media.levels, inner)

	media.cycleSortMode()
	level := media.currentLevel()
	if !level.sorted {
		t.Fatal("level is not marked sorted")
	}
	if level.entries[0].name != "a" {
		t.Fatalf("first entry %q, want a", level.entries[0].name)
	}

	media.cycleSortMode()
	level = media.currentLevel()
	if level.sorted {
		t.Fatal("level is still marked sorted")
	}
	if level.entries[0].name != "b" {
		t.Fatalf("first entry %q, want b from the playlist order", level.entries[0].name)
	}
}

// TestMediaEntrySetEqual checks that the comparison ignores the order and
// catches added or removed rows.
//
// TestMediaEntrySetEqual 检查比较忽略顺序，并发现增减的行。
func TestMediaEntrySetEqual(t *testing.T) {
	a := []mediaEntry{{name: "x", kind: mediaEntrySong}, {name: "y", kind: mediaEntryLocalFile}}
	b := []mediaEntry{{name: "y", kind: mediaEntryLocalFile}, {name: "x", kind: mediaEntrySong}}
	if !mediaEntrySetEqual(a, b) {
		t.Fatal("same rows in another order reported as different")
	}
	c := []mediaEntry{{name: "x", kind: mediaEntrySong}, {name: "z", kind: mediaEntryLocalFile}}
	if mediaEntrySetEqual(a, c) {
		t.Fatal("different rows reported as equal")
	}
}

// TestKeepMediaCursor checks that the cursor follows its entry across a
// reorder.
//
// TestKeepMediaCursor 检查重排后光标跟随原条目。
func TestKeepMediaCursor(t *testing.T) {
	level := mediaLevel{entries: []mediaEntry{{name: "a"}, {name: "b"}, {name: "c"}}, cursor: 2}
	keepMediaCursor(&level, mediaEntry{name: "c"}, true)
	if level.cursor != 2 {
		t.Fatalf("cursor %d, want 2", level.cursor)
	}
	level.entries = []mediaEntry{{name: "c"}, {name: "a"}, {name: "b"}}
	keepMediaCursor(&level, mediaEntry{name: "c"}, true)
	if level.cursor != 0 {
		t.Fatalf("cursor %d, want 0", level.cursor)
	}
}

// TestMediaCurrentLevelBeforeInit checks that the media page tolerates render
// helpers and status updates before Init built the root level, which happens
// on the session resume path where playback starts first.
//
// TestMediaCurrentLevelBeforeInit 检查媒体库页面在 Init 构建根层之前能承受
// 渲染辅助与状态更新。会话续播路径上播放先于 Init 启动。
func TestMediaCurrentLevelBeforeInit(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)

	level := media.currentLevel()
	if level == nil {
		t.Fatal("currentLevel returned nil before init")
	}
	if len(level.entries) == 0 {
		t.Fatal("currentLevel did not build the root level")
	}
	if media.currentLevel() != level {
		t.Fatal("currentLevel is not stable before init")
	}
	if _, ok := media.cursorEntry(); !ok {
		t.Fatal("cursorEntry found no entry on the rebuilt root")
	}
	media.escapeBack()
	media.footerText(nil)
	if got := media.pathTitle(); got != "" {
		t.Fatalf("pathTitle = %q on the root, want empty", got)
	}
}
