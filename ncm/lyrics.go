package ncm

import (
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LyricLine is one lyric row with its start time and an optional translation.
//
// LyricLine 是一行歌词，带起始时间与可选翻译。
type LyricLine struct {
	Start time.Duration
	Text  string
	Trans string
}

// Lyrics is a parsed lyric document. Synced reports whether the rows carry
// timestamps that can follow playback.
//
// Lyrics 是解析后的歌词文档。Synced 报告各行是否带可跟随播放的时间戳。
type Lyrics struct {
	Lines  []LyricLine
	Synced bool
}

// lrcTimePattern matches one LRC time tag with an optional fraction of one to
// three digits.
//
// lrcTimePattern 匹配一个 LRC 时间标签，小数部分 1 至 3 位。
var lrcTimePattern = regexp.MustCompile(`\[(\d{1,2}):(\d{1,2})(?:[.:](\d{1,3}))?\]`)

// SongLyrics fetches the synced lyrics and the translation of one song.
//
// SongLyrics 获取一首歌的同步歌词与翻译。
func (c *Client) SongLyrics(id int64) (Lyrics, error) {
	body, err := c.post("/api/song/lyric", map[string]any{
		"id": id,
		"lv": -1,
		"kv": -1,
		"tv": -1,
	}, false)
	if err != nil {
		return Lyrics{}, err
	}
	lrc := nestedLyric(body, "lrc")
	trans := nestedLyric(body, "tlyric")
	doc := ParseLyric(lrc, trans)
	if len(doc.Lines) == 0 {
		return Lyrics{}, ErrNoLyrics
	}
	return doc, nil
}

// ErrNoLyrics reports that a song has no lyric document at all.
//
// ErrNoLyrics 报告歌曲没有任何歌词文档。
var ErrNoLyrics = errors.New("no lyrics\n\n没有歌词")

// nestedLyric returns the lyric text stored under a response section.
//
// nestedLyric 返回响应小节里的歌词文本。
func nestedLyric(body map[string]any, section string) string {
	obj, _ := body[section].(map[string]any)
	if obj == nil {
		return ""
	}
	text, _ := obj["lyric"].(string)
	return text
}

// ParseLyric parses an LRC document and merges a translation document into it.
// One LRC row may carry several time tags. Rows without any time tag make the
// document plain text: one row per line with a zero start.
//
// ParseLyric 解析 LRC 文档并把翻译文档合并进去。一行 LRC 可带多个时间标签。
// 没有时间标签的行按纯文本处理：每行一条，起始时间为零。
func ParseLyric(lrc, trans string) Lyrics {
	lines := parseLRC(lrc)
	synced := len(lines) > 0
	if !synced {
		for raw := range strings.SplitSeq(lrc, "\n") {
			text := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
			if text == "" {
				continue
			}
			lines = append(lines, LyricLine{Text: text})
		}
	}
	if synced {
		sort.SliceStable(lines, func(i, j int) bool { return lines[i].Start < lines[j].Start })
		mergeLyricTrans(lines, parseLRC(trans))
	}
	return Lyrics{Lines: lines, Synced: synced}
}

// parseLRC turns the time tagged rows of an LRC document into lyric lines. A
// row with several time tags produces one line per tag.
//
// parseLRC 把 LRC 文档里带时间标签的行转成歌词行。
// 一行多个时间标签时每个标签一条。
func parseLRC(data string) []LyricLine {
	var lines []LyricLine
	for raw := range strings.SplitSeq(data, "\n") {
		rest := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		var starts []time.Duration
		for {
			match := lrcTimePattern.FindStringSubmatch(rest)
			if match == nil {
				break
			}
			minutes, _ := strconv.Atoi(match[1])
			seconds, _ := strconv.Atoi(match[2])
			start := time.Duration(minutes)*time.Minute + time.Duration(seconds)*time.Second
			if fraction := match[3]; fraction != "" {
				value, _ := strconv.Atoi(fraction)
				for range 3 - len(fraction) {
					value *= 10
				}
				start += time.Duration(value) * time.Millisecond
			}
			starts = append(starts, start)
			rest = rest[len(match[0]):]
		}
		text := strings.TrimSpace(rest)
		for _, start := range starts {
			lines = append(lines, LyricLine{Start: start, Text: text})
		}
	}
	return lines
}

// mergeLyricTrans copies the translation rows onto the original rows that
// share their start time.
//
// mergeLyricTrans 把翻译行拷贝到起始时间相同的原文行上。
func mergeLyricTrans(lines, trans []LyricLine) {
	if len(trans) == 0 {
		return
	}
	byStart := make(map[int64]string, len(trans))
	for _, line := range trans {
		if line.Text != "" {
			byStart[int64(line.Start)] = line.Text
		}
	}
	for i := range lines {
		if text, ok := byStart[int64(lines[i].Start)]; ok {
			lines[i].Trans = text
		}
	}
}
