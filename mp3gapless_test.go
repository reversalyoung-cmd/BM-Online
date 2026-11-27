package main

import (
	"bytes"
	"testing"

	"github.com/gopxl/beep/v2"
)

// buildMP3Frame builds a synthetic MPEG1 Layer III stereo frame carrying a
// Xing header with a LAME tag and the given encoder delay and padding.
//
// buildMP3Frame 构造带 Xing 头与 LAME 标签的合成 MPEG1 Layer III 立体声帧，
// 使用给定的编码器延迟与填充。
func buildMP3Frame(delay, padding int) []byte {
	frame := make([]byte, mp3FrameProbe)
	frame[0] = 0xff
	frame[1] = 0xfa
	frame[2] = 0x90
	frame[3] = 0x00
	copy(frame[36:40], "Xing")
	frame[40] = 0
	copy(frame[44:48], "LAME")
	b := frame[65:68]
	b[0] = byte(delay >> 4)
	b[1] = byte(delay&0x0f)<<4 | byte(padding>>8)
	b[2] = byte(padding & 0xff)
	return frame
}

// TestParseMP3Trim checks the gapless metadata parsing of a synthetic frame.
//
// TestParseMP3Trim 检查合成帧的间隙元数据解析。
func TestParseMP3Trim(t *testing.T) {
	frame := buildMP3Frame(1000, 600)
	trim := parseMP3Trim(bytes.NewReader(frame))

	wantSkip := 1152 + 1000 + mp3SynthDelay
	if trim.skip != wantSkip {
		t.Fatalf("skip = %d, want %d", trim.skip, wantSkip)
	}
	if trim.padding != 600-mp3SynthDelay {
		t.Fatalf("padding = %d, want %d", trim.padding, 600-mp3SynthDelay)
	}
}

// TestParseMP3TrimWithoutHeader checks that a frame without gapless metadata
// reports nothing to trim.
//
// TestParseMP3TrimWithoutHeader 检查没有间隙元数据的帧不裁剪任何采样。
func TestParseMP3TrimWithoutHeader(t *testing.T) {
	frame := make([]byte, mp3FrameProbe)
	frame[0] = 0xff
	frame[1] = 0xfa
	frame[2] = 0x90
	trim := parseMP3Trim(bytes.NewReader(frame))
	if trim.skip != 0 || trim.padding != 0 {
		t.Fatalf("trim = %+v, want zero", trim)
	}
}

// TestApplyMP3Trim checks that the trim decoder hides the leading delay and
// the trailing padding and reports only the track samples.
//
// TestApplyMP3Trim 检查裁剪解码器隐藏开头延迟与结尾填充，只报告轨道采样。
func TestApplyMP3Trim(t *testing.T) {
	src := &stubStreamer{len: 10000}
	trimmed := applyMP3Trim(src, mp3Trim{skip: 100, padding: 200})

	if got := trimmed.Len(); got != 9700 {
		t.Fatalf("Len = %d, want 9700", got)
	}
	buf := make([][2]float64, 10)
	n, ok := trimmed.Stream(buf)
	if n != 10 || !ok {
		t.Fatalf("Stream = %d, %v, want 10, true", n, ok)
	}
	if buf[0][0] != 101 {
		t.Fatalf("first sample = %v, want 101", buf[0][0])
	}
	if got := trimmed.Position(); got != 10 {
		t.Fatalf("Position = %d, want 10", got)
	}

	if err := trimmed.Seek(9690); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	n, _ = trimmed.Stream(buf)
	if n != 10 {
		t.Fatalf("tail Stream = %d, want 10", n)
	}
	if buf[9][0] != 9800 {
		t.Fatalf("last sample = %v, want 9800", buf[9][0])
	}
	n, ok = trimmed.Stream(buf)
	if n != 0 || ok {
		t.Fatalf("end Stream = %d, %v, want 0, false", n, ok)
	}
}

// TestApplyMP3TrimOversized checks that a trim larger than the source leaves
// the source untouched.
//
// TestApplyMP3TrimOversized 检查裁剪超出源长度时保持源不变。
func TestApplyMP3TrimOversized(t *testing.T) {
	src := &stubStreamer{len: 100}
	got := applyMP3Trim(src, mp3Trim{skip: 200, padding: 200})
	if got != beep.StreamSeekCloser(src) {
		t.Fatal("oversized trim wrapped the source")
	}
}
