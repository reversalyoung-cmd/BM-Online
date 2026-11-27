package main

import "testing"

// TestLoggerAfterWrite checks that the hook runs after every log write and
// stops once it is cleared.
//
// TestLoggerAfterWrite 检查钩子在每次日志写入后运行，清除后不再运行。
func TestLoggerAfterWrite(t *testing.T) {
	log := newLogger()
	calls := 0
	log.SetAfterWrite(func() { calls++ })
	log.Warn("x")
	log.SetAfterWrite(nil)
	log.Warn("y")
	if calls != 1 {
		t.Fatalf("hook ran %d times, want 1", calls)
	}
}
