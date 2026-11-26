package main

import (
	"fmt"
	"os"
	"slices"
	"time"

	"bm-online/ncm"
)

// Online page view modes.
//
// 在线页面的视图模式。
const (
	onlineViewTree = iota
	onlineViewQR
)

// Entry kinds of the online tree.
//
// 在线树的条目类型。
const (
	onlineEntryPlaylist = iota //歌单文件夹：进入并替换播放列表
	onlineEntryFolder          // 普通文件夹：只进入
	onlineEntryLocal           // 跳转媒体库
	onlineEntryAccount         // 登录或退出登录
	onlineEntrySong            // 歌曲
	onlineEntryLoading         // 加载提示
)

// qrPollIntervalMs is the pause between two QR login status polls.
//
// qrPollIntervalMs 是两次二维码登录状态轮询之间的间隔毫秒数。
const qrPollIntervalMs = 1500

// onlineEntry is one row of a tree level.
//
// onlineEntry 是树中一层的一行。
type onlineEntry struct {
	name    string
	kind    int
	trackID int64
	track   idxTrack
}

// onlineLevel is one level of the tree browser: a column of entries with its
// own cursor and scroll window.
//
// onlineLevel 是树浏览器的一层：一列条目，带自己的光标与滚动窗口。
type onlineLevel struct {
	title   string
	entries []onlineEntry
	cursor  int
	offset  int
}

// Online is the tree page of NetEase Cloud Music: the account playlist
// folders, the daily and radar folders, and the jump into the local library.
//
// Online 是网易云音乐的树页面：账号歌单文件夹、每日推荐与私人雷达文件夹，
// 以及跳转本地媒体库的入口。
type Online struct {
	app    *App
	client *ncm.Client
	cache  *onlineCache
	index  *onlineIndex

	view      int
	levels    []onlineLevel
	status    string
	loading   bool
	downloads bool

	qrKey     string
	qrCells   [][]bool
	qrMessage string
	qrPolled  time.Time
	qrPolling bool
}

// NewOnline creates the online page bound to the application.
//
// NewOnline 创建绑定到应用程序的在线页面。
func NewOnline(app *App) *Online {
	return &Online{
		app:    app,
		client: app.ncmClient,
		cache:  app.onlineCache,
		index:  app.onlineIndex,
		view:   onlineViewTree,
	}
}

// rootEntries builds the first level of the tree.
//
// rootEntries 构建树的第一层。
func (o *Online) rootEntries() []onlineEntry {
	entries := make([]onlineEntry, 0, 7)
	if liked := o.index.LikedPlaylist(); liked != nil {
		entries = append(entries, onlineEntry{name: "我喜欢的音乐", kind: onlineEntryPlaylist, trackID: liked.id})
	}
	if name := o.index.User(); name != "" {
		entries = append(entries, onlineEntry{name: name, kind: onlineEntryFolder})
	}
	entries = append(entries, onlineEntry{name: "每日推荐", kind: onlineEntryPlaylist, trackID: dailyPlaylistID})
	if GlobalConfig.Online.RadarPlaylistID != 0 {
		entries = append(entries, onlineEntry{name: "私人雷达", kind: onlineEntryPlaylist, trackID: GlobalConfig.Online.RadarPlaylistID})
	}
	entries = append(entries, onlineEntry{name: "本地音乐", kind: onlineEntryLocal})
	switch {
	case !o.client.LoggedIn():
		entries = append(entries, onlineEntry{name: "扫码登录", kind: onlineEntryAccount})
	case o.index.User() != "":
		entries = append(entries, onlineEntry{name: "退出登录（" + o.index.User() + "）", kind: onlineEntryAccount})
	default:
		entries = append(entries, onlineEntry{name: "账号", kind: onlineEntryAccount})
	}
	return entries
}

// currentLevel returns the level the cursor is on.
//
// currentLevel 返回光标所在的层。
func (o *Online) currentLevel() *onlineLevel {
	return &o.levels[len(o.levels)-1]
}

// cursorEntry returns the entry under the cursor.
//
// cursorEntry 返回光标处的条目。
func (o *Online) cursorEntry() (onlineEntry, bool) {
	level := o.currentLevel()
	if level.cursor < 0 || level.cursor >= len(level.entries) {
		return onlineEntry{}, false
	}
	return level.entries[level.cursor], true
}

// Init rebuilds the root when the page has no state and refreshes the account
// playlist list the first time it is missing.
//
// Init 在页面没有状态时重建根层，账号歌单列表首次缺失时刷新。
func (o *Online) Init() {
	if len(o.levels) == 0 {
		o.levels = []onlineLevel{{entries: o.rootEntries()}}
	}
	if o.client.LoggedIn() && o.index.User() == "" {
		o.refreshUser()
	}
}

// refreshUser fetches the account playlist list in the background.
//
// refreshUser 在后台取回账号歌单列表。
func (o *Online) refreshUser() {
	if o.loading {
		return
	}
	o.loading = true
	go func() {
		err := o.index.RefreshUser(o.client)
		o.app.actionQueue <- func() {
			o.loading = false
			if err != nil {
				o.setStatus("刷新歌单失败：" + err.Error())
				return
			}
			o.rebuildRoot()
			o.setStatus("歌单已更新")
		}
	}()
}

// rebuildRoot refreshes the root level in place, keeping the cursor.
//
// rebuildRoot 就地刷新根层，保留光标位置。
func (o *Online) rebuildRoot() {
	if len(o.levels) == 0 {
		o.levels = []onlineLevel{{entries: o.rootEntries()}}
		return
	}
	root := &o.levels[0]
	root.entries = o.rootEntries()
	if root.cursor >= len(root.entries) {
		root.cursor = max(len(root.entries)-1, 0)
	}
}

// setStatus stores a footer message and repaints.
//
// setStatus 保存页脚消息并重绘。
func (o *Online) setStatus(text string) {
	o.status = text
	o.redraw()
}

// redraw repaints the page only while it is the visible page.
//
// redraw 只在本页面可见时重绘。
func (o *Online) redraw() {
	if o.app.pages[o.app.currentPageIndex] != Page(o) {
		return
	}
	o.View()
}

// playlistSet indexes the current playlist for the row markers.
//
// playlistSet 为行标记建立当前播放列表的集合。
func (o *Online) playlistSet() map[string]bool {
	set := make(map[string]bool, len(o.app.Playlist))
	for _, path := range o.app.Playlist {
		set[path] = true
	}
	return set
}

// trackInPlaylist reports whether any on-disk copy of a track sits in the
// playlist.
//
// trackInPlaylist 报告曲目的任一磁盘文件是否在播放列表内。
func (o *Online) trackInPlaylist(track idxTrack, set map[string]bool) bool {
	if set[track.path] {
		return true
	}
	if high, ok := o.cache.Path(track.id); ok && set[high] {
		return true
	}
	return false
}

// HandleSignal handles operating system signals.
//
// HandleSignal 处理操作系统信号。
func (o *Online) HandleSignal(sig os.Signal) error {
	return nil
}

// HandleKey processes one key press for the online tree.
//
// HandleKey 处理在线树的一次按键。
func (o *Online) HandleKey(key rune) (Page, bool, error) {
	if o.view == onlineViewQR {
		if IsKey(key, GlobalConfig.Keymap.Online.Back) {
			o.view = onlineViewTree
			o.qrKey = ""
			o.qrCells = nil
			o.redraw()
		}
		return nil, false, nil
	}

	if IsKey(key, GlobalConfig.Keymap.Online.NavUp) {
		o.moveCursor(-1)
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Online.NavDown) {
		o.moveCursor(1)
		o.redraw()
		return nil, false, nil
	}
	if IsKey(key, GlobalConfig.Keymap.Online.Back) {
		o.escapeBack()
		o.redraw()
		return nil, false, nil
	}
	if o.loading {
		return nil, false, nil
	}

	switch {
	case IsKey(key, GlobalConfig.Keymap.Online.PlaySong):
		o.enterCursor()
	case IsKey(key, GlobalConfig.Keymap.Online.ToggleSelect):
		o.toggleCursor()
	case IsKey(key, GlobalConfig.Keymap.Online.ToggleSelectAll):
		o.toggleLevel()
	case IsKey(key, GlobalConfig.Keymap.Online.Download):
		o.downloadCursor()
	case IsKey(key, GlobalConfig.Keymap.Online.Like):
		o.likeCursor()
	}
	o.redraw()
	return nil, false, nil
}

// moveCursor wraps the cursor inside the current level and wakes the preview
// load of the folder under it.
//
// moveCursor 让光标在当前层内循环移动，并触发光标处文件夹的预览加载。
func (o *Online) moveCursor(delta int) {
	o.status = ""
	level := o.currentLevel()
	if len(level.entries) == 0 {
		return
	}
	level.cursor = (level.cursor + delta + len(level.entries)) % len(level.entries)
	o.prefetchPreview()
}

// prefetchPreview starts loading the tracks of the folder under the cursor so
// the preview column fills in without a network wait on enter.
//
// prefetchPreview 开始加载光标处文件夹的曲目，进入时预览列不再等待网络。
func (o *Online) prefetchPreview() {
	entry, ok := o.cursorEntry()
	if !ok || entry.kind != onlineEntryPlaylist {
		return
	}
	if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && !pl.stale {
		return
	}
	o.index.FetchTracks(o.client, entry.trackID, func(idxPlaylist, error) {
		o.app.actionQueue <- func() { o.redraw() }
	})
}

// escapeBack steps one level outward and reports whether a step happened.
//
// escapeBack 向外退回一层，并报告是否发生了退回。
func (o *Online) escapeBack() bool {
	if o.view == onlineViewQR {
		o.view = onlineViewTree
		o.qrKey = ""
		o.qrCells = nil
		return true
	}
	if len(o.levels) > 1 {
		o.levels = o.levels[:len(o.levels)-1]
		return true
	}
	return false
}

// enterCursor runs the entry under the cursor: folders descend, playlist
// folders descend and replace the playlist, the local entry jumps to the
// library and the account entry toggles the login.
//
// enterCursor 执行光标处的条目：文件夹进入，歌单文件夹进入并替换播放列表，
// 本地条目跳转媒体库，账号条目切换登录状态。
func (o *Online) enterCursor() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case onlineEntryFolder:
		o.pushPlaylists(entry)
	case onlineEntryPlaylist:
		o.enterPlaylist(entry)
	case onlineEntryLocal:
		o.app.switchToPage(3)
	case onlineEntryAccount:
		if o.client.LoggedIn() {
			o.logout()
		} else {
			o.startLogin()
		}
	}
}

// pushPlaylists opens the account playlist folders as the next level.
//
// pushPlaylists 把账号歌单文件夹作为下一层打开。
func (o *Online) pushPlaylists(entry onlineEntry) {
	playlists := o.index.PlaylistList()
	if len(playlists) == 0 {
		if o.client.LoggedIn() {
			o.refreshUser()
		}
		o.setStatus("暂无歌单")
		return
	}
	likedID := int64(0)
	if liked := o.index.LikedPlaylist(); liked != nil {
		likedID = liked.id
	}
	entries := make([]onlineEntry, 0, len(playlists))
	for _, pl := range playlists {
		if pl.id == likedID {
			continue
		}
		entries = append(entries, onlineEntry{name: pl.name, kind: onlineEntryPlaylist, trackID: pl.id})
	}
	o.levels = append(o.levels, onlineLevel{title: entry.name, entries: entries})
}

// enterPlaylist loads a playlist folder, replaces the playlist with its songs
// and opens the song level.
//
// enterPlaylist 加载歌单文件夹，用它的歌曲替换播放列表，并打开歌曲层。
func (o *Online) enterPlaylist(entry onlineEntry) {
	if pl := o.index.Playlist(entry.trackID); pl != nil && pl.loaded && !pl.stale {
		o.enterLoaded(entry.name, *pl)
		return
	}
	if !o.requireLogin() {
		return
	}
	if o.loading {
		return
	}
	o.loading = true
	o.setStatus("加载：" + entry.name)
	o.index.FetchTracks(o.client, entry.trackID, func(pl idxPlaylist, err error) {
		o.app.actionQueue <- func() {
			o.loading = false
			if err != nil {
				o.setStatus("加载失败：" + err.Error())
				return
			}
			o.enterLoaded(entry.name, pl)
		}
	})
}

// enterLoaded replaces the playlist and pushes the song level.
//
// enterLoaded 替换播放列表并压入歌曲层。
func (o *Online) enterLoaded(title string, pl idxPlaylist) {
	entries := make([]onlineEntry, 0, len(pl.tracks))
	for _, track := range pl.tracks {
		entries = append(entries, onlineEntry{name: track.display(), kind: onlineEntrySong, trackID: track.id, track: track})
	}
	o.replacePlaylistWith(pl)
	o.levels = append(o.levels, onlineLevel{title: title, entries: entries})
	o.setStatus(fmt.Sprintf("%s · %d 首", pl.name, len(pl.tracks)))
}

// replacePlaylistWith clears the playlist and fills it with the placeholder
// paths of every song of a playlist.
//
// replacePlaylistWith 清空播放列表，用一个歌单全部歌曲的占位路径填充。
func (o *Online) replacePlaylistWith(pl idxPlaylist) {
	paths := make([]string, 0, len(pl.tracks))
	seen := make(map[string]bool, len(pl.tracks))
	for _, track := range pl.tracks {
		if track.path == "" || seen[track.path] {
			continue
		}
		seen[track.path] = true
		paths = append(paths, track.path)
	}
	o.app.setPlaylist(paths)
	if err := SavePlaylist(o.app.Playlist, o.app.LibraryPath); err != nil {
		l.Warnf("failed to save playlist: %v\n\n警告: 保存播放列表失败: %v", err, err)
	}
}

// toggleCursor adds or removes the song under the cursor. On a loaded playlist
// folder it toggles every song of that folder.
//
// toggleCursor 加入或移出光标处的歌曲。光标在已加载的歌单文件夹上时切换该
// 文件夹的全部歌曲。
func (o *Online) toggleCursor() {
	entry, ok := o.cursorEntry()
	if !ok {
		return
	}
	switch entry.kind {
	case onlineEntrySong:
		o.toggleTrack(entry.track)
	case onlineEntryPlaylist:
		pl := o.index.Playlist(entry.trackID)
		if pl == nil || !pl.loaded {
			o.setStatus("加载后再选择：" + entry.name)
			o.prefetchPreview()
			return
		}
		o.toggleTracks(pl.tracks)
	}
}

// toggleLevel adds or removes every song of the current level.
//
// toggleLevel 加入或移出当前层的全部歌曲。
func (o *Online) toggleLevel() {
	level := o.currentLevel()
	tracks := make([]idxTrack, 0, len(level.entries))
	for _, entry := range level.entries {
		if entry.kind == onlineEntrySong {
			tracks = append(tracks, entry.track)
		}
	}
	if len(tracks) == 0 {
		return
	}
	o.toggleTracks(tracks)
}

// toggleTracks flips the playlist membership of a batch of tracks.
//
// toggleTracks 切换一批曲目在播放列表中的状态。
func (o *Online) toggleTracks(tracks []idxTrack) {
	o.status = ""
	set := o.playlistSet()
	allIn := true
	for _, track := range tracks {
		if !o.trackInPlaylist(track, set) {
			allIn = false
			break
		}
	}
	updated := append([]string(nil), o.app.Playlist...)
	for _, track := range tracks {
		variants := o.trackPaths(track)
		if allIn {
			updated = removePaths(updated, variants)
			continue
		}
		if !o.trackInPlaylist(track, set) {
			updated = append(updated, track.path)
		}
	}
	o.commitPlaylist(updated)
}

// toggleTrack flips the playlist membership of one track.
//
// toggleTrack 切换一首曲目在播放列表中的状态。
func (o *Online) toggleTrack(track idxTrack) {
	o.toggleTracks([]idxTrack{track})
}

// trackPaths lists every on-disk name a track can occupy.
//
// trackPaths 列出一首曲目可能占用的全部磁盘名字。
func (o *Online) trackPaths(track idxTrack) []string {
	paths := []string{track.path}
	if high, ok := o.cache.Path(track.id); ok {
		paths = append(paths, high)
	}
	return paths
}

// removePaths drops every listed path from a playlist copy.
//
// removePaths 从播放列表副本中删除列出的全部路径。
func removePaths(playlist []string, paths []string) []string {
	out := make([]string, 0, len(playlist))
	for _, path := range playlist {
		if !containsPath(paths, path) {
			out = append(out, path)
		}
	}
	return out
}

// containsPath reports whether a path sits in a list.
//
// containsPath 报告路径是否在列表内。
func containsPath(paths []string, path string) bool {
	return slices.Contains(paths, path)
}

// commitPlaylist publishes a new playlist and persists it.
//
// commitPlaylist 发布新的播放列表并持久化。
func (o *Online) commitPlaylist(playlist []string) {
	o.app.setPlaylist(playlist)
	if err := SavePlaylist(o.app.Playlist, o.app.LibraryPath); err != nil {
		l.Warnf("failed to save playlist: %v\n\n警告: 保存播放列表失败: %v", err, err)
	}
}

// likeCursor red hearts the song under the cursor.
//
// likeCursor 给光标处的歌曲加红心。
func (o *Online) likeCursor() {
	entry, ok := o.cursorEntry()
	if !ok || entry.kind != onlineEntrySong {
		return
	}
	if !o.requireLogin() {
		return
	}
	song := entry.track.songItem()
	o.setStatus("红心：" + song.Name)
	go func() {
		err := o.client.LikeSong(song.ID, true)
		o.app.actionQueue <- func() {
			if err != nil {
				o.setStatus("红心失败：" + err.Error())
				return
			}
			o.setStatus("已红心：" + song.Name)
		}
	}()
}

// downloadCursor saves the song under the cursor into the music library. With
// no song under the cursor it saves the songs of the level that sit in the
// playlist.
//
// downloadCursor 把光标处的歌曲保存进音乐库。光标不在歌曲上时保存本层中
// 已在播放列表内的歌曲。
func (o *Online) downloadCursor() {
	if o.app.LibraryPath == "" {
		o.setStatus("未设置音乐库路径，无法下载")
		return
	}
	if o.downloads {
		return
	}
	level := o.currentLevel()
	set := o.playlistSet()
	targets := make([]idxTrack, 0, len(level.entries))
	if entry, ok := o.cursorEntry(); ok && entry.kind == onlineEntrySong {
		targets = append(targets, entry.track)
	} else {
		for _, entry := range level.entries {
			if entry.kind == onlineEntrySong && o.trackInPlaylist(entry.track, set) {
				targets = append(targets, entry.track)
			}
		}
	}
	if len(targets) == 0 {
		o.setStatus("没有可下载的歌曲")
		return
	}
	o.downloads = true
	o.setStatus(fmt.Sprintf("下载中 0/%d", len(targets)))
	go func() {
		for i, track := range targets {
			song := track.songItem()
			level := ncm.BestLevel(o.client, song.ID)
			_, err := ncm.DownloadTrack(o.client, song, level, o.app.LibraryPath, GlobalConfig.Online.NameFormat)
			index := i + 1
			o.app.actionQueue <- func() {
				if err != nil {
					o.setStatus(fmt.Sprintf("下载 %d/%d 失败：%s - %s", index, len(targets), song.Name, err.Error()))
					return
				}
				o.setStatus(fmt.Sprintf("下载 %d/%d：%s", index, len(targets), song.Name))
				if index == len(targets) {
					o.downloads = false
				}
			}
		}
	}()
}

// requireLogin reports whether the account is logged in and sets a hint when
// not.
//
// requireLogin 报告账号是否已登录，未登录时给出提示。
func (o *Online) requireLogin() bool {
	if o.client.LoggedIn() {
		return true
	}
	o.setStatus("需要登录：选择「扫码登录」并用网易云音乐 App 扫码")
	return false
}
