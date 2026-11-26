package main

import (
	"os"
	"path/filepath"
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
	})
}
