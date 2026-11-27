package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/speaker"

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
			now := time.Now()
			os.Chtimes(coverPath, now, now)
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
		SavePlaylist(a.Playlist, a.LibraryPath)
		SavePlayHistory(a.playHistory, a.LibraryPath)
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

// networkRetryDelay is the pause before the same play request starts again
// after a network failure. The song keeps loading during it: nothing is
// reported and no song is skipped.
//
// networkRetryDelay 是网络失败后同一播放请求重新发起前的等待。期间歌曲继续
// 加载，不发通知也不跳歌。
const networkRetryDelay = 3 * time.Second

// networkFailureMarkers name the error texts that come from the network
// instead of from the content of a song. A failure carrying one keeps loading
// the same song; a missing url or a broken file still skips it.
//
// networkFailureMarkers 列出网络来源的错误文案，与歌曲内容本身无关。带这些
// 文案的失败继续加载同一首歌；缺地址、坏文件仍要跳歌。
var networkFailureMarkers = []string{
	"connection refused",
	"connection reset",
	"broken pipe",
	"no such host",
	"network is unreachable",
	"i/o timeout",
	"dial tcp",
	"timeout",
	"unexpected eof",
	"http 5",
	"http 408",
	"http 429",
}

// isNetworkFailure reports whether a play failure came from the network.
//
// isNetworkFailure 报告播放失败是否来自网络。
func isNetworkFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errStreamStall) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range networkFailureMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// retrySongNetwork keeps loading one song after a network failure: the same
// work restarts after a short pause and any newer play request replaces it.
// Nothing is reported and no song is skipped.
//
// retrySongNetwork 在网络失败后继续加载同一首歌：稍后重跑同一件事，更新的
// 播放请求会作废它。不发通知也不跳歌。
func (a *App) retrySongNetwork(songPath string, resumeAt int, again func()) {
	gen := a.playGen
	time.AfterFunc(networkRetryDelay, func() {
		a.actionQueue <- func() {
			if !a.isCurrentPlayGen(gen) {
				return
			}
			if resumeAt > 0 {
				a.resumeMu.Lock()
				a.resumePath = songPath
				a.resumeAt = resumeAt
				a.resumeMu.Unlock()
			}
			again()
		}
	})
}

// resumeSongAfterNetwork reloads the song a network failure interrupted. The
// fresh chain continues at the stopped position; nothing is reported and no
// song is skipped.
//
// resumeSongAfterNetwork 重新加载被网络故障打断的歌。新链从停止位置续播，
// 不发通知也不跳歌。
func (a *App) resumeSongAfterNetwork(songPath string) {
	pos := 0
	speaker.Lock()
	if a.player != nil && a.player.streamer != nil {
		pos = a.player.streamer.Position()
	}
	speaker.Unlock()
	a.retrySongNetwork(songPath, pos, func() {
		a.PlaySongWithSwitchAndRender(songPath, false, false)
	})
}

// applyPendingResume seeks the fresh chain to the position a network failure
// interrupted, so the song continues where it stopped.
//
// applyPendingResume 把新链跳到网络故障中断的位置，歌曲从断点续播。
func (a *App) applyPendingResume(songPath string) {
	a.resumeMu.Lock()
	path, at := a.resumePath, a.resumeAt
	a.resumePath, a.resumeAt = "", 0
	a.resumeMu.Unlock()
	if path != songPath || at <= 0 || a.player == nil {
		return
	}
	speaker.Lock()
	if at >= a.player.streamer.Len() {
		at = max(a.player.streamer.Len()-1, 0)
	}
	if err := a.player.streamer.Seek(at); err == nil {
		a.player.resampler.Reset()
	}
	speaker.Unlock()
}

// handlePlayFailure hides a song that cannot play: the failure goes out as a
// system notification and playback continues with the next playlist entry, so
// a switch never leaves silence behind. It runs on the main thread.
//
// handlePlayFailure 隐藏无法播放的歌：失败以系统通知发出，播放从播放列表的
// 下一条继续，切歌不会留下静音。在主线程运行。
func (a *App) handlePlayFailure(songPath, message string) {
	a.MarkFileAsCorrupted(songPath)
	a.sendErrorNotification(message)
	a.skipFailedSong(songPath)
}

// skipFailedSong starts the first playable playlist entry after the failed
// one. Paths already marked corrupted and the failed path itself are passed
// over, so a playlist full of broken songs ends in silence instead of a loop.
//
// skipFailedSong 从失败条目之后第一条可播放的歌开始播放。已标记损坏的路径与
// 失败路径本身跳过，整份歌单都损坏时以静音收场而不是死循环。
func (a *App) skipFailedSong(failedPath string) {
	if len(a.Playlist) == 0 {
		a.stopPlaybackAndClear()
		return
	}
	start := 0
	if idx := slices.Index(a.Playlist, failedPath); idx >= 0 {
		start = idx + 1
	}
	for i := range a.Playlist {
		cand := a.Playlist[(start+i)%len(a.Playlist)]
		if cand == failedPath || cand == a.currentSongPath || a.IsFileCorrupted(cand) {
			continue
		}
		if err := a.PlaySongWithSwitchAndRender(cand, false, false); err != nil {
			a.handlePlayFailure(cand, uiText("Playback failed: ", "播放失败：")+err.Error())
			return
		}
		return
	}
	a.stopPlaybackAndClear()
}

// nextPlayGen starts a new play generation. Every async install remembers its
// generation and drops itself when a newer request started, so a slower
// request can never overwrite a newer choice.
//
// nextPlayGen 开始新的播放世代。每个异步安装记住自己的世代，发现更新的请求已
// 开始就丢弃自己，较慢的请求不会覆盖更新的选择。
func (a *App) nextPlayGen() int {
	a.playGen++
	return a.playGen
}

// isCurrentPlayGen reports whether a captured play generation is still the
// newest. It runs on the main thread only.
//
// isCurrentPlayGen 报告捕获的播放世代是否仍是最新的。只在主线程使用。
func (a *App) isCurrentPlayGen(gen int) bool {
	return gen == a.playGen
}

// decodeLocalAsync decodes a local file off the main thread and installs it on
// the main thread, so a slow MP3 frame scan never freezes the interface. The
// switch mutes the current song at once like the online path, and a request
// that a newer one replaced is dropped.
//
// decodeLocalAsync 在主线程之外解码本地文件，在主线程安装，使 MP3 的慢帧扫描
// 不卡界面。与在线路径一样切歌瞬间先静音；被更新请求作废的安装丢弃。
func (a *App) decodeLocalAsync(songPath string, switchToPlayer, forceRender, recordHistory, notify bool) {
	gen := a.nextPlayGen()
	a.pauseForSwitch()
	go func() {
		streamer, format, err := decodeAudioFile(songPath)
		a.actionQueue <- func() {
			if !a.isCurrentPlayGen(gen) {
				if streamer != nil {
					streamer.Close()
				}
				a.settleSwitch(true)
				return
			}
			if err != nil {
				a.settleSwitch(true)
				a.handlePlayFailure(songPath, uiText("Playback failed: ", "播放失败：")+err.Error())
				return
			}
			a.settleSwitch(false)
			if playErr := a.playDecodedSong(songPath, streamer, format, switchToPlayer, forceRender, recordHistory, notify); playErr != nil {
				a.handlePlayFailure(songPath, uiText("Playback failed: ", "播放失败：")+playErr.Error())
			}
		}
	}()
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

// streamWarmer keeps one online song stream warm in the background: the URL
// resolves, the connection opens and the opening bytes download, so the next
// play starts almost at once. Only the newest request matters and only one
// warm stream is kept; a superseded stream is closed.
//
// streamWarmer 在后台保持一首在线歌曲的流预热：解析地址、建立连接、预取开头
// 字节，下一次播放几乎立即开始。只保留最新请求和一条预热流，被顶替的流关闭。
type streamWarmer struct {
	requests chan string
	app      *App
	client   *ncm.Client
	index    *onlineIndex

	mu     sync.Mutex
	warmed *warmedStream
}

// warmedStream is a resolved and opened stream waiting for its play.
//
// warmedStream 是已解析并打开、等待播放的流。
type warmedStream struct {
	path     string
	streamer beep.StreamSeekCloser
	format   beep.Format
	at       time.Time
}

// Warm up limits: how long the cursor must rest before a warm starts, and how
// long a warmed stream stays usable.
//
// 预热限制：光标停留多久后开始预热，以及预热流的可用时长。
const (
	warmSettleDelay = 400 * time.Millisecond
	warmMaxAge      = 2 * time.Minute
)

// newStreamWarmer starts the warm worker.
//
// newStreamWarmer 启动预热工作协程。
func newStreamWarmer(a *App) *streamWarmer {
	w := &streamWarmer{requests: make(chan string, 1), app: a, client: a.ncmClient, index: a.onlineIndex}
	go w.loop()
	return w
}

// request asks for the stream of a path to be warmed. Rapid requests settle
// into one warm for the last path only.
//
// request 请求预热某路径的流。连续快速请求只合并为对最后路径的一次预热。
func (w *streamWarmer) request(path string) {
	if path == "" {
		return
	}
	for {
		select {
		case w.requests <- path:
			return
		default:
			select {
			case <-w.requests:
			default:
			}
		}
	}
}

// take delivers the warmed stream of a path and forgets it. It reports miss
// when nothing warm matches or the warm went stale.
//
// take 交付某路径的预热流并遗忘它。无匹配预热或预热过期时报告未命中。
func (w *streamWarmer) take(path string) (beep.StreamSeekCloser, beep.Format, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	warmed := w.warmed
	if warmed == nil || warmed.path != path {
		return nil, beep.Format{}, false
	}
	w.warmed = nil
	if time.Since(warmed.at) > warmMaxAge {
		warmed.streamer.Close()
		return nil, beep.Format{}, false
	}
	return warmed.streamer, warmed.format, true
}

// loop waits for requests and warms the path the cursor settled on.
//
// loop 等待请求，并预热光标停留的路径。
func (w *streamWarmer) loop() {
	for path := range w.requests {
		latest := path
	settle:
		for {
			select {
			case next := <-w.requests:
				latest = next
			case <-time.After(warmSettleDelay):
				break settle
			}
		}
		w.warm(latest)
	}
}

// warm opens the stream of one path and holds it for the next play. Any
// previous warm is closed.
//
// warm 打开一个路径的流并为下一次播放保留。之前的预热流被关闭。
func (w *streamWarmer) warm(path string) {
	w.mu.Lock()
	if w.warmed != nil && w.warmed.path == path {
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	song, ok := w.index.SongForPath(path)
	if !ok {
		return
	}
	w.app.covers.request(song, path, coverPriUpcoming)
	streamer, format, err := openSongStream(song, w.client, true)
	if err != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.warmed != nil {
		if w.warmed.path == path {
			streamer.Close()
			return
		}
		w.warmed.streamer.Close()
	}
	w.warmed = &warmedStream{path: path, streamer: streamer, format: format, at: time.Now()}
}

// warmStream asks the warmer to prepare the stream of a path.
//
// warmStream 请求预热器准备某路径的流。
func (a *App) warmStream(path string) {
	if a.warmer == nil {
		return
	}
	a.warmer.request(path)
}

// updateCover repaints the player after a late cover arrived: the cached
// cover result of the song is dropped and the page redraws with the new file.
// It compares against the song the audio chain plays, which leads
// App.currentSongPath right after a seamless handoff.
//
// updateCover 在封面晚到后重绘播放器：丢弃该歌的封面缓存结果，
// 用新文件重画。它比对的是音频链正在播放的歌曲；无缝换源刚发生时，
// 该路径领先于 App.currentSongPath。
func (a *App) updateCover(path string) {
	if a.playingSongPath() != path || len(a.pages) == 0 {
		return
	}
	page, ok := a.pages[0].(*PlayerPage)
	if !ok {
		return
	}
	page.coverCacheValid = false
	page.coverCacheFromCover = false
	a.refreshCurrentView()
}

// takeWarmedStream delivers a warmed stream for a path when one is ready.
//
// takeWarmedStream 在有就绪预热流时交付该路径的流。
func (a *App) takeWarmedStream(path string) (beep.StreamSeekCloser, beep.Format, bool) {
	if a.warmer == nil {
		return nil, beep.Format{}, false
	}
	return a.warmer.take(path)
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
		o.app.handlePlayFailure(path, uiText("Playback failed: ", "播放失败：")+err.Error())
	}
}

// pauseForSwitch silences the current playback the moment a switch is
// requested, so every press answers at once even while the next stream is
// still opening. Repeat presses stay allowed.
//
// pauseForSwitch 在请求切歌的瞬间让当前播放静音，即使下一条流还在打开，
// 每次按键都立即得到回应。重复按键照常生效。
func (a *App) pauseForSwitch() {
	a.cancelPlaylistRecovery()
	speaker.Lock()
	wasPaused := true
	if a.player != nil {
		wasPaused = a.player.ctrl.Paused
		a.player.ctrl.Paused = true
	}
	speaker.Unlock()
	a.switchMu.Lock()
	a.switchesInFlight++
	if !wasPaused {
		a.switchPaused = true
	}
	a.switchMu.Unlock()
}

// settleSwitch records that one switch finished. When the last in-flight
// switch failed it undoes the pause, so the current song keeps playing.
//
// settleSwitch 记录一次切歌落定。最后一条在途切歌失败时撤销暂停，
// 当前歌曲继续播放。
func (a *App) settleSwitch(failed bool) {
	a.switchMu.Lock()
	a.switchesInFlight--
	last := a.switchesInFlight <= 0
	resume := failed && last && a.switchPaused
	if last || !failed {
		a.switchPaused = false
	}
	a.switchMu.Unlock()
	if resume && a.player != nil {
		speaker.Lock()
		a.player.ctrl.Paused = false
		speaker.Unlock()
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
	gen := a.nextPlayGen()
	a.pauseForSwitch()
	a.onlineStatus(uiText("Connecting: ", "连接中：") + song.Artists + " - " + song.Name)
	go func() {
		a.covers.request(song, placeholder, coverPriPlaying)
		dec, format, ok := a.takeWarmedStream(placeholder)
		var err error
		if !ok {
			dec, format, err = openSongStream(song, a.ncmClient, false)
		}
		a.actionQueue <- func() {
			delete(a.onlinePending, placeholder)
			if !a.isCurrentPlayGen(gen) {
				if dec != nil {
					dec.Close()
				}
				a.settleSwitch(true)
				return
			}
			if err != nil {
				a.settleSwitch(true)
				if isNetworkFailure(err) {
					a.retrySongNetwork(placeholder, 0, func() {
						a.streamOnlineSong(placeholder, song, switchToPlayer, forceRender, recordHistory, notify)
					})
					return
				}
				a.markOnlineFailure(placeholder)
				a.handlePlayFailure(placeholder, uiText("Connection failed: ", "连接失败：")+err.Error())
				return
			}
			a.settleSwitch(false)
			if playErr := a.playDecodedSong(placeholder, dec, format, switchToPlayer, forceRender, recordHistory, notify); playErr != nil {
				dec.Close()
				a.handlePlayFailure(placeholder, uiText("Playback failed: ", "播放失败：")+playErr.Error())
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
	gen := a.playGen
	a.pendingMu.Lock()
	token := a.pendingToken
	a.pendingMu.Unlock()
	song, ok := a.onlineSongFor(path)
	if !ok {
		delete(a.onlinePending, path)
		return
	}
	a.onlineStatus(uiText("Connecting: ", "连接中：") + song.Artists + " - " + song.Name)
	go func() {
		a.covers.request(song, path, coverPriPlaying)
		dec, format, ok := a.takeWarmedStream(path)
		var err error
		if !ok {
			dec, format, err = openSongStream(song, a.ncmClient, true)
		}
		a.actionQueue <- func() {
			delete(a.onlinePending, path)
			a.pendingMu.Lock()
			listChanged := token != a.pendingToken
			a.pendingMu.Unlock()
			if !a.isCurrentPlayGen(gen) || listChanged {
				if dec != nil {
					dec.Close()
				}
				return
			}
			if err != nil {
				if isNetworkFailure(err) {
					a.retrySongNetwork(path, 0, func() { a.startOnlineAdvance(path) })
					return
				}
				a.markOnlineFailure(path)
				a.handlePlayFailure(path, uiText("Connection failed: ", "连接失败：")+err.Error())
				return
			}
			if a.player == nil || a.player.queue == nil {
				dec.Close()
				return
			}
			a.player.queue.armNext(a.wrapDeviceRate(dec, format), path)
		}
	}()
}
