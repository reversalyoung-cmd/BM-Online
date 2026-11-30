package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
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

// networkLinkPoll is how often the session re-reads the interface table for a
// link change. A lost physical link turns the session offline at once, so this
// is also how long a switched-off WLAN takes to show.
//
// networkLinkPoll 是会话重读接口表找链路变化的间隔。物理链路一断，会话立刻
// 转离线，因此它也是关闭 WLAN 到显形的时长。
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
// a switched-off WLAN. An environment without such interfaces falls back to
// the plain interface check.
//
// hasPhysicalLink 报告是否有物理接口处于活动链路。答案来自挂在真实设备上的
// 接口的 operstate，VPN、docker 桥这类虚拟接口因此藏不住关闭的 WLAN。
// 没有这类接口的环境退回普通接口检查。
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
	online := !a.offlineMode
	recoveryAsked := false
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
			if !hasPhysicalLink() {
				online = false
				recoveryAsked = false
				a.applyOfflineMode(true)
				continue
			}
			if netease, anyAnswer := probeReachability(offlineProbeURLs, offlineProbeTimeout); !netease {
				if anyAnswer {
					l.Warn("NetEase unreachable while other hosts answer\n\n网易云不可达，其他站点有应答")
				}
				online = false
				recoveryAsked = false
				a.applyOfflineMode(true)
			}
			continue
		}
		select {
		case <-a.quitChan:
			return
		case <-a.netGoOnline:
			online = true
			recoveryAsked = false
			continue
		case <-time.After(offlineReprobeInterval):
		case <-a.netHint:
		}
		netease, _ := probeReachability(offlineProbeURLs, offlineProbeTimeout)
		if !netease {
			recoveryAsked = false
			continue
		}
		if recoveryAsked {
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
				recoveryAsked = true
			}
		case <-a.quitChan:
			return
		}
	}
}

// applyOfflineMode switches the session mode on the main thread: the media
// root rebuilds around the new mode and the interface repaints. The mode stays
// out of the interface and only the log records the switch.
//
// applyOfflineMode 在主线程上切换会话模式：媒体库根层按新模式重建，界面重绘。
// 模式本身不上界面，只有日志记录这次切换。
func (a *App) applyOfflineMode(offline bool) {
	a.enqueueAction(func() {
		if a.offlineMode == offline {
			return
		}
		a.offlineMode = offline
		if offline {
			l.Warn("Network unreachable, running as the offline-only player\n\n网络不可达，转纯离线播放器运行")
		} else {
			l.Warn("Network restored, leaving the offline-only player\n\n网络恢复，退出纯离线模式")
		}
		if a.mediaPage != nil {
			a.mediaPage.rebuildRoot()
		}
		a.requestRedraw()
	})
}

// offlineHides reports whether the offline session treats a playlist path as
// absent because it is an online song: the playlist view, the advance order
// and playback all skip such paths, so the session behaves like the
// offline-only player.
//
// offlineHides 报告无网络会话是否把一个播放列表路径当作不存在，因为它是在线歌曲：
// 播放列表视图、推进顺序与播放都跳过这类路径，会话行为与纯离线播放器一致。
func (a *App) offlineHides(path string) bool {
	if !a.offlineMode {
		return false
	}
	_, ok := a.onlineSongFor(path)
	return ok
}

// nextPlayablePath returns the playlist path at start. Without network it
// walks forward past the online songs the session cannot play and reports
// false when every entry is one.
//
// nextPlayablePath 返回从 start 起的播放列表路径。无网络时向前越过会话无法播放的
// 在线歌曲，全部条目都是在线歌曲时报告 false。
func (a *App) nextPlayablePath(start int) (string, bool) {
	if !a.offlineMode {
		return a.Playlist[start], true
	}
	for i := range a.Playlist {
		candidate := a.Playlist[(start+i)%len(a.Playlist)]
		if _, ok := a.onlineSongFor(candidate); !ok {
			return candidate, true
		}
	}
	return "", false
}

// nextPlayableHistory returns the play history path at start, walking past the
// online songs a session without network cannot play.
//
// nextPlayableHistory 返回从 start 起的历史路径，越过无网络会话无法播放的在线歌曲。
func (a *App) nextPlayableHistory(start int) (string, bool) {
	if !a.offlineMode {
		return a.playHistory[start], true
	}
	for i := start; i < len(a.playHistory); i++ {
		if _, ok := a.onlineSongFor(a.playHistory[i]); !ok {
			return a.playHistory[i], true
		}
	}
	return "", false
}
