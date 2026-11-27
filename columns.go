package main

import (
	"fmt"
	"strings"

	"github.com/mattn/go-runewidth"
)

// truncateWithEllipsis shortens text to the given display width and marks the
// cut with an ellipsis at the tail.
//
// truncateWithEllipsis 将文本截断到指定显示宽度，并在尾部以省略号标记截断。
func truncateWithEllipsis(text string, width int) string {
	if width <= 0 {
		return ""
	}
	return truncateToWidthFromStart(text, width)
}

// cursorRowPad is the number of columns the cursor row extends past the name
// on the right. It matches the icon column on the left, so the highlight stays
// symmetric around every name and looks the same on selected and unselected
// rows.
//
// cursorRowPad 是光标行在歌名右侧延伸的列数，与左侧图标列等宽，
// 使高亮围绕每个名字保持对称，选中与未选中的行观感一致。
const cursorRowPad = 2

// drawColumnCell draws one cell inside a column, padding it with spaces so no
// stale content survives without touching neighbouring columns. The entry name
// is cut to the same width as anywhere else and the cursor highlight extends
// cursorRowPad columns past the name, capped at the column width.
//
// drawColumnCell 绘制列内单元，用空格补齐避免残留旧内容且不碰相邻列。
// 条目名与其他地方截断到同一宽度，光标高亮在名字右侧延伸 cursorRowPad 列，
// 不超过列宽。
func drawColumnCell(x, width, y int, line, style string, isCursor, dim bool) string {
	line = truncateWithEllipsis(line, width)
	if isCursor {
		line += strings.Repeat(" ", min(cursorRowPad, width-runewidth.StringWidth(line)))
	}
	if dim {
		style += "\x1b[2m"
	}
	pad := max(width-runewidth.StringWidth(line), 0)
	return fmt.Sprintf("\x1b[%d;%dH%s%s\x1b[0m%s", y, x, style, line, strings.Repeat(" ", pad))
}

// drawListScrollbar draws a list scrollbar in the rightmost column: the thumb
// marks the visible part and the column stays blank when the whole list fits
// on screen. The playlist and the media tree share one rendering.
//
// drawListScrollbar 在最右列画列表滚动条：滑块标出可见部分，列表一屏放得下时
// 该列留空。播放列表与媒体库树共用同一套渲染。
func drawListScrollbar(w, startRow, listHeight, total, offset int) string {
	thumbSize := 0
	thumbStart := 0
	if total > listHeight {
		thumbSize = max(listHeight*listHeight/total, 1)
		scrollRange := total - listHeight
		thumbRange := listHeight - thumbSize
		if scrollRange > 0 {
			thumbStart = offset * thumbRange / scrollRange
		}
	}
	var buf strings.Builder
	for i := range listHeight {
		cell := "│"
		if total <= listHeight {
			cell = " "
		} else if i >= thumbStart && i < thumbStart+thumbSize {
			cell = "┃"
		}
		fmt.Fprintf(&buf, "\x1b[%d;%dH%s", i+startRow, w, cell)
	}
	return buf.String()
}
