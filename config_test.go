package main

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// TestDefaultConfigParses checks that the embedded default configuration
// decodes into the current schema and passes the keymap validation.
//
// TestDefaultConfigParses 检查内嵌默认配置能解码进当前结构并通过键位校验。
func TestDefaultConfigParses(t *testing.T) {
	var config Config
	if _, err := toml.Decode(defaultConfigContent, &config); err != nil {
		t.Fatalf("default config does not parse: %v", err)
	}
	if err := validateKeymap(config.Keymap); err != nil {
		t.Fatalf("default keymap does not validate: %v", err)
	}
	if config.App.DefaultPage != 3 {
		t.Fatalf("default_page = %d, want 3", config.App.DefaultPage)
	}
}

// TestMigrateConfigContent checks that a configuration written before the
// media page merge keeps its keybinding values under the merged names and
// loses the retired sections and keys.
//
// TestMigrateConfigContent 检查媒体库合并前写入的配置在合并后的名字下保留按键
// 取值，并移除已下线的节与键。
func TestMigrateConfigContent(t *testing.T) {
	old := strings.Join([]string{
		"[app]",
		"default_page = 4",
		"confirm_quit_online = true",
		"confirm_quit_library = false",
		"default_name_display_library = 2",
		"",
		"[online]",
		"cache_size = 20",
		"name_format = \"artist - title\"",
		"",
		"[keymap.global]",
		"SwitchToOnline = [\"9\"]",
		"SwitchToLibrary = [\"4\"]",
		"",
		"[keymap.library]",
		"NavUp = [\"w\"]",
		"ToggleSelect = [\"t\"]",
		"",
		"[keymap.library.SearchMode]",
		"ConfirmSearch = [\"enter\"]",
		"",
		"[keymap.online]",
		"PlaySong = [\"p\"]",
	}, "\n")

	migrated, updated := migrateConfigContent(old)
	if !updated {
		t.Fatal("migration reported no change")
	}
	if strings.Contains(migrated, "[keymap.online]") {
		t.Error("migration kept [keymap.online]")
	}
	if strings.Contains(migrated, "[keymap.library]") {
		t.Error("migration kept [keymap.library]")
	}
	if !strings.Contains(migrated, "[keymap.media]") {
		t.Error("migration produced no [keymap.media]")
	}
	if !strings.Contains(migrated, "[keymap.media.SearchMode]") {
		t.Error("migration produced no [keymap.media.SearchMode]")
	}
	if strings.Contains(migrated, "SwitchToOnline") {
		t.Error("migration kept SwitchToOnline")
	}
	if strings.Contains(migrated, "SwitchToLibrary") {
		t.Error("migration kept SwitchToLibrary")
	}

	lines := strings.Split(migrated, "\n")
	if !sectionHasLineKey(lines, "[keymap.global]", "SwitchToMedia") {
		t.Error("migration produced no SwitchToMedia")
	}
	if got, _, _ := sectionValue(lines, "[keymap.global]", "SwitchToMedia"); got != `["9"]` {
		t.Errorf("SwitchToMedia = %s, want [\"9\"]", got)
	}
	if got, _, _ := sectionValue(lines, "[keymap.media]", "NavUp"); got != `["w"]` {
		t.Errorf("NavUp = %s, want [\"w\"]", got)
	}
	if got, _, _ := sectionValue(lines, "[keymap.media]", "ToggleSelect"); got != `["t"]` {
		t.Errorf("ToggleSelect = %s, want [\"t\"]", got)
	}
	if got, _, _ := sectionValue(lines, "[keymap.media]", "PlaySong"); got != `["p"]` {
		t.Errorf("PlaySong = %s, want [\"p\"]", got)
	}
	if got, _, _ := sectionValue(lines, "[app]", "default_page"); got != "3" {
		t.Errorf("default_page = %s, want 3", got)
	}
	if got, _, _ := sectionValue(lines, "[app]", "confirm_quit_media"); got != "true" {
		t.Errorf("confirm_quit_media = %s, want true", got)
	}
	if got, _, _ := sectionValue(lines, "[app]", "default_name_display_media"); got != "2" {
		t.Errorf("default_name_display_media = %s, want 2", got)
	}
	if strings.Contains(migrated, "confirm_quit_online") {
		t.Error("migration kept confirm_quit_online")
	}
}

// TestMigrateConfigContentKeepsNewConfig checks that a configuration already
// written in the merged format passes through unchanged.
//
// TestMigrateConfigContentKeepsNewConfig 检查已是合并格式的配置原样通过。
func TestMigrateConfigContentKeepsNewConfig(t *testing.T) {
	content := "[keymap.media]\nPlaySong = [\"enter\"]\n"
	migrated, updated := migrateConfigContent(content)
	if updated {
		t.Errorf("migration touched a current config:\n%s", migrated)
	}
}

// sectionValue returns the value assigned to a key inside one TOML section.
//
// sectionValue 返回某个 TOML 节内一个键的取值。
func sectionValue(lines []string, header, key string) (string, string, bool) {
	s, e := sectionRange(lines, header)
	if s < 0 {
		return "", "", false
	}
	for i := s; i < e; i++ {
		if k, v, ok := splitKeyValue(lines[i]); ok && k == key {
			return v, lineIndent(lines[i]), true
		}
	}
	return "", "", false
}
