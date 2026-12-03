package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	_ "image/png"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dhowden/tag"
	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/effects"
	"github.com/gopxl/beep/v2/flac"
	"github.com/gopxl/beep/v2/speaker"
	"github.com/gopxl/beep/v2/vorbis"
	"github.com/gopxl/beep/v2/wav"
	"golang.org/x/term"

	"golang.org/x/sys/unix"

	"github.com/nfnt/resize"
)

// --- Page Implementation ---

// PlayerPage holds the state for the music player view.
//
// PlayerPage 保存音乐播放器视图的状态。
type PlayerPage struct {
	app      *App
	flacPath string

	// UI state / UI状态
	cellW, cellH                          int
	imageTop, imageHeight, imageRightEdge int
	coverColorR, coverColorG, coverColorB int
	coverColorFromCover                   bool
	useCoverColor                         bool
	volumeDisplayTimer                    int
	rateDisplayTimer                      int
	notifDisplayTimer                     int
	layoutIndicatorTicks                  int
	overrideLayout                        LayoutType // Override layout (-1=none). / 覆盖布局（-1=无）。
	showLyrics                            bool
	forceLyrics                           bool
	showTrans                             bool
	coverCacheFile                        string
	lyrics                                playerLyrics
	currentLayout                         LayoutType
	lastLayoutSwitchTime                  time.Time // Debounce for layout switching. / 布局切换防抖。

	// Per-song cover cache: decoded image, 960x960 normalized version and
	// dominant color, keyed by song path to avoid re-decoding on every redraw.
	coverCachePath      string
	coverCacheImg       image.Image
	coverCacheNorm      image.Image
	coverCacheR         int
	coverCacheG         int
	coverCacheB         int
	coverCacheFromCover bool
	coverCacheValid     bool
	coverPrepPath       string
	coverPrepRunning    bool

	coverCacheProvisional bool
	coverDisp             coverDisplay
	coverCurrentShown     bool
	coverSwitchAt         time.Time
	coverHoldGen          uint64

	// Debounce mechanism for song switching. / 切歌防抖机制。
	lastSwitchTime time.Time
}

// NewPlayerPage creates a new instance of the player page.
//
// NewPlayerPage 创建一个新的播放器页面实例。
func NewPlayerPage(app *App, flacPath string, cellW, cellH int, overrideLayout int) *PlayerPage {
	return &PlayerPage{
		app:            app,
		flacPath:       flacPath,
		useCoverColor:  true,
		cellW:          cellW,
		cellH:          cellH,
		overrideLayout: LayoutType(overrideLayout),
		showLyrics:     LoadLyricsOpen(),
		showTrans:      LoadTransOpen(),
		lastSwitchTime: time.Now().Add(-2 * time.Second),
	}
}

// Init for PlayerPage is a placeholder, as setup is done in the constructor.
//
// PlayerPage的Init是一个占位符，因为设置在构造函数中完成。
func (p *PlayerPage) Init() {}

// UpdateSong updates the path of the currently playing song. It starts the
// cover switch window: the cover frame keeps the last shown picture until the
// cover of the new song is ready, and the default cover shows only after the
// window expires. Clearing the song also clears the held picture.
//
// UpdateSong 更新当前播放歌曲的路径。它启动封面切换窗口：新歌封面就绪前
// 封面框保留最后一幅上屏画面，窗口超时后才显示默认封面。清空歌曲时一并
// 清空保留画面。
func (p *PlayerPage) UpdateSong(songPath string) {
	p.flacPath = songPath
	p.imageTop = 0
	p.imageHeight = 0
	p.imageRightEdge = 0
	p.lyrics = playerLyrics{}
	p.coverCurrentShown = false
	p.coverSwitchAt = time.Now()
	p.coverHoldGen++
	if songPath == "" {
		p.coverDisp = coverDisplay{}
	} else {
		p.armCoverHoldTimer()
	}
	if p.lyricsRequested() && songPath != "" {
		p.loadLyricsFor(songPath)
	}
}

// armCoverHoldTimer schedules the repaint that ends the cover switch window of
// the current song at its deadline, so the default cover appears on time and
// not at the next stray event. The generation check drops the timer of a
// switch that a later switch replaced. A cover already on screen ends the
// window early and needs no repaint.
//
// armCoverHoldTimer 安排当前歌曲封面切换窗口在期限时刻的重绘，默认封面因此
// 准时出现，不等下一个无关事件。代号检查丢掉已被后续切换取代的定时器。
// 封面已上屏时窗口提前结束，无需重绘。
func (p *PlayerPage) armCoverHoldTimer() {
	if p.app == nil {
		return
	}
	gen := p.coverHoldGen
	app := p.app
	time.AfterFunc(coverHoldWait, func() {
		app.enqueueAction(func() {
			if p.coverHoldGen != gen || p.coverCurrentShown {
				return
			}
			if len(app.pages) == 0 || app.currentPageIndex != 0 {
				return
			}
			app.refreshCurrentView()
		})
	})
}

// ensureLyrics loads the lyrics of the current song when the panel opens
// before they were needed.
//
// ensureLyrics 在面板先于需要打开时加载当前歌曲的歌词。
func (p *PlayerPage) ensureLyrics() {
	if p.lyricsRequested() && p.lyrics.state == lyricsIdle && p.flacPath != "" {
		p.loadLyricsFor(p.flacPath)
	}
}

// lyricsRequested reports whether the page should load lyrics: the user
// turned the panel on and the session is not the offline-only player. Loading
// follows the switch alone, so a track without lyrics never stops the next
// track from loading its own.
//
// lyricsRequested 报告页面是否应加载歌词：用户已打开面板，且会话不是纯离线
// 播放器。加载只看开关，没有歌词的曲子不会让下一首停止加载。
func (p *PlayerPage) lyricsRequested() bool {
	return p.showLyrics && (p.app == nil || !p.app.offlineMode)
}

// lyricsVisible reports whether the lyric panel belongs on screen. A track
// without lyrics and an instrumental one both hide it by default, so the page
// falls back to the song info; the panel returns by itself with the next track
// that has words. Turning the panel on by hand forces it open for the current
// track, and the next track decides again.
//
// lyricsVisible 报告歌词面板是否应该上屏。没有歌词的曲子与纯音乐默认收起面板，
// 页面回落到歌名信息；切回有歌词的曲子时面板自动回来。手动打开面板会在当前
// 曲子上强制显示，下一首重新判断。
func (p *PlayerPage) lyricsVisible() bool {
	if !p.lyricsRequested() {
		return false
	}
	if p.forceLyrics {
		return true
	}
	return p.lyrics.state != lyricsNone && p.lyrics.state != lyricsPure
}

// applyOfflineLyrics drops the lyric panel when the session turns offline and
// reloads the panel when it turns back online with the panel still open.
//
// applyOfflineLyrics 在会话转离线时丢掉歌词面板；转回联网且面板仍开着时
// 重新加载面板。
func (p *PlayerPage) applyOfflineLyrics(offline bool) {
	if offline {
		p.lyrics = playerLyrics{gen: p.lyrics.gen + 1}
		return
	}
	p.lyrics = playerLyrics{gen: p.lyrics.gen + 1}
	p.ensureLyrics()
}

// songLineText returns the one line song name of the lyric layouts: the title
// with the artist. Metadata comes from the cached read with a background miss,
// so drawing never waits for the audio file.
//
// songLineText 返回歌词版式的一行歌名：标题加歌手。
// 元数据取自缓存的读取，未命中时后台读取，绘制不等音频文件。
func (p *PlayerPage) songLineText(songPath string) string {
	title, artist, _ := p.app.songMetadataAsync(songPath)
	if artist == "" {
		return title
	}
	return title + " - " + artist
}

// HandleKey handles user key presses for the player page.
//
// HandleKey 处理播放器页面的用户按键。
func (p *PlayerPage) HandleKey(key rune) (Page, bool, error) {
	player := p.app.player
	mprisServer := p.app.mprisServer
	needsRedraw := true

	if player == nil {
		return nil, false, nil
	}

	if IsKey(key, GlobalConfig.Keymap.Player.TogglePause) {
		speaker.Lock()
		player.ctrl.Paused = !player.ctrl.Paused
		speaker.Unlock()
		if mprisServer != nil {
			mprisServer.UpdatePlaybackStatus(!player.ctrl.Paused)
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.SeekBackward) {
		speaker.Lock()
		newPos := max(player.streamer.Position()-player.sampleRate.N(time.Second*5), 0)
		if err := player.streamer.Seek(newPos); err != nil {
			// ignore seek errors
		}
		player.resampler.Reset()
		speaker.Unlock()
		if mprisServer != nil {
			mprisServer.NotifySeek(p.currentPositionInMicroseconds())
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.SeekForward) {
		speaker.Lock()
		newPos := player.streamer.Position() + player.sampleRate.N(time.Second*5)
		if newPos >= player.streamer.Len() {
			newPos = player.streamer.Len() - 1
		}
		if err := player.streamer.Seek(newPos); err != nil {
			// ignore seek errors
		}
		player.resampler.Reset()
		speaker.Unlock()
		if mprisServer != nil {
			mprisServer.NotifySeek(p.currentPositionInMicroseconds())
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.VolumeDown) {
		p.volumeDisplayTimer = 10
		speaker.Lock()
		p.app.linearVolume = max(p.app.linearVolume-0.05, 0.0)
		p.app.volume = math.Log2(p.app.linearVolume)
		if p.app.linearVolume == 0 {
			p.app.volume = -10
		}
		player.volume.Volume = p.app.volume
		speaker.Unlock()
		p.app.SaveSettings()
		if mprisServer != nil {
			volume, _ := mprisServer.Get("org.mpris.MediaPlayer2.Player", "Volume")
			mprisServer.sendPropertiesChanged("org.mpris.MediaPlayer2.Player", map[string]any{"Volume": volume.Value()})
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.VolumeUp) {
		p.volumeDisplayTimer = 10
		speaker.Lock()
		p.app.linearVolume = min(p.app.linearVolume+0.05, 1.0)
		p.app.volume = math.Log2(p.app.linearVolume)
		player.volume.Volume = p.app.volume
		speaker.Unlock()
		p.app.SaveSettings()
		if mprisServer != nil {
			volume, _ := mprisServer.Get("org.mpris.MediaPlayer2.Player", "Volume")
			mprisServer.sendPropertiesChanged("org.mpris.MediaPlayer2.Player", map[string]any{"Volume": volume.Value()})
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.RateDown) {
		p.rateDisplayTimer = 10
		speaker.Lock()
		ratio := player.resampler.Ratio() - 0.05
		player.resampler.SetRatio(min(max(ratio, 0.1), 4.0))
		p.app.playbackRate = player.resampler.Ratio()
		speaker.Unlock()
		p.app.SaveSettings()
		if mprisServer != nil {
			rate, _ := mprisServer.Get("org.mpris.MediaPlayer2.Player", "Rate")
			mprisServer.sendPropertiesChanged("org.mpris.MediaPlayer2.Player", map[string]any{"Rate": rate.Value()})
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.RateUp) {
		p.rateDisplayTimer = 10
		speaker.Lock()
		ratio := player.resampler.Ratio() + 0.05
		player.resampler.SetRatio(min(max(ratio, 0.1), 4.0))
		p.app.playbackRate = player.resampler.Ratio()
		speaker.Unlock()
		p.app.SaveSettings()
		if mprisServer != nil {
			rate, _ := mprisServer.Get("org.mpris.MediaPlayer2.Player", "Rate")
			mprisServer.sendPropertiesChanged("org.mpris.MediaPlayer2.Player", map[string]any{"Rate": rate.Value()})
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.PrevSong) {
		p.playPreviousSong()
	} else if IsKey(key, GlobalConfig.Keymap.Player.NextSong) {
		p.playNextSong()
	} else if IsKey(key, GlobalConfig.Keymap.Player.TogglePlayMode) {
		p.app.setPlayMode((p.app.playMode + 1) % 3)
	} else if IsKey(key, GlobalConfig.Keymap.Player.ToggleTextColor) {
		p.useCoverColor = !p.useCoverColor
	} else if IsKey(key, GlobalConfig.Keymap.Player.Reset) {
		p.volumeDisplayTimer = 10
		p.rateDisplayTimer = 10
		speaker.Lock()
		p.app.linearVolume = 1.0
		p.app.volume = 0
		player.volume.Volume = 0
		player.resampler.SetRatio(1.0)
		p.app.playbackRate = 1.0
		speaker.Unlock()
		p.app.SaveSettings()
		if mprisServer != nil {
			volume, _ := mprisServer.Get("org.mpris.MediaPlayer2.Player", "Volume")
			rate, _ := mprisServer.Get("org.mpris.MediaPlayer2.Player", "Rate")
			mprisServer.sendPropertiesChanged("org.mpris.MediaPlayer2.Player", map[string]any{
				"Volume": volume.Value(),
				"Rate":   rate.Value(),
			})
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.ToggleLayout) && !p.app.forcedTextMode {
		p.cycleLayout()
	} else if IsKey(key, GlobalConfig.Keymap.Player.ToggleLyrics) {
		if p.app.offlineMode {
			needsRedraw = false
			return nil, false, nil
		}
		if p.lyricsVisible() {
			p.showLyrics = false
			p.forceLyrics = false
		} else {
			p.showLyrics = true
			p.forceLyrics = true
			p.ensureLyrics()
		}
		SaveLyricsOpen(p.showLyrics)
		// The lyric panel changes the shape of the text block, so the partial
		// text refresh would leave the old rows on screen.
		//
		// 歌词面板改变文字块的形状，局部文字刷新会把旧行留在屏上。
		p.View()
		needsRedraw = false
	} else if IsKey(key, GlobalConfig.Keymap.Player.ToggleTranslation) {
		if p.lyricsVisible() && lyricTranslationAvailable() {
			p.showTrans = !p.showTrans
			SaveTransOpen(p.showTrans)
		} else {
			needsRedraw = false
		}
	} else if IsKey(key, GlobalConfig.Keymap.Player.ToggleNotifications) {
		p.app.notificationsEnabled.Store(!p.app.notificationsEnabled.Load())
		setNotifyEnabled(p.app.notificationsEnabled.Load())
		p.notifDisplayTimer = 10
	} else if IsKey(key, GlobalConfig.Keymap.Player.LocateSong) {
		if !p.app.offlineMode {
			p.app.locatePlayingSong()
		}
		needsRedraw = false
	} else {
		needsRedraw = false
	}

	if needsRedraw {
		p.updateStatus()
	}

	return nil, false, nil
}

// HandleSignal handles system signals, like window resizing. A resize waits
// a short moment before redrawing so the terminal settles and the size read
// by the renderer reflects the final dimensions.
//
// HandleSignal 处理系统信号，例如窗口大小调整。窗口尺寸变化后先等待片刻再
// 重绘，让终端稳定下来，使渲染时读到的尺寸反映最终结果。
func (p *PlayerPage) HandleSignal(sig os.Signal) error {
	if sig == syscall.SIGWINCH {
		time.Sleep(50 * time.Millisecond)
		p.View()
	}
	return nil
}

// View renders the player UI to the screen. While the layout indicator is
// active the screen carries the indicator alone instead of the regular
// player content.
//
// View 将播放器UI渲染到屏幕上。布局指示器生效期间屏幕上只显示指示器，
// 不显示常规播放器内容。
func (p *PlayerPage) View() {
	p.app.beginFrame()
	defer p.app.endFrame()
	if p.layoutIndicatorTicks > 0 {
		p.showLayoutIndicator()
		return
	}
	if p.flacPath == "" {
		p.displayEmptyState()
		return
	}
	p.renderWithLayout()
	p.updateStatus()
}

// displayEmptyState displays the empty state when the playlist is empty.
//
// displayEmptyState 在播放列表为空时显示空状态。
func (p *PlayerPage) displayEmptyState() {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}

	fmt.Print("\x1b[2J\x1b[3J\x1b[H")

	title := uiText("Player", "播放器")
	titleX := max((w-cellWidth(title))/2, 1)
	fmt.Printf("\x1b[1;%dH\x1b[1m%s\x1b[0m", titleX, title)

	msg := uiText("PlayList is empty", "播放列表为空")
	msg2 := uiText("Add songs from the Media tab", "从媒体库页面添加歌曲")
	msgX := (w - cellWidth(msg)) / 2
	msg2X := (w - cellWidth(msg2)) / 2
	centerRow := h / 2

	fmt.Printf("\x1b[%d;%dH\x1b[90m%s\x1b[0m", centerRow-1, msgX, msg)
	fmt.Printf("\x1b[%d;%dH\x1b[90m%s\x1b[0m", centerRow+1, msg2X, msg2)
}

// cycleLayout cycles through the available layout overrides.
// auto -> narrow -> text -> image -> auto
//
// cycleLayout 循环切换可用的布局覆盖。
// 自动 -> 窄屏样式 -> 纯文本 -> 纯封面 -> 自动
func (p *PlayerPage) cycleLayout() {
	if p.app.forcedTextMode {
		return
	}
	if time.Since(p.lastLayoutSwitchTime) < time.Duration(GlobalConfig.App.LayoutDebounceMs)*time.Millisecond {
		return
	}
	p.lastLayoutSwitchTime = time.Now()

	var nextLayout LayoutType

	switch p.overrideLayout {
	case -1:
		nextLayout = LayoutSwitchNarrow
	case LayoutSwitchNarrow:
		nextLayout = LayoutSwitchText
	case LayoutSwitchText:
		nextLayout = LayoutSwitchImage
	default:
		nextLayout = -1
	}

	p.overrideLayout = nextLayout
	SaveOverrideLayout(int(nextLayout))
	p.layoutIndicatorTicks = layoutIndicatorTicks
	p.View()
}

// layoutIndicatorSlot is the fixed display width the layout indicator text
// is padded to, so the centered label neither shifts between modes nor sits
// off center on even-width terminals.
//
// layoutIndicatorSlot 是布局指示文字填充到的固定显示宽度，
// 使居中的标签在切换时不左右移动，在偶数宽度终端上也保持对称。
const layoutIndicatorSlot = 6

// showLayoutIndicator draws the current layout mode name in the middle of an
// otherwise blank screen. The name stays alone on screen until the indicator
// ticks counted down by Tick run out and View restores the regular content.
//
// showLayoutIndicator 在空白屏幕中央显示当前布局模式名称。在 Tick 递减的
// 指示器计时结束前，名称单独停留在屏幕上；计时结束后 View 恢复常规内容。
func (p *PlayerPage) showLayoutIndicator() {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h = 80, 24
	}

	fmt.Print("\x1b[2J\x1b[3J\x1b[H")

	var layoutStr string
	switch p.overrideLayout {
	case -1:
		layoutStr = "auto"
	case LayoutSwitchText:
		layoutStr = "text"
	case LayoutSwitchImage:
		layoutStr = "cover"
	case LayoutSwitchNarrow:
		layoutStr = "narrow"
	default:
		layoutStr = "auto"
	}

	slot := layoutStr
	if pad := layoutIndicatorSlot - cellWidth(slot); pad > 0 {
		slot += strings.Repeat(" ", pad)
	}
	msgX := (w - layoutIndicatorSlot) / 2
	centerRow := h / 2
	fmt.Printf("\x1b[%d;%dH\x1b[90m%s\x1b[0m", centerRow, msgX, slot)
}

// Tick is called periodically by the main loop to update dynamic elements like timers and progress bars.
//
// Tick 由主循环定期调用，以更新计时器和进度条等动态元素。
// refreshLateCover reports whether the cover of the current song landed after
// its render, so the fallback picture never sticks. The tick reconciles the
// two every half second and catches any missed event.
//
// refreshLateCover 报告当前歌曲的封面是否在渲染之后才落盘，兜底图不会赖着
// 不走。tick 每半秒对账一次，补上任何错过的事件。
func (p *PlayerPage) refreshLateCover() bool {
	if p.flacPath == "" || onlineCoverFileFor == nil {
		return false
	}
	coverPath := onlineCoverFileFor(p.flacPath)
	if coverPath == "" || coverPath == p.coverCacheFile {
		return false
	}
	p.coverCacheValid = false
	p.coverCacheFromCover = false
	return true
}

func (p *PlayerPage) Tick() {
	if p.refreshLateCover() {
		p.app.refreshCurrentView()
	}
	if p.volumeDisplayTimer > 0 {
		p.volumeDisplayTimer--
	}
	if p.rateDisplayTimer > 0 {
		p.rateDisplayTimer--
	}
	if p.notifDisplayTimer > 0 {
		p.notifDisplayTimer--
	}
	if p.layoutIndicatorTicks > 0 {
		p.layoutIndicatorTicks--
		if p.layoutIndicatorTicks == 0 {
			p.View()
		}
		return
	}

	if p.flacPath == "" {
		return
	}

	p.updateStatus()
}

// currentPositionInMicroseconds is a helper to get the player position for MPRIS.
//
// currentPositionInMicroseconds 是一个辅助函数，用于为MPRIS获取播放器位置。
func (p *PlayerPage) currentPositionInMicroseconds() int64 {
	if p.app.player == nil {
		return 0
	}
	speaker.Lock()
	pos := p.app.player.streamer.Position()
	speaker.Unlock()
	return int64(float64(pos) / float64(p.app.player.sampleRate) * 1e6)
}

// playNextSong plays the next song based on the current play mode, with debouncing.
//
// playNextSong 根据当前播放模式播放下一首歌曲（带防抖）。
func (p *PlayerPage) playNextSong() {
	if time.Since(p.lastSwitchTime) < time.Duration(GlobalConfig.App.SwitchDebounceMs)*time.Millisecond {
		return
	}

	if len(p.app.Playlist) == 0 {
		return
	}

	if p.app.switchedToRandom {
		p.app.recordCurrentSongToHistory()
		p.app.switchedToRandom = false
	}

	currentIndex := -1
	for i, song := range p.app.Playlist {
		if song == p.flacPath {
			currentIndex = i
			break
		}
	}

	if currentIndex == -1 {
		return
	}

	var nextIndex int

	switch p.app.playMode {
	case 1: // List loop / 列表循环
		nextIndex = (currentIndex + 1) % len(p.app.Playlist)
	case 2: // Random / 随机播放
		if p.app.isNavigatingHistory && p.app.historyIndex < len(p.app.playHistory)-1 {
			p.playNextInRandomMode()
			return
		} else {
			nextIndex = p.app.pickRandomIndex(p.flacPath)
		}
	default: // Single repeat or manual switch / 单曲循环或手动切换
		nextIndex = (currentIndex + 1) % len(p.app.Playlist)
	}

	p.tryPlayNextSong(nextIndex)

	p.lastSwitchTime = time.Now()
}

// tryPlayNextSong starts the playlist entry at nextIndex. The install runs
// behind this call, so a failure is skipped by that path and not here.
//
// tryPlayNextSong 从 nextIndex 处的播放列表条目开始播放。安装在调用之后
// 异步进行，失败由那条路径跳过，不在这里处理。
func (p *PlayerPage) tryPlayNextSong(nextIndex int) {
	nextSong := p.app.Playlist[nextIndex]
	p.app.PlaySongWithSwitchAndRender(nextSong, true, true)
	if len(p.app.Playlist) > 1 {
		p.app.notifySongChange(nextSong)
	}
}

// playPreviousSong plays the previous song, with debouncing.
//
// playPreviousSong 播放上一首歌曲（带防抖）。
func (p *PlayerPage) playPreviousSong() {
	if time.Since(p.lastSwitchTime) < time.Duration(GlobalConfig.App.SwitchDebounceMs)*time.Millisecond {
		return
	}

	if len(p.app.Playlist) == 0 {
		return
	}

	if p.app.switchedToRandom {
		p.app.recordCurrentSongToHistory()
		p.app.switchedToRandom = false
	}

	if p.app.playMode == 2 {
		p.playPreviousInRandomMode()
		return
	}

	currentIndex := -1
	for i, song := range p.app.Playlist {
		if song == p.flacPath {
			currentIndex = i
			break
		}
	}

	if currentIndex == -1 {
		return
	}

	var prevIndex int

	if currentIndex == 0 {
		prevIndex = len(p.app.Playlist) - 1
	} else {
		prevIndex = currentIndex - 1
	}

	p.tryPlayPreviousSong(prevIndex)
	p.lastSwitchTime = time.Now()
}

// tryPlayPreviousSong starts the playlist entry at prevIndex. The install
// runs behind this call, so a failure is skipped by that path and not here.
//
// tryPlayPreviousSong 从 prevIndex 处的播放列表条目开始播放。安装在调用之后
// 异步进行，失败由那条路径跳过，不在这里处理。
func (p *PlayerPage) tryPlayPreviousSong(prevIndex int) {
	prevSong := p.app.Playlist[prevIndex]
	p.app.PlaySongWithSwitchAndRender(prevSong, true, true)
	if len(p.app.Playlist) > 1 {
		p.app.notifySongChange(prevSong)
	}
}

// playPreviousInRandomMode handles the logic for "previous" in random mode by using play history.
// When at the beginning of history, cycles back to the current song.
//
// playPreviousInRandomMode 通过使用播放历史来处理随机模式下的“上一首”逻辑。
// 当到达历史记录开头时，循环回到当前歌曲。
func (p *PlayerPage) playPreviousInRandomMode() {
	if len(p.app.playHistory) == 0 {
		return
	}

	if p.app.historyIndex <= 0 {
		p.app.historyIndex = len(p.app.playHistory) - 1
		currentSong := p.app.playHistory[p.app.historyIndex]
		if p.isSongInPlaylist(currentSong) {
			p.playSongFromHistory(currentSong, true)
		}
		p.lastSwitchTime = time.Now()
		return
	}

	p.app.isNavigatingHistory = true
	p.app.historyIndex--
	prevSong := p.app.playHistory[p.app.historyIndex]

	if p.isSongInPlaylist(prevSong) {
		p.playSongFromHistory(prevSong, true)
	} else {
		p.playPreviousInRandomMode()
	}

	p.lastSwitchTime = time.Now()
}

// randomStartPreferred reports whether a fresh playlist should start at a
// random position: the active play mode or the last recorded play mode is
// shuffle.
//
// randomStartPreferred 报告新歌单是否应从随机位置开始：
// 当前播放模式或记录的上个播放模式是随机。
func (a *App) randomStartPreferred() bool {
	if a.playMode == 2 {
		return true
	}
	saved, err := LoadPlayMode()
	return err == nil && saved == 2
}

// pickRandomIndex selects a random index from the playlist for shuffle mode.
// It uses a sliding window: excludes the last N unique songs from play history
// to avoid frequent repeats. The window is capped at playlistLen-2 to ensure
// at least one candidate is always available.
// N = 0: pure random (disabled).
// N < 0 or N >= playlistLen: treat as the maximum possible window, meaning
//
//	songs cycle through the entire playlist before any repeats.
//
// N > 0: exclude last N unique songs from history.
//
// pickRandomIndex 使用滑动窗口从播放列表中随机选择下一首。
// 排除播放历史中最近 N 首不重复歌曲以避免频繁重复。
// 窗口上限为 playlistLen-2，保证始终至少有一个候选。
// N = 0: 纯随机（禁用）。
// N < 0 或 N >= 歌单长度: 使用最大窗口，歌单内所有歌曲循环一遍后才重复。
// N > 0: 排除最近 N 首不重复歌曲。
func (a *App) pickRandomIndex(currentPath string) int {
	playlistLen := len(a.Playlist)
	if playlistLen == 0 {
		return 0
	}
	if playlistLen == 1 {
		return 0
	}

	currentIndex := slices.Index(a.Playlist, currentPath)

	n := GlobalConfig.App.ShuffleHistoryWindow
	if n == 0 {
		for {
			idx := rand.Intn(playlistLen)
			if idx != currentIndex {
				return idx
			}
		}
	}

	maxN := playlistLen - 2
	if n < 0 || n > maxN {
		n = maxN
	}
	if n < 0 {
		n = 0
	}

	recentlyPlayed := make(map[string]bool, n)
	count := 0
	for i := len(a.playHistory) - 1; i >= 0 && count < n; i-- {
		song := a.playHistory[i]
		if song != currentPath && !recentlyPlayed[song] {
			recentlyPlayed[song] = true
			count++
		}
	}

	candidates := make([]int, 0, playlistLen)
	for i, song := range a.Playlist {
		if i == currentIndex {
			continue
		}
		if !recentlyPlayed[song] {
			candidates = append(candidates, i)
		}
	}

	if len(candidates) == 0 {
		for {
			idx := rand.Intn(playlistLen)
			if idx != currentIndex {
				return idx
			}
		}
	}

	return candidates[rand.Intn(len(candidates))]
}

// playRandomSong plays a random song from the playlist.
//
// playRandomSong 从播放列表中随机播放一首歌曲。
func (p *PlayerPage) playRandomSong() {
	if len(p.app.Playlist) == 0 {
		return
	}

	randomIndex := p.app.pickRandomIndex(p.flacPath)

	p.app.PlaySongWithSwitchAndRender(p.app.Playlist[randomIndex], true, true)

	p.lastSwitchTime = time.Now()
}

// isSongInPlaylist checks if a song is in the current playlist.
//
// isSongInPlaylist 检查歌曲是否在当前播放列表中。
func (p *PlayerPage) isSongInPlaylist(songPath string) bool {
	return slices.Contains(p.app.Playlist, songPath)
}

// playSongFromHistory plays a song from history without adding a new history entry.
//
// playSongFromHistory 从历史记录中播放歌曲，而不添加新的历史记录条目。
func (p *PlayerPage) playSongFromHistory(songPath string, switchToPlayer bool) {
	if p.app.currentSongPath == songPath && p.app.player != nil {
		if switchToPlayer {
			p.app.switchToPage(0)
		}
		return
	}

	if !fileExists(songPath) {
		if song, ok := p.app.onlineSongFor(songPath); ok {
			p.app.streamOnlineSong(songPath, song, switchToPlayer, true, false, true)
			return
		}
	}

	p.app.decodeLocalAsync(songPath, switchToPlayer, true, false, true)
}

// playNextInRandomMode handles the logic for "next" in random mode by using play history.
//
// playNextInRandomMode 通过使用播放历史来处理随机模式下的“下一首”逻辑。
func (p *PlayerPage) playNextInRandomMode() {
	if p.app.historyIndex >= len(p.app.playHistory)-1 {
		p.playRandomSong()
		p.app.isNavigatingHistory = false
		return
	}

	p.app.isNavigatingHistory = true
	p.app.historyIndex++
	nextSong := p.app.playHistory[p.app.historyIndex]

	if p.isSongInPlaylist(nextSong) {
		p.playSongFromHistory(nextSong, true)
	} else {
		p.playNextInRandomMode()
	}

	p.lastSwitchTime = time.Now()
}

// --- Audio Player (now just a data structure, no logic) ---

type audioPlayer struct {
	sampleRate beep.SampleRate
	streamer   beep.StreamSeekCloser
	ctrl       *beep.Ctrl
	resampler  *beep.Resampler
	volume     *effects.Volume
	queue      *gaplessQueue
}

// newAudioPlayer builds the playback chain around the decoded song. Repeat-one
// mode loops through Loop2; list/random modes sequence through the gapless
// queue so the next song can be handed off without a gap.
//
// newAudioPlayer 围绕已解码歌曲构建播放链。单曲循环模式用 Loop2 循环；
// 列表/随机模式通过无缝队列顺序播放，使下一首可以无间隙接续。
func newAudioPlayer(streamer beep.StreamSeekCloser, deviceRate beep.SampleRate, volumeLevel float64, playbackRate float64, songPath string, loop bool) (*audioPlayer, error) {
	var inner beep.Streamer = streamer
	var q *gaplessQueue
	if loop {
		loopStreamer, err := beep.Loop2(streamer)
		if err != nil {
			return nil, fmt.Errorf("Failed to create loop streamer: %v\n\n创建循环流失败: %v", err, err)
		}
		inner = loopStreamer
	} else {
		q = newGaplessQueue(streamer, songPath)
		inner = q
	}
	ctrl := &beep.Ctrl{Streamer: inner}
	resampler := beep.ResampleRatio(4, 1, ctrl)
	volume := &effects.Volume{Streamer: resampler, Base: 2}
	volume.Volume = volumeLevel
	resampler.SetRatio(playbackRate)
	p := &audioPlayer{deviceRate, streamer, ctrl, resampler, volume, q}
	if q != nil {
		q.player = p
	}
	return p, nil
}

// saveCoverArt extracts the cover art from an audio file and saves it to a temporary file.
// If the audio file has no cover, it tries to find an image in the same folder (if enabled in config).
// If no folder image is found, it uses the default cover image.
// It returns the path to the temporary file.
func saveCoverArt(audioPath string) string {
	if onlineCoverFileFor != nil {
		if coverPath := onlineCoverFileFor(audioPath); coverPath != "" {
			return coverPath
		}
	}
	coverImg := getCoverFromAudioFile(audioPath)

	if coverImg == nil && GlobalConfig != nil && GlobalConfig.App.EnableFolderCovers {
		coverImg = getFolderCoverImage(audioPath)
	}

	if coverImg == nil {
		defaultCoverPath := getDefaultCoverPath()
		if defaultCoverPath != "" {
			if img, err := loadImageFile(defaultCoverPath); err == nil {
				coverImg = img
			}
		}
	}

	if coverImg == nil {
		return ""
	}

	coverImg = resize.Thumbnail(256, 256, coverImg, resize.Bilinear)

	tempFile, err := os.CreateTemp("", "bm-cover-*.png")
	if err != nil {
		return ""
	}
	defer tempFile.Close()

	if err := png.Encode(tempFile, coverImg); err != nil {
		os.Remove(tempFile.Name())
		return ""
	}

	trackTempCoverFile(tempFile.Name())
	return tempFile.Name()
}

// tempCoverFiles tracks temporary cover files created at runtime so they can
// be removed on exit. The main thread and the MPRIS goroutines share it under
// tempCoverMu.
//
// tempCoverFiles 记录运行时创建的临时封面文件，以便退出时删除。
// 主线程与 MPRIS 协程在 tempCoverMu 保护下共享。
var tempCoverFiles []string
var tempCoverMu sync.Mutex

// tempCoverKeep is the number of newest temporary cover files kept during a
// run: the current cover, the cover of the prepared next song and slack for a
// notification in flight.
//
// tempCoverKeep 是运行期间保留的最新临时封面数量：当前封面、预准备的下一首
// 封面，以及通知在途的余量。
const tempCoverKeep = 4

// trackTempCoverFile registers a temporary cover file for cleanup on exit and
// deletes cover files older than the newest tempCoverKeep ones.
//
// trackTempCoverFile 登记临时封面文件用于退出时清理，并删除比最新 tempCoverKeep
// 个更旧的封面文件。
func trackTempCoverFile(path string) {
	tempCoverMu.Lock()
	defer tempCoverMu.Unlock()
	tempCoverFiles = append(tempCoverFiles, path)
	if len(tempCoverFiles) <= tempCoverKeep {
		return
	}
	for _, old := range tempCoverFiles[:len(tempCoverFiles)-tempCoverKeep] {
		os.Remove(old)
	}
	tempCoverFiles = tempCoverFiles[len(tempCoverFiles)-tempCoverKeep:]
}

// cleanupTempCoverFiles removes all tracked temporary cover files.
//
// cleanupTempCoverFiles 删除所有已登记的临时封面文件。
func cleanupTempCoverFiles() {
	tempCoverMu.Lock()
	defer tempCoverMu.Unlock()
	for _, path := range tempCoverFiles {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			l.Warnf("could not remove temp cover file: %v\n\n警告: 无法删除临时封面文件: %v", err, err)
		}
	}
	tempCoverFiles = nil
}

// --- TUI / Drawing ---
// All drawing functions are now methods on PlayerPage to access state.

// refreshCellSize updates the player's cell pixel dimensions using the TIOCGWINSZ ioctl.
// This accounts for DPI changes when the terminal is moved between displays.
//
// refreshCellSize 使用 TIOCGWINSZ ioctl 更新播放器的字符单元格像素尺寸。
// 这可以应对终端在显示器之间移动时 DPI 变化的情况。
func (p *PlayerPage) refreshCellSize() {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return
	}

	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return
	}

	if w > 0 && ws.Xpixel > 0 {
		p.cellW = int(ws.Xpixel) / w
	}
	if h > 0 && ws.Ypixel > 0 {
		p.cellH = int(ws.Ypixel) / h
	}
	if p.cellW == 0 {
		p.cellW = 1
	}
	if p.cellH == 0 {
		p.cellH = 1
	}
}

// updateStatus redraws the dynamic text and progress elements with the layout
// chosen by renderWithLayout so periodic ticks match the first draw exactly.
//
// updateStatus 使用 renderWithLayout 选定的布局重绘动态文本与进度条，
// 保证周期性刷新与首次绘制的位置完全一致。
func (p *PlayerPage) updateStatus() {
	if p.app.currentPageIndex != 0 || p.flacPath == "" || p.layoutIndicatorTicks > 0 {
		return
	}

	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return
	}

	if w < minLayoutWidth || h < minLayoutHeight {
		return
	}

	p.renderTextByLayout(p.currentLayout, w, h)
}

// updateRightPanel renders the song info and the progress bar in the panel
// right of the cover for the wide layout. The panel is as wide as the capped
// progress bar plus its side padding, and both share its horizontal center.
// If that width passes the terminal edge, the panel shrinks to the columns
// left of the edge and the cover keeps its size. With the lyric panel open,
// its whole block drops one row below the info rows, after the row cap. When
// the capped rows leave no room for the drop, the block keeps its place.
//
// updateRightPanel 为宽屏布局在封面右侧的面板中渲染歌曲信息与进度条。
// 面板宽度为封顶后的进度条宽度加两侧留白，两者共享面板的水平中心。
// 宽度越过终端右缘时，面板收缩到剩余列宽，封面宽度不变。
// 歌词面板打开时，歌词块整体下移一行，下移发生在行号封顶之后。
// 封顶后放不下时保持原位。
func (p *PlayerPage) updateRightPanel(w int) {
	if p.imageHeight < rightPanelMinHeight {
		return
	}

	bar := progressBarWidth(w)
	panelWidth := min(bar+2*progressBarPad, w-p.imageRightEdge-widePanelGap)
	centerCol := p.imageRightEdge + widePanelGap + panelWidth/2

	partHeight := p.imageHeight / 3
	titleRow := p.imageTop + partHeight + partHeight/2 - 1
	albumRow := titleRow + 2
	progressRow := p.imageTop + (2 * partHeight) + partHeight/2
	if p.lyricsVisible() {
		progressRow += lyricNameGapRows
	}

	if progressRow-albumRow < 1 {
		return
	}
	if titleRow < p.imageTop {
		titleRow = p.imageTop
	}
	if progressRow >= p.imageTop+p.imageHeight {
		progressRow = p.imageTop + p.imageHeight - 1
	}

	if p.lyricsVisible() {
		lyricTop := p.imageTop + 1
		if progressRow < p.imageTop+p.imageHeight-1 {
			progressRow++
			lyricTop++
		}
		nameRow := progressRow - 2
		p.drawSongLine(nameRow, centerCol, panelWidth-2, p.songLineText(p.flacPath))
		p.drawLyricsWindow(lyricTop, nameRow-1-lyricTop, centerCol, panelWidth-2, p.getColorCode())
	} else {
		p.drawSongInfo(titleRow, centerCol, panelWidth-2)
	}

	p.drawProgressBar(progressRow, centerCol-bar/2, bar, p.getColorCode())
}

// drawSongInfo draws the centered title, artist and album lines starting at
// infoRow. Strings wider than maxTextWidth are shortened with an ellipsis; a
// non-positive value keeps them untouched. Metadata comes from the cached read
// with a background miss, so drawing never waits for the audio file.
//
// drawSongInfo 从 infoRow 行开始绘制居中的标题、艺术家与专辑三行。
// 宽度超过 maxTextWidth 的字符串以省略号截断；传入非正值则不截断。
// 元数据取自缓存的读取，未命中时后台读取，绘制不等音频文件。
func (p *PlayerPage) drawSongInfo(infoRow, centerCol, maxTextWidth int) {
	title, artist, album := p.app.songMetadataAsync(p.flacPath)
	if maxTextWidth > 0 {
		title = truncateToWidthFromStart(title, maxTextWidth)
		artist = truncateToWidthFromStart(artist, maxTextWidth)
		album = truncateToWidthFromStart(album, maxTextWidth)
	}

	colorCode := p.getColorCode()
	titleWidth := cellWidth(title)
	artistWidth := cellWidth(artist)
	albumWidth := cellWidth(album)

	band := max(maxTextWidth, titleWidth, artistWidth, albumWidth)
	left := max(centerCol-band/2, 1)
	fmt.Printf("\x1b[%d;%dH\x1b[K", infoRow, left)
	fmt.Printf("\x1b[%d;%dH%s\x1b[1m%s\x1b[0m", infoRow, max(centerCol-titleWidth/2, 1), colorCode, title)
	fmt.Printf("\x1b[%d;%dH\x1b[K", infoRow+1, left)
	fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", infoRow+1, max(centerCol-artistWidth/2, 1), colorCode, artist)
	fmt.Printf("\x1b[%d;%dH\x1b[K", infoRow+2, left)
	fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", infoRow+2, max(centerCol-albumWidth/2, 1), colorCode, album)
}

// updateNarrowStatus renders text and progress for the narrow layouts. The
// content is centered inside a virtual column band so the auto narrow layout
// and the narrow override place elements identically; rows come from the same
// narrowRows composition that placed the cover.
//
// updateNarrowStatus 为窄屏布局渲染文本和进度条。内容在虚拟列宽内居中，
// 自动窄屏布局与窄屏覆盖模式的元素位置完全一致；行号来自放置封面的同一
// narrowRows 版面。
func (p *PlayerPage) updateNarrowStatus(w, h int) {
	imageTop, infoRow, progressRow := narrowRows(p.imageHeight, h)

	virtualWidth := min(GlobalConfig.App.ProgressBarWidth+2*progressBarPad, w)
	offset := (w - virtualWidth) / 2
	centerCol := offset + virtualWidth/2

	if p.lyricsVisible() {
		nameRow := max(infoRow-lyricNameGapRows, imageTop+1)
		p.drawSongLine(nameRow, centerCol, virtualWidth-2, p.songLineText(p.flacPath))
		p.drawLyricsWindow(infoRow+1, min(4, progressRow-infoRow-1), centerCol, virtualWidth-2, p.getColorCode())
	} else {
		p.drawSongInfo(infoRow, centerCol, virtualWidth-2)
	}

	bar := progressBarWidth(w)
	progressBarStartCol := centerCol - bar/2

	p.drawProgressBar(progressRow, progressBarStartCol, bar, p.getColorCode())
}

// textBlockStartRow returns the first row of a content block of the given
// height so the whitespace above and below it stays even, with the extra row
// on top when the whitespace count is odd.
//
// textBlockStartRow 返回给定高度内容块的起始行，使上下留白尽量相等，
// 留白总数为奇数时上面多留一行。
func textBlockStartRow(h, contentHeight int) int {
	blank := max(h-contentHeight, 0)
	return blank - blank/2 + 1
}

// updateTextOnlyMode renders the centered text block and the progress bar for
// the text-only layout.
//
// updateTextOnlyMode 为纯文本布局渲染居中的文本块与进度条。
// drawTextLyricsLayout renders the lyric form of the plain text layouts: the
// song info near the top and the progress bar near the bottom with the lyric
// window between them, one blank row on each side. The song info keeps its
// original three rows and collapses to one line when the height leaves the
// lyric window too little. The window takes about three fifths of the height.
//
// drawTextLyricsLayout 渲染纯文本版式的歌词形态：歌名信息在上部、进度条在下部，
// 歌词窗居其间，上下各隔一空行。歌名信息保持原有的三行，高度不敷时收为一行。
// 窗口约占高度的五分之三。
func (p *PlayerPage) drawTextLyricsLayout(w, h int) {
	bar := progressBarWidth(w)
	progressBarStartCol := (w - bar) / 2
	nameRows := 3
	if h < 9 {
		nameRows = 1
	}
	lyricRows := min(max(h*3/5, 3), h-nameRows-3)
	top := textBlockStartRow(h, lyricRows+nameRows+3)
	if nameRows == 3 {
		p.drawSongInfo(top, w/2, w-2)
	} else {
		p.drawSongLine(top, w/2, w-2, p.songLineText(p.flacPath))
	}
	p.drawLyricsWindow(top+nameRows+1, lyricRows, w/2, w-2, p.getColorCode())
	p.drawProgressBar(top+nameRows+lyricRows+2, progressBarStartCol, bar, p.getColorCode())
}

func (p *PlayerPage) updateTextOnlyMode(w, h int) {
	if p.lyricsVisible() {
		p.drawTextLyricsLayout(w, h)
		return
	}

	infoRow := textBlockStartRow(h, textOnlyBlockHeight)
	p.drawSongInfo(infoRow, w/2, w-2)

	bar := progressBarWidth(w)
	progressBarStartCol := (w - bar) / 2

	p.drawProgressBar(infoRow+textOnlyBlockHeight-1, progressBarStartCol, bar, p.getColorCode())
}

// updateSwitchTextMode renders centered text and progress bar for switch layout.
//
// updateSwitchTextMode 为切换布局渲染居中的文本和进度条。
// updateSwitchTextMode renders centered text and progress bar for the text
// layout the O key cycles to.
//
// updateSwitchTextMode 为 O 键循环到的文本布局渲染居中的文字与进度条。
func (p *PlayerPage) updateSwitchTextMode(w, h int) {
	bar := progressBarWidth(w)
	progressBarStartCol := (w - bar) / 2

	if p.lyricsVisible() {
		p.drawTextLyricsLayout(w, h)
		return
	}

	infoRow := textBlockStartRow(h, switchTextBlockHeight)
	p.drawSongInfo(infoRow, w/2, w-2)
	p.drawProgressBar(infoRow+switchTextBlockHeight-1, progressBarStartCol, bar, p.getColorCode())
}

func (p *PlayerPage) drawProgressBar(row, startCol, width int, colorCode string) {
	// 检查player是否可用
	if p.app.player == nil {
		return
	}

	// --- Indicators (Volume & Rate) ---
	indicatorRow := row - 1
	if indicatorRow > 0 && width > 0 {
		fmt.Printf("\x1b[%d;%dH\x1b[K", indicatorRow, startCol)

		if p.volumeDisplayTimer > 0 {
			volPercent := int(math.Round(p.app.linearVolume * 100))
			volStr := fmt.Sprintf("%d%%", volPercent)
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", indicatorRow, startCol, colorCode, volStr)
		}

		if p.rateDisplayTimer > 0 {
			rateVal := p.app.player.resampler.Ratio()
			rateStr := fmt.Sprintf("%.2fx", rateVal)
			rateWidth := cellWidth(rateStr)
			rateStartCol := startCol + width - rateWidth
			if rateStartCol < startCol {
				rateStartCol = startCol + 7
			}
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", indicatorRow, rateStartCol, colorCode, rateStr)
		}

		if p.notifDisplayTimer > 0 {
			notifIcon := GlobalConfig.ActiveIcons.NotificationOn
			if !p.app.notificationsEnabled.Load() {
				notifIcon = GlobalConfig.ActiveIcons.NotificationOff
			}
			notifWidth := cellWidth(notifIcon)
			notifCol := startCol + (width-notifWidth)/2
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", indicatorRow, notifCol, colorCode, notifIcon)
		}
	}

	speaker.Lock()
	currentPos := p.app.player.streamer.Position()
	totalLen := p.app.player.streamer.Len()
	paused := p.app.player.ctrl.Paused
	speaker.Unlock()

	progress := 0.0
	if totalLen > 0 {
		progress = float64(currentPos) / float64(totalLen)
		if totalLen-currentPos <= p.app.player.sampleRate.N(time.Second) {
			progress = 1.0
		}
	}

	icons := GlobalConfig.ActiveIcons

	icon := icons.Pause
	if paused {
		icon = icons.Play
	}

	modeIcon := icons.RepeatOne
	switch p.app.playMode {
	case 1:
		modeIcon = icons.RepeatAll
	case 2:
		modeIcon = icons.Shuffle
	}

	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w = 80
	}
	iconWidth := max(cellWidth(icon), 2)
	modeWidth := max(cellWidth(modeIcon), 2)
	if startCol-1-iconWidth < 1 {
		startCol = 2 + iconWidth
	}
	if avail := w - 1 - startCol - modeWidth; width > avail {
		width = avail
	}
	if width < 1 {
		width = 1
	}
	playedChars := min(int(float64(width)*progress), width)

	fmt.Printf("\x1b[%d;%dH\x1b[K%s%s", row, startCol-1-iconWidth, colorCode, icon)

	var bar strings.Builder
	if playedChars > 0 {
		bar.WriteString(colorCode)
		for range playedChars {
			bar.WriteString(icons.ProgressFilled)
		}
	}
	bar.WriteString(colorCode)
	for i := playedChars; i < width; i++ {
		bar.WriteString(icons.ProgressEmpty)
	}

	fmt.Printf("\x1b[0m\x1b[%d;%dH%s", row, startCol, bar.String())
	fmt.Printf("\x1b[0m\x1b[%d;%dH\x1b[K%s%s\x1b[0m", row, startCol+width+1, colorCode, modeIcon)
}

func (p *PlayerPage) getColorCode() string {
	if p.useCoverColor {
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", p.coverColorR, p.coverColorG, p.coverColorB)
	}
	return "\x1b[37m"
}

// Lyric text brightness tiers. The cover color scales to a fixed brightness
// per tier and never rises above a share of its own luma, so the tiers keep
// their order on bright covers and on dark ones alike. The translation of the
// current line is not a tier of its own: it dims the song color like the
// context originals once did.
//
// 歌词文字亮度分层。封面色按层缩放到固定亮度，且不超过自身亮度的一定比例，
// 亮封面与暗封面下各层顺序都不变。当前句的翻译不单独占一层：它把歌曲色按
// dim 属性淡化，与上下文原文旧时的处理一致。
const (
	lyricActiveTransLuma = 150.0
	lyricContextLuma     = 100.0
	lyricTransLuma       = 90.0
)

// scaleCoverColor scales a cover color toward a target brightness while its
// hue and saturation stay. The result never exceeds maxRatio of the original
// luma, so a dark cover keeps every tier below its own text. Channels clamp
// at 255, so a saturated primary keeps its own darker brightness instead of
// washing out.
//
// scaleCoverColor 把封面颜色缩放到目标亮度，色相与饱和度保持不变。结果不超过
// 原亮度的 maxRatio，暗封面下各层都低于正文本身。通道上限为 255，饱和的原色
// 维持自身更暗的亮度，不会发白。
func scaleCoverColor(r8, g8, b8 int, targetLuma, maxRatio float64) (int, int, int) {
	luma := colorLuma(r8, g8, b8)
	if luma <= 0 {
		return r8, g8, b8
	}
	scale := min(targetLuma, luma*maxRatio) / luma
	scaleChannel := func(v int) int {
		return min(max(int(float64(v)*scale+0.5), 0), 255)
	}
	return scaleChannel(r8), scaleChannel(g8), scaleChannel(b8)
}

// transColorCode returns the ANSI color of the context translation rows: the
// cover color at the dark tier. Without a color taken from the cover, or
// while the text color is forced white, it falls back to dim gray.
//
// transColorCode 返回上下文翻译行的 ANSI 颜色：封面颜色，深色档。
// 封面没有给出颜色，或文字颜色被强制为白色时，回退到暗灰。
func (p *PlayerPage) transColorCode() string {
	if !p.useCoverColor || !p.coverColorFromCover {
		return "\x1b[90m\x1b[2m"
	}
	r, g, b := scaleCoverColor(p.coverColorR, p.coverColorG, p.coverColorB, lyricTransLuma, 0.3)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

// contextColorCode returns the ANSI color of the context original rows: the
// cover color at the bright tier, one step below the current original.
// Without a cover color it falls back to dimmed light gray.
//
// contextColorCode 返回上下文原文行的 ANSI 颜色：封面颜色，深一档，
// 低于当前句的翻译。无封面色时回退到暗灰。
func (p *PlayerPage) contextColorCode() string {
	if !p.useCoverColor || !p.coverColorFromCover {
		return "\x1b[90m"
	}
	r, g, b := scaleCoverColor(p.coverColorR, p.coverColorG, p.coverColorB, lyricContextLuma, 0.4)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

// activeTransColorCode returns the ANSI color of the translation of the
// current line: the cover color at the middle tier between the context
// originals and the context translations. The pair lights up together while
// the boundary with the context originals stays clear. Without a cover color
// it falls back to dim gray.
//
// activeTransColorCode 返回当前句翻译的 ANSI 颜色：封面颜色，紧跟当前原文的
// 亮的一档。同句两行一起亮，与上下文原文的分界也清楚。无封面色时回退到淡化的
// 亮灰。
func (p *PlayerPage) activeTransColorCode() string {
	if !p.useCoverColor || !p.coverColorFromCover {
		return "\x1b[37m\x1b[2m"
	}
	r, g, b := scaleCoverColor(p.coverColorR, p.coverColorG, p.coverColorB, lyricActiveTransLuma, 0.75)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

// --- Misc Helper Functions ---

// parseMetadataFromFilename attempts to extract artist and title from filename.
// Format: "Artist - Title.ext" or "Artist1,Artist2 - Title.ext"
// Returns empty strings if parsing fails.
//
// parseMetadataFromFilename 尝试从文件名中提取艺术家和标题。
// 格式: "艺术家 - 标题.扩展名" 或 "艺术家1,艺术家2 - 标题.扩展名"
// 如果解析失败则返回空字符串。
func parseMetadataFromFilename(filePath string) (title, artist, album string) {
	filename := filepath.Base(filePath)
	ext := filepath.Ext(filename)
	nameWithoutExt := filename[:len(filename)-len(ext)]

	parts := strings.SplitN(nameWithoutExt, " - ", 2)
	if len(parts) == 2 {
		artist = strings.TrimSpace(parts[0])
		title = strings.TrimSpace(parts[1])

		if len(title) > 3 && title[2] == '.' && title[3] == ' ' {
			title = title[4:]
		}
		if len(title) > 4 && title[2] == ' ' && title[3] == '-' && title[4] == ' ' {
			title = title[5:]
		}

		title = strings.TrimSpace(title)
		artist = strings.TrimSpace(artist)
	}

	return title, artist, ""
}

func getCellSize() (width, height int, err error) {
	if err := os.Stdin.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		return 0, 0, fmt.Errorf("stdin does not support read deadlines: %w", err)
	}
	defer os.Stdin.SetReadDeadline(time.Time{})

	fmt.Print("\x1b[16t")
	var buf []byte
	var b [1]byte
	for {
		n, err := os.Stdin.Read(b[:])
		if err != nil {
			return 0, 0, err
		}
		if n == 0 {
			continue
		}
		buf = append(buf, b[0])
		if b[0] == 't' {
			break
		}
	}
	if !(len(buf) > 2 && buf[0] == '\x1b' && buf[1] == '[' && buf[len(buf)-1] == 't') {
		return 0, 0, fmt.Errorf("Unable to parse terminal response: %q\n\n无法解析的终端响应格式: %q", buf, buf)
	}
	content := buf[2 : len(buf)-1]
	parts := bytes.Split(content, []byte(";"))
	if len(parts) != 3 {
		return 0, 0, fmt.Errorf("Expected 3 response segments, got %d: %q\n\n预期的响应分段为3, 实际为 %d: %q", len(parts), buf, len(parts), buf)
	}
	if string(parts[0]) != "6" {
		return 0, 0, fmt.Errorf("Expected response code 6, got %s\n\n预期的响应代码为 6, 实际为 %s", parts[0], parts[0])
	}
	h, err := strconv.Atoi(string(parts[1]))
	if err != nil {
		return 0, 0, err
	}
	w, err := strconv.Atoi(string(parts[2]))
	if err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

// songMetaCache caches parsed tags per file path, so repeated draws do not
// reopen and re-parse the audio file. The main thread and the MPRIS
// goroutines share it under songMetaMu.
//
// songMetaCache 按文件路径缓存解析出的标签，避免重复绘制时反复打开并解析
// 音频文件。主线程与 MPRIS 协程在 songMetaMu 保护下共享。
var songMetaCache = make(map[string]songMeta)
var songMetaMu sync.RWMutex

// songMetaPending marks the paths whose background read is already running, so
// drawing a row twice never starts the same read twice.
//
// songMetaPending 标记已在后台读取的路径，同一行画两次不会起两次读取。
var songMetaPending = make(map[string]bool)
var songMetaPendingMu sync.Mutex

type songMeta struct {
	title, artist, album string
}

// getSongMetadata returns the song's title, artist and album, falling back to
// filename parsing; results are cached per path.
//
// getSongMetadata 返回歌曲的标题、艺术家与专辑，必要时回退到从文件名解析；
// 结果按路径缓存。
func getSongMetadata(flacPath string) (title, artist, album string) {
	songMetaMu.RLock()
	m, ok := songMetaCache[flacPath]
	songMetaMu.RUnlock()
	if ok {
		return m.title, m.artist, m.album
	}
	if onlineMetaFor != nil {
		if song, ok := onlineMetaFor(flacPath); ok {
			songMetaMu.Lock()
			songMetaCache[flacPath] = songMeta{song.Name, song.Artists, song.Album}
			songMetaMu.Unlock()
			return song.Name, song.Artists, song.Album
		}
	}
	title, artist, album = readSongMetadata(flacPath)
	songMetaMu.Lock()
	songMetaCache[flacPath] = songMeta{title, artist, album}
	songMetaMu.Unlock()
	return title, artist, album
}

// songMetadataAsync returns the cached metadata immediately and schedules a
// background read plus one collapsed repaint on a miss so drawing never
// stalls on audio files. The split file name stands in until the read
// finishes. One path is read once however often it is drawn.
//
// songMetadataAsync 立即返回缓存元数据，未命中时调度后台读取并合并重绘一次，
// 绘制永不因读取音频文件而卡顿。读取完成前用拆分的文件名占位。
// 同一路径不论画多少次只读一次。
func (a *App) songMetadataAsync(flacPath string) (title, artist, album string) {
	songMetaMu.RLock()
	m, ok := songMetaCache[flacPath]
	songMetaMu.RUnlock()
	if ok {
		return m.title, m.artist, m.album
	}
	songMetaPendingMu.Lock()
	pending := songMetaPending[flacPath]
	songMetaPending[flacPath] = true
	songMetaPendingMu.Unlock()
	if !pending {
		a.goSafe("song metadata read", func() {
			defer func() {
				songMetaPendingMu.Lock()
				delete(songMetaPending, flacPath)
				songMetaPendingMu.Unlock()
			}()
			getSongMetadata(flacPath)
			a.requestRedraw()
		})
	}
	title, artist, _ = parseMetadataFromFilename(flacPath)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(flacPath), filepath.Ext(flacPath))
	}
	return title, artist, ""
}

// readSongMetadata reads and parses the tags of an audio file without caching.
//
// readSongMetadata 读取并解析音频文件的标签，不走缓存。
func readSongMetadata(flacPath string) (title, artist, album string) {
	f, err := os.Open(flacPath)
	if err != nil {
		// Try to parse from filename as fallback
		return parseMetadataFromFilename(flacPath)
	}
	defer f.Close()
	m, err := tag.ReadFrom(f)
	if err != nil {
		return parseMetadataFromFilename(flacPath)
	}
	title, artist, album = m.Title(), m.Artist(), m.Album()

	if title == "" || artist == "" {
		filenameTitle, filenameArtist, filenameAlbum := parseMetadataFromFilename(flacPath)
		if title == "" && filenameTitle != "" {
			title = filenameTitle
		}
		if artist == "" && filenameArtist != "" {
			artist = filenameArtist
		}
		if album == "" && filenameAlbum != "" {
			album = filenameAlbum
		}
	}

	if title == "" {
		title = ""
	}
	if artist == "" {
		artist = ""
	}
	if album == "" {
		album = ""
	}
	return title, artist, album
}

// analyzeCoverColor returns the cover color used for the player text. The
// most frequent bright, saturated and non-white pixel wins. When no pixel
// passes those filters, the perceptually grouped cover colors decide instead:
// the black and gray families lose and the brightest common color of the
// largest remaining family wins, so the text stays visible on a dark terminal.
// A cover with only dark families falls back to the configured default color.
//
// analyzeCoverColor 返回播放页文字使用的封面颜色。取出现次数最多的
// 偏亮、饱和、非白像素；无像素通过筛选时，改由感知分组决定：
// 淘汰黑、灰两族，取剩余最大族中最亮的常见颜色，
// 保证文字在深色终端上可见；封面仅剩暗色族时回退到配置的默认颜色。
func analyzeCoverColor(img image.Image) (r, g, b int) {
	r, g, b, ok := analyzeCoverColorSources(img)
	if !ok {
		return GlobalConfig.App.DefaultColorR, GlobalConfig.App.DefaultColorG, GlobalConfig.App.DefaultColorB
	}
	return r, g, b
}

// coverAnalyzeSize is the longest side of the image the cover color is
// analyzed from. A 64 pixel square holds 4096 pixels, so the count map stays
// small and the analysis costs a fraction of a millisecond instead of walking
// every pixel of a 1500 pixel cover.
//
// coverAnalyzeSize 是封面取色所用图像的最长边。64 像素见方只有 4096 个像素，
// 计数映射保持很小，取色耗时降到毫秒以下，不再遍历 1500 像素封面的每个像素。
const coverAnalyzeSize = 64

// coverAnalysisImage returns an image no larger than coverAnalyzeSize on its
// longest side. Nearest neighbour keeps the exact pixels, so a bright cover
// pixel still passes the text color filter.
//
// coverAnalysisImage 返回最长边不超过 coverAnalyzeSize 的图像。
// 最近邻保留精确像素，封面里的亮色像素仍能通过文字颜色筛选。
func coverAnalysisImage(img image.Image) image.Image {
	bounds := img.Bounds()
	if bounds.Dx() <= coverAnalyzeSize && bounds.Dy() <= coverAnalyzeSize {
		return img
	}
	return resize.Thumbnail(coverAnalyzeSize, coverAnalyzeSize, img, resize.NearestNeighbor)
}

// analyzeCoverColorSources returns the dominant cover color and reports whether
// the cover itself decided it. A cover with only dark families reports false,
// so a caller that wants the pure cover color can fall back on its own.
//
// analyzeCoverColorSources 返回封面主色，并报告该颜色是否由封面本身决定。
// 只有暗色族的封面返回 false，需要纯封面色的调用方可以自行回退。
func analyzeCoverColorSources(img image.Image) (r, g, b int, ok bool) {
	small := coverAnalysisImage(img)
	bounds := small.Bounds()
	colorCount := make(map[[3]int]int, coverAnalyzeSize*coverAnalyzeSize)

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pr, pg, pb, _ := small.At(x, y).RGBA()
			r8, g8, b8 := int(pr>>8), int(pg>>8), int(pb>>8)
			if isTextColorPixel(r8, g8, b8) {
				colorCount[[3]int{quantizeChannel(r8), quantizeChannel(g8), quantizeChannel(b8)}]++
			}
		}
	}

	if color, found := mostFrequentColor(colorCount); found {
		return color[0], color[1], color[2], true
	}
	if r8, g8, b8, found := coverGroupColor(small); found {
		return r8, g8, b8, true
	}
	return 0, 0, 0, false
}

// mostFrequentColor returns the color with the largest count and reports
// whether the map holds any color at all.
//
// mostFrequentColor 返回计数最大的颜色，并报告映射中是否存在颜色。
func mostFrequentColor(counts map[[3]int]int) ([3]int, bool) {
	maxCount := 0
	var dominant [3]int
	found := false
	for color, count := range counts {
		if count > maxCount {
			maxCount = count
			dominant = color
			found = true
		}
	}
	return dominant, found
}

// colorLuma returns the Rec.709 brightness of an RGB triple.
//
// colorLuma 返回 RGB 三元组的 Rec.709 亮度。
func colorLuma(r8, g8, b8 int) float64 {
	return 0.2126*float64(r8) + 0.7152*float64(g8) + 0.0722*float64(b8)
}

// coverColorQuantize is the per-channel step that colors round to before
// counting inside a group, so near-identical shades share one candidate.
//
// coverColorQuantize 是族内颜色计数前的逐通道取整步长，
// 使相近的色阶共享一个候选色。
const coverColorQuantize = 16

// coverBlackLuma, coverWhiteLuma and coverGraySpread classify a color into
// its perceptual group. Below coverBlackLuma the color is black. At low
// channel spread the color is gray, or white when its brightness reaches
// coverWhiteLuma. Everything else belongs to one of the eight hue families.
//
// coverBlackLuma、coverWhiteLuma、coverGraySpread 把颜色归入感知族。
// 亮度低于 coverBlackLuma 归为黑；通道差低于 coverGraySpread 归为灰，
// 亮度达到 coverWhiteLuma 则归为白；其余归入八个色相族之一。
const (
	coverBlackLuma  = 30.0
	coverWhiteLuma  = 220.0
	coverGraySpread = 25
)

// The hue family boundaries in degrees: red below coverHueOrange and above
// coverHueRed, then orange, yellow, green, cyan, blue, purple and pink.
//
// 色相族的边界（度）：低于 coverHueOrange 或高于 coverHueRed 归红，
// 其余依次为橙、黄、绿、青、蓝、紫、粉。
const (
	coverHueOrange = 15.0
	coverHueYellow = 45.0
	coverHueGreen  = 70.0
	coverHueCyan   = 165.0
	coverHueBlue   = 200.0
	coverHuePurple = 255.0
	coverHuePink   = 290.0
	coverHueRed    = 345.0
)

// coverBrightShare is the denominator of the smallest pixel share a color
// needs inside the winning group before its brightness can win: at least one
// coverBrightShare-th of the group, so single noise pixels never decide the
// result.
//
// coverBrightShare 是胜出族内颜色凭亮度胜出所需最小像素占比的分母：
// 颜色至少要占该族的 1/coverBrightShare，保证单个噪声像素无法决定结果。
const coverBrightShare = 128

// quantizeChannel rounds a channel value to the nearest multiple of the
// counting step, clamped to the RGB range.
//
// quantizeChannel 把通道值取整到计数步长的最近倍数，并限制在 RGB 范围内。
func quantizeChannel(v int) int {
	q := int(math.Round(float64(v)/coverColorQuantize)) * coverColorQuantize
	return min(max(q, 0), 255)
}

// coverColorGroup names the perceptual group of a color: black, white, gray
// or one of the eight hue families red, orange, yellow, green, cyan, blue,
// purple and pink.
//
// coverColorGroup 给出颜色的感知族名：黑、白、灰，
// 或红、橙、黄、绿、青、蓝、紫、粉八个色相族之一。
func coverColorGroup(r8, g8, b8 int) string {
	luma := colorLuma(r8, g8, b8)
	if luma < coverBlackLuma {
		return "black"
	}
	maxC := max(r8, g8, b8)
	minC := min(r8, g8, b8)
	spread := maxC - minC
	if spread <= coverGraySpread {
		if luma >= coverWhiteLuma {
			return "white"
		}
		return "gray"
	}
	var hue float64
	switch maxC {
	case r8:
		hue = 60 * math.Mod(float64(g8-b8)/float64(spread)+6, 6)
	case g8:
		hue = 60 * (float64(b8-r8)/float64(spread) + 2)
	default:
		hue = 60 * (float64(r8-g8)/float64(spread) + 4)
	}
	switch {
	case hue < coverHueOrange || hue >= coverHueRed:
		return "red"
	case hue < coverHueYellow:
		return "orange"
	case hue < coverHueGreen:
		return "yellow"
	case hue < coverHueCyan:
		return "green"
	case hue < coverHueBlue:
		return "cyan"
	case hue < coverHuePurple:
		return "blue"
	case hue < coverHuePink:
		return "purple"
	default:
		return "pink"
	}
}

// coverGroupColor groups every cover color into its perceptual family, drops
// the black and gray families, and returns the brightest common color of the
// largest remaining family. Grouping sums the votes of one gradient, so a
// small solid region such as text cannot win, and picking the brightest
// common color keeps the text readable on a dark terminal. A black and white
// cover thus yields white. It reports false when only dark families are left.
//
// coverGroupColor 把封面每个颜色归入感知族，淘汰黑、灰两族，
// 返回剩余最大族中最亮的常见颜色。分组把同一渐变的票数累加，
// 使文字这类小块纯色无法胜出；取最亮的常见颜色则保证文字在深色终端上可读。
// 因此黑白封面取到白色。仅剩暗色族时返回 false。
func coverGroupColor(img image.Image) (int, int, int, bool) {
	bounds := img.Bounds()
	colors := make(map[[3]int]int)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pr, pg, pb, _ := img.At(x, y).RGBA()
			colors[[3]int{int(pr >> 8), int(pg >> 8), int(pb >> 8)}]++
		}
	}

	totals := make(map[string]int)
	sums := make(map[string][3]int)
	buckets := make(map[string]map[[3]int]int)
	for color, count := range colors {
		group := coverColorGroup(color[0], color[1], color[2])
		if group == "black" || group == "gray" {
			continue
		}
		totals[group] += count
		s := sums[group]
		sums[group] = [3]int{s[0] + color[0]*count, s[1] + color[1]*count, s[2] + color[2]*count}
		if buckets[group] == nil {
			buckets[group] = make(map[[3]int]int)
		}
		key := [3]int{quantizeChannel(color[0]), quantizeChannel(color[1]), quantizeChannel(color[2])}
		buckets[group][key] += count
	}

	winner := ""
	winnerTotal := 0
	bestLuma := -1.0
	for group, total := range totals {
		s := sums[group]
		luma := colorLuma(s[0]/total, s[1]/total, s[2]/total)
		if total > winnerTotal || (total == winnerTotal && luma > bestLuma) {
			winner = group
			winnerTotal = total
			bestLuma = luma
		}
	}
	if winner == "" {
		return 0, 0, 0, false
	}

	bestKey := [3]int{}
	bestCount := 0
	bestLuma = -1.0
	anyKey := [3]int{}
	anyLuma := -1.0
	found := false
	for key, count := range buckets[winner] {
		luma := colorLuma(key[0], key[1], key[2])
		if !found || luma > anyLuma {
			anyKey = key
			anyLuma = luma
			found = true
		}
		if count*coverBrightShare < winnerTotal {
			continue
		}
		if luma > bestLuma || (luma == bestLuma && count > bestCount) {
			bestKey = key
			bestCount = count
			bestLuma = luma
		}
	}
	if bestLuma < 0 {
		bestKey = anyKey
	}
	return bestKey[0], bestKey[1], bestKey[2], true
}

// isTextColorPixel reports whether the pixel passes the bright, saturated and
// non-white filter of analyzeCoverColor.
//
// isTextColorPixel 判断像素是否通过 analyzeCoverColor 的偏亮、饱和、非白筛选。
func isTextColorPixel(r8, g8, b8 int) bool {
	isBright := colorLuma(r8, g8, b8) > 160
	isNotGray := math.Abs(float64(r8)-float64(g8)) > 25 || math.Abs(float64(g8)-float64(b8)) > 25
	isNotWhite := !(r8 > 220 && g8 > 220 && b8 > 220)
	return isBright && isNotGray && isNotWhite
}

// decodeAudioFile decodes an audio file based on its extension.
//
// decodeAudioFile 根据文件扩展名解码音频文件。
func decodeAudioFile(filePath string) (beep.StreamSeekCloser, beep.Format, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, beep.Format{}, err
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".flac":
		return flac.Decode(f)
	case ".mp3":
		return decodeMP3Gapless(f)
	case ".wav":
		return wav.Decode(f)
	case ".ogg":
		return vorbis.Decode(f)
	default:
		f.Close()
		return nil, beep.Format{}, fmt.Errorf("unsupported audio format: %s\n\n不支持的音频格式: %s", ext, ext)
	}
}

// getCoverFromAudioFile extracts cover art from an audio file.
//
// coverDecodeMaxPixels caps the pixels of one image before it is decoded, so a
// pathological file cannot allocate a raster of hundreds of megabytes. Every
// music cover stays far below it: a 4000 pixel square is 16 megapixels.
//
// coverDecodeMaxPixels 限制一张图片解码前的像素数，异常文件不会分配几百兆的
// 位图。音乐封面远低于该值：4000 像素见方是 16 兆像素。
const coverDecodeMaxPixels = 25_000_000

// imageTooLarge reads the header of an image and reports whether its raster
// would exceed maxPixels. The caller rewinds the reader before decoding.
//
// imageTooLarge 读取图片文件头，报告其位图是否会超过 maxPixels。
// 调用方在解码前把读取器回卷。
func imageTooLarge(r io.Reader, maxPixels int64) (bool, error) {
	config, _, err := image.DecodeConfig(r)
	if err != nil {
		return false, err
	}
	return int64(config.Width)*int64(config.Height) > maxPixels, nil
}

// getCoverFromAudioFile 从音频文件中提取封面图片。
func getCoverFromAudioFile(filePath string) image.Image {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	m, err := tag.ReadFrom(f)
	if err != nil {
		return nil
	}

	pic := m.Picture()
	if pic == nil {
		return nil
	}

	tooLarge, err := imageTooLarge(bytes.NewReader(pic.Data), coverDecodeMaxPixels)
	if err != nil || tooLarge {
		return nil
	}

	img, _, err := image.Decode(bytes.NewReader(pic.Data))
	if err != nil {
		return nil
	}

	return img
}

// loadImageFile loads an image from a file path.
//
// loadImageFile 从文件路径加载图片。
func loadImageFile(filePath string) (image.Image, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	tooLarge, err := imageTooLarge(f, coverDecodeMaxPixels)
	if err != nil {
		return nil, err
	}
	if tooLarge {
		return nil, fmt.Errorf("image %s exceeds %d pixels", filePath, coverDecodeMaxPixels)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}

	return img, nil
}

// folderCoverCacheLimit is the number of directories whose cover choice is
// remembered. Beyond it the cache starts over.
//
// folderCoverCacheLimit 是记住封面选择的目录数量。超出后缓存重新开始。
const folderCoverCacheLimit = 512

var (
	folderCoverMu sync.Mutex
	folderCover   = make(map[string]string, folderCoverCacheLimit)
)

// folderCoverFor returns the image one directory serves as its cover and picks
// one at random the first time. The choice is remembered, so every song of an
// album shows the same picture. A choice missing from the current listing is
// replaced, and a full cache starts over.
//
// folderCoverFor 返回一个目录选作封面的图片，第一次随机选一张。选择被记住，
// 同一专辑的每首歌显示同一张。已不在当前列表中的选择会被替换，缓存满时重新开始。
func folderCoverFor(dir string, candidates []string) string {
	folderCoverMu.Lock()
	defer folderCoverMu.Unlock()
	if len(candidates) == 0 {
		return ""
	}
	if path, ok := folderCover[dir]; ok && slices.Contains(candidates, path) {
		return path
	}
	if len(folderCover) >= folderCoverCacheLimit {
		clear(folderCover)
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	picked := candidates[rng.Intn(len(candidates))]
	folderCover[dir] = picked
	return picked
}

// getFolderCoverImage searches for image files (jpg, jpeg, png) in the same directory as the audio file.
// If multiple images are found, it randomly selects one.
// It prioritizes files with names that suggest they are cover images (cover, folder, album, etc.)
//
// getFolderCoverImage 在音频文件所在目录中搜索图片文件（jpg, jpeg, png）。
// 如果找到多个图片，则随机选择一个。
// 优先选择文件名暗示为封面的图片（cover、folder、album等）。
func getFolderCoverImage(audioPath string) image.Image {
	dir := filepath.Dir(audioPath)

	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var imageFiles []string
	var priorityImageFiles []string

	for _, file := range files {
		if file.IsDir() {
			continue
		}

		name := file.Name()
		baseName := strings.ToLower(filepath.Base(name))
		ext := strings.ToLower(filepath.Ext(name))

		if ext == ".jpg" || ext == ".jpeg" || ext == ".png" {
			fullPath := filepath.Join(dir, name)

			if strings.Contains(baseName, "cover") ||
				strings.Contains(baseName, "folder") ||
				strings.Contains(baseName, "album") ||
				strings.Contains(baseName, "art") ||
				strings.Contains(baseName, "front") {
				priorityImageFiles = append(priorityImageFiles, fullPath)
			} else {
				imageFiles = append(imageFiles, fullPath)
			}
		}
	}

	candidates := imageFiles
	if len(priorityImageFiles) > 0 {
		candidates = priorityImageFiles
	}
	selectedImage := folderCoverFor(dir, candidates)
	if selectedImage == "" {
		return nil
	}

	img, err := loadImageFile(selectedImage)
	if err != nil {
		return nil
	}

	return img
}

// getDefaultCoverPath returns the path to the default cover image.
// It expands the ~ in the path and checks if the file exists.
//
// getDefaultCoverPath 返回默认封面图片的路径。
// 它会展开路径中的 ~ 并检查文件是否存在。
func getDefaultCoverPath() string {
	if GlobalConfig == nil || GlobalConfig.App.DefaultCoverPath == "" {
		return ""
	}

	// Expand ~ in the path
	path := GlobalConfig.App.DefaultCoverPath
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, path[2:])
	}

	// Check if file exists and is a supported image format
	if _, err := os.Stat(path); err != nil {
		return ""
	}

	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		return ""
	}

	return path
}
