package main

import (
	"unicode"

	"golang.org/x/text/width"
)

// wideRunes pins the glyphs that take two cells in the foot and tmux
// environment but are neither East Asian Wide nor Fullwidth. ☰ is the only
// glyph measured that way so far.
//
// wideRunes 记录在 foot 与 tmux 环境里占 2 格、却不属于 East Asian Wide
// 与 Fullwidth 的字形。实测到的只有 ☰。
var wideRunes = map[rune]bool{
	'☰': true,
}

// runeCellWidth returns the number of terminal cells one rune takes. It
// follows the cell rules of foot and tmux: zero width for combining marks and
// zero-width format characters, two cells for East Asian Wide and Fullwidth
// and for the glyphs in wideRunes, one cell for everything else. The
// go-runewidth package disagrees with the terminal on several UI glyphs, so
// every layout measurement uses this function instead.
//
// runeCellWidth 返回一个字符占用的终端单元格数。规则与 foot、tmux 一致：
// 组合符与零宽格式字符占 0 格，East Asian Wide、Fullwidth 与 wideRunes 里的
// 字形占 2 格，其余占 1 格。go-runewidth 在若干界面字符上与终端不一致，
// 因此所有排版测量都改用本函数。
func runeCellWidth(r rune) int {
	if r == 0 {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	switch r {
	case '\u200b', '\u200c', '\u200d', '\ufeff':
		return 0
	}
	if wideRunes[r] {
		return 2
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

// cellWidth returns the display width of a string in terminal cells.
//
// cellWidth 返回字符串的显示宽度（单元格数）。
func cellWidth(s string) int {
	total := 0
	for _, r := range s {
		total += runeCellWidth(r)
	}
	return total
}
