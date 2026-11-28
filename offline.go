package main

import (
	"net"
	"time"
)

// offlineProbeAddress is the TCP address the startup connectivity check dials.
//
// offlineProbeAddress 是启动连通性检查拨号的 TCP 地址。
const offlineProbeAddress = "223.5.5.5:443"

// offlineProbeTimeout bounds how long the startup connectivity check may wait.
//
// offlineProbeTimeout 限制启动连通性检查的等待时间。
const offlineProbeTimeout = 3 * time.Second

// detectOffline reports whether the machine cannot reach the internet at all.
// It dials one TCP address; a refused or timed-out dial means offline. The
// check runs once at startup and does not watch the link afterwards.
//
// detectOffline 报告机器是否完全无法连通互联网。它向一个 TCP 地址拨号，
// 连接被拒或超时都算无网络。检查只在启动时运行一次，之后不再监视网络。
func detectOffline(address string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return true
	}
	conn.Close()
	return false
}

// offlineHides reports whether the offline session treats a playlist path as
// absent because it is an online song: the playlist view, the advance order
// and playback all skip such paths, so the session behaves like the
// offline-only player.
//
// offlineHides 报告无网络会话是否把一个播放列表路径当作不存在，因为它是在线歌曲：
// 播放列表视图、推进顺序与播放都跳过这类路径，会话行为与纯离线播放器一致。
func (a *App) offlineHides(path string) bool {
	if !a.offlineMode {
		return false
	}
	_, ok := a.onlineSongFor(path)
	return ok
}

// nextPlayablePath returns the playlist path at start. Without network it
// walks forward past the online songs the session cannot play and reports
// false when every entry is one.
//
// nextPlayablePath 返回从 start 起的播放列表路径。无网络时向前越过会话无法播放的
// 在线歌曲，全部条目都是在线歌曲时报告 false。
func (a *App) nextPlayablePath(start int) (string, bool) {
	if !a.offlineMode {
		return a.Playlist[start], true
	}
	for i := range a.Playlist {
		candidate := a.Playlist[(start+i)%len(a.Playlist)]
		if _, ok := a.onlineSongFor(candidate); !ok {
			return candidate, true
		}
	}
	return "", false
}

// nextPlayableHistory returns the play history path at start, walking past the
// online songs a session without network cannot play.
//
// nextPlayableHistory 返回从 start 起的历史路径，越过无网络会话无法播放的在线歌曲。
func (a *App) nextPlayableHistory(start int) (string, bool) {
	if !a.offlineMode {
		return a.playHistory[start], true
	}
	for i := start; i < len(a.playHistory); i++ {
		if _, ok := a.onlineSongFor(a.playHistory[i]); !ok {
			return a.playHistory[i], true
		}
	}
	return "", false
}
