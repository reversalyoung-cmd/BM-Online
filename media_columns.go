package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mattn/go-runewidth"
)

// mediaGeometry describes where one tree column is drawn on screen.
//
// mediaGeometry 描述一个树列在屏幕上的绘制位置。
type mediaGeometry struct {
	x       int
	width   int
	col     mediaLevel
	namePad int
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
func (o *Media) columnContentWidth(col mediaLevel, pad int) int {
	width := 1
	for _, entry := range col.entries {
		line, _ := o.entryLine(entry, false, nil, pad)
		width = max(width, runewidth.StringWidth(line))
	}
	return width
}

// entryLine builds the row text and style of one entry. Marker widths are
// fixed, so the column width never depends on the selection state.
//
// entryLine 生成一个条目的行文本与样式。标记宽度固定，列宽与选中状态无关。
func (o *Media) entryLine(entry mediaEntry, isCursor bool, set map[string]bool, pad int) (string, string) {
	icon := o.iconFor(entry)
	name := entry.name
	if entry.kind == mediaEntrySong || entry.kind == mediaEntryLocalFile {
		name = displaySongName(name, o.nameDisplayMode, pad)
	}
	line := icon + " " + name
	style := "\x1b[0m"
	if isDirEntry(entry.kind) && entry.kind != mediaEntryAccount {
		line += " ›"
	}
	if o.entrySelected(entry, set) {
		style += "\x1b[32m"
	}
	if entry.kind == mediaEntryLoading {
		line = "  " + name
		style = "\x1b[0m\x1b[90m"
	}
	if isCursor {
		style += "\x1b[7m"
	}
	return line, style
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
// second result reports whether the entry previews anything.
//
// previewChildren 列出预览列为一个条目显示的行。第二个结果报告该条目是否有预览。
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
			entries = append(entries, mediaEntry{name: pl.name, kind: mediaEntryPlaylist, trackID: pl.id})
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
		entries := o.localEntries(entry.path)
		if len(entries) == 0 {
			return nil, false
		}
		return entries, true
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

// planColumns computes the geometry of the visible tree columns and of the
// preview column. Columns are drawn from the left edge with a fixed gap and
// grow to the right only until the current column reaches the middle of the
// screen. From then on the current column stays put and opening a deeper
// level collapses the leftmost column instead. The preview takes the slot the
// next navigation column would occupy.
//
// planColumns 计算可见树列与预览列的几何位置。列以固定间隔从左边缘向右画出，
// 仅生长到当前列抵达屏幕中部为止。此后当前列位置固定，进入更深层时折叠最左列。
// 预览列占据下一个导航列本应出现的位置。
func (o *Media) planColumns(w int) ([]mediaGeometry, *mediaGeometry) {
	cols := o.levels
	if len(cols) == 0 {
		return nil, nil
	}
	minWidth := GlobalConfig.App.MinColumnWidth
	pads := make([]int, len(cols))
	full := make([]int, len(cols))
	for i, col := range cols {
		pads[i] = nameDisplayPad(o.nameDisplayMode, levelFileNames(col.entries))
		full[i] = o.columnContentWidth(col, pads[i])
	}
	pcol := o.previewColumn()
	var pfull, ppad int
	if pcol != nil {
		ppad = nameDisplayPad(o.nameDisplayMode, levelFileNames(pcol.entries))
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

	placed := make([]int, 0, len(cols))
	widths := make(map[int]int)
	widths[last] = max(curWidth, 1)
	placed = append(placed, last)

	midRemain := mid - widths[last]
	if !onlyCurrent && last > 0 {
		i := last - 1
		widths[i] = full[i]
		placed = append(placed, i)
		midRemain -= full[i] + 1
	}
	for i := last - 2; i >= 0 && !onlyCurrent; i-- {
		if full[i] <= midRemain {
			widths[i] = full[i]
			placed = append(placed, i)
			midRemain -= full[i] + 1
		} else {
			break
		}
	}

	folded := len(placed) < len(cols)
	total := 0
	for _, i := range placed {
		total += widths[i] + 1
	}
	total--
	x := 1
	if folded {
		x = max(mid-total+1, 1)
	}
	geoms := make([]mediaGeometry, 0, len(placed))
	for _, i := range slices.Backward(placed) {

		geoms = append(geoms, mediaGeometry{x: x, width: widths[i], col: cols[i], namePad: pads[i]})
		x += widths[i] + 1
	}

	var preview *mediaGeometry
	if pcol != nil && len(geoms) > 0 {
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
			preview = &mediaGeometry{x: previewX, width: previewWidth, col: *pcol, namePad: ppad}
		}
	}
	return geoms, preview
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
	for i := range geoms {
		gaps = append(gaps, geoms[i].x+geoms[i].width)
	}

	var buf strings.Builder
	for row := range listHeight {
		y := row + mediaListTop
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", y)
		for i := range geoms {
			buf.WriteString(o.drawMediaRow(geoms[i], row, i != last, set, listHeight))
		}
		if preview != nil {
			buf.WriteString(o.drawMediaRow(*preview, row, true, set, listHeight))
		}
		for _, x := range gaps {
			fmt.Fprintf(&buf, "\x1b[%d;%dH%s│\x1b[0m", y, x, mediaBorderColor)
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

// drawMediaRow draws one visible row of a column.
//
// drawMediaRow 绘制列中的一个可见行。
func (o *Media) drawMediaRow(geom mediaGeometry, row int, dim bool, set map[string]bool, listHeight int) string {
	col := geom.col
	idx := mediaEntryRow(col, row, listHeight)
	if idx < 0 || idx >= len(col.entries) {
		return ""
	}
	line, style := o.entryLine(col.entries[idx], idx == col.cursor, set, geom.namePad)
	return drawColumnCell(geom.x, geom.width, row+mediaListTop, line, style, idx == col.cursor, dim)
}
