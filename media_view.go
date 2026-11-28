package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
)

// mediaBorderColor paints the column dividers of the media page in the dim
// blue gray of the yazi border style.
//
// mediaBorderColor 用 yazi 边框风格的灰蓝色画媒体库页面的列间分隔线。
const mediaBorderColor = "\x1b[38;2;128;135;162m"

// mediaListTop is the first screen row of the media tree: the title takes row
// one and the footer takes the last row.
//
// mediaListTop 是媒体库树的第一个屏幕行：标题占第 1 行，页脚占最后一行。
const mediaListTop = 2

// pathTitle joins the titles of the open levels into the header path.
//
// pathTitle 把已打开各层的标题拼成表头路径。
func (o *Media) pathTitle() string {
	parts := make([]string, 0, len(o.levels))
	for _, level := range o.levels {
		if level.title != "" {
			parts = append(parts, level.title)
		}
	}
	return strings.Join(parts, " / ")
}

// footerText counts the songs of the current level that sit in the playlist
// when no status message is pending, and shows the sort or the name display
// mode right after a switch.
//
// footerText 在没有状态消息时统计当前层中已进播放列表的歌曲，
// 并在切换后短时显示排序方式或歌曲名显示模式。
func (o *Media) footerText(set map[string]bool) string {
	if o.editMode || o.pickMode {
		if o.status != "" {
			return o.status + " | " + o.editFooterText()
		}
		return o.editFooterText()
	}
	if o.status != "" {
		return o.status
	}
	parts := make([]string, 0, 3)
	total, inside := 0, 0
	if len(o.levels) > 0 {
		level := o.currentLevel()
		if level.filter != "" {
			parts = append(parts, fmt.Sprintf(uiText("Search: %s", "搜索: %s"), level.filter))
		}
		for _, entry := range level.entries {
			if entry.kind != mediaEntrySong && entry.kind != mediaEntryLocalFile {
				continue
			}
			total++
			if o.entrySelected(entry, set) {
				inside++
			}
		}
	}
	if total > 0 {
		parts = append(parts, fmt.Sprintf(uiText("In playlist %d/%d", "已加入 %d/%d 首"), inside, total))
	}
	if o.sortDisplayTimer > 0 {
		parts = append(parts, uiText("Sort: ", "排序: ")+sortModeName(o.sortMode))
	}
	if o.nameDisplayTimer > 0 {
		parts = append(parts, uiText("Name: ", "名称: ")+nameDisplayModeName(o.nameDisplayMode))
	}
	return strings.Join(parts, " | ")
}

// View paints the tree, the columns and the status line.
//
// View 绘制树、各列与状态行。
func (o *Media) View() {
	o.app.beginFrame()
	defer o.app.endFrame()
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}

	var buf strings.Builder
	if !o.app.diffRender || (o.view == onlineViewSearch && len(o.levels) == 0) {
		buf.WriteString("\x1b[2J\x1b[3J\x1b[H")
	}

	if o.view == onlineViewQR {
		buf.WriteString(o.renderQR(w, h))
		fmt.Print(buf.String())
		return
	}

	if w < 20 || h < 8 {
		for row := 2; row <= h; row++ {
			fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", row)
		}
		msg := truncateToWidthFromStart(uiText("Terminal too small", "终端过小"), max(w-1, 1))
		x := max((w-runewidth.StringWidth(msg))/2, 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[90m%s\x1b[0m", max(h/2, 1), x, msg)
		fmt.Print(buf.String())
		return
	}

	title := o.pathTitle()
	if o.view == onlineViewSearch && len(o.levels) == 0 {
		title = uiText("Search", "搜索")
	}
	title = truncateToWidth(title, w)
	titleX := max((w-runewidth.StringWidth(title))/2, 0) + 1
	fmt.Fprintf(&buf, "\x1b[1;1H\x1b[K\x1b[1;%dH\x1b[1m%s\x1b[0m", titleX, title)

	listHeight := h - mediaListTop
	if len(o.levels) > 0 {
		level := o.currentLevel()
		if level.cursor < level.offset {
			level.offset = level.cursor
		}
		if level.cursor >= level.offset+listHeight {
			level.offset = level.cursor - listHeight + 1
		}
		if level.offset < 0 {
			level.offset = 0
		}
	}

	set := o.playlistSet()
	buf.WriteString(o.renderColumns(w, listHeight, set))

	total, offset := 0, 0
	if len(o.levels) > 0 {
		level := o.currentLevel()
		total = len(level.entries)
		offset = level.offset
	}
	buf.WriteString(drawListScrollbar(w, mediaListTop, listHeight, total, offset))

	progress := ""
	if o.download != nil {
		if done, total := o.download.progress(); total > 0 {
			progress = fmt.Sprintf(uiText("Downloading %d/%d", "下载中 %d/%d"), done, total)
		}
	}
	footerWidth := w
	if progress != "" {
		footerWidth = max(w-runewidth.StringWidth(progress)-2, 1)
	}
	footer := truncateToWidth(o.footerText(set), footerWidth)
	searchPrefix := uiText("Search: ", "搜索: ")
	if o.searchMode != searchNone || o.searchQuery != "" {
		footer = truncateToWidth(searchPrefix+o.searchQuery, footerWidth)
	}
	if o.searchMode != searchNone && o.status != "" {
		status := truncateToWidthFromStart(o.status, w-2)
		x := max((w-runewidth.StringWidth(status))/2, 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[37m%s\x1b[0m", h-1, x, status)
	}
	footerX := max((w-runewidth.StringWidth(footer))/2, 1)
	fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K\x1b[%d;%dH\x1b[37m%s\x1b[0m", h, h, footerX, footer)
	if progress != "" {
		progress = truncateToWidth(progress, max(w-1, 1))
		progressX := max(w-runewidth.StringWidth(progress), 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[90m%s\x1b[0m", h, progressX, progress)
	}
	if o.searchMode != searchNone {
		runes := []rune(o.searchQuery)
		pos := min(o.searchInputPos, len(runes))
		cursorX := footerX + runewidth.StringWidth(searchPrefix+string(runes[:pos]))
		if cursorX <= w {
			fmt.Fprintf(&buf, "\x1b[%d;%dH█", h, cursorX)
		}
	}
	fmt.Print(buf.String())
}

// renderQR draws the login QR code and its status.
//
// renderQR 绘制登录二维码及其状态。
func (o *Media) renderQR(w, h int) string {
	var buf strings.Builder
	for row := 2; row <= h; row++ {
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", row)
	}
	msg := truncateToWidth(o.qrMessage, w)
	msgX := max((w-runewidth.StringWidth(msg))/2, 0) + 1
	fmt.Fprintf(&buf, "\x1b[3;%dH\x1b[1m%s\x1b[0m", msgX, msg)

	if len(o.qrCells) == 0 {
		hint := truncateToWidth(uiText("Please wait...", "请稍候..."), w)
		hintX := max((w-runewidth.StringWidth(hint))/2, 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH%s", max(h/2, 1), hintX, hint)
		return buf.String()
	}

	qrHeight := len(o.qrCells)
	qrWidth := len(o.qrCells[0])
	qrRows := (qrHeight + 1) / 2
	startRow := max((h-qrRows)/2, 3)
	for y := range qrRows {
		row := startRow + y
		if row > h-1 {
			break
		}
		var line strings.Builder
		top := y * 2
		bottom := top + 1
		for x := range qrWidth {
			up := top < qrHeight && o.qrCells[top][x]
			down := bottom < qrHeight && o.qrCells[bottom][x]
			switch {
			case up && down:
				line.WriteString("█")
			case up:
				line.WriteString("▀")
			case down:
				line.WriteString("▄")
			default:
				line.WriteString(" ")
			}
		}
		text := line.String()
		if qrWidth > w {
			continue
		}
		x := max((w-qrWidth)/2, 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH%s", row, x, text)
	}
	hint := truncateToWidth(uiText("esc to go back", "esc 返回"), w)
	hintX := max((w-runewidth.StringWidth(hint))/2, 0) + 1
	fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[37m%s\x1b[0m", h, hintX, hint)
	return buf.String()
}
