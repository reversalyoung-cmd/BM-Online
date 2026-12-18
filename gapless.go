package main

import (
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/speaker"
)

// predecodeWindow is how much remaining playback time triggers the background
// decode of the next song.
//
// predecodeWindow 是当前歌曲剩余多少播放时间时触发后台预解码下一首。
const predecodeWindow = 15 * time.Second

// stallRecoverTicks is how many UI ticks a playback position may stay put
// while it should be playing before the recovery nudge runs. One tick is half
// a second, so a silent deadlock never outlives ten seconds.
//
// stallRecoverTicks 是播放位置本该前进却原地不动的 UI tick 上限，超过后触发
// 恢复推动。一个 tick 半秒，静音死锁因此最多活十秒。
const stallRecoverTicks = 3

// stallReloadLimit bounds how many times one song is rebuilt after the same
// position stalls. A song that keeps stalling past it is treated as a failed
// play, so the queue reports it and moves on instead of reloading forever.
//
// stallReloadLimit 限制同一首歌在位置反复停住时被重建的次数。超过后按播放失败
// 处理，队列报告并继续前进，而不是无限重载。
const stallReloadLimit = 2

// streamThinRecoverAfter is how long the buffer may stay thin before the
// watchdog rebuilds the stream. The buffered stream already pauses and resumes
// on its own resume threshold, so a short thin stretch needs no rebuild; only
// a stream that stays thin this long is treated as dead.
//
// streamThinRecoverAfter 是缓冲持续不足多久后由看门狗重开流。缓冲流本身已按
// 恢复阈值自行暂停与恢复，短暂的缓冲不足不需要重建；只有持续这么久仍不足
// 才当作流已断。
const streamThinRecoverAfter = 20 * time.Second

// resumeWatchWindow is how long a resumed playback may sit at the same
// position before the playback engine is rebuilt in the background. A dead
// PulseAudio client after a long pause answers Resume but pulls no samples;
// rebuilding the engine like a restart is the only way back.
//
// resumeWatchWindow 是恢复播放后位置保持不动多久就后台重建播放引擎。
// 长时间暂停后失效的 PulseAudio 客户端会接受 Resume 却不再拉取采样，
// 只有像重启一样重建引擎才能恢复。
const resumeWatchWindow = 7 * time.Second

// queuedSong is a decoder prepared to start right after the current one.
//
// queuedSong 是准备好接在当前解码器之后播放的解码器。
type queuedSong struct {
	decoder beep.StreamSeekCloser
	path    string
}

// gaplessQueue sequences decoders back to back. The audio thread pulls from it
// through the playback chain; when the current decoder drains and another one
// is queued, the handoff happens inside Stream, so the mixer never observes a
// gap and the speaker buffers never run dry.
//
// All Stream calls run while the speaker lock is held; q.mu only orders those
// against the main thread's setNext/takeNext/path/hasNext calls.
//
// gaplessQueue 将解码器首尾相接顺序播放。音频线程通过播放链从它拉取数据；
// 当前解码器耗尽且已排入下一首时，换源在 Stream 内部完成，混音器永远不会
// 观察到间隙，扬声器缓冲也不会枯竭。
//
// 所有 Stream 调用都在 speaker 锁内执行；q.mu 仅用于与主线程的
// setNext/takeNext/path/hasNext 调用同步。
type gaplessQueue struct {
	mu          sync.Mutex
	current     beep.StreamSeekCloser
	currentPath string
	next        *queuedSong
	player      *audioPlayer
	erroredPath string // set when the current decoder errored; consumed by the main thread. / 当前解码器出错时设置；由主线程消费。
	erroredErr  error  // the failure behind erroredPath, for the network decision. / erroredPath 背后的失败原因，供网络判定。

	exhausted atomic.Bool // current drained with nothing queued. / 当前流耗尽且没有排入下一首。

	// dryPending marks one dry exhaust event awaiting the main thread's log;
	// dryPath carries the drained path for that log. Stream only sets them, so
	// the audio thread never touches the log file. dryPath is guarded by mu.
	//
	// dryPending 标记一次待主线程记录的耗尽静音事件；dryPath 保存该事件的
	// 耗尽路径供日志使用。Stream 只置状态，音频线程不接触日志文件。
	// dryPath 由 mu 保护。
	dryPending atomic.Bool
	dryPath    string

	// onExhausted is invoked from the audio thread once when the queue exhausts;
	// it must not block. It lets the fallback advance start immediately instead
	// of waiting up to one UI tick.
	//
	// onExhausted 在队列耗尽时由音频线程调用一次；不得阻塞。它让兜底推进立即启动，
	// 而不是等待最多一个 UI tick。
	onExhausted func()
}

func newGaplessQueue(current beep.StreamSeekCloser, path string) *gaplessQueue {
	return &gaplessQueue{current: current, currentPath: path}
}

// Stream implements beep.Streamer. The handoff to the queued decoder happens
// inside this call, so the mixer never sees a partial buffer at the boundary.
func (q *gaplessQueue) Stream(samples [][2]float64) (int, bool) {
	total := 0
	for len(samples) > 0 {
		q.mu.Lock()
		n, ok := q.current.Stream(samples)
		total += n
		atEnd := !ok || q.current.Position() >= q.current.Len()
		if !atEnd {
			q.mu.Unlock()
			if n == 0 {
				return total, true
			}
			samples = samples[n:]
			continue
		}
		errored := q.current.Err() != nil
		if errored {
			q.erroredPath = q.currentPath
			q.erroredErr = q.current.Err()
		}
		if q.next == nil || errored {
			// Nothing (usable) queued: pad with silence and keep the chain
			// alive in the mixer. Returning ok == false would get the chain
			// removed, and the resampler's source-domain counters would then
			// desync from the decoder armed by the fallback advance, leaving
			// playback stuck in silence. The exhaust callback fires the
			// advance immediately; the tick safety net remains as a fallback.
			//
			// 没有（可用的）排入项：以静音填充并让链在混音器中保持存活。
			// 返回 ok == false 会让链被移除，resampler 的源域计数器将与
			// 兜底推进武装的新解码器失配，导致播放永久卡在静音。耗尽回调
			// 立即触发推进；tick 安全网仍作兜底。
			if q.next != nil {
				q.next.decoder.Close()
				q.next = nil
			}
			first := !q.exhausted.Swap(true)
			if first {
				q.dryPath = q.currentPath
				q.dryPending.Store(true)
			}
			q.mu.Unlock()
			if first {
				noteSilenceStart()
				q.fireExhausted()
			}
			clear(samples[n:])
			total += len(samples) - n
			return total, true
		}
		old := q.current
		q.current = q.next.decoder
		q.currentPath = q.next.path
		q.next = nil
		if q.player != nil {
			q.player.streamer = q.current
		}
		q.mu.Unlock()
		old.Close()
		samples = samples[n:]
	}
	return total, true
}

// Err implements beep.Streamer.
func (q *gaplessQueue) Err() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.current.Err()
}

// fireExhausted invokes the exhaust callback from the audio thread. The chain
// is removed by the mixer in the same Stream call, so this fires once per arm.
//
// fireExhausted 在音频线程触发耗尽回调。mixer 会在同一次 Stream 调用中移除链，
// 因此每次武装只会触发一次。
func (q *gaplessQueue) fireExhausted() {
	if q.onExhausted != nil {
		q.onExhausted()
	}
}

// setNext queues a decoder to start seamlessly when the current one drains.
// Any previously queued song is closed and replaced.
//
// setNext 排入一个解码器，在当前解码器耗尽时无缝接续。之前排入的歌曲会被
// 关闭并替换。
func (q *gaplessQueue) setNext(decoder beep.StreamSeekCloser, path string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.next != nil {
		q.next.decoder.Close()
	}
	q.next = &queuedSong{decoder: decoder, path: path}
}

// clearExhausted lifts the exhaust state and reports the end of the silence
// it padded, so the network wait bookkeeping sees the sound return.
//
// clearExhausted 解除耗尽状态并上报其静音结束，
// 让网络等待记账看到声音回来了。
func (q *gaplessQueue) clearExhausted() {
	if q.exhausted.Swap(false) {
		noteSilenceEnd()
	}
}

// armNext queues a decoder for a queue that already ran dry and clears the
// exhaust state so the handoff can happen on the next pull.
//
// armNext 为已经耗尽的队列排入解码器，并清除耗尽状态，使下一次拉取完成换源。
func (q *gaplessQueue) armNext(decoder beep.StreamSeekCloser, path string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.next != nil {
		q.next.decoder.Close()
	}
	q.next = &queuedSong{decoder: decoder, path: path}
	q.clearExhausted()
	q.erroredPath = ""
	q.erroredErr = nil
}

// takeNext removes and returns the queued song, if any.
//
// takeNext 移除并返回已排入的歌曲（如果存在）。
func (q *gaplessQueue) takeNext() *queuedSong {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := q.next
	q.next = nil
	return n
}

// nextPath returns the path of the prepared next song, if any.
//
// nextPath 返回已预备的下一首歌曲路径（如果有）。
func (q *gaplessQueue) nextPath() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.next == nil {
		return ""
	}
	return q.next.path
}

// resetTo re-arms the queue around a fresh decoder after it was drained.
//
// resetTo 在队列耗尽后用新解码器重新武装队列。
func (q *gaplessQueue) resetTo(decoder beep.StreamSeekCloser, path string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.current = decoder
	q.currentPath = path
	q.next = nil
	q.erroredPath = ""
	q.erroredErr = nil
	q.clearExhausted()
}

// takeErrored returns and clears the path and the failure of a decoder that
// errored, if any; the caller decides between a network retry and a skip.
//
// takeErrored 返回并清除出错解码器的路径与失败原因（如果存在）；
// 调用方决定网络重试还是跳歌。
func (q *gaplessQueue) takeErrored() (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	p := q.erroredPath
	e := q.erroredErr
	q.erroredPath = ""
	q.erroredErr = nil
	return p, e
}

// pathTry returns the path of the current decoder without waiting for the
// audio thread: false means the queue is busy decoding, so the caller retries
// on its next tick.
//
// pathTry 不等待音频线程就返回当前解码器的路径：返回 false 表示队列正在解码，
// 调用方下一个 tick 重试。
func (q *gaplessQueue) pathTry() (string, bool) {
	if !q.mu.TryLock() {
		return "", false
	}
	defer q.mu.Unlock()
	return q.currentPath, true
}

// hasNextTry reports whether a handoff is armed without waiting for the audio
// thread. A busy queue reports true, so the caller never arms a second one.
//
// hasNextTry 不等待音频线程就报告是否已排入接续解码器。队列忙时报告 true，
// 调用方因此不会再排入第二个。
func (q *gaplessQueue) hasNextTry() bool {
	if !q.mu.TryLock() {
		return true
	}
	defer q.mu.Unlock()
	return q.next != nil
}

// takeDryPathTry returns the pending dry exhaust path without waiting for the
// audio thread. The flag is put back when the queue is busy.
//
// takeDryPathTry 不等待音频线程就返回待记录的耗尽路径。队列忙时把标记放回去。
func (q *gaplessQueue) takeDryPathTry() (string, bool) {
	if !q.dryPending.Swap(false) {
		return "", true
	}
	if !q.mu.TryLock() {
		q.dryPending.Store(true)
		return "", false
	}
	defer q.mu.Unlock()
	return q.dryPath, true
}

// tickPlayback advances the gapless machinery once per UI tick regardless of
// the visible page: applies state after a seamless queue handoff, arms the
// background predecode, and drives the fallback advance at true EOF.
//
// tickPlayback 每个 UI tick 执行一次，与当前可见页面无关：在队列无缝换源后
// 同步状态、武装后台预解码，并在真实 EOF 时驱动兜底推进。
func (a *App) tickPlayback() {
	a.publishCoverPlayback()
	if a.player == nil || len(a.Playlist) == 0 {
		return
	}
	a.watchResume()

	if a.player.queue != nil {
		if dp, ok := a.player.queue.takeDryPathTry(); ok && dp != "" {
			l.Warnf("队列耗尽静音：next 为空，当前 %q", dp)
		}
		if hp, ok := a.player.queue.pathTry(); ok && hp != a.currentSongPath {
			a.finishAutoSongSwitch(hp)
		}
	}

	speaker.Lock()
	pos := a.player.streamer.Position()
	total := a.player.streamer.Len()
	speaker.Unlock()

	if a.playMode != 0 {
		prepTotal := total
		if !a.streamLenExact {
			prepTotal = 0
		}
		a.prepareNextIfNeeded(pos, prepTotal)
		if a.streamLenExact && total > 0 && pos >= total {
			a.stallTicks = 0
			a.handleAutoAdvance()
			return
		}
		if !a.streamLenExact && a.player.queue != nil && a.player.queue.exhausted.Load() {
			a.stallTicks = 0
			a.handleAutoAdvance()
			return
		}
	}
	a.watchStall(pos)
}

// watchStall tracks the playback position across ticks and recovers a chain
// that stays silent while it should play: after stallRecoverTicks ticks at
// one position it advances the dry queue or seeks to that position again, so
// a silent deadlock never outlives a few seconds. A paused player and a
// moving position reset the watch.
//
// watchStall 跨 tick 跟踪播放位置并恢复本该出声却静止的链：同一位置满
// stallRecoverTicks 个 tick 后推进耗尽的队列或重新跳到该位置，静音死锁
// 最多活几秒。暂停与位置变化都会重置监视。
func (a *App) watchStall(pos int) {
	speaker.Lock()
	paused := a.player.ctrl.Paused
	speaker.Unlock()
	if paused || pos != a.stallPos {
		a.stallPos = pos
		a.stallTicks = 0
		return
	}
	if a.deviceRecovering.Load() || a.softRestarting.Load() || time.Now().Before(a.deviceNextRecoverAt) || time.Now().Before(a.serverBackoffUntil) {
		a.stallTicks = 0
		a.stallReloads = 0
		return
	}
	a.stallTicks++
	if a.stallTicks < stallRecoverTicks {
		return
	}
	a.stallTicks = 0
	if a.player.queue != nil && a.player.queue.exhausted.Load() {
		l.Warnf("播放停摆：队列耗尽未推进，强制推进")
		a.handleAutoAdvance()
		return
	}
	if playbackBandwidth.thinNow() {
		if a.thinSince.IsZero() {
			a.thinSince = time.Now()
		}
		if time.Since(a.thinSince) < streamThinRecoverAfter {
			return
		}
		a.thinSince = time.Time{}
		l.Warnf("播放停摆：缓冲持续不足 %s，重开当前歌曲", streamThinRecoverAfter)
		a.stallRecoveries = 0
		a.reloadCurrentSong()
		return
	}
	a.thinSince = time.Time{}
	if a.stallRecoveries > 0 {
		a.stallRecoveries = 0
		if a.stallReloads >= stallReloadLimit {
			path := a.currentSongPath
			a.stallReloads = 0
			if a.deviceRecovered {
				a.deviceRecovered = false
				l.Warnf("播放停摆：设备恢复后仍停住，按播放失败处理")
				a.handlePlayFailure(path, uiText("Playback keeps stalling on this song", "这首歌播放反复停住"))
				return
			}
			l.Warnf("播放停摆：多次重建仍停住，重置音频设备")
			a.recoverAudioDevice()
			return
		}
		a.stallReloads++
		l.Warnf("播放停摆：重新定位无效，重建当前歌曲")
		a.reloadCurrentSong()
		return
	}
	a.stallRecoveries = 1
	l.Warnf("播放停摆：位置 %d 不动，重新定位恢复", pos)
	speaker.Lock()
	if err := a.player.streamer.Seek(pos); err != nil {
		l.Warnf("恢复跳转失败：%v", err)
	}
	a.player.resampler.Reset()
	speaker.Unlock()
	if a.player.queue != nil {
		a.player.queue.clearExhausted()
	}
}

// reloadCurrentSong reopens the current song through the normal play path, so
// a chain no seek can revive is rebuilt once. The audio device is left alone:
// the suspend/resume path owns it, and rebuilding it here made PulseAudio
// reinitialization time out after a long pause. The decode runs in the
// background and the install runs on the main thread.
//
// reloadCurrentSong 经由正常播放路径重新打开当前歌曲，seek 救不回来的链因此
// 重建一次。音频设备不动：挂起与恢复由 suspend/resume 负责，
// 在这里重建会让 PulseAudio 在长时间暂停后重初始化超时。
// 解码在后台，安装回主线程。
func (a *App) reloadCurrentSong() {
	path := a.currentSongPath
	if path == "" {
		return
	}
	gen := a.playGen
	resumeAt := 0
	if a.player != nil {
		speaker.Lock()
		resumeAt = a.player.streamer.Position()
		speaker.Unlock()
	}
	a.onlineStatus(uiText("Reloading: ", "重新加载：") + filepath.Base(path))
	a.goSafe("reload song", func() {
		dec, format, err := a.decodeAudioSource(path)
		a.enqueueAction(func() {
			if !a.isCurrentPlayGen(gen) || a.currentSongPath != path {
				if dec != nil {
					dec.Close()
				}
				return
			}
			if err != nil {
				if a.noteServerBusy(err) {
					if a.serverBusyCount >= serverBusySkipAfter {
						l.Warnf("重新加载连续被服务端拒绝 %d 次，跳过该歌\n\nReload refused %d times, skipping the song", a.serverBusyCount, a.serverBusyCount)
						a.serverBusyCount = 0
						a.serverBusyNotified = false
						a.serverBackoffUntil = time.Time{}
						a.handlePlayFailure(path, uiText("Server refused the stream: ", "服务端拒绝播放：")+err.Error())
						return
					}
					l.Warnf("重新加载被服务端拒绝，退避后重试：%v\n\nReload refused by the server, retrying after backoff: %v", err, err)
					return
				}
				if isNetworkFailure(err) {
					a.retrySongNetwork(func() { a.reloadCurrentSong() })
					return
				}
				l.Warnf("重新加载失败：%v", err)
				return
			}
			if err := a.playDecodedSong(path, dec, format, false, true, false, false); err != nil {
				l.Warnf("重新安装失败：%v", err)
				return
			}
			if resumeAt <= 0 || a.player == nil {
				return
			}
			speaker.Lock()
			if err := a.player.streamer.Seek(resumeAt); err != nil {
				l.Warnf("重新加载后跳转失败：%v", err)
			}
			a.player.resampler.Reset()
			speaker.Unlock()
		})
	})
}

// computeNextPath determines which song follows currentPath under the active
// play mode, mirroring the manual next-song selection.
//
// computeNextPath 按当前播放模式确定 currentPath 之后的歌曲，与手动切歌的选择逻辑一致。
func (a *App) computeNextPath(currentPath string) (string, bool) {
	if len(a.Playlist) == 0 {
		return "", false
	}
	idx := slices.Index(a.Playlist, currentPath)
	if idx < 0 {
		return "", false
	}
	switch a.playMode {
	case 1:
		return a.Playlist[(idx+1)%len(a.Playlist)], true
	case 2:
		if a.isNavigatingHistory && a.historyIndex >= 0 && a.historyIndex < len(a.playHistory)-1 {
			return a.playHistory[a.historyIndex+1], true
		}
		return a.Playlist[a.pickRandomIndex(currentPath)], true
	default:
		return "", false
	}
}

// prepNextSongEarly prepares the song that follows the current one the moment
// the current song finished caching: the warmer takes the cover at the
// upcoming priority and opens the stream early, so the handoff never waits on
// the network.
//
// prepNextSongEarly 在当前歌曲缓存完的那一刻准备下一首：预热器以即将播放的
// 优先级取封面并提前开串流，切换不等网络。
func (a *App) prepNextSongEarly() {
	path, ok := a.computeNextPath(a.currentSongPath)
	if !ok {
		return
	}
	a.warmStream(path)
}

// prepareNextIfNeeded decodes the next song in the background once the current
// one is within the predecode window of its end. Same-rate songs are queued
// into the gapless queue for a seamless handoff; songs needing a sample-rate
// change are held for the advance path, which still skips the decode wait.
// The position and the length come from the caller, so one speaker lock per
// tick serves both this and the end-of-song check.
//
// prepareNextIfNeeded 在当前歌曲进入预解码窗口后于后台解码下一首。采样率相同的
// 歌曲排入无缝队列；需要变更采样率的歌曲暂存给推进路径，仍然省去解码等待。
// 位置与总长由调用方传入，一次 speaker 锁同时服务本函数与曲终检查。
func (a *App) prepareNextIfNeeded(pos, total int) {
	if a.player == nil || a.player.queue == nil {
		return
	}
	if a.playMode != 1 && a.playMode != 2 || len(a.Playlist) == 0 {
		return
	}

	if total <= 0 || pos > total {
		return
	}
	if total-pos > a.player.sampleRate.N(predecodeWindow) {
		return
	}

	q := a.player.queue
	a.pendingMu.Lock()
	if a.pendingPreparing || q.hasNextTry() {
		a.pendingMu.Unlock()
		return
	}
	a.pendingPreparing = true
	token := a.pendingToken
	a.pendingMu.Unlock()

	path, ok := a.computeNextPath(a.currentSongPath)
	if !ok {
		a.pendingMu.Lock()
		a.pendingPreparing = false
		a.pendingMu.Unlock()
		return
	}

	a.goSafe("prepare next song", func() {
		dec, format, err := a.decodeAudioSource(path)
		if err == nil {
			if song, ok := a.onlineSongFor(path); ok {
				a.covers.request(song, path, coverPriUpcoming)
			}
		}
		a.enqueueAction(func() {
			a.pendingMu.Lock()
			stale := token != a.pendingToken
			a.pendingPreparing = false
			a.pendingMu.Unlock()
			if err != nil {
				if !isNetworkFailure(err) {
					a.MarkFileAsCorrupted(path)
				}
				return
			}
			if stale || a.player == nil || a.player.queue != q {
				dec.Close()
				return
			}
			q.setNext(a.wrapDeviceRate(dec, format), path)
		})
	})
}

// armQueueExhaust wires the queue's exhaust callback so the fallback advance
// starts immediately instead of waiting up to one UI tick. The hand-off never
// waits: the audio thread only appends when the pump lock is free, and the
// tick safety net remains as a fallback.
//
// armQueueExhaust 接上队列的耗尽回调，使兜底推进立即启动而非等待最多一个
// UI tick。交接从不等待：音频线程只在泵锁空闲时追加，tick 安全网仍作兜底。
func (a *App) armQueueExhaust(q *gaplessQueue) {
	q.onExhausted = func() {
		if a.actions != nil {
			a.actions.tryPush(a.handleAutoAdvance)
		}
	}
}

// invalidatePendingNext drops any prepared decoder (queued or in flight);
// called whenever the playlist, mode or current song changes.
//
// invalidatePendingNext 丢弃所有已准备的解码器（已排入或在途）；
// 播放列表、模式或当前歌曲变化时调用。
func (a *App) invalidatePendingNext() {
	a.pendingMu.Lock()
	a.pendingToken++
	a.pendingPreparing = false
	var queued *queuedSong
	if a.player != nil && a.player.queue != nil {
		queued = a.player.queue.takeNext()
	}
	a.pendingMu.Unlock()
	if queued != nil {
		queued.decoder.Close()
	}
}

// handleAutoAdvance switches to the next song after the queue exhausted at
// true EOF, which happens when the predecode lost the race or the next track
// needs a sample-rate change. The whole song has already played; only the
// transition gap remains, and only for the rate-change case. The decode runs
// in the background, so the interface never waits for the file. Idempotent.
//
// handleAutoAdvance 在队列于真实 EOF 处耗尽后切换到下一首——预解码未赶上或
// 下一首需要变更采样率时发生。整首歌已完整播放；仅换源间隙残留，且仅限
// 采样率变化的情形。解码在后台，界面不等文件。幂等。
func (a *App) handleAutoAdvance() {
	if a.player == nil || a.player.queue == nil {
		return
	}
	q := a.player.queue
	if !q.exhausted.Load() {
		return
	}
	if hp, ok := q.pathTry(); !ok {
		return
	} else if hp != a.currentSongPath {
		l.Warnf("推进被跳过：队列路径 %q 与当前 %q 不一致", hp, a.currentSongPath)
		return
	}
	if ep, epErr := q.takeErrored(); ep != "" {
		a.MarkFileAsCorrupted(ep)
		if epErr != nil {
			a.sendErrorNotification(uiText("Playback failed: ", "播放失败：") + epErr.Error())
		}
	}
	if a.advancing.Swap(true) {
		return
	}

	nextPath, ok := a.pickAdvancePath()
	if !ok {
		a.advancing.Store(false)
		a.stopPlaybackAndClear()
		return
	}
	if !fileExists(nextPath) {
		if _, known := a.onlineSongFor(nextPath); known {
			a.advancing.Store(false)
			a.startOnlineAdvance(nextPath)
			return
		}
	}
	a.goSafe("advance decode", func() {
		dec, format, err := decodeAudioFile(nextPath)
		a.enqueueAction(func() {
			if err != nil {
				a.advancing.Store(false)
				a.MarkFileAsCorrupted(nextPath)
				a.sendErrorNotification(uiText("Playback failed: ", "播放失败：") + err.Error())
				a.handleAutoAdvance()
				return
			}
			if a.player == nil || a.player.queue != q {
				a.advancing.Store(false)
				dec.Close()
				return
			}
			dec = a.wrapDeviceRate(dec, format)

			speaker.Lock()
			old := a.player.streamer
			a.player.streamer = dec
			a.player.queue.resetTo(dec, nextPath)
			speaker.Unlock()
			old.Close()

			// The chain is still in the mixer: the queue pads silence instead of
			// draining on exhaust, so re-adding it would duplicate the streamer.
			//
			// 链仍在混音器中：队列耗尽时以静音填充而非排干，重新添加会导致流重复。
			a.finishAutoSongSwitch(nextPath)
			a.advancing.Store(false)
		})
	})
}

// pickAdvancePath returns the first playable playlist entry the current play
// mode leads to, skipping entries already marked corrupted. It reports false
// when every entry the mode reaches is corrupted or already tried, so a
// playlist full of broken songs ends in silence instead of a loop. A playlist
// of one song keeps playing that song, like the manual next key does.
//
// pickAdvancePath 返回当前播放模式指向的第一条可播放条目，跳过已标记损坏的条目。
// 模式可达的条目全部损坏或已试过时返回 false，整份歌单都损坏时以静音收场
// 而不是死循环。只有一首歌的歌单继续播这首，与手动下一首一致。
func (a *App) pickAdvancePath() (string, bool) {
	tried := make(map[string]bool)
	path := a.currentSongPath
	for range len(a.Playlist) + 1 {
		next, ok := a.computeNextPath(path)
		if !ok || tried[next] {
			return "", false
		}
		tried[next] = true
		if !a.IsFileCorrupted(next) {
			return next, true
		}
		path = next
	}
	return "", false
}

// finishAutoSongSwitch applies playlist history, storage, MPRIS and UI state
// after the audio has already switched songs (queue handoff or advance).
//
// finishAutoSongSwitch 在音频已切换歌曲（队列换源或推进）后应用播放历史、
// 存储、MPRIS 与界面状态。
func (a *App) finishAutoSongSwitch(path string) {
	if song, ok := a.onlineSongFor(path); ok {
		a.covers.request(song, path, coverPriPlaying)
	}
	if path == a.currentSongPath {
		return
	}
	if a.playMode == 2 && a.isNavigatingHistory && a.historyIndex >= 0 && a.historyIndex < len(a.playHistory)-1 && a.playHistory[a.historyIndex+1] == path {
		a.historyIndex++
	} else {
		a.addToPlayHistory(path)
	}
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
	if len(a.Playlist) > 1 {
		a.notifySongChange(path)
	}
}

// rebuildChainForPlaybackMode swaps the chain's inner streamer after the play
// mode changed: repeat-one keeps looping through Loop2, list/random modes play
// through the gapless queue. The decoder and its position are preserved.
//
// rebuildChainForPlaybackMode 在播放模式变化后替换链的内层流：单曲循环继续用
// Loop2 循环，列表/随机模式走无缝队列。解码器及其位置保持不变。
func (a *App) rebuildChainForPlaybackMode() {
	if a.player == nil {
		return
	}
	speaker.Lock()
	dec := a.player.streamer
	wantQueue := a.playMode == 1 || a.playMode == 2
	switch {
	case wantQueue && a.player.queue == nil:
		q := newGaplessQueue(dec, a.currentSongPath)
		q.player = a.player
		a.armQueueExhaust(q)
		a.player.queue = q
		a.player.ctrl.Streamer = q
	case !wantQueue && a.player.queue != nil:
		if n := a.player.queue.takeNext(); n != nil {
			n.decoder.Close()
		}
		ls, err := beep.Loop2(dec)
		if err != nil {
			speaker.Unlock()
			l.Warnf("failed to rebuild loop streamer: %v\n\n警告: 重建循环流失败: %v", err, err)
			return
		}
		a.player.queue = nil
		a.player.ctrl.Streamer = ls
	default:
		speaker.Unlock()
		return
	}
	speaker.Unlock()
	a.invalidatePendingNext()
}

// startResumeWatch arms the resume check after playback resumes at pos.
//
// startResumeWatch 在播放从 pos 恢复后武装恢复检查。
func (a *App) startResumeWatch(pos int) {
	a.resumeWatching = true
	a.resumeWatchAt = time.Now()
	a.resumeWatchPos = pos
}

// clearResumeWatch drops the resume check when playback pauses again.
//
// clearResumeWatch 在再次暂停时取消恢复检查。
func (a *App) clearResumeWatch() {
	a.resumeWatching = false
}

// watchResume rebuilds the playback engine in the background when a resume
// sits at the same position for the whole window: Resume answered but the
// PulseAudio stream pulls nothing. A moved position or a pause drops the
// check.
//
// watchResume 在恢复播放后位置整段窗口都不动时于后台重建播放引擎：
// Resume 返回成功但 PulseAudio 流不再拉取数据。位置前进或再次暂停时取消检查。
func (a *App) watchResume() {
	if !a.resumeWatching || a.player == nil {
		return
	}
	speaker.Lock()
	paused := a.player.ctrl.Paused
	pos := a.player.streamer.Position()
	speaker.Unlock()
	if paused || pos != a.resumeWatchPos {
		a.resumeWatching = false
		return
	}
	if time.Since(a.resumeWatchAt) < resumeWatchWindow {
		return
	}
	a.resumeWatching = false
	if !a.softRestarting.CompareAndSwap(false, true) {
		return
	}
	a.softRestartPlayer()
}

// softRestartPlayer rebuilds the audio context in the background: a fresh
// PulseAudio client takes over while the mixer and the playing chain stay
// untouched, so playback continues from the paused position without reopening
// the stream or seeking.
//
// softRestartPlayer 在后台重建音频上下文：新的 PulseAudio 客户端接手，
// 混音器与播放链保持不动，播放从暂停位置继续，不重开流也不跳转。
func (a *App) softRestartPlayer() {
	rate := a.sampleRate
	if rate == 0 {
		rate = 44100
	}
	l.Warnf("恢复播放超时，后台重建音频上下文\n\nResume took too long, rebuilding the audio context")
	goSafe("soft restart playback", func() {
		err := speaker.Restart(rate, rate.N(time.Second/30))
		a.enqueueAction(func() {
			defer a.softRestarting.Store(false)
			if err != nil {
				l.Warnf("重建音频上下文失败：%v\n\nRebuilding the audio context failed: %v", err, err)
			}
		})
	})
}
