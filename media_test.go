package main

import (
	"testing"

	"bm-online/ncm"
)

// TestMediaCurrentLevelBeforeInit checks that the media page tolerates render
// helpers and status updates before Init built the root level, which happens
// on the session resume path where playback starts first.
//
// TestMediaCurrentLevelBeforeInit 检查媒体库页面在 Init 构建根层之前能承受
// 渲染辅助与状态更新。会话续播路径上播放先于 Init 启动。
func TestMediaCurrentLevelBeforeInit(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	media := NewMedia(app)

	level := media.currentLevel()
	if level == nil {
		t.Fatal("currentLevel returned nil before init")
	}
	if len(level.entries) == 0 {
		t.Fatal("currentLevel did not build the root level")
	}
	if media.currentLevel() != level {
		t.Fatal("currentLevel is not stable before init")
	}
	if _, ok := media.cursorEntry(); !ok {
		t.Fatal("cursorEntry found no entry on the rebuilt root")
	}
	media.escapeBack()
	media.footerText(nil)
	if got := media.pathTitle(); got != "" {
		t.Fatalf("pathTitle = %q on the root, want empty", got)
	}
}
