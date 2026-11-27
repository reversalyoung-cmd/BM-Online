package main

import (
	"fmt"
	"os"
	"strings"
	"sync"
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

	afterWriteMu sync.Mutex
	afterWrite   func()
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

func newLogger() *Logger {
	return &Logger{out: os.Stderr}
}

// writeLine splits msg on blank lines (\n\n) and prefixes each non-empty
// part with the colored tag, so bilingual messages render with one prefix
// per language instead of a single shared prefix.
func (l *Logger) writeLine(prefix, color, msg string) {
	l.mu.Lock()
	for part := range strings.SplitSeq(msg, "\n\n") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		fmt.Fprintln(l.out, color+prefix+colorReset+" "+part)
	}
	l.mu.Unlock()
	l.runAfterWrite()
}

func (l *Logger) writeNoNewline(prefix, color, msg string) {
	l.mu.Lock()
	fmt.Fprint(l.out, color+prefix+colorReset+" "+msg)
	l.mu.Unlock()
	l.runAfterWrite()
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
