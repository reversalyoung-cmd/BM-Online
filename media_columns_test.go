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

// TestFitNavColumnsDropsLeftmostFirst checks the drop order at the fixed
// widths: the leftmost columns give up their slot first and the current
// column keeps its slot, narrowing only when the terminal cannot hold it.
//
// TestFitNavColumnsDropsLeftmostFirst 检查固定宽度下的让位顺序：
// 最左的列先让位，当前列留位，只有放不下时才收窄。
func TestFitNavColumnsDropsLeftmostFirst(t *testing.T) {
	widths := []int{20, 36, 36}
	if first, span := fitNavColumns(widths, 0, 2, 94); first != 0 || span != 94 {
		t.Fatalf("room 94 keeps from %d spanning %d, want from 0 spanning 94", first, span)
	}
	if first, span := fitNavColumns(widths, 0, 2, 79); first != 1 || span != 73 {
		t.Fatalf("room 79 keeps from %d spanning %d, want from 1 spanning 73", first, span)
	}
	if first, span := fitNavColumns(widths, 0, 2, 30); first != 2 || span != 30 {
		t.Fatalf("room 30 keeps from %d spanning %d, want only the current column at 30", first, span)
	}
	if first, span := fitNavColumns(widths, 1, 0, 30); first != 1 || span != 0 {
		t.Fatalf("no navigation column keeps from %d spanning %d, want none", first, span)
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
