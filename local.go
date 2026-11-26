package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mattn/go-runewidth"
)

// LibraryEntry holds enriched information about a file or directory in the library.
//
// LibraryEntry 保存媒体库中文件或目录的丰富信息。
type LibraryEntry struct {
	entry os.DirEntry
	info  os.FileInfo
	isDir bool // True if it's a directory or a symlink to a directory. / 如果是目录或指向目录的符号链接，则为true。
}

// readLibraryEntries lists the browsable entries of a directory with
// directories first, matching what the browser shows.
//
// readLibraryEntries 列出目录中可浏览的条目，目录在前，与浏览视图一致。
func readLibraryEntries(path string) []LibraryEntry {
	entries := make([]LibraryEntry, 0)
	files, err := os.ReadDir(path)
	if err != nil {
		return entries
	}
	for _, file := range files {
		info, err := file.Info()
		if err != nil {
			continue
		}

		isDir := info.IsDir()
		isLink := info.Mode()&os.ModeSymlink != 0
		isValidAudio := isAudioFile(info.Name())

		if isLink {
			targetInfo, statErr := os.Stat(filepath.Join(path, file.Name()))
			if statErr != nil {
				continue
			}
			isDir = targetInfo.IsDir()
			isValidAudio = isAudioFile(targetInfo.Name())
		}

		if isDir || isValidAudio {
			entries = append(entries, LibraryEntry{entry: file, info: info, isDir: isDir})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		return strings.ToLower(entries[i].entry.Name()) < strings.ToLower(entries[j].entry.Name())
	})
	return entries
}

// collectLocalSongs recursively lists every audio file under a directory.
//
// collectLocalSongs 递归列出一个目录下的全部音频文件。
func collectLocalSongs(dir string) []string {
	songs := make([]string, 0)
	var walk func(string)
	walk = func(dirPath string) {
		files, err := os.ReadDir(dirPath)
		if err != nil {
			return
		}
		for _, file := range files {
			entryPath := filepath.Join(dirPath, file.Name())
			info, err := file.Info()
			if err != nil {
				continue
			}
			isDir := info.IsDir()
			if info.Mode()&os.ModeSymlink != 0 {
				statInfo, statErr := os.Stat(entryPath)
				if statErr != nil {
					continue
				}
				isDir = statInfo.IsDir()
			}
			if isDir {
				walk(entryPath)
			} else if isAudioFile(file.Name()) {
				songs = append(songs, entryPath)
			}
		}
	}
	walk(dir)
	return songs
}

// isAudioFile checks if a file has a supported audio extension.
//
// isAudioFile 检查文件是否具有支持的音频扩展名。
func isAudioFile(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".flac" || ext == ".mp3" || ext == ".wav" || ext == ".ogg"
}

// dirExists reports whether the path is an existing directory.
//
// dirExists 判断路径是否为存在的目录。
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// fileExists reports whether the path is an existing regular file.
//
// fileExists 报告该路径是否为已存在的普通文件。
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// userCacheDir returns the per-user cache directory.
//
// userCacheDir 返回用户缓存目录。
func userCacheDir() string {
	if dir, err := os.UserCacheDir(); err == nil {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".cache"
	}
	return filepath.Join(home, ".cache")
}

// truncateToWidth shortens text with a leading ellipsis so that its display
// width fits within the given width.
//
// truncateToWidth 以省略号开头对文本进行截断，使其显示宽度不超过给定宽度。
func truncateToWidth(text string, w int) string {
	if w <= 3 {
		return ""
	}
	if runewidth.StringWidth(text) <= w {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 && runewidth.StringWidth("..."+string(runes)) > w {
		runes = runes[1:]
	}
	return "..." + string(runes)
}

// truncateToWidthFromStart shortens text with a trailing ellipsis so that its
// display width fits within the given width.
//
// truncateToWidthFromStart 以结尾省略号对文本进行截断，使其显示宽度不超过给定宽度。
func truncateToWidthFromStart(text string, w int) string {
	if w <= 3 {
		return ""
	}
	if runewidth.StringWidth(text) <= w {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 && runewidth.StringWidth(string(runes)+"...") > w {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "..."
}

// sortDisplayTicks is how many ticks the sort mode stays visible in the
// footer after a switch.
//
// sortDisplayTicks 是切换后排序方式在页脚显示的 tick 数。
const sortDisplayTicks = 10

// initialSortMode resolves the sort mode used at startup: the memory mode
// restores the saved choice, anything else uses the configured mode.
//
// initialSortMode 解析启动时的排序方式：记忆模式恢复已保存的选择，
// 其他取值直接使用配置的方式。
func initialSortMode() int {
	if GlobalConfig.App.DefaultSort == 3 {
		saved, err := LoadSort()
		if err != nil {
			l.Warnf("could not load saved sort mode: %v\n\n警告: 无法加载已保存的排序方式: %v", err, err)
			return 0
		}
		return saved
	}
	return resolveSortMode(GlobalConfig.App.DefaultSort)
}

// sortModeName returns the footer name of a sort mode.
//
// sortModeName 返回排序方式在页脚显示的名称。
func sortModeName(mode int) string {
	if mode == 1 {
		return "time"
	}
	if mode == 2 {
		return "selected"
	}
	return "default"
}
