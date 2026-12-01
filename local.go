package main

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// LibraryEntry holds enriched information about a file or directory in the library.
//
// LibraryEntry 保存媒体库中文件或目录的丰富信息。
type LibraryEntry struct {
	entry  os.DirEntry
	isDir  bool // True if it's a directory or a symlink to a directory. / 如果是目录或指向目录的符号链接，则为true。
	isLink bool // True if the directory entry is a symlink. / 目录项为符号链接时为true。
	mtime  time.Time
}

// readLibraryEntries lists the browsable entries of a directory with
// directories first, matching what the browser shows. The identity of an
// entry comes from the directory listing; one stat per file runs only when
// needMtime is set, so the default name sort never pays for modification
// times.
//
// readLibraryEntries 列出目录中可浏览的条目，目录在前，与浏览视图一致。
// 条目身份来自目录清单；每文件一次 stat 只在 needMtime 时执行，
// 默认的名称排序不为修改时间付出代价。
func readLibraryEntries(path string, needMtime bool) []LibraryEntry {
	entries := make([]LibraryEntry, 0)
	files, err := os.ReadDir(path)
	if err != nil {
		return entries
	}
	for _, file := range files {
		isDir := file.IsDir()
		isLink := file.Type()&os.ModeSymlink != 0
		name := file.Name()
		var mtime time.Time
		if isLink {
			targetInfo, statErr := os.Stat(filepath.Join(path, name))
			if statErr != nil {
				continue
			}
			isDir = targetInfo.IsDir()
			mtime = targetInfo.ModTime()
		} else if needMtime {
			if info, err := file.Info(); err == nil {
				mtime = info.ModTime()
			}
		}
		if isDir || isAudioFile(name) {
			entries = append(entries, LibraryEntry{entry: file, isDir: isDir, isLink: isLink, mtime: mtime})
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

// realDirPath returns the symlink resolved path of a directory, falling back
// to the cleaned path when resolution fails. Two paths that reach one
// directory through symlinks resolve to the same value, so a cycle shows up.
//
// realDirPath 返回目录解析符号链接后的路径，解析失败时回退为清理后的路径。
// 两个路径经符号链接抵达同一目录时解析结果相同，因此环会显形。
func realDirPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// collectTargetSongs collects every audio file the targets cover in the order
// the library shows them: one file target contributes its own path, one
// directory target contributes the walk of its tree.
//
// collectTargetSongs 按媒体库显示的顺序收集目标覆盖的全部音频文件：
// 文件目标贡献自身路径，目录目标贡献其树的遍历结果。
func collectTargetSongs(targets []toggleTarget, state levelSortState) []string {
	songs := make([]string, 0, len(targets))
	for _, target := range targets {
		if target.dir {
			songs = append(songs, collectSongsSorted(target.path, state)...)
			continue
		}
		songs = append(songs, target.path)
	}
	return songs
}

// collectSongsSorted collects every audio file under one directory in the
// order the library shows them: each level follows the sort state and
// directories stay above files. A directory already on the walk path is
// skipped, so a symlink cycle never recurses forever. The sort state arrives
// as a snapshot, so the walk reads no interface state and runs safely on a
// worker.
//
// collectSongsSorted 按媒体库显示的顺序收集目录下的全部音频文件：每层目录都
// 遵循排序状态，目录在文件上方。已在遍历路径上的目录会被跳过，
// 符号链接成环时不会无限递归。排序状态以快照传入，遍历因此不读界面状态，
// 在 worker 上运行也安全。
func collectSongsSorted(dir string, state levelSortState) []string {
	songs := make([]string, 0)
	onPath := make(map[string]bool)
	var walk func(string)
	walk = func(dirPath string) {
		real := realDirPath(dirPath)
		if onPath[real] {
			return
		}
		onPath[real] = true
		defer delete(onPath, real)
		for _, entry := range sortLevelWith(localEntries(dirPath, state.sortMode != 0), state) {
			entryPath := filepath.Join(dirPath, entry.name)
			if entry.kind == mediaEntryLocalDir {
				walk(entryPath)
			} else {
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
// width fits within the given width. Text that fits returns unchanged, even
// when the width is 3 cells or less.
//
// truncateToWidth 以省略号开头对文本进行截断，使其显示宽度不超过给定宽度。
// 文本放得下时原样返回，宽度不大于 3 格也不例外。
func truncateToWidth(text string, w int) string {
	if cellWidth(text) <= w {
		return text
	}
	if w <= 3 {
		return ""
	}
	runes := []rune(text)
	for len(runes) > 0 && cellWidth("..."+string(runes)) > w {
		runes = runes[1:]
	}
	return "..." + string(runes)
}

// truncateToWidthFromStart shortens text with a trailing ellipsis so that its
// display width fits within the given width. Text that fits returns
// unchanged, even when the width is 3 cells or less.
//
// truncateToWidthFromStart 以结尾省略号对文本进行截断，使其显示宽度不超过给定宽度。
// 文本放得下时原样返回，宽度不大于 3 格也不例外。
func truncateToWidthFromStart(text string, w int) string {
	if cellWidth(text) <= w {
		return text
	}
	if w <= 3 {
		return ""
	}
	runes := []rune(text)
	for len(runes) > 0 && cellWidth(string(runes)+"...") > w {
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

// removePath deletes one file or directory tree.
//
// removePath 删除一个文件或目录树。
func removePath(path string) error {
	return os.RemoveAll(path)
}

// copyPath copies one file or directory tree to the destination path. The
// destination must not exist yet. A directory already on the copy path is
// skipped, so a symlink cycle never recurses forever.
//
// copyPath 把一个文件或目录树复制到目标路径。目标必须尚不存在。已在复制
// 路径上的目录会被跳过，符号链接成环时不会无限递归。
func copyPath(src, dst string) error {
	return copyTree(src, dst, make(map[string]bool))
}

// copyTree copies one file or directory tree while keeping the directories
// currently being copied on record, so a symlink cycle stops at the second
// visit.
//
// copyTree 复制一个文件或目录树，同时记录正在复制的目录，
// 符号链接成环时第二次抵达即停止。
func copyTree(src, dst string, onPath map[string]bool) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return copyFile(src, dst)
	}
	real := realDirPath(src)
	if onPath[real] {
		return nil
	}
	onPath[real] = true
	defer delete(onPath, real)
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyTree(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name()), onPath); err != nil {
			return err
		}
	}
	return nil
}

// copyFile hard links one file into the destination path, so several
// folders share one file and deleting one name keeps the bytes on the other
// names. When the filesystem refuses the link it streams the bytes instead,
// and a failed copy removes the destination again.
//
// copyFile 把一个文件硬链接到目标路径，多个文件夹因此共用一个文件，
// 删除其中一个名字不丢其余名字上的字节。文件系统拒绝链接时改为流式复制，
// 复制中途失败时删除目标。
func copyFile(src, dst string) error {
	if linkFile(src, dst) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// movePath moves one file or directory tree. When the destination sits on
// another filesystem it falls back to copy and delete.
//
// movePath 移动一个文件或目录树。目标在别的文件系统上时回退为复制加删除。
func movePath(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyPath(src, dst); err != nil {
		return err
	}
	return os.RemoveAll(src)
}
