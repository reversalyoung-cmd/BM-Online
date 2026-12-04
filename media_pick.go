package main

import (
	"fmt"
	"path/filepath"

	"bm-online/ncm"
)

// The media tree picker of the search screen. Pressing the playlist edit key
// on a search result opens the media library tree to the right of the search
// results, with that result already selected. Moving right descends into the
// tree, enter lands the selection on the level under the cursor, and esc
// closes the tree and puts the cursor back on the search result. Every other
// key behaves the way the playlist edit mode behaves.
//
// 搜索屏的媒体树选择器。在搜索结果上按歌单编辑键会打开媒体库树，树位于搜索
// 结果右侧，且该结果已被选中。向右进入下一层，enter 把选中项落到光标所在的层，
// esc 关闭树并把光标放回搜索结果。其余按键与歌单编辑模式一致。

// enterPickMode opens the media tree picker with the search result under the
// cursor already selected and copied into the clipboard, so the paste key
// lands it on the target under the cursor at once. Only a song, a playlist, an
// album or an artist can be picked.
//
// enterPickMode 打开媒体树选择器，光标处的搜索结果已被选中并放进剪贴板，
// 按粘贴键即可把它落到光标处的目标上。只有歌曲、歌单、专辑与歌手可以被选中。
func (o *Media) enterPickMode() {
	if o.view != onlineViewSearch {
		o.setStatus(uiText("The picker opens on the search screen only", "选择器只在搜索屏打开"))
		return
	}
	if len(o.levels) == 0 {
		o.setStatus(uiText("Search first", "请先搜索"))
		return
	}
	level := o.currentLevel()
	entry, ok := entryAtCursor(level)
	if !ok {
		return
	}
	switch entry.kind {
	case mediaEntrySong, mediaEntryPlaylist, mediaEntryAlbum, mediaEntryArtist:
	default:
		o.setStatus(uiText("Pick a song, a playlist, an album or an artist first", "请先选中一首歌、一个歌单、一个专辑或一个歌手"))
		return
	}
	o.pickEntry = entry
	o.pickMode = true
	o.pickBaseLevels = len(o.levels)
	if o.editSel == nil {
		o.editSel = make(map[string]bool)
	}
	o.editSel[editMarkKey(*level, entry)] = true
	o.editClip = editClipboard{entries: []mediaEntry{entry}, cut: false, sourceID: 0, levelKey: editLevelKey(*level)}
	o.pickWidths = nil
	o.pickWidthScreen = 0
	o.levels = append(o.levels, o.buildPickRootLevel())
	o.rebuildLevelEntries(o.currentLevel(), false)
	o.setStatus("")
	o.redraw()
}

// buildPickRootLevel builds the media tree root for the picker: the same root
// the tree view uses, without the account row. The root marker stays on, so
// the rows of the root level keep the deletion protection of the tree root.
//
// buildPickRootLevel 为选择器构建媒体库树根：与树视图同一个根，去掉账号行。
// 根层标记保留，根层的行因此与树根一样受删除保护。
func (o *Media) buildPickRootLevel() mediaLevel {
	root := o.buildRootLevel()
	rows := make([]mediaEntry, 0, len(root.entries))
	for _, entry := range root.entries {
		if entry.kind == mediaEntryAccount {
			continue
		}
		rows = append(rows, entry)
	}
	root.setLevelEntries(rows)
	return root
}

// exitPickMode closes the tree picker and puts the cursor back on the search
// result it started from. Every tree level opened after it is dropped at once.
//
// exitPickMode 关闭树选择器，把光标放回起点所在的搜索结果。
// 之后打开的树层一次性全部丢弃。
func (o *Media) exitPickMode() {
	if o.pickBaseLevels > 0 && len(o.levels) > o.pickBaseLevels {
		o.levels = o.levels[:o.pickBaseLevels]
	}
	o.pickEntry = mediaEntry{}
	o.pickMode = false
	o.pickBaseLevels = 0
	o.editSel = nil
	o.editClip = editClipboard{}
	o.pickWidths = nil
	o.pickWidthScreen = 0
	o.cancelCreate()
	o.searchMode = searchNone
	o.searchQuery = ""
	o.setStatus("")
	o.redraw()
}

// handlePickKey processes one key press while the tree picker is open.
//
// handlePickKey 处理树选择器打开时的一次按键。
func (o *Media) handlePickKey(key rune) {
	if o.createActive {
		o.handleCreateKey(key)
		o.redraw()
		return
	}
	edit := GlobalConfig.Keymap.Media.Edit
	switch {
	case IsKey(key, edit.Exit):
		o.exitPickMode()
	case IsKey(key, edit.Cut):
		o.editMark(true)
	case IsKey(key, edit.Copy):
		o.editMark(false)
	case IsKey(key, edit.Paste):
		o.pickPaste()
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
	case IsKey(key, GlobalConfig.Keymap.Media.NavEnterDir):
		o.enterLayer()
	case IsKey(key, GlobalConfig.Keymap.Media.NavExitDir):
		o.pickBack()
	case IsKey(key, GlobalConfig.Keymap.Media.Sort):
		o.cycleSortMode()
	case IsKey(key, GlobalConfig.Keymap.Media.NameDisplay):
		o.cycleNameDisplayMode()
	case IsKey(key, GlobalConfig.Keymap.Media.PlaySong):
		o.pickCommit()
	}
	o.redraw()
}

// Picker column roles: the search result list, the picker root and every other
// column. Each role has its own floor, so the result list gets room while the
// root list shrinks to its names.
//
// 选择器列角色：搜索结果列、选择器根列，以及其余列。每个角色有自己的下限，
// 结果列拿到空间，根列收缩到名字所需的宽度。
const (
	pickRoleNav = iota
	pickRoleRoot
	pickRoleGroup
)

// pickColumnWidth returns the frozen width of one picker column. The width is
// measured when the column first shows, widened by the role floor, and kept
// until the window resizes, so adding a song or a playlist row never moves the
// columns. The root list of the picker takes exactly its names, the search
// result list takes a quarter of the window, and every other column keeps a
// sixth. A width never passes a third of the window.
//
// pickColumnWidth 返回选择器一列的冻结宽度。列首次出现时测量，按角色下限放宽，
// 保留到窗口尺寸变化为止，加歌或加歌单行都不会移动列。选择器根列只取名字所需的
// 宽度，搜索结果列取窗口的四分之一，其余列取六分之一。宽度不超过窗口的三分之一。
func (o *Media) pickColumnWidth(index, measured, w, floor, role int) int {
	if o.pickWidths == nil || o.pickWidthScreen != w {
		o.pickWidths = make(map[int]int)
		o.pickWidthScreen = w
	}
	key := index*8 + role
	if width, ok := o.pickWidths[key]; ok {
		return width
	}
	width := max(measured, floor, 1)
	width = min(width, max(w/3, floor))
	o.pickWidths[key] = width
	return width
}

// pickPaste handles the paste key of the picker. A song result pastes from the
// clipboard, so the target under the cursor follows the edit mode rules. An
// album, an artist or a playlist result commits the way the enter key does.
// A row copied inside the picker pastes from the clipboard instead, whatever
// the result was.
//
// pickPaste 处理选择器的粘贴键。歌曲结果从剪贴板粘贴，光标处的目标按编辑
// 模式规则处理。专辑、歌手与歌单结果按 enter 键的方式提交。
// 在选择器内复制过别的行时，不论起点是什么结果都改为从剪贴板粘贴。
func (o *Media) pickPaste() {
	if o.pickEntry.kind == mediaEntrySong || !o.pickClipboardHoldsPick() {
		o.editPaste()
		return
	}
	o.pickCommit()
}

// pickClipboardHoldsPick reports whether the clipboard still holds the result
// the picker started with. Copying another row inside the picker replaces it.
//
// pickClipboardHoldsPick 报告剪贴板是否仍是选择器起点的结果。
// 在选择器内复制别的行会替换它。
func (o *Media) pickClipboardHoldsPick() bool {
	clip := o.editClip
	if clip.cut || len(clip.entries) != 1 {
		return false
	}
	return editEntryPart(clip.entries[0]) == editEntryPart(o.pickEntry)
}

// pickBack steps one level outward inside the tree picker. At the root level
// it closes the picker and puts the cursor back on the search results; only
// the search key reopens the search bar.
//
// pickBack 在树选择器内向外退回一层。根层处关闭选择器，光标回到搜索结果；
// 只有搜索键才重新打开搜索栏。
func (o *Media) pickBack() {
	if len(o.levels) > o.pickBaseLevels+1 {
		o.popLevel()
		return
	}
	o.exitPickMode()
}

// pickFinish closes the tree picker and reports what the commit did. The
// feedback outlives the mode that produced it, so the search screen shows it
// after the picker is gone.
//
// pickFinish 关闭树选择器并报告提交做了什么。反馈比产生它的模式活得久，
// 选择器消失后搜索屏仍显示它。
func (o *Media) pickFinish(feedback string) {
	o.exitPickMode()
	o.setStatus(feedback)
	o.redraw()
}

// pickCommit lands the selected search result on the level under the cursor: a
// playlist level takes it into that playlist, a local directory downloads it
// there. A playlist or an album download opens a folder of its own name under
// that directory; a song lands there directly.
//
// pickCommit 把选中的搜索结果落到光标所在的层：歌单层把它加入该歌单，
// 本地目录把它下载到那里。歌单或专辑下载在该目录下建一个同名文件夹，
// 歌曲直接落在该目录。
// pickCommit lands the selected search result on the target under the cursor:
// a playlist row or a playlist level takes the result into that playlist, a
// local directory row or a local level takes it down to that directory. The
// commit works on the folder row directly, so the target never needs an extra
// level before it is confirmed.
//
// pickCommit 把选中的搜索结果落到光标处的目标上：歌单行或歌单层把结果加进
// 该歌单，本地目录行或目录层把结果下到该目录。直接落在文件夹行上即可提交，
// 不需要先进一层再确认。
// pickCommit lands the selected search result on the target under the cursor:
// a playlist row or a playlist level takes the result into that playlist, a
// local directory row or a local level takes it down to that directory, and
// an album or an artist result on the account playlist list creates a
// playlist of its own name there. The commit works on the folder row directly,
// so the target never needs an extra level before it is confirmed.
//
// pickCommit 把选中的搜索结果落到光标处的目标上：歌单行或歌单层把结果加进
// 该歌单，本地目录行或目录层把结果下到该目录，专辑或歌手结果落在账号歌单
// 列表上时建一个同名歌单。直接落在文件夹行上即可提交，不需要先进一层再确认。
func (o *Media) pickCommit() {
	level := o.currentLevel()
	entry, hasEntry := entryAtCursor(level)
	switch {
	case isDailyRadarID(level.playlistID):
		o.setStatus(uiText("Not available for Daily Recommendations and Personal Radar", "每日推荐与私人雷达不支持该操作"))
	case level.readonly:
		o.setStatus(editReadonlyText())
	case level.dirPath != "":
		o.pickDownload(level.dirPath)
	case level.playlistID != 0:
		o.pickAddToPlaylist(level.playlistID)
	case hasEntry && isDailyRadarID(entry.trackID):
		o.setStatus(uiText("Not available for Daily Recommendations and Personal Radar", "每日推荐与私人雷达不支持该操作"))
	case hasEntry && entry.kind == mediaEntryPlaylist && entry.readonly:
		o.setStatus(editReadonlyText())
	case hasEntry && (entry.kind == mediaEntryLocalRoot || entry.kind == mediaEntryLocalDir):
		o.pickDownload(entry.path)
	case hasEntry && entry.kind == mediaEntryPlaylist:
		o.pickAddToPlaylist(entry.trackID)
	case level.accountList && (o.pickEntry.kind == mediaEntryAlbum || o.pickEntry.kind == mediaEntryArtist):
		o.pickCreatePlaylist()
	default:
		o.setStatus(uiText("Land on a playlist or a local directory", "请停在歌单或本地目录上"))
	}
}

// pickDownload queues the selected result for download into one directory. A
// playlist, an album or an artist result opens a folder of its own name and
// fills it with the songs of that result; a song result is downloaded on its
// own.
//
// pickDownload 把选中的结果排进下载队列，落到一个目录。歌单、专辑或歌手
// 结果建一个同名文件夹，里面是该结果的全部歌曲；歌曲结果单独下载。
func (o *Media) pickDownload(dstDir string) {
	entry := o.pickEntry
	switch entry.kind {
	case mediaEntrySong:
		o.download.start([]downloadTask{{track: entry.track, folder: dstDir}})
		o.pickFinish(fmt.Sprintf(uiText("Downloading 1 song to %s", "开始下载 1 首到 %s"), dstDir))
	case mediaEntryPlaylist:
		o.pickFetchPlaylist(entry, func(songs []mediaEntry) {
			o.pickDownloadSongs(dstDir, entry.name, songs)
		})
	case mediaEntryAlbum:
		o.pickFetchAlbum(entry, func(songs []mediaEntry) {
			o.pickDownloadSongs(dstDir, entry.name, songs)
		})
	case mediaEntryArtist:
		o.pickFetchArtist(entry, func(songs []mediaEntry) {
			o.pickDownloadSongs(dstDir, entry.name, songs)
		})
	}
}

// pickDownloadSongs queues the songs of one playlist or album result into a
// folder of its own name under the destination directory.
//
// pickDownloadSongs 把一个歌单或专辑结果的歌曲排进下载队列，
// 落到目标目录下的同名文件夹。
func (o *Media) pickDownloadSongs(dstDir, name string, songs []mediaEntry) {
	folder := filepath.Join(dstDir, ncm.SanitizeFileName(name))
	queued := make([]downloadTask, 0, len(songs))
	for _, song := range songs {
		queued = append(queued, downloadTask{track: song.track, folder: folder})
	}
	if len(queued) == 0 {
		o.setStatus(uiText("Nothing to download", "没有可下载的内容"))
		return
	}
	o.download.start(queued)
	o.pickFinish(fmt.Sprintf(uiText("Downloading %d songs to %s", "开始下载 %d 首到 %s"), len(queued), folder))
}

// pickAddToPlaylist adds the selected result to one playlist. A song result
// is added on its own; a playlist, an album or an artist result brings its
// songs.
//
// pickAddToPlaylist 把选中的结果加入一个歌单。歌曲结果单独加入；
// 歌单、专辑或歌手结果带上它的歌曲。
func (o *Media) pickAddToPlaylist(target int64) {
	entry := o.pickEntry
	name := entry.name
	switch entry.kind {
	case mediaEntrySong:
		o.pickAddSongs(target, name, []mediaEntry{entry})
	case mediaEntryPlaylist:
		o.pickFetchPlaylist(entry, func(songs []mediaEntry) {
			o.pickAddSongs(target, name, songs)
		})
	case mediaEntryAlbum:
		o.pickFetchAlbum(entry, func(songs []mediaEntry) {
			o.pickAddSongs(target, name, songs)
		})
	case mediaEntryArtist:
		o.pickFetchArtist(entry, func(songs []mediaEntry) {
			o.pickAddSongs(target, name, songs)
		})
	}
}

// pickAddSongs writes the given songs into one playlist and repaints every
// level of that playlist. It runs on the main thread.
//
// pickAddSongs 把给定歌曲写入一个歌单，并重画该歌单的每一层。在主线程运行。
// pickAddSongs writes the given songs into one playlist and repaints every
// level of that playlist. Songs already in the playlist are reported as
// already there and never sent to the server. It runs on the main thread.
//
// pickAddSongs 把给定歌曲写入一个歌单，并重画该歌单的每一层。已在歌单里的
// 歌报告为已有，不再送服务端。在主线程运行。
func (o *Media) pickAddSongs(target int64, name string, songs []mediaEntry) {
	ids := make([]int64, 0, len(songs))
	added := make([]mediaEntry, 0, len(songs))
	dupes := 0
	inside := make(map[int64]bool)
	if pl := o.index.Playlist(target); pl != nil && pl.loaded {
		for _, track := range pl.tracks {
			inside[track.id] = true
		}
	}
	for _, song := range songs {
		if inside[song.trackID] {
			dupes++
			continue
		}
		ids = append(ids, song.trackID)
		added = append(added, song)
	}
	if len(ids) == 0 {
		if dupes > 0 {
			o.pickFinish(uiText("Already in the playlist", "已有"))
			return
		}
		o.setStatus(uiText("Nothing to add", "没有可加入的内容"))
		return
	}
	o.app.goSafe("add to playlist", func() {
		err := o.client.PlaylistTracksAdd(target, ids)
		o.app.enqueueAction(func() {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to add: ", "加入失败：") + err.Error())
				o.setStatus(uiText("Failed to add: ", "加入失败：") + err.Error())
				return
			}
			o.editAddSongRows(target, added)
			o.editRefreshPlaylist(target)
			if dupes > 0 {
				o.pickFinish(fmt.Sprintf(uiText("Added %d songs, %d already there", "已加入 %d 首，%d 首已有"), len(ids), dupes))
				return
			}
			o.pickFinish(fmt.Sprintf(uiText("Added %d songs from %s", "已加入 %d 首，来自 %s"), len(ids), name))
		})
	})
}

// pickFetchPlaylist hands the songs of one playlist result to the callback,
// loading the playlist first when it is not in the index yet. The callback runs
// on the main thread.
//
// pickFetchPlaylist 把一个歌单结果的歌曲交给回调，索引里还没有该歌单时先加载。
// 回调在主线程运行。
func (o *Media) pickFetchPlaylist(entry mediaEntry, take func([]mediaEntry)) {
	if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && !pl.stale {
		take(songEntries(*pl))
		return
	}
	o.index.FetchTracks(o.client, entry.trackID, func(pl idxPlaylist, err error) {
		o.app.enqueueAction(func() {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
				o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
				return
			}
			take(songEntries(pl))
		})
	})
}

// pickFetchAlbum hands the songs of one album result to the callback. The
// album songs are not in the index, so they are fetched first. The callback
// runs on the main thread.
//
// pickFetchAlbum 把一个专辑结果的歌曲交给回调。专辑歌曲不在索引里，先取回。
// 回调在主线程运行。
func (o *Media) pickFetchAlbum(entry mediaEntry, take func([]mediaEntry)) {
	o.app.goSafe("load playlist rows", func() {
		_, songs, err := o.client.AlbumDetail(entry.trackID)
		o.app.enqueueAction(func() {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
				o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
				return
			}
			take(o.searchSongEntries(songs))
		})
	})
}

// pickFetchArtist hands the hot songs of one artist result to the callback.
// The callback runs on the main thread.
//
// pickFetchArtist 把一个歌手结果的热门歌曲交给回调。回调在主线程运行。
func (o *Media) pickFetchArtist(entry mediaEntry, take func([]mediaEntry)) {
	o.app.goSafe("load album rows", func() {
		songs, err := o.client.ArtistHotSongs(entry.trackID)
		o.app.enqueueAction(func() {
			if err != nil {
				if o.noteMediaError(err) {
					return
				}
				o.app.sendErrorNotification(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
				o.setStatus(uiText("Failed to load: ", "加载失败：") + entry.name + ": " + err.Error())
				return
			}
			take(o.searchSongEntries(songs))
		})
	})
}

// pickCreatePlaylist lands an album or an artist result on the account
// playlist list: a playlist of the result's own name is created there and
// filled with its songs, the hot songs of an artist and the tracks of an
// album.
//
// pickCreatePlaylist 把专辑或歌手结果落到账号歌单列表上：在该处建一个结果
// 同名的歌单并放入它的歌曲，歌手是热门歌曲，专辑是曲目。
func (o *Media) pickCreatePlaylist() {
	entry := o.pickEntry
	take := func(songs []mediaEntry) {
		o.pickCreatePlaylistRun(entry.name, songs)
	}
	switch entry.kind {
	case mediaEntryAlbum:
		o.pickFetchAlbum(entry, take)
	case mediaEntryArtist:
		o.pickFetchArtist(entry, take)
	}
}

// pickCreatePlaylistRun creates one playlist of the given name and writes the
// songs into it. It runs on the main thread and the network work runs in the
// background.
//
// pickCreatePlaylistRun 用给定名字建一个歌单并把歌曲写进去。在主线程运行，
// 网络工作在后台。
func (o *Media) pickCreatePlaylistRun(name string, songs []mediaEntry) {
	ids := make([]int64, 0, len(songs))
	for _, song := range songs {
		ids = append(ids, song.trackID)
	}
	if len(ids) == 0 {
		o.setStatus(uiText("Nothing to add", "没有可加入的内容"))
		return
	}
	o.setStatus(uiText("Creating playlist…", "新建歌单中…"))
	o.createPlaylistWithSongs(name, ids, func(err error) {
		if err != nil {
			o.app.sendErrorNotification(uiText("Failed to add: ", "加入失败：") + err.Error())
			o.setStatus(uiText("Failed to add: ", "加入失败：") + err.Error())
			return
		}
		o.pickFinish(fmt.Sprintf(uiText("Created playlist %s with %d songs", "已新建歌单 %s，加入 %d 首"), name, len(ids)))
	})
}

// createPlaylistWithSongs creates one playlist of the given name and writes
// the song ids into it in the background. done runs on the main thread with
// the write result, nil on success.
//
// createPlaylistWithSongs 在后台用给定名字建一个歌单并把歌曲 id 写进去。
// done 在主线程运行，带写入结果，成功时为 nil。
func (o *Media) createPlaylistWithSongs(name string, ids []int64, done func(error)) {
	o.app.goSafe("load artist rows", func() {
		id, err := o.client.PlaylistCreate(name, true)
		if err == nil {
			err = o.client.PlaylistTracksAdd(id, ids)
		}
		o.app.enqueueAction(func() {
			if err == nil {
				o.refreshUser()
			}
			done(err)
		})
	})
}
