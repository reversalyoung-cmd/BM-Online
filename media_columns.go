package main

import (
	"fmt"
	"strings"
)

// mediaGeometry describes where one tree column is drawn on screen.
//
// mediaGeometry 描述一个树列在屏幕上的绘制位置。
type mediaGeometry struct {
	x          int
	width      int
	col        mediaLevel
	nameWidths nameWidths
}

// songEntries converts playlist tracks into song rows.
//
// songEntries 把歌单曲目转成歌曲行。
func songEntries(pl idxPlaylist) []mediaEntry {
	entries := make([]mediaEntry, 0, len(pl.tracks))
	for _, track := range pl.tracks {
		entries = append(entries, mediaEntry{name: track.display(), kind: mediaEntrySong, trackID: track.id, track: track})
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
func (o *Media) columnContentWidth(col mediaLevel, widths nameWidths) int {
	width := 1
	for _, entry := range col.entries {
		row, _ := o.entryLine(col, entry, false, nil)
		width = max(width, rowDisplayWidth(row, widths))
	}
	return width
}

// entryLine builds the row text and style of one entry. Marker widths are
// fixed, so the column width never depends on the selection state.
//
// entryLine 生成一个条目的行文本与样式。标记宽度固定，列宽与选中状态无关。
func (o *Media) entryLine(col mediaLevel, entry mediaEntry, isCursor bool, set map[string]bool) (rowText, string) {
	icon := o.iconFor(entry)
	row := rowText{prefix: icon + " "}
	if entry.kind == mediaEntrySong || entry.kind == mediaEntryLocalFile {
		row.first, row.second, row.aligned = nameDisplayRow(entry.name, o.nameDisplayMode)
	} else {
		row.first = entry.name
	}
	style := "\x1b[0m"
	if isDirEntry(entry.kind) && entry.kind != mediaEntryAccount {
		row.first += " ›"
	}
	if o.rowMarked(col, entry, set) {
		style += "\x1b[32m"
	}
	if entry.kind == mediaEntryLoading {
		row = rowText{prefix: "  ", first: entry.name}
		style = "\x1b[0m\x1b[90m"
	}
	if isCursor {
		if accent := o.themeColor(); accent != "" {
			style += accent
		}
		style += "\x1b[7m"
	}
	return row, style
}

// iconFor returns the type icon of an entry from the active icon set. Every
// built-in icon has display width one, so columns stay aligned whatever mix of
// entries a level holds.
//
// iconFor 从当前图标集返回条目的类型图标。内置图标的显示宽度都是 1，
// 任何条目组合下列都对齐。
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
	case mediaEntryFolder, mediaEntryLocalDir, mediaEntryArtist:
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
			entries = append(entries, mediaEntry{name: pl.name, kind: mediaEntryPlaylist, trackID: pl.id, readonly: !pl.owned})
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
			return nil, false
		}
		return entries, true
	}
	return nil, false
}

// previewColumn returns the preview of the folder under the cursor, or nil
// when the cursor is not on a folder. The preview lists one level only and
// keeps the cursor out of it.
//
// previewColumn 返回光标所在文件夹的预览，光标不在文件夹上时返回 nil。
// 预览只列出一层内容，光标不会进入预览列。
func (o *Media) previewColumn() *mediaLevel {
	entry, ok := o.cursorEntry()
	if !ok {
		return nil
	}
	children, ok := o.previewChildren(entry)
	if !ok {
		return nil
	}
	return &mediaLevel{title: entry.name, entries: children, cursor: -1, offset: 0}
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
// categories and playlists. The preview column takes the rest of the row and
// exists only when the folder under the cursor previews something into at
// least min_column_width columns. The leftmost columns give up their slot
// first when the fixed widths do not all fit. On the search screen the scope
// column keeps its padded content width on the left edge and the tree columns
// beside it take the same fixed widths; while the query is being typed the
// screen shows the scope column alone.
//
// planColumns 计算可见树列与预览列的几何位置。树根列保持配置的窄宽度，
// 其余导航列共用同一个配置宽度，因此光标移动或在分类与歌单间切换时
// 任何列都不变形。预览列占剩余空间，且只有光标处文件夹有预览内容、
// 分到的宽度不小于 min_column_width 时才存在。固定宽度放不下时
// 最左的列先让出位置。搜索屏的范围列保持加宽后的内容宽度固定在左边缘，
// 旁边树列取同样的固定宽度；输入查询期间该列单独显示。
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
		rootIdx = 1
	}
	widths := make([]int, len(cols))
	for i := range cols {
		widths[i] = navW
	}
	if rootIdx < len(widths) {
		widths[rootIdx] = rootW
	}

	// The leftmost columns give up their slot first when the fixed widths do
	// not all fit; the current column never gives up its slot.
	//
	// 固定宽度放不下时最左的列先让出位置，当前列永不相让。
	first, span := fitNavColumns(widths, firstNav, last, room)

	geoms := make([]mediaGeometry, 0, last-first+2)
	x := 1
	if searchScope {
		geoms = append(geoms, mediaGeometry{x: 1, width: catWidth, col: cols[0], nameWidths: pads[0]})
		x = 1 + catWidth + 1
	}
	for i := first; i <= last; i++ {
		geoms = append(geoms, mediaGeometry{x: x, width: widths[i], col: cols[i], nameWidths: pads[i]})
		x += widths[i] + 1
	}
	var preview *mediaGeometry
	if pcol != nil {
		previewWidth := room - span - 1
		if previewWidth >= previewMin {
			preview = &mediaGeometry{x: x, width: previewWidth, col: *pcol, nameWidths: ppad}
		}
	}
	return geoms, preview
}

// fitNavColumns decides how many navigation columns stay on screen at their
// fixed widths. It returns the index of the first kept column and the width
// the kept columns span including the gaps between them. The leftmost columns
// give up their slot first; the current column never gives up its slot and
// narrows only when the terminal cannot hold its fixed width.
//
// fitNavColumns 决定导航列按固定宽度留在屏上的列数：返回首列下标与这些列
// 连同列间隔占据的总宽度。最左的列先让出位置，当前列永不相让，
// 只有终端放不下固定宽度时才收窄。
func fitNavColumns(widths []int, firstNav, last, room int) (int, int) {
	if last < firstNav {
		return firstNav, 0
	}
	span := min(widths[last], room)
	first := last
	for first > firstNav {
		if span+1+widths[first-1] > room {
			break
		}
		span += 1 + widths[first-1]
		first--
	}
	return first, span
}

// renderColumns draws the tree columns: the current column at the right end,
// ancestors to its left dimmed, and a dimmed preview of the folder under the
// cursor further right. Every row is erased before its cells are drawn.
//
// renderColumns 绘制树列：当前列在导航列最右，祖先列居左并淡化，
// 光标所在文件夹的弱化预览列在其右。每行先擦除再绘制单元。
func (o *Media) renderColumns(w, listHeight int, set map[string]bool) string {
	geoms, preview := o.planColumns(w)
	if len(geoms) == 0 {
		// The search screen starts without levels; the rows still clear and the
		// divider of the nominal empty column still draws, so an empty screen
		// keeps the same structure as a filled one.
		//
		// 搜索屏初始没有层，行仍要清空，名义空列的分隔线仍要画出，
		// 空屏与有内容的屏保持同一结构。
		var buf strings.Builder
		for row := range listHeight {
			y := row + mediaListTop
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
	for i, geom := range geoms {
		if i == last && preview == nil {
			continue
		}
		gaps = append(gaps, geom.x+geom.width)
	}

	border := mediaBorderColor
	if accent := o.themeColor(); accent != "" {
		border = accent
	}
	var buf strings.Builder
	for row := range listHeight {
		y := row + mediaListTop
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", y)
		for i := range geoms {
			buf.WriteString(o.drawMediaRow(geoms[i], row, i != last, i == 0 || (o.pickMode && i == 1), set, listHeight))
		}
		if preview != nil {
			buf.WriteString(o.drawMediaRow(*preview, row, true, false, set, listHeight))
		}
		for _, x := range gaps {
			fmt.Fprintf(&buf, "\x1b[%d;%dH%s│\x1b[0m", y, x, border)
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
// cursor walks the tree.
//
// drawMediaRow 绘制列中的一个可见行。根列的行在左侧留出空白，
// 使白色框向左盖过图标：树屏是树根列，搜索范围列旁是选择器根列。
// 留白不随光标换列，光标在树里移动时行不平移。
func (o *Media) drawMediaRow(geom mediaGeometry, row int, dim, gutter bool, set map[string]bool, listHeight int) string {
	col := geom.col
	idx := mediaEntryRow(col, row, listHeight)
	if idx < 0 || idx >= len(col.entries) {
		return ""
	}
	line, style := o.entryLine(col, col.entries[idx], idx == col.cursor, set)
	if gutter {
		line.prefix = strings.Repeat(" ", leftColumnGutter) + line.prefix
	}
	return drawColumnCell(geom.x, geom.width, row+mediaListTop, line, style, idx == col.cursor, dim, geom.nameWidths)
}
