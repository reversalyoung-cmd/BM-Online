package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestNetworkWaitDueMergesTheWindow checks that repeated stalls inside the
// quiet window report once, so one shaky stretch of the link never stacks
// notifications.
//
// TestNetworkWaitDueMergesTheWindow 检查静默窗口内的重复停顿只报告一次，
// 一段不稳的链路不会堆叠通知。
func TestNetworkWaitDueMergesTheWindow(t *testing.T) {
	now := time.Now().UnixNano()
	networkWaitLast.Store(now - int64(networkWaitDebounce) - 1)
	if !networkWaitDue(now) {
		t.Fatal("the first wait outside the window did not go out")
	}
	if networkWaitDue(now + 1) {
		t.Fatal("a second wait inside the window went out")
	}
	later := now + int64(networkWaitDebounce) + 1
	if !networkWaitDue(later) {
		t.Fatal("a wait outside the window stayed silent")
	}
}

// TestSendNotificationDropsStaleEntry checks that a slow cover wait never
// lets an older song overwrite a newer pending notification.
//
// TestSendNotificationDropsStaleEntry 检查慢的封面等待不会让旧歌覆盖新歌的
// 待发通知。
func TestSendNotificationDropsStaleEntry(t *testing.T) {
	app := &App{}
	app.notificationsEnabled.Store(true)
	app.sendNotification(2, "new", "two", "")
	app.sendNotification(1, "old", "one", "")
	defer app.notifyTimer.Stop()
	app.notifyMu.Lock()
	defer app.notifyMu.Unlock()
	if app.notifyPending[0] != "new" || app.notifyPending[1] != "two" {
		t.Fatalf("pending %v, want the newer song", app.notifyPending)
	}
}

// TestWaitForOnlineCoverWaitsForTheDownload checks that the wait ends as soon
// as the cover lands in the cache instead of running out the timeout.
//
// TestWaitForOnlineCoverWaitsForTheDownload 检查封面进缓存后等待立即结束，
// 不把超时等满。
func TestWaitForOnlineCoverWaitsForTheDownload(t *testing.T) {
	useEditTestConfig(t)
	app := &App{onlineIndex: newOnlineIndex()}
	track := app.onlineIndex.Register(idxTrack{id: 7, artists: "A", title: "T", cover: "http://example/c.jpg"})
	app.covers = newCoverScheduler(app)
	defer app.covers.stop()

	go func() {
		time.Sleep(150 * time.Millisecond)
		dir := filepath.Join(app.onlineIndex.dir, indexCoverDir)
		_ = os.MkdirAll(dir, 0755)
		_ = os.WriteFile(filepath.Join(dir, "7.jpg"), []byte("x"), 0o644)
	}()
	start := time.Now()
	app.waitForOnlineCover(track.path, 2*time.Second)
	if time.Since(start) > time.Second {
		t.Fatal("the wait outlived the cover arrival")
	}
	if _, ok := app.onlineIndex.CoverPath(7); !ok {
		t.Fatal("the cover is missing from the cache after the wait")
	}
}

// TestWaitForOnlineCoverGivesUpOnFailure checks that a blocked download ends
// the wait at once instead of waiting out the timeout.
//
// TestWaitForOnlineCoverGivesUpOnFailure 检查下载被挡住时等待立即结束，
// 不把超时等满。
func TestWaitForOnlineCoverGivesUpOnFailure(t *testing.T) {
	useEditTestConfig(t)
	app := &App{onlineIndex: newOnlineIndex()}
	track := app.onlineIndex.Register(idxTrack{id: 8, artists: "A", title: "T", cover: "http://example/c.jpg"})
	app.covers = newCoverScheduler(app)
	defer app.covers.stop()
	app.covers.markFailed(8)

	start := time.Now()
	app.waitForOnlineCover(track.path, 2*time.Second)
	if time.Since(start) > time.Second {
		t.Fatal("the wait ignored the blocked download")
	}
}
