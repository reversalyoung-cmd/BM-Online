package main

import (
	"os"
	"strings"
)

// The interface languages: zh, en, ja, ko, ru, fr and de.
//
// 界面语言共七种：zh、en、ja、ko、ru、fr、de。
const (
	langZh = "zh"
	langEn = "en"
	langJa = "ja"
	langKo = "ko"
	langRu = "ru"
	langFr = "fr"
	langDe = "de"
)

// localeTable returns the translation table of an interface language, or nil
// for the source languages.
//
// localeTable 返回某界面语言的翻译表；源语言返回 nil。
func localeTable(lang string) map[string]string {
	switch lang {
	case langJa:
		return localeJa
	case langKo:
		return localeKo
	case langRu:
		return localeRu
	case langFr:
		return localeFr
	case langDe:
		return localeDe
	}
	return nil
}

// resolveHelpLanguage maps the language setting to the effective language.
// "auto" and unknown values follow the system message locale. The supported
// locales are zh, ja, ko, ru, fr, de and en; anything else resolves to
// English.
//
// resolveHelpLanguage 把语言设置映射为生效语言。"auto" 与未知取值跟随系统
// 消息区域设置。支持的区域前缀为 zh、ja、ko、ru、fr、de、en；其余解析为英文。
func resolveHelpLanguage(value string) string {
	switch strings.ToLower(value) {
	case langZh, langEn, langJa, langKo, langRu, langFr, langDe:
		return strings.ToLower(value)
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		marked := strings.ToLower(os.Getenv(key))
		if marked == "" {
			continue
		}
		for _, lang := range []string{langZh, langJa, langKo, langRu, langFr, langDe, langEn} {
			if strings.HasPrefix(marked, lang) {
				return lang
			}
		}
		return langEn
	}
	return langEn
}

// lyricTranslationAvailable reports whether the lyric translation rows are
// available. The lyric translations NetEase provides are Chinese texts, so
// only the Chinese interface offers them.
//
// lyricTranslationAvailable 报告歌词翻译行是否可用。网易云提供的译文是中文，
// 只有中文界面提供该功能。
func lyricTranslationAvailable() bool {
	return GlobalConfig != nil && GlobalConfig.App.HelpLanguage == "zh"
}

// uiText returns the interface text in the current language. The English
// source text is the key into the language tables; the Chinese text serves
// the Chinese interface directly. Missing translations fall back to English,
// and everything is English before the configuration loads.
//
// uiText 返回当前语言的界面文本。英文原文是语言表的键；中文界面直接用中文
// 文本。缺失的翻译回退到英文，配置加载前一律英文。
func uiText(en, zh string) string {
	if GlobalConfig == nil {
		return en
	}
	switch GlobalConfig.App.HelpLanguage {
	case langZh:
		return zh
	case langEn:
		return en
	default:
		if table := localeTable(GlobalConfig.App.HelpLanguage); table != nil {
			if got, ok := table[en]; ok {
				return got
			}
		}
		return en
	}
}
