package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bm-online/ncm"
)

// lowQualityLevel is the quality of the first playable download. It trades
// audio quality for the shortest possible wait before playback starts.
//
// lowQualityLevel 是首次可播下载使用的音质。它用音质换最短的开播等待。
const lowQualityLevel = "standard"

// cachedSong maps one NetEase song id to its files inside the online cache.
//
// cachedSong 把一首网易云歌曲的 id 映射到在线缓存里的文件。
type cachedSong struct {
	File  string        `json:"file"`
	Low   string        `json:"low,omitempty"`
	Song  *ncm.SongItem `json:"song,omitempty"`
	Added int64         `json:"added"`
}

// onlineCache keeps downloaded online songs on disk and enforces the size cap.
//
// onlineCache 保存已下载的在线歌曲，并执行数量上限。
type onlineCache struct {
	mu       sync.Mutex
	dir      string
	index    map[int64]cachedSong
	inflight map[string]bool
	cond     *sync.Cond
	limit    int
}

// inflightKey names the download slot of one song and quality.
//
// inflightKey 命名一首歌曲在一个音质上的下载槽。
func inflightKey(songID int64, kind string) string {
	return fmt.Sprintf("%d:%s", songID, kind)
}

// newOnlineCache opens or creates the cache directory under the user cache home.
//
// newOnlineCache 打开或创建用户缓存目录下的缓存目录。
func newOnlineCache(limit int) *onlineCache {
	if limit <= 0 {
		limit = 20
	}
	dir := filepath.Join(userCacheDir(), "BM-online", "online")
	c := &onlineCache{
		dir:      dir,
		index:    make(map[int64]cachedSong),
		inflight: make(map[string]bool),
		limit:    limit,
	}
	c.cond = sync.NewCond(&c.mu)
	if err := os.MkdirAll(dir, 0755); err == nil {
		c.load()
	}
	return c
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

// load restores the index file. Entries whose high quality file vanished fall
// back to the prebuffer copy, entries without any file are dropped.
//
// load 恢复索引文件。高音质文件缺失的条目回退到垫播副本，两个文件都缺失的条目删除。
func (c *onlineCache) load() {
	data, err := os.ReadFile(filepath.Join(c.dir, "index.json"))
	if err != nil {
		return
	}
	var saved map[int64]cachedSong
	if err := json.Unmarshal(data, &saved); err != nil {
		return
	}
	changed := false
	for id, entry := range saved {
		if strings.HasPrefix(entry.File, "low/") {
			entry.Low = entry.File
			entry.File = ""
			changed = true
		}
		highOK := entry.File != "" && fileExists(filepath.Join(c.dir, entry.File))
		lowOK := entry.Low != "" && fileExists(filepath.Join(c.dir, entry.Low))
		if highOK || lowOK {
			c.index[id] = entry
		} else {
			changed = true
		}
	}
	if changed {
		c.save()
	}
}

// fileExists reports whether the path is an existing regular file.
//
// fileExists 报告该路径是否为已存在的普通文件。
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// save writes the index file. The write goes to a temporary file first so an
// interrupted write cannot corrupt the index.
//
// save 写入索引文件。先写临时文件，写入中断不会损坏索引。
func (c *onlineCache) save() {
	data, err := json.Marshal(c.index)
	if err != nil {
		return
	}
	tmp := filepath.Join(c.dir, "index.json.tmp")
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return
	}
	os.Rename(tmp, filepath.Join(c.dir, "index.json"))
}

// Path returns the high quality file path of a song when it is present.
//
// Path 返回歌曲高音质文件已存在时的路径。
func (c *onlineCache) Path(songID int64) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pathLocked(songID)
}

// PathLow returns the prebuffer copy of a song when the high quality file is
// absent and the prebuffer copy exists.
//
// PathLow 在高音质文件缺失且垫播副本存在时返回垫播副本路径。
func (c *onlineCache) PathLow(songID int64) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.index[songID]
	if !ok || entry.Low == "" {
		return "", false
	}
	full := filepath.Join(c.dir, entry.Low)
	if !fileExists(full) {
		return "", false
	}
	if high := filepath.Join(c.dir, entry.File); entry.File != "" && fileExists(high) {
		return "", false
	}
	return full, true
}

// Lookup resolves a cache file path back to its song. isHigh reports whether
// the path is the high quality file rather than the prebuffer copy. Only paths
// inside the cache directory match, so a library file with the same name never
// resolves to a cache entry.
//
// Lookup 把缓存文件路径解析回歌曲。isHigh 报告该路径是高音质文件还是垫播副本。
// 只有缓存目录内的路径才匹配，同名的媒体库文件不会解析到缓存条目。
func (c *onlineCache) Lookup(path string) (int64, *ncm.SongItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, entry := range c.index {
		if entry.File != "" && filepath.Join(c.dir, entry.File) == path {
			return id, copySong(entry.Song), true
		}
		if entry.Low != "" && filepath.Join(c.dir, entry.Low) == path {
			return id, copySong(entry.Song), false
		}
	}
	return 0, nil, false
}

// copySong returns a detached copy of a stored song record.
//
// copySong 返回已存歌曲记录的独立副本。
func copySong(song *ncm.SongItem) *ncm.SongItem {
	if song == nil {
		return nil
	}
	copied := *song
	return &copied
}

// Ensure returns the high quality file of a song, downloading it first when
// absent. protect reports whether an existing cache file must not be evicted.
//
// Ensure 返回歌曲的高音质文件，文件缺失时先下载。protect 报告已有缓存文件是否禁止淘汰。
func (c *onlineCache) Ensure(client *ncm.Client, song ncm.SongItem, protect func(string) bool) (string, error) {
	path, _, err := c.ensureHigh(client, song, protect)
	return path, err
}

// ensureHigh is the shared high quality download path of Ensure and Upgrade.
//
// ensureHigh 是 Ensure 与 Upgrade 共用的高音质下载路径。
func (c *onlineCache) ensureHigh(client *ncm.Client, song ncm.SongItem, protect func(string) bool) (string, string, error) {
	key := inflightKey(song.ID, "high")
	c.mu.Lock()
	if path, ok := c.pathLocked(song.ID); ok {
		c.touchLocked(song.ID)
		low := c.lowLocked(song.ID)
		c.mu.Unlock()
		return path, low, nil
	}
	for c.inflight[key] {
		c.cond.Wait()
	}
	if path, ok := c.pathLocked(song.ID); ok {
		c.touchLocked(song.ID)
		low := c.lowLocked(song.ID)
		c.mu.Unlock()
		return path, low, nil
	}
	c.inflight[key] = true
	c.mu.Unlock()

	path, err := c.downloadHigh(client, song)

	c.mu.Lock()
	delete(c.inflight, key)
	c.cond.Broadcast()
	var low string
	if err == nil {
		entry := c.index[song.ID]
		entry.File = filepath.Base(path)
		entry.Song = &song
		entry.Added = time.Now().Unix()
		c.index[song.ID] = entry
		c.save()
		c.evictLocked(evictionGuard(path, protect))
		low = c.lowLocked(song.ID)
	}
	c.mu.Unlock()
	return path, low, err
}

// pathLocked resolves a song id to an existing high quality path. The caller holds the lock.
//
// pathLocked 把歌曲 id 解析为已存在的高音质路径。调用方持有锁。
func (c *onlineCache) pathLocked(songID int64) (string, bool) {
	entry, ok := c.index[songID]
	if !ok || entry.File == "" {
		return "", false
	}
	full := filepath.Join(c.dir, entry.File)
	if !fileExists(full) {
		return "", false
	}
	return full, true
}

// lowLocked resolves a song id to an existing prebuffer path. The caller holds the lock.
//
// lowLocked 把歌曲 id 解析为已存在的垫播路径。调用方持有锁。
func (c *onlineCache) lowLocked(songID int64) string {
	entry, ok := c.index[songID]
	if !ok || entry.Low == "" {
		return ""
	}
	full := filepath.Join(c.dir, entry.Low)
	if !fileExists(full) {
		return ""
	}
	return full
}

// touchLocked refreshes the recency stamp of a cached song. The caller holds the lock.
//
// touchLocked 刷新缓存歌曲的最近使用时间。调用方持有锁。
func (c *onlineCache) touchLocked(songID int64) {
	if entry, ok := c.index[songID]; ok {
		entry.Added = time.Now().Unix()
		c.index[songID] = entry
		c.save()
	}
}

// evictionGuard keeps the file just produced and every protected file.
//
// evictionGuard 保留刚产出的文件与全部受保护文件。
func evictionGuard(own string, protect func(string) bool) func(string) bool {
	return func(candidate string) bool {
		if candidate == own {
			return true
		}
		return protect != nil && protect(candidate)
	}
}

// EnsureLow returns a playable file of a song as fast as possible: the high
// quality file when it exists, otherwise the prebuffer copy, downloaded when
// both are absent.
//
// EnsureLow 尽快返回歌曲的可播文件：高音质存在时返回高音质，否则返回垫播副本，
// 两者都缺失时先下载垫播副本。
func (c *onlineCache) EnsureLow(client *ncm.Client, song ncm.SongItem, protect func(string) bool, preferPath string) (string, error) {
	key := inflightKey(song.ID, "low")
	c.mu.Lock()
	if path, ok := c.pathLocked(song.ID); ok {
		c.touchLocked(song.ID)
		c.mu.Unlock()
		return path, nil
	}
	if path := c.lowLocked(song.ID); path != "" {
		c.mu.Unlock()
		return path, nil
	}
	for c.inflight[key] {
		c.cond.Wait()
	}
	if path, ok := c.pathLocked(song.ID); ok {
		c.mu.Unlock()
		return path, nil
	}
	if path := c.lowLocked(song.ID); path != "" {
		c.mu.Unlock()
		return path, nil
	}
	c.inflight[key] = true
	c.mu.Unlock()

	path, err := c.downloadLow(client, song, preferPath)

	c.mu.Lock()
	delete(c.inflight, key)
	c.cond.Broadcast()
	if err == nil {
		entry := c.index[song.ID]
		if entry.File != "" && fileExists(filepath.Join(c.dir, entry.File)) {
			os.Remove(path)
			path = filepath.Join(c.dir, entry.File)
		} else {
			rel, relErr := filepath.Rel(c.dir, path)
			if relErr != nil {
				rel = filepath.Base(path)
			}
			entry.Low = rel
			entry.Song = &song
			if entry.Added == 0 {
				entry.Added = time.Now().Unix()
			}
			c.index[song.ID] = entry
			c.save()
			c.evictLocked(evictionGuard(path, protect))
		}
	}
	c.mu.Unlock()
	return path, err
}

// Upgrade downloads the high quality file of a song that may be playing from
// its prebuffer copy. It returns the high quality path and the prebuffer path
// that was kept until the upgrade is applied.
//
// Upgrade 为可能正在播放垫播副本的歌曲下载高音质文件。它返回高音质路径，
// 以及在升级生效前保留的垫播路径。
func (c *onlineCache) Upgrade(client *ncm.Client, song ncm.SongItem, protect func(string) bool) (string, string, error) {
	return c.ensureHigh(client, song, protect)
}

// FinalizeUpgrade drops the prebuffer copy of a song after the high quality
// file took over.
//
// FinalizeUpgrade 在高音质文件接管后删除歌曲的垫播副本。
func (c *onlineCache) FinalizeUpgrade(songID int64, lowPath string) {
	c.mu.Lock()
	entry, ok := c.index[songID]
	if ok && entry.Low != "" {
		if lowPath == "" {
			lowPath = filepath.Join(c.dir, entry.Low)
		}
		entry.Low = ""
		c.index[songID] = entry
		c.save()
	}
	c.mu.Unlock()
	if lowPath != "" {
		os.Remove(lowPath)
	}
}

// evictLocked deletes the least recently used entries until the cap is met.
// The caller holds the lock.
//
// evictLocked 删除最久未使用的条目，直到满足上限。调用方持有锁。
func (c *onlineCache) evictLocked(protect func(string) bool) {
	if len(c.index) <= c.limit {
		return
	}
	entries := make([]cachedSong, 0, len(c.index))
	for _, entry := range c.index {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Added < entries[j].Added })
	for _, entry := range entries {
		if len(c.index) <= c.limit {
			break
		}
		full := filepath.Join(c.dir, entry.File)
		var lowFull string
		if entry.Low != "" {
			lowFull = filepath.Join(c.dir, entry.Low)
		}
		if protect != nil && (protect(full) || (lowFull != "" && protect(lowFull))) {
			continue
		}
		for id, candidate := range c.index {
			if candidate.File == entry.File {
				delete(c.index, id)
				break
			}
		}
		os.Remove(full)
		if lowFull != "" {
			os.Remove(lowFull)
		}
	}
	c.save()
}

// downloadHigh fetches one song into the cache directory at the best quality.
//
// downloadHigh 把一首歌按最高音质下载进缓存目录。
func (c *onlineCache) downloadHigh(client *ncm.Client, song ncm.SongItem) (string, error) {
	level := ncm.BestLevel(client, song.ID)
	name := ncm.BuildOutputName(GlobalConfig.Online.NameFormat, song)
	if name == "" {
		name = strconv.FormatInt(song.ID, 10)
	}
	base := filepath.Join(c.dir, name)
	if c.nameTaken(base, song.ID) {
		base = filepath.Join(c.dir, name+" ["+strconv.FormatInt(song.ID, 10)+"]")
	}
	return ncm.DownloadTrackBase(client, song, level, base)
}

// nameTaken reports whether another song already owns the file base.
//
// nameTaken 报告是否已有其他歌曲占用该文件主名。
func (c *onlineCache) nameTaken(base string, selfID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, entry := range c.index {
		if id == selfID || entry.File == "" {
			continue
		}
		other := filepath.Join(c.dir, entry.File)
		if strings.TrimSuffix(other, filepath.Ext(other)) == base {
			return true
		}
	}
	return false
}

// downloadLow fetches the prebuffer copy of one song into the low subdirectory
// so playlist rows keep the plain "artist - title.mp3" name.
//
// downloadLow 把一首歌的垫播副本下载进 low 子目录，让播放列表行显示干净的
// 「艺术家 - 歌名.mp3」。
func (c *onlineCache) downloadLow(client *ncm.Client, song ncm.SongItem, target string) (string, error) {
	if target == "" {
		folder := filepath.Join(c.dir, "low")
		name, err := ncm.DownloadTrack(client, song, lowQualityLevel, folder, GlobalConfig.Online.NameFormat)
		if err != nil {
			return "", err
		}
		return filepath.Join(folder, name), nil
	}
	base := strings.TrimSuffix(target, filepath.Ext(target))
	return ncm.DownloadTrackBase(client, song, lowQualityLevel, base)
}

// Prefetch downloads a song in the background and reports the result on done.
// It never blocks the caller.
//
// Prefetch 在后台下载歌曲，并把结果送到 done。它不阻塞调用方。
func (c *onlineCache) Prefetch(client *ncm.Client, song ncm.SongItem, protect func(string) bool, done func(string, error)) {
	if _, ok := c.Path(song.ID); ok {
		return
	}
	go func() {
		path, _, err := c.ensureHigh(client, song, protect)
		if done != nil {
			done(path, err)
		}
	}()
}
