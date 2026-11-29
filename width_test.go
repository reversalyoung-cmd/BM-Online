package main

import "testing"

// TestRuneCellWidthMatchesTerminal pins the cell widths measured inside the
// foot and tmux environment the program runs in. go-runewidth reports two
// cells for ♪ ● ▶ … ─ │ ┃ █ → and one cell for ☰, all of which disagree with
// the terminal.
//
// TestRuneCellWidthMatchesTerminal 把 foot 与 tmux 环境实测的单元格宽度钉住。
// go-runewidth 把 ♪ ● ▶ … ─ │ ┃ █ → 测成 2 格、把 ☰ 测成 1 格，
// 全部与终端不一致。
func TestRuneCellWidthMatchesTerminal(t *testing.T) {
	measured := map[rune]int{
		'a': 1, '中': 2,
		'♪': 1, '♫': 1, '●': 1, '☰': 2, '▶': 1, '⏸': 1,
		'🗘': 1, '🕭': 1, '…': 1, '─': 1, '│': 1, '┃': 1,
		'█': 1, '⚠': 1, '✕': 1, '›': 1, '→': 1, '✓': 1,
		'🗋': 1, '🎵': 2,
	}
	for r, want := range measured {
		if got := runeCellWidth(r); got != want {
			t.Fatalf("rune %q takes %d cells, want %d", string(r), got, want)
		}
	}
}

// TestCellWidthSumsRunes checks that the string width adds up per rune and
// that combining marks stay at zero cells.
//
// TestCellWidthSumsRunes 检查字符串宽度逐字符累加，组合符记 0 格。
func TestCellWidthSumsRunes(t *testing.T) {
	if got := cellWidth("♪ 歌曲"); got != 6 {
		t.Fatalf("cell width %d, want 6", got)
	}
	if got := cellWidth("e\u0301"); got != 1 {
		t.Fatalf("combining mark width %d, want 1", got)
	}
	if got := cellWidth(""); got != 0 {
		t.Fatalf("empty width %d, want 0", got)
	}
}
