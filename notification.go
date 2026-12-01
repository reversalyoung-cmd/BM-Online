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

// networkWaitDebounce is the quiet window a repeated network wait collapses
// into, so one shaky stretch of the link reports once instead of once per
// stall.
//
// networkWaitDebounce 是重复的网络等待合并进的静默窗口，
// 一段不稳的链路只报告一次，而不是每次停顿都报告。
const networkWaitDebounce = 5 * time.Minute

// networkWaitLast records the nano time of the last network wait
// notification, so the debounce window can compare against it.
//
// networkWaitLast 记录上一次网络等待通知的纳秒时刻，供合并窗口比对。
var networkWaitLast atomic.Int64

// networkWaitDue reports whether a network wait report may go out now: the
// first one and every one outside the quiet window wins the token, the rest
// stay silent.
//
// networkWaitDue 报告一次网络等待通知现在是否可以发出：窗口外的报告
// 拿到令牌，其余保持静默。
func networkWaitDue(now int64) bool {
	last := networkWaitLast.Load()
	if now-last < int64(networkWaitDebounce) {
		return false
	}
	return networkWaitLast.CompareAndSwap(last, now)
}

// notifyNetworkWait tells the desktop once that playback is waiting for the
// network, so a silent player never looks like a hang. Waits that follow
// inside the debounce window stay silent. The notice ignores the notifications
// toggle on purpose, the way error notifications do, so the answer to the one
// case that looks like a hang always gets through; the toggle is documented as
// the song change notice.
//
// notifyNetworkWait 向桌面报告一次播放正在等待网络，让无声的播放器不像卡死。
// 合并窗口内的后续等待不再发声。这条通知有意不受通知开关控制，与错误通知
// 一致，保证看起来卡死的那种情况总能告知；该开关的定义是歌曲变更通知。
func notifyNetworkWait() {
	if !notifySendAvailable {
		return
	}
	if !networkWaitDue(time.Now().UnixNano()) {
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
