package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"bm-online/ncm"
	"bm-online/search"
)

// Media page view modes.
//
// 媒体库页面视图模式。
const (
	onlineViewTree = iota
	onlineViewQR
	onlineViewSearch
)

// Entry kinds of the media tree.
//
// 媒体库树的条目类型。
const (
	mediaEntryPlaylist  = iota // 歌单文件夹：进入并替换播放列表
	mediaEntryFolder           // 普通文件夹：只进入
	mediaEntryLocalRoot        // 本地音乐入口
	mediaEntryLocalDir         // 本地目录
	mediaEntryLocalFile        // 本地音频文件
	mediaEntryAccount          // 登录或退出登录
	mediaEntrySong             // 在线歌曲
	mediaEntryLoading          // 加载提示
	mediaEntrySearchCat        // 搜索结果分类
	mediaEntryArtist           // 歌手
	mediaEntryAlbum            // 专辑
)

// Search scopes of the media input line.
//
// 媒体库输入行的搜索范围。
const (
	searchNone = iota
	searchFilter
	searchOnline
)

// Result categories of the online search.
//
// 在线搜索的结果分类。
const (
	searchCatSongs = iota
	searchCatArtists
	searchCatAlbums
	searchCatPlaylists
	searchCatLyrics
)

// Search request sizing: the API serves at most 100 rows per request and
// rejects larger limits, so one scope pages up to searchResultPages pages.
//
// 搜索请求规模：接口一次最多返回 100 行，更大的 limit 直接拒绝，
// 因此一个范围最多翻到 searchResultPages 页。
const (
	searchResultLimit = 100
	searchResultPages = 5
)

// searchScope collects every page of one result group.
//
// searchScope 收集一个结果组的全部分页。
func searchScope(fetch func(limit, offset int) ([]ncm.SongItem, int, error)) []ncm.SongItem {
	var songs []ncm.SongItem
	for page := range searchResultPages {
		batch, total, err := fetch(searchResultLimit, page*searchResultLimit)
		if err != nil {
			break
		}
		songs = append(songs, batch...)
		if len(batch) < searchResultLimit || len(songs) >= total {
			break
		}
	}
	return songs
}

// accountNameMaxWidth caps the display width of the log out row so one long
// account name never widens the tree column.
//
// accountNameMaxWidth 限制退出登录行的显示宽度，
// 避免超长账号名撑宽树列。
const accountNameMaxWidth = 24

// accountDisplayName builds the log out row name and caps its display width.
//
// accountDisplayName 生成退出登录行的名称并限制其显示宽度。
func accountDisplayName(user string) string {
	return truncateToWidthFromStart(fmt.Sprintf(uiText("Log Out (%s)", "退出登录（%s）"), user), accountNameMaxWidth)
}

// qrPollIntervalMs is the pause between two QR login status polls.
//
// qrPollIntervalMs 是两次二维码登录状态轮询之间的间隔毫秒数。
const qrPollIntervalMs = 1500

// mediaEntry is one row of a tree level.
//
// mediaEntry 是树中一层的一行。
type mediaEntry struct {
	name       string
	kind       int
	trackID    int64
	track      idxTrack
	path       string
	mtime      time.Time
	searchType int
}

// isDirEntry reports whether the entry opens another level instead of
// playing a song.
//
// isDirEntry 报告条目是进入下一层还是播放歌曲。
func isDirEntry(kind int) bool {
	return kind != mediaEntrySong && kind != mediaEntryLocalFile && kind != mediaEntryAccount
}

// mediaLevel is one level of the tree browser: a column of entries with its
// own cursor and scroll window.
//
// mediaLevel 是树浏览器的一层：一列条目，带自己的光标与滚动窗口。
type mediaLevel struct {
	title        string
	dirPath      string
	entries      []mediaEntry
	base         []mediaEntry
	filter       string
	filterEngine *search.Engine
	cursor       int
	offset       int
	isSearch     bool
	sorted       bool
	pinAccount   bool
}

// setLevelEntries replaces the entries of a level and remembers the original
// order so the sort key can switch back to it. The ranking index of an active
// filter is dropped, because it was built from the old rows.
//
// setLevelEntries 替换层的条目并记住原始顺序，供排序键切回。
// 过滤正在生效时丢弃排名索引，因为它按旧行建立。
func (l *mediaLevel) setLevelEntries(entries []mediaEntry) {
	l.base = append([]mediaEntry(nil), entries...)
	l.entries = entries
	l.filterEngine = nil
}

// Media is the media library page: one tree holding the online catalog
// (account playlist folders, daily recommend and personal radar folders), the
// local music branch that browses the library folder, and the account entry.
//
// Media 是媒体库页面：一棵树承载在线曲库（账号歌单文件夹、每日推荐与私人雷达
// 文件夹）、浏览音乐库文件夹的本地音乐分支，以及账号条目。
type Media struct {
	app    *App
	client *ncm.Client
	index  *onlineIndex

	view    int
	levels  []mediaLevel
	status  string
	loading bool

	qrKey     string
	qrCells   [][]bool
	qrMessage string
	qrPolled  time.Time
	qrPolling bool

	searchMode  int
	searchInputPos int
	searchData  *onlineSearch
	savedLevels []mediaLevel
	searchQuery string

	dirSelectionCache map[string]bool

	sortMode         int
	nameDisplayMode  int
	sortDisplayTimer int
	nameDisplayTimer int
}

// NewMedia creates the media page bound to the application.
//
// NewMedia 创建绑定到应用程序的媒体库页面。
func NewMedia(app *App) *Media {
	return &Media{
		app:             app,
		client:          app.ncmClient,
		index:           app.onlineIndex,
		view:            onlineViewTree,
		sortMode:        initialSortMode(),
		nameDisplayMode: initialNameDisplayMode(true),
	}
}

// rootEntries builds the first level of the tree.
//
// rootEntries 构建树的第一层。
func (o *Media) rootEntries() []mediaEntry {
	entries := make([]mediaEntry, 0, 7)
	if liked := o.index.LikedPlaylist(); liked != nil {
		entries = append(entries, mediaEntry{name: liked.name, kind: mediaEntryPlaylist, trackID: liked.id})
	}
	entries = append(entries,
		mediaEntry{name: uiText("My Music", "我的音乐"), kind: mediaEntryFolder},
		mediaEntry{name: uiText("Daily Recommendations", "每日推荐"), kind: mediaEntryPlaylist, trackID: dailyPlaylistID},
		mediaEntry{name: uiText("Local Music", "本地音乐"), kind: mediaEntryLocalRoot, path: o.app.LibraryPath},
	)
	if GlobalConfig.Online.RadarPlaylistID != 0 {
		entries = append(entries, mediaEntry{name: uiText("Personal Radar", "私人雷达"), kind: mediaEntryPlaylist, trackID: GlobalConfig.Online.RadarPlaylistID})
	}
	entries = append(entries, o.accountEntry())
	return entries
}

// accountEntry builds the login or logout row from the session state.
//
// accountEntry 按会话状态生成登录或退出登录行。
func (o *Media) accountEntry() mediaEntry {
	switch {
	case o.view == onlineViewQR:
		return mediaEntry{name: uiText("Logging in…", "扫码登录中…"), kind: mediaEntryLoading}
	case !o.client.LoggedIn():
		return mediaEntry{name: uiText("QR Code Login", "扫码登录"), kind: mediaEntryAccount}
	case o.index.User() == "":
		return mediaEntry{name: uiText("Loading account playlists…", "加载账号歌单中…"), kind: mediaEntryLoading}
	default:
		return mediaEntry{name: accountDisplayName(o.index.User()), kind: mediaEntryAccount}
	}
}

// currentLevel returns the level the cursor is on. When no level exists yet,
// which happens before the first Init on the session resume path, the root
// level is built first.
//
// currentLevel 返回光标所在的层。还没有层时（会话续播路径上首次 Init 之前）
// 先构建根层。
func (o *Media) currentLevel() *mediaLevel {
	if len(o.levels) == 0 {
		root := mediaLevel{pinAccount: true}
		root.setLevelEntries(o.rootEntries())
		o.levels = []mediaLevel{root}
	}
	return &o.levels[len(o.levels)-1]
}

// cursorEntry returns the entry under the cursor.
//
// cursorEntry 返回光标处的条目。
func (o *Media) cursorEntry() (mediaEntry, bool) {
	return entryAtCursor(o.currentLevel())
}

// entryAtCursor returns the row under the cursor of one level.
//
// entryAtCursor 返回一个层光标处的行。
func entryAtCursor(level *mediaLevel) (mediaEntry, bool) {
	if level.cursor < 0 || level.cursor >= len(level.entries) {
		return mediaEntry{}, false
	}
	return level.entries[level.cursor], true
}

// Init rebuilds the root when the page has no state and refreshes the account
// playlist list the first time it is missing. It leaves the search screen and
// closes the search input, so typed keys reach the tree again.
//
// Init 在页面没有状态时重建根层，账号歌单列表首次缺失时刷新。
// 它离开搜索屏并关闭搜索输入，按键重新作用于树。
func (o *Media) Init() {
	if o.view == onlineViewSearch {
		o.exitSearchView()
	}
	o.searchMode = searchNone
	o.searchQuery = ""
	if len(o.levels) == 0 && o.view == onlineViewTree {
		root := mediaLevel{pinAccount: true}
		root.setLevelEntries(o.rootEntries())
		o.levels = []mediaLevel{root}
	}
	if o.client.LoggedIn() && o.index.User() == "" {
		o.refreshUser()
	}
}

// refreshUser fetches the account playlist list in the background.
//
// refreshUser 在后台取回账号歌单列表。
func (o *Media) refreshUser() {
	if o.loading {
		return
	}
	o.loading = true
	go func() {
		err := o.index.RefreshUser(o.client)
		o.app.actionQueue <- func() {
			o.loading = false
			if err != nil {
				o.app.sendErrorNotification(uiText("Failed to refresh playlists: ", "刷新歌单失败：") + err.Error())
				return
			}
			o.rebuildRoot()
			o.setStatus(uiText("Playlists updated", "歌单已更新"))
		}
	}()
}

// rebuildRoot refreshes the root level in place, keeping the cursor.
//
// rebuildRoot 就地刷新根层，保留光标位置。
func (o *Media) rebuildRoot() {
	if len(o.levels) == 0 {
		root := mediaLevel{pinAccount: true}
		root.setLevelEntries(o.rootEntries())
		o.levels = []mediaLevel{root}
		return
	}
	root := &o.levels[0]
	root.setLevelEntries(o.rootEntries())
	if root.cursor >= len(root.entries) {
		root.cursor = max(len(root.entries)-1, 0)
	}
}

// setStatus stores a footer message and repaints.
//
// setStatus 保存页脚消息并重绘。
func (o *Media) setStatus(text string) {
	o.status = text
	o.redraw()
}

// redraw repaints the page only while it is the visible page.
//
// redraw 只在本页面可见时重绘。
func (o *Media) redraw() {
	if o.app.pages[o.app.currentPageIndex] != Page(o) {
		return
	}
	o.View()
}

// playlistSet indexes the current playlist for the row markers.
//
// playlistSet 为行标记建立当前播放列表的集合。
func (o *Media) playlistSet() map[string]bool {
	set := make(map[string]bool, len(o.app.Playlist))
	for _, path := range o.app.Playlist {
		set[path] = true
	}
	return set
}

// entrySelected reports whether one entry counts as selected: songs and local
// files by their path, playlists when any of their songs sits in the playlist
// and local directories when any song under them does.
//
// entrySelected 报告一个条目是否算已选：歌曲和本地文件按路径判断，
// 歌单看是否有任一歌曲在播放列表内，本地目录看其下是否有任一歌曲在内。
func (o *Media) entrySelected(entry mediaEntry, set map[string]bool) bool {
	if set == nil {
		return false
	}
	switch entry.kind {
	case mediaEntrySong:
		return set[entry.track.path]
	case mediaEntryLocalFile:
		return set[entry.path]
	case mediaEntryPlaylist:
		return o.index.AnyTrackIn(entry.trackID, set)
	case mediaEntryLocalDir, mediaEntryLocalRoot:
		if cached, ok := o.dirSelectionCache[entry.path]; ok {
			return cached
		}
		selected := false
		for _, songPath := range collectLocalSongs(entry.path) {
			if set[songPath] {
				selected = true
				break
			}
		}
		if o.dirSelectionCache == nil {
			o.dirSelectionCache = make(map[string]bool)
		}
		o.dirSelectionCache[entry.path] = selected
		return selected
	}
	return false
}

// HandleSignal repaints the page after a window resize so the tree columns
// refit the new terminal size.
//
// HandleSignal 在窗口尺寸变化后重绘页面，使树列适配新的终端尺寸。
func (o *Media) HandleSignal(sig os.Signal) error {
	if sig == syscall.SIGWINCH {
		time.Sleep(50 * time.Millisecond)
		o.redraw()
	}
	return nil
}

// HandleKey processes one key press for the media library.
//
// HandleKey 处理媒体库的一次按键。
func (o *Media) HandleKey(key rune) (Page, bool, error) {
	if o.view == onlineViewQR {
		if IsKey(key, GlobalConfig.Keymap.Media.NavExitDir) {
			o.view = onlineViewTree
			o.qrKey = ""
			o.qrCells = nil
			o.redraw()
		}
		return nil, false, nil
	}

	if o.searchMode != searchNone {
		o.handleSearchKey(key)
		o.redraw()
		return nil, false, nil
	}

	if IsKey(key, GlobalConfig.Keymap.Media.NavUp) {
		o.moveCursor(-1)
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Media.NavDown) {
		o.moveCursor(1)
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Media.NavExitDir) {
		o.escapeBack()
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Media.Search) {
		o.startSearch()
		o.redraw()
		return nil, false, nil
	}
	if o.loading {
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Media.Sort) {
		o.cycleSortMode()
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Media.NameDisplay) {
		o.cycleNameDisplayMode()
		o.redraw()
		return nil, false, nil
	}

	switch {
	case IsKey(key, GlobalConfig.Keymap.Media.PlaySong):
		o.runCursor()
	case IsKey(key, GlobalConfig.Keymap.Media.NavEnterDir):
		o.enterLayer()
	case IsKey(key, GlobalConfig.Keymap.Media.ToggleSelect):
		o.toggleCursor()
		o.selectAdvance()
	case IsKey(key, GlobalConfig.Keymap.Media.ToggleSelectAll):
		o.toggleLevel()
	}
	o.redraw()
	return nil, false, nil
}

// onlineSearch holds the result groups of the last online search.
//
// onlineSearch 保存最近一次在线搜索的结果分组。
type onlineSearch struct {
	query     string
	songs     []ncm.SongItem
	artists   []ncm.ArtistItem
	albums    []ncm.AlbumItem
	playlists []ncm.PlaylistItem
	lyrics    []ncm.SongItem
}

// handleSearchKey processes one key press while the search input is active.
// The online input submits its query on enter and closes on esc. The filter
// input applies its query to the current level on every keystroke, and both
// enter and esc close it with the filter kept.
//
// handleSearchKey 处理搜索输入激活时的一次按键。在线输入在 enter 时提交查询，
// 在 esc 时关闭。过滤输入在每次按键时把查询应用到当前层，
// enter 与 esc 都关闭输入框并保留过滤。
func (o *Media) handleSearchKey(key rune) {
	runes := []rune(o.searchQuery)
	if o.searchInputPos > len(runes) {
		o.searchInputPos = len(runes)
	}
	switch {
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.ConfirmSearch):
		if o.searchMode == searchOnline {
			o.searchMode = searchNone
			if strings.TrimSpace(o.searchQuery) == "" {
				return
			}
			o.submitOnlineSearch(o.searchQuery)
			return
		}
		o.closeFilterInput()
		return
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.EscapeSearch):
		if o.searchMode == searchOnline {
			o.searchMode = searchNone
			return
		}
		o.closeFilterInput()
		return
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.SearchBackspace):
		if o.searchInputPos > 0 {
			o.searchQuery = string(runes[:o.searchInputPos-1]) + string(runes[o.searchInputPos:])
			o.searchInputPos--
		}
	case key == KeyDelete:
		if o.searchInputPos < len(runes) {
			o.searchQuery = string(runes[:o.searchInputPos]) + string(runes[o.searchInputPos+1:])
		}
	case key == KeyArrowLeft:
		if o.searchInputPos > 0 {
			o.searchInputPos--
		}
		return
	case key == KeyArrowRight:
		if o.searchInputPos < len(runes) {
			o.searchInputPos++
		}
		return
	case key == KeyHome:
		o.searchInputPos = 0
		return
	case key == KeyEnd:
		o.searchInputPos = len(runes)
		return
	default:
		if key < 32 || key >= KeyArrowUp {
			return
		}
		o.searchQuery = string(runes[:o.searchInputPos]) + string(key) + string(runes[o.searchInputPos:])
		o.searchInputPos++
	}
	if o.searchMode == searchFilter {
		o.applyFilter()
	}
}

// startSearch opens the search input. On the root level it opens the online
// search screen with an empty query; on every other level the input filters
// that level in place and starts from the query of the last filter.
//
// startSearch 打开搜索输入。根层打开查询为空的在线搜索屏；
// 其他层就地过滤该层，并从上次过滤的查询开始。
func (o *Media) startSearch() {
	o.status = ""
	if o.view != onlineViewSearch {
		if len(o.levels) > 1 {
			level := o.currentLevel()
			o.searchMode = searchFilter
			o.searchQuery = level.filter
			o.searchInputPos = len([]rune(level.filter))
			return
		}
		o.currentLevel()
	}
	o.openOnlineSearch()
}

// openOnlineSearch parks the tree and opens the online search screen with the
// input active and an empty query, so every search starts fresh.
//
// openOnlineSearch 停放树并打开在线搜索屏，输入框激活且查询为空，
// 每次搜索都从头开始。
func (o *Media) openOnlineSearch() {
	o.searchQuery = ""
	o.searchInputPos = 0
	if o.view != onlineViewSearch {
		o.savedLevels = o.levels
		o.levels = nil
	}
	o.searchMode = searchOnline
	o.view = onlineViewSearch
}

// exitSearchView restores the tree levels parked when the online search
// opened, so the search screen never leaks the tree root beside its results.
// The input, the query and the results are dropped, so the page comes back as
// the plain tree.
//
// exitSearchView 恢复在线搜索打开时停放的树层，搜索屏的结果旁永远不会露出树根层。
// 输入、查询与结果一并丢弃，页面回到普通树。
func (o *Media) exitSearchView() {
	o.view = onlineViewTree
	o.searchMode = searchNone
	o.searchQuery = ""
	o.searchData = nil
	if o.savedLevels != nil {
		o.levels = o.savedLevels
		o.savedLevels = nil
		return
	}
	o.levels = nil
}

// closeFilterInput closes the filter input and keeps the query applied to the
// current level.
//
// closeFilterInput 关闭过滤输入框，并让查询继续作用于当前层。
func (o *Media) closeFilterInput() {
	o.searchMode = searchNone
	level := o.currentLevel()
	if level.filter == o.searchQuery {
		return
	}
	level.filter = o.searchQuery
	o.rebuildLevelEntries(level, true)
}

// applyFilter applies the query in the input box to the current level and puts
// the cursor on the best match.
//
// applyFilter 把输入框中的查询应用到当前层，并把光标放在最匹配的行上。
func (o *Media) applyFilter() {
	level := o.currentLevel()
	level.filter = o.searchQuery
	o.rebuildLevelEntries(level, false)
}

// levelSource returns the full row list of a level: the remembered order when
// the level has one, otherwise the visible rows.
//
// levelSource 返回一个层的完整行列表：有记忆顺序时用记忆顺序，否则用可见行。
func levelSource(level *mediaLevel) []mediaEntry {
	if level.base != nil {
		return level.base
	}
	return level.entries
}

// newLevelSearchEngine builds the ranking index of one level from its row
// names.
//
// newLevelSearchEngine 按一个层的行名建立排名索引。
func newLevelSearchEngine(entries []mediaEntry) *search.Engine {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.name)
	}
	engine := search.New()
	engine.BuildFromPaths(names)
	return engine
}

// filterEntries keeps the rows that match the query, ordered by score.
//
// filterEntries 只保留匹配查询的行，并按分数排序。
func filterEntries(engine *search.Engine, entries []mediaEntry, query string) []mediaEntry {
	prepared := engine.Prepare(query)
	type scoredEntry struct {
		entry mediaEntry
		score float64
	}
	results := make([]scoredEntry, 0, len(entries))
	for _, entry := range entries {
		score := engine.ScorePrepared(prepared, entry.name)
		if score <= 0 {
			continue
		}
		results = append(results, scoredEntry{entry: entry, score: score})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].score > results[j].score })
	matched := make([]mediaEntry, 0, len(results))
	for _, result := range results {
		matched = append(matched, result.entry)
	}
	return matched
}

// rebuildLevelEntries rebuilds the visible rows of a level from its full row
// list: it applies the level order and the active filter. With keepCursor the
// cursor stays on the same row, otherwise it returns to the first row.
//
// rebuildLevelEntries 按完整行列表重建一个层的可见行：应用层顺序与当前过滤。
// keepCursor 为真时光标留在原行，否则回到第一行。
func (o *Media) rebuildLevelEntries(level *mediaLevel, keepCursor bool) {
	before, had := entryAtCursor(level)
	full := append([]mediaEntry(nil), levelSource(level)...)
	switch {
	case level.dirPath != "":
		full = o.sortLevel(full)
	case level.sorted:
		full = sortOnlineLevel(full)
	}
	if level.filter == "" {
		level.filterEngine = nil
		level.entries = full
	} else {
		if level.filterEngine == nil {
			level.filterEngine = newLevelSearchEngine(full)
		}
		level.entries = filterEntries(level.filterEngine, full, level.filter)
	}
	if keepCursor {
		keepMediaCursor(level, before, had)
		return
	}
	level.cursor = 0
	level.offset = 0
}

// submitOnlineSearch fetches the four result groups of one query in parallel
// and opens the result tree.
//
// submitOnlineSearch 并行取回一个查询的四组结果并打开结果树。
func (o *Media) submitOnlineSearch(query string) {
	if strings.TrimSpace(query) == "" || o.loading {
		return
	}
	o.loading = true
	o.setStatus(uiText("Searching: ", "搜索中：") + query)
	go func() {
		data := &onlineSearch{query: query}
		var wg sync.WaitGroup
		wg.Add(5)
		go func() {
			defer wg.Done()
			data.songs = searchScope(func(limit, offset int) ([]ncm.SongItem, int, error) {
				return o.client.SearchSongs(query, limit, offset)
			})
		}()
		go func() {
			defer wg.Done()
			for page := range searchResultPages {
				batch, total, err := o.client.SearchArtists(query, searchResultLimit, page*searchResultLimit)
				if err != nil {
					break
				}
				data.artists = append(data.artists, batch...)
				if len(batch) < searchResultLimit || len(data.artists) >= total {
					break
				}
			}
		}()
		go func() {
			defer wg.Done()
			for page := range searchResultPages {
				batch, total, err := o.client.SearchAlbums(query, searchResultLimit, page*searchResultLimit)
				if err != nil {
					break
				}
				data.albums = append(data.albums, batch...)
				if len(batch) < searchResultLimit || len(data.albums) >= total {
					break
				}
			}
		}()
		go func() {
			defer wg.Done()
			for page := range searchResultPages {
				batch, total, err := o.client.SearchPlaylists(query, searchResultLimit, page*searchResultLimit)
				if err != nil {
					break
				}
				data.playlists = append(data.playlists, batch...)
				if len(batch) < searchResultLimit || len(data.playlists) >= total {
					break
				}
			}
		}()
		go func() {
			defer wg.Done()
			data.lyrics = searchScope(func(limit, offset int) ([]ncm.SongItem, int, error) {
				return o.client.SearchLyrics(query, limit, offset)
			})
		}()
		wg.Wait()
		o.app.actionQueue <- func() {
			o.loading = false
			o.pushSearchResults(data)
		}
	}()
}

// pushSearchResults opens the result tree of one query: the left column lists
// the five search scopes and the preview column on the right follows the
// cursor with that scope's results.
//
// pushSearchResults 打开一个查询的结果树：左列列出五个搜索范围，右侧预览列
// 跟随光标显示该范围的结果。
func (o *Media) pushSearchResults(data *onlineSearch) {
	if o.view != onlineViewSearch {
		return
	}
	if len(data.songs)+len(data.artists)+len(data.albums)+len(data.playlists)+len(data.lyrics) == 0 {
		o.searchMode = searchOnline
		o.setStatus(uiText("No results for ", "没有搜索结果：") + data.query)
		return
	}
	o.searchData = data
	entries := []mediaEntry{
		{name: uiText("Songs", "歌曲"), kind: mediaEntrySearchCat, searchType: searchCatSongs},
		{name: uiText("Artists", "歌手"), kind: mediaEntrySearchCat, searchType: searchCatArtists},
		{name: uiText("Albums", "专辑"), kind: mediaEntrySearchCat, searchType: searchCatAlbums},
		{name: uiText("Playlists", "歌单"), kind: mediaEntrySearchCat, searchType: searchCatPlaylists},
		{name: uiText("Lyrics", "歌词"), kind: mediaEntrySearchCat, searchType: searchCatLyrics},
	}
	level := mediaLevel{title: uiText("Search: ", "搜索: ") + data.query, isSearch: true}
	level.setLevelEntries(entries)
	o.levels = []mediaLevel{level}
	o.setStatus("")
}

// searchCategoryEntries builds the rows of one result group.
//
// searchCategoryEntries 构建一个结果组的行。
func (o *Media) searchCategoryEntries(searchType int) (string, []mediaEntry) {
	data := o.searchData
	if data == nil {
		return "", nil
	}
	switch searchType {
	case searchCatSongs:
		return uiText("Songs", "歌曲"), o.searchSongEntries(data.songs)
	case searchCatArtists:
		entries := make([]mediaEntry, 0, len(data.artists))
		for _, artist := range data.artists {
			entries = append(entries, mediaEntry{name: artist.Name, kind: mediaEntryArtist, trackID: artist.ID})
		}
		return uiText("Artists", "歌手"), entries
	case searchCatAlbums:
		entries := make([]mediaEntry, 0, len(data.albums))
		for _, album := range data.albums {
			entries = append(entries, mediaEntry{name: album.Name, kind: mediaEntryAlbum, trackID: album.ID})
		}
		return uiText("Albums", "专辑"), entries
	case searchCatPlaylists:
		entries := make([]mediaEntry, 0, len(data.playlists))
		for _, playlist := range data.playlists {
			entries = append(entries, mediaEntry{name: playlist.Name, kind: mediaEntryPlaylist, trackID: playlist.ID})
		}
		return uiText("Playlists", "歌单"), entries
	case searchCatLyrics:
		return uiText("Lyrics", "歌词"), o.searchSongEntries(data.lyrics)
	}
	return "", nil
}

// pushSearchCategory opens one result group of the online search.
//
// pushSearchCategory 打开在线搜索的一个结果分组。
func (o *Media) pushSearchCategory(searchType int) {
	title, entries := o.searchCategoryEntries(searchType)
	if len(entries) == 0 {
		o.setStatus(uiText("No results in this scope", "该范围没有搜索结果"))
		return
	}
	level := mediaLevel{title: title}
	level.setLevelEntries(entries)
	o.levels = append(o.levels, level)
	o.warmCursorEntry()
}

// searchSongEntries converts songs into tree rows and registers them in the
// index, so playback, metadata, lyrics and covers resolve like any other song.
//
// searchSongEntries 把歌曲转成树行并登记进索引，使播放、元数据、歌词、
// 封面与其他歌曲一样解析。
func (o *Media) searchSongEntries(songs []ncm.SongItem) []mediaEntry {
	entries := make([]mediaEntry, 0, len(songs))
	for _, song := range songs {
		track := o.index.Register(idxTrack{
			id:      song.ID,
			artists: song.Artists,
			title:   song.Name,
			album:   song.Album,
			cover:   song.CoverURL,
		})
		entries = append(entries, mediaEntry{name: track.display(), kind: mediaEntrySong, trackID: track.id, track: track})
	}
	return entries
}

// playListStart plays the song that starts a replaced list: the first one, or
// a random one in shuffle mode.
//
// playListStart 播放替换列表的起播曲目：第一首，随机模式下随机一首。
func (o *Media) playListStart(entries []mediaEntry) {
	songs := make([]mediaEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.kind == mediaEntrySong {
			songs = append(songs, entry)
		}
	}
	if len(songs) == 0 {
		return
	}
	pick := 0
	if o.app.playMode == 2 {
		pick = rand.Intn(len(songs))
	}
	o.playEntry(songs[pick])
}

// openAlbum loads the songs of one album: replacing the playlist plays from
// the start, the layer keys only open the song list.
//
// openAlbum 加载专辑的歌曲：替换播放列表时从头播放，进入键只打开歌曲列表。
func (o *Media) openAlbum(entry mediaEntry, replace bool) {
	if o.loading {
		return
	}
	o.loading = true
	o.setStatus(uiText("Loading: ", "加载：") + entry.name)
	go func() {
		_, songs, err := o.client.AlbumDetail(entry.trackID)
		o.app.actionQueue <- func() {
			o.loading = false
			if err != nil {
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + err.Error())
				return
			}
			entries := o.searchSongEntries(songs)
			if replace {
				o.replacePlaylistWith(entries)
				o.setStatus(fmt.Sprintf(uiText("%s · %d songs", "%s · %d 首"), entry.name, len(entries)))
				o.playListStart(entries)
				return
			}
			level := mediaLevel{title: entry.name}
			level.setLevelEntries(entries)
			o.levels = append(o.levels, level)
			o.warmCursorEntry()
		}
	}()
}

// openArtist opens the hot songs of one artist as the next level.
//
// openArtist 把一位歌手的热门歌曲作为下一层打开。
func (o *Media) openArtist(entry mediaEntry) {
	if o.loading {
		return
	}
	o.loading = true
	o.setStatus(uiText("Loading: ", "加载：") + entry.name)
	go func() {
		songs, err := o.client.ArtistHotSongs(entry.trackID)
		o.app.actionQueue <- func() {
			o.loading = false
			if err != nil {
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + err.Error())
				return
			}
			entries := o.searchSongEntries(songs)
			level := mediaLevel{title: entry.name}
			level.setLevelEntries(entries)
			o.levels = append(o.levels, level)
			o.warmCursorEntry()
		}
	}()
}

// sortLevel orders one level of entries by the active sort mode and returns
// the slice. Directories stay above files; local files order by modified time
// in the time and the selected modes, everything else orders by name.
//
// sortLevel 按当前排序方式排列一层条目并返回。目录始终在文件上方；
// 本地文件在按时间和按选中模式下按修改时间排序，其余按名称排序。
func (o *Media) sortLevel(entries []mediaEntry) []mediaEntry {
	set := o.playlistSet()
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		aDir, bDir := isDirEntry(a.kind), isDirEntry(b.kind)
		if aDir != bDir {
			return aDir
		}
		if o.sortMode == 1 && a.kind == mediaEntryLocalFile && b.kind == mediaEntryLocalFile {
			if !a.mtime.Equal(b.mtime) {
				return a.mtime.After(b.mtime)
			}
		}
		if o.sortMode == 2 {
			selA := o.entrySelected(a, set)
			selB := o.entrySelected(b, set)
			if selA != selB {
				return selA
			}
			if a.kind == mediaEntryLocalFile && b.kind == mediaEntryLocalFile && !a.mtime.Equal(b.mtime) {
				return a.mtime.After(b.mtime)
			}
		}
		return strings.ToLower(a.name) < strings.ToLower(b.name)
	})
	return entries
}

// sortOnlineLevel orders entries by directories first and then by name. It
// is the sort the key applies to online levels.
//
// sortOnlineLevel 按目录优先、名称序排列条目。它是排序键作用于在线层的顺序。
func sortOnlineLevel(entries []mediaEntry) []mediaEntry {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		aDir, bDir := isDirEntry(a.kind), isDirEntry(b.kind)
		if aDir != bDir {
			return aDir
		}
		return strings.ToLower(a.name) < strings.ToLower(b.name)
	})
	return entries
}

// keepMediaCursor pins the cursor to the entry it occupied before a reorder.
//
// keepMediaCursor 把光标钉在重排前所在的条目上。
func keepMediaCursor(level *mediaLevel, before mediaEntry, had bool) {
	if had {
		for i, entry := range level.entries {
			if entry.kind == before.kind && entry.name == before.name && entry.path == before.path && entry.trackID == before.trackID {
				level.cursor = i
				break
			}
		}
	}
	level.cursor = min(level.cursor, max(len(level.entries)-1, 0))
	level.offset = min(level.offset, level.cursor)
}

// cycleSortMode applies the sort key to the current level only. Local levels
// cycle the remembered sort mode. Online levels switch between their own
// order and name order. No other level moves.
//
// cycleSortMode 把排序键只作用于当前层。本地层循环记忆的排序方式。
// 在线层在自身顺序与名称序之间切换。其他层不动。
func (o *Media) cycleSortMode() {
	level := o.currentLevel()
	if level.isSearch || len(level.entries) == 0 {
		return
	}
	if level.dirPath != "" {
		o.sortMode = (o.sortMode + 1) % 3
		SaveSort(o.sortMode)
	} else {
		level.sorted = !level.sorted
	}
	o.rebuildLevelEntries(level, true)
	o.sortDisplayTimer = sortDisplayTicks
	o.nameDisplayTimer = 0
}

// cycleNameDisplayMode switches to the next song name display mode, remembers
// the choice for the memory mode and shows the new mode in the footer.
//
// cycleNameDisplayMode 切换到下一个歌曲名显示模式，为记忆模式保存该选择，
// 并在页脚显示新模式。
func (o *Media) cycleNameDisplayMode() {
	o.nameDisplayMode = (o.nameDisplayMode + 1) % nameDisplayMemory
	SaveNameDisplay(true, o.nameDisplayMode)
	o.nameDisplayTimer = nameDisplayTicks
	o.sortDisplayTimer = 0
}

// moveCursor wraps the cursor inside the current level and wakes the preview
// load of the playlist folder under it.
//
// moveCursor 让光标在当前层内循环移动，并触发光标处歌单文件夹的预览加载。
func (o *Media) moveCursor(delta int) {
	o.status = ""
	if len(o.levels) == 0 {
		return
	}
	level := o.currentLevel()
	if len(level.entries) == 0 {
		return
	}
	level.cursor = (level.cursor + delta + len(level.entries)) % len(level.entries)
	o.prefetchPreview()
	o.warmCursorEntry()
}

// warmCursorEntry prewarms the stream of the entry under the cursor so the
// next play starts at once: a song row warms itself, a loaded playlist warms
// the song that would start it. Shuffle mode picks at play time and is not
// warmed.
//
// warmCursorEntry 预热光标处条目的流，让下一次播放立即开始：歌曲行预热自身，
// 已加载的歌单预热将会起播的那首。随机模式在播放时才抽取，不预热。
func (o *Media) warmCursorEntry() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntrySong:
		o.app.warmStream(entry.track.path)
	case mediaEntryPlaylist:
		if o.app.playMode == 2 {
			return
		}
		if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && len(pl.tracks) > 0 {
			o.app.warmStream(pl.tracks[0].path)
		}
	}
}

// prefetchPreview starts loading the tracks of the playlist folder under the
// cursor so the preview column fills in without a network wait on enter.
//
// prefetchPreview 开始加载光标处歌单文件夹的曲目，进入时预览列不再等待网络。
func (o *Media) prefetchPreview() {
	entry, ok := o.cursorEntry()
	if !ok || entry.kind != mediaEntryPlaylist {
		return
	}
	if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && !pl.stale {
		return
	}
	o.index.FetchTracks(o.client, entry.trackID, func(idxPlaylist, error) {
		o.app.actionQueue <- func() { o.redraw() }
	})
}

// escapeBack steps one level outward and reports whether a step happened.
//
// escapeBack 向外退回一层，并报告是否发生了退回。
// escapeBack steps one level outward and reports whether a step happened. It
// closes the search input first, then clears the filter of the current level,
// then pops the level. On the search screen it pops the result levels and
// leaves the screen.
//
// escapeBack 向外退回一层，并报告是否发生了退回。先关闭搜索输入，
// 再清除当前层的过滤，最后弹出该层。在搜索屏上先弹结果层，再离开搜索屏。
func (o *Media) escapeBack() bool {
	if o.searchMode == searchFilter {
		o.closeFilterInput()
		return true
	}
	if o.searchMode != searchNone {
		o.searchMode = searchNone
		return true
	}
	if o.view == onlineViewSearch {
		if len(o.levels) > 1 {
			o.levels = o.levels[:len(o.levels)-1]
			return true
		}
		o.exitSearchView()
		return true
	}
	if o.view == onlineViewQR {
		o.view = onlineViewTree
		o.qrKey = ""
		o.qrCells = nil
		return true
	}
	if len(o.levels) > 0 {
		level := o.currentLevel()
		if level.filter != "" {
			level.filter = ""
			o.searchQuery = ""
			o.rebuildLevelEntries(level, true)
			return true
		}
	}
	if len(o.levels) > 1 {
		o.levels = o.levels[:len(o.levels)-1]
		return true
	}
	return false
}

// runCursor executes the entry under the cursor: songs play and join the
// playlist, playlist folders enter and replace the playlist, other folders
// just enter, and the account row toggles the login.
//
// runCursor 执行光标处的条目：歌曲播放并加入播放列表，歌单文件夹进入并替换
// 播放列表，其他文件夹只进入，账号条目切换登录状态。
func (o *Media) runCursor() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntryFolder:
		o.pushPlaylists(entry)
	case mediaEntryPlaylist:
		o.enterPlaylist(entry, true)
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		o.pushLocalLevel(entry)
	case mediaEntryAccount:
		if o.client.LoggedIn() {
			o.logout()
		} else {
			o.startLogin()
		}
	case mediaEntrySong, mediaEntryLocalFile:
		o.playEntry(entry)
	case mediaEntrySearchCat:
		o.pushSearchCategory(entry.searchType)
	case mediaEntryArtist:
		o.openArtist(entry)
	case mediaEntryAlbum:
		o.openAlbum(entry, true)
	}
}

// enterLayer opens the layer under the cursor without replacing the playlist:
// playlist folders load their songs but keep the current playlist untouched.
//
// enterLayer 进入光标所在的下一层但不替换播放列表：歌单文件夹只加载其歌曲，
// 当前播放列表保持不变。
func (o *Media) enterLayer() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntryFolder:
		o.pushPlaylists(entry)
	case mediaEntryPlaylist:
		o.enterPlaylist(entry, false)
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		o.pushLocalLevel(entry)
	case mediaEntrySearchCat:
		o.pushSearchCategory(entry.searchType)
	case mediaEntryArtist:
		o.openArtist(entry)
	case mediaEntryAlbum:
		o.openAlbum(entry, false)
	}
}

// pushPlaylists opens the account playlist folders as the next level.
//
// pushPlaylists 把账号歌单文件夹作为下一层打开。
func (o *Media) pushPlaylists(entry mediaEntry) {
	playlists := o.index.PlaylistList()
	if len(playlists) == 0 {
		if o.client.LoggedIn() {
			o.refreshUser()
		}
		o.setStatus(uiText("No playlists", "暂无歌单"))
		return
	}
	likedID := int64(0)
	if liked := o.index.LikedPlaylist(); liked != nil {
		likedID = liked.id
	}
	entries := make([]mediaEntry, 0, len(playlists))
	for _, pl := range playlists {
		if pl.id == likedID {
			continue
		}
		entries = append(entries, mediaEntry{name: pl.name, kind: mediaEntryPlaylist, trackID: pl.id})
	}
	level := mediaLevel{title: entry.name}
	level.setLevelEntries(entries)
	o.levels = append(o.levels, level)
	o.warmCursorEntry()
}

// localEntries builds the tree rows of one local directory.
//
// localEntries 构建一个本地目录的树行。
func (o *Media) localEntries(dir string) []mediaEntry {
	entries := make([]mediaEntry, 0)
	for _, libEntry := range readLibraryEntries(dir) {
		name := libEntry.entry.Name()
		path := filepath.Join(dir, name)
		if libEntry.isDir {
			entries = append(entries, mediaEntry{name: name, kind: mediaEntryLocalDir, path: path})
			continue
		}
		entries = append(entries, mediaEntry{name: name, kind: mediaEntryLocalFile, path: path, mtime: libEntry.info.ModTime()})
	}
	return entries
}

// pushLocalLevel opens one local directory as the next level.
//
// pushLocalLevel 把一个本地目录作为下一层打开。
func (o *Media) pushLocalLevel(entry mediaEntry) {
	if entry.path == "" || !dirExists(entry.path) {
		o.setStatus(uiText("Directory not found: ", "目录不存在：") + entry.name)
		return
	}
	level := mediaLevel{title: entry.name, dirPath: entry.path}
	level.setLevelEntries(o.localEntries(entry.path))
	o.levels = append(o.levels, level)
	o.rebuildLevelEntries(o.currentLevel(), false)
}

// refreshLocalLevels re-reads the visible local directory levels after files
// changed on disk, keeps the cursors on the same entries and drops levels whose
// directory vanished. A level with an active filter keeps it. It reports
// whether anything visible changed.
//
// refreshLocalLevels 在磁盘文件变化后重读可见的本地目录层，光标保持在原条目上，
// 目录消失的层会被丢弃。过滤生效中的层保留过滤。返回可见内容是否有变化。
func (o *Media) refreshLocalLevels() bool {
	changed := false
	for i := 0; i < len(o.levels); i++ {
		level := &o.levels[i]
		if level.dirPath == "" {
			continue
		}
		if !dirExists(level.dirPath) {
			o.levels = o.levels[:i]
			changed = true
			break
		}
		entries := o.localEntries(level.dirPath)
		if mediaEntrySetEqual(levelSource(level), entries) {
			continue
		}
		level.setLevelEntries(entries)
		o.rebuildLevelEntries(level, true)
		changed = true
	}
	return changed
}

// mediaEntrySetEqual reports whether two listings hold the same rows in any
// order, so a selection change alone never reorders a level.
//
// mediaEntrySetEqual 报告两个列表是否包含相同的行（顺序不限），
// 使单纯的选中变化不会重排一层。
func mediaEntrySetEqual(a, b []mediaEntry) bool {
	if len(a) != len(b) {
		return false
	}
	type row struct {
		kind int
		name string
		path string
	}
	count := make(map[row]int, len(a))
	for _, entry := range a {
		count[row{entry.kind, entry.name, entry.path}]++
	}
	for _, entry := range b {
		key := row{entry.kind, entry.name, entry.path}
		count[key]--
		if count[key] < 0 {
			return false
		}
	}
	return true
}

// enterPlaylist loads a playlist folder. With replace set the playlist
// becomes the folder's songs and playback starts; the song level stays
// closed. Without replace the song level opens and the playlist is untouched.
//
// enterPlaylist 加载歌单文件夹。replace 为真时播放列表换成该文件夹的歌曲并
// 启动播放，不打开歌曲层。replace 为假时打开歌曲层，播放列表不动。
func (o *Media) enterPlaylist(entry mediaEntry, replace bool) {
	if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && !pl.stale {
		o.enterLoaded(entry.name, *pl, replace)
		return
	}
	if !o.requireLogin() {
		return
	}
	if o.loading {
		return
	}
	o.loading = true
	o.setStatus(uiText("Loading: ", "加载：") + entry.name)
	o.index.FetchTracks(o.client, entry.trackID, func(pl idxPlaylist, err error) {
		o.app.actionQueue <- func() {
			o.loading = false
			if err != nil {
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + err.Error())
				return
			}
			o.enterLoaded(entry.name, pl, replace)
		}
	})
}

// enterLoaded either opens the song level without touching the playlist, or
// replaces the playlist and starts playing while the view switches to the
// player page. Replacing never enters the level.
//
// enterLoaded 两种行为：不替换播放列表时打开歌曲层；
// 替换时启动播放并切到播放器页，不进入歌曲层。
func (o *Media) enterLoaded(title string, pl idxPlaylist, replace bool) {
	entries := songEntries(pl)
	if !replace {
		level := mediaLevel{title: title}
		level.setLevelEntries(entries)
		o.levels = append(o.levels, level)
		o.warmCursorEntry()
		return
	}
	o.replacePlaylistWith(entries)
	o.setStatus(fmt.Sprintf(uiText("%s · %d songs", "%s · %d 首"), pl.name, len(pl.tracks)))
	o.playListStart(entries)
}

// replacePlaylistWith clears the playlist and fills it with the placeholder
// paths of the songs in display order.
//
// replacePlaylistWith 清空播放列表，按显示顺序用歌曲的占位路径填充。
func (o *Media) replacePlaylistWith(entries []mediaEntry) {
	paths := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.kind != mediaEntrySong || entry.track.path == "" || seen[entry.track.path] {
			continue
		}
		seen[entry.track.path] = true
		paths = append(paths, entry.track.path)
	}
	o.commitPlaylist(paths)
}

// selectAdvance moves the cursor one row down without wrapping, so pressing
// space on row after row selects one song after another. It is the selection
// flow of the original BM library.
//
// selectAdvance 把光标下移一行不循环，空格逐行按下去就逐行选中，
// 沿用原版 BM 媒体库的选择流。
func (o *Media) selectAdvance() {
	level := o.currentLevel()
	if level.cursor < len(level.entries)-1 {
		level.cursor++
		o.prefetchPreview()
	}
}

// toggleCursor adds or removes the songs of the entry under the cursor. On a
// playlist folder it toggles every song of that folder, on a local directory
// every song under it.
//
// toggleCursor 加入或移出光标处条目的歌曲。光标在歌单文件夹上时切换该文件夹的
// 全部歌曲，在本地目录上时切换其下全部歌曲。
func (o *Media) toggleCursor() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntrySong:
		o.selectAdd(entry.track.path)
	case mediaEntryLocalFile:
		o.selectAdd(entry.path)
	case mediaEntryPlaylist:
		pl := o.index.Playlist(entry.trackID)
		if pl == nil || !pl.loaded {
			o.setStatus(uiText("Load the folder first: ", "加载后再选择：") + entry.name)
			o.prefetchPreview()
			return
		}
		o.toggleTracks(pl.tracks)
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		o.togglePaths(collectLocalSongs(entry.path))
	}
}

// toggleLevel adds or removes every song of the current level.
//
// toggleLevel 加入或移出当前层的全部歌曲。
func (o *Media) toggleLevel() {
	level := o.currentLevel()
	tracks := make([]idxTrack, 0, len(level.entries))
	paths := make([]string, 0, len(level.entries))
	for _, entry := range level.entries {
		switch entry.kind {
		case mediaEntrySong:
			tracks = append(tracks, entry.track)
		case mediaEntryLocalFile:
			paths = append(paths, entry.path)
		}
	}
	if len(tracks) > 0 {
		o.toggleTracks(tracks)
	}
	if len(paths) > 0 {
		o.togglePaths(paths)
	}
}

// toggleTracks flips the playlist membership of a batch of tracks.
//
// toggleTracks 切换一批曲目在播放列表中的状态。
func (o *Media) toggleTracks(tracks []idxTrack) {
	paths := make([]string, 0, len(tracks))
	for _, track := range tracks {
		paths = append(paths, track.path)
	}
	o.togglePaths(paths)
}

// selectAdd adds one song to the playlist. A song already inside stays and
// gets a hint instead of being dropped, so building a list with the select
// key can never lose rows; removing songs lives on the playlist page.
//
// selectAdd 把一首歌加入播放列表。已在列表的歌保持不动并给出提示，
// 用选择键组列表不会丢行；移除歌曲在播放列表页进行。
func (o *Media) selectAdd(path string) {
	o.status = ""
	set := o.playlistSet()
	if set[path] {
		o.setStatus(uiText("Already in the playlist", "已在播放列表"))
		return
	}
	o.commitPlaylist(append(append([]string(nil), o.app.Playlist...), path))
}

// togglePaths flips the playlist membership of a batch of paths: when every
// path sits in the playlist all of them are removed, otherwise the missing
// ones are appended.
//
// togglePaths 切换一批路径在播放列表中的状态：全部在内则全部移出，
// 否则追加缺失的路径。
func (o *Media) togglePaths(paths []string) {
	o.status = ""
	set := o.playlistSet()
	allIn := len(paths) > 0
	for _, path := range paths {
		if !set[path] {
			allIn = false
			break
		}
	}
	updated := append([]string(nil), o.app.Playlist...)
	for _, path := range paths {
		if allIn {
			updated = removePaths(updated, []string{path})
			continue
		}
		if !set[path] {
			updated = append(updated, path)
		}
	}
	o.commitPlaylist(updated)
}

// removePaths drops every listed path from a playlist copy.
//
// removePaths 从播放列表副本中删除列出的全部路径。
func removePaths(playlist []string, paths []string) []string {
	out := make([]string, 0, len(playlist))
	for _, path := range playlist {
		if !slices.Contains(paths, path) {
			out = append(out, path)
		}
	}
	return out
}

// commitPlaylist publishes a new playlist and persists it.
//
// commitPlaylist 发布新的播放列表并持久化。
func (o *Media) commitPlaylist(playlist []string) {
	o.app.setPlaylist(playlist)
	SavePlaylist(o.app.Playlist, o.app.LibraryPath)
}

// requireLogin reports whether the account is logged in and sets a hint when
// not.
//
// requireLogin 报告账号是否已登录，未登录时给出提示。
func (o *Media) requireLogin() bool {
	if o.client.LoggedIn() {
		return true
	}
	o.setStatus(uiText("Login required. Run 「QR Code Login」 and scan with the NetEase Cloud Music app", "需要登录：选择「扫码登录」并用网易云音乐 App 扫码"))
	return false
}
