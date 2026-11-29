package main

import (
	"fmt"
	"strings"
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

// rowText is the display text of one list row before layout. The aligned name
// display modes split the song name into first and second; every other mode
// keeps the whole line in first and leaves aligned unset.
//
// rowText 是一行列表显示文本布局前的结构。对齐显示模式把歌曲名拆成 first 与
// second；其他模式整行放 first，aligned 留空。
type rowText struct {
	prefix  string
	first   string
	second  string
	aligned bool
}

// rowDisplayWidth measures the display width one row needs without any
// cutting. Aligned rows measure the padded first field plus the separator and
// the second field.
//
// rowDisplayWidth 测量一行不截断所需的显示宽度。对齐行按填充后的第一字段加
// 分隔符加第二字段测量。
func rowDisplayWidth(row rowText, widths nameWidths) int {
	if row.aligned {
		return cellWidth(row.prefix) + widths.first + 3 + cellWidth(row.second)
	}
	return cellWidth(row.prefix + row.first)
}

// alignMinColumns is the smallest column width where the aligned name display
// keeps its two-field layout. Narrower columns fall back to whole-line
// drawing so the fields do not collapse into ellipses.
//
// alignMinColumns 是对齐显示保持双字段布局的最小列宽。更窄的列回退到整行
// 绘制，避免字段塌成省略号。
const alignMinColumns = 10

// drawAlignedColumnCell draws one aligned row: the first field fills the space
// before the fixed separator column and the second field fills the rest of the
// column, both cut with a tail ellipsis. The separator is placed by cursor
// escape so unusual glyph widths in a name can never move it.
//
// drawAlignedColumnCell 绘制一行对齐内容：第一字段占固定分隔符列之前的空间，
// 第二字段占列内剩余空间，两者都以尾部省略号截断。分隔符用光标转义定位，
// 名称字形宽度异常也不会移动它。
func drawAlignedColumnCell(x, width, y int, row rowText, style string, isCursor bool, widths nameWidths) string {
	prefixW := cellWidth(row.prefix)
	sepCol := alignSeparatorCol(widths, prefixW, width)
	head := row.prefix + truncateWithEllipsis(row.first, sepCol-prefixW-1)
	if budget := max(sepCol-1, 0); cellWidth(head) > budget {
		head = truncateToWidthFromStart(head, budget)
	}
	tail := truncateWithEllipsis(row.second, width-sepCol-2)
	if budget := max(width-sepCol-2, 0); cellWidth(tail) > budget {
		tail = truncateToWidthFromStart(tail, budget)
	}
	var buf strings.Builder
	fmt.Fprintf(&buf, "\x1b[%d;%dH%s%s", y, x, style, head)
	if gap := sepCol - cellWidth(head); gap > 0 {
		buf.WriteString(strings.Repeat(" ", gap))
	}
	fmt.Fprintf(&buf, "\x1b[%d;%dH- %s", y, x+sepCol, tail)
	used := sepCol + 2 + cellWidth(tail)
	end := width
	if isCursor {
		end = min(width, used+cursorRowPad)
	}
	buf.WriteString(strings.Repeat(" ", max(end-used, 0)))
	buf.WriteString("\x1b[0m")
	buf.WriteString(strings.Repeat(" ", max(width-end, 0)))
	return buf.String()
}

// drawColumnCell draws one cell inside a column, padding it with spaces so no
// stale content survives without touching neighbouring columns. Aligned rows
// draw the separator at the fixed column and cut both name fields with a tail
// ellipsis that never touches the separator; other rows keep whole-line
// drawing. The cursor highlight extends cursorRowPad columns past the name,
// capped at the column width. The overflow budget widens the cut at a
// divider-free column edge, so a name never hides behind blank space and
// never covers a divider; it widens the whole aligned layout around its
// fixed separator the same way.
//
// drawColumnCell 绘制列内单元，用空格补齐避免残留旧内容且不碰相邻列。
// 对齐行把分隔符画在固定列，两个名称字段尾部省略号截断，省略号永不贴上
// 分隔符；其他行保持整行绘制。光标高亮在名字右侧延伸 cursorRowPad 列，
// 不超过列宽。没有分隔线的列边用溢出预算放宽截断，名字不藏在空白之后、
// 也永不盖分隔线；对齐行的整个版面也按同样方式围绕固定分隔符放宽。
func drawColumnCell(x, width, y int, row rowText, style string, isCursor, dim bool, widths nameWidths, overflow int) string {
	if dim {
		style += "\x1b[2m"
	}
	if row.aligned && width >= alignMinColumns {
		return drawAlignedColumnCell(x, width+overflow, y, row, style, isCursor, widths)
	}
	line := truncateWithEllipsis(row.prefix+row.first, width+overflow)
	if isCursor {
		line += strings.Repeat(" ", min(cursorRowPad, max(width-cellWidth(line), 0)))
	}
	padRight := max(width-cellWidth(line), 0)
	return fmt.Sprintf("\x1b[%d;%dH%s%s\x1b[0m%s", y, x, style, line, strings.Repeat(" ", padRight))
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
