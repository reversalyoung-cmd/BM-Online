package main

import (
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
const notifyDebounce = 700 * time.Millisecond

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

// sendErrorNotification shows a failure as a system notification. Error
// notifications are independent of the song change notification toggle and
// never touch the interface.
//
// sendErrorNotification 把失败显示为系统通知。错误通知不受歌曲变更通知开关
// 影响，也不在界面上显示。
func (a *App) sendErrorNotification(message string) {
	if !notifySendAvailable {
		return
	}
	safe := sanitizeString(message)
	if safe == "" {
		return
	}
	go func() {
		cmd := exec.Command(
			"notify-send",
			"-a", "BM-online",
			"-u", "critical",
			sanitizeString(uiText("BM-online error", "BM-online 错误")),
			safe,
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
