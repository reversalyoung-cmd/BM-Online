package main

import (
	"os"
	"strings"
)

// resolveHelpLanguage maps the language setting to the effective language.
// "auto" and unknown values follow the system message locale: Chinese when it
// starts with "zh", English otherwise.
//
// resolveHelpLanguage 把语言设置映射为生效语言。"auto" 与未知取值跟随系统
// 消息区域设置：以 zh 开头时为中文，否则为英文。
func resolveHelpLanguage(value string) string {
	switch strings.ToLower(value) {
	case "zh":
		return "zh"
	case "en":
		return "en"
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		marked := os.Getenv(key)
		if marked == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(marked), "zh") {
			return "zh"
		}
		return "en"
	}
	return "en"
}

// uiText picks the English or the Chinese text by the UI language. It is
// English only before the configuration loads.
//
// uiText 按界面语言选择英文或中文文本。配置加载前一律用英文。
func uiText(en, zh string) string {
	if GlobalConfig != nil && GlobalConfig.App.HelpLanguage == "zh" {
		return zh
	}
	return en
}
