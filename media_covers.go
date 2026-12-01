package main

import (
	"bytes"
	"image"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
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

// validCoverImage reports whether downloaded cover bytes decode as an image.
// coverExt only sniffs two bytes, so a truncated file still passes it.
//
// validCoverImage 报告下载的封面字节能否解码为图片。coverExt 只看前两个字节，
// 截断的文件也能通过它。
func validCoverImage(data []byte) bool {
	reader := bytes.NewReader(data)
	tooLarge, err := imageTooLarge(reader, coverDecodeMaxPixels)
	if err != nil || tooLarge {
		return false
	}
	if _, err := reader.Seek(0, io.SeekStart); err != nil {
		return false
	}
	_, _, err = image.Decode(reader)
	return err == nil
}

// coverSizeParam narrows a cover request to the 500 pixel square the player
// can display. The image CDN returns a scaled JPEG for it: every cover URL of
// the local index was tested and came back 500x500.
//
// coverSizeParam 把封面请求缩到播放器能显示的 500 像素方形。图片 CDN 为此返回
// 缩放后的 JPEG：本地索引里的封面地址逐个实测，都返回 500×500。
const coverSizeParam = "param=500y500"

// coverRequestURL adds the size parameter to a cover URL that has none yet.
//
// coverRequestURL 给还没有尺寸参数的封面地址加上它。
func coverRequestURL(raw string) string {
	if raw == "" || strings.Contains(raw, "param=") {
		return raw
	}
	if strings.Contains(raw, "?") {
		return raw + "&" + coverSizeParam
	}
	return raw + "?" + coverSizeParam
}

// dropBrokenCover deletes a cover file that no longer decodes. The cache stops
// serving it, so the next cover request fetches a fresh copy instead of
// reading the same broken bytes forever.
//
// dropBrokenCover 删除无法解码的封面文件。缓存不再提供它，下一次封面请求会
// 重新取一张，而不是永远读同一份坏字节。
func dropBrokenCover(coverPath string) {
	os.Remove(coverPath)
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
// next start until all covers sit on disk. A session without network does
// nothing.
//
// cacheDailyCovers 把每日推荐的全部封面存进索引封面目录。它在开机后第一次
// 启动程序时运行，直到全部封面落盘前，下次启动会重试。无网络时不做任何事。
func (a *App) cacheDailyCovers() {
	if a.offlineModeBg.Load() {
		return
	}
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
			a.covers.request(track.songItem(), "", coverPriDaily)
		}
	})
}

// Cover download priorities. The playing song goes first, the upcoming one
// next, playlist prefetches after them, and the daily batch last and only
// while nothing else waits. A stale playing entry drops to the playlist tier
// when the next song asks for its cover, so a burst of switches never leaves
// old songs ahead of the current one.
//
// 封面下载优先级。正在播的歌最优先，其次是即将播的，然后是播放列表预取，
// 每日批量最后且只在没有其他任务时运行。下一首歌请求封面时，过期的正在播
// 条目降到播放列表档，连续切歌不会让旧歌排在当前歌曲之前。
const (
	coverPriPlaying = iota
	coverPriUpcoming
	coverPriPlaylist
	coverPriDaily
)

// coverPrefetchLimit caps how many playlist covers one playlist change queues.
// coverPrefetchScanLimit caps how many playlist paths one run inspects.
//
// coverPrefetchLimit 限制一次播放列表变更排队的封面数量。
// coverPrefetchScanLimit 限制一次预取检查的播放列表路径数量。
const (
	coverPrefetchLimit     = 20
	coverPrefetchScanLimit = 200
)

// coverJob is one queued cover download. A job without a path is a daily or
// browse cover and is never dropped.
//
// coverJob 是一个排队的封面下载。没有路径的任务是每日封面或浏览封面，
// 永不丢弃。
type coverJob struct {
	key  string
	url  string
	path string
	pri  int
	seq  uint64
}

// coverScheduler downloads covers in priority order with two workers for the
// foreground. Daily covers run one at a time and only while nothing else
// waits, so the playing song never queues behind a batch. Jobs whose song
// stopped playing are dropped: a burst of switches leaves no orphan
// downloads behind.
//
// coverScheduler 按优先级用两个工作协程下载前台封面。每日封面一次一张，
// 且只在没有其他任务时运行，正在播放的歌不会排在批量之后。歌曲不再播放的
// 任务会被丢弃，连按切歌不会留下孤儿下载。
// coverFailureCooldown is how long a failed cover download stops new requests
// for the same song. The next play or cursor hover retries after it.
//
// coverFailureCooldown 是一次封面下载失败后，同一首歌的自动请求被停止的时长。
// 冷却到期后由下一次播放或光标停留重试。
const coverFailureCooldown = time.Hour

type coverScheduler struct {
	app *App

	mu       sync.Mutex
	cond     *sync.Cond
	jobs     []coverJob
	inflight map[string]bool
	failed   map[string]time.Time
	seq      uint64
	busy     int
	stopped  bool
}

// newCoverScheduler starts the cover download workers.
//
// newCoverScheduler 启动封面下载工作协程。
func newCoverScheduler(a *App) *coverScheduler {
	s := &coverScheduler{
		app:      a,
		inflight: make(map[string]bool),
		failed:   make(map[string]time.Time),
	}
	s.cond = sync.NewCond(&s.mu)
	coverKeyScheduler = s
	for range 2 {
		goSafe("cover worker", s.loop)
	}
	return s
}

// markFailed records a failed download and drops the failures whose cooldown
// already expired, so the map stays bounded.
//
// markFailed 记录一次失败的下载，同时丢弃冷却已到期的记录，映射不会无限增长。
func (s *coverScheduler) markFailed(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed == nil {
		s.failed = make(map[string]time.Time)
	}
	now := time.Now()
	for failedKey, at := range s.failed {
		if now.Sub(at) >= coverFailureCooldown {
			delete(s.failed, failedKey)
		}
	}
	s.failed[key] = now
}

// coolingDown reports whether a failed download still blocks new requests for
// one cover key. The caller holds the scheduler lock.
//
// coolingDown 报告一次失败的下载是否仍在阻止同一封面键的新请求。
// 调用方持有调度器锁。
func (s *coverScheduler) coolingDown(key string) bool {
	at, ok := s.failed[key]
	return ok && time.Since(at) < coverFailureCooldown
}

// blocked reports whether a recent failure still blocks cover requests for
// one song. The notification waiter uses it to stop waiting early instead of
// waiting out the timeout on a cover that cannot arrive.
//
// blocked 报告最近一次失败是否仍在阻止一首歌的封面请求。通知的等待方用它
// 提前停下，不为不可能到达的封面等满超时。
func (s *coverScheduler) blocked(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.coolingDown(strconv.FormatInt(id, 10))
}

// request queues one cover download unless the file is already cached or a
// download of it is in flight. A repeat request keeps the stronger priority.
// A new playing request demotes the stale playing entries to the playlist
// tier, so the queue always puts the current song first.
//
// request 排队一次封面下载。文件已缓存，或该封面正在下载时跳过。
// 重复请求保留更高优先级。新的正在播请求把过期的正在播条目降到播放列表档，
// 队列始终把当前歌曲排在最前。
func (s *coverScheduler) request(song ncm.SongItem, path string, pri int) {
	if song.CoverURL == "" || s.app.onlineIndex == nil {
		return
	}
	s.enqueueCover(coverJob{key: strconv.FormatInt(song.ID, 10), url: song.CoverURL, path: path, pri: pri})
}

// enqueueCover queues one cover job unless the file is already cached or a
// download of the key is in flight. A repeat request keeps the stronger
// priority. A new playing request demotes the stale playing entries to the
// playlist tier, so the queue always puts the current key first.
//
// enqueueCover 排队一个封面任务。文件已缓存，或该键正在下载时跳过。
// 重复请求保留更高优先级。新的正在播请求把过期的正在播条目降到播放列表档，
// 队列始终把当前键排在最前。
func (s *coverScheduler) enqueueCover(job coverJob) {
	if job.url == "" || cachedCoverFile(job.key) != "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[job.key] {
		return
	}
	if s.coolingDown(job.key) {
		return
	}
	if job.pri == coverPriPlaying {
		demoted := false
		for i := range s.jobs {
			if s.jobs[i].pri == coverPriPlaying && s.jobs[i].key != job.key {
				s.jobs[i].pri = coverPriPlaylist
				demoted = true
			}
		}
		if demoted {
			s.sortLocked()
		}
	}
	for i := range s.jobs {
		if s.jobs[i].key == job.key {
			if job.pri < s.jobs[i].pri {
				s.jobs[i].pri = job.pri
				s.jobs[i].path = job.path
				s.sortLocked()
			}
			return
		}
	}
	s.seq++
	job.seq = s.seq
	s.jobs = append(s.jobs, job)
	s.sortLocked()
	s.cond.Broadcast()
}

// coverKeyScheduler holds the cover download workers for the free function
// that queues browse covers without an App receiver. newCoverScheduler binds
// it at startup.
//
// coverKeyScheduler 保存封面下载工作协程，供无 App 接收者的自由函数排队浏览
// 封面。newCoverScheduler 在启动时绑定它。
var coverKeyScheduler *coverScheduler

// coverKeyURLs remembers the cover address of every cover key a caller
// offered, so a later prefetch may request a cover whose address it never
// saw. Its size is bounded by the keys one session browses.
//
// coverKeyURLs 记住调用方给过的每个封面键的封面地址，预取因此能为没见过地址
// 的封面发请求。其大小以一次会话浏览过的键数为界。
var coverKeyURLs = struct {
	mu   sync.Mutex
	urls map[string]string
}{urls: make(map[string]string)}

// rememberCoverKeyURL stores the cover address of one cover key.
//
// rememberCoverKeyURL 存下封面键的封面地址。
func rememberCoverKeyURL(key, url string) {
	coverKeyURLs.mu.Lock()
	defer coverKeyURLs.mu.Unlock()
	coverKeyURLs.urls[key] = url
}

// coverKeyRememberedURL returns the remembered cover address of one cover
// key, or an empty string when no caller ever offered one.
//
// coverKeyRememberedURL 返回记住的封面键封面地址。没人给过地址时返回空串。
func coverKeyRememberedURL(key string) string {
	coverKeyURLs.mu.Lock()
	defer coverKeyURLs.mu.Unlock()
	return coverKeyURLs.urls[key]
}

// requestCoverByKey queues a cover download for one cover key. It does
// nothing when coverURL is empty. A finished download drops the cached card
// renders of the key and asks for a repaint.
//
// requestCoverByKey 排队下载一个封面键的封面。coverURL 为空时不做任何事。
// 下载完成后丢弃该键的卡片渲染缓存并请求重绘。
func requestCoverByKey(key, coverURL string, pri int) {
	if key == "" || coverURL == "" {
		return
	}
	rememberCoverKeyURL(key, coverURL)
	s := coverKeyScheduler
	if s == nil {
		return
	}
	s.enqueueCover(coverJob{key: key, url: coverURL, pri: pri})
}

// requestCoverByKey forwards one cover request to the free function of the
// same name, so callers holding an App may invoke it as a method.
//
// requestCoverByKey 把一次封面请求转给同名自由函数，持 App 的调用方
// 可按方法调用。
func (a *App) requestCoverByKey(key, coverURL string, pri int) {
	requestCoverByKey(key, coverURL, pri)
}

// splitCoverKey splits one cover key into its kind prefix and its entity id:
// an empty prefix for a song, al for an album, ar for an artist and pl for a
// playlist.
//
// splitCoverKey 把封面键切成类型前缀与实体 id：歌曲为空，专辑 al、
// 歌手 ar、歌单 pl。
func splitCoverKey(key string) (string, int64, bool) {
	prefix := ""
	idPart := key
	if before, after, ok := strings.Cut(key, "_"); ok {
		prefix = before
		idPart = after
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil {
		return "", 0, false
	}
	return prefix, id, true
}

// resolveCoverKeyURL resolves the cover address of one cover key from the
// remembered requests, the song index and the last search results, in that
// order. It returns an empty string when no source knows the key.
//
// resolveCoverKeyURL 按记住的请求、歌曲索引、最近搜索结果的顺序解析封面键的
// 封面地址。没有来源认识该键时返回空串。
func (a *App) resolveCoverKeyURL(key string) string {
	if url := coverKeyRememberedURL(key); url != "" {
		return url
	}
	prefix, id, ok := splitCoverKey(key)
	if !ok {
		return ""
	}
	if prefix == "" && a.onlineIndex != nil {
		if url := a.onlineIndex.CoverURLByID(id); url != "" {
			return url
		}
	}
	if a.mediaPage != nil {
		return a.mediaPage.coverKeySearchURL(key)
	}
	return ""
}

// coverKeySearchURL finds the cover address of one cover key among the result
// groups of the last online search. The main thread owns the search data, so
// only the main thread may call it.
//
// coverKeySearchURL 在最近一次在线搜索的结果分组里找封面键的封面地址。
// 搜索数据由主线程持有，只可从主线程调用。
func (o *Media) coverKeySearchURL(key string) string {
	prefix, id, ok := splitCoverKey(key)
	if !ok {
		return ""
	}
	data := o.searchData
	if data == nil {
		return ""
	}
	switch prefix {
	case "al":
		for _, album := range data.albums {
			if album.ID == id {
				return album.CoverURL
			}
		}
	case "ar":
		for _, artist := range data.artists {
			if artist.ID == id {
				return artist.CoverURL
			}
		}
	case "pl":
		for _, playlist := range data.playlists {
			if playlist.ID == id {
				return playlist.CoverURL
			}
		}
	default:
		for _, song := range data.songs {
			if song.ID == id {
				return song.CoverURL
			}
		}
		for _, song := range data.lyrics {
			if song.ID == id {
				return song.CoverURL
			}
		}
	}
	return ""
}

// sortLocked keeps the queue ordered by priority then request order.
//
// sortLocked 按优先级再按请求顺序排列队列。
func (s *coverScheduler) sortLocked() {
	sort.SliceStable(s.jobs, func(i, j int) bool {
		if s.jobs[i].pri != s.jobs[j].pri {
			return s.jobs[i].pri < s.jobs[j].pri
		}
		return s.jobs[i].seq < s.jobs[j].seq
	})
}

// popLocked takes the next runnable job. A daily job waits until nothing else
// is pending or in flight. Jobs whose song stopped playing are dropped; daily
// and browse jobs carry no path and are kept.
//
// popLocked 取出下一个可运行的任务。每日任务等到没有其他任务排队或在途时
// 才运行。歌曲不再播放的任务被丢弃；每日与浏览任务没有路径，保留。
func (s *coverScheduler) popLocked() (coverJob, bool) {
	for len(s.jobs) > 0 {
		job := s.jobs[0]
		if job.pri == coverPriDaily {
			if s.busy > 0 {
				return coverJob{}, false
			}
			for _, other := range s.jobs {
				if other.pri != coverPriDaily {
					return coverJob{}, false
				}
			}
		}
		s.jobs = s.jobs[1:]
		if job.pri == coverPriDaily || job.path == "" || s.app.coverWanted(job.path) {
			return job, true
		}
	}
	return coverJob{}, false
}

// loop runs one download worker and exits when the scheduler stops.
//
// loop 运行一个下载工作协程，调度器停止时退出。
func (s *coverScheduler) loop() {
	for {
		s.mu.Lock()
		var job coverJob
		var ok bool
		for !s.stopped {
			job, ok = s.popLocked()
			if ok {
				break
			}
			s.cond.Wait()
		}
		if s.stopped {
			s.mu.Unlock()
			return
		}
		if s.inflight == nil {
			s.inflight = make(map[string]bool)
		}
		s.inflight[job.key] = true
		s.busy++
		s.mu.Unlock()
		s.download(job)
		s.mu.Lock()
		delete(s.inflight, job.key)
		s.busy--
		s.mu.Unlock()
		s.cond.Broadcast()
	}
}

// stop asks the download workers to exit and wakes them. A download already in
// flight finishes first.
//
// stop 让下载 worker 退出并唤醒它们。已在途的下载先跑完。
func (s *coverScheduler) stop() {
	s.mu.Lock()
	s.stopped = true
	s.cond.Broadcast()
	s.mu.Unlock()
}

// download fetches one cover into the index cover directory and repaints the
// player when the song is the one playing. A browse cover drops the cached
// card renders of its key and asks for a repaint when it lands. A file that
// already sits in the cache ends the job without a request, so a job queued
// before another worker finished never fetches or overwrites it. The bytes
// are decoded before they are published and the write lands through a
// temporary file, so a truncated download never reaches the final path.
//
// download 把一张封面取进索引封面目录，歌曲正在播放时重绘播放器。
// 浏览封面落地时丢弃该键的卡片渲染缓存并请求重绘。缓存里已有该文件时直接
// 结束任务，不发请求，排在别的工作协程之后的任务不会重复取图或覆盖它。
// 字节先解码再发布，写入经临时文件完成，截断的下载不会到达最终路径。
func (s *coverScheduler) download(job coverJob) {
	if cachedCoverFile(job.key) != "" {
		return
	}
	data := ncm.FetchBytes(coverRequestURL(job.url))
	ext := coverExt(data)
	if ext == "" || !validCoverImage(data) {
		s.markFailed(job.key)
		return
	}
	coverDir := filepath.Join(onlineIndexDir(), indexCoverDir)
	if err := os.MkdirAll(coverDir, 0755); err != nil {
		return
	}
	final := filepath.Join(coverDir, job.key+ext)
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return
	}
	s.app.trimCovers()
	if job.path != "" {
		s.app.enqueueAction(func() {
			s.app.updateCover(job.path)
		})
		return
	}
	s.app.dropCoverCardCache(job.key)
	s.app.requestRedraw()
}

// coverState is the playback snapshot that cover workers read when they
// decide whether a queued job still matters. The main thread publishes it, so
// the workers never touch fields the main thread writes.
//
// coverState 是封面工作协程判断任务是否还有用时读取的播放快照。
// 主线程发布它，工作协程不再读取主线程写入的字段。
type coverState struct {
	playing  string
	next     string
	playlist map[string]bool
}

// publishCoverPlaylist stores the playlist half of the snapshot. The caller
// has just written App.Playlist, so the map only copies what the caller owns.
// The playing and next halves carry over from the previous snapshot.
//
// publishCoverPlaylist 存储快照的播放列表部分。调用方刚写完 App.Playlist，
// 映射只复制调用方持有的内容。正在播与下一首两部分沿用上一份快照。
func (a *App) publishCoverPlaylist() {
	set := make(map[string]bool, len(a.Playlist))
	for _, path := range a.Playlist {
		set[path] = true
	}
	state := &coverState{playlist: set}
	if prev := a.coverState.Load(); prev != nil {
		state.playing = prev.playing
		state.next = prev.next
	}
	a.coverState.Store(state)
}

// publishCoverPlayback stores the playing and next half of the snapshot. The
// main thread is the only caller, so reading App.player is safe here.
//
// publishCoverPlayback 存储快照的正在播与下一首两部分。只有主线程调用它，
// 这里读 App.player 是安全的。
func (a *App) publishCoverPlayback() {
	state := &coverState{playing: a.playingSongPath()}
	if a.player != nil && a.player.queue != nil {
		state.next = a.player.queue.nextPath()
	}
	if prev := a.coverState.Load(); prev != nil {
		state.playlist = prev.playlist
	}
	a.coverState.Store(state)
}

// coverWanted reports whether a queued cover still matters: its song plays,
// plays next or sits in the current playlist. The answer comes from the
// published snapshot, so the worker never reads a field the main thread
// writes. Songs enter the playlist before they start, so the check never
// races the song switch. Anything outside the playlist is an orphan of
// browsing and is dropped.
//
// coverWanted 报告排队的封面是否还需要：其歌曲正在播放、即将播放，或在当前
// 播放列表内。答案取自已发布的快照，工作协程不读主线程写入的字段。歌曲先入
// 播放列表才开播，校验不会与切歌赛跑。播放列表外的任务是浏览留下的孤儿，
// 直接丢弃。
func (a *App) coverWanted(path string) bool {
	if path == "" {
		return false
	}
	state := a.coverState.Load()
	if state == nil {
		return false
	}
	if path == state.playing || path == state.next {
		return true
	}
	return state.playlist[path]
}

// prefetchPlaylistCovers queues the covers of the first uncached online songs
// of the current playlist at playlist priority. Local paths and cached covers
// are skipped, and both the scan and the queue are capped, so a large playlist
// never floods the queue.
//
// prefetchPlaylistCovers 按播放列表档排队当前播放列表中前若干首未缓存的在线
// 歌曲的封面。跳过本地路径与已缓存的封面，扫描与排队都有上限，
// 大播放列表不会撑满队列。无网络时不做任何事。
func (a *App) prefetchPlaylistCovers() {
	if a.offlineMode || a.onlineIndex == nil || a.covers == nil {
		return
	}
	queued := 0
	for i, path := range a.Playlist {
		if queued >= coverPrefetchLimit || i >= coverPrefetchScanLimit {
			return
		}
		song, ok := a.onlineSongFor(path)
		if !ok {
			continue
		}
		if _, cached := a.onlineIndex.CoverPath(song.ID); cached {
			continue
		}
		a.covers.request(song, path, coverPriPlaylist)
		queued++
	}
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

// coverTrimInterval is the minimum gap between two cover cache trims, so a
// burst of downloads does not scan the directory once per file.
//
// coverTrimInterval 是两次封面缓存清理之间的最小间隔，一连串下载不会每张都
// 扫描一次目录。
const coverTrimInterval = 30 * time.Second

// touchPlayingCover refreshes the modification time of the cover of the song
// that is playing, so the least recently used trim keeps it while the player
// page is not the visible page.
//
// touchPlayingCover 刷新正在播放歌曲封面的修改时间，播放页不是当前页时，
// 最久未使用的清理也保留它。
func (a *App) touchPlayingCover() {
	if a.onlineIndex == nil {
		return
	}
	state := a.coverState.Load()
	if state == nil || state.playing == "" {
		return
	}
	song, ok := a.onlineSongFor(state.playing)
	if !ok {
		return
	}
	path, ok := a.onlineIndex.CoverPath(song.ID)
	if !ok {
		return
	}
	now := time.Now()
	os.Chtimes(path, now, now)
}

// trimCovers applies the configured cover cache limit to the cover directory.
// It refreshes the playing cover first and runs at most once every
// coverTrimInterval.
//
// trimCovers 按配置的封面缓存上限清理封面目录。它先刷新正在播放的封面，
// 并且每 coverTrimInterval 最多运行一次。
func (a *App) trimCovers() {
	if a.onlineIndex == nil {
		return
	}
	a.touchPlayingCover()
	now := time.Now().UnixNano()
	last := a.coverTrimAt.Load()
	if last != 0 && now-last < int64(coverTrimInterval) {
		return
	}
	if !a.coverTrimAt.CompareAndSwap(last, now) {
		return
	}
	trimCoverCache(filepath.Join(a.onlineIndex.dir, indexCoverDir), GlobalConfig.Online.CoverCacheMB)
}

// startupCacheMaintenance trims the cover cache and drops the index files of
// playlists that no longer belong to the account. It also decodes the default
// cover once, so the first draw never pays for that decode. It runs once at
// startup.
//
// startupCacheMaintenance 清理封面缓存，删除不再属于账号的歌单索引文件，
// 并解码一次默认封面，首帧绘制不再付出这次解码。启动时运行一次。
func (a *App) startupCacheMaintenance() {
	a.onlineIndex.CleanupOrphans()
	a.trimCovers()
	decodedDefaultCover()
}
