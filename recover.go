package main

import (
	"fmt"
	"runtime/debug"
)

// goSafe starts a background goroutine and keeps a panic from taking the whole
// program down: the failure and its stack land in the log, and the interface
// keeps running.
//
// goSafe 启动一个后台协程，panic 不会带走整个程序：失败与调用栈写进日志，
// 界面继续运行。
func goSafe(what string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logPanic(what, r)
			}
		}()
		fn()
	}()
}

// safeRun runs fn on the calling goroutine and keeps a panic from escaping, for
// timer callbacks and worker loops that must not kill the process.
//
// safeRun 在调用协程上运行 fn，panic 不会外泄，供不得杀死进程的定时器回调与
// worker 循环使用。
func safeRun(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			logPanic(what, r)
		}
	}()
	fn()
}

// logPanic records one recovered panic with its stack. The stack goes to the
// log file only, so a recovered failure never scrambles the screen.
//
// logPanic 记录一次已恢复的 panic 及其调用栈。调用栈只写进日志文件，
// 已恢复的失败因此不会打乱屏幕。
func logPanic(what string, r any) {
	l.Errorf("panic in %s: %v\n\n%s 内发生 panic：%v", what, r, what, r)
	l.mu.Lock()
	if l.log != nil {
		fmt.Fprintf(l.log, "stack of %s:\n%s\n", what, debug.Stack())
	}
	l.mu.Unlock()
}

// goSafe starts one background job of this application and reports a recovered
// panic to the desktop as well, so a broken worker is visible instead of
// silently dead.
//
// goSafe 启动本应用的一个后台任务，并把恢复的 panic 一并上报桌面，
// 坏掉的 worker 因此可见，而不是悄悄死掉。
func (a *App) goSafe(what string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logPanic(what, r)
				a.sendErrorNotification(uiText("Internal error: ", "内部错误：") + what)
			}
		}()
		fn()
	}()
}

// safeRun runs fn on the calling goroutine of this application and reports a
// recovered panic to the desktop.
//
// safeRun 在本应用的调用协程上运行 fn，并把恢复的 panic 上报桌面。
func (a *App) safeRun(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			logPanic(what, r)
			a.sendErrorNotification(uiText("Internal error: ", "内部错误：") + what)
		}
	}()
	fn()
}

// abortFrame releases an unfinished atomic frame after a recovered panic, so
// the terminal leaves synchronized output and the next repaint starts clean.
//
// abortFrame 在恢复的 panic 之后释放未结束的原子帧，终端退出同步输出，
// 下一次重绘从干净状态开始。
func (a *App) abortFrame() {
	if a.frameDepth == 0 {
		return
	}
	a.frameDepth = 0
	fmt.Print("\x1b[?2026l")
}

// runAction runs one interface action inside one atomic frame. A panic is
// logged, the unfinished frame is released and the loop keeps serving keys,
// so one broken callback never freezes the player.
//
// runAction 在一个原子帧里运行一个界面动作。panic 写日志，未结束的帧被释放，
// 循环继续处理按键，一个坏掉的动作不会冻住播放器。
func (a *App) runAction(action func()) {
	defer func() {
		if r := recover(); r != nil {
			logPanic("interface action", r)
			a.abortFrame()
			a.sendErrorNotification(uiText("Internal error: ", "内部错误：") + "interface action")
		}
	}()
	a.beginFrame()
	action()
	a.redrawOverlay()
	a.endFrame()
}
