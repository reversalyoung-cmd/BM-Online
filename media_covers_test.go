package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bm-online/ncm"
)

// writeCoverFixture creates a cover file with the given size and an
// artificially old modification time.
//
// writeCoverFixture 创建给定大小和指定旧修改时间的封面文件。
func writeCoverFixture(t *testing.T, dir, name string, size int, age time.Duration) {
	t.Helper()
	data := make([]byte, size)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(dir, name), when, when); err != nil {
		t.Fatal(err)
	}
}

// TestTrimCoverCacheEvictsOldest checks that the trim keeps the newest covers
// inside the size limit and deletes the least recently used ones first.
//
// TestTrimCoverCacheEvictsOldest 检查清理在大小上限内保留最新的封面，
// 并最先删除最久未使用的封面。
func TestTrimCoverCacheEvictsOldest(t *testing.T) {
	dir := t.TempDir()
	writeCoverFixture(t, dir, "old.jpg", 400*1024, 3*time.Hour)
	writeCoverFixture(t, dir, "mid.jpg", 400*1024, 2*time.Hour)
	writeCoverFixture(t, dir, "new.jpg", 400*1024, 1*time.Hour)

	trimCoverCache(dir, 1)

	if _, err := os.Stat(filepath.Join(dir, "old.jpg")); !os.IsNotExist(err) {
		t.Error("oldest cover survived the trim")
	}
	if _, err := os.Stat(filepath.Join(dir, "mid.jpg")); err != nil {
		t.Error("middle cover was deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "new.jpg")); err != nil {
		t.Error("newest cover was deleted")
	}
}

// TestTrimCoverCacheDisabled checks that a non-positive limit deletes nothing.
//
// TestTrimCoverCacheDisabled 检查非正数上限不删除任何文件。
func TestTrimCoverCacheDisabled(t *testing.T) {
	dir := t.TempDir()
	writeCoverFixture(t, dir, "keep.jpg", 400*1024, time.Hour)
	trimCoverCache(dir, 0)
	if _, err := os.Stat(filepath.Join(dir, "keep.jpg")); err != nil {
		t.Error("disabled trim deleted a cover")
	}
}

// TestCleanupOrphans checks that index files of playlists outside the account
// structure are deleted while the account, daily and radar files survive.
//
// TestCleanupOrphans 检查账号结构之外的歌单索引文件被删除，
// 账号、每日推荐与雷达的文件保留。
func TestCleanupOrphans(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	GlobalConfig.Online.RadarPlaylistID = 42
	defer func() { GlobalConfig = old }()

	ix := &onlineIndex{
		dir:        t.TempDir(),
		playlists:  []idxPlaylist{{id: 1001}, {id: 1002}},
		standalone: map[int64]*idxPlaylist{7: {}},
	}
	for _, name := range []string{"p_1001.txt", "p_1002.txt", "p_7.txt", "p_42.txt", "p_9999.txt", "user.txt", "daily.txt", "boot_id"} {
		if err := os.WriteFile(filepath.Join(ix.dir, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(ix.dir, "cover"), 0755); err != nil {
		t.Fatal(err)
	}

	ix.CleanupOrphans()

	if _, err := os.Stat(filepath.Join(ix.dir, "p_9999.txt")); !os.IsNotExist(err) {
		t.Error("orphan playlist file survived the cleanup")
	}
	for _, name := range []string{"p_1001.txt", "p_1002.txt", "p_7.txt", "p_42.txt", "user.txt", "daily.txt", "boot_id"} {
		if _, err := os.Stat(filepath.Join(ix.dir, name)); err != nil {
			t.Errorf("kept file %s was deleted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(ix.dir, "cover")); err != nil {
		t.Error("cover directory was deleted")
	}
}

// TestCleanupOrphansSkipsWithoutAccount checks that no account list means no
// deletion at all.
//
// TestCleanupOrphansSkipsWithoutAccount 检查没有账号列表时不做任何删除。
func TestCleanupOrphansSkipsWithoutAccount(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	ix := &onlineIndex{dir: t.TempDir(), standalone: map[int64]*idxPlaylist{}}
	if err := os.WriteFile(filepath.Join(ix.dir, "p_9999.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	ix.CleanupOrphans()

	if _, err := os.Stat(filepath.Join(ix.dir, "p_9999.txt")); err != nil {
		t.Error("cleanup ran without an account list")
	}
}

// coverTestApp builds an app whose cover cache lives in a temporary directory.
//
// coverTestApp 构建一个封面缓存位于临时目录的应用。
func coverTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := GlobalConfig
	GlobalConfig = &Config{}
	t.Cleanup(func() { GlobalConfig = old })
	return &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
}

// coverDirOf creates and returns the cover directory of an app.
//
// coverDirOf 创建并返回应用的封面目录。
func coverDirOf(t *testing.T, app *App) string {
	t.Helper()
	dir := filepath.Join(app.onlineIndex.dir, indexCoverDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// jpegBytes encodes a small black image as JPEG bytes.
//
// jpegBytes 把一张小的黑色图片编码为 JPEG 字节。
func jpegBytes(t *testing.T) []byte {
	t.Helper()
	return jpegBytesColor(t, color.RGBA{})
}

// jpegBytesColor encodes a solid image of one color as JPEG bytes.
//
// jpegBytesColor 把纯色图片编码为 JPEG 字节。
func jpegBytesColor(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// coverServer serves one payload and counts the requests it received.
//
// coverServer 提供一份固定内容，并统计收到的请求数。
func coverServer(t *testing.T, payload []byte, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(payload)
	}))
}

// newTestScheduler builds a scheduler without workers, so tests drive one job
// at a time.
//
// newTestScheduler 构建不带工作协程的调度器，测试逐个驱动任务。
func newTestScheduler(app *App) *coverScheduler {
	s := &coverScheduler{app: app, inflight: make(map[int64]bool)}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// TestCoverRequestSkipsInFlight checks that a cover being downloaded is not
// queued a second time.
//
// TestCoverRequestSkipsInFlight 检查正在下载的封面不会被排第二次队。
func TestCoverRequestSkipsInFlight(t *testing.T) {
	app := coverTestApp(t)
	s := newTestScheduler(app)
	song := ncm.SongItem{ID: 7, CoverURL: "http://127.0.0.1:1/7.jpg"}

	s.inflight[7] = true
	s.request(song, "ph-7", coverPriPlaying)
	s.mu.Lock()
	queued := len(s.jobs)
	s.mu.Unlock()
	if queued != 0 {
		t.Fatalf("queued %d jobs while the cover was in flight, want 0", queued)
	}

	delete(s.inflight, 7)
	s.request(song, "ph-7", coverPriPlaying)
	s.mu.Lock()
	queued = len(s.jobs)
	s.mu.Unlock()
	if queued != 1 {
		t.Fatalf("queued %d jobs, want 1", queued)
	}
}

// TestCoverDownloadSkipsExistingFile checks that a job which queued before
// another worker finished neither requests nor overwrites the stored cover.
//
// TestCoverDownloadSkipsExistingFile 检查排在别的工作协程之后的任务既不发请求，
// 也不覆盖已存的封面。
func TestCoverDownloadSkipsExistingFile(t *testing.T) {
	app := coverTestApp(t)
	dir := coverDirOf(t, app)
	final := filepath.Join(dir, "7.jpg")
	if err := os.WriteFile(final, []byte("stored"), 0644); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	srv := coverServer(t, jpegBytes(t), &hits)
	defer srv.Close()

	s := newTestScheduler(app)
	s.download(coverJob{song: ncm.SongItem{ID: 7, CoverURL: srv.URL}})

	if got := hits.Load(); got != 0 {
		t.Fatalf("server got %d requests, want 0", got)
	}
	data, err := os.ReadFile(final)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "stored" {
		t.Fatal("the stored cover was overwritten")
	}
}

// TestCoverDownloadWritesValidatedFile checks that a fresh download lands as
// the final file with no temporary file left behind.
//
// TestCoverDownloadWritesValidatedFile 检查新下载的封面写成最终文件，
// 且不留下临时文件。
func TestCoverDownloadWritesValidatedFile(t *testing.T) {
	app := coverTestApp(t)
	dir := coverDirOf(t, app)
	payload := jpegBytes(t)

	var hits atomic.Int32
	srv := coverServer(t, payload, &hits)
	defer srv.Close()

	s := newTestScheduler(app)
	s.download(coverJob{song: ncm.SongItem{ID: 9, CoverURL: srv.URL}})

	final := filepath.Join(dir, "9.jpg")
	data, err := os.ReadFile(final)
	if err != nil {
		t.Fatalf("cover not written: %v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatal("written cover differs from the served bytes")
	}
	if _, err := os.Stat(final + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("a temporary file was left behind")
	}
}

// TestCoverDownloadDropsTruncatedBytes checks that a truncated download never
// reaches the cache, because it still passes the two-byte format sniff.
//
// TestCoverDownloadDropsTruncatedBytes 检查截断的下载不进缓存，
// 它能通过只看两个字节的格式探测。
func TestCoverDownloadDropsTruncatedBytes(t *testing.T) {
	payload := jpegBytes(t)
	truncated := payload[:20]
	if validCoverImage(truncated) {
		t.Fatal("the truncated fixture decodes, the test cannot proceed")
	}

	app := coverTestApp(t)
	dir := coverDirOf(t, app)
	var hits atomic.Int32
	srv := coverServer(t, truncated, &hits)
	defer srv.Close()

	s := newTestScheduler(app)
	s.download(coverJob{song: ncm.SongItem{ID: 11, CoverURL: srv.URL}})

	if _, err := os.Stat(filepath.Join(dir, "11.jpg")); !os.IsNotExist(err) {
		t.Fatal("the truncated cover was written to the cache")
	}
	if _, err := os.Stat(filepath.Join(dir, "11.jpg.tmp")); !os.IsNotExist(err) {
		t.Fatal("the truncated cover left a temporary file")
	}
}

// TestLoadCoverImageDropsBrokenFile checks that a cached cover which no longer
// decodes is deleted and not remembered as the rendered cover.
//
// TestLoadCoverImageDropsBrokenFile 检查无法解码的缓存封面会被删除，
// 且不被记为已渲染的封面。
func TestLoadCoverImageDropsBrokenFile(t *testing.T) {
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	dir := t.TempDir()
	path := filepath.Join(dir, "broken.jpg")
	if err := os.WriteFile(path, []byte("not an image"), 0644); err != nil {
		t.Fatal(err)
	}

	oldHook := onlineCoverFileFor
	onlineCoverFileFor = func(string) string { return path }
	defer func() { onlineCoverFileFor = oldHook }()

	page := &PlayerPage{flacPath: "placeholder-path"}
	img, coverPath := coverImageFor(page.flacPath)
	if img != nil {
		t.Fatal("the broken cover produced an image")
	}
	if coverPath != "" {
		t.Fatal("the broken cover was remembered as the rendered cover")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the broken cover file survived")
	}
}

// TestCoverRequestDemotesStalePlaying checks that a new playing request moves
// the previous playing entry behind the upcoming ones.
//
// TestCoverRequestDemotesStalePlaying 检查新的正在播请求把上一个正在播条目
// 移到即将播条目之后。
func TestCoverRequestDemotesStalePlaying(t *testing.T) {
	app := coverTestApp(t)
	app.Playlist = []string{"old", "next"}
	app.publishCoverPlaylist()
	s := newTestScheduler(app)

	s.request(ncm.SongItem{ID: 1, CoverURL: "u"}, "old", coverPriPlaying)
	s.request(ncm.SongItem{ID: 2, CoverURL: "u"}, "next", coverPriPlaying)

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) != 2 {
		t.Fatalf("queue holds %d jobs, want 2", len(s.jobs))
	}
	first, ok := s.popLocked()
	if !ok || first.song.ID != 2 {
		t.Fatalf("first job song %d, want 2", first.song.ID)
	}
	second, ok := s.popLocked()
	if !ok || second.song.ID != 1 {
		t.Fatalf("second job song %d, want 1", second.song.ID)
	}
	if second.pri != coverPriPlaylist {
		t.Fatalf("stale job tier %d, want the playlist tier", second.pri)
	}
}

// TestCoverPriorityTiers checks the tier order: playing, upcoming, playlist
// and daily.
//
// TestCoverPriorityTiers 检查档位顺序：正在播、即将播、播放列表、每日。
func TestCoverPriorityTiers(t *testing.T) {
	app := coverTestApp(t)
	app.Playlist = []string{"a", "b", "c"}
	app.publishCoverPlaylist()
	s := newTestScheduler(app)

	s.request(ncm.SongItem{ID: 4, CoverURL: "u"}, "", coverPriDaily)
	s.request(ncm.SongItem{ID: 3, CoverURL: "u"}, "c", coverPriPlaylist)
	s.request(ncm.SongItem{ID: 2, CoverURL: "u"}, "b", coverPriUpcoming)
	s.request(ncm.SongItem{ID: 1, CoverURL: "u"}, "a", coverPriPlaying)

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, want := range []int64{1, 2, 3, 4} {
		job, ok := s.popLocked()
		if !ok || job.song.ID != want {
			t.Fatalf("next job %v, want song %d", job, want)
		}
	}
}

// TestPrefetchPlaylistCovers checks that a playlist change queues only the
// uncached online songs, up to the cap, at playlist priority.
//
// TestPrefetchPlaylistCovers 检查播放列表变更只排队未缓存的在线歌曲，
// 数量不超过上限，档位是播放列表档。
func TestPrefetchPlaylistCovers(t *testing.T) {
	app := coverTestApp(t)
	app.covers = newTestScheduler(app)

	paths := make([]string, 0, 26)
	for i := range 25 {
		track := app.onlineIndex.Register(idxTrack{
			id:    int64(i + 1),
			title: "t",
			cover: "http://127.0.0.1:1/c.jpg",
		})
		paths = append(paths, track.path)
	}
	paths = append(paths, "/local/song.mp3")

	dir := coverDirOf(t, app)
	if err := os.WriteFile(filepath.Join(dir, "3.jpg"), []byte("cached"), 0644); err != nil {
		t.Fatal(err)
	}

	app.setPlaylist(paths)

	app.covers.mu.Lock()
	defer app.covers.mu.Unlock()
	if len(app.covers.jobs) != coverPrefetchLimit {
		t.Fatalf("queued %d jobs, want %d", len(app.covers.jobs), coverPrefetchLimit)
	}
	for _, job := range app.covers.jobs {
		if job.pri != coverPriPlaylist {
			t.Fatalf("job %d tier %d, want the playlist tier", job.song.ID, job.pri)
		}
		if job.song.ID == 3 {
			t.Fatal("a cached cover was queued")
		}
	}
}

// TestCoverWantedReadsSnapshot checks that the wanted answer comes from the
// published snapshot, so a worker never reads a field the main thread writes.
//
// TestCoverWantedReadsSnapshot 检查是否需要的答案取自已发布的快照，
// 工作协程不读主线程写入的字段。
func TestCoverWantedReadsSnapshot(t *testing.T) {
	app := &App{currentSongPath: "playing", Playlist: []string{"playing", "listed"}}
	app.publishCoverPlaylist()

	if !app.coverWanted("playing") || !app.coverWanted("listed") {
		t.Fatal("the snapshot misses the playing or the listed song")
	}
	app.currentSongPath = "other"
	app.Playlist = []string{"other"}
	if !app.coverWanted("listed") {
		t.Fatal("the answer followed an unpublished playlist")
	}
	if app.coverWanted("other") {
		t.Fatal("the answer followed an unpublished current song")
	}
}

// TestUpdateCoverFollowsSeamlessHandoff checks that a cover arriving right
// after a queue handoff still repaints, because the comparison uses the song
// the audio chain plays.
//
// TestUpdateCoverFollowsSeamlessHandoff 检查无缝换源后到达的封面仍会重绘，
// 因为比对用的是音频链正在播放的歌曲。
func TestUpdateCoverFollowsSeamlessHandoff(t *testing.T) {
	quietStdout(t)
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	app := &App{currentSongPath: "old"}
	page := &PlayerPage{app: app}
	app.pages = []Page{page}
	app.currentPageIndex = 0
	app.player = &audioPlayer{queue: &gaplessQueue{currentPath: "new"}}

	page.coverCacheValid = true
	app.updateCover("new")
	if page.coverCacheValid {
		t.Fatal("the cover cache survived the handoff")
	}

	page.coverCacheValid = true
	app.updateCover("old")
	if !page.coverCacheValid {
		t.Fatal("a cover for the previous song dropped the cache")
	}
}

// TestTrimCoversKeepsPlayingAndThrottles checks that the trim refreshes the
// cover of the playing song first and runs at most once per interval.
//
// TestTrimCoversKeepsPlayingAndThrottles 检查清理先刷新正在播放歌曲的封面，
// 并且每个间隔最多运行一次。
func TestTrimCoversKeepsPlayingAndThrottles(t *testing.T) {
	app := coverTestApp(t)
	GlobalConfig.Online.CoverCacheMB = 2
	dir := coverDirOf(t, app)

	track := app.onlineIndex.Register(idxTrack{id: 1, cover: "http://127.0.0.1:1/1.jpg"})
	writeCoverFixture(t, dir, "1.jpg", 1024*1024, time.Hour)
	writeCoverFixture(t, dir, "2.jpg", 1536*1024, 2*time.Hour)
	app.currentSongPath = track.path
	app.publishCoverPlaylist()

	app.trimCovers()
	if _, err := os.Stat(filepath.Join(dir, "1.jpg")); err != nil {
		t.Fatal("the cover of the playing song was trimmed")
	}
	if _, err := os.Stat(filepath.Join(dir, "2.jpg")); !os.IsNotExist(err) {
		t.Fatal("the least recently used cover survived")
	}

	writeCoverFixture(t, dir, "3.jpg", 1536*1024, 3*time.Hour)
	app.trimCovers()
	if _, err := os.Stat(filepath.Join(dir, "3.jpg")); err != nil {
		t.Fatal("the trim ran twice inside one interval")
	}

	app.coverTrimAt.Store(time.Now().Add(-time.Hour).UnixNano())
	app.trimCovers()
	if _, err := os.Stat(filepath.Join(dir, "3.jpg")); !os.IsNotExist(err) {
		t.Fatal("the trim did not run after the interval")
	}
}

// TestCoverRequestStopsAfterFailure checks that a failed download blocks new
// requests for one cooldown and allows them again after it.
//
// TestCoverRequestStopsAfterFailure 检查一次失败的下载在冷却期内阻止新请求，
// 冷却到期后重新允许。
func TestCoverRequestStopsAfterFailure(t *testing.T) {
	app := coverTestApp(t)
	s := newTestScheduler(app)
	song := ncm.SongItem{ID: 7, CoverURL: "http://127.0.0.1:1/7.jpg"}

	s.markFailed(7)
	s.request(song, "ph-7", coverPriPlaying)
	s.mu.Lock()
	queued := len(s.jobs)
	s.mu.Unlock()
	if queued != 0 {
		t.Fatalf("queued %d jobs during the cooldown, want 0", queued)
	}

	s.mu.Lock()
	s.failed[7] = time.Now().Add(-coverFailureCooldown - time.Second)
	s.mu.Unlock()
	s.request(song, "ph-7", coverPriPlaying)
	s.mu.Lock()
	queued = len(s.jobs)
	s.mu.Unlock()
	if queued != 1 {
		t.Fatalf("queued %d jobs after the cooldown, want 1", queued)
	}
}

// TestCoverDownloadRecordsFailure checks that bytes the cache cannot use are
// remembered, so the next request for the song stays quiet.
//
// TestCoverDownloadRecordsFailure 检查缓存用不了的字节会被记住，
// 同一首歌的下一次请求保持安静。
func TestCoverDownloadRecordsFailure(t *testing.T) {
	app := coverTestApp(t)
	coverDirOf(t, app)
	var hits atomic.Int32
	srv := coverServer(t, []byte("not an image"), &hits)
	defer srv.Close()

	s := newTestScheduler(app)
	song := ncm.SongItem{ID: 11, CoverURL: srv.URL}
	s.download(coverJob{song: song})

	s.request(song, "ph-11", coverPriPlaying)
	s.mu.Lock()
	queued := len(s.jobs)
	s.mu.Unlock()
	if queued != 0 {
		t.Fatalf("queued %d jobs after a failed download, want 0", queued)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("server got %d requests, want 1", got)
	}
}

// TestCoverRequestURLAddsSize checks the size parameter handling of a cover
// address.
//
// TestCoverRequestURLAddsSize 检查封面地址的尺寸参数处理。
func TestCoverRequestURLAddsSize(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://p.music.126.net/a/1.jpg", "http://p.music.126.net/a/1.jpg?param=500y500"},
		{"http://p.music.126.net/a/1.jpg?x=1", "http://p.music.126.net/a/1.jpg?x=1&param=500y500"},
		{"http://p.music.126.net/a/1.jpg?param=300y300", "http://p.music.126.net/a/1.jpg?param=300y300"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := coverRequestURL(tc.in); got != tc.want {
			t.Errorf("coverRequestURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestFolderCoverStaysStablePerDirectory checks that two songs of one directory
// get the same folder cover instead of a fresh random pick each time.
//
// TestFolderCoverStaysStablePerDirectory 检查同一目录的两首歌得到同一张文件夹
// 封面，而不是每次重新随机选。
func TestFolderCoverStaysStablePerDirectory(t *testing.T) {
	dir := t.TempDir()
	cover := filepath.Join(dir, "cover.jpg")
	front := filepath.Join(dir, "front.jpg")

	first := folderCoverFor(dir, []string{cover, front})
	for range 5 {
		again := folderCoverFor(dir, []string{cover, front})
		if again != first {
			t.Fatalf("folder cover %q, want the remembered %q", again, first)
		}
	}

	stale := folderCoverFor(dir, []string{cover})
	if stale != cover {
		t.Fatalf("folder cover %q, want the only remaining candidate", stale)
	}
}

// TestAlbumArtCacheRoundTrip checks that an encoded album art is remembered by
// path and that the oldest entry leaves when the cache is full.
//
// TestAlbumArtCacheRoundTrip 检查已编码封面按路径记住，缓存满时最旧的一条离开。
func TestAlbumArtCacheRoundTrip(t *testing.T) {
	albumArtMu.Lock()
	albumArtOrder = nil
	albumArtCache = make(map[string]string, albumArtCacheLimit)
	albumArtMu.Unlock()

	rememberAlbumArt("a", "art-a")
	if art, ok := cachedAlbumArt("a"); !ok || art != "art-a" {
		t.Fatalf("cached art %q %v, want art-a", art, ok)
	}
	for i := range albumArtCacheLimit {
		rememberAlbumArt(string(rune('b'+i)), "art")
	}
	if _, ok := cachedAlbumArt("a"); ok {
		t.Fatal("the oldest album art entry survived a full cache")
	}
	if _, ok := cachedAlbumArt(string(rune('b' + albumArtCacheLimit - 1))); !ok {
		t.Fatal("the newest album art entry is missing")
	}
}

// TestImageTooLarge checks the pixel limit read from an image header.
//
// TestImageTooLarge 检查从图片文件头读取的像素上限。
func TestImageTooLarge(t *testing.T) {
	data := jpegBytes(t)

	tooLarge, err := imageTooLarge(bytes.NewReader(data), 10)
	if err != nil {
		t.Fatal(err)
	}
	if !tooLarge {
		t.Fatal("a 64 pixel image passed a 10 pixel limit")
	}

	tooLarge, err = imageTooLarge(bytes.NewReader(data), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if tooLarge {
		t.Fatal("a 64 pixel image failed a 1000 pixel limit")
	}

	if _, err := imageTooLarge(bytes.NewReader([]byte("junk")), 1000); err == nil {
		t.Fatal("a broken header reported no error")
	}
}

// TestLoadImageFileLoadsSmallImage checks that a normal cover still decodes
// after the header check rewound the reader.
//
// TestLoadImageFileLoadsSmallImage 检查文件头检查回卷读取器后，普通封面仍能解码。
func TestLoadImageFileLoadsSmallImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.jpg")
	if err := os.WriteFile(path, jpegBytes(t), 0644); err != nil {
		t.Fatal(err)
	}
	img, err := loadImageFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds().Dx(); got != 8 {
		t.Fatalf("loaded width %d, want 8", got)
	}
}

// TestGetCoverDataPreparesInBackground checks that the first draw of a song
// returns the fallback and that the cover arrives through the background job,
// so no decode runs on the caller.
//
// TestGetCoverDataPreparesInBackground 检查一首歌的首次绘制返回兜底图，
// 封面经后台任务到达，调用方不做解码。
func TestGetCoverDataPreparesInBackground(t *testing.T) {
	old := GlobalConfig
	GlobalConfig = &Config{}
	defer func() { GlobalConfig = old }()

	dir := t.TempDir()
	coverPath := filepath.Join(dir, "cover.jpg")
	if err := os.WriteFile(coverPath, jpegBytesColor(t, color.RGBA{R: 255, G: 160, A: 255}), 0644); err != nil {
		t.Fatal(err)
	}

	oldHook := onlineCoverFileFor
	onlineCoverFileFor = func(string) string { return coverPath }
	defer func() { onlineCoverFileFor = oldHook }()

	app := &App{actionQueue: make(chan func(), 4)}
	page := &PlayerPage{app: app, flacPath: "placeholder-path"}

	img, _, _, _, fromCover := page.getCoverData()
	if img != nil {
		t.Fatal("the first draw decoded the cover on the caller")
	}
	if fromCover {
		t.Fatal("the fallback claimed a cover color")
	}

	select {
	case fn := <-app.actionQueue:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the cover job never finished")
	}

	img, _, _, _, fromCover = page.getCoverData()
	if img == nil {
		t.Fatal("the prepared cover is missing")
	}
	if !fromCover {
		t.Fatal("the prepared color did not come from the cover")
	}
}
