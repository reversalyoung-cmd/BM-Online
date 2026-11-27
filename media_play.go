package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"bm-online/ncm"
)

// onlineStatus stores a status line on the media page when it exists.
//
// onlineStatus 在媒体库页面存在时保存其状态行。
func (a *App) onlineStatus(text string) {
	if a.mediaPage == nil {
		return
	}
	a.mediaPage.setStatus(text)
}

// onlineMetaFor resolves the online song record behind a placeholder path and
// onlineCoverFileFor resolves its cached cover file. Both are bound at startup
// to the application index so the shared metadata and cover helpers can serve
// online songs without an application reference.
//
// onlineMetaFor 解析占位路径背后的在线歌曲记录，onlineCoverFileFor 解析其缓存
// 封面文件。两者在启动时绑定到应用索引，使共享的元数据与封面辅助函数无需
// 应用引用即可服务在线歌曲。
var onlineMetaFor func(path string) (ncm.SongItem, bool)
var onlineCoverFileFor func(path string) string

// installOnlinePathHooks binds the online path resolvers used by the shared
// metadata and cover helpers.
//
// installOnlinePathHooks 绑定共享元数据与封面辅助函数使用的在线路径解析器。
func (a *App) installOnlinePathHooks() {
	onlineMetaFor = a.onlineSongFor
	onlineCoverFileFor = func(path string) string {
		song, ok := a.onlineSongFor(path)
		if !ok {
			return ""
		}
		coverPath, ok := a.onlineIndex.CoverPath(song.ID)
		if ok {
			return coverPath
		}
		return ""
	}
}

// resolveLegacyCachePath maps a playlist entry that still points into the
// retired online download cache onto its placeholder identity. Entries that
// name a known song are rewritten to the placeholder path; unknown ones report
// false so the caller can drop them.
//
// resolveLegacyCachePath 把仍指向已下线在线下载缓存的播放列表条目映射回占位
// 标识。指向已知歌曲的条目改写为占位路径；无法识别的返回 false，由调用方丢弃。
func (a *App) resolveLegacyCachePath(path string) (string, bool) {
	if !strings.HasPrefix(path, onlineCacheDir()) {
		return path, true
	}
	if _, ok := a.onlineIndex.SongForPath(path); ok {
		return path, true
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if track, ok := a.onlineIndex.TrackByStem(name); ok {
		return track.path, true
	}
	return "", false
}

// migrateLegacyOnlinePaths rewrites the playlist, the history and the current
// song entries that still point into the retired online download cache onto
// their placeholder identity, then deletes the cache directory: playback is
// fully streamed now and never reads or writes it.
//
// migrateLegacyOnlinePaths 把仍指向已下线在线下载缓存的播放列表、历史和当前
// 歌曲条目改写回占位标识，然后删除缓存目录：播放已全面改为串流，不再读写该目录。
func (a *App) migrateLegacyOnlinePaths() {
	changed := false
	playlist := make([]string, 0, len(a.Playlist))
	for _, path := range a.Playlist {
		got, ok := a.resolveLegacyCachePath(path)
		if !ok {
			changed = true
			continue
		}
		if got != path {
			changed = true
		}
		playlist = append(playlist, got)
	}
	history := make([]string, 0, len(a.playHistory))
	for _, path := range a.playHistory {
		got, ok := a.resolveLegacyCachePath(path)
		if !ok {
			changed = true
			continue
		}
		if got != path {
			changed = true
		}
		history = append(history, got)
	}
	if changed {
		a.setPlaylist(playlist)
		a.playHistory = history
		a.historyIndex = max(len(history)-1, 0)
		if err := SavePlaylist(a.Playlist, a.LibraryPath); err != nil {
			l.Warnf("failed to save playlist: %v\n\n警告: 保存播放列表失败: %v", err, err)
		}
		if err := SavePlayHistory(a.playHistory, a.LibraryPath); err != nil {
			l.Warnf("failed to save play history: %v\n\n警告: 保存播放历史失败: %v", err, err)
		}
	}
	if err := os.RemoveAll(onlineCacheDir()); err != nil {
		l.Warnf("failed to remove retired online cache: %v\n\n警告: 无法删除已下线的在线缓存: %v", err, err)
	}
}

// onlineSongFor resolves an online placeholder path to its song record.
//
// onlineSongFor 把在线占位路径解析成歌曲记录。
func (a *App) onlineSongFor(path string) (ncm.SongItem, bool) {
	if a.onlineIndex == nil {
		return ncm.SongItem{}, false
	}
	return a.onlineIndex.SongForPath(path)
}

// markOnlinePending reserves the streaming slot of a path. It reports whether
// the caller owns the stream.
//
// markOnlinePending 占用一个路径的串流槽。它报告调用方是否持有该串流。
func (a *App) markOnlinePending(path string) bool {
	if a.onlinePending == nil {
		a.onlinePending = make(map[string]bool)
	}
	if a.onlinePending[path] {
		return false
	}
	a.onlinePending[path] = true
	return true
}

// markOnlineFailure records one failed stream attempt of an online path; after
// two failures the path is marked corrupted so the advance stops retrying it.
//
// markOnlineFailure 记录一次在线路径的串流失败；连续两次后标记为损坏，
// 推进流程不再重试。
func (a *App) markOnlineFailure(path string) {
	if a.onlineAttempts == nil {
		a.onlineAttempts = make(map[string]int)
	}
	a.onlineAttempts[path]++
	if a.onlineAttempts[path] >= 2 {
		a.corruptedFiles[path] = true
	}
}

// refreshDailyFeeds re-fetches the daily recommendations and the personal
// radar at program start so their content matches NetEase for the current
// day. It runs off the main thread and does nothing when the account is not
// logged in.
//
// refreshDailyFeeds 在启动时重新取每日推荐与私人雷达，使内容与网易云当天一致。
// 在主线程之外运行，未登录时不做任何事。
func (a *App) refreshDailyFeeds() {
	if !a.ncmClient.LoggedIn() || a.onlineIndex == nil {
		return
	}
	ids := []int64{dailyPlaylistID}
	if GlobalConfig.Online.RadarPlaylistID != 0 {
		ids = append(ids, int64(GlobalConfig.Online.RadarPlaylistID))
	}
	for _, id := range ids {
		a.onlineIndex.RefreshTracks(a.ncmClient, id, func(pl idxPlaylist, err error) {
			if err != nil {
				l.Warnf("daily feed %d refresh failed: %v\n\n每日内容 %d 刷新失败: %v", id, err, id, err)
			}
		})
	}
}

// cacheOnlineCover downloads the cover of an online song into the index cover
// directory when it is not cached yet. It must run off the main thread.
//
// cacheOnlineCover 在索引封面目录中没有缓存时下载在线歌曲的封面。
// 不能在主线程上运行。
func (a *App) cacheOnlineCover(song ncm.SongItem) {
	if song.CoverURL == "" || a.onlineIndex == nil {
		return
	}
	if _, ok := a.onlineIndex.CoverPath(song.ID); ok {
		return
	}
	data := ncm.FetchBytes(song.CoverURL)
	ext := coverExt(data)
	if ext == "" {
		return
	}
	coverDir := filepath.Join(a.onlineIndex.dir, indexCoverDir)
	if err := os.MkdirAll(coverDir, 0755); err != nil {
		return
	}
	os.WriteFile(filepath.Join(coverDir, strconv.FormatInt(song.ID, 10)+ext), data, 0644)
}

// playEntry plays one song row and joins it to the current playlist first
// when it is missing.
//
// playEntry 播放一首歌曲行，缺失时先加入当前播放列表。
func (o *Media) playEntry(entry mediaEntry) {
	path := entry.path
	if entry.kind == mediaEntrySong {
		path = entry.track.path
	}
	if path == "" {
		return
	}
	set := o.playlistSet()
	if !set[path] {
		updated := append(append([]string(nil), o.app.Playlist...), path)
		o.commitPlaylist(updated)
	}
	if err := o.app.PlaySongWithSwitchAndRender(path, true, true); err != nil {
		o.setStatus("播放失败：" + err.Error())
	}
}

// streamOnlineSong starts streaming playback of an online playlist path: the
// URL resolves and the decoder opens in the background, then the decoded
// stream plays on the main thread. Nothing is written to disk.
//
// streamOnlineSong 开始串流播放在线播放列表条目：在后台解析地址并打开解码器，
// 就绪后在主线程播放已解码的流。全程不写盘。
func (a *App) streamOnlineSong(placeholder string, song ncm.SongItem, switchToPlayer, forceRender, recordHistory, notify bool) {
	if !a.markOnlinePending(placeholder) {
		return
	}
	a.onlineStatus("连接中：" + song.Artists + " - " + song.Name)
	go func() {
		a.cacheOnlineCover(song)
		dec, format, err := openSongStream(song, a.ncmClient)
		a.actionQueue <- func() {
			delete(a.onlinePending, placeholder)
			if err != nil {
				a.markOnlineFailure(placeholder)
				l.Warnf("online stream failed: %v (song %s)\n\n在线串流失败: %v（歌曲 %s）", err, song.Name, err, song.Name)
				a.onlineStatus("连接失败：" + err.Error())
				return
			}
			if playErr := a.playDecodedSong(placeholder, dec, format, switchToPlayer, forceRender, recordHistory, notify); playErr != nil {
				dec.Close()
				a.onlineStatus("播放失败：" + playErr.Error())
			}
		}
	}()
}

// startOnlineAdvance streams the next playlist entry when the queue already
// ran dry, then hands the ready decoder to the queue or to the advance path.
//
// startOnlineAdvance 在队列已耗尽时串流播放列表的下一条，就绪后把解码器交给
// 无缝队列或推进路径。
func (a *App) startOnlineAdvance(path string) {
	if !a.markOnlinePending(path) {
		return
	}
	song, ok := a.onlineSongFor(path)
	if !ok {
		delete(a.onlinePending, path)
		return
	}
	a.onlineStatus("连接中：" + song.Artists + " - " + song.Name)
	go func() {
		a.cacheOnlineCover(song)
		dec, format, err := openSongStream(song, a.ncmClient)
		a.actionQueue <- func() {
			delete(a.onlinePending, path)
			if err != nil {
				a.markOnlineFailure(path)
				l.Warnf("online advance stream failed: %v (song %s)\n\n在线推进串流失败: %v（歌曲 %s）", err, song.Name, err, song.Name)
				a.onlineStatus("连接失败：" + err.Error())
				return
			}
			if a.player == nil || a.player.queue == nil {
				dec.Close()
				return
			}
			if format.SampleRate == a.sampleRate {
				a.player.queue.armNext(dec, path)
				return
			}
			a.pendingMu.Lock()
			a.pendingDecoder = dec
			a.pendingPath = path
			a.pendingFormat = format
			a.pendingMu.Unlock()
		}
	}()
}
