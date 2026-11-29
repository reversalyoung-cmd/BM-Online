package main

import (
	"fmt"
	"strings"
	"testing"
)

// TestAlignSeparatorColStaysClose checks that the separator sits right after
// the widest first field so the two fields stay close together, and that a
// first field wider than half of the available space stops at half so the
// second field keeps its room.
//
// TestAlignSeparatorColStaysClose 检查分隔符紧跟最宽第一字段，两个字段保持
// 靠近，且第一字段超过可用空间一半时止于一半，第二字段保有其空间。
func TestAlignSeparatorColStaysClose(t *testing.T) {
	if got := alignSeparatorCol(nameWidths{first: 10, second: 4}, 2, 30); got != 13 {
		t.Fatalf("short second field puts the separator at %d, want 13", got)
	}
	if got := alignSeparatorCol(nameWidths{first: 4, second: 10}, 2, 30); got != 7 {
		t.Fatalf("short first field puts the separator at %d, want 7", got)
	}
	if got := alignSeparatorCol(nameWidths{first: 8, second: 8}, 2, 30); got != 11 {
		t.Fatalf("equal fields put the separator at %d, want 11", got)
	}
	if got := alignSeparatorCol(nameWidths{first: 40, second: 2}, 2, 30); got != 15 {
		t.Fatalf("an overwide first field puts the separator at %d, want 15", got)
	}
}

// TestNameDisplayRowSplitsOnlyAlignedModes checks that the aligned modes split
// one name into the two fields around the separator and every other mode keeps
// the whole line in the first field.
//
// TestNameDisplayRowSplitsOnlyAlignedModes 检查对齐模式把名称拆成两个字段，
// 其他模式整行放第一字段。
func TestNameDisplayRowSplitsOnlyAlignedModes(t *testing.T) {
	first, second, aligned := nameDisplayRow("A - B.mp3", nameDisplayAlign)
	if !aligned || first != "A" || second != "B.mp3" {
		t.Fatalf("align mode split into %q and %q, aligned %v", first, second, aligned)
	}
	first, second, aligned = nameDisplayRow("A - B.mp3", nameDisplayTitleFirstAlign)
	if !aligned || first != "B.mp3" || second != "A" {
		t.Fatalf("title first mode split into %q and %q, aligned %v", first, second, aligned)
	}
	first, second, aligned = nameDisplayRow("A - B.mp3", nameDisplayNoExt)
	if aligned || first != "A - B" || second != "" {
		t.Fatalf("whole line mode split into %q and %q, aligned %v", first, second, aligned)
	}
}

// TestDrawAlignedColumnCellPlacesSeparatorAtFixedColumn checks that the
// separator is drawn at the computed column whatever the field widths are, so
// unusual glyph widths in a name can never move it.
//
// TestDrawAlignedColumnCellPlacesSeparatorAtFixedColumn 检查分隔符画在计算出的
// 固定列，与字段宽度无关，名称字形宽度异常也不会移动它。
func TestDrawAlignedColumnCellPlacesSeparatorAtFixedColumn(t *testing.T) {
	widths := nameWidths{first: 10, second: 4}
	row := rowText{prefix: "✓ ", first: "first", second: "second", aligned: true}
	sepCol := alignSeparatorCol(widths, 2, 30)
	out := drawAlignedColumnCell(1, 30, 1, row, "\x1b[0m", false, widths)
	if !containsAtColumn(out, 1, 1+sepCol) {
		t.Fatalf("separator is not at column %d: %q", 1+sepCol, out)
	}
}

// TestNameDisplayRowKeepsDotsInsideTitle checks that a dot inside a title
// creates no extension, so the split stays at the " - " separator and no
// part of the name is dropped.
//
// TestNameDisplayRowKeepsDotsInsideTitle 检查标题内部的点不产生后缀，
// 拆分停在 " - " 分隔符，名称不丢任何部分。
func TestNameDisplayRowKeepsDotsInsideTitle(t *testing.T) {
	first, second, aligned := nameDisplayRow("Kirara Magic,MYLK - Moon (feat. Kirara Magic,MYLK)", nameDisplayTitleFirstAlign)
	if !aligned || first != "Moon (feat. Kirara Magic,MYLK)" || second != "Kirara Magic,MYLK" {
		t.Fatalf("dotted title split into %q and %q, aligned %v", first, second, aligned)
	}
	first, second, aligned = nameDisplayRow("Islet.倚水 - 星になる (feat. Islet.倚水)", nameDisplayTitleFirstAlign)
	if !aligned || first != "星になる (feat. Islet.倚水)" || second != "Islet.倚水" {
		t.Fatalf("dotted title split into %q and %q, aligned %v", first, second, aligned)
	}
}

// TestNameExtRecognizesOnlyShortSuffixes checks that only a dot followed by
// one to five ASCII letters or digits counts as a file extension.
//
// TestNameExtRecognizesOnlyShortSuffixes 检查只有点加 1 至 5 位 ASCII
// 字母数字才算文件后缀。
func TestNameExtRecognizesOnlyShortSuffixes(t *testing.T) {
	if got := nameExt("song.flac"); got != ".flac" {
		t.Fatalf("suffix %q, want .flac", got)
	}
	if got := nameExt("Moon (feat. Kirara Magic,MYLK)"); got != "" {
		t.Fatalf("suffix %q, want empty", got)
	}
	if got := nameExt("song."); got != "" {
		t.Fatalf("trailing dot suffix %q, want empty", got)
	}
}

// containsAtColumn reports whether the output holds a cursor escape to the
// given row and column.
//
// containsAtColumn 报告输出里是否有光标转义定位到给定行列。
func containsAtColumn(out string, row, col int) bool {
	return strings.Contains(out, fmt.Sprintf("\x1b[%d;%dH", row, col))
}
