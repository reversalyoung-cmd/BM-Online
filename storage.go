package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// StorageData holds the data stored in the storage.json file.
//
// StorageData 保存存储在 storage.json 文件中的数据。
type StorageData struct {
	LibraryPath         string                `json:"library_path"`
	Playlist            []string              `json:"playlist"`
	PlayHistory         []string              `json:"play_history"`
	SongSources         map[string]songSource `json:"song_sources,omitempty"`
	CurrentSong         *string               `json:"current_song,omitempty"`
	OfflineArchive      []string              `json:"offline_archive,omitempty"`
	OfflineArchiveSong  *string               `json:"offline_archive_song,omitempty"`
	Volume              *float64              `json:"volume,omitempty"`
	PlaybackRate        *float64              `json:"playback_rate,omitempty"`
	PlayMode            *int                  `json:"play_mode,omitempty"`
	Sort                *int                  `json:"sort,omitempty"`
	LyricsOpen          *bool                 `json:"lyrics_open,omitempty"`
	TransOpen           *bool                 `json:"trans_open,omitempty"`
	NameDisplayLibrary  *int                  `json:"name_display_library,omitempty"`
	NameDisplayPlaylist *int                  `json:"name_display_playlist,omitempty"`
	Page                *int                  `json:"page,omitempty"`
	OverrideLayout      *int                  `json:"override_layout,omitempty"`
}

// songSource names the tree level one playlist entry came from: the playlist
// id for an online song, the directory path for a local one. An empty source
// marks an entry that joined the playlist outside any stable tree level.
//
// songSource 记录播放列表条目来自的树层：在线歌曲记歌单 id，本地歌曲记目录路径。
// 空来源标记在稳定树层之外加入播放列表的条目。
type songSource struct {
	PlaylistID int64  `json:"playlist_id,omitempty"`
	DirPath    string `json:"dir_path,omitempty"`
}

var (
	songSourceMu sync.RWMutex
	songSources  = make(map[string]songSource)
)

// offlineArchiveHold blocks the playlist and current-song writes while an
// offline session keeps a valid archive: the stored playlist and current song
// are the archive themselves, so an offline write would overwrite it.
//
// offlineArchiveHold 在离线会话存档有效期间拦住播放列表与当前歌曲的写入：
// 存储里的播放列表与当前歌曲就是存档本身，离线时写入会覆盖它。
var offlineArchiveHold atomic.Bool

// RememberSongSource records the tree level one playlist path came from. An
// empty source records nothing and keeps any earlier record.
//
// RememberSongSource 记录一个播放列表路径来自的树层。空来源不记录，
// 保留早先的记录。
func RememberSongSource(path string, source songSource) {
	if source == (songSource{}) {
		return
	}
	songSourceMu.Lock()
	defer songSourceMu.Unlock()
	songSources[path] = source
}

// SongSourceFor returns the recorded tree level of one playlist path.
//
// SongSourceFor 返回一个播放列表路径记录的树层。
func SongSourceFor(path string) (songSource, bool) {
	songSourceMu.RLock()
	defer songSourceMu.RUnlock()
	source, ok := songSources[path]
	return source, ok
}

// PruneSongSources drops the sources of paths that left the playlist.
//
// PruneSongSources 清除已离开播放列表的路径的来源。
func PruneSongSources(playlist []string) {
	songSourceMu.Lock()
	defer songSourceMu.Unlock()
	keep := make(map[string]bool, len(playlist))
	for _, path := range playlist {
		keep[path] = true
	}
	for path := range songSources {
		if !keep[path] {
			delete(songSources, path)
		}
	}
}

// snapshotSongSources copies the recorded tree levels with storage-relative
// keys and directory paths.
//
// snapshotSongSources 复制来源记录，键与目录路径转为存储用的相对路径。
func snapshotSongSources(libraryPath string) map[string]songSource {
	songSourceMu.RLock()
	defer songSourceMu.RUnlock()
	if len(songSources) == 0 {
		return nil
	}
	out := make(map[string]songSource, len(songSources))
	for path, source := range songSources {
		stored := songSource{PlaylistID: source.PlaylistID}
		if source.DirPath != "" {
			stored.DirPath = storedPath(libraryPath, source.DirPath)
		}
		out[storedPath(libraryPath, path)] = stored
	}
	return out
}

// LoadSongSources restores the recorded tree levels of the playlist entries
// from the storage.json file. Paths come back relative to the library root.
//
// LoadSongSources 从 storage.json 恢复播放列表条目的来源记录。
// 路径转回基于音乐库根目录的绝对路径。
func LoadSongSources(libraryPath string) {
	songSourceMu.Lock()
	defer songSourceMu.Unlock()
	songSources = make(map[string]songSource)
	if GlobalConfig.App.SessionMemory < 2 {
		return
	}
	storageData, err := loadStorageData()
	if err != nil {
		return
	}
	for key, source := range storageData.SongSources {
		path := key
		if !filepath.IsAbs(path) {
			path = filepath.Join(libraryPath, path)
		}
		if source.DirPath != "" && !filepath.IsAbs(source.DirPath) {
			source.DirPath = filepath.Join(libraryPath, source.DirPath)
		}
		songSources[path] = source
	}
}

// getStoragePath returns the absolute path to the storage file.
//
// getStoragePath 返回存储文件的绝对路径。
func getStoragePath() (string, error) {
	storagePath := GlobalConfig.App.Storage
	if strings.HasPrefix(storagePath, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("could not get user home directory: %v\n\n无法获取用户主目录: %v", err, err)
		}
		storagePath = filepath.Join(home, storagePath[2:])
	}
	return storagePath, nil
}

// loadStorageData loads data from the storage.json file.
//
// loadStorageData 从 storage.json 文件加载数据。
func loadStorageData() (*StorageData, error) {
	storagePath, err := getStoragePath()
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(storagePath); os.IsNotExist(err) {
		return &StorageData{}, nil
	}

	data, err := os.ReadFile(storagePath)
	if err != nil {
		return nil, fmt.Errorf("could not read storage file: %v\n\n无法读取存储文件: %v", err, err)
	}

	var storageData StorageData
	if err := json.Unmarshal(data, &storageData); err != nil {
		if len(data) == 0 {
			return &StorageData{}, nil
		}
		return nil, fmt.Errorf("could not decode storage file: %v\n\n无法解析存储文件: %v", err, err)
	}

	return &storageData, nil
}

// saveStorageData saves data to the storage.json file.
//
// saveStorageData 将数据保存到 storage.json 文件。
// storageWriteQueue serializes the read-modify-write cycles of storage.json on
// one background goroutine so slow disks never stall the interface. Jobs run
// in the order they were queued.
//
// storageWriteQueue 在一个后台协程上串行执行 storage.json 的读改写，
// 慢盘不阻塞界面。任务按入队顺序执行。
var storageWriteQueue = make(chan func(), 64)

// storageWriteMu guards the queue against a send after the writer stopped. A
// reader holds it while the job is queued, so several senders queue their jobs
// at the same time and no sender waits on the writer to take the lock.
//
// storageWriteMu 保护队列，防止写入协程停止后继续发送。发送方在入队期间持读锁，
// 多个发送方因此可以同时入队，没有发送方要等写入协程腾出这把锁。
var storageWriteMu sync.RWMutex

// storageWriterStopped records that the writer is gone.
//
// storageWriterStopped 记录写入协程已退出。
var storageWriterStopped bool

func init() {
	go func() {
		for job := range storageWriteQueue {
			safeRun("storage write", job)
		}
	}()
}

// stopStorageWriter lets the storage writer exit and drops later jobs. It runs
// when the process is on its way out, so nothing is left to read them.
//
// stopStorageWriter 让存储写入协程退出，并丢弃之后的任务。它在进程退出流程中
// 调用，此时没有人在读它们。
func stopStorageWriter() {
	storageWriteMu.Lock()
	storageWriterStopped = true
	close(storageWriteQueue)
	storageWriteMu.Unlock()
}

// queueStorageWrite schedules a storage read-modify-write on the writer
// goroutine. Failures are reported to the log. Once the writer stopped the job
// is dropped, so a late save never panics on a closed channel.
//
// queueStorageWrite 把一次存储读改写投给写入协程。失败写入日志。
// 写入协程已停后任务直接丢弃，迟到的保存不会因已关闭的通道而 panic。
func queueStorageWrite(job func() error) {
	storageWriteMu.RLock()
	defer storageWriteMu.RUnlock()
	if storageWriterStopped {
		return
	}
	storageWriteQueue <- func() {
		if err := job(); err != nil {
			l.Warnf("storage write failed: %v\n\n存储写入失败: %v", err, err)
		}
	}
}

// flushStorageWrites waits until every queued storage write finished. The
// startup reads and the exit path use it so no change is lost or read back
// stale. Once the writer stopped it returns at once: queued writes are dropped
// at that point anyway, so the early return loses nothing.
//
// flushStorageWrites 等待全部排入的存储写入完成。启动读取与退出路径使用它，
// 避免丢变更或读回旧值。写入协程已停时直接返回：此时排队的写入本来就会被
// 丢弃，早退不丢任何变更。
func flushStorageWrites() {
	done := make(chan struct{})
	storageWriteMu.RLock()
	if storageWriterStopped {
		storageWriteMu.RUnlock()
		return
	}
	storageWriteQueue <- func() { close(done) }
	storageWriteMu.RUnlock()
	<-done
}

func saveStorageData(data *StorageData) error {
	storagePath, err := getStoragePath()
	if err != nil {
		return err
	}

	dir := filepath.Dir(storagePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("could not create storage directory: %v\n\n无法创建存储目录: %v", err, err)
	}

	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode storage data: %v\n\n无法编码存储数据: %v", err, err)
	}

	tmpPath := storagePath + ".tmp"
	if err := os.WriteFile(tmpPath, jsonData, 0644); err != nil {
		return fmt.Errorf("could not write storage temp file: %v\n\n无法写入存储临时文件: %v", err, err)
	}
	if err := os.Rename(tmpPath, storagePath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("could not replace storage file: %v\n\n无法替换存储文件: %v", err, err)
	}

	return nil
}

// SaveLibraryPath saves the library path to the storage.json file.
//
// SaveLibraryPath 将音乐库路径保存到 storage.json 文件。
// SaveLyricsOpen remembers the lyric panel state across runs.
//
// SaveLyricsOpen 跨次运行记忆歌词面板状态。
func SaveLyricsOpen(open bool) {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for lyrics: %v\n\n无法加载歌词开关的存储数据: %v", err, err)
		}
		storageData.LyricsOpen = &open
		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save lyrics state: %v\n\n无法保存歌词开关状态: %v", err, err)
		}
		return nil
	})
}

// SaveTransOpen remembers whether lyric translations show across runs.
//
// SaveTransOpen 跨次运行记忆歌词翻译的显示状态。
func SaveTransOpen(open bool) {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for translation: %v\n\n无法加载翻译开关的存储数据: %v", err, err)
		}
		storageData.TransOpen = &open
		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save translation state: %v\n\n无法保存翻译开关状态: %v", err, err)
		}
		return nil
	})
}

// LoadTransOpen returns the translation display state of the last run. It is
// on when nothing was saved yet.
//
// LoadTransOpen 返回上次运行的翻译显示状态。未保存时默认开启。
func LoadTransOpen() bool {
	storageData, err := loadStorageData()
	if err != nil || storageData.TransOpen == nil {
		return true
	}
	return *storageData.TransOpen
}

// LoadLyricsOpen returns the lyric panel state of the last run.
//
// LoadLyricsOpen 返回上次运行的歌词面板状态。
func LoadLyricsOpen() bool {
	storageData, err := loadStorageData()
	if err != nil || storageData.LyricsOpen == nil {
		return false
	}
	return *storageData.LyricsOpen
}

func SaveLibraryPath(path string) {
	queueStorageWrite(func() error {
		if GlobalConfig.App.SessionMemory < 1 {
			return nil
		}
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data: %v\n\n无法加载存储数据: %v", err, err)
		}

		storageData.LibraryPath = path

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save storage data: %v\n\n无法保存存储数据: %v", err, err)
		}
		return nil
	})
}

// SavePlaylist saves the current playlist to the storage.json file.
// It converts absolute paths to paths relative to the library root.
//
// SavePlaylist 将当前播放列表保存到 storage.json 文件。
// 它将绝对路径转换为相对于音乐库根目录的相对路径。
// storedPath returns the path written to storage: relative to the library root
// when the file sits inside it, absolute otherwise. Files outside the library,
// such as the online cache, keep their absolute path so a later library change
// cannot break them.
//
// storedPath 返回写入存储的路径：文件在音乐库内时相对音乐库根目录，否则为绝对路径。
// 音乐库以外的文件（例如在线缓存）保留绝对路径，之后更换音乐库不会使它们失效。
func storedPath(libraryPath, songPath string) string {
	relPath, err := filepath.Rel(libraryPath, songPath)
	if err != nil || relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
		return songPath
	}
	return relPath
}

func SavePlaylist(playlist []string, libraryPath string) {
	queueStorageWrite(func() error {
		if offlineArchiveHold.Load() || GlobalConfig.App.SessionMemory < 2 {
			return nil
		}

		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for playlist: %v\n\n无法加载播放列表的存储数据: %v", err, err)
		}

		relativePlaylist := make([]string, len(playlist))
		for i, songPath := range playlist {
			relativePlaylist[i] = storedPath(libraryPath, songPath)
		}

		storageData.Playlist = relativePlaylist
		storageData.SongSources = snapshotSongSources(libraryPath)

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save playlist data: %v\n\n无法保存播放列表数据: %v", err, err)
		}
		return nil
	})
}

// LoadPlaylist loads the playlist from the storage.json file.
// It converts relative paths back to absolute paths based on the library root.
//
// LoadPlaylist 从 storage.json 文件加载播放列表。
// 它将相对路径转换回基于音乐库根目录的绝对路径。
func LoadPlaylist(libraryPath string) ([]string, error) {
	if GlobalConfig.App.SessionMemory < 2 {
		return []string{}, nil
	}

	storageData, err := loadStorageData()
	if err != nil {
		return nil, fmt.Errorf("could not load storage data for playlist: %v\n\n无法加载播放列表的存储数据: %v", err, err)
	}

	if storageData.Playlist == nil {
		return []string{}, nil
	}

	absolutePlaylist := make([]string, len(storageData.Playlist))
	for i, relPath := range storageData.Playlist {
		if filepath.IsAbs(relPath) {
			absolutePlaylist[i] = relPath
		} else {
			absolutePlaylist[i] = filepath.Join(libraryPath, relPath)
		}
	}

	return absolutePlaylist, nil
}

// SaveOfflineArchive stores the playlist and the song that were in use when
// the session went offline, so the archive survives a restart during the
// offline session. The playlist and current song entries stay untouched: while
// the archive is valid they already hold the same session data.
//
// SaveOfflineArchive 保存转入离线时刻的播放列表与歌曲，让存档在离线期间重启后
// 仍然存在。playlist 与 current_song 条目不写入：存档有效期间它们已经持有同一份
// 会话数据。
func SaveOfflineArchive(playlist []string, songPath string, libraryPath string) {
	queueStorageWrite(func() error {
		if GlobalConfig.App.SessionMemory < 2 {
			return nil
		}

		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for the offline archive: %v\n\n无法加载离线存档的存储数据: %v", err, err)
		}

		relativePlaylist := make([]string, len(playlist))
		for i, path := range playlist {
			relativePlaylist[i] = storedPath(libraryPath, path)
		}
		storageData.OfflineArchive = relativePlaylist
		if songPath == "" {
			storageData.OfflineArchiveSong = nil
		} else {
			relativeSong := storedPath(libraryPath, songPath)
			storageData.OfflineArchiveSong = &relativeSong
		}

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save the offline archive: %v\n\n无法保存离线存档: %v", err, err)
		}
		return nil
	})
}

// ClearOfflineArchive drops the stored offline archive.
//
// ClearOfflineArchive 删除已存的离线存档。
func ClearOfflineArchive() {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for the offline archive: %v\n\n无法加载离线存档的存储数据: %v", err, err)
		}
		if storageData.OfflineArchive == nil && storageData.OfflineArchiveSong == nil {
			return nil
		}
		storageData.OfflineArchive = nil
		storageData.OfflineArchiveSong = nil
		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not clear the offline archive: %v\n\n无法删除离线存档: %v", err, err)
		}
		return nil
	})
}

// LoadOfflineArchive reads the stored offline archive and reports whether one
// exists. Paths come back relative to the library root resolved to absolute
// ones.
//
// LoadOfflineArchive 读取已存的离线存档，并报告是否存在。
// 路径从基于音乐库根目录的相对路径转回绝对路径。
func LoadOfflineArchive(libraryPath string) ([]string, string, bool) {
	storageData, err := loadStorageData()
	if err != nil || storageData.OfflineArchive == nil {
		return nil, "", false
	}

	playlist := make([]string, len(storageData.OfflineArchive))
	for i, relPath := range storageData.OfflineArchive {
		if filepath.IsAbs(relPath) {
			playlist[i] = relPath
		} else {
			playlist[i] = filepath.Join(libraryPath, relPath)
		}
	}

	songPath := ""
	if storageData.OfflineArchiveSong != nil {
		songPath = *storageData.OfflineArchiveSong
		if !filepath.IsAbs(songPath) {
			songPath = filepath.Join(libraryPath, songPath)
		}
	}
	return playlist, songPath, true
}

// SavePlayHistory saves the current play history to the storage.json file.
// It converts absolute paths to paths relative to the library root.
//
// SavePlayHistory 将当前播放历史记录保存到 storage.json 文件。
// 它将绝对路径转换为相对于音乐库根目录的相对路径。
func SavePlayHistory(playHistory []string, libraryPath string) {
	queueStorageWrite(func() error {
		if GlobalConfig.App.SessionMemory < 3 {
			return nil
		}

		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for play history: %v\n\n无法加载播放历史的存储数据: %v", err, err)
		}

		relativePlayHistory := make([]string, len(playHistory))
		for i, songPath := range playHistory {
			relativePlayHistory[i] = storedPath(libraryPath, songPath)
		}

		storageData.PlayHistory = relativePlayHistory

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save play history data: %v\n\n无法保存播放历史数据: %v", err, err)
		}
		return nil
	})
}

// SaveCurrentSong saves the current playing song to the storage.json file.
// It converts absolute paths to paths relative to the library root.
//
// SaveCurrentSong 将当前播放的歌曲保存到 storage.json 文件。
// 它将绝对路径转换为相对于音乐库根目录的相对路径。
func SaveCurrentSong(songPath string, libraryPath string) {
	queueStorageWrite(func() error {
		if offlineArchiveHold.Load() || GlobalConfig.App.SessionMemory < 3 {
			return nil
		}

		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for current song: %v\n\n无法加载当前歌曲的存储数据: %v", err, err)
		}

		var relativePath string
		if songPath != "" {
			relativePath = storedPath(libraryPath, songPath)
			storageData.CurrentSong = &relativePath
		} else {
			storageData.CurrentSong = nil
		}

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save current song data: %v\n\n无法保存当前歌曲数据: %v", err, err)
		}
		return nil
	})
}

// LoadCurrentSong loads the current playing song from the storage.json file.
// It converts relative paths back to absolute paths based on the library root.
//
// LoadCurrentSong 从 storage.json 文件加载当前播放的歌曲。
// 它将相对路径转换回绝对路径。
func LoadCurrentSong(libraryPath string) (string, error) {
	if GlobalConfig.App.SessionMemory < 3 {
		return "", nil
	}

	storageData, err := loadStorageData()
	if err != nil {
		return "", fmt.Errorf("could not load storage data for current song: %v\n\n无法加载当前歌曲的存储数据: %v", err, err)
	}

	if storageData.CurrentSong == nil {
		return "", nil
	}

	relPath := *storageData.CurrentSong
	if filepath.IsAbs(relPath) {
		return relPath, nil
	} else {
		return filepath.Join(libraryPath, relPath), nil
	}
}

// LoadPlayHistory loads the play history from the storage.json file.
// It converts relative paths back to absolute paths based on the library root.
//
// LoadPlayHistory 从 storage.json 文件加载播放历史记录。
// 它将相对路径转换回基于音乐库根目录的绝对路径。
func LoadPlayHistory(libraryPath string) ([]string, error) {
	if GlobalConfig.App.SessionMemory < 3 {
		return []string{}, nil
	}

	storageData, err := loadStorageData()
	if err != nil {
		return nil, fmt.Errorf("could not load storage data for play history: %v\n\n无法加载播放历史的存储数据: %v", err, err)
	}

	if storageData.PlayHistory == nil {
		return []string{}, nil
	}

	absolutePlayHistory := make([]string, len(storageData.PlayHistory))
	for i, relPath := range storageData.PlayHistory {
		if filepath.IsAbs(relPath) {
			absolutePlayHistory[i] = relPath
		} else {
			absolutePlayHistory[i] = filepath.Join(libraryPath, relPath)
		}
	}

	return absolutePlayHistory, nil
}

// resolveSortMode maps a sort mode setting to a runtime sort mode. The
// value 3 (memory) and any other out-of-range value fall back to the default
// sort.
//
// resolveSortMode 将排序方式设置映射为运行时排序方式。取值 3（记忆）及
// 其他越界取值回退为默认排序。
func resolveSortMode(mode int) int {
	if mode < 0 || mode > 2 {
		return 0
	}
	return mode
}

// SaveSort saves the library sort mode to the storage.json file.
//
// SaveSort 将媒体库排序方式保存到 storage.json 文件。
func SaveSort(sort int) {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for sort: %v\n\n无法加载排序方式的存储数据: %v", err, err)
		}
		sortMode := resolveSortMode(sort)
		storageData.Sort = &sortMode
		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save sort data: %v\n\n无法保存排序方式数据: %v", err, err)
		}
		return nil
	})
}

// LoadSort returns the saved library sort mode, or the default sort when
// nothing has been saved yet.
//
// LoadSort 返回已保存的媒体库排序方式；尚未保存时返回默认排序。
func LoadSort() (int, error) {
	storageData, err := loadStorageData()
	if err != nil {
		return 0, fmt.Errorf("could not load storage data for sort: %v\n\n无法加载排序方式的存储数据: %v", err, err)
	}
	if storageData.Sort == nil {
		return 0, nil
	}
	return resolveSortMode(*storageData.Sort), nil
}

// SaveNameDisplay saves a song name display mode to the storage.json file.
// The library and the playlist keep separate settings.
//
// SaveNameDisplay 将歌曲名显示模式保存到 storage.json 文件。
// 媒体库与播放列表各自独立设置。
func SaveNameDisplay(library bool, mode int) {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for name display: %v\n\n无法加载歌曲名显示模式的存储数据: %v", err, err)
		}
		value := resolveNameDisplayMode(mode)
		if library {
			storageData.NameDisplayLibrary = &value
		} else {
			storageData.NameDisplayPlaylist = &value
		}
		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save name display data: %v\n\n无法保存歌曲名显示模式数据: %v", err, err)
		}
		return nil
	})
}

// LoadNameDisplay returns the saved song name display mode for a page, or the
// default display when nothing has been saved yet.
//
// LoadNameDisplay 返回页面已保存的歌曲名显示模式；尚未保存时返回默认显示。
func LoadNameDisplay(library bool) (int, error) {
	storageData, err := loadStorageData()
	if err != nil {
		return 0, fmt.Errorf("could not load storage data for name display: %v\n\n无法加载歌曲名显示模式的存储数据: %v", err, err)
	}
	if library {
		if storageData.NameDisplayLibrary != nil {
			return resolveNameDisplayMode(*storageData.NameDisplayLibrary), nil
		}
		return 0, nil
	}
	if storageData.NameDisplayPlaylist != nil {
		return resolveNameDisplayMode(*storageData.NameDisplayPlaylist), nil
	}
	return 0, nil
}

// SavePlayMode saves the current play mode to the storage.json file.
//
// SavePlayMode 将当前播放模式保存到 storage.json 文件。
func SavePlayMode(playMode int) {
	queueStorageWrite(func() error {
		// Don't save mode 3 (memory) - it's not a real play mode
		if playMode == 3 {
			return nil
		}

		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for play mode: %v\n\n无法加载播放模式的存储数据: %v", err, err)
		}

		storageData.PlayMode = &playMode

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save play mode data: %v\n\n无法保存播放模式数据: %v", err, err)
		}
		return nil
	})
}

// LoadPlayMode loads the play mode from the storage.json file.
// If no play mode is saved, it returns the default play mode from config.
//
// LoadPlayMode 从 storage.json 文件加载播放模式。
// 如果没有保存播放模式，则返回配置中的默认播放模式。
// resolvePlayMode maps a play mode setting to a runtime play mode. The
// value 3 (memory) and any other out-of-range value fall back to repeat one,
// so a missing saved mode never disables auto-advance.
//
// resolvePlayMode 将播放模式设置映射为运行时播放模式。取值 3（记忆）及
// 其他越界取值回退为单曲循环，保证缺少已保存模式时自动推进不会失效。
func resolvePlayMode(mode int) int {
	if mode < 0 || mode > 2 {
		return 0
	}
	return mode
}

func LoadPlayMode() (int, error) {
	storageData, err := loadStorageData()
	if err != nil {
		return resolvePlayMode(GlobalConfig.App.DefaultPlayMode), fmt.Errorf("could not load storage data for play mode: %v\n\n无法加载播放模式的存储数据: %v", err, err)
	}

	if storageData.PlayMode == nil {
		return resolvePlayMode(GlobalConfig.App.DefaultPlayMode), nil
	}

	// If saved mode is 3 (should not happen, but handle it), return default
	if *storageData.PlayMode == 3 {
		return resolvePlayMode(GlobalConfig.App.DefaultPlayMode), nil
	}

	return *storageData.PlayMode, nil
}

// SavePage saves the current page index to the storage.json file.
//
// SavePage 将当前页面索引保存到 storage.json 文件。
func SavePage(page int) {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for page: %v\n\n无法加载页面的存储数据: %v", err, err)
		}

		storageData.Page = &page

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save page data: %v\n\n无法保存页面数据: %v", err, err)
		}
		return nil
	})
}

// LoadPage loads the page index from the storage.json file.
// If no page is saved, it returns 0 (player page).
//
// LoadPage 从 storage.json 文件加载页面索引。
// 如果没有保存页面，则返回 0（播放器页面）。
func LoadPage() (int, error) {
	storageData, err := loadStorageData()
	if err != nil {
		return 0, fmt.Errorf("could not load storage data for page: %v\n\n无法加载页面的存储数据: %v", err, err)
	}

	if storageData.Page == nil {
		return 0, nil
	}

	return *storageData.Page, nil
}

// SaveOverrideLayout saves the player page layout override to the storage.json file.
//
// SaveOverrideLayout 将播放页布局覆盖保存到 storage.json 文件。
func SaveOverrideLayout(overrideLayout int) {
	queueStorageWrite(func() error {
		storageData, err := loadStorageData()
		if err != nil {
			return fmt.Errorf("could not load storage data for layout: %v\n\n无法加载布局的存储数据: %v", err, err)
		}

		storageData.OverrideLayout = &overrideLayout

		if err := saveStorageData(storageData); err != nil {
			return fmt.Errorf("could not save layout data: %v\n\n无法保存布局数据: %v", err, err)
		}
		return nil
	})
}

// LoadOverrideLayout loads the player page layout override from the
// storage.json file. It returns -1 when no layout is saved.
//
// LoadOverrideLayout 从 storage.json 文件加载播放页布局覆盖。
// 未保存过布局时返回 -1。
func LoadOverrideLayout() (int, error) {
	storageData, err := loadStorageData()
	if err != nil {
		return -1, fmt.Errorf("could not load storage data for layout: %v\n\n无法加载布局的存储数据: %v", err, err)
	}

	if storageData.OverrideLayout == nil {
		return -1, nil
	}
	return *storageData.OverrideLayout, nil
}
