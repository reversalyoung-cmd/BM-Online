package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// useEditTestConfig installs a config with the default keymaps and a radar
// playlist id for the playlist edit mode tests.
//
// useEditTestConfig 为歌单编辑模式测试装入带默认按键与私人雷达 ID 的配置。
func useEditTestConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	cfg := &Config{}
	cfg.App.HelpLanguage = "zh"
	cfg.Online.RadarPlaylistID = 999
	applyMediaKeymapDefaults(&cfg.Keymap)
	GlobalConfig = cfg
	t.Cleanup(func() { GlobalConfig = old })
}

// TestEditMarkBlocksDailyAndRadar checks that cut skips the daily and radar
// rows while an ordinary playlist row reaches the clipboard.
//
// TestEditMarkBlocksDailyAndRadar 检查剪切跳过每日推荐与私人雷达行，
// 普通歌单行进入剪贴板。
func TestEditMarkBlocksDailyAndRadar(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{
		{name: "daily", kind: mediaEntryPlaylist, trackID: dailyPlaylistID},
		{name: "radar", kind: mediaEntryPlaylist, trackID: 999},
		{name: "pl", kind: mediaEntryPlaylist, trackID: 7},
	})
	media.editMode = true
	media.editSel = make(map[string]bool)
	root.cursor = 0
	media.editMark(true)
	if len(media.editClip.entries) != 0 {
		t.Fatalf("cut took the daily row: %+v", media.editClip.entries)
	}
	root.cursor = 1
	media.editMark(true)
	if len(media.editClip.entries) != 0 {
		t.Fatalf("cut took the radar row: %+v", media.editClip.entries)
	}
	root.cursor = 2
	media.editMark(true)
	if len(media.editClip.entries) != 1 || media.editClip.entries[0].trackID != 7 {
		t.Fatalf("cut missed the playlist row: %+v", media.editClip.entries)
	}
}

// TestEditCutNeedsPlaylistLevel checks that a cut takes songs only from a
// playlist level, because only there a paste has a source to remove them
// from, while copy works everywhere.
//
// TestEditCutNeedsPlaylistLevel 检查剪切只收歌单层的歌曲，因为只有那里
// 粘贴才有可移除的源；复制在任何层都可以。
func TestEditCutNeedsPlaylistLevel(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	song := mediaEntry{name: "s", kind: mediaEntrySong, trackID: 3}
	level := mediaLevel{title: "songs"}
	level.setLevelEntries([]mediaEntry{song})
	media.levels = append(media.levels, level)
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editMark(true)
	if len(media.editClip.entries) != 0 {
		t.Fatalf("cut took a song outside a playlist level: %+v", media.editClip.entries)
	}
	media.editMark(false)
	if len(media.editClip.entries) != 1 {
		t.Fatalf("copy missed the song: %+v", media.editClip.entries)
	}
	media.levels[len(media.levels)-1].playlistID = 5
	media.editMark(true)
	if len(media.editClip.entries) != 1 || media.editClip.sourceID != 5 {
		t.Fatalf("cut missed the playlist level song: %+v", media.editClip)
	}
}

// TestEditPasteRules checks the paste targets: no level outside a playlist
// accepts a paste, a playlist never pastes into a playlist and a cut paste
// into its own playlist is a no-op that empties the clipboard.
//
// TestEditPasteRules 检查粘贴目标：歌单以外的层不接受粘贴，
// 歌单不粘贴进歌单，剪切粘贴回自己的歌单不动作并清空剪贴板。
func TestEditPasteRules(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	song := mediaEntry{name: "s", kind: mediaEntrySong, trackID: 3}
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editClip = editClipboard{entries: []mediaEntry{song}, cut: false}
	media.editPaste()
	if media.status != uiText("Paste only works inside a playlist", "只能粘贴到歌单内") {
		t.Fatalf("root paste status = %q", media.status)
	}

	media.editClip = editClipboard{entries: []mediaEntry{{name: "pl", kind: mediaEntryPlaylist, trackID: 7}}, cut: false}
	playlistLevel := mediaLevel{title: "songs", playlistID: 5}
	playlistLevel.setLevelEntries([]mediaEntry{song})
	media.levels = append(media.levels, playlistLevel)
	media.editPaste()
	if media.status != uiText("A playlist cannot paste into a playlist", "歌单不能粘贴进歌单") {
		t.Fatalf("nested playlist paste status = %q", media.status)
	}

	media.editClip = editClipboard{entries: []mediaEntry{song}, cut: true, sourceID: 5}
	media.editPaste()
	if media.status != uiText("Already in this playlist", "已在该歌单") {
		t.Fatalf("same playlist cut paste status = %q", media.status)
	}
	if len(media.editClip.entries) != 0 {
		t.Fatalf("the clipboard kept its rows: %+v", media.editClip.entries)
	}

	media.editClip = editClipboard{entries: []mediaEntry{song}, cut: false}
	dailyLevel := mediaLevel{title: "daily", playlistID: dailyPlaylistID}
	dailyLevel.setLevelEntries([]mediaEntry{song})
	media.levels = append(media.levels, dailyLevel)
	media.editPaste()
	if media.status != uiText("Not available for Daily Recommendations and Personal Radar", "每日推荐与私人雷达不支持该操作") {
		t.Fatalf("daily paste status = %q", media.status)
	}
}

// TestEditDeleteBlocksDailyAndRadar checks that the delete key does nothing on
// the daily and radar rows and asks for confirmation on a playlist row.
//
// TestEditDeleteBlocksDailyAndRadar 检查删除键对每日推荐与私人雷达行不动作，
// 对歌单行弹出确认。
func TestEditDeleteBlocksDailyAndRadar(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{
		{name: "daily", kind: mediaEntryPlaylist, trackID: dailyPlaylistID},
		{name: "pl", kind: mediaEntryPlaylist, trackID: 7},
	})
	media.editMode = true
	media.editSel = make(map[string]bool)

	root.cursor = 0
	media.editDelete()
	if media.app.confirmOpen {
		t.Fatal("delete asked for confirmation on the daily row")
	}
	if media.status != uiText("No usable rows", "没有可操作的行") {
		t.Fatalf("daily delete status = %q", media.status)
	}

	mine := mediaLevel{title: "mine"}
	mine.setLevelEntries([]mediaEntry{{name: "pl", kind: mediaEntryPlaylist, trackID: 7}})
	media.levels = append(media.levels, mine)
	media.editDelete()
	if !media.app.confirmOpen {
		t.Fatal("delete skipped the confirmation on a playlist row")
	}
}

// TestEditDeleteBlocksRootPlaylists checks that the playlists of the root level
// never delete while playlists of a deeper level do.
//
// TestEditDeleteBlocksRootPlaylists 检查根层的歌单不能删除，更深层的歌单可以。
func TestEditDeleteBlocksRootPlaylists(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{{name: "liked", kind: mediaEntryPlaylist, trackID: 1}})
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editDelete()
	if media.app.confirmOpen {
		t.Fatal("delete asked for confirmation on a root playlist")
	}
	if media.status != uiText("Playlists of the root level cannot be deleted", "根层的歌单不能删除") {
		t.Fatalf("root delete status = %q", media.status)
	}
}

// TestEditParentColumnHighlightsSource checks that the parent column points
// its cursor at the row the current level came from.
//
// TestEditParentColumnHighlightsSource 检查上级列的光标停在当前层来源的行上。
func TestEditParentColumnHighlightsSource(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{
		{name: "folder", kind: mediaEntryFolder},
		{name: "pl", kind: mediaEntryPlaylist, trackID: 7},
	})
	media.levels = append(media.levels, mediaLevel{title: "songs", playlistID: 7})
	cols := media.editDisplayLevels()
	if cols[0].cursor != 1 {
		t.Fatalf("parent cursor = %d, want the playlist row", cols[0].cursor)
	}
}

// TestEditToggleSelectAllMarksEveryRow checks that the mark-all key marks the
// whole level and clears it again on the second press.
//
// TestEditToggleSelectAllMarksEveryRow 检查全选键标记整层，第二次按下清空。
func TestEditToggleSelectAllMarksEveryRow(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	level := &media.levels[0]
	level.setLevelEntries([]mediaEntry{
		{name: "a", kind: mediaEntryPlaylist, trackID: 1},
		{name: "b", kind: mediaEntryPlaylist, trackID: 2},
	})
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editToggleSelectAll()
	if len(media.editSel) != 2 {
		t.Fatalf("mark all left %d marks, want 2", len(media.editSel))
	}
	media.editToggleSelectAll()
	if len(media.editSel) != 0 {
		t.Fatalf("mark all left %d marks after the second press", len(media.editSel))
	}
}

// TestEditDisplayLevelsKeepsCurrentInTheMiddle checks that the edit mode shows
// the parent level on the left and the current level in the middle, with a
// blank parent column at the root.
//
// TestEditDisplayLevelsKeepsCurrentInTheMiddle 检查编辑模式左栏上级、
// 中栏当前层，根层的上级是空列。
func TestEditDisplayLevelsKeepsCurrentInTheMiddle(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	cols := media.editDisplayLevels()
	if len(cols) != 1 {
		t.Fatalf("the root renders %d columns, want the current level alone", len(cols))
	}
	if len(cols[0].entries) != len(media.levels[0].entries) {
		t.Fatal("the single column is not the current level")
	}

	media.levels = append(media.levels, mediaLevel{title: "songs", playlistID: 5})
	cols = media.editDisplayLevels()
	if len(cols) != 2 {
		t.Fatalf("edit columns = %d, want parent and current", len(cols))
	}
	if len(cols[0].entries) != len(media.levels[0].entries) {
		t.Fatal("the left column is not the parent level")
	}
	if cols[1].title != "songs" {
		t.Fatalf("the middle column is %q, want the current level", cols[1].title)
	}
}

// TestEditViewRendersTheTree paints the edit mode and checks that the current
// level rows reach the screen with the column divider beside them.
//
// TestEditViewRendersTheTree 绘制编辑模式，检查当前层的行与列间分隔线都上屏。
func TestEditViewRendersTheTree(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{
		{name: "pl", kind: mediaEntryPlaylist, trackID: 7},
	})
	media.editMode = true
	media.editSel = make(map[string]bool)

	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	media.View()
	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)
	screen := string(out)

	if !strings.Contains(screen, "pl") {
		t.Fatal("the current level rows are missing from the screen")
	}
	if !strings.Contains(screen, "│") {
		t.Fatal("the column divider is missing from the screen")
	}
}

// TestEditMarksStayInsideTheirLevel checks that the same song in two playlist
// levels keeps two independent marks, so a mark never leaks across levels.
//
// TestEditMarksStayInsideTheirLevel 检查同一首歌在两个歌单层里有各自独立的标记，
// 标记不会串到别的层。
func TestEditMarksStayInsideTheirLevel(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	song := mediaEntry{name: "s", kind: mediaEntrySong, trackID: 3, path: "p"}
	levelA := mediaLevel{title: "a", playlistID: 5}
	levelA.setLevelEntries([]mediaEntry{song})
	levelB := mediaLevel{title: "b", playlistID: 6}
	levelB.setLevelEntries([]mediaEntry{song})
	media.levels = append(media.levels, levelA, levelB)
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editSel[editMarkKey(media.levels[1], song)] = true
	if media.rowMarked(media.levels[2], song, nil) {
		t.Fatal("the mark leaked into another playlist level")
	}
	if !media.rowMarked(media.levels[1], song, nil) {
		t.Fatal("the mark is missing in its own level")
	}
}

// TestEditDropMarksKeepsOtherRows checks that dropping the marks of pasted rows
// clears only those rows and leaves every other mark in place.
//
// TestEditDropMarksKeepsOtherRows 检查粘贴后只清掉相关行的标记，
// 其他标记保持不变。
func TestEditDropMarksKeepsOtherRows(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.editMode = true
	media.editSel = make(map[string]bool)
	songA := mediaEntry{name: "a", kind: mediaEntrySong, trackID: 1}
	songB := mediaEntry{name: "b", kind: mediaEntrySong, trackID: 2}
	level := mediaLevel{title: "songs", playlistID: 9}
	level.setLevelEntries([]mediaEntry{songA, songB})
	media.levels = append(media.levels, level)
	levelKey := editLevelKey(media.levels[len(media.levels)-1])
	rootKey := editLevelKey(media.levels[0])
	media.editSel[levelKey+"\x00"+editEntryPart(songA)] = true
	media.editSel[levelKey+"\x00"+editEntryPart(songB)] = true
	media.editSel[rootKey+"\x00"+editEntryPart(songA)] = true

	media.editDropMarks(levelKey, []mediaEntry{songA})
	if media.editSel[levelKey+"\x00"+editEntryPart(songA)] {
		t.Fatal("the pasted row kept its mark")
	}
	if !media.editSel[levelKey+"\x00"+editEntryPart(songB)] {
		t.Fatal("the other row lost its mark")
	}
	if !media.editSel[rootKey+"\x00"+editEntryPart(songA)] {
		t.Fatal("a mark of another level was dropped")
	}
}

// TestEditBlocksReadonlyPlaylists checks that cut, delete and paste do nothing
// on a playlist the account cannot modify while copy stays possible.
//
// TestEditBlocksReadonlyPlaylists 检查账号无法修改的歌单上剪切、删除与粘贴
// 不动作，复制仍可以。
func TestEditBlocksReadonlyPlaylists(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	readonly := mediaEntry{name: "sub", kind: mediaEntryPlaylist, trackID: 8, readonly: true}
	root.setLevelEntries([]mediaEntry{readonly})
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editMark(true)
	if len(media.editClip.entries) != 0 {
		t.Fatalf("cut took a readonly row: %+v", media.editClip.entries)
	}
	if media.status != editReadonlyText() {
		t.Fatalf("cut status = %q", media.status)
	}
	media.editMark(false)
	if len(media.editClip.entries) != 1 {
		t.Fatalf("copy missed the readonly row: %+v", media.editClip.entries)
	}

	media.editDelete()
	if media.app.confirmOpen {
		t.Fatal("delete asked for confirmation on a readonly row")
	}
	if media.status != editReadonlyText() {
		t.Fatalf("delete status = %q", media.status)
	}

	level := mediaLevel{title: "sub", playlistID: 8, readonly: true}
	level.setLevelEntries([]mediaEntry{{name: "s", kind: mediaEntrySong, trackID: 1}})
	media.levels = append(media.levels, level)
	media.editPaste()
	if media.status != editReadonlyText() {
		t.Fatalf("paste status = %q", media.status)
	}
}

// TestEditExitDropsClipboard checks that leaving the playlist edit mode throws
// the clipboard away.
//
// TestEditExitDropsClipboard 检查退出歌单编辑模式时丢弃剪贴板。
func TestEditExitDropsClipboard(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.editMode = true
	media.editSel = make(map[string]bool)
	media.editClip = editClipboard{entries: []mediaEntry{{name: "s", kind: mediaEntrySong, trackID: 1}}, cut: true, sourceID: 5}

	media.exitEditMode()
	if len(media.editClip.entries) != 0 || media.editClip.cut || media.editClip.sourceID != 0 {
		t.Fatalf("the clipboard survived the exit: %+v", media.editClip)
	}
}

// TestEditDeleteKeysSplitFromEnter checks that plain d keeps its navigation
// role in the playlist edit mode while shift+d and z delete.
//
// TestEditDeleteKeysSplitFromEnter 检查歌单编辑模式里小写 d 保持导航，
// shift+d 与 z 删除。
func TestEditDeleteKeysSplitFromEnter(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	mine := mediaLevel{title: "mine"}
	mine.setLevelEntries([]mediaEntry{{name: "pl", kind: mediaEntryPlaylist, trackID: 7}})
	media.levels = append(media.levels, mine)
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.HandleKey('d')
	if media.app.confirmOpen {
		t.Fatal("plain d asked for delete")
	}
	media.HandleKey('D')
	if !media.app.confirmOpen {
		t.Fatal("shift+d did not ask for delete")
	}
	media.app.confirmOpen = false
	media.HandleKey('z')
	if !media.app.confirmOpen {
		t.Fatal("z did not ask for delete")
	}
}

// TestPlanColumnsFixedWidths checks that the tree root column keeps the
// narrow root width and every other navigation column keeps the one shared
// width, whatever the level shows and however long the names are.
//
// TestPlanColumnsFixedWidths 检查树根列保持窄宽度，其余导航列共用同一宽度，
// 与层级内容和名字长短无关。
func TestPlanColumnsFixedWidths(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	long := strings.Repeat("a", 40)
	parent := mediaLevel{title: "parent"}
	parent.setLevelEntries([]mediaEntry{{name: long, kind: mediaEntryFolder}})
	songs := mediaLevel{title: "songs", playlistID: 7}
	songs.setLevelEntries([]mediaEntry{{name: long, kind: mediaEntrySong}})
	media.levels = []mediaLevel{parent, songs}

	geoms, _ := media.planColumns(60)
	if len(geoms) != 2 {
		t.Fatalf("rendered %d columns, want 2", len(geoms))
	}
	if geoms[0].width != 20 || geoms[1].width != 36 {
		t.Fatalf("column widths %d and %d, want 20 and 36", geoms[0].width, geoms[1].width)
	}

	more := mediaLevel{title: "more"}
	more.setLevelEntries([]mediaEntry{{name: long, kind: mediaEntrySong}})
	media.levels = []mediaLevel{parent, songs, more}
	geoms, _ = media.planColumns(120)
	if len(geoms) != 3 {
		t.Fatalf("rendered %d columns, want 3", len(geoms))
	}
	if geoms[1].width != 36 || geoms[2].width != 36 {
		t.Fatalf("category and song widths %d and %d, want both 36", geoms[1].width, geoms[2].width)
	}
}

// TestEditModeThemeIsCyan checks that the playlist edit mode paints its title,
// dividers, cursor box, footer and status messages in the one hard-coded cyan
// while the browse mode keeps its own colors.
//
// TestEditModeThemeIsCyan 检查歌单编辑模式的标题、分隔线、光标框、页脚与
// 状态消息都用硬编码的青色，浏览模式保持原配色。
func TestEditModeThemeIsCyan(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t, "song")

	media.editMode = true
	screen := captureMediaView(t, media)
	if n := strings.Count(screen, editThemeColor); n < 3 {
		t.Fatalf("the edit mode draws %d cyan parts, want at least 3", n)
	}
	media.editMode = false
	screen = captureMediaView(t, media)
	if strings.Contains(screen, editThemeColor) {
		t.Fatal("the browse mode wears the edit mode theme")
	}
}

// TestEditMarkColorContrastsTheme checks that the selection marks of the
// playlist edit mode wear the yellow that contrasts with the cyan theme and
// that the mark wins over the accent on the cursor row, while the browse mode
// keeps the green marks.
//
// TestEditMarkColorContrastsTheme 检查歌单编辑模式的选中标记用与青色主题
// 对比强的黄色，光标行上的标记压过主题色，浏览模式标记保持绿色。
func TestEditMarkColorContrastsTheme(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	level := mediaLevel{title: "songs"}
	entry := mediaEntry{name: "s", kind: mediaEntrySong, trackID: 1}
	media.editMode = true
	media.editSel = map[string]bool{editMarkKey(level, entry): true}

	_, style := media.entryLine(level, entry, false, nil)
	if !strings.Contains(style, editMarkColor) {
		t.Fatalf("the edit mark is not yellow: %q", style)
	}
	if strings.Contains(style, "\x1b[32m") {
		t.Fatalf("the edit mark kept the green: %q", style)
	}

	_, style = media.entryLine(level, entry, true, nil)
	if !strings.HasSuffix(style, "\x1b[7m"+editMarkColor) {
		t.Fatalf("the mark does not win over the cursor accent: %q", style)
	}

	media.editMode = false
	marked := mediaEntry{name: "s", kind: mediaEntryLocalFile, path: "p"}
	_, style = media.entryLine(level, marked, false, map[string]bool{"p": true})
	if !strings.Contains(style, "\x1b[32m") || strings.Contains(style, editMarkColor) {
		t.Fatalf("the browse mark is not the plain green: %q", style)
	}
}

// TestEditModeDividersStayPut checks that entering the playlist edit mode
// keeps the browse layout at every depth and terminal width: the same columns
// at the same positions, so the dividers never move and only the theme color
// changes.
//
// TestEditModeDividersStayPut 检查进入歌单编辑模式在各深度与各终端宽度下
// 保持浏览布局：同样的列在同样的位置，分隔线不动，只换主题色。
func TestEditModeDividersStayPut(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.levels = append(media.levels,
		mediaLevel{title: "playlists"},
		mediaLevel{title: "songs", playlistID: 5},
	)

	levels := append([]mediaLevel(nil), media.levels...)
	for depth := 1; depth <= 3; depth++ {
		media.levels = append([]mediaLevel(nil), levels[:depth]...)
		for _, w := range []int{80, 120} {
			media.editMode = false
			browse, _ := media.planColumns(w)
			media.editMode = true
			edit, _ := media.planColumns(w)
			if len(browse) != len(edit) {
				t.Fatalf("depth %d width %d: edit renders %d columns, browse renders %d",
					depth, w, len(edit), len(browse))
			}
			for i := range browse {
				if browse[i].x != edit[i].x || browse[i].width != edit[i].width {
					t.Fatalf("depth %d width %d: column %d moved from x=%d width=%d to x=%d width=%d",
						depth, w, i, browse[i].x, browse[i].width, edit[i].x, edit[i].width)
				}
			}
		}
	}
}

// TestEditBackAtTopCancelsEdit checks that the left key cancels the playlist
// edit mode at the outermost level instead of reporting a dead end.
//
// TestEditBackAtTopCancelsEdit 检查左键在最外层取消歌单编辑模式，
// 而不是提示已到头。
func TestEditBackAtTopCancelsEdit(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.editBack()
	if media.editMode {
		t.Fatal("the edit mode stayed open at the top level")
	}
}

// TestEditModeSearchFiltersTheCurrentLevel checks that the search key inside
// the playlist edit mode opens the filter input at every depth, the root
// included, and the filter narrows the current level in place.
//
// TestEditModeSearchFiltersTheCurrentLevel 检查歌单编辑模式内的搜索键在任何
// 深度都打开过滤输入框，根层在内，过滤就地收窄当前层。
func TestEditModeSearchFiltersTheCurrentLevel(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{
		{name: "alpha", kind: mediaEntryPlaylist, trackID: 1},
		{name: "beta", kind: mediaEntryPlaylist, trackID: 2},
	})
	media.editMode = true
	media.editSel = make(map[string]bool)

	media.HandleKey('/')
	if media.searchMode != searchFilter {
		t.Fatalf("search mode %d, want the filter input at the root", media.searchMode)
	}
	for _, r := range "alp" {
		media.HandleKey(r)
	}
	time.Sleep(filterSettle)
	drainActions(t, media.app)
	level := media.currentLevel()
	if len(level.entries) != 1 || level.entries[0].name != "alpha" {
		t.Fatalf("filtered rows %v, want only alpha", level.entries)
	}
}

// TestFooterKeepsResultHintsAfterSearch checks that the result messages of
// the edit keys reach the footer while a filter query stays applied: the
// search line joins the footer text instead of replacing it.
//
// TestFooterKeepsResultHintsAfterSearch 检查过滤查询仍生效时编辑键的结果消息
// 能到页脚：搜索行并入页脚文本而不是替换它。
func TestFooterKeepsResultHintsAfterSearch(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t, "song")
	media.editMode = true
	media.editSel = make(map[string]bool)
	media.searchQuery = "abc"
	media.setStatus("复制 3 项")

	screen := captureMediaView(t, media)
	if !strings.Contains(screen, "复制 3 项") {
		t.Fatal("the result hint is missing from the footer")
	}
	if !strings.Contains(screen, "搜索") {
		t.Fatal("the search line is missing from the footer")
	}
}

// TestExitEditModeCancelsCreate checks that leaving the playlist edit mode
// cancels the new-row input, so reopening the mode never starts inside the
// create prompt.
//
// TestExitEditModeCancelsCreate 检查退出歌单编辑模式取消新建输入，
// 重开模式永远不会停在新建提示里。
func TestExitEditModeCancelsCreate(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	dir := t.TempDir()
	media := newMediaTestPage(t)
	media.editMode = true
	media.editSel = make(map[string]bool)
	media.levels = append(media.levels, mediaLevel{title: "local", dirPath: dir})

	media.editCreate()
	if !media.createActive {
		t.Fatal("the local directory level did not open the create input")
	}
	media.exitEditMode()
	if media.createActive {
		t.Fatal("the create input survived the exit")
	}
	media.enterEditMode()
	if media.createActive {
		t.Fatal("the reopened edit mode started inside the create input")
	}
}

// TestCreateInputEscCancels checks that the esc key closes the new-row input
// and forgets its text without creating anything.
//
// TestCreateInputEscCancels 检查 esc 关闭新建输入并忘掉文字，
// 不新建任何东西。
func TestCreateInputEscCancels(t *testing.T) {
	useEditTestConfig(t)
	dir := t.TempDir()
	media := newMediaTestPage(t)
	media.editMode = true
	media.editSel = make(map[string]bool)
	media.levels = append(media.levels, mediaLevel{title: "local", dirPath: dir})

	media.editCreate()
	for _, r := range "abc" {
		media.handleCreateKey(r)
	}
	media.handleCreateKey('\x1b')
	if media.createActive {
		t.Fatal("esc kept the create input open")
	}
	if media.createName != "" || media.createPos != 0 {
		t.Fatalf("esc kept the typed name %q at %d", media.createName, media.createPos)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("esc created %d rows, want none", len(entries))
	}
}

// TestEditSearchEscStepsBack checks that one escape leaves the filter input
// and the next one leaves the edit mode, so the search never survives the
// mode it was opened in.
//
// TestEditSearchEscStepsBack 检查第一次退出过滤输入框，第二次退出编辑模式，
// 搜索因此绝不活过它所在的模式。
func TestEditSearchEscStepsBack(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.index.Register(idxTrack{id: 9, title: "lost", artists: "cc", path: "lost.mp3"})
	media.locateSong("lost.mp3")
	media.startEditModeSearch()

	if media.searchMode == searchNone {
		t.Fatal("the edit mode search did not open")
	}
	if !media.escapeBack() {
		t.Fatal("the first escape reported nothing to back out")
	}
	if media.searchMode != searchNone {
		t.Fatalf("the first escape left searchMode %d, want none", media.searchMode)
	}
	if !media.editMode {
		t.Fatal("the first escape left the edit mode")
	}
	if !media.escapeBack() {
		t.Fatal("the second escape reported nothing to back out")
	}
	if media.editMode {
		t.Fatal("the second escape kept the edit mode")
	}
}

// TestExitEditModeClearsSearch checks that leaving the edit mode also drops
// the filter input state, so the next visit starts clean.
//
// TestExitEditModeClearsSearch 检查退出编辑模式时一并丢掉过滤输入状态，
// 下次进入从干净状态开始。
func TestExitEditModeClearsSearch(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.index.Register(idxTrack{id: 9, title: "lost", artists: "cc", path: "lost.mp3"})
	media.locateSong("lost.mp3")
	media.startEditModeSearch()
	media.searchQuery = "abc"

	media.exitEditMode()

	if media.searchMode != searchNone {
		t.Fatalf("searchMode %d after the exit, want none", media.searchMode)
	}
	if media.searchQuery != "" {
		t.Fatalf("searchQuery %q after the exit, want empty", media.searchQuery)
	}
}

// TestPasteIntoCursorPlaylist checks that a paste on the root lands on the
// playlist under the cursor, so one paste key saves a located song without
// entering the playlist first.
//
// TestPasteIntoCursorPlaylist 检查根层上的粘贴落在光标下的歌单上，
// 按一次粘贴键即可收藏定位到的歌，不必先进入歌单。
func TestPasteIntoCursorPlaylist(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.index.mu.Lock()
	media.index.playlists = []idxPlaylist{{id: 100, name: "我喜欢的音乐", owned: true}}
	media.index.byID = map[int64]int{100: 0}
	media.index.mu.Unlock()
	media.index.Register(idxTrack{id: 9, title: "lost", artists: "cc", path: "lost.mp3"})

	media.locateSong("lost.mp3")
	media.editClip = editClipboard{entries: []mediaEntry{{name: "x", kind: mediaEntryLocalFile, path: "/tmp/x.mp3"}}}

	media.editPaste()

	want := uiText("Local rows cannot paste into a playlist", "本地行不能粘贴进歌单")
	if media.status != want {
		t.Fatalf("status = %q, want %q", media.status, want)
	}
}
