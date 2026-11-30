package main

import (
	"sync"
	"testing"
	"time"

	"github.com/gopxl/beep/v2"
)

// seekRecorder is an endless in-memory source that records every seek, so a
// test sees when the buffered layer primes the seek table and where it lands.
//
// seekRecorder 是一个无尽的内存源，记录每次跳转，测试因此能看到缓冲层
// 何时预建定位表以及落点。
type seekRecorder struct {
	mu    sync.Mutex
	pos   int
	seeks []int
}

func (r *seekRecorder) Stream(samples [][2]float64) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range samples {
		samples[i] = [2]float64{1, 1}
	}
	r.pos += len(samples)
	return len(samples), true
}

func (r *seekRecorder) Err() error { return nil }

func (r *seekRecorder) Len() int { return 0 }

func (r *seekRecorder) Position() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pos
}

func (r *seekRecorder) Seek(p int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pos = p
	r.seeks = append(r.seeks, p)
	return nil
}

func (r *seekRecorder) Close() error { return nil }

func (r *seekRecorder) seekCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seeks)
}

func (r *seekRecorder) seekAt(i int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i >= len(r.seeks) {
		return -1
	}
	return r.seeks[i]
}

// TestPrimeSeekTableFiresOnce checks that a source marked for priming seeks
// once, after the delay and with a deep buffer, and lands at the end of the
// decoded audio rather than at the start.
//
// TestPrimeSeekTableFiresOnce 检查标记了预建的源只跳转一次，时机在延迟之后
// 且缓冲足够深，落点在已解码音频末端而不是起点。
func TestPrimeSeekTableFiresOnce(t *testing.T) {
	const rate = beep.SampleRate(44100)
	src := &seekRecorder{}
	s := newBufferedStream(src, rate, true)
	defer s.Close()

	buf := make([][2]float64, 4410)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && src.seekCount() == 0 {
		s.Stream(buf)
		time.Sleep(time.Millisecond)
	}
	if got := src.seekCount(); got != 1 {
		t.Fatalf("the priming seek ran %d times, want 1", got)
	}

	landed := src.seekAt(0)
	played := s.Position()
	if landed < played {
		t.Fatalf("the priming seek landed at %d, want it at or past the played %d", landed, played)
	}
	if landed < int(rate.N(primeSeekTableDelay)) {
		t.Fatalf("the priming seek landed at %d, want it past the delay of %v", landed, primeSeekTableDelay)
	}

	for range 200 {
		s.Stream(buf)
	}
	if got := src.seekCount(); got != 1 {
		t.Fatalf("the priming seek ran %d times after more playback, want 1", got)
	}
}

// TestPrimeSeekTableSkippedWhenOff checks that a source whose seek is cheap
// never pays for the priming seek, so MP3 playback transfers nothing extra.
//
// TestPrimeSeekTableSkippedWhenOff 检查跳转廉价的源永不付预建跳转的代价，
// MP3 播放因此不多传输任何数据。
func TestPrimeSeekTableSkippedWhenOff(t *testing.T) {
	const rate = beep.SampleRate(44100)
	src := &seekRecorder{}
	s := newBufferedStream(src, rate, false)
	defer s.Close()

	buf := make([][2]float64, 4410)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		s.Stream(buf)
		time.Sleep(time.Millisecond)
	}
	if got := src.seekCount(); got != 0 {
		t.Fatalf("the priming seek ran %d times on a cheap source, want 0", got)
	}
}

// TestSeekReleasesHandWhenFillIsStuck checks that a seek whose fill goroutine
// is parked on a dead source releases the hand lock after the wait instead of
// holding it forever, so a later seek still lands.
//
// TestSeekReleasesHandWhenFillIsStuck 检查填充协程卡在死源上的跳转在等待到期后
// 释放交接锁，而不是永久占着，之后的跳转因此仍然生效。
func TestSeekReleasesHandWhenFillIsStuck(t *testing.T) {
	src := &stalledSource{release: make(chan struct{})}
	s := newBufferedStream(src, beep.SampleRate(44100), false)
	defer s.Close()

	if err := s.Seek(100); err != nil {
		t.Fatalf("first seek: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		seeking := s.seeking
		s.mu.Unlock()
		if !seeking {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hand stayed locked while the fill was stuck")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := s.Seek(200); err != nil {
		t.Fatalf("second seek: %v", err)
	}
	s.mu.Lock()
	want := s.wantPos
	s.mu.Unlock()
	if want != 200 {
		t.Fatalf("the second seek left the target at %d, want 200", want)
	}
}
