package main

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestGoSafeRecoversPanic checks that a panicking background job does not take
// the process down and that the jobs started after it still run.
//
// TestGoSafeRecoversPanic 检查后台任务 panic 不会带走进程，之后启动的任务照常运行。
func TestGoSafeRecoversPanic(t *testing.T) {
	done := make(chan struct{})
	goSafe("test job", func() {
		defer close(done)
		panic("boom")
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the panicking job never ran")
	}

	var ran atomic.Bool
	goSafe("next job", func() { ran.Store(true) })
	deadline := time.Now().Add(2 * time.Second)
	for !ran.Load() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if !ran.Load() {
		t.Fatal("the job started after the panic never ran")
	}
}

// TestRunActionReleasesFrameOnPanic checks that a panicking interface action
// leaves the frame depth at zero, so the next repaint still reaches the screen
// and the loop keeps serving actions.
//
// TestRunActionReleasesFrameOnPanic 检查 panic 的界面动作把帧深度留在零，
// 后续重绘仍能上屏，循环继续处理动作。
func TestRunActionReleasesFrameOnPanic(t *testing.T) {
	quietStdout(t)
	old := notifySendAvailable
	notifySendAvailable = false
	t.Cleanup(func() { notifySendAvailable = old })

	app := &App{actions: newActionPump()}
	app.runAction(func() {
		panic("boom")
	})
	if app.frameDepth != 0 {
		t.Fatalf("the frame depth is %d after the panic, want 0", app.frameDepth)
	}

	var next atomic.Bool
	app.runAction(func() { next.Store(true) })
	if !next.Load() {
		t.Fatal("the action started after the panic never ran")
	}
}
