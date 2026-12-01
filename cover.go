package main

import (
	"image"
	"image/draw"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nfnt/resize"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// coverCard is one cached cover render for the cover card name display mode:
// the image sequence, its width in cells and the cell size it was rendered for.
//
// coverCard 是封面卡片模式的一张缓存封面：图像序列、字符宽度与渲染时的
// 单元格尺寸。
type coverCard struct {
	seq          string
	dimSeq       string
	width        int
	cellW, cellH int
}

// coverCardKey identifies one cached cover render: the song path plus the
// palette mode of the terminal encoding.
//
// coverCardKey 标识一张缓存封面：歌曲路径加终端编码的色表模式。
type coverCardKey struct {
	path    string
	uniform bool
}

// terminalCellSize returns the pixel size of one terminal cell from the
// window size, falling back to a conservative guess when the terminal does
// not report pixel dimensions.
//
// terminalCellSize 从窗口尺寸返回一个终端单元格的像素尺寸，终端不报告
// 像素尺寸时用保守估计。
func terminalCellSize() (int, int) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Xpixel == 0 || ws.Ypixel == 0 {
		return 10, 20
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w == 0 || h == 0 {
		return 10, 20
	}
	cellW := int(ws.Xpixel) / w
	cellH := int(ws.Ypixel) / h
	if cellW <= 0 {
		cellW = 10
	}
	if cellH <= 0 {
		cellH = 20
	}
	return cellW, cellH
}

// folderCoverOf returns the cover image file placed inside one directory.
//
// folderCoverOf 返回放在一个目录内的封面图片文件。
func folderCoverOf(dir string) image.Image {
	return getFolderCoverImage(filepath.Join(dir, "_"))
}

// playlistHasSong reports whether one path sits in the published playlist
// snapshot, safe to call from any goroutine.
//
// playlistHasSong 报告路径是否在已发布的播放列表快照内，可从任意协程调用。
func (a *App) playlistHasSong(path string) bool {
	state := a.coverState.Load()
	if state == nil {
		return false
	}
	return state.playlist[path]
}

// folderCoverWalkLimit caps how many songs one directory cover search reads,
// so a folder holding a whole library answers in bounded time instead of
// walking every file of the tree.
//
// folderCoverWalkLimit 限制一次目录封面搜索读取的歌曲数，
// 装着整个音乐库的目录因此在有限时间内给出答案，而不是遍历树上每个文件。
const folderCoverWalkLimit = 20000

// firstEmbeddedCover walks one directory tree and returns the embedded cover
// art picked by the configured folder cover mode: default order, newest
// modified song, or the library sort order. The selected sort puts songs in
// the playlist first. A directory already on the walk path is skipped, so a
// symlink cycle never recurses forever.
//
// firstEmbeddedCover 遍历目录树，按配置的文件夹封面模式返回内嵌封面：
// 默认顺序、最新修改的歌曲，或媒体库排序顺序。选中排序时播放列表中的歌曲优先。
// 已在遍历路径上的目录会被跳过，符号链接成环时不会无限递归。
func (a *App) firstEmbeddedCover(dir string, sortMode int) image.Image {
	type songFile struct {
		path string
		mod  time.Time
	}
	songs := make([]songFile, 0, 64)
	onPath := make(map[string]bool)
	var walk func(string)
	walk = func(path string) {
		real := realDirPath(path)
		if onPath[real] {
			return
		}
		onPath[real] = true
		defer delete(onPath, real)
		for _, libEntry := range readLibraryEntries(path, true) {
			if len(songs) >= folderCoverWalkLimit {
				return
			}
			entryPath := filepath.Join(path, libEntry.entry.Name())
			if libEntry.isDir {
				walk(entryPath)
				continue
			}
			songs = append(songs, songFile{path: entryPath, mod: libEntry.mtime})
		}
	}
	walk(dir)
	mode := 1
	if GlobalConfig != nil {
		mode = GlobalConfig.App.FolderCoverMode
	}
	sort.Slice(songs, func(i, j int) bool {
		switch mode {
		case 1:
			return songs[i].mod.After(songs[j].mod)
		case 2:
			switch sortMode {
			case 1:
				return songs[i].mod.After(songs[j].mod)
			case 2:
				si := a.playlistHasSong(songs[i].path)
				sj := a.playlistHasSong(songs[j].path)
				if si != sj {
					return si
				}
			}
		}
		return songs[i].path < songs[j].path
	})
	for _, s := range songs {
		if img := getCoverFromAudioFile(s.path); img != nil {
			return img
		}
	}
	return nil
}

// coverImageFor returns the cover image of one song or directory. An online
// placeholder path takes its cover from the online cover cache. Songs use
// the embedded art, directories prefer the folder cover image when enabled and
// otherwise fall back to the song picked by the folder cover mode. Both end at
// the default cover.
//
// coverImageFor 返回一首歌或目录的封面。在线占位路径的封面取自在线封面缓存。
// 歌曲用内嵌封面，目录在启用时优先用文件夹封面图，否则回退到按文件夹封面模式
// 选出的歌曲封面。两者最终回退默认封面。
func (a *App) coverImageFor(songPath string, sortMode int) image.Image {
	if info, err := os.Stat(songPath); err == nil && info.IsDir() {
		if GlobalConfig != nil && GlobalConfig.App.FolderCoverImage {
			if img := folderCoverOf(songPath); img != nil {
				return img
			}
		}
		if img := a.firstEmbeddedCover(songPath, sortMode); img != nil {
			return img
		}
	} else {
		if onlineCoverFileFor != nil {
			if cached := onlineCoverFileFor(songPath); cached != "" {
				if img, err := loadImageFile(cached); err == nil {
					return img
				}
			}
		}
		if img := getCoverFromAudioFile(songPath); img != nil {
			return img
		}
		if GlobalConfig != nil && GlobalConfig.App.EnableFolderCovers {
			if img := getFolderCoverImage(songPath); img != nil {
				return img
			}
		}
	}
	if path := getDefaultCoverPath(); path != "" {
		if img, err := loadImageFile(path); err == nil {
			return img
		}
	}
	return nil
}

// coverKeyImage returns the cover image behind one cover key from the online
// cover cache. With wantDefault it falls back to the default cover the way
// coverImageFor does when no cover is cached.
//
// coverKeyImage 从在线封面缓存返回封面键背后的封面图片。wantDefault 为真时
// 按 coverImageFor 的方式回退默认封面。
func coverKeyImage(key string, wantDefault bool) image.Image {
	if file := cachedCoverFile(key); file != "" {
		if img, err := loadImageFile(file); err == nil {
			return img
		}
		dropBrokenCover(file)
	}
	if !wantDefault {
		return nil
	}
	if path := getDefaultCoverPath(); path != "" {
		if img, err := loadImageFile(path); err == nil {
			return img
		}
	}
	return nil
}

// onlineCoverExpected reports whether the real cover of one path comes from
// the online cover download: the path hides an online song record with a cover
// address, so a fallback picture is only a stand-in until the download lands.
//
// onlineCoverExpected 报告一个路径的真封面是否来自在线封面下载：路径背后是
// 带封面地址的在线歌曲记录，下载落地前的兜底图只是替身。
func onlineCoverExpected(path string) bool {
	if onlineMetaFor == nil {
		return false
	}
	song, ok := onlineMetaFor(path)
	return ok && song.CoverURL != ""
}

// coverCardCellWidth returns the width in cells one cover occupies in the
// cover card name display mode.
//
// coverCardCellWidth 返回封面卡片模式下一张封面占用的字符宽度。
func coverCardCellWidth(cellW, cellH int) int {
	pixelCover := cellH * 8 / 3
	return (pixelCover + cellW - 1) / cellW
}

// coverCardTopPad returns the vertical offset that centers the visible cover
// cards in the listing area when its height is not a multiple of the card
// height.
//
// coverCardTopPad 返回可见封面卡片在列表区的垂直偏移，
// 用于列表区高度不是卡片高度整数倍时居中显示。
func coverCardTopPad(listHeight int) int {
	return (listHeight % 3) / 2
}

// renderCoverCardImage renders one cover image as a cover card of the given
// cell size: the square center crop fills the pixel cover and the canvas
// holds both the plain and the darkened sequence, so the dimmed preview and
// the active column share one render.
//
// renderCoverCardImage 把封面图片渲染成指定单元格尺寸的封面卡片：居中方形
// 裁剪填满像素封面，画布同时保留普通与暗化序列，暗化预览与当前列共用一次
// 渲染。
func renderCoverCardImage(img image.Image, cellW, cellH int, uniform bool) coverCard {
	pixelCover := cellH * 8 / 3
	top := cellH * 2 / 3
	card := coverCard{cellW: cellW, cellH: cellH}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	square := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(square, square.Bounds(), img, image.Point{X: b.Min.X + (b.Dx()-side)/2, Y: b.Min.Y + (b.Dy()-side)/2}, draw.Src)
	scaled := resize.Thumbnail(uint(pixelCover), uint(pixelCover), square, resize.Bilinear)
	cropped := image.NewRGBA(image.Rect(0, 0, pixelCover, pixelCover))
	draw.Draw(cropped, cropped.Bounds(), scaled, scaled.Bounds().Min, draw.Src)
	sw := pixelCover
	sh := pixelCover
	canvasW := (sw + cellW - 1) / cellW * cellW
	canvasH := top + sh
	canvas := image.NewRGBA(image.Rect(0, 0, canvasW, canvasH))
	draw.Draw(canvas, image.Rect(0, top, sw, top+sh), cropped, cropped.Bounds().Min, draw.Over)
	var seq strings.Builder
	if err := renderImageTo(&seq, canvas, 0, 0, uniform); err == nil {
		card.seq = seq.String()
		card.width = canvasW / cellW
		var dimSeq strings.Builder
		dimmed := image.NewRGBA(canvas.Bounds())
		draw.Draw(dimmed, dimmed.Bounds(), canvas, canvas.Bounds().Min, draw.Src)
		darkenImage(dimmed)
		if err := renderImageTo(&dimSeq, dimmed, 0, 0, uniform); err == nil {
			card.dimSeq = dimSeq.String()
		}
	}
	if card.width <= 0 {
		card.width = coverCardCellWidth(cellW, cellH)
	}
	return card
}

// coverCardFor returns the cached cover render of one song at the card size,
// rendering and caching it on a miss. The cache keeps both the plain and the
// darkened sequence so the dimmed preview and the active column share one
// render.
//
// coverCardFor 返回一首歌卡片尺寸的缓存封面，未命中时渲染并缓存。
// 缓存同时保存普通与暗化序列，使暗化预览与当前列共用一次渲染。
func (a *App) coverCardFor(songPath string, cellW, cellH int, uniform bool, sortMode int) coverCard {
	key := coverCardKey{path: songPath, uniform: uniform}
	a.coverMu.Lock()
	if card, ok := a.coverCards[key]; ok && card.cellW == cellW && card.cellH == cellH {
		a.coverMu.Unlock()
		return card
	}
	a.coverMu.Unlock()

	gen := a.coverGen.Load()
	card := coverCard{cellW: cellW, cellH: cellH}
	if img := a.coverImageFor(songPath, sortMode); img != nil {
		card = renderCoverCardImage(img, cellW, cellH, uniform)
	}
	if card.width <= 0 {
		card.width = coverCardCellWidth(cellW, cellH)
	}
	a.coverMu.Lock()
	if a.coverGen.Load() == gen {
		a.coverCards[key] = card
	}
	a.coverMu.Unlock()
	return card
}

// coverCardAsync returns the cached cover render immediately and schedules a
// background render plus one collapsed repaint on a miss, so drawing never
// stalls on cover extraction.
//
// coverCardAsync 立即返回缓存封面，未命中时调度后台渲染并合并重绘一次，
// 绘制永不因封面提取而卡顿。
func (a *App) coverCardAsync(songPath string, cellW, cellH int, dim, uniform bool, sortMode int) coverCard {
	key := coverCardKey{path: songPath, uniform: uniform}
	a.coverMu.Lock()
	card, ok := a.coverCards[key]
	if ok && card.cellW == cellW && card.cellH == cellH {
		a.coverMu.Unlock()
		if dim {
			card.seq = card.dimSeq
		}
		return card
	}
	if a.coverPending[key] {
		a.coverMu.Unlock()
		return coverCard{width: coverCardCellWidth(cellW, cellH), cellW: cellW, cellH: cellH}
	}
	a.coverPending[key] = true
	a.coverMu.Unlock()
	a.goSafe("cover card render", func() {
		a.coverSem <- struct{}{}
		defer func() { <-a.coverSem }()
		a.coverCardFor(songPath, cellW, cellH, uniform, sortMode)
		a.coverMu.Lock()
		delete(a.coverPending, key)
		a.coverMu.Unlock()
		a.requestRedraw()
	})
	return coverCard{width: coverCardCellWidth(cellW, cellH), cellW: cellW, cellH: cellH}
}

// coverCardByKey returns the card render of one cover key; dim produces the
// darkened variant. A missing cover yields a fixed width blank slot.
// wantDefault false means no default cover fallback: the slot stays blank
// until the cover lands.
//
// coverCardByKey 返回一个封面键的卡片渲染，dim 产出暗化序列。未就绪时返回
// 固定宽度的空占位。wantDefault 为 false 时不回退默认封面，占位留白等封面落地。
func (a *App) coverCardByKey(key string, cellW, cellH int, dim, uniform, wantDefault bool) coverCard {
	cacheKey := coverCardKey{path: key, uniform: uniform}
	a.coverMu.Lock()
	card, ok := a.coverCards[cacheKey]
	if ok && card.cellW == cellW && card.cellH == cellH {
		a.coverMu.Unlock()
		if dim {
			card.seq = card.dimSeq
		}
		return card
	}
	a.coverMu.Unlock()

	gen := a.coverGen.Load()
	card = coverCard{cellW: cellW, cellH: cellH}
	if img := coverKeyImage(key, wantDefault); img != nil {
		card = renderCoverCardImage(img, cellW, cellH, uniform)
	}
	if card.width <= 0 {
		card.width = coverCardCellWidth(cellW, cellH)
	}
	a.coverMu.Lock()
	if a.coverGen.Load() == gen {
		a.coverCards[cacheKey] = card
	}
	a.coverMu.Unlock()
	if dim {
		card.seq = card.dimSeq
	}
	return card
}

// coverCardByKeyAsync works like coverCardByKey and schedules the render in
// the background on a miss with one collapsed repaint. It returns the
// placeholder at once.
//
// coverCardByKeyAsync 同 coverCardByKey。未命中时安排后台渲染并合并重绘一次，
// 立即返回占位。
func (a *App) coverCardByKeyAsync(key string, cellW, cellH int, dim, uniform, wantDefault bool) coverCard {
	cacheKey := coverCardKey{path: key, uniform: uniform}
	a.coverMu.Lock()
	card, ok := a.coverCards[cacheKey]
	if ok && card.cellW == cellW && card.cellH == cellH {
		a.coverMu.Unlock()
		if dim {
			card.seq = card.dimSeq
		}
		return card
	}
	if a.coverPending[cacheKey] {
		a.coverMu.Unlock()
		return coverCard{width: coverCardCellWidth(cellW, cellH), cellW: cellW, cellH: cellH}
	}
	a.coverPending[cacheKey] = true
	a.coverMu.Unlock()
	a.goSafe("cover key render", func() {
		a.coverSem <- struct{}{}
		defer func() { <-a.coverSem }()
		a.coverCardByKey(key, cellW, cellH, false, uniform, wantDefault)
		a.coverMu.Lock()
		delete(a.coverPending, cacheKey)
		a.coverMu.Unlock()
		a.requestRedraw()
	})
	return coverCard{width: coverCardCellWidth(cellW, cellH), cellW: cellW, cellH: cellH}
}

// darkenImage multiplies every pixel with a constant factor so the render
// matches dimmed text in the terminal.
//
// darkenImage 把每个像素乘以固定系数，使渲染效果与终端内的淡化文本一致。
func darkenImage(img *image.RGBA) {
	pix := img.Pix
	for i := 0; i+3 < len(pix); i += 4 {
		pix[i] = pix[i] / 3 * 2
		pix[i+1] = pix[i+1] / 3 * 2
		pix[i+2] = pix[i+2] / 3 * 2
	}
}

// dropCoverCardCache forgets the cached cover render of one song and any
// render in flight for it, so the next draw re-renders with the cover file
// that just landed. It reports whether a cached render was dropped.
//
// dropCoverCardCache 忘掉一首歌的缓存封面与在途渲染，下一次绘制用刚落地的
// 封面文件重新渲染。返回是否真的丢掉了缓存渲染。
func (a *App) dropCoverCardCache(path string) bool {
	a.coverMu.Lock()
	defer a.coverMu.Unlock()
	a.coverGen.Add(1)
	dropped := false
	for _, uniform := range []bool{true, false} {
		key := coverCardKey{path: path, uniform: uniform}
		if _, ok := a.coverCards[key]; ok {
			dropped = true
		}
		delete(a.coverCards, key)
		delete(a.coverPending, key)
	}
	return dropped
}

// coverCardSongText returns the two display lines of one song in the cover
// card mode: the title above the artist and the album. The tag title stands
// unless the split file name carries a wider one. Metadata is read
// asynchronously so drawing never stalls on audio files.
//
// coverCardSongText 返回封面卡片模式下一首歌的两行显示文本：歌名在上，
// 歌手与专辑在下。标签歌名让位于更宽的文件名拆分歌名。元数据异步读取，
// 绘制不阻塞。
func (a *App) coverCardSongText(name, path string) (string, string) {
	title, artist, album := a.songMetadataAsync(path)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if _, fileTitle, _, ok := songNameParts(name); ok && cellWidth(fileTitle) > cellWidth(title) {
		title = fileTitle
	}
	sub := artist
	if album != "" {
		if sub != "" {
			sub += " - "
		}
		sub += album
	}
	return title, sub
}

// prefetchCoverCards renders the covers of upcoming rows in the background so
// scrolling into them does not stall on cover extraction and encoding.
//
// prefetchCoverCards 在后台渲染后续行的封面，滚到它们时不再因封面提取与
// 编码而卡顿。
func (a *App) prefetchCoverCards(paths []string, cellW, cellH int, uniform bool, sortMode int) {
	key := coverCardKey{uniform: uniform}
	missing := make([]string, 0, len(paths))
	a.coverMu.Lock()
	for _, path := range paths {
		key.path = path
		if _, ok := a.coverCards[key]; !ok && !a.coverPending[key] {
			missing = append(missing, path)
		}
	}
	a.coverMu.Unlock()
	if len(missing) == 0 {
		return
	}
	a.goSafe("cover card prefetch", func() {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for _, path := range missing {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				getSongMetadata(path)
				a.coverCardFor(path, cellW, cellH, uniform, sortMode)
			}()
		}
		wg.Wait()
	})
}

// prefetchCoverCardsByKey renders the cards of one batch of keys in the
// background and requests the missing covers at playlist priority.
//
// prefetchCoverCardsByKey 后台预渲染一批键的卡片，缺封面的键按播放列表档请求下载。
func (a *App) prefetchCoverCardsByKey(keys []string, cellW, cellH int, uniform bool) {
	key := coverCardKey{uniform: uniform}
	missing := make([]string, 0, len(keys))
	a.coverMu.Lock()
	for _, coverKey := range keys {
		key.path = coverKey
		if _, ok := a.coverCards[key]; !ok && !a.coverPending[key] {
			missing = append(missing, coverKey)
		}
	}
	a.coverMu.Unlock()
	if len(missing) > 0 {
		a.goSafe("cover key prefetch", func() {
			var wg sync.WaitGroup
			sem := make(chan struct{}, 4)
			for _, coverKey := range missing {
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-sem }()
					a.coverCardByKey(coverKey, cellW, cellH, false, uniform, false)
				}()
			}
			wg.Wait()
		})
	}
	wanted := make([]string, 0, len(keys))
	for _, coverKey := range keys {
		if cachedCoverFile(coverKey) == "" {
			wanted = append(wanted, coverKey)
		}
	}
	if len(wanted) == 0 {
		return
	}
	a.enqueueAction(func() {
		for _, coverKey := range wanted {
			if cachedCoverFile(coverKey) != "" {
				continue
			}
			if url := a.resolveCoverKeyURL(coverKey); url != "" {
				requestCoverByKey(coverKey, url, coverPriPlaylist)
			}
		}
	})
}
