package main

import (
	"fmt"
	"os"
	"reflect"
	"strings"

	"golang.org/x/term"
)

// minHelpColumnWidth is the narrowest readable help page column; layouts that
// would squeeze a column below it are replaced by a short message.
//
// minHelpColumnWidth 是帮助页可读的最小列宽，会把列挤压到此宽度以下的布局
// 将被一行简短提示替代。
const minHelpColumnWidth = 26

// helpColumnGap is the horizontal gap kept between two help page columns.
//
// helpColumnGap 是帮助页两列之间保留的水平间距。
const helpColumnGap = 4

// helpDescriptions maps keymap actions to their English and Chinese labels on
// the keyboard shortcuts help page, keyed by "<Section>.<Action>".
//
// helpDescriptions 按 "<分组>.<动作>" 保存快捷键帮助页动作的中英文标签。
var helpDescriptions = map[string][2]string{
	"Global.Quit":             {"Quit the program", "退出程序"},
	"Global.ShowHelp":         {"Show this help page", "显示本帮助页"},
	"Global.CyclePages":       {"Cycle through pages", "循环切换页面"},
	"Global.SwitchToPlayer":   {"Switch to the Player page", "切换到播放器页面"},
	"Global.SwitchToPlayList": {"Switch to the PlayList page", "切换到播放列表页面"},
	"Global.SwitchToMedia":    {"Switch to the Media page", "切换到媒体库页面"},

	"Player.TogglePause":         {"Toggle pause", "切换播放/暂停"},
	"Player.SeekForward":         {"Seek forward", "快进"},
	"Player.SeekBackward":        {"Seek backward", "快退"},
	"Player.VolumeUp":            {"Volume up", "增大音量"},
	"Player.VolumeDown":          {"Volume down", "减小音量"},
	"Player.RateUp":              {"Speed up playback", "加快播放速度"},
	"Player.RateDown":            {"Slow down playback", "减慢播放速度"},
	"Player.NextSong":            {"Next song", "下一首"},
	"Player.PrevSong":            {"Previous song", "上一首"},
	"Player.TogglePlayMode":      {"Toggle play mode", "切换播放模式"},
	"Player.ToggleTextColor":     {"Toggle text color", "切换文字颜色"},
	"Player.Reset":               {"Reset playback", "重置播放进度"},
	"Player.ToggleLayout":        {"Toggle layout", "切换布局"},
	"Player.ToggleNotifications": {"Toggle notifications", "切换通知"},
	"Player.ToggleLyrics":        {"Toggle lyrics", "切换歌词"},
	"Player.ToggleTranslation":   {"Toggle lyric translation", "切换歌词翻译"},
	"Player.LocateSong":          {"Locate in Media", "定位到媒体库"},

	"PlayList.NavUp":           {"Navigate up", "向上导航"},
	"PlayList.NavDown":         {"Navigate down", "向下导航"},
	"PlayList.RemoveSong":      {"Remove song", "移除歌曲"},
	"PlayList.PlaySong":        {"Play song", "播放歌曲"},
	"PlayList.Search":          {"Search the playlist", "搜索播放列表"},
	"PlayList.NameDisplay":     {"Toggle song name display", "切换歌曲名显示"},
	"PlayList.ConfirmSearch":   {"Confirm search", "确认搜索"},
	"PlayList.EscapeSearch":    {"Exit search", "退出搜索"},
	"PlayList.SearchBackspace": {"Delete search character", "删除搜索字符"},

	"Media.NavUp":           {"Navigate up", "向上导航"},
	"Media.NavDown":         {"Navigate down", "向下导航"},
	"Media.NavEnterDir":     {"Enter the layer under the cursor", "进入下一层"},
	"Media.NavExitDir":      {"Go back one level", "向外退回一层"},
	"Media.PlaySong":        {"Run the entry under the cursor", "执行光标处的条目"},
	"Media.ToggleSelect":    {"Add or remove from playlist", "加入或移出播放列表"},
	"Media.ToggleSelectAll": {"Toggle select all", "全选/取消全选"},
	"Media.Search":          {"Filter this level or search online on the root", "过滤当前层，根层打开在线搜索"},
	"Media.Sort":            {"Toggle sort mode", "切换排序方式"},
	"Media.NameDisplay":     {"Toggle song name display", "切换歌曲名显示"},
	"Media.ConfirmSearch":   {"Confirm search, keep the filter", "确认搜索，保留过滤"},
	"Media.EscapeSearch":    {"Close the search box, then clear the filter", "关闭搜索框，再按一次清除过滤"},
	"Media.SearchBackspace": {"Delete search character", "删除搜索字符"},

	"Media.PlaylistEdit": {"Open the playlist edit mode", "打开歌单编辑模式"},
	"Media.Exit":         {"Leave the playlist edit mode", "退出歌单编辑模式"},
	"Media.Cut":          {"Cut the marked rows", "剪切已标记的行"},
	"Media.Copy":         {"Copy the marked rows", "复制已标记的行"},
	"Media.Paste":        {"Paste into the current playlist", "粘贴到当前歌单"},
	"Media.Select":       {"Mark or unmark the row", "标记或取消标记"},
	"Media.SelectAll":    {"Mark or unmark the whole level", "标记或取消整层"},
	"Media.Delete":       {"Delete the marked rows", "删除已标记的行"},
}

// helpSectionTitles holds the English and Chinese names of the help page sections.
//
// helpSectionTitles 保存帮助页分组的中英文名称。
var helpSectionTitles = map[string][2]string{
	"Global":   {"Global", "全局"},
	"Player":   {"Player", "播放器"},
	"PlayList": {"PlayList", "播放列表"},
	"Media":    {"Media", "媒体库"},
	"Edit":     {"Playlist Edit", "歌单编辑"},
}

// helpDescription returns the localized label for a keymap action, falling back
// to the action name when no translation exists.
//
// helpDescription 返回按键映射动作的本地化标签，无翻译时回退到动作名。
func helpDescription(section, action string) string {
	if labels, ok := helpDescriptions[section+"."+action]; ok {
		return uiText(labels[0], labels[1])
	}
	return action
}

// helpTitle returns the localized name of a help page section.
//
// helpTitle 返回帮助页分组的本地化名称。
func helpTitle(section string) string {
	if labels, ok := helpSectionTitles[section]; ok {
		return uiText(labels[0], labels[1])
	}
	return section
}

// helpRow describes a single keybinding line on the keyboard shortcuts help page.
//
// helpRow 描述快捷键帮助页中的一行按键绑定。
type helpRow struct {
	name   string
	keys   string
	search bool
}

// helpBlock groups the keybindings of one keymap section under a heading.
//
// helpBlock 将同一按键映射分组的快捷键归入一个标题下。
type helpBlock struct {
	title string
	rows  []helpRow
}

// height returns the number of lines the block occupies, heading included.
//
// height 返回该区块占用的行数，含标题行。
func (b helpBlock) height() int {
	return 1 + len(b.rows)
}

// helpLine is one rendered line of the help page, either a section heading or a
// keybinding row.
//
// helpLine 是帮助页中的一行渲染内容，为分组标题或按键绑定行。
type helpLine struct {
	blank bool
	title string
	row   helpRow
}

// helpRowHidden reports whether an action has no effect in the offline-only
// player, where the lyric panel, the song locate and the playlist edit mode do
// not exist and the library page has no play key.
//
// helpRowHidden 报告一个动作在纯离线播放器里是否无效：歌词面板、歌曲定位与歌单
// 编辑模式在纯离线播放器里不存在，媒体库页也没有播放键。
func helpRowHidden(section, action string) bool {
	switch section + "." + action {
	case "Player.ToggleLyrics", "Player.ToggleTranslation", "Player.LocateSong",
		"Media.PlaySong", "Media.PlaylistEdit":
		return true
	}
	return false
}

// collectHelpBlocks walks the configured keymaps by reflection and returns the
// sections shown on the keyboard shortcuts help page in the given language. The
// offline-only player leaves out the actions it does not perform.
//
// collectHelpBlocks 通过反射遍历配置中的按键映射，
// 返回快捷键帮助页在指定语言下显示的分组。纯离线播放器略去它不执行的动作。
func collectHelpBlocks(offline bool) []helpBlock {
	groups := []string{"Global", "Player", "PlayList", "Media"}
	pages := []any{
		GlobalConfig.Keymap.Global,
		GlobalConfig.Keymap.Player,
		GlobalConfig.Keymap.Playlist,
		GlobalConfig.Keymap.Media,
	}

	blocks := make([]helpBlock, 0, len(groups))
	for g, page := range pages {
		section := groups[g]
		block := helpBlock{title: helpTitle(section)}
		v := reflect.ValueOf(page)
		t := v.Type()
		for i := range v.NumField() {
			field := v.Field(i)
			action := t.Field(i).Name
			if keys, ok := reflect.TypeAssert[Key](field); ok {
				if offline && helpRowHidden(section, action) {
					continue
				}
				block.rows = append(block.rows, helpRow{
					name: helpDescription(section, action),
					keys: strings.Join(keys, ", "),
				})
			} else if searchMode, ok := reflect.TypeAssert[SearchModeKeymap](field); ok {
				sv := reflect.ValueOf(searchMode)
				st := sv.Type()
				for j := range sv.NumField() {
					if keys, ok := reflect.TypeAssert[Key](sv.Field(j)); ok {
						subAction := st.Field(j).Name
						block.rows = append(block.rows, helpRow{
							name:   helpDescription(section, subAction),
							keys:   strings.Join(keys, ", "),
							search: true,
						})
					}
				}
			}
		}
		blocks = append(blocks, block)
	}

	if offline {
		return blocks
	}
	edit := helpBlock{title: helpTitle("Edit")}
	edit.rows = append(edit.rows, helpRow{
		name: helpDescription("Media", "PlaylistEdit"),
		keys: strings.Join(GlobalConfig.Keymap.Media.PlaylistEdit, ", "),
	})
	ev := reflect.ValueOf(GlobalConfig.Keymap.Media.Edit)
	et := ev.Type()
	for i := range ev.NumField() {
		field := ev.Field(i)
		action := et.Field(i).Name
		if keys, ok := reflect.TypeAssert[Key](field); ok {
			edit.rows = append(edit.rows, helpRow{
				name: helpDescription("Media", action),
				keys: strings.Join(keys, ", "),
			})
		}
	}
	blocks = append(blocks, edit)
	return blocks
}

// bestBlockPartition splits blocks into the given number of contiguous column
// groups and returns the cut positions minimizing the tallest column.
//
// bestBlockPartition 将区块切成指定数量的连续列分组，
// 返回使最高列最矮的切分点。
func bestBlockPartition(heights []int, groups int) ([]int, int) {
	n := len(heights)
	groupHeight := func(lo, hi int) int {
		total := 0
		for i := lo; i <= hi; i++ {
			total += heights[i]
		}
		return total + (hi - lo)
	}

	var bestCuts []int
	bestMax := -1
	var walk func(lo, col int, cuts []int, curMax int)
	walk = func(lo, col int, cuts []int, curMax int) {
		if col == groups-1 {
			tail := 0
			if lo <= n-1 {
				tail = groupHeight(lo, n-1)
			}
			m := max(curMax, tail)
			if bestMax < 0 || m < bestMax {
				bestMax = m
				bestCuts = append([]int(nil), cuts...)
			}
			return
		}
		for hi := lo - 1; hi < n; hi++ {
			height := 0
			if lo <= hi {
				height = groupHeight(lo, hi)
			}
			next := append(append([]int(nil), cuts...), hi)
			walk(hi+1, col+1, next, max(curMax, height))
		}
	}
	walk(0, 0, nil, 0)
	return bestCuts, bestMax
}

// columnLines builds the lines of one column from the blocks in the given range.
//
// columnLines 用给定范围内的区块构建一列的行。
func columnLines(blocks []helpBlock, lo, hi int) []helpLine {
	lines := make([]helpLine, 0)
	for i := lo; i <= hi; i++ {
		if i > lo {
			lines = append(lines, helpLine{blank: true})
		}
		lines = append(lines, helpLine{title: blocks[i].title})
		for _, row := range blocks[i].rows {
			lines = append(lines, helpLine{row: row})
		}
	}
	return lines
}

// buildPartitionColumns packs whole blocks into columns along the given cuts.
//
// buildPartitionColumns 按给定切分点把整块分组装入各列。
func buildPartitionColumns(blocks []helpBlock, cuts []int) [][]helpLine {
	columns := make([][]helpLine, 0, len(cuts)+1)
	start := 0
	for _, end := range cuts {
		columns = append(columns, columnLines(blocks, start, end))
		start = end + 1
	}
	columns = append(columns, columnLines(blocks, start, len(blocks)-1))
	return columns
}

// buildFlowColumns streams the lines through the columns, splitting oversized
// blocks only when no whole-block layout fits.
//
// buildFlowColumns 将行流式排入各列，仅在整块布局放不下时才拆分超大分组。
func buildFlowColumns(blocks []helpBlock, contentRows, cols int) [][]helpLine {
	all := make([]helpLine, 0)
	for i, block := range blocks {
		if i > 0 {
			all = append(all, helpLine{blank: true})
		}
		all = append(all, helpLine{title: block.title})
		for _, row := range block.rows {
			all = append(all, helpLine{row: row})
		}
	}

	columns := make([][]helpLine, 0, cols)
	col := make([]helpLine, 0, contentRows)
	for _, line := range all {
		if len(col) >= contentRows {
			columns = append(columns, col)
			if len(columns) == cols {
				break
			}
			col = make([]helpLine, 0, contentRows)
		}
		if line.title != "" && len(col) == contentRows-1 {
			col = append(col, helpLine{blank: true})
			continue
		}
		col = append(col, line)
	}
	if len(columns) < cols {
		columns = append(columns, col)
	}
	return columns
}

// planHelpColumns assigns the help blocks to readable columns and returns the
// lines of each column, or nil when the terminal is too small to be readable.
//
// planHelpColumns 将帮助分组排入可读的列并返回每列的行，
// 终端过小无法阅读时返回 nil。
func planHelpColumns(blocks []helpBlock, contentRows, maxCols int) [][]helpLine {
	if maxCols < 2 {
		return nil
	}

	heights := make([]int, len(blocks))
	totalRows := 0
	for i, block := range blocks {
		heights[i] = block.height()
		totalRows += heights[i]
	}
	totalRows += max(len(blocks)-1, 0)

	for groups := 2; groups <= min(maxCols, len(blocks)); groups++ {
		cuts, best := bestBlockPartition(heights, groups)
		if best <= contentRows {
			return buildPartitionColumns(blocks, cuts)
		}
	}

	flowCols := max((totalRows+contentRows-1)/contentRows, 2)
	if flowCols > maxCols {
		return nil
	}
	return buildFlowColumns(blocks, contentRows, flowCols)
}

// renderHelpLine draws one help page line at the given position, truncated to
// the column width.
//
// renderHelpLine 在给定位置绘制一行帮助页内容，并按列宽截断。
func renderHelpLine(y, x, colWidth, keysWidth int, line helpLine) {
	if line.blank {
		return
	}
	if line.title != "" {
		heading := truncateToWidthFromStart(line.title, colWidth-1)
		dashes := max(colWidth-cellWidth(heading)-2, 0)
		fmt.Printf("\x1b[%d;%dH\x1b[1m%s\x1b[0m \x1b[90m%s\x1b[0m", y, x, heading, strings.Repeat("─", dashes))
		return
	}
	keys := truncateToWidthFromStart(line.row.keys, keysWidth)
	nameWidth := max(colWidth-keysWidth-2, 1)
	if line.row.search {
		nameWidth = max(nameWidth-1, 1)
	}
	name := truncateToWidthFromStart(line.row.name, nameWidth)
	fmt.Printf("\x1b[%d;%dH\x1b[32m%s\x1b[0m", y, x, keys)
	if line.row.search {
		name += "\x1b[32m*\x1b[0m"
	}
	fmt.Printf("\x1b[%d;%dH%s", y, x+keysWidth+2, name)
}

// overlayOpen reports whether the keyboard shortcuts help page or the quit
// confirmation prompt is currently shown.
//
// overlayOpen 判断快捷键帮助页或退出确认提示是否正在显示。
func (a *App) overlayOpen() bool {
	return a.helpOpen || a.confirmQuitOpen || a.confirmOpen
}

// redrawOverlay redraws the topmost overlay on top of whatever the page just
// rendered inside the same atomic frame, so modal overlays are never wiped by
// page updates and never blink.
//
// redrawOverlay 在同一原子帧内、于页面刚渲染完的内容之上重绘最上层浮层，
// 使模态浮层不会被页面更新冲掉，也不会闪烁。
func (a *App) redrawOverlay() {
	if a.helpOpen {
		a.drawHelpPage()
	} else if a.confirmQuitOpen {
		a.drawQuitPrompt()
	} else if a.confirmOpen {
		a.drawConfirmPrompt()
	}
}

// quitPromptFits reports whether the terminal is large enough to display the
// quit confirmation prompt readably; below that the prompt is skipped entirely.
//
// quitPromptFits 判断终端是否大到可以清晰显示退出确认提示；
// 不满足时直接跳过提示。
func quitPromptFits(w, h int) bool {
	return w >= 40 && h >= 7
}

// wantsQuitConfirm reports whether the given page shows the quit confirmation
// prompt instead of quitting immediately.
//
// wantsQuitConfirm 判断给定页面是否应显示退出确认提示而非直接退出。
func wantsQuitConfirm(page Page) bool {
	enabled := false
	switch page.(type) {
	case *PlayerPage:
		enabled = GlobalConfig.App.ConfirmQuitPlayer
	case *PlayList:
		enabled = GlobalConfig.App.ConfirmQuitPlaylist
	case *Media:
		enabled = GlobalConfig.App.ConfirmQuitMedia
	}
	if !enabled {
		return false
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}
	return quitPromptFits(w, h)
}

// pageIndexForKey returns the index of the page the key jumps to directly, or
// -1 when the key is not one of the direct page shortcuts.
//
// pageIndexForKey 返回该按键直接跳转到的页面索引，
// 若不是直达页面的快捷键则返回 -1。
func pageIndexForKey(key rune) int {
	if IsKey(key, GlobalConfig.Keymap.Global.SwitchToPlayer) {
		return 0
	}
	if IsKey(key, GlobalConfig.Keymap.Global.SwitchToPlayList) {
		return 1
	}
	if IsKey(key, GlobalConfig.Keymap.Global.SwitchToMedia) {
		return 2
	}
	return -1
}

// handleOverlayKey processes a key while a modal overlay is open: the keyboard
// shortcuts help page, the quit confirmation prompt or the confirmation box.
// Every overlay consumes all keys. The return value reports whether the
// application should quit.
//
// handleOverlayKey 处理模态浮层打开时的按键：快捷键帮助页、
// 退出确认提示或确认框。每个浮层都消费所有按键。
// 返回值表示应用程序是否应退出。
func (a *App) handleOverlayKey(key rune) bool {
	if a.confirmOpen {
		if key == KeyEnter {
			action := a.confirmAction
			a.confirmOpen = false
			a.confirmAction = nil
			if action != nil {
				a.guardPage("confirm action", action)
			} else {
				a.viewPage(a.pages[a.currentPageIndex])
			}
			return false
		}
		if key == '\x1b' || IsKey(key, GlobalConfig.Keymap.Global.Quit) {
			a.confirmOpen = false
			a.confirmAction = nil
			a.viewPage(a.pages[a.currentPageIndex])
		}
		return false
	}
	if a.confirmQuitOpen {
		if key == KeyEnter {
			return true
		}
		if key == '\x1b' || IsKey(key, GlobalConfig.Keymap.Global.Quit) {
			a.viewPage(a.pages[a.currentPageIndex])
			a.confirmQuitOpen = false
		}
		return false
	}
	if a.helpOpen {
		if target := pageIndexForKey(key); target >= 0 {
			a.helpOpen = false
			if target == a.currentPageIndex {
				a.viewPage(a.pages[a.currentPageIndex])
			} else {
				a.switchToPage(target)
			}
			return false
		}
	}
	if key == '\x1b' || IsKey(key, GlobalConfig.Keymap.Global.Quit) || IsKey(key, GlobalConfig.Keymap.Global.ShowHelp) {
		a.viewPage(a.pages[a.currentPageIndex])
		a.helpOpen = false
	}
	return false
}

// drawHelpPage renders the full-screen keyboard shortcuts help page from the
// user's configured keybindings.
//
// drawHelpPage 根据用户配置的按键绑定渲染全屏快捷键帮助页。
func (a *App) drawHelpPage() {
	a.beginFrame()
	defer a.endFrame()
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}

	fmt.Print("\x1b[2J\x1b[3J\x1b[H")

	title := uiText("Keyboard Shortcuts", "快捷键")
	titleX := max((w-cellWidth(title))/2, 0) + 1
	fmt.Printf("\x1b[1;%dH\x1b[1m%s\x1b[0m", titleX, title)

	blocks := collectHelpBlocks(a.offlineMode)
	contentRows := max(h-4, 1)
	columns := planHelpColumns(blocks, contentRows, w/minHelpColumnWidth)

	if columns != nil {
		keysWidths := make([]int, len(columns))
		nameWidths := make([]int, len(columns))
		for col, lines := range columns {
			for _, line := range lines {
				if line.blank || line.title != "" {
					continue
				}
				keysWidths[col] = max(keysWidths[col], cellWidth(line.row.keys))
				nameWidth := cellWidth(line.row.name)
				if line.row.search {
					nameWidth++
				}
				nameWidths[col] = max(nameWidths[col], nameWidth)
			}
		}

		each := max((w-helpColumnGap*(len(columns)-1))/len(columns), 1)
		widths := make([]int, len(columns))
		totalWidth := 0
		for col := range columns {
			widths[col] = min(max(keysWidths[col]+2+nameWidths[col], 3), each)
			totalWidth += widths[col]
		}
		totalWidth += helpColumnGap * (len(columns) - 1)

		x := max((w-totalWidth)/2, 0) + 1
		for col, lines := range columns {
			for i, line := range lines {
				renderHelpLine(3+i, x, widths[col], keysWidths[col], line)
			}
			x += widths[col] + helpColumnGap
		}
	} else {
		msg := uiText("Terminal too small to show the keymap", "终端过小，无法显示快捷键")
		msg = truncateToWidthFromStart(msg, max(w-1, 1))
		x := max((w-cellWidth(msg))/2, 0) + 1
		fmt.Printf("\x1b[%d;%dH\x1b[90m%s\x1b[0m", max(h/2, 1), x, msg)
	}

	legend := uiText("* Only active", "* 仅输入时有效")
	hint := fmt.Sprintf(uiText("Press %s to go back", "按 %s 返回"), strings.Join(GlobalConfig.Keymap.Global.Quit, ", "))
	hintX := max((w-cellWidth(hint))/2, 0) + 1
	if columns != nil {
		legendX := max((w-cellWidth(legend))/2, 0) + 1
		fmt.Printf("\x1b[%d;%dH\x1b[32m*\x1b[0m\x1b[90m%s\x1b[0m", h-1, legendX, legend[1:])
	}
	fmt.Printf("\x1b[%d;%dH\x1b[90m%s\x1b[0m", h, hintX, hint)
}

// buildPromptKeysLine renders the confirm and cancel key hint of a prompt box
// sized to fit the given width, dropping the action words when space is tight.
//
// buildPromptKeysLine 在给定宽度内渲染提示框的确认与取消按键行，
// 空间不足时省略动作词。
func buildPromptKeysLine(width int, confirmKey, confirmLabel, cancelKey, cancelLabel string) string {
	gap := 6
	total := cellWidth(confirmKey+confirmLabel) + gap + cellWidth(cancelKey+cancelLabel)
	if total > width {
		confirmLabel = ""
		cancelLabel = ""
		gap = 2
		total = cellWidth(confirmKey) + gap + cellWidth(cancelKey)
	}
	pad := max((width-total)/2, 0)
	tail := max(width-total-pad, 0)
	return strings.Repeat(" ", pad) +
		"\x1b[32m" + confirmKey + "\x1b[0m" + confirmLabel + strings.Repeat(" ", gap) +
		"\x1b[32m" + cancelKey + "\x1b[0m" + cancelLabel + strings.Repeat(" ", tail)
}

// buildQuitKeysLine renders the quit prompt key hint sized to fit the given
// width, dropping the action words when space is tight.
//
// buildQuitKeysLine 在给定宽度内渲染退出提示的按键行，
// 空间不足时省略动作词。
func buildQuitKeysLine(width int, confirmKey, cancelKey string) string {
	return buildPromptKeysLine(width, confirmKey, uiText(" Quit", " 退出"), cancelKey, uiText(" Cancel", " 取消"))
}

// wrapToWidth breaks one message into lines that fit the given display width.
// Whole words stay on one line where possible; a word wider than the box is
// broken by character.
//
// wrapToWidth 把一条消息拆成适合给定显示宽度的行。能保住的词留在同一行；
// 超过方框宽度的词按字符断开。
func wrapToWidth(text string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	var lines []string
	var current strings.Builder
	currentWidth := 0
	flush := func() {
		lines = append(lines, current.String())
		current.Reset()
		currentWidth = 0
	}
	for word := range strings.SplitSeq(text, " ") {
		wordWidth := cellWidth(word)
		if wordWidth > width {
			if currentWidth > 0 {
				flush()
			}
			for _, r := range word {
				rw := runeCellWidth(r)
				if currentWidth+rw > width {
					flush()
				}
				current.WriteRune(r)
				currentWidth += rw
			}
			continue
		}
		if currentWidth > 0 && currentWidth+1+wordWidth > width {
			flush()
		}
		if currentWidth > 0 {
			current.WriteByte(' ')
			currentWidth++
		}
		current.WriteString(word)
		currentWidth += wordWidth
	}
	if current.Len() > 0 || len(lines) == 0 {
		flush()
	}
	return lines
}

// drawPromptBox renders a modal box with one message and one key line centred
// over the current page. The box grows with the message and only overwrites
// the columns it occupies.
//
// drawPromptBox 在当前页面之上居中渲染带一条消息与一条按键行的模态框。
// 方框随消息增高，只覆写它占用的列。
func (a *App) drawPromptBox(msg string, keys func(inner int) string) {
	a.beginFrame()
	defer a.endFrame()
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}
	if !quitPromptFits(w, h) {
		return
	}
	const boxW = 38
	width := min(boxW, w)
	inner := width - 2
	msgLines := wrapToWidth(msg, inner)
	maxLines := max(h-4, 1)
	if len(msgLines) > maxLines {
		msgLines = msgLines[:maxLines]
		msgLines[maxLines-1] = truncateToWidthFromStart(msgLines[maxLines-1]+"...", inner)
	}
	boxH := len(msgLines) + 4
	left := max((w-width)/2, 0) + 1
	top := max((h-boxH)/2, 0) + 1
	fmt.Printf("\x1b[%d;%dH\x1b[90m┌%s┐\x1b[0m", top, left, strings.Repeat("─", inner))
	for i, line := range msgLines {
		lineWidth := cellWidth(line)
		pad := max((inner-lineWidth)/2, 0)
		row := strings.Repeat(" ", pad) + line + strings.Repeat(" ", max(inner-lineWidth-pad, 0))
		fmt.Printf("\x1b[%d;%dH\x1b[90m│\x1b[0m\x1b[1m%s\x1b[0m\x1b[90m│\x1b[0m", top+1+i, left, row)
	}
	fmt.Printf("\x1b[%d;%dH\x1b[90m│%s│\x1b[0m", top+1+len(msgLines), left, strings.Repeat(" ", inner))
	fmt.Printf("\x1b[%d;%dH\x1b[90m│\x1b[0m%s\x1b[90m│\x1b[0m", top+2+len(msgLines), left, keys(inner))
	fmt.Printf("\x1b[%d;%dH\x1b[90m└%s┘\x1b[0m", top+3+len(msgLines), left, strings.Repeat("─", inner))
}

// drawQuitPrompt renders the modal quit confirmation prompt centered over the
// current page, overwriting only the columns the box occupies.
//
// drawQuitPrompt 在当前页面之上居中渲染模态的退出确认提示，
// 只覆写方框占用的列。
func (a *App) drawQuitPrompt() {
	confirmKey := "enter"
	cancelKey := "esc"
	if keys := GlobalConfig.Keymap.Global.Quit; len(keys) > 0 {
		cancelKey = keys[0]
	}
	a.drawPromptBox(uiText("Are you sure you want to quit?", "确定要退出吗？"), func(inner int) string {
		return buildQuitKeysLine(inner, confirmKey, cancelKey)
	})
}

// openConfirm shows the modal confirmation box with one question and runs the
// action when the user confirms with enter.
//
// openConfirm 显示带一个问题的模态确认框，用户按 enter 确认后执行动作。
func (a *App) openConfirm(text string, action func()) {
	a.confirmText = text
	a.confirmAction = action
	a.confirmOpen = true
	a.drawConfirmPrompt()
}

// drawConfirmPrompt renders the modal confirmation box centered over the
// current page, overwriting only the columns the box occupies.
//
// drawConfirmPrompt 在当前页面之上居中渲染模态确认框，
// 只覆写方框占用的列。
func (a *App) drawConfirmPrompt() {
	confirmKey := "enter"
	cancelKey := "esc"
	if keys := GlobalConfig.Keymap.Global.Quit; len(keys) > 0 {
		cancelKey = keys[0]
	}
	a.drawPromptBox(a.confirmText, func(inner int) string {
		return buildPromptKeysLine(inner, confirmKey, uiText(" Confirm", " 确认"), cancelKey, uiText(" Cancel", " 取消"))
	})
}
