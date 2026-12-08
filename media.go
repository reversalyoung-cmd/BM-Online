package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
	mediaEntrySeparator        // 结果列表里的分隔行，不接收光标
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

// Search request sizing: the search asks one scope at a time like the FNE
// search does and one page holds searchResultLimit rows, and one scope pages
// up to searchResultPages pages. A failed fetch retries quietly every
// searchRetryDelay and only reports the failure after searchFailNotice of
// trying.
//
// 搜索请求规模：搜索一次只问一个范围，与 FNE 搜索一致，一页装
// searchResultLimit 行，一个范围最多翻到 searchResultPages 页。抓取失败时
// 每隔 searchRetryDelay 安静重试，试满 searchFailNotice 后才报告失败。
const (
	searchResultLimit = 30
	searchResultPages = 5
	searchRetryDelay  = 3 * time.Second
	searchFailNotice  = 20 * time.Second
)

// searchLinkPattern matches a NetEase share link that names one entity, the
// way the FNE parseInput recognizes a pasted link.
//
// searchLinkPattern 匹配指向一个实体的网易云分享链接，
// 与 FNE 的 parseInput 识别粘贴链接的方式一致。
var searchLinkPattern = regexp.MustCompile(`music\.163\.com/.*?(?:song|album|playlist|artist)\?id=(\d+)`)

// searchDirect names one entity the query points at directly: a share link or
// a plain numeric id. A direct query skips the keyword fetch and opens the
// entity at once.
//
// searchDirect 是查询直指的一个实体：分享链接或纯数字 id。
// 直指查询跳过关键词抓取，立即打开该实体。
type searchDirect struct {
	kind int
	id   int64
}

// parseSearchInput recognizes a direct query the way the FNE parseInput does:
// a NetEase share link carries its own kind and a plain numeric id takes the
// given search type. A keyword query reports no direct hit.
//
// parseSearchInput 按 FNE 的 parseInput 识别直指查询：网易云分享链接自带类型，
// 纯数字 id 取给定的搜索类型。关键词查询不报直指命中。
func parseSearchInput(text string, searchType int) *searchDirect {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if m := searchLinkPattern.FindStringSubmatch(trimmed); m != nil {
		kind := searchCatSongs
		switch {
		case strings.Contains(trimmed, "artist"):
			kind = searchCatArtists
		case strings.Contains(trimmed, "album"):
			kind = searchCatAlbums
		case strings.Contains(trimmed, "playlist"):
			kind = searchCatPlaylists
		}
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return nil
		}
		return &searchDirect{kind: kind, id: id}
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	for _, r := range trimmed {
		if r < '0' || r > '9' {
			return nil
		}
	}
	return &searchDirect{kind: searchType, id: id}
}

// fetchSearchGroupPage fetches one page of one result group and returns a
// closure that appends the batch to the result data and records the group
// total from page zero. The caller runs the closure on the main thread. A
// failed page returns nil and contributes nothing.
//
// fetchSearchGroupPage 抓取一个结果组的一页，返回把该批追加进结果数据的闭包，
// 首页的 total 记进组总数。调用方在主线程执行该闭包。某页失败则返回 nil，
// 不贡献内容。
func (o *Media) fetchSearchGroupPage(searchType int, query string, page int) func(*onlineSearch) {
	limit := searchResultLimit
	offset := page * limit
	switch searchType {
	case searchCatSongs, searchCatLyrics:
		fetch := o.client.SearchSongs
		if searchType == searchCatLyrics {
			fetch = o.client.SearchLyrics
		}
		batch, total, err := fetch(query, limit, offset)
		if err != nil {
			return nil
		}
		return func(data *onlineSearch) {
			if searchType == searchCatLyrics {
				data.lyrics = append(data.lyrics, batch...)
			} else {
				data.songs = append(data.songs, batch...)
			}
			if page == 0 {
				data.totals[searchType] = total
			}
		}
	case searchCatArtists:
		batch, total, err := o.client.SearchArtists(query, limit, offset)
		if err != nil {
			return nil
		}
		return func(data *onlineSearch) {
			data.artists = append(data.artists, batch...)
			if page == 0 {
				data.totals[searchType] = total
			}
		}
	case searchCatAlbums:
		batch, total, err := o.client.SearchAlbums(query, limit, offset)
		if err != nil {
			return nil
		}
		return func(data *onlineSearch) {
			data.albums = append(data.albums, batch...)
			if page == 0 {
				data.totals[searchType] = total
			}
		}
	case searchCatPlaylists:
		batch, total, err := o.client.SearchPlaylists(query, limit, offset)
		if err != nil {
			return nil
		}
		return func(data *onlineSearch) {
			data.playlists = append(data.playlists, batch...)
			if page == 0 {
				data.totals[searchType] = total
			}
		}
	}
	return nil
}

// searchGroupLoaded reports how many rows of one result group landed so far.
//
// searchGroupLoaded 报告一个结果组已落地的行数。
func searchGroupLoaded(data *onlineSearch, searchType int) int {
	switch searchType {
	case searchCatSongs:
		return len(data.songs)
	case searchCatArtists:
		return len(data.artists)
	case searchCatAlbums:
		return len(data.albums)
	case searchCatPlaylists:
		return len(data.playlists)
	case searchCatLyrics:
		return len(data.lyrics)
	}
	return 0
}

// searchPageNext returns the page index a result group should fetch next, or
// -1 when page zero has not landed yet, a fetch is already in flight, a landed
// page came back short so the results ended, or the loaded pages already hold
// every result.
//
// searchPageNext 返回结果组应抓取的下一页页号；首页未到、已有抓取在途、
// 落地页不满一页说明结果到头、或已载分页装下全部结果时返回 -1。
func searchPageNext(data *onlineSearch, searchType int) int {
	if data == nil || searchType < 0 || searchType > searchCatLyrics {
		return -1
	}
	if data.pages[searchType] == 0 || data.paging[searchType] {
		return -1
	}
	page := data.pages[searchType]
	if page >= searchResultPages {
		return -1
	}
	if data.totals[searchType] > 0 && page*searchResultLimit >= data.totals[searchType] {
		return -1
	}
	if searchGroupLoaded(data, searchType) < page*searchResultLimit {
		return -1
	}
	return page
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

// mediaEntry is one row of a tree level. readonly marks a playlist row the
// account cannot modify. coverKey and coverURL carry the cover of one online
// row and sub and count feed its cover card lines.
//
// mediaEntry 是树中一层的一行。readonly 标记账号无法修改的歌单行。
// coverKey 与 coverURL 携带在线行的封面，sub 与 count 供封面卡片行使用。
type mediaEntry struct {
	name       string
	kind       int
	trackID    int64
	track      idxTrack
	path       string
	mtime      time.Time
	searchType int
	readonly   bool
	isLink     bool
	coverKey   string
	coverURL   string
	sub        string
	count      int
}

// isDirEntry reports whether the entry opens another level instead of
// playing a song.
//
// isDirEntry 报告条目是进入下一层还是播放歌曲。
func isDirEntry(kind int) bool {
	return kind != mediaEntrySong && kind != mediaEntryLocalFile && kind != mediaEntryAccount
}

// songCoverKey returns the cover key of one song row: the decimal song id.
//
// songCoverKey 返回一个歌曲行的封面键：十进制歌曲 id。
func songCoverKey(id int64) string {
	return strconv.FormatInt(id, 10)
}

// albumCoverKey returns the cover key of one album row.
//
// albumCoverKey 返回一个专辑行的封面键。
func albumCoverKey(id int64) string {
	return "al_" + strconv.FormatInt(id, 10)
}

// artistCoverKey returns the cover key of one artist row.
//
// artistCoverKey 返回一个歌手行的封面键。
func artistCoverKey(id int64) string {
	return "ar_" + strconv.FormatInt(id, 10)
}

// playlistCoverKey returns the cover key of one playlist row.
//
// playlistCoverKey 返回一个歌单行的封面键。
func playlistCoverKey(id int64) string {
	return "pl_" + strconv.FormatInt(id, 10)
}

// mediaLevel is one level of the tree browser: a column of entries with its
// own cursor and scroll window. playlistID marks the song level of one
// playlist, zero when the level is not a playlist song list. readonly marks a
// playlist level the account cannot modify.
//
// mediaLevel 是树浏览器的一层：一列条目，带自己的光标与滚动窗口。
// playlistID 标记歌单的歌曲层，非歌单歌曲层时为 0。
// readonly 标记账号无法修改的歌单层。
// pendingBrowse 挂着记忆的浏览位置，行到达后落位。
type mediaLevel struct {
	title         string
	dirPath       string
	playlistID    int64
	readonly      bool
	entries       []mediaEntry
	base          []mediaEntry
	filter        string
	filterEngine  *search.Engine
	cursor        int
	offset        int
	pendingBrowse *browsePosition
	isSearch      bool
	searchGroup   bool
	searchType    int
	accountList   bool
	sorted        bool
	pinAccount    bool
	librarySearch bool
	widthRev      int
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
	l.widthRev++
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

	view          int
	levels        []mediaLevel
	browseHistory map[string]browsePosition
	status        string
	loading       bool

	// selectAll is the full-level selection waiting for the playlists it
	// needs; nil when nothing waits.
	//
	// selectAll 是等待所需歌单的全选；没有在等时为空。
	selectAll *selectAllState

	// refreshRetryAt blocks the automatic account refresh until the shown
	// time after a failed attempt, so a broken session never retries on every
	// page switch.
	//
	// refreshRetryAt 在一次失败后挡住自动账号刷新直到该时刻，
	// 坏掉的会话不会每次切页都重试。
	refreshRetryAt time.Time

	// userRefreshing marks an account playlist list refresh in flight and
	// userRefreshPending remembers one asked for while it flies. Refreshes run
	// one at a time and a remembered one runs after the current lands, so a
	// playlist created mid-refresh never loses its refresh.
	//
	// userRefreshing 标记账号歌单列表刷新正在途中，userRefreshPending 记住
	// 途中到达的刷新请求。刷新一次只跑一个，记住的请求在当前刷新落地后补跑，
	// 刷新途中新建的歌单不会丢掉它的刷新。
	userRefreshing     bool
	userRefreshPending bool

	qrKey     string
	qrCells   [][]bool
	qrMessage string
	qrPolled  time.Time
	qrPolling bool

	searchMode     int
	searchInputPos int
	searchType     int
	searchData     *onlineSearch
	searchGen      int
	filterGen      int
	filterTimer    *time.Timer
	createActive   bool
	createName     string
	createPos      int
	createFolder   bool
	createDir      string
	searchWarmed   map[int64]bool
	previewLoads   map[previewKey]*previewLoad
	artistAlbums   map[int64]*previewLoad
	previewBusy    map[string]bool
	savedLevels    []mediaLevel
	searchLevels   []mediaLevel
	searchQuery    string

	// libCache, libDirs and libEngine are the whole-library index of the
	// offline search copied from the original BM library page. It is built in
	// the background on the first query and dropped whenever a library scan
	// sees a change.
	//
	// libCache、libDirs、libEngine 是离线搜索用的全库索引，照搬原版 BM 的媒体库页。
	// 首次查询时在后台建立，媒体库扫描发现变化时丢弃。
	libCache    []string
	libDirs     map[string]bool
	libEngine   *search.Engine
	libBuilding bool

	// libSearchGen counts the offline search ranking passes, so a result of a
	// query the user already changed is dropped.
	//
	// libSearchGen 计数离线搜索的评分回合，用户已改掉的查询结果因此被丢弃。
	libSearchGen int

	// searchSaved parks the browsing levels while the offline search results
	// act as the only column, so clearing the search restores the tree the way
	// the original BM library restores its browsing stack.
	//
	// searchSaved 在离线搜索结果独占一屏时停放浏览层，清除搜索后按原版 BM 的
	// 做法恢复浏览栈。
	searchSaved []mediaLevel

	// dirSelections holds the directories that contain a selected song, and
	// dirSelectionGen is the playlist generation it was built for. It is derived
	// from the playlist alone, so one build serves many redraws and no directory
	// listing can make it stale.
	//
	// dirSelections 保存含选中歌曲的目录，dirSelectionGen 是建立它时的播放列表
	// 世代。它只由播放列表推导，一次建立服务多次重绘，目录列表也不会让它过期。
	dirSelections   map[string]bool
	dirSelectionGen int64

	// previewListings caches the file listing the preview column shows for a
	// local directory. Every library scan drops it, so a burst of redraws reads
	// the disk once per scan instead of once per redraw.
	//
	// previewListings 缓存预览列为本地目录显示的文件列表。每次媒体库扫描都丢弃
	// 它，一连串重绘因此每次扫描读一次盘，而不是每次重绘读一次。
	previewListings map[string][]mediaEntry

	editMode bool
	editSel  map[string]bool
	editClip editClipboard

	// editCopyAt and editSearchAt are when the copy and the search prefixes
	// opened. A zero value means that prefix waits for no second key.
	//
	// editCopyAt 与 editSearchAt 是复制前缀与搜索前缀打开的时刻。
	// 零值表示该前缀没有在等第二个键。
	editCopyAt   time.Time
	editSearchAt time.Time

	widthCache       map[levelWidthKey]levelWidthValue
	previewSortCache map[previewSortKey][]mediaEntry

	// tempLocate is the temporary root row of the song the locate landed on.
	//
	// tempLocate 是定位落上的歌的临时根行。
	tempLocate *mediaEntry

	// pickMode marks that the media tree picker is open on the search screen,
	// pickEntry is the search result it carries, and pickBaseLevels is how many
	// levels the search screen held when the picker opened.
	//
	// pickMode 表示搜索屏上的媒体树选择器已打开，pickEntry 是它携带的搜索结果，
	// pickBaseLevels 是选择器打开时搜索屏的层数。
	pickMode       bool
	pickEntry      mediaEntry
	pickBaseLevels int

	// pickWidths holds the column widths the picker froze when it opened, keyed
	// by column index, and pickWidthScreen is the window width they were
	// measured for. One added song therefore never moves a column, and only a
	// window resize measures them again.
	//
	// pickWidths 保存选择器打开时冻结的列宽，按列下标存放；pickWidthScreen 是
	// 测量这些宽度时的窗口宽度。加一首歌因此不会移动列，只有窗口尺寸变化才
	// 重新测量。
	pickWidths      map[int]int
	pickWidthScreen int
	download        *mediaDownloader

	sortMode         int
	nameDisplayMode  int
	sortDisplayTimer int
	nameDisplayTimer int
}

// NewMedia creates the media page bound to the application.
//
// NewMedia 创建绑定到应用程序的媒体库页面。
func NewMedia(app *App) *Media {
	media := &Media{
		app:             app,
		client:          app.ncmClient,
		index:           app.onlineIndex,
		view:            onlineViewTree,
		sortMode:        initialSortMode(),
		nameDisplayMode: initialNameDisplayMode(true),
	}
	media.download = newMediaDownloader(app, app.ncmClient)
	media.download.onItem = func() {
		app.enqueueAction(func() {
			media.redraw()
		})
	}
	media.download.onDone = func(done, failed, nocover int) {
		app.enqueueAction(func() {
			media.refreshLocalLevelsAsync(func() {
				media.setStatus(downloadSummaryText(done, failed, nocover))
				media.redraw()
			})
		})
	}
	installCoverCache(app.onlineIndex)
	installDownloadYield()
	return media
}

// installDownloadYield makes a download part wait while the playing song
// reports a thin buffer, so parallel downloads never starve the listener.
//
// installDownloadYield 让下载分片在正在播的歌报告缓冲不足时等待，
// 并行下载不饿听者。
func installDownloadYield() {
	ncm.YieldToPlayback = func(ctx context.Context) error {
		for playbackBandwidth.thinNow() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(streamPriorityPause):
			}
		}
		return ctx.Err()
	}
}

// installCoverCache wires the download embed path to the cover cache the
// interface fills: a download embeds the cover the screen already fetched,
// and a cover it downloads itself lands in the cache for the screen.
//
// installCoverCache 把下载嵌入路径接到界面填充的封面缓存：下载嵌入界面已抓过的
// 封面，下载到的封面也落进缓存供界面使用。
func installCoverCache(ix *onlineIndex) {
	ncm.CoverLookup = func(id int64) []byte {
		path, ok := ix.CoverPath(id)
		if !ok {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		return data
	}
	ncm.CoverStore = func(id int64, data []byte) {
		ext := ".jpg"
		if bytes.HasPrefix(data, []byte("\x89PNG")) {
			ext = ".png"
		}
		_ = os.WriteFile(filepath.Join(ix.dir, indexCoverDir, strconv.FormatInt(id, 10)+ext), data, 0644)
	}
}

// rootEntries builds the first level of the tree. The liked playlist wears
// the fixed name 我喜欢的音乐 here, so the account name in the server name
// never leaks into the root.
//
// rootEntries 构建树的第一层。喜欢的歌单在这里用固定名字「我喜欢的音乐」，
// 服务端名字里的账号名不进根层。
func (o *Media) rootEntries() []mediaEntry {
	entries := make([]mediaEntry, 0, 7)
	if liked := o.index.LikedPlaylist(); liked != nil {
		entries = append(entries, mediaEntry{name: uiText("My Liked Music", "我喜欢的音乐"), kind: mediaEntryPlaylist, trackID: liked.id})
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

// buildRootLevel builds the media tree root: the online tree with network,
// the music directory itself without it, so the page starts like the
// offline-only player.
//
// buildRootLevel 构建媒体库树的根层：有网络时是在线树，无网络时直接是音乐目录，
// 页面起步与纯离线播放器一致。
func (o *Media) buildRootLevel() mediaLevel {
	var level mediaLevel
	if o.app != nil && o.app.offlineMode {
		level = mediaLevel{title: uiText("Local Music", "本地音乐"), dirPath: o.app.LibraryPath}
		level.setLevelEntries([]mediaEntry{{name: uiText("Loading...", "加载中..."), kind: mediaEntryLoading}})
		o.scanRootLevelAsync(level.dirPath)
	} else {
		level = mediaLevel{pinAccount: true}
		level.setLevelEntries(o.rootEntries())
	}
	o.withTempLocate(&level)
	return level
}

// scanRootLevelAsync reads the music directory of the root level away from the
// main thread and folds it back in place, so the first paint of the media page
// never waits for the disk. The result is dropped when the root moved on.
//
// scanRootLevelAsync 在主线程之外读取根层的音乐目录，读完原位折回，
// 媒体库页首帧不等磁盘。根层已变化时结果丢弃。
func (o *Media) scanRootLevelAsync(dirPath string) {
	if o.app == nil || dirPath == "" {
		return
	}
	slots := []localLevelScan{{index: 0, dirPath: dirPath, needMtime: o.sortMode != 0}}
	o.app.goSafe("scan library root", func() {
		scanLocalLevels(slots)
		o.app.enqueueAction(func() {
			if len(o.levels) == 0 || o.levels[0].dirPath != dirPath {
				return
			}
			if !o.applyLocalLevelScans(slots) {
				return
			}
			o.withTempLocate(&o.levels[0])
			o.app.requestRedraw()
		})
	})
}

// currentLevel returns the level the cursor is on. When no level exists yet,
// which happens before the first Init on the session resume path, the root
// level is built first.
//
// currentLevel 返回光标所在的层。还没有层时（会话续播路径上首次 Init 之前）
// 先构建根层。
func (o *Media) currentLevel() *mediaLevel {
	if len(o.levels) == 0 {
		if o.view == onlineViewSearch {
			scope := searchScopeLevel(uiText("Search", "搜索"))
			scope.cursor = o.searchType
			o.levels = []mediaLevel{scope}
		} else {
			o.levels = []mediaLevel{o.buildRootLevel()}
		}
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
// playlist list the first time it is missing or when any playlist lacks its
// cover address. It closes the search input and keeps the search screen, so a
// page switch never loses the results and the user goes on finding songs
// there. Without network the root is the music directory and no account
// refresh runs.
//
// Init 在页面没有状态时重建根层，账号歌单列表首次缺失或有歌单缺封面地址时
// 刷新。它关闭搜索输入并保留搜索屏，切页不丢搜索结果，用户可继续在结果里找歌。
// 无网络时根层是音乐目录，且不刷新账号。
func (o *Media) Init() {
	o.searchMode = searchNone
	if len(o.levels) == 0 && o.view == onlineViewTree {
		o.levels = []mediaLevel{o.buildRootLevel()}
	}
	if o.shouldRefreshUser() {
		o.refreshUser()
	}
}

// mediaRefreshRetryDelay is how long a failed account refresh blocks the next
// automatic one.
//
// mediaRefreshRetryDelay 是一次失败的账号刷新挡住下一次自动刷新的时长。
const mediaRefreshRetryDelay = 5 * time.Minute

// noteMediaError handles one failed media request that may mean the stored
// login is gone: an expired session returns the interface to the login row and
// reports true, so the caller stops instead of showing a load failure. Any
// other error reports false and keeps the caller's own report.
//
// noteMediaError 处理一次可能意味着登录失效的媒体请求失败：会话过期时把界面
// 带回登录行并返回真，调用方就此停下，不再报加载失败。其余错误返回假，
// 保留调用方自己的上报。
func (o *Media) noteMediaError(err error) bool {
	if !errors.Is(err, ncm.ErrNotLoggedIn) {
		return false
	}
	o.expireSession()
	return true
}

// shouldRefreshUser reports whether the account playlist list needs a
// background refresh now: the session claims a login, the last failure is far
// enough behind and the list or a cover is missing.
//
// shouldRefreshUser 报告现在是否需要后台刷新账号歌单列表：会话声称已登录、
// 上次失败已过去足够久，且列表或某个封面缺失。
func (o *Media) shouldRefreshUser() bool {
	if o.app != nil && o.app.offlineMode {
		return false
	}
	if !o.client.LoggedIn() {
		return false
	}
	if time.Now().Before(o.refreshRetryAt) {
		return false
	}
	return o.index.User() == "" || o.index.missingPlaylistCovers()
}

// applyRefreshFailure records one failed account refresh. An expired session
// drops the stored cookies so the interface returns to the login row, while
// any other failure keeps the login and only waits out the retry delay; only
// that second kind reaches the desktop as a notification.
//
// applyRefreshFailure 记录一次失败的账号刷新。会话过期时清掉存储的 cookie，
// 界面回到登录行；其余失败保留登录状态，只等过退避时长。只有后一种发桌面通知。
func (o *Media) applyRefreshFailure(err error) {
	if errors.Is(err, ncm.ErrNotLoggedIn) {
		o.expireSession()
		return
	}
	o.refreshRetryAt = time.Now().Add(mediaRefreshRetryDelay)
	o.app.sendErrorNotification(uiText("Failed to refresh playlists: ", "刷新歌单失败：") + err.Error())
}

// expireSession treats the stored login as gone: it clears the cookies, says
// so in the footer and rebuilds the root so the account row turns back into
// the login row.
//
// expireSession 把存储的登录视为失效：清掉 cookie，在页脚说明，
// 并重建根层让账号行变回登录行。
func (o *Media) expireSession() {
	o.refreshRetryAt = time.Time{}
	if err := o.client.Logout(); err != nil {
		l.Warnf("could not clear the expired login cookies: %v\n\n无法清除失效的登录 cookie: %v", err, err)
	}
	o.rebuildRoot()
	o.refreshAccountLevels()
	o.setStatus(uiText("Login expired. Scan the QR code again", "登录已失效，请重新扫码登录"))
}

// refreshUser fetches the account playlist list in the background and then
// rebuilds the open account levels from it. Refreshes run one at a time: a
// call that arrives while one is in flight is remembered and runs after the
// current one lands, so a playlist created mid-refresh never loses its
// refresh.
//
// refreshUser 在后台取回账号歌单列表，随后按它重建已打开的账号层。
// 刷新一次只跑一个：途中到达的调用被记住，当前刷新落地后补跑，
// 刷新途中新建的歌单不会丢掉它的刷新。
func (o *Media) refreshUser() {
	if o.userRefreshing {
		o.userRefreshPending = true
		return
	}
	o.userRefreshing = true
	o.app.goSafe("refresh user", func() {
		err := o.index.RefreshUser(o.client)
		o.app.enqueueAction(func() {
			o.userRefreshing = false
			if err != nil {
				o.applyRefreshFailure(err)
			} else {
				o.refreshRetryAt = time.Time{}
				o.rebuildRoot()
				o.refreshAccountLevels()
				o.setStatus(uiText("Playlists updated", "歌单已更新"))
			}
			if o.userRefreshPending {
				o.userRefreshPending = false
				o.refreshUser()
			}
		})
	})
}

// refreshAccountLevels rewrites every open account playlist list level from
// the index, so a playlist created on the server shows up without leaving the
// folder. The cursor stays on the row it sat on.
//
// refreshAccountLevels 按索引重写所有已打开的账号歌单列表层，
// 服务端新建的歌单无需退出文件夹即显示。光标留在原行上。
func (o *Media) refreshAccountLevels() {
	for i := range o.levels {
		level := &o.levels[i]
		if !level.accountList {
			continue
		}
		level.setLevelEntries(o.accountPlaylistEntries())
		o.rebuildLevelEntries(level, true)
	}
}

// rebuildRoot refreshes the root level in place, keeping the cursor. Without
// network it re-reads the music directory instead of the online tree. While
// the search screen or the picker holds the level stack, the parked tree root
// refreshes instead and the visible levels stay untouched.
//
// rebuildRoot 就地刷新根层，保留光标位置。无网络时改为重读音乐目录，
// 不碰在线树。搜索屏或选择器持有层栈时改为刷新停放的树根，
// 可见的层保持不动。
func (o *Media) rebuildRoot() {
	if o.app != nil && o.app.offlineMode {
		o.libCache = nil
		if len(o.levels) > 0 && o.levels[0].dirPath != "" {
			o.scanRootLevelAsync(o.levels[0].dirPath)
			return
		}
		o.levels = []mediaLevel{o.buildRootLevel()}
		return
	}
	if len(o.levels) == 0 || o.levels[0].dirPath != "" {
		root := mediaLevel{pinAccount: true}
		root.setLevelEntries(o.rootEntries())
		o.withTempLocate(&root)
		o.levels = []mediaLevel{root}
		return
	}
	if !o.levels[0].pinAccount {
		if len(o.savedLevels) > 0 && o.savedLevels[0].pinAccount {
			parked := &o.savedLevels[0]
			parked.setLevelEntries(o.rootEntries())
			o.withTempLocate(parked)
		}
		return
	}
	root := &o.levels[0]
	root.setLevelEntries(o.rootEntries())
	o.withTempLocate(root)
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

// selectionCache returns the set of directories that hold a selected song,
// built from the current playlist instead of from a directory listing: every
// playlist entry marks its own directory and each ancestor of it. The answer
// then needs no disk read and cannot go stale the way a listing can.
//
// selectionCache 返回含有选中歌曲的目录集合，按当前播放列表建立，而不是按
// 目录列表建立：每个播放列表条目标记它自己的目录及其每个祖先。答案因此不需要
// 读盘，也不会像目录列表那样过期。
func (o *Media) selectionCache() map[string]bool {
	gen := o.app.playlistGen.Load()
	if o.dirSelections == nil || o.dirSelectionGen != gen {
		set := make(map[string]bool, len(o.app.Playlist))
		for _, songPath := range o.app.Playlist {
			for dir := filepath.Dir(songPath); ; dir = filepath.Dir(dir) {
				set[dir] = true
				if parent := filepath.Dir(dir); parent == dir {
					break
				}
			}
		}
		o.dirSelections = set
		o.dirSelectionGen = gen
	}
	return o.dirSelections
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
		return o.selectionCache()[entry.path]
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

	if o.pickMode {
		o.handlePickKey(key)
		return nil, false, nil
	}

	if o.editMode {
		o.handleEditKey(key)
		return nil, false, nil
	}

	if o.offlineLibrary() && IsKey(key, GlobalConfig.Keymap.Media.PlaylistEdit) {
		return nil, false, nil
	}

	if IsKey(key, GlobalConfig.Keymap.Media.PlaylistEdit) {
		if o.view == onlineViewSearch {
			o.enterPickMode()
		} else {
			o.enterEditMode()
		}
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
		o.navExitDir()
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Media.Search) {
		o.startSearch()
		o.redraw()
		return nil, false, nil
	}
	if o.view == onlineViewSearch && IsKey(key, GlobalConfig.Keymap.Media.Edit.Delete) {
		o.deleteFavEntry()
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
		if !o.offlineLibrary() {
			o.runCursor()
		}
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

// onlineSearch holds the result groups of the last online search. The query
// keeps the text the user typed and kw is the word the fetches send: a direct
// query sends its entity id the way the FNE doSearch sends the id as kw.
//
// onlineSearch 保存最近一次在线搜索的结果分组。query 保留用户输入的文本，
// kw 是抓取实际发送的词：直指查询发送实体 id，与 FNE 的 doSearch 把 id
// 当作 kw 发送一致。
type onlineSearch struct {
	query     string
	kw        string
	songs     []ncm.SongItem
	artists   []ncm.ArtistItem
	albums    []ncm.AlbumItem
	playlists []ncm.PlaylistItem
	lyrics    []ncm.SongItem
	pages     [searchCatLyrics + 1]int
	totals    [searchCatLyrics + 1]int
	paging    [searchCatLyrics + 1]bool
	failedAt  [searchCatLyrics + 1]time.Time
}

// previewKey names one album or artist row whose songs feed the preview
// column: the entry kind and the track id.
//
// previewKey 命名一个喂预览列的专辑行或歌手行：条目类型与曲目 id。
type previewKey struct {
	kind    int
	trackID int64
}

// previewLoad is the song rows behind one album or artist row: the name the
// level takes, the rows once loaded, a fetch in flight, the waiters that take
// the rows when the fetch lands and the time a failed fetch may run again.
//
// previewLoad 是一个专辑行或歌手行背后的曲目：层取用的名字、载入后的行、
// 在途抓取、抓取落地时取行的等待者，以及失败抓取可再次运行的时间。
type previewLoad struct {
	name    string
	rows    []mediaEntry
	loaded  bool
	flight  bool
	retryAt time.Time
	waiters []func(string, []mediaEntry, bool)
}

// levelID is the identity of one level on the stack: the playlist, the
// directory and the title it opened with.
//
// levelID 是栈上一层的身份：它打开时的歌单、目录与标题。
type levelID struct {
	playlistID  int64
	dirPath     string
	title       string
	searchType  int
	searchGroup bool
}

// levelStamp identifies where an asynchronous level push started: the
// identity of every level on the stack. A response that lands after the
// stack changed never pushes a level and never replaces the playlist, so a
// quick back never grows a lost level on the wrong parent.
//
// levelStamp 标识一次异步压层的起点：栈上每层的身份。层栈已变后落地的
// 响应永不压层、也不替换播放列表，快速返回不会把丢掉的层长到错误父层上。
type levelStamp struct {
	levels []levelID
}

// levelStamp returns the identity of the current level stack.
//
// levelStamp 返回当前层栈的身份。
func (o *Media) levelStamp() levelStamp {
	ids := make([]levelID, len(o.levels))
	for i, level := range o.levels {
		ids[i] = levelID{
			playlistID:  level.playlistID,
			dirPath:     level.dirPath,
			title:       level.title,
			searchType:  level.searchType,
			searchGroup: level.searchGroup,
		}
	}
	return levelStamp{levels: ids}
}

// levelStampMatch reports whether the level stack still holds exactly the
// levels the stamp recorded.
//
// levelStampMatch 报告层栈是否仍然恰好是印记记下的那些层。
func (o *Media) levelStampMatch(stamp levelStamp) bool {
	if len(o.levels) != len(stamp.levels) {
		return false
	}
	for i, level := range o.levels {
		if level.playlistID != stamp.levels[i].playlistID ||
			level.dirPath != stamp.levels[i].dirPath ||
			level.title != stamp.levels[i].title ||
			level.searchType != stamp.levels[i].searchType ||
			level.searchGroup != stamp.levels[i].searchGroup {
			return false
		}
	}
	return true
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
	if o.offlineLibrary() {
		o.handleLibrarySearchKey(key)
		return
	}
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
// that level in place and starts from the query of the last filter. Without
// network the key always filters in place and never opens the online screen.
// On the search screen with results shown the key reopens the input with the
// current query; the tree picker keeps its keys.
//
// startSearch 打开搜索输入。根层打开查询为空的在线搜索屏；其他层就地过滤该层，
// 并从上次过滤的查询开始。无网络时始终就地过滤，不打开在线搜索屏。
// 搜索屏已有结果时该键带着当前查询重新打开输入框；树选择器保有它的按键。
func (o *Media) startSearch() {
	o.status = ""
	if o.offlineLibrary() {
		o.openLibrarySearch()
		return
	}
	if o.view == onlineViewSearch {
		if len(o.levels) == 0 {
			o.openOnlineSearch()
			return
		}
		o.searchMode = searchOnline
		o.searchInputPos = len([]rune(o.searchQuery))
		return
	}
	if len(o.levels) > 1 {
		level := o.currentLevel()
		o.searchMode = searchFilter
		o.searchQuery = level.filter
		o.searchInputPos = len([]rune(level.filter))
		return
	}
	o.currentLevel()
	o.openOnlineSearch()
}

// offlineLibrary reports whether the page runs as the offline-only player,
// where the media library behaves and looks like the original BM library page.
//
// offlineLibrary 报告页面是否按纯离线播放器运行，此时媒体库的行为与外观
// 与原版 BM 的媒体库页一致。
func (o *Media) offlineLibrary() bool {
	return o.app != nil && o.app.offlineMode
}

// coverCards reports whether the media page draws cover cards in its current
// context: the offline media library outside terminal multiplexers. Every
// other context resolves the cover card mode to the default display.
//
// coverCards 报告媒体库页当前上下文是否绘制封面卡片：终端复用器之外的离线
// 媒体库。其余上下文把封面卡片模式解析为默认显示。
func (o *Media) coverCards() bool {
	return o.offlineLibrary() && !o.app.forcedTextMode
}

// showCards reports whether the media page draws cover cards: the cover card
// name display mode outside terminal multiplexers. The name display key
// switches between these cards and the plain text rows. The search scope
// column and the tree root column keep text rows whatever the mode shows.
//
// showCards 报告媒体库页面是否绘制封面卡片：封面卡片显示模式、终端复用器
// 之外时。名称显示键在卡片与文本行之间切换。搜索范围列与树根列不论模式
// 如何都保持文本行。
func (o *Media) showCards() bool {
	return o.app != nil && o.view != onlineViewQR && !o.app.forcedTextMode &&
		nameDisplayEffective(o.nameDisplayMode, true) == nameDisplayCoverCard
}

// currentColumnIsText reports whether the current column draws text rows:
// the search scope column and the tree root column keep their rows one per
// line whatever the card mode shows. The picker root counts as the tree root
// while the picker is open.
//
// currentColumnIsText 报告当前列是否画文本行：搜索范围列与树根列不论
// 卡片模式如何都保持一行一条。选择器打开时选择器根层算树根。
func (o *Media) currentColumnIsText() bool {
	level := o.currentLevel()
	if level.isSearch {
		return true
	}
	if o.pickMode {
		return len(o.levels) == o.pickBaseLevels+1
	}
	return len(o.levels) == 1
}

// applyOfflineSwitch resets the page state after the session mode changed. The
// offline library page and the online tree keep different search and edit
// models, so anything left open across the switch is dropped.
//
// applyOfflineSwitch 在会话模式改变后重置页面状态。离线媒体库页与在线树使用不同
// 的搜索与编辑模型，跨切换还开着的内容一律丢弃。
func (o *Media) applyOfflineSwitch() {
	o.view = onlineViewTree
	o.searchMode = searchNone
	o.searchQuery = ""
	o.searchInputPos = 0
	o.searchSaved = nil
	o.savedLevels = nil
	o.searchLevels = nil
	o.editMode = false
	o.editSel = nil
	o.editClip = editClipboard{}
	o.pickMode = false
	o.createActive = false
	o.libCache = nil
	o.libDirs = nil
	o.libEngine = nil
}

// openLibrarySearch opens the offline library search input with an empty
// query, so every search starts fresh.
//
// openLibrarySearch 以空查询打开离线媒体库搜索输入框，每次搜索都从头开始。
func (o *Media) openLibrarySearch() {
	o.searchMode = searchFilter
	if o.searchSaved == nil {
		o.searchQuery = ""
	}
	o.searchInputPos = len([]rune(o.searchQuery))
}

// handleLibrarySearchKey processes one key press of the offline library search
// input. Typing rebuilds the whole-library result list at once, enter closes
// the input and keeps the results, and esc closes the input and clears the
// search, the way the original BM library page behaves.
//
// handleLibrarySearchKey 处理离线媒体库搜索输入框的一次按键。输入即重建全库
// 结果列表，enter 关闭输入框并保留结果，esc 关闭输入框并清除搜索，
// 与原版 BM 的媒体库页一致。
func (o *Media) handleLibrarySearchKey(key rune) {
	runes := []rune(o.searchQuery)
	if o.searchInputPos > len(runes) {
		o.searchInputPos = len(runes)
	}
	switch {
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.ConfirmSearch), key == KeyArrowUp, key == KeyArrowDown:
		o.searchMode = searchNone
		return
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.EscapeSearch):
		o.searchMode = searchNone
		o.clearLibrarySearch()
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
	o.refreshLibrarySearch()
}

// librarySearchAsyncLimit is the library size above which one search ranking
// pass runs in the background. Smaller libraries rank on the main thread, so a
// common library answers without a repaint delay.
//
// librarySearchAsyncLimit 是搜索评分改为在后台运行的媒体库条目数阈值。
// 更小的媒体库在主线程评分，常见规模的库没有重绘延迟。
const librarySearchAsyncLimit = 4000

// refreshLibrarySearch rebuilds the whole-library result column for the typed
// query. The first query builds the library index in the background and reports
// progress; later queries re-score the cached paths, on a worker when the
// library is large.
//
// refreshLibrarySearch 按输入的查询重建全库结果列。首次查询在后台建立媒体库
// 索引并报告进度，之后的查询对缓存路径重新评分，媒体库很大时在工作线程上评分。
func (o *Media) refreshLibrarySearch() {
	query := o.searchQuery
	if strings.TrimSpace(query) == "" {
		o.restoreLibraryBrowse()
		return
	}
	if o.libCache == nil {
		o.buildLibraryCache()
		o.setStatus(uiText("Indexing the library…", "正在建立媒体库索引…"))
		return
	}
	if len(o.libCache) > librarySearchAsyncLimit {
		o.refreshLibrarySearchAsync(query)
		return
	}
	level := o.librarySearchLevel(query)
	level.title = uiText("Search: ", "搜索: ") + query
	o.showLibrarySearch(level)
}

// refreshLibrarySearchAsync ranks the cached library paths on a worker and
// shows the column on the main thread. A result of a query the user already
// changed is dropped.
//
// refreshLibrarySearchAsync 在工作线程上对缓存的全库路径评分，回到主线程上屏。
// 用户已改掉的查询结果丢弃。
func (o *Media) refreshLibrarySearchAsync(query string) {
	o.libSearchGen++
	gen := o.libSearchGen
	cache := o.libCache
	dirs := o.libDirs
	engine := o.libEngine
	maxDirs := GlobalConfig.App.MaxSearchDirs
	o.app.goSafe("library search", func() {
		level := buildLibrarySearchLevel(engine, cache, dirs, query, maxDirs)
		level.title = uiText("Search: ", "搜索: ") + query
		o.app.enqueueAction(func() {
			if o.libSearchGen != gen || o.searchQuery != query {
				return
			}
			o.showLibrarySearch(level)
			o.app.requestRedraw()
		})
	})
}

// buildLibraryCache walks the music library in the background and installs the
// index the offline search ranks against.
//
// buildLibraryCache 在后台遍历音乐库，并安装离线搜索评分所用的索引。
func (o *Media) buildLibraryCache() {
	if o.libBuilding {
		return
	}
	o.libBuilding = true
	root := o.app.LibraryPath
	o.app.goSafe("library search index", func() {
		cache, dirs, engine := buildLibrarySearchCache(root)
		o.app.enqueueAction(func() {
			o.libBuilding = false
			o.libCache = cache
			o.libDirs = dirs
			o.libEngine = engine
			o.setStatus("")
			if o.searchMode == searchFilter && o.searchQuery != "" {
				o.refreshLibrarySearch()
			}
			o.app.requestRedraw()
		})
	})
}

// buildLibrarySearchCache collects every audio file under the root and every
// directory holding one, so the offline search ranks paths the way the original
// BM library does. A directory already on the walk path is skipped, so a
// symlink cycle never recurses forever.
//
// buildLibrarySearchCache 收集根目录下的全部音频文件与含音频的目录，
// 使离线搜索按原版 BM 媒体库的方式对路径评分。已在遍历路径上的目录跳过，
// 符号链接成环时不会无限递归。
func buildLibrarySearchCache(root string) ([]string, map[string]bool, *search.Engine) {
	files := make(map[string]bool)
	dirs := make(map[string]bool)
	onPath := make(map[string]bool)
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = filepath.Clean(root)
	}
	var walk func(string)
	walk = func(dirPath string) {
		real := realDirPath(dirPath)
		if onPath[real] {
			return
		}
		onPath[real] = true
		defer delete(onPath, real)
		for _, entry := range localEntries(dirPath, false) {
			if entry.kind == mediaEntryLocalDir {
				walk(entry.path)
				continue
			}
			files[entry.path] = true
			for dir := dirPath; dir != absRoot && filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
				dirs[dir] = true
			}
		}
	}
	walk(absRoot)
	cache := make([]string, 0, len(files)+len(dirs))
	for path := range files {
		cache = append(cache, path)
	}
	for path := range dirs {
		cache = append(cache, path)
	}
	engine := search.New()
	engine.BuildFromPaths(cache)
	return cache, dirs, engine
}

// librarySearchLevel ranks the cached library paths against one query and
// builds the result column: directories first, capped at max_search_dirs, then
// files, both ordered by score. A separator row sits between the two groups.
//
// librarySearchLevel 用一个查询对缓存的媒体库路径评分并构建结果列：目录在前，
// 数量受 max_search_dirs 限制，文件在后，两组都按分数排序。
// 两组之间有一条分隔行。
func (o *Media) librarySearchLevel(query string) mediaLevel {
	return buildLibrarySearchLevel(o.libEngine, o.libCache, o.libDirs, query, GlobalConfig.App.MaxSearchDirs)
}

// buildLibrarySearchLevel ranks the cached library paths against one query and
// builds the result column: directories first, capped at maxDirs, then files,
// both ordered by score. A separator row sits between the two groups. It only
// touches the values it is handed, so a worker may call it.
//
// buildLibrarySearchLevel 用一个查询对缓存的媒体库路径评分并构建结果列：目录在前，
// 数量受 maxDirs 限制，文件在后，两组都按分数排序。两组之间有一条分隔行。
// 它只触碰传入的值，工作线程可以调用。
func buildLibrarySearchLevel(engine *search.Engine, cache []string, dirs map[string]bool, query string, maxDirs int) mediaLevel {
	type scoredItem struct {
		path  string
		dir   bool
		score float64
		name  string
	}
	prepared := engine.Prepare(query)
	items := make([]scoredItem, 0, 64)
	for _, path := range cache {
		score := engine.ScorePrepared(prepared, path)
		if score <= 0 {
			continue
		}
		items = append(items, scoredItem{path: path, dir: dirs[path], score: score, name: filepath.Base(path)})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].dir != items[j].dir {
			return items[i].dir
		}
		if math.Abs(items[i].score-items[j].score) > 0.0001 {
			return items[i].score > items[j].score
		}
		return strings.ToLower(items[i].name) < strings.ToLower(items[j].name)
	})
	if maxDirs <= 0 {
		maxDirs = 15
	}
	entries := make([]mediaEntry, 0, len(items)+1)
	dirCount := 0
	for _, item := range items {
		if item.dir && dirCount >= maxDirs {
			continue
		}
		kind := mediaEntryLocalFile
		if item.dir {
			kind = mediaEntryLocalDir
			dirCount++
		}
		entries = append(entries, mediaEntry{name: item.name, kind: kind, path: item.path})
	}
	if dirCount > 0 && dirCount < len(entries) {
		withSeparator := make([]mediaEntry, 0, len(entries)+1)
		withSeparator = append(withSeparator, entries[:dirCount]...)
		withSeparator = append(withSeparator, mediaEntry{kind: mediaEntrySeparator})
		withSeparator = append(withSeparator, entries[dirCount:]...)
		entries = withSeparator
	}
	level := mediaLevel{title: uiText("Search", "搜索"), librarySearch: true}
	level.setLevelEntries(entries)
	return level
}

// showLibrarySearch puts the result column on screen and parks the browsing
// levels, so the search results act as the root column and clearing the search
// restores the tree.
//
// showLibrarySearch 把结果列放上屏并停放浏览层，搜索结果因此充当根列，
// 清除搜索后恢复树。
func (o *Media) showLibrarySearch(level mediaLevel) {
	if o.searchSaved == nil {
		o.searchSaved = o.levels
	}
	o.levels = []mediaLevel{level}
}

// restoreLibraryBrowse puts the parked browsing levels back on screen.
//
// restoreLibraryBrowse 把停放的浏览层放回屏上。
func (o *Media) restoreLibraryBrowse() {
	if o.searchSaved == nil {
		return
	}
	o.levels = o.searchSaved
	o.searchSaved = nil
}

// clearLibrarySearch drops the query and the result column and restores the
// browsing levels the search replaced.
//
// clearLibrarySearch 丢弃查询与结果列，并恢复被搜索取代的浏览层。
func (o *Media) clearLibrarySearch() {
	o.searchQuery = ""
	o.searchInputPos = 0
	o.restoreLibraryBrowse()
}

// libraryFooterText builds the footer of the offline library page: the status
// message first, then the name display or sort mode a switch is showing, and
// otherwise the current path relative to the music library root. It is the
// footer of the original BM library page.
//
// libraryFooterText 构建离线媒体库页的页脚：先状态消息，其次切换后短时显示的
// 名称显示或排序方式，其余时候是相对音乐库根目录的当前路径。
// 这就是原版 BM 媒体库页的页脚。
func (o *Media) libraryFooterText() string {
	if o.status != "" {
		return o.status
	}
	if o.nameDisplayTimer > 0 {
		return uiText("Name: ", "名称: ") + nameDisplayModeName(nameDisplayEffective(o.nameDisplayMode, o.coverCards() || o.showCards()))
	}
	if o.sortDisplayTimer > 0 {
		return uiText("Sort: ", "排序: ") + o.sortDisplayName(*o.currentLevel())
	}
	dir := o.app.LibraryPath
	if len(o.levels) > 0 && o.currentLevel().dirPath != "" {
		dir = o.currentLevel().dirPath
	}
	return uiText("Path: ", "路径: ") + libraryDisplayPath(o.app.LibraryPath, dir)
}

// libraryDisplayPath names the current directory relative to the music library
// root, using the root folder name as the first path element.
//
// libraryDisplayPath 以音乐库根目录名为第一个路径元素，给出相对根目录的当前目录名。
func libraryDisplayPath(root, dir string) string {
	root = filepath.Clean(root)
	rootName := filepath.Base(root)
	if rootName == "." || rootName == string(filepath.Separator) {
		rootName = root
	}
	rel, err := filepath.Rel(root, filepath.Clean(dir))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return rootName
	}
	return filepath.Join(rootName, rel)
}

// entrySelectable reports whether a row may hold the cursor. The separator row
// of the library search results never may.
//
// entrySelectable 报告一行是否可以放光标。媒体库搜索结果的分隔行永远不行。
func entrySelectable(entry mediaEntry) bool {
	return entry.kind != mediaEntrySeparator
}

// stepSelectable moves the cursor one selectable row forward or backward and
// wraps around, so the separator row is never landed on.
//
// stepSelectable 把光标向前或向后移动到一个可选中的行并循环，
// 分隔行永远不会被落上。
func stepSelectable(level *mediaLevel, delta int) {
	n := len(level.entries)
	if n == 0 {
		return
	}
	for range n {
		level.cursor = (level.cursor + delta + n) % n
		if entrySelectable(level.entries[level.cursor]) {
			return
		}
	}
}

// editSelectable reports whether a row may hold the edit mode cursor. The
// logout row, the loading row and the temporary locate row never may, so the
// cursor never lands on a row the edit keys leave alone.
//
// editSelectable 报告一行是否可以放编辑模式光标。退出登录行、加载行与定位
// 临时行永远不行，光标因此不会停在编辑键不处理的行上。
func (o *Media) editSelectable(entry mediaEntry) bool {
	switch entry.kind {
	case mediaEntryAccount, mediaEntryLoading, mediaEntrySeparator:
		return false
	}
	if o.tempLocate != nil && editEntryPart(entry) == editEntryPart(*o.tempLocate) {
		return false
	}
	return true
}

// stepEditCursor moves the edit mode cursor one selectable row forward or
// backward and wraps around, so the rows the edit mode never lands on are
// skipped.
//
// stepEditCursor 把编辑模式光标向前或向后移到一行可选行并循环，
// 编辑模式永不落上的行被跳过。
func (o *Media) stepEditCursor(level *mediaLevel, delta int) {
	n := len(level.entries)
	if n == 0 {
		return
	}
	for range n {
		level.cursor = (level.cursor + delta + n) % n
		if o.editSelectable(level.entries[level.cursor]) {
			return
		}
	}
}

// clampSelectable keeps the cursor inside the rows and moves it forward off the
// separator row.
//
// clampSelectable 把光标限制在行内，并向前移出分隔行。
func clampSelectable(level *mediaLevel) {
	if len(level.entries) == 0 {
		level.cursor = 0
		return
	}
	level.cursor = min(max(level.cursor, 0), len(level.entries)-1)
	if entrySelectable(level.entries[level.cursor]) {
		return
	}
	for i := range level.entries {
		if entrySelectable(level.entries[i]) {
			level.cursor = i
			return
		}
	}
	level.cursor = 0
}

// commitSelectionPlaylist publishes a playlist change of the media selection
// and starts playback when the change added songs while no song is loaded.
// A loaded song is playing or paused and keeps its place in both states. The
// online tree and the offline library share this one rule. The start takes
// the first song of the playlist, or a random one in the shuffle mode, the
// way the original BM library starts a selection.
//
// commitSelectionPlaylist 发布媒体库选中动作的播放列表变更，变更加入歌曲且
// 没有歌曲载入时立即开始播放。载入的歌处于播放或暂停，两种状态都保留原位。
// 在线树与离线媒体库共用这条规则。起播取播放列表的第一首，随机模式下取
// 随机一首，与原版 BM 媒体库选中即起播的做法一致。
func (o *Media) commitSelectionPlaylist(playlist []string, added bool) {
	o.app.setPlaylist(playlist)
	SavePlaylist(o.app.Playlist, o.app.LibraryPath)
	if !added || len(playlist) == 0 || o.app.player != nil {
		return
	}
	start := playlist[0]
	if o.app.randomStartPreferred() {
		start = playlist[o.app.pickRandomIndex("")]
	}
	o.app.PlaySongWithSwitchAndRender(start, false, false)
}

// startEditModeSearch opens the filter input inside the playlist edit mode.
// The filter applies to the current level at every depth, the root included,
// so the edit mode never leaves for the online search screen.
//
// startEditModeSearch 在歌单编辑模式内打开过滤输入框。过滤作用于任何深度的
// 当前层，根层在内，编辑模式因此从不转到在线搜索屏。
func (o *Media) startEditModeSearch() {
	o.status = ""
	level := o.currentLevel()
	o.searchMode = searchFilter
	o.searchQuery = level.filter
	o.searchInputPos = len([]rune(level.filter))
}

// openOnlineSearch parks the tree and opens the online search screen. A search
// the page kept from an earlier visit comes back with its query, its result
// levels and the input carrying the query, so leaving the screen never loses
// the search. Without a kept search the input opens with an empty query.
//
// openOnlineSearch 停放树并打开在线搜索屏。上次离开时保留的搜索带着查询、结果层
// 与填好查询的输入框回来，离开搜索屏不会丢掉搜索。没有保留的搜索时输入框以
// 空查询打开。
func (o *Media) openOnlineSearch() {
	if o.view != onlineViewSearch {
		o.savedLevels = o.levels
		o.levels = nil
	}
	if len(o.searchLevels) > 0 {
		o.levels = o.searchLevels
		o.searchLevels = nil
		o.searchMode = searchOnline
		o.searchInputPos = len([]rune(o.searchQuery))
		o.view = onlineViewSearch
		return
	}
	o.searchQuery = ""
	o.searchInputPos = 0
	o.searchMode = searchOnline
	o.view = onlineViewSearch
}

// exitSearchView restores the tree levels parked when the online search
// opened, so the search screen never leaks the tree root beside its results.
// The query and the result levels stay in the page until the next search or
// the process end, so coming back shows the same search. Only the tree page
// itself comes back now.
//
// exitSearchView 恢复在线搜索打开时停放的树层，搜索屏的结果旁永远不会露出树根层。
// 查询与结果层留在页面里，直到下次搜索或进程退出，回来时看到同一个搜索。
// 当下回到的只是树页本身。
func (o *Media) exitSearchView() {
	if o.view == onlineViewSearch {
		for i := 1; i < len(o.levels); i++ {
			o.rememberBrowse(o.levels[i])
		}
		o.searchLevels = o.levels
	}
	o.view = onlineViewTree
	o.searchMode = searchNone
	if o.savedLevels != nil {
		o.levels = o.savedLevels
		o.savedLevels = nil
		return
	}
	o.levels = nil
}

// closeSearchPage force closes the online search page: the picker, the input
// and the results all go at once and the tree takes the screen back. The
// search cache stays warm, so the same query still comes back instantly.
//
// closeSearchPage 强制关闭在线搜索屏：选择器、输入框与结果一次性收走，
// 树回到屏上。搜索缓存保持温热，同一查询依旧立即回来。
func (o *Media) closeSearchPage() {
	if o.pickMode {
		o.exitPickMode()
	}
	o.exitSearchView()
	o.redraw()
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
// filterSettle is the pause one filter pass waits for, so half typed queries
// never cost a pass and typing stays light.
//
// filterSettle 是一次过滤前的停顿，打到一半的查询不付代价，输入保持轻快。
const filterSettle = 60 * time.Millisecond

// applyFilter schedules one filter pass over the current level after a short
// pause. The ranking runs away from the UI thread and streams its matches back
// in batches; the index of a level is built once and reused, so a keystroke
// only re-scores. The pass belongs to the level filter input, never to the
// online search which runs on enter alone.
//
// applyFilter 在短暂停顿后安排一次当前层的过滤。评分在 UI 线程之外跑，匹配
// 分批流回；一层的索引只建一次重复用，击键只做评分。这次过滤只属于层级过滤
// 输入，与只在回车后才跑的在线搜索无关。
func (o *Media) applyFilter() {
	level := o.currentLevel()
	level.widthRev++
	level.filter = o.searchQuery
	if level.filter == "" {
		o.filterGen++
		level.filterEngine = nil
		o.rebuildLevelEntries(level, false)
		return
	}
	if o.filterTimer != nil {
		o.filterTimer.Stop()
	}
	o.filterTimer = time.AfterFunc(filterSettle, func() {
		o.app.safeRun("filter level", func() {
			o.app.enqueueAction(o.runLevelFilter)
		})
	})
}

// runLevelFilter starts the ranking pass of the current level and streams its
// matches back. The index is reused while the row count holds and rebuilt in
// the worker when it went stale.
//
// runLevelFilter 启动当前层的评分并流回匹配。行数未变就复用索引，
// 过期时在工作线程重建。
func (o *Media) runLevelFilter() {
	level := o.currentLevel()
	query := level.filter
	if query == "" {
		return
	}
	o.filterGen++
	gen := o.filterGen
	full := append([]mediaEntry(nil), levelSource(level)...)
	level.entries = nil
	level.cursor = 0
	level.offset = 0
	engine := level.filterEngine
	o.app.goSafe("filter level", func() {
		if engine == nil || engine.DocCount() != len(full) {
			engine = newLevelSearchEngine(full)
		}
		prepared := engine.Prepare(query)
		type scoredEntry struct {
			entry mediaEntry
			score float64
		}
		all := make([]scoredEntry, 0, 64)
		stream := make([]mediaEntry, 0, 64)
		flush := func(done bool) {
			if len(stream) == 0 && !done {
				return
			}
			rows := stream
			stream = make([]mediaEntry, 0, 64)
			sorted := make([]mediaEntry, 0, len(all))
			sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
			for _, result := range all {
				sorted = append(sorted, result.entry)
			}
			o.app.enqueueAction(func() {
				if gen != o.filterGen || o.currentLevel().filter != query {
					return
				}
				level := o.currentLevel()
				if done {
					level.entries = sorted
					level.filterEngine = engine
				} else {
					level.entries = append(level.entries, rows...)
				}
				level.cursor = min(level.cursor, max(len(level.entries)-1, 0))
				level.offset = min(level.offset, level.cursor)
				o.app.requestRedraw()
			})
		}
		scanned := 0
		for _, entry := range full {
			score := engine.ScorePrepared(prepared, entry.name)
			if score > 0 {
				all = append(all, scoredEntry{entry: entry, score: score})
				stream = append(stream, entry)
			}
			scanned++
			if len(stream) >= 200 || scanned%4096 == 0 {
				flush(false)
			}
		}
		flush(true)
	})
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
	level.widthRev++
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

// submitOnlineSearch opens the result tree at once and fetches the first page
// of the five result groups in parallel: each group shows its rows as soon as
// that group lands and the remaining pages load on demand while scrolling. A
// newer query supersedes one still in flight.
//
// submitOnlineSearch 立即打开结果树，并行抓取五组结果各自的首页：哪组到达就
// 显示哪组，余下分页在滚动到接近末尾时按需加载。新查询顶掉在途的旧查询。
// submitOnlineSearch presents one query. A query already held in the cache
// shows its rows at once and keeps every fetch of that search alive; a
// different query drops the previous cache and fetches fresh. The cache of
// one search thus makes the same query instant and dies only when a new
// search replaces it.
//
// submitOnlineSearch 呈现一个查询。缓存里已有的查询立即显示结果，
// 该搜索的抓取继续活着；换了查询才丢弃旧缓存并重新抓取。
// 同一查询再搜立即出结果，缓存只在新搜索取代它时才消亡。
// submitOnlineSearch runs one search of the query the way the FNE doSearch
// works: a direct link or numeric id opens its entity at once, and a keyword
// fetches the scope under the cursor alone, one request at a time.
//
// submitOnlineSearch 按 FNE 的 doSearch 执行一次查询搜索：直指链接或数字 id
// 立即打开其实体，关键词则只抓光标处的范围，一次一个请求。
func (o *Media) submitOnlineSearch(query string) {
	if strings.TrimSpace(query) == "" {
		return
	}
	scope := searchScopeLevel(uiText("Search: ", "搜索: ") + query)
	scope.cursor = o.searchType
	o.levels = []mediaLevel{scope}
	direct := parseSearchInput(query, o.searchType)
	kw := query
	if direct != nil {
		kw = strconv.FormatInt(direct.id, 10)
	}
	data := o.searchData
	fresh := data == nil || data.query != query
	if fresh {
		o.clearSearchCache()
		data = &onlineSearch{query: query, kw: kw}
		o.searchData = data
	}
	if direct != nil {
		switch direct.kind {
		case searchCatAlbums:
			o.openAlbum(mediaEntry{name: query, kind: mediaEntryAlbum, trackID: direct.id}, false)
			return
		case searchCatArtists:
			o.openArtistAlbums(direct.id, query)
			return
		}
	}
	if !fresh {
		o.setStatus("")
	} else {
		o.setStatus(uiText("Searching: ", "搜索中：") + query)
	}
	o.fetchSearchGroupFirst(o.searchType)
}

// fetchSearchGroupFirst fetches page zero of one result group when no page
// landed yet and merges it like a paged fetch. Every group fetches alone, so
// moving the scope cursor starts the search of that group the way the FNE tab
// switch followed by one search runs one request. One landed page asks for the
// next at once, so the group fills to its cap without the cursor walking.
//
// fetchSearchGroupFirst 在一个结果组一页都未到达时抓取其首页，
// 并像分页抓取一样合并。每组单独抓取，因此移动范围光标就开搜该组，
// 相当于 FNE 切标签后跟一次搜索，链上一次只有一个请求在途。
// 一页落地立即要下一页，该组装到页数上限为止，光标不必走近。
func (o *Media) fetchSearchGroupFirst(searchType int) {
	data := o.searchData
	if data == nil || data.pages[searchType] != 0 || data.paging[searchType] {
		return
	}
	data.paging[searchType] = true
	gen := o.searchGen
	query := data.kw
	o.app.goSafe("search group", func() {
		fill := o.fetchSearchGroupPage(searchType, query, 0)
		o.app.enqueueAction(func() {
			if !o.mergeSearchResult(gen, data, fill) {
				return
			}
			data.paging[searchType] = false
			if fill != nil {
				data.pages[searchType] = 1
				data.failedAt[searchType] = time.Time{}
				o.refreshSearchGroup(searchType)
				o.finishSearchGroup(data, searchType)
				o.loadMoreSearch(searchType)
			} else {
				o.failSearchGroup(data, searchType, 0)
			}
			o.app.requestRedraw()
		})
	})
}

// failSearchGroup records one failed page fetch of a result group and keeps
// trying: the same page fetches again after searchRetryDelay and the status
// bar reports the failure only once the streak runs searchFailNotice long,
// so the screen keeps loading quietly before it complains. The first landed
// row repaints the preview at once.
//
// failSearchGroup 记录一个结果组一页抓取的失败并保持重试：同一页隔
// searchRetryDelay 再抓，连续失败满 searchFailNotice 后状态栏才报告失败，
// 屏幕先安静地加载。第一批落地的行立即重画预览。
func (o *Media) failSearchGroup(data *onlineSearch, searchType, page int) {
	now := time.Now()
	if data.failedAt[searchType].IsZero() {
		data.failedAt[searchType] = now
	}
	if now.Sub(data.failedAt[searchType]) >= searchFailNotice {
		o.setStatus(uiText("Search fetch failed, retrying…", "搜索抓取失败，自动重试中…"))
	}
	gen := o.searchGen
	time.AfterFunc(searchRetryDelay, func() {
		o.app.safeRun("search retry", func() {
			o.app.enqueueAction(func() {
				if gen != o.searchGen {
					return
				}
				if page == 0 {
					o.fetchSearchGroupFirst(searchType)
					return
				}
				o.loadMoreSearch(searchType)
			})
		})
	})
}

// finishSearchGroup runs the closeout of one landed result group: an empty
// group reports no result and the playlist group warms its playlists.
//
// finishSearchGroup 执行一个结果组到达后的收尾：空组报告无结果，
// 歌单组预热它的歌单。
func (o *Media) finishSearchGroup(data *onlineSearch, searchType int) {
	_, entries := o.searchCategoryEntries(searchType)
	if len(entries) == 0 {
		if o.view == onlineViewSearch {
			o.setStatus(uiText("No results for ", "没有搜索结果：") + data.query)
		}
		return
	}
	if searchType == searchCatPlaylists {
		o.warmSearchPlaylists()
	}
}

// mergeSearchResult applies one fetched result batch when the search that
// fetched it still owns the screen and reports whether it applied. The batch
// of a search that has ended is dropped, so late results never touch the tree
// or the data of a newer search.
//
// mergeSearchResult 应用一批抓取到的结果并报告是否已应用；仅当抓取它的搜索
// 仍持有屏幕时才应用。已结束的搜索的批次直接丢弃，迟到的结果不碰树，
// 也不碰新搜索的数据。
func (o *Media) mergeSearchResult(gen int, data *onlineSearch, fill func(*onlineSearch)) bool {
	if gen != o.searchGen {
		return false
	}
	if fill != nil {
		fill(data)
	}
	return true
}

// refreshSearchGroup redraws the open level of one result group from the
// result data, so rows that landed after the level opened appear at once.
//
// refreshSearchGroup 按结果数据重画该结果组的已打开层，
// 使层打开后才到达的行立即出现。
func (o *Media) refreshSearchGroup(searchType int) {
	for i := range o.levels {
		level := &o.levels[i]
		if !level.searchGroup || level.searchType != searchType {
			continue
		}
		_, entries := o.searchCategoryEntries(searchType)
		level.setLevelEntries(entries)
		level.cursor = min(level.cursor, max(len(entries)-1, 0))
	}
}

// loadMoreSearch fetches the next page of one result group and appends it to
// the result data. One landed page asks for the next at once, so the rows
// below the fold arrive without the cursor walking toward them.
//
// loadMoreSearch 抓取结果组的下一页并追加进结果数据。一页落地立即要下一页，
// 折叠线以下的行不必等光标走近就到达。
func (o *Media) loadMoreSearch(searchType int) {
	page := searchPageNext(o.searchData, searchType)
	if page < 0 {
		return
	}
	data := o.searchData
	data.paging[searchType] = true
	gen := o.searchGen
	query := data.kw
	o.app.goSafe("search page", func() {
		fill := o.fetchSearchGroupPage(searchType, query, page)
		o.app.enqueueAction(func() {
			if !o.mergeSearchResult(gen, data, fill) {
				return
			}
			data.paging[searchType] = false
			if fill != nil {
				data.pages[searchType] = page + 1
				data.failedAt[searchType] = time.Time{}
				o.refreshSearchGroup(searchType)
				o.loadMoreSearch(searchType)
			} else {
				o.failSearchGroup(data, searchType, page)
			}
			o.app.requestRedraw()
		})
	})
}

// warmSearchPlaylists starts one background load for every searched playlist,
// four fetches at a time, so moving the cursor inside the results previews and
// opens them from memory without new requests and the burst never hammers the
// server. Each finish repaints, so the loading placeholder gives way to the
// cached songs at once. The cache drops when the search ends.
//
// warmSearchPlaylists 为搜索到的每个歌单启动一次后台加载，一次至多 4 个并发，
// 结果里移动光标时预览与打开都走内存，不发新请求，一阵并发也不锤服务端。
// 每次完成都重绘，加载占位立即换成缓存的曲目。搜索结束时清空缓存。
func (o *Media) warmSearchPlaylists() {
	if o.searchData == nil {
		return
	}
	if o.searchWarmed == nil {
		o.searchWarmed = make(map[int64]bool)
	}
	sem := make(chan struct{}, 4)
	for _, playlist := range o.searchData.playlists {
		id := playlist.ID
		if o.searchWarmed[id] {
			continue
		}
		if pl := o.index.Playlist(id); pl != nil && pl.loaded && !pl.stale {
			continue
		}
		if o.index.FetchFailed(id) {
			continue
		}
		o.searchWarmed[id] = true
		sem <- struct{}{}
		o.index.FetchTracks(o.client, id, func(idxPlaylist, error) {
			<-sem
			o.app.requestRedraw()
		})
	}
}

// clearSearchCache drops the playlist contents the search warmed up and
// moves the search generation forward, so a fetch still in flight can never
// land after the search that asked for it was replaced. The cache of one
// search lives until a different search runs.
//
// clearSearchCache 清空搜索预热的歌单内容缓存并推进搜索世代，
// 在途抓取永远无法落在已被取代的搜索之后。一次搜索的缓存
// 活到另一个搜索执行时。
func (o *Media) clearSearchCache() {
	o.searchGen++
	for id := range o.searchWarmed {
		o.index.DropTracks(id)
	}
	o.searchWarmed = nil
	o.previewLoads = nil
}

// searchScopeLevel builds the level that lists every result group of the
// online search; it is the left column of the search screen.
//
// searchScopeLevel 构建列出在线搜索全部结果分组的层；它是搜索屏的左列。
func searchScopeLevel(title string) mediaLevel {
	entries := []mediaEntry{
		{name: uiText("Songs", "歌曲"), kind: mediaEntrySearchCat, searchType: searchCatSongs},
		{name: uiText("Artists", "歌手"), kind: mediaEntrySearchCat, searchType: searchCatArtists},
		{name: uiText("Albums", "专辑"), kind: mediaEntrySearchCat, searchType: searchCatAlbums},
		{name: uiText("Playlists", "歌单"), kind: mediaEntrySearchCat, searchType: searchCatPlaylists},
		{name: uiText("Lyrics", "歌词"), kind: mediaEntrySearchCat, searchType: searchCatLyrics},
	}
	level := mediaLevel{title: title, isSearch: true}
	level.setLevelEntries(entries)
	return level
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
			entries = append(entries, mediaEntry{name: artist.Name, kind: mediaEntryArtist, trackID: artist.ID, coverKey: artistCoverKey(artist.ID), coverURL: artist.CoverURL})
		}
		return uiText("Artists", "歌手"), entries
	case searchCatAlbums:
		entries := make([]mediaEntry, 0, len(data.albums))
		for _, album := range data.albums {
			entries = append(entries, mediaEntry{name: album.Name, kind: mediaEntryAlbum, trackID: album.ID, coverKey: albumCoverKey(album.ID), coverURL: album.CoverURL, sub: album.Artist})
		}
		return uiText("Albums", "专辑"), entries
	case searchCatPlaylists:
		entries := make([]mediaEntry, 0, len(data.playlists))
		for _, playlist := range data.playlists {
			entries = append(entries, mediaEntry{name: playlist.Name, kind: mediaEntryPlaylist, trackID: playlist.ID, readonly: !playlist.Owned, coverKey: playlistCoverKey(playlist.ID), coverURL: playlist.CoverURL, count: playlist.TrackCount})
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
	o.searchType = searchType
	o.fetchSearchGroupFirst(searchType)
	title, entries := o.searchCategoryEntries(searchType)
	loading := o.searchData != nil && o.searchData.pages[searchType] == 0
	if len(entries) == 0 && !loading {
		o.setStatus(uiText("No results in this scope", "该范围没有搜索结果"))
		return
	}
	level := mediaLevel{title: title, searchGroup: true, searchType: searchType}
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
		entries = append(entries, mediaEntry{name: track.display(), kind: mediaEntrySong, trackID: track.id, track: track, coverKey: songCoverKey(track.id), coverURL: song.CoverURL})
	}
	return entries
}

// playListStart plays the song that starts a replaced list: the first one, or
// a random one when the shuffle mode is active or was the last recorded one.
//
// playListStart 播放替换列表的起播曲目：第一首；随机模式当前生效或上次记录时
// 随机一首。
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
	if o.app.randomStartPreferred() {
		pick = rand.Intn(len(songs))
	}
	o.playEntry(songs[pick], songSource{})
}

// openAlbum loads the songs of one album: replacing the playlist plays from
// the start, the layer keys only open the song list. The rows come from the
// shared cache the preview column fills, so a revisit opens at once, and a
// response that lands after the level stack changed only fills the cache.
//
// openAlbum 加载专辑的歌曲：替换播放列表时从头播放，进入键只打开歌曲列表。
// 行来自预览列填充的共享缓存，再访立即打开，层栈已变后落地的响应只填缓存。
func (o *Media) openAlbum(entry mediaEntry, replace bool) {
	if o.loading {
		return
	}
	o.loading = true
	stamp := o.levelStamp()
	o.setStatus(uiText("Loading: ", "加载：") + entry.name)
	o.loadEntityRows(entry, func(name string, rows []mediaEntry, ok bool) {
		o.loading = false
		if !ok {
			o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name)
			o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name)
			return
		}
		if name == "" {
			name = entry.name
		}
		if !o.levelStampMatch(stamp) {
			return
		}
		if replace {
			o.replacePlaylistWith(rows, songSource{})
			o.setStatus(fmt.Sprintf(uiText("%s · %d songs", "%s · %d 首"), name, len(rows)))
			o.playListStart(rows)
			o.redraw()
			return
		}
		level := mediaLevel{title: name}
		level.setLevelEntries(rows)
		o.restoreBrowse(&level)
		o.levels = append(o.levels, level)
		o.warmCursorEntry()
		o.redraw()
	})
}

// openArtist opens the hot songs of one artist as the next level. The rows
// come from the shared cache the preview column fills, so a revisit opens at
// once, and a response that lands after the level stack changed only fills
// the cache.
//
// openArtist 把一位歌手的热门歌曲作为下一层打开。行来自预览列填充的共享
// 缓存，再访立即打开，层栈已变后落地的响应只填缓存。
func (o *Media) openArtist(entry mediaEntry) {
	if o.loading {
		return
	}
	o.loading = true
	stamp := o.levelStamp()
	o.setStatus(uiText("Loading: ", "加载：") + entry.name)
	o.loadEntityRows(entry, func(_ string, rows []mediaEntry, ok bool) {
		o.loading = false
		if !ok {
			o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name)
			o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name)
			return
		}
		if !o.levelStampMatch(stamp) {
			return
		}
		level := mediaLevel{title: entry.name}
		level.setLevelEntries(rows)
		o.restoreBrowse(&level)
		o.levels = append(o.levels, level)
		o.warmCursorEntry()
		o.redraw()
	})
}

// openArtistAlbums opens the albums of one artist as an album level, the FNE
// loadArtistAlbums behavior a direct artist link or numeric id runs. The
// level takes the artist name from the fetched albums, a revisit opens at
// once from the cache and a response that lands after the level stack
// changed only fills the cache.
//
// openArtistAlbums 把一位歌手的专辑作为专辑层打开，即直指歌手链接或数字 id
// 执行的 FNE loadArtistAlbums 行为。层标题取自抓回的专辑里的歌手名，再访从
// 缓存立即打开，层栈已变后落地的响应只填缓存。
func (o *Media) openArtistAlbums(id int64, label string) {
	if o.loading {
		return
	}
	o.loading = true
	stamp := o.levelStamp()
	o.setStatus(uiText("Loading: ", "加载：") + label)
	if o.artistAlbums == nil {
		o.artistAlbums = make(map[int64]*previewLoad)
	}
	load := o.artistAlbums[id]
	if load == nil {
		load = &previewLoad{}
		o.artistAlbums[id] = load
	}
	open := func() {
		o.loading = false
		if !o.levelStampMatch(stamp) {
			return
		}
		name := label
		if load.name != "" {
			name = load.name
		}
		level := mediaLevel{title: name}
		level.setLevelEntries(load.rows)
		o.restoreBrowse(&level)
		o.levels = append(o.levels, level)
		o.warmCursorEntry()
		o.redraw()
	}
	if load.loaded {
		open()
		return
	}
	o.app.goSafe("load artist albums", func() {
		albums, err := o.client.ArtistAlbums(id)
		o.app.enqueueAction(func() {
			if err != nil {
				o.loading = false
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + label)
				o.setStatus(uiText("Failed to load: ", "加载失败：") + label)
				return
			}
			name := label
			entries := make([]mediaEntry, 0, len(albums))
			for _, album := range albums {
				if album.Artist != "" {
					name = album.Artist
				}
				entries = append(entries, mediaEntry{name: album.Name, kind: mediaEntryAlbum, trackID: album.ID, coverKey: albumCoverKey(album.ID), coverURL: album.CoverURL, sub: album.Artist})
			}
			load.name = name
			load.rows = entries
			load.loaded = true
			open()
		})
	})
}

// levelSortState is the sort state of one level: the sort mode plus the
// membership answers the selected mode asks. The main thread builds it before
// a worker starts, so the worker reads no interface state.
//
// levelSortState 是一层的排序状态：排序方式，加上按选中方式要问的归属答案。
// 主线程在 worker 启动前构建它，worker 因此不读界面状态。
type levelSortState struct {
	sortMode int
	selected func(mediaEntry) bool
}

// sortLevelWith orders entries the way the local levels show them: directories
// stay above files, then the sort mode picks the key. The membership answers
// come from the state, so a worker orders rows without touching interface
// state.
//
// sortLevelWith 按本地层的显示顺序排列条目：目录始终在文件上方，
// 其余按排序方式选键。归属答案取自状态，worker 因此排表时不碰界面状态。
func sortLevelWith(entries []mediaEntry, state levelSortState) []mediaEntry {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		aDir, bDir := isDirEntry(a.kind), isDirEntry(b.kind)
		if aDir != bDir {
			return aDir
		}
		if state.sortMode == 1 {
			if !a.mtime.Equal(b.mtime) {
				return a.mtime.After(b.mtime)
			}
		}
		if state.sortMode == 2 {
			selA := state.selected(a)
			selB := state.selected(b)
			if selA != selB {
				return selA
			}
		}
		return strings.ToLower(a.name) < strings.ToLower(b.name)
	})
	return entries
}

// sortLevel orders one level of entries by the active sort mode and returns
// the slice. Directories stay above files; local files order by modified time
// in the time and the selected modes, everything else orders by name.
//
// sortLevel 按当前排序方式排列一层条目并返回。目录始终在文件上方；
// 本地文件在按时间和按选中模式下按修改时间排序，其余按名称排序。
func (o *Media) sortLevel(entries []mediaEntry) []mediaEntry {
	set := o.playlistSet()
	return sortLevelWith(entries, levelSortState{sortMode: o.sortMode, selected: func(entry mediaEntry) bool {
		return o.entrySelected(entry, set)
	}})
}

// walkSortState snapshots the sort state of one tree walk on the main thread:
// the sort mode and the membership answers of the moment. The answers cover
// the local rows a walk sorts. The walk reads only the snapshot, so it runs on
// a worker without touching interface state.
//
// walkSortState 在主线程快照一次树遍历的排序状态：排序方式，以及那一刻的
// 归属答案。答案覆盖遍历要排的本地行。遍历只读快照，在 worker 上跑时不碰
// 界面状态。
func (o *Media) walkSortState() levelSortState {
	set := o.playlistSet()
	dirs := o.selectionCache()
	return levelSortState{sortMode: o.sortMode, selected: func(entry mediaEntry) bool {
		switch entry.kind {
		case mediaEntryLocalRoot, mediaEntryLocalDir:
			return dirs[entry.path]
		case mediaEntryLocalFile:
			return set[entry.path]
		}
		return false
	}}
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

// browsePosition remembers where a level was scrolled to, which row the
// cursor sat on and whether the sort key was on, so re-entering the level
// shows the same window on the same rows.
//
// browsePosition 记住一层的滚动窗口、光标所在行与排序键状态，
// 重新进入该层时恢复同一窗口与同一批行。
type browsePosition struct {
	cursor int
	offset int
	sorted bool
}

// rememberBrowse records the browse position of a level that leaves the tree.
// Search levels are not remembered because their rows change with every query.
//
// rememberBrowse 记录离开树的层的浏览位置。搜索层不记忆，它的行随查询变化。
func (o *Media) rememberBrowse(level mediaLevel) {
	if level.isSearch || level.searchGroup || level.librarySearch {
		return
	}
	if o.browseHistory == nil {
		o.browseHistory = make(map[string]browsePosition)
	}
	o.browseHistory[editLevelKey(level)] = browsePosition{cursor: level.cursor, offset: level.offset, sorted: level.sorted}
}

// queueBrowse hangs the remembered browse position of one level onto it. The
// position lands when applyBrowse runs on the level.
//
// queueBrowse 把记忆的浏览位置挂到一层上，applyBrowse 在该层上运行时落位。
func (o *Media) queueBrowse(level *mediaLevel) {
	pos, ok := o.browseHistory[editLevelKey(*level)]
	if !ok {
		return
	}
	pending := pos
	level.pendingBrowse = &pending
}

// restoreBrowse lands a freshly built level on its remembered browse
// position at once: the sort key first, so the rows order the way they did,
// then the cursor and the scroll window. It serves the builders whose rows
// are already in; a level whose rows arrive later queues the position and
// lands in applyBrowse.
//
// restoreBrowse 让新建的层立刻落在记忆的浏览位置上：先落排序键，让行序与
// 之前一致，再落光标与滚动窗口。它服务行已就位的构建方；行晚到的层挂起
// 位置，由 applyBrowse 落位。
func (o *Media) restoreBrowse(level *mediaLevel) {
	o.queueBrowse(level)
	if level.pendingBrowse != nil && level.pendingBrowse.sorted {
		level.sorted = true
		o.rebuildLevelEntries(level, true)
	}
	applyBrowse(level)
}

// applyBrowse lands a level on its queued browse position once. The cursor
// clamps to the row count and the scroll window clamps under the cursor.
//
// applyBrowse 让一层落在挂起的浏览位置上，只落一次。光标按行数收缩，
// 滚动窗口收在光标之下。
func applyBrowse(level *mediaLevel) {
	if level.pendingBrowse == nil {
		return
	}
	pos := *level.pendingBrowse
	level.pendingBrowse = nil
	level.cursor = min(pos.cursor, max(len(level.entries)-1, 0))
	level.offset = min(pos.offset, level.cursor)
}

// sortDisplayName returns the footer name of the active sort state of one
// level: a local level shows its sort mode and an online level shows name
// order or the level's own order.
//
// sortDisplayName 返回一层当前排序状态的页脚名称：本地层显示排序方式，
// 在线层显示名称序或自身顺序。
func (o *Media) sortDisplayName(level mediaLevel) string {
	if level.dirPath != "" {
		return sortModeName(o.sortMode)
	}
	if level.sorted {
		return "name"
	}
	return "default"
}

// cycleSortMode applies the sort key to the current level only. Local levels
// cycle the remembered sort mode. Online levels switch between their own
// order and name order. No other level moves.
//
// cycleSortMode 把排序键只作用于当前层。本地层循环记忆的排序方式。
// 在线层在自身顺序与名称序之间切换。其他层不动。
func (o *Media) cycleSortMode() {
	level := o.currentLevel()
	if level.isSearch || level.librarySearch || len(level.entries) == 0 {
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
// the choice for the memory mode and shows the new mode in the footer. The
// sync option keeps the PlayList on the same mode.
//
// cycleNameDisplayMode 切换到下一个歌曲名显示模式，为记忆模式保存该选择，
// 并在页脚显示新模式。同步选项开启时播放列表跟随同一模式。
func (o *Media) cycleNameDisplayMode() {
	cardOK := !o.app.forcedTextMode
	o.app.applyNameDisplayMode(true, nextNameDisplayMode(o.nameDisplayMode, cardOK))
	o.nameDisplayTimer = nameDisplayTicks
	o.sortDisplayTimer = 0
}

// moveCursor moves the cursor one row inside the current level and wakes the
// preview load of the playlist folder under it. A search screen level stops at
// the first and the last row: the loaded last row of a paged result is not its
// true end. Every other level wraps around.
//
// moveCursor 把光标在当前层内移动一行。它触发光标处歌单文件夹的预览加载。
// 搜索屏的层在首行与末行停住，因为分页结果已载的末行不是真正的最后行。
// 其他层循环移动。
func (o *Media) moveCursor(delta int) {
	o.status = ""
	if len(o.levels) == 0 {
		return
	}
	level := o.currentLevel()
	if len(level.entries) == 0 {
		return
	}
	if o.editMode {
		o.stepEditCursor(level, delta)
	} else if level.isSearch || level.searchGroup {
		level.cursor = min(max(level.cursor+delta, 0), len(level.entries)-1)
	} else if level.librarySearch {
		stepSelectable(level, delta)
	} else {
		level.cursor = (level.cursor + delta + len(level.entries)) % len(level.entries)
	}
	if level.isSearch {
		if entry, ok := o.cursorEntry(); ok && entry.kind == mediaEntrySearchCat {
			o.searchType = entry.searchType
			o.fetchSearchGroupFirst(entry.searchType)
		}
	}
	o.prefetchPreview()
	o.warmCursorEntry()
}

// previewListing returns the cached listing of one local directory for the
// preview column and starts a background scan on a cache miss. The listing
// lands with a redraw, so rendering never scans a directory itself.
//
// previewListing 返回预览列的一个本地目录缓存清单，未命中时启动后台扫描。
// 清单到达时重绘，渲染过程自己不扫目录。
func (o *Media) previewListing(path string) ([]mediaEntry, bool) {
	if entries, ok := o.previewListings[path]; ok {
		return entries, len(entries) > 0
	}
	if o.previewBusy == nil {
		o.previewBusy = make(map[string]bool)
	}
	if !o.previewBusy[path] {
		o.previewBusy[path] = true
		needMtime := o.sortMode != 0
		o.app.goSafe("preview listing", func() {
			entries := localEntries(path, needMtime)
			o.app.enqueueAction(func() {
				o.previewBusy[path] = false
				if o.previewListings == nil {
					o.previewListings = make(map[string][]mediaEntry)
				}
				o.previewListings[path] = entries
				o.app.requestRedraw()
			})
		})
	}
	return []mediaEntry{{name: uiText("Loading...", "加载中..."), kind: mediaEntryLoading}}, true
}

// warmCursorEntry prewarms the stream of the entry under the cursor so the
// next play starts at once: a song row warms itself, a loaded playlist warms
// the song that would start it. Shuffle mode picks at play time and is not
// warmed. On the search screen it also requests the cover of the hovered row.
//
// warmCursorEntry 预热光标处条目的流，让下一次播放立即开始：歌曲行预热自身，
// 已加载的歌单预热将会起播的那首。随机模式在播放时才抽取，不预热。
// 搜索屏上它还请求光标行的封面下载。
func (o *Media) warmCursorEntry() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	o.warmEntryCover(entry)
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

// warmEntryCover requests the cover download of one entry on the search
// screen. The cursor hovers its row and the preview column shows its cover, so
// the download runs at the upcoming priority. An entry without a cover URL
// stays blank until another flow caches its cover.
//
// warmEntryCover 在搜索屏上请求一个条目的封面下载。光标停在它的行上，
// 预览列显示它的封面，因此下载按即将播优先级运行。没有封面地址的条目
// 保持留白，等其他途径把封面缓存下来。
func (o *Media) warmEntryCover(entry mediaEntry) {
	if !o.showCards() || entry.coverKey == "" || entry.coverURL == "" {
		return
	}
	o.app.requestCoverByKey(entry.coverKey, entry.coverURL, coverPriUpcoming)
}

// prefetchPreview starts loading the tracks of the playlist folder under the
// cursor so the preview column fills in without a network wait on enter.
//
// prefetchPreview 开始加载光标处歌单文件夹的曲目，进入时预览列不再等待网络。
func (o *Media) prefetchPreview() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntryPlaylist:
		if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && !pl.stale {
			return
		}
		if o.index.FetchFailed(entry.trackID) {
			return
		}
		o.index.FetchTracks(o.client, entry.trackID, func(_ idxPlaylist, err error) {
			o.app.enqueueAction(func() {
				if o.noteMediaError(err) {
					return
				}
				o.app.requestRedraw()
			})
		})
	case mediaEntryAlbum, mediaEntryArtist:
		o.prefetchPreviewTracks(entry)
	}
}

// prefetchPreviewTracks loads the songs behind one album or artist row for
// the preview column. A failed fetch stays quiet for fetchRetryAfter before
// it runs again, so a rate limited burst recovers on its own.
//
// prefetchPreviewTracks 为专辑行或歌手行加载预览列的曲目。
// 失败的抓取静音 fetchRetryAfter 后再跑，被限流的一阵请求能自行恢复。
func (o *Media) prefetchPreviewTracks(entry mediaEntry) {
	o.loadEntityRows(entry, func(string, []mediaEntry, bool) {
		o.app.requestRedraw()
	})
}

// loadEntityRows hands the song rows of one album or artist to the callback:
// the cached rows at once on a hit and one shared background fetch on a miss.
// The fetch serves every waiter, so the preview column and the level opening
// share one request and a row the cursor hovered never fetches twice. The
// callback runs on the main thread and reports failure with ok == false.
//
// loadEntityRows 把一个专辑或歌手的歌曲行交给回调：命中时立即给缓存行，
// 未命中启动一次共享的后台抓取。该抓取服务全部等待者，预览列与打开层
// 共用一次请求，光标停留过的行永不抓两次。回调在主线程运行，
// 失败时 ok 为 false。
func (o *Media) loadEntityRows(entry mediaEntry, take func(string, []mediaEntry, bool)) {
	key := previewKey{kind: entry.kind, trackID: entry.trackID}
	if o.previewLoads == nil {
		o.previewLoads = make(map[previewKey]*previewLoad)
	}
	load := o.previewLoads[key]
	if load == nil {
		load = &previewLoad{}
		o.previewLoads[key] = load
	}
	if load.loaded {
		take(load.name, load.rows, true)
		return
	}
	if time.Now().Before(load.retryAt) {
		take("", nil, false)
		return
	}
	load.waiters = append(load.waiters, take)
	if load.flight {
		return
	}
	load.flight = true
	o.app.goSafe("load album songs", func() {
		var name string
		var songs []ncm.SongItem
		var err error
		if entry.kind == mediaEntryAlbum {
			var album *ncm.AlbumItem
			album, songs, err = o.client.AlbumDetail(entry.trackID)
			if album != nil {
				name = album.Name
			}
		} else {
			songs, err = o.client.ArtistHotSongs(entry.trackID)
		}
		o.app.enqueueAction(func() {
			load.flight = false
			if err == nil {
				load.name = name
				load.rows = o.searchSongEntries(songs)
				load.loaded = true
			} else if o.noteMediaError(err) {
				load.retryAt = time.Now().Add(fetchRetryAfter)
				load.waiters = nil
				return
			} else {
				load.retryAt = time.Now().Add(fetchRetryAfter)
			}
			waiters := load.waiters
			load.waiters = nil
			for _, waiter := range waiters {
				if err == nil {
					waiter(load.name, load.rows, true)
				} else {
					waiter("", nil, false)
				}
			}
			o.app.requestRedraw()
		})
	})
}

// escapeBack steps one level outward and reports whether a step happened.
// In the playlist edit mode it leaves the mode first.
//
// escapeBack 向外退回一层，并报告是否发生了退回。歌单编辑模式下先退出该模式。
func (o *Media) escapeBack() bool {
	if o.searchMode == searchFilter {
		if o.offlineLibrary() {
			o.searchMode = searchNone
			o.clearLibrarySearch()
			return true
		}
		o.closeFilterInput()
		return true
	}
	if o.pickMode {
		o.exitPickMode()
		return true
	}
	if o.editMode {
		o.exitEditMode()
		return true
	}
	if o.searchMode != searchNone {
		o.searchMode = searchNone
		return true
	}
	if o.view == onlineViewSearch {
		if o.popLevel() {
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
	if o.offlineLibrary() && len(o.levels) > 0 && o.currentLevel().librarySearch {
		o.clearLibrarySearch()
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
	return o.popLevel()
}

// navExitDir runs the back key one level outward. On the search screen it
// only steps out of a result category and otherwise stays on the screen:
// leaving the search screen is esc and tab.
//
// navExitDir 执行退回键向外一层。搜索屏上只退出结果分组，其他情况留在屏上：
// 离开搜索屏只用 esc 与 tab。
func (o *Media) navExitDir() {
	if o.view == onlineViewSearch {
		o.popLevel()
		return
	}
	if o.offlineLibrary() && len(o.levels) > 0 && o.currentLevel().librarySearch {
		return
	}
	o.escapeBack()
}

// popLevel drops the current level when a deeper level exists and reports
// whether it dropped one. The dropped level leaves its browse position in
// the memory, so entering it again lands on the same rows.
//
// popLevel 在还有更深的层时弹出当前层，并报告是否弹出了层。弹出的层把浏览
// 位置留在记忆里，再次进入落在原来的行上。
func (o *Media) popLevel() bool {
	if len(o.levels) > 1 {
		o.rememberBrowse(o.levels[len(o.levels)-1])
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
		o.playEntry(entry, levelSongSource(*o.currentLevel()))
		if o.view == onlineViewSearch {
			o.setStatus(uiText("Playing: ", "正在播放：") + entry.name)
		}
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
	entries := o.accountPlaylistEntries()
	level := mediaLevel{title: entry.name, accountList: true}
	level.setLevelEntries(entries)
	o.restoreBrowse(&level)
	o.levels = append(o.levels, level)
	o.warmCursorEntry()
}

// localEntries builds the tree rows of one local directory. It is a free
// function because the main thread and the scan workers both use it, and it
// touches nothing but its argument and the disk.
//
// localEntries 构建一个本地目录的树行。它是自由函数，主线程与扫描 worker 都
// 用，只碰它的参数和磁盘。
func localEntries(dir string, needMtime bool) []mediaEntry {
	entries := make([]mediaEntry, 0)
	for _, libEntry := range readLibraryEntries(dir, needMtime) {
		name := libEntry.entry.Name()
		path := filepath.Join(dir, name)
		if libEntry.isDir {
			entries = append(entries, mediaEntry{name: name, kind: mediaEntryLocalDir, path: path, isLink: libEntry.isLink})
			continue
		}
		entries = append(entries, mediaEntry{name: name, kind: mediaEntryLocalFile, path: path, mtime: libEntry.mtime, isLink: libEntry.isLink})
	}
	return entries
}

// localLevelScan is the on-disk state of one local level slot, read away from
// the main thread and folded back on it.
//
// localLevelScan 是一个本地层槽位的磁盘状态，在主线程之外读取，回到主线程折回。
type localLevelScan struct {
	index     int
	dirPath   string
	needMtime bool
	exists    bool
	entries   []mediaEntry
}

// localLevelSlots snapshots the index and the directory of every local level
// so a scan can run without touching the tree.
//
// localLevelSlots 快照每个本地层的下标与目录，使扫描不必碰树。
func (o *Media) localLevelSlots() []localLevelScan {
	slots := make([]localLevelScan, 0, len(o.levels))
	for i := range o.levels {
		if o.levels[i].dirPath != "" {
			slots = append(slots, localLevelScan{index: i, dirPath: o.levels[i].dirPath, needMtime: o.sortMode != 0})
		}
	}
	return slots
}

// scanLocalLevels reads the on-disk state of the given level slots away from
// the main thread. It only touches the snapshot it is handed, so interface
// state is never read from a worker.
//
// scanLocalLevels 在主线程之外读取给定层槽位的磁盘状态。它只碰传入的快照，
// worker 因此不读界面状态。
func scanLocalLevels(slots []localLevelScan) {
	for i := range slots {
		slots[i].exists = dirExists(slots[i].dirPath)
		if slots[i].exists {
			slots[i].entries = localEntries(slots[i].dirPath, slots[i].needMtime)
		}
	}
}

// applyLocalLevelScans folds the scanned state of the local levels back into
// the tree on the main thread and reports whether anything visible changed.
// A slot whose level moved on is dropped instead of applied.
//
// applyLocalLevelScans 在主线程上把本地层的扫描结果折回树中，并报告可见内容
// 是否有变化。层已移位的槽位直接丢弃，不应用。
func (o *Media) applyLocalLevelScans(slots []localLevelScan) bool {
	if o.previewListings == nil {
		o.previewListings = make(map[string][]mediaEntry)
	}
	changed := false
	for _, slot := range slots {
		if slot.index >= len(o.levels) {
			continue
		}
		level := &o.levels[slot.index]
		if level.dirPath != slot.dirPath {
			continue
		}
		if !slot.exists {
			for _, dropped := range o.levels[slot.index:] {
				o.rememberBrowse(dropped)
			}
			o.levels = o.levels[:slot.index]
			delete(o.previewListings, slot.dirPath)
			changed = true
			break
		}
		o.previewListings[slot.dirPath] = slot.entries
		if mediaEntrySetEqual(levelSource(level), slot.entries) {
			continue
		}
		level.setLevelEntries(slot.entries)
		o.rebuildLevelEntries(level, true)
		applyBrowse(level)
		changed = true
	}
	if changed {
		o.libCache = nil
	}
	return changed
}

// pushLocalLevel opens one local directory as the next level.
//
// pushLocalLevel 把一个本地目录作为下一层打开。
// pushLocalLevel opens one local directory as the next level. The listing is
// read away from the main thread and folded back in place, so opening a huge
// directory never stalls the interface.
//
// pushLocalLevel 把一个本地目录作为下一层打开。目录在主线程之外读取，
// 读完原位折回，打开超大目录也不卡界面。
func (o *Media) pushLocalLevel(entry mediaEntry) {
	if entry.path == "" || !dirExists(entry.path) {
		o.setStatus(uiText("Directory not found: ", "目录不存在：") + entry.name)
		return
	}
	level := mediaLevel{title: entry.name, dirPath: entry.path}
	level.setLevelEntries([]mediaEntry{{name: uiText("Loading...", "加载中..."), kind: mediaEntryLoading}})
	o.queueBrowse(&level)
	o.levels = append(o.levels, level)
	slots := []localLevelScan{{index: len(o.levels) - 1, dirPath: entry.path, needMtime: o.sortMode != 0}}
	o.app.goSafe("scan local level", func() {
		scanLocalLevels(slots)
		o.app.enqueueAction(func() {
			if o.applyLocalLevelScans(slots) {
				o.redraw()
			}
		})
	})
}

// refreshLocalLevelsAsync snapshots the visible local directory levels on the
// calling thread, re-reads them away from the main thread and folds the result
// back on the main thread, then runs after on the main thread. The main thread
// never waits for the disk. Call it on the main thread.
//
// refreshLocalLevelsAsync 在调用线程快照可见的本地目录层，在主线程之外重读，
// 回到主线程折回结果，随后在主线程上执行 after。主线程不等磁盘。
// 必须在主线程调用。
func (o *Media) refreshLocalLevelsAsync(after func()) {
	slots := o.localLevelSlots()
	o.app.goSafe("refresh local levels", func() {
		scanLocalLevels(slots)
		o.app.enqueueAction(func() {
			o.applyLocalLevelScans(slots)
			if after != nil {
				after()
			}
		})
	})
}

// mediaEntrySetEqual reports whether two listings hold the same rows in any
// order and with the same modification times, so a selection change alone
// never reorders a level while a time refresh re-sorts it.
//
// mediaEntrySetEqual 报告两个列表是否包含相同的行（顺序不限）且修改时间一致，
// 使单纯的选中变化不重排一层，时间刷新则重新排序。
func mediaEntrySetEqual(a, b []mediaEntry) bool {
	if len(a) != len(b) {
		return false
	}
	type row struct {
		kind  int
		name  string
		path  string
		mtime time.Time
	}
	count := make(map[row]int, len(a))
	for _, entry := range a {
		count[row{kind: entry.kind, name: entry.name, path: entry.path, mtime: entry.mtime}]++
	}
	for _, entry := range b {
		key := row{kind: entry.kind, name: entry.name, path: entry.path, mtime: entry.mtime}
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
		o.enterLoaded(entry.name, *pl, replace, entry.readonly)
		return
	}
	if !o.requireLogin() {
		return
	}
	if o.loading {
		return
	}
	if o.index.FetchFailed(entry.trackID) {
		o.setStatus(uiText("This folder failed to load, try again in a moment", "该歌单上次加载失败，稍后再试"))
		return
	}
	o.loading = true
	stamp := o.levelStamp()
	o.setStatus(uiText("Loading: ", "加载：") + entry.name)
	o.index.FetchTracks(o.client, entry.trackID, func(pl idxPlaylist, err error) {
		o.app.enqueueAction(func() {
			o.loading = false
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name)
				o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name)
				return
			}
			if !o.levelStampMatch(stamp) {
				return
			}
			o.enterLoaded(entry.name, pl, replace, entry.readonly)
			o.redraw()
		})
	})
}

// enterLoaded either opens the song level without touching the playlist, or
// replaces the playlist and starts playing while the view switches to the
// player page. Replacing never enters the level.
//
// enterLoaded 两种行为：不替换播放列表时打开歌曲层；
// 替换时启动播放并切到播放器页，不进入歌曲层。
func (o *Media) enterLoaded(title string, pl idxPlaylist, replace bool, readonly bool) {
	entries := songEntries(pl)
	if !replace {
		level := mediaLevel{title: title, playlistID: pl.id, readonly: readonly}
		level.setLevelEntries(entries)
		o.restoreBrowse(&level)
		o.levels = append(o.levels, level)
		o.warmCursorEntry()
		return
	}
	o.replacePlaylistWith(entries, songSource{PlaylistID: pl.id})
	o.setStatus(fmt.Sprintf(uiText("%s · %d songs", "%s · %d 首"), pl.name, len(pl.tracks)))
	o.playListStart(entries)
}

// replacePlaylistWith clears the playlist and fills it with the placeholder
// paths of the songs in display order.
//
// replacePlaylistWith 清空播放列表，按显示顺序用歌曲的占位路径填充。
func (o *Media) replacePlaylistWith(entries []mediaEntry, source songSource) {
	paths := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.kind != mediaEntrySong || entry.track.path == "" || seen[entry.track.path] {
			continue
		}
		seen[entry.track.path] = true
		paths = append(paths, entry.track.path)
		RememberSongSource(entry.track.path, source)
	}
	o.commitPlaylist(paths)
}

// selectAdvance moves the cursor one row down and wraps back to the top at
// the end of the level, so pressing space row after row walks the whole level
// in a loop.
//
// selectAdvance 把光标下移一行，到层尾绕回顶部，空格逐行按下去绕整层循环。
func (o *Media) selectAdvance() {
	level := o.currentLevel()
	if len(level.entries) == 0 {
		return
	}
	if o.editMode {
		o.stepEditCursor(level, 1)
		o.prefetchPreview()
		return
	}
	if o.offlineLibrary() {
		if level.cursor < len(level.entries)-1 {
			level.cursor++
			clampSelectable(level)
		}
		o.prefetchPreview()
		return
	}
	level.cursor = (level.cursor + 1) % len(level.entries)
	o.prefetchPreview()
}

// toggleCursor adds or removes the songs of the entry under the cursor. On a
// playlist folder it toggles every song of that folder, on a local directory
// every song under it. The walk of a local directory runs in the background
// and lands the flip on the main thread, so the key press never waits for the
// disk.
//
// toggleCursor 加入或移出光标处条目的歌曲。光标在歌单文件夹上时切换该文件夹的
// 全部歌曲，在本地目录上时切换其下全部歌曲。本地目录的遍历在后台跑，
// 切换结果落回主线程，按键因此不等磁盘。
func (o *Media) toggleCursor() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntrySong:
		o.toggleTracks([]idxTrack{entry.track}, levelSongSource(*o.currentLevel()))
	case mediaEntryLocalFile:
		o.togglePaths([]string{entry.path}, levelSongSource(*o.currentLevel()), nil)
	case mediaEntryPlaylist:
		pl := o.index.Playlist(entry.trackID)
		if pl == nil || !pl.loaded {
			o.setStatus(uiText("Load the folder first: ", "加载后再选择：") + entry.name)
			o.prefetchPreview()
			return
		}
		o.toggleTracks(pl.tracks, songSource{PlaylistID: entry.trackID})
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		o.toggleCollectedSongs([]toggleTarget{{path: entry.path, dir: true}}, songSource{DirPath: entry.path}, nil)
	}
}

// selectAllState is one full-level selection waiting for the playlists it
// needs: the level stack it started on and how many fetches are still in
// flight. A result landing after the stack changed is dropped with it.
//
// selectAllState 是一次等待所需歌单的全选：起点时的层栈，以及仍在途的取回数。
// 层栈已变后落地的结果随它一起丢弃。
type selectAllState struct {
	stamp levelStamp
	left  int
}

// toggleLevel adds or removes every song of the current level. Playlist rows
// contribute the songs the index holds, local directories contribute their
// tree, and song rows contribute themselves. A playlist the index never loaded
// is fetched first, and the flip runs once every fetch landed, so one press
// covers the whole level. One press flips the level together, so a level
// mixing playlists and directories never ends with half of them added.
//
// toggleLevel 加入或移出当前层的全部歌曲。歌单行贡献索引存下的歌曲，
// 本地目录贡献整棵树，歌曲行贡献自身。索引从未加载过的歌单先取一次，
// 全部取回后再翻转，一次按键覆盖整层。一次按键把整层一起翻转，
// 歌单与目录混排的层不会只加入一半。
func (o *Media) toggleLevel() {
	if o.selectAll != nil {
		return
	}
	level := o.currentLevel()
	paths, targets, walk, pending, sources := o.collectLevelSongs(*level)
	if len(pending) > 0 {
		o.loadForSelectAll(pending)
		return
	}
	o.flipLevel(paths, targets, walk, levelSongSource(*level), sources)
}

// collectLevelSongs gathers the songs one level contributes and reports the
// playlists the index never loaded, so the caller can fetch them first.
//
// collectLevelSongs 收集一层贡献的歌曲，并报告索引从未加载过的歌单，
// 调用方据此先取回它们。
func (o *Media) collectLevelSongs(level mediaLevel) (paths []string, targets []toggleTarget, walk bool, pending []int64, sources map[string]songSource) {
	sources = make(map[string]songSource)
	levelSource := levelSongSource(level)
	for _, entry := range level.entries {
		switch entry.kind {
		case mediaEntrySong:
			paths = append(paths, entry.track.path)
			if levelSource != (songSource{}) {
				sources[entry.track.path] = levelSource
			}
		case mediaEntryLocalFile:
			paths = append(paths, entry.path)
			if levelSource != (songSource{}) {
				sources[entry.path] = levelSource
			}
		case mediaEntryPlaylist:
			playlist := o.index.Playlist(entry.trackID)
			if playlist == nil || !playlist.loaded {
				pending = append(pending, entry.trackID)
				continue
			}
			source := songSource{PlaylistID: entry.trackID}
			for _, track := range playlist.tracks {
				paths = append(paths, track.path)
				sources[track.path] = source
			}
		case mediaEntryFolder:
			for _, child := range o.accountPlaylistEntries() {
				playlist := o.index.Playlist(child.trackID)
				if playlist == nil || !playlist.loaded {
					pending = append(pending, child.trackID)
					continue
				}
				source := songSource{PlaylistID: child.trackID}
				for _, track := range playlist.tracks {
					paths = append(paths, track.path)
					sources[track.path] = source
				}
			}
		case mediaEntryLocalRoot, mediaEntryLocalDir:
			targets = append(targets, toggleTarget{path: entry.path, dir: true})
			walk = true
		}
	}
	return paths, targets, walk, pending, sources
}

// flipLevel applies one selection change over the gathered rows. A level with
// directories walks them in the background and flips once the walk lands.
//
// flipLevel 对收集到的行应用一次选择变更。层内有目录时在后台遍历，
// 遍历落地后翻转一次。
func (o *Media) flipLevel(paths []string, targets []toggleTarget, walk bool, source songSource, sources map[string]songSource) {
	if walk {
		for _, path := range paths {
			targets = append(targets, toggleTarget{path: path})
		}
		o.toggleCollectedSongs(targets, source, sources)
		return
	}
	if len(paths) > 0 {
		o.togglePaths(paths, source, sources)
	}
}

// loadForSelectAll fetches the playlists a full-level selection still needs
// and reports progress in the footer. Presses that arrive while the fetches
// run are ignored, so one press never starts a second round.
//
// loadForSelectAll 为一次全选取回还缺的歌单，并在页脚报告进度。
// 取回期间到达的按键被忽略，一次按键不会起第二轮。
func (o *Media) loadForSelectAll(pending []int64) {
	o.selectAll = &selectAllState{stamp: o.levelStamp(), left: len(pending)}
	o.setStatus(fmt.Sprintf(uiText("Loading %d folders…", "正在加载 %d 个歌单…"), len(pending)))
	for _, id := range pending {
		o.index.FetchTracks(o.client, id, func(pl idxPlaylist, err error) {
			o.app.enqueueAction(o.selectAllArrived)
		})
	}
}

// selectAllArrived records one finished fetch and runs the flip once the last
// one landed. A stack that changed meanwhile drops the selection without
// touching the playlist.
//
// selectAllArrived 记录一次取回，最后一次落地后执行翻转。
// 层栈已变时丢弃这次全选，不碰播放列表。
func (o *Media) selectAllArrived() {
	state := o.selectAll
	if state == nil {
		return
	}
	state.left--
	if state.left > 0 {
		return
	}
	o.selectAll = nil
	if !o.levelStampMatch(state.stamp) {
		o.setStatus("")
		return
	}
	level := o.currentLevel()
	paths, targets, walk, skipped, sources := o.collectLevelSongs(*level)
	if len(skipped) > 0 {
		l.Warnf("select all skipped %d playlists that failed to load\n\n全选跳过 %d 个加载失败的歌单", len(skipped), len(skipped))
	}
	o.flipLevel(paths, targets, walk, levelSongSource(*level), sources)
}

// toggleTarget is one row of the songs a background toggle collects: one audio
// file, or a directory whose songs the walk collects.
//
// toggleTarget 是后台切换要收集的一行：一个音频文件，
// 或一个由遍历收集其歌曲的目录。
type toggleTarget struct {
	path string
	dir  bool
}

// toggleCollectedSongs collects the songs of the targets in the background and
// flips their playlist membership when the collection lands on the main
// thread. The flip is computed against the playlist of that moment, so a key
// pressed while a walk is still running flips again instead of losing the
// press. The status line clears at the press, the way the synchronous flip
// clears it.
//
// toggleCollectedSongs 在后台收集目标的歌曲，收集落到主线程后切换它们在播放
// 列表中的状态。是否切换按那一刻的播放列表计算，遍历还在跑时再次按键仍然
// 再次切换，不丢按键。状态行在按键时清空，与同步切换一致。
func (o *Media) toggleCollectedSongs(targets []toggleTarget, source songSource, sources map[string]songSource) {
	o.status = ""
	state := o.walkSortState()
	o.app.goSafe("collect songs to toggle", func() {
		paths := collectTargetSongs(targets, state)
		o.app.enqueueAction(func() {
			o.togglePaths(paths, source, sources)
		})
	})
}

// toggleTracks flips the playlist membership of a batch of tracks.
//
// toggleTracks 切换一批曲目在播放列表中的状态。
func (o *Media) toggleTracks(tracks []idxTrack, source songSource) {
	paths := make([]string, 0, len(tracks))
	for _, track := range tracks {
		paths = append(paths, track.path)
	}
	o.togglePaths(paths, source, nil)
}

// togglePaths flips the playlist membership of a batch of paths: when every
// path sits in the playlist all of them are removed, otherwise the missing
// ones are appended.
//
// togglePaths 切换一批路径在播放列表中的状态：全部在内则全部移出，
// 否则追加缺失的路径。
func (o *Media) togglePaths(paths []string, source songSource, sources map[string]songSource) {
	o.status = ""
	set := o.playlistSet()
	allIn := len(paths) > 0
	for _, path := range paths {
		if !set[path] {
			allIn = false
			break
		}
	}
	sourceOf := func(path string) songSource {
		if src, ok := sources[path]; ok {
			return src
		}
		return source
	}
	levelSources := make(map[songSource]bool)
	for _, path := range paths {
		if src := sourceOf(path); src != (songSource{}) {
			levelSources[src] = true
		}
	}
	drop := make(map[string]bool)
	if allIn {
		for _, path := range paths {
			drop[path] = true
		}
		for _, path := range o.app.Playlist {
			if src, ok := SongSourceFor(path); ok && levelSources[src] {
				drop[path] = true
			}
		}
	}
	updated := make([]string, 0, len(o.app.Playlist))
	for _, path := range o.app.Playlist {
		if drop[path] {
			continue
		}
		updated = append(updated, path)
	}
	if !allIn {
		added := make(map[string]bool, len(paths))
		for _, path := range paths {
			if !set[path] && !added[path] {
				updated = append(updated, path)
				added[path] = true
			}
			RememberSongSource(path, sourceOf(path))
		}
	}
	o.commitSelectionPlaylist(updated, len(paths) > 0 && !allIn)
	o.redraw()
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
