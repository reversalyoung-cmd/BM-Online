package main

import (
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// offlineProbeURLs are the root paths the connectivity probe requests. The
// first root is the NetEase one and decides the session mode: without an
// answer from it the online features cannot work, so the session runs as the
// offline-only player. The Baidu and Google roots only refine the diagnosis
// in the log, so a broken route to the NetEase service and a dead link tell
// apart. Proxy virtual interfaces never take part in the judgment.
//
// offlineProbeURLs 是连通性探测请求的根路径。第一个是网易云的根路径，
// 它决定会话模式：不应答时在线功能无法工作，会话按纯离线播放器运行。
// 百度与谷歌的根路径只细化日志里的故障定位，区分到网易云的路由故障与
// 链路中断。代理的虚拟接口从不参与判定。
var offlineProbeURLs = []string{
	"https://music.163.com/",
	"https://www.baidu.com/",
	"https://www.google.com/",
}

// offlineProbeTimeout bounds how long one probe request may wait.
//
// offlineProbeTimeout 限制一次探测请求的等待时间。
const offlineProbeTimeout = 3 * time.Second

// offlineReprobeInterval is how often the offline session re-probes for a
// recovery.
//
// offlineReprobeInterval 是离线会话为寻找恢复而复探的间隔。
const offlineReprobeInterval = 60 * time.Second

// offlineConfirmProbes is how many failed probes in a row turn the session
// offline. One failure only logs and retries, so a single blip never ends the
// playback.
//
// offlineConfirmProbes 是连续多少次探测失败才把会话转离线。
// 单次失败只记日志并复探，一次短暂抖动不会结束播放。
const offlineConfirmProbes = 2

// offlineRetryDelay is the pause between two probes of one confirmation round,
// long enough for a WiFi roam to finish associating.
//
// offlineRetryDelay 是一轮确认中两次探测之间的停顿，足够 WiFi 漫游完成关联。
const offlineRetryDelay = 1500 * time.Millisecond

// networkLinkPoll is how often the session re-reads the interface table for a
// link change. A lost link only nudges a probe round, so a switched-off WLAN
// shows once the probes agree.
//
// networkLinkPoll 是会话重读接口表找链路变化的间隔。链路丢失只催一轮探测，
// 关闭 WLAN 在探测一致后才显形。
const networkLinkPoll = 1 * time.Second

// sysClassNet is the sysfs directory that holds one subdirectory per network
// interface. It is a variable so a test can point it at a fixture tree.
//
// sysClassNet 是每个网络接口一个子目录的 sysfs 目录。做成变量，
// 测试可以指向一棵夹具树。
var sysClassNet = "/sys/class/net"

// probeReachability requests every root once over the same route the
// application requests take, proxies included, and reports whether the first
// root answered and whether any root answered. A request counts as answered
// when the transport delivers an HTTP response, whatever its status. Only a
// transport failure counts as unreachable.
//
// probeReachability 给每个根路径发一次请求，走与程序请求相同的路由，
// 代理在内。报告第一个根路径是否应答、任一根路径是否应答。
// 传输层拿到 HTTP 响应即算应答，不论状态码。只有传输层失败算不可达。
func probeReachability(urls []string, timeout time.Duration) (first, anyAnswer bool) {
	answers := make([]bool, len(urls))
	client := &http.Client{Timeout: timeout}
	var wg sync.WaitGroup
	for i, rawURL := range urls {
		wg.Go(func() {
			safeRun("reachability probe", func() {
				resp, err := client.Get(rawURL)
				if err != nil {
					return
				}
				resp.Body.Close()
				answers[i] = true
			})
		})
	}
	wg.Wait()
	for i, answered := range answers {
		if answered {
			anyAnswer = true
			if i == 0 {
				first = true
			}
		}
	}
	return first, anyAnswer
}

// offlineNow reports whether the session starts without the NetEase service.
//
// offlineNow 报告会话启动时是否没有网易云服务。
func offlineNow() bool {
	netease, _ := probeReachability(offlineProbeURLs, offlineProbeTimeout)
	return !netease
}

// hasNetworkLink reports whether any non-loopback interface is up with an
// address. The check answers from the interface table alone, so it is instant
// and watchable. Proxy tools keep virtual interfaces up whatever the real
// link does, so this answer never decides the session mode on its own.
//
// hasNetworkLink 报告是否有非回环接口带地址处于 Up。检查只看接口表，
// 判断瞬时且可监听。代理软件的虚拟接口不论真实链路如何都保持 Up，
// 因此这个回答从不判定会话模式。
func hasNetworkLink() bool {
	ifaces, err := net.Interfaces()
	if err != nil {
		return true
	}
	for _, it := range ifaces {
		if it.Flags&net.FlagLoopback != 0 || it.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := it.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ip, ok := addr.(*net.IPNet); ok && ip.IP.IsGlobalUnicast() {
				return true
			}
		}
	}
	return false
}

// hasPhysicalLink reports whether any physical interface holds an active link.
// The answer comes from the operstate of the interfaces that sit on a real
// device, so a virtual interface such as a VPN or a docker bridge never hides
// a switched-off WLAN. A WiFi roam keeps the carrier down for well under a
// second, so the answer only joins the log line of a probe round and never
// ends the session on its own. An environment without such interfaces falls
// back to the plain interface check.
//
// hasPhysicalLink 报告是否有物理接口处于活动链路。答案来自挂在真实设备上的
// 接口的 operstate，VPN、docker 桥这类虚拟接口因此藏不住关闭的 WLAN。
// WiFi 漫游的载波中断不到 1 秒，因此该回答只进探测轮的日志行，从不单独
// 结束会话。没有这类接口的环境退回普通接口检查。
func hasPhysicalLink() bool {
	entries, err := os.ReadDir(sysClassNet)
	if err != nil {
		return hasNetworkLink()
	}
	seen := false
	for _, entry := range entries {
		iface := entry.Name()
		if _, err := os.Stat(filepath.Join(sysClassNet, iface, "device")); err != nil {
			continue
		}
		seen = true
		state, err := os.ReadFile(filepath.Join(sysClassNet, iface, "operstate"))
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(state)) == "up" {
			return true
		}
	}
	if !seen {
		return hasNetworkLink()
	}
	return false
}

// reportRequestOutcome feeds one reachability hint into the connectivity
// watcher: true when something saw the network work and false when something
// saw it fail. Hints beyond the channel capacity drop; the watcher probes the
// current state anyway.
//
// reportRequestOutcome 向连通性观察者投一条可达性提示：有东西看到网络可用时
// 为 true，看到失败时为 false。超出通道容量的提示丢弃，观察者反正会探测当前状态。
func (a *App) reportRequestOutcome(ok bool) {
	select {
	case a.netHint <- ok:
	default:
	}
}

// reportingTransport wraps a round tripper and reports every request outcome
// to the connectivity watcher, so the real traffic corrects the session mode.
//
// reportingTransport 包装传输层，把每个请求结果报给连通性观察者，
// 让真实流量修正会话模式。
type reportingTransport struct {
	base   http.RoundTripper
	report func(ok bool)
}

// RoundTrip runs the wrapped transport and reports the outcome.
//
// RoundTrip 执行被包装的传输并上报结果。
func (t reportingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	t.report(err == nil)
	return resp, err
}

// watchLinkTriggers follows the interface table and nudges the connectivity
// watcher on every link change, so flipping the WLAN switch probes at once.
//
// watchLinkTriggers 盯接口表，链路每次变化就催一次连通性探测，
// 因此拨动 WLAN 开关立即触发探测。
func (a *App) watchLinkTriggers() {
	last := hasPhysicalLink()
	for {
		select {
		case <-a.quitChan:
			return
		case <-time.After(networkLinkPoll):
		}
		link := hasPhysicalLink()
		if link == last {
			continue
		}
		last = link
		a.reportRequestOutcome(link)
	}
}

// offlineRecoveryAskInterval is how long the offline session waits before it
// asks again when the user dismissed the return-to-online prompt. Without it
// one cancel keeps the session offline for the rest of the run.
// offlineRecoveryAskInterval 是用户关掉回联网提示后，离线会话再次询问前的等待时长。
// 没有它时，一次取消会让会话整场停在离线。
const offlineRecoveryAskInterval = 5 * time.Minute

// watchConnectivity follows the reachability of the NetEase service and flips
// the session between the offline-only player and the full one. A request
// that fails at the transport level probes at once and turns the session
// offline when the probe agrees. The offline session re-probes every minute
// and asks the user before returning to online mode. It runs until the
// session ends.
//
// watchConnectivity 跟踪网易云服务的可达性，在纯离线播放器与完整模式间切换
// 会话。传输层失败的请求立即触发探测，探测确认不可达就转离线。
// 离线会话每分钟复探一次，回到联网模式前先问用户。会话结束前一直在跑。
func (a *App) watchConnectivity() {
	online := !a.offlineModeBg.Load()
	var recoveryAskedAt time.Time
	for {
		if online {
			select {
			case <-a.quitChan:
				return
			case hint := <-a.netHint:
				if hint {
					continue
				}
			}
			if !a.confirmOffline() {
				continue
			}
			online = false
			recoveryAskedAt = time.Time{}
			a.applyOfflineMode(true)
			continue
		}
		select {
		case <-a.quitChan:
			return
		case <-a.netGoOnline:
			online = true
			recoveryAskedAt = time.Time{}
			continue
		case <-time.After(offlineReprobeInterval):
		case <-a.netHint:
		}
		netease, _ := probeReachability(offlineProbeURLs, offlineProbeTimeout)
		if !netease {
			recoveryAskedAt = time.Time{}
			continue
		}
		if !recoveryAskedAt.IsZero() && time.Since(recoveryAskedAt) < offlineRecoveryAskInterval {
			continue
		}
		reply := make(chan bool, 1)
		a.enqueueAction(func() {
			if a.confirmOpen || a.confirmQuitOpen || a.helpOpen {
				reply <- false
				return
			}
			a.openConfirm(uiText("Network restored. Return to online mode?", "网络已恢复，回到联网模式？"), func() {
				a.applyOfflineMode(false)
				select {
				case a.netGoOnline <- struct{}{}:
				default:
				}
			})
			reply <- true
		})
		select {
		case asked := <-reply:
			if asked {
				recoveryAskedAt = time.Now()
			}
		case <-a.quitChan:
			return
		}
	}
}

// confirmOffline runs one confirmation round against the probe roots and
// reports whether the session really lost the NetEase service. A round probes
// twice with a short pause between the attempts, so a WiFi roam or one stalled
// request never ends the session. The physical link state joins the log line
// only.
//
// confirmOffline 对探测根路径跑一轮确认，报告会话是否真的失去网易云服务。
// 一轮探测两次，两次之间短暂停顿，WiFi 漫游或一次请求停住都不会结束会话。
// 物理链路状态只进日志行。
func (a *App) confirmOffline() bool {
	for attempt := 1; ; attempt++ {
		link := hasPhysicalLink()
		netease, anyAnswer := probeReachability(offlineProbeURLs, offlineProbeTimeout)
		if netease {
			return false
		}
		if attempt >= offlineConfirmProbes {
			l.Warnf("offline after %d probes: physical link %v, other hosts answer %v\n\n%d 次探测后转离线：物理链路 %v，其他站点应答 %v", attempt, link, anyAnswer, attempt, link, anyAnswer)
			return true
		}
		l.Warnf("probe failed, retrying in %v: physical link %v, other hosts answer %v\n\n探测失败，%v 后复探：物理链路 %v，其他站点应答 %v", offlineRetryDelay, link, anyAnswer, offlineRetryDelay, link, anyAnswer)
		select {
		case <-a.quitChan:
			return false
		case <-time.After(offlineRetryDelay):
		}
	}
}

// applyOfflineMode switches the session mode on the main thread. Going offline
// archives the playlist and the current song, then clears the player page and
// the playlist; coming back online restores the archive unless the user took
// the offline session over. The media root rebuilds around the new mode and
// the interface repaints. The mode stays out of the interface and only the log
// records the switch.
//
// applyOfflineMode 在主线程上切换会话模式。转离线时存档播放列表与当前歌曲，
// 再清空播放页与播放列表；恢复联网时恢复存档，除非用户已接管离线会话。
// 媒体库根层按新模式重建，界面重绘。模式本身不上界面，只有日志记录这次切换。
func (a *App) applyOfflineMode(offline bool) {
	a.enqueueAction(func() {
		if a.offlineMode == offline {
			return
		}
		if offline {
			a.offlineMode = true
			a.offlineModeBg.Store(true)
			l.Warn("Network unreachable, running as the offline-only player\n\n网络不可达，转纯离线播放器运行")
			a.enterOfflineSession()
		} else {
			a.offlineMode = false
			a.offlineModeBg.Store(false)
			l.Warn("Network restored, leaving the offline-only player\n\n网络恢复，退出纯离线模式")
			a.leaveOfflineSession()
		}
		if a.mediaPage != nil {
			a.mediaPage.applyOfflineSwitch()
			a.mediaPage.rebuildRoot()
		}
		if len(a.pages) > 0 {
			if page, ok := a.pages[0].(*PlayerPage); ok {
				page.applyOfflineLyrics(a.offlineMode)
			}
		}
		a.requestRedraw()
	})
}

// enterOfflineSession archives the playlist and the current song, then clears
// the player page and the playlist: the offline session starts from an empty
// list and the user picks local songs. The archive stays valid until the user
// changes the playlist.
//
// enterOfflineSession 存档播放列表与当前歌曲，再清空播放页与播放列表：
// 离线会话从空列表开始，由用户选择本地歌曲。存档在用户改动播放列表前一直有效。
func (a *App) enterOfflineSession() {
	a.offlineArchive = slices.Clone(a.Playlist)
	a.offlineArchiveSong = a.currentSongPath
	a.offlineArchiveOn = true
	offlineArchiveHold.Store(true)
	SaveOfflineArchive(a.offlineArchive, a.offlineArchiveSong, a.LibraryPath)
	a.stopPlaybackAndClear()
	a.offlineSwitching = true
	a.setPlaylist(nil)
	a.offlineSwitching = false
}

// leaveOfflineSession restores the archived playlist and plays the archived
// song from the start while the archive is valid. A dropped archive leaves the
// offline playlist and its playback untouched.
//
// leaveOfflineSession 在存档仍然有效时恢复存档的播放列表，并从头播放存档的歌曲。
// 存档已销毁时保持离线播放列表与当前播放不动。
func (a *App) leaveOfflineSession() {
	offlineArchiveHold.Store(false)
	if !a.offlineArchiveOn {
		return
	}
	playlist := a.offlineArchive
	songPath := a.offlineArchiveSong
	a.dropOfflineArchive()
	a.setPlaylist(playlist)
	SavePlaylist(a.Playlist, a.LibraryPath)
	if start, ok := a.restoredStartPath(songPath); ok {
		a.PlaySongWithSwitchAndRender(start, false, false)
	}
}

// restoredStartPath picks the song that continues a restored session. The
// archived song wins while the list still holds it. Without one the first
// entry starts when the player is empty and the session remembers the last
// song, so a restore that missed the song does not leave the player silent.
//
// restoredStartPath 选出恢复会话后继续播放的歌曲。存档的歌曲仍在列表里时
// 优先用它。没有存档歌曲时，若播放器为空且会话记忆着上次的歌曲，从第一首
// 开始，避免恢复后播放器空着不出声。
func (a *App) restoredStartPath(songPath string) (string, bool) {
	if songPath != "" && slices.Contains(a.Playlist, songPath) {
		return songPath, true
	}
	if a.player != nil || len(a.Playlist) == 0 || GlobalConfig.App.SessionMemory < 3 {
		return "", false
	}
	if a.playMode == 2 {
		return a.Playlist[rand.Intn(len(a.Playlist))], true
	}
	return a.Playlist[0], true
}

// dropOfflineArchive invalidates the archive: the offline playlist becomes the
// list the app keeps, so returning online continues what the user plays.
//
// dropOfflineArchive 销毁存档：离线播放列表成为程序保留的列表，
// 联网后继续播用户正在播的内容。
func (a *App) dropOfflineArchive() {
	if !a.offlineArchiveOn {
		return
	}
	a.offlineArchiveOn = false
	a.offlineArchive = nil
	a.offlineArchiveSong = ""
	offlineArchiveHold.Store(false)
	ClearOfflineArchive()
}

// beginOfflineAtStartup opens the session without network: a stored archive is
// reused, otherwise the loaded playlist is archived, and the active list
// starts empty.
//
// beginOfflineAtStartup 在没有网络时开启会话：有已存存档就复用，
// 否则把加载到的播放列表存为存档，活动列表从空开始。
func (a *App) beginOfflineAtStartup() {
	if playlist, songPath, ok := LoadOfflineArchive(a.LibraryPath); ok {
		a.offlineArchive = playlist
		a.offlineArchiveSong = songPath
	} else {
		a.offlineArchive = slices.Clone(a.Playlist)
		songPath := ""
		if current, err := LoadCurrentSong(a.LibraryPath); err == nil && current != "" && slices.Contains(a.offlineArchive, current) {
			songPath = current
		}
		a.offlineArchiveSong = songPath
		SaveOfflineArchive(a.offlineArchive, songPath, a.LibraryPath)
	}
	a.offlineArchiveOn = true
	offlineArchiveHold.Store(true)
	a.offlineSwitching = true
	a.setPlaylist(nil)
	a.offlineSwitching = false
}
