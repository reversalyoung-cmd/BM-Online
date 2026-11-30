package ncm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// DownloadTrack downloads one track and embeds metadata and cover art. The
// second result reports whether the cover stayed missing.
//
// DownloadTrack 下载一首歌并嵌入元数据与封面。第二个结果报告封面是否缺失。
func DownloadTrack(ctx context.Context, client *Client, song SongItem, level, folder, nameFormat string) (string, bool, error) {
	return DownloadTrackNamed(ctx, client, song, level, folder, nameFormat, "")
}

// DownloadTrackNamed works like DownloadTrack but appends nameSuffix to the
// file base name, for example ".low" for the prebuffer copy
func DownloadTrackNamed(ctx context.Context, client *Client, song SongItem, level, folder, nameFormat, nameSuffix string) (string, bool, error) {
	baseName := BuildOutputName(nameFormat, song)
	if baseName == "" {
		baseName = SanitizeFileName(song.Name)
	}
	full, coverMissing, err := DownloadTrackBase(ctx, client, song, level, filepath.Join(folder, baseName+nameSuffix))
	if err != nil {
		return "", coverMissing, err
	}
	return filepath.Base(full), coverMissing, nil
}

// DownloadTrackBase downloads a track to base plus the extension the server
// returns, in parallel parts that yield to the playing song. The caller picks
// base, so two songs with one display name can still get two files. The second result reports whether the cover stayed missing:
// the cover comes from the local cache, the song URL and finally the song
// detail, and a fetched cover is written back into the local cache.
//
// DownloadTrackBase 把歌曲下载到 base 加服务端返回的扩展名。由调用方决定 base，
// 因而同名的两首歌也能得到两个文件。第二个结果报告封面是否缺失：封面来自
// 本地缓存、歌曲地址、最后歌曲详情；抓到的封面回写本地缓存。
func DownloadTrackBase(ctx context.Context, client *Client, song SongItem, level, base string) (string, bool, error) {
	if err := os.MkdirAll(filepath.Dir(base), 0755); err != nil {
		return "", true, err
	}
	info, err := client.SongURL(song.ID, level)
	if err != nil {
		return "", true, err
	}
	finalPath := base + "." + info.Type
	partPath := finalPath + ".part"
	if err := FetchToFile(ctx, info.URL, partPath, info.Size); err != nil {
		os.Remove(partPath)
		return "", true, err
	}
	cover, hasCover := ResolveCover(client, song)
	if hasCover && CoverStore != nil {
		CoverStore(song.ID, cover)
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
			return "", !hasCover, fmt.Errorf("embed mp3 metadata: %w", err)
		}
	} else {
		EmbedFLAC(partPath, meta, artist, cover)
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		os.Remove(partPath)
		return "", !hasCover, err
	}
	return finalPath, !hasCover, nil
}

// NetEaseHeaders sets the browser identity every NetEase media host expects.
// The master quality hosts check the request headers and refuse bare client
// requests with a 403, so every media fetch wears them.
//
// NetEaseHeaders 设置各网易云媒体主机要求的浏览器身份。母带音质的主机校验
// 请求头，裸客户端请求被 403 拒绝，因此所有媒体抓取都带上它们。
func NetEaseHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://music.126.net/")
}

// QualityLevelsBelow returns the quality levels at or below the given one,
// best first, so a refused stream falls level by level to standard.
//
// QualityLevelsBelow 返回给定级别及以下的音质级别，最好的在前，
// 被拒的串流逐级降到 standard。
func QualityLevelsBelow(level string) []string {
	start := -1
	for i, candidate := range qualityLevels {
		if candidate == level {
			start = i
		}
	}
	if start < 0 {
		return []string{level}
	}
	out := make([]string, 0, start+1)
	for i := start; i >= 0; i-- {
		out = append(out, qualityLevels[i])
	}
	return out
}

// downloadParallelParts is how many ranged requests fill one download file at
// once, the same split the playback cache uses.
//
// downloadParallelParts 是一个下载文件同时填充的范围请求数，与播放缓存的分片一致。
const downloadParallelParts = 4

// YieldToPlayback pauses the caller while the playing song reports a thin
// buffer. The program installs it so a large download never starves the
// listener.
//
// YieldToPlayback 在正在播的歌报告缓冲不足时让调用方等待。程序安装它，
// 大下载不饿听者。
var YieldToPlayback func(ctx context.Context) error

// yieldToPlayback pauses while the playing song reports a thin buffer and
// reports the cancellation that arrived meanwhile.
//
// yieldToPlayback 在正在播的歌缓冲不足时等待，并上报期间到达的取消。
func yieldToPlayback(ctx context.Context) error {
	if YieldToPlayback == nil {
		return ctx.Err()
	}
	return YieldToPlayback(ctx)
}

// downloadHTTPClient fetches song bodies. The dial and the response headers are
// bounded, so a host that never answers cannot hold a download slot forever;
// no overall timeout is set because a long song on a slow link still has to
// finish.
//
// downloadHTTPClient 抓取歌曲数据。拨号与响应头都有上限，
// 不应答的主机无法永久占住下载位；不设整体超时，因为慢链路下长歌曲仍要跑完。
var downloadHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: downloadDialTimeout}).DialContext,
		ResponseHeaderTimeout: downloadHeaderLimit,
	},
}

// downloadDialTimeout bounds the dial of one download connection.
//
// downloadDialTimeout 限制一次下载连接的拨号时长。
const downloadDialTimeout = 10 * time.Second

// downloadHeaderLimit bounds how long a download waits for the response
// headers of one range request.
//
// downloadHeaderLimit 限制一次范围请求等待响应头的时长。
const downloadHeaderLimit = 30 * time.Second

// FetchToFile downloads a URL into the given file path with several ranged
// requests in flight at once and yielding to the playing song, so a large file
// lands quickly and never stalls the listener. The first failing part cancels
// the rest. Without a size it falls back to one request.
//
// FetchToFile 把一个地址下载进给定文件，多条范围请求并行并给正在播的歌让路，
// 大文件落得快且不卡听者。一个分片失败就取消其余分片。
// 没有大小时退为单请求。
func FetchToFile(ctx context.Context, rawURL, path string, size int64) error {
	if size <= 0 {
		return fetchWholeFile(ctx, rawURL, path)
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	seg := (size + downloadParallelParts - 1) / downloadParallelParts
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for part := range downloadParallelParts {
		from := int64(part) * seg
		to := min(from+seg, size)
		if from >= to {
			break
		}
		wg.Add(1)
		go func(from, to int64) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("download part panicked: %v", r)
						cancel()
					}
					mu.Unlock()
				}
			}()
			if err := fetchRangeToFile(ctx, rawURL, out, from, to); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				mu.Unlock()
			}
		}(from, to)
	}
	wg.Wait()
	return firstErr
}

// fetchWholeFile downloads a URL into one file with a single request, the
// fallback for answers that report no size.
//
// fetchWholeFile 用一条请求把地址下载进文件，供不报大小的应答使用。
func fetchWholeFile(ctx context.Context, rawURL, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	NetEaseHeaders(req)
	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server refused the download\n\n服务繁忙，请稍后再试")
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, resp.Body)
	return err
}

// fetchRangeToFile writes one segment of a remote file into the open file at
// its own offset, pausing while the playing song needs the bandwidth.
//
// fetchRangeToFile 把远程文件的一段按自己的偏移写进打开的文件，
// 正在播的歌要带宽时让路。
func fetchRangeToFile(ctx context.Context, rawURL string, out *os.File, from, to int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	NetEaseHeaders(req)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("the server refused the download\n\n服务繁忙，请稍后再试")
	}
	buf := make([]byte, 64*1024)
	at := from
	for {
		if err := yieldToPlayback(ctx); err != nil {
			return err
		}
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.WriteAt(buf[:n], at); werr != nil {
				return werr
			}
			at += int64(n)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// MaxCoverBytes caps a download at 5 MB. An oversized response is dropped
// instead of filling memory before the cache trims it.
const MaxCoverBytes = 5 << 20

// FetchBytes downloads a URL and returns its body. A response larger than
// MaxCoverBytes is dropped.
// CoverLookup reads a cover from the local cover cache. The media layer
// installs it so a download embeds the cover the interface already fetched
// instead of downloading it once more.
//
// CoverLookup 从本地封面缓存读封面。媒体层安装它，使下载嵌入界面已抓过的
// 封面，不再重复下载。
var CoverLookup func(id int64) []byte

// CoverStore keeps a downloaded cover in the local cover cache, so the next
// display of that song needs no download.
//
// CoverStore 把下载到的封面存进本地封面缓存，该歌下次显示时无需再下载。
var CoverStore func(id int64, data []byte)

// coverHTTPClient fetches every cover through one keep alive connection pool,
// so a batch download never pays one TLS handshake per cover.
//
// coverHTTPClient 用一个保活连接池抓全部封面，批量下载不为每张封面
// 付一次 TLS 握手。
var coverHTTPClient = &http.Client{Timeout: 15 * time.Second}

// ResolveCover returns the cover bytes of one song and whether it found any:
// the local cover cache first, then the song URL with one retry, then the
// cover URL the song detail reports.
//
// ResolveCover 返回一首歌的封面字节与是否找到：先本地封面缓存，再歌曲地址
// 带一次重试，最后用歌曲详情解析出的地址。
func ResolveCover(client *Client, song SongItem) ([]byte, bool) {
	if CoverLookup != nil {
		if data := CoverLookup(song.ID); len(data) > 0 {
			return data, true
		}
	}
	if song.CoverURL != "" {
		if data := fetchCoverBytes(song.CoverURL); len(data) > 0 {
			return data, true
		}
	}
	if detail, err := client.SongDetail(song.ID); err == nil && detail != nil && detail.CoverURL != "" && detail.CoverURL != song.CoverURL {
		if data := fetchCoverBytes(detail.CoverURL); len(data) > 0 {
			return data, true
		}
	}
	return nil, false
}

// fetchCoverBytes fetches one cover URL and retries once on failure.
//
// fetchCoverBytes 抓取一个封面地址，失败重试一次。
func fetchCoverBytes(rawURL string) []byte {
	data := FetchBytes(rawURL)
	if len(data) == 0 {
		data = FetchBytes(rawURL)
	}
	return data
}

// FetchBytes downloads a URL into memory. An error, a non 200 response and an
// oversized response all return nil.
//
// FetchBytes 把一个地址下载到内存。错误、非 200 响应与超大响应都返回 nil。
func FetchBytes(rawURL string) []byte {
	resp, err := coverHTTPClient.Get(rawURL)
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
