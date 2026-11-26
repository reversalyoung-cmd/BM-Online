package main

import (
	"os"

	"bm-online/ncm"
)

// onlineSongFor resolves an online placeholder path to its song record.
//
// onlineSongFor 把在线占位路径解析成歌曲记录。
func (a *App) onlineSongFor(path string) (ncm.SongItem, bool) {
	if a.onlineIndex == nil {
		return ncm.SongItem{}, false
	}
	return a.onlineIndex.SongForPath(path)
}

// markOnlinePending reserves the download slot of a path. It reports whether
// the caller owns the download.
//
// markOnlinePending 占用一个路径的下载槽。它报告调用方是否持有该下载。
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

// playOnlineWhenReady downloads a playlist path whose file is still missing,
// rewrites the playlist entry when the produced file name differs, then plays
// it on the main thread.
//
// playOnlineWhenReady 下载播放列表中尚无文件的路径。产出的文件名不同时先改写
// 播放列表条目，再在主线程播放。
func (a *App) playOnlineWhenReady(placeholder string, song ncm.SongItem, switchToPlayer, forceRender bool) {
	if !a.markOnlinePending(placeholder) {
		return
	}
	a.onlineStatus("下载中：" + song.Name + " - " + song.Artists)
	go func() {
		path, err := a.onlineCache.EnsureLow(a.ncmClient, song, a.protectCachePath, placeholder)
		a.actionQueue <- func() {
			delete(a.onlinePending, placeholder)
			if err != nil {
				l.Warnf("online download failed: %v (song %s)\n\n在线下载失败: %v（歌曲 %s）", err, song.Name, err, song.Name)
				a.onlineStatus("下载失败：" + err.Error())
				return
			}
			if path != placeholder {
				a.replacePlaylistPath(placeholder, path)
			}
			if playErr := a.PlaySongWithSwitchAndRender(path, switchToPlayer, forceRender); playErr != nil {
				a.onlineStatus("播放失败：" + playErr.Error())
			}
		}
	}()
}

// prefetchOnlinePath starts the background download of the playlist entry that
// follows the given path. It never blocks the caller.
//
// prefetchOnlinePath 后台下载给定路径在播放列表中的下一条。它不阻塞调用方。
func (a *App) prefetchOnlinePath(currentPath string) {
	next, ok := a.computeNextPath(currentPath)
	if !ok || fileExists(next) {
		return
	}
	song, known := a.onlineSongFor(next)
	if !known {
		return
	}
	a.onlineCache.Prefetch(a.ncmClient, song, a.protectCachePath, nil)
}

// startOnlineAdvance downloads the next playlist entry when the queue already
// ran dry, then hands the ready decoder to the queue or to the advance path.
//
// startOnlineAdvance 在队列已耗尽时下载播放列表的下一条，就绪后把解码器交给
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
	a.onlineStatus("下载中：" + song.Name + " - " + song.Artists)
	go func() {
		got, err := a.onlineCache.EnsureLow(a.ncmClient, song, a.protectCachePath, path)
		a.actionQueue <- func() {
			delete(a.onlinePending, path)
			if err != nil {
				l.Warnf("online advance download failed: %v (song %s)\n\n在线推进下载失败: %v（歌曲 %s）", err, song.Name, err, song.Name)
				a.onlineStatus("下载失败：" + err.Error())
				return
			}
			target := path
			if got != path {
				a.replacePlaylistPath(path, got)
				target = got
			}
			dec, format, decErr := decodeAudioFile(target)
			if decErr != nil {
				a.dropIncompleteOnline(target)
				return
			}
			if a.player == nil || a.player.queue == nil {
				dec.Close()
				return
			}
			if format.SampleRate == a.sampleRate {
				a.player.queue.armNext(dec, target)
				return
			}
			a.pendingMu.Lock()
			a.pendingDecoder = dec
			a.pendingPath = target
			a.pendingFormat = format
			a.pendingMu.Unlock()
		}
	}()
}

// dropIncompleteOnline deletes a broken online file instead of marking it
// corrupted. After two failed attempts the path is marked so the advance stops
// retrying it.
//
// dropIncompleteOnline 删除损坏的在线文件，不标记为损坏。连续失败两次后标记该
// 路径，推进流程不再重试。
func (a *App) dropIncompleteOnline(path string) {
	if a.onlineAttempts == nil {
		a.onlineAttempts = make(map[string]int)
	}
	a.onlineAttempts[path]++
	os.Remove(path)
	if a.onlineAttempts[path] >= 2 {
		a.corruptedFiles[path] = true
	}
}
