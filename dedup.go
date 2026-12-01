package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// The download dedup index lives in dedup.json inside the index directory:
// the key is one song id and the value the absolute path of the file the
// song landed in. Downloading the same song into another folder hard links
// the recorded file instead of downloading the bytes again, so several
// folders share one file.
//
// 下载去重索引放在索引目录的 dedup.json 里：键是歌曲 id，值是这首歌落盘
// 文件的绝对路径。同一首歌再下载到别的文件夹时对记录的文件建硬链接，
// 不再下载字节，多个文件夹因此共用一个文件。
var (
	dedupMu     sync.Mutex
	dedupByID   map[string]string
	dedupLoaded bool
)

// dedupPath returns the file of the download dedup index.
//
// dedupPath 返回下载去重索引的文件。
func dedupPath() string {
	return filepath.Join(onlineIndexDir(), "dedup.json")
}

// loadDedupLocked reads the index once. The caller must hold dedupMu.
//
// loadDedupLocked 读取一次索引。调用方必须持有 dedupMu。
func loadDedupLocked() {
	if dedupLoaded {
		return
	}
	dedupLoaded = true
	dedupByID = make(map[string]string)
	data, err := os.ReadFile(dedupPath())
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, &dedupByID)
}

// saveDedupLocked writes the index back. The caller must hold dedupMu.
//
// saveDedupLocked 写回索引。调用方必须持有 dedupMu。
func saveDedupLocked() {
	data, err := json.Marshal(dedupByID)
	if err != nil {
		return
	}
	_ = os.WriteFile(dedupPath(), data, 0644)
}

// dedupFind returns the recorded file of one song when the file still exists
// as a regular file. A stale record drops from the index.
//
// dedupFind 返回一首歌记录的文件，仅当该文件仍是普通文件。
// 过期记录从索引里删除。
func dedupFind(id int64) string {
	dedupMu.Lock()
	defer dedupMu.Unlock()
	loadDedupLocked()
	key := strconv.FormatInt(id, 10)
	path := dedupByID[key]
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		delete(dedupByID, key)
		saveDedupLocked()
		return ""
	}
	return path
}

// dedupStore records the file of one downloaded song and persists the index.
//
// dedupStore 记录一首已下载歌曲的文件并持久化索引。
func dedupStore(id int64, path string) {
	dedupMu.Lock()
	defer dedupMu.Unlock()
	loadDedupLocked()
	dedupByID[strconv.FormatInt(id, 10)] = path
	saveDedupLocked()
}

// linkFile hard links src to dst and reports whether the link landed. The
// filesystem refuses links across devices, so a false answer tells the caller
// to fall back to copying the bytes.
//
// linkFile 把 src 硬链接为 dst，并报告链接是否落地。文件系统拒绝跨设备的
// 链接，返回 false 时调用方回退为复制字节。
func linkFile(src, dst string) bool {
	return os.Link(src, dst) == nil
}
