package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

//go:embed default_config.toml
var defaultConfigContent string

//go:embed default.jpg
var defaultCoverImage []byte

// Key is a custom type to handle a single key or a list of keys in the TOML file.
//
// Key 是一个自定义类型，用于处理TOML文件中的单个或多个按键配置。
type Key []string

// UnmarshalTOML allows the Key type to be parsed from either a string or a list of strings.
//
// UnmarshalTOML 允许 Key 类型从字符串或字符串列表解析。
func (k *Key) UnmarshalTOML(data []byte) error {
	var single string
	if err := toml.Unmarshal(data, &single); err == nil {
		*k = []string{single}
		return nil
	}

	var multi []string
	if err := toml.Unmarshal(data, &multi); err == nil {
		*k = multi
		return nil
	}

	return fmt.Errorf("key must be a string or a list of strings\n\n键必须是字符串或字符串列表")
}

// IconsConfig holds the customizable icons used in the player UI and the
// media tree.
//
// IconsConfig 保存播放器UI与媒体库树中可自定义的图标。
type IconsConfig struct {
	Play            string `toml:"play"`
	Pause           string `toml:"pause"`
	ProgressFilled  string `toml:"progress_filled"`
	ProgressEmpty   string `toml:"progress_empty"`
	RepeatOne       string `toml:"repeat_one"`
	RepeatAll       string `toml:"repeat_all"`
	Shuffle         string `toml:"shuffle"`
	NotificationOn  string `toml:"notifications_on"`
	NotificationOff string `toml:"notifications_off"`

	MediaSong             string `toml:"media_song"`
	MediaLocalRoot        string `toml:"media_local_root"`
	MediaFolder           string `toml:"media_folder"`
	MediaPlaylist         string `toml:"media_playlist"`
	MediaPlaylistReadonly string `toml:"media_playlist_readonly"`
	MediaLiked            string `toml:"media_liked"`
	MediaDaily            string `toml:"media_daily"`
	MediaRadar            string `toml:"media_radar"`
	MediaAlbum            string `toml:"media_album"`
	MediaAccountIn        string `toml:"media_account_in"`
	MediaAccountOut       string `toml:"media_account_out"`
	MediaSearchCat        string `toml:"media_search_cat"`
	MediaUnknown          string `toml:"media_unknown"`
}

// Config holds the application's configuration, loaded from a TOML file.
//
// Config 保存从TOML文件加载的应用程序配置。
type Config struct {
	Keymap      Keymap                 `toml:"keymap"`
	App         AppConfig              `toml:"app"`
	Online      OnlineConfig           `toml:"online"`
	Icons       map[string]IconsConfig `toml:"icons"`
	ActiveIcons *IconsConfig           `toml:"-"`
}

// OnlineConfig holds the settings of the online streaming page.
//
// OnlineConfig 保存在线串流页面的设置。
type OnlineConfig struct {
	NameFormat      string `toml:"name_format"`
	RadarPlaylistID int64  `toml:"radar_playlist_id"`
	CoverCacheMB    int    `toml:"cover_cache_mb"`
}

// AppConfig holds application-level configuration settings.
//
// AppConfig 保存应用程序级别的配置设置。
type AppConfig struct {
	MaxHistorySize             int    `toml:"max_history_size"`
	SwitchDebounceMs           int    `toml:"switch_debounce_ms"`
	LayoutDebounceMs           int    `toml:"layout_debounce_ms"`
	DefaultPage                int    `toml:"default_page"`
	DefaultPlayMode            int    `toml:"default_play_mode"`
	DefaultSort                int    `toml:"default_sort"`
	DefaultNameDisplayMedia    int    `toml:"default_name_display_media"`
	DefaultNameDisplayPlaylist int    `toml:"default_name_display_playlist"`
	SyncNameDisplay            bool   `toml:"sync_name_display"`
	DefaultLayout              int    `toml:"default_layout"`
	SessionMemory              int    `toml:"session_memory"`
	ConfirmQuitPlayer          bool   `toml:"confirm_quit_player"`
	ConfirmQuitPlaylist        bool   `toml:"confirm_quit_playlist"`
	ConfirmQuitMedia           bool   `toml:"confirm_quit_media"`
	HelpLanguage               string `toml:"help_language"`
	RememberVolume             bool   `toml:"remember_volume"`
	RememberPlaybackRate       bool   `toml:"remember_playback_rate"`
	DefaultColorR              int    `toml:"default_color_r"`
	DefaultColorG              int    `toml:"default_color_g"`
	DefaultColorB              int    `toml:"default_color_b"`
	ImageProtocol              string `toml:"image_protocol"`
	EnableNotifications        bool   `toml:"enable_notifications"`
	NetworkNoticeSilenceMs     int    `toml:"network_notice_silence_ms"`
	NetworkNoticeRecoveryMs    int    `toml:"network_notice_recovery_ms"`
	LibraryPath                string `toml:"library_path"`
	Storage                    string `toml:"storage"`
	DefaultCoverPath           string `toml:"default_cover_path"`
	EnableFolderCovers         bool   `toml:"enable_folder_covers"`
	FolderCoverImage           bool   `toml:"folder_cover_image"`
	FolderCoverMode            int    `toml:"folder_cover_mode"`
	Icons                      string `toml:"icons"`
	ShuffleHistoryWindow       int    `toml:"shuffle_history_window"`
	MaxSearchDirs              int    `toml:"max_search_dirs"`
	MinColumnWidth             int    `toml:"min_column_width"`
	RootColumnWidth            int    `toml:"root_column_width"`
	NavColumnWidth             int    `toml:"nav_column_width"`
	CardTextWidth              int    `toml:"card_text_width"`
	ProgressBarWidth           int    `toml:"progress_bar_width"`
	LibraryRefreshMs           int    `toml:"library_refresh_ms"`
	LibraryRefreshBgMs         int    `toml:"library_refresh_bg_ms"`
}

// Keymap defines all the keybindings for the application, organized by page.
//
// Keymap 定义了应用程序的所有按键绑定，按页面组织。
type Keymap struct {
	Global   GlobalKeymap   `toml:"global"`
	Player   PlayerKeymap   `toml:"player"`
	Playlist PlaylistKeymap `toml:"playlist"`
	Media    MediaKeymap    `toml:"media"`
}

// GlobalKeymap holds keybindings that work across all pages.
//
// GlobalKeymap 保存适用于所有页面的全局按键绑定。
type GlobalKeymap struct {
	Quit             Key `toml:"Quit"`
	ShowHelp         Key `toml:"ShowHelp"`
	CyclePages       Key `toml:"CyclePages"`
	SwitchToPlayer   Key `toml:"SwitchToPlayer"`
	SwitchToPlayList Key `toml:"SwitchToPlayList"`
	SwitchToMedia    Key `toml:"SwitchToMedia"`
}

// PlayerKeymap holds keybindings specific to the Player page.
//
// PlayerKeymap 保存播放器页面特有的按键绑定。
type PlayerKeymap struct {
	TogglePause         Key `toml:"TogglePause"`
	SeekForward         Key `toml:"SeekForward"`
	SeekBackward        Key `toml:"SeekBackward"`
	VolumeUp            Key `toml:"VolumeUp"`
	VolumeDown          Key `toml:"VolumeDown"`
	RateUp              Key `toml:"RateUp"`
	RateDown            Key `toml:"RateDown"`
	NextSong            Key `toml:"NextSong"`
	PrevSong            Key `toml:"PrevSong"`
	TogglePlayMode      Key `toml:"TogglePlayMode"`
	ToggleTextColor     Key `toml:"ToggleTextColor"`
	Reset               Key `toml:"Reset"`
	ToggleLayout        Key `toml:"ToggleLayout"`
	ToggleNotifications Key `toml:"ToggleNotifications"`
	ToggleLyrics        Key `toml:"ToggleLyrics"`
	ToggleTranslation   Key `toml:"ToggleTranslation"`
	LocateSong          Key `toml:"LocateSong"`
}

// MediaKeymap holds the keybindings of the Media page: the media library
// tree that merges the online catalog and the local music browsing.
//
// MediaKeymap 保存媒体库页面（在线曲库与本地浏览合并后的媒体库树）的按键绑定。
type MediaKeymap struct {
	// Normal mode keybindings
	// 普通模式按键绑定
	NavUp           Key `toml:"NavUp"`
	NavDown         Key `toml:"NavDown"`
	NavEnterDir     Key `toml:"NavEnterDir"`
	NavExitDir      Key `toml:"NavExitDir"`
	PlaySong        Key `toml:"PlaySong"`
	ToggleSelect    Key `toml:"ToggleSelect"`
	ToggleSelectAll Key `toml:"ToggleSelectAll"`
	Search          Key `toml:"Search"`
	Sort            Key `toml:"Sort"`
	NameDisplay     Key `toml:"NameDisplay"`
	PlaylistEdit    Key `toml:"PlaylistEdit"`

	// Search mode keybindings
	// 搜索模式按键绑定
	SearchMode SearchModeKeymap `toml:"SearchMode"`

	// Playlist edit mode keybindings
	// 歌单编辑模式按键绑定
	Edit EditModeKeymap `toml:"EditMode"`
}

// SearchModeKeymap holds keybindings specific to search mode.
//
// SearchModeKeymap 保存搜索模式特有的按键绑定。
type SearchModeKeymap struct {
	ConfirmSearch   Key `toml:"ConfirmSearch"`
	EscapeSearch    Key `toml:"EscapeSearch"`
	SearchBackspace Key `toml:"SearchBackspace"`
}

// EditModeKeymap holds keybindings specific to the playlist edit mode.
//
// EditModeKeymap 保存歌单编辑模式特有的按键绑定。
type EditModeKeymap struct {
	Exit         Key `toml:"Exit"`
	Cut          Key `toml:"Cut"`
	Copy         Key `toml:"Copy"`
	Paste        Key `toml:"Paste"`
	Select       Key `toml:"Select"`
	SelectAll    Key `toml:"SelectAll"`
	Delete       Key `toml:"Delete"`
	Create       Key `toml:"Create"`
	CopyInfo     Key `toml:"CopyInfo"`
	CopyID       Key `toml:"CopyID"`
	CopyName     Key `toml:"CopyName"`
	CopyArtist   Key `toml:"CopyArtist"`
	CopyAlbum    Key `toml:"CopyAlbum"`
	SearchInfo   Key `toml:"SearchInfo"`
	SearchID     Key `toml:"SearchID"`
	SearchName   Key `toml:"SearchName"`
	SearchArtist Key `toml:"SearchArtist"`
	SearchAlbum  Key `toml:"SearchAlbum"`
}

// PlaylistKeymap holds keybindings for the Playlist page.
//
// PlaylistKeymap 保存播放列表页面的按键绑定。
type PlaylistKeymap struct {
	// Normal mode keybindings
	// 普通模式按键绑定
	NavUp       Key `toml:"NavUp"`
	NavDown     Key `toml:"NavDown"`
	RemoveSong  Key `toml:"RemoveSong"`
	PlaySong    Key `toml:"PlaySong"`
	Search      Key `toml:"Search"`
	NameDisplay Key `toml:"NameDisplay"`

	// Search mode keybindings
	// 搜索模式按键绑定
	SearchMode SearchModeKeymap `toml:"SearchMode"`
}

// GlobalConfig is the global configuration instance.
//
// GlobalConfig 是全局配置实例。
var GlobalConfig *Config

// specialKeyMap maps string representations of special keys to their rune values.
//
// specialKeyMap 将特殊按键的字符串表示映射到它们的符文值。
var specialKeyMap = map[string]rune{
	"enter":      KeyEnter,
	"space":      ' ',
	"backspace":  KeyBackspace,
	"esc":        '\x1b',
	"tab":        '\t',
	"arrowup":    KeyArrowUp,
	"arrowdown":  KeyArrowDown,
	"arrowleft":  KeyArrowLeft,
	"arrowright": KeyArrowRight,
	"up":         KeyArrowUp,
	"down":       KeyArrowDown,
	"left":       KeyArrowLeft,
	"right":      KeyArrowRight,
}

// stringToRune converts a key string from the config to its corresponding rune.
// Modifiers live inside the string: "ctrl+x" is the control character, "alt+x"
// sets the high bit like the input reader, and "shift+x" is the upper case
// letter.
//
// stringToRune 将配置文件中的按键字符串转换为对应的符文。
// 修饰符写在字符串里："ctrl+x" 是控制字符，"alt+x" 像输入读取器一样置高位，
// "shift+x" 是大写字母。
func stringToRune(s string) (rune, error) {
	lower := strings.ToLower(s)
	if base, ok := strings.CutPrefix(lower, "ctrl+"); ok && len(base) == 1 {
		return rune(base[0]) & 0x1f, nil
	}
	if base, ok := strings.CutPrefix(lower, "alt+"); ok && len(base) == 1 {
		return rune(base[0]) | 0x80, nil
	}
	if base, ok := strings.CutPrefix(lower, "shift+"); ok && len(base) == 1 {
		return unicode.ToUpper(rune(base[0])), nil
	}
	if r, ok := specialKeyMap[lower]; ok {
		return r, nil
	}
	if len(s) == 1 {
		return rune(s[0]), nil
	}
	return 0, fmt.Errorf("invalid key: '%s'\n\n无效的键: '%s'", s, s)
}

// configValueLimits bound the numbers a configuration file may set: a column
// wider than the widest terminal is meaningless, a refresh interval beyond one
// day is indistinguishable from off, and a cover cache cap beyond 100 GiB no
// longer fits the byte counter. Values outside a limit fall back to the value
// the loader already used for an invalid one.
//
// configValueLimits 限定配置文件可设置的数值：比最宽终端还宽的列没有意义，
// 超过 1 天的刷新间隔与关闭无法区分，超过 100 GiB 的封面缓存上限放不进字节计数。
// 超出限定值的取值回退到加载器原本用于非法值的取值。
const (
	configMaxColumnWidth   = 500
	configMaxCoverCacheMB  = 102400
	configMaxRefreshMs     = 86400000
	configMaxDebounceMs    = 60000
	configMaxNoticeMs      = 86400000
	configMaxProgressWidth = 300
)

// LoadConfig loads the configuration from ~/.config/BM-online/config.toml.
// If the file doesn't exist, it creates it with default values.
// Also ensures the default cover image is copied to the config directory. The
// numeric settings are clamped to their limits, so a hand edited value can
// never size a column or a timer beyond what the interface and the storage can
// carry.
//
// LoadConfig 从 ~/.config/BM-online/config.toml 加载配置。
// 如果文件不存在，它会使用默认值创建它。
// 同时确保默认封面图片被复制到配置目录。数值配置项会被夹到各自的限定值，
// 手改的值不会把列宽或定时器撑到界面与存储承受不了的大小。
func LoadConfig() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("could not get user home directory: %v\n\n无法获取用户主目录: %v", err, err)
	}
	configPath := filepath.Join(home, ".config", "BM-online")
	if err := os.MkdirAll(configPath, 0755); err != nil {
		return fmt.Errorf("could not create config directory: %v\n\n无法创建配置目录: %v", err, err)
	}

	// Copy default cover image if it doesn't exist
	defaultCoverPath := filepath.Join(configPath, "default.jpg")
	if _, err := os.Stat(defaultCoverPath); os.IsNotExist(err) {
		if err := os.WriteFile(defaultCoverPath, defaultCoverImage, 0644); err != nil {
			return fmt.Errorf("could not write default cover image: %v\n\n无法写入默认封面图片: %v", err, err)
		}
	}

	configFile := filepath.Join(configPath, "config.toml")

	if _, err := os.Stat(configFile); os.IsNotExist(err) {
		if err := os.WriteFile(configFile, []byte(defaultConfigContent), 0644); err != nil {
			return fmt.Errorf("could not write default config file: %v\n\n无法写入默认配置文件: %v", err, err)
		}
		var config Config
		if _, err := toml.Decode(defaultConfigContent, &config); err != nil {
			return fmt.Errorf("could not decode default config: %v\n\n无法解析默认配置: %v", err, err)
		}
		GlobalConfig = &config
	} else {
		if err := updateConfigFile(configFile); err != nil {
			return fmt.Errorf("could not update config file: %v\n\n无法更新配置文件: %v", err, err)
		}
		var config Config
		if _, err := toml.DecodeFile(configFile, &config); err != nil {
			return fmt.Errorf("could not decode config file: %v\n\n无法解析配置文件: %v", err, err)
		}
		GlobalConfig = &config
	}

	if GlobalConfig.App.SwitchDebounceMs <= 0 {
		GlobalConfig.App.SwitchDebounceMs = 200
	}
	if GlobalConfig.App.SwitchDebounceMs > configMaxDebounceMs {
		GlobalConfig.App.SwitchDebounceMs = configMaxDebounceMs
	}
	if GlobalConfig.App.LayoutDebounceMs <= 0 {
		GlobalConfig.App.LayoutDebounceMs = 200
	}
	if GlobalConfig.App.LayoutDebounceMs > configMaxDebounceMs {
		GlobalConfig.App.LayoutDebounceMs = configMaxDebounceMs
	}
	if GlobalConfig.App.SessionMemory < 0 || GlobalConfig.App.SessionMemory > 3 {
		GlobalConfig.App.SessionMemory = 3
	}
	if GlobalConfig.App.NetworkNoticeSilenceMs < 0 {
		GlobalConfig.App.NetworkNoticeSilenceMs = 3000
	}
	if GlobalConfig.App.NetworkNoticeSilenceMs > configMaxNoticeMs {
		GlobalConfig.App.NetworkNoticeSilenceMs = configMaxNoticeMs
	}
	if GlobalConfig.App.NetworkNoticeRecoveryMs < 0 {
		GlobalConfig.App.NetworkNoticeRecoveryMs = 120000
	}
	if GlobalConfig.App.NetworkNoticeRecoveryMs > configMaxNoticeMs {
		GlobalConfig.App.NetworkNoticeRecoveryMs = configMaxNoticeMs
	}
	if GlobalConfig.App.DefaultLayout < 0 || GlobalConfig.App.DefaultLayout > 4 {
		GlobalConfig.App.DefaultLayout = 4
	}
	if GlobalConfig.App.MinColumnWidth < 3 || GlobalConfig.App.MinColumnWidth > configMaxColumnWidth {
		GlobalConfig.App.MinColumnWidth = 15
	}
	if GlobalConfig.App.RootColumnWidth < 3 || GlobalConfig.App.RootColumnWidth > configMaxColumnWidth {
		GlobalConfig.App.RootColumnWidth = 20
	}
	if GlobalConfig.App.NavColumnWidth < 3 || GlobalConfig.App.NavColumnWidth > configMaxColumnWidth {
		GlobalConfig.App.NavColumnWidth = 36
	}
	if GlobalConfig.App.CardTextWidth < 3 || GlobalConfig.App.CardTextWidth > configMaxColumnWidth {
		GlobalConfig.App.CardTextWidth = 24
	}
	if GlobalConfig.App.ProgressBarWidth < 20 || GlobalConfig.App.ProgressBarWidth > configMaxProgressWidth {
		GlobalConfig.App.ProgressBarWidth = 70
	}
	if GlobalConfig.App.DefaultPage < 0 || GlobalConfig.App.DefaultPage > 3 {
		GlobalConfig.App.DefaultPage = 3
	}
	if GlobalConfig.App.MaxHistorySize < 0 {
		GlobalConfig.App.MaxHistorySize = 0
	}
	if GlobalConfig.App.LibraryRefreshMs < 0 {
		GlobalConfig.App.LibraryRefreshMs = 0
	}
	if GlobalConfig.App.LibraryRefreshMs > configMaxRefreshMs {
		GlobalConfig.App.LibraryRefreshMs = configMaxRefreshMs
	}
	if GlobalConfig.App.LibraryRefreshBgMs < 0 {
		GlobalConfig.App.LibraryRefreshBgMs = 0
	}
	if GlobalConfig.App.LibraryRefreshBgMs > configMaxRefreshMs {
		GlobalConfig.App.LibraryRefreshBgMs = configMaxRefreshMs
	}
	if GlobalConfig.Online.CoverCacheMB < 0 {
		GlobalConfig.Online.CoverCacheMB = 0
	}
	if GlobalConfig.Online.CoverCacheMB > configMaxCoverCacheMB {
		GlobalConfig.Online.CoverCacheMB = configMaxCoverCacheMB
	}
	if GlobalConfig.Online.NameFormat == "" {
		GlobalConfig.Online.NameFormat = "artist - title"
	}
	applyMediaKeymapDefaults(&GlobalConfig.Keymap)
	GlobalConfig.App.HelpLanguage = resolveHelpLanguage(GlobalConfig.App.HelpLanguage)

	resolveIconSet(GlobalConfig)

	return validateKeymap(GlobalConfig.Keymap)
}

// applyMediaKeymapDefaults fills the keybindings of the media page and the
// media page jump key when the config file predates them.
//
// applyMediaKeymapDefaults 在配置文件早于媒体库页面时，为媒体库页面的按键绑定
// 和媒体库页面跳转键填充默认值。
func applyMediaKeymapDefaults(keymap *Keymap) {
	if len(keymap.Global.SwitchToMedia) == 0 {
		keymap.Global.SwitchToMedia = Key{"3"}
	}
	target := &keymap.Media
	fields := []*Key{
		&target.NavUp, &target.NavDown, &target.NavEnterDir, &target.NavExitDir,
		&target.PlaySong, &target.ToggleSelect, &target.ToggleSelectAll,
		&target.Search, &target.Sort, &target.NameDisplay,
		&target.PlaylistEdit,
		&target.SearchMode.ConfirmSearch, &target.SearchMode.EscapeSearch,
		&target.SearchMode.SearchBackspace,
		&target.Edit.Exit, &target.Edit.Cut, &target.Edit.Copy, &target.Edit.Paste,
		&target.Edit.Select, &target.Edit.SelectAll, &target.Edit.Delete,
		&target.Edit.Create,
	}
	source := []Key{
		{"k", "w", "up"}, {"j", "s", "down"}, {"l", "d", "right"}, {"h", "a", "left"},
		{"enter"}, {"space"}, {"e"},
		{"/", "f"}, {","}, {"."},
		{"ctrl+e", "shift+e", "alt+x", "ctrl+y"},
		{"enter"}, {"esc"}, {"backspace"},
		{"esc", "ctrl+c"}, {"x"}, {"y"}, {"p"},
		{"space"}, {"ctrl+a"}, {"shift+d", "z"}, {"e"},
	}
	for i, field := range fields {
		if len(*field) == 0 {
			*field = source[i]
		}
	}
}

// sectionHasKey reports whether key appears as a line inside the given TOML
// section, so the same key can be patched into several sections independently.
//
// sectionHasKey 报告 key 是否作为配置行出现在指定的 TOML 节内，使同一个键
// 可以独立地补写进多个节。
func sectionHasKey(content, section, key string) bool {
	inSection := false
	for line := range strings.SplitSeq(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			if strings.Contains(line, section) {
				inSection = true
				continue
			}
			if inSection {
				break
			}
		}
		if inSection && strings.HasPrefix(trimmed, key) {
			return true
		}
	}
	return false
}

// stripDeprecatedKey removes a deprecated configuration key together with the
// contiguous comment block directly above it, so retired options do not linger
// in configuration files written by older versions.
//
// stripDeprecatedKey 移除废弃的配置项及其正上方连续的注释块，
// 使旧版本写入的已废弃选项不再残留于配置文件中。
func stripDeprecatedKey(content, key string) (string, bool) {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	pending := make([]string, 0)
	changed := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			pending = append(pending, line)
			continue
		}
		rest := ""
		if strings.HasPrefix(trimmed, key) {
			rest = strings.TrimSpace(trimmed[len(key):])
		}
		if rest != "" && rest[0] == '=' {
			pending = pending[:0]
			changed = true
			continue
		}
		out = append(out, pending...)
		pending = pending[:0]
		out = append(out, line)
	}
	out = append(out, pending...)
	return strings.Join(out, "\n"), changed
}

// sectionRange returns the half open line range of a TOML section body, from
// its header line up to the next header line or the end of the file. It
// returns a negative start when the section is absent. Subsections such as
// [keymap.media.SearchMode] count as their own sections.
//
// sectionRange 返回 TOML 节体的半开行区间，从节头行到下一个节头行或文件末尾。
// 节不存在时返回负的起始值。[keymap.media.SearchMode] 这类子节算独立的节。
func sectionRange(lines []string, header string) (int, int) {
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[") {
			continue
		}
		if start < 0 {
			if trimmed == header {
				start = i
			}
			continue
		}
		return start, i
	}
	if start >= 0 {
		return start, len(lines)
	}
	return -1, -1
}

// splitKeyValue splits a TOML assignment line into its key and value. It
// reports false for comments, headers and lines without an assignment.
//
// splitKeyValue 把 TOML 赋值行拆成键和值。注释、节头与无赋值的行返回 false。
func splitKeyValue(line string) (key, value string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "[") {
		return "", "", false
	}
	k, v, found := strings.Cut(trimmed, "=")
	if !found {
		return "", "", false
	}
	return strings.TrimSpace(k), strings.TrimSpace(v), true
}

// spliceLines replaces lines[start:end] with the replacement lines.
//
// spliceLines 用 replacement 行替换 lines[start:end]。
func spliceLines(lines []string, start, end int, replacement []string) []string {
	out := make([]string, 0, len(lines)-(end-start)+len(replacement))
	out = append(out, lines[:start]...)
	out = append(out, replacement...)
	out = append(out, lines[end:]...)
	return out
}

// lineIndent returns the leading whitespace of a line.
//
// lineIndent 返回一行开头的空白。
func lineIndent(line string) string {
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

// sectionHasLineKey reports whether a section assigns the given key.
//
// sectionHasLineKey 报告某个节是否赋值了给定的键。
func sectionHasLineKey(lines []string, header, key string) bool {
	s, e := sectionRange(lines, header)
	if s < 0 {
		return false
	}
	for _, line := range lines[s:e] {
		if k, _, ok := splitKeyValue(line); ok && k == key {
			return true
		}
	}
	return false
}

// insertSectionKey appends an assignment with its comment block right after a
// section header. It reports whether the section existed and the key was
// inserted.
//
// insertSectionKey 在节头之后插入带注释块的赋值行。
// 返回节是否存在且键已插入。
func insertSectionKey(lines []string, header string, comment []string, assignment string) ([]string, bool) {
	s, _ := sectionRange(lines, header)
	if s < 0 {
		return lines, false
	}
	block := make([]string, 0, len(comment)+1)
	block = append(block, "")
	block = append(block, comment...)
	block = append(block, assignment)
	return spliceLines(lines, s+1, s+1, block), true
}

// keymapEditSection is the playlist edit mode keymap block appended to config
// files that predate the mode.
//
// keymapEditSection 是补写给早于该模式的配置文件的歌单编辑模式按键块。
const keymapEditSection = `
[keymap.media.EditMode]

    # Playlist edit mode keybindings - the yazi style editor opened with
    # PlaylistEdit. x cuts, y copies, p pastes, ctrl+a marks all rows and
    # shift+d or z delete. Cut, delete and paste do nothing on Daily
    # Recommendations and Personal Radar.
    #
    # 歌单编辑模式快捷键 - 用 PlaylistEdit 打开的 yazi 风格编辑器。
    # x 剪切，y 复制，p 粘贴，ctrl+a 标记全部行，shift+d 与 z 删除。
    # 剪切、删除与粘贴对每日推荐和私人雷达禁用。

    # Leave the playlist edit mode.
    #
    # 退出歌单编辑模式。
    Exit = ["esc", "ctrl+c"]

    # Cut the marked rows.
    #
    # 剪切已标记的行。
    Cut = ["x"]

    # Copy the marked rows.
    #
    # 复制已标记的行。
    Copy = ["y"]

    # Paste into the current playlist, and commit the picked result in the search picker.
    #
    # 粘贴到当前歌单；搜索屏选择器里提交选中的结果。
    Paste = ["p"]

    # Mark or unmark the row under the cursor.
    #
    # 标记或取消标记光标处的行。
    Select = ["space"]

    # Mark or unmark every row of the current level.
    #
    # 标记或取消当前层的全部行。
    SelectAll = ["ctrl+a"]

    # Delete the marked rows.
    #
    # 删除已标记的行。
    Delete = ["shift+d", "z"]

    # Create one folder on a local directory level or one playlist on the
    # account playlist list. The root and every level without those two never
    # grow new rows this way.
    #
    # 在本地目录层新建文件夹，在账号歌单列表层新建歌单。
    # 根层与其余层级一律不这样长新行。
    Create = ["e"]

    # Open the copy information prefix - the next key picks what the row under
    # the cursor copies. The prefix waits for this long at most.
    #
    # 打开复制信息前缀 - 下一个键选择光标行复制什么。
    # 前缀最多等待这么久。
    CopyInfo = ["c"]

    # Copy the song id on an online row and the path on a local row. A playlist,
    # an album or an artist row copies its id.
    #
    # 在线行复制歌曲 id，本地行复制路径。歌单、专辑与歌手行复制它的 id。
    CopyID = ["c"]

    # Copy the name of the row: the song title, the file name or the folder name.
    #
    # 复制该行的名字：歌名、文件名或文件夹名。
    CopyName = ["n"]

    # Copy the artist of a song row, the album artist of an album row and the
    # artist of an artist row. Rows without one report the missing information.
    #
    # 歌曲行复制歌手，专辑行复制专辑艺人，歌手行复制歌手名。
    # 没有这项信息的行报告缺失。
    CopyArtist = ["s"]

    # Copy the album of a song row or the name of an album row. Rows without
    # one report the missing information.
    #
    # 歌曲行复制专辑，专辑行复制专辑名。没有这项信息的行报告缺失。
    CopyAlbum = ["d"]

    # Open the search prefix - the next key picks what the row under the cursor
    # searches. The prefix waits for this long at most.
    #
    # 打开搜索前缀 - 下一个键选择用光标行的哪项信息搜索。
    # 前缀最多等待这么久。
    SearchInfo = ["f"]

    # Search the id of a song, a playlist, an album or an artist row.
    #
    # 用歌曲、歌单、专辑或歌手行的 id 搜索。
    SearchID = ["c"]

    # Search the song title of a song row or a local file.
    #
    # 用歌曲行或本地文件的歌名搜索。
    SearchName = ["n"]

    # Search the artist of a song row, the album artist of an album row and the
    # artist of an artist row.
    #
    # 用歌曲行的歌手、专辑行的专辑艺人、歌手行的歌手名搜索。
    SearchArtist = ["s"]

    # Search the album of a song row or the name of an album row.
    #
    # 用歌曲行的专辑或专辑行的专辑名搜索。
    SearchAlbum = ["d"]
`

// migrateConfigContent upgrades a configuration file written before the media
// page merge. The [keymap.library] and [keymap.online] sections become
// [keymap.media], the page jump keys collapse into SwitchToMedia and the
// options of the two retired pages take their merged names. Old values carry
// over. It also rewrites the retired media icon defaults in [icons.default] to
// the current glyphs, the old default delete keys of the playlist edit mode
// and the old default song locate key, which gains its second binding. Values
// that differ from the old defaults stay unchanged.
//
// migrateConfigContent 升级媒体库页面合并之前写入的配置文件。[keymap.library]
// 与 [keymap.online] 变为 [keymap.media]，页面跳转键合并为 SwitchToMedia，
// 两个下线页面的选项改为合并后的名字。旧取值全部沿用。它同时把
// [icons.default] 里已换掉的媒体库图标默认值改写为当前字符，
// 把歌单编辑模式的旧默认删除键与旧默认的定位歌曲键一并升级，
// 后者补上第二个按键。与旧默认值不同的取值保持不变。
// configPredatesPageMerge reports whether the configuration still carries the
// keys and sections of the four-page layout. The page number migration must
// run only for such files: a current configuration reuses the same numbers
// with new meanings, so rewriting it would corrupt default_page.
//
// configPredatesPageMerge 检查配置是否还带四页布局的键与节。页面编号迁移
// 只对这类文件运行：现行配置的编号含义已变，改写会破坏 default_page。
func configPredatesPageMerge(lines []string) bool {
	for _, header := range []string{"[keymap.online]", "[keymap.library]", "[keymap.library.SearchMode]"} {
		if s, _ := sectionRange(lines, header); s >= 0 {
			return true
		}
	}
	for _, marker := range [][2]string{
		{"[keymap.global]", "SwitchToOnline"},
		{"[keymap.global]", "SwitchToLibrary"},
		{"[app]", "confirm_quit_online"},
		{"[app]", "confirm_quit_library"},
		{"[app]", "default_name_display_library"},
	} {
		if sectionHasLineKey(lines, marker[0], marker[1]) {
			return true
		}
	}
	return false
}

func migrateConfigContent(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	updated := false
	oldPages := configPredatesPageMerge(lines)

	playSong := `    PlaySong = ["enter"]`
	if s, e := sectionRange(lines, "[keymap.online]"); s >= 0 {
		for _, line := range lines[s:e] {
			if k, v, ok := splitKeyValue(line); ok && k == "PlaySong" {
				playSong = "    PlaySong = " + v
			}
		}
	}

	onlineSwitch, librarySwitch := "", ""
	if s, e := sectionRange(lines, "[keymap.global]"); s >= 0 {
		for _, line := range lines[s:e] {
			k, v, ok := splitKeyValue(line)
			if !ok {
				continue
			}
			switch k {
			case "SwitchToOnline":
				onlineSwitch = v
			case "SwitchToLibrary":
				librarySwitch = v
			}
		}
	}

	quitOnline, quitLibrary, nameDisplayLibrary := "", "", ""
	if s, e := sectionRange(lines, "[app]"); s >= 0 {
		for _, line := range lines[s:e] {
			k, v, ok := splitKeyValue(line)
			if !ok {
				continue
			}
			switch k {
			case "confirm_quit_online":
				quitOnline = v
			case "confirm_quit_library":
				quitLibrary = v
			case "default_name_display_library":
				nameDisplayLibrary = v
			}
		}
	}

	if mediaStart, _ := sectionRange(lines, "[keymap.media]"); mediaStart < 0 {
		if s, e := sectionRange(lines, "[keymap.library]"); s >= 0 {
			body := make([]string, 0, e-s)
			for _, line := range lines[s+1 : e] {
				if k, _, ok := splitKeyValue(line); ok && k == "PlaySong" {
					continue
				}
				body = append(body, line)
			}
			replacement := append([]string{"[keymap.media]"}, body...)
			replacement = append(replacement, playSong)
			lines = spliceLines(lines, s, e, replacement)
			updated = true
		}
		for i, line := range lines {
			if strings.TrimSpace(line) == "[keymap.library.SearchMode]" {
				lines[i] = strings.Replace(line, "[keymap.library.SearchMode]", "[keymap.media.SearchMode]", 1)
				updated = true
			}
		}
	}

	for _, header := range []string{"[keymap.online]", "[keymap.library.SearchMode]", "[keymap.library]"} {
		if s, e := sectionRange(lines, header); s >= 0 {
			lines = spliceLines(lines, s, e, nil)
			updated = true
		}
	}

	if !sectionHasLineKey(lines, "[keymap.global]", "SwitchToMedia") {
		value := onlineSwitch
		if value == "" {
			value = librarySwitch
		}
		if value == "" {
			value = `["3"]`
		}
		var inserted bool
		lines, inserted = insertSectionKey(lines, "[keymap.global]", []string{
			"    # Switch to the Media page.",
			"    #",
			"    # 切换到媒体库页面。",
		}, "    SwitchToMedia = "+value)
		if inserted {
			updated = true
		}
	}

	if s, e := sectionRange(lines, "[app]"); oldPages && s >= 0 {
		for i := s; i < e; i++ {
			k, v, ok := splitKeyValue(lines[i])
			if !ok || k != "default_page" {
				continue
			}
			newValue := v
			switch v {
			case "3":
				newValue = "2"
			case "4":
				newValue = "3"
			}
			if newValue != v {
				lines[i] = lineIndent(lines[i]) + "default_page = " + newValue
				updated = true
			}
		}
	}

	if !sectionHasLineKey(lines, "[app]", "confirm_quit_media") && (quitOnline != "" || quitLibrary != "") {
		merged := "false"
		if quitOnline == "true" || quitLibrary == "true" {
			merged = "true"
		}
		var inserted bool
		lines, inserted = insertSectionKey(lines, "[app]", []string{
			"# Whether to show a quit confirmation prompt on the Media page.",
			"# Press enter to quit and esc to close the prompt.",
			"#",
			"# 是否在媒体库页面退出时显示确认提示。",
			"# 按 enter 退出程序，按 esc 关闭提示。",
		}, "confirm_quit_media = "+merged)
		if inserted {
			updated = true
		}
	}

	if !sectionHasLineKey(lines, "[app]", "default_name_display_media") && nameDisplayLibrary != "" {
		var inserted bool
		lines, inserted = insertSectionKey(lines, "[app]", []string{
			"# Default song name display mode of the Media lists - see default_name_display_media in the default config for the mode values.",
			"#",
			"# 媒体库列表的默认歌曲名显示模式 - 模式取值见默认配置中的 default_name_display_media。",
		}, "default_name_display_media = "+nameDisplayLibrary)
		if inserted {
			updated = true
		}
	}

	for i, line := range lines {
		if k, v, ok := splitKeyValue(line); ok && k == "help_language" && strings.EqualFold(v, `"en"`) {
			lines[i] = lineIndent(line) + `help_language = "auto"`
			updated = true
		}
	}

	oldIcons := map[string][2]string{
		"media_local_root": {`"■"`, `"●"`},
		"media_folder":     {`"▣"`, `"●"`},
		"media_liked":      {`"♥"`, `"●"`},
		"media_daily":      {`"★"`, `"●"`},
		"media_radar":      {`"⚑"`, `"●"`},
		"media_album":      {`"▤"`, `"☰"`},
		"media_account_in": {`"✉"`, `"●"`},
		"media_search_cat": {`"◆"`, `"●"`},
		"media_unknown":    {`"▸"`, `"●"`},
	}
	if s, e := sectionRange(lines, "[icons.default]"); s >= 0 {
		for i := s; i < e; i++ {
			k, v, ok := splitKeyValue(lines[i])
			if !ok {
				continue
			}
			pair, hit := oldIcons[k]
			if !hit || v != pair[0] {
				continue
			}
			lines[i] = lineIndent(lines[i]) + k + " = " + pair[1]
			updated = true
		}
	}

	if s, e := sectionRange(lines, "[keymap.media.EditMode]"); s >= 0 {
		for i := s; i < e; i++ {
			k, v, ok := splitKeyValue(lines[i])
			if !ok || k != "Delete" {
				continue
			}
			normalized := strings.ReplaceAll(v, " ", "")
			if normalized != `["d","z"]` {
				continue
			}
			lines[i] = lineIndent(lines[i]) + `Delete = ["shift+d", "z"]`
			updated = true
		}
		for _, entry := range []struct {
			name  string
			value string
		}{
			{"CopyInfo", `CopyInfo = ["c"]`},
			{"CopyID", `CopyID = ["c"]`},
			{"CopyName", `CopyName = ["n"]`},
			{"CopyArtist", `CopyArtist = ["s"]`},
			{"CopyAlbum", `CopyAlbum = ["d"]`},
			{"SearchInfo", `SearchInfo = ["f"]`},
			{"SearchID", `SearchID = ["c"]`},
			{"SearchName", `SearchName = ["n"]`},
			{"SearchArtist", `SearchArtist = ["s"]`},
			{"SearchAlbum", `SearchAlbum = ["d"]`},
		} {
			if sectionHasLineKey(lines, "[keymap.media.EditMode]", entry.name) {
				continue
			}
			var inserted bool
			lines, inserted = insertSectionKey(lines, "[keymap.media.EditMode]", []string{
				"# Copy information of the row under the cursor.",
				"#",
				"# 复制光标行信息的按键。",
			}, entry.value)
			if inserted {
				updated = true
			}
		}
	}

	if s, e := sectionRange(lines, "[keymap.media]"); s >= 0 {
		for i := s; i < e; i++ {
			k, v, ok := splitKeyValue(lines[i])
			if !ok || k != "Search" {
				continue
			}
			normalized := strings.ReplaceAll(v, " ", "")
			if normalized != `["/","f"]` {
				continue
			}
			lines[i] = lineIndent(lines[i]) + `Search = ["/"]`
			updated = true
		}
	}

	if s, e := sectionRange(lines, "[keymap.player]"); s >= 0 {
		for i := s; i < e; i++ {
			k, v, ok := splitKeyValue(lines[i])
			if !ok || k != "LocateSong" {
				continue
			}
			normalized := strings.ReplaceAll(v, " ", "")
			if normalized != `["alt+h"]` && normalized != `"alt+h"` {
				continue
			}
			lines[i] = lineIndent(lines[i]) + `LocateSong = ["alt+h", "alt+x"]`
			updated = true
		}
	}

	result := strings.Join(lines, "\n")
	for _, retired := range []string{"SwitchToOnline", "SwitchToLibrary", "confirm_quit_online", "confirm_quit_library", "default_name_display_library", "cache_size"} {
		var stripped bool
		result, stripped = stripDeprecatedKey(result, retired)
		if stripped {
			updated = true
		}
	}
	if strings.Contains(result, "[keymap.media]") && !strings.Contains(result, "[keymap.media.EditMode]") {
		result += "\n\n" + keymapEditSection
		updated = true
	}
	if !updated {
		return content, false
	}
	return result, true
}

// nameDisplayMemoryMarkerEN and nameDisplayMemoryMarkerZH are the wording of
// the mode list comment written before the cover card mode took number 5. The
// number 5 meant the memory mode back then, and the wording marks such a
// config file.
//
// nameDisplayMemoryMarkerEN 与 nameDisplayMemoryMarkerZH 是封面卡片模式取得
// 编号 5 之前写入的取值列表注释措辞。当年编号 5 表示记忆模式，
// 该措辞标记这类配置文件。
const (
	nameDisplayMemoryMarkerEN = "5 = memory (use saved mode from last session)"
	nameDisplayMemoryMarkerZH = "5 = 记忆（使用上次保存的模式）"
)

// migrateNameDisplayCoverCard rewrites the name display options of a config
// file written before the cover card mode took number 5. The old number 5
// meant the memory mode and keeps that meaning as number 6. The mode list
// comment is rewritten in the same pass, so the old wording is gone and a
// later number 5 keeps the cover card meaning. A config without the old
// wording is left untouched.
//
// migrateNameDisplayCoverCard 改写封面卡片模式取得编号 5 之前写入的配置文件里的
// 歌曲名显示选项。旧编号 5 表示记忆模式，如今由编号 6 表示。取值列表注释在
// 同一次改写中更新，旧措辞消失后，此后写入的编号 5 保持封面卡片含义。
// 不含旧措辞的配置保持不变。
func migrateNameDisplayCoverCard(content string) (string, bool) {
	if !strings.Contains(content, nameDisplayMemoryMarkerEN) && !strings.Contains(content, nameDisplayMemoryMarkerZH) {
		return content, false
	}
	updated := false
	for _, rewrite := range [][2]string{
		{nameDisplayMemoryMarkerEN, "5 = cover card (cover on the left, title over the artist and album on the right), 6 = memory (use saved mode from last session)"},
		{nameDisplayMemoryMarkerZH, "5 = 封面卡片（左侧封面，右侧上行歌名下行歌手与专辑）, 6 = 记忆（使用上次保存的模式）"},
	} {
		if strings.Contains(content, rewrite[0]) {
			content = strings.ReplaceAll(content, rewrite[0], rewrite[1])
			updated = true
		}
	}
	valueRewrite := regexp.MustCompile(`(default_name_display_(?:library|media|playlist)\s*=\s*)5\b`)
	if valueRewrite.MatchString(content) {
		content = valueRewrite.ReplaceAllString(content, "${1}6")
		updated = true
	}
	return content, updated
}

// updateConfigFile checks for missing keys in the config file and adds defaults.
//
// updateConfigFile 检查配置文件中是否有缺失的键，并添加默认值。
func updateConfigFile(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}

	content := string(data)
	updated := false

	content, nameDisplayMigrated := migrateNameDisplayCoverCard(content)
	if nameDisplayMigrated {
		updated = true
	}

	var migrated bool
	content, migrated = migrateConfigContent(content)
	if migrated {
		updated = true
	}

	for _, deprecated := range []string{"confirm_quit", "default_layout_narrow", "default_layout_wide", "remember_library_path", "playlist_history", "autostart_last_played", "SwitchToOnline", "SwitchToLibrary", "confirm_quit_online", "confirm_quit_library", "default_name_display_library", "cache_size", "column_ratio"} {
		var stripped bool
		content, stripped = stripDeprecatedKey(content, deprecated)
		if stripped {
			updated = true
		}
	}

	missingKeys := []struct {
		section string
		key     string
		value   string
		comment string
	}{
		{"[keymap.global]", "ShowHelp", "    ShowHelp = [\"?\"]", "    # Show the keyboard shortcuts help page.\n    #\n    # 显示快捷键帮助页面。"},
		{"[keymap.global]", "SwitchToMedia", "    SwitchToMedia = [\"3\"]", "    # Switch to the Media page.\n    #\n    # 切换到媒体库页面。"},
		{"[keymap.player]", "ToggleLayout", "    ToggleLayout = [\"o\"]", "    # Toggle layout mode (only works in wide/narrow mode).\n    #\n    # 切换布局模式（仅在宽/窄模式下有效）。"},
		{"[keymap.media]", "PlaySong", "    PlaySong = [\"enter\"]", "    # Run the entry under the cursor: a song joins the playlist and plays, a\n    # playlist folder replaces the playlist and starts playing without opening\n    # the song list: the first song, or a random one in shuffle mode. The song\n    # list opens with the enter-directory key.\n    #\n    # 执行光标处的条目：歌曲加入播放列表并播放，歌单文件夹替换播放列表并开始\n    # 播放，不打开歌曲层：从第一首开始，随机模式下随机选一首。歌曲层用进入键打开。"},
		{"[keymap.media]", "Sort", "    Sort = [\",\"]", "    # Sort key - local levels cycle the sort mode (default, modified time,\n    # selected) and remember it. Online levels switch between their own order\n    # and name order and fall back to their own order on the next entry. Only\n    # the current level re-sorts; search results never take part.\n    #\n    # 排序键 - 本地层循环排序方式（默认、按修改时间、按选中）并记忆。\n    # 在线层在自身顺序与名称序之间切换，下次进入恢复自身顺序。\n    # 只有当前层重排，搜索结果不参与。"},
		{"[keymap.media]", "NameDisplay", "    NameDisplay = [\".\"]", "    # Toggle the song name display mode - cycles default, hide extension, force align, title first, title first with align and cover card.\n    # The cover card mode joins the cycle on the Media page and the PlayList.\n    # Inside terminal multiplexers the mode stays out of the cycle.\n    # Names without a \" - \" separator are always shown unchanged.\n    #\n    # 切换歌曲名显示模式 - 在默认、隐藏后缀、强制对齐、歌名在前、歌名在前且对齐、封面卡片之间循环。\n    # 封面卡片模式在媒体库页面与播放列表进入循环。\n    # 终端复用器内该模式不进循环。\n    # 不含 \" - \" 分隔符的名称始终原样显示。"},
		{"[keymap.media]", "PlaylistEdit", "    PlaylistEdit = [\"ctrl+e\", \"shift+e\", \"alt+x\", \"ctrl+y\"]", "    # Open the playlist edit mode - the yazi style editor for the account playlists.\n    #\n    # 打开歌单编辑模式 - 管理账号歌单的 yazi 风格编辑器。"},
		{"[keymap.playlist]", "NameDisplay", "    NameDisplay = [\".\"]", "    # Toggle the song name display mode - cycles default, hide extension, force align, title first, title first with align and cover card.\n    # The cover card mode joins the cycle on the Media page and the PlayList.\n    # Inside terminal multiplexers the mode stays out of the cycle.\n    # Names without a \" - \" separator are always shown unchanged.\n    #\n    # 切换歌曲名显示模式 - 在默认、隐藏后缀、强制对齐、歌名在前、歌名在前且对齐、封面卡片之间循环。\n    # 封面卡片模式在媒体库页面与播放列表进入循环。\n    # 终端复用器内该模式不进循环。\n    # 不含 \" - \" 分隔符的名称始终原样显示。"},
		{"[keymap.player]", "ToggleNotifications", "    ToggleNotifications = [\"n\"]", "    # Toggle desktop notifications for song changes and network waits (runtime only, the\n    # startup state comes from enable_notifications).\n    #\n    # 切换歌曲变更与网络提示的桌面通知（仅运行时生效，启动状态来自 enable_notifications）。"},
		{"[keymap.player]", "ToggleLyrics", "    ToggleLyrics = [\"y\"]", "    # Toggle the lyric panel on the player page.\n    #\n    # 切换播放页的歌词面板。"},
		{"[keymap.player]", "ToggleTranslation", "    ToggleTranslation = [\"t\"]", "    # Toggle the translation under each lyric line. Only works while the\n    # lyric panel is open.\n    #\n    # 切换歌词下方的翻译。仅在歌词面板打开时有效。"},
		{"[keymap.player]", "LocateSong", "    LocateSong = [\"alt+h\", \"alt+x\"]", "    # Jump to the Media page on one temporary root row for the playing song\n    # and open the playlist edit mode. The row lands in the clipboard and the\n    # cursor parks on My Liked Music, so one paste key saves it and leaves\n    # the edit mode.\n    #\n    # 跳到媒体库，把正在播放的歌落到根层临时行上，打开歌单编辑模式。\n    # 该行进剪贴板，光标停在「我喜欢的音乐」上，按一次粘贴键即可收藏并退出编辑模式。"},
		{"[icons.default]", "play", "play = \"▶\"", "# Play icon - shown when paused.\n#\n# 播放图标 - 暂停时显示。"},
		{"[icons.default]", "pause", "pause = \"⏸\"", "# Pause icon - shown when playing.\n#\n# 暂停图标 - 播放时显示。"},
		{"[icons.default]", "progress_filled", "progress_filled = \"█\"", "# Progress bar filled character.\n#\n# 进度条已播放部分字符。"},
		{"[icons.default]", "progress_empty", "progress_empty = \"░\"", "# Progress bar empty character.\n#\n# 进度条未播放部分字符。"},
		{"[icons.default]", "repeat_one", "repeat_one = \"🗘\"", "# Single song repeat mode icon.\n#\n# 单曲循环模式图标。"},
		{"[icons.default]", "repeat_all", "repeat_all = \"⇆\"", "# List repeat mode icon.\n#\n# 列表循环模式图标。"},
		{"[icons.default]", "shuffle", "shuffle = \"⤮\"", "# Shuffle/random mode icon.\n#\n# 随机播放模式图标。"},
		{"[icons.default]", "notifications_on", "notifications_on = \"🕭\"", "# Song change notifications enabled icon.\n#\n# 歌曲变更通知开启图标。"},
		{"[icons.default]", "notifications_off", "notifications_off = \"✗\"", "# Song change notifications disabled icon.\n#\n# 歌曲变更通知关闭图标。"},
		{"[icons.default]", "media_song", "media_song = \"♪\"", "# Media page icons - song row.\n#\n# 媒体库页面图标 - 歌曲行。"},
		{"[icons.default]", "media_local_root", "media_local_root = \"●\"", "# Local music root row.\n#\n# 本地音乐入口行。"},
		{"[icons.default]", "media_folder", "media_folder = \"●\"", "# Folder row: the my music folder and artists. Folder rows in the offline\n# mode and Local Music carry no icon and no leading spaces, like the folders\n# of the original BM.\n#\n# 文件夹行：我的音乐与歌手。离线模式与「本地音乐」中的文件夹行不带图标\n# 也不带前缀空格，与原版 BM 一致。"},
		{"[icons.default]", "media_playlist", "media_playlist = \"☰\"", "# Account playlist row.\n#\n# 账号歌单行。"},
		{"[icons.default]", "media_playlist_readonly", "media_playlist_readonly = \"●\"", "# Playlist row the account cannot modify.\n#\n# 账号无法修改的歌单行。"},
		{"[icons.default]", "media_liked", "media_liked = \"●\"", "# Liked music row.\n#\n# 我喜欢的音乐行。"},
		{"[icons.default]", "media_daily", "media_daily = \"●\"", "# Daily recommendations row.\n#\n# 每日推荐行。"},
		{"[icons.default]", "media_radar", "media_radar = \"●\"", "# Personal radar row.\n#\n# 私人雷达行。"},
		{"[icons.default]", "media_album", "media_album = \"☰\"", "# Album row of the online search.\n#\n# 在线搜索的专辑行。"},
		{"[icons.default]", "media_account_in", "media_account_in = \"●\"", "# Login row while logged out.\n#\n# 未登录时的登录行。"},
		{"[icons.default]", "media_account_out", "media_account_out = \"✕\"", "# Logout row while logged in.\n#\n# 已登录时的退出登录行。"},
		{"[icons.default]", "media_search_cat", "media_search_cat = \"●\"", "# Search result category row.\n#\n# 搜索结果分类行。"},
		{"[icons.default]", "media_unknown", "media_unknown = \"●\"", "# Fallback row of the media tree.\n#\n# 媒体库树的回退图标。"},
		{"[icons.xterm-ghostty]", "notifications_on", "notifications_on = \"🕭\"", ""},
		{"[icons.xterm-ghostty]", "notifications_off", "notifications_off = \"✗\"", ""},
		{"[app]", "max_history_size", "max_history_size = 100", "# Maximum number of history entries - limits the maximum number of playback history records.\n#\n# 最大历史记录数量 - 限制播放历史记录的最大条数"},
		{"[app]", "switch_debounce_ms", "switch_debounce_ms = 50", "# Song switching debounce time (milliseconds) - prevents rapid continuous song switching, avoiding misoperation.\n#\n# 切歌防抖时间（毫秒）- 防止快速连续切歌，避免误操作"},
		{"[online]", "cover_cache_mb", "cover_cache_mb = 500", "# Cover cache limit in megabytes - the least recently used covers are deleted beyond it.\n# Covers re-download on demand. 0 or less disables the limit.\n#\n# 封面缓存上限（兆字节）- 超出时删除最久未使用的封面。封面可按需重下。\n# 取 0 或更小的值时不限制。"},
		{"[app]", "default_page", "default_page = 3", "# Default starting page - the page displayed when the program starts.\n# 0 = Player page, 1 = PlayList page, 2 = Media page, 3 = memory (use saved page from last session).\n#\n# 默认启动页面 - 程序启动时显示的页面。\n# 0 = 播放器页面, 1 = 播放列表页面, 2 = 媒体库页面, 3 = 记忆（使用上次保存的页面）。"},
		{"[app]", "default_play_mode", "default_play_mode = 3", "# Default play mode - the playback mode when the program starts.\n# 0 = repeat one, 1 = repeat all, 2 = random, 3 = memory (use saved play mode from last session).\n# Memory falls back to repeat one when no play mode has been saved yet.\n#\n# 默认播放模式 - 程序启动时的播放模式。\n# 0 = 单曲循环, 1 = 列表循环, 2 = 随机播放, 3 = 记忆（使用上次保存的播放模式）。\n# 记忆模式在尚未保存播放模式时使用单曲循环。"},
		{"[app]", "default_sort", "default_sort = 3", "# Default sort mode - the sort order of the Media browsing lists when the program starts.\n# 0 = default (directories first, by name), 1 = modified time with the newest on top, 2 = selected on top, 3 = memory (use saved sort from last session).\n# Memory falls back to the default sort when no sort mode has been saved yet.\n# The sort mode can be changed at runtime from the Media page and the memory mode keeps that choice.\n#\n# 默认排序方式 - 程序启动时媒体库浏览列表的排序。\n# 0 = 默认（目录在前，按名称）, 1 = 按修改时间新的在上, 2 = 选中的在上, 3 = 记忆（使用上次保存的排序方式）。\n# 记忆模式在尚未保存排序方式时使用默认排序。\n# 排序方式可在媒体库页面运行时切换，记忆模式会沿用该选择。"},
		{"[app]", "default_name_display_media", "default_name_display_media = 6", "# Default song name display mode of the Media lists - how song names are shown in the browsing lists and the search results.\n# 0 = default (name as is), 1 = hide the file extension, 2 = force align, 3 = hide the extension with the title before the artist, 4 = hide the extension with the title before the artist and force align, 5 = cover card (cover on the left, title over the artist and album on the right), 6 = memory (use saved mode from last session).\n# Force align draws the separator at one fixed column so it lines up in every listing.\n# The cover card mode draws cover art rows on the Media page and the PlayList. Inside terminal multiplexers every page falls back to the text rows.\n# Names without a \" - \" separator are always shown unchanged. The mode can be changed at runtime and the memory mode keeps that choice.\n# sync_name_display decides whether the Media page and the PlayList share one mode; their search results follow their page.\n#\n# 媒体库列表的默认歌曲名显示模式 - 浏览列表和搜索结果中歌曲名的显示方式。\n# 0 = 默认（原名）, 1 = 隐藏文件后缀, 2 = 强制对齐, 3 = 隐藏后缀且歌名在前歌手在后, 4 = 隐藏后缀且歌名在前歌手在后并强制对齐, 5 = 封面卡片（左侧封面，右侧上行歌名下行歌手与专辑）, 6 = 记忆（使用上次保存的模式）。\n# 强制对齐把分隔符画在固定的一列，在每个列表内都对齐。\n# 封面卡片模式在媒体库页面与播放列表画带封面的行，终端复用器内各页回退为文本行。\n# 不含 \" - \" 分隔符的名称始终原样显示。模式可在运行时切换，记忆模式会沿用该选择。\n# sync_name_display 决定媒体库与播放列表是否共用一个模式，搜索结果跟随所在页面。"},
		{"[app]", "default_name_display_playlist", "default_name_display_playlist = 6", "# Default song name display mode of the PlayList - see default_name_display_media for the mode values.\n# The PlayList setting applies when sync_name_display is off; its search results follow it.\n#\n# 播放列表的默认歌曲名显示模式 - 模式取值见 default_name_display_media。\n# sync_name_display 关闭时播放列表用自己的设置，其搜索结果跟随该设置。"},
		{"[app]", "sync_name_display", "sync_name_display = true", "# Sync the song name display mode between the Media and the PlayList - one mode drives both pages and switching on either page applies to both.\n# Set to false to keep separate modes, the Media setting drives the Media and the PlayList setting drives the PlayList.\n#\n# 同步媒体库与播放列表的歌曲名显示模式 - 一个模式驱动两个页面，在任一页面切换都同时生效。\n# 设为 false 时各自独立，媒体库用媒体库的设置，播放列表用播放列表的设置。"},
		{"[app]", "session_memory", "session_memory = 3", "# Session memory - how much state to restore on startup.\n# 0 = nothing, 1 = remember the music folder, 2 = also the playlist, 3 = also resume the last played song.\n#\n# 会话记忆 - 启动时恢复多少状态。\n# 0 = 不记忆, 1 = 记住音乐文件夹, 2 = 同时记住播放列表, 3 = 同时继续播放上次的歌曲。"},
		{"[app]", "confirm_quit_player", "confirm_quit_player = true", "# Whether to show a quit confirmation prompt on the Player page.\n# Press enter to quit and esc to close the prompt.\n#\n# 是否在播放器页面退出时显示确认提示。\n# 按 enter 退出程序，按 esc 关闭提示。"},
		{"[app]", "confirm_quit_playlist", "confirm_quit_playlist = true", "# Whether to show a quit confirmation prompt on the PlayList page.\n# Press enter to quit and esc to close the prompt.\n#\n# 是否在播放列表页面退出时显示确认提示。\n# 按 enter 退出程序，按 esc 关闭提示。"},
		{"[app]", "confirm_quit_media", "confirm_quit_media = true", "# Whether to show a quit confirmation prompt on the Media page.\n# Press enter to quit and esc to close the prompt.\n#\n# 是否在媒体库页面退出时显示确认提示。\n# 按 enter 退出程序，按 esc 关闭提示。"},
		{"[app]", "help_language", "help_language = \"auto\"", "# Language of the interface texts - \"auto\" follows the system locale.\n# Supported values: auto, zh, en, ja, ko, ru, fr, de.\n#\n# 界面文本的语言 - \"auto\" 跟随系统区域设置。\n# 支持的取值：auto、zh、en、ja、ko、ru、fr、de。"},
		{"[app]", "remember_volume", "remember_volume = true", "# Whether to remember the volume of the last playback\n#\n# 是否记住上次播放的音量"},
		{"[app]", "remember_playback_rate", "remember_playback_rate = true", "# Whether to remember the playback rate\n#\n# 是否记录播放速度"},
		{"[app]", "default_color_r", "default_color_r = 100", "# Default text color - the color used for text display when no suitable color is found from album art.\n# RGB values range from 0 to 255.\n#\n# 默认文字颜色 - 当从专辑封面中找不到合适的颜色时，用于文字显示的颜色。\n# RGB 值的范围是 0 到 255。"},
		{"[app]", "default_color_g", "default_color_g = 149", ""},
		{"[app]", "default_color_b", "default_color_b = 237", ""},
		{"[app]", "image_protocol", "image_protocol = \"auto\"", "# Image rendering protocol - determines which terminal protocol to use for displaying album art.\n# Available options: \"auto\", \"kitty\", \"sixel\", \"iterm2\"\n# \"auto\" will automatically detect the best available protocol.\n#\n# 图像渲染协议 - 决定使用哪种终端协议来显示专辑封面。\n# 可用选项: \"auto\", \"kitty\", \"sixel\", \"iterm2\"\n# \"auto\" 会自动检测最佳可用协议。"},
		{"[app]", "enable_notifications", "enable_notifications = true", "# Enable desktop notifications - whether to show desktop notifications when songs change.\n# If true, the program will send desktop notifications using the freedesktop.org standard.\n#\n# 启用桌面通知 - 是否在歌曲切换时显示桌面通知。\n# 如果为true，程序将使用freedesktop.org标准发送桌面通知。"},
		{"[app]", "network_notice_silence_ms", "network_notice_silence_ms = 3000", "# Audible silence before the network notice pops (milliseconds) - only when the buffer runs dry and the listener really hears silence this long. 0 disables the notice.\n#\n# 网络提示弹出前的可听静音时长（毫秒）- 只有缓冲耗尽、听者真的静音这么久才弹提示。0 禁用该提示。"},
		{"[app]", "network_notice_recovery_ms", "network_notice_recovery_ms = 120000", "# Healthy playback before the network notice may pop again (milliseconds) - one shaky stretch of the link reports once and stays quiet until playback is healthy this long.\n#\n# 网络提示再次弹出前的健康播放时长（毫秒）- 一段不稳的链路只报告一次，播放连续健康这么久后才允许下一次。"},
		{"[app]", "storage", "storage = \"~/.config/BM-online/storage.json\"", "# Storage file path - used to save full path information entered by the user.\n#\n# 存储文件路径 - 用于保存用户输入的完整路径信息。"},
		{"[app]", "default_cover_path", "default_cover_path = \"~/.config/BM-online/default.jpg\"", "# Default cover art path - the image file to use when a song has no embedded cover art.\n# Supports JPG and PNG formats. If empty or the file doesn't exist, no cover will be shown.\n#\n# 默认封面图片路径 - 当歌曲没有内嵌封面时使用的图片文件。\n# 支持 JPG 和 PNG 格式。如果为空或文件不存在，则不显示封面。"},
		{"[app]", "enable_folder_covers", "enable_folder_covers = true", "# Enable folder cover art - when a song has no embedded cover art, search for image files\n# (jpg, jpeg, png) in the same folder and use one as the cover.\n# If multiple images are found, one is randomly selected.\n# Priority is given to files with names containing cover-related keywords (cover, folder, album, etc.)\n#\n# 启用文件夹封面功能 - 当歌曲没有内嵌封面时，在相同文件夹中搜索图片文件\n# (jpg, jpeg, png) 并使用其中一张作为封面。\n# 如果找到多个图片，随机选择一张。\n# 优先选择文件名包含封面相关关键词的图片（cover、folder、album等）"},
		{"[app]", "folder_cover_image", "folder_cover_image = true", "# Prefer the folder cover image - a directory uses its own cover image (cover, folder, album\n# and similar names win) before falling back to the song covers inside.\n#\n# 优先使用文件夹封面图 - 目录优先使用自身的封面图（cover、folder、album 等命名优先），\n# 再回退到内部歌曲的封面。"},
		{"[app]", "folder_cover_mode", "folder_cover_mode = 1", "# Fallback cover of a directory without its own cover image - which song supplies the cover.\n# 0 = default order, 1 = newest modified song, 2 = follow the library sort mode.\n#\n# 无自身封面图的目录的回退封面 - 由哪首歌提供封面。\n# 0 = 默认顺序, 1 = 最新修改的歌曲, 2 = 跟随媒体库排序方式。"},
		{"[app]", "icons", "icons = \"auto\"", "# Icon set - which icon set to use for the player UI and the media tree.\n# Set to \"auto\" to auto-detect based on $TERM and $TERM_PROGRAM.\n# Set to a named set like \"default\" or \"nerd_font\" to use that specific set.\n# Named icon sets are defined in [icons.<name>] sections below.\n#\n# 图标集 - 播放器UI与媒体库树使用哪套图标。\n# 设置为 \"auto\" 时根据 $TERM 和 $TERM_PROGRAM 自动检测。\n# 设置为 \"default\" 或 \"nerd_font\" 等命名集合直接使用对应图标集。\n# 命名图标集定义在下方 [icons.<name>] 节中。"},
		{"[app]", "shuffle_history_window", "shuffle_history_window = -1", "# Shuffle history window - when in random play mode, exclude the last N unique songs from play history\n# from the random selection to avoid frequent repeats.\n# 0 = disabled (pure random).\n# -1 or value >= playlist length = never repeat until all songs in the playlist have been played.\n# Positive value = exclude the last N unique songs from history.\n#\n# 随机播放历史窗口 - 在随机播放模式下，从播放历史的最近 N 首不重复歌曲中排除，\n# 避免频繁重复。设为 0 禁用此功能（纯随机）。负值或大于等于歌单长度的值表示歌单内\n# 所有歌曲都听过一遍之前不重复。"},
		{"[app]", "max_search_dirs", "max_search_dirs = 15", "# Maximum number of directory results to show in search - limits the visible directory entries\n# in search results on the Media page. The rest of the directories are still accessible via scrolling.\n# Files below the separator are not limited.\n#\n# 搜索结果中最多显示的目录数量 - 限制媒体库搜索结果中可见的目录条目。\n# 其余目录仍可通过滚动访问。分割线下的文件不受此限制。"},
		{"[app]", "min_column_width", "min_column_width = 15", "# Minimum width of the preview column - the preview only shows when its share of the row reaches this width.\n#\n# 预览列的最小宽度 - 预览列分到的宽度达到该值才显示。"},
		{"[app]", "card_text_width", "card_text_width = 24", "# Minimum text width of a cover card - the card takes the wider of its two text lines and never narrows below this width. The column grows with the names up to the navigation cap and wider text is cut with an ellipsis.\n#\n# 封面卡片两行文本的最小宽度 - 卡片取两行文本中较宽的一行，宽度不小于该值。列随名字长到导航上限，超宽文本按省略号截断。"},
		{"[app]", "root_column_width", "root_column_width = 20", "# Maximum width of the tree root column - the first column of the Media tree takes the width of its names and never grows past this width.\n#\n# 媒体库树根列的最大宽度 - 媒体库树第一列按名字取宽，不会超过该值。"},
		{"[app]", "nav_column_width", "nav_column_width = 36", "# Minimum width of the other navigation columns - every category column and every song list under a playlist\n# grows with its content and never narrows below this width. On a wide terminal a column may grow up to one fifth\n# of the screen, so the current column never takes the whole row.\n#\n# 其余导航列的最小宽度 - 每个分类列与每个歌单下的歌曲列随内容增长，不会窄于该值。\n# 终端宽时一列最多长到屏幕的五分之一，当前列不会吃掉整行。"},
		{"[app]", "layout_debounce_ms", "layout_debounce_ms = 200", "# Layout switching debounce time (milliseconds) - prevents rapid layout switching.\n#\n# 布局切换防抖时间（毫秒）- 防止快速连续切换布局。"},
		{"[app]", "default_layout", "default_layout = 4", "# Player page layout - the layout displayed when the program starts.\n# 0 = auto, 1 = narrow style, 2 = text only, 3 = cover only, 4 = memory (use saved layout from last session).\n#\n# 播放页布局 - 程序启动时播放页显示的布局。\n# 0 = 自动, 1 = 窄屏样式, 2 = 仅文本, 3 = 仅封面, 4 = 记忆（使用上次保存的布局）。"},
		{"[app]", "progress_bar_width", "progress_bar_width = 70", "# Progress bar width in columns - the shared width of the progress bar and the cover on the player page.\n# Shrinks on terminals too narrow for it.\n#\n# 进度条宽度（列）- 播放页进度条与封面共用的宽度。\n# 终端过窄时随终端收缩。"},
		{"[app]", "library_refresh_ms", "library_refresh_ms = 500", "# Library auto-refresh interval (milliseconds) - how often the music folder is checked for added or removed songs while the Media page is shown.\n# 0 disables the check. Values between 1 and 49 are raised to the 50 millisecond floor.\n# The full library scan for the search index runs in the background, so very small intervals on huge libraries add disk reads.\n#\n# 媒体库自动刷新间隔（毫秒）- 显示媒体库页面时检查音乐文件夹新增或删除歌曲的频率。\n# 0 表示禁用检查。1 至 49 之间的取值提升为 50 毫秒下限。\n# 搜索索引的全库扫描在后台运行，超大媒体库使用过小的间隔会增加磁盘读取。"},
		{"[app]", "library_refresh_bg_ms", "library_refresh_bg_ms = 5000", "# Library auto-refresh interval in background (milliseconds) - how often the music folder is checked for added or removed songs on every page other than the Media page.\n# The same 0 = disabled and 50 millisecond floor rules apply.\n#\n# 媒体库后台自动刷新间隔（毫秒）- 在媒体库页面以外时检查音乐文件夹新增或删除歌曲的频率。\n# 同样适用 0 表示禁用和 50 毫秒下限的规则。"},
	}

	for _, missing := range missingKeys {
		if strings.Contains(content, missing.section) && !sectionHasKey(content, missing.section, missing.key) {
			lines := strings.Split(content, "\n")
			var newLines []string
			inSection := false
			added := false

			for _, line := range lines {
				if inSection && !added {
					if strings.HasPrefix(strings.TrimSpace(line), "Reset") || (strings.HasPrefix(strings.TrimSpace(line), "[") && !strings.Contains(line, missing.section)) {
						if missing.comment != "" {
							newLines = append(newLines, "\n"+missing.comment)
						}
						newLines = append(newLines, missing.value)
						added = true
						updated = true
					}
				}
				newLines = append(newLines, line)
				if strings.Contains(line, missing.section) {
					inSection = true
				}
				if inSection && strings.HasPrefix(strings.TrimSpace(line), "[") && !strings.Contains(line, missing.section) {
					inSection = false
				}
			}

			if inSection && !added {
				// The target section ends the file; append after its last line.
				//
				// 目标节一直延续到文件末尾；在其最后一行之后追加。
				if missing.comment != "" {
					newLines = append(newLines, "\n"+missing.comment)
				}
				newLines = append(newLines, missing.value)
				added = true
				updated = true
			}

			if added {
				content = strings.Join(newLines, "\n")
			}
		}
	}

	if updated {
		if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
			return err
		}
	}

	return nil
}

// validateKeymap checks for duplicate or invalid keybindings.
//
// validateKeymap 检查重复或无效的按键绑定。
// validateModeKeys checks one mode keymap table for unknown keys and for runes
// bound twice inside the same mode. The prefix field opens a second stage, so
// it never collides with the keys that stage takes; the follow fields share a
// pool of their own and only collide with each other.
//
// validateModeKeys 检查一个模式按键表的未知键与同一模式内的重复符文。
// 前缀字段打开第二阶段，因此不与第二阶段接受的键冲突；第二阶段字段共用
// 独立的池，只在彼此之间检查冲突。
func validateModeKeys(pool map[rune]string, mode reflect.Value, pageName, label string, prefixFields map[string]bool, followGroups map[string]string) error {
	modeType := mode.Type()
	followPools := make(map[string]map[rune]string)
	for k := 0; k < mode.NumField(); k++ {
		field := mode.Field(k)
		fieldName := modeType.Field(k).Name
		if prefixFields[fieldName] {
			continue
		}
		keys, ok := reflect.TypeAssert[Key](field)
		if !ok {
			continue
		}
		target := pool
		if group, grouped := followGroups[fieldName]; grouped {
			if followPools[group] == nil {
				followPools[group] = make(map[rune]string)
			}
			target = followPools[group]
		}
		for _, keyStr := range keys {
			r, err := stringToRune(keyStr)
			if err != nil {
				return fmt.Errorf("invalid key '%s' in [%s] %s.%s\n\n在 [%s] %s.%s 中的无效键 '%s'", keyStr, pageName, label, fieldName, pageName, label, fieldName, keyStr)
			}
			if existing, duplicated := target[r]; duplicated {
				return fmt.Errorf("key conflict in [%s] %s: key '%s' is assigned to both '%s' and '%s'\n\n在 [%s] %s 中存在按键冲突: '%s' 同时分配给了 '%s' 和 '%s'", pageName, label, keyStr, existing, fieldName, pageName, label, keyStr, existing, fieldName)
			}
			target[r] = fieldName
		}
	}
	return nil
}

// editPrefixFields names the edit mode fields that open a second stage.
//
// editPrefixFields 列出打开第二阶段的编辑模式字段。
var editPrefixFields = map[string]bool{
	"CopyInfo":   true,
	"SearchInfo": true,
}

// editFollowGroups names the edit mode fields each prefix passes its second
// key to. Fields of one prefix only collide with each other.
//
// editFollowGroups 列出各前缀把第二个键交给的编辑模式字段。
// 同一前缀的字段只在彼此之间检查冲突。
var editFollowGroups = map[string]string{
	"CopyID":       "copy",
	"CopyName":     "copy",
	"CopyArtist":   "copy",
	"CopyAlbum":    "copy",
	"SearchID":     "search",
	"SearchName":   "search",
	"SearchArtist": "search",
	"SearchAlbum":  "search",
}

func validateKeymap(keymap Keymap) error {
	pages := []any{keymap.Global, keymap.Player, keymap.Playlist, keymap.Media}
	pageNames := []string{"Global", "Player", "Playlist", "Media"}

	for i, page := range pages {
		normalModeKeys := make(map[rune]string)
		searchModeKeys := make(map[rune]string)
		editModeKeys := make(map[rune]string)

		v := reflect.ValueOf(page)
		t := v.Type()

		for j := 0; j < v.NumField(); j++ {
			field := v.Field(j)
			fieldName := t.Field(j).Name

			if keys, ok := reflect.TypeAssert[Key](field); ok {
				for _, keyStr := range keys {
					r, err := stringToRune(keyStr)
					if err != nil {
						return fmt.Errorf("invalid key '%s' in [%s] %s\n\n在 [%s] %s 中的无效键 '%s'", keyStr, pageNames[i], fieldName, pageNames[i], fieldName, keyStr)
					}

					if existing, duplicated := normalModeKeys[r]; duplicated {
						return fmt.Errorf("key conflict in [%s]: key '%s' is assigned to both '%s' and '%s'\n\n在 [%s] 中存在按键冲突: '%s' 同时分配给了 '%s' 和 '%s'", pageNames[i], keyStr, existing, fieldName, pageNames[i], keyStr, existing, fieldName)
					}
					normalModeKeys[r] = fieldName
				}
			} else if mode, ok := reflect.TypeAssert[SearchModeKeymap](field); ok {
				if err := validateModeKeys(searchModeKeys, reflect.ValueOf(mode), pageNames[i], "SearchMode", nil, nil); err != nil {
					return err
				}
			} else if mode, ok := reflect.TypeAssert[EditModeKeymap](field); ok {
				if err := validateModeKeys(editModeKeys, reflect.ValueOf(mode), pageNames[i], "EditMode", editPrefixFields, editFollowGroups); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// resolveIconSet resolves which icon set to use based on the app.icons setting.
// If set to "auto", it auto-detects from $TERM and $TERM_PROGRAM environment variables.
// Falls back to the "default" set or hardcoded defaults.
//
// resolveIconSet 根据 app.icons 设置解析使用哪个图标集。
// 如果设置为 "auto"，则从 $TERM 和 $TERM_PROGRAM 环境变量自动检测。
// 回退到 "default" 集合或硬编码的默认值。
func resolveIconSet(config *Config) {
	iconSetName := config.App.Icons
	if iconSetName == "" {
		iconSetName = "auto"
	}

	if iconSetName == "auto" {
		for _, env := range []string{"TERM", "TERM_PROGRAM"} {
			if term := os.Getenv(env); term != "" {
				term = strings.ToLower(term)
				if icons, ok := config.Icons[term]; ok {
					set := fillIconDefaults(icons)
					config.ActiveIcons = &set
					return
				}
			}
		}
		if icons, ok := config.Icons["default"]; ok {
			set := fillIconDefaults(icons)
			config.ActiveIcons = &set
			return
		}
		set := defaultIcons()
		config.ActiveIcons = &set
		return
	}

	if icons, ok := config.Icons[iconSetName]; ok {
		set := fillIconDefaults(icons)
		config.ActiveIcons = &set
		return
	}
	set := defaultIcons()
	config.ActiveIcons = &set
}

// defaultIcons returns the built-in icon set. Every glyph has display width
// one, so a column keeps its alignment whatever mix of rows it holds.
//
// defaultIcons 返回内置图标集。每个图标的显示宽度都是 1，
// 任何条目组合下列都对齐。
func defaultIcons() IconsConfig {
	return IconsConfig{
		Play:                  "▶",
		Pause:                 "⏸",
		ProgressFilled:        "█",
		ProgressEmpty:         "░",
		RepeatOne:             "🗘",
		RepeatAll:             "⇆",
		Shuffle:               "⤮",
		NotificationOn:        "🕭",
		NotificationOff:       "✗",
		MediaSong:             "♪",
		MediaLocalRoot:        "●",
		MediaFolder:           "●",
		MediaPlaylist:         "☰",
		MediaPlaylistReadonly: "●",
		MediaLiked:            "●",
		MediaDaily:            "●",
		MediaRadar:            "●",
		MediaAlbum:            "☰",
		MediaAccountIn:        "●",
		MediaAccountOut:       "✕",
		MediaSearchCat:        "●",
		MediaUnknown:          "●",
	}
}

// fillIconDefaults replaces unset icon fields with the built-in ones, so icon
// sets written before new icons existed keep working.
//
// fillIconDefaults 用内置图标替换未设置的字段，
// 使新增图标出现之前编写的图标集依然可用。
func fillIconDefaults(set IconsConfig) IconsConfig {
	defaults := defaultIcons()
	fill := func(dst *string, def string) {
		if *dst == "" {
			*dst = def
		}
	}
	fill(&set.Play, defaults.Play)
	fill(&set.Pause, defaults.Pause)
	fill(&set.ProgressFilled, defaults.ProgressFilled)
	fill(&set.ProgressEmpty, defaults.ProgressEmpty)
	fill(&set.RepeatOne, defaults.RepeatOne)
	fill(&set.RepeatAll, defaults.RepeatAll)
	fill(&set.Shuffle, defaults.Shuffle)
	fill(&set.NotificationOn, defaults.NotificationOn)
	fill(&set.NotificationOff, defaults.NotificationOff)
	fill(&set.MediaSong, defaults.MediaSong)
	fill(&set.MediaLocalRoot, defaults.MediaLocalRoot)
	fill(&set.MediaFolder, defaults.MediaFolder)
	fill(&set.MediaPlaylist, defaults.MediaPlaylist)
	fill(&set.MediaPlaylistReadonly, defaults.MediaPlaylistReadonly)
	fill(&set.MediaLiked, defaults.MediaLiked)
	fill(&set.MediaDaily, defaults.MediaDaily)
	fill(&set.MediaRadar, defaults.MediaRadar)
	fill(&set.MediaAlbum, defaults.MediaAlbum)
	fill(&set.MediaAccountIn, defaults.MediaAccountIn)
	fill(&set.MediaAccountOut, defaults.MediaAccountOut)
	fill(&set.MediaSearchCat, defaults.MediaSearchCat)
	fill(&set.MediaUnknown, defaults.MediaUnknown)
	return set
}

// activeIcons returns the resolved icon set, filling gaps with the built-in
// glyphs when no configuration is loaded yet.
//
// activeIcons 返回解析后的图标集；尚未加载配置时用内置图标补齐。
func activeIcons() IconsConfig {
	if GlobalConfig == nil || GlobalConfig.ActiveIcons == nil {
		return defaultIcons()
	}
	return fillIconDefaults(*GlobalConfig.ActiveIcons)
}

// IsKey checks if the given rune matches any of the keys for the given action.
// Letter keys ignore case, so a configured "l" also matches a pressed "L".
//
// IsKey 检查给定的符文是否与给定操作的任何一个按键匹配。
// 字母按键忽略大小写，配置的 "l" 也能匹配按下的 "L"。
func IsKey(key rune, actionKeys Key) bool {
	lowered := key
	if key >= 'A' && key <= 'Z' {
		lowered = key + ('a' - 'A')
	}
	for _, keyStr := range actionKeys {
		if r, err := stringToRune(keyStr); err == nil && (r == key || r == lowered) {
			return true
		}
	}
	return false
}
