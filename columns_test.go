package main

import (
	"strconv"
	"strings"
	"testing"
)

// renderRowCells applies one row of terminal output to a cell buffer using the
// real cell widths and returns the buffer together with the end column. A
// rune fills every cell it covers. Cells that no output touched stay at rune
// zero. The buffer runs past the column so overflow writes are visible too.
//
// renderRowCells 按真实单元格宽度把一行终端输出写入单元格缓冲，
// 返回缓冲与结束列。一个字符写满它覆盖的每个单元格。
// 没有被输出写到的单元格保持零值。缓冲比列宽长，越界写入也能看到。
func renderRowCells(width int, out string) ([]rune, int) {
	cells := make([]rune, width+16)
	col := 0
	rs := []rune(out)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '\x1b' && i+1 < len(rs) && rs[i+1] == '[' {
			j := i + 2
			for j < len(rs) && (rs[j] == ';' || (rs[j] >= '0' && rs[j] <= '9')) {
				j++
			}
			if j < len(rs) && rs[j] == 'H' {
				parts := strings.Split(string(rs[i+2:j]), ";")
				if len(parts) == 2 {
					if c, err := strconv.Atoi(parts[1]); err == nil {
						col = c - 1
					}
				}
				i = j
				continue
			}
			if j < len(rs) && rs[j] == 'm' {
				i = j
				continue
			}
		}
		w := runeCellWidth(rs[i])
		span := w
		if span == 0 {
			span = 1
		}
		for k := 0; k < span; k++ {
			if col+k >= 0 && col+k < len(cells) {
				cells[col+k] = rs[i]
			}
		}
		col += w
	}
	return cells, col
}

// lastWrittenCell returns the index of the last cell the output wrote to.
//
// lastWrittenCell 返回输出写到的最后一个单元格下标。
func lastWrittenCell(cells []rune) int {
	last := -1
	for i, r := range cells {
		if r != 0 {
			last = i
		}
	}
	return last
}

// TestAlignedCursorRowHighlightHasNoBreak checks that the reverse video bar of
// one aligned cursor row covers every cell up to the separator and beyond. The
// song icon ♪ measured one cell too wide in older code, which left the cell
// before the separator column untouched and showed up as a break in the bar.
//
// TestAlignedCursorRowHighlightHasNoBreak 检查对齐光标行的反色高亮条
// 连续覆盖到分隔符及其后。旧代码把歌名图标 ♪ 多测 1 格，
// 分隔符列前一格从未写入，高亮条上出现断点。
func TestAlignedCursorRowHighlightHasNoBreak(t *testing.T) {
	widths := nameWidths{first: 20, second: 10}
	row := rowText{prefix: "♪ ", first: strings.Repeat("歌", 10), second: "title", aligned: true}
	out := drawAlignedColumnCell(1, 40, 1, row, "", true, widths)
	cells, _ := renderRowCells(40, out)
	last := lastWrittenCell(cells)
	for i := range last {
		if cells[i] == 0 {
			t.Fatalf("cell %d before the last written cell %d is empty: %q", i, last, out)
		}
	}
}

// TestDrawColumnCellDoesNotOverflow checks that one row with the playlist icon
// ☰ stays inside its column. The icon measured one cell too narrow in older
// code, so rows rendered one cell past the column edge and covered the divider
// or scrollbar line.
//
// TestDrawColumnCellDoesNotOverflow 检查带歌单图标 ☰ 的行不超出所在列。
// 旧代码把该图标少测 1 格，行渲染越过列右界，盖住分隔线或滚动条。
func TestDrawColumnCellDoesNotOverflow(t *testing.T) {
	row := rowText{prefix: "☰ ", first: strings.Repeat("名", 10)}
	out := drawColumnCell(1, 12, 1, row, "", true, false, nameWidths{})
	cells, _ := renderRowCells(12, out)
	for i := 12; i < len(cells); i++ {
		if cells[i] != 0 {
			t.Fatalf("row wrote past column end at cell %d: %q", i, out)
		}
	}
}

// TestDrawAlignedColumnCellDoesNotOverflow checks the same column boundary for
// one aligned row carrying the playlist icon ☰.
//
// TestDrawAlignedColumnCellDoesNotOverflow 检查带歌单图标 ☰ 的对齐行
// 同样不越过列边界。
func TestDrawAlignedColumnCellDoesNotOverflow(t *testing.T) {
	widths := nameWidths{first: 20, second: 10}
	row := rowText{prefix: "☰ ", first: strings.Repeat("名", 10), second: "title", aligned: true}
	out := drawAlignedColumnCell(1, 12, 1, row, "", true, widths)
	cells, _ := renderRowCells(12, out)
	for i := 12; i < len(cells); i++ {
		if cells[i] != 0 {
			t.Fatalf("aligned row wrote past column end at cell %d: %q", i, out)
		}
	}
}
