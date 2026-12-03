package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dhowden/tag"
	"golang.org/x/term"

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
	lyricsPure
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

// lyricTextBounds returns the visible column bounds of the lyric text band:
// the band is centered on centerCol and at most maxTextWidth wide, and its
// right edge clamps to the terminal width. Text drawn inside these bounds
// never wraps to the next row and never lands on the cover.
//
// lyricTextBounds 返回歌词文本带的可见列范围：文本带以 centerCol 居中、
// 宽度不超过 maxTextWidth，右缘夹到终端宽度。在这两个界限内绘制的文字
// 绝不折到下一行，绝不落到封面上。
func lyricTextBounds(centerCol, maxTextWidth int) (int, int) {
	left := max(centerCol-maxTextWidth/2, 1)
	right := centerCol + maxTextWidth/2
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		right = min(right, w)
	}
	return left, max(right, left-1)
}

// drawLyricsWindow renders the lyric panel centered on the current line. The
// current original keeps the song color and its translation sits one tier
// below it, then the context originals and finally the context translations,
// the closest a terminal gets to a smaller font. Every row of the window is repainted, truncated to the visible text band and its blank band
// cleared, so no row of a previous content survives and no row wraps onto
// the cover. Unsynced documents show their rows from the top without a
// highlight.
//
// drawLyricsWindow 绘制以当前行居中的歌词面板。当前原文保持歌曲色，当前句的
// 翻译低一层，上下文原文再低一层，上下文翻译在深色档，这是终端能做的最接近
// 小字号的效果。窗口每行重绘、按可见文本带截断并清空本行空白带，旧内容不留
// 残行，文字也不折到封面上。无时间戳的文档从顶部显示且无高亮。
func (p *PlayerPage) drawLyricsWindow(top, height, centerCol, maxTextWidth int, colorCode string) {
	if height <= 0 {
		return
	}
	rows := flattenLyricRows(p.lyrics.lines, p.showTrans && lyricTranslationAvailable())
	active := -1
	switch {
	case p.lyrics.state == lyricsLoading:
		rows = []lyricRow{{text: uiText("Loading lyrics...", "歌词加载中...")}}
	case p.lyrics.state == lyricsPure:
		rows = []lyricRow{{text: uiText("Instrumental", "纯音乐")}}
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
	left, right := lyricTextBounds(centerCol, maxTextWidth)
	budget := min(maxTextWidth, right-left+1)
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
		text = truncateToWidthFromStart(text, budget)
		width := cellWidth(text)
		col := min(max(centerCol-width/2, left), right-width+1)
		switch {
		case !row.original && lyricRowActive(row, activeLine):
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, col, p.activeTransColorCode(), text)
		case !row.original:
			style := p.transColorCode()
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, col, style, text)
		case lyricRowActive(row, activeLine):
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, col, colorCode, text)
		default:
			fmt.Printf("\x1b[%d;%dH%s%s\x1b[0m", top+i, col, p.contextColorCode(), text)
		}
	}
}

// drawSongLine renders one centered line of song text in the song color. The
// line is truncated to the visible text band so it never wraps onto the cover.
//
// drawSongLine 在歌曲色下绘制一行居中的歌曲文本。文本按可见文本带截断，
// 绝不折行到封面上。
func (p *PlayerPage) drawSongLine(row, centerCol, maxTextWidth int, text string) {
	band := max(maxTextWidth, 1)
	left, right := lyricTextBounds(centerCol, band)
	budget := min(band, right-left+1)
	text = truncateToWidthFromStart(text, budget)
	width := cellWidth(text)
	col := min(max(centerCol-width/2, left), right-width+1)
	colorCode := p.getColorCode()
	fmt.Printf("\x1b[%d;%dH\x1b[K", row, left)
	fmt.Printf("\x1b[%d;%dH%s\x1b[1m%s\x1b[0m", row, col, colorCode, text)
}

// lyricCachePath returns the cache file of one song's lyrics.
//
// lyricCachePath 返回一首歌歌词的缓存文件。
func lyricCachePath(id int64) string {
	return filepath.Join(userCacheDir(), "BM-online", "index", indexLyricDir, strconv.FormatInt(id, 10)+".tsv")
}

// localSongMeta is the identity of one local song used to find its lyrics
// online: the artist, the title, the album and the length in seconds.
//
// localSongMeta 是本地歌曲在线找歌词用的身份：歌手、歌名、专辑与秒长。
type localSongMeta struct {
	artist  string
	title   string
	album   string
	seconds int
}

// localSongIdentity reads the identity of one local song from its tags and
// falls back to the file name split. The length comes from the caller, which
// holds the playing stream.
//
// localSongIdentity 从标签读取本地歌曲的身份，读不到就用文件名拆分。
// 秒长来自调用方，它握着播放流。
func localSongIdentity(path string, seconds int) localSongMeta {
	meta := localSongMeta{seconds: seconds}
	if f, err := os.Open(path); err == nil {
		if m, err := tag.ReadFrom(f); err == nil {
			meta.title = strings.TrimSpace(m.Title())
			meta.artist = strings.TrimSpace(m.Artist())
			meta.album = strings.TrimSpace(m.Album())
		}
		f.Close()
	}
	if meta.title == "" {
		base := filepath.Base(path)
		if artist, title, _, ok := songNameParts(base); ok {
			meta.artist = artist
			meta.title = title
		} else {
			meta.title = strings.TrimSuffix(base, filepath.Ext(base))
		}
	}
	return meta
}

// lyricMatchMin is the score one candidate must reach before its lyrics count
// as the song's own. A weak match shows nothing rather than a stranger's
// words.
//
// lyricMatchMin 是候选歌词算作本歌所需的最低分。弱匹配宁可空着，
// 也不上陌生人的词。
const lyricMatchMin = 3

// scoreLyricMatch rates one online candidate against the identity of a local
// song: the artist and the title carry two points each, the album one and a
// length within three seconds one.
//
// scoreLyricMatch 按本地歌的身份给在线候选打分：歌手与歌名各两分，
// 专辑一分，秒长差不超过 3 秒加一分。
func scoreLyricMatch(meta localSongMeta, song ncm.SongItem) int {
	score := 0
	if meta.artist != "" && containsFold(song.Artists, meta.artist) {
		score += 2
	}
	if meta.title != "" && containsFold(song.Name, meta.title) {
		score += 2
	}
	if meta.album != "" && containsFold(song.Album, meta.album) {
		score++
	}
	if meta.seconds > 0 && song.Duration > 0 {
		delta := meta.seconds - int(song.Duration/1000)
		if delta < 0 {
			delta = -delta
		}
		if delta <= 3 {
			score++
		}
	}
	return score
}

// containsFold reports whether one string contains the other ignoring case.
//
// containsFold 报告一个字符串是否包含另一个，忽略大小写。
func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// localLyricMapPath returns the file that remembers which online song one
// local file matched, so the next play reads the cache without a new search.
//
// localLyricMapPath 返回记住本地文件命中哪首在线歌曲的文件，
// 下次播放直接读缓存，不再重搜。
func localLyricMapPath() string {
	return filepath.Join(userCacheDir(), "BM-online", "index", indexLyricDir, "local_map.json")
}

// loadLocalLyricID returns the online song id one local file matched earlier.
//
// loadLocalLyricID 返回一个本地文件先前命中的在线歌曲 id。
func loadLocalLyricID(path string) (int64, bool) {
	data, err := os.ReadFile(localLyricMapPath())
	if err != nil {
		return 0, false
	}
	var table map[string]int64
	if json.Unmarshal(data, &table) != nil {
		return 0, false
	}
	id, ok := table[path]
	return id, ok
}

// saveLocalLyricID remembers which online song one local file matched.
//
// saveLocalLyricID 记住一个本地文件命中的在线歌曲。
func saveLocalLyricID(path string, id int64) {
	table := make(map[string]int64)
	if data, err := os.ReadFile(localLyricMapPath()); err == nil {
		_ = json.Unmarshal(data, &table)
	}
	table[path] = id
	data, err := json.Marshal(table)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(localLyricMapPath()), 0755); err != nil {
		return
	}
	_ = os.WriteFile(localLyricMapPath(), data, 0644)
}

// loadLocalLyrics finds the lyrics of one local song: the remembered match
// first, then a fresh search that scores the candidates and caches both the
// lyrics and the match. Nothing is read from the disk tags or sidecar files.
//
// loadLocalLyrics 找一首本地歌的歌词：先读记忆的命中，再重搜，给候选打分，
// 歌词与命中一并入缓存。不读磁盘标签与同目录文件。
func (a *App) loadLocalLyrics(songPath string, seconds int) (ncm.Lyrics, error) {
	if id, ok := loadLocalLyricID(songPath); ok {
		if doc, ok := loadCachedLyrics(id); ok {
			return doc, nil
		}
	}
	if a.offlineModeBg.Load() {
		return ncm.Lyrics{}, fmt.Errorf("no lyrics matched\n\n未找到匹配的歌词")
	}
	meta := localSongIdentity(songPath, seconds)
	doc, id, ok := a.matchOnlineLyrics(meta)
	if !ok {
		return ncm.Lyrics{}, fmt.Errorf("no lyrics matched\n\n未找到匹配的歌词")
	}
	saveCachedLyrics(id, doc)
	saveLocalLyricID(songPath, id)
	return doc, nil
}

// matchOnlineLyrics finds the lyrics of one local song: it searches the online
// catalogue by artist and title and scores the candidates on the artist, the
// album and the length. The winner brings its synced lyrics and translation.
//
// matchOnlineLyrics 找一首本地歌的歌词：按歌手与歌名搜在线曲库，再按歌手、
// 专辑与秒长给候选打分。胜者带来同步歌词与翻译。
func (a *App) matchOnlineLyrics(meta localSongMeta) (ncm.Lyrics, int64, bool) {
	query := strings.TrimSpace(meta.artist + " " + meta.title)
	if query == "" {
		return ncm.Lyrics{}, 0, false
	}
	songs, _, err := a.ncmClient.SearchSongs(query, 10, 0)
	if err != nil {
		return ncm.Lyrics{}, 0, false
	}
	best, bestScore := -1, 0
	for i, song := range songs {
		if score := scoreLyricMatch(meta, song); score > bestScore {
			bestScore = score
			best = i
		}
	}
	if best < 0 || bestScore < lyricMatchMin {
		return ncm.Lyrics{}, 0, false
	}
	doc, err := a.loadSongLyrics(songs[best])
	if err != nil || len(doc.Lines) == 0 {
		return ncm.Lyrics{}, 0, false
	}
	return doc, songs[best].ID, true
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
	p.forceLyrics = false
	p.lyrics.state = lyricsLoading
	p.lyrics.lines = nil
	seconds := 0
	if player := p.app.player; player != nil && p.app.currentSongPath == songPath {
		if rate := int(player.sampleRate); rate > 0 {
			seconds = int(player.streamer.Len()) / rate
		}
	}
	p.app.goSafe("load lyrics", func() {
		var doc ncm.Lyrics
		var err error
		if song, ok := onlineMetaFor(songPath); ok {
			doc, err = p.app.loadSongLyrics(song)
		} else {
			doc, _ = p.app.loadLocalLyrics(songPath, seconds)
		}
		if len(doc.Lines) > 0 {
			doc.Pure = ncm.InstrumentalLines(doc.Lines)
		}
		p.app.enqueueAction(func() {
			if p.lyrics.gen != gen {
				return
			}
			switch {
			case err != nil:
				p.lyrics.state = lyricsNone
			case doc.Pure:
				p.lyrics.state = lyricsPure
			case len(doc.Lines) == 0:
				p.lyrics.state = lyricsNone
			default:
				p.lyrics.state = lyricsReady
				p.lyrics.lines = doc.Lines
				p.lyrics.synced = doc.Synced
			}
			p.app.refreshCurrentView()
		})
	})
}

// loadSongLyrics returns the lyrics of an online song, preferring the cache so
// an offline replay still shows them. Without network only the cache counts
// and no request is sent.
//
// loadSongLyrics 返回在线歌曲歌词，优先读缓存，离线重播仍能显示。
// 无网络时只认缓存，不发请求。
func (a *App) loadSongLyrics(song ncm.SongItem) (ncm.Lyrics, error) {
	if doc, ok := loadCachedLyrics(song.ID); ok {
		doc.Pure = ncm.InstrumentalLines(doc.Lines)
		return doc, nil
	}
	if a.offlineModeBg.Load() {
		return ncm.Lyrics{}, ncm.ErrNoLyrics
	}
	doc, err := a.ncmClient.SongLyrics(song.ID)
	if err == nil && len(doc.Lines) > 0 {
		saveCachedLyrics(song.ID, doc)
	}
	return doc, err
}
