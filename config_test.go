package main

import (
	"os"
	"path/filepath"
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
	if config.App.RootColumnWidth != 20 {
		t.Fatalf("root_column_width = %d, want 20", config.App.RootColumnWidth)
	}
	if config.App.NavColumnWidth != 36 {
		t.Fatalf("nav_column_width = %d, want 36", config.App.NavColumnWidth)
	}
	if got := config.Keymap.Player.LocateSong; len(got) != 1 || got[0] != "alt+h" {
		t.Fatalf("LocateSong = %v, want [alt+h]", got)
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
	content := "[keymap.media]\nPlaySong = [\"enter\"]\n\n[keymap.media.EditMode]\nExit = [\"esc\", \"ctrl+c\"]\n"
	migrated, updated := migrateConfigContent(content)
	if updated {
		t.Errorf("migration touched a current config:\n%s", migrated)
	}
}

// TestMigrateInsertsEditModeSection checks that a config file written before
// the playlist edit mode gains its keymap section and that a second run keeps
// the file unchanged.
//
// TestMigrateInsertsEditModeSection 检查早于歌单编辑模式的配置文件
// 补上按键节，第二次运行不再改写。
func TestMigrateInsertsEditModeSection(t *testing.T) {
	migrated, updated := migrateConfigContent("[keymap.media]\nPlaySong = [\"enter\"]\n")
	if !updated {
		t.Fatal("migration reported no change")
	}
	if !strings.Contains(migrated, "[keymap.media.EditMode]") {
		t.Fatalf("the edit mode section is missing:\n%s", migrated)
	}
	again, updated := migrateConfigContent(migrated)
	if updated {
		t.Errorf("the second migration still rewrote the config:\n%s", again)
	}
}

// TestStringToRuneModifiers checks the modifier prefixes of the key strings:
// ctrl is the control character, alt sets the high bit like the input reader
// and shift is the upper case letter. A shift key stays case sensitive.
//
// TestStringToRuneModifiers 检查键字符串的修饰前缀：ctrl 是控制字符，
// alt 像输入读取器一样置高位，shift 是大写字母。shift 键区分大小写。
func TestStringToRuneModifiers(t *testing.T) {
	if got, err := stringToRune("ctrl+e"); err != nil || got != 5 {
		t.Fatalf("ctrl+e = %d, %v, want 5", got, err)
	}
	if got, err := stringToRune("alt+x"); err != nil || got != 'x'|0x80 {
		t.Fatalf("alt+x = %d, %v, want %d", got, err, 'x'|0x80)
	}
	if got, err := stringToRune("shift+e"); err != nil || got != 'E' {
		t.Fatalf("shift+e = %d, %v, want 'E'", got, err)
	}
	if IsKey('e', Key{"shift+e"}) {
		t.Fatal("a shift key matched its lower case press")
	}
	if !IsKey('E', Key{"shift+e"}) {
		t.Fatal("a shift key missed its own press")
	}
}

// TestEditModeKeymapDefaults checks that the edit mode keys are filled in when
// the config has none and that the defaults pass the conflict validation.
//
// TestEditModeKeymapDefaults 检查配置缺失时编辑模式按键被补上，
// 且默认值通过冲突校验。
func TestEditModeKeymapDefaults(t *testing.T) {
	var keymap Keymap
	applyMediaKeymapDefaults(&keymap)
	if err := validateKeymap(keymap); err != nil {
		t.Fatalf("default keymap rejected: %v", err)
	}
	if len(keymap.Media.PlaylistEdit) == 0 {
		t.Fatal("PlaylistEdit has no default keys")
	}
	if len(keymap.Media.Edit.Cut) == 0 || len(keymap.Media.Edit.Delete) == 0 {
		t.Fatal("the edit mode keys have no defaults")
	}
}

// TestMigrateHelpLanguage checks that the old shipped default "en" becomes
// "auto" while an explicit "zh" survives the migration.
//
// TestMigrateHelpLanguage 检查旧的随附默认值 "en" 变为 "auto"，
// 显式设置的 "zh" 在迁移后保留。
func TestMigrateHelpLanguage(t *testing.T) {
	migrated, updated := migrateConfigContent("[app]\nhelp_language = \"en\"\n")
	if !updated {
		t.Fatal("migration reported no change")
	}
	if !strings.Contains(migrated, `help_language = "auto"`) {
		t.Errorf("help_language was not rewritten:\n%s", migrated)
	}
	migrated, updated = migrateConfigContent("[app]\nhelp_language = \"zh\"\n")
	if updated {
		t.Errorf("migration touched an explicit zh setting:\n%s", migrated)
	}
}

// TestMigrateIconDefaults checks that the media icons shipped as old defaults
// become the current glyphs while icon values that differ from the old
// defaults survive the migration.
//
// TestMigrateIconDefaults 检查旧随附默认的媒体库图标改为当前字符，
// 与旧默认值不同的图标取值在迁移后保留。
func TestMigrateIconDefaults(t *testing.T) {
	migrated, updated := migrateConfigContent("[icons.default]\nmedia_liked = \"♥\"\nmedia_album = \"▤\"\nmedia_unknown = \"▸\"\n")
	if !updated {
		t.Fatal("migration reported no change")
	}
	lines := strings.Split(migrated, "\n")
	if got, _, _ := sectionValue(lines, "[icons.default]", "media_liked"); got != `"●"` {
		t.Errorf("media_liked = %s, want \"●\"", got)
	}
	if got, _, _ := sectionValue(lines, "[icons.default]", "media_album"); got != `"☰"` {
		t.Errorf("media_album = %s, want \"☰\"", got)
	}
	if got, _, _ := sectionValue(lines, "[icons.default]", "media_unknown"); got != `"●"` {
		t.Errorf("media_unknown = %s, want \"●\"", got)
	}
	migrated, updated = migrateConfigContent("[icons.default]\nmedia_liked = \"❤\"\n")
	if updated {
		t.Errorf("migration touched a custom icon:\n%s", migrated)
	}
	migrated, updated = migrateConfigContent("[icons.default]\nmedia_liked = \"●\"\nmedia_album = \"☰\"\n")
	if updated {
		t.Errorf("migration touched current icon defaults:\n%s", migrated)
	}
}

// TestResolveHelpLanguage checks the language resolution from the setting and
// from the system locale.
//
// TestResolveHelpLanguage 检查语言设置与系统区域设置的解析。
func TestResolveHelpLanguage(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "zh_CN.UTF-8")
	if got := resolveHelpLanguage("auto"); got != "zh" {
		t.Errorf("auto on zh_CN = %q, want zh", got)
	}
	if got := resolveHelpLanguage("en"); got != "en" {
		t.Errorf("explicit en = %q, want en", got)
	}
	t.Setenv("LANG", "en_US.UTF-8")
	if got := resolveHelpLanguage("auto"); got != "en" {
		t.Errorf("auto on en_US = %q, want en", got)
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

// TestMigrateEditDeleteKey checks that the old default delete keys of the
// playlist edit mode become the new ones and that a custom value survives.
//
// TestMigrateEditDeleteKey 检查歌单编辑模式的旧默认删除键改为新值，
// 自定义取值保留。
func TestMigrateEditDeleteKey(t *testing.T) {
	migrated, updated := migrateConfigContent("[keymap.media.EditMode]\nDelete = [\"d\", \"z\"]\n")
	if !updated {
		t.Fatal("migration reported no change")
	}
	if !strings.Contains(migrated, `Delete = ["shift+d", "z"]`) {
		t.Fatalf("the delete keys did not migrate:\n%s", migrated)
	}
	migrated, updated = migrateConfigContent("[keymap.media.EditMode]\nDelete = [\"x\"]\n")
	if updated {
		t.Errorf("migration touched a custom delete binding:\n%s", migrated)
	}
}

// TestUpdateConfigFileDropsColumnRatio checks that a config file carrying the
// retired column_ratio key loses it and gains the fixed column widths, and
// that a second update keeps the file unchanged.
//
// TestUpdateConfigFileDropsColumnRatio 检查带已下线 column_ratio 的配置删去
// 该键并补上固定列宽，第二次更新不改写文件。
func TestUpdateConfigFileDropsColumnRatio(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[app]\nmin_column_width = 15\ncolumn_ratio = [1, 4, 3]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := updateConfigFile(path); err != nil {
		t.Fatalf("config update failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	if _, _, ok := sectionValue(lines, "[app]", "column_ratio"); ok {
		t.Fatalf("migration kept column_ratio:\n%s", data)
	}
	if got, _, _ := sectionValue(lines, "[app]", "root_column_width"); got != "20" {
		t.Fatalf("root_column_width = %s, want 20", got)
	}
	if got, _, _ := sectionValue(lines, "[app]", "nav_column_width"); got != "36" {
		t.Fatalf("nav_column_width = %s, want 36", got)
	}
	if err := updateConfigFile(path); err != nil {
		t.Fatalf("second config update failed: %v", err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Fatalf("the second update rewrote the config:\n%s", again)
	}
}

// TestUpdateConfigFileAddsLocateSong checks that an old config file gains the
// locate key of the player page once, and that a second update leaves the file
// alone.
//
// TestUpdateConfigFileAddsLocateSong 检查旧配置文件补上播放页的定位键，
// 再次更新不改动文件。
func TestUpdateConfigFileAddsLocateSong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[keymap.player]\n    TogglePause = [\"space\"]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := updateConfigFile(path); err != nil {
		t.Fatalf("config update failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	if got, _, _ := sectionValue(lines, "[keymap.player]", "LocateSong"); got != "[\"alt+h\"]" {
		t.Fatalf("LocateSong = %s, want [\"alt+h\"]", got)
	}
	if err := updateConfigFile(path); err != nil {
		t.Fatalf("second config update failed: %v", err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Fatalf("the second update rewrote the config:\n%s", again)
	}
}

// TestMigrateKeepsNewPageNumbers checks that the page number migration skips
// a current configuration: default_page keeps the new meanings where 3 is the
// memory of the last page.
//
// TestMigrateKeepsNewPageNumbers 检查页面编号迁移跳过现行配置：
// default_page 保持新含义，3 表示记忆上次页面。
func TestMigrateKeepsNewPageNumbers(t *testing.T) {
	migrated, updated := migrateConfigContent("[app]\ndefault_page = 3\n")
	if updated {
		t.Fatalf("migration touched a current config:\n%s", migrated)
	}
	lines := strings.Split(migrated, "\n")
	if got, _, _ := sectionValue(lines, "[app]", "default_page"); got != "3" {
		t.Fatalf("default_page = %s, want 3", got)
	}
}

// TestMigrateRewritesOldPageNumbers checks that a configuration still holding
// the four-page keys gets its page numbers migrated once and that a second
// run keeps the numbers.
//
// TestMigrateRewritesOldPageNumbers 检查仍带四页布局键的配置迁移一次页面
// 编号，第二次运行编号不动。
func TestMigrateRewritesOldPageNumbers(t *testing.T) {
	migrated, updated := migrateConfigContent("[app]\ndefault_page = 3\nconfirm_quit_online = true\n")
	if !updated {
		t.Fatal("migration reported no change")
	}
	lines := strings.Split(migrated, "\n")
	if got, _, _ := sectionValue(lines, "[app]", "default_page"); got != "2" {
		t.Fatalf("default_page = %s, want the migrated value 2", got)
	}
	again, updated := migrateConfigContent(migrated)
	if updated {
		t.Fatalf("the second migration still rewrote the config:\n%s", again)
	}
	lines = strings.Split(again, "\n")
	if got, _, _ := sectionValue(lines, "[app]", "default_page"); got != "2" {
		t.Fatalf("default_page after the second migration = %s, want 2", got)
	}
}
