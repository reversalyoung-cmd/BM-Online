package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bm-online/ncm"
)

// Index text files live in <cache>/index and use tab separated lines. Line
// parsing is a plain split, so a whole account loads in milliseconds.
//
// 索引文本文件位于 <cache>/index，使用制表符分隔的行。解析只做切分，
// 整个账号的数据在几毫秒内加载完成。
const (
	indexUserFile   = "user.txt"
	indexDailyFile  = "daily.txt"
	dailyPlaylistID = int64(-1)
)

// idxTrack is one song of a playlist as stored in the index.
//
// idxTrack 是索引中歌单的一首歌。
type idxTrack struct {
	id      int64
	artists string
	title   string
	album   string
	cover   string
	path    string
}

// display returns the row text of a track.
//
// display 返回曲目的行文本。
func (t idxTrack) display() string {
	if t.artists == "" {
		return t.title
	}
	return t.artists + " - " + t.title
}

// songItem converts the stored track into an API song record.
//
// songItem 把存储的曲目转成接口歌曲记录。
func (t idxTrack) songItem() ncm.SongItem {
	return ncm.SongItem{
		ID:       t.id,
		Name:     t.title,
		Artists:  t.artists,
		Album:    t.album,
		CoverURL: t.cover,
	}
}

// idxPlaylist is one playlist folder of the tree. owned marks a playlist of
// the logged in account that can be modified. cover carries its cover art
// address, empty when the account list has not landed yet.
//
// idxPlaylist 是树中的一个歌单文件夹。owned 标记登录账号可修改的歌单。
// cover 保存封面地址，账号列表未落地时为空。
type idxPlaylist struct {
	id     int64
	name   string
	count  int
	owned  bool
	cover  string
	tracks []idxTrack
	loaded bool
	stale  bool
}

// snapshot returns a copy whose track slice shares the backing array.
//
// snapshot 返回副本，其曲目切片与原数组共享存储。
func (p idxPlaylist) snapshot() idxPlaylist {
	return p
}

// onlineIndex keeps the account structure and song names in memory, backed by
// flat text files for the next start.
//
// onlineIndex 在内存中保存账号结构与歌曲名，并用纯文本文件供下次启动读取。
type onlineIndex struct {
	mu sync.Mutex

	dir        string
	userName   string
	userID     int64
	playlists  []idxPlaylist
	byID       map[int64]int
	standalone map[int64]*idxPlaylist

	pathSongs map[string]idxTrack
	idSongs   map[int64]idxTrack
	fetching  map[int64][]func(idxPlaylist, error)
	failed    map[int64]time.Time

	pendingFiles map[int64]string
}

// onlineCacheDir returns the directory that holds the downloaded songs.
//
// onlineCacheDir 返回存放已下载歌曲的目录。
func onlineCacheDir() string {
	return filepath.Join(userCacheDir(), "BM-online", "online")
}

// newOnlineIndex opens the index directory and loads every stored file.
//
// newOnlineIndex 打开索引目录并加载全部已存文件。
func newOnlineIndex() *onlineIndex {
	ix := &onlineIndex{
		dir:        onlineIndexDir(),
		byID:       make(map[int64]int),
		standalone: make(map[int64]*idxPlaylist),
		pathSongs:  make(map[string]idxTrack),
		idSongs:    make(map[int64]idxTrack),
		fetching:   make(map[int64][]func(idxPlaylist, error)),
		failed:     make(map[int64]time.Time),
	}
	os.MkdirAll(ix.dir, 0755)
	return ix
}

// dedupeTrackPaths gives colliding display names a song id suffix so every
// track keeps its own file name. The result is deterministic per file, so a
// reload produces the same paths.
//
// dedupeTrackPaths 给重名的曲目加上歌曲 id 后缀，让每首歌有自己的文件名。
// 结果按文件确定，重新加载得到相同的路径。
func dedupeTrackPaths(tracks []idxTrack) {
	seen := make(map[string]bool, len(tracks))
	for i := range tracks {
		path := tracks[i].path
		if path == "" {
			continue
		}
		if !seen[path] {
			seen[path] = true
			continue
		}
		ext := filepath.Ext(path)
		tracks[i].path = strings.TrimSuffix(path, ext) + " [" + strconv.FormatInt(tracks[i].id, 10) + "]" + ext
		seen[tracks[i].path] = true
	}
}

// sanitizeField keeps one value on a single tab separated line.
//
// sanitizeField 保证一个字段不破坏制表符分隔的单行结构。
func sanitizeField(value string) string {
	value = strings.ReplaceAll(value, "\t", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	return value
}

// placeholderPath computes the future prebuffer file name of a track.
//
// placeholderPath 计算曲目未来的垫播文件名。
func placeholderPath(track idxTrack) string {
	name := ncm.BuildOutputName(GlobalConfig.Online.NameFormat, track.songItem())
	if name == "" {
		name = sanitizeIndexName(track.title)
	}
	return filepath.Join(onlineCacheDir(), "low", name+".mp3")
}

// sanitizeIndexName strips characters that are invalid in file names.
//
// sanitizeIndexName 删除文件名中不允许出现的字符。
func sanitizeIndexName(name string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	return strings.TrimSpace(replacer.Replace(name))
}

// splitLine splits one tab separated line.
//
// splitLine 切分一行制表符分隔的数据。
func splitLine(line string) []string {
	return strings.Split(line, "\t")
}

// loadUserAndList reads the account file and the playlist folder list, so the
// tree and the playlist covers work before the track files are parsed. The
// file names wait in pendingFiles for loadTracks.
//
// loadUserAndList 读取账户文件与歌单列表，树和封面在曲目文件解析前即可用。
// 文件名存进 pendingFiles 交给 loadTracks。
func (ix *onlineIndex) loadUserAndList() {
	var userName string
	var userID int64
	var playlists []idxPlaylist
	byID := make(map[int64]int)
	pending := make(map[int64]string)

	if data, err := os.ReadFile(filepath.Join(ix.dir, indexUserFile)); err == nil {
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) > 0 {
			head := splitLine(lines[0])
			if len(head) >= 2 {
				userName = head[0]
				userID, _ = strconv.ParseInt(head[1], 10, 64)
			}
			for _, line := range lines[1:] {
				fields := splitLine(line)
				if len(fields) < 3 {
					continue
				}
				id, _ := strconv.ParseInt(fields[0], 10, 64)
				count, _ := strconv.ParseInt(fields[2], 10, 64)
				owned := true
				if len(fields) > 3 {
					owned, _ = strconv.ParseBool(fields[3])
				}
				cover := ""
				if len(fields) > 4 {
					cover = fields[4]
				}
				byID[id] = len(playlists)
				playlists = append(playlists, idxPlaylist{id: id, name: fields[1], count: int(count), owned: owned, cover: cover})
			}
		}
	}

	entries, err := os.ReadDir(ix.dir)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			var id int64
			switch {
			case strings.HasPrefix(name, "p_") && strings.HasSuffix(name, ".txt"):
				parsed, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, "p_"), ".txt"), 10, 64)
				if err != nil {
					continue
				}
				id = parsed
			case name == indexDailyFile:
				id = dailyPlaylistID
			default:
				continue
			}
			pending[id] = name
		}
	}

	ix.mu.Lock()
	ix.userName = userName
	ix.userID = userID
	ix.byID = byID
	ix.playlists = playlists
	ix.pendingFiles = pending
	ix.mu.Unlock()
}

// loadTracks parses every playlist file and merges the tracks into the index.
// The files are read and parsed without the lock, so the interface keeps
// answering while a large index loads, and the result lands in one locked
// commit.
//
// loadTracks 解析全部歌单文件并把曲目合并进索引。文件在锁外读取与解析，
// 大索引加载期间界面仍可响应，结果一次性加锁提交。
func (ix *onlineIndex) loadTracks() {
	ix.mu.Lock()
	pending := ix.pendingFiles
	ix.pendingFiles = nil
	ix.mu.Unlock()
	if len(pending) == 0 {
		return
	}

	files := make(map[int64]*idxPlaylist, len(pending))
	pathSongs := make(map[string]idxTrack)
	idSongs := make(map[int64]idxTrack)
	for id, name := range pending {
		pl := parseTracksFileData(ix.dir, name, id)
		if pl == nil {
			continue
		}
		if id == dailyPlaylistID || id == int64(GlobalConfig.Online.RadarPlaylistID) {
			if stat, err := os.Stat(filepath.Join(ix.dir, name)); err == nil && time.Since(stat.ModTime()) > dailyStaleAfter {
				pl.stale = true
			}
		}
		files[id] = pl
		for _, track := range pl.tracks {
			pathSongs[track.path] = track
			idSongs[track.id] = track
		}
	}

	ix.mu.Lock()
	for i := range ix.playlists {
		if pl, ok := files[ix.playlists[i].id]; ok {
			ix.playlists[i].tracks = pl.tracks
			ix.playlists[i].loaded = true
			ix.playlists[i].stale = pl.stale
			if ix.playlists[i].count == 0 {
				ix.playlists[i].count = len(pl.tracks)
			}
			delete(files, ix.playlists[i].id)
		}
	}
	ix.standalone = make(map[int64]*idxPlaylist, len(files))
	maps.Copy(ix.standalone, files)
	ix.pathSongs = pathSongs
	ix.idSongs = idSongs
	ix.mu.Unlock()
}

// parseTracksFileData parses one playlist file. The caller merges the tracks
// into the index, so the parse itself touches no shared state.
//
// parseTracksFileData 解析一个歌单文件。调用方把曲目合并进索引，
// 解析本身不碰共享状态。
func parseTracksFileData(dir, fileName string, id int64) *idxPlaylist {
	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 0 {
		return nil
	}
	head := splitLine(lines[0])
	pl := &idxPlaylist{id: id, loaded: true}
	if len(head) >= 1 {
		pl.name = head[0]
	}
	if len(head) >= 2 {
		parsed, _ := strconv.ParseInt(head[1], 10, 64)
		pl.count = int(parsed)
	}
	if len(head) >= 3 {
		pl.cover = head[2]
	}
	for _, line := range lines[1:] {
		fields := splitLine(line)
		if len(fields) < 3 {
			continue
		}
		track := idxTrack{}
		track.id, _ = strconv.ParseInt(fields[0], 10, 64)
		track.artists = fields[1]
		track.title = fields[2]
		track.path = placeholderPath(track)
		if len(fields) >= 4 {
			track.album = fields[3]
		}
		if len(fields) >= 5 {
			track.cover = fields[4]
		}
		pl.tracks = append(pl.tracks, track)
	}
	dedupeTrackPaths(pl.tracks)
	if pl.name == "" {
		if id == dailyPlaylistID {
			pl.name = "每日推荐"
		} else {
			pl.name = "私人雷达"
		}
	}
	return pl
}

// saveUser writes the account file with the playlist folder list.
//
// saveUser 写入带歌单文件夹列表的账号文件。
func (ix *onlineIndex) saveUser() {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\t%d\n", sanitizeField(ix.userName), ix.userID)
	for _, pl := range ix.playlists {
		fmt.Fprintf(&b, "%d\t%s\t%d\t%t\t%s\n", pl.id, sanitizeField(pl.name), pl.count, pl.owned, sanitizeField(pl.cover))
	}
	os.WriteFile(filepath.Join(ix.dir, indexUserFile), []byte(b.String()), 0644)
}

// saveTracks writes one playlist file.
//
// saveTracks 写入一个歌单文件。
func (ix *onlineIndex) saveTracks(fileName string, pl *idxPlaylist) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\t%d\t%s\n", sanitizeField(pl.name), pl.count, sanitizeField(pl.cover))
	for _, track := range pl.tracks {
		fmt.Fprintf(&b, "%d\t%s\t%s\t%s\t%s\n", track.id,
			sanitizeField(track.artists), sanitizeField(track.title),
			sanitizeField(track.album), sanitizeField(track.cover))
	}
	os.WriteFile(filepath.Join(ix.dir, fileName), []byte(b.String()), 0644)
}

// tracksFileName returns the text file of a playlist.
//
// tracksFileName 返回一个歌单的文本文件。
func tracksFileName(id int64) string {
	if id == dailyPlaylistID {
		return indexDailyFile
	}
	return "p_" + strconv.FormatInt(id, 10) + ".txt"
}

// User returns the account name for the tree header.
//
// User 返回树顶部显示的账号名。
func (ix *onlineIndex) User() string {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.userName
}

// SongForPath resolves a placeholder path back to its track. Only paths that
// were written by a playlist load resolve, so a library file with the same
// name never matches.
//
// SongForPath 把占位路径解析回曲目。只有歌单加载时写入的路径才匹配，
// 同名的媒体库文件不会命中。
func (ix *onlineIndex) SongForPath(path string) (ncm.SongItem, bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	track, ok := ix.pathSongs[path]
	if !ok {
		return ncm.SongItem{}, false
	}
	return track.songItem(), true
}

// TrackByStem finds a track by the file name stem of its placeholder path. It
// resolves playlist entries of the retired download cache whose names came
// from the same build rule.
//
// TrackByStem 按占位路径的文件名主干查找曲目。它解析已下线下载缓存的播放列表
// 条目，这些名字与占位名出自同一套命名规则。
func (ix *onlineIndex) TrackByStem(stem string) (idxTrack, bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, track := range ix.pathSongs {
		name := strings.TrimSuffix(filepath.Base(track.path), filepath.Ext(track.path))
		if name == stem {
			return track, true
		}
	}
	return idxTrack{}, false
}

// CleanupOrphans deletes the playlist index files that no longer belong to
// the account structure. It keeps the files of every account playlist, the
// daily feed and the personal radar, and does nothing until an account list
// is present.
//
// CleanupOrphans 删除不再属于账号结构的歌单索引文件。它保留账号全部歌单、
// 每日推荐与私人雷达的文件。账号列表不存在时不做任何事。
func (ix *onlineIndex) CleanupOrphans() {
	ix.mu.Lock()
	hasAccount := len(ix.playlists) > 0
	keep := make(map[string]bool, len(ix.playlists)+len(ix.standalone)+2)
	for _, pl := range ix.playlists {
		keep[strconv.FormatInt(pl.id, 10)] = true
	}
	for id := range ix.standalone {
		keep[strconv.FormatInt(id, 10)] = true
	}
	if GlobalConfig.Online.RadarPlaylistID != 0 {
		keep[strconv.FormatInt(GlobalConfig.Online.RadarPlaylistID, 10)] = true
	}
	dir := ix.dir
	ix.mu.Unlock()
	if !hasAccount {
		return
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasPrefix(name, "p_") || !strings.HasSuffix(name, ".txt") {
			continue
		}
		idPart := strings.TrimSuffix(strings.TrimPrefix(name, "p_"), ".txt")
		if _, err := strconv.ParseInt(idPart, 10, 64); err != nil {
			continue
		}
		if !keep[idPart] {
			os.Remove(filepath.Join(dir, name))
		}
	}
}

// Register stores one track under its placeholder path so search results
// resolve like index songs: playback, metadata, lyrics and covers all find
// them. Colliding names get a song id suffix.
//
// Register 把曲目登记到占位路径下，使搜索结果与索引歌曲一样解析：
// 播放、元数据、歌词、封面都能找到。重名时加歌曲 ID 后缀。
func (ix *onlineIndex) Register(track idxTrack) idxTrack {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if track.path == "" {
		track.path = placeholderPath(track)
	}
	for {
		existing, ok := ix.pathSongs[track.path]
		if !ok || existing.id == track.id {
			break
		}
		ext := filepath.Ext(track.path)
		track.path = strings.TrimSuffix(track.path, ext) + " [" + strconv.FormatInt(track.id, 10) + "]" + ext
	}
	ix.pathSongs[track.path] = track
	ix.idSongs[track.id] = track
	return track
}

// RefreshTracks re-fetches a playlist even when a fresh cache exists. It marks
// the playlist stale first so entries opened during the flight wait for the
// same request. A failed refresh keeps the cached playlist browsable and
// leaves the retry to the next program start. It serves the feeds whose
// content follows the calendar day.
//
// RefreshTracks 无视已有缓存重新取歌单。它先把歌单标为过期，使刷新期间进入
// 的入口等待同一次请求。刷新失败时保留缓存歌单供浏览，重试留给下次启动。
// 它服务于内容按天更新的每日栏目。
func (ix *onlineIndex) RefreshTracks(client *ncm.Client, id int64, done func(idxPlaylist, error)) {
	ix.mu.Lock()
	if pl := ix.locateLocked(id); pl != nil {
		pl.stale = true
	}
	ix.mu.Unlock()
	ix.FetchTracks(client, id, func(pl idxPlaylist, err error) {
		if err != nil {
			ix.mu.Lock()
			if cur := ix.locateLocked(id); cur != nil {
				cur.stale = false
			}
			ix.mu.Unlock()
		}
		done(pl, err)
	})
}

// locateLocked returns the playlist record for an id. The caller holds the lock.
//
// locateLocked 返回 id 对应的歌单记录。调用方持有锁。
func (ix *onlineIndex) locateLocked(id int64) *idxPlaylist {
	if pos, ok := ix.byID[id]; ok && pos >= 0 && pos < len(ix.playlists) && ix.playlists[pos].id == id {
		return &ix.playlists[pos]
	}
	if pl, ok := ix.standalone[id]; ok {
		return pl
	}
	return nil
}

// Playlist returns a snapshot of one playlist folder, or nil when unknown.
//
// Playlist 返回一个歌单文件夹的快照，未知时返回 nil。
func (ix *onlineIndex) Playlist(id int64) *idxPlaylist {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if pl := ix.locateLocked(id); pl != nil {
		snap := pl.snapshot()
		return &snap
	}
	return nil
}

// CoverPath returns the cached cover image of a song when it exists.
//
// CoverPath 返回歌曲已缓存的封面图片路径。
func (ix *onlineIndex) CoverPath(id int64) (string, bool) {
	path := cachedCoverFile(strconv.FormatInt(id, 10))
	return path, path != ""
}

// CoverURLByID returns the cover address stored for one song id, or an empty
// string when the index does not know the song.
//
// CoverURLByID 返回一个歌曲 id 存储的封面地址。索引不认识该歌时返回空串。
func (ix *onlineIndex) CoverURLByID(id int64) string {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.idSongs[id].cover
}

// onlineIndexDir returns the directory that holds the index text files.
//
// onlineIndexDir 返回存放索引文本文件的目录。
func onlineIndexDir() string {
	return filepath.Join(userCacheDir(), "BM-online", "index")
}

// cachedCoverFile returns the cached cover file of one cover key. It returns
// an empty string when the cover is not cached yet.
//
// cachedCoverFile 返回一个封面键的缓存封面文件。未缓存返回空串。
func cachedCoverFile(key string) string {
	for _, ext := range []string{".jpg", ".png"} {
		path := filepath.Join(onlineIndexDir(), indexCoverDir, key+ext)
		if fileExists(path) {
			return path
		}
	}
	return ""
}

// fetchRetryAfter is the cooldown before a failed fetch runs again: the
// failure silences the preview only for this long, so a rate limited burst
// recovers on its own.
//
// fetchRetryAfter 是失败抓取重试前的冷却时间：失败只把预览静音这么长，
// 被限流的一阵请求能自行恢复。
const fetchRetryAfter = 30 * time.Second

// FetchFailed reports whether the last load of a playlist failed recently.
// The preview stays empty instead of showing a loading row forever, and the
// failure expires after fetchRetryAfter so a later visit retries.
//
// FetchFailed 报告歌单上次加载最近是否失败。预览保持为空，不再一直显示
// 加载中；失败在 fetchRetryAfter 后过期，之后的访问会重试。
func (ix *onlineIndex) FetchFailed(id int64) bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	at, ok := ix.failed[id]
	if !ok {
		return false
	}
	if time.Since(at) > fetchRetryAfter {
		delete(ix.failed, id)
		return false
	}
	return true
}

// ResetFailed clears the load failures, called when the login state changes.
//
// ResetFailed 清除加载失败记录，在登录状态变化时调用。
func (ix *onlineIndex) ResetFailed() {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.failed = make(map[int64]time.Time)
}

// AnyTrackIn reports whether any song of a playlist sits in the given set.
//
// AnyTrackIn 报告一个歌单的任一歌曲是否在给定集合内。
func (ix *onlineIndex) AnyTrackIn(id int64, set map[string]bool) bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	pl := ix.locateLocked(id)
	if pl == nil || !pl.loaded {
		return false
	}
	for _, track := range pl.tracks {
		if set[track.path] {
			return true
		}
	}
	return false
}

// LikedPlaylist returns the liked songs playlist of the account, falling back
// to the first playlist. NetEase keeps the liked list at the top.
//
// LikedPlaylist 返回账号的我喜欢的音乐歌单，缺失时回退到第一个歌单。
// 网易云把红心歌单排在最前。
func (ix *onlineIndex) LikedPlaylist() *idxPlaylist {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for i := range ix.playlists {
		if strings.Contains(ix.playlists[i].name, "喜欢的音乐") {
			snap := ix.playlists[i].snapshot()
			return &snap
		}
	}
	if len(ix.playlists) > 0 {
		snap := ix.playlists[0].snapshot()
		return &snap
	}
	return nil
}

// PlaylistList returns the user playlist folders in account order.
//
// PlaylistList 按账号顺序返回用户的歌单文件夹。
func (ix *onlineIndex) PlaylistList() []idxPlaylist {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	out := make([]idxPlaylist, len(ix.playlists))
	copy(out, ix.playlists)
	return out
}

// missingPlaylistCovers reports whether any account playlist lacks its cover
// address. A list stored before the cover field existed shows blank cards
// until one account refresh fills the missing addresses.
//
// missingPlaylistCovers 报告是否有账号歌单缺封面地址。封面字段出现之前
// 存下的列表卡片留白，一次账号刷新补上缺失的地址。
func (ix *onlineIndex) missingPlaylistCovers() bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, pl := range ix.playlists {
		if pl.cover == "" {
			return true
		}
	}
	return false
}

// RefreshUser fetches the account playlist list from the server and keeps the
// track lists it already holds: the stored files stay on disk and the loaded
// songs stay in memory, so a refresh never turns a browsable playlist back
// into a loading row.
//
// RefreshUser 从服务器取回账号歌单列表，并保留已有的曲目列表：
// 已存文件留在磁盘上，已加载的歌曲留在内存里，
// 刷新不会把可浏览的歌单变回加载中的行。
func (ix *onlineIndex) RefreshUser(client *ncm.Client) error {
	items, err := client.UserPlaylists()
	if err != nil {
		return err
	}
	name, _ := client.Account()
	ix.mu.Lock()
	ix.failed = make(map[int64]time.Time)
	ix.userName = name
	loaded := make(map[int64]idxPlaylist, len(ix.playlists))
	for _, pl := range ix.playlists {
		loaded[pl.id] = pl
	}
	ix.playlists = nil
	ix.byID = make(map[int64]int)
	for _, item := range items {
		entry := idxPlaylist{id: item.ID, name: item.Name, count: item.TrackCount, owned: item.Owned, cover: item.CoverURL}
		if old, ok := loaded[item.ID]; ok {
			entry.tracks = old.tracks
			entry.loaded = old.loaded
			entry.stale = old.stale
			if entry.cover == "" {
				entry.cover = old.cover
			}
			if entry.count == 0 {
				entry.count = old.count
			}
		}
		ix.byID[item.ID] = len(ix.playlists)
		ix.playlists = append(ix.playlists, entry)
	}
	ix.saveUser()
	ix.mu.Unlock()
	return nil
}

// RemovePlaylist drops one playlist from the account list, saves the list and
// deletes the stored song file of the playlist.
//
// RemovePlaylist 从账号列表移除一个歌单，保存列表并删除该歌单的歌曲文件。
func (ix *onlineIndex) RemovePlaylist(id int64) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	pos, ok := ix.byID[id]
	if ok && pos >= 0 && pos < len(ix.playlists) && ix.playlists[pos].id == id {
		ix.playlists = append(ix.playlists[:pos], ix.playlists[pos+1:]...)
		ix.byID = make(map[int64]int, len(ix.playlists))
		for i := range ix.playlists {
			ix.byID[ix.playlists[i].id] = i
		}
		ix.saveUser()
	}
	delete(ix.standalone, id)
	os.Remove(filepath.Join(ix.dir, tracksFileName(id)))
}

// fetchTracks loads the song list of one playlist and stores it.
//
// fetchTracks 取回一个歌单的歌曲列表并保存。
func (ix *onlineIndex) fetchTracks(client *ncm.Client, id int64) (idxPlaylist, error) {
	if id == dailyPlaylistID {
		songs, err := client.DailyRecommend()
		if err != nil {
			return idxPlaylist{}, err
		}
		return ix.storeTracks(id, "每日推荐", "", songs), nil
	}
	item, ids, err := client.PlaylistDetail(id)
	if err != nil {
		return idxPlaylist{}, err
	}
	songs, err := client.SongsOrdered(ids)
	if err != nil {
		return idxPlaylist{}, err
	}
	name := ""
	if pl := ix.Playlist(id); pl != nil {
		name = pl.name
	}
	return ix.storeTracks(id, name, item.CoverURL, songs), nil
}

// storeTracks converts API songs into index tracks and writes the file.
//
// storeTracks 把接口歌曲转成索引曲目并写入文件。
func (ix *onlineIndex) storeTracks(id int64, name, cover string, songs []ncm.SongItem) idxPlaylist {
	pl := idxPlaylist{id: id, name: name, count: len(songs), loaded: true, cover: cover}
	pl.tracks = make([]idxTrack, 0, len(songs))
	ix.mu.Lock()
	for _, song := range songs {
		track := idxTrack{id: song.ID, artists: song.Artists, title: song.Name, album: song.Album, cover: song.CoverURL}
		track.path = placeholderPath(track)
		pl.tracks = append(pl.tracks, track)
	}
	dedupeTrackPaths(pl.tracks)
	for _, track := range pl.tracks {
		ix.pathSongs[track.path] = track
		ix.idSongs[track.id] = track
	}
	if name != "" {
		pl.name = name
	}
	switch {
	case id == dailyPlaylistID:
		ix.standalone[id] = &pl
	case ix.byID[id] >= 0 && ix.byID[id] < len(ix.playlists) && ix.playlists[ix.byID[id]].id == id:
		pos := ix.byID[id]
		pl.name = ix.playlists[pos].name
		if pl.cover == "" {
			pl.cover = ix.playlists[pos].cover
		} else {
			ix.playlists[pos].cover = pl.cover
		}
		if pl.count == 0 {
			pl.count = ix.playlists[pos].count
		}
		ix.playlists[pos].tracks = pl.tracks
		ix.playlists[pos].loaded = true
		ix.playlists[pos].stale = false
		pl = ix.playlists[pos]
	default:
		ix.standalone[id] = &pl
	}
	ix.mu.Unlock()
	ix.saveTracks(tracksFileName(id), &pl)
	return pl
}

// DropTracks removes the cached tracks of one playlist from the memory and
// from the index directory, so a cleared cache leaves nothing behind.
//
// DropTracks 从内存与索引目录删掉一个歌单的曲目缓存，清空后不留残余。
func (ix *onlineIndex) DropTracks(id int64) {
	ix.mu.Lock()
	if pos, ok := ix.byID[id]; ok && pos >= 0 && pos < len(ix.playlists) && ix.playlists[pos].id == id {
		ix.playlists[pos].tracks = nil
		ix.playlists[pos].loaded = false
		ix.playlists[pos].stale = false
	} else {
		delete(ix.standalone, id)
	}
	delete(ix.failed, id)
	ix.mu.Unlock()
	_ = os.Remove(filepath.Join(ix.dir, tracksFileName(id)))
}

// FetchTracks loads a playlist in the background and runs done when it is
// ready. Concurrent callers of the same playlist share one request.
//
// FetchTracks 在后台加载歌单，就绪后执行 done。同一歌单的并发请求共用一次网络调用。
func (ix *onlineIndex) FetchTracks(client *ncm.Client, id int64, done func(idxPlaylist, error)) {
	if pl := ix.Playlist(id); pl != nil && pl.loaded && !pl.stale {
		goSafe("playlist load", func() { done(*pl, nil) })
		return
	}
	ix.mu.Lock()
	if waiters, busy := ix.fetching[id]; busy {
		ix.fetching[id] = append(waiters, done)
		ix.mu.Unlock()
		return
	}
	ix.fetching[id] = []func(idxPlaylist, error){done}
	ix.mu.Unlock()

	goSafe("playlist fetch", func() {
		pl, err := ix.fetchTracks(client, id)
		ix.mu.Lock()
		waiters := ix.fetching[id]
		delete(ix.fetching, id)
		if err != nil {
			ix.failed[id] = time.Now()
		} else {
			delete(ix.failed, id)
		}
		ix.mu.Unlock()
		for _, waiter := range waiters {
			waiter(pl, err)
		}
	})
}
