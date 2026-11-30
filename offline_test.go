package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bm-online/ncm"
)

// TestProbeReachabilitySplitsAnswers checks that the probe separates an
// answered root from a transport failure and that the first root decides the
// session verdict while the others only widen the diagnosis.
//
// TestProbeReachabilitySplitsAnswers 检查探测把应答的根路径与传输失败分开，
// 第一个根路径决定会话判定，其余根路径只拓宽故障定位。
func TestProbeReachabilitySplitsAnswers(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	downURL := down.URL
	down.Close()

	first, anyAnswer := probeReachability([]string{up.URL, down.URL}, time.Second)
	if !first || !anyAnswer {
		t.Fatalf("first %v any %v, want both true with the first root answering", first, anyAnswer)
	}
	first, anyAnswer = probeReachability([]string{down.URL, up.URL}, time.Second)
	if first || !anyAnswer {
		t.Fatalf("first %v any %v, want only the other root answering", first, anyAnswer)
	}
	first, anyAnswer = probeReachability([]string{down.URL, downURL}, time.Second)
	if first || anyAnswer {
		t.Fatalf("first %v any %v, want both false with every root down", first, anyAnswer)
	}
}

// TestOfflineRootOpensMusicDirectory 检查无网络时根层直接是音乐目录，
// 只有本地条目；有网络时根层仍是在线树。
func TestOfflineRootOpensMusicDirectory(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mp3"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), LibraryPath: dir, offlineMode: true}
	media := NewMedia(app)
	media.Init()

	if len(media.levels) != 1 {
		t.Fatalf("offline root holds %d levels, want 1", len(media.levels))
	}
	root := media.levels[0]
	if root.dirPath != dir {
		t.Fatalf("root dir %q, want %q", root.dirPath, dir)
	}
	if len(root.entries) != 1 || root.entries[0].kind != mediaEntryLocalFile {
		t.Fatalf("root entries %+v, want the music file only", root.entries)
	}
	for _, entry := range root.entries {
		if entry.kind == mediaEntryAccount || entry.kind == mediaEntryPlaylist || entry.kind == mediaEntryFolder {
			t.Fatalf("offline root holds an online entry %q", entry.name)
		}
	}

	app.offlineMode = false
	online := NewMedia(app)
	online.Init()
	if len(online.levels) != 1 || !online.levels[0].pinAccount {
		t.Fatal("the online root lost its pinned account row")
	}
}

// TestOfflineSearchFiltersInPlace 检查无网络时搜索键只打开就地过滤。
func TestOfflineSearchFiltersInPlace(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), LibraryPath: t.TempDir(), offlineMode: true}
	media := NewMedia(app)
	media.Init()
	media.startSearch()

	if media.searchMode != searchFilter || media.view != onlineViewTree {
		t.Fatalf("mode %d view %d, want the local filter on the tree", media.searchMode, media.view)
	}
	if len(media.levels) != 1 {
		t.Fatalf("search built %d levels, want the root only", len(media.levels))
	}
}

// TestOfflinePlaylistHidesOnlineSongs 检查无网络时播放列表视图隐藏在线歌曲，
// 索引映射跳过被隐藏的行；有网络时视图不变。
func TestOfflinePlaylistHidesOnlineSongs(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), offlineMode: true}
	online := app.onlineIndex.Register(idxTrack{id: 7, artists: "A", title: "T"})
	app.Playlist = []string{"/local/one.mp3", online.path, "/local/two.mp3"}

	page := NewPlayList(app)
	page.filterPlaylist()
	want := []string{"/local/one.mp3", "/local/two.mp3"}
	if len(page.viewPlaylist) != len(want) || page.viewPlaylist[1] != want[1] {
		t.Fatalf("view %v, want %v with the online song hidden", page.viewPlaylist, want)
	}
	if len(page.originalIndices) != 2 || page.originalIndices[1] != 2 {
		t.Fatalf("indices %v, want to point past the hidden song", page.originalIndices)
	}

	app.offlineMode = false
	page.filterPlaylist()
	if len(page.viewPlaylist) != 3 {
		t.Fatalf("online view holds %d rows, want all three", len(page.viewPlaylist))
	}
}

// TestOfflineNextPathSkipsOnlineSongs 检查无网络时推进顺序与历史浏览都越过
// 在线歌曲，整份列表都是在线歌曲时报告没有下一首。
func TestOfflineNextPathSkipsOnlineSongs(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), offlineMode: true, playMode: 1}
	first := app.onlineIndex.Register(idxTrack{id: 9, artists: "A", title: "T1"})
	second := app.onlineIndex.Register(idxTrack{id: 10, artists: "A", title: "T2"})
	app.Playlist = []string{"/local/one.mp3", first.path, "/local/two.mp3"}

	next, ok := app.computeNextPath("/local/one.mp3")
	if !ok || next != "/local/two.mp3" {
		t.Fatalf("next %q ok=%v, want the local song after the hidden one", next, ok)
	}

	app.isNavigatingHistory = true
	app.historyIndex = 0
	app.playMode = 2
	app.playHistory = []string{"/local/one.mp3", first.path, "/local/two.mp3"}
	next, ok = app.computeNextPath("/local/one.mp3")
	if !ok || next != "/local/two.mp3" {
		t.Fatalf("history next %q ok=%v, want the local song after the hidden one", next, ok)
	}

	app.offlineMode = false
	app.playMode = 1
	next, ok = app.computeNextPath("/local/one.mp3")
	if !ok || next != first.path {
		t.Fatalf("online next %q ok=%v, want the unchanged order", next, ok)
	}

	app.offlineMode = true
	app.Playlist = []string{first.path, second.path}
	if _, ok := app.computeNextPath(first.path); ok {
		t.Fatal("an all-online playlist reports a next song")
	}
}

// TestOfflinePlaySongIgnoresOnlinePath 检查无网络时在线路径的播放请求被忽略，
// 也不占用串流槽。
func TestOfflinePlaySongIgnoresOnlinePath(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient(), offlineMode: true, actions: newActionPump()}
	online := app.onlineIndex.Register(idxTrack{id: 11, artists: "A", title: "T"})
	app.PlaySongWithSwitchAndRender(online.path, false, false)
	if len(app.onlinePending) != 0 {
		t.Fatalf("offline play reserved %d stream slots, want none", len(app.onlinePending))
	}
	if app.currentSongPath == online.path {
		t.Fatal("offline play installed the online song")
	}
}

// TestOfflineLyricsCacheOnly 检查无网络时在线歌词只读缓存，
// 没有缓存就直接报告没有歌词。
func TestOfflineLyricsCacheOnly(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)

	app := &App{offlineMode: true}
	if _, err := app.loadSongLyrics(ncm.SongItem{ID: 987654321}); !errors.Is(err, ncm.ErrNoLyrics) {
		t.Fatalf("err %v, want the no-lyrics error without network", err)
	}
}

// TestOfflineStartupRefreshSkipped 检查无网络时启动期的在线刷新与封面预取
// 直接返回，不碰网络也不解引用空指针。
func TestOfflineStartupRefreshSkipped(t *testing.T) {
	app := &App{offlineMode: true}
	app.refreshDailyFeeds()
	app.cacheDailyCovers()
	app.prefetchPlaylistCovers()
}

// TestHasPhysicalLinkIgnoresVirtual checks that a virtual interface never
// hides a switched-off physical link: the answer comes from the operstate of
// the interfaces that sit on a real device.
//
// TestHasPhysicalLinkIgnoresVirtual 检查虚拟接口藏不住关闭的物理链路：
// 答案来自挂在真实设备上的接口的 operstate。
func TestHasPhysicalLinkIgnoresVirtual(t *testing.T) {
	dir := t.TempDir()
	old := sysClassNet
	sysClassNet = dir
	t.Cleanup(func() { sysClassNet = old })

	os.MkdirAll(filepath.Join(dir, "eth0", "device"), 0755)
	os.WriteFile(filepath.Join(dir, "eth0", "operstate"), []byte("down\n"), 0644)
	os.MkdirAll(filepath.Join(dir, "tun0"), 0755)
	os.WriteFile(filepath.Join(dir, "tun0", "operstate"), []byte("up\n"), 0644)

	if hasPhysicalLink() {
		t.Fatal("a virtual interface kept the link alive while the physical one is down")
	}

	os.WriteFile(filepath.Join(dir, "eth0", "operstate"), []byte("up\n"), 0644)
	if !hasPhysicalLink() {
		t.Fatal("a physical interface up does not report a link")
	}
}
