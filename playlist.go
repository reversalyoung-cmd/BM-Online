package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"bm-online/search"

	"golang.org/x/term"
)

// PlayList displays the list of songs to be played.
//
// PlayList 显示要播放的歌曲列表。
type PlayList struct {
	app    *App
	cursor int // The UI cursor on the viewPlaylist. / UI在viewPlaylist上的光标。
	offset int

	isSearching bool
	searchQuery string
	// searchInputPos is the caret position inside the search input, counted
	// in runes.
	//
	// searchInputPos 是搜索输入框内的光标位置，以字符计。
	searchInputPos  int
	viewPlaylist    []string // The filtered playlist to be displayed. / 要显示的已过滤播放列表。
	originalIndices []int    // Map from viewPlaylist index to app.Playlist index. / 从viewPlaylist索引到app.Playlist索引的映射。

	searchEngine  *search.Engine
	indexSnapshot []string // Playlist content the search index was built from. / 搜索索引构建时所用的播放列表快照。

	// searchGen counts the search ranking passes, so a result of a query the
	// user already changed is dropped.
	//
	// searchGen 计数搜索评分回合，用户已改掉的查询结果因此被丢弃。
	searchGen int

	// nameDisplayMode is the active song name display mode of the playlist:
	// 0 = default, 1 = hide extension, 2 = align, 3 = title first, 4 = title
	// first with align.
	//
	// nameDisplayMode 是播放列表的歌曲名显示模式：0 = 默认，1 = 隐藏后缀，
	// 2 = 对齐，3 = 歌名在前，4 = 歌名在前且对齐。
	nameDisplayMode int
	// nameDisplayTimer counts down the ticks the name display mode stays
	// visible in the footer.
	//
	// nameDisplayTimer 倒计时歌曲名显示模式在页脚显示的剩余 tick 数。
	nameDisplayTimer int
	// nameWidths caches the name alignment widths of the current view. They are
	// computed once per frame instead of once per row.
	//
	// nameWidths 缓存当前视图的名称对齐宽度。每帧计算一次，不逐行重算。
	nameWidths nameWidths

	// Debounce mechanism to prevent accidental rapid removal of the current song.
	// 防抖机制，防止快速连续移除当前播放歌曲。
}

// NewPlayList creates a new instance of PlayList.
//
// NewPlayList 创建一个新的 PlayList 实例。
func NewPlayList(app *App) *PlayList {
	return &PlayList{
		app:             app,
		isSearching:     false,
		searchQuery:     "",
		viewPlaylist:    make([]string, 0),
		originalIndices: make([]int, 0),
		searchEngine:    search.New(),
		nameDisplayMode: initialNameDisplayMode(false),
	}
}

// cycleNameDisplayMode switches to the next song name display mode and
// remembers the choice for the memory mode. The sync option keeps the Media
// on the same mode.
//
// cycleNameDisplayMode 切换到下一个歌曲名显示模式，并为记忆模式保存该选择。
// 同步选项开启时媒体库跟随同一模式。
func (p *PlayList) cycleNameDisplayMode() {
	p.app.applyNameDisplayMode(false, nextNameDisplayMode(p.nameDisplayMode, p.coverCards()))
	p.nameDisplayTimer = nameDisplayTicks
}

// coverCards reports whether the PlayList draws cover cards: the cover card
// name display mode outside terminal multiplexers. Online and offline
// sessions share the page, so both draw cards.
//
// coverCards 报告播放列表是否绘制封面卡片：终端复用器之外的封面卡片显示模式。
// 两种会话共用本页，都绘制卡片。
func (p *PlayList) coverCards() bool {
	return !p.app.forcedTextMode
}

// coverCardMode reports whether the active name display mode draws cover
// cards on this page.
//
// coverCardMode 报告当前歌曲名显示模式是否在本页绘制封面卡片。
func (p *PlayList) coverCardMode() bool {
	return nameDisplayEffective(p.nameDisplayMode, p.coverCards()) == nameDisplayCoverCard
}

// trackNames returns the base names of the visible playlist.
//
// trackNames 返回可见播放列表的基础名列表。
func (p *PlayList) trackNames() []string {
	names := make([]string, 0, len(p.viewPlaylist))
	for _, trackPath := range p.viewPlaylist {
		names = append(names, filepath.Base(trackPath))
	}
	return names
}

// Init prepares the initial view for the playlist.
//
// Init 准备播放列表的初始视图。
func (p *PlayList) Init() {
	p.filterPlaylist()
}

// playlistSearchAsyncLimit is the playlist length above which one search pass
// runs in the background. Smaller playlists rank on the main thread, so a
// normal playlist answers each keystroke at once.
//
// playlistSearchAsyncLimit 是搜索评分改为在后台运行的播放列表长度阈值。
// 更短的播放列表在主线程评分，常见规模每敲一个键立即有结果。
const playlistSearchAsyncLimit = 500

// filterPlaylist updates the viewPlaylist based on the searchQuery.
//
// filterPlaylist 根据 searchQuery 更新 viewPlaylist。
func (p *PlayList) filterPlaylist() {
	if p.searchQuery == "" || len(p.app.Playlist) <= playlistSearchAsyncLimit {
		p.searchGen++
		p.filterPlaylistSync()
		return
	}
	p.filterPlaylistAsync()
}

// filterPlaylistSync ranks the playlist on the calling thread.
//
// filterPlaylistSync 在调用线程上对播放列表评分。
func (p *PlayList) filterPlaylistSync() {
	p.viewPlaylist = make([]string, 0)
	p.originalIndices = make([]int, 0)

	if p.searchQuery == "" {
		for i, songPath := range p.app.Playlist {
			p.viewPlaylist = append(p.viewPlaylist, songPath)
			p.originalIndices = append(p.originalIndices, i)
		}
	} else {
		type scoredSong struct {
			path  string
			score float64
			index int
		}
		var scoredSongs []scoredSong

		p.ensureSearchIndex()

		query := p.searchEngine.Prepare(p.searchQuery)
		for i, songPath := range p.app.Playlist {
			songName := filepath.Base(songPath)
			score := p.searchEngine.ScorePrepared(query, songName)
			if score > 0 {
				scoredSongs = append(scoredSongs, scoredSong{
					path:  songPath,
					score: score,
					index: i,
				})
			}
		}

		sort.Slice(scoredSongs, func(i, j int) bool {
			if math.Abs(scoredSongs[i].score-scoredSongs[j].score) > 0.0001 {
				return scoredSongs[i].score > scoredSongs[j].score
			}
			return scoredSongs[i].index < scoredSongs[j].index
		})

		for _, scored := range scoredSongs {
			p.viewPlaylist = append(p.viewPlaylist, scored.path)
			p.originalIndices = append(p.originalIndices, scored.index)
		}
	}

	p.clampCursor()
}

// filterPlaylistAsync builds the index and ranks the playlist on a worker and
// installs the result on the main thread. The previous view stays on screen
// until the result lands, and a result of a query the user already changed is
// dropped.
//
// filterPlaylistAsync 在工作线程上建立索引并对播放列表评分，回到主线程安装结果。
// 结果到达前旧视图继续显示，用户已改掉的查询结果丢弃。
func (p *PlayList) filterPlaylistAsync() {
	p.searchGen++
	gen := p.searchGen
	query := p.searchQuery
	snapshot := slices.Clone(p.app.Playlist)
	p.app.goSafe("playlist search", func() {
		engine := search.New()
		engine.BuildFromPaths(snapshot)
		prepared := engine.Prepare(query)
		type scoredSong struct {
			path  string
			score float64
			index int
		}
		scoredSongs := make([]scoredSong, 0, 64)
		for i, songPath := range snapshot {
			score := engine.ScorePrepared(prepared, filepath.Base(songPath))
			if score > 0 {
				scoredSongs = append(scoredSongs, scoredSong{
					path:  songPath,
					score: score,
					index: i,
				})
			}
		}
		sort.Slice(scoredSongs, func(i, j int) bool {
			if math.Abs(scoredSongs[i].score-scoredSongs[j].score) > 0.0001 {
				return scoredSongs[i].score > scoredSongs[j].score
			}
			return scoredSongs[i].index < scoredSongs[j].index
		})
		paths := make([]string, len(scoredSongs))
		indices := make([]int, len(scoredSongs))
		for i, scored := range scoredSongs {
			paths[i] = scored.path
			indices[i] = scored.index
		}
		p.app.enqueueAction(func() {
			if p.searchGen != gen || p.searchQuery != query {
				return
			}
			p.searchEngine = engine
			p.indexSnapshot = snapshot
			p.viewPlaylist = paths
			p.originalIndices = indices
			p.clampCursor()
			p.app.requestRedraw()
		})
	})
}

// clampCursor keeps the cursor within the bounds of the current playlist view.
//
// clampCursor 将光标保持在当前播放列表视图的范围内。
func (p *PlayList) clampCursor() {
	if p.cursor >= len(p.viewPlaylist) {
		p.cursor = max(len(p.viewPlaylist)-1, 0)
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
}

// mapCursorToFullList maps the cursor position from the filtered view back to the
// corresponding index of the full playlist, so clearing the search keeps the
// pointer where the user was.
//
// mapCursorToFullList 将过滤视图中的光标位置映射回完整播放列表的对应索引，
// 使清除搜索后指针仍停留在用户原先的位置。
func (p *PlayList) mapCursorToFullList() {
	if p.cursor >= 0 && p.cursor < len(p.originalIndices) {
		p.cursor = p.originalIndices[p.cursor]
	}
}

// ensureSearchIndex rebuilds the search index only when the playlist changed
// since the last build, so typing in search does not rebuild it every keystroke.
//
// ensureSearchIndex 仅在播放列表自上次构建后发生变化时重建搜索索引，
// 避免搜索时每敲一个键都重建整个索引。
func (p *PlayList) ensureSearchIndex() {
	if slices.Equal(p.indexSnapshot, p.app.Playlist) {
		return
	}
	p.indexSnapshot = slices.Clone(p.app.Playlist)
	p.searchEngine.BuildFromPaths(p.app.Playlist)
}

// HandleKey handles user input for the playlist.
//
// HandleKey 处理播放列表的用户输入。
func (p *PlayList) HandleKey(key rune) (Page, bool, error) {
	if p.isSearching {
		runes := []rune(p.searchQuery)
		if p.searchInputPos > len(runes) {
			p.searchInputPos = len(runes)
		}
		if IsKey(key, GlobalConfig.Keymap.Playlist.SearchMode.ConfirmSearch) {
			p.isSearching = false
		} else if IsKey(key, GlobalConfig.Keymap.Playlist.SearchMode.EscapeSearch) {
			p.isSearching = false
			p.mapCursorToFullList()
			p.searchQuery = ""
			p.searchInputPos = 0
			p.filterPlaylist()
		} else if IsKey(key, GlobalConfig.Keymap.Playlist.SearchMode.SearchBackspace) {
			if p.searchInputPos > 0 {
				p.searchQuery = string(runes[:p.searchInputPos-1]) + string(runes[p.searchInputPos:])
				p.searchInputPos--
				p.cursor = 0
				p.offset = 0
				p.filterPlaylist()
			}
		} else if key == KeyDelete {
			if p.searchInputPos < len(runes) {
				p.searchQuery = string(runes[:p.searchInputPos]) + string(runes[p.searchInputPos+1:])
				p.cursor = 0
				p.offset = 0
				p.filterPlaylist()
			}
		} else if key == KeyArrowLeft {
			if p.searchInputPos > 0 {
				p.searchInputPos--
			}
		} else if key == KeyArrowRight {
			if p.searchInputPos < len(runes) {
				p.searchInputPos++
			}
		} else if key == KeyHome {
			p.searchInputPos = 0
		} else if key == KeyEnd {
			p.searchInputPos = len(runes)
		} else if key == KeyArrowUp || key == KeyArrowDown {
			p.isSearching = false
		} else if key >= 32 {
			p.searchQuery = string(runes[:p.searchInputPos]) + string(key) + string(runes[p.searchInputPos:])
			p.searchInputPos++
			p.cursor = 0
			p.offset = 0
			p.filterPlaylist()
		}
		p.View()
		return nil, false, nil
	}

	needRedraw := true
	if IsKey(key, GlobalConfig.Keymap.Playlist.NameDisplay) {
		p.cycleNameDisplayMode()
	} else if IsKey(key, GlobalConfig.Keymap.Playlist.SearchMode.EscapeSearch) {
		if p.searchQuery != "" {
			p.mapCursorToFullList()
			p.searchQuery = ""
			p.filterPlaylist()
		}
	} else if IsKey(key, GlobalConfig.Keymap.Playlist.Search) {
		p.isSearching = true
		p.searchInputPos = len([]rune(p.searchQuery))
	} else if IsKey(key, GlobalConfig.Keymap.Playlist.PlaySong) {
		if len(p.viewPlaylist) > 0 && p.cursor >= 0 && p.cursor < len(p.viewPlaylist) {
			songPath := p.viewPlaylist[p.cursor]
			p.app.PlaySong(songPath)
		}
		needRedraw = false
	} else if IsKey(key, GlobalConfig.Keymap.Playlist.NavUp) {
		if len(p.viewPlaylist) > 0 {
			oldCursor := p.cursor
			p.cursor = (p.cursor - 1 + len(p.viewPlaylist)) % len(p.viewPlaylist)
			if p.tryFastCursorMove(oldCursor) {
				needRedraw = false
			}
		}
	} else if IsKey(key, GlobalConfig.Keymap.Playlist.NavDown) {
		if len(p.viewPlaylist) > 0 {
			oldCursor := p.cursor
			p.cursor = (p.cursor + 1) % len(p.viewPlaylist)
			if p.tryFastCursorMove(oldCursor) {
				needRedraw = false
			}
		}
	} else if IsKey(key, GlobalConfig.Keymap.Playlist.RemoveSong) {
		oldCursor := p.cursor
		p.removeCurrentSong()
		if oldCursor < len(p.viewPlaylist) {
			p.cursor = oldCursor
		} else if len(p.viewPlaylist) > 0 {
			p.cursor = len(p.viewPlaylist) - 1
		}
	} else {
		needRedraw = false
	}

	if needRedraw {
		p.View()
	}
	return nil, false, nil
}

// escapeBack performs one outward step: leave the search input or clear the
// search results. It reports whether anything was still left to back out of.
//
// escapeBack 执行一步向外操作：退出搜索输入或清除搜索结果。
// 返回值表示是否还有可后退的空间。
func (p *PlayList) escapeBack() bool {
	if p.isSearching {
		p.isSearching = false
		p.mapCursorToFullList()
		p.searchQuery = ""
		p.filterPlaylist()
		return true
	}
	if p.searchQuery != "" {
		p.mapCursorToFullList()
		p.searchQuery = ""
		p.filterPlaylist()
		return true
	}
	return false
}

// removeCurrentSong removes the song at the current cursor position.
//
// removeCurrentSong 删除当前光标位置的歌曲。
func (p *PlayList) removeCurrentSong() {
	if p.cursor < 0 || p.cursor >= len(p.viewPlaylist) {
		return
	}

	originalIndex := p.originalIndices[p.cursor]
	songPath := p.app.Playlist[originalIndex]

	p.app.setPlaylist(slices.Delete(slices.Clone(p.app.Playlist), originalIndex, originalIndex+1))
	SavePlaylist(p.app.Playlist, p.app.LibraryPath)

	p.app.removeFromPlayHistory(songPath)

	p.filterPlaylist()

	if len(p.app.Playlist) == 0 {
		p.stopPlaybackAndShowEmptyState()
	}
}

// stopPlaybackAndShowEmptyState stops playback and shows an empty state for the player page.
//
// stopPlaybackAndShowEmptyState 停止播放并显示播放器页面的空状态。
func (p *PlayList) stopPlaybackAndShowEmptyState() {
	p.app.stopPlaybackAndClear()
}

// HandleSignal redraws the view on resize.
//
// HandleSignal 在调整大小时重绘视图。
func (p *PlayList) HandleSignal(sig os.Signal) error {
	if sig == syscall.SIGWINCH {
		p.View()
	}
	return nil
}

// View renders the playlist.
//
// View 渲染播放列表。
func (p *PlayList) View() {
	p.filterPlaylist()
	p.nameWidths = nameDisplayWidths(p.nameDisplayMode, p.trackNames())
	p.app.beginFrame()
	defer p.app.endFrame()
	var buf strings.Builder
	defer func() { fmt.Print(buf.String()) }()
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}

	if !p.app.diffRender {
		buf.WriteString("\x1b[2J\x1b[3J\x1b[H")
	}

	title := uiText("PlayList", "播放列表")
	titleX := max((w-cellWidth(title))/2, 1)
	fmt.Fprintf(&buf, "\x1b[1;1H\x1b[K\x1b[1;%dH\x1b[1m%s\x1b[0m", titleX, title)
	buf.WriteString("\x1b[2;1H\x1b[K")

	listHeight := h - 4
	rowsPerItem := 1
	if p.coverCardMode() {
		rowsPerItem = 3
	}
	visibleItems := listHeight / rowsPerItem

	searchPrefix := uiText("Search: ", "搜索: ")
	var footer string
	if p.isSearching || p.searchQuery != "" {
		footer = searchPrefix + p.searchQuery
	} else {
		footer = ""
	}
	if p.nameDisplayTimer > 0 {
		footer = uiText("Name: ", "名称: ") + nameDisplayModeName(nameDisplayEffective(p.nameDisplayMode, p.coverCards()))
	}
	footer = truncateToWidth(footer, w)
	footerX := max((w-cellWidth(footer))/2, 1)
	fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", h)
	fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[37m%s\x1b[0m", h, footerX, footer)
	if p.isSearching {
		runes := []rune(p.searchQuery)
		pos := min(p.searchInputPos, len(runes))
		cursorX := footerX + cellWidth(searchPrefix+string(runes[:pos]))
		if cursorX <= w {
			fmt.Fprintf(&buf, "\x1b[%d;%dH█", h, cursorX)
		}
	}

	if len(p.viewPlaylist) == 0 {
		for i := range listHeight {
			fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", i+3)
		}
		msg := uiText("PlayList is empty", "播放列表为空")
		if p.searchQuery != "" {
			msg = uiText("No songs match your search", "没有匹配的歌曲")
		}
		msg2 := uiText("Add songs from the Media tab", "从媒体库页面添加歌曲")
		msgX := (w - cellWidth(msg)) / 2
		msg2X := (w - cellWidth(msg2)) / 2
		centerRow := h / 2

		fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[90m%s\x1b[0m", centerRow-1, msgX, msg)
		if p.searchQuery == "" {
			fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[90m%s\x1b[0m", centerRow+1, msg2X, msg2)
		}
		return
	}

	if p.cursor < p.offset {
		p.offset = p.cursor
	}
	if p.cursor >= p.offset+visibleItems {
		p.offset = p.cursor - visibleItems + 1
	}

	if p.coverCardMode() {
		cellW, cellH := terminalCellSize()
		topPad := coverCardTopPad(listHeight)
		for i := range visibleItems {
			p.drawCoverCard(&buf, w, i, p.offset+i, cellW, cellH, topPad)
		}
		paths := make([]string, 0, visibleItems*2)
		paths = append(paths, p.coverPathsInRange(p.offset-visibleItems, p.offset)...)
		paths = append(paths, p.coverPathsInRange(p.offset+visibleItems, p.offset+visibleItems*2)...)
		p.app.prefetchCoverCards(paths, cellW, cellH, true, 0)
	} else {
		for i := range listHeight {
			p.drawTrackListRow(&buf, w, i, p.offset+i)
		}
	}

	fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", h-1)

	buf.WriteString(drawListScrollbar(w, 3, listHeight, visibleItems, len(p.viewPlaylist), p.offset))
}

// coverPathsInRange returns the song paths of the playlist rows in the range.
//
// coverPathsInRange 返回范围内播放列表行的歌曲路径。
func (p *PlayList) coverPathsInRange(from, to int) []string {
	if from < 0 {
		from = 0
	}
	if from > len(p.viewPlaylist) {
		from = len(p.viewPlaylist)
	}
	if to > len(p.viewPlaylist) {
		to = len(p.viewPlaylist)
	}
	if to < from {
		to = from
	}
	return p.viewPlaylist[from:to]
}

// drawCoverCard renders one song as a three-row card: the cover sits left,
// two thirds of a row taller than the two text rows so consecutive covers
// keep a small gap, with the title over the artist and album on the right.
// The cursor highlight spans both text rows at the width of the longer one
// plus a small pad, matching the library rows.
//
// drawCoverCard 把一首歌绘制为三行卡片：封面居左，比两行文本高出三分之二行，
// 上下封面之间保留小间隙，右侧为歌名与歌手专辑两行。光标高亮覆盖两行文本，
// 宽度取较长一行加少量填充，与媒体库行一致。
func (p *PlayList) drawCoverCard(buf *strings.Builder, w, itemRow, trackIndex, cellW, cellH, topPad int) {
	y := itemRow*3 + 3 + topPad
	canvasY := y - 1
	if trackIndex < 0 || trackIndex >= len(p.viewPlaylist) {
		for row := range 3 {
			fmt.Fprintf(buf, "\x1b[%d;1H\x1b[K", y+row)
		}
		return
	}
	trackPath := p.viewPlaylist[trackIndex]
	title, sub := p.app.coverCardSongText(filepath.Base(trackPath), trackPath)
	card := p.app.coverCardAsync(trackPath, cellW, cellH, false, true, 0)
	textX := card.width + 2
	textW := max(w-1-textX, 0)

	style := "\x1b[32m"
	if trackPath == p.app.currentSongPath {
		style = "\x1b[31m"
	}
	if p.app.IsFileCorrupted(trackPath) {
		style = "\x1b[33m"
	}
	if trackIndex == p.cursor {
		style += "\x1b[7m"
	}
	prefix := "✓ "
	if p.app.IsFileCorrupted(trackPath) {
		prefix = "⚠ "
	}
	for row := range 4 {
		fmt.Fprintf(buf, "\x1b[%d;%dH\x1b[K", canvasY+row, card.width+1)
	}
	line1 := truncateWithEllipsis(prefix+title, textW)
	line2 := truncateWithEllipsis(strings.Repeat(" ", cellWidth(prefix))+sub, textW)
	if trackIndex == p.cursor {
		hlW := min(max(cellWidth(line1), cellWidth(line2))+cursorRowPad, textW)
		line1 += strings.Repeat(" ", max(hlW-cellWidth(line1), 0))
		line2 += strings.Repeat(" ", max(hlW-cellWidth(line2), 0))
	}
	if card.seq != "" {
		fmt.Fprintf(buf, "\x1b[%d;1H%s", canvasY, card.seq)
	}
	fmt.Fprintf(buf, "\x1b[%d;%dH%s%s\x1b[0m", y, textX, style, line1)
	fmt.Fprintf(buf, "\x1b[%d;%dH%s%s\x1b[0m", y+1, textX, style, line2)
}

// drawTrackListRow renders one playlist row into buf.
//
// drawTrackListRow 向 buf 渲染一行播放列表内容。
func (p *PlayList) drawTrackListRow(buf *strings.Builder, w, screenRow, trackIndex int) {
	y := screenRow + 3
	if trackIndex < 0 || trackIndex >= len(p.viewPlaylist) {
		fmt.Fprintf(buf, "\x1b[%d;1H\x1b[K", y)
		return
	}

	trackPath := p.viewPlaylist[trackIndex]
	row := rowText{prefix: "✓ "}
	row.first, row.second, row.aligned = nameDisplayRow(filepath.Base(trackPath), p.nameDisplayMode)

	style := "\x1b[32m"
	if trackPath == p.app.currentSongPath {
		style = "\x1b[31m"
	}
	if p.app.IsFileCorrupted(trackPath) {
		style = "\x1b[33m"
	}
	if trackIndex == p.cursor {
		style += "\x1b[7m"
	}

	if p.app.IsFileCorrupted(trackPath) {
		row.prefix = "⚠ "
	}
	buf.WriteString(drawColumnCell(1, w-2, y, row, style, trackIndex == p.cursor, false, p.nameWidths, 0, true))
}

// tryFastCursorMove redraws only the old and new cursor rows after a cursor move
// that keeps the view window in place. It reports whether the redraw already
// happened and only runs in differential rendering mode.
//
// tryFastCursorMove 在光标移动不改变视图窗口时只重绘新旧光标行。
// 返回值表示是否已完成重绘，仅在差分渲染模式下生效。
func (p *PlayList) tryFastCursorMove(oldCursor int) bool {
	if !p.app.diffRender {
		return false
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}
	listHeight := h - 4
	rowsPerItem := 1
	if p.coverCardMode() {
		rowsPerItem = 3
	}
	visibleItems := listHeight / rowsPerItem

	newOffset := min(p.cursor, p.offset)
	if p.cursor >= newOffset+visibleItems {
		newOffset = p.cursor - visibleItems + 1
	}
	if newOffset != p.offset {
		return false
	}

	p.app.beginFrame()
	defer p.app.endFrame()
	var buf strings.Builder
	if p.coverCardMode() {
		cellW, cellH := terminalCellSize()
		topPad := coverCardTopPad(listHeight)
		p.drawCoverCard(&buf, w, oldCursor-p.offset, oldCursor, cellW, cellH, topPad)
		p.drawCoverCard(&buf, w, p.cursor-p.offset, p.cursor, cellW, cellH, topPad)
		paths := make([]string, 0, visibleItems*2)
		paths = append(paths, p.coverPathsInRange(p.offset-visibleItems, p.offset)...)
		paths = append(paths, p.coverPathsInRange(p.offset+visibleItems, p.offset+visibleItems*2)...)
		p.app.prefetchCoverCards(paths, cellW, cellH, true, 0)
	} else {
		p.drawTrackListRow(&buf, w, oldCursor-p.offset, oldCursor)
		p.drawTrackListRow(&buf, w, p.cursor-p.offset, p.cursor)
	}
	fmt.Print(buf.String())
	return true
}

// Tick for PlayList does nothing, as it's event-driven.
//
// PlayList的Tick方法不执行任何操作，因为它是事件驱动的。
// Tick counts down the name display footer and restores the normal footer
// when the countdown ends.
//
// Tick 递减歌曲名显示页脚的倒计时，倒计时结束时恢复普通页脚。
func (p *PlayList) Tick() {
	if p.nameDisplayTimer > 0 {
		p.nameDisplayTimer--
		if p.nameDisplayTimer == 0 {
			p.View()
		}
	}
}
