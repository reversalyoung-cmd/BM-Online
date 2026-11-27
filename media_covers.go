package main

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"bm-online/ncm"
)

// Index file names and freshness rules of the cover cache.
//
// 封面缓存的索引文件名与新鲜度规则。
const (
	indexBootFile   = "boot_id"
	indexCoverDir   = "cover"
	dailyStaleAfter = 24 * time.Hour
)

// coverExt sniffs the image format of downloaded cover bytes.
//
// coverExt 探测下载封面字节的图片格式。
func coverExt(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	if data[0] == 0xFF && data[1] == 0xD8 {
		return ".jpg"
	}
	if data[0] == 0x89 && data[1] == 0x50 {
		return ".png"
	}
	return ""
}

// currentBootID returns the kernel boot identifier, or an empty string when the
// system does not expose it.
//
// currentBootID 返回内核启动标识，系统不提供时返回空字符串。
func currentBootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// dailyCoversComplete reports whether every daily track with a cover URL has a
// cached image.
//
// dailyCoversComplete 报告每日推荐里每首有封面地址的歌曲是否都已有缓存图片。
func (a *App) dailyCoversComplete() bool {
	pl := a.onlineIndex.Playlist(dailyPlaylistID)
	if pl == nil || !pl.loaded || len(pl.tracks) == 0 {
		return false
	}
	for _, track := range pl.tracks {
		if track.cover == "" {
			continue
		}
		if _, ok := a.onlineIndex.CoverPath(track.id); !ok {
			return false
		}
	}
	return true
}

// cacheDailyCovers stores every daily recommend cover in the index cover
// directory. It runs on the first program start after a boot and retries on the
// next start until all covers sit on disk.
//
// cacheDailyCovers 把每日推荐的全部封面存进索引封面目录。它在开机后第一次
// 启动程序时运行，直到全部封面落盘前，下次启动会重试。
func (a *App) cacheDailyCovers() {
	ix := a.onlineIndex
	if ix == nil || a.ncmClient == nil {
		return
	}
	bootPath := filepath.Join(ix.dir, indexBootFile)
	boot := currentBootID()
	stored := ""
	if data, err := os.ReadFile(bootPath); err == nil {
		stored = strings.TrimSpace(string(data))
	}
	if boot != "" && stored != boot {
		os.WriteFile(bootPath, []byte(boot), 0644)
	}
	if stored == boot && a.dailyCoversComplete() {
		return
	}
	ix.FetchTracks(a.ncmClient, dailyPlaylistID, func(pl idxPlaylist, err error) {
		if err != nil || len(pl.tracks) == 0 {
			return
		}
		coverDir := filepath.Join(ix.dir, indexCoverDir)
		if err := os.MkdirAll(coverDir, 0755); err != nil {
			return
		}
		for _, track := range pl.tracks {
			if track.cover == "" {
				continue
			}
			if _, ok := ix.CoverPath(track.id); ok {
				continue
			}
			data := ncm.FetchBytes(track.cover)
			ext := coverExt(data)
			if ext == "" {
				continue
			}
			os.WriteFile(filepath.Join(coverDir, strconv.FormatInt(track.id, 10)+ext), data, 0644)
		}
		a.trimCovers()
	})
}

// trimCoverCache deletes the least recently used cover files once the cover
// directory grows beyond the limit in megabytes. Covers re-download on demand,
// so the eviction loses nothing. The file modification time records the last
// use. A limit of 0 or less disables the trimming.
//
// trimCoverCache 在封面目录超过兆字节上限时删除最久未使用的封面文件。
// 封面可按需重下，淘汰不丢失数据。文件修改时间记录最近一次使用。
// 上限取 0 或更小的值时不做淘汰。
func trimCoverCache(dir string, limitMB int) {
	if limitMB <= 0 {
		return
	}
	limit := int64(limitMB) * 1024 * 1024
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type coverFile struct {
		path string
		size int64
		when time.Time
	}
	entries := make([]coverFile, 0, len(files))
	var total int64
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		entries = append(entries, coverFile{path: filepath.Join(dir, file.Name()), size: info.Size(), when: info.ModTime()})
		total += info.Size()
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].when.Before(entries[j].when) })
	for _, entry := range entries {
		if total <= limit {
			break
		}
		if err := os.Remove(entry.path); err == nil {
			total -= entry.size
		}
	}
}

// trimCovers applies the configured cover cache limit to the cover directory.
//
// trimCovers 按配置的封面缓存上限清理封面目录。
func (a *App) trimCovers() {
	if a.onlineIndex == nil {
		return
	}
	trimCoverCache(filepath.Join(a.onlineIndex.dir, indexCoverDir), GlobalConfig.Online.CoverCacheMB)
}

// startupCacheMaintenance trims the cover cache and drops the index files of
// playlists that no longer belong to the account. It runs once at startup.
//
// startupCacheMaintenance 清理封面缓存，并删除不再属于账号的歌单索引文件。
// 启动时运行一次。
func (a *App) startupCacheMaintenance() {
	a.onlineIndex.CleanupOrphans()
	a.trimCovers()
}
