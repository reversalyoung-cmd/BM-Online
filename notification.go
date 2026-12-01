package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

var notifySendAvailable bool

func init() {
	if _, err := exec.LookPath("notify-send"); err == nil {
		notifySendAvailable = true
	}
}

// notifyDebounce is the quiet window a newer song change waits before it
// replaces the pending notification. Only the last song of a burst notifies.
//
// notifyDebounce 是新歌曲变更替换待发通知前的静默窗口。
// 连续变更只有最后那首发出通知。
const notifyDebounce = 600 * time.Millisecond

// notifyCoverWait bounds how long a song change notification waits for the
// cover download before it resolves its icon. A cached cover resolves at once
// and a failed download gives up early.
//
// notifyCoverWait 限制切歌通知等封面下载的时长，超时后才解析图标。
// 缓存有封面立即解析，下载失败提前放弃。
const notifyCoverWait = 3 * time.Second

// notifyCoverPoll is how often the notification re-checks the cover cache
// while it waits for a cover download.
//
// notifyCoverPoll 是通知等封面下载时重查封面缓存的间隔。
const notifyCoverPoll = 50 * time.Millisecond

// notifySongChange sends the song change notification for one path. The
// metadata read and the cover build run off the calling thread, so the
// interface never waits on the disk. An online song whose cover is not
// cached yet waits for the cover download before the icon resolves, so the
// notification carries the real cover instead of the default one.
//
// notifySongChange 为一个路径发送歌曲变更通知。元数据读取与封面生成在调用
// 线程之外运行，界面不等磁盘。封面未缓存的在线歌曲先等封面下载再解析图标，
// 通知因此带真封面而不是默认封面。
func (a *App) notifySongChange(songPath string) {
	seq := a.notifySeq.Add(1)
	a.goSafe("song notification", func() {
		title, artist, _ := getSongMetadata(songPath)
		a.waitForOnlineCover(songPath, notifyCoverWait)
		coverPath := saveCoverArt(songPath)
		a.sendNotification(seq, artist, title, coverPath)
	})
}

// waitForOnlineCover blocks until the cover of an online song lands in the
// cover cache. It gives up early when the song carries no cover address or
// when a failed download blocks the retries, and it always stops at the
// timeout, so the notification never waits on a cover that cannot arrive.
//
// waitForOnlineCover 阻塞到在线歌曲的封面进入封面缓存。歌曲没有封面地址、
// 或失败的下载挡住重试时提前放弃，并且总在超时处停下，
// 通知不会为不可能到达的封面一直等待。
func (a *App) waitForOnlineCover(songPath string, timeout time.Duration) {
	if a.offlineModeBg.Load() || a.covers == nil || a.onlineIndex == nil {
		return
	}
	song, ok := a.onlineSongFor(songPath)
	if !ok || song.CoverURL == "" {
		return
	}
	deadline := time.Now().Add(timeout)
	for {
		if _, cached := a.onlineIndex.CoverPath(song.ID); cached {
			return
		}
		if a.covers.blocked(song.ID) {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(notifyCoverPoll)
	}
}

// sendNotification queues a desktop notification for a song change. Rapid
// changes collapse into one notification for the last song, so holding the
// next key never spams the desktop. The sequence keeps the order of the song
// changes: a slow cover wait never lets an older song overwrite a newer
// pending entry.
//
// sendNotification 排队一次歌曲变更的桌面通知。连续变更合并为对最后那首的
// 一次通知，长按切歌不会刷屏。序号保持切歌顺序：慢的封面等待不会让旧歌
// 覆盖新歌的待发条目。
func (a *App) sendNotification(seq uint64, artist, title, coverPath string) {
	if a == nil {
		return
	}
	a.notifyMu.Lock()
	if seq < a.notifyPendingID {
		a.notifyMu.Unlock()
		return
	}
	a.notifyPendingID = seq
	a.notifyPending = [3]string{artist, title, coverPath}
	if a.notifyTimer == nil {
		a.notifyTimer = time.AfterFunc(notifyDebounce, func() {
			a.safeRun("notification flush", a.flushNotification)
		})
	} else {
		a.notifyTimer.Reset(notifyDebounce)
	}
	a.notifyMu.Unlock()
}

// flushNotification sends the pending notification once the burst settled.
//
// flushNotification 在连续变更平息后发出待发通知。
func (a *App) flushNotification() {
	a.notifyMu.Lock()
	pending := a.notifyPending
	a.notifyMu.Unlock()
	if !notifySendAvailable || !a.notificationsEnabled.Load() {
		return
	}
	if pending[0] == "" && pending[1] == "" {
		return
	}
	goSafe("send notification", func() {
		safeArtist := sanitizeString(pending[0])
		safeTitle := sanitizeString(pending[1])

		if safeArtist == "" {
			safeArtist = "Unknown Artist"
		}
		if safeTitle == "" {
			safeTitle = "Unknown Title"
		}

		icon := ""
		if isValidIconPath(pending[2]) {
			icon = pending[2]
		}

		cmd := exec.Command(
			"notify-send",
			"-a", "BM-online",
			"-i", icon,
			safeArtist,
			safeTitle,
		)

		cmd.Run()
	})
}

// sendErrorNotification queues a failure for the desktop notification.
// Error bursts collapse into one notification like the song changes do, so a
// chain of skipped songs pops once. Error notifications are independent of
// the song change notification toggle and never touch the interface.
//
// sendErrorNotification 把失败排入桌面通知。错误风暴像歌曲变更一样合并为一条，
// 连环跳过只弹一次。错误通知不受歌曲变更通知开关影响，也不在界面上显示。
func (a *App) sendErrorNotification(message string) {
	if !notifySendAvailable {
		return
	}
	a.errNotifyMu.Lock()
	a.errNotifyPending = message
	a.errNotifyCount++
	if a.errNotifyTimer == nil {
		a.errNotifyTimer = time.AfterFunc(notifyDebounce, func() {
			a.safeRun("error notification flush", a.flushErrorNotification)
		})
	} else {
		a.errNotifyTimer.Reset(notifyDebounce)
	}
	a.errNotifyMu.Unlock()
}

// flushErrorNotification sends the merged error notification once the burst
// settled: one popup carries the count and the last message.
//
// flushErrorNotification 在错误平息后发出合并通知：一条弹窗带上数量与最后一条
// 内容。
func (a *App) flushErrorNotification() {
	a.errNotifyMu.Lock()
	message := a.errNotifyPending
	count := a.errNotifyCount
	a.errNotifyPending = ""
	a.errNotifyCount = 0
	a.errNotifyTimer = nil
	a.errNotifyMu.Unlock()
	if message == "" {
		return
	}
	text := message
	if count > 1 {
		text = fmt.Sprintf(uiText("%d errors, last: %s", "%d 个错误，最后一条：%s"), count, message)
	}
	goSafe("send error notification", func() {
		cmd := exec.Command(
			"notify-send",
			"-a", "BM-online",
			"-u", "critical",
			sanitizeString(uiText("BM-online error", "BM-online 错误")),
			sanitizeString(text),
		)
		cmd.Run()
	})
}

// notifyEnabled mirrors the song change notifications toggle for the notice
// senders that run without the app at hand.
//
// notifyEnabled 为拿不到 app 的通知发送方镜像歌曲变更通知开关。
var notifyEnabled atomic.Bool

// setNotifyEnabled stores the current state of the notifications toggle.
//
// setNotifyEnabled 保存通知开关的当前状态。
func setNotifyEnabled(on bool) {
	notifyEnabled.Store(on)
}

// The network wait bookkeeping: silenceDepth counts the sources that
// currently emit stall silence, silenceLastEnd marks when playback last
// heard sound again and networkWaitLatched keeps one outage quiet after its
// first notice. A notice fires only after the audible silence runs past the
// configured threshold, and the latch lifts only after playback stays
// healthy for the recovery window, so one shaky stretch of the link reports
// once.
//
// 网络等待记账：silenceDepth 统计当前输出停顿静音的源数量，
// silenceLastEnd 记录声音上次恢复的时刻，networkWaitLatched 让一次断网在
// 首个提示后保持安静。可听静音超过配置阈值才发提示，播放连续健康超过
// 恢复窗口才解除闩锁，一段不稳的链路因此只报告一次。
var (
	silenceDepth       atomic.Int32
	silenceLastEnd     atomic.Int64
	networkWaitLatched atomic.Bool
)

// networkNoticeDelay returns how long the audible silence may last before
// the network notice goes out. Zero disables the notice.
//
// networkNoticeDelay 返回可听静音多久后发出网络提示。0 禁用该提示。
func networkNoticeDelay() time.Duration {
	ms := 3000
	if GlobalConfig != nil {
		ms = GlobalConfig.App.NetworkNoticeSilenceMs
	}
	return time.Duration(ms) * time.Millisecond
}

// networkNoticeRecovery returns how long playback must stay healthy before
// the network notice may go out again.
//
// networkNoticeRecovery 返回播放需要连续健康多久才允许再次发出网络提示。
func networkNoticeRecovery() time.Duration {
	ms := 120000
	if GlobalConfig != nil {
		ms = GlobalConfig.App.NetworkNoticeRecoveryMs
	}
	return time.Duration(ms) * time.Millisecond
}

// noteSilenceStart records one source that went silent. The first source of
// one silent stretch schedules the notice check.
//
// noteSilenceStart 记录一个源进入静音。一段静音的第一个源安排提示检查。
func noteSilenceStart() {
	if silenceDepth.Add(1) != 1 {
		return
	}
	delay := networkNoticeDelay()
	if delay <= 0 {
		return
	}
	time.AfterFunc(delay, func() {
		safeRun("network notice", func() {
			if silenceDepth.Load() > 0 {
				notifyNetworkWait()
			}
		})
	})
}

// noteSilenceEnd records one source that heard sound again. After one fully
// healthy stretch the latch lifts and the next outage may report again.
//
// noteSilenceEnd 记录一个源恢复出声。完整健康一段时间后闩锁解除，
// 下一次断网可以再次报告。
func noteSilenceEnd() {
	if silenceDepth.Add(-1) > 0 {
		return
	}
	silenceDepth.Store(0)
	silenceLastEnd.Store(time.Now().UnixNano())
	recovery := networkNoticeRecovery()
	if recovery <= 0 {
		networkWaitLatched.Store(false)
		return
	}
	time.AfterFunc(recovery, func() {
		safeRun("network notice", func() {
			if silenceDepth.Load() == 0 && time.Since(time.Unix(0, silenceLastEnd.Load())) >= recovery {
				networkWaitLatched.Store(false)
			}
		})
	})
}

// notifyNetworkWait tells the desktop once per outage that playback is
// waiting for the network, so a silent player never looks like a hang. The
// notice follows the notifications toggle like the song change notice.
//
// notifyNetworkWait 每次断网向桌面报告一次播放正在等待网络，
// 让无声的播放器不像卡死。这条通知与歌曲变更通知一样受通知开关管理。
func notifyNetworkWait() {
	if !notifySendAvailable || !notifyEnabled.Load() {
		return
	}
	if !networkWaitLatched.CompareAndSwap(false, true) {
		return
	}
	goSafe("network notice", func() {
		cmd := exec.Command(
			"notify-send",
			"-a", "BM-online",
			sanitizeString(uiText("Network problem", "网络不佳")),
			sanitizeString(uiText("Waiting for the network. Playback resumes automatically.", "正在等待网络，播放会自动继续。")),
		)
		cmd.Run()
	})
}

func sanitizeString(s string) string {
	replacer := strings.NewReplacer(
		"&", "",
		";", "",
		"|", "",
		"*", "",
		"~", "",
		"<", "",
		">", "",
		"^", "",
		"(", "",
		")", "",
		"[", "",
		"]", "",
		"{", "",
		"}", "",
		"$", "",
		"\"", "",
	)
	return replacer.Replace(s)
}

func isValidIconPath(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false
	}
	return !info.IsDir()
}
