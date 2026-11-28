package main

import (
	"sync"
	"testing"

	"bm-online/ncm"
)

// TestDownloadQueueRunsSequentially checks that the download queue processes
// the queued songs one at a time and reports the finished count.
//
// TestDownloadQueueRunsSequentially 检查下载队列依次处理排队的歌曲，
// 并上报完成数。
func TestDownloadQueueRunsSequentially(t *testing.T) {
	useEditTestConfig(t)
	app := &App{onlineIndex: newOnlineIndex(), ncmClient: ncm.NewClient()}
	d := newMediaDownloader(app, app.ncmClient)
	var mu sync.Mutex
	var folders []string
	d.fetch = func(task downloadTask) (string, error) {
		mu.Lock()
		folders = append(folders, task.folder)
		mu.Unlock()
		return "x.mp3", nil
	}
	done := make(chan int, 1)
	d.onDone = func(n, failed int) { done <- n }
	d.start([]downloadTask{
		{track: idxTrack{id: 1}, folder: "a"},
		{track: idxTrack{id: 2}, folder: "b"},
	})
	if got := <-done; got != 2 {
		t.Fatalf("the queue reported %d finished songs, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(folders) != 2 || folders[0] != "a" || folders[1] != "b" {
		t.Fatalf("the queue ran out of order: %v", folders)
	}
}

// TestEditDownloadRowsFolders checks that songs download into the level
// directory and a playlist into a folder of its own name.
//
// TestEditDownloadRowsFolders 检查歌曲下载进该层目录，
// 歌单下载进同名文件夹。
func TestEditDownloadRowsFolders(t *testing.T) {
	useEditTestConfig(t)
	media := newMediaTestPage(t)
	d := media.download
	d.onItem = nil
	var mu sync.Mutex
	var folders []string
	d.fetch = func(task downloadTask) (string, error) {
		mu.Lock()
		folders = append(folders, task.folder)
		mu.Unlock()
		return "x.mp3", nil
	}
	done := make(chan int, 1)
	d.onDone = func(n, failed int) { done <- n }
	media.index.storeTracks(5, "我的歌单", []ncm.SongItem{{ID: 1, Name: "s", Artists: "a"}})

	songs := []mediaEntry{{name: "s", kind: mediaEntrySong, trackID: 2, track: idxTrack{id: 2}}}
	playlists := []mediaEntry{{name: "我的歌单", kind: mediaEntryPlaylist, trackID: 5}}
	media.editDownloadRows("/dst", songs, playlists)

	if got := <-done; got != 2 {
		t.Fatalf("the queue reported %d finished songs, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	want := map[string]bool{"/dst": true, "/dst/我的歌单": true}
	for _, folder := range folders {
		if !want[folder] {
			t.Fatalf("unexpected download folder %q in %v", folder, folders)
		}
		delete(want, folder)
	}
	if len(want) != 0 {
		t.Fatalf("missing download folders: %v", folders)
	}
}
