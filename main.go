package main

import (
	"bufio"
	"errors"
	"fmt"
	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/speaker"
	"golang.org/x/term"
	"math"
	"math/rand"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"bm-online/ncm"
)

// minLibraryRefreshMs is the hard floor for the configured library refresh
// intervals. Configured values between 1 and 49 milliseconds are raised to it.
//
// minLibraryRefreshMs 是配置的媒体库刷新间隔的硬下限。
// 1 至 49 毫秒之间的配置值提升为该下限。
const minLibraryRefreshMs = 50

// redrawCoalesce is the quiet window a burst of background batches collapses
// one repaint into, so streaming results repaint at most ten times a second.
//
// redrawCoalesce 是一阵后台批次合并进一次重绘的静默窗口，
// 流式结果每秒最多重绘十次。
const redrawCoalesce = 100 * time.Millisecond

// songExistsInPlaylist checks if a song exists in the current playlist.
//
// songExistsInPlaylist 检查歌曲是否存在于当前播放列表中。
func songExistsInPlaylist(songPath string, playlist []string) bool {
	return slices.Contains(playlist, songPath)
}

// Key constants for special keys. They sit above every Unicode code point so
// a real character is never mistaken for a special key: CJK, kana and Cyrillic
// all carry code points above the old 1000 boundary.
//
// 特殊按键的常量定义。取值高于所有 Unicode 码点，真实字符不会被误判为特殊键：
// 中日韩、假名、西里尔字符的码点都在旧的 1000 边界之上。
const (
	KeyArrowUp = 0x110000 + iota
	KeyArrowDown
	KeyArrowLeft
	KeyArrowRight
	KeyEnter
	KeyBackspace
	KeyDelete
	KeyHome
	KeyEnd
)

// consumeCSISequence reads and discards a CSI (Control Sequence Introducer) escape
// sequence from the terminal. CSI sequences start with ESC [ followed by parameter
// bytes (0x30-0x3F), intermediate bytes (0x20-0x2F), and a final byte (0x40-0x7E).
// Only arrow key sequences (ending in A/B/C/D) are forwarded; all other CSI
// sequences are silently discarded to prevent ESC from leaking as a quit signal.
//
// consumeCSISequence 从终端读取并丢弃一个CSI（控制序列引导符）转义序列。
// CSI序列以 ESC [ 开头，后跟参数字节（0x30-0x3F）、中间字节（0x20-0x2F）和终止字节（0x40-0x7E）。
// 只有箭头键序列（以A/B/C/D结尾）会被转发；所有其他CSI序列会被静默丢弃，
// 以防止ESC泄露为退出信号。
func consumeCSISequence(keys chan rune, keyCh chan<- rune) {
	var param strings.Builder
	for {
		select {
		case b, ok := <-keys:
			if !ok {
				return
			}
			if b >= '0' && b <= '9' {
				param.WriteString(string(b))
				continue
			}
			if b >= 0x40 && b <= 0x7E {
				switch {
				case b == 'A':
					keyCh <- KeyArrowUp
				case b == 'B':
					keyCh <- KeyArrowDown
				case b == 'C':
					keyCh <- KeyArrowRight
				case b == 'D':
					keyCh <- KeyArrowLeft
				case b == '~' && param.String() == "3":
					keyCh <- KeyDelete
				case b == 'H' || (b == '~' && (param.String() == "1" || param.String() == "7")):
					keyCh <- KeyHome
				case b == 'F' || (b == '~' && (param.String() == "4" || param.String() == "8")):
					keyCh <- KeyEnd
				}
				return
			}
		case <-time.After(25 * time.Millisecond):
			return
		}
	}
}

// App represents the main TUI application and holds shared state.
//
// App 代表主TUI应用程序并持有共享状态。
// Lock order: speaker lock, then the pending mutex, then the playback
// mutexes. The audio goroutine holds the speaker lock while it streams, so a
// path that holds another lock must not take the speaker lock. Asynchronous
// playback installs check the play generation before touching the player.
//
// 锁顺序：先 speaker 锁，再 pending 互斥量，最后播放相关的互斥量。音频协程
// 在流式播放时持有 speaker 锁，持有其它锁的路径不得再取 speaker 锁。
// 异步安装播放前都要检查播放世代，确认自己仍是最新的请求。
type App struct {
	player           *audioPlayer
	mprisServer      *MPRISServer
	pages            []Page
	currentPageIndex int

	// ncmClient talks to NetEase Cloud Music, onlineIndex holds the catalog
	// and mediaPage is the page that drives both.
	//
	// ncmClient 对接网易云音乐，onlineIndex 保存曲库索引，mediaPage 是驱动两者的页面。
	ncmClient             *ncm.Client
	onlineIndex           *onlineIndex
	mediaPage             *Media
	onlinePending         map[string]time.Time
	suspendedSpeaker      atomic.Bool
	resumeRetries         atomic.Int32
	deviceRecovering      atomic.Bool
	deviceRecoverRetries  atomic.Int32
	deviceRecovered       bool
	deviceNextRecoverAt   time.Time
	deviceRecoverNotified bool
	networkRetries        int
	onlineAttempts        map[string]int
	warmer                *streamWarmer
	switchMu              sync.Mutex
	switchPaused          bool
	switchSeq             int
	playGen               int
	logRedrawPending      atomic.Bool
	recoveryMu            sync.Mutex
	recoveryTimer         *time.Timer
	notifyMu              sync.Mutex
	notifyPending         [3]string
	notifyTimer           *time.Timer
	// notifySeq numbers the song change notifications and notifyPendingID is
	// the number of the pending one, so a slow cover wait never lets an older
	// song overwrite a newer pending entry.
	//
	// notifySeq 给切歌通知编号，notifyPendingID 是待发通知的编号，
	// 慢的封面等待因此不会让旧歌覆盖新歌的待发条目。
	notifyPendingID  uint64
	notifySeq        atomic.Uint64
	errNotifyMu      sync.Mutex
	errNotifyTimer   *time.Timer
	errNotifyPending string
	errNotifyCount   int
	covers           *coverScheduler
	coverCards       map[coverCardKey]coverCard
	coverPending     map[coverCardKey]bool
	coverMu          sync.Mutex
	coverSem         chan struct{}
	coverGen         atomic.Uint64

	// helpOpen marks that the full-screen keyboard shortcuts help is shown.
	//
	// helpOpen 表示全屏快捷键帮助页正在显示。
	helpOpen bool
	// confirmQuitOpen marks that the quit confirmation prompt is shown.
	//
	// confirmQuitOpen 表示退出确认提示正在显示。
	confirmQuitOpen bool
	// confirmOpen marks that the generic confirmation box is shown. It carries
	// one question and runs confirmAction when the user presses enter.
	//
	// confirmOpen 表示通用确认框正在显示。它带一个问题，
	// 用户按 enter 时执行 confirmAction。
	confirmOpen   bool
	confirmText   string
	confirmAction func()
	// offlineMode marks that the connectivity probe found the NetEase service
	// unreachable, so the session runs as the offline-only player. The main
	// thread owns it; background goroutines read offlineModeBg instead.
	//
	// offlineMode 表示连通性探测发现网易云服务不可达，会话按纯离线播放器运行。
	// 它由主线程持有并读写；后台协程只读镜像 offlineModeBg，不碰本字段。
	offlineMode bool
	// offlineModeBg is the atomic mirror of offlineMode for background
	// goroutines. The main thread writes both together on every change;
	// goroutines only read this copy.
	//
	// offlineModeBg 是 offlineMode 的原子镜像，供后台协程读取。主线程每次变更
	// 成对写入两个字段；协程只读这个副本。
	offlineModeBg atomic.Bool
	// offlineArchive, offlineArchiveSong and offlineArchiveOn hold the session
	// that went offline: the playlist, the song playing at that moment and
	// whether the archive is still valid. Any playlist change during the
	// offline session drops the archive, so returning online continues what the
	// user plays instead of jumping back.
	//
	// offlineArchive、offlineArchiveSong 与 offlineArchiveOn 保存转入离线时的
	// 会话：播放列表、当时正在播的歌、存档是否仍然有效。离线期间改动播放列表
	// 会销毁存档，联网后继续播用户正在播的内容，而不是跳回原处。
	offlineArchive     []string
	offlineArchiveSong string
	offlineArchiveOn   bool
	// offlineSwitching marks the playlist clear that belongs to the mode switch
	// itself, which must not count as a user change that drops the archive.
	//
	// offlineSwitching 标记模式切换自身的列表清空，它不算用户改动，不销毁存档。
	offlineSwitching bool
	// netHint carries reachability hints into the connectivity watcher: true
	// when something saw the network work and false when something saw it
	// fail. netGoOnline carries the user's confirmation about returning to
	// online mode.
	//
	// netHint 向连通性观察者投可达性提示：有东西看到网络可用时为 true，
	// 看到失败时为 false。netGoOnline 承载用户对回到联网模式的确认。
	netHint     chan bool
	netGoOnline chan struct{}
	// frameDepth tracks nested atomic screen updates.
	//
	// frameDepth 跟踪原子屏幕更新的嵌套深度。
	frameDepth int
	// diffRender enables differential list rendering without full-screen clears
	// inside terminal multiplexers.
	//
	// diffRender 在终端复用器内启用无全屏清除的差分列表渲染。
	diffRender bool

	// Playlist is owned by the main thread; the only writer is setPlaylist,
	// which republishes derived metadata for cross-goroutine readers (MPRIS).
	// Other goroutines must use PlaylistLen, never this field.
	//
	// Playlist 由主线程独占；唯一写入方是 setPlaylist，它同时为跨 goroutine
	// 读取方（MPRIS）重新发布派生元数据。其他 goroutine 必须使用 PlaylistLen，
	// 不得直接读取本字段。
	Playlist    []string
	playlistLen atomic.Int64

	// playlistGen counts playlist mutations so a cache that depends on the
	// playlist knows when to rebuild.
	//
	// playlistGen 计数播放列表变更，依赖播放列表的缓存据此决定何时重建。
	playlistGen atomic.Int64

	// pollScanning keeps one library scan in flight at a time.
	//
	// pollScanning 保证同一时刻只有一个媒体库扫描在跑。
	pollScanning    atomic.Bool
	coverTrimAt     atomic.Int64               // Nanotime of the last cover cache trim. / 上次封面缓存清理的纳秒时间。
	coverState      atomic.Pointer[coverState] // Playback snapshot cover workers read. / 封面工作协程读取的播放快照。
	LibraryPath     string                     // Root path of the music library. / 音乐库的根路径。
	currentSongPath string                     // Path of the currently playing song. / 当前播放歌曲的路径。

	// pendingSongPath is the path a skip started for but has not installed yet,
	// so the next skip never picks it again.
	//
	// pendingSongPath 是跳歌已启动但尚未安装的路径，下一次跳歌因此不会再选它。
	pendingSongPath string
	playMode        int     // Play mode: 0=repeat one, 1=repeat all, 2=random. / 播放模式: 0=单曲循环, 1=列表循环, 2=随机播放。
	volume          float64 // Saved volume setting. / 保存的音量设置。
	linearVolume    float64 // 0.0 to 1.0 linear volume for display. / 用于显示的线性音量（0.0到1.0）。
	playbackRate    float64 // Saved playback rate setting. / 保存的播放速度设置。
	// actions hands background work to the Run loop. It buffers without bound
	// and never blocks a sender, so the queue cannot fill up and the loop
	// cannot lock itself out.
	//
	// actions 把后台工作交给 Run 循环。它不设上限也从不阻塞发送方，
	// 队列因此不会满，主循环也不会自己把自己锁住。
	actions  *actionPump
	quitChan chan struct{} // Closed to request a graceful exit from Run. / 关闭以请求 Run 优雅退出。

	// quitOnce closes quitChan exactly once, whichever side asks for the exit.
	//
	// quitOnce 只关闭 quitChan 一次，不论哪一侧请求退出。
	quitOnce sync.Once

	sampleRate   beep.SampleRate
	deviceLocked bool

	// pollTimer paces the library auto-refresh passes. Its interval is the
	// configured library refresh time and depends on whether the library
	// page is visible.
	//
	// pollTimer 控制媒体库自动刷新的节奏。间隔取配置的媒体库刷新时间，
	// 并取决于媒体库页面是否可见。
	pollTimer *time.Timer

	// Play history. / 播放历史记录。
	playHistory         []string // Stores up to 100 played songs. / 存储最多100首播放过的歌曲。
	historyIndex        int      // Current position in the play history. / 在播放历史中的当前位置。
	isNavigatingHistory bool     // True if navigating through history. / 如果正在历史记录中导航，则为true。

	// Corrupted file tracking. / 损坏文件跟踪。
	corruptedFiles map[string]bool // Records corrupted FLAC files. / 记录损坏的FLAC文件。
	corruptedAt    map[string]time.Time
	redrawSoon     atomic.Bool

	// Random mode transition tracking. / 随机模式切换跟踪。
	switchedToRandom bool // True if just switched to random mode and haven't played yet. / 如果刚切换到随机模式且尚未播放。

	// Auto-advance (gapless) state: background-decoded next song, either
	// queued into the gapless queue (same rate) or held for the advance path
	// (rate change).
	//
	// 自动推进（gapless）状态：后台解码的下一首，采样率相同时排入无缝队列，
	// 需要变更采样率时暂存给推进路径。
	pendingMu        sync.Mutex
	pendingPreparing bool
	pendingToken     uint64
	advancing        atomic.Bool

	// stallPos and stallTicks watch the playback position across ticks: a
	// position that does not move while the stream should be playing marks a
	// stalled chain, and after enough ticks the recovery nudges the playback
	// back instead of leaving it silent forever.
	//
	// stallPos 与 stallTicks 跨 tick 监视播放位置：该出声时位置不动就标记
	// 停摆，满足够多 tick 后触发恢复推动播放，而不是永远留在静音。
	stallPos   int
	stallTicks int

	// stallRecoveries counts consecutive recovery nudges for one stalled spot:
	// the first one seeks again, a later one rebuilds the whole chain of the
	// song, so a decoder that no seek can revive still comes back.
	//
	// stallRecoveries 记录同一个停摆位置上的连续恢复次数：第一次重新定位，
	// 之后的就重建整条歌曲链，seek 救不回来的解码器也能回来。
	stallRecoveries int

	// stallReloads counts the rebuilds one song went through for stalled
	// positions. It resets when the song changes, and reaching the limit turns
	// the song into a failed play instead of another reload.
	//
	// stallReloads 记录一首歌因停摆被重建的次数。切歌时清零，
	// 达到上限后这首歌按播放失败处理，不再重载。
	stallReloads int
	thinSince    time.Time

	// notificationsEnabled mirrors enable_notifications at startup and can be
	// toggled at runtime with the player key; it is never written back to
	// the config. The notification timer goroutine reads it, so the flag is
	// atomic.
	//
	// notificationsEnabled 启动时镜像 enable_notifications，可在运行时用
	// 播放器按键切换；不会写回配置文件。通知定时器协程会读它，
	// 因此该标志为原子量。
	notificationsEnabled atomic.Bool

	// forcedTextMode is set at startup when running inside a terminal
	// multiplexer (tmux, zellij, GNU screen, byobu), where image protocols
	// cannot be relied upon; the player then renders text-only and layout
	// switching is disabled.
	//
	// forcedTextMode 在终端复用器（tmux、zellij、GNU screen、byobu）内运行时
	// 于启动时设置——这类环境里图像协议不可依赖，播放器随即只渲染纯文本，
	// 并禁用布局切换。
	forcedTextMode bool
}

// Page defines the interface for a TUI page.
//
// Page 定义了TUI页面的接口。
type Page interface {
	Init()
	HandleKey(key rune) (Page, bool, error)
	HandleSignal(sig os.Signal) error
	View()
	Tick()
}

// switchToPage switches the application to the page at the given index.
//
// switchToPage 将应用程序切换到给定索引的页面。
func (a *App) switchToPage(index int) {
	if index >= 0 && index < len(a.pages) && index != a.currentPageIndex {
		a.currentPageIndex = index
		if GlobalConfig.App.DefaultPage == 3 {
			SavePage(index)
		}
		newPage := a.pages[a.currentPageIndex]
		a.beginFrame()
		fmt.Print("\x1b[2J\x1b[3J\x1b[H")
		a.guardPage("page init", newPage.Init)
		a.viewPage(newPage)
		a.endFrame()
		a.resetPollTimer()
	}
}

// stopCurrentPlayback drains and closes the current playback chain. Setting
// Ctrl.Streamer to nil makes the mixer drop the chain on its next pull, and
// closing the decoder releases its file handle.
//
// stopCurrentPlayback 排干并关闭当前播放链。将 Ctrl.Streamer 置 nil 会让混音器
// 在下一次拉取时移除该链，关闭解码器则释放其文件句柄。
func (a *App) stopCurrentPlayback() {
	if a.player == nil {
		return
	}
	speaker.Lock()
	a.player.ctrl.Streamer = nil
	a.player.ctrl.Paused = true
	streamer := a.player.streamer
	var pending *queuedSong
	if a.player.queue != nil {
		pending = a.player.queue.takeNext()
	}
	speaker.Unlock()
	if streamer != nil {
		streamer.Close()
	}
	if pending != nil {
		pending.decoder.Close()
	}
}

// stopPlaybackAndClear stops playback and resets the playback state to empty:
// the chain is drained and closed, any prepared next song is dropped, the
// player is cleared, and MPRIS and the player page are updated.
//
// stopPlaybackAndClear 停止播放并把播放状态重置为空：排干并关闭播放链、
// 丢弃已准备的下一首、清空 player，并同步 MPRIS 与播放器页面。
func (a *App) stopPlaybackAndClear() {
	a.stopCurrentPlayback()
	a.invalidatePendingNext()
	a.player = nil
	a.setCurrentSong("")
	if a.mprisServer != nil {
		a.mprisServer.StopService()
		a.mprisServer = nil
	}
	if len(a.pages) > 0 {
		if playerPage, ok := a.pages[0].(*PlayerPage); ok {
			playerPage.UpdateSong("")
		}
	}
}

// setPlaylist replaces the playlist and republishes its length for
// cross-goroutine readers. It is the only allowed writer of App.Playlist.
// Every change drops any prepared next song, so a queued pick never outlives
// the list it was drawn from. When CanGoNext/CanGoPrevious flip, a
// PropertiesChanged signal is emitted. Every change also queues the covers of
// the first uncached online songs of the new list.
//
// setPlaylist 替换播放列表并为跨 goroutine 读取方重新发布长度。它是
// App.Playlist 唯一允许的写入方。每次变更都会丢弃已准备的下一首，
// 保证排入的歌曲始终来自当前歌单。CanGoNext/CanGoPrevious 翻转时发送
// PropertiesChanged 信号。每次变更还会排队新列表中前若干首未缓存的在线
// 歌曲的封面。
// recoverySettleDelay is the quiet window a new cancel waits before the
// playlist recovery picks the next song, so a held key cancels a whole batch
// first and one switch answers it.
//
// recoverySettleDelay 是播放列表恢复选下一首前的静默窗口，长按取消先批量生效，
// 一次换歌回应全部。
const recoverySettleDelay = 700 * time.Millisecond

// schedulePlaylistRecovery mutes the chain the moment the playing song leaves
// the playlist and waits for the cancel burst to settle before it starts a
// song of the final playlist. The random pick of the shuffle mode runs here,
// after the burst, not per key press.
//
// schedulePlaylistRecovery 正在播的歌离开播放列表的瞬间静音，等取消动作平息后
// 播放最终列表里的歌。随机模式的随机选取在这里、动作结束后进行，不随每次按键
// 进行。
func (a *App) schedulePlaylistRecovery() {
	a.recoveryMu.Lock()
	defer a.recoveryMu.Unlock()
	if a.recoveryTimer == nil {
		speaker.Lock()
		if a.player != nil && a.player.ctrl != nil {
			a.player.ctrl.Paused = true
		}
		speaker.Unlock()
		a.recoveryTimer = time.AfterFunc(recoverySettleDelay, func() {
			a.safeRun("playlist recovery", a.finishPlaylistRecovery)
		})
		return
	}
	a.recoveryTimer.Reset(recoverySettleDelay)
}

// cancelPlaylistRecovery drops a pending recovery once a play request took
// over the playback.
//
// cancelPlaylistRecovery 在播放请求接手后丢弃待执行的恢复动作。
func (a *App) cancelPlaylistRecovery() {
	a.recoveryMu.Lock()
	defer a.recoveryMu.Unlock()
	if a.recoveryTimer != nil {
		a.recoveryTimer.Stop()
		a.recoveryTimer = nil
	}
}

// finishPlaylistRecovery starts a song of the final playlist once the cancel
// burst settled. A playing song that came back into the playlist keeps
// playing.
//
// finishPlaylistRecovery 在取消动作平息后播放最终列表里的歌。
// 重新回到列表的正在播歌曲继续播放。
func (a *App) finishPlaylistRecovery() {
	a.recoveryMu.Lock()
	a.recoveryTimer = nil
	a.recoveryMu.Unlock()
	a.enqueueAction(func() {
		if playing := a.playingSongPath(); playing != "" && slices.Contains(a.Playlist, playing) {
			return
		}
		if len(a.Playlist) == 0 {
			a.stopPlaybackAndClear()
			return
		}
		if a.playMode == 2 {
			a.PlaySongWithSwitchAndRender(a.Playlist[rand.Intn(len(a.Playlist))], false, false)
			return
		}
		a.PlaySongWithSwitchAndRender(a.Playlist[0], false, false)
	})
}

func (a *App) setPlaylist(pl []string) {
	if a.offlineArchiveOn && !a.offlineSwitching && !slices.Equal(a.Playlist, pl) {
		a.dropOfflineArchive()
	}
	old := a.playlistLen.Load()
	a.Playlist = pl
	a.playlistLen.Store(int64(len(pl)))
	a.playlistGen.Add(1)
	a.invalidatePendingNext()
	if a.player != nil {
		if playing := a.playingSongPath(); playing != "" && !slices.Contains(pl, playing) {
			a.schedulePlaylistRecovery()
		}
	}
	if a.mprisServer != nil && (old > 1) != (int64(len(pl)) > 1) {
		a.mprisServer.UpdateProperties()
	}
	a.publishCoverPlaylist()
	a.prefetchPlaylistCovers()
	if !a.offlineSwitching {
		PruneSongSources(pl)
	}
}

// PlaylistLen returns the current playlist length. Safe to call from any
// goroutine; the value is published by the main thread on every mutation.
//
// PlaylistLen 返回当前播放列表长度。可从任意 goroutine 安全调用；
// 该值由主线程在每次变更时发布。
func (a *App) PlaylistLen() int {
	return int(a.playlistLen.Load())
}

// playlistPage returns the PlayList page when it is registered.
//
// playlistPage 返回已注册的播放列表页面。
func (a *App) playlistPage() (*PlayList, bool) {
	for _, page := range a.pages {
		if playlist, ok := page.(*PlayList); ok {
			return playlist, true
		}
	}
	return nil, false
}

// requestRedraw marks the interface dirty and schedules one repaint within
// the coalesce window, so a burst of background batches repaints once instead
// of once per batch and the screen keeps up with streaming results.
//
// requestRedraw 标记界面脏，并在合并窗口内安排一次重绘，
// 一阵后台批次只重绘一次而不是每批一次，画面跟得上流式结果。
func (a *App) requestRedraw() {
	if !a.redrawSoon.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(redrawCoalesce, func() {
		a.safeRun("request redraw", func() {
			a.redrawSoon.Store(false)
			a.enqueueAction(a.refreshCurrentView)
		})
	})
}

// refreshCurrentView redraws the current page after background data changed,
// unless an overlay owns the screen.
//
// refreshCurrentView 在后台数据变化后重绘当前页面；覆盖层占用屏幕时跳过。
func (a *App) refreshCurrentView() {
	if a.overlayOpen() {
		return
	}
	a.viewPage(a.pages[a.currentPageIndex])
}

// libraryPollDelay returns the delay until the next library auto-refresh
// pass: the foreground interval on the media page and the background
// interval elsewhere. A non-positive interval disables the pass.
//
// libraryPollDelay 返回距下一次媒体库自动刷新的等待时间：媒体库页面用前台间隔，
// 其他页面用后台间隔。间隔取非正数时禁用该刷新。
func (a *App) libraryPollDelay() time.Duration {
	ms := GlobalConfig.App.LibraryRefreshBgMs
	if _, ok := a.pages[a.currentPageIndex].(*Media); ok {
		ms = GlobalConfig.App.LibraryRefreshMs
	}
	if ms <= 0 {
		return 0
	}
	if ms < minLibraryRefreshMs {
		ms = minLibraryRefreshMs
	}
	return time.Duration(ms) * time.Millisecond
}

// resetPollTimer rearms the library auto-refresh timer with the interval that
// matches the current page. A disabled interval leaves the timer stopped.
//
// resetPollTimer 按当前页面对应的间隔重新武装媒体库自动刷新定时器。
// 间隔被禁用时定时器保持停止。
func (a *App) resetPollTimer() {
	if a.pollTimer == nil {
		return
	}
	a.pollTimer.Stop()
	if delay := a.libraryPollDelay(); delay > 0 {
		a.pollTimer.Reset(delay)
	}
}

// pollMedia runs one auto-refresh pass: it drops playlist and history entries
// whose files vanished and re-reads the visible local listings of the media
// tree. Both halves walk the disk, so both run off the main thread and their
// findings are applied on it.
//
// pollMedia 执行一次自动刷新：清除文件已消失的播放列表和播放历史条目，
// 并重读媒体库树中可见的本地列表。两半都要摸盘，因此都不在主线程上跑，
// 结论回到主线程应用。
func (a *App) pollMedia() {
	if !a.pollScanning.CompareAndSwap(false, true) {
		return
	}
	paths := append([]string(nil), a.Playlist...)
	var slots []localLevelScan
	if a.mediaPage != nil {
		slots = a.mediaPage.localLevelSlots()
	}
	a.goSafe("scan library", func() {
		defer a.pollScanning.Store(false)
		missing := a.scanMissingPlaylistEntries(paths)
		scanLocalLevels(slots)
		a.enqueueAction(func() {
			changed := a.applyMissingPlaylistEntries(missing)
			if a.mediaPage != nil && a.mediaPage.applyLocalLevelScans(slots) {
				changed = true
			}
			if changed {
				a.refreshCurrentView()
			}
		})
	})
}

// scanMissingPlaylistEntries reports which of the given playlist paths no
// longer exist on disk. It runs away from the main thread and only touches
// state that is safe from any goroutine.
//
// scanMissingPlaylistEntries 报告给定播放列表路径中哪些已不在磁盘上。
// 它在主线程之外运行，只触碰任意协程都可安全访问的状态。
func (a *App) scanMissingPlaylistEntries(paths []string) map[string]bool {
	missing := make(map[string]bool)
	for _, songPath := range paths {
		if _, online := a.onlineSongFor(songPath); online {
			continue
		}
		if _, err := os.Stat(songPath); err != nil && os.IsNotExist(err) {
			missing[songPath] = true
		}
	}
	return missing
}

// applyMissingPlaylistEntries removes the reported paths from the playlist
// and the history on the main thread. When the playing song vanished,
// playback switches to the next surviving song. It runs on the main thread.
//
// applyMissingPlaylistEntries 在主线程上把上报的路径从播放列表与播放历史中
// 移除。正在播放的歌曲消失时，播放切换到下一首仍存在的歌曲。在主线程运行。
func (a *App) applyMissingPlaylistEntries(missing map[string]bool) bool {
	for songPath := range missing {
		if !songExistsInPlaylist(songPath, a.Playlist) {
			delete(missing, songPath)
		}
	}
	if len(missing) == 0 {
		return false
	}

	playingPath := a.playingSongPath()
	playingIndex := -1
	for i, songPath := range a.Playlist {
		if songPath == playingPath {
			playingIndex = i
			break
		}
	}
	wasPlayingRemoved := playingIndex >= 0 && missing[playingPath]

	keptBefore := 0
	newPlaylist := make([]string, 0, len(a.Playlist))
	for i, songPath := range a.Playlist {
		if missing[songPath] {
			continue
		}
		if playingIndex >= 0 && i < playingIndex {
			keptBefore++
		}
		newPlaylist = append(newPlaylist, songPath)
	}

	a.setPlaylist(newPlaylist)
	for songPath := range missing {
		a.removeFromPlayHistory(songPath)
	}
	SavePlaylist(a.Playlist, a.LibraryPath)

	if !wasPlayingRemoved {
		return true
	}
	if len(a.Playlist) == 0 {
		a.stopPlaybackAndClear()
		return true
	}
	nextIndex := keptBefore
	if nextIndex >= len(a.Playlist) {
		nextIndex = len(a.Playlist) - 1
	}
	a.PlaySongWithSwitchAndRender(a.Playlist[nextIndex], false, false)
	return true
}

// guardPage runs one interface call of a page and keeps a panic from ending
// the program: the failure goes to the log, the unfinished atomic frame is
// released and the caller keeps its loop.
//
// guardPage 执行页面的一次界面调用，panic 不会带走整个程序：失败写进日志，
// 未结束的原子帧被释放，调用方的循环继续运行。
func (a *App) guardPage(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			logPanic(what, r)
			a.abortFrame()
			a.sendErrorNotification(uiText("Internal error: ", "内部错误：") + what)
		}
	}()
	fn()
}

// viewPage renders one page under the page guard.
//
// viewPage 在页面守卫下渲染一个页面。
func (a *App) viewPage(page Page) {
	a.guardPage("page view", page.View)
}

// tickPage runs one page tick under the page guard.
//
// tickPage 在页面守卫下执行一次页面 tick。
func (a *App) tickPage(page Page) {
	a.guardPage("page tick", page.Tick)
}

// pageKey hands one key to a page under the page guard, so a broken handler
// never ends the program.
//
// pageKey 在页面守卫下把一个按键交给页面，坏掉的处理器不会结束程序。
func (a *App) pageKey(page Page, key rune) (Page, bool, error) {
	var next Page
	var redraw bool
	var err error
	a.guardPage("page key", func() {
		next, redraw, err = page.HandleKey(key)
	})
	return next, redraw, err
}

// pageSignal hands one signal to a page under the page guard.
//
// pageSignal 在页面守卫下把一个信号交给页面。
func (a *App) pageSignal(page Page, sig os.Signal) error {
	var err error
	a.guardPage("page signal", func() {
		err = page.HandleSignal(sig)
	})
	return err
}

// Quit requests a graceful exit of the Run loop. Safe to call from any
// goroutine (e.g. the D-Bus MPRIS handler).
//
// Quit 请求 Run 循环优雅退出。可从任意 goroutine 调用（例如 D-Bus MPRIS 处理器）。
func (a *App) Quit() {
	a.requestQuit()
}

// requestQuit closes the quit channel once, so the Run loop and every worker
// waiting on it leave together.
//
// requestQuit 关闭一次退出通道，Run 循环与在等它的 worker 一同离开。
func (a *App) requestQuit() {
	a.quitOnce.Do(func() {
		if a.actions != nil {
			a.actions.close()
		}
		close(a.quitChan)
	})
}

// actionPump buffers the functions the background workers hand to the Run
// loop. It keeps the arrival order, wakes the loop once per batch, and never
// blocks a sender: the loop can queue a further action from inside the action
// it runs, and a worker never waits on a stopped loop.
//
// actionPump 缓冲后台协程交给 Run 循环的函数。它保持到达顺序，每批只唤醒
// 循环一次，且从不阻塞发送方：循环在自己的动作里可以再排一个动作，
// worker 也不会等在一个已停止的循环上。
type actionPump struct {
	mu     sync.Mutex
	queue  []func()
	notify chan struct{}
	closed bool
}

// newActionPump creates an empty pump with one wake token.
//
// newActionPump 创建一个带单个唤醒令牌的空泵。
func newActionPump() *actionPump {
	return &actionPump{notify: make(chan struct{}, 1)}
}

// push appends one action and wakes the loop.
//
// push 追加一个动作并唤醒主循环。
func (p *actionPump) push(fn func()) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

// tryPush appends one action only while the lock is free, for callers on the
// audio thread that must never wait.
//
// tryPush 仅在锁空闲时追加动作，供绝不允许等待的音频线程调用。
func (p *actionPump) tryPush(fn func()) bool {
	if !p.mu.TryLock() {
		return false
	}
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.queue = append(p.queue, fn)
	select {
	case p.notify <- struct{}{}:
	default:
	}
	return true
}

// pop takes the oldest action.
//
// pop 取出最早的动作。
func (p *actionPump) pop() (func(), bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil, false
	}
	fn := p.queue[0]
	p.queue[0] = nil
	p.queue = p.queue[1:]
	return fn, true
}

// pending reports how many actions wait.
//
// pending 报告等待中的动作数。
func (p *actionPump) pending() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue)
}

// close drops the queued actions and refuses later pushes.
//
// close 丢弃排队的动作并拒绝后续追加。
func (p *actionPump) close() {
	p.mu.Lock()
	p.closed = true
	p.queue = nil
	p.mu.Unlock()
}

// enqueueAction hands one action to the main loop. It never blocks the
// caller, so a callback that already runs on the loop can queue the next
// action while the backlog is deep, and a background worker never waits on a
// loop that stopped taking work. Once the application quits the action is
// dropped.
//
// enqueueAction 把一个动作交给主循环。它从不阻塞调用方，
// 因此已在主循环上的回调可以在积压很深时再排下一个动作，
// 后台协程也不会等在一个已停止取活的循环上。程序退出后动作直接丢弃。
func (a *App) enqueueAction(fn func()) {
	if a.actions == nil {
		return
	}
	a.actions.push(fn)
}

// stopWorkers asks the background workers to exit and releases what they held.
// It runs when the main loop ends, so no worker outlives the interface it
// served.
//
// stopWorkers 让后台 worker 退出并释放它们持有的资源。主循环结束时调用，
// 不会有 worker 活过它服务的界面。
func (a *App) stopWorkers() {
	if a.warmer != nil {
		a.warmer.stop()
	}
	if a.covers != nil {
		a.covers.stop()
	}
	if a.mediaPage != nil && a.mediaPage.download != nil {
		a.mediaPage.download.stop()
	}
}

// inTerminalMultiplexer reports whether the process runs inside a terminal
// multiplexer (tmux, zellij, GNU screen, byobu), where image protocols cannot
// be relied upon and the UI falls back to text-only display.
//
// inTerminalMultiplexer 报告进程是否运行在终端复用器（tmux、zellij、
// GNU screen、byobu）内——这类环境里图像协议不可依赖，界面回退为纯文本显示。
func inTerminalMultiplexer() bool {
	if os.Getenv("TMUX") != "" || os.Getenv("ZELLIJ") != "" || os.Getenv("STY") != "" {
		return true
	}
	term := strings.ToLower(os.Getenv("TERM"))
	return strings.HasPrefix(term, "tmux") || strings.HasPrefix(term, "screen")
}

// PlaySong plays the specified song file.
//
// PlaySong 播放指定的歌曲文件。
func (a *App) PlaySong(songPath string) {
	a.PlaySongWithSwitch(songPath, true)
}

// PlaySongWithSwitch plays the specified song file, with an option to switch to the player page.
//
// PlaySongWithSwitch 播放指定的歌曲文件，并可选择是否跳转到播放页面。
func (a *App) PlaySongWithSwitch(songPath string, switchToPlayer bool) {
	a.PlaySongWithSwitchAndRender(songPath, switchToPlayer, true)
}

// PlaySongWithSwitchAndRender starts playing the specified song file in the
// background, with options to switch to the player page and to force a
// re-render. An online path is ignored while the session runs without network.
// The decode runs off this thread, so a failure is reported later through the
// notification and the skip path instead of a return value.
//
// PlaySongWithSwitchAndRender 在后台开始播放指定的歌曲文件，可选择是否跳转到
// 播放页面和是否强制重新渲染。会话无网络时忽略在线路径。解码不在本线程上
// 运行，因此失败稍后经通知与跳歌路径上报，而不是通过返回值。
func (a *App) PlaySongWithSwitchAndRender(songPath string, switchToPlayer bool, forceRender bool) {
	if a.offlineMode {
		if _, online := a.onlineSongFor(songPath); online {
			return
		}
	}
	if a.currentSongPath == songPath && a.player != nil {
		if switchToPlayer {
			a.switchToPage(0)
		}
		return
	}

	if !fileExists(songPath) {
		if song, ok := a.onlineSongFor(songPath); ok {
			a.streamOnlineSong(songPath, song, switchToPlayer, forceRender, true, false)
			return
		}
	}

	a.decodeLocalAsync(songPath, switchToPlayer, forceRender, true, false)
}

// playDecodedSong installs an already decoded song as the current playback: it
// rebuilds the playback chain, restarts the MPRIS service and repaints the
// player page. recordHistory controls the play history entry and notify sends
// the song change notification.
//
// playDecodedSong 把已解码的歌曲安装为当前播放：重建播放链、重启 MPRIS 服务
// 并重绘播放器页面。recordHistory 控制是否写入播放历史，notify 控制是否发送
// 歌曲变更通知。
func (a *App) playDecodedSong(songPath string, streamer beep.StreamSeekCloser, format beep.Format, switchToPlayer, forceRender, recordHistory, notify bool) error {
	a.resumeSpeaker()
	a.networkRetries = 0
	a.stopCurrentPlayback()
	a.invalidatePendingNext()

	var playerPage *PlayerPage
	if page, ok := a.pages[0].(*PlayerPage); ok {
		playerPage = page
	}

	if !a.deviceLocked {
		if a.sampleRate != format.SampleRate {
			if err := speaker.ReInit(format.SampleRate, format.SampleRate.N(time.Second/30)); err != nil {
				streamer.Close()
				return fmt.Errorf("Failed to reinit speaker: %v\n\n重新初始化扬声器失败: %v", err, err)
			}
			a.sampleRate = format.SampleRate
		}
		a.deviceLocked = true
	}

	audioStream := a.wrapDeviceRate(streamer, format)

	player, err := newAudioPlayer(audioStream, a.sampleRate, a.volume, a.playbackRate, songPath, a.playMode == 0)
	if err != nil {
		streamer.Close()
		return fmt.Errorf("Failed to create player: %v\n\n创建播放器失败: %v", err, err)
	}

	if player.queue != nil {
		a.armQueueExhaust(player.queue)
	}

	speaker.Lock()
	a.player = player
	speaker.Unlock()

	speaker.Play(a.player.volume)

	a.setCurrentSong(songPath)
	if recordHistory {
		a.addToPlayHistory(songPath)
	}

	if a.mprisServer != nil {
		a.mprisServer.StopService()
	}
	mprisServer, err := NewMPRISServer(a, player, songPath)
	if err == nil {
		if err := mprisServer.Start(); err == nil {
			mprisServer.StartUpdateLoop()
			mprisServer.UpdatePlaybackStatus(true)
			mprisServer.UpdateMetadata()
		}
	}
	speaker.Lock()
	a.mprisServer = mprisServer
	speaker.Unlock()

	if playerPage != nil {
		playerPage.imageTop = 0
		playerPage.imageHeight = 0
		playerPage.imageRightEdge = 0
	}
	if switchToPlayer {
		a.currentPageIndex = 0 // Directly set the page index
		if playerPage != nil {
			playerPage.UpdateSong(songPath)
		}

		if forceRender {
			// This is for song changes during runtime.
			// Clear the screen and redraw the page.
			a.beginFrame()
			fmt.Print("\x1b[2J\x1b[3J\x1b[H")
			if playerPage != nil {
				playerPage.Init()
				playerPage.View()
			}
			a.endFrame()
		}
		// If forceRender is false (autostart), do nothing more.
		// The initial render is handled by app.Run().
	} else if playerPage != nil {
		// When not switching to player page, just update the song path without rendering
		playerPage.UpdateSong(songPath)
	}

	if notify && len(a.Playlist) > 1 {
		a.notifySongChange(songPath)
	}
	return nil
}

// addToPlayHistory adds a song to the play history.
// Only records in random mode (playMode == 2).
// Ensures uniqueness: if the song already exists, removes the old entry first.
//
// addToPlayHistory 添加歌曲到播放历史记录。
// 仅在随机模式（playMode == 2）下记录。
// 确保唯一性：如果歌曲已存在，先删除旧记录。
func (a *App) addToPlayHistory(songPath string) {
	if a.playMode != 2 {
		a.isNavigatingHistory = false
		SaveCurrentSong(songPath, a.LibraryPath)
		return
	}

	for i, song := range a.playHistory {
		if song == songPath {
			a.playHistory = slices.Delete(slices.Clone(a.playHistory), i, i+1)
			if i < a.historyIndex {
				a.historyIndex--
			} else if i == a.historyIndex {
				a.historyIndex = len(a.playHistory) - 1
			}
			break
		}
	}

	if a.historyIndex < len(a.playHistory)-1 {
		a.playHistory = a.playHistory[:a.historyIndex+1]
	}

	a.playHistory = append(a.playHistory, songPath)

	effectiveSize := a.getEffectiveHistorySize()
	if len(a.playHistory) > effectiveSize {
		a.playHistory = a.playHistory[1:]
	}

	a.historyIndex = len(a.playHistory) - 1
	a.isNavigatingHistory = false

	// Save both play history and current song
	SavePlayHistory(a.playHistory, a.LibraryPath)
	SaveCurrentSong(songPath, a.LibraryPath)
}

// removeFromPlayHistory removes all occurrences of a song from the play history.
//
// removeFromPlayHistory 从播放历史中删除指定歌曲的所有记录。
func (a *App) removeFromPlayHistory(songPath string) {
	newHistory := make([]string, 0, len(a.playHistory))
	newIndex := a.historyIndex
	removedBefore := 0

	for i, song := range a.playHistory {
		if song == songPath {
			if i < a.historyIndex {
				removedBefore++
			}
			continue
		}
		newHistory = append(newHistory, song)
	}

	if removedBefore > 0 {
		newIndex = max(a.historyIndex-removedBefore, 0)
	}
	if newIndex >= len(newHistory) {
		newIndex = len(newHistory) - 1
	}

	a.playHistory = newHistory
	a.historyIndex = newIndex

	SavePlayHistory(a.playHistory, a.LibraryPath)
}

// recordCurrentSongToHistory records the current song to play history.
// Used when switching to random mode or exiting while in random mode.
//
// recordCurrentSongToHistory 记录当前歌曲到播放历史。
// 用于切换到随机模式或在随机模式下退出时。
func (a *App) recordCurrentSongToHistory() {
	if a.currentSongPath == "" {
		return
	}

	// Remove existing entry if present
	for i, song := range a.playHistory {
		if song == a.currentSongPath {
			a.playHistory = slices.Delete(slices.Clone(a.playHistory), i, i+1)
			if i < a.historyIndex {
				a.historyIndex--
			} else if i == a.historyIndex {
				a.historyIndex = len(a.playHistory) - 1
			}
			break
		}
	}

	a.playHistory = append(a.playHistory, a.currentSongPath)

	effectiveSize := a.getEffectiveHistorySize()
	if len(a.playHistory) > effectiveSize {
		a.playHistory = a.playHistory[1:]
	}

	a.historyIndex = len(a.playHistory) - 1

	SavePlayHistory(a.playHistory, a.LibraryPath)
}

// getEffectiveHistorySize returns the effective history size limit.
// It is the minimum of MaxHistorySize and the playlist length.
//
// getEffectiveHistorySize 返回有效的历史记录大小限制。
// 它是 MaxHistorySize 和播放列表长度的最小值。
func (a *App) getEffectiveHistorySize() int {
	playlistLen := len(a.Playlist)
	if playlistLen == 0 {
		return GlobalConfig.App.MaxHistorySize
	}
	if playlistLen < GlobalConfig.App.MaxHistorySize {
		return playlistLen
	}
	return GlobalConfig.App.MaxHistorySize
}

// setCurrentSong updates the current song path and saves it to storage.
//
// setCurrentSong 更新当前歌曲路径并保存到存储。
func (a *App) setCurrentSong(songPath string) {
	if a.currentSongPath != songPath {
		a.stallReloads = 0
		a.networkRetries = 0
		a.deviceRecovered = false
	}
	a.currentSongPath = songPath
	a.pendingSongPath = ""
	a.publishCoverPlayback()
	SaveCurrentSong(songPath, a.LibraryPath)
}

// speakerResumeDelay and speakerResumeLimit bound the retries of a failed
// device resume, so a suspended device that needs a moment never turns into a
// failed song.
//
// speakerResumeDelay 与 speakerResumeLimit 限制设备恢复的重试间隔与次数，
// 需要一点时间才回来的挂起设备不会被当成播放失败。
const (
	speakerResumeDelay = 2 * time.Second
	speakerResumeLimit = 5
)

// deviceRecoverDelay and deviceRecoverLimit bound the reinitialization of an
// audio device that stays silent. A device that answers Resume but never pulls
// samples is rebuilt in the background with backoff, and a device that stays
// away past the limit only reports itself unavailable.
//
// deviceRecoverDelay 与 deviceRecoverLimit 限制无声音频设备重新初始化的间隔
// 与次数。Resume 返回成功却不再拉取采样的设备在后台按退避重建，
// 超过上限仍不可用时只提示设备不可用。
const (
	deviceRecoverDelay = 2 * time.Second
	deviceRecoverLimit = 5
)

// recoverAudioDevice reinitializes the audio device in the background when the
// playback position stops moving: the device accepted Resume but pulls no
// samples. A failure retries with exponential backoff up to thirty seconds and
// reports the device unavailable once, so a missing PulseAudio service is not
// hammered once per second. On success the current song is rebuilt on the
// fresh device; the song is never marked as broken.
//
// recoverAudioDevice 在播放位置不再前进时于后台重新初始化音频设备：
// 设备接受了 Resume 却不再拉取采样。失败按指数退避重试，上限 30 秒，
// 并只报告一次设备不可用，缺失的 PulseAudio 服务不会被每秒轰炸。
// 成功后在新设备上重建当前歌；绝不把歌曲标记为损坏。
func (a *App) recoverAudioDevice() {
	if time.Now().Before(a.deviceNextRecoverAt) {
		return
	}
	if !a.deviceRecovering.CompareAndSwap(false, true) {
		return
	}
	rate := a.sampleRate
	if rate == 0 {
		rate = 44100
	}
	l.Warnf("音频设备不推进，重新初始化\n\nAudio device is not pulling samples, reinitializing")
	goSafe("recover audio device", func() {
		err := speaker.ReInit(rate, rate.N(time.Second/30))
		a.enqueueAction(func() {
			a.deviceRecovering.Store(false)
			if err != nil {
				retries := a.deviceRecoverRetries.Add(1)
				delay := min(deviceRecoverDelay<<min(retries-1, 4), 30*time.Second)
				a.deviceNextRecoverAt = time.Now().Add(delay)
				l.Warnf("音频设备重新初始化失败，%s 后重试：%v\n\nAudio device reinitialization failed, retrying in %s: %v", delay, err, delay, err)
				if retries >= deviceRecoverLimit && !a.deviceRecoverNotified {
					a.deviceRecoverNotified = true
					a.sendErrorNotification(uiText("Audio device unavailable", "音频设备不可用"))
				}
				return
			}
			a.deviceRecoverRetries.Store(0)
			a.deviceRecoverNotified = false
			a.deviceNextRecoverAt = time.Time{}
			a.deviceLocked = true
			a.deviceRecovered = true
			a.reloadCurrentSong()
		})
	})
}

// suspendSpeaker parks the audio device while no sound plays. The ctrl keeps
// the paused state, so the stall watchdog still knows the player is paused.
//
// suspendSpeaker 在没有声音时挂起音频设备。ctrl 保留暂停状态，
// 停摆看门狗因此仍知道播放器处于暂停。
func (a *App) suspendSpeaker() {
	if !a.suspendedSpeaker.CompareAndSwap(false, true) {
		return
	}
	if err := speaker.Suspend(); err != nil {
		a.suspendedSpeaker.Store(false)
		l.Warnf("Could not suspend the audio device: %v\n\n暂停音频设备失败：%v", err, err)
	}
}

// resumeSpeaker brings a parked audio device back before a stream plays, so a
// song started while paused is not silent.
//
// resumeSpeaker 在播放前唤醒已挂起的音频设备，暂停中开始的歌不会无声。
func (a *App) resumeSpeaker() {
	if !a.suspendedSpeaker.CompareAndSwap(true, false) {
		return
	}
	if err := speaker.Resume(); err != nil {
		a.suspendedSpeaker.Store(true)
		l.Warnf("Could not resume the audio device: %v\n\n恢复音频设备失败：%v", err, err)
		a.scheduleSpeakerResume()
		return
	}
	a.resumeRetries.Store(0)
}

// scheduleSpeakerResume retries a failed device resume with a short pause. A
// device that stays away past the retry limit only reports itself unavailable:
// the queue keeps the song instead of treating it as a broken file.
//
// scheduleSpeakerResume 在短间隔后重试失败的设备恢复。超过重试上限仍不可用时
// 只提示设备不可用，队列保留这首歌，而不是把它当作坏文件跳过。
func (a *App) scheduleSpeakerResume() {
	if a.resumeRetries.Add(1) > speakerResumeLimit {
		a.resumeRetries.Store(0)
		a.enqueueAction(func() {
			a.sendErrorNotification(uiText("Audio device unavailable", "音频设备不可用"))
		})
		return
	}
	time.AfterFunc(speakerResumeDelay, func() {
		a.safeRun("resume audio device", a.resumeSpeaker)
	})
}

// playingSongPath returns the song the audio chain is actually streaming.
// Right after a seamless queue handoff it leads App.currentSongPath, which
// only catches up on the next UI tick.
//
// playingSongPath 返回音频链实际正在播放的歌曲路径。无缝换源刚发生时它领先于
// App.currentSongPath，后者要到下一个 UI tick 才同步。
func (a *App) playingSongPath() string {
	if a.player != nil && a.player.queue != nil {
		if hp, ok := a.player.queue.pathTry(); ok && hp != "" {
			return hp
		}
	}
	return a.currentSongPath
}

// sanitizePlayHistory cleans up the play history at startup:
// 1. Removes songs not in the playlist
// 2. Removes duplicate entries (keeps the newest)
// 3. Trims history from the oldest if it exceeds the limit
//
// sanitizePlayHistory 在启动时清理播放历史：
// 1. 删除不在播放列表中的歌曲
// 2. 删除重复项（保留最新的）
// 3. 如果超出限制，从最旧的开始删除
func sanitizePlayHistory(history []string, playlist []string) []string {
	if len(history) == 0 {
		return history
	}

	playlistSet := make(map[string]bool, len(playlist))
	for _, song := range playlist {
		playlistSet[song] = true
	}

	seen := make(map[string]bool)
	cleaned := make([]string, 0, len(history))
	for _, song := range slices.Backward(history) {
		if !playlistSet[song] {
			continue
		}
		if seen[song] {
			continue
		}
		seen[song] = true
		cleaned = append(cleaned, song)
	}

	for i, j := 0, len(cleaned)-1; i < j; i, j = i+1, j-1 {
		cleaned[i], cleaned[j] = cleaned[j], cleaned[i]
	}

	effectiveSize := GlobalConfig.App.MaxHistorySize
	if len(playlist) > 0 && len(playlist) < effectiveSize {
		effectiveSize = len(playlist)
	}
	if len(cleaned) > effectiveSize {
		cleaned = cleaned[len(cleaned)-effectiveSize:]
	}

	return cleaned
}

// NextSong switches to the next song.
//
// NextSong 切换到下一首歌曲。
func (a *App) NextSong() {
	a.enqueueAction(func() {
		if playerPage, ok := a.pages[0].(*PlayerPage); ok {
			playerPage.playNextSong()
		}
	})
}

// PreviousSong switches to the previous song.
//
// PreviousSong 切换到上一首歌曲。
func (a *App) PreviousSong() {
	a.enqueueAction(func() {
		if playerPage, ok := a.pages[0].(*PlayerPage); ok {
			playerPage.playPreviousSong()
		}
	})
}

// setPlayMode switches to the given playback mode, persisting the choice,
// rebuilding the playback chain and announcing the matching MPRIS state.
//
// setPlayMode 切换到给定播放模式，持久化该选择、重建播放链
// 并广播对应的 MPRIS 状态。
func (a *App) setPlayMode(mode int) {
	oldMode := a.playMode
	a.playMode = mode
	if oldMode != 2 && mode == 2 {
		a.switchedToRandom = true
	} else {
		a.switchedToRandom = false
	}
	SavePlayMode(mode)
	a.rebuildChainForPlaybackMode()
	if a.mprisServer != nil {
		a.mprisServer.updatePlayMode(mode)
	}
}

// SaveSettings saves the current volume and playback rate to the storage file.
//
// SaveSettings 将当前的音量和播放速度保存到存储文件。
func (a *App) SaveSettings() {
	if !GlobalConfig.App.RememberVolume && !GlobalConfig.App.RememberPlaybackRate {
		return
	}
	rememberVolume := GlobalConfig.App.RememberVolume
	rememberRate := GlobalConfig.App.RememberPlaybackRate
	linearVolume := a.linearVolume
	playbackRate := a.playbackRate
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data to save settings: %v\n\n无法加载存储数据以保存设置: %v", err, err)
		}
		if rememberVolume {
			roundedVolume := math.Round(linearVolume*100) / 100
			storageData.Volume = &roundedVolume
		}
		if rememberRate {
			roundedPlaybackRate := math.Round(playbackRate*100) / 100
			storageData.PlaybackRate = &roundedPlaybackRate
		}
		return saveStorageData(storageData)
	})
}

// Run starts the application's main event loop.
//
// Run 启动应用程序的主事件循环。
func (a *App) Run() error {
	defer a.requestQuit()
	if a.actions == nil {
		a.actions = newActionPump()
	}

	// Screen is now cleared and cursor is handled in main
	// 屏幕清理和光标处理现在在 main 函数中进行

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	keyCh := make(chan rune)
	goSafe("read keys", func() {
		// This goroutine reads runes and sends them to a channel,
		// decoupling raw input reading from the logic of parsing escape sequences.
		//
		// 这个goroutine读取rune并将其发送到一个通道，
		// 将原始输入读取与解析转义序列的逻辑解耦。
		keys := make(chan rune)
		goSafe("read stdin", func() {
			reader := bufio.NewReader(os.Stdin)
			for {
				r, _, err := reader.ReadRune()
				if err != nil {
					close(keys)
					return
				}
				keys <- r
			}
		})

		for {
			r, ok := <-keys
			if !ok {
				return
			}

			// If it's not an escape character, process it directly.
			// 如果不是转义字符，直接处理。
			if r != '\x1b' {
				switch r {
				case '\r', '\n':
					keyCh <- KeyEnter
				case 8, 127:
					keyCh <- KeyBackspace
				default:
					keyCh <- r
				}
				continue
			}

			// It's an escape character. Use a timeout to check for more characters.
			// 是一个转义字符。使用超时来检查是否还有更多字符。
			select {
			case nextRune, ok := <-keys:
				if !ok {
					keyCh <- r
					return
				}
				if nextRune == '[' {
					consumeCSISequence(keys, keyCh)
				} else {
					// It's an Alt+key sequence. Set the high bit to encode the Alt modifier.
					// 这是Alt+键序列。设置高位来编码Alt修饰符。
					if nextRune > 0 && nextRune < 0x80 {
						keyCh <- nextRune | 0x80
					} else {
						keyCh <- nextRune
					}
				}
			case <-time.After(25 * time.Millisecond):
				// Standalone ESC press.
				// 单独的ESC键按下。
				keyCh <- r
			}
		}
	})

	ticker := time.NewTicker(time.Second / 2)
	defer ticker.Stop()

	a.pollTimer = time.NewTimer(time.Hour)
	defer a.pollTimer.Stop()
	a.resetPollTimer()

	fmt.Print("\x1b[2J\x1b[3J\x1b[H")
	a.guardPage("page init", a.pages[a.currentPageIndex].Init)
	a.viewPage(a.pages[a.currentPageIndex])

	for {
		currentPage := a.pages[a.currentPageIndex]
		select {
		case <-a.actions.notify:
			for {
				action, ok := a.actions.pop()
				if !ok {
					break
				}
				a.runAction(action)
			}

		case key := <-keyCh:
			if a.overlayOpen() {
				if a.handleOverlayKey(key) {
					if a.switchedToRandom {
						a.recordCurrentSongToHistory()
					}
					return nil
				}
				continue
			}
			if IsKey(key, GlobalConfig.Keymap.Global.Quit) {
				if tryPageBack(currentPage) {
					a.viewPage(currentPage)
				} else if wantsQuitConfirm(currentPage) {
					a.confirmQuitOpen = true
					a.guardPage("quit prompt", a.drawQuitPrompt)
				} else {
					if a.switchedToRandom {
						a.recordCurrentSongToHistory()
					}
					return nil
				}
			} else if forceLeaveSearch(currentPage, key) {
				a.viewPage(currentPage)
			} else if isActivelySearching(currentPage) && !allowsSearchPageCycle(currentPage, key) {
				// In search mode, pass all keys to the page's handler first.
				// 在搜索模式下，优先将所有按键传递给页面的处理器。
				_, needsRedraw, err := a.pageKey(currentPage, key)
				if err != nil {
					return nil
				}
				if needsRedraw {
					a.viewPage(currentPage)
				}
			} else if IsKey(key, GlobalConfig.Keymap.Global.ShowHelp) {
				a.helpOpen = true
				a.drawHelpPage()
			} else if isEditModeActive(currentPage) {
				if media, ok := currentPage.(*Media); ok && media.pageKeyLeavesMode(key) {
					media.cancelForPageSwitch()
					target := pageIndexForKey(key)
					if target < 0 {
						target = (a.currentPageIndex + 1) % len(a.pages)
					}
					if target == a.currentPageIndex {
						a.viewPage(currentPage)
					} else {
						a.switchToPage(target)
					}
				} else {
					_, needsRedraw, err := a.pageKey(currentPage, key)
					if err != nil {
						return nil
					}
					if needsRedraw {
						a.viewPage(currentPage)
					}
				}
			} else if IsKey(key, GlobalConfig.Keymap.Global.CyclePages) {
				a.switchToPage((a.currentPageIndex + 1) % len(a.pages))
			} else if target := pageIndexForKey(key); target >= 0 {
				a.switchToPage(target)
			} else {
				_, needsRedraw, err := a.pageKey(currentPage, key)
				if err != nil {
					return nil
				}
				if needsRedraw {
					a.viewPage(currentPage)
				}
			}

		case sig := <-sigCh:
			if sig == syscall.SIGINT || sig == syscall.SIGHUP || sig == syscall.SIGTERM {
				if a.switchedToRandom {
					a.recordCurrentSongToHistory()
				}
				return nil
			}
			a.beginFrame()
			if !a.helpOpen {
				if err := a.pageSignal(currentPage, sig); err != nil {
					a.endFrame()
					return err
				}
			}
			a.redrawOverlay()
			a.endFrame()

		case <-a.quitChan:
			if a.switchedToRandom {
				a.recordCurrentSongToHistory()
			}
			return nil

		case <-a.pollTimer.C:
			a.beginFrame()
			a.pollMedia()
			a.redrawOverlay()
			a.endFrame()
			a.resetPollTimer()

		case <-ticker.C:
			if a.logRedrawPending.Swap(false) {
				a.refreshCurrentView()
			}
			a.beginFrame()
			a.safeRun("playback tick", a.tickPlayback)
			if !a.helpOpen {
				a.tickPage(currentPage)
			}
			a.redrawOverlay()
			a.endFrame()
		}
	}
}

// isActivelySearching checks if the user is currently typing in a search prompt.
//
// isActivelySearching 检查用户当前是否正在输入搜索提示。
// forceLeaveSearch closes the online search page on its force keys and
// reports whether the key is done: ctrl+c closes the page, while tab closes
// it and falls through to the page cycle, so no search state outlives a
// forced exit.
//
// forceLeaveSearch 在强制键上关闭在线搜索屏并报告该键是否处理完：
// ctrl+c 关闭搜索屏，tab 关闭搜索屏后放行切页，强制退出不留搜索状态。
func forceLeaveSearch(page Page, key rune) bool {
	media, ok := page.(*Media)
	if !ok || media.view != onlineViewSearch {
		return false
	}
	if !IsKey(key, Key{"ctrl+c"}) && !IsKey(key, GlobalConfig.Keymap.Global.CyclePages) {
		return false
	}
	media.closeSearchPage()
	return IsKey(key, Key{"ctrl+c"})
}

// isActivelySearching reports whether the page has a search input open.
//
// isActivelySearching 报告页面是否开着搜索输入。
func isActivelySearching(page Page) bool {
	if media, ok := page.(*Media); ok {
		return media.searchMode != searchNone
	}
	if pl, ok := page.(*PlayList); ok {
		return pl.isSearching
	}
	return false
}

// isEditModeActive reports whether the media page is inside the playlist edit
// mode or the tree picker. Both hand every ordinary key to the mode handler,
// while one page switch key press cancels the mode and then switches pages.
//
// isEditModeActive 报告媒体库页是否在歌单编辑模式或树选择器内。
// 这两种状态把普通按键交给模式处理器，按切页键则先取消模式再切页。
func isEditModeActive(page Page) bool {
	media, ok := page.(*Media)
	return ok && (media.editMode || media.pickMode)
}

// allowsSearchPageCycle reports whether the page-cycle key may pass through
// while a page's search input is active. The media search input lets tab
// switch pages; other inputs keep the key away from the query text.
//
// allowsSearchPageCycle 报告页面循环键在搜索输入激活时是否放行。
// 媒体库搜索输入允许 tab 切页，其他输入框不把该键当作查询内容。
func allowsSearchPageCycle(page Page, key rune) bool {
	if !IsKey(key, GlobalConfig.Keymap.Global.CyclePages) {
		return false
	}
	_, ok := page.(*Media)
	return ok
}

// tryPageBack performs one outward step on the given page: leave the search
// input, clear the search results or step out of a directory. It reports
// whether the page still had somewhere to go; when false the quit flow runs.
//
// tryPageBack 在给定页面上执行一步向外操作：退出搜索输入、清除搜索结果或退出一层目录。
// 返回值表示页面是否还有可后退的空间；为 false 时转而执行退出流程。
func tryPageBack(page Page) bool {
	switch p := page.(type) {
	case *PlayList:
		return p.escapeBack()
	case *Media:
		return p.escapeBack()
	}
	return false
}

// version is the release version, kept in sync with the GitHub release tag.
//
// version 是发布版本号，与 GitHub release tag 保持一致。
const version = "v0.1.3"

func main() {
	defer stopStorageWriter()
	defer cleanupTempCoverFiles()
	defer flushStorageWrites()

	if len(os.Args) >= 2 {
		arg := os.Args[1]
		if arg == "--version" || arg == "-v" || arg == "-V" {
			fmt.Printf("bm-online %s\n", version)
			return
		}
		if arg == "help" || arg == "-h" || arg == "-help" || arg == "--help" {
			displayHelp()
			return
		}

		info, err := os.Stat(arg)
		if err != nil {
			l.Fatalf("Unable to access path: %v\n\n无法访问路径: %v", err, err)
		}
		if !info.IsDir() {
			if !isAudioFile(arg) {
				l.Fatalf("Unsupported audio file: %s (supported: FLAC, MP3, WAV, OGG)\n\n不支持的音频文件: %s（支持: FLAC, MP3, WAV, OGG）", arg, arg)
			}
			songPath, err := filepath.Abs(arg)
			if err != nil {
				l.Fatalf("Unable to get absolute path: %v\n\n无法获取绝对路径: %v", err, err)
			}
			dirPath, err := validateSongInput(songPath)
			if err != nil {
				l.Fatalf("%v", err)
			}

			fmt.Print("\x1b[?1049h\x1b[?25l")
			defer fmt.Print("\x1b[2J\x1b[?1049l\x1b[?25h")

			oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
			if err != nil {
				l.Fatalf("failed to set raw mode: %v\n\n设置原始模式失败: %v", err, err)
			}
			defer term.Restore(int(os.Stdin.Fd()), oldState)

			if err := runApplication(dirPath, songPath); err != nil {
				l.Fatalf("%v", err)
			}
			return
		}
	}

	dirPath, err := validateInputsAndConfig()
	if err != nil {
		l.Fatalf("%v", err)
	}

	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer fmt.Print("\x1b[2J\x1b[?1049l\x1b[?25h")

	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		l.Fatalf("failed to set raw mode: %v\n\n设置原始模式失败: %v", err, err)
	}
	defer term.Restore(int(os.Stdin.Fd()), oldState)

	if err := runApplication(dirPath, ""); err != nil {
		l.Fatalf("%v", err)
	}
}

// validateConfig loads the configuration file and checks the option
// constraints that every session shares.
//
// validateConfig 加载配置文件并检查所有会话共有的选项约束。
func validateConfig() error {
	if err := LoadConfig(); err != nil {
		return fmt.Errorf("Failed to load config: %v\n\n加载配置失败: %v", err, err)
	}

	return nil
}

// isInsideDir reports whether file lives under dir once symlinks are resolved,
// falling back to a lexical comparison when a path cannot be resolved.
//
// isInsideDir 判断 file 是否位于 dir 之下，解析符号链接后比较；
// 路径无法解析时回退为词法比较。
func isInsideDir(dir, file string) (bool, error) {
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolvedDir = filepath.Clean(dir)
	}
	resolvedFile, err := filepath.EvalSymlinks(file)
	if err != nil {
		resolvedFile = filepath.Clean(file)
	}
	rel, err := filepath.Rel(resolvedDir, resolvedFile)
	if err != nil {
		return false, err
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

// validateSongInput validates a song argument and resolves the remembered
// music library the song must belong to. It errors when no music folder has
// been set up yet, when the folder is unreachable, when the song is outside
// the folder, or when the song cannot be decoded.
//
// validateSongInput 校验歌曲参数并解析其必须归属的记忆音乐库。
// 尚未设置过歌曲文件夹、文件夹不可访问、歌曲不在文件夹内或歌曲无法解码时返回错误。
func validateSongInput(songPath string) (string, error) {
	if err := validateConfig(); err != nil {
		return "", err
	}

	storageData, err := loadStorageData()
	if err != nil {
		return "", fmt.Errorf("Error loading storage data: %v\n\n加载存储数据时出错: %v", err, err)
	}
	if storageData.LibraryPath == "" {
		return "", fmt.Errorf("No music folder has been set up yet.\nPlease set `session_memory` to at least 1 in the config file and run `%s <music_directory>` once first.\n\n尚未设置过歌曲文件夹。\n请先在配置文件中将 `session_memory` 设为 1 以上，并运行一次 `%s <音乐目录>`。", os.Args[0], os.Args[0])
	}

	dirPath := storageData.LibraryPath
	info, err := os.Stat(dirPath)
	if err != nil {
		return "", fmt.Errorf("Unable to access the saved music folder: %s\n\n无法访问已保存的歌曲文件夹: %s", dirPath, dirPath)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("The saved music folder is not a directory: %s\n\n已保存的歌曲文件夹不是目录: %s", dirPath, dirPath)
	}

	inside, err := isInsideDir(dirPath, songPath)
	if err != nil {
		return "", fmt.Errorf("Unable to compare paths: %v\n\n无法比较路径: %v", err, err)
	}
	if !inside {
		return "", fmt.Errorf("The song is not inside your music folder (%s):\n%s\n\n这首歌不在你的歌曲文件夹内（%s）:\n%s", dirPath, songPath, dirPath, songPath)
	}

	dec, _, err := decodeAudioFile(songPath)
	if err != nil {
		return "", fmt.Errorf("Failed to decode audio: %v\n\n解码音频失败: %v", err, err)
	}
	dec.Close()

	return dirPath, nil
}

// validateInputsAndConfig resolves the music library directory for a normal
// session, loading the configuration and remembering the path when asked to.
// A remembered directory that vanished is cleared and replaced by the
// interactive selection.
//
// validateInputsAndConfig 为常规会话解析音乐库目录，加载配置并在需要时记住
// 该路径。记住的目录消失后会被清除，改走交互式选择。
func validateInputsAndConfig() (string, error) {
	if err := validateConfig(); err != nil {
		return "", err
	}

	var dirPath string
	fromArg := len(os.Args) >= 2
	if fromArg {
		dirPath = os.Args[1]
	}

	if dirPath == "" && GlobalConfig.App.SessionMemory >= 1 {
		storageData, err := loadStorageData()
		if err != nil {
			return "", fmt.Errorf("Error loading storage data: %v\n\n加载存储数据时出错: %v", err, err)
		}
		dirPath = storageData.LibraryPath
	}

	if dirPath != "" {
		info, err := os.Stat(dirPath)
		switch {
		case err != nil && fromArg:
			return "", fmt.Errorf("Unable to access path: %v\n\n无法访问路径: %v", err, err)
		case err != nil:
			l.Warnf(uiText("The saved music library folder %s is gone, clearing the record", "已保存的音乐库目录 %s 已不存在，清除该记录"), dirPath)
			SaveLibraryPath("")
			dirPath = ""
		case !info.IsDir() && fromArg:
			return "", fmt.Errorf("Input path must be a directory, not a file\n\n输入路径必须是目录，而不是文件")
		case !info.IsDir():
			l.Warnf(uiText("The saved music library path %s is no longer a directory, clearing the record", "已保存的音乐库路径 %s 不再是目录，清除该记录"), dirPath)
			SaveLibraryPath("")
			dirPath = ""
		}
	}

	if dirPath == "" {
		picked, err := promptLibraryDir()
		if err != nil {
			return "", err
		}
		dirPath = picked
	}

	if GlobalConfig.App.SessionMemory >= 1 {
		absPath, err := filepath.Abs(dirPath)
		if err != nil {
			l.Warnf("Unable to get absolute path: %v\n\n警告: 无法获取绝对路径: %v", err, err)
		} else {
			SaveLibraryPath(absPath)
		}
	}

	return dirPath, nil
}

// libraryDirCandidates lists the existing directories offered as quick
// choices: the music folders of the user and the working directory.
//
// libraryDirCandidates 列出可快捷选择的已存在目录：用户的音乐目录与工作目录。
func libraryDirCandidates() []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 3)
	add := func(dir string) {
		if dir == "" || seen[dir] || !dirExists(dir) {
			return
		}
		seen[dir] = true
		out = append(out, dir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(home, "Music"))
		add(filepath.Join(home, "音乐"))
	}
	if cwd, err := os.Getwd(); err == nil {
		add(cwd)
	}
	return out
}

// expandUserHome replaces a leading ~/ in a path with the user home directory.
//
// expandUserHome 把路径开头的 ~/ 替换为用户主目录。
func expandUserHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

// promptLibraryDir interactively resolves the music library directory. It
// lists the detected candidate directories with numbers and accepts either a
// number or a directory path. A missing or invalid input repeats the prompt.
//
// promptLibraryDir 交互式解析音乐库目录。它列出检测到的候选目录并编号，
// 输入编号或目录路径均可。输入无效时重复提示。
func promptLibraryDir() (string, error) {
	candidates := libraryDirCandidates()
	l.Prompt(uiText("Select the music library folder. Enter a number or a directory path", "选择音乐库目录。输入编号或目录路径"))
	for i, dir := range candidates {
		fmt.Printf("  %d. %s\n", i+1, dir)
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		l.Input(uiText("music library > ", "音乐库 > "))
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", errors.New(uiText("No music library directory received", "未收到音乐库目录输入"))
		}
		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}
		if num, convErr := strconv.Atoi(input); convErr == nil && num >= 1 && num <= len(candidates) {
			input = candidates[num-1]
		}
		path := expandUserHome(input)
		info, statErr := os.Stat(path)
		if statErr != nil {
			l.Warnf(uiText("Cannot access the directory %s", "无法访问目录 %s"), path)
			continue
		}
		if !info.IsDir() {
			l.Warnf(uiText("%s is not a directory", "%s 不是目录"), path)
			continue
		}
		if abs, absErr := filepath.Abs(path); absErr == nil {
			return abs, nil
		}
		return path, nil
	}
}

// runApplication runs the full player for the given music library. When
// songPath is not empty, the song is added to the playlist and played right
// away with the repeat-one mode selected.
//
// runApplication 为给定音乐库运行完整播放器。songPath 非空时，
// 该歌曲会被加入播放列表并立即播放，同时切换到单曲循环模式。
func runApplication(dirPath string, songPath string) error {
	flushStorageWrites()
	storageData, err := loadStorageData()
	if err != nil {
		return fmt.Errorf("Error loading storage data: %v\n\n加载存储数据时出错: %v", err, err)
	}

	offlineCh := make(chan bool, 1)
	goSafe("probe network", func() {
		offlineCh <- offlineNow()
	})

	cellW, cellH, _ := getCellSize()
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 10, 20
	}

	sampleRate := beep.SampleRate(44100)
	speaker.Init(sampleRate, sampleRate.N(time.Second/30))

	playlist, err := LoadPlaylist(dirPath)
	if err != nil {
		l.Warnf("Could not load playlist: %v\n\n警告: 无法加载播放列表: %v", err, err)
		playlist = make([]string, 0)
	}
	LoadSongSources(dirPath)

	if songPath != "" && !slices.Contains(playlist, songPath) {
		playlist = append(playlist, songPath)
		SavePlaylist(playlist, dirPath)
	}

	playHistory, err := LoadPlayHistory(dirPath)
	if err != nil {
		l.Warnf("Could not load play history: %v\n\n警告: 无法加载播放历史: %v", err, err)
		playHistory = make([]string, 0)
	}

	playHistory = sanitizePlayHistory(playHistory, playlist)
	SavePlayHistory(playHistory, dirPath)

	app := &App{
		player:              nil,
		mprisServer:         nil,
		currentPageIndex:    0,
		Playlist:            playlist,
		LibraryPath:         dirPath,
		playMode:            resolvePlayMode(GlobalConfig.App.DefaultPlayMode),
		volume:              0,
		linearVolume:        1.0,
		playbackRate:        1.0,
		actions:             newActionPump(),
		sampleRate:          sampleRate,
		playHistory:         playHistory,
		historyIndex:        len(playHistory) - 1,
		isNavigatingHistory: false,
		corruptedFiles:      make(map[string]bool),
		coverCards:          make(map[coverCardKey]coverCard),
		coverPending:        make(map[coverCardKey]bool),
		coverSem:            make(chan struct{}, 4),
		switchedToRandom:    false,
		quitChan:            make(chan struct{}),
		netHint:             make(chan bool, 8),
		netGoOnline:         make(chan struct{}, 1),
	}
	app.notificationsEnabled.Store(GlobalConfig.App.EnableNotifications)
	setNotifyEnabled(GlobalConfig.App.EnableNotifications)
	app.setPlaylist(playlist)
	app.offlineMode = <-offlineCh
	app.offlineModeBg.Store(app.offlineMode)
	if app.offlineMode {
		l.Warn("NetEase unreachable at startup, running as the offline-only player\n\n启动时网易云不可达，按纯离线播放器运行")
		app.beginOfflineAtStartup()
	} else {
		ClearOfflineArchive()
	}
	ncm.SetRequestObserver(app.reportRequestOutcome)
	streamHTTPClient.Transport = reportingTransport{base: streamHTTPClient.Transport, report: app.reportRequestOutcome}
	goSafe("connectivity watcher", app.watchConnectivity)
	goSafe("link watcher", app.watchLinkTriggers)

	// Repaint the current page after every log write so wrapped log text never
	// lingers over the interface.
	//
	// 每次日志写入后重绘当前页面，避免换行的残留文字压在界面上。
	l.SetAfterWrite(func() {
		if app.actions.pending() > 0 {
			app.logRedrawPending.Store(true)
			return
		}
		app.enqueueAction(app.refreshCurrentView)
	})
	defer l.SetAfterWrite(nil)
	inMultiplexer := inTerminalMultiplexer()
	app.forcedTextMode = inMultiplexer
	app.diffRender = inMultiplexer

	if GlobalConfig.App.DefaultPage == 3 {
		savedPage, err := LoadPage()
		if err != nil {
			l.Warnf("Could not load saved page: %v\n\n无法加载已保存的页面: %v", err, err)
			app.currentPageIndex = 0
		} else {
			if savedPage >= 3 {
				savedPage = 2
			}
			app.currentPageIndex = savedPage
		}
	} else {
		app.currentPageIndex = GlobalConfig.App.DefaultPage
	}

	if GlobalConfig.App.RememberVolume && storageData.Volume != nil {
		app.linearVolume = *storageData.Volume
		if app.linearVolume == 0 {
			app.volume = -10
		} else {
			app.volume = math.Log2(app.linearVolume)
		}
	}

	if GlobalConfig.App.RememberPlaybackRate && storageData.PlaybackRate != nil {
		app.playbackRate = *storageData.PlaybackRate
	}

	// Load saved play mode
	// If default play mode is 3 (memory), use saved play mode
	savedPlayMode, err := LoadPlayMode()
	if err != nil {
		l.Warnf("Could not load saved play mode: %v\n\n无法加载已保存的播放模式: %v", err, err)
	} else if GlobalConfig.App.DefaultPlayMode == 3 {
		app.playMode = savedPlayMode
	}

	if songPath != "" {
		app.setPlayMode(0)
	}

	initialLayout := resolveInitialLayout()

	playerPage := NewPlayerPage(app, "", cellW, cellH, initialLayout)
	playListPage := NewPlayList(app)
	app.ncmClient = ncm.NewClient()
	app.onlineIndex = newOnlineIndex()
	app.onlineIndex.loadUserAndList()
	app.onlinePending = make(map[string]time.Time)
	app.onlineAttempts = make(map[string]int)
	app.covers = newCoverScheduler(app)
	app.prefetchPlaylistCovers()
	app.warmer = newStreamWarmer(app)
	mediaPage := NewMedia(app)
	app.mediaPage = mediaPage
	app.pages = []Page{playerPage, playListPage, mediaPage}
	app.installOnlinePathHooks()
	flushStorageWrites()
	goSafe("startup cache maintenance", app.startupCacheMaintenance)

	if app.currentPageIndex < 0 || app.currentPageIndex >= len(app.pages) {
		app.currentPageIndex = 0
	}

	goSafe("load online index", func() {
		app.onlineIndex.loadTracks()
		app.enqueueAction(func() {
			app.migrateLegacyOnlinePaths()
			app.prefetchPlaylistCovers()
			if app.mediaPage != nil {
				app.mediaPage.rebuildRoot()
			}
			goSafe("daily cover cache", app.cacheDailyCovers)
			goSafe("daily feeds", app.refreshDailyFeeds)
			app.restoreStartupPlayback(songPath, dirPath)
			app.requestRedraw()
		})
	})

	// The interface owns the terminal from here on: log lines go to the file
	// only, and user-facing messages use desktop notifications.
	//
	// 从这里起界面独占终端：日志只写文件，用户可见的信息走系统通知。
	l.MuteScreen()
	runErr := app.Run()
	app.stopWorkers()
	return runErr
}

// restoreStartupPlayback starts the song that was playing at the last exit
// once the online index holds its tracks, so a placeholder path resolves. A
// song the user already started before the index landed wins.
//
// restoreStartupPlayback 在在线索引持有曲目后播放上次退出时的歌曲，
// 占位路径因此能解析。索引加载完成前用户已经开播的歌优先。
func (a *App) restoreStartupPlayback(songPath, dirPath string) {
	if a.player != nil || a.currentSongPath != "" {
		return
	}
	if songPath != "" {
		a.PlaySongWithSwitchAndRender(songPath, true, false)
		return
	}
	if GlobalConfig.App.SessionMemory < 3 || a.offlineMode {
		return
	}
	currentSong, err := LoadCurrentSong(dirPath)
	if err != nil {
		l.Warnf("Could not load current song: %v\n\n无法加载当前歌曲: %v", err, err)
	}
	var songToPlay string
	if currentSong != "" {
		if got, ok := a.resolveLegacyCachePath(currentSong); ok {
			songToPlay = got
		}
	} else if len(a.playHistory) > 0 {
		songToPlay = a.playHistory[len(a.playHistory)-1]
	}
	if songToPlay == "" {
		return
	}
	if !songExistsInPlaylist(songToPlay, a.Playlist) {
		l.Warnf("Last played song not found in playlist: %s\n\n上次播放的歌曲未在播放列表中找到: %s", songToPlay, songToPlay)
		a.setCurrentSong("")
		if playerPage, ok := a.pages[0].(*PlayerPage); ok {
			playerPage.UpdateSong("")
		}
		return
	}
	switchToPlayer := a.currentPageIndex == 0
	a.PlaySongWithSwitchAndRender(songToPlay, switchToPlayer, false)
}

// MarkFileAsCorrupted marks a file as corrupted. Online placeholder paths
// count their failed stream attempts instead; after two failures the advance
// stops retrying the path.
//
// MarkFileAsCorrupted 标记文件为已损坏。在线占位路径改为累计串流失败次数；
// 连续两次失败后推进流程不再重试该路径。
func (a *App) MarkFileAsCorrupted(filePath string) {
	if _, ok := a.onlineSongFor(filePath); ok {
		a.markOnlineFailure(filePath)
		return
	}
	a.corruptedFiles[filePath] = true
	if a.corruptedAt == nil {
		a.corruptedAt = make(map[string]time.Time)
	}
	a.corruptedAt[filePath] = time.Now()
}

// IsFileCorrupted checks if a file is marked as corrupted. A mark that came
// from repeated online failures expires after fetchRetryAfter and clears its
// attempt count, so a rate limited burst recovers on its own.
//
// IsFileCorrupted 检查一个文件是否被标记为已损坏。在线连败留下的标记在
// fetchRetryAfter 后过期并清空失败计数，被限流的一阵请求能自行恢复。
func (a *App) IsFileCorrupted(filePath string) bool {
	if at, ok := a.corruptedAt[filePath]; ok && time.Since(at) > fetchRetryAfter {
		delete(a.corruptedAt, filePath)
		delete(a.corruptedFiles, filePath)
		delete(a.onlineAttempts, filePath)
		return false
	}
	return a.corruptedFiles[filePath]
}

func displayHelp() {
	const (
		reset   = "\033[0m"
		bold    = "\033[1m"
		cyan    = "\033[36m"
		green   = "\033[32m"
		yellow  = "\033[33m"
		magenta = "\033[35m"
	)

	fmt.Println()
	fmt.Println(bold + "BM-online Terminal Music Player" + reset)
	fmt.Println()
	fmt.Println(bold + "USAGE:" + reset)
	fmt.Println("  " + cyan + "bm-online" + reset + " [COMMANDS]")
	fmt.Println()
	fmt.Println(bold + "COMMANDS:" + reset)
	fmt.Println("  " + green + "bm-online" + reset + "                       Start player with interactive library selection")
	fmt.Println("  " + green + "bm-online <directory>" + reset + "           Start player with specified music library")
	fmt.Println("  " + green + "bm-online <audio-file>" + reset + "          Add a song from the music folder to the playlist and play it")
	fmt.Println("  " + green + "bm-online help, -h, -help, --help" + reset + " Show this help message")
	fmt.Println("  " + green + "bm-online --version, -v, -V" + reset + "     Show version")
	fmt.Println()
	fmt.Println(bold + "SUPPORTED FORMATS:" + reset)
	fmt.Println("  " + yellow + "FLAC, MP3, WAV, OGG" + reset)
	fmt.Println()
	fmt.Println(bold + "CONFIGURATION:" + reset)
	fmt.Println("  Configuration file: " + cyan + "~/.config/BM-online/config.toml" + reset)
	fmt.Println()
}
