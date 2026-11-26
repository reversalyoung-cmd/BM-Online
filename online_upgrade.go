package main

import (
	"slices"
	"time"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/speaker"
)

// protectCachePath reports whether a cache file belongs to the playlist or is
// playing, so the cache must not evict it.
//
// protectCachePath 报告缓存文件是否在播放列表内或正在播放，此时缓存不得淘汰它。
func (a *App) protectCachePath(path string) bool {
	if slices.Contains(a.Playlist, path) {
		return true
	}
	return a.currentSongPath == path
}

// onlineStatus stores a status line on the online page when it exists.
//
// onlineStatus 在在线页面存在时保存其状态行。
func (a *App) onlineStatus(text string) {
	if a.onlinePage == nil {
		return
	}
	a.onlinePage.setStatus(text)
}

// ensureOnlineUpgrade starts the high quality download for the file that just
// started playing. A high quality file that already plays only triggers the
// cleanup of a leftover prebuffer copy.
//
// ensureOnlineUpgrade 为刚开始播放的文件启动高音质下载。已经在播高音质时只
// 清理残留的垫播副本。
func (a *App) ensureOnlineUpgrade(path string) {
	if a.onlineCache == nil || a.ncmClient == nil || path == "" {
		return
	}
	id, song, isHigh := a.onlineCache.Lookup(path)
	if song == nil {
		return
	}
	if isHigh {
		a.onlineCache.FinalizeUpgrade(id, "")
		return
	}
	go func() {
		highPath, lowPath, err := a.onlineCache.Upgrade(a.ncmClient, *song, a.protectCachePath)
		a.actionQueue <- func() {
			a.finishOnlineUpgrade(id, highPath, lowPath, err)
		}
	}()
}

// finishOnlineUpgrade applies a finished high quality download: it swaps the
// playing file at the same position, rewrites the playlist entry, refreshes a
// prepared next song and drops the prebuffer copy.
//
// finishOnlineUpgrade 应用完成的高音质下载：在同一位置替换正在播的文件、改写
// 播放列表条目、刷新已准备的下一首，并删除垫播副本。
func (a *App) finishOnlineUpgrade(songID int64, highPath, lowPath string, err error) {
	if err != nil {
		a.onlineStatus("高音质下载失败：" + err.Error())
		return
	}
	if highPath == "" || lowPath == "" || lowPath == highPath {
		return
	}
	if a.playingSongPath() == lowPath && a.player != nil {
		if swapErr := a.upgradeCurrentPlayback(lowPath, highPath); swapErr != nil {
			a.onlineStatus("切换高音质失败：" + swapErr.Error())
			return
		}
	}
	a.replacePlaylistPath(lowPath, highPath)
	a.prepareNextIfNeeded()
	a.onlineCache.FinalizeUpgrade(songID, lowPath)
	a.onlineStatus("已切换到高音质")
}

// replacePlaylistPath rewrites one path inside the playlist and persists it.
// It reports whether the path was present.
//
// replacePlaylistPath 改写播放列表中的一个路径并持久化。它报告该路径是否存在。
func (a *App) replacePlaylistPath(oldPath, newPath string) bool {
	if !slices.Contains(a.Playlist, oldPath) {
		return false
	}
	updated := make([]string, len(a.Playlist))
	for i, path := range a.Playlist {
		if path == oldPath {
			updated[i] = newPath
		} else {
			updated[i] = path
		}
	}
	a.setPlaylist(updated)
	if err := SavePlaylist(a.Playlist, a.LibraryPath); err != nil {
		l.Warnf("failed to save playlist: %v\n\n警告: 保存播放列表失败: %v", err, err)
	}
	return true
}

// upgradeCurrentPlayback swaps the playing prebuffer copy for the high quality
// file at the same playback position. On a matching sample rate the decoder is
// replaced inside the running chain, so the chain stays in the mixer and
// playback never stops. A sample rate change rebuilds the chain, which needs a
// speaker reinitialization.
//
// upgradeCurrentPlayback 在同一播放位置把正在播的垫播副本换成高音质文件。
// 采样率相同时在运行中的链内替换解码器，链保留在混音器里，播放不中断。
// 采样率变化时重建链，需要重新初始化扬声器。
func (a *App) upgradeCurrentPlayback(lowPath, highPath string) error {
	if a.player == nil || a.playingSongPath() != lowPath {
		return nil
	}
	streamer, format, err := decodeAudioFile(highPath)
	if err != nil {
		return err
	}
	if format.SampleRate == a.sampleRate {
		return a.swapDecoderInPlace(streamer, lowPath, highPath)
	}

	speaker.Lock()
	oldPos := a.player.streamer.Position()
	oldCtrl := a.player.ctrl
	oldQueue := a.player.queue
	var carry *queuedSong
	if oldQueue != nil {
		carry = oldQueue.takeNext()
	}
	oldStreamer := a.player.streamer
	speaker.Unlock()

	if err := seekClamped(streamer, scalePosition(oldPos, a.sampleRate, format.SampleRate)); err != nil {
		streamer.Close()
		if carry != nil {
			carry.decoder.Close()
		}
		return err
	}
	if err := speaker.ReInit(format.SampleRate, format.SampleRate.N(time.Second/30)); err != nil {
		streamer.Close()
		if carry != nil {
			carry.decoder.Close()
		}
		return err
	}
	a.sampleRate = format.SampleRate

	player, err := newAudioPlayer(streamer, format, a.volume, a.playbackRate, highPath, a.playMode == 0)
	if err != nil {
		streamer.Close()
		if carry != nil {
			carry.decoder.Close()
		}
		return err
	}
	if carry != nil {
		if player.queue != nil && carry.path != highPath {
			player.queue.setNext(carry.decoder, carry.path)
		} else {
			carry.decoder.Close()
		}
	}

	speaker.Lock()
	oldCtrl.Streamer = nil
	oldCtrl.Paused = true
	a.player = player
	speaker.Unlock()
	oldStreamer.Close()
	speaker.Play(player.volume)
	if player.queue != nil {
		a.armQueueExhaust(player.queue)
	}

	a.applyUpgradedSong(highPath)
	return nil
}

// swapDecoderInPlace replaces the decoder of the running chain without
// touching the mixer. The queue mode swaps the queue head, the repeat-one
// mode rebuilds the loop streamer, both under the speaker lock so the audio
// thread never observes a half swapped chain.
//
// swapDecoderInPlace 在不动混音器的情况下替换运行中链的解码器。列表模式换队列头，
// 单曲循环模式重建循环流，两者都在扬声器锁内完成，音频线程看不到换到一半的链。
func (a *App) swapDecoderInPlace(next beep.StreamSeekCloser, lowPath, highPath string) error {
	speaker.Lock()
	target := a.player.streamer.Position()
	speaker.Unlock()

	if err := seekClamped(next, target); err != nil {
		next.Close()
		return err
	}

	speaker.Lock()
	if a.player.queue != nil {
		q := a.player.queue
		q.mu.Lock()
		if q.currentPath != lowPath {
			q.mu.Unlock()
			speaker.Unlock()
			next.Close()
			return nil
		}
		old := q.current
		q.current = next
		q.currentPath = highPath
		q.exhausted.Store(false)
		q.erroredPath = ""
		q.mu.Unlock()
		a.player.streamer = next
		speaker.Unlock()
		old.Close()
	} else {
		if a.currentSongPath != lowPath {
			speaker.Unlock()
			next.Close()
			return nil
		}
		loop, err := beep.Loop2(next)
		if err != nil {
			speaker.Unlock()
			next.Close()
			return err
		}
		old := a.player.streamer
		a.player.ctrl.Streamer = loop
		a.player.streamer = next
		speaker.Unlock()
		old.Close()
	}

	a.applyUpgradedSong(highPath)
	return nil
}

// scalePosition converts a sample position between two sample rates.
//
// scalePosition 把采样位置在两种采样率之间换算。
func scalePosition(pos int, from, to beep.SampleRate) int {
	if from <= 0 || from == to {
		return pos
	}
	return int(float64(pos) * float64(to) / float64(from))
}

// seekClamped seeks inside the decoder length bounds.
//
// seekClamped 在解码器长度范围内定位。
func seekClamped(s beep.StreamSeekCloser, pos int) error {
	if pos < 0 {
		pos = 0
	}
	if length := s.Len(); length > 0 && pos >= length {
		pos = length - 1
	}
	return s.Seek(pos)
}

// applyUpgradedSong refreshes song state after the playing file changed.
//
// applyUpgradedSong 在正在播的文件变更后刷新歌曲状态。
func (a *App) applyUpgradedSong(path string) {
	a.setCurrentSong(path)
	if a.mprisServer != nil {
		a.mprisServer.UpdateSong(path)
	}
	if playerPage, ok := a.pages[0].(*PlayerPage); ok {
		playerPage.UpdateSong(path)
		if a.currentPageIndex == 0 {
			playerPage.View()
		}
	}
}
