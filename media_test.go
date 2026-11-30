package main

import (
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"bm-online/ncm"
)

// TestPlayGenGuard checks that only the newest play generation installs and
// older ones drop themselves.
//
// TestPlayGenGuard 检查只有最新的播放世代可以安装，旧世代丢弃自己。
func TestPlayGenGuard(t *testing.T) {
	a := &App{}
	first := a.nextPlayGen()
	if !a.isCurrentPlayGen(first) {
		t.Fatal("the only generation is not current")
	}
	second := a.nextPlayGen()
	if a.isCurrentPlayGen(first) {
		t.Fatal("the old generation is still current")
	}
	if !a.isCurrentPlayGen(second) {
		t.Fatal("the newest generation is not current")
	}
}

// captureMediaView renders the media page to a pipe and returns the captured
// terminal output.
//
// captureMediaView 把媒体库页面渲染到管道，返回捕获的终端输出。
func captureMediaView(t *testing.T, media *Media) string {
	t.Helper()
	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	media.View()
	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)
	return string(out)
}

// TestMediaEmptyLevelKeepsDividers checks that an empty level still draws the
// divider between the columns so the empty screen keeps the same structure as
// a filled one.
//
// TestMediaEmptyLevelKeepsDividers 检查空层仍画出列间分隔线，
// 空屏与有内容的屏保持同一结构。
func TestMediaEmptyLevelKeepsDividers(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	app.pages = []Page{media}
	app.currentPageIndex = 0
	root := mediaLevel{pinAccount: true}
	root.setLevelEntries([]mediaEntry{{name: "folder", kind: mediaEntryFolder}})
	child := mediaLevel{title: "child"}
	child.setLevelEntries(nil)
	media.levels = []mediaLevel{root, child}

	screen := captureMediaView(t, media)
	if !strings.Contains(screen, "│") {
		t.Fatal("the empty level draws no divider")
	}
}

// TestMediaSelectAdvance checks that the select key moves the cursor down
// one row and wraps back to the top at the end of the level.
//
// TestMediaSelectAdvance 检查选择键把光标下移一行，到层尾绕回顶部。
func TestMediaSelectAdvance(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	o := &Media{}
	level := mediaLevel{entries: []mediaEntry{{name: "a", kind: mediaEntrySong}, {name: "b", kind: mediaEntrySong}}}
	o.levels = []mediaLevel{level}
	o.selectAdvance()
	if o.currentLevel().cursor != 1 {
		t.Fatalf("cursor %d, want 1", o.currentLevel().cursor)
	}
	o.selectAdvance()
	if o.currentLevel().cursor != 0 {
		t.Fatalf("cursor %d, want the wrap back to 0", o.currentLevel().cursor)
	}
}

// TestListScrollbarUsesBoxGlyphs checks that the shared scrollbar renders
// with the box pair the playlist page uses, in every environment.
//
// TestListScrollbarUsesBoxGlyphs 检查共用滚动条在任何环境下都用
// 播放列表页的制表符组合。
func TestListScrollbarUsesBoxGlyphs(t *testing.T) {
	out := drawListScrollbar(10, 2, 5, 20, 0)
	if !strings.Contains(out, "│") {
		t.Fatal("the scrollbar track glyph is missing")
	}
	if !strings.Contains(out, "┃") {
		t.Fatal("the scrollbar thumb glyph is missing")
	}
	if strings.Contains(out, "#") {
		t.Fatal("the scrollbar falls back to the ASCII glyphs")
	}
}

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
	if got := cellWidth(name); got > accountNameMaxWidth {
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

// TestBrowsePositionReturnsOnReentry checks that leaving a local level
// records its cursor and scroll window and that entering the directory again
// lands on the same rows, the browse position memory of the original BM.
//
// TestBrowsePositionReturnsOnReentry 检查离开本地层时记下光标与滚动窗口，
// 再次进入同一目录落在同一位置，即原版 BM 的浏览位置记忆。
func TestBrowsePositionReturnsOnReentry(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	quietStdout(t)
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	dir := t.TempDir()
	for _, name := range []string{"a.mp3", "b.mp3", "c.mp3", "d.mp3", "e.mp3"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	media := newMediaTestPage(t)
	entry := mediaEntry{name: "lib", kind: mediaEntryLocalDir, path: dir}
	media.pushLocalLevel(entry)
	drainActions(t, media.app)
	level := media.currentLevel()
	level.cursor = 3
	level.offset = 2
	if !media.escapeBack() {
		t.Fatal("escape reported nothing to back out")
	}

	media.pushLocalLevel(entry)
	drainActions(t, media.app)
	level = media.currentLevel()
	if level.cursor != 3 || level.offset != 2 {
		t.Fatalf("re-entered at cursor %d offset %d, want 3 and 2", level.cursor, level.offset)
	}
}

// TestBrowsePositionClampsToShrunkLevel checks that a remembered position
// lands inside the rows a level holds now and lands only once, so a later
// refresh never pulls the cursor back.
//
// TestBrowsePositionClampsToShrunkLevel 检查记忆位置落在层现有的行内且只落一次，
// 后续刷新不会把光标拽回去。
func TestBrowsePositionClampsToShrunkLevel(t *testing.T) {
	o := &Media{}
	level := mediaLevel{title: "songs", playlistID: 7}
	level.setLevelEntries([]mediaEntry{{name: "a"}, {name: "b"}, {name: "c"}, {name: "d"}, {name: "e"}})
	level.cursor = 4
	level.offset = 3
	o.levels = []mediaLevel{{title: "root"}, level}
	if !o.popLevel() {
		t.Fatal("popLevel reported no level to drop")
	}

	shrunk := mediaLevel{title: "songs", playlistID: 7}
	shrunk.setLevelEntries([]mediaEntry{{name: "a"}, {name: "b"}})
	o.restoreBrowse(&shrunk)
	if shrunk.cursor != 1 || shrunk.offset != 1 {
		t.Fatalf("shrunk level landed at cursor %d offset %d, want 1 and 1", shrunk.cursor, shrunk.offset)
	}

	shrunk.cursor = 0
	applyBrowse(&shrunk)
	if shrunk.cursor != 0 {
		t.Fatalf("a second apply moved the cursor to %d, want it left alone", shrunk.cursor)
	}
}

// TestPauseForSwitchSettles checks that every switch press is accepted and
// that only the newest one decides whether the pause is undone. A superseded
// press, for example one stuck behind a dead network, never blocks that
// decision.
//
// TestPauseForSwitchSettles 检查每次切歌按键都被接受，且只有最新一次决定
// 是否撤销暂停。被顶替的按键，例如卡在断网上的那次，不会阻塞这个判定。
func TestPauseForSwitchSettles(t *testing.T) {
	app := &App{}
	stuck := app.pauseForSwitch()
	latest := app.pauseForSwitch()
	if stuck == latest {
		t.Fatal("switch presses share one token")
	}
	app.settleSwitch(latest, true)
	if app.switchPaused {
		t.Fatal("a stuck older press kept the pause of the newest one")
	}

	fresh := app.pauseForSwitch()
	app.settleSwitch(fresh, false)
	if app.switchPaused {
		t.Fatal("a successful switch left the pause flag set")
	}

	app.settleSwitch(stuck, true)
	if app.switchPaused {
		t.Fatal("a superseded press set the pause flag again")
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

// TestSendNotificationKeepsLast checks that rapid song changes collapse into
// one pending notification for the last song.
//
// TestSendNotificationKeepsLast 检查连续切歌合并为对最后那首的一条待发通知。
func TestSendNotificationKeepsLast(t *testing.T) {
	app := &App{}
	app.notificationsEnabled.Store(true)
	app.sendNotification(1, "first", "one", "")
	app.sendNotification(2, "last", "two", "")
	defer app.notifyTimer.Stop()
	app.notifyMu.Lock()
	defer app.notifyMu.Unlock()
	if app.notifyPending[0] != "last" || app.notifyPending[1] != "two" {
		t.Fatalf("pending %v, want the last song", app.notifyPending)
	}
}

// TestRegisterSearchSongs checks that search songs resolve like index songs
// and that colliding names get a song id suffix.
//
// TestRegisterSearchSongs 检查搜索歌曲与索引歌曲一样解析，重名加歌曲 ID 后缀。
func TestRegisterSearchSongs(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()
	ix := newOnlineIndex()
	first := ix.Register(idxTrack{id: 1, artists: "a", title: "t"})
	second := ix.Register(idxTrack{id: 2, artists: "a", title: "t"})
	if first.path == second.path {
		t.Fatal("colliding names share one path")
	}
	if _, ok := ix.SongForPath(first.path); !ok {
		t.Fatal("registered song does not resolve")
	}
}

// TestSearchCategoryEntries checks that a search result group builds its rows
// from the stored groups.
//
// TestSearchCategoryEntries 检查搜索结果分组按已存分组构行。
func TestSearchCategoryEntries(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()
	ix := newOnlineIndex()
	media := &Media{index: ix, searchData: &onlineSearch{
		songs:     []ncm.SongItem{{ID: 1, Name: "s", Artists: "a"}},
		artists:   []ncm.ArtistItem{{ID: 2, Name: "ar"}},
		albums:    []ncm.AlbumItem{{ID: 3, Name: "al"}},
		playlists: []ncm.PlaylistItem{{ID: 4, Name: "pl"}},
		lyrics:    []ncm.SongItem{{ID: 5, Name: "l", Artists: "a"}},
	}}
	for _, tc := range []struct {
		kind int
		want int
	}{
		{searchCatSongs, 1},
		{searchCatArtists, 1},
		{searchCatAlbums, 1},
		{searchCatPlaylists, 1},
		{searchCatLyrics, 1},
	} {
		_, entries := media.searchCategoryEntries(tc.kind)
		if len(entries) != tc.want {
			t.Fatalf("category %d has %d rows, want %d", tc.kind, len(entries), tc.want)
		}
	}
	if _, entries := media.searchCategoryEntries(99); entries != nil {
		t.Fatal("unknown category returned rows")
	}
}

// TestSpecialKeysAboveUnicode checks that the special key constants sit above
// every real character, so CJK and Cyrillic input is never mistaken for a
// special key.
//
// TestSpecialKeysAboveUnicode 检查特殊键常量高于所有真实字符，
// 中文与俄文输入不会被误判为特殊键。
func TestSpecialKeysAboveUnicode(t *testing.T) {
	if KeyArrowUp <= unicode.MaxRune {
		t.Fatalf("special keys collide with characters: %d", KeyArrowUp)
	}
	if KeyEnd <= unicode.MaxRune {
		t.Fatalf("special keys collide with characters: %d", KeyEnd)
	}
}

// TestUpdateCover checks that a late cover repaints only the song it belongs
// to and drops its cached cover result.
//
// TestUpdateCover 检查晚到的封面只重绘所属歌曲，并丢弃其封面缓存结果。
func TestUpdateCover(t *testing.T) {
	app := &App{currentSongPath: "song"}
	page := &PlayerPage{app: app, flacPath: "song", coverCacheValid: true}
	app.pages = []Page{page}
	app.updateCover("other")
	if !page.coverCacheValid {
		t.Fatal("cover cache of the current song was dropped for another song")
	}
	app.updateCover("song")
	if page.coverCacheValid {
		t.Fatal("late cover did not drop the cover cache")
	}
}

// TestRefreshLateCover checks that a cover arriving after the render asks for
// one repaint while an unchanged cover does not.
//
// TestRefreshLateCover 检查渲染后才到的封面请求一次重绘，未变的封面不请求。
func TestRefreshLateCover(t *testing.T) {
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()
	oldHook := onlineCoverFileFor
	defer func() { onlineCoverFileFor = oldHook }()
	onlineCoverFileFor = func(string) string { return "cover-a" }

	page := &PlayerPage{flacPath: "x", coverCacheValid: true, coverCacheFile: ""}
	if !page.refreshLateCover() {
		t.Fatal("late cover did not ask for a repaint")
	}
	if page.coverCacheValid {
		t.Fatal("late cover did not invalidate the render cache")
	}
	page.coverCacheValid = true
	page.coverCacheFile = "cover-a"
	if page.refreshLateCover() {
		t.Fatal("unchanged cover asked for a repaint")
	}
}

// TestCoverSchedulerPriority checks the download order: the playing song
// first, the upcoming one next, the daily batch last and only when idle, and
// orphan jobs outside the playlist dropped.
//
// TestCoverSchedulerPriority 检查下载顺序：正在播的歌最优先，其次是即将播的，
// 每日批量只在空闲时最后运行，播放列表外的孤儿任务被丢弃。
func TestCoverSchedulerPriority(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()
	app := &App{currentSongPath: "playing", onlineIndex: newOnlineIndex(), Playlist: []string{"playing", "listed"}}
	app.publishCoverPlaylist()
	s := &coverScheduler{app: app}
	s.cond = sync.NewCond(&s.mu)

	s.request(ncm.SongItem{ID: 1, CoverURL: "u"}, "", coverPriDaily)
	s.request(ncm.SongItem{ID: 3, CoverURL: "u"}, "skipped", coverPriPlaying)
	s.request(ncm.SongItem{ID: 2, CoverURL: "u"}, "playing", coverPriPlaying)
	s.request(ncm.SongItem{ID: 4, CoverURL: "u"}, "playing", coverPriUpcoming)
	s.request(ncm.SongItem{ID: 5, CoverURL: "u"}, "listed", coverPriUpcoming)

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, want := range []int64{2, 4, 5, 1} {
		job, ok := s.popLocked()
		if !ok || job.song.ID != want {
			t.Fatalf("next job %v, want song %d", job, want)
		}
	}
	if _, ok := s.popLocked(); ok {
		t.Fatal("queue not empty after the expected jobs")
	}
}

// TestRenderColumnsClearsEmptyScreen checks that an empty level stack still
// repaints every row, so the search screen leaves nothing of the tree behind.
//
// TestRenderColumnsClearsEmptyScreen 检查空层栈仍重绘每行，
// 搜索屏不留树的残影。
func TestRenderColumnsClearsEmptyScreen(t *testing.T) {
	media := &Media{}
	out := media.renderColumns(40, 5, nil)
	if out == "" {
		t.Fatal("empty level stack rendered nothing")
	}
	if got := strings.Count(out, "\x1b[K"); got != 5 {
		t.Fatalf("cleared %d rows, want 5", got)
	}
}

// TestSearchScreenIsItsOwnPage checks that the search input screen clears the
// screen and carries only its own furniture: the search title, the frame
// rules and the input line.
//
// TestSearchScreenIsItsOwnPage 检查搜索输入屏清屏后只带自己的家具：
// 搜索标题、边框线与输入行。
func TestSearchScreenIsItsOwnPage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	GlobalConfig.App.ProgressBarWidth = 20
	GlobalConfig.App.HelpLanguage = "zh"
	defer func() { GlobalConfig = old }()

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	media.levels = []mediaLevel{{entries: []mediaEntry{{name: "leftover tree row", kind: mediaEntryFolder}}}}
	media.savedLevels = media.levels
	media.levels = nil
	media.view = onlineViewSearch
	media.searchMode = searchOnline
	app.pages = []Page{media}
	app.currentPageIndex = 0

	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	media.View()
	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)

	screen := string(out)
	if !strings.Contains(screen, "\x1b[2J") {
		t.Fatal("search screen did not clear the screen")
	}
	if strings.Contains(screen, "leftover tree row") {
		t.Fatal("tree content leaked into the search screen")
	}
	if !strings.Contains(screen, "搜索") {
		t.Fatal("search screen misses its title")
	}
	if !strings.Contains(screen, "搜索: ") {
		t.Fatal("search screen misses its input line")
	}
	if !strings.Contains(screen, "█") {
		t.Fatal("search screen misses its caret")
	}
}

// useMediaSearchKeys installs the default media search keybindings for a test.
//
// useMediaSearchKeys 为测试安装默认的媒体库搜索按键。
func useMediaSearchKeys(t *testing.T) {
	t.Helper()
	old := GlobalConfig
	GlobalConfig = &Config{}
	GlobalConfig.App.HelpLanguage = "zh"
	GlobalConfig.Keymap.Global.CyclePages = Key{"tab"}
	GlobalConfig.Keymap.Media.Search = Key{"/", "f"}
	GlobalConfig.Keymap.Media.SearchMode.ConfirmSearch = Key{"enter"}
	GlobalConfig.Keymap.Media.SearchMode.EscapeSearch = Key{"esc"}
	GlobalConfig.Keymap.Media.SearchMode.SearchBackspace = Key{"backspace"}
	t.Cleanup(func() { GlobalConfig = old })
}

// quietStdout redirects the standard output to /dev/null so page redraws do
// not reach the terminal of the test run.
//
// quietStdout 把标准输出重定向到 /dev/null，页面重绘不再写进测试终端。
func quietStdout(t *testing.T) {
	t.Helper()
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	old := os.Stdout
	os.Stdout = devNull
	t.Cleanup(func() {
		os.Stdout = old
		devNull.Close()
	})
}

// drainActions runs the queued interface actions and keeps running them while
// background scans land, so a test observes the state after the workers
// finished instead of the loading placeholders.
//
// drainActions 执行排队的界面动作，并在后台扫描落地时继续执行，
// 使测试看到 worker 完成后的状态，而不是加载占位。
func drainActions(t *testing.T, app *App) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	idle := 0
	for time.Now().Before(deadline) && idle < 3 {
		if fn, ok := app.actions.pop(); ok {
			fn()
			idle = 0
			continue
		}
		idle++
		time.Sleep(5 * time.Millisecond)
	}
}

// waitAction takes one queued interface action and runs it.
//
// waitAction 取一个排队的界面动作并执行它。
func waitAction(t *testing.T, app *App) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn, ok := app.actions.pop(); ok {
			fn()
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no interface action arrived")
}

// newMediaTestPage builds a media page with a root level and an empty song
// level on top of it.
//
// newMediaTestPage 构建一个带根层和空歌曲层的媒体库页面。
func newMediaTestPage(t *testing.T, songs ...string) *Media {
	t.Helper()
	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), actions: newActionPump()}
	media := NewMedia(app)
	app.pages = []Page{media}
	app.currentPageIndex = 0
	app.mediaPage = media
	root := mediaLevel{pinAccount: true}
	root.setLevelEntries([]mediaEntry{{name: "root", kind: mediaEntryFolder}})
	media.levels = []mediaLevel{root}
	if len(songs) == 0 {
		return media
	}
	level := mediaLevel{title: "songs"}
	entries := make([]mediaEntry, 0, len(songs))
	for _, name := range songs {
		entries = append(entries, mediaEntry{name: name, kind: mediaEntrySong})
	}
	level.setLevelEntries(entries)
	media.levels = append(media.levels, level)
	return media
}

// TestSearchFiltersSongLevelInPlace checks that the search input on a song
// level filters that level in place: typing hides the other rows, enter closes
// the input and keeps the filter, and the next escape restores every row.
//
// TestSearchFiltersSongLevelInPlace 检查歌曲层上的搜索输入就地过滤该层：
// 输入隐藏其余行，enter 关闭输入并保留过滤，下一次 esc 恢复全部行。
func TestSearchFiltersSongLevelInPlace(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	quietStdout(t)

	media := newMediaTestPage(t, "gamma", "alpha", "beta")
	media.HandleKey('/')
	if media.searchMode != searchFilter {
		t.Fatalf("search mode %d, want the filter input", media.searchMode)
	}
	if media.view != onlineViewTree {
		t.Fatal("the filter search left the tree view")
	}
	for _, r := range "alp" {
		media.HandleKey(r)
	}
	time.Sleep(2 * filterSettle)
	drainActions(t, media.app)
	level := media.currentLevel()
	if len(level.entries) != 1 || level.entries[0].name != "alpha" {
		t.Fatalf("filtered rows %v, want only alpha", level.entries)
	}
	if len(level.base) != 3 {
		t.Fatalf("base holds %d rows, want all 3", len(level.base))
	}

	media.HandleKey(KeyEnter)
	if media.searchMode != searchNone {
		t.Fatal("enter kept the input open")
	}
	if got := len(media.currentLevel().entries); got != 1 {
		t.Fatalf("enter left %d rows, want the filter kept", got)
	}

	if !media.escapeBack() {
		t.Fatal("escape reported nothing to back out")
	}
	if got := len(media.currentLevel().entries); got != 3 {
		t.Fatalf("escape left %d rows, want all 3", got)
	}
	if media.currentLevel().filter != "" {
		t.Fatal("escape kept the filter")
	}
}

// TestFilterInputEscapeKeepsQuery checks that escape closes the filter input
// with the query kept, and that reopening the input restores that query.
//
// TestFilterInputEscapeKeepsQuery 检查 esc 关闭过滤输入并保留查询，
// 再次打开输入框时恢复该查询。
func TestFilterInputEscapeKeepsQuery(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	quietStdout(t)

	media := newMediaTestPage(t, "alpha", "beta")
	media.HandleKey('/')
	for _, r := range "bet" {
		media.HandleKey(r)
	}
	time.Sleep(2 * filterSettle)
	drainActions(t, media.app)
	media.HandleKey('\x1b')
	if media.searchMode != searchNone {
		t.Fatal("escape kept the input open")
	}
	if got := len(media.currentLevel().entries); got != 1 {
		t.Fatalf("escape left %d rows, want the filter kept", got)
	}
	media.HandleKey('/')
	if media.searchQuery != "bet" {
		t.Fatalf("query %q, want the last query", media.searchQuery)
	}
}

// TestSearchFiltersLocalLevelInPlace checks that the search input on a local
// directory level filters the files of that directory instead of searching the
// whole library.
//
// TestSearchFiltersLocalLevelInPlace 检查本地目录层上的搜索输入过滤该目录的文件，
// 而不是搜整个音乐库。
func TestSearchFiltersLocalLevelInPlace(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	quietStdout(t)

	dir := t.TempDir()
	for _, name := range []string{"alpha.mp3", "beta.mp3"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	media := newMediaTestPage(t)
	media.pushLocalLevel(mediaEntry{name: "lib", kind: mediaEntryLocalDir, path: dir})
	drainActions(t, media.app)
	if got := len(media.currentLevel().entries); got != 2 {
		t.Fatalf("local level holds %d rows, want 2", got)
	}

	media.HandleKey('/')
	for _, r := range "bet" {
		media.HandleKey(r)
	}
	time.Sleep(2 * filterSettle)
	drainActions(t, media.app)
	level := media.currentLevel()
	if len(level.entries) != 1 || level.entries[0].name != "beta.mp3" {
		t.Fatalf("filtered rows %v, want only beta.mp3", level.entries)
	}
	if len(media.levels) != 2 {
		t.Fatalf("level stack holds %d levels, want 2", len(media.levels))
	}

	media.HandleKey('\x1b')
	if media.searchMode != searchNone {
		t.Fatal("escape kept the input open")
	}
	if !media.escapeBack() {
		t.Fatal("escape reported nothing to back out")
	}
	if got := len(media.currentLevel().entries); got != 2 {
		t.Fatalf("escape left %d rows, want 2", got)
	}
}

// TestSearchAtRootOpensOnlineScreen checks that the search key on the root
// level opens the online search screen and that escape closes its input first
// and leaves the screen on the second press.
//
// TestSearchAtRootOpensOnlineScreen 检查根层上的搜索键打开在线搜索屏，
// 第一次 esc 关闭其输入框，第二次 esc 离开搜索屏。
func TestSearchAtRootOpensOnlineScreen(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	quietStdout(t)

	media := newMediaTestPage(t)
	media.HandleKey('/')
	if media.view != onlineViewSearch || media.searchMode != searchOnline {
		t.Fatalf("view %d mode %d, want the online search screen", media.view, media.searchMode)
	}
	if len(media.levels) != 0 {
		t.Fatalf("search screen holds %d levels, want none", len(media.levels))
	}

	media.HandleKey('a')
	if media.searchQuery != "a" {
		t.Fatalf("query %q, want a", media.searchQuery)
	}
	if len(media.levels) != 0 {
		t.Fatal("typing on the search screen filtered a tree level")
	}

	media.HandleKey('\x1b')
	if media.searchMode != searchNone || media.view != onlineViewSearch {
		t.Fatal("escape left the search screen together with the input")
	}

	media.HandleKey('/')
	if media.searchQuery != "" {
		t.Fatalf("query %q, want an empty query for the next search", media.searchQuery)
	}
	if len(media.levels) != 0 {
		t.Fatal("the next search built a tree level on the search screen")
	}
	media.HandleKey('\x1b')

	if !media.escapeBack() {
		t.Fatal("escape reported nothing to back out")
	}
	if media.view != onlineViewTree {
		t.Fatal("escape did not leave the search screen")
	}
	if len(media.levels) != 1 {
		t.Fatalf("tree holds %d levels, want the parked root", len(media.levels))
	}
}

// useMediaPickKeys installs the key bindings the tree picker needs.
//
// useMediaPickKeys 装上树选择器需要的键位。
func useMediaPickKeys(t *testing.T) {
	t.Helper()
	useMediaSearchKeys(t)
	GlobalConfig.Keymap.Media.PlaylistEdit = Key{"E"}
	GlobalConfig.Keymap.Media.NavUp = Key{"k"}
	GlobalConfig.Keymap.Media.NavDown = Key{"j"}
	GlobalConfig.Keymap.Media.NavEnterDir = Key{"l"}
	GlobalConfig.Keymap.Media.NavExitDir = Key{"h"}
	GlobalConfig.Keymap.Media.PlaySong = Key{"enter"}
	GlobalConfig.Keymap.Media.Edit.Exit = Key{"esc"}
	GlobalConfig.Keymap.Media.Edit.Select = Key{"space"}
}

// newMediaSearchResultsPage builds a media page on the search screen with one
// song result under the cursor.
//
// newMediaSearchResultsPage 构建一个处于搜索屏、光标落在一首歌结果上的媒体库页面。
func newMediaSearchResultsPage(t *testing.T) *Media {
	t.Helper()
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchData = &onlineSearch{query: "q", songs: []ncm.SongItem{{ID: 11, Artists: "A", Name: "T"}}}
	media.levels = []mediaLevel{searchScopeLevel("Search: q")}
	media.pushSearchCategory(searchCatSongs)
	return media
}

// TestSearchResultsScreenReopensSearchBox checks that the search key is the
// one way back into the search input once the screen shows results: it
// reopens the input with the query kept for editing.
//
// TestSearchResultsScreenReopensSearchBox 检查搜索屏有结果后搜索键是回到
// 搜索输入的唯一入口：它重开输入框，查询保留可编辑。
func TestSearchResultsScreenReopensSearchBox(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaPickKeys(t)
	quietStdout(t)

	media := newMediaSearchResultsPage(t)
	media.searchQuery = "q"
	media.HandleKey('f')
	if media.searchMode != searchOnline {
		t.Fatalf("search mode %d, want the search input", media.searchMode)
	}
	if media.searchQuery != "q" {
		t.Fatalf("query %q, want q kept", media.searchQuery)
	}
	if media.searchInputPos != 1 {
		t.Fatalf("input position %d, want the end of the query", media.searchInputPos)
	}
}

// TestPickModeSelectsResultAndOpensTree checks that the playlist edit key on a
// search result opens the media tree to the right of the results with that
// result already selected, and that escape drops the tree and keeps the
// result.
//
// TestPickModeSelectsResultAndOpensTree 检查在搜索结果上按歌单编辑键会打开
// 媒体库树到结果右侧，且该结果已被选中；esc 丢掉树并保留结果。
func TestPickModeSelectsResultAndOpensTree(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaPickKeys(t)
	quietStdout(t)

	media := newMediaSearchResultsPage(t)
	base := len(media.levels)
	media.HandleKey('E')
	if !media.pickMode {
		t.Fatal("the playlist edit key did not open the tree picker")
	}
	if len(media.levels) != base+1 {
		t.Fatalf("tree holds %d levels, want %d", len(media.levels), base+1)
	}
	if media.pickEntry.kind != mediaEntrySong {
		t.Fatalf("picked kind %d, want a song", media.pickEntry.kind)
	}
	for _, entry := range media.levels[base].entries {
		if entry.kind == mediaEntryAccount {
			t.Fatal("the picker tree kept the account row")
		}
	}
	results := media.levels[base-1]
	entry, ok := entryAtCursor(&results)
	if !ok {
		t.Fatal("the search result level lost its cursor row")
	}
	if !media.rowMarked(results, entry, nil) {
		t.Fatal("the picked search result is not marked")
	}

	media.HandleKey('\x1b')
	if media.pickMode {
		t.Fatal("escape left the tree picker open")
	}
	if len(media.levels) != base {
		t.Fatalf("levels %d, want the %d of the search results", len(media.levels), base)
	}
	if media.rowMarked(results, entry, nil) {
		t.Fatal("the pick mark survived the picker")
	}
}

// TestPickModeEnterNeedsATarget checks that enter on a level that is neither a
// playlist nor a local directory reports it instead of acting.
//
// TestPickModeEnterNeedsATarget 检查 enter 落在既非歌单也非本地目录的层上时会
// 提示，而不是执行动作。
func TestPickModeEnterNeedsATarget(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaPickKeys(t)
	quietStdout(t)

	media := newMediaSearchResultsPage(t)
	media.HandleKey('E')
	media.HandleKey(KeyEnter)
	if media.status == "" {
		t.Fatal("enter on the tree root reported nothing")
	}
	if media.download == nil {
		t.Fatal("the media page lost its downloader")
	}
}

// TestInitLeavesSearchScreen checks that a page switch back to the media page
// drops the search screen and the search input, so typed keys reach the tree
// again.
//
// TestInitLeavesSearchScreen 检查切回媒体库页面时丢弃搜索屏与搜索输入，
// 按键重新作用于树。
func TestInitLeavesSearchScreen(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	quietStdout(t)

	media := newMediaTestPage(t, "alpha")
	media.HandleKey('/')
	media.HandleKey('a')
	media.Init()
	if media.view != onlineViewTree {
		t.Fatal("Init kept the search screen")
	}
	if media.searchMode != searchNone {
		t.Fatal("Init kept the search input")
	}
	if len(media.levels) != 2 {
		t.Fatalf("levels after Init %d, want the parked tree", len(media.levels))
	}
	media.HandleKey('a')
	if media.searchQuery != "" {
		t.Fatal("a typed key still reached the search input")
	}
}

// TestFooterTextKeepsSearchScreenEmpty checks that the footer of the search
// screen does not build the tree root beside the results.
//
// TestFooterTextKeepsSearchScreenEmpty 检查搜索屏的页脚不在结果旁构建树根层。
func TestFooterTextKeepsSearchScreenEmpty(t *testing.T) {
	useMediaSearchKeys(t)
	media := &Media{view: onlineViewSearch}
	if got := media.footerText(nil); got != "" {
		t.Fatalf("footer %q, want empty", got)
	}
	if len(media.levels) != 0 {
		t.Fatal("footer built a level on the search screen")
	}
}

// TestSearchPageCycleOnlyOnMedia checks that tab passes through while the
// media search input is active and stays a query character elsewhere.
//
// TestSearchPageCycleOnlyOnMedia 检查媒体库搜索输入激活时 tab 放行，
// 其他情况 tab 不算查询字符也不切页。
func TestSearchPageCycleOnlyOnMedia(t *testing.T) {
	useMediaSearchKeys(t)
	media := &Media{}
	if !allowsSearchPageCycle(media, '\t') {
		t.Fatal("tab is blocked on the media page")
	}
	if allowsSearchPageCycle(&PlayList{}, '\t') {
		t.Fatal("tab passed through on the playlist page")
	}
	if allowsSearchPageCycle(media, '/') {
		t.Fatal("a query key passed as a page cycle")
	}
}

// TestLateSearchResultsKeepTheTree checks that results arriving after the
// search ended are dropped: they never touch the tree levels or the data of a
// newer search.
//
// TestLateSearchResultsKeepTheTree 检查搜索结束才到达的结果被丢弃：
// 它们不碰树中的层，也不碰新搜索的数据。
func TestLateSearchResultsKeepTheTree(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	quietStdout(t)

	media := newMediaTestPage(t, "alpha")
	before := len(media.levels)
	data := &onlineSearch{query: "x"}
	gen := media.searchGen
	media.clearSearchCache()
	applied := media.mergeSearchResult(gen, data, func(d *onlineSearch) {
		d.songs = []ncm.SongItem{{ID: 1, Name: "s", Artists: "a"}}
	})
	if applied {
		t.Fatal("a late result batch landed after the search ended")
	}
	if len(data.songs) != 0 {
		t.Fatal("a late result batch touched the data")
	}
	if len(media.levels) != before {
		t.Fatalf("late results left %d levels, want %d", len(media.levels), before)
	}
}

// TestMediaPageDropsFrameRules checks that the media page draws no frame rules
// and starts its first list row right under the title.
//
// TestMediaPageDropsFrameRules 检查媒体库页面不画上下横线，
// 第一行列表紧贴标题下方。
func TestMediaPageDropsFrameRules(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	app.pages = []Page{media}
	app.currentPageIndex = 0
	root := mediaLevel{pinAccount: true}
	root.setLevelEntries([]mediaEntry{{name: "row", kind: mediaEntryFolder}})
	media.levels = []mediaLevel{root}

	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	media.View()
	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)
	screen := string(out)

	if strings.Contains(screen, strings.Repeat("─", 20)) {
		t.Fatal("the media page still draws a frame rule")
	}
	if !strings.Contains(screen, "\x1b[2;1H\x1b[K") {
		t.Fatal("the first list row is not on row 2")
	}
	if !strings.Contains(screen, "● row") {
		t.Fatal("the row is missing from the list")
	}
}

// TestIconSetFillsMediaDefaults checks that an icon set that only overrides one
// glyph keeps the built-in media glyphs and that the override wins.
//
// TestIconSetFillsMediaDefaults 检查只覆盖一个图标的图标集保留内置媒体图标，
// 且覆盖值生效。
func TestIconSetFillsMediaDefaults(t *testing.T) {
	config := &Config{App: AppConfig{Icons: "custom"}}
	config.Icons = map[string]IconsConfig{
		"custom": {Play: "P", MediaSong: "X"},
	}
	resolveIconSet(config)
	if config.ActiveIcons == nil {
		t.Fatal("no active icon set resolved")
	}
	if got := config.ActiveIcons.Play; got != "P" {
		t.Fatalf("play icon %q, want the override", got)
	}
	if got := config.ActiveIcons.MediaSong; got != "X" {
		t.Fatalf("song icon %q, want the override", got)
	}
	if got := config.ActiveIcons.MediaFolder; got != "●" {
		t.Fatalf("folder icon %q, want the built-in glyph", got)
	}
}

// TestMediaIconComesFromTheActiveSet checks that the media tree reads its
// glyphs from the active icon set and falls back to defaults for the rest.
//
// TestMediaIconComesFromTheActiveSet 检查媒体库树从当前图标集取字符，
// 其余图标用默认值。
func TestMediaIconComesFromTheActiveSet(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	GlobalConfig.App.Icons = "custom"
	GlobalConfig.Icons = map[string]IconsConfig{
		"custom": {MediaFolder: "F", MediaSong: "S"},
	}
	resolveIconSet(GlobalConfig)

	media := NewMedia(&App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()})
	if got := media.iconFor(mediaEntry{kind: mediaEntryFolder}); got != "F" {
		t.Fatalf("folder icon %q, want F", got)
	}
	if got := media.iconFor(mediaEntry{kind: mediaEntrySong}); got != "S" {
		t.Fatalf("song icon %q, want S", got)
	}
	if got := media.iconFor(mediaEntry{kind: mediaEntryPlaylist}); got != "☰" {
		t.Fatalf("playlist icon %q, want the built-in glyph", got)
	}
}

// TestScaleCoverColor checks that a lyric tier color keeps the hue of the
// cover color at its brightness and never rises above its share of the
// original luma, so dark covers keep every tier below their own text.
//
// TestScaleCoverColor 检查歌词层级颜色保留封面色相、落在自己的亮度，
// 且不超过原亮度的一定比例，暗封面下各层都低于正文本身。
func TestScaleCoverColor(t *testing.T) {
	want := func(r8, g8, b8 int, target, ratio float64) float64 {
		return min(target, colorLuma(r8, g8, b8)*ratio)
	}
	r, g, b := scaleCoverColor(200, 200, 200, lyricTransLuma, 0.3)
	if got := colorLuma(r, g, b); math.Abs(got-want(200, 200, 200, lyricTransLuma, 0.3)) > 1 {
		t.Fatalf("gray luma %.1f, want %.1f", got, want(200, 200, 200, lyricTransLuma, 0.3))
	}
	r, g, b = scaleCoverColor(255, 160, 0, lyricTransLuma, 0.3)
	if r <= g || g <= b {
		t.Fatalf("orange lost its hue: %d,%d,%d", r, g, b)
	}
	r, g, b = scaleCoverColor(0, 0, 255, lyricTransLuma, 0.3)
	if r != 0 || g != 0 || b <= 0 {
		t.Fatalf("saturated blue lost its hue: %d,%d,%d", r, g, b)
	}
	bright := colorLuma(200, 200, 200)
	context := colorLuma(scaleCoverColor(200, 200, 200, lyricContextLuma, 0.4))
	activeTrans := colorLuma(scaleCoverColor(200, 200, 200, lyricActiveTransLuma, 0.75))
	trans := colorLuma(scaleCoverColor(200, 200, 200, lyricTransLuma, 0.3))
	if !(bright > activeTrans && activeTrans > context && context > trans) {
		t.Fatalf("bright cover tiers out of order: %.0f %.0f %.0f %.0f", bright, activeTrans, context, trans)
	}
	dark := colorLuma(40, 40, 40)
	dContext := colorLuma(scaleCoverColor(40, 40, 40, lyricContextLuma, 0.4))
	dActiveTrans := colorLuma(scaleCoverColor(40, 40, 40, lyricActiveTransLuma, 0.75))
	dTrans := colorLuma(scaleCoverColor(40, 40, 40, lyricTransLuma, 0.3))
	if !(dark > dActiveTrans && dActiveTrans > dContext && dContext > dTrans) {
		t.Fatalf("dark cover tiers out of order: %.0f %.0f %.0f %.0f", dark, dActiveTrans, dContext, dTrans)
	}
}

// TestTransColorCodeFallback checks that the translation rows use the cover
// color only when the cover decided it.
//
// TestTransColorCodeFallback 检查翻译行仅在封面决定颜色时使用该颜色。
func TestTransColorCodeFallback(t *testing.T) {
	page := &PlayerPage{useCoverColor: true, coverColorR: 200, coverColorG: 100, coverColorB: 50}
	if got := page.transColorCode(); got != "\x1b[90m\x1b[2m" {
		t.Fatalf("color %q, want the dim gray fallback", got)
	}
	page.coverColorFromCover = true
	if got := page.transColorCode(); !strings.HasPrefix(got, "\x1b[38;2;") {
		t.Fatalf("color %q, want a true color code", got)
	}
	page.useCoverColor = false
	if got := page.transColorCode(); got != "\x1b[90m\x1b[2m" {
		t.Fatalf("color %q, want the dim gray fallback while the text is forced white", got)
	}
}

// TestAnalyzeCoverColorSources checks that the cover color reports whether the
// cover itself decided it.
//
// TestAnalyzeCoverColorSources 检查封面颜色报告它是否由封面本身决定。
func TestAnalyzeCoverColorSources(t *testing.T) {
	useMediaSearchKeys(t)

	bright := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			bright.Set(x, y, color.RGBA{R: 255, G: 160, A: 255})
		}
	}
	r, g, b, ok := analyzeCoverColorSources(bright)
	if !ok {
		t.Fatal("a bright cover reported no color")
	}
	if r != 255 || g != 160 || b != 0 {
		t.Fatalf("bright cover color %d,%d,%d", r, g, b)
	}

	dark := image.NewRGBA(image.Rect(0, 0, 4, 4))
	if _, _, _, ok := analyzeCoverColorSources(dark); ok {
		t.Fatal("a black cover reported a color")
	}
}

// TestLyricTranslationUsesCoverColor checks that the lyric translation rows
// take the dark cover color instead of the fixed gray.
//
// TestLyricTranslationUsesCoverColor 检查歌词翻译行使用封面深色，
// 不用固定灰色。
func TestLyricTranslationUsesCoverColor(t *testing.T) {
	useMediaSearchKeys(t)

	page := &PlayerPage{
		app:                 &App{},
		useCoverColor:       true,
		coverColorFromCover: true,
		showTrans:           true,
		coverColorR:         255,
		coverColorG:         160,
		coverColorB:         0,
	}
	page.lyrics = playerLyrics{
		state: lyricsReady,
		lines: []ncm.LyricLine{{Text: "line", Trans: "trans"}},
	}

	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	page.drawLyricsWindow(1, 4, 20, 20, page.getColorCode())
	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)

	screen := string(out)
	if !strings.Contains(screen, page.transColorCode()) {
		t.Fatal("the translation row misses the cover color")
	}
	if strings.Contains(screen, "\x1b[90m\x1b[2m") {
		t.Fatal("the translation row still uses the fixed gray")
	}
	if !strings.Contains(screen, "trans") {
		t.Fatal("the translation text is missing")
	}
}

// TestCoverAnalysisImageIsSmall checks that the color analysis runs on an
// image no larger than coverAnalyzeSize, whatever the cover size is.
//
// TestCoverAnalysisImageIsSmall 检查取色在不超过 coverAnalyzeSize 的图像上
// 运行，与封面尺寸无关。
func TestCoverAnalysisImageIsSmall(t *testing.T) {
	big := image.NewRGBA(image.Rect(0, 0, 1200, 900))
	small := coverAnalysisImage(big)
	if small.Bounds().Dx() > coverAnalyzeSize || small.Bounds().Dy() > coverAnalyzeSize {
		t.Fatalf("analysis image %v, want at most %d on each side", small.Bounds(), coverAnalyzeSize)
	}

	tiny := image.NewRGBA(image.Rect(0, 0, 8, 8))
	if coverAnalysisImage(tiny) != image.Image(tiny) {
		t.Fatal("an image within the limit was resized")
	}
}

// TestAnalyzeCoverColorOnLargeGradient checks that a large gradient cover still
// yields a color through the small analysis image.
//
// TestAnalyzeCoverColorOnLargeGradient 检查大尺寸渐变封面经小图分析后仍能给出颜色。
func TestAnalyzeCoverColorOnLargeGradient(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 800, 800))
	for y := range 800 {
		for x := range 800 {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: 120, B: 40, A: 255})
		}
	}
	r, g, b, ok := analyzeCoverColorSources(img)
	if !ok {
		t.Fatal("the gradient cover reported no color")
	}
	if r%16 != 0 && r != 255 || g%16 != 0 || b%16 != 0 {
		t.Fatalf("color %d,%d,%d, want quantized channels", r, g, b)
	}
}

// TestTextLyricsLayoutKeepsThreeNameRows checks that the plain text lyric
// layout keeps the original three row song info when the height allows and
// collapses to one song line when it does not.
//
// TestTextLyricsLayoutKeepsThreeNameRows 检查纯文本歌词版式在高度足够时保留
// 原有的三行歌名信息，高度不敷时收为一行歌名。
func TestTextLyricsLayoutKeepsThreeNameRows(t *testing.T) {
	old := GlobalConfig
	GlobalConfig = &Config{App: AppConfig{ProgressBarWidth: 40}}
	defer func() { GlobalConfig = old }()

	p := &PlayerPage{app: &App{}, flacPath: filepath.Join("music", "Artist - Title.mp3")}
	tall := captureTextLayout(t, func() { p.drawTextLyricsLayout(80, 24) })
	if strings.Contains(tall, "Title - Artist") {
		t.Fatal("the tall layout shows the one line song form")
	}
	if !strings.Contains(tall, "Title") || !strings.Contains(tall, "Artist") {
		t.Fatal("the tall layout misses the three row song info")
	}
	short := captureTextLayout(t, func() { p.drawTextLyricsLayout(80, 8) })
	if !strings.Contains(short, "Title - Artist") {
		t.Fatal("the short layout misses the one line song form")
	}
}

// captureTextLayout runs one player layout renderer and returns the captured
// terminal output.
//
// captureTextLayout 运行一次播放器版式渲染，返回捕获的终端输出。
func captureTextLayout(t *testing.T, draw func()) string {
	t.Helper()
	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	draw()
	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)
	return string(out)
}

// TestPlaylistRecoveryFollowsPlayingSong checks that dropping the playing
// song schedules the playlist recovery while keeping it does not.
//
// TestPlaylistRecoveryFollowsPlayingSong 检查移除正在播的歌会调度播放列表恢复，
// 保留它则不会。
func TestPlaylistRecoveryFollowsPlayingSong(t *testing.T) {
	app := &App{actions: newActionPump(), player: &audioPlayer{}}
	app.currentSongPath = "playing"
	app.setPlaylist([]string{"other"})
	if app.recoveryTimer == nil {
		t.Fatal("dropping the playing song scheduled no recovery")
	}
	app.cancelPlaylistRecovery()
	app.setPlaylist([]string{"playing", "other"})
	if app.recoveryTimer != nil {
		t.Fatal("keeping the playing song scheduled a recovery")
	}
}

// TestToggleSelectRemovesSelectedSong checks that the select key adds a
// missing song and removes one that is already in the playlist, so the media
// page can drop rows like the playlist page does.
//
// TestToggleSelectRemovesSelectedSong 检查选择键加入缺失的歌并移出已在列表的歌，
// 媒体库页因此能像播放列表页一样删行。
func TestToggleSelectRemovesSelectedSong(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{App: AppConfig{Storage: filepath.Join(t.TempDir(), "storage.json")}}
	defer func() {
		flushStorageWrites()
		GlobalConfig = old
	}()

	app := &App{actions: newActionPump(), LibraryPath: t.TempDir()}
	media := &Media{app: app}
	app.pages = []Page{media}
	app.currentPageIndex = 0
	song := mediaEntry{name: "a", kind: mediaEntrySong, track: idxTrack{path: "a.mp3"}}
	media.levels = []mediaLevel{{entries: []mediaEntry{song}}}

	media.toggleCursor()
	if !slices.Contains(app.Playlist, "a.mp3") {
		t.Fatal("the select key did not add the song")
	}
	media.toggleCursor()
	if slices.Contains(app.Playlist, "a.mp3") {
		t.Fatal("the select key did not remove the selected song")
	}
}

// TestIsNetworkFailure separates network failures from content failures, so
// only content problems skip a song.
//
// TestIsNetworkFailure 区分网络失败与内容失败，只有内容问题才跳歌。
func TestIsNetworkFailure(t *testing.T) {
	if !isNetworkFailure(errors.New("dial tcp: i/o timeout")) {
		t.Fatal("a timeout not treated as a network failure")
	}
	if !isNetworkFailure(errStreamStall) {
		t.Fatal("a stall not treated as a network failure")
	}
	if isNetworkFailure(errors.New("song 1 has no downloadable url at level exhigh")) {
		t.Fatal("a missing url treated as a network failure")
	}
	if isNetworkFailure(nil) {
		t.Fatal("nil treated as a network failure")
	}
}

// TestLyricTranslationAvailable checks that the lyric translation rows only
// open in the Chinese interface.
//
// TestLyricTranslationAvailable 检查歌词翻译行只在中文界面开放。
func TestLyricTranslationAvailable(t *testing.T) {
	old := GlobalConfig
	defer func() { GlobalConfig = old }()
	GlobalConfig = &Config{App: AppConfig{HelpLanguage: "zh"}}
	if !lyricTranslationAvailable() {
		t.Fatal("the Chinese interface hides the lyric translation")
	}
	GlobalConfig = &Config{App: AppConfig{HelpLanguage: "ja"}}
	if lyricTranslationAvailable() {
		t.Fatal("another interface offers the lyric translation")
	}
}

// TestSearchScreenDrawsScopeColumn 检查搜索屏在输入阶段就画出左侧范围列，
// 且树根不混进来。
func TestSearchScreenDrawsScopeColumn(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	media.view = onlineViewSearch
	media.searchMode = searchOnline

	screen := captureMediaView(t, media)
	if !strings.Contains(screen, "歌曲") {
		t.Fatal("the typing screen misses the search scope column")
	}
	if strings.Contains(screen, "我的音乐") {
		t.Fatal("the tree root leaked into the typing screen")
	}
}

// TestSearchScopeColumnStaysLeftAndWide 检查结果分组与详情层都打开后，
// 范围列仍排在最左且宽度有余量。
func TestSearchScopeColumnStaysLeftAndWide(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	media.view = onlineViewSearch
	media.levels = []mediaLevel{
		searchScopeLevel("搜索: q"),
		{entries: []mediaEntry{{name: strings.Repeat("歌", 40), kind: mediaEntrySong}}},
		{entries: []mediaEntry{{name: strings.Repeat("曲", 40), kind: mediaEntrySong}}},
	}

	geoms, _ := media.planColumns(80)
	if len(geoms) < 2 {
		t.Fatalf("scope column collapsed, %d columns left", len(geoms))
	}
	if geoms[0].x != 1 {
		t.Fatalf("scope column starts at %d, want 1", geoms[0].x)
	}
	if geoms[0].width < searchScopeMinWidth {
		t.Fatalf("scope column width %d, want at least %d", geoms[0].width, searchScopeMinWidth)
	}
}

// TestCursorRowHighlightExtendsPastName 检查光标行的白色框在名字右侧
// 延伸 cursorRowPad 列。
func TestCursorRowHighlightExtendsPastName(t *testing.T) {
	out := drawColumnCell(1, 12, 1, rowText{prefix: "● ", first: "歌曲"}, "\x1b[7m", true, false, nameWidths{}, 0)
	if !strings.Contains(out, "● 歌曲  \x1b[0m") {
		t.Fatalf("cursor box does not extend past the name: %q", out)
	}
}

// TestSearchScopeRowBoxExtendsLeft 检查搜索范围列每行左侧留出两列空白、
// 文字右移，白色框从列首开始并向左盖过图标。
func TestSearchScopeRowBoxExtendsLeft(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	geom := mediaGeometry{x: 1, width: 12, col: searchScopeLevel("搜索: q"), nameWidths: nameWidths{}}
	out := media.drawMediaRow(geom, 0, false, true, nil, 10, 0)
	if !strings.Contains(out, "\x1b[7m  ● 歌曲") {
		t.Fatalf("scope row box does not extend left: %q", out)
	}
}

// TestRootCursorBoxExtendsLeft 检查媒体库根目录列放得下完整名字，
// 光标白色框从列首开始并向左盖过图标。
func TestRootCursorBoxExtendsLeft(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)
	root := mediaLevel{pinAccount: true}
	root.setLevelEntries([]mediaEntry{{name: "我的音乐", kind: mediaEntryFolder}})
	media.levels = []mediaLevel{root}

	geoms, _ := media.planColumns(80)
	if len(geoms) != 1 {
		t.Fatalf("root renders %d columns, want 1", len(geoms))
	}
	widths := nameDisplayWidths(media.nameDisplayMode, levelFileNames(media.levels[0].entries))
	full := media.columnContentWidth(media.levels[0], widths)
	if geoms[0].width < full {
		t.Fatalf("root column width %d, want at least the content width %d", geoms[0].width, full)
	}
	out := media.drawMediaRow(geoms[0], 0, false, true, nil, 10, 0)
	if !strings.Contains(out, "\x1b[7m  ") {
		t.Fatalf("root cursor box does not extend left: %q", out)
	}
}

// TestReadonlyPlaylistRowIcon checks that a playlist row the account cannot
// modify wears the readonly icon while an own playlist keeps the playlist icon.
//
// TestReadonlyPlaylistRowIcon 检查账号无法修改的歌单行用只读图标，
// 自己的歌单保持歌单图标。
func TestReadonlyPlaylistRowIcon(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	t.Cleanup(func() { GlobalConfig = old })

	media := NewMedia(&App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()})
	if got := media.iconFor(mediaEntry{kind: mediaEntryPlaylist, trackID: 1, readonly: true}); got != "●" {
		t.Fatalf("readonly playlist icon = %q, want the dot", got)
	}
	if got := media.iconFor(mediaEntry{kind: mediaEntryPlaylist, trackID: 1}); got != "☰" {
		t.Fatalf("own playlist icon = %q, want the playlist glyph", got)
	}
}

// TestSearchBackKeyStaysOnTheScreen checks that the back key never leaves the
// search screen: it steps out of a result category and stops at the scope
// column, where only esc and tab leave the screen.
//
// TestSearchBackKeyStaysOnTheScreen 检查退回键从不离开搜索屏：
// 它退出结果分组并停在范围列，离屏只用 esc 与 tab。
func TestSearchBackKeyStaysOnTheScreen(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchMode = searchNone
	media.levels = []mediaLevel{
		searchScopeLevel("搜索: q"),
		{title: "songs", entries: []mediaEntry{{name: "s", kind: mediaEntrySong}}},
	}

	media.navExitDir()
	if media.view != onlineViewSearch || len(media.levels) != 1 {
		t.Fatalf("the back key left the category wrongly: view=%d levels=%d", media.view, len(media.levels))
	}
	media.navExitDir()
	if media.view != onlineViewSearch {
		t.Fatal("the back key left the search screen")
	}
	if len(media.levels) != 1 {
		t.Fatalf("the back key dropped the scope column: %d", len(media.levels))
	}
	media.escapeBack()
	if media.view != onlineViewTree {
		t.Fatal("esc did not leave the search screen")
	}
}

// TestPickerBackAtRootClosesPicker checks that the left key closes the tree
// picker at its root and puts the cursor back on the search results without
// opening the search bar.
//
// TestPickerBackAtRootClosesPicker 检查左键在根层关闭树选择器，
// 光标回到搜索结果，不打开搜索栏。
func TestPickerBackAtRootClosesPicker(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "q"
	media.levels = []mediaLevel{searchScopeLevel("搜索: q")}
	media.pickMode = true
	media.pickBaseLevels = len(media.levels)
	media.levels = append(media.levels, media.buildPickRootLevel())

	media.pickBack()
	if media.pickMode {
		t.Fatal("the picker stayed open at its root")
	}
	if media.searchMode != searchNone {
		t.Fatalf("search mode %d, the search bar opened without the search key", media.searchMode)
	}
	if len(media.levels) != 1 {
		t.Fatalf("%d levels survived the close, want only the search results", len(media.levels))
	}
}

// TestPickFinishKeepsFeedback checks that closing the picker after a commit
// keeps the feedback on the search screen and drops the pick levels at once.
//
// TestPickFinishKeepsFeedback 检查提交后关闭选择器时反馈留在搜索屏，
// 选择器的层一次性丢掉。
func TestPickFinishKeepsFeedback(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "q"
	media.levels = []mediaLevel{searchScopeLevel("搜索: q")}
	media.pickMode = true
	media.pickBaseLevels = len(media.levels)
	media.levels = append(media.levels, media.buildPickRootLevel())

	media.pickFinish("done")
	if media.pickMode {
		t.Fatal("the picker stayed open after the commit")
	}
	if media.status != "done" {
		t.Fatalf("the feedback %q did not survive the close", media.status)
	}
	if len(media.levels) != 1 {
		t.Fatalf("the pick levels survived: %d levels", len(media.levels))
	}
}

// TestPickerThemeIsOrange checks that the tree picker wears the orange theme
// and never the cyan of the playlist edit mode.
//
// TestPickerThemeIsOrange 检查树选择器用橙色主题，不用歌单编辑模式的青色。
func TestPickerThemeIsOrange(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "q"
	media.levels = []mediaLevel{searchScopeLevel("搜索: q")}
	media.pickMode = true
	media.pickBaseLevels = len(media.levels)
	media.levels = append(media.levels, media.buildPickRootLevel())

	screen := captureMediaView(t, media)
	if !strings.Contains(screen, pickThemeColor) {
		t.Fatal("the picker draws no orange")
	}
	if strings.Contains(screen, editThemeColor) {
		t.Fatal("the picker wears the edit mode cyan")
	}
}

// TestClearSearchCacheDropsTracks checks that ending a search drops the cached
// playlist contents from the memory, the failure records and the index
// directory, so the cache never outlives the search.
//
// TestClearSearchCacheDropsTracks 检查搜索结束时歌单内容缓存从内存、失败记录
// 与索引目录一并删掉，缓存不活过填它的那次搜索。
func TestClearSearchCacheDropsTracks(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.index.standalone[7] = &idxPlaylist{id: 7, loaded: true, tracks: []idxTrack{{id: 1}}}
	media.index.failed[7] = time.Now()
	media.searchWarmed = map[int64]bool{7: true}
	media.previewLoads = map[previewKey]*previewLoad{{kind: mediaEntryAlbum}: {loaded: true}}

	media.clearSearchCache()
	if media.searchWarmed != nil {
		t.Fatal("the session map survived the clear")
	}
	if media.previewLoads != nil {
		t.Fatal("the preview cache survived the clear")
	}
	if pl := media.index.Playlist(7); pl != nil && pl.loaded {
		t.Fatal("the cached playlist stayed loaded")
	}
	if media.index.FetchFailed(7) {
		t.Fatal("the failure record survived the clear")
	}
}

// TestSearchPageNext checks the paging bookkeeping of one result group: page
// zero must land first, one fetch runs at a time, a short page ends the
// results, and the pages stop at the group total and at the page cap.
//
// TestSearchPageNext 检查一个结果组的翻页记账：首页必须先到、一次只抓一页、
// 短页说明结果到头、翻页在组总数与页数上限处停止。
func TestSearchPageNext(t *testing.T) {
	data := &onlineSearch{}
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("page zero still in flight asks for page %d, want -1", got)
	}
	data.pages[searchCatSongs] = 1
	data.totals[searchCatSongs] = 250
	data.songs = make([]ncm.SongItem, searchResultLimit)
	if got := searchPageNext(data, searchCatSongs); got != 1 {
		t.Fatalf("next page = %d, want 1", got)
	}
	data.paging[searchCatSongs] = true
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("a fetch in flight still asks for page %d, want -1", got)
	}
	data.paging[searchCatSongs] = false
	data.totals[searchCatSongs] = 0
	data.songs = data.songs[:20]
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("a short page still asks for page %d, want -1", got)
	}
	data.songs = make([]ncm.SongItem, 3*searchResultLimit)
	data.totals[searchCatSongs] = 90
	data.pages[searchCatSongs] = 3
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("every result loaded still asks for page %d, want -1", got)
	}
	data.totals[searchCatSongs] = 10000
	data.pages[searchCatSongs] = searchResultPages
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("the page cap reached still asks for page %d, want -1", got)
	}
	if got := searchPageNext(nil, searchCatSongs); got != -1 {
		t.Fatalf("no search data asks for page %d, want -1", got)
	}
}

// TestParseSearchInputRecognizesDirect checks the direct query recognition
// the FNE parseInput does: a share link carries its kind, a plain numeric id
// takes the search type and a keyword reports no hit.
//
// TestParseSearchInputRecognizesDirect 检查 FNE 的 parseInput 直指查询识别：
// 分享链接自带类型，纯数字 id 取搜索类型，关键词不报命中。
func TestParseSearchInputRecognizesDirect(t *testing.T) {
	cases := []struct {
		text string
		kind int
		id   int64
	}{
		{"https://music.163.com/song?id=347230", searchCatSongs, 347230},
		{"https://music.163.com/album?id=32311", searchCatAlbums, 32311},
		{"http://music.163.com/playlist?id=7001", searchCatPlaylists, 7001},
		{"https://music.163.com/artist?id=10559", searchCatArtists, 10559},
		{"347230", searchCatLyrics, 347230},
	}
	for _, c := range cases {
		direct := parseSearchInput(c.text, searchCatLyrics)
		if direct == nil || direct.kind != c.kind || direct.id != c.id {
			t.Fatalf("parseSearchInput(%q) = %+v, want kind %d id %d", c.text, direct, c.kind, c.id)
		}
	}
	for _, text := range []string{"", "hello", "song 123", "-347230", "12a"} {
		if direct := parseSearchInput(text, searchCatSongs); direct != nil {
			t.Fatalf("parseSearchInput(%q) = %+v, want no hit", text, direct)
		}
	}
}

// TestSubmitSearchFetchesOneScope checks that one submit fetches the scope
// under the cursor alone, one request at a time like the FNE search, and
// records the fetch word.
//
// TestSubmitSearchFetchesOneScope 检查一次提交只抓光标处的范围，
// 与 FNE 搜索一样一次一个请求，并记下抓取词。
func TestSubmitSearchFetchesOneScope(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchType = searchCatSongs
	media.submitOnlineSearch("hello")
	data := media.searchData
	if data == nil || data.kw != "hello" {
		t.Fatal("the submit did not record the fetch word")
	}
	if !data.paging[searchCatSongs] {
		t.Fatal("the scope under the cursor did not start its fetch")
	}
	for _, searchType := range [...]int{searchCatArtists, searchCatAlbums, searchCatPlaylists, searchCatLyrics} {
		if data.paging[searchType] || data.pages[searchType] != 0 {
			t.Fatalf("scope %d fetched along with the songs scope", searchType)
		}
	}
}

// TestSubmitSearchDirectLinkSkipsKeywordFetch checks that a direct link
// opens its entity at once and records the fetch word of the FNE doSearch
// without starting a keyword fetch: no scope fetches until the cursor asks
// for one.
//
// TestSubmitSearchDirectLinkSkipsKeywordFetch 检查直指链接立即打开其实体，
// 并记下 FNE 的 doSearch 的抓取词，但不开关键词抓取：光标要之前
// 任何范围都不抓。
func TestSubmitSearchDirectLinkSkipsKeywordFetch(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchType = searchCatSongs
	media.submitOnlineSearch("https://music.163.com/album?id=32311")
	data := media.searchData
	if data == nil || data.kw != "32311" {
		t.Fatalf("the direct link search record is %+v, want the fetch word 32311", data)
	}
	for _, searchType := range [...]int{searchCatSongs, searchCatArtists, searchCatAlbums, searchCatPlaylists, searchCatLyrics} {
		if data.paging[searchType] || data.pages[searchType] != 0 {
			t.Fatalf("scope %d started a keyword fetch on a direct link", searchType)
		}
	}
	if len(media.levels) == 0 || !media.levels[0].isSearch {
		t.Fatal("a direct link lost the search scope level")
	}
}

// TestScopeCursorSwitchesSearchGroup checks that moving the scope cursor to
// another result group starts its search at once, one request at a time.
//
// TestScopeCursorSwitchesSearchGroup 检查范围光标移到另一个结果组立即
// 开搜该组，一次一个请求。
func TestScopeCursorSwitchesSearchGroup(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchType = searchCatSongs
	media.submitOnlineSearch("hello")
	media.levels = []mediaLevel{searchScopeLevel("Search: hello")}
	media.moveCursor(2)
	if media.searchType != searchCatAlbums {
		t.Fatalf("search type %d, want albums", media.searchType)
	}
	if !media.searchData.paging[searchCatAlbums] {
		t.Fatal("the scope under the cursor did not start its fetch")
	}
}

// TestSearchCursorStopsAtEdges checks that the cursor of a search screen level
// stops at the first and the last row instead of wrapping, because the loaded
// last row of a paged result is not its true end, while a plain level still
// wraps around.
//
// TestSearchCursorStopsAtEdges 检查搜索屏的层光标在首行与末行停住而不循环，
// 因为分页结果已载的末行不是真正的最后行；普通层保持循环。
func TestSearchCursorStopsAtEdges(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	group := mediaLevel{title: "songs", searchGroup: true, searchType: searchCatSongs}
	group.setLevelEntries([]mediaEntry{
		{name: "a", kind: mediaEntryFolder},
		{name: "b", kind: mediaEntryFolder},
		{name: "c", kind: mediaEntryFolder},
	})
	media.levels = append(media.levels, group)

	media.moveCursor(-1)
	if got := media.currentLevel().cursor; got != 0 {
		t.Fatalf("cursor %d moved above the first row of a search group, want 0", got)
	}
	media.currentLevel().cursor = 2
	media.moveCursor(1)
	if got := media.currentLevel().cursor; got != 2 {
		t.Fatalf("cursor %d moved past the loaded last row of a search group, want 2", got)
	}

	plain := mediaLevel{title: "plain"}
	plain.setLevelEntries([]mediaEntry{
		{name: "one", kind: mediaEntryFolder},
		{name: "two", kind: mediaEntryFolder},
	})
	media.levels = []mediaLevel{plain}
	media.moveCursor(-1)
	if got := media.currentLevel().cursor; got != 1 {
		t.Fatalf("cursor %d after moving up from the top row of a plain level, want the wrap to 1", got)
	}
}

// TestEditModeKeepsTheCursor checks that entering the playlist edit mode
// keeps the cursor at the position it was browsing, so the screen never
// bounces back to the root.
//
// TestEditModeKeepsTheCursor 检查进入歌单编辑模式时把光标留在浏览处，
// 画面不弹回根目录。
func TestEditModeKeepsTheCursor(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t, "song")
	media.levels = append(media.levels, mediaLevel{title: "more"})
	before := len(media.levels)

	media.enterEditMode()
	if !media.editMode {
		t.Fatal("the edit mode did not open")
	}
	if len(media.levels) != before {
		t.Fatalf("the edit mode kept %d levels, want the browse position %d", len(media.levels), before)
	}
	if media.currentLevel().title != "more" {
		t.Fatalf("the cursor sits on %q, want the level it was browsing", media.currentLevel().title)
	}
}

// TestCursorGutterStaysOnLeftmostColumn checks that the blank gutter of the
// cursor box lives on the leftmost column only: the rows of the current
// column start at their column edge, so nothing shifts when the cursor walks
// to the next level.
//
// TestCursorGutterStaysOnLeftmostColumn 检查光标框的留白只在最左列：
// 当前列的行从列边开始，光标进下一层时行不平移。
func TestCursorGutterStaysOnLeftmostColumn(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{{name: "AAAA", kind: mediaEntryFolder}})
	media.editMode = true
	media.levels = append(media.levels, mediaLevel{title: "cat"})
	media.levels[1].setLevelEntries([]mediaEntry{{name: "BBBB", kind: mediaEntryFolder}})

	screen := captureMediaView(t, media)
	withGutter := regexp.MustCompile(`\x1b\[2;1H(?:\x1b\[[0-9;]*m)*  ● AAAA`)
	if !withGutter.MatchString(screen) {
		t.Fatal("the leftmost column lost its 2 column gutter")
	}
	withoutGutter := regexp.MustCompile(`\x1b\[2;22H(?:\x1b\[[0-9;]*m)*● BBBB`)
	if !withoutGutter.MatchString(screen) {
		t.Fatal("the current column rows still shift right behind a gutter")
	}
}

// TestPreviewShowsAlbumAndArtistRows checks that an album or artist row
// previews its cached songs and falls back to the loading placeholder before
// the songs land.
//
// TestPreviewShowsAlbumAndArtistRows 检查专辑行与歌手行预览显示缓存的曲目，
// 曲目到达前显示加载占位。
func TestPreviewShowsAlbumAndArtistRows(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.previewLoads = map[previewKey]*previewLoad{
		{kind: mediaEntryAlbum, trackID: 9}: {
			rows:   []mediaEntry{{name: "song", kind: mediaEntrySong}},
			loaded: true,
		},
	}

	rows, ok := media.previewChildren(mediaEntry{kind: mediaEntryAlbum, trackID: 9})
	if !ok || len(rows) != 1 || rows[0].name != "song" {
		t.Fatalf("the album preview holds %d rows %v, want the cached song", len(rows), ok)
	}
	rows, ok = media.previewChildren(mediaEntry{kind: mediaEntryArtist, trackID: 3})
	if !ok || len(rows) != 1 || rows[0].kind != mediaEntryLoading {
		t.Fatalf("the artist preview holds %d rows %v, want the loading placeholder", len(rows), ok)
	}
}

// TestFetchFailedExpires checks that a failed playlist load silences the
// preview only for the cooldown, so a rate limited burst retries on a later
// visit instead of staying empty forever.
//
// TestFetchFailedExpires 检查失败的歌单加载只把预览静音一个冷却时间，
// 被限流的一阵请求在之后的访问里重试，不再永远为空。
func TestFetchFailedExpires(t *testing.T) {
	useEditTestConfig(t)
	ix := newOnlineIndex()
	ix.failed[7] = time.Now()
	if !ix.FetchFailed(7) {
		t.Fatal("a fresh failure does not silence the preview")
	}
	ix.failed[8] = time.Now().Add(-2 * fetchRetryAfter)
	if ix.FetchFailed(8) {
		t.Fatal("an expired failure still silences the preview")
	}
	if _, ok := ix.failed[8]; ok {
		t.Fatal("the expired failure record was not dropped")
	}
}

// TestRootLikedEntryIsMyLikedMusic checks that the root level names the liked
// playlist 我喜欢的音乐 instead of the server name that carries the account
// name, in the media tree and in the picker alike.
//
// TestRootLikedEntryIsMyLikedMusic 检查根层把喜欢的歌单命名为「我喜欢的音乐」，
// 不用带账号名的服务端名字，媒体库与选择器一致。
func TestRootLikedEntryIsMyLikedMusic(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.index.playlists = []idxPlaylist{{id: 5, name: "xxx喜欢的音乐"}}

	entries := media.rootEntries()
	if entries[0].name != "我喜欢的音乐" {
		t.Fatalf("the liked root row is %q, want 我喜欢的音乐", entries[0].name)
	}
	root := media.buildPickRootLevel()
	if root.entries[0].name != "我喜欢的音乐" {
		t.Fatalf("the picker root row is %q, want 我喜欢的音乐", root.entries[0].name)
	}
}

// TestSameQueryReusesTheSearchCache checks that running the same query again
// shows the cached rows at once and keeps the cache of that search alive: no
// fetch restarts, no generation moves and nothing is dropped.
//
// TestSameQueryReusesTheSearchCache 检查同一查询再搜时立即显示缓存结果，
// 该搜索的缓存保持存活：不重开抓取、世代不动、什么都不丢。
func TestSameQueryReusesTheSearchCache(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchData = &onlineSearch{
		query: "q",
		songs: []ncm.SongItem{{ID: 11, Artists: "A", Name: "T"}},
	}
	media.searchWarmed = map[int64]bool{7: true}
	media.previewLoads = map[previewKey]*previewLoad{{kind: mediaEntryAlbum}: {loaded: true}}
	gen := media.searchGen

	media.submitOnlineSearch("q")
	if media.searchData == nil || media.searchData.query != "q" || len(media.searchData.songs) != 1 {
		t.Fatal("the cached rows did not survive the same query")
	}
	if media.searchWarmed == nil || media.previewLoads == nil {
		t.Fatal("the same query dropped the warm caches")
	}
	if media.searchGen != gen {
		t.Fatal("the same query moved the generation and killed the fetches of the search")
	}
	if len(media.levels) != 1 {
		t.Fatalf("the results tree holds %d levels, want only the scope", len(media.levels))
	}
}

// TestPickCommitTargetsFolderRows checks that the commit lands on the folder
// row under the cursor: a readonly playlist refuses, the daily row refuses
// and a plain row reports that no target sits under the cursor.
//
// TestPickCommitTargetsFolderRows 检查提交落在光标处的文件夹行上：
// 只读歌单拒绝，每日推荐行拒绝，普通行提示光标下没有目标。
func TestPickCommitTargetsFolderRows(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.pickEntry = mediaEntry{name: "s", kind: mediaEntrySong}
	level := &media.levels[0]
	level.setLevelEntries([]mediaEntry{
		{name: "ro", kind: mediaEntryPlaylist, trackID: 7, readonly: true},
		{name: "daily", kind: mediaEntryPlaylist, trackID: dailyPlaylistID},
		{name: "song", kind: mediaEntrySong, trackID: 3},
	})

	level.cursor = 0
	media.pickCommit()
	if media.status != editReadonlyText() {
		t.Fatalf("the readonly folder reported %q", media.status)
	}
	level.cursor = 1
	media.pickCommit()
	if !strings.Contains(media.status, "每日推荐") {
		t.Fatalf("the daily row reported %q", media.status)
	}
	level.cursor = 2
	media.pickCommit()
	if !strings.Contains(media.status, "歌单或本地目录") {
		t.Fatalf("the plain row reported %q", media.status)
	}
}

// TestPrepareCoverNormalizesSize checks that every cover normalizes to the
// same square before it scales to a layout, the way the original BM does, so
// a tiny cover fills the frame like a huge one.
//
// TestPrepareCoverNormalizesSize 检查每张封面缩放前都归一化为同样的正方形，
// 与原版 BM 一致，小图与大图一样占满画框。
func TestPrepareCoverNormalizesSize(t *testing.T) {
	useEditTestConfig(t)
	GlobalConfig.App.EnableFolderCovers = true
	dir := t.TempDir()
	small := image.NewRGBA(image.Rect(0, 0, 32, 32))
	f, err := os.Create(filepath.Join(dir, "cover.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, small); err != nil {
		t.Fatal(err)
	}
	f.Close()

	result := prepareCover(filepath.Join(dir, "song.mp3"))
	if result.img == nil {
		t.Fatal("the folder cover did not load")
	}
	if result.norm.Bounds().Dx() != 960 || result.norm.Bounds().Dy() != 960 {
		t.Fatalf("the normalized cover is %v, want 960x960", result.norm.Bounds())
	}
}

// TestPickerRootMatchesTreeRoot checks that the picker root column wears the
// tree root style: the narrow root width and the left gutter of the cursor
// box, so the two roots look the same.
//
// TestPickerRootMatchesTreeRoot 检查选择器根列用树根列的样式：窄根列宽与
// 光标框留白，两个根层看起来一致。
func TestPickerRootMatchesTreeRoot(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "q"
	media.levels = []mediaLevel{searchScopeLevel("搜索: q")}
	media.pickMode = true
	media.pickBaseLevels = len(media.levels)
	root := media.buildPickRootLevel()
	root.setLevelEntries([]mediaEntry{{name: "AAAA", kind: mediaEntryFolder}})
	media.levels = append(media.levels, root)

	geoms, _ := media.planColumns(80)
	if len(geoms) < 2 {
		t.Fatalf("the picker shows %d columns, want the scope and the root", len(geoms))
	}
	if geoms[1].width != 20 {
		t.Fatalf("the picker root column is %d wide, want the tree root width 20", geoms[1].width)
	}
	screen := captureMediaView(t, media)
	withGutter := regexp.MustCompile(`\x1b\[\d+;\d+H(?:\x1b\[[0-9;]*m)*  ● AAAA`)
	if !withGutter.MatchString(screen) {
		t.Fatal("the picker root rows lost their 2 column gutter")
	}

	group := mediaLevel{title: "songs", searchGroup: true, searchType: searchCatSongs}
	group.setLevelEntries([]mediaEntry{{name: "hit.mp3", kind: mediaEntrySong}})
	target := mediaLevel{title: "我的歌单"}
	target.setLevelEntries([]mediaEntry{{name: "pl1", kind: mediaEntryPlaylist, trackID: 5}})
	media.levels = []mediaLevel{media.levels[0], group, media.levels[1], target}
	media.pickBaseLevels = 2

	geoms, _ = media.planColumns(120)
	if len(geoms) != 4 {
		t.Fatalf("the deep picker shows %d columns, want 4", len(geoms))
	}
	if geoms[1].width != 36 {
		t.Fatalf("the searched rows column is %d wide, want the navigation width 36", geoms[1].width)
	}
	if geoms[2].width != 20 || !geoms[2].root {
		t.Fatalf("the pick root column is %d wide root %v, want the tree root style", geoms[2].width, geoms[2].root)
	}

	narrow, _ := media.planColumns(80)
	names := make([]string, 0, len(narrow))
	for _, geom := range narrow {
		names = append(names, geom.col.title)
	}
	if len(narrow) != 2 || names[0] != "songs" || names[1] != "我的歌单" {
		t.Fatalf("the narrow picker keeps %v, want the searched rows and the target column", names)
	}
}

// TestForceLeaveSearchKeys checks that ctrl+c force closes the online search
// page and that tab closes it before the page cycle switches away, so no
// search state outlives a forced exit.
//
// TestForceLeaveSearchKeys 检查 ctrl+c 强制关闭在线搜索屏，
// tab 先关闭搜索屏再切页，强制退出不留搜索状态。
func TestForceLeaveSearchKeys(t *testing.T) {
	useMediaSearchKeys(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "q"
	media.searchData = &onlineSearch{query: "q"}
	media.levels = []mediaLevel{searchScopeLevel("搜索: q")}

	if !forceLeaveSearch(media, '\x03') {
		t.Fatal("ctrl+c did not take the force close")
	}
	if media.view != onlineViewTree {
		t.Fatal("ctrl+c kept the search page open")
	}

	media.view = onlineViewSearch
	media.levels = []mediaLevel{searchScopeLevel("搜索: q")}
	if forceLeaveSearch(media, '\t') {
		t.Fatal("tab swallowed the key instead of letting the page cycle take it")
	}
	if media.view != onlineViewTree {
		t.Fatal("tab kept the search page open")
	}
}

// TestOnlineFailureMarkExpires checks that the corrupted mark of an online
// path expires after the cooldown and clears its attempt count, so a rate
// limited burst recovers on a later visit.
//
// TestOnlineFailureMarkExpires 检查在线路径的损坏标记在冷却后过期并清空失败
// 计数，被限流的一阵请求在之后的访问里恢复。
func TestOnlineFailureMarkExpires(t *testing.T) {
	a := &App{
		corruptedFiles: make(map[string]bool),
		corruptedAt:    make(map[string]time.Time),
		onlineAttempts: make(map[string]int),
	}
	a.corruptedFiles["p"] = true
	a.corruptedAt["p"] = time.Now().Add(-2 * fetchRetryAfter)
	a.onlineAttempts["p"] = 2
	if a.IsFileCorrupted("p") {
		t.Fatal("an expired mark still reports corrupted")
	}
	if a.corruptedFiles["p"] || a.onlineAttempts["p"] != 0 {
		t.Fatal("the expired mark or its attempts survived")
	}
}

// TestPickerNarrowKeepsResultsAndRoot checks that the narrowest picker rows
// keep the searched rows and the pick root: the searched rows shrink to the
// scope width instead of giving way.
//
// TestPickerNarrowKeepsResultsAndRoot 检查最窄的选择器保留搜出的行与根层：
// 搜出的行缩到范围列宽度而不是让位。
func TestPickerNarrowKeepsResultsAndRoot(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "q"
	group := mediaLevel{title: "songs", searchGroup: true, searchType: searchCatSongs}
	group.setLevelEntries([]mediaEntry{{name: "hit.mp3", kind: mediaEntrySong}})
	media.levels = []mediaLevel{searchScopeLevel("搜索: q"), group}
	media.pickMode = true
	media.pickBaseLevels = 2
	root := media.buildPickRootLevel()
	root.setLevelEntries([]mediaEntry{{name: "我的歌单", kind: mediaEntryFolder}})
	media.levels = append(media.levels, root)

	geoms, _ := media.planColumns(35)
	if len(geoms) != 2 {
		t.Fatalf("the narrowest picker keeps %d columns, want the results and the root", len(geoms))
	}
	if geoms[0].col.title != "songs" || geoms[0].width != 12 {
		t.Fatalf("the searched rows column is %q wide %d, want the scope width 12", geoms[0].col.title, geoms[0].width)
	}
	if geoms[1].col.title != "" || geoms[1].width != 20 || !geoms[1].root {
		t.Fatalf("the pick root column is %q wide %d root %v, want the tree root style", geoms[1].col.title, geoms[1].width, geoms[1].root)
	}
}

// TestRequestRedrawCoalescesBursts checks that a burst of background batches
// queues one repaint inside the coalesce window, so streaming results keep the
// screen responsive.
//
// TestRequestRedrawCoalescesBursts 检查一阵后台批次在合并窗口内只排一次重绘，
// 流式结果不压垮画面。
func TestRequestRedrawCoalescesBursts(t *testing.T) {
	app := &App{actions: newActionPump()}
	app.requestRedraw()
	app.requestRedraw()
	app.requestRedraw()
	time.Sleep(3 * redrawCoalesce)
	count := 0
	for {
		_, ok := app.actions.pop()
		if !ok {
			break
		}
		count++
	}
	if count != 1 {
		t.Fatalf("the burst queued %d repaints, want 1", count)
	}
}

// TestPickAddSongsReportsExisting checks that songs already in the target
// playlist are reported as already there and never sent to the server.
//
// TestPickAddSongsReportsExisting 检查目标歌单已有的歌报告为已有，不送服务端。
func TestPickAddSongsReportsExisting(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.pickMode = true
	media.pickBaseLevels = len(media.levels)
	media.index.storeTracks(5, "我的歌单", []ncm.SongItem{{ID: 1, Name: "s", Artists: "a"}})

	media.pickAddSongs(5, "s", []mediaEntry{{name: "s", kind: mediaEntrySong, trackID: 1}})
	if media.status != "已有" {
		t.Fatalf("the existing song reported %q, want 已有", media.status)
	}
	if media.pickMode {
		t.Fatal("the picker stayed open after the feedback")
	}
}

// TestRowSpillsIntoEmptySpace checks that a name runs past the column edge
// only where no divider stands: the lone column without a preview shows the
// name in full and every name beside a divider stops before it, in the browse
// mode and in the playlist edit mode alike.
//
// TestRowSpillsIntoEmptySpace 检查名字只在没有分隔线处越过列边：
// 无预览的独列完整显示，分隔线旁的名字停在线前，
// 浏览模式与歌单编辑模式一致。
func TestRowSpillsIntoEmptySpace(t *testing.T) {
	useEditTestConfig(t)
	long := strings.Repeat("A", 36)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{{name: long, kind: mediaEntryFolder}})

	screen := captureMediaView(t, media)
	if !strings.Contains(screen, long) {
		t.Fatal("the lone row did not spill into the empty space")
	}

	child := mediaLevel{title: "child"}
	child.setLevelEntries([]mediaEntry{{name: "x", kind: mediaEntrySong}})
	media.levels = append(media.levels, child)
	screen = captureMediaView(t, media)
	if strings.Contains(screen, long) {
		t.Fatal("the row with a neighbour crossed the divider")
	}

	media.levels = []mediaLevel{*root, {title: "empty"}}
	screen = captureMediaView(t, media)
	if strings.Contains(screen, long) {
		t.Fatal("the row beside a blank column crossed the divider")
	}

	media.editMode = true
	media.editSel = make(map[string]bool)
	screen = captureMediaView(t, media)
	if strings.Contains(screen, long) {
		t.Fatal("the edit mode crossed the divider")
	}

	media.levels = media.levels[:1]
	screen = captureMediaView(t, media)
	if !strings.Contains(screen, long) {
		t.Fatal("the edit mode truncated a row without a divider")
	}
}

// TestSearchAlignedRowsWidenIntoBlankSpace checks that the aligned rows of
// the search results show both name fields in full while the right side holds
// no content: the overflow budget widens the whole aligned layout.
//
// TestSearchAlignedRowsWidenIntoBlankSpace 检查搜索结果的对齐行在右侧没有
// 内容时两个名称字段都完整显示：溢出预算加宽整个对齐版面。
func TestSearchAlignedRowsWidenIntoBlankSpace(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchQuery = "zhouyang"
	media.nameDisplayMode = nameDisplayAlign
	media.levels = []mediaLevel{
		searchScopeLevel("搜索: zhouyang"),
		{title: "歌曲"},
	}
	media.levels[1].setLevelEntries([]mediaEntry{
		{name: "宣子,包子Musasada - The Way I Still Love You.mp3", kind: mediaEntrySong, trackID: 1},
	})

	screen := captureMediaView(t, media)
	if !strings.Contains(screen, "宣子,包子Musasada") {
		t.Fatal("the first name field did not widen into the blank space")
	}
	if !strings.Contains(screen, "The Way I Still Love You") {
		t.Fatal("the second name field did not widen into the blank space")
	}
}

// TestEditCreateRefusesRoot checks that the create input never opens on the
// root level or anywhere the logic forbids a new row.
//
// TestEditCreateRefusesRoot 检查根层与逻辑不允许处不打开新建输入。
func TestEditCreateRefusesRoot(t *testing.T) {
	useMediaSearchKeys(t)
	media := newMediaTestPage(t)
	media.editMode = true

	media.editCreate()
	if media.createActive {
		t.Fatal("the root level opened the create input")
	}
	if !strings.Contains(media.status, "不能新建") {
		t.Fatalf("the refusal reported %q, want the reason", media.status)
	}
}

// TestEditCreateFolderOnLocalDir checks that a local directory level takes the
// input and that the confirmed name becomes one folder in that directory.
//
// TestEditCreateFolderOnLocalDir 检查本地目录层收下输入，
// 确认的名字在该目录下变成一个文件夹。
func TestEditCreateFolderOnLocalDir(t *testing.T) {
	useMediaSearchKeys(t)
	dir := t.TempDir()
	media := newMediaTestPage(t)
	media.editMode = true
	media.levels = append(media.levels, mediaLevel{title: "local", dirPath: dir})

	media.editCreate()
	if !media.createActive || !media.createFolder {
		t.Fatal("the local directory level did not open the folder input")
	}
	for _, r := range "new folder" {
		if r == ' ' {
			r = ' '
		}
		media.handleCreateKey(r)
	}
	media.handleCreateKey(KeyEnter)
	if media.createActive {
		t.Fatal("the input stayed open after the confirmation")
	}
	if _, err := os.Stat(filepath.Join(dir, "new folder")); err != nil {
		t.Fatalf("the new folder is missing: %v", err)
	}
}

// TestEditCreatePlaylistOnAccountList checks that the account playlist list
// takes the input for a new playlist and nothing else does.
//
// TestEditCreatePlaylistOnAccountList 检查账号歌单列表层收下新建歌单的输入，
// 其余层级不收。
func TestEditCreatePlaylistOnAccountList(t *testing.T) {
	useMediaSearchKeys(t)
	media := newMediaTestPage(t)
	media.editMode = true
	media.levels = append(media.levels, mediaLevel{title: "我的歌单", accountList: true})

	media.editCreate()
	if !media.createActive || media.createFolder {
		t.Fatal("the account playlist list did not open the playlist input")
	}
	media.handleCreateKey('\x1b')
	if media.createActive {
		t.Fatal("esc did not close the input")
	}
}

// TestRebuildRootFollowsSessionMode checks that the media root rebuilds around
// the session mode: the music directory in the offline-only player and the
// account tree in the full one.
//
// TestRebuildRootFollowsSessionMode 检查媒体库根层跟随会话模式重建：
// 纯离线播放器是音乐目录，完整模式是带账号的树。
func TestRebuildRootFollowsSessionMode(t *testing.T) {
	useEditTestConfig(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mp3"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	media := newMediaTestPage(t)
	media.app.LibraryPath = dir

	media.app.offlineMode = true
	media.rebuildRoot()
	if len(media.levels) != 1 || media.levels[0].dirPath != dir {
		t.Fatalf("the offline root is %+v, want the music directory", media.levels)
	}
	if got := len(media.levels[0].entries); got != 1 {
		t.Fatalf("the offline root holds %d rows, want the one song", got)
	}

	media.app.offlineMode = false
	media.rebuildRoot()
	if len(media.levels) != 1 || media.levels[0].dirPath != "" {
		t.Fatalf("the online root is %+v, want the account tree", media.levels)
	}
}

// TestPickAcceptsArtistResults checks that an artist result opens the tree
// picker like a song, a playlist and an album do.
//
// TestPickAcceptsArtistResults 检查歌手结果像歌、歌单与专辑一样打开树选择器。
func TestPickAcceptsArtistResults(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	level := mediaLevel{title: "artists"}
	level.setLevelEntries([]mediaEntry{{name: "a", kind: mediaEntryArtist, trackID: 1}})
	media.levels = []mediaLevel{level}

	media.enterPickMode()
	if !media.pickMode {
		t.Fatalf("the artist result reported %q, want the picker open", media.status)
	}
}

// TestPickCommitCreatesPlaylistOnList checks that an album or an artist
// result on the account playlist list creates a playlist of its own name
// there, while a song result still reports that the target is wrong.
//
// TestPickCommitCreatesPlaylistOnList 检查专辑或歌手结果落在账号歌单列表上时
// 在该处建同名歌单，歌曲结果仍报告目标不对。
func TestPickCommitCreatesPlaylistOnList(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.pickMode = true
	level := mediaLevel{title: "playlists", accountList: true}
	level.setLevelEntries([]mediaEntry{{name: "f", kind: mediaEntryFolder}})
	media.levels = []mediaLevel{level}

	media.pickEntry = mediaEntry{name: "a", kind: mediaEntryArtist, trackID: 1}
	media.pickCommit()
	if strings.Contains(media.status, "歌单或本地目录") {
		t.Fatalf("the artist result reported %q on the playlist list", media.status)
	}

	media.pickEntry = mediaEntry{name: "al", kind: mediaEntryAlbum, trackID: 2}
	media.pickCommit()
	if strings.Contains(media.status, "歌单或本地目录") {
		t.Fatalf("the album result reported %q on the playlist list", media.status)
	}

	media.pickEntry = mediaEntry{name: "s", kind: mediaEntrySong, trackID: 3}
	media.pickCommit()
	if !strings.Contains(media.status, "歌单或本地目录") {
		t.Fatalf("the song result reported %q, want the wrong target message", media.status)
	}
}

// TestEditCreateUnderLocalDirRow checks that the create key opens the name
// input under a local directory row and the new folder lands in that
// directory.
//
// TestEditCreateUnderLocalDirRow 检查新建键在本地目录行下打开命名输入框，
// 新文件夹落在该目录里。
func TestEditCreateUnderLocalDirRow(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	dir := t.TempDir()
	media := newMediaTestPage(t)
	level := mediaLevel{}
	level.setLevelEntries([]mediaEntry{{name: "d", kind: mediaEntryLocalDir, path: dir}})
	media.levels = []mediaLevel{level}

	media.editCreate()
	if !media.createActive {
		t.Fatal("the create input did not open under a local directory row")
	}
	if media.createDir != dir {
		t.Fatalf("the create directory is %q, want %q", media.createDir, dir)
	}
	media.createFinish("new folder")
	if _, err := os.Stat(filepath.Join(dir, "new folder")); err != nil {
		t.Fatalf("the new folder did not land in the directory: %v", err)
	}
}

// TestEditPasteReportsRejectedRows checks that a paste no level accepts
// reports why instead of staying silent.
//
// TestEditPasteReportsRejectedRows 检查任何层都不接受的粘贴报告理由，
// 而不是保持沉默。
func TestEditPasteReportsRejectedRows(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	level := mediaLevel{}
	level.setLevelEntries([]mediaEntry{{name: "root", kind: mediaEntryFolder}})
	media.levels = []mediaLevel{level}

	media.editClip = editClipboard{entries: []mediaEntry{{name: "al", kind: mediaEntryAlbum, trackID: 1}}}
	media.editPaste()
	if media.status == "" {
		t.Fatal("a rejected album paste stayed silent")
	}
}

// TestDirectLinkScopeStillSearches checks that after a direct link opens its
// entity the scope rows still fetch their groups: the search record of the
// query lives on, so entering a scope opens its result level and starts its
// search like any keyword search does.
//
// TestDirectLinkScopeStillSearches 检查直指链接打开实体后范围行仍抓取各自的
// 结果组：该查询的搜索记录继续存活，进入一个范围像任何关键词搜索一样打开
// 它的结果层并开搜。
func TestDirectLinkScopeStillSearches(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	media.searchType = searchCatSongs
	media.submitOnlineSearch("https://music.163.com/album?id=32311")
	media.levels = media.levels[:1]

	media.pushSearchCategory(searchCatSongs)
	if len(media.levels) != 2 {
		t.Fatalf("the scope opened %d levels, want the result level", len(media.levels))
	}
	if !media.searchData.paging[searchCatSongs] && media.searchData.pages[searchCatSongs] == 0 {
		t.Fatal("the scope did not start its search after a direct link")
	}
}

// TestSearchFailureQuietThenNotices checks the failure streak of one result
// group: the first failure stays silent and records its time and the status
// bar reports the failure only once the streak runs the notice length, so
// the screen keeps retrying quietly before it complains.
//
// TestSearchFailureQuietThenNotices 检查一个结果组的连续失败：首次失败保持
// 沉默并记下时间，连续失败满提示时长后状态栏才报告失败，屏幕先安静重试。
func TestSearchFailureQuietThenNotices(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.view = onlineViewSearch
	data := &onlineSearch{query: "q", kw: "q"}
	media.searchData = data

	media.failSearchGroup(data, searchCatSongs, 0)
	if media.status != "" {
		t.Fatalf("the first failure reported %q before the notice time", media.status)
	}
	if data.failedAt[searchCatSongs].IsZero() {
		t.Fatal("the first failure did not record its time")
	}
	data.failedAt[searchCatSongs] = time.Now().Add(-searchFailNotice)
	media.failSearchGroup(data, searchCatSongs, 0)
	if media.status == "" {
		t.Fatal("a long failure streak stayed silent")
	}
}

// TestEntityRowsCacheReused checks that the rows behind one album or artist
// row load through one shared cache: a hit hands the cached rows at once and
// a revisit of the level opens without a fetch.
//
// TestEntityRowsCacheReused 检查一个专辑行或歌手行背后的曲目走一份共享缓存：
// 命中时立即交出缓存行，再访该层不抓取就打开。
func TestEntityRowsCacheReused(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	rows := []mediaEntry{{name: "s", kind: mediaEntrySong, trackID: 1}}
	media.previewLoads = map[previewKey]*previewLoad{
		{kind: mediaEntryArtist, trackID: 7}: {name: "singer", rows: rows, loaded: true},
	}

	entry := mediaEntry{name: "singer", kind: mediaEntryArtist, trackID: 7}
	calls := 0
	var got []mediaEntry
	media.loadEntityRows(entry, func(name string, r []mediaEntry, ok bool) {
		calls++
		got = r
	})
	if calls != 1 {
		t.Fatalf("the cache hit ran %d callbacks, want 1", calls)
	}
	if len(got) != 1 || got[0].trackID != 1 {
		t.Fatalf("the cache hit handed %+v, want the cached row", got)
	}

	media.levels = []mediaLevel{{title: "root"}}
	media.openArtist(entry)
	if len(media.levels) != 2 {
		t.Fatalf("the revisit opened %d levels, want the level at once", len(media.levels))
	}
}

// TestLevelStampDropsLateResponse checks that the level stamp records the
// stack identity and that a stack that changed no longer matches, so a late
// response never pushes a level onto the wrong parent.
//
// TestLevelStampDropsLateResponse 检查层栈印记记录栈身份，栈已变后不再匹配，
// 迟到的响应永远不会把层压到错误的父层上。
func TestLevelStampDropsLateResponse(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t)
	media.levels = append(media.levels, mediaLevel{title: "singer"})
	stamp := media.levelStamp()
	if !media.levelStampMatch(stamp) {
		t.Fatal("the unchanged stack did not match its stamp")
	}
	media.popLevel()
	if media.levelStampMatch(stamp) {
		t.Fatal("a popped stack still matched the stamp")
	}
	media.levels = append(media.levels, mediaLevel{title: "other"})
	if media.levelStampMatch(stamp) {
		t.Fatal("a swapped stack still matched the stamp")
	}
}

// TestOnlineFailureMarksAfterTwo checks that an online path needs two
// failures before it reads as corrupted, so one refused stream does not hide
// the song from a later attempt.
//
// TestOnlineFailureMarksAfterTwo 检查在线路径要两次失败才读作损坏，
// 一次被拒的串流不会把歌藏起来不让下次再试。
func TestOnlineFailureMarksAfterTwo(t *testing.T) {
	useEditTestConfig(t)
	a := &App{
		onlineIndex:    newOnlineIndex(),
		corruptedFiles: make(map[string]bool),
		corruptedAt:    make(map[string]time.Time),
		onlineAttempts: make(map[string]int),
	}
	track := a.onlineIndex.Register(idxTrack{id: 9, title: "lost", artists: "cc", path: "lost.mp3"})

	a.MarkFileAsCorrupted(track.path)
	if a.IsFileCorrupted(track.path) {
		t.Fatal("the first failure marked the online path corrupted")
	}
	a.MarkFileAsCorrupted(track.path)
	if !a.IsFileCorrupted(track.path) {
		t.Fatal("the second failure did not mark the online path corrupted")
	}
}

// TestLocalCorruptedMarkExpires checks that the corrupted mark of a local
// path expires like the online one, so a repaired file plays again without a
// restart.
//
// TestLocalCorruptedMarkExpires 检查本地路径的损坏标记像在线路径一样过期，
// 修好的文件不必重启就能再播。
func TestLocalCorruptedMarkExpires(t *testing.T) {
	useEditTestConfig(t)
	a := &App{
		corruptedFiles: make(map[string]bool),
		corruptedAt:    make(map[string]time.Time),
		onlineAttempts: make(map[string]int),
	}
	a.MarkFileAsCorrupted("local.mp3")
	if !a.IsFileCorrupted("local.mp3") {
		t.Fatal("a fresh local mark does not report corrupted")
	}
	a.corruptedAt["local.mp3"] = time.Now().Add(-2 * fetchRetryAfter)
	if a.IsFileCorrupted("local.mp3") {
		t.Fatal("an expired local mark still reports corrupted")
	}
	if a.corruptedFiles["local.mp3"] {
		t.Fatal("the expired local mark survived")
	}
}

// TestPickSkipCandidateSkipsPending checks that a skip never picks the path a
// previous skip already started for, so two failures in a row walk forward
// instead of bouncing between the same two songs.
//
// TestPickSkipCandidateSkipsPending 检查跳歌永不选上一次跳歌已启动的路径，
// 连续两次失败因此向前走而不是在同一对歌之间弹来弹去。
func TestPickSkipCandidateSkipsPending(t *testing.T) {
	useEditTestConfig(t)
	a := &App{
		Playlist:       []string{"a.mp3", "b.mp3", "c.mp3"},
		corruptedFiles: make(map[string]bool),
		corruptedAt:    make(map[string]time.Time),
		onlineAttempts: make(map[string]int),
	}
	a.pendingSongPath = "b.mp3"
	cand, ok := a.pickSkipCandidate("a.mp3")
	if !ok || cand != "c.mp3" {
		t.Fatalf("candidate = %q %v, want c.mp3 skipping the pending b.mp3", cand, ok)
	}
}
