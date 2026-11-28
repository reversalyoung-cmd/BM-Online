package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPathOpsMoveCopyRemove checks the disk helpers of the playlist edit mode:
// copy writes a file, move relocates it and remove deletes it. A copy never
// overwrites an existing destination.
//
// TestPathOpsMoveCopyRemove 检查歌单编辑模式的磁盘辅助函数：复制写文件，
// 移动搬走它，删除清掉它。复制不覆盖已存在的目标。
func TestPathOpsMoveCopyRemove(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}
	copyDst := filepath.Join(dir, "copy.txt")
	if err := copyPath(src, copyDst); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if !fileExists(copyDst) || !fileExists(src) {
		t.Fatal("copy did not leave both files")
	}
	if err := copyPath(src, copyDst); err == nil {
		t.Fatal("copy overwrote an existing destination")
	}
	moveDst := filepath.Join(dir, "moved.txt")
	if err := movePath(src, moveDst); err != nil {
		t.Fatalf("move: %v", err)
	}
	if fileExists(src) || !fileExists(moveDst) {
		t.Fatal("move did not relocate the file")
	}
	if err := removePath(moveDst); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if fileExists(moveDst) {
		t.Fatal("remove kept the file")
	}
}

// TestCopyPathTree checks that a directory tree copies with its children.
//
// TestCopyPathTree 检查目录树连同子项一起复制。
func TestCopyPathTree(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "tree")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "a.txt"), []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copy")
	if err := copyPath(src, dst); err != nil {
		t.Fatalf("copy tree: %v", err)
	}
	if !fileExists(filepath.Join(dst, "sub", "a.txt")) {
		t.Fatal("the copied tree lost its children")
	}
}

// TestPathOpsStopAtSymlinkCycle checks that a directory linking back to an
// ancestor is walked once: the song list keeps its songs and the copy keeps
// the tree, and neither recurses forever.
//
// TestPathOpsStopAtSymlinkCycle 检查指回祖先的目录只被遍历一次：歌曲列表
// 保留其歌曲，复制保留其树，两者都不会无限递归。
func TestPathOpsStopAtSymlinkCycle(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	useMediaSearchKeys(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "song.flac"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(dir, "loop")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	songs := newMediaTestPage(t).collectSongsSorted(dir)
	if len(songs) != 1 {
		t.Fatalf("walk returned %d songs, want 1", len(songs))
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := copyPath(dir, dst); err != nil {
		t.Fatalf("copy tree: %v", err)
	}
	if !fileExists(filepath.Join(dst, "song.flac")) {
		t.Fatal("the copied tree lost its song")
	}
	if dirExists(filepath.Join(dst, "loop")) {
		t.Fatal("the copy followed the cycle instead of skipping it")
	}
}
