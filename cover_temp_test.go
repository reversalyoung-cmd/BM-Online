package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTrackTempCoverFileKeepsNewest checks that only the newest cover files
// stay on disk while the program runs.
func TestTrackTempCoverFileKeepsNewest(t *testing.T) {
	tempCoverFiles = nil
	defer func() {
		cleanupTempCoverFiles()
	}()

	dir := t.TempDir()
	var paths []string
	for i := range 6 {
		path := filepath.Join(dir, "cover_"+string(rune('a'+i))+".png")
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		trackTempCoverFile(path)
	}

	if len(tempCoverFiles) != tempCoverKeep {
		t.Errorf("tracked files = %d, want %d", len(tempCoverFiles), tempCoverKeep)
	}
	for _, path := range paths[:2] {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("old cover file %s was not deleted", path)
		}
	}
	for _, path := range paths[2:] {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("newest cover file %s missing: %v", path, err)
		}
	}
}

// TestCleanupTempCoverFilesRemovesAll checks that exit cleanup removes every
// tracked cover file.
func TestCleanupTempCoverFilesRemovesAll(t *testing.T) {
	tempCoverFiles = nil

	dir := t.TempDir()
	for i := range tempCoverKeep {
		path := filepath.Join(dir, "cover_"+string(rune('a'+i))+".png")
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		trackTempCoverFile(path)
	}

	cleanupTempCoverFiles()

	if len(tempCoverFiles) != 0 {
		t.Errorf("tracked files after cleanup = %d, want 0", len(tempCoverFiles))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("files after cleanup = %d, want 0", len(entries))
	}
}
