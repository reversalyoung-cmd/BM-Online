package main

import (
	"errors"
	"os/exec"
	"strings"
)

// clipboardTools lists the clipboard writers in the order the page tries
// them: Wayland first, then the two X11 selection tools.
//
// clipboardTools 按尝试顺序列出剪贴板写入工具：先 Wayland，再两个 X11 选择工具。
var clipboardTools = []struct {
	name string
	args []string
}{
	{"wl-copy", nil},
	{"xclip", []string{"-selection", "clipboard"}},
	{"xsel", []string{"--clipboard", "--input"}},
}

// copyToClipboard writes text to the system clipboard through the first
// available writer. Without any writer it returns an error, so the caller can
// report the missing tool instead of silently dropping the copy.
//
// copyToClipboard 通过第一个可用工具把文本写进系统剪贴板。没有任何工具时返回
// 错误，调用方据此报告缺失的工具，而不是静默丢掉这次复制。
func copyToClipboard(text string) error {
	for _, tool := range clipboardTools {
		if _, err := exec.LookPath(tool.name); err != nil {
			continue
		}
		cmd := exec.Command(tool.name, tool.args...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("no clipboard tool found\n\n未找到剪贴板工具")
}
