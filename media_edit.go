package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"bm-online/ncm"
)

// editClipboard holds the rows marked by cut or by copy. A cut clipboard
// remembers the source playlist and its level key so a paste can remove the
// songs there and drop their marks.
//
// editClipboard 保存剪切或复制标记的行。剪切剪贴板记住源歌单与它的层键，
// 粘贴时才能从那里移除歌曲并删除它们的标记。
type editClipboard struct {
	entries  []mediaEntry
	cut      bool
	sourceID int64
	levelKey string
}

// editLevelKey builds the identity key of one level for the edit marks. The
// playlist id, the directory path and the title keep two levels apart that
// hold the same songs, so a mark never shows up in another level.
//
// editLevelKey 为编辑标记构造层的身份键。歌单 ID、目录路径与标题
// 把两个含相同歌曲的层区分开，标记不会露到另一个层里。
func editLevelKey(level mediaLevel) string {
	return strings.Join([]string{
		strconv.FormatInt(level.playlistID, 10),
		level.dirPath,
		level.title,
		strconv.FormatBool(level.isSearch),
	}, "\x00")
}

// editEntryPart builds the row half of a mark key.
//
// editEntryPart 构造标记键的行部分。
func editEntryPart(entry mediaEntry) string {
	return strings.Join([]string{
		strconv.Itoa(entry.kind),
		strconv.FormatInt(entry.trackID, 10),
		entry.path,
		entry.name,
	}, "\x00")
}

// editMarkKey builds the mark key of one row inside its level.
//
// editMarkKey 构造一行在其所在层里的标记键。
func editMarkKey(level mediaLevel, entry mediaEntry) string {
	return editLevelKey(level) + "\x00" + editEntryPart(entry)
}

// isDailyRadarID reports whether one playlist id is the daily recommendations
// or the personal radar entry.
//
// isDailyRadarID 报告歌单 ID 是否是每日推荐或私人雷达入口。
func isDailyRadarID(id int64) bool {
	if id == dailyPlaylistID {
		return true
	}
	return GlobalConfig != nil && GlobalConfig.Online.RadarPlaylistID != 0 && id == GlobalConfig.Online.RadarPlaylistID
}

// editRowBlocked reports whether cut and delete are disabled for one row: the
// daily and radar rows and every row of their song levels.
//
// editRowBlocked 报告一行的剪切与删除是否禁用：每日推荐与私人雷达行，
// 以及它们歌曲层里的所有行。
func (o *Media) editRowBlocked(entry mediaEntry, level *mediaLevel) bool {
	if entry.kind == mediaEntryPlaylist && isDailyRadarID(entry.trackID) {
		return true
	}
	return level != nil && isDailyRadarID(level.playlistID)
}

// editRowReadonly reports whether the account lacks the permission to modify
// one row: a playlist row of another user and every row of a playlist level
// the account cannot modify. Copying such rows stays possible.
//
// editRowReadonly 报告账号是否无权修改一行：别人的歌单行，
// 以及账号无法修改的歌单层里的所有行。复制这些行仍可以。
func (o *Media) editRowReadonly(entry mediaEntry, level *mediaLevel) bool {
	if entry.kind == mediaEntryPlaylist && entry.readonly {
		return true
	}
	return level != nil && level.readonly
}

// editReadonlyText is the message of an operation on a playlist the account
// cannot modify.
//
// editReadonlyText 是对账号无法修改的歌单执行操作时的提示。
func editReadonlyText() string {
	return uiText("Not available for a playlist without permission", "无修改权限的歌单不支持该操作")
}

// rowMarked reports whether one row wears the selection mark: the playlist
// membership outside the edit mode and the edit marks inside it.
//
// rowMarked 报告一行是否带选中标记：编辑模式外看播放列表归属，
// 编辑模式内看编辑标记。
func (o *Media) rowMarked(level mediaLevel, entry mediaEntry, set map[string]bool) bool {
	if o.editMode || o.pickMode {
		return o.editSel[editMarkKey(level, entry)]
	}
	return o.entrySelected(entry, set)
}

// enterEditMode opens the yazi style playlist edit mode on the tree view and
// keeps the cursor where it was, so entering the mode never bounces the
// browse position. On every other screen it tells the user where the mode
// opens.
//
// enterEditMode 在树视图上打开 yazi 风格的歌单编辑模式，光标留在原处，
// 进入模式不让浏览位置弹回。其他界面上提示该模式在哪里打开。
func (o *Media) enterEditMode() {
	if o.view != onlineViewTree || o.searchMode != searchNone {
		o.setStatus(uiText("The playlist edit mode opens on the tree view only", "歌单编辑模式只在树视图打开"))
		return
	}
	o.editMode = true
	o.editSel = make(map[string]bool)
	o.landEditCursor(o.currentLevel())
	o.redraw()
}

// landEditCursor moves the cursor off the rows the edit mode never acts on
// when the mode opens on one of them, so entering on the logout row lands on
// the first row the edit keys handle.
//
// landEditCursor 在编辑模式停在不处理的行上时把光标移开，从退出登录行进入
// 编辑模式会落在第一行编辑键能处理的行上。
func (o *Media) landEditCursor(level *mediaLevel) {
	if len(level.entries) == 0 {
		return
	}
	switch level.entries[level.cursor].kind {
	case mediaEntryAccount, mediaEntryLoading:
		o.stepEditCursor(level, 1)
	}
}

// exitEditMode leaves the playlist edit mode, drops the clipboard and cancels
// the new-row input, so the next entry starts empty.
//
// exitEditMode 退出歌单编辑模式，丢弃剪贴板并取消新建输入，下次进入从空开始。
func (o *Media) exitEditMode() {
	o.editMode = false
	o.editSel = nil
	o.editClip = editClipboard{}
	o.clearEditCopy()
	o.clearEditSearch()
	o.cancelCreate()
	o.clearTempLocate()
	o.searchMode = searchNone
	o.searchQuery = ""
	o.setStatus("")
}

// cancelForPageSwitch cancels every running operation before the page
// switches: it leaves the edit mode or the picker, drops the clipboard,
// removes the temporary locate row and cancels the create input.
//
// cancelForPageSwitch 在切页前取消全部当前操作：退出编辑模式或选择器，
// 丢弃剪贴板，移除定位临时行，取消新建输入。
func (o *Media) cancelForPageSwitch() {
	if o.pickMode {
		o.exitPickMode()
	}
	if o.editMode {
		o.exitEditMode()
	}
	o.editClip = editClipboard{}
	o.cancelCreate()
	o.clearTempLocate()
}

// pageKeyLeavesMode reports whether one page switch key press leaves the edit
// mode or the picker right now. The cycle key always leaves. The direct page
// keys leave too, except inside the create-name input where they stay name
// characters.
//
// pageKeyLeavesMode 报告一个切页键此刻是否立即离开编辑模式或选择器。
// 循环键一律离开。直达页键也离开，只在新建命名输入里留作名字字符。
func (o *Media) pageKeyLeavesMode(key rune) bool {
	if pageIndexForKey(key) >= 0 {
		return !o.createActive && o.searchMode == searchNone
	}
	return IsKey(key, GlobalConfig.Keymap.Global.CyclePages)
}

// handleEditKey processes one key press in the playlist edit mode.
//
// handleEditKey 处理歌单编辑模式的一次按键。
func (o *Media) handleEditKey(key rune) {
	if o.createActive {
		o.handleCreateKey(key)
		o.redraw()
		return
	}
	edit := GlobalConfig.Keymap.Media.Edit
	if o.editCopyWaiting() {
		switch {
		case IsKey(key, edit.Exit):
			o.clearEditCopy()
			o.setStatus(uiText("Copy cancelled", "复制已取消"))
			o.redraw()
			return
		case time.Since(o.editCopyAt) > editCopyWindow:
			o.clearEditCopy()
			o.setStatus(uiText("Copy cancelled", "复制已取消"))
		case IsKey(key, edit.CopyID):
			o.copyCursorInfo(copyFieldID)
			return
		case IsKey(key, edit.CopyName):
			o.copyCursorInfo(copyFieldName)
			return
		case IsKey(key, edit.CopyArtist):
			o.copyCursorInfo(copyFieldArtist)
			return
		case IsKey(key, edit.CopyAlbum):
			o.copyCursorInfo(copyFieldAlbum)
			return
		default:
			o.clearEditCopy()
		}
	}
	if o.editSearchWaiting() {
		switch {
		case IsKey(key, edit.Exit):
			o.clearEditSearch()
			o.setStatus(uiText("Search cancelled", "搜索已取消"))
			o.redraw()
			return
		case time.Since(o.editSearchAt) > editCopyWindow:
			o.clearEditSearch()
			o.setStatus(uiText("Search cancelled", "搜索已取消"))
		case IsKey(key, edit.SearchID):
			o.searchCursorInfo(searchFieldID)
			return
		case IsKey(key, edit.SearchName):
			o.searchCursorInfo(searchFieldName)
			return
		case IsKey(key, edit.SearchArtist):
			o.searchCursorInfo(searchFieldArtist)
			return
		case IsKey(key, edit.SearchAlbum):
			o.searchCursorInfo(searchFieldAlbum)
			return
		default:
			o.clearEditSearch()
		}
	}
	switch {
	case IsKey(key, edit.Exit):
		o.exitEditMode()
	case IsKey(key, edit.CopyInfo):
		o.openEditCopy()
	case IsKey(key, edit.SearchInfo):
		o.openEditSearch()
	case IsKey(key, edit.Cut):
		o.editMark(true)
	case IsKey(key, edit.Copy):
		o.editMark(false)
	case IsKey(key, edit.Paste):
		o.editPaste()
	case IsKey(key, edit.Select):
		o.editToggleSelect()
	case IsKey(key, edit.SelectAll):
		o.editToggleSelectAll()
	case IsKey(key, edit.Delete):
		o.editDelete()
	case IsKey(key, edit.Create):
		o.editCreate()
	case IsKey(key, GlobalConfig.Keymap.Media.NavUp):
		o.moveCursor(-1)
	case IsKey(key, GlobalConfig.Keymap.Media.NavDown):
		o.moveCursor(1)
	case IsKey(key, GlobalConfig.Keymap.Media.NavEnterDir), IsKey(key, GlobalConfig.Keymap.Media.PlaySong):
		o.enterLayer()
	case IsKey(key, GlobalConfig.Keymap.Media.NavExitDir):
		o.editBack()
	case IsKey(key, GlobalConfig.Keymap.Media.Sort):
		o.cycleSortMode()
	case IsKey(key, GlobalConfig.Keymap.Media.NameDisplay):
		o.cycleNameDisplayMode()
	case IsKey(key, GlobalConfig.Keymap.Media.Search):
		o.startEditModeSearch()
	}
	o.redraw()
}

// editCopyWindow is how long the copy information prefix waits for its second
// key. A prefix that waits longer is dropped, so a forgotten prefix never
// swallows a later key.
//
// editCopyWindow 是复制信息前缀等待第二个键的时长。等待更久的前缀被丢弃，
// 忘记的前缀不会吞掉后来的按键。
const editCopyWindow = 120 * time.Second

// copyField selects one piece of information the copy prefix acts on.
//
// copyField 选择复制前缀要处理的一项信息。
const (
	copyFieldID = iota
	copyFieldName
	copyFieldArtist
	copyFieldAlbum
)

// editCopyWaiting reports whether the copy information prefix waits for its
// second key.
//
// editCopyWaiting 报告复制信息前缀是否在等第二个键。
func (o *Media) editCopyWaiting() bool {
	return !o.editCopyAt.IsZero()
}

// openEditCopy opens the copy information prefix and names the keys it takes.
//
// openEditCopy 打开复制信息前缀并提示它接受哪些键。
func (o *Media) openEditCopy() {
	o.editCopyAt = time.Now()
	o.editSearchAt = time.Time{}
	o.setStatus(uiText("Copy c path or id, n name, s artist, d album", "复制 c 路径或 id，n 名字，s 歌手，d 专辑"))
}

// clearEditCopy drops the copy information prefix.
//
// clearEditCopy 丢弃复制信息前缀。
func (o *Media) clearEditCopy() {
	o.editCopyAt = time.Time{}
}

// copyCursorInfo copies one piece of information of the row under the cursor
// into the system clipboard and reports the result in the footer. A row
// without that information, or a system without a clipboard tool, reports why
// nothing was copied.
//
// copyCursorInfo 把光标行的一项信息复制进系统剪贴板，并在页脚报告结果。
// 行没有这项信息或系统没有剪贴板工具时，报告没有复制的原因。
func (o *Media) copyCursorInfo(field int) {
	o.clearEditCopy()
	entry, ok := entryAtCursor(o.currentLevel())
	if !ok {
		o.setStatus(uiText("Nothing to copy", "没有可复制的内容"))
		o.redraw()
		return
	}
	text, ok := copyEntryText(entry, field)
	if !ok || text == "" {
		o.setStatus(uiText("That information is missing", "该信息缺失"))
		o.redraw()
		return
	}
	if err := copyToClipboard(text); err != nil {
		l.Warnf("clipboard unavailable: %v\n\n剪贴板不可用：%v", err, err)
		o.setStatus(uiText("Clipboard unavailable: ", "剪贴板不可用：") + err.Error())
		o.redraw()
		return
	}
	o.setStatus(uiText("Copied: ", "已复制：") + truncateToWidth(text, 40))
	o.redraw()
}

// searchField selects one piece of information the search prefix acts on.
//
// searchField 选择搜索前缀要处理的一项信息。
const (
	searchFieldID = iota
	searchFieldName
	searchFieldArtist
	searchFieldAlbum
)

// editSearchWaiting reports whether the search prefix waits for its second
// key.
//
// editSearchWaiting 报告搜索前缀是否在等第二个键。
func (o *Media) editSearchWaiting() bool {
	return !o.editSearchAt.IsZero()
}

// openEditSearch opens the search prefix and names the keys it takes.
//
// openEditSearch 打开搜索前缀并提示它接受哪些键。
func (o *Media) openEditSearch() {
	o.editCopyAt = time.Time{}
	o.editSearchAt = time.Now()
	o.setStatus(uiText("Search c id, n name, s artist, d album", "搜索 c id，n 歌名，s 歌手，d 专辑"))
}

// clearEditSearch drops the search prefix.
//
// clearEditSearch 丢弃搜索前缀。
func (o *Media) clearEditSearch() {
	o.editSearchAt = time.Time{}
}

// searchCursorInfo runs one online search for one piece of information of the
// row under the cursor. The scope follows the information: a name searches the
// songs, an artist the artists and an album the albums. Rows without that
// information report it as missing.
//
// searchCursorInfo 用光标行的一项信息发起一次在线搜索。范围跟随信息类型：
// 歌名搜歌曲，歌手搜歌手，专辑搜专辑。行没有这项信息时报告缺失。
func (o *Media) searchCursorInfo(field int) {
	o.clearEditSearch()
	if o.offlineLibrary() {
		o.setStatus(uiText("Search needs a network connection", "搜索需要联网"))
		o.redraw()
		return
	}
	entry, ok := entryAtCursor(o.currentLevel())
	if !ok {
		o.setStatus(uiText("Nothing to search", "没有可搜索的内容"))
		o.redraw()
		return
	}
	query, scope, ok := searchValueForEntry(entry, field)
	if !ok || query == "" {
		o.setStatus(uiText("That information is missing", "该信息缺失"))
		o.redraw()
		return
	}
	o.runSearchFor(query, scope)
}

// searchValueForEntry returns the query and the scope of one piece of
// information of a row. It reports false when the row has no such value.
//
// searchValueForEntry 返回一行某项信息的查询词与搜索范围。
// 该行没有这项取值时报告 false。
func searchValueForEntry(entry mediaEntry, field int) (string, int, bool) {
	switch entry.kind {
	case mediaEntrySong:
		switch field {
		case searchFieldID:
			if entry.track.id == 0 {
				return "", 0, false
			}
			return strconv.FormatInt(entry.track.id, 10), searchCatSongs, true
		case searchFieldName:
			return entry.track.title, searchCatSongs, entry.track.title != ""
		case searchFieldArtist:
			return entry.track.artists, searchCatArtists, entry.track.artists != ""
		case searchFieldAlbum:
			return entry.track.album, searchCatAlbums, entry.track.album != ""
		}
	case mediaEntryLocalFile:
		switch field {
		case searchFieldName:
			if _, title, _, ok := songNameParts(entry.name); ok {
				return title, searchCatSongs, true
			}
			title := strings.TrimSuffix(entry.name, nameExt(entry.name))
			return title, searchCatSongs, title != ""
		case searchFieldArtist:
			artist, _, _, ok := songNameParts(entry.name)
			return artist, searchCatArtists, ok && artist != ""
		}
	case mediaEntryPlaylist:
		if field == searchFieldID && entry.trackID != 0 {
			return strconv.FormatInt(entry.trackID, 10), searchCatPlaylists, true
		}
	case mediaEntryAlbum:
		switch field {
		case searchFieldID:
			if entry.trackID == 0 {
				return "", 0, false
			}
			return strconv.FormatInt(entry.trackID, 10), searchCatAlbums, true
		case searchFieldName, searchFieldAlbum:
			return entry.name, searchCatAlbums, entry.name != ""
		case searchFieldArtist:
			return entry.sub, searchCatArtists, entry.sub != ""
		}
	case mediaEntryArtist:
		switch field {
		case searchFieldID:
			if entry.trackID == 0 {
				return "", 0, false
			}
			return strconv.FormatInt(entry.trackID, 10), searchCatArtists, true
		case searchFieldName, searchFieldArtist:
			return entry.name, searchCatArtists, entry.name != ""
		}
	}
	return "", 0, false
}

// runSearchFor leaves the edit mode and runs one online search for the query
// on the given scope. A kept search from an earlier visit is dropped, so this
// search shows its own results.
//
// runSearchFor 退出编辑模式并在指定范围发起一次在线搜索。上次保留的搜索被
// 丢弃，这次搜索显示自己的结果。
func (o *Media) runSearchFor(query string, scope int) {
	o.exitEditMode()
	o.searchLevels = nil
	o.openOnlineSearch()
	o.searchType = scope
	o.searchQuery = query
	o.searchInputPos = len([]rune(query))
	o.searchMode = searchNone
	o.submitOnlineSearch(query)
	o.redraw()
}

// copyEntryText returns one piece of information of a row. It reports false
// when the row has none of that kind.
//
// copyEntryText 返回一行的某项信息。该行没有这类信息时报告 false。
func copyEntryText(entry mediaEntry, field int) (string, bool) {
	switch entry.kind {
	case mediaEntrySong:
		switch field {
		case copyFieldID:
			if entry.track.id == 0 {
				return "", false
			}
			return strconv.FormatInt(entry.track.id, 10), true
		case copyFieldName:
			return entry.track.title, entry.track.title != ""
		case copyFieldArtist:
			return entry.track.artists, entry.track.artists != ""
		case copyFieldAlbum:
			return entry.track.album, entry.track.album != ""
		}
	case mediaEntryLocalFile:
		switch field {
		case copyFieldID:
			return entry.path, entry.path != ""
		case copyFieldName:
			if _, title, _, ok := songNameParts(entry.name); ok {
				return title, true
			}
			return strings.TrimSuffix(entry.name, nameExt(entry.name)), entry.name != ""
		case copyFieldArtist:
			artist, _, _, ok := songNameParts(entry.name)
			return artist, ok && artist != ""
		case copyFieldAlbum:
			return "", false
		}
	case mediaEntryLocalRoot, mediaEntryLocalDir:
		switch field {
		case copyFieldID:
			return entry.path, entry.path != ""
		case copyFieldName:
			return entry.name, entry.name != ""
		}
	case mediaEntryPlaylist:
		switch field {
		case copyFieldID:
			if entry.trackID == 0 {
				return "", false
			}
			return strconv.FormatInt(entry.trackID, 10), true
		case copyFieldName:
			return entry.name, entry.name != ""
		}
	case mediaEntryAlbum:
		switch field {
		case copyFieldID:
			if entry.trackID == 0 {
				return "", false
			}
			return strconv.FormatInt(entry.trackID, 10), true
		case copyFieldName, copyFieldAlbum:
			return entry.name, entry.name != ""
		case copyFieldArtist:
			return entry.sub, entry.sub != ""
		}
	case mediaEntryArtist:
		switch field {
		case copyFieldID:
			if entry.trackID == 0 {
				return "", false
			}
			return strconv.FormatInt(entry.trackID, 10), true
		case copyFieldName, copyFieldArtist:
			return entry.name, entry.name != ""
		}
	}
	return "", false
}

// cancelCreate closes the new-row name input and forgets its text, so the
// next open starts from an empty name.
//
// cancelCreate 关闭新建命名输入并忘掉其中文字，下次打开从空名字开始。
func (o *Media) cancelCreate() {
	o.createActive = false
	o.createName = ""
	o.createPos = 0
	o.createDir = ""
}

// editCreate opens the name input for one new row: a folder on a local
// directory level or under a local directory row, and a playlist on the
// account playlist list. Every other place refuses it, the root and the song
// levels included, so nothing grows where the logic forbids it.
//
// editCreate 打开新建命名输入：本地目录层或本地目录行下建文件夹，
// 账号歌单列表层建歌单。其余地方一律拒绝，根层与歌曲层在内，
// 逻辑不允许处不长新行。
func (o *Media) editCreate() {
	level := o.currentLevel()
	o.createDir = ""
	if entry, ok := entryAtCursor(level); ok && (entry.kind == mediaEntryLocalDir || entry.kind == mediaEntryLocalRoot) {
		o.createFolder = true
		o.createDir = entry.path
		o.createActive = true
		o.createName = ""
		o.createPos = 0
		return
	}
	switch {
	case level.dirPath != "":
		o.createFolder = true
		o.createDir = level.dirPath
	case level.accountList:
		o.createFolder = false
	default:
		o.setStatus(uiText("Cannot create here", "此处不能新建"))
		return
	}
	o.createActive = true
	o.createName = ""
	o.createPos = 0
}

// handleCreateKey types the name of the new row: enter creates it and esc
// cancels the input without touching anything.
//
// handleCreateKey 输入新行的名字：回车创建，esc 取消，不碰任何东西。
func (o *Media) handleCreateKey(key rune) {
	runes := []rune(o.createName)
	if o.createPos > len(runes) {
		o.createPos = len(runes)
	}
	switch {
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.ConfirmSearch):
		name := strings.TrimSpace(o.createName)
		o.createActive = false
		if name != "" {
			o.createFinish(name)
		}
		return
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.EscapeSearch):
		o.cancelCreate()
		return
	case IsKey(key, GlobalConfig.Keymap.Media.SearchMode.SearchBackspace):
		if o.createPos > 0 {
			o.createName = string(runes[:o.createPos-1]) + string(runes[o.createPos:])
			o.createPos--
		}
	case key == KeyDelete:
		if o.createPos < len(runes) {
			o.createName = string(runes[:o.createPos]) + string(runes[o.createPos+1:])
		}
	case key == KeyArrowLeft:
		if o.createPos > 0 {
			o.createPos--
		}
		return
	case key == KeyArrowRight:
		if o.createPos < len(runes) {
			o.createPos++
		}
		return
	case key == KeyHome:
		o.createPos = 0
		return
	case key == KeyEnd:
		o.createPos = len(runes)
		return
	default:
		if key < 32 || key >= KeyArrowUp {
			return
		}
		o.createName = string(runes[:o.createPos]) + string(key) + string(runes[o.createPos:])
		o.createPos++
	}
}

// createFinish makes the new folder or playlist under the current level and
// refreshes the level so the new row appears.
//
// createFinish 在当前层下建新文件夹或歌单，并刷新该层让新行出现。
func (o *Media) createFinish(name string) {
	level := o.currentLevel()
	if o.createFolder {
		dir := o.createDir
		if dir == "" {
			dir = level.dirPath
		}
		folder := filepath.Join(dir, ncm.SanitizeFileName(name))
		if err := os.Mkdir(folder, 0755); err != nil {
			o.app.sendErrorNotification(uiText("Failed to create: ", "新建失败：") + err.Error())
			return
		}
		o.refreshLocalLevelsAsync(func() {
			o.setStatus(fmt.Sprintf(uiText("Created folder %s", "已新建文件夹 %s"), name))
		})
		return
	}
	o.app.goSafe("create playlist", func() {
		id, err := o.client.PlaylistCreate(name, true)
		o.app.enqueueAction(func() {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to create: ", "新建失败：") + err.Error())
				return
			}
			_ = id
			o.refreshUser()
			o.setStatus(fmt.Sprintf(uiText("Created playlist %s", "已新建歌单 %s"), name))
			o.redraw()
		})
	})
}

// editBack steps one level outward inside the playlist edit mode. At the
// outermost level it cancels the edit mode and leaves it.
//
// editBack 在歌单编辑模式内向外退回一层。最外层处取消编辑并退出模式。
func (o *Media) editBack() {
	if o.popLevel() {
		return
	}
	o.exitEditMode()
}

// editTargets returns the rows the clipboard and the delete key act on: the
// marked rows of the current level, or the cursor row when nothing is marked.
//
// editTargets 返回剪贴板与删除键作用的行：当前层已标记的行，
// 没有标记时是光标行。
func (o *Media) editTargets() []mediaEntry {
	level := o.currentLevel()
	rows := make([]mediaEntry, 0, len(o.editSel))
	for _, entry := range level.entries {
		if o.editSel[editMarkKey(*level, entry)] {
			rows = append(rows, entry)
		}
	}
	if len(rows) == 0 {
		if entry, ok := entryAtCursor(level); ok {
			rows = append(rows, entry)
		}
	}
	return rows
}

// editToggleSelect flips the edit mark of the cursor row and moves the cursor
// one row down.
//
// editToggleSelect 切换光标行的编辑标记，并把光标下移一行。
func (o *Media) editToggleSelect() {
	level := o.currentLevel()
	entry, ok := entryAtCursor(level)
	if !ok {
		return
	}
	key := editMarkKey(*level, entry)
	if o.editSel[key] {
		delete(o.editSel, key)
	} else {
		o.editSel[key] = true
	}
	o.selectAdvance()
}

// editToggleSelectAll flips the edit marks of the whole current level: when
// every row is marked all marks drop, otherwise every row gets a mark.
//
// editToggleSelectAll 切换当前层的全部编辑标记：全部已标记时清空，
// 否则标记每一行。
func (o *Media) editToggleSelectAll() {
	level := o.currentLevel()
	all := len(o.editSel) > 0
	for _, entry := range level.entries {
		if !o.editSel[editMarkKey(*level, entry)] {
			all = false
			break
		}
	}
	if all {
		for _, entry := range level.entries {
			delete(o.editSel, editMarkKey(*level, entry))
		}
		return
	}
	for _, entry := range level.entries {
		if !o.editSelectable(entry) {
			continue
		}
		o.editSel[editMarkKey(*level, entry)] = true
	}
}

// editMark fills the clipboard with the target rows. A cut takes song rows of
// a playlist level only, because only there a later paste has a source to
// remove them from. Local rows always qualify, a cut moves them on disk. Rows
// of the daily and radar levels stay out of a cut.
//
// editMark 把目标行填入剪贴板。剪切只收歌单层的歌曲行，因为只有那里
// 后续粘贴才有可移除的源。本地行始终可选，剪切在磁盘上移动它们。
// 每日推荐与私人雷达层的行不进剪切。
func (o *Media) editMark(cut bool) {
	level := o.currentLevel()
	rows := o.editTargets()
	clip := make([]mediaEntry, 0, len(rows))
	readonlyBlocked := false
	for _, entry := range rows {
		if cut && o.editRowBlocked(entry, level) {
			continue
		}
		if cut && o.editRowReadonly(entry, level) {
			readonlyBlocked = true
			continue
		}
		switch {
		case entry.kind == mediaEntrySong && (!cut || level.playlistID != 0):
			clip = append(clip, entry)
		case entry.kind == mediaEntryPlaylist:
			clip = append(clip, entry)
		case entry.kind == mediaEntryLocalFile, entry.kind == mediaEntryLocalDir:
			clip = append(clip, entry)
		case entry.kind == mediaEntryAlbum, entry.kind == mediaEntryArtist:
			clip = append(clip, entry)
		}
	}
	if len(clip) == 0 {
		if readonlyBlocked {
			o.setStatus(editReadonlyText())
			return
		}
		o.setStatus(uiText("No usable rows", "没有可操作的行"))
		return
	}
	o.editClip = editClipboard{entries: clip, cut: cut, sourceID: level.playlistID, levelKey: editLevelKey(*level)}
	if cut {
		o.setStatus(fmt.Sprintf(uiText("Cut %d items", "剪切 %d 项"), len(clip)))
		return
	}
	o.setStatus(fmt.Sprintf(uiText("Copy %d items", "复制 %d 项"), len(clip)))
}

// editPaste writes the clipboard into the current level. Songs join the
// playlist of the level and a cut also removes them from the source playlist.
// An album or an artist row brings its songs into the playlist or creates a
// playlist of its own name on the account playlist list. Playlists only paste
// into Local Music, which is the download module. A local directory row of the
// search picker downloads instead, the way the enter key does. No other level
// accepts a paste without a reason.
//
// editPaste 把剪贴板写入当前层。歌曲加入该层的歌单，剪切同时从源歌单移除。
// 专辑行或歌手行把它的歌曲带进歌单，或在账号歌单列表上建一个同名歌单。
// 歌单只粘贴进「本地音乐」，那是下载模块。搜索屏选择器里落在本地目录行上时
// 按下载处理，与确认键一致。其余层不接受粘贴时都会给出理由。
func (o *Media) editPaste() {
	if len(o.editClip.entries) == 0 {
		o.setStatus(uiText("Clipboard is empty", "剪贴板为空"))
		return
	}
	level := o.currentLevel()
	if isDailyRadarID(level.playlistID) {
		o.setStatus(uiText("Not available for Daily Recommendations and Personal Radar", "每日推荐与私人雷达不支持该操作"))
		return
	}
	if level.readonly {
		o.setStatus(editReadonlyText())
		return
	}
	if level.dirPath != "" {
		o.editPasteLocal()
		return
	}
	clip := o.editClip
	songs := make([]mediaEntry, 0, len(clip.entries))
	folders := make([]mediaEntry, 0, len(clip.entries))
	playlistRows := make([]mediaEntry, 0, len(clip.entries))
	playlists := 0
	localRows := 0
	for _, entry := range clip.entries {
		switch entry.kind {
		case mediaEntrySong:
			songs = append(songs, entry)
		case mediaEntryAlbum, mediaEntryArtist:
			folders = append(folders, entry)
		case mediaEntryPlaylist:
			playlistRows = append(playlistRows, entry)
			playlists++
		case mediaEntryLocalFile, mediaEntryLocalDir:
			localRows++
		}
	}
	target, targetReadonly := level.playlistID, level.readonly
	if target == 0 {
		if entry, ok := entryAtCursor(level); ok && entry.kind == mediaEntryPlaylist {
			target, targetReadonly = entry.trackID, entry.readonly
		}
	}
	if target != 0 {
		if isDailyRadarID(target) {
			o.setStatus(uiText("Not available for Daily Recommendations and Personal Radar", "每日推荐与私人雷达不支持该操作"))
			return
		}
		if targetReadonly {
			o.setStatus(editReadonlyText())
			return
		}
		o.pasteSongsInto(target, clip, songs, folders, playlists, localRows)
		return
	}
	if o.pickMode && len(songs)+len(playlistRows)+len(folders) > 0 {
		if entry, ok := entryAtCursor(level); ok && (entry.kind == mediaEntryLocalRoot || entry.kind == mediaEntryLocalDir) {
			o.editDownloadRows(entry.path, songs, playlistRows, folders)
			return
		}
	}
	if level.accountList {
		if playlists > 0 {
			o.setStatus(uiText("A playlist can only paste into Local Music", "歌单只能粘贴进「本地音乐」"))
			return
		}
		if localRows > 0 {
			o.setStatus(uiText("Local rows only paste into Local Music", "本地行只能粘贴进「本地音乐」"))
			return
		}
		if len(songs) > 0 {
			o.setStatus(uiText("Songs paste into a playlist", "歌曲只能粘贴进歌单"))
			return
		}
		if len(folders) == 0 {
			o.setStatus(uiText("Nothing to paste here", "此处没有可粘贴的内容"))
			return
		}
		for _, entry := range folders {
			o.editPasteNewPlaylist(entry)
		}
		return
	}
	if len(folders) > 0 {
		o.setStatus(uiText("An album or an artist pastes into a playlist, the playlist list or Local Music", "专辑或歌手只能粘贴进歌单、歌单列表或「本地音乐」"))
		return
	}
	if playlists > 0 {
		o.setStatus(uiText("A playlist can only paste into Local Music", "歌单只能粘贴进「本地音乐」"))
		return
	}
	if localRows > 0 {
		o.setStatus(uiText("Local rows only paste into Local Music", "本地行只能粘贴进「本地音乐」"))
		return
	}
	o.setStatus(uiText("Paste only works inside a playlist", "只能粘贴到歌单内"))
}

// pasteSongsInto writes songs and the songs of one album or artist into a
// playlist. A clipboard without songs reports what does not fit there.
//
// pasteSongsInto 把歌曲与专辑或歌手的歌曲写进歌单。剪贴板里没有歌曲时
// 报告什么放不进去。
func (o *Media) pasteSongsInto(target int64, clip editClipboard, songs, folders []mediaEntry, playlists, localRows int) {
	if len(songs) == 0 && len(folders) == 0 {
		if localRows > 0 {
			o.setStatus(uiText("Local rows cannot paste into a playlist", "本地行不能粘贴进歌单"))
			return
		}
		if playlists > 0 {
			o.setStatus(uiText("A playlist cannot paste into a playlist", "歌单不能粘贴进歌单"))
			return
		}
		o.setStatus(uiText("Nothing to paste here", "此处没有可粘贴的内容"))
		return
	}
	if len(folders) == 0 {
		o.editPasteSongs(target, clip, songs)
		return
	}
	pending := len(folders)
	for _, entry := range folders {
		take := func(rows []mediaEntry) {
			songs = append(songs, rows...)
			pending--
			if pending == 0 {
				o.editPasteSongs(target, clip, songs)
			}
		}
		switch entry.kind {
		case mediaEntryAlbum:
			o.pickFetchAlbum(entry, take)
		case mediaEntryArtist:
			o.pickFetchArtist(entry, take)
		}
	}
}

// editPasteSongs writes song rows into one playlist. A cut also removes them
// from the source playlist when the source is another playlist. It runs on
// the main thread and the network work runs in the background.
//
// editPasteSongs 把歌曲行写入一个歌单。剪切且源是另一个歌单时同时从源移除。
// 在主线程运行，网络工作在后台。
func (o *Media) editPasteSongs(target int64, clip editClipboard, songs []mediaEntry) {
	if clip.cut && clip.sourceID == target {
		o.editClip = editClipboard{}
		o.setStatus(uiText("Already in this playlist", "已在该歌单"))
		return
	}
	ids := make([]int64, 0, len(songs))
	for _, entry := range songs {
		ids = append(ids, entry.trackID)
	}
	moving := clip.cut && clip.sourceID != 0
	o.setStatus(uiText("Pasting…", "粘贴中…"))
	o.app.goSafe("paste songs", func() {
		addErr := o.client.PlaylistTracksAdd(target, ids)
		var removeErr error
		if addErr == nil && moving {
			removeErr = o.client.PlaylistTracksRemove(clip.sourceID, ids)
		}
		o.app.enqueueAction(func() {
			if addErr != nil {
				o.app.sendErrorNotification(uiText("Failed to paste: ", "粘贴失败：") + addErr.Error())
				o.setStatus(uiText("Failed to paste: ", "粘贴失败：") + addErr.Error())
				return
			}
			o.editAddSongRows(target, songs)
			o.editRefreshPlaylist(target)
			if clip.cut {
				o.editClip = editClipboard{}
				o.editDropMarks(clip.levelKey, songs)
			}
			feedback := fmt.Sprintf(uiText("Pasted %d songs", "已粘贴 %d 首"), len(songs))
			if moving {
				if removeErr == nil {
					o.editDropSongRows(clip.sourceID, ids)
					o.editRefreshPlaylist(clip.sourceID)
					feedback = fmt.Sprintf(uiText("Moved %d songs", "已移动 %d 首"), len(songs))
				} else {
					o.app.sendErrorNotification(uiText("Pasted, but the source playlist kept the songs: ", "已粘贴，但源歌单未移除：") + removeErr.Error())
					feedback = fmt.Sprintf(uiText("Pasted %d songs, the source removal failed", "已粘贴 %d 首，源歌单移除失败"), len(songs))
				}
			}
			o.finishPaste(feedback)
		})
	})
}

// finishPaste leaves the mode a paste ran in and shows its feedback: the
// picker returns to the search results and the playlist edit mode exits.
//
// finishPaste 退出粘贴所在的模式并显示反馈：选择器退回搜索结果，
// 歌单编辑模式退出。
func (o *Media) finishPaste(feedback string) {
	if o.pickMode {
		o.pickFinish(feedback)
		return
	}
	o.exitEditMode()
	o.setStatus(feedback)
}

// editPasteNewPlaylist pastes one album or artist row on the account
// playlist list: a playlist of the row's own name is created there and filled
// with its songs.
//
// editPasteNewPlaylist 把一个专辑行或歌手行粘贴到账号歌单列表上：
// 建一个该行同名的歌单并放入它的歌曲。
func (o *Media) editPasteNewPlaylist(entry mediaEntry) {
	take := func(songs []mediaEntry) {
		ids := make([]int64, 0, len(songs))
		for _, song := range songs {
			ids = append(ids, song.trackID)
		}
		if len(ids) == 0 {
			o.setStatus(uiText("Nothing to add", "没有可加入的内容"))
			return
		}
		o.setStatus(uiText("Creating playlist…", "新建歌单中…"))
		o.createPlaylistWithSongs(entry.name, ids, func(err error) {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to add: ", "加入失败：") + err.Error())
				o.setStatus(uiText("Failed to add: ", "加入失败：") + err.Error())
				return
			}
			feedback := fmt.Sprintf(uiText("Created playlist %s with %d songs", "已新建歌单 %s，加入 %d 首"), entry.name, len(ids))
			o.finishPaste(feedback)
		})
	}
	switch entry.kind {
	case mediaEntryAlbum:
		o.pickFetchAlbum(entry, take)
	case mediaEntryArtist:
		o.pickFetchArtist(entry, take)
	}
}

// editPasteLocal handles a paste on a local level. Local rows move or copy on
// disk and online songs, playlists, albums and artists download into the
// level: a song joins the directory and a playlist, an album or an artist
// gets a folder of its own name. A cut paste of online rows asks whether to
// copy instead, because a cut move into Local Music never exists.
//
// editPasteLocal 处理本地层上的粘贴。本地行在磁盘上移动或复制，在线歌曲、
// 歌单、专辑与歌手下载进该层：歌曲进目录，歌单、专辑或歌手进同名文件夹。
// 在线行的剪切粘贴询问是否改为复制，因为剪切挪进「本地音乐」不存在。
func (o *Media) editPasteLocal() {
	clip := o.editClip
	level := o.currentLevel()
	localRows := make([]mediaEntry, 0, len(clip.entries))
	songs := make([]mediaEntry, 0, len(clip.entries))
	playlists := make([]mediaEntry, 0, len(clip.entries))
	folders := make([]mediaEntry, 0, len(clip.entries))
	for _, entry := range clip.entries {
		switch entry.kind {
		case mediaEntryLocalFile, mediaEntryLocalDir:
			localRows = append(localRows, entry)
		case mediaEntrySong:
			songs = append(songs, entry)
		case mediaEntryPlaylist:
			playlists = append(playlists, entry)
		case mediaEntryAlbum, mediaEntryArtist:
			folders = append(folders, entry)
		}
	}
	if len(localRows) > 0 {
		o.editPasteLocalRows(localRows)
	}
	if len(songs) == 0 && len(playlists) == 0 && len(folders) == 0 {
		if len(localRows) == 0 {
			o.setStatus(uiText("Nothing to paste here", "此处没有可粘贴的内容"))
		}
		return
	}
	download := func() {
		o.editDownloadRows(level.dirPath, songs, playlists, folders)
		if clip.cut {
			o.editClip = editClipboard{}
			o.editSel = make(map[string]bool)
		}
	}
	if clip.cut {
		o.app.openConfirm(uiText("Cut into Local Music is not allowed. Copy instead?", "不允许剪切进本地音乐。改为复制吗？"), download)
		return
	}
	download()
}

// editDownloadRows queues online rows for download into one local directory.
// A song joins the directory and a playlist, an album or an artist gets a
// folder of its own name filled with its songs. A playlist, an album or an
// artist loads its songs first when they are not in the index yet.
//
// editDownloadRows 把在线行排进一个本地目录的下载队列。歌曲进目录，
// 歌单、专辑或歌手进同名文件夹，里面是它的歌曲。歌单、专辑或歌手的歌曲
// 不在索引里时先加载。
func (o *Media) editDownloadRows(dstDir string, songs []mediaEntry, playlists []mediaEntry, folders []mediaEntry) {
	tasks := make([]downloadTask, 0, len(songs))
	for _, entry := range songs {
		tasks = append(tasks, downloadTask{track: entry.track, folder: dstDir})
	}
	for _, entry := range playlists {
		folder := filepath.Join(dstDir, ncm.SanitizeFileName(entry.name))
		if filepath.Base(folder) == "." || filepath.Base(folder) == "" {
			folder = filepath.Join(dstDir, fmt.Sprintf("playlist-%d", entry.trackID))
		}
		pl := o.index.Playlist(entry.trackID)
		if pl != nil && pl.loaded {
			for _, track := range pl.tracks {
				tasks = append(tasks, downloadTask{track: track, folder: folder})
			}
			continue
		}
		playlistID := entry.trackID
		o.index.FetchTracks(o.client, playlistID, func(pl idxPlaylist, err error) {
			o.app.enqueueAction(func() {
				if err != nil {
					if o.noteMediaError(err) {
						return
					}
					o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
					o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
					return
				}
				queued := make([]downloadTask, 0, len(pl.tracks))
				for _, track := range pl.tracks {
					queued = append(queued, downloadTask{track: track, folder: folder})
				}
				o.download.start(queued)
			})
		})
	}
	for _, entry := range folders {
		folder := filepath.Join(dstDir, ncm.SanitizeFileName(entry.name))
		if filepath.Base(folder) == "." || filepath.Base(folder) == "" {
			folder = filepath.Join(dstDir, fmt.Sprintf("album-%d", entry.trackID))
		}
		take := func(rows []mediaEntry) {
			queued := make([]downloadTask, 0, len(rows))
			for _, row := range rows {
				queued = append(queued, downloadTask{track: row.track, folder: folder})
			}
			if len(queued) > 0 {
				o.download.start(queued)
			}
		}
		switch entry.kind {
		case mediaEntryAlbum:
			o.pickFetchAlbum(entry, take)
		case mediaEntryArtist:
			o.pickFetchArtist(entry, take)
		}
	}
	o.download.start(tasks)
	o.finishPaste(fmt.Sprintf(uiText("Downloading %d songs to %s", "开始下载 %d 首到 %s"), len(tasks), dstDir))
}

// editPasteLocalRows copies or moves local rows into the current local
// directory in the background. A cut moves the rows and drops their marks, a
// copy leaves everything in place. A name that already exists keeps its row.
//
// editPasteLocalRows 在后台把本地行复制或移动进当前本地目录。
// 剪切是移动并删除它们的标记，复制保持原样。目标已存在的行跳过。
func (o *Media) editPasteLocalRows(rows []mediaEntry) {
	level := o.currentLevel()
	clip := o.editClip
	dstDir := level.dirPath
	moving := clip.cut
	slots := o.localLevelSlots()
	o.setStatus(uiText("Pasting…", "粘贴中…"))
	o.app.goSafe("paste local rows", func() {
		doneRows := make([]mediaEntry, 0, len(rows))
		var firstErr error
		for _, row := range rows {
			dst := filepath.Join(dstDir, filepath.Base(row.path))
			if dst == row.path {
				continue
			}
			if fileExists(dst) {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %s", uiText("the name is already there", "目标已存在"), filepath.Base(row.path))
				}
				continue
			}
			var err error
			if moving {
				err = movePath(row.path, dst)
			} else {
				err = copyPath(row.path, dst)
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			doneRows = append(doneRows, row)
		}
		scanLocalLevels(slots)
		o.app.enqueueAction(func() {
			o.applyLocalLevelScans(slots)
			if moving {
				o.editClip = editClipboard{}
				o.editDropMarks(clip.levelKey, doneRows)
			}
			switch {
			case len(doneRows) == 0 && firstErr != nil:
				o.app.sendErrorNotification(uiText("Failed to paste: ", "粘贴失败：") + firstErr.Error())
			case firstErr != nil:
				o.app.sendErrorNotification(uiText("Part of the rows was not pasted: ", "部分行未粘贴：") + firstErr.Error())
				o.setStatus(fmt.Sprintf(uiText("Pasted %d rows, %d failed", "已粘贴 %d 行，%d 行失败"), len(doneRows), len(rows)-len(doneRows)))
			default:
				o.setStatus(fmt.Sprintf(uiText("Pasted %d rows", "已粘贴 %d 行"), len(doneRows)))
			}
			o.redraw()
		})
	})
}

// editDelete removes song rows from their playlist, deletes playlist rows and
// removes local rows from the disk after a confirmation prompt. Deleting a
// favorited playlist row runs as an unsubscribe against NetEase. Playlists of
// the root level never delete. The rows that succeed take their marks with
// them, marks of other rows stay.
//
// editDelete 从歌单移除歌曲行、删除歌单行，并在确认提示后从磁盘删除本地行。
// 删除收藏的歌单行时，向网易云执行取消收藏。根层的歌单不删除。
// 成功的行连同它们的标记一起消失，其他行的标记保留。
func (o *Media) editDelete() {
	level := o.currentLevel()
	rows := o.editTargets()
	songRows := make([]mediaEntry, 0, len(rows))
	playlistRows := make([]mediaEntry, 0, len(rows))
	localRows := make([]mediaEntry, 0, len(rows))
	rootBlocked := false
	readonlyBlocked := false
	for _, entry := range rows {
		if o.editRowBlocked(entry, level) {
			continue
		}
		switch {
		case entry.kind == mediaEntrySong && level.playlistID != 0:
			if o.editRowReadonly(entry, level) {
				readonlyBlocked = true
				continue
			}
			songRows = append(songRows, entry)
		case entry.kind == mediaEntryPlaylist:
			if level.pinAccount {
				rootBlocked = true
				continue
			}
			playlistRows = append(playlistRows, entry)
		case entry.kind == mediaEntryLocalFile, entry.kind == mediaEntryLocalDir:
			localRows = append(localRows, entry)
		case o.editRowReadonly(entry, level):
			readonlyBlocked = true
		}
	}
	if len(songRows) == 0 && len(playlistRows) == 0 && len(localRows) == 0 {
		switch {
		case rootBlocked:
			o.setStatus(uiText("Playlists of the root level cannot be deleted", "根层的歌单不能删除"))
		case readonlyBlocked:
			o.setStatus(editReadonlyText())
		default:
			o.setStatus(uiText("No usable rows", "没有可操作的行"))
		}
		return
	}
	parts := make([]string, 0, 3)
	if len(songRows) > 0 {
		parts = append(parts, fmt.Sprintf(uiText("%d songs", "%d 首歌曲"), len(songRows)))
	}
	if len(playlistRows) > 0 {
		parts = append(parts, fmt.Sprintf(uiText("%d playlists", "%d 个歌单"), len(playlistRows)))
	}
	if len(localRows) > 0 {
		parts = append(parts, fmt.Sprintf(uiText("%d local items", "%d 个本地条目"), len(localRows)))
	}
	question := fmt.Sprintf(uiText("Delete %s?", "删除 %s？"), strings.Join(parts, uiText(", ", "、")))
	sourceID := level.playlistID
	levelKey := editLevelKey(*level)
	o.app.openConfirm(question, func() {
		o.editDeleteRun(sourceID, levelKey, songRows, playlistRows, localRows)
	})
}

// editDeleteRun removes songs from one playlist, deletes or unfavorites
// playlists and removes local rows from the disk in the background, then
// applies whatever part succeeded and reports the rest.
//
// editDeleteRun 在后台从一个歌单移除歌曲、删除或取消收藏歌单、从磁盘删除本地行，
// 随后应用成功的部分并上报其余失败。
func (o *Media) editDeleteRun(sourceID int64, levelKey string, songRows, playlistRows, localRows []mediaEntry) {
	songIDs := make([]int64, 0, len(songRows))
	for _, entry := range songRows {
		songIDs = append(songIDs, entry.trackID)
	}
	o.setStatus(uiText("Deleting…", "删除中…"))
	o.app.goSafe("delete rows", func() {
		var songErr error
		if len(songIDs) > 0 {
			songErr = o.client.PlaylistTracksRemove(sourceID, songIDs)
		}
		deleted := make(map[int64]bool, len(playlistRows))
		var playlistErr error
		for _, entry := range playlistRows {
			var err error
			if entry.readonly {
				err = o.client.PlaylistUnsubscribe(entry.trackID)
			} else {
				err = o.client.PlaylistDelete(entry.trackID)
			}
			if err != nil {
				playlistErr = err
				continue
			}
			deleted[entry.trackID] = true
		}
		deletedLocal := make([]mediaEntry, 0, len(localRows))
		var localErr error
		for _, row := range localRows {
			if err := removePath(row.path); err != nil {
				localErr = err
				continue
			}
			deletedLocal = append(deletedLocal, row)
		}
		o.app.enqueueAction(func() {
			if songErr == nil && len(songIDs) > 0 {
				o.editDropSongRows(sourceID, songIDs)
				o.editRefreshPlaylist(sourceID)
				o.editDropMarks(levelKey, songRows)
			}
			if len(deleted) > 0 {
				deletedIDs := make([]int64, 0, len(deleted))
				deletedRows := make([]mediaEntry, 0, len(deleted))
				for _, entry := range playlistRows {
					if !deleted[entry.trackID] {
						continue
					}
					deletedIDs = append(deletedIDs, entry.trackID)
					deletedRows = append(deletedRows, entry)
				}
				o.editDropEntityRows(mediaEntryPlaylist, deletedIDs)
				for _, id := range deletedIDs {
					o.index.RemovePlaylist(id)
				}
				o.rebuildRoot()
				o.editDropMarksEverywhere(deletedRows)
			}
			report := func() {
				switch {
				case songErr != nil:
					o.app.sendErrorNotification(uiText("Failed to delete: ", "删除失败：") + songErr.Error())
				case playlistErr != nil:
					o.app.sendErrorNotification(uiText("Part of the playlists was not deleted: ", "部分歌单未删除：") + playlistErr.Error())
					o.setStatus(uiText("Deleted part of the selection", "已删除其中一部分"))
				case localErr != nil:
					o.app.sendErrorNotification(uiText("Part of the local items was not deleted: ", "部分本地条目未删除：") + localErr.Error())
					o.setStatus(uiText("Deleted part of the selection", "已删除其中一部分"))
				default:
					o.setStatus(uiText("Deleted", "已删除"))
				}
				o.redraw()
			}
			if len(deletedLocal) > 0 {
				o.editDropMarks(levelKey, deletedLocal)
				o.refreshLocalLevelsAsync(report)
				return
			}
			report()
		})
	})
}

// deleteFavEntry deletes the favorited playlist or the album under the cursor
// of a search result level: against NetEase the delete runs as an unsubscribe
// and the row leaves the results on success. Every other row refuses it with a
// reason. Daily recommendations and the personal radar never take part.
//
// deleteFavEntry 删除搜索结果层光标处的收藏歌单或专辑：删除在网易云执行为
// 取消收藏，成功后该行离开结果列表。其余行拒绝执行并给出理由。
// 每日推荐与私人雷达永不参与。
func (o *Media) deleteFavEntry() {
	level := o.currentLevel()
	entry, ok := entryAtCursor(level)
	if !ok {
		return
	}
	album := false
	switch {
	case entry.kind == mediaEntryAlbum:
		album = true
	case entry.kind == mediaEntryPlaylist && entry.readonly && !isDailyRadarID(entry.trackID):
	default:
		o.setStatus(uiText("Only a favorited playlist or album can be deleted here", "此处只能删除收藏的歌单或专辑"))
		return
	}
	o.app.openConfirm(fmt.Sprintf(uiText("Delete %s?", "删除 %s？"), entry.name), func() {
		o.deleteFavRun(entry, album)
	})
}

// deleteFavRun unfavorites one playlist or album in the background and drops
// its rows everywhere on success, reporting the failure otherwise.
//
// deleteFavRun 在后台取消收藏一个歌单或专辑，成功后移除其全部行，失败则上报。
func (o *Media) deleteFavRun(entry mediaEntry, album bool) {
	o.setStatus(uiText("Deleting…", "删除中…"))
	o.app.goSafe("delete favorite", func() {
		var err error
		if album {
			err = o.client.AlbumUnsubscribe(entry.trackID)
		} else {
			err = o.client.PlaylistUnsubscribe(entry.trackID)
		}
		o.app.enqueueAction(func() {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to delete: ", "删除失败：") + err.Error())
				o.setStatus(uiText("Failed to delete: ", "删除失败：") + err.Error())
				return
			}
			o.editDropEntityRows(entry.kind, []int64{entry.trackID})
			if entry.kind == mediaEntryPlaylist {
				o.index.RemovePlaylist(entry.trackID)
				o.rebuildRoot()
			}
			o.setStatus(uiText("Deleted", "已删除"))
			o.redraw()
		})
	})
}

// editDropMarks removes the marks of the given rows inside one level.
//
// editDropMarks 删除一个层里给定行的标记。
func (o *Media) editDropMarks(levelKey string, entries []mediaEntry) {
	for _, entry := range entries {
		delete(o.editSel, levelKey+"\x00"+editEntryPart(entry))
	}
}

// editDropMarksEverywhere removes every mark of the given rows whatever level
// holds them, so a deleted playlist leaves no mark behind.
//
// editDropMarksEverywhere 删除给定行在任意层里的标记，
// 使删除的歌单不留残留标记。
func (o *Media) editDropMarksEverywhere(entries []mediaEntry) {
	suffixes := make([]string, 0, len(entries))
	for _, entry := range entries {
		suffixes = append(suffixes, "\x00"+editEntryPart(entry))
	}
	for key := range o.editSel {
		for _, suffix := range suffixes {
			if strings.HasSuffix(key, suffix) {
				delete(o.editSel, key)
				break
			}
		}
	}
}

// editAddSongRows appends song rows to every level of one playlist, skipping
// the songs the level already lists.
//
// editAddSongRows 给一个歌单的各层追加歌曲行，跳过该层已有的歌。
func (o *Media) editAddSongRows(id int64, songs []mediaEntry) {
	o.editUpdatePlaylistRows(id, func(rows []mediaEntry) []mediaEntry {
		seen := make(map[int64]bool, len(rows))
		for _, row := range rows {
			if row.kind == mediaEntrySong {
				seen[row.trackID] = true
			}
		}
		out := append([]mediaEntry(nil), rows...)
		for _, song := range songs {
			if seen[song.trackID] {
				continue
			}
			seen[song.trackID] = true
			out = append(out, song)
		}
		return out
	})
}

// editDropSongRows removes song rows from every level of one playlist.
//
// editDropSongRows 从一个歌单的各层移除歌曲行。
func (o *Media) editDropSongRows(id int64, trackIDs []int64) {
	drop := make(map[int64]bool, len(trackIDs))
	for _, trackID := range trackIDs {
		drop[trackID] = true
	}
	o.editUpdatePlaylistRows(id, func(rows []mediaEntry) []mediaEntry {
		out := make([]mediaEntry, 0, len(rows))
		for _, row := range rows {
			if row.kind == mediaEntrySong && drop[row.trackID] {
				continue
			}
			out = append(out, row)
		}
		return out
	})
}

// editDropEntityRows removes rows of one kind and the given ids from every
// level and from the online result caches, so a deleted or unfavorited
// playlist or album leaves no row behind anywhere.
//
// editDropEntityRows 从各层与在线结果缓存中移除给定类型与 id 的行，
// 使已删除或已取消收藏的歌单与专辑在任何地方都不留行。
func (o *Media) editDropEntityRows(kind int, trackIDs []int64) {
	drop := make(map[int64]bool, len(trackIDs))
	for _, id := range trackIDs {
		drop[id] = true
	}
	for i := range o.levels {
		level := &o.levels[i]
		rows := levelSource(level)
		out := make([]mediaEntry, 0, len(rows))
		changed := false
		for _, row := range rows {
			if row.kind == kind && drop[row.trackID] {
				changed = true
				continue
			}
			out = append(out, row)
		}
		if !changed {
			continue
		}
		level.setLevelEntries(out)
		o.rebuildLevelEntries(level, true)
	}
	if data := o.searchData; data != nil {
		switch kind {
		case mediaEntryPlaylist:
			kept := make([]ncm.PlaylistItem, 0, len(data.playlists))
			for _, pl := range data.playlists {
				if !drop[pl.ID] {
					kept = append(kept, pl)
				}
			}
			data.playlists = kept
		case mediaEntryAlbum:
			kept := make([]ncm.AlbumItem, 0, len(data.albums))
			for _, al := range data.albums {
				if !drop[al.ID] {
					kept = append(kept, al)
				}
			}
			data.albums = kept
		}
	}
	for _, load := range o.artistAlbums {
		rows := load.rows
		out := make([]mediaEntry, 0, len(rows))
		for _, row := range rows {
			if row.kind == kind && drop[row.trackID] {
				continue
			}
			out = append(out, row)
		}
		load.rows = out
	}
}

// editUpdatePlaylistRows rewrites the rows of every level of one playlist.
//
// editUpdatePlaylistRows 重写一个歌单各层的行。
func (o *Media) editUpdatePlaylistRows(id int64, update func([]mediaEntry) []mediaEntry) {
	for i := range o.levels {
		level := &o.levels[i]
		if level.playlistID != id {
			continue
		}
		level.setLevelEntries(update(levelSource(level)))
		o.rebuildLevelEntries(level, true)
	}
}

// editRefreshPlaylist re-fetches one playlist and repaints its levels with the
// server state.
//
// editRefreshPlaylist 重新取一个歌单，用服务端状态重画其各层。
func (o *Media) editRefreshPlaylist(id int64) {
	o.index.RefreshTracks(o.client, id, func(pl idxPlaylist, err error) {
		if err != nil {
			return
		}
		o.app.enqueueAction(func() {
			entries := songEntries(pl)
			o.editUpdatePlaylistRows(id, func([]mediaEntry) []mediaEntry { return entries })
			o.redraw()
		})
	})
}

// editFooterText builds the footer line of the playlist edit mode: the mode
// name, the marked row count of the current level and the clipboard state.
//
// editFooterText 生成歌单编辑模式的页脚行：模式名、当前层的已标记行数与
// 剪贴板状态。
func (o *Media) editFooterText() string {
	parts := make([]string, 0, 3)
	if o.pickMode {
		parts = append(parts, uiText("Add to", "收藏到"))
	} else {
		parts = append(parts, uiText("Playlist edit mode", "歌单编辑模式"))
	}
	prefix := editLevelKey(*o.currentLevel()) + "\x00"
	marked := 0
	for key := range o.editSel {
		if strings.HasPrefix(key, prefix) {
			marked++
		}
	}
	if marked > 0 {
		parts = append(parts, fmt.Sprintf(uiText("Marked %d", "已标记 %d"), marked))
	}
	if len(o.editClip.entries) > 0 {
		mode := uiText("copy", "复制")
		if o.editClip.cut {
			mode = uiText("cut", "剪切")
		}
		parts = append(parts, fmt.Sprintf(uiText("Clipboard %d (%s)", "剪贴板 %d（%s）"), len(o.editClip.entries), mode))
	}
	return strings.Join(parts, " | ")
}

// editSourceRow finds the row the current level came from: the playlist row of
// its playlist or the local row of its directory. It reports -1 when the
// parent level holds no such row.
//
// editSourceRow 找到当前层来源的行：它歌单的歌单行或它目录的本地行。
// 上级层没有这样的行时返回 -1。
func editSourceRow(parent, current mediaLevel) int {
	for i, entry := range parent.entries {
		if current.playlistID != 0 && entry.kind == mediaEntryPlaylist && entry.trackID == current.playlistID {
			return i
		}
		if current.dirPath != "" && entry.path == current.dirPath {
			return i
		}
	}
	return -1
}

// editDisplayLevels returns the levels the edit mode shows: the same chain of
// levels as the media tree, so entering the edit mode moves no divider and
// only the theme color changes. The parent level keeps its cursor on the row
// the current level came from, the same highlight yazi shows.
//
// editDisplayLevels 返回编辑模式显示的层级：与媒体库树相同的整条层链，
// 进入编辑模式时分隔线不动，只换主题色。上级层的光标停在当前层来源的
// 那一行，与 yazi 的高亮一致。
func (o *Media) editDisplayLevels() []mediaLevel {
	levels := make([]mediaLevel, len(o.levels))
	copy(levels, o.levels)
	if len(levels) >= 2 {
		last := len(levels) - 1
		levels[last-1].cursor = editSourceRow(levels[last-1], levels[last])
	}
	return levels
}
