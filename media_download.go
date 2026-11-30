package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"bm-online/ncm"
)

// downloadTask is one song queued for download into one directory.
//
// downloadTask 是排队下载进一个目录的一首歌。
type downloadTask struct {
	track  idxTrack
	folder string
}

// mediaDownloader downloads songs into the local tree in the background. The
// queue runs one song at a time. Every finished song repaints the page and the
// end of the queue reports a summary.
//
// mediaDownloader 在后台把歌曲下载进本地树。队列一次跑一首。
// 每完成一首重画页面，队列结束时上报汇总。
type mediaDownloader struct {
	mu      sync.Mutex
	tasks   []downloadTask
	total   int
	done    int
	failed  int
	nocover int
	running bool

	app    *App
	client *ncm.Client
	ctx    context.Context
	cancel context.CancelFunc
	fetch  func(context.Context, downloadTask) (string, bool, error)
	onItem func()
	onDone func(done, failed, nocover int)
}

// newMediaDownloader creates a downloader bound to one app. The callback
// fields run on the download goroutine and must reach the UI thread
// themselves. The context bounds the whole queue: stop cancels the running
// download and drops the rest.
//
// newMediaDownloader 创建绑定到一个应用的下载器。回调字段在下载协程上执行，
// 上 UI 线程由回调自己负责。上下文覆盖整个队列：stop 取消在途下载并丢弃其余。
func newMediaDownloader(app *App, client *ncm.Client) *mediaDownloader {
	ctx, cancel := context.WithCancel(context.Background())
	d := &mediaDownloader{app: app, client: client, ctx: ctx, cancel: cancel}
	d.fetch = d.fetchOne
	return d
}

// stop cancels the running download and drops the queued tasks, so a quit
// never waits on the network.
//
// stop 取消在途下载并丢弃排队任务，退出不等网络。
func (d *mediaDownloader) stop() {
	d.cancel()
	d.mu.Lock()
	d.tasks = nil
	d.mu.Unlock()
}

// start queues download tasks and starts the queue when it is idle.
//
// start 排入下载任务，队列空闲时启动它。
func (d *mediaDownloader) start(tasks []downloadTask) {
	if len(tasks) == 0 {
		return
	}
	d.mu.Lock()
	d.tasks = append(d.tasks, tasks...)
	d.total += len(tasks)
	wasRunning := d.running
	d.running = true
	d.mu.Unlock()
	if !wasRunning {
		goSafe("download queue", d.run)
	}
}

// progress returns the visible download counters. The total returns zero when
// no queue is active, so the footer can hide its indicator.
//
// progress 返回下载的可见计数。没有活动队列时总数返回 0，
// 页脚据此隐藏指示。
func (d *mediaDownloader) progress() (done, total int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.done, d.total
}

// run downloads the queued songs one at a time until the queue is empty, then
// resets the counters and reports the summary. A cancelled queue stops on the
// spot without counting the interrupted song as a failure.
//
// run 依次下载排队的歌曲直到队列清空，随后重置计数并上报汇总。
// 被取消的队列当场停下，被打断的歌不计为失败。
func (d *mediaDownloader) run() {
	base := time.Now()
	for {
		d.mu.Lock()
		if len(d.tasks) == 0 {
			d.running = false
			done, failed, nocover := d.done, d.failed, d.nocover
			d.total, d.done, d.failed, d.nocover = 0, 0, 0, 0
			d.mu.Unlock()
			if d.onDone != nil {
				d.onDone(done, failed, nocover)
			}
			return
		}
		task := d.tasks[0]
		d.tasks = d.tasks[1:]
		d.mu.Unlock()

		name, coverMissing, err := d.fetch(d.ctx, task)
		if d.ctx.Err() != nil {
			d.mu.Lock()
			d.running = false
			d.total, d.done, d.failed, d.nocover = 0, 0, 0, 0
			d.mu.Unlock()
			return
		}
		d.mu.Lock()
		if err != nil {
			d.failed++
		} else {
			d.done++
			if coverMissing {
				d.nocover++
			}
		}
		order := d.done + d.failed
		d.mu.Unlock()
		if err != nil {
			d.app.sendErrorNotification(uiText("Failed to download: ", "下载失败：") + task.track.title + ": " + err.Error())
		} else {
			setFileOrderTime(filepath.Join(task.folder, name), base.Add(time.Duration(order)*time.Second))
		}
		if d.onItem != nil {
			d.onItem()
		}
	}
}

// fetchOne downloads one song into its folder and embeds the metadata and the
// cover art. The second result reports whether the cover stayed missing.
//
// fetchOne 把一首歌下载进它的目录，写入元数据与封面。
// 第二个结果报告封面是否缺失。
func (d *mediaDownloader) fetchOne(ctx context.Context, task downloadTask) (string, bool, error) {
	song := task.track.songItem()
	level := ncm.BestLevel(d.client, song.ID)
	return ncm.DownloadTrack(ctx, d.client, song, level, task.folder, GlobalConfig.Online.NameFormat)
}

// setFileOrderTime assigns the modification time that keeps the playlist
// order in file managers.
//
// setFileOrderTime 设置保持歌单顺序的文件修改时间。
func setFileOrderTime(path string, t time.Time) {
	_ = os.Chtimes(path, t, t)
}

// downloadSummaryText builds the end of queue message of the downloads. A
// queue that left songs without covers reports how many.
//
// downloadSummaryText 生成下载队列结束的提示。有歌缺封面时报告数量。
func downloadSummaryText(done, failed, nocover int) string {
	msg := uiText("Downloaded %d songs", "已下载 %d 首")
	if failed > 0 {
		msg += uiText(", %d failed", "，%d 首失败")
	}
	if nocover > 0 {
		msg += uiText(", %d without cover", "，%d 首缺封面")
	}
	switch {
	case failed > 0 && nocover > 0:
		return fmt.Sprintf(msg, done, failed, nocover)
	case failed > 0 || nocover > 0:
		return fmt.Sprintf(msg, done, failed+nocover)
	default:
		return fmt.Sprintf(msg, done)
	}
}
