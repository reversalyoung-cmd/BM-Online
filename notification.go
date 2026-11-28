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

// notifySongChange sends the song change notification for one path. The
// metadata read and the cover build run off the calling thread, so the
// interface never waits on the disk.
//
// notifySongChange 为一个路径发送歌曲变更通知。元数据读取与封面生成在调用
// 线程之外运行，界面不等磁盘。
func (a *App) notifySongChange(songPath string) {
	go func() {
		title, artist, _ := getSongMetadata(songPath)
		coverPath := saveCoverArt(songPath)
		a.sendNotification(artist, title, coverPath)
	}()
}

// sendNotification queues a desktop notification for a song change. Rapid
// changes collapse into one notification for the last song, so holding the
// next key never spams the desktop.
//
// sendNotification 排队一次歌曲变更的桌面通知。连续变更合并为对最后那首的
// 一次通知，长按切歌不会刷屏。
func (a *App) sendNotification(artist, title, coverPath string) {
	if a == nil {
		return
	}
	a.notifyMu.Lock()
	a.notifyPending = [3]string{artist, title, coverPath}
	if a.notifyTimer == nil {
		a.notifyTimer = time.AfterFunc(notifyDebounce, a.flushNotification)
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
	go func() {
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
	}()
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
		a.errNotifyTimer = time.AfterFunc(notifyDebounce, a.flushErrorNotification)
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
	go func() {
		cmd := exec.Command(
			"notify-send",
			"-a", "BM-online",
			"-u", "critical",
			sanitizeString(uiText("BM-online error", "BM-online 错误")),
			sanitizeString(text),
		)
		cmd.Run()
	}()
}

// networkWaitDebounce is the quiet window a repeated network wait collapses
// into, so a flapping link or several fetchers at once never stack
// notifications.
//
// networkWaitDebounce 是重复的网络等待合并进的静默窗口，
// 链路抖动或多抓取器同时等待时通知不会堆叠。
const networkWaitDebounce = time.Minute

// networkWaitLast records the nano time of the last network wait
// notification, so the debounce window can compare against it.
//
// networkWaitLast 记录上一次网络等待通知的纳秒时刻，供合并窗口比对。
var networkWaitLast atomic.Int64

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
	now := time.Now().UnixNano()
	last := networkWaitLast.Load()
	if now-last < int64(networkWaitDebounce) {
		return
	}
	if !networkWaitLast.CompareAndSwap(last, now) {
		return
	}
	go func() {
		cmd := exec.Command(
			"notify-send",
			"-a", "BM-online",
			sanitizeString(uiText("Network problem", "网络不佳")),
			sanitizeString(uiText("Waiting for the network. Playback resumes automatically.", "正在等待网络，播放会自动继续。")),
		)
		cmd.Run()
	}()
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
