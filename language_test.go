package main

import "testing"

// TestResolveHelpLanguageLocales checks the language resolution for every
// supported interface language.
//
// TestResolveHelpLanguageLocales 检查全部界面语言的解析。
func TestResolveHelpLanguageLocales(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	cases := map[string]string{
		"zh_CN.UTF-8": "zh",
		"ja_JP.UTF-8": "ja",
		"ko_KR.UTF-8": "ko",
		"ru_RU.UTF-8": "ru",
		"fr_FR.UTF-8": "fr",
		"de_DE.UTF-8": "de",
		"en_US.UTF-8": "en",
	}
	for locale, want := range cases {
		t.Setenv("LANG", locale)
		if got := resolveHelpLanguage("auto"); got != want {
			t.Errorf("locale %s resolves to %q, want %q", locale, got, want)
		}
	}
}

// TestUiTextLooksUpTables checks that the interface texts follow the language
// tables and fall back to English when a translation is missing.
//
// TestUiTextLooksUpTables 检查界面文本取自语言表，缺失翻译时回退英文。
func TestUiTextLooksUpTables(t *testing.T) {
	old := GlobalConfig
	defer func() { GlobalConfig = old }()

	GlobalConfig = &Config{App: AppConfig{HelpLanguage: "ja"}}
	if got := uiText("Player", "播放器"); got != "プレイヤー" {
		t.Fatalf("Japanese Player = %q, want プレイヤー", got)
	}
	GlobalConfig = &Config{App: AppConfig{HelpLanguage: "zh"}}
	if got := uiText("Player", "播放器"); got != "播放器" {
		t.Fatalf("Chinese Player = %q, want 播放器", got)
	}
	GlobalConfig = &Config{App: AppConfig{HelpLanguage: "de"}}
	if got := uiText("Untranslated string", "未翻译"); got != "Untranslated string" {
		t.Fatalf("missing translation = %q, want the English fallback", got)
	}
}
