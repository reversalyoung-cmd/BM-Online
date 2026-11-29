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

// TestMediaSelectAdvance checks that the select key toggles the row and moves
// the cursor down one row without wrapping.
//
// TestMediaSelectAdvance 检查选择键切换行选中且光标下移一行不循环。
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
	if o.currentLevel().cursor != 1 {
		t.Fatalf("cursor wrapped to %d, want 1", o.currentLevel().cursor)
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
	app.sendNotification("first", "one", "")
	app.sendNotification("last", "two", "")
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
		select {
		case fn := <-app.actionQueue:
			fn()
			idle = 0
		default:
			idle++
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// newMediaTestPage builds a media page with a root level and an empty song
// level on top of it.
//
// newMediaTestPage 构建一个带根层和空歌曲层的媒体库页面。
func newMediaTestPage(t *testing.T, songs ...string) *Media {
	t.Helper()
	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), actionQueue: make(chan func(), 32)}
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
	app := &App{actionQueue: make(chan func(), 4), player: &audioPlayer{}}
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

// TestSelectAddOnlyAdds checks that the select key adds missing songs and
// keeps the songs that are already inside.
//
// TestSelectAddOnlyAdds 检查选择键加入缺失的歌，已在列表的歌保持不动。
func TestSelectAddOnlyAdds(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{App: AppConfig{Storage: filepath.Join(t.TempDir(), "storage.json")}}
	defer func() {
		flushStorageWrites()
		GlobalConfig = old
	}()

	app := &App{actionQueue: make(chan func(), 4), LibraryPath: t.TempDir()}
	media := &Media{app: app}
	app.pages = []Page{media}
	app.currentPageIndex = 0
	media.selectAdd("a.mp3")
	if !slices.Contains(app.Playlist, "a.mp3") {
		t.Fatal("select did not add the song")
	}
	media.selectAdd("a.mp3")
	if len(app.Playlist) != 1 {
		t.Fatalf("playlist has %d entries, want 1", len(app.Playlist))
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
	out := drawColumnCell(1, 12, 1, rowText{prefix: "● ", first: "歌曲"}, "\x1b[7m", true, false, nameWidths{})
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
	out := media.drawMediaRow(geom, 0, false, true, nil, 10)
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
	out := media.drawMediaRow(geoms[0], 0, false, true, nil, 10)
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
// zero must land first, one fetch runs at a time and the pages stop at the
// group total and at the page cap.
//
// TestSearchPageNext 检查一个结果组的翻页记账：首页必须先到、一次只抓一页、
// 翻页在组总数与页数上限处停止。
func TestSearchPageNext(t *testing.T) {
	data := &onlineSearch{}
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("page zero still in flight asks for page %d, want -1", got)
	}
	data.pages[searchCatSongs] = 1
	data.totals[searchCatSongs] = 250
	if got := searchPageNext(data, searchCatSongs); got != 1 {
		t.Fatalf("next page = %d, want 1", got)
	}
	data.paging[searchCatSongs] = true
	if got := searchPageNext(data, searchCatSongs); got != -1 {
		t.Fatalf("a fetch in flight still asks for page %d, want -1", got)
	}
	data.paging[searchCatSongs] = false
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

// TestEditModeOpensAtRoot checks that the playlist edit mode lands the cursor
// on the root level however deep the tree was when it opened.
//
// TestEditModeOpensAtRoot 检查歌单编辑模式把光标落在根目录下，
// 不论打开时树有多深。
func TestEditModeOpensAtRoot(t *testing.T) {
	useEditTestConfig(t)
	quietStdout(t)
	media := newMediaTestPage(t, "song")
	media.levels = append(media.levels, mediaLevel{title: "more"})

	media.enterEditMode()
	if !media.editMode {
		t.Fatal("the edit mode did not open")
	}
	if len(media.levels) != 1 {
		t.Fatalf("the edit mode kept %d levels, want only the root", len(media.levels))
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
