package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	prefixPrompt  = "[?] "
	prefixInput   = "[>] "
	prefixInfo    = "[i] "
	prefixSuccess = "[+] "
	prefixWarn    = "[!] "
	prefixError   = "[-] "

	colorBlue   = "\x1b[38;2;138;173;244m"
	colorGreen  = "\x1b[38;2;166;218;149m"
	colorYellow = "\x1b[38;2;238;212;159m"
	colorRed    = "\x1b[38;2;237;135;150m"
	colorReset  = "\x1b[0m"
)

type Logger struct {
	mu  sync.Mutex
	out *os.File
	log *os.File

	muted bool

	afterWriteMu sync.Mutex
	afterWrite   func()
}

// MuteScreen stops writing log lines to the terminal so a diagnostic line
// never lands on the full-screen interface. Every line still reaches the log
// file, and user-facing messages use desktop notifications instead. Launchers
// that run without the interface call it before the interface starts.
//
// MuteScreen 停止向终端写日志行，使诊断信息不会压在全屏界面上。
// 每行仍写入日志文件，用户可见的信息改用桌面通知。不以界面运行的程序在界面
// 启动前调用它。
func (l *Logger) MuteScreen() {
	l.mu.Lock()
	l.muted = true
	l.mu.Unlock()
}

// SetAfterWrite registers a hook that runs after every log write, or clears it
// with nil. The terminal UI uses it to repaint once a log line landed on the
// screen, so wrapped log text never lingers over the interface.
//
// SetAfterWrite 注册每次日志写入后运行的钩子，传 nil 清除。
// 终端界面用它在日志落屏后重绘一次，避免换行的残留文字压在界面上。
func (l *Logger) SetAfterWrite(hook func()) {
	l.afterWriteMu.Lock()
	defer l.afterWriteMu.Unlock()
	l.afterWrite = hook
}

// runAfterWrite invokes the registered hook outside the write lock.
//
// runAfterWrite 在写锁之外调用已注册的钩子。
func (l *Logger) runAfterWrite() {
	l.afterWriteMu.Lock()
	hook := l.afterWrite
	l.afterWriteMu.Unlock()
	if hook != nil {
		hook()
	}
}

// logFilePath returns the file every log line is also appended to, so a
// session can be inspected after the fact.
//
// logFilePath 返回每行日志同时追加写入的文件，事后可以查看一次会话。
func logFilePath() string {
	dir := filepath.Join(userCacheDir(), "BM-online")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return filepath.Join(dir, "bm-online.log")
}

func newLogger() *Logger {
	lg := &Logger{out: os.Stderr}
	if path := logFilePath(); path != "" {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			lg.log = f
		}
	}
	return lg
}

// writeFileLocked appends one unprefixed line to the log file when the file is
// open. The caller must hold l.mu.
//
// writeFileLocked 在日志文件已打开时追加一行无前缀文本。调用方必须持有 l.mu。
func (l *Logger) writeFileLocked(text string) {
	if l.log == nil {
		return
	}
	fmt.Fprintf(l.log, "%s %s\n", time.Now().Format("15:04:05.000"), text)
}

// writeLine splits msg on blank lines (\n\n) and prefixes each non-empty
// part with the colored tag, so bilingual messages render with one prefix
// per language instead of a single shared prefix.
func (l *Logger) writeLine(prefix, color, msg string) {
	l.mu.Lock()
	onScreen := false
	for part := range strings.SplitSeq(msg, "\n\n") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if !l.muted {
			fmt.Fprintln(l.out, color+prefix+colorReset+" "+part)
			onScreen = true
		}
		l.writeFileLocked(prefix + part)
	}
	l.mu.Unlock()
	if onScreen {
		l.runAfterWrite()
	}
}

func (l *Logger) writeNoNewline(prefix, color, msg string) {
	l.mu.Lock()
	if !l.muted {
		fmt.Fprint(l.out, color+prefix+colorReset+" "+msg)
	}
	l.writeFileLocked(prefix + msg)
	muted := l.muted
	l.mu.Unlock()
	if !muted {
		l.runAfterWrite()
	}
}

func (l *Logger) Prompt(msg string)  { l.writeLine(prefixPrompt, colorBlue, msg) }
func (l *Logger) Input(msg string)   { l.writeNoNewline(prefixInput, colorBlue, msg) }
func (l *Logger) Info(msg string)    { l.writeLine(prefixInfo, colorBlue, msg) }
func (l *Logger) Success(msg string) { l.writeLine(prefixSuccess, colorGreen, msg) }
func (l *Logger) Warn(msg string)    { l.writeLine(prefixWarn, colorYellow, msg) }
func (l *Logger) Error(msg string)   { l.writeLine(prefixError, colorRed, msg) }

func (l *Logger) Warnf(format string, args ...any) {
	l.Warn(fmt.Sprintf(format, args...))
}

func (l *Logger) Errorf(format string, args ...any) {
	l.Error(fmt.Sprintf(format, args...))
}

func (l *Logger) Fatalf(format string, args ...any) {
	l.Errorf(format, args...)
	l.out.Sync()
	os.Exit(1)
}

var l = newLogger()
