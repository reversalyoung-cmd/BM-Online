package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mattn/go-runewidth"
)

// onlineGeometry describes where one tree column is drawn on screen.
//
// onlineGeometry 描述一个树列在屏幕上的绘制位置。
type onlineGeometry struct {
	x       int
	width   int
	col     onlineLevel
	namePad int
}

// songEntries converts playlist tracks into song rows.
//
// songEntries 把歌单曲目转成歌曲行。
func songEntries(pl idxPlaylist) []onlineEntry {
	entries := make([]onlineEntry, 0, len(pl.tracks))
	for _, track := range pl.tracks {
		entries = append(entries, onlineEntry{name: track.display(), kind: onlineEntrySong, trackID: track.id, track: track})
	}
	return entries
}

// columnContentWidth measures the display width a column needs to show all of
// its entry names without cutting any of them.
//
// columnContentWidth 测量列完整显示所有条目名所需的显示宽度，不截断任何名字。
func (o *Online) columnContentWidth(col onlineLevel) int {
	width := 1
	for _, entry := range col.entries {
		line, _ := o.entryLine(entry, false, nil)
		width = max(width, runewidth.StringWidth(line))
	}
	return width
}

// entryLine builds the row text and style of one entry. Marker widths are
// fixed, so the column width never depends on the selection state.
//
// entryLine 生成一个条目的行文本与样式。标记宽度固定，列宽与选中状态无关。
func (o *Online) entryLine(entry onlineEntry, isCursor bool, set map[string]bool) (string, string) {
	icon := o.iconFor(entry)
	line := icon + " " + entry.name
	style := "\x1b[0m"
	selected := false
	switch entry.kind {
	case onlineEntrySong:
		selected = set != nil && o.trackInPlaylist(entry.track, set)
	case onlineEntryPlaylist:
		selected = set != nil && o.index.AnyTrackIn(entry.trackID, set)
	}
	if entry.kind == onlineEntryPlaylist || entry.kind == onlineEntryFolder {
		line += "/"
	}
	if selected {
		style += "\x1b[32m"
	}
	if entry.kind == onlineEntryLoading {
		line = "  " + entry.name
		style = "\x1b[0m\x1b[90m"
	}
	if isCursor {
		style += "\x1b[7m"
	}
	return line, style
}

// iconFor returns the type icon of an entry. Every icon has display width one,
// so columns stay aligned whatever mix of entries a level holds.
//
// iconFor 返回条目的类型图标。每个图标显示宽度为 1，任何条目组合下列都对齐。
func (o *Online) iconFor(entry onlineEntry) string {
	switch entry.kind {
	case onlineEntrySong:
		return "♫"
	case onlineEntryPlaylist:
		switch {
		case entry.name == "我喜欢的音乐":
			return "❤"
		case entry.trackID == dailyPlaylistID:
			return "☀"
		case GlobalConfig.Online.RadarPlaylistID != 0 && entry.trackID == GlobalConfig.Online.RadarPlaylistID:
			return "⚑"
		default:
			return "☰"
		}
	case onlineEntryFolder:
		return "✦"
	case onlineEntryLocal:
		return "⌂"
	case onlineEntryAccount:
		if strings.HasPrefix(entry.name, "退出登录") {
			return "✕"
		}
		return "✉"
	}
	return "▸"
}

// previewChildren lists the rows a preview column shows for an entry. The
// second result reports whether the entry previews anything.
//
// previewChildren 列出预览列为一个条目显示的行。第二个结果报告该条目是否有预览。
func (o *Online) previewChildren(entry onlineEntry) ([]onlineEntry, bool) {
	switch entry.kind {
	case onlineEntryFolder:
		playlists := o.index.PlaylistList()
		if len(playlists) == 0 {
			return nil, false
		}
		likedID := int64(0)
		if liked := o.index.LikedPlaylist(); liked != nil {
			likedID = liked.id
		}
		entries := make([]onlineEntry, 0, len(playlists))
		for _, pl := range playlists {
			if pl.id == likedID {
				continue
			}
			entries = append(entries, onlineEntry{name: pl.name, kind: onlineEntryPlaylist, trackID: pl.id})
		}
		return entries, true
	case onlineEntryPlaylist:
		pl := o.index.Playlist(entry.trackID)
		if pl == nil || !pl.loaded {
			if o.index.FetchFailed(entry.trackID) {
				return nil, false
			}
			return []onlineEntry{{name: "加载中...", kind: onlineEntryLoading}}, true
		}
		return songEntries(*pl), true
	}
	return nil, false
}

// previewColumn returns the preview of the folder under the cursor, or nil
// when the cursor is not on a folder. The preview lists one level only and
// keeps the cursor out of it.
//
// previewColumn 返回光标所在文件夹的预览，光标不在文件夹上时返回 nil。
// 预览只列出一层内容，光标不会进入预览列。
func (o *Online) previewColumn() *onlineLevel {
	entry, ok := o.cursorEntry()
	if !ok {
		return nil
	}
	children, ok := o.previewChildren(entry)
	if !ok {
		return nil
	}
	return &onlineLevel{title: entry.name, entries: children, cursor: -1, offset: 0}
}

// ancestorOffset recenters an ancestor column on its remembered cursor entry.
//
// ancestorOffset 将祖先列重新居中到其记忆的光标条目。
func ancestorOnlineOffset(col onlineLevel, listHeight int) int {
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
func (o *Online) planColumns(w int) ([]onlineGeometry, *onlineGeometry) {
	cols := o.levels
	if len(cols) == 0 {
		return nil, nil
	}
	minWidth := GlobalConfig.App.MinColumnWidth
	full := make([]int, len(cols))
	for i, col := range cols {
		full[i] = o.columnContentWidth(col)
	}
	pcol := o.previewColumn()
	var pfull int
	if pcol != nil {
		pfull = o.columnContentWidth(*pcol)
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
	geoms := make([]onlineGeometry, 0, len(placed))
	for _, i := range slices.Backward(placed) {
		geoms = append(geoms, onlineGeometry{x: x, width: widths[i], col: cols[i]})
		x += widths[i] + 1
	}

	var preview *onlineGeometry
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
			preview = &onlineGeometry{x: previewX, width: previewWidth, col: *pcol}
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
func (o *Online) renderColumns(w, listHeight int, set map[string]bool) string {
	geoms, preview := o.planColumns(w)
	if len(geoms) == 0 {
		return ""
	}
	last := len(geoms) - 1
	for i := range geoms {
		if i != last {
			geoms[i].col.offset = ancestorOnlineOffset(geoms[i].col, listHeight)
		}
	}

	var buf strings.Builder
	for row := range listHeight {
		y := row + 3
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", y)
		for i := range geoms {
			buf.WriteString(o.drawOnlineRow(geoms[i], row, i != last, set))
		}
		if preview != nil {
			buf.WriteString(o.drawOnlineRow(*preview, row, true, set))
		}
	}
	return buf.String()
}

// drawOnlineRow draws one visible row of a column.
//
// drawOnlineRow 绘制列中的一个可见行。
func (o *Online) drawOnlineRow(geom onlineGeometry, row int, dim bool, set map[string]bool) string {
	col := geom.col
	idx := col.offset + row
	if idx < 0 || idx >= len(col.entries) {
		return ""
	}
	line, style := o.entryLine(col.entries[idx], idx == col.cursor, set)
	return drawColumnCell(geom.x, geom.width, row+3, line, style, idx == col.cursor, dim)
}
