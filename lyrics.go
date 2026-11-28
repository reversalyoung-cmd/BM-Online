package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dhowden/tag"
	"github.com/mattn/go-runewidth"

	"bm-online/ncm"
)

// indexLyricDir is the lyric cache directory inside the index directory.
//
// indexLyricDir 是索引目录下的歌词缓存目录。
const indexLyricDir = "lyric"

// lyric panel states of the current song.
//
// 当前歌曲的歌词面板状态。
const (
	lyricsIdle = iota
	lyricsLoading
	lyricsNone
	lyricsReady
)

// playerLyrics holds the lyric document of the current song and the load
// bookkeeping of the lyric panel. The generation number drops results that
// belong to an older song.
//
// playerLyrics 保存当前歌曲的歌词文档与歌词面板的加载状态。
// 代号丢弃属于旧歌的过期结果。
type playerLyrics struct {
	state  int
	lines  []ncm.LyricLine
	synced bool
	gen    uint64
}

// lyricRow is one display row of the lyric panel: a translation row follows
// its original line and shares its line index.
//
// lyricRow 是歌词面板的一个显示行：翻译行紧跟其原文行，与其共用行号。
type lyricRow struct {
	text     string
	original bool
	line     int
	start    time.Duration
}

// flattenLyricRows turns lyric lines into display rows. With translations
// enabled every translation follows its original line; without them only the
// original lines remain.
//
// flattenLyricRows 把歌词行展平为显示行。开启翻译时每行翻译紧跟其原文行；
// 关闭后只保留原文行。
func flattenLyricRows(lines []ncm.LyricLine, withTrans bool) []lyricRow {
	rows := make([]lyricRow, 0, len(lines))
	for i, line := range lines {
		rows = append(rows, lyricRow{text: line.Text, original: true, line: i, start: line.Start})
		if withTrans && line.Trans != "" {
			rows = append(rows, lyricRow{text: line.Trans, line: i, start: line.Start})
		}
	}
	return rows
}

// lyricActiveRow returns the row that matches the playback position: the last
// original row whose start time passed, so a translation never steals the
// highlight from its line. It reports -1 before the first line or without
// timestamps.
//
// lyricActiveRow 返回与播放位置匹配的行：最后一个起始时间已过的原文行，
// 翻译行不会抢走所属行的高亮。首行之前或无时间戳时返回 -1。
func lyricActiveRow(rows []lyricRow, pos time.Duration, synced bool) int {
	if !synced {
		return -1
	}
	active := -1
	for i, row := range rows {
		if row.start > pos {
			break
		}
		if row.original {
			active = i
		}
	}
	return active
}

// lyricRowActive reports whether a display row belongs to the active line:
// its original row or its translation.
//
// lyricRowActive 报告显示行是否属于当前行：原文行或其翻译行。
func lyricRowActive(row lyricRow, activeLine int) bool {
	return row.line == activeLine
}

// lyricRowRank orders the display rows by importance around the active line:
// the current line, its translation, the next line, the previous line, the
// context translations and finally the farther lines.
//
// lyricRowRank 按当前行周围的重要性排列显示行：当前行、其翻译、下一句、
// 上一句、上下文翻译，最后是更远的行。
func lyricRowRank(row lyricRow, activeLine int) int {
	d := row.line - activeLine
	switch {
	case d == 0 && row.original:
		return 0
	case d == 0:
		return 1
	case d == 1 && row.original:
		return 2
	case d == -1 && row.original:
		return 3
	case d == 1:
		return 4
	case d == -1:
		return 5
	}
	if d < 0 {
		d = -d
	}
	rank := 6 + 4*(d-2)
	if row.line < activeLine {
		rank += 2
	}
	if !row.original {
		rank++
	}
	return rank
}

// lyricWindowRows picks the visible rows around the current line by
// importance: a narrow window keeps the current line first and drops the
// lower priorities, a taller one adds the context. The chosen rows keep the
// playback order on screen.
//
// lyricWindowRows 按重要性挑选当前行周围的可见行：窗口窄时优先保留当前行，
// 按优先级丢弃，窗口更高时补上下文。选中的行在屏上保持播放顺序。
func lyricWindowRows(rows []lyricRow, active, height int) []lyricRow {
	if height <= 0 {
		return nil
	}
	if active < 0 {
		if len(rows) <= height {
			return rows
		}
		return rows[:height]
	}
	type scored struct {
		idx  int
		rank int
	}
	candidates := make([]scored, 0, len(rows))
	for i, row := range rows {
		candidates = append(candidates, scored{idx: i, rank: lyricRowRank(row, rows[active].line)})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].rank < candidates[j].rank })
	pick := min(height, len(candidates))
	chosen := make([]int, 0, pick)
	for _, candidate := range candidates[:pick] {
		chosen = append(chosen, candidate.idx)
	}
	sort.Ints(chosen)
	out := make([]lyricRow, 0, pick)
	for _, idx := range chosen {
		out = append(out, rows[idx])
	}
	return out
}

// drawLyricsWindow renders the lyric panel centered on the current line. The
// current original keeps the song color and its translation sits one tier
// below it, then the context originals and finally the context translations,
// the closest a terminal gets to a smaller font. Every row of the window is repainted and its blank band
// cleared, so no row of a previous content survives. Unsynced documents show
// their rows from the top without a highlight.
//
// drawLyricsWindow 绘制以当前行居中的歌词面板。当前原文保持歌曲色，当前句的
// 翻译低一层，上下文原文再低一层，上下文翻译在深色档，这是终端能做的最接近
// 小字号的效果。窗口每行重绘并清空本行空白带，旧内容不留残行。无时间戳的
// 文档从顶部显示且无高亮。
func (p *PlayerPage) drawLyricsWindow(top, height, centerCol, maxTextWidth int, colorCode string) {
	if height <= 0 {
		return
	}
	rows := flattenLyricRows(p.lyrics.lines, p.showTrans && lyricTranslationAvailable())
	active := -1
	switch {
	case p.lyrics.state == lyricsLoading:
		rows = []lyricRow{{text: uiText("Loading lyrics...", "歌词加载中...")}}
	case p.lyrics.state == lyricsNone || len(rows) == 0:
		rows = []lyricRow{{text: uiText("No lyrics", "暂无歌词")}}
	default:
		pos := time.Duration(p.currentPositionInMicroseconds()) * time.Microsecond
		active = lyricActiveRow(rows, pos, p.lyrics.synced)
	}
	visible := lyricWindowRows(rows, active, height)
	topOffset := (height - len(visible)) / 2
	activeLine := -1
	if active >= 0 {
		activeLine = rows[active].line
	}
	left := max(centerCol-maxTextWidth/2, 1)
	for i := range height {
		fmt.Printf("\x1b[%d;%dH\x1b[K", top+i, left)
		rowIdx := i - topOffset
		if rowIdx < 0 || rowIdx >= len(visible) {
			continue
		}
		row := visible[rowIdx]
		text := row.text
		if strings.TrimSpace(text) == "" {
			text = "♪"
		}
		text = truncateToWidthFromStart(text, maxTextWidth)
		width := runewidth.StringWidth(text)
		switch {
		case !row.original && lyricRowActive(row, activeLine):
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, max(centerCol-width/2, 1), p.activeTransColorCode(), text)
		case !row.original:
			style := p.transColorCode()
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, max(centerCol-width/2, 1), style, text)
		case lyricRowActive(row, activeLine):
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, max(centerCol-width/2, 1), colorCode, text)
		default:
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, max(centerCol-width/2, 1), p.contextColorCode(), text)
		}
	}
}

// drawSongLine renders one centered line of song text in the song color.
//
// drawSongLine 在歌曲色下绘制一行居中的歌曲文本。
func (p *PlayerPage) drawSongLine(row, centerCol, maxTextWidth int, text string) {
	band := max(maxTextWidth, 1)
	text = truncateToWidthFromStart(text, band)
	width := runewidth.StringWidth(text)
	colorCode := p.getColorCode()
	fmt.Printf("\x1b[%d;%dH\x1b[K", row, max(centerCol-band/2, 1))
	fmt.Printf("\x1b[%d;%dH%s\x1b[1m%s\x1b[0m", row, max(centerCol-width/2, 1), colorCode, text)
}

// lyricCachePath returns the cache file of one song's lyrics.
//
// lyricCachePath 返回一首歌歌词的缓存文件。
func lyricCachePath(id int64) string {
	return filepath.Join(userCacheDir(), "BM-online", "index", indexLyricDir, strconv.FormatInt(id, 10)+".tsv")
}

// loadCachedLyrics reads the cached lyric document of one song.
//
// loadCachedLyrics 读取一首歌的缓存歌词文档。
func loadCachedLyrics(id int64) (ncm.Lyrics, bool) {
	data, err := os.ReadFile(lyricCachePath(id))
	if err != nil {
		return ncm.Lyrics{}, false
	}
	var doc ncm.Lyrics
	for raw := range strings.SplitSeq(string(data), "\n") {
		parts := strings.SplitN(raw, "\t", 3)
		if len(parts) < 2 {
			continue
		}
		ms, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			continue
		}
		line := ncm.LyricLine{Start: time.Duration(ms) * time.Millisecond, Text: parts[1]}
		if len(parts) == 3 {
			line.Trans = parts[2]
		}
		if ms > 0 {
			doc.Synced = true
		}
		doc.Lines = append(doc.Lines, line)
	}
	if len(doc.Lines) == 0 {
		return ncm.Lyrics{}, false
	}
	return doc, true
}

// saveCachedLyrics writes the lyric document of one song so an offline replay
// still shows it.
//
// saveCachedLyrics 写入一首歌的歌词文档，离线重播仍能显示。
func saveCachedLyrics(id int64, doc ncm.Lyrics) {
	path := lyricCachePath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return
	}
	var buf strings.Builder
	for _, line := range doc.Lines {
		buf.WriteString(strconv.FormatInt(int64(line.Start/time.Millisecond), 10))
		buf.WriteByte('\t')
		buf.WriteString(sanitizeField(line.Text))
		buf.WriteByte('\t')
		buf.WriteString(sanitizeField(line.Trans))
		buf.WriteByte('\n')
	}
	os.WriteFile(path, []byte(buf.String()), 0644)
}

// loadLyricsFor loads the lyrics of one song in the background. The
// generation number drops results that belong to an older song, so a burst of
// switches never shows the wrong words.
//
// loadLyricsFor 后台加载一首歌的歌词。代号丢弃属于旧歌的过期结果，
// 连续切歌不会显示错词。
func (p *PlayerPage) loadLyricsFor(songPath string) {
	p.lyrics.gen++
	gen := p.lyrics.gen
	p.lyrics.state = lyricsLoading
	p.lyrics.lines = nil
	go func() {
		var doc ncm.Lyrics
		var err error
		if song, ok := onlineMetaFor(songPath); ok {
			doc, err = p.app.loadSongLyrics(song)
		} else {
			doc, err = embeddedLyrics(songPath)
		}
		p.app.enqueueAction(func() {
			if p.lyrics.gen != gen {
				return
			}
			if err != nil || len(doc.Lines) == 0 {
				p.lyrics.state = lyricsNone
				return
			}
			p.lyrics.state = lyricsReady
			p.lyrics.lines = doc.Lines
			p.lyrics.synced = doc.Synced
			p.app.refreshCurrentView()
		})
	}()
}

// loadSongLyrics returns the lyrics of an online song, preferring the cache so
// an offline replay still shows them. Without network only the cache counts
// and no request is sent.
//
// loadSongLyrics 返回在线歌曲歌词，优先读缓存，离线重播仍能显示。
// 无网络时只认缓存，不发请求。
func (a *App) loadSongLyrics(song ncm.SongItem) (ncm.Lyrics, error) {
	if doc, ok := loadCachedLyrics(song.ID); ok {
		return doc, nil
	}
	if a.offlineMode {
		return ncm.Lyrics{}, ncm.ErrNoLyrics
	}
	doc, err := a.ncmClient.SongLyrics(song.ID)
	if err == nil && len(doc.Lines) > 0 {
		saveCachedLyrics(song.ID, doc)
	}
	return doc, err
}

// embeddedLyrics reads the lyrics embedded in a local audio file.
//
// embeddedLyrics 读取本地音频文件内嵌的歌词。
func embeddedLyrics(songPath string) (ncm.Lyrics, error) {
	f, err := os.Open(songPath)
	if err != nil {
		return ncm.Lyrics{}, err
	}
	defer f.Close()
	meta, err := tag.ReadFrom(f)
	if err != nil {
		return ncm.Lyrics{}, err
	}
	doc := ncm.ParseLyric(meta.Lyrics(), "")
	if len(doc.Lines) == 0 {
		return ncm.Lyrics{}, ncm.ErrNoLyrics
	}
	return doc, nil
}
