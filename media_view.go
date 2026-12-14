package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

// mediaBorderColor paints the column dividers of the media page in the dim
// blue gray of the yazi border style.
//
// mediaBorderColor 用 yazi 边框风格的灰蓝色画媒体库页面的列间分隔线。
const mediaBorderColor = "\x1b[38;2;128;135;162m"

// editThemeColor is the accent color of the playlist edit mode: the title,
// the column dividers, the cursor box, the footer and the status messages all
// wear this one cyan tone. It is not configurable.
//
// editThemeColor 是歌单编辑模式的主题色：标题、列间分隔线、光标框、
// 页脚与状态消息都用这一种青色，不可配置。
const editThemeColor = "\x1b[38;2;0;255;255m"

// editMarkColor is the selection mark color inside the playlist edit mode.
// The yellow contrasts with the cyan theme, so a marked row stands out and
// its mark also wins over the accent on the cursor row. Every other mode
// keeps the green marks.
//
// editMarkColor 是歌单编辑模式内选中标记的颜色。黄色与青色主题对比强，
// 标记行醒目，标记也压过光标行上的主题色。其他模式的标记保持绿色。
const editMarkColor = "\x1b[33m"

// pickThemeColor is the accent color of the search picker: the same set of
// elements as the edit mode theme wears this one orange tone. It is not
// configurable.
//
// pickThemeColor 是搜索选择器的主题色：与编辑模式主题同一批界面元素
// 换成这一种橙色，不可配置。
const pickThemeColor = "\x1b[38;2;255;165;0m"

// mediaListTop is the first screen row of the media tree: the title takes row
// one and the footer takes the last row.
//
// mediaListTop 是媒体库树的第一个屏幕行：标题占第 1 行，页脚占最后一行。
const mediaListTop = 2

// themeColor returns the accent color the current mode paints its chrome in:
// cyan for the playlist edit mode and orange for the search picker. The plain
// browsing has no accent and the colors stay untouched.
//
// themeColor 返回当前模式的界面主题色：歌单编辑模式用青色，搜索选择器用
// 橙色。普通浏览没有主题色，配色保持原样。
func (o *Media) themeColor() string {
	if o.editMode {
		return editThemeColor
	}
	if o.pickMode {
		return pickThemeColor
	}
	return ""
}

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
		if o.createActive {
			runes := []rune(o.createName)
			pos := min(o.createPos, len(runes))
			return uiText("Create: ", "新建: ") + string(runes[:pos]) + "█" + string(runes[pos:])
		}
		text := o.editFooterText()
		if o.sortDisplayTimer > 0 {
			text += " | " + uiText("Sort: ", "排序: ") + o.sortDisplayName(*o.currentLevel())
		}
		if o.nameDisplayTimer > 0 {
			text += " | " + uiText("Name: ", "名称: ") + nameDisplayModeName(nameDisplayEffective(o.nameDisplayMode, o.coverCards() || o.showCards()))
		}
		if o.status != "" {
			return o.status + " | " + text
		}
		return text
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
		parts = append(parts, uiText("Sort: ", "排序: ")+o.sortDisplayName(*o.currentLevel()))
	}
	if o.nameDisplayTimer > 0 {
		parts = append(parts, uiText("Name: ", "名称: ")+nameDisplayModeName(nameDisplayEffective(o.nameDisplayMode, o.coverCards() || o.showCards())))
	}
	return strings.Join(parts, " | ")
}

// searchFooterText builds the footer of the online search screen: the query
// and how many songs the level under the cursor holds. The media library keeps
// its own footer, so a kept query never shows up there.
//
// searchFooterText 构造在线搜索屏的底栏：查询与光标所在层的歌曲数。
// 媒体库保留自己的底栏，保留的查询不会出现在那里。
func (o *Media) searchFooterText() string {
	if o.searchMode != searchNone {
		return uiText("Search: ", "搜索: ") + o.searchQuery
	}
	parts := make([]string, 0, 4)
	if o.searchQuery != "" {
		parts = append(parts, uiText("Search: ", "搜索: ")+o.searchQuery)
	}
	if len(o.levels) > 0 {
		songs := 0
		for _, entry := range o.currentLevel().entries {
			if entry.kind == mediaEntrySong {
				songs++
			}
		}
		if songs > 0 {
			parts = append(parts, fmt.Sprintf(uiText("%d songs", "%d 首"), songs))
		}
	}
	if o.sortDisplayTimer > 0 {
		parts = append(parts, uiText("Sort: ", "排序: ")+o.sortDisplayName(*o.currentLevel()))
	}
	if o.nameDisplayTimer > 0 {
		parts = append(parts, uiText("Name: ", "名称: ")+nameDisplayModeName(nameDisplayEffective(o.nameDisplayMode, o.coverCards() || o.showCards())))
	}
	return strings.Join(parts, " | ")
}

// scrollRows returns how many entries one screen of the listing area holds:
// the cover card levels take one entry per three rows and the text levels one
// entry per row.
//
// scrollRows 返回列表区一屏容纳的条目数：封面卡片层每 3 行一个条目，
// 文本层每行一个条目。
func (o *Media) scrollRows(listHeight int) int {
	rows := 1
	if o.cardMode() {
		rows = 3
	} else if o.showCards() && len(o.levels) > 0 && !o.currentColumnIsText() {
		rows = 3
	}
	return max(listHeight/rows, 1)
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
		x := max((w-cellWidth(msg))/2, 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[90m%s\x1b[0m", max(h/2, 1), x, msg)
		fmt.Print(buf.String())
		return
	}

	title := o.pathTitle()
	if o.view == onlineViewSearch && len(o.levels) == 0 {
		title = uiText("Search", "搜索")
	}
	if o.offlineLibrary() {
		title = uiText("Library", "媒体库")
	}
	title = truncateToWidth(title, w)
	titleX := max((w-cellWidth(title))/2, 1)
	titleStyle := "\x1b[1m"
	footerColor := "\x1b[37m"
	if accent := o.themeColor(); accent != "" {
		titleStyle = accent + "\x1b[1m"
		footerColor = accent
	}
	fmt.Fprintf(&buf, "\x1b[1;1H\x1b[K")

	listTop := mediaListTop
	listHeight := h - mediaListTop
	if o.offlineLibrary() {
		listTop = 3
		listHeight = h - 4
		fmt.Fprintf(&buf, "\x1b[2;1H\x1b[K")
	}
	if len(o.levels) > 0 {
		level := o.currentLevel()
		visibleItems := o.scrollRows(listHeight)
		if level.cursor < level.offset {
			level.offset = level.cursor
		}
		if level.cursor >= level.offset+visibleItems {
			level.offset = level.cursor - visibleItems + 1
		}
		if level.offset < 0 {
			level.offset = 0
		}
	}

	set := o.playlistSet()
	switch {
	case o.cardMode():
		buf.WriteString(o.renderCoverCardColumns(w, listTop, listHeight, set))
	case o.showCards():
		buf.WriteString(o.renderCardColumns(w, listTop, listHeight, set))
	default:
		buf.WriteString(o.renderColumns(w, listTop, listHeight, set))
	}

	total, offset := 0, 0
	visibleItems := o.scrollRows(listHeight)
	if len(o.levels) > 0 {
		level := o.currentLevel()
		total = len(level.entries)
		offset = level.offset
	}
	buf.WriteString(drawListScrollbar(w, listTop, listHeight, visibleItems, total, offset))
	if o.offlineLibrary() {
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K", h-1)
	}

	progress := ""
	if o.download != nil {
		if done, total := o.download.progress(); total > 0 {
			progress = fmt.Sprintf(uiText("Downloading %d/%d", "正在下载 %d/%d"), done, total)
		}
	}
	if progress == "" && !o.offlineLibrary() {
		switch {
		case playbackBandwidth.thinNow():
			progress = uiText("Buffering", "缓冲中")
		case o.app != nil && o.app.networkRetries > 0:
			progress = fmt.Sprintf(uiText("Retrying %d/%d", "重连中 %d/%d"), o.app.networkRetries, networkRetryLimit)
		}
	}
	footerWidth := w
	if progress != "" {
		footerWidth = max(w-cellWidth(progress)-2, 1)
	}
	footer := truncateToWidth(o.footerText(set), footerWidth)
	searchPrefix := uiText("Search: ", "搜索: ")
	nameHint := ""
	if o.nameDisplayTimer > 0 {
		nameHint = uiText("Name: ", "名称: ") + nameDisplayModeName(nameDisplayEffective(o.nameDisplayMode, o.coverCards() || o.showCards()))
	}
	if o.offlineLibrary() {
		footer = truncateToWidth(o.libraryFooterText(), footerWidth)
		if o.searchMode != searchNone || o.searchQuery != "" {
			footer = truncateToWidth(searchPrefix+o.searchQuery, footerWidth)
			if nameHint != "" {
				footer = truncateToWidth(nameHint, footerWidth)
			}
		}
	} else {
		switch {
		case o.view == onlineViewSearch:
			footer = truncateToWidth(o.searchFooterText(), footerWidth)
		case o.searchMode != searchNone:
			footer = truncateToWidth(searchPrefix+o.searchQuery, footerWidth)
			if nameHint != "" {
				footer = truncateToWidth(nameHint, footerWidth)
			}
		case o.searchQuery != "":
			footer = truncateToWidth(o.footerText(set), footerWidth)
		}
	}
	if o.searchMode != searchNone && o.status != "" {
		status := truncateToWidthFromStart(o.status, w-2)
		x := max((w-cellWidth(status))/2, 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH%s%s\x1b[0m", h-1, x, footerColor, status)
	}
	footerX := max((w-cellWidth(footer))/2, 1)
	fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[K\x1b[%d;%dH%s%s\x1b[0m", h, h, footerX, footerColor, footer)
	if progress != "" {
		progress = truncateToWidth(progress, max(w-1, 1))
		progressX := max(w-cellWidth(progress), 0) + 1
		fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[38;2;255;255;255m%s\x1b[0m", h, progressX, progress)
	}
	if o.searchMode != searchNone {
		runes := []rune(o.searchQuery)
		pos := min(o.searchInputPos, len(runes))
		cursorX := footerX + cellWidth(searchPrefix+string(runes[:pos]))
		if cursorX <= w {
			fmt.Fprintf(&buf, "\x1b[%d;%dH█", h, cursorX)
		}
	}
	fmt.Fprintf(&buf, "\x1b[1;%dH%s%s\x1b[0m", titleX, titleStyle, title)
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
	msgX := max((w-cellWidth(msg))/2, 0) + 1
	fmt.Fprintf(&buf, "\x1b[3;%dH\x1b[1m%s\x1b[0m", msgX, msg)

	if len(o.qrCells) == 0 {
		hint := truncateToWidth(uiText("Please wait...", "请稍候..."), w)
		hintX := max((w-cellWidth(hint))/2, 0) + 1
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
	hintX := max((w-cellWidth(hint))/2, 0) + 1
	fmt.Fprintf(&buf, "\x1b[%d;%dH\x1b[37m%s\x1b[0m", h, hintX, hint)
	return buf.String()
}
