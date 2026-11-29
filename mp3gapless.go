package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/mp3"
)

// MP3 gapless metadata limits: the synthesis filterbank delay the LAME tag
// leaves out, how far the parser scans for the first audio frame, and how
// many bytes of that frame the parser reads.
//
// MP3 间隙元数据的常量：LAME 标签不含的合成滤波器组延迟、
// 解析器搜索首个音频帧的范围，以及解析器读取该帧的字节数。
const (
	mp3SynthDelay = 529
	mp3SyncScan   = 64 << 10
	mp3FrameProbe = 256
)

// mp3Trim holds the samples a gapless decoder must drop: the silent header
// frame, the encoder delay and the synthesis delay at the start, the encoder
// padding at the end.
//
// mp3Trim 保存无缝解码器必须丢弃的采样：开头的静音头帧、编码器延迟与合成
// 延迟，结尾的编码器填充。
type mp3Trim struct {
	skip    int
	padding int
}

// decodeMP3Gapless decodes MP3 and trims the encoder delay and the end
// padding that the Xing or Info header marks as outside the track, so two
// MP3 files played back to back join without the decoder silence between
// them.
//
// decodeMP3Gapless 解码 MP3，并裁掉 Xing 或 Info 头标记为轨道之外的编码器
// 延迟与尾部填充，使两首 MP3 首尾相接时没有解码静音。
func decodeMP3Gapless(rc io.ReadCloser) (beep.StreamSeekCloser, beep.Format, error) {
	trim := readMP3Trim(rc)
	dec, format, err := mp3.Decode(rc)
	if err != nil {
		return nil, beep.Format{}, err
	}
	return applyMP3Trim(dec, trim), format, nil
}

// readMP3Trim reads the gapless metadata at the start of the source and
// returns the reader to its start position. Sources that cannot seek give up
// the metadata and play the file untrimmed.
//
// readMP3Trim 读取源开头的间隙元数据，并把读取位置恢复到起点。
// 不可定位的源放弃元数据，按未裁剪方式播放。
func readMP3Trim(rc io.ReadCloser) mp3Trim {
	s, ok := rc.(io.ReadSeeker)
	if !ok {
		return mp3Trim{}
	}
	start, err := s.Seek(0, io.SeekCurrent)
	if err != nil {
		return mp3Trim{}
	}
	trim := parseMP3Trim(s)
	if _, err := s.Seek(start, io.SeekStart); err != nil {
		return mp3Trim{}
	}
	return trim
}

// id3v2TagSize returns the full size of the ID3v2 tag whose 10 byte header
// is hdr.
//
// id3v2TagSize 返回头 10 字节为 hdr 的 ID3v2 标签完整大小。
func id3v2TagSize(hdr []byte) int {
	size := int(hdr[6]&0x7f)<<21 | int(hdr[7]&0x7f)<<14 | int(hdr[8]&0x7f)<<7 | int(hdr[9]&0x7f)
	size += 10
	if hdr[5]&0x10 != 0 {
		size += 10
	}
	return size
}

// parseMP3Trim skips the ID3v2 tag, finds the first audio frame and parses
// its gapless metadata. It returns the zero value when the file has none.
//
// parseMP3Trim 跳过 ID3v2 标签，找到首个音频帧并解析其间隙元数据。
// 文件没有元数据时返回零值。
func parseMP3Trim(r io.Reader) mp3Trim {
	var hdr [10]byte
	n, err := io.ReadFull(r, hdr[:])
	if n == 0 || (err != nil && err != io.ErrUnexpectedEOF) {
		return mp3Trim{}
	}
	var src io.Reader
	if n == len(hdr) && string(hdr[:3]) == "ID3" {
		size := id3v2TagSize(hdr[:])
		if s, ok := r.(io.ReadSeeker); ok {
			if _, err := s.Seek(int64(size-len(hdr)), io.SeekCurrent); err != nil {
				return mp3Trim{}
			}
			src = s
		} else {
			if size > mp3SyncScan {
				return mp3Trim{}
			}
			if _, err := io.CopyN(io.Discard, r, int64(size-len(hdr))); err != nil {
				return mp3Trim{}
			}
			src = r
		}
	} else {
		src = io.MultiReader(bytes.NewReader(hdr[:n]), r)
	}
	br := bufio.NewReaderSize(src, 4096)
	for range mp3SyncScan {
		head, err := br.Peek(4)
		if err != nil {
			return mp3Trim{}
		}
		if mp3FrameHeaderValid(head) {
			frame, _ := br.Peek(mp3FrameProbe)
			return parseMP3FrameTrim(frame)
		}
		if _, err := br.Discard(1); err != nil {
			return mp3Trim{}
		}
	}
	return mp3Trim{}
}

// mp3FrameHeaderValid reports whether h starts a Layer III frame header.
//
// mp3FrameHeaderValid 报告 h 是否以 Layer III 帧头开始。
func mp3FrameHeaderValid(h []byte) bool {
	if len(h) < 4 || h[0] != 0xff || h[1]&0xe0 != 0xe0 {
		return false
	}
	version := (h[1] >> 3) & 3
	layer := (h[1] >> 1) & 3
	bitrate := h[2] >> 4
	rate := (h[2] >> 2) & 3
	return version != 1 && layer == 1 && bitrate != 0 && bitrate != 15 && rate != 3
}

// parseMP3FrameTrim parses the Xing, Info or VBRI header and the LAME tag of
// the first frame. frame starts at the frame header.
//
// parseMP3FrameTrim 解析首帧的 Xing、Info 或 VBRI 头与 LAME 标签。
// frame 从帧头开始。
func parseMP3FrameTrim(frame []byte) mp3Trim {
	if !mp3FrameHeaderValid(frame) {
		return mp3Trim{}
	}
	mpeg1 := (frame[1]>>3)&3 == 3
	mono := frame[3]>>6 == 3
	samplesPerFrame := 576
	sideInfo := 9
	switch {
	case mpeg1 && mono:
		samplesPerFrame, sideInfo = 1152, 17
	case mpeg1:
		samplesPerFrame, sideInfo = 1152, 32
	case !mono:
		sideInfo = 17
	}

	if len(frame) >= 40 && string(frame[36:40]) == "VBRI" {
		return mp3Trim{skip: samplesPerFrame}
	}

	off := 4 + sideInfo
	if len(frame) < off+8 {
		return mp3Trim{}
	}
	if tag := string(frame[off : off+4]); tag != "Xing" && tag != "Info" {
		return mp3Trim{}
	}
	trim := mp3Trim{skip: samplesPerFrame}
	flags := binary.BigEndian.Uint32(frame[off+4:])
	off += 8
	if flags&1 != 0 {
		off += 4
	}
	if flags&2 != 0 {
		off += 4
	}
	if flags&4 != 0 {
		off += 100
	}
	if flags&8 != 0 {
		off += 4
	}
	if len(frame) < off+24 {
		return trim
	}
	switch string(frame[off : off+4]) {
	case "LAME", "Lavf", "Lavc":
	default:
		return trim
	}

	b := frame[off+21 : off+24]
	delay := int(b[0])<<4 | int(b[1])>>4
	padding := int(b[1]&0x0f)<<8 | int(b[2])
	trim.skip += delay + mp3SynthDelay
	trim.padding = max(padding-mp3SynthDelay, 0)
	return trim
}

// applyMP3Trim hides the samples that the gapless metadata marks as outside
// the track. It returns the source unchanged when there is nothing to trim or
// the trim does not fit the source.
//
// applyMP3Trim 隐藏间隙元数据标记为轨道之外的采样。
// 无可裁剪或裁剪超出源长度时原样返回源。
func applyMP3Trim(d beep.StreamSeekCloser, trim mp3Trim) beep.StreamSeekCloser {
	if trim.skip == 0 && trim.padding == 0 {
		return d
	}
	length := 0
	if n := d.Len(); n > 0 {
		length = n - trim.skip - trim.padding
		if length <= 0 {
			return d
		}
	}
	buf := make([][2]float64, 512)
	for left := trim.skip; left > 0; {
		n, ok := d.Stream(buf[:min(left, len(buf))])
		left -= n
		if !ok {
			break
		}
	}
	return &mp3TrimDecoder{src: d, skip: trim.skip, length: length}
}

// mp3TrimDecoder reports only the track samples: Len, Position and Seek
// count from the first kept sample and stop before the padding.
//
// mp3TrimDecoder 只报告轨道采样：Len、Position、Seek 从第一个保留采样起算，
// 在填充之前结束。
type mp3TrimDecoder struct {
	src    beep.StreamSeekCloser
	skip   int
	length int
	pos    int
}

// Stream copies the track samples and hides the padding at the end.
//
// Stream 复制轨道采样，隐藏结尾的填充。
func (d *mp3TrimDecoder) Stream(samples [][2]float64) (int, bool) {
	if d.length > 0 {
		left := d.length - d.pos
		if left <= 0 {
			return 0, false
		}
		if len(samples) > left {
			samples = samples[:left]
		}
	}
	n, ok := d.src.Stream(samples)
	d.pos += n
	return n, ok
}

// Len returns the number of track samples, or the trimmed source length when
// the source length is unknown.
//
// Len 返回轨道采样数；源长度未知时返回裁剪后的源长度。
func (d *mp3TrimDecoder) Len() int {
	if d.length > 0 {
		return d.length
	}
	return max(d.src.Len()-d.skip, 0)
}

// Position returns the number of track samples played so far.
//
// Position 返回已播放的轨道采样数。
func (d *mp3TrimDecoder) Position() int {
	return d.pos
}

// Err returns the last decode error of the source decoder.
//
// Err 返回源解码器的最近一次解码错误。
func (d *mp3TrimDecoder) Err() error {
	return d.src.Err()
}

// Close closes the source decoder.
//
// Close 关闭源解码器。
func (d *mp3TrimDecoder) Close() error {
	return d.src.Close()
}

// Seek moves to a track sample position inside the kept range. A position at
// or past the end clamps to the kept length, so a seek rounded past the end
// still lands and the stream keeps playing instead of failing forever.
//
// Seek 跳到保留范围内的轨道采样位置。超过末尾的位置收回到保留长度，
// 舍入越界的跳转仍然落地，流继续播放而不是永久失败。
func (d *mp3TrimDecoder) Seek(p int) error {
	p = max(p, 0)
	if d.length > 0 {
		p = min(p, d.length)
	}
	if err := d.src.Seek(p + d.skip); err != nil {
		return err
	}
	d.pos = p
	return nil
}
