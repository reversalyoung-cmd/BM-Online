package main

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/mp3"
)

// MP3 lazy decoder tuning: how many bytes the header probe reads, and how far
// one sync scan looks for a frame header.
//
// MP3 懒解码参数：头部探测读取的字节数，以及一次同步扫描寻找帧头的范围。
const (
	mp3LazyProbeBytes   = 64 << 10
	mp3LazySyncWindow   = 64 << 10
	mp3LazySyncAttempts = 4
)

// MP3 bitrate and sample rate tables for Layer III.
//
// Layer III 的 MP3 位率与采样率表。
var (
	mp3BitrateV1L3 = [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3BitrateV2L3 = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mp3RateV1      = [...]int{44100, 48000, 32000, 0}
	mp3RateV2      = [...]int{22050, 24000, 16000, 0}
	mp3RateV25     = [...]int{11025, 12000, 8000, 0}
)

// mp3LazyInfo is what the lazy decoder learns from the file header alone:
// sample rate, total samples and the stream size.
//
// mp3LazyInfo 是懒解码器仅从文件头得知的信息：采样率、总采样数与流大小。
type mp3LazyInfo struct {
	sampleRate   int
	totalSamples int
	size         int64
	exact        bool
}

// mp3NonSeekable hides the reader's Seek method from the MP3 decoder, so the
// decoder skips building its full frame index and starts playing at once.
//
// mp3NonSeekable 对 MP3 解码器隐藏读取器的 Seek 方法，解码器因此跳过全帧索引，
// 立即开始播放。
type mp3NonSeekable struct {
	r io.Reader
}

func (n mp3NonSeekable) Read(p []byte) (int, error) { return n.r.Read(p) }
func (n mp3NonSeekable) Close() error               { return nil }

// lazyMP3 decodes an MP3 from a range stream without reading the whole file:
// the header probe gives the total samples, playback decodes sequentially, and
// a seek estimates the byte offset and scans for the next frame header.
//
// lazyMP3 从范围流解码 MP3 而不读整个文件：头部探测给出总采样数，播放顺序解码，
// 跳转时估算字节偏移并扫描下一个帧头。
type lazyMP3 struct {
	raw     *httpRangeStream
	info    mp3LazyInfo
	current beep.StreamSeekCloser
	base    int
}

// decodeMP3Lazy opens an MP3 on a range stream for lazy seeking. It reports an
// error when the header lacks the rates it needs, so the caller can fall back
// to the full-index decoder.
//
// decodeMP3Lazy 在范围流上以懒定位方式打开 MP3。头部缺少必要信息时报错，
// 调用方可以回退到全索引解码器。
func decodeMP3Lazy(raw *httpRangeStream) (*lazyMP3, beep.Format, error) {
	info, err := parseMP3LazyInfo(raw)
	if err != nil {
		return nil, beep.Format{}, err
	}
	l := &lazyMP3{raw: raw, info: info}
	if err := l.load(0, 0); err != nil {
		return nil, beep.Format{}, err
	}
	format := beep.Format{
		SampleRate:  beep.SampleRate(info.sampleRate),
		NumChannels: 2,
		Precision:   2,
	}
	return l, format, nil
}

// parseMP3LazyInfo reads the first audio frame and its Xing, Info or VBRI tag
// and derives the total samples. Without a tag the size and bitrate estimate
// the length.
//
// parseMP3LazyInfo 读取首个音频帧及其 Xing、Info 或 VBRI 标签并推导总采样数。
// 没有标签时按文件大小与位率估算长度。
func parseMP3LazyInfo(raw *httpRangeStream) (mp3LazyInfo, error) {
	buf, err := readMP3Head(raw, 0)
	if err != nil {
		return mp3LazyInfo{}, err
	}
	start := 0
	if len(buf) >= 10 && string(buf[:3]) == "ID3" {
		size := id3v2TagSize(buf[:10])
		if size >= len(buf) {
			buf, err = readMP3Head(raw, int64(size))
			if err != nil {
				return mp3LazyInfo{}, err
			}
			start = 0
		} else {
			start = size
		}
	}
	for i := start; i+4 <= len(buf); i++ {
		if !mp3FrameHeaderValid(buf[i:]) {
			continue
		}
		info, ok := parseMP3LazyFrame(buf[i:], raw.size)
		if ok {
			return info, nil
		}
	}
	return mp3LazyInfo{}, errors.New("mp3: no usable frame header")
}

// readMP3Head seeks to at and reads up to mp3LazyProbeBytes bytes.
//
// readMP3Head 跳到 at 并读取最多 mp3LazyProbeBytes 字节。
func readMP3Head(raw *httpRangeStream, at int64) ([]byte, error) {
	if _, err := raw.Seek(at, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, mp3LazyProbeBytes)
	n, err := readUpTo(raw, buf)
	if n == 0 {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return buf[:n], nil
}

// parseMP3LazyFrame parses one frame header and its info tag.
//
// parseMP3LazyFrame 解析一个帧头及其信息标签。
func parseMP3LazyFrame(frame []byte, size int64) (mp3LazyInfo, bool) {
	version := (frame[1] >> 3) & 3
	channel := (frame[3] >> 6) & 3
	bitrateIdx := int(frame[2] >> 4)
	rateIdx := int((frame[2] >> 2) & 3)

	var bitrate, sampleRate, samplesPerFrame int
	switch version {
	case 3:
		bitrate, sampleRate, samplesPerFrame = mp3BitrateV1L3[bitrateIdx], mp3RateV1[rateIdx], 1152
	case 2:
		bitrate, sampleRate, samplesPerFrame = mp3BitrateV2L3[bitrateIdx], mp3RateV2[rateIdx], 576
	case 0:
		bitrate, sampleRate, samplesPerFrame = mp3BitrateV2L3[bitrateIdx], mp3RateV25[rateIdx], 576
	default:
		return mp3LazyInfo{}, false
	}
	if bitrate <= 0 || sampleRate <= 0 {
		return mp3LazyInfo{}, false
	}

	sideInfo := 32
	if version == 3 {
		if channel == 3 {
			sideInfo = 17
		}
	} else if channel == 3 {
		sideInfo = 9
	} else {
		sideInfo = 17
	}

	frames := 0
	off := 4 + sideInfo
	if off+8 <= len(frame) {
		tag := string(frame[off : off+4])
		if tag == "Xing" || tag == "Info" {
			flags := binary.BigEndian.Uint32(frame[off+4:])
			pos := off + 8
			if flags&1 != 0 && pos+4 <= len(frame) {
				frames = int(binary.BigEndian.Uint32(frame[pos:]))
			}
		}
	}
	if frames == 0 && len(frame) >= 54 && string(frame[36:40]) == "VBRI" {
		frames = int(binary.BigEndian.Uint32(frame[50:54]))
	}

	total := 0
	exact := frames > 0
	if exact {
		total = frames * samplesPerFrame
	} else {
		seconds := float64(size) * 8 / float64(bitrate*1000)
		total = int(seconds * float64(sampleRate))
	}
	if total <= 0 {
		return mp3LazyInfo{}, false
	}
	return mp3LazyInfo{sampleRate: sampleRate, totalSamples: total, size: size, exact: exact}, true
}

// load positions the range stream at at and opens a fresh sequential decoder
// there, recording base as its logical start sample.
//
// load 把范围流定位到 at 并在此打开新的顺序解码器，记录 base 为其逻辑起始采样。
func (l *lazyMP3) load(base int, at int64) error {
	if l.current != nil {
		_ = l.current.Close()
		l.current = nil
	}
	if _, err := l.raw.Seek(at, io.SeekStart); err != nil {
		return err
	}
	streamer, _, err := mp3.Decode(mp3NonSeekable{r: l.raw})
	if err != nil {
		return err
	}
	l.current = streamer
	l.base = base
	return nil
}

// findMP3Frame scans forward from from for the next valid frame header.
//
// findMP3Frame 从 from 开始向后扫描下一个有效帧头。
func findMP3Frame(raw *httpRangeStream, from int64) (int64, error) {
	for attempt := range mp3LazySyncAttempts {
		at := from + int64(attempt)*mp3LazySyncWindow
		if at >= raw.size {
			break
		}
		if _, err := raw.Seek(at, io.SeekStart); err != nil {
			return 0, err
		}
		buf := make([]byte, mp3LazySyncWindow)
		n, _ := readUpTo(raw, buf)
		for i := 0; i+4 <= n; i++ {
			if mp3FrameHeaderValid(buf[i:]) {
				return at + int64(i), nil
			}
		}
		if n < mp3LazySyncWindow {
			break
		}
	}
	return 0, errors.New("mp3: no sync frame found")
}

// readUpTo reads until buf is full or the source ends.
//
// readUpTo 读到 buf 满或源结束。
func readUpTo(r io.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrNoProgress
		}
	}
	return total, nil
}

func (l *lazyMP3) Stream(samples [][2]float64) (n int, ok bool) {
	if l.current == nil {
		return 0, false
	}
	return l.current.Stream(samples)
}

func (l *lazyMP3) Err() error {
	if l.current == nil {
		return nil
	}
	return l.current.Err()
}

func (l *lazyMP3) Len() int {
	return l.info.totalSamples
}

// LenExact reports whether the length came from a Xing or VBRI frame count
// rather than an estimate. The estimated length is only used for the progress
// bar, never for advancing the queue early.
//
// LenExact 报告长度是否来自 Xing 或 VBRI 的帧数而非估算。估算长度只用于进度条，
// 不会用来提前推进队列。
func (l *lazyMP3) LenExact() bool {
	return l.info.exact
}

func (l *lazyMP3) Position() int {
	if l.current == nil {
		return l.base
	}
	return l.base + l.current.Position()
}

func (l *lazyMP3) Seek(p int) error {
	p = max(p, 0)
	p = min(p, l.info.totalSamples)
	if p == 0 {
		return l.load(0, 0)
	}
	at := int64(float64(l.info.size) * float64(p) / float64(l.info.totalSamples))
	at = max(at, 0)
	at = min(at, l.info.size-1)
	frameAt, err := findMP3Frame(l.raw, at)
	if err != nil {
		return err
	}
	return l.load(p, frameAt)
}

func (l *lazyMP3) Close() error {
	if l.current != nil {
		_ = l.current.Close()
		l.current = nil
	}
	return l.raw.Close()
}
