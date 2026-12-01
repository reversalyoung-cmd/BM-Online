package main

import (
	"fmt"
	"slices"
	"strings"
)

// mediaGeometry describes where one tree column is drawn on screen.
//
// mediaGeometry 描述一个树列在屏幕上的绘制位置。
type mediaGeometry struct {
	x          int
	width      int
	root       bool
	col        mediaLevel
	nameWidths nameWidths
}

// songEntries converts playlist tracks into song rows.
//
// songEntries 把歌单曲目转成歌曲行。
func songEntries(pl idxPlaylist) []mediaEntry {
	entries := make([]mediaEntry, 0, len(pl.tracks))
	for _, track := range pl.tracks {
		entries = append(entries, mediaEntry{name: track.display(), kind: mediaEntrySong, trackID: track.id, track: track, coverKey: songCoverKey(track.id), coverURL: track.cover})
	}
	return entries
}

// levelFileNames lists the song row names of a level; they take part in the
// song name display while directory names never do.
//
// levelFileNames 列出一层的歌曲行名称；它们参与歌曲名显示，目录名不参与。
func levelFileNames(entries []mediaEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.kind == mediaEntrySong || entry.kind == mediaEntryLocalFile {
			names = append(names, entry.name)
		}
	}
	return names
}

// columnContentWidth measures the display width a column needs to show all of
// its entry names without cutting any of them.
//
// columnContentWidth 测量列完整显示所有条目名所需的显示宽度，不截断任何名字。
// 封面卡片模式改测卡片行宽度。
func (o *Media) columnContentWidth(col mediaLevel, widths nameWidths) int {
	if o.cardMode() {
		cellW, cellH := terminalCellSize()
		return o.coverCardColumnWidth(col, cellW, cellH)
	}
	classic := !o.offlineLibrary()
	width := 1
	for _, entry := range col.entries {
		if entry.kind == mediaEntrySeparator {
			continue
		}
		row, _ := o.entryLine(col, entry, false, nil)
		width = max(width, rowDisplayWidth(row, widths, classic))
	}
	return width
}

// searchFolderWidth measures the directory rows above the separator of a
// library search column. The preview column anchors to this width, so a long
// song name below the separator never pushes it around.
//
// searchFolderWidth 测量媒体库搜索列分隔线上方的目录行宽度。预览列以此定位，
// 分隔线下的长歌名不会推动预览位置。封面卡片模式改测卡片宽度。
func (o *Media) searchFolderWidth(col mediaLevel, widths nameWidths) int {
	if o.cardMode() {
		cellW, cellH := terminalCellSize()
		width := 1
		for _, entry := range col.entries {
			if entry.kind == mediaEntrySeparator {
				break
			}
			width = max(width, o.coverCardItemWidth(cellW, cellH))
		}
		return width
	}
	classic := !o.offlineLibrary()
	width := 1
	for _, entry := range col.entries {
		if entry.kind == mediaEntrySeparator {
			break
		}
		row, _ := o.entryLine(col, entry, false, nil)
		width = max(width, rowDisplayWidth(row, widths, classic))
	}
	return width
}

// searchPlayingRow reports whether one row of the search screen is the song
// the audio chain plays, so the playing song stands out in the search results
// the way the PlayList page marks it red.
//
// searchPlayingRow 报告搜索屏的某一行是否为音频链正在播放的歌，
// 使搜索结果里正在播的歌与播放列表页一样标红。
func (o *Media) searchPlayingRow(entry mediaEntry) bool {
	if o.view != onlineViewSearch {
		return false
	}
	var path string
	switch entry.kind {
	case mediaEntrySong:
		path = entry.track.path
	case mediaEntryLocalFile:
		path = entry.path
	default:
		return false
	}
	return path != "" && path == o.app.playingSongPath()
}

// entryLine builds the row text and style of one entry. Marker widths are
// fixed, so the column width never depends on the selection state. An entry
// without an icon starts its name at the row edge. The playlist edit mode
// paints its marks over the cursor accent, so a marked row keeps its yellow
// whatever stands under it; the other modes keep the marks under the cursor
// highlight. On the search screen the playing song wears the red of the
// PlayList page and it wins over the green selection mark.
//
// entryLine 生成一个条目的行文本与样式。标记宽度固定，列宽与选中状态无关。
// 没有图标的条目从行首开始。歌单编辑模式把标记画在光标主题色之上，
// 标记行无论光标与否都保持黄色；其他模式的标记在光标高亮之下。
// 搜索屏上正在播放的歌用播放列表页的红色，且压过绿色选中标记。
func (o *Media) entryLine(col mediaLevel, entry mediaEntry, isCursor bool, set map[string]bool) (rowText, string) {
	if o.offlineLibrary() {
		return o.libraryRow(entry, isCursor, set)
	}
	icon := o.iconFor(entry)
	row := rowText{}
	if icon != "" {
		row.prefix = icon + " "
	}
	if entry.kind == mediaEntrySong || entry.kind == mediaEntryLocalFile {
		row.first, row.second, row.aligned = nameDisplayRow(entry.name, o.nameDisplayMode)
	} else {
		row.first = entry.name
	}
	style := "\x1b[0m"
	playing := o.searchPlayingRow(entry)
	if playing {
		style = "\x1b[31m"
	}
	if isDirEntry(entry.kind) && entry.kind != mediaEntryAccount {
		row.first += " ›"
	}
	marked := o.rowMarked(col, entry, set)
	if marked && !o.editMode && !playing {
		style += "\x1b[32m"
	}
	if entry.kind == mediaEntryLoading {
		row = rowText{prefix: "  ", first: entry.name}
		style = "\x1b[0m\x1b[90m"
		marked = false
	}
	if isCursor {
		if accent := o.themeColor(); accent != "" {
			style += accent
		}
		style += "\x1b[7m"
	}
	if marked && o.editMode {
		style += editMarkColor
	}
	return row, style
}

// libraryRow builds the row text and style of one entry of the offline library
// page: the original BM prefixes, a trailing slash on directories, the green
// selection mark and a trailing @ on symlinks. Type icons do not appear there.
//
// libraryRow 构建离线媒体库页一个条目的行文本与样式：原版 BM 的前缀、目录名后的
// 斜杠、绿色选中标记，符号链接名后的 @。该页不显示类型图标。
func (o *Media) libraryRow(entry mediaEntry, isCursor bool, set map[string]bool) (rowText, string) {
	style := "\x1b[0m"
	if entry.kind == mediaEntrySeparator {
		return rowText{}, style
	}
	name := entry.name
	if entry.isLink {
		name += "@"
	}
	selected := false
	switch entry.kind {
	case mediaEntryLocalDir:
		selected = o.selectionCache()[entry.path]
	case mediaEntryLocalFile, mediaEntrySong:
		selected = set[entry.path]
	}
	row := rowText{}
	switch {
	case selected:
		row.prefix = "✓ "
		style += "\x1b[32m"
	case entry.kind == mediaEntryLocalDir:
		row.prefix = "▸ "
	default:
		row.prefix = "  "
	}
	if entry.kind == mediaEntryLocalDir {
		row.first = name + "/"
	} else {
		row.first, row.second, row.aligned = nameDisplayRow(name, o.nameDisplayMode)
	}
	if isCursor {
		style += "\x1b[7m"
	}
	return row, style
}

// iconFor returns the type icon of an entry from the active icon set. Every
// built-in icon has display width one, so columns stay aligned whatever mix of
// entries a level holds. Local directory rows carry no icon and no padding,
// like the folders of the original BM.
//
// iconFor 从当前图标集返回条目的类型图标。内置图标的显示宽度都是 1，
// 任何条目组合下列都对齐。本地目录行不带图标也不带前缀空格，
// 与原版 BM 的文件夹一致。
func (o *Media) iconFor(entry mediaEntry) string {
	icons := activeIcons()
	switch entry.kind {
	case mediaEntrySong, mediaEntryLocalFile:
		return icons.MediaSong
	case mediaEntryPlaylist:
		if liked := o.index.LikedPlaylist(); liked != nil && entry.trackID == liked.id {
			return icons.MediaLiked
		}
		switch {
		case entry.trackID == dailyPlaylistID:
			return icons.MediaDaily
		case GlobalConfig != nil && GlobalConfig.Online.RadarPlaylistID != 0 && entry.trackID == GlobalConfig.Online.RadarPlaylistID:
			return icons.MediaRadar
		case entry.readonly:
			return icons.MediaPlaylistReadonly
		default:
			return icons.MediaPlaylist
		}
	case mediaEntryLocalDir:
		return ""
	case mediaEntryFolder, mediaEntryArtist:
		return icons.MediaFolder
	case mediaEntryAlbum:
		return icons.MediaAlbum
	case mediaEntryLocalRoot:
		return icons.MediaLocalRoot
	case mediaEntrySearchCat:
		return icons.MediaSearchCat
	case mediaEntryAccount:
		if o.client != nil && o.client.LoggedIn() {
			return icons.MediaAccountOut
		}
		return icons.MediaAccountIn
	}
	return icons.MediaUnknown
}

// previewChildren lists the rows a preview column shows for an entry. The
// second result reports whether the entry previews anything. Albums and
// artists show the songs their preview cache holds; before the songs land the
// column shows the loading placeholder.
//
// previewChildren 列出预览列为一个条目显示的行。第二个结果报告该条目是否有
// 预览。专辑与歌手显示预览缓存里的曲目；曲目到达前列出加载占位。
func (o *Media) previewChildren(entry mediaEntry) ([]mediaEntry, bool) {
	switch entry.kind {
	case mediaEntryFolder:
		playlists := o.index.PlaylistList()
		if len(playlists) == 0 {
			return nil, false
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
			key := playlistCoverKey(pl.id)
			if pl.cover != "" {
				rememberCoverKeyURL(key, pl.cover)
			}
			entries = append(entries, mediaEntry{name: pl.name, kind: mediaEntryPlaylist, trackID: pl.id, readonly: !pl.owned, coverKey: key, coverURL: pl.cover, count: pl.count})
		}
		return entries, true
	case mediaEntryPlaylist:
		pl := o.index.Playlist(entry.trackID)
		if pl == nil || !pl.loaded {
			if o.index.FetchFailed(entry.trackID) {
				return nil, false
			}
			return []mediaEntry{{name: uiText("Loading...", "加载中..."), kind: mediaEntryLoading}}, true
		}
		return songEntries(*pl), true
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		return o.previewListing(entry.path)
	case mediaEntryAlbum, mediaEntryArtist:
		if load := o.previewLoads[previewKey{kind: entry.kind, trackID: entry.trackID}]; load != nil && load.loaded {
			return load.rows, len(load.rows) > 0
		}
		return []mediaEntry{{name: uiText("Loading...", "加载中..."), kind: mediaEntryLoading}}, true
	case mediaEntrySearchCat:
		_, entries := o.searchCategoryEntries(entry.searchType)
		if len(entries) == 0 {
			if o.searchData != nil && o.searchData.pages[entry.searchType] == 0 {
				return []mediaEntry{{name: uiText("Loading...", "加载中..."), kind: mediaEntryLoading}}, true
			}
			return nil, false
		}
		return entries, true
	}
	return nil, false
}

// previewLevelKey builds the browse-history key of the level one entry opens.
// It reproduces the identity editLevelKey gives that level when the tree
// pushes it, so the preview column and the level share one browse position.
//
// previewLevelKey 构造一个条目所开的层的浏览记忆键。它复刻该层压栈后
// editLevelKey 得到的身份，预览列与真实层因此共用同一个浏览位置。
func (o *Media) previewLevelKey(entry mediaEntry) string {
	switch entry.kind {
	case mediaEntryPlaylist:
		return editLevelKey(mediaLevel{title: entry.name, playlistID: entry.trackID})
	case mediaEntryAlbum:
		title := entry.name
		if load := o.previewLoads[previewKey{kind: entry.kind, trackID: entry.trackID}]; load != nil && load.name != "" {
			title = load.name
		}
		return editLevelKey(mediaLevel{title: title})
	case mediaEntryArtist, mediaEntryFolder:
		return editLevelKey(mediaLevel{title: entry.name})
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		return editLevelKey(mediaLevel{title: entry.name, dirPath: entry.path})
	}
	return ""
}

// previewColumn returns the preview of the folder under the cursor, or nil
// when the cursor is not on a folder. The preview lists one level only and
// keeps the cursor out of it. Its rows take the order the level shows and its
// window lands on the remembered browse position, so the column mirrors the
// level the entry opens.
//
// previewColumn 返回光标所在文件夹的预览，光标不在文件夹上时返回 nil。
// 预览只列出一层内容，光标不会进入预览列。行取该层显示的顺序，
// 滚动窗口落在记忆的浏览位置上，预览列因此镜像条目所开的层。
func (o *Media) previewColumn() *mediaLevel {
	entry, ok := o.cursorEntry()
	if !ok {
		return nil
	}
	children, ok := o.previewChildren(entry)
	if !ok {
		return nil
	}
	pos, remembered := o.browseHistory[o.previewLevelKey(entry)]
	rows := children
	if entry.kind == mediaEntryLocalRoot || entry.kind == mediaEntryLocalDir {
		rows = o.sortLevel(append([]mediaEntry(nil), children...))
	} else if remembered && pos.sorted {
		rows = sortOnlineLevel(append([]mediaEntry(nil), children...))
	}
	level := &mediaLevel{title: entry.name, entries: rows, cursor: -1, offset: 0}
	if remembered {
		level.offset = min(pos.offset, max(len(rows)-1, 0))
	}
	return level
}

// ancestorMediaOffset recenters an ancestor column on its cursor entry.
//
// ancestorMediaOffset 将祖先列重新居中到其光标条目。
func ancestorMediaOffset(col mediaLevel, listHeight int) int {
	count := len(col.entries)
	if count <= listHeight {
		return 0
	}
	return min(max(col.cursor-listHeight/2, 0), count-listHeight)
}

// leftColumnExtraWidth is the width the search scope column keeps past its
// content, so the cursor box has room on both sides of the names.
//
// leftColumnExtraWidth 是搜索范围列在内容之外多出的宽度，
// 使光标框在名字两侧都有余量。
const leftColumnExtraWidth = 4

// leftColumnGutter is the blank space the cursor box column keeps before every
// row, so the cursor box starts at the column edge and reaches left of the
// icon.
//
// leftColumnGutter 是光标框列每行左侧留出的空白，使白色框从列首开始，
// 向左盖过图标。
const leftColumnGutter = 2

// searchScopeMinWidth is the minimum width of the search scope column.
//
// searchScopeMinWidth 是搜索范围列的最小宽度。
const searchScopeMinWidth = 10

// columnWidths returns the configured fixed widths of the media tree: the
// narrow tree root column, the one width shared by every other navigation
// column and the smallest width the preview column may take. An invalid
// configuration falls back to 20, 36 and 15.
//
// columnWidths 返回媒体库树的固定列宽：根列的窄宽度、其余导航列共用的宽度，
// 以及预览列允许出现的最小宽度。配置取值非法时回退到 20、36 与 15。
func columnWidths() (root, nav, previewMin int) {
	root = GlobalConfig.App.RootColumnWidth
	if root < 3 {
		root = 20
	}
	nav = GlobalConfig.App.NavColumnWidth
	if nav < 3 {
		nav = 36
	}
	previewMin = GlobalConfig.App.MinColumnWidth
	if previewMin < 3 {
		previewMin = 15
	}
	return root, nav, previewMin
}

// planColumns computes the geometry of the visible tree columns and of the
// preview column. The tree root column keeps its narrow configured width and
// every other navigation column keeps the one shared configured width, so no
// column resizes while the cursor moves or while the user switches between
// categories and playlists. The preview column takes the rest of the row up
// to one blank column before the scrollbar and exists only when the folder
// under the cursor previews something into at least min_column_width columns. The leftmost columns give up their slot
// first when the fixed widths do not all fit. On the search screen the scope
// column keeps its padded content width on the left edge, the result columns
// beside it take the cover card row width while the screen draws cards and
// the shared fixed width otherwise, and a cursor row with a cover keeps a
// preview column even without children; while the query is being typed the
// screen shows the scope column alone.
//
// planColumns 计算可见树列与预览列的几何位置。树根列保持配置的窄宽度，
// 其余导航列共用同一个配置宽度，因此光标移动或在分类与歌单间切换时
// 任何列都不变形。预览列占剩余空间，右缘在滚动条前留一列空白，且只有
// 光标处文件夹有预览内容、分到的宽度不小于 min_column_width 时才存在。固定宽度放不下时
// 最左的列先让出位置。搜索屏的范围列保持加宽后的内容宽度固定在左边缘，
// 绘制卡片时旁边的结果列取封面卡片行宽，否则取同样的固定宽度，
// 带封面的光标行没有子行也保留预览列；输入查询期间该列单独显示。
func (o *Media) planColumns(w int) ([]mediaGeometry, *mediaGeometry) {
	cols := o.levels
	if o.editMode {
		cols = o.editDisplayLevels()
	}
	searchScreen := o.view == onlineViewSearch
	if len(cols) == 0 {
		if !searchScreen {
			return nil, nil
		}
		scope := searchScopeLevel(uiText("Search", "搜索"))
		scope.cursor = -1
		cols = []mediaLevel{scope}
	}
	rootW, navW, previewMin := columnWidths()
	pads := make([]nameWidths, len(cols))
	for i, col := range cols {
		pads[i] = nameDisplayWidths(o.nameDisplayMode, levelFileNames(col.entries))
	}
	var pcol *mediaLevel
	var ppad nameWidths
	if len(o.levels) > 0 {
		if preview := o.previewColumn(); preview != nil {
			pcol = preview
			ppad = nameDisplayWidths(o.nameDisplayMode, levelFileNames(pcol.entries))
		}
	}

	avail := w - 1
	last := len(cols) - 1
	searchScope := searchScreen && cols[0].isSearch

	// The scope column keeps its padded content width on the left edge; the
	// tree columns take their fixed widths and the preview column takes the
	// rest of the row.
	//
	// 范围列保持加宽后的内容宽度固定在左边缘，树列取固定宽度，
	// 预览列占剩余空间。
	catWidth := 0
	if searchScope {
		catWidth = min(max(o.columnContentWidth(cols[0], pads[0])+leftColumnExtraWidth, searchScopeMinWidth), avail)
	}
	firstNav := 0
	if searchScope {
		firstNav = 1
	}
	room := avail
	if searchScope {
		room = avail - catWidth - 1
	}
	if room < 1 {
		room = 1
	}

	rootIdx := 0
	if searchScope && o.pickMode {
		rootIdx = o.pickBaseLevels
	}
	widths := make([]int, len(cols))
	for i := range cols {
		widths[i] = navW
	}
	if rootIdx >= 0 && rootIdx < len(widths) {
		widths[rootIdx] = rootW
	}
	if o.showCards() {
		cellW, cellH := terminalCellSize()
		cardW := o.coverCardItemWidth(cellW, cellH)
		for i := firstNav; i < len(widths); i++ {
			if !cols[i].isSearch && i != rootIdx {
				widths[i] = cardW
			}
		}
	}

	// The picker row prefers the searched rows and the tree content: the pick
	// root gives way before the columns to its left and the search scope goes
	// with it, so the flow of adding one song to one playlist keeps the song
	// list and the target column on screen. Every other row drops the leftmost
	// navigation columns first. The current column never gives up its slot.
	//
	// 选择器优先保住搜出的行与树内容：选择器根列先于它左侧的列让位，
	// 搜索范围列也一并让出，把某首歌加进某个歌单时歌单列与目标列留在屏上。
	// 其余场合最左的导航列先让位。当前列永不相让。
	yield := make([]int, 0, len(cols))
	for i := firstNav; i < last; i++ {
		yield = append(yield, i)
	}
	kept, _ := fitNavColumns(widths, firstNav, last, room, yield)
	colWidths := widths
	scopeShown := searchScope
	if o.pickMode {
		groupIdx := -1
		if o.pickBaseLevels >= 2 && o.pickBaseLevels-1 <= last {
			groupIdx = o.pickBaseLevels - 1
		}
		kept, colWidths = pickKeptColumns(widths, firstNav, last, avail, rootIdx, groupIdx, catWidth)
		span := 0
		seen := false
		for i := firstNav; i <= last; i++ {
			if !kept[i] {
				continue
			}
			if seen {
				span++
			}
			span += colWidths[i]
			seen = true
		}
		scopeShown = searchScope && span+catWidth+1 <= avail
	}

	geoms := make([]mediaGeometry, 0, last-firstNav+2)
	x := 1
	if scopeShown {
		geoms = append(geoms, mediaGeometry{x: 1, width: catWidth, col: cols[0], nameWidths: pads[0]})
		x = 1 + catWidth + 1
	}
	for i := firstNav; i <= last; i++ {
		if !kept[i] {
			continue
		}
		geoms = append(geoms, mediaGeometry{x: x, width: colWidths[i], root: i == rootIdx, col: cols[i], nameWidths: pads[i]})
		x += colWidths[i] + 1
	}
	var preview *mediaGeometry
	if pcol != nil {
		previewWidth := avail - x
		if previewWidth >= previewMin {
			preview = &mediaGeometry{x: x, width: previewWidth, col: *pcol, nameWidths: ppad}
		}
	}
	clampGeometryWidth(geoms, preview, w)
	return geoms, preview
}

// clampGeometryWidth caps every column at the screen width, so a configured
// width the interface cannot show never asks a renderer for a cell wider than
// the terminal. The layout keeps its column order and positions; only the
// drawn width shrinks.
//
// clampGeometryWidth 把每一列夹到屏幕宽度，界面显示不了的配置宽度不会再让绘制
// 方生成比终端更宽的单元。列顺序与位置不变，只有绘制宽度收缩。
func clampGeometryWidth(geoms []mediaGeometry, preview *mediaGeometry, w int) {
	limit := max(w, 1)
	for i := range geoms {
		geoms[i].width = min(geoms[i].width, limit)
	}
	if preview != nil {
		preview.width = min(preview.width, limit)
	}
}

// planColumnsOffline lays out the offline library page the way the original BM
// library does: every navigation column takes the width its names need, the
// columns grow from the left edge only until the current column reaches the
// middle of the screen, and every deeper level then folds the leftmost column
// away instead of pushing the current column further right. The preview of the
// folder under the cursor takes the next slot when at least min_column_width
// is left for it. No column carries the tree gutter.
//
// planColumnsOffline 按原版 BM 媒体库页排布离线媒体库页：每个导航列取它的名字
// 所需宽度，列从左边向右生长，只长到当前列抵达屏幕中部为止；再深一层就折叠最左
// 的列，而不是把当前列继续右推。光标处文件夹的预览占据下一个列位，
// 分到的宽度不小于 min_column_width 时才显示。任何列都不留树的光标留白。
func (o *Media) planColumnsOffline(w int) ([]mediaGeometry, *mediaGeometry) {
	cols := o.levels
	if len(cols) == 0 {
		return nil, nil
	}
	minWidth := GlobalConfig.App.MinColumnWidth
	if minWidth < 3 {
		minWidth = 15
	}
	full := make([]int, len(cols))
	pads := make([]nameWidths, len(cols))
	for i, col := range cols {
		pads[i] = nameDisplayWidths(o.nameDisplayMode, levelFileNames(col.entries))
		full[i] = o.columnContentWidth(col, pads[i])
	}
	for i, col := range cols {
		if col.librarySearch && i != len(cols)-1 {
			full[i] = o.searchFolderWidth(col, pads[i])
		}
	}
	var pcol *mediaLevel
	var ppad nameWidths
	pfull := 0
	if preview := o.previewColumn(); preview != nil {
		pcol = preview
		ppad = nameDisplayWidths(o.nameDisplayMode, levelFileNames(pcol.entries))
		pfull = o.columnContentWidth(*pcol, ppad)
	}

	avail := w - 1
	mid := w / 2
	last := len(cols) - 1
	parentBudget := 0
	if last > 0 {
		parentBudget = full[last-1] + 1
	}
	curWidth := min(full[last], avail-parentBudget)
	floor := min(full[last], minWidth)
	onlyCurrent := false
	if curWidth < floor {
		onlyCurrent = true
		curWidth = min(full[last], avail)
	}
	curWidth = max(curWidth, 1)

	widths := make([]int, len(cols))
	placed := make([]int, 0, len(cols))
	widths[last] = curWidth
	placed = append(placed, last)
	midRemain := mid - curWidth
	if !onlyCurrent && last > 0 {
		widths[last-1] = max(full[last-1], 1)
		placed = append(placed, last-1)
		midRemain -= widths[last-1] + 1
	}
	for i := last - 2; i >= 0 && !onlyCurrent; i-- {
		if full[i] > midRemain {
			break
		}
		widths[i] = max(full[i], 1)
		placed = append(placed, i)
		midRemain -= widths[i] + 1
	}

	total := 0
	for _, i := range placed {
		total += widths[i] + 1
	}
	total--
	x := 1
	if len(placed) < len(cols) {
		x = max(mid-total+1, 1)
	}
	geoms := make([]mediaGeometry, 0, len(placed))
	for _, idx := range slices.Backward(placed) {
		geoms = append(geoms, mediaGeometry{x: x, width: widths[idx], col: cols[idx], nameWidths: pads[idx]})
		x += widths[idx] + 1
	}

	var preview *mediaGeometry
	if pcol != nil {
		lastGeom := geoms[len(geoms)-1]
		previewX := lastGeom.x + lastGeom.width + 1
		previewAvail := avail - (previewX - 1)
		previewWidth := 0
		switch {
		case pfull <= previewAvail:
			previewWidth = pfull
		case previewAvail >= minWidth:
			previewWidth = previewAvail
		}
		if previewWidth > 0 {
			preview = &mediaGeometry{x: previewX, width: max(previewWidth, 1), col: *pcol, nameWidths: ppad}
		}
	}
	clampGeometryWidth(geoms, preview, w)
	return geoms, preview
}

// pickKeptColumns decides which columns the tree picker keeps. The current
// column always stays; beyond it the searched rows come first and the pick
// root second, while the deeper target columns only take what is left. The
// searched rows shrink to the scope width before they give way, so the flow of
// adding one song to one playlist keeps its two ends on the narrowest screens.
//
// pickKeptColumns 决定树选择器保留哪些列。当前列永远在；其余先保搜出的行、
// 再保根层，更深的目标列只拿剩下的空间。搜出的行放不下时缩到范围列的宽度
// 再让位，把某首歌加进某个歌单时两端留在最窄的屏上。
func pickKeptColumns(widths []int, firstNav, last, room, rootIdx, groupIdx, groupMin int) ([]bool, []int) {
	kept := make([]bool, last+1)
	out := append([]int(nil), widths...)
	span := func() int {
		total := 0
		seen := false
		for i := firstNav; i <= last; i++ {
			if !kept[i] {
				continue
			}
			if seen {
				total++
			}
			total += out[i]
			seen = true
		}
		return total
	}
	add := func(i int) bool {
		if i < firstNav || i > last || kept[i] {
			return false
		}
		kept[i] = true
		if span() > room {
			kept[i] = false
			return false
		}
		return true
	}
	if last >= firstNav {
		kept[last] = true
	}
	if groupIdx >= firstNav && groupIdx < last {
		if !add(groupIdx) && groupMin > 0 {
			out[groupIdx] = groupMin
			add(groupIdx)
		}
	}
	if rootIdx >= firstNav && rootIdx < last {
		add(rootIdx)
	}
	for i := last - 1; i >= firstNav; i-- {
		add(i)
	}
	if span() > room {
		kept = make([]bool, last+1)
		kept[last] = true
		out[last] = min(out[last], room)
	}
	return kept, out
}

// fitNavColumns decides which navigation columns stay visible. Columns
// leave in the given yield order and the ones left keep their widths; the
// current column never leaves. It reports the kept columns and the width they
// span with the gaps between them. When even the current column alone is too
// wide it narrows to the room.
//
// fitNavColumns 决定哪些导航列留在屏上。列按给定的让位顺序离开，留下的保持
// 各自宽度，当前列永不离开。返回保留列与它们连同间隔的总宽。
// 当前列单独也放不下时收窄到剩余空间。
func fitNavColumns(widths []int, firstNav, last, room int, yield []int) ([]bool, int) {
	kept := make([]bool, last+1)
	for i := firstNav; i <= last; i++ {
		kept[i] = true
	}
	span := func() int {
		total := 0
		seen := false
		for i := firstNav; i <= last; i++ {
			if !kept[i] {
				continue
			}
			if seen {
				total++
			}
			total += widths[i]
			seen = true
		}
		return total
	}
	for _, drop := range yield {
		if span() <= room {
			break
		}
		if drop != last {
			kept[drop] = false
		}
	}
	if span() > room {
		kept = make([]bool, last+1)
		kept[last] = true
	}
	return kept, min(span(), room)
}

// renderColumns draws the tree columns: the current column at the right end,
// ancestors to its left dimmed, and a dimmed preview of the folder under the
// cursor further right. Every row is erased before its cells are drawn.
//
// renderColumns 绘制树列：当前列在导航列最右，祖先列居左并淡化，
// 光标所在文件夹的弱化预览列在其右。每行先擦除再绘制单元。
func (o *Media) renderColumns(w, listTop, listHeight int, set map[string]bool) string {
	offline := o.offlineLibrary()
	var geoms []mediaGeometry
	var preview *mediaGeometry
	if offline {
		geoms, preview = o.planColumnsOffline(w)
	} else {
		geoms, preview = o.planColumns(w)
	}
	if len(geoms) == 0 {
		// The search screen starts without levels; the rows still clear and the
		// divider of the nominal empty column still draws, so an empty screen
		// keeps the same structure as a filled one.
		//
		// 搜索屏初始没有层，行仍要清空，名义空列的分隔线仍要画出，
		// 空屏与有内容的屏保持同一结构。
		var buf strings.Builder
		for row := range listHeight {
			y := row + listTop
			fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", y)
			fmt.Fprintf(&buf, "\x1b[%d;2H%s│\x1b[0m", y, mediaBorderColor)
		}
		return buf.String()
	}
	last := len(geoms) - 1
	for i := range geoms {
		if i != last {
			geoms[i].col.offset = ancestorMediaOffset(geoms[i].col, listHeight)
		}
	}

	gaps := make([]int, 0, len(geoms))
	if !offline {
		for i, geom := range geoms {
			if i == last && preview == nil {
				continue
			}
			gaps = append(gaps, geom.x+geom.width)
		}
	}

	border := mediaBorderColor
	if accent := o.themeColor(); accent != "" {
		border = accent
	}
	var buf strings.Builder
	for row := range listHeight {
		y := row + listTop
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", y)
		for _, x := range gaps {
			fmt.Fprintf(&buf, "\x1b[%d;%dH%s│\x1b[0m", y, x, border)
		}
		if offline {
			for i := range slices.Backward(geoms) {
				col := geoms[i].col
				idx := mediaEntryRow(col, row, listHeight)
				if idx < 0 || idx >= len(col.entries) || col.entries[idx].kind != mediaEntrySeparator {
					continue
				}
				end := w - 1
				for j := i + 1; j < len(geoms); j++ {
					end = min(end, geoms[j].x-1)
				}
				if preview != nil && i == last {
					end = min(end, preview.x-1)
				}
				fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[90m%s\x1b[0m", y, geoms[i].x, strings.Repeat("─", max(end-geoms[i].x+1, 1)))
			}
		}
		spills := make([]int, len(geoms))
		previewSpill := 0
		if !o.pickMode && !offline {
			if preview == nil {
				spills[last] = max(w-1-geoms[last].x-geoms[last].width, 0)
			} else {
				previewSpill = max(w-1-preview.x-preview.width, 0)
			}
		}
		for i := range geoms {
			gutter := !offline && (i == 0 || geoms[i].root)
			buf.WriteString(o.drawMediaRow(geoms[i], row, listTop, i != last, gutter, set, listHeight, spills[i]))
		}
		if preview != nil {
			buf.WriteString(o.drawMediaRow(*preview, row, listTop, true, false, set, listHeight, previewSpill))
		}
	}
	return buf.String()
}

// mediaEntryRow maps a visible row to an entry index. On a level with a
// pinned account row the normal entries fill the rows from the top and the
// account entry takes the bottom row. Other levels map rows in list order.
//
// mediaEntryRow 把可见行映射为条目下标。带固定账号行的层里普通条目从顶部
// 依次排列，账号条目固定在最后一行。其他层按列表顺序映射。
func mediaEntryRow(col mediaLevel, row, listHeight int) int {
	if !col.pinAccount {
		return col.offset + row
	}
	account := -1
	for i, entry := range col.entries {
		if entry.kind == mediaEntryAccount {
			account = i
			break
		}
	}
	if account < 0 {
		return col.offset + row
	}
	if row == listHeight-1 {
		return account
	}
	normal := 0
	for i := range col.entries {
		if i == account {
			continue
		}
		if normal == row {
			return i
		}
		normal++
	}
	return -1
}

// drawMediaRow draws one visible row of a column. Rows of the root column
// keep a blank gutter on their left, so the cursor box reaches left of the
// icon: the tree root on the tree screen and the picker root next to the
// search scope. The gutter never changes columns, so no row shifts while the
// cursor walks the tree. The overflow budget lets a name run past the column
// edge wherever no divider stands: the rightmost column without a preview
// and the right edge of the preview itself. A name never covers a divider,
// in the browse mode and in the playlist edit mode alike. The picker keeps
// the column edge.
//
// drawMediaRow 绘制列中的一个可见行。根列的行在左侧留出空白，
// 使白色框向左盖过图标：树屏是树根列，搜索范围列旁是选择器根列。
// 留白不随光标换列，光标在树里移动时行不平移。溢出预算让名字在没有
// 分隔线的列边越过列边：无预览的最右列与预览列本身的右缘。
// 名字永不盖分隔线，浏览模式与歌单编辑模式一致。选择器守住列边。
func (o *Media) drawMediaRow(geom mediaGeometry, row, listTop int, dim, gutter bool, set map[string]bool, listHeight, overflow int) string {
	col := geom.col
	idx := mediaEntryRow(col, row, listHeight)
	if idx < 0 || idx >= len(col.entries) {
		return ""
	}
	if col.entries[idx].kind == mediaEntrySeparator {
		return ""
	}
	line, style := o.entryLine(col, col.entries[idx], idx == col.cursor, set)
	if gutter {
		line.prefix = strings.Repeat(" ", leftColumnGutter) + line.prefix
	}
	return drawColumnCell(geom.x, geom.width, row+listTop, line, style, idx == col.cursor, dim, geom.nameWidths, overflow, !o.offlineLibrary())
}
