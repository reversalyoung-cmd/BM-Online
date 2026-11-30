package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// cardMode reports whether the offline library draws cover cards: the cover
// card name display mode outside terminal multiplexers.
//
// cardMode 报告离线媒体库是否绘制封面卡片：终端复用器之外的封面卡片显示模式。
func (o *Media) cardMode() bool {
	return o.coverCards() && nameDisplayEffective(o.nameDisplayMode, true) == nameDisplayCoverCard
}

// coverCardText returns the two display lines of one entry in the cover card
// mode: the directory name or the song title above the artist and the album.
// Metadata is read asynchronously so drawing never stalls on audio files.
//
// coverCardText 返回封面卡片模式下一个条目的两行显示文本：目录名或歌名在上，
// 歌手与专辑在下。元数据异步读取，绘制不阻塞。
func (o *Media) coverCardText(entry mediaEntry) (string, string) {
	if isDirEntry(entry.kind) {
		name := entry.name
		if entry.isLink {
			name += "@"
		}
		return name + "/", ""
	}
	title, artist, album := o.app.songMetadataAsync(entry.path)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(entry.path), filepath.Ext(entry.path))
	}
	if _, fileTitle, _, ok := songNameParts(entry.name); ok && cellWidth(fileTitle) > cellWidth(title) {
		title = fileTitle
	}
	sub := artist
	if album != "" {
		if sub != "" {
			sub += " - "
		}
		sub += album
	}
	return title, sub
}

// coverCardItemWidth measures the display width one cover card entry needs.
//
// coverCardItemWidth 测量一个封面卡片条目所需的显示宽度。
func (o *Media) coverCardItemWidth(entry mediaEntry, cellW, cellH int) int {
	coverW := coverCardCellWidth(cellW, cellH)
	line1, line2 := o.coverCardText(entry)
	return coverW + 4 + max(cellWidth(line1), cellWidth(line2))
}

// coverCardColumnWidth measures the display width one column needs for its
// cover card rows from the actual display lines. Metadata is read
// asynchronously so measuring never stalls and the width refines as the
// background reads land.
//
// coverCardColumnWidth 按实际显示文本测量一列封面卡片行所需的宽度。
// 元数据异步读取，测量不阻塞，宽度随后台读取完成而精确。
func (o *Media) coverCardColumnWidth(col mediaLevel, cellW, cellH int) int {
	width := 1
	for _, entry := range col.entries {
		if entry.kind == mediaEntrySeparator {
			continue
		}
		width = max(width, o.coverCardItemWidth(entry, cellW, cellH))
	}
	return width
}

// drawCoverCardEntry draws one column entry as a three-row cover card inside
// the given column: the cover sits left and spans two thirds of a row beyond
// the two text rows so consecutive covers keep a small gap. rowShift moves
// the card down when a separator line takes rows above it. The dim variant
// darkens cover and text for the ancestor and preview columns.
//
// drawCoverCardEntry 把一个列条目绘制为列内三行封面卡片：封面居左并比
// 两行文本高出三分之二行，上下封面之间保留小间隙。分隔线占行时 rowShift
// 把卡片下移。暗化版本为祖先列与预览列调暗封面与文本。
func (o *Media) drawCoverCardEntry(buf *strings.Builder, geom mediaGeometry, itemRow, rowShift, topPad, entryIdx, listTop int, dim bool, set map[string]bool, cellW, cellH int) {
	col := geom.col
	y := listTop + itemRow*3 + rowShift + topPad
	canvasY := y - 1
	if entryIdx < 0 || entryIdx >= len(col.entries) || col.entries[entryIdx].kind == mediaEntrySeparator {
		for row := range 3 {
			fmt.Fprintf(buf, "\x1b[%d;%dH%s", y+row, geom.x, strings.Repeat(" ", geom.width))
		}
		return
	}
	entry := col.entries[entryIdx]
	line1, line2 := o.coverCardText(entry)

	style := "\x1b[0m"
	prefix := "  "
	selected := false
	switch entry.kind {
	case mediaEntryLocalDir:
		selected = o.selectionCache()[entry.path]
	case mediaEntryLocalFile, mediaEntrySong:
		selected = set[entry.path]
	}
	switch {
	case selected:
		prefix = "✓ "
		style += "\x1b[32m"
	case entry.kind == mediaEntryLocalDir:
		prefix = "▸ "
	}
	if entryIdx == col.cursor {
		if dim {
			style += dimCursorFg + "\x1b[7m"
		} else {
			style += "\x1b[7m"
		}
	} else if dim {
		style += "\x1b[2m"
	}

	coverW := coverCardCellWidth(cellW, cellH)
	textX := geom.x + coverW + 1
	textW := max(geom.width-coverW-2, 0)
	l1 := truncateWithEllipsis(prefix+line1, textW)
	l2 := truncateWithEllipsis(strings.Repeat(" ", cellWidth(prefix))+line2, textW)
	if entryIdx == col.cursor {
		hlW := min(max(cellWidth(l1), cellWidth(l2))+cursorRowPad, textW)
		l1 += strings.Repeat(" ", max(hlW-cellWidth(l1), 0))
		l2 += strings.Repeat(" ", max(hlW-cellWidth(l2), 0))
	}
	fill := strings.Repeat(" ", max(geom.width-coverW-1, 0))
	for row := range 4 {
		fmt.Fprintf(buf, "\x1b[%d;%dH%s", canvasY+row, textX, fill)
	}
	card := o.app.coverCardAsync(entry.path, cellW, cellH, dim, true, o.sortMode)
	if card.seq != "" {
		fmt.Fprintf(buf, "\x1b[%d;%dH%s", canvasY, geom.x, card.seq)
	}
	fmt.Fprintf(buf, "\x1b[%d;%dH%s%s\x1b[0m", y, textX, style, l1)
	fmt.Fprintf(buf, "\x1b[%d;%dH%s%s\x1b[0m", y+1, textX, style, l2)
}

// coverCardSeparatorIndex returns the entry index of the separator row of a
// level, or -1 when it has none.
//
// coverCardSeparatorIndex 返回一层分隔行的条目下标，没有则返回 -1。
func coverCardSeparatorIndex(col mediaLevel) int {
	for i, entry := range col.entries {
		if entry.kind == mediaEntrySeparator {
			return i
		}
	}
	return -1
}

// coverCardItemIndex maps one entry index to the flat card item index the
// rows are numbered by: the separator entry is a line, not a card slot.
//
// coverCardItemIndex 把条目下标映射为卡片行号所依据的平铺条目下标：
// 分隔条目是一条线，不占卡片槽位。
func coverCardItemIndex(entryIdx, sepIdx int) int {
	if sepIdx >= 0 && entryIdx > sepIdx {
		return entryIdx - 1
	}
	return entryIdx
}

// coverCardEntryRow maps one entry index to its card row and shift: rows below
// the separator keep the two rows the separator line takes at the boundary,
// matching the flat item layout of the original BM library.
//
// coverCardEntryRow 把条目下标映射为卡片行号与行偏移：分隔线之下的条目
// 保留分隔线在边界处占用的两行，与原版 BM 媒体库的平铺条目布局一致。
func coverCardEntryRow(entryIdx, offset, sepIdx int) (int, int) {
	offsetItems := coverCardItemIndex(offset, sepIdx)
	if sepIdx >= 0 && offset > sepIdx {
		offsetItems = offset - 1
	}
	row := coverCardItemIndex(entryIdx, sepIdx) - offsetItems
	shift := 0
	if sepIdx >= 0 && entryIdx > sepIdx {
		shift = 2
	}
	return row, shift
}

// coverCardSeparatorRow maps the separator entry to its line row.
//
// coverCardSeparatorRow 把分隔条目映射为其横线所在行。
func coverCardSeparatorRow(offset, sepIdx int) int {
	offsetItems := offset
	if sepIdx >= 0 && offset > sepIdx {
		offsetItems = offset - 1
	}
	return sepIdx - offsetItems
}

// renderCoverCardColumns draws the offline library with three-row cover cards:
// the ancestor columns dimmed, the current column active and the preview
// dimmed to its right.
//
// renderCoverCardColumns 用三行封面卡片绘制离线媒体库：祖先列暗化，
// 当前列正常，预览列在其右侧暗化。
func (o *Media) renderCoverCardColumns(w, listTop, listHeight int, set map[string]bool) string {
	geoms, preview := o.planColumnsOffline(w)
	if len(geoms) == 0 {
		return ""
	}
	last := len(geoms) - 1
	visibleItems := listHeight / 3
	for i := range geoms {
		if i != last {
			col := &geoms[i].col
			if col.cursor >= 0 {
				if col.cursor < col.offset {
					col.offset = col.cursor
				}
				if col.cursor >= col.offset+visibleItems {
					col.offset = col.cursor - visibleItems + 1
				}
			}
			col.offset = max(0, min(col.offset, max(len(col.entries)-visibleItems, 0)))
		}
	}
	topPad := coverCardTopPad(listHeight)
	cellW, cellH := terminalCellSize()

	var buf strings.Builder
	for row := range listHeight {
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", row+listTop)
	}
	for i, geom := range geoms {
		o.drawCoverCardColumn(&buf, geom, i != last, topPad, cellW, cellH, listTop, listHeight, w, geoms, preview, set)
	}
	if preview != nil {
		previewSep := coverCardSeparatorIndex(preview.col)
		for idx := preview.col.offset; idx < len(preview.col.entries); idx++ {
			if idx == previewSep {
				continue
			}
			row, shift := coverCardEntryRow(idx, preview.col.offset, previewSep)
			y := listTop + row*3 + shift + topPad
			if y+2 > listTop+listHeight {
				break
			}
			o.drawCoverCardEntry(&buf, *preview, row, shift, topPad, idx, listTop, true, set, cellW, cellH)
		}
	}
	cur := geoms[last].col
	paths := coverCardPathsInRange(cur, max(cur.offset-visibleItems, 0), cur.offset)
	paths = append(paths, coverCardPathsInRange(cur, cur.offset+visibleItems, cur.offset+visibleItems*2)...)
	o.app.prefetchCoverCards(paths, cellW, cellH, true, o.sortMode)
	return buf.String()
}

// coverCardPathsInRange returns the entry paths of one column row range.
//
// coverCardPathsInRange 返回一列行范围内的条目路径。
func coverCardPathsInRange(col mediaLevel, from, to int) []string {
	count := len(col.entries)
	from = max(from, 0)
	to = min(to, count)
	if to < from {
		return nil
	}
	paths := make([]string, 0, to-from)
	for i := from; i < to; i++ {
		if col.entries[i].kind == mediaEntrySeparator {
			continue
		}
		paths = append(paths, col.entries[i].path)
	}
	return paths
}

// drawCoverCardColumn draws one column of cover cards. A library search column
// keeps the folder cards above the separator line and the song cards below it;
// song cards and the separator grow to songEdge so they are cut only where a
// neighbour actually draws.
//
// drawCoverCardColumn 绘制一列封面卡片。媒体库搜索列保持文件夹卡片在分隔线上方、
// 歌曲卡片在下方；歌曲卡片与分隔线延伸到 songEdge，仅在相邻列实际绘制处才截断。
func (o *Media) drawCoverCardColumn(buf *strings.Builder, geom mediaGeometry, dim bool, topPad, cellW, cellH, listTop, listHeight, w int, geoms []mediaGeometry, preview *mediaGeometry, set map[string]bool) {
	col := geom.col
	count := len(col.entries)
	sepIdx := coverCardSeparatorIndex(col)
	hasSep := sepIdx >= 0
	songEdge := w - 1
	if hasSep {
		for j := range geoms {
			if geoms[j].x > geom.x {
				songEdge = min(songEdge, geoms[j].x-1)
			}
		}
		if preview != nil && geom.x < preview.x {
			songEdge = min(songEdge, preview.x-1)
		}
	}
	for idx := col.offset; idx < count; idx++ {
		if idx == sepIdx {
			continue
		}
		row, shift := coverCardEntryRow(idx, col.offset, sepIdx)
		y := listTop + row*3 + shift + topPad
		if y+2 > listTop+listHeight {
			break
		}
		cardGeom := geom
		if hasSep {
			if idx > sepIdx {
				cardGeom.width = max(songEdge-geom.x+1, 1)
			} else {
				cardGeom.width = o.searchFolderWidth(col, geom.nameWidths)
			}
		}
		o.drawCoverCardEntry(buf, cardGeom, row, shift, topPad, idx, listTop, dim, set, cellW, cellH)
	}
	if hasSep {
		sepY := listTop + coverCardSeparatorRow(col.offset, sepIdx)*3 + topPad
		if sepY >= listTop && sepY < listTop+listHeight {
			sepStyle := "\x1b[90m"
			if dim {
				sepStyle += "\x1b[2m"
			}
			fmt.Fprintf(buf, "\x1b[%d;%dH%s%s\x1b[0m", sepY, geom.x, sepStyle, strings.Repeat("─", max(songEdge-geom.x+1, 1)))
		}
	}
}
