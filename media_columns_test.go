package main

import (
	"strings"
	"testing"
)

// TestColumnWidthsFollowConfig checks that the configured fixed widths reach
// the layout and that a missing or invalid one falls back to the defaults.
//
// TestColumnWidthsFollowConfig 检查配置的固定列宽进入布局计算，
// 缺失或非法时回退到默认值。
func TestColumnWidthsFollowConfig(t *testing.T) {
	old := GlobalConfig
	t.Cleanup(func() { GlobalConfig = old })

	GlobalConfig = &Config{}
	root, nav, previewMin := columnWidths()
	if root != 20 || nav != 36 || previewMin != 15 {
		t.Fatalf("default widths %d %d %d, want 20 36 15", root, nav, previewMin)
	}
	GlobalConfig = &Config{App: AppConfig{RootColumnWidth: 24, NavColumnWidth: 40, MinColumnWidth: 12}}
	root, nav, previewMin = columnWidths()
	if root != 24 || nav != 40 || previewMin != 12 {
		t.Fatalf("configured widths %d %d %d, want 24 40 12", root, nav, previewMin)
	}
	GlobalConfig = &Config{App: AppConfig{RootColumnWidth: 1, NavColumnWidth: 2, MinColumnWidth: 0}}
	root, nav, previewMin = columnWidths()
	if root != 20 || nav != 36 || previewMin != 15 {
		t.Fatalf("invalid widths %d %d %d, want the fallbacks 20 36 15", root, nav, previewMin)
	}
}

// TestFitNavColumnsYieldOrder checks that the columns leave in the given
// yield order and the current column never leaves, so the picker can protect
// the searched rows by yielding its root column first.
//
// TestFitNavColumnsYieldOrder 检查各列按给定顺序让位，当前列永不离开，
// 选择器因此能先让根列来保住搜出的行。
func TestFitNavColumnsYieldOrder(t *testing.T) {
	widths := []int{20, 36, 36}
	yield := []int{0, 1}
	kept, span := fitNavColumns(widths, 0, 2, 94, yield)
	if !kept[0] || !kept[1] || !kept[2] || span != 94 {
		t.Fatalf("room 94 keeps %v spanning %d, want all three spanning 94", kept, span)
	}
	kept, span = fitNavColumns(widths, 0, 2, 79, yield)
	if kept[0] || !kept[1] || !kept[2] || span != 73 {
		t.Fatalf("room 79 keeps %v spanning %d, want the leftmost gone spanning 73", kept, span)
	}
	kept, span = fitNavColumns(widths, 0, 2, 30, yield)
	if !kept[2] || span != 30 {
		t.Fatalf("room 30 keeps %v spanning %d, want only the current column at 30", kept, span)
	}

	pickWidths := []int{36, 20, 36}
	kept, span = fitNavColumns(pickWidths, 0, 2, 75, []int{1, 0})
	if kept[1] || !kept[0] || !kept[2] || span != 73 {
		t.Fatalf("the picker yield keeps %v spanning %d, want the root gone and the content kept", kept, span)
	}
}

// TestPlanColumnsDividersStayPutOnPreview checks that the column geometry does
// not move when the cursor steps from an entry without a preview to one with
// it: the slot stays reserved and only the preview content fills it.
//
// TestPlanColumnsDividersStayPutOnPreview 检查光标从无预览的条目移到有预览的
// 条目时几何不变：槽位始终预留，只有预览内容填进来。
func TestPlanColumnsDividersStayPutOnPreview(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := mediaLevel{title: "root"}
	root.setLevelEntries([]mediaEntry{
		{name: "folder", kind: mediaEntryFolder},
		{name: "pl", kind: mediaEntryPlaylist, trackID: 1},
	})
	media.levels = []mediaLevel{root}

	media.levels[0].cursor = 0
	geomsOff, previewOff := media.planColumns(80)
	media.levels[0].cursor = 1
	geomsOn, previewOn := media.planColumns(80)
	if previewOff != nil {
		t.Fatal("the folder reports a preview without playlists")
	}
	if previewOn == nil {
		t.Fatal("the playlist reports no preview")
	}
	if len(geomsOff) != len(geomsOn) {
		t.Fatalf("column count moved from %d to %d", len(geomsOff), len(geomsOn))
	}
	for i := range geomsOff {
		if geomsOff[i].x != geomsOn[i].x || geomsOff[i].width != geomsOn[i].width {
			t.Fatalf("column %d moved from x=%d width=%d to x=%d width=%d",
				i, geomsOff[i].x, geomsOff[i].width, geomsOn[i].x, geomsOn[i].width)
		}
	}
	last := geomsOn[len(geomsOn)-1]
	if previewOn.x != last.x+last.width+1 {
		t.Fatalf("preview starts at %d, want %d right of the divider", previewOn.x, last.x+last.width+1)
	}
}

// TestRenderColumnsHidesDividerWithoutPreview checks that the divider at the
// right edge of the last column draws only when the preview column shows
// content.
//
// TestRenderColumnsHidesDividerWithoutPreview 检查最右列右缘的分隔线
// 只在预览列显示内容时绘制。
func TestRenderColumnsHidesDividerWithoutPreview(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := mediaLevel{title: "root"}
	root.setLevelEntries([]mediaEntry{
		{name: "folder", kind: mediaEntryFolder},
		{name: "pl", kind: mediaEntryPlaylist, trackID: 1},
	})
	media.levels = []mediaLevel{root}

	media.levels[0].cursor = 0
	if out := media.renderColumns(80, 5, nil); strings.Contains(out, "│") {
		t.Fatalf("divider drawn without preview content: %q", out)
	}
	media.levels[0].cursor = 1
	if out := media.renderColumns(80, 5, nil); !strings.Contains(out, "│") {
		t.Fatalf("divider missing next to the preview: %q", out)
	}
}

// TestPreviewColumnKeepsScrollbarMargin checks that the preview column stops
// one blank column before the scrollbar, so its names never touch the
// scrollbar line.
//
// TestPreviewColumnKeepsScrollbarMargin 检查预览列在滚动条前留一列空白，
// 名字永不碰到滚动条线。
func TestPreviewColumnKeepsScrollbarMargin(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	root := &media.levels[0]
	root.setLevelEntries([]mediaEntry{{name: "pl", kind: mediaEntryPlaylist, trackID: 9}})

	for _, w := range []int{43, 60, 120} {
		_, preview := media.planColumns(w)
		if preview == nil {
			t.Fatalf("w %d: the preview column is missing", w)
		}
		if end := preview.x + preview.width - 1; end >= w-1 {
			t.Fatalf("w %d: the preview column ends at %d, want before %d", w, end, w-1)
		}
	}
}

// TestLocalDirRowsCarryNoIcon checks that the folder rows of the offline mode
// and the local music branch render without a type icon and without leading
// spaces while the song rows keep their icon.
//
// TestLocalDirRowsCarryNoIcon 检查离线模式与本地音乐分支的文件夹行不带类型图标
// 也不带前缀空格，歌曲行保留自己的图标。
func TestLocalDirRowsCarryNoIcon(t *testing.T) {
	o := &Media{}
	row, _ := o.entryLine(mediaLevel{}, mediaEntry{name: "folder", kind: mediaEntryLocalDir, path: "/m/folder"}, false, nil)
	if row.prefix != "" {
		t.Fatalf("local folder prefix %q, want no icon and no padding", row.prefix)
	}
	row, _ = o.entryLine(mediaLevel{}, mediaEntry{name: "a.mp3", kind: mediaEntryLocalFile, path: "/m/a.mp3"}, false, nil)
	if row.prefix != "♪ " {
		t.Fatalf("local song prefix %q, want the song icon", row.prefix)
	}
	row, _ = o.entryLine(mediaLevel{}, mediaEntry{name: "My Music", kind: mediaEntryFolder}, false, nil)
	if row.prefix != "● " {
		t.Fatalf("online folder prefix %q, want the folder icon", row.prefix)
	}
}
