package main

import (
	"path/filepath"
)

// accountPlaylistEntries builds the rows of the account playlist folder: one
// row per account playlist, the liked one excluded because the root already
// names it.
//
// accountPlaylistEntries 构造账号歌单文件夹层的行：每个账号歌单一行，
// 喜欢的歌单除外，根层已点它的名。
func (o *Media) accountPlaylistEntries() []mediaEntry {
	playlists := o.index.PlaylistList()
	likedID := int64(0)
	if liked := o.index.LikedPlaylist(); liked != nil {
		likedID = liked.id
	}
	entries := make([]mediaEntry, 0, len(playlists))
	for _, pl := range playlists {
		if pl.id == likedID {
			continue
		}
		key := playlistCoverKey(pl.id)
		if pl.cover != "" {
			rememberCoverKeyURL(key, pl.cover)
		}
		entries = append(entries, mediaEntry{name: pl.name, kind: mediaEntryPlaylist, trackID: pl.id, readonly: !pl.owned, coverKey: key, coverURL: pl.cover, count: pl.count})
	}
	return entries
}

// levelSongSource names the tree level rows come from: the playlist id of a
// playlist song level or the directory path of a local level. An empty source
// marks a level without a stable identity like the search results.
//
// levelSongSource 记录行所在的树层：歌单歌曲层记歌单 id，本地层记目录路径。
// 空来源标记没有稳定身份的层，例如搜索结果。
func levelSongSource(level mediaLevel) songSource {
	if level.playlistID != 0 {
		return songSource{PlaylistID: level.playlistID}
	}
	if level.dirPath != "" {
		return songSource{DirPath: level.dirPath}
	}
	return songSource{}
}

// locatePlayingSong opens the Media page on one temporary root row for the
// playing song and opens the playlist edit mode there, so the song joins a
// playlist at once.
//
// locatePlayingSong 打开媒体库，把正在播放的歌落到根层临时行上，
// 打开歌单编辑模式，歌因此可立即收藏进歌单。
func (a *App) locatePlayingSong() {
	path := a.playingSongPath()
	if path == "" || a.mediaPage == nil {
		return
	}
	a.mediaPage.locateSong(path)
	for i, page := range a.pages {
		if page == a.mediaPage {
			a.switchToPage(i)
			break
		}
	}
}

// locateSong lands the tree on one temporary root row for the given playlist
// path, copies the row into the clipboard and parks the cursor on My Liked
// Music, so one paste key saves the song at once. Tracking the playlist a
// song came from costs a network wait, so the row always stays on the root.
// The row leaves when the edit mode exits.
//
// locateSong 把树落到播放列表路径对应的根层临时行上，把该行放进剪贴板，
// 光标停在「我喜欢的音乐」上，按一次粘贴键即可把歌收藏进去。追查歌来自哪个
// 歌单要等网络，行因此始终留在根层。该行随编辑模式退出而移除。
func (o *Media) locateSong(path string) {
	o.exitEditMode()
	o.view = onlineViewTree
	o.searchMode = searchNone
	o.searchQuery = ""
	var entry mediaEntry
	if song, online := o.index.SongForPath(path); online {
		track := idxTrack{id: song.ID, artists: song.Artists, title: song.Name, album: song.Album, cover: song.CoverURL, path: path}
		entry = mediaEntry{name: track.display(), kind: mediaEntrySong, trackID: track.id, track: track}
	} else {
		entry = mediaEntry{name: filepath.Base(path), kind: mediaEntryLocalFile, path: path}
	}
	o.showTempLocate(entry)
	o.enterEditMode()
	o.markSelected()
	o.editClip = editClipboard{entries: []mediaEntry{entry}, cut: false, sourceID: 0, levelKey: editLevelKey(*o.currentLevel())}
	o.moveCursorToLiked()
}

// moveCursorToLiked parks the cursor on the My Liked Music row, so one paste
// key saves the copied song into it. A session without that row keeps the
// cursor on the temporary row.
//
// moveCursorToLiked 把光标停在「我喜欢的音乐」行上，按一次粘贴键即可把复制的
// 歌收藏进去。没有该行的会话把光标留在临时行上。
func (o *Media) moveCursorToLiked() {
	level := o.currentLevel()
	if liked := o.index.LikedPlaylist(); liked != nil {
		for i, entry := range level.entries {
			if entry.kind == mediaEntryPlaylist && entry.trackID == liked.id {
				level.cursor = i
				return
			}
		}
	}
	o.moveEditCursorToStart(level)
}

// moveEditCursorToStart parks the edit mode cursor on the first selectable row
// when the row it wants is absent, so a session without My Liked Music starts
// on a row the edit keys act on instead of the temporary locate row.
//
// moveEditCursorToStart 在目标行缺失时把编辑模式光标停到第一行可选行，
// 没有「我喜欢的音乐」的会话从编辑键能处理的行开始，不停在定位临时行。
func (o *Media) moveEditCursorToStart(level *mediaLevel) {
	if len(level.entries) == 0 {
		return
	}
	level.cursor = 0
	if o.editSelectable(level.entries[0]) {
		return
	}
	o.stepEditCursor(level, 1)
}

// showTempLocate lands the tree on the root with one temporary row for a song
// the tree cannot find, so the edit mode can save it into a playlist at once.
// The row leaves with the edit mode.
//
// showTempLocate 让树落到根层的临时行上，编辑模式立即可把树找不到的歌收藏进歌单。
// 该行随编辑模式退出而移除。
func (o *Media) showTempLocate(entry mediaEntry) {
	o.tempLocate = &entry
	o.levels = []mediaLevel{o.buildRootLevel()}
	root := o.currentLevel()
	root.cursor = max(len(root.entries)-1, 0)
}

// withTempLocate appends the temporary root row to a freshly built root level
// so a rebuild of the root never drops it mid-save.
//
// withTempLocate 把临时根行追加到新建的根层上，重建根层不会在收藏中途丢掉它。
func (o *Media) withTempLocate(level *mediaLevel) {
	if o.tempLocate == nil {
		return
	}
	level.base = append(level.base, *o.tempLocate)
	level.entries = append(level.entries, *o.tempLocate)
	level.widthRev++
}

// clearTempLocate drops the temporary root row of the song the tree could not
// find.
//
// clearTempLocate 移除树找不到的歌的临时根行。
func (o *Media) clearTempLocate() {
	if o.tempLocate == nil {
		return
	}
	wanted := editEntryPart(*o.tempLocate)
	o.tempLocate = nil
	if len(o.levels) == 0 {
		return
	}
	root := &o.levels[0]
	entries := make([]mediaEntry, 0, len(root.entries))
	for _, entry := range root.entries {
		if editEntryPart(entry) == wanted {
			continue
		}
		entries = append(entries, entry)
	}
	root.setLevelEntries(entries)
	if root.cursor >= len(root.entries) {
		root.cursor = max(len(root.entries)-1, 0)
	}
}

// markSelected marks the row under the cursor as selected in the edit mode,
// so the cut and the copy keys work on the located song at once. Rows that
// are never songs stay unmarked.
//
// markSelected 在编辑模式里把光标处的行设为选中标记，剪切与复制键立即作用于
// 定位到的歌。不是歌的行不标记。
func (o *Media) markSelected() {
	if !o.editMode {
		return
	}
	level := o.currentLevel()
	entry, ok := entryAtCursor(level)
	if !ok || (entry.kind != mediaEntrySong && entry.kind != mediaEntryLocalFile) {
		return
	}
	o.editSel[editMarkKey(*level, entry)] = true
}
