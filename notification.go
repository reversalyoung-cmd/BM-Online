package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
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
	if !notifySendAvailable || !a.notificationsEnabled {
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
