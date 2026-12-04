package main

import (
	"fmt"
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
// mode: the directory name or the song title above the artist and the album,
// the album name above its artist, the playlist name above its song count and
// the artist name above an empty line. Metadata is read asynchronously so
// drawing never stalls on audio files.
//
// coverCardText 返回封面卡片模式下一个条目的两行显示文本：目录名或歌名在上、
// 歌手与专辑在下；专辑名在上、歌手在下；歌单名在上、歌曲数在下；
// 歌手名在上、空行在下。元数据异步读取，绘制不阻塞。
func (o *Media) coverCardText(entry mediaEntry) (string, string) {
	switch entry.kind {
	case mediaEntryLoading:
		return entry.name, ""
	case mediaEntrySong:
		return o.app.coverCardSongText(entry.name, entry.track.path)
	case mediaEntryLocalFile:
		return o.app.coverCardSongText(entry.name, entry.path)
	case mediaEntryAlbum:
		return entry.name, entry.sub
	case mediaEntryArtist:
		return entry.name, ""
	case mediaEntryPlaylist:
		return entry.name, fmt.Sprintf(uiText("%d songs", "%d 首"), entry.count)
	}
	name := entry.name
	if entry.isLink {
		name += "@"
	}
	return name + "/", ""
}

// coverCardItemWidth returns the display width one cover card entry takes: the
// cover, the text gutter and the wider of its two text lines, never below the
// configured card text width. A long name keeps its room and a short one never
// narrows the card below the setting.
//
// coverCardItemWidth 返回一个封面卡片条目占用的显示宽度：封面加文本间隙加
// 两行文本中较宽的一行，不小于配置的卡片文本宽度。长名字保留它的位置，
// 短名字不会把卡片压到配置值以下。
func (o *Media) coverCardItemWidth(entry mediaEntry, cellW, cellH int) int {
	coverW := coverCardCellWidth(cellW, cellH)
	textW := o.coverCardTextWidth(entry)
	textW = max(textW, GlobalConfig.App.CardTextWidth)
	return coverW + 4 + textW
}

// coverCardTextWidth measures the two text lines of one card without asking for
// a tag read: an online row carries its own title, artists and album, a local
// row measures by its file name, and every other row has its text at hand. One
// frame therefore never bursts a tag read per row, and a landed tag read only
// refines the width by a few cells.
//
// coverCardTextWidth 测量一个卡片的两行文本，不触发标签读取：在线行自带歌名、
// 歌手与专辑，本地行按文件名测量，其余行的文本本来就在手边。
// 一帧因此不会为每行触发一次标签读取，标签落地后宽度只变化几个字符。
func (o *Media) coverCardTextWidth(entry mediaEntry) int {
	switch entry.kind {
	case mediaEntrySong:
		sub := entry.track.artists
		if entry.track.album != "" {
			if sub != "" {
				sub += " - "
			}
			sub += entry.track.album
		}
		return max(cellWidth(entry.track.title), cellWidth(sub))
	case mediaEntryLocalFile:
		return cellWidth(entry.name)
	}
	line1, line2 := o.coverCardText(entry)
	return max(cellWidth(line1), cellWidth(line2))
}

// coverCardColumnWidth returns the display width one column needs for its
// cover card rows: the widest card of the column.
//
// coverCardColumnWidth 返回一列封面卡片行所需的显示宽度：该列最宽的卡片。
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
// the given column: the cover starts on the first text row, so the top card
// never rises above the list and covers the rows above it. rowShift moves
// the card down when a separator line takes rows above it. The dim variant
// darkens cover and text for the ancestor and preview columns. An online row
// draws its cover by cover key and a song row without a cached cover asks for
// the download, so rendering alone still fills the blank slot.
//
// drawCoverCardEntry 把一个列条目绘制为列内三行封面卡片：封面与第一行
// 文本同高起始，最上面的卡片不会越过列表区盖住上方内容。分隔线占行时
// rowShift 把卡片下移。暗化版本为祖先列与预览列调暗封面与文本。在线行按封面键
// 取封面，封面未缓存的歌曲行顺带请求下载，渲染本身也填补空白槽位。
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

	marked := o.rowMarked(col, entry, set)
	playing := o.searchPlayingRow(entry)
	style := "\x1b[0m"
	if playing {
		style = "\x1b[31m"
	}
	if marked && !o.editMode && !playing {
		style += "\x1b[32m"
	}
	prefix := "  "
	switch {
	case marked:
		prefix = "✓ "
	case entry.kind == mediaEntryLocalDir:
		prefix = "▸ "
	}
	if entry.kind == mediaEntryLoading {
		prefix = "  "
		style = "\x1b[0m\x1b[90m"
	}
	if entryIdx == col.cursor {
		if dim {
			style += dimCursorFg + "\x1b[7m"
		} else {
			if accent := o.themeColor(); accent != "" {
				style += accent
			}
			style += "\x1b[7m"
		}
	} else if dim {
		style += "\x1b[2m"
	}
	if marked && o.editMode {
		style += editMarkColor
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
	for row := canvasY; row < canvasY+4; row++ {
		fmt.Fprintf(buf, "\x1b[%d;%dH%s", row, textX, fill)
	}
	var card coverCard
	switch {
	case entry.coverKey != "":
		card = o.app.coverCardByKeyAsync(entry.coverKey, cellW, cellH, dim, true, false)
		if card.seq == "" && entry.coverURL != "" {
			o.app.requestCoverByKey(entry.coverKey, entry.coverURL, coverPriUpcoming)
		}
	case entry.path != "":
		card = o.app.coverCardAsync(entry.path, cellW, cellH, dim, true, o.sortMode)
	}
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
	clearTop, clearHeight := listTop, listHeight
	if listHeight > 3 {
		listTop++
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

	lastSpill := 0
	if preview == nil {
		lastSpill = max(w-1-geoms[last].x-geoms[last].width, 0)
	}
	previewSpill := 0
	if preview != nil {
		previewSpill = max(w-1-preview.x-preview.width, 0)
	}

	var buf strings.Builder
	for row := range clearHeight {
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", row+clearTop)
	}
	for i, geom := range geoms {
		if i == last {
			geom.width += lastSpill
		}
		o.drawCoverCardColumn(&buf, geom, i != last, topPad, cellW, cellH, listTop, listHeight, w, geoms, preview, set)
	}
	if preview != nil {
		previewGeom := *preview
		previewGeom.width += previewSpill
		previewSep := coverCardSeparatorIndex(previewGeom.col)
		for idx := previewGeom.col.offset; idx < len(previewGeom.col.entries); idx++ {
			if idx == previewSep {
				continue
			}
			row, shift := coverCardEntryRow(idx, previewGeom.col.offset, previewSep)
			y := listTop + row*3 + shift + topPad
			if y+2 > listTop+listHeight {
				break
			}
			o.drawCoverCardEntry(&buf, previewGeom, row, shift, topPad, idx, listTop, true, set, cellW, cellH)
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

// coverKeysInRange returns the cover keys of one column row range.
//
// coverKeysInRange 返回一列行范围内的条目封面键。
func coverKeysInRange(col mediaLevel, from, to int) []string {
	count := len(col.entries)
	from = max(from, 0)
	to = min(to, count)
	if to < from {
		return nil
	}
	keys := make([]string, 0, to-from)
	for i := from; i < to; i++ {
		if col.entries[i].coverKey == "" {
			continue
		}
		keys = append(keys, col.entries[i].coverKey)
	}
	return keys
}

// renderCardColumns draws the media page in the cover card mode: the search
// scope column and the tree root column keep text rows, every other column
// draws three-row cover cards and the preview column shows the children of
// the cursor row as dimmed cards. An ancestor column dims and the current one
// stays active. The name display key switches between these cards and the
// plain text rows.
//
// renderCardColumns 以封面卡片模式绘制媒体库页面：搜索范围列与树根列
// 保持文本行，其余列绘制三行封面卡片，预览列把光标行的子行画成暗化卡片。
// 祖先列暗化，当前列正常。名称显示键在卡片与文本行之间切换。
func (o *Media) renderCardColumns(w, listTop, listHeight int, set map[string]bool) string {
	geoms, preview := o.planColumns(w)
	if len(geoms) == 0 {
		return ""
	}
	clearTop, clearHeight := listTop, listHeight
	if listHeight > 3 {
		listTop++
	}
	last := len(geoms) - 1
	cardItems := listHeight / 3
	for i := range geoms {
		if i == last {
			continue
		}
		col := &geoms[i].col
		if col.isSearch || geoms[i].root {
			col.offset = ancestorMediaOffset(*col, listHeight)
			continue
		}
		if col.cursor >= 0 {
			if col.cursor < col.offset {
				col.offset = col.cursor
			}
			if col.cursor >= col.offset+cardItems {
				col.offset = col.cursor - cardItems + 1
			}
		}
		col.offset = max(0, min(col.offset, max(len(col.entries)-cardItems, 0)))
	}
	topPad := coverCardTopPad(listHeight)
	cellW, cellH := terminalCellSize()

	border := mediaBorderColor
	if accent := o.themeColor(); accent != "" {
		border = accent
	}
	gaps := make([]int, 0, len(geoms))
	for i, geom := range geoms {
		if i == last && preview == nil {
			continue
		}
		gaps = append(gaps, geom.x+geom.width)
	}

	var buf strings.Builder
	for row := range clearHeight {
		y := row + clearTop
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", y)
		for _, x := range gaps {
			fmt.Fprintf(&buf, "\x1b[%d;%dH%s│\x1b[0m", y, x, border)
		}
	}
	spills := make([]int, len(geoms))
	if preview == nil {
		spills[last] = max(w-1-geoms[last].x-geoms[last].width, 0)
	}
	previewSpill := 0
	if preview != nil {
		previewSpill = max(w-1-preview.x-preview.width, 0)
	}
	for i, geom := range geoms {
		if geom.col.isSearch || geom.root {
			for row := range listHeight {
				buf.WriteString(o.drawMediaRow(geom, row, listTop, i != last, true, set, listHeight, spills[i]))
			}
			continue
		}
		geom.width += spills[i]
		o.drawCardColumn(&buf, geom, i != last, topPad, cellW, cellH, listTop, listHeight, set)
	}
	if preview != nil {
		previewGeom := *preview
		previewGeom.width += previewSpill
		o.drawCardColumn(&buf, previewGeom, true, topPad, cellW, cellH, listTop, listHeight, set)
	}
	cur := geoms[last].col
	keys := coverKeysInRange(cur, max(cur.offset-cardItems, 0), cur.offset+cardItems*2)
	if preview != nil {
		keys = append(keys, coverKeysInRange(preview.col, max(preview.col.offset, 0), preview.col.offset+cardItems)...)
	}
	if len(keys) > 0 {
		o.app.prefetchCoverCardsByKey(keys, cellW, cellH, true)
	}
	return buf.String()
}

// drawCardColumn draws one column of the media page as three-row
// cover cards: every entry takes one card row from the top of the listing
// area down. The preview column draws its children dimmed through it.
//
// drawCardColumn 把媒体库页面的一个列绘制为三行封面卡片：每个条目从
// 列表区顶部起占一个卡片行。预览列的子行经它画成暗化卡片。
func (o *Media) drawCardColumn(buf *strings.Builder, geom mediaGeometry, dim bool, topPad, cellW, cellH, listTop, listHeight int, set map[string]bool) {
	col := geom.col
	for idx := col.offset; idx < len(col.entries); idx++ {
		row := idx - col.offset
		y := listTop + row*3 + topPad
		if y+2 > listTop+listHeight {
			break
		}
		o.drawCoverCardEntry(buf, geom, row, 0, topPad, idx, listTop, dim, set, cellW, cellH)
	}
}
