package main

import (
	"fmt"
	"image"
	"image/draw"
	"os"
	"sync"
	"time"

	"github.com/nfnt/resize"
	"golang.org/x/term"
)

// LayoutType represents the type of player layout.
//
// LayoutType 表示播放器布局类型。
type LayoutType int

const (
	LayoutNothing       LayoutType = iota // No content displayed
	LayoutTextOnly                        // Only text (title/artist/album)
	LayoutInfoOnly                        // Centered image without text
	LayoutWideRightText                   // Wide terminal: image left, text right
	_
	LayoutWideImageOnly // Wide terminal: centered image only
	LayoutNarrow        // Normal narrow terminal: image top, text bottom
	LayoutSwitchText    // Switchable: centered text + progress
	LayoutSwitchImage   // Switchable: centered image only
	LayoutSwitchNarrow  // Switchable: image top, text bottom (centered)
)

// Thresholds shared by the layout choice and the drawing steps.
//
// 布局判定与绘制步骤共用的阈值。
const (
	minLayoutWidth        = 23
	minLayoutHeight       = 5
	minImageLayoutHeight  = 13
	minSwitchTextHeight   = 10
	wideTerminalMinWidth  = 100
	wideTerminalAspect    = 2.2
	wideTerminalMaxHeight = 20
	wideTextPanelWidth    = 30
	narrowSongTextRows    = 3
	narrowBlockFixedRows  = 4
	narrowMinTextRows     = 5
	narrowMinGap          = 5
	narrowMaxGap          = 8
	progressBarPad        = 5
	widePanelGap          = 5
	lyricNameGapRows      = 2
	minProgressBarWidth   = 10
	minImagePixels        = 10
	textOnlyBlockHeight   = 5
	switchTextBlockHeight = 7
	rightPanelMinHeight   = 5
	layoutIndicatorTicks  = 2
)

// isWideTerminal checks if the current terminal is considered wide.
// A terminal is wide if its width reaches wideTerminalMinWidth and its aspect
// ratio exceeds wideTerminalAspect, or when it is shorter than wideTerminalMaxHeight.
//
// isWideTerminal 检查当前终端是否被认为是宽终端。
// 宽终端的条件是宽度达到 wideTerminalMinWidth 且宽高比超过 wideTerminalAspect，
// 或者高度低于 wideTerminalMaxHeight。
func isWideTerminal(w, h int) bool {
	return w >= wideTerminalMinWidth && (float64(w)/float64(h) > wideTerminalAspect || h < wideTerminalMaxHeight)
}

// configLayoutToOverride converts a config layout value to an overrideLayout value.
// 0 = auto (-1), 1 = narrow (LayoutSwitchNarrow), 2 = text (LayoutSwitchText),
// 3 = image (LayoutSwitchImage).
//
// configLayoutToOverride 将配置布局值转换为 overrideLayout 值。
// 0 = 自动(-1), 1 = 窄屏样式(LayoutSwitchNarrow), 2 = 文本(LayoutSwitchText),
// 3 = 封面(LayoutSwitchImage)。
func configLayoutToOverride(configValue int) int {
	switch configValue {
	case 1:
		return int(LayoutSwitchNarrow)
	case 2:
		return int(LayoutSwitchText)
	case 3:
		return int(LayoutSwitchImage)
	default:
		return -1
	}
}

// resolveInitialLayout resolves the initial overrideLayout value from the
// configuration. For the "memory" mode it loads the saved layout instead.
//
// resolveInitialLayout 从配置解析初始 overrideLayout 值。
// “记忆”模式下改为加载已保存的布局。
func resolveInitialLayout() int {
	if GlobalConfig.App.DefaultLayout == 4 {
		savedLayout, err := LoadOverrideLayout()
		if err != nil {
			l.Warnf("Could not load saved layout: %v\n\n无法加载已保存的布局: %v", err, err)
			return -1
		}
		return savedLayout
	}

	return configLayoutToOverride(GlobalConfig.App.DefaultLayout)
}

// LayoutMetrics holds the metrics used to determine layout.
//
// LayoutMetrics 存储用于判断布局的指标。
type LayoutMetrics struct {
	// Terminal dimensions / 终端尺寸
	W int
	H int

	// Layout flags / 布局标志
	IsWideTerminal bool
}

// LayoutPosition holds the calculated position for image rendering.
//
// LayoutPosition 存储计算后的图片渲染位置。
type LayoutPosition struct {
	StartCol int
	StartRow int
	Width    int
	Height   int
}

// progressBarWidth returns the progress bar width shared by every layout for
// the given terminal width: the configured progress_bar_width shrunk on
// terminals too narrow for it. The width never depends on the song metadata,
// so a short song keeps the same bar and cover as a long one.
//
// progressBarWidth 返回给定终端宽度下所有布局共用的进度条宽度，即配置项
// progress_bar_width，终端过窄时随终端收缩。宽度不随歌曲元数据变化，
// 短歌的进度条与封面和长歌保持一致。
func progressBarWidth(w int) int {
	return max(min(GlobalConfig.App.ProgressBarWidth, w-2*progressBarPad), minProgressBarWidth)
}

// collectMetrics gathers all metrics needed for layout determination.
//
// collectMetrics 收集布局判断所需的所有指标。
func (p *PlayerPage) collectMetrics(w, h int) LayoutMetrics {
	showNothing := w < minLayoutWidth || h < minLayoutHeight
	showTextOnly := h < minImageLayoutHeight
	wide := isWideTerminal(w, h) && !showNothing && !showTextOnly

	return LayoutMetrics{
		W:              w,
		H:              h,
		IsWideTerminal: wide,
	}
}

// narrowCoverTooSmall reports whether the cover would shrink below three
// fifths of the progress bar width in the narrow layouts, where the metadata
// block squeezes it. Callers then fall back to the cover-only layout so a
// tiny cover with text never reaches the screen.
//
// narrowCoverTooSmall 报告窄屏布局下封面是否会缩到进度条宽度的五分之三以下，
// 即被元数据块挤小时的情况。调用方随即回退到只显示封面的布局，
// 避免小封面配文字的版面上屏。
func (p *PlayerPage) narrowCoverTooSmall(w, h int) bool {
	barWidth := progressBarWidth(w)
	heightCols := narrowImageHeightBudget(h) * p.cellH / p.cellW
	coverCols := min(barWidth, heightCols)
	return coverCols*5 < barWidth*3
}

// determineLayout determines the layout type based on metrics. The user
// override picks the display mode; tiny terminals fall back to the protective
// layouts of the auto mode, while text and image modes blank out instead.
// Inside a terminal multiplexer images cannot be displayed reliably, so the
// text layout the O key cycles to is forced regardless of the saved or
// configured override.
//
// determineLayout 根据指标判断布局类型。用户覆盖值决定显示模式；
// 过小的终端回退到自动模式的保护布局，文本或封面模式则显示为空白。
// 终端复用器内无法可靠显示图像，无论保存或配置的覆盖值如何都强制为
// O 键循环到的文本布局。
func (p *PlayerPage) determineLayout(metrics *LayoutMetrics) LayoutType {
	w, h := metrics.W, metrics.H

	if w < minLayoutWidth || h < minLayoutHeight {
		return LayoutNothing
	}

	if p.app.forcedTextMode {
		if h < minSwitchTextHeight {
			return LayoutNothing
		}
		return LayoutSwitchText
	}

	switch p.overrideLayout {
	case LayoutSwitchText:
		if h < minSwitchTextHeight {
			return LayoutNothing
		}
		return LayoutSwitchText
	case LayoutSwitchImage:
		if h < minImageLayoutHeight {
			return LayoutNothing
		}
		return LayoutSwitchImage
	case LayoutSwitchNarrow:
		if h < minImageLayoutHeight {
			return LayoutTextOnly
		}
		if p.narrowCoverTooSmall(w, h) {
			return LayoutInfoOnly
		}
		if metrics.IsWideTerminal {
			return LayoutSwitchNarrow
		}
		return LayoutNarrow
	}

	if h < minImageLayoutHeight {
		return LayoutTextOnly
	}

	if metrics.IsWideTerminal {
		return LayoutWideRightText
	}

	if p.narrowCoverTooSmall(w, h) {
		return LayoutInfoOnly
	}

	return LayoutNarrow
}

// calculateImagePosition calculates the image position based on layout type.
//
// calculateImagePosition 根据布局类型计算图片位置。
func (p *PlayerPage) calculateImagePosition(layout LayoutType, metrics *LayoutMetrics, imageWidth, imageHeight int) LayoutPosition {
	w, h := metrics.W, metrics.H

	switch layout {
	case LayoutNothing, LayoutTextOnly:
		return LayoutPosition{0, 0, 0, 0}

	case LayoutInfoOnly:
		return LayoutPosition{
			StartCol: (w - imageWidth) / 2,
			StartRow: (h - imageHeight) / 2,
			Width:    imageWidth,
			Height:   imageHeight,
		}

	case LayoutWideRightText:
		panelWidth := progressBarWidth(w) + 2*progressBarPad
		return LayoutPosition{
			StartCol: (w - imageWidth - widePanelGap - panelWidth) / 2,
			StartRow: (h - imageHeight + 1) / 2,
			Width:    imageWidth,
			Height:   imageHeight,
		}

	case LayoutNarrow, LayoutSwitchNarrow:
		return p.calculateNarrowImagePosition(w, imageWidth, imageHeight, h)

	case LayoutWideImageOnly:
		return LayoutPosition{
			StartCol: (w - imageWidth) / 2,
			StartRow: (h - imageHeight + 1) / 2,
			Width:    imageWidth,
			Height:   imageHeight,
		}

	case LayoutSwitchImage:
		return LayoutPosition{
			StartCol: (w - imageWidth) / 2,
			StartRow: (h - imageHeight + 1) / 2,
			Width:    imageWidth,
			Height:   imageHeight,
		}

	default:
		return LayoutPosition{
			StartCol: (w - imageWidth) / 2,
			StartRow: 2,
			Width:    imageWidth,
			Height:   imageHeight,
		}
	}
}

// narrowImageHeightBudget returns the tallest the cover may grow in the
// narrow layouts so the gaps around the song text can still reach their
// minimum.
//
// narrowImageHeightBudget 返回窄屏布局封面允许的最大高度，
// 保证歌曲文字上下的间隔仍能达到最小值。
func narrowImageHeightBudget(h int) int {
	return h - narrowBlockFixedRows - 2*narrowMinGap - 1
}

// narrowRows computes the first row of the cover and the rows of the song
// text and the progress bar for the narrow layouts. Cover, text and progress
// bar form one block that sits centered, with the extra row on top when the
// whitespace count is odd; the whitespace around the song text stays equal so
// the text reads as the middle of the composition, and it grows with the
// terminal only between narrowMinGap and narrowMaxGap, so tall terminals pile
// the extra rows into the surrounding whitespace instead of stretching the
// block. When the terminal cannot spare the minimum the gap gives way down to
// what fits.
//
// narrowRows 计算窄屏布局封面起始行以及歌曲文字与进度条的行号。封面、文字与
// 进度条组成一个整体垂直居中，留白总数为奇数时上面多一行；歌曲文字上下的空白
// 保持相等，使文字成为版面的中心，且只在 narrowMinGap 到 narrowMaxGap 之间随
// 终端增大，高终端的多余行数进入上下留白而不是拉伸版面。终端空间不足时，
// 间隔向下让步到刚好放得下的程度。
func narrowRows(imageHeight, h int) (int, int, int) {
	free := max(h-imageHeight-narrowBlockFixedRows, 0)
	gapPair := 5 * free / 7
	gapUp := max(min((gapPair+1)/2, narrowMaxGap), min(narrowMinGap, (free-1)/2))
	gapLow := gapUp + 1
	blank := free - gapUp - gapLow
	startRow := blank - blank/2 + 1
	infoRow := startRow + imageHeight + gapUp
	progressRow := infoRow + narrowSongTextRows + gapLow
	return startRow, infoRow, progressRow
}

// calculateNarrowImagePosition places the image for the narrow layouts. The
// rows come straight from the centered composition, so the cover never needs
// a corrective shift afterwards.
//
// calculateNarrowImagePosition 为窄屏布局计算图片位置。各行直接取自居中的版面，
// 封面事后不再需要修正偏移。
func (p *PlayerPage) calculateNarrowImagePosition(w, imageWidth, imageHeight, h int) LayoutPosition {
	startRow := 2
	if h-(startRow+imageHeight) >= narrowMinTextRows {
		startRow, _, _ = narrowRows(imageHeight, h)
	}
	return LayoutPosition{
		StartCol: (w - imageWidth) / 2,
		StartRow: startRow,
		Width:    imageWidth,
		Height:   imageHeight,
	}
}

// calculatePixelSize calculates the pixel size for image rendering.
//
// calculatePixelSize 计算图片渲染的像素尺寸。
func (p *PlayerPage) calculatePixelSize(metrics *LayoutMetrics, layout LayoutType) (int, int) {
	w, h := metrics.W, metrics.H

	if layout == LayoutNothing || layout == LayoutTextOnly {
		return 0, 0
	}

	if layout == LayoutWideRightText {
		bar := progressBarWidth(w)
		coverCols := min(bar, w-bar-2*progressBarPad)
		return coverCols * p.cellW, (h - 1) * p.cellH
	}

	if layout == LayoutNarrow || layout == LayoutSwitchNarrow {
		return progressBarWidth(w) * p.cellW, narrowImageHeightBudget(h) * p.cellH
	}

	return w * p.cellW, (h - 2) * p.cellH
}

// renderTextByLayout renders text content based on layout type. The layouts
// that show only a cover draw no text at all.
//
// renderTextByLayout 根据布局类型渲染文本内容。只显示封面的布局不画任何文字。
func (p *PlayerPage) renderTextByLayout(layout LayoutType, w, h int) {
	if layout == LayoutNothing {
		return
	}

	switch layout {
	case LayoutTextOnly:
		p.updateTextOnlyMode(w, h)

	case LayoutInfoOnly, LayoutWideImageOnly, LayoutSwitchImage:

	case LayoutWideRightText:
		if p.imageRightEdge > 0 && w-p.imageRightEdge >= wideTextPanelWidth+widePanelGap {
			p.updateRightPanel(w)
		}

	case LayoutNarrow, LayoutSwitchNarrow:
		imageBottomRow := p.imageTop + p.imageHeight
		if h-imageBottomRow >= narrowMinTextRows {
			p.updateNarrowStatus(w, h)
		}

	case LayoutSwitchText:
		p.updateSwitchTextMode(w, h)
	}
}

// renderWithLayout orchestrates the complete rendering process.
//
// renderWithLayout 协调完整的渲染流程。
func (p *PlayerPage) renderWithLayout() {
	p.refreshCellSize()

	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		fmt.Print("\x1b[2J\x1b[H")
		l.Warnf("Unable to get terminal size\n\n无法获取终端尺寸")
		return
	}

	fmt.Print("\x1b[2J\x1b[3J\x1b[H")

	coverImg, coverColorR, coverColorG, coverColorB, coverColorFromCover := p.getCoverData()
	metrics := p.collectMetrics(w, h)
	layout := p.determineLayout(&metrics)

	if coverImg != nil && layoutUsesImage(layout) {
		scaledImg, imageWidthInChars, imageHeightInChars := p.scaleCoverForLayout(coverImg, &metrics, layout)

		pos := p.calculateImagePosition(layout, &metrics, imageWidthInChars, imageHeightInChars)
		startCol, startRow := pos.StartCol, pos.StartRow

		if startCol < 1 {
			startCol = 1
		}
		if startRow < 1 {
			startRow = 1
		}
		if startCol+imageWidthInChars > w {
			imageWidthInChars = w - startCol
		}
		if startRow+imageHeightInChars > h {
			imageHeightInChars = h - startRow
		}

		targetPixelW := imageWidthInChars * p.cellW
		targetPixelH := imageHeightInChars * p.cellH
		if targetPixelW > 0 && targetPixelH > 0 {
			sb := scaledImg.Bounds()
			if sb.Dx() >= targetPixelW && sb.Dy() >= targetPixelH &&
				(sb.Dx() != targetPixelW || sb.Dy() != targetPixelH) {
				offsetX := (sb.Dx() - targetPixelW) / 2
				offsetY := (sb.Dy() - targetPixelH) / 2
				aligned := image.NewRGBA(image.Rect(0, 0, targetPixelW, targetPixelH))
				draw.Draw(aligned, aligned.Bounds(), scaledImg, image.Point{X: offsetX, Y: offsetY}, draw.Src)
				scaledImg = aligned
			}
		}

		fmt.Printf("\x1b[%d;%dH", startRow, startCol)
		if err := RenderImage(scaledImg, imageWidthInChars, imageHeightInChars); err != nil {
			_ = NewEncoder(os.Stdout).Encode(scaledImg)
		}

		if imageWidthInChars > 0 && startCol+imageWidthInChars <= w {
			fillStartCol := startCol + imageWidthInChars
			for row := startRow; row < startRow+imageHeightInChars; row++ {
				fmt.Printf("\x1b[%d;%dH\x1b[K", row, fillStartCol)
			}
		}
		if startRow+imageHeightInChars <= h {
			fmt.Printf("\x1b[%d;%dH\x1b[J", startRow+imageHeightInChars, startCol)
		}

		p.imageTop = startRow
		p.imageHeight = imageHeightInChars
		p.imageRightEdge = startCol + imageWidthInChars
	} else {
		p.imageTop = 0
		p.imageHeight = 0
		p.imageRightEdge = 0
	}

	p.coverColorR = coverColorR
	p.coverColorG = coverColorG
	p.coverColorB = coverColorB
	p.coverColorFromCover = coverColorFromCover

	p.currentLayout = layout
	p.renderTextByLayout(layout, w, h)
}

// layoutUsesImage reports whether the given layout renders the album cover.
//
// layoutUsesImage 报告给定布局是否渲染专辑封面。
func layoutUsesImage(layout LayoutType) bool {
	switch layout {
	case LayoutNothing, LayoutTextOnly, LayoutSwitchText:
		return false
	}
	return true
}

// scaleCoverForLayout scales the normalized cover to the pixel budget of the
// given layout and converts the result back to character cells.
//
// scaleCoverForLayout 将归一化封面缩放到给定布局的像素预算并换算回字符单元格。
func (p *PlayerPage) scaleCoverForLayout(coverImg image.Image, metrics *LayoutMetrics, layout LayoutType) (image.Image, int, int) {
	if p.cellW == 0 {
		p.cellW = 1
	}
	if p.cellH == 0 {
		p.cellH = 1
	}

	pixelW, pixelH := p.calculatePixelSize(metrics, layout)
	if pixelW < minImagePixels {
		pixelW = minImagePixels
	}
	if pixelH < minImagePixels {
		pixelH = minImagePixels
	}

	scaledImg := resize.Thumbnail(uint(pixelW), uint(pixelH), coverImg, resize.Lanczos3)
	finalImgW, finalImgH := scaledImg.Bounds().Dx(), scaledImg.Bounds().Dy()

	imageWidthInChars := max(finalImgW/p.cellW, 1)
	imageHeightInChars := max(finalImgH/p.cellH, 1)
	if imageWidthInChars > metrics.W {
		imageWidthInChars = metrics.W
	}
	if imageHeightInChars > metrics.H {
		imageHeightInChars = metrics.H
	}

	return scaledImg, imageWidthInChars, imageHeightInChars
}

// coverImageFor loads the cover of one song from the online cache, the audio
// file, the folder and the configured default, in that order. It returns the
// online cover path when the first source answered and reports whether it fell
// back to the configured default. A cached cover that no longer decodes is
// deleted instead of sticking in the cache.
//
// coverImageFor 按在线缓存、音频文件、同目录图片、配置默认图的顺序加载一首歌的
// 封面。第一个来源命中时同时返回在线封面路径，并报告是否回退到配置的默认图。
// 无法解码的缓存封面会被删除，不在缓存里留着。
func coverImageFor(path string) (image.Image, string, bool) {
	var coverImg image.Image
	var coverPath string
	if onlineCoverFileFor != nil {
		if cached := onlineCoverFileFor(path); cached != "" {
			img, err := loadImageFile(cached)
			if err != nil {
				dropBrokenCover(cached)
			} else {
				coverImg = img
				coverPath = cached
			}
		}
	}
	if coverImg == nil {
		coverImg = getCoverFromAudioFile(path)
	}
	if coverImg == nil && GlobalConfig != nil && GlobalConfig.App.EnableFolderCovers {
		coverImg = getFolderCoverImage(path)
	}
	if coverImg == nil {
		img, _ := decodedDefaultCover()
		return img, coverPath, true
	}
	return coverImg, coverPath, false
}

// coverNormSize is the edge length every cover is normalized to before it
// scales to a layout, the same 960 the original BM uses. A tiny cover and a
// huge one then fill the frame alike, so the cover size never jumps between
// songs.
//
// coverNormSize 是封面缩放到布局前统一归一化的边长，与原版 BM 相同取 960。
// 小图与大图一样占满画框，封面大小不在歌曲之间跳变。
const coverNormSize = 960

// coverHoldWait bounds how long a song switch keeps the last shown picture on
// the screen while the cover of the new song prepares. A cover ready within
// the window replaces the held picture at once; the default cover shows only
// after the window expires. The value equals notifyCoverWait, so the interface
// and the desktop notification give a cover download the same time.
//
// coverHoldWait 限制切歌时最后一幅上屏画面的保留时长，新歌封面在此窗口内
// 准备。窗口内就绪立即替换保留画面；窗口超时后才显示默认封面。该值与
// notifyCoverWait 相同，界面与桌面通知给封面下载的时间一致。
const coverHoldWait = 3 * time.Second

// coverPrepare is the result of preparing one song's cover off the UI thread.
// A provisional result carries only the default cover while the real cover of
// an online song is still downloading, so it does not count as ready.
//
// coverPrepare 是在 UI 线程之外准备一首歌封面的结果。provisional 的结果只是
// 在线歌曲真封面下载期间的默认封面替身，不算就绪。
type coverPrepare struct {
	path        string
	img         image.Image
	norm        image.Image
	file        string
	colorR      int
	colorG      int
	colorB      int
	fromCover   bool
	provisional bool
}

var (
	defaultCoverOnce sync.Once
	defaultCoverImg  image.Image
	defaultCoverNorm image.Image
)

// decodedDefaultCover returns the configured default cover together with its
// normalized version, decoded once for the whole process, so the fallback of
// every song costs no decode on the UI thread.
//
// decodedDefaultCover 返回配置的默认封面及其归一化版本，整个进程只解码一次，
// 每首歌的兜底图不再占用 UI 线程解码。
func decodedDefaultCover() (image.Image, image.Image) {
	defaultCoverOnce.Do(func() {
		path := getDefaultCoverPath()
		if path == "" {
			return
		}
		img, err := loadImageFile(path)
		if err != nil {
			return
		}
		defaultCoverImg = img
		defaultCoverNorm = resize.Resize(coverNormSize, coverNormSize, img, resize.Lanczos3)
	})
	return defaultCoverImg, defaultCoverNorm
}

// prepareCover decodes the cover of one song and analyzes its color. It runs
// off the UI thread, so a large embedded picture never stalls a song switch.
//
// prepareCover 解码一首歌的封面并分析它的颜色。它在 UI 线程之外运行，
// 大尺寸内嵌图片不再让切歌卡顿。
func prepareCover(path string) coverPrepare {
	result := coverPrepare{path: path}
	var fallbackDefault bool
	result.img, result.file, fallbackDefault = coverImageFor(path)
	result.provisional = fallbackDefault && onlineCoverExpected(path)
	if result.img == nil {
		result.colorR, result.colorG, result.colorB = 255, 255, 255
		return result
	}
	r, g, b, fromCover := analyzeCoverColorSources(result.img)
	if !fromCover {
		r, g, b = GlobalConfig.App.DefaultColorR, GlobalConfig.App.DefaultColorG, GlobalConfig.App.DefaultColorB
	}
	result.colorR, result.colorG, result.colorB = r, g, b
	result.fromCover = fromCover
	result.norm = resize.Resize(coverNormSize, coverNormSize, result.img, resize.Lanczos3)
	return result
}

// startCoverPrepare starts the background job that decodes the cover of the
// current song. One job runs per song path, and a result for a song that is no
// longer current is dropped.
//
// startCoverPrepare 启动后台任务解码当前歌曲的封面。同一路径只跑一个任务，
// 歌曲已不是当前歌曲时结果被丢弃。
func (p *PlayerPage) startCoverPrepare() {
	if p.app == nil || p.flacPath == "" {
		return
	}
	if p.coverPrepRunning && p.coverPrepPath == p.flacPath {
		return
	}
	path := p.flacPath
	p.coverPrepPath = path
	p.coverPrepRunning = true
	app := p.app
	app.goSafe("prepare cover", func() {
		result := prepareCover(path)
		app.enqueueAction(func() {
			p.coverPrepRunning = false
			if p.flacPath != path {
				return
			}
			p.coverCachePath = path
			p.coverCacheImg = result.img
			p.coverCacheNorm = result.norm
			p.coverCacheFile = result.file
			p.coverCacheR, p.coverCacheG, p.coverCacheB = result.colorR, result.colorG, result.colorB
			p.coverCacheFromCover = result.fromCover
			p.coverCacheProvisional = result.provisional
			p.coverCacheValid = true
			if len(app.pages) > 0 && app.currentPageIndex == 0 {
				app.refreshCurrentView()
			}
		})
	})
}

// fallbackCoverData returns the configured default cover with the configured
// default text color, the picture a song shows only after the cover switch
// window expires without a ready cover.
//
// fallbackCoverData 返回配置的默认封面与默认取色：封面切换窗口超时而封面
// 未就绪时，歌曲才显示的画面。
func (p *PlayerPage) fallbackCoverData() (image.Image, int, int, int, bool) {
	if GlobalConfig == nil {
		return nil, 255, 255, 255, false
	}
	_, norm := decodedDefaultCover()
	return norm,
		GlobalConfig.App.DefaultColorR,
		GlobalConfig.App.DefaultColorG,
		GlobalConfig.App.DefaultColorB,
		false
}

// coverDisplay is the picture the cover frame shows now together with the text
// color taken from it. It holds the last shown picture through a song switch,
// so the frame never falls back to the default cover while the cover of the
// new song prepares.
//
// coverDisplay 是封面框当前显示的画面及随之取的文字颜色。切歌期间它保留
// 最后一幅上屏画面，新歌封面准备期间画面不回退到默认封面。
type coverDisplay struct {
	img       image.Image
	colorR    int
	colorG    int
	colorB    int
	fromCover bool
	valid     bool
}

// set records the picture on screen together with the text color taken from it.
//
// set 记录上屏画面及随之取的文字颜色。
func (d *coverDisplay) set(img image.Image, colorR, colorG, colorB int, fromCover bool) {
	d.img = img
	d.colorR = colorR
	d.colorG = colorG
	d.colorB = colorB
	d.fromCover = fromCover
	d.valid = true
}

// data returns the recorded picture with the text color taken from it.
//
// data 返回记录的画面及随之取的文字颜色。
func (d *coverDisplay) data() (image.Image, int, int, int, bool) {
	return d.img, d.colorR, d.colorG, d.colorB, d.fromCover
}

// heldCoverData returns the picture kept on screen with the text color taken
// from it. A switch that starts before any cover showed returns no picture
// with the default text color instead, so the frame stays empty and the
// default cover never pops up during the switch.
//
// heldCoverData 返回屏上保留的画面及随之取的文字颜色。还没有任何封面上过屏
// 就切换时，返回空画面配默认取色，封面框留空，切换期间默认封面不露面。
func (p *PlayerPage) heldCoverData() (image.Image, int, int, int, bool) {
	if p.coverDisp.valid {
		return p.coverDisp.data()
	}
	_, r, g, b, from := p.fallbackCoverData()
	return nil, r, g, b, from
}

// defaultCoverData shows the default cover with the default text color, the
// only picture allowed once the switch window expires before the cover of the
// new song is ready. It records the picture as shown, so later redraws stay
// consistent until the real cover lands.
//
// defaultCoverData 显示默认封面与默认取色：切换窗口超时而新歌封面未就绪时
// 唯一允许的画面。它把该画面记录为已上屏，后续重绘保持一致，直到真封面
// 落地。
func (p *PlayerPage) defaultCoverData() (image.Image, int, int, int, bool) {
	img, r, g, b, from := p.fallbackCoverData()
	p.coverDisp.set(img, r, g, b, from)
	return p.coverDisp.data()
}

// getCoverData returns the picture the cover frame shows for the current song
// together with the text color taken from it. The cover of the current song
// shows as soon as it is prepared; a provisional result for an online song
// still downloading does not count. Until the cover is ready the frame keeps
// the last shown picture inside the switch window, and the default cover
// appears only after the window expires. Results are cached per song path, so
// redraws do not re-decode.
//
// getCoverData 返回当前歌曲封面框应显示的画面及随之取的文字颜色。当前歌曲的
// 封面准备好后立即显示；在线歌曲下载中的替身结果不算就绪。封面就绪前，
// 切换窗口内画面保留最后一幅上屏画面；窗口超时后才显示默认封面。结果按歌曲
// 路径缓存，重绘不再重新解码。
func (p *PlayerPage) getCoverData() (image.Image, int, int, int, bool) {
	if p.coverCacheValid && p.coverCachePath == p.flacPath {
		if !p.coverCacheProvisional {
			p.coverDisp.set(p.coverCacheNorm, p.coverCacheR, p.coverCacheG, p.coverCacheB, p.coverCacheFromCover)
			p.coverCurrentShown = true
			return p.coverDisp.data()
		}
	} else {
		p.startCoverPrepare()
	}
	if p.flacPath != "" && !p.coverCurrentShown {
		if time.Since(p.coverSwitchAt) < coverHoldWait {
			return p.heldCoverData()
		}
		return p.defaultCoverData()
	}
	if p.coverDisp.valid {
		return p.coverDisp.data()
	}
	return p.defaultCoverData()
}
