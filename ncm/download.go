package ncm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BestLevel returns the highest quality level available for a song
func BestLevel(c *Client, id int64) string {
	qualities, err := c.SongQualities([]int64{id})
	if err == nil {
		if q, ok := qualities[id]; ok && q.Top != "" {
			return q.Top
		}
	}
	return "exhigh"
}

// BuildOutputName formats the output file name using the configured naming scheme
func BuildOutputName(format string, song SongItem) string {
	if strings.HasPrefix(format, "title") {
		return SanitizeFileName(song.Name + " - " + song.Artists)
	}
	return SanitizeFileName(song.Artists + " - " + song.Name)
}

// DownloadTrack downloads one track and embeds metadata and cover art
func DownloadTrack(client *Client, song SongItem, level, folder, nameFormat string) (string, error) {
	return DownloadTrackNamed(client, song, level, folder, nameFormat, "")
}

// DownloadTrackNamed works like DownloadTrack but appends nameSuffix to the
// file base name, for example ".low" for the prebuffer copy
func DownloadTrackNamed(client *Client, song SongItem, level, folder, nameFormat, nameSuffix string) (string, error) {
	baseName := BuildOutputName(nameFormat, song)
	if baseName == "" {
		baseName = SanitizeFileName(song.Name)
	}
	full, err := DownloadTrackBase(client, song, level, filepath.Join(folder, baseName+nameSuffix))
	if err != nil {
		return "", err
	}
	return filepath.Base(full), nil
}

// DownloadTrackBase downloads a track to base plus the extension the server
// returns. The caller picks base, so two songs with one display name can still
// get two files.
//
// DownloadTrackBase 把歌曲下载到 base 加服务端返回的扩展名。由调用方决定 base，
// 因而同名的两首歌也能得到两个文件。
func DownloadTrackBase(client *Client, song SongItem, level, base string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(base), 0755); err != nil {
		return "", err
	}
	info, err := client.SongURL(song.ID, level)
	if err != nil {
		return "", err
	}
	finalPath := base + "." + info.Type
	partPath := finalPath + ".part"
	if err := FetchToFile(info.URL, partPath); err != nil {
		os.Remove(partPath)
		return "", err
	}
	var cover []byte
	if song.CoverURL != "" {
		cover = FetchBytes(song.CoverURL)
	}
	meta := &NCMFileMeta{}
	meta.MusicName = song.Name
	meta.Album = song.Album
	meta.Format = info.Type
	artistJSON, _ := json.Marshal(strings.Split(song.Artists, ","))
	meta.Artist = artistJSON
	artist := ParseArtist(meta.Artist)
	if info.Type == "mp3" {
		if err := EmbedMP3(partPath, meta, artist, cover); err != nil {
			os.Remove(partPath)
			return "", fmt.Errorf("embed mp3 metadata: %w", err)
		}
	} else {
		EmbedFLAC(partPath, meta, artist, cover)
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		os.Remove(partPath)
		return "", err
	}
	return finalPath, nil
}

// FetchToFile downloads a URL into the given file path
func FetchToFile(rawURL, path string) error {
	resp, err := http.Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, resp.Body)
	return err
}

// MaxCoverBytes caps a download at 5 MB. An oversized response is dropped
// instead of filling memory before the cache trims it.
const MaxCoverBytes = 5 << 20

// FetchBytes downloads a URL and returns its body. A response larger than
// MaxCoverBytes is dropped.
func FetchBytes(rawURL string) []byte {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxCoverBytes+1))
	if err != nil {
		return nil
	}
	if len(data) > MaxCoverBytes {
		return nil
	}
	return data
}

// SanitizeFileName removes characters that are invalid in file and folder
// names.
//
// SanitizeFileName 删除文件与目录名里的非法字符。
func SanitizeFileName(name string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	return strings.TrimSpace(replacer.Replace(name))
}
