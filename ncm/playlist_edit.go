package ncm

import (
	"encoding/json"
	"fmt"
)

// PlaylistCreate creates a playlist under the logged in account and returns the
// new playlist id. A private playlist is only visible to the account itself.
//
// PlaylistCreate 在登录账号下新建歌单，返回新歌单的 ID。隐私歌单只对账号自己可见。
func (c *Client) PlaylistCreate(name string, privacy bool) (int64, error) {
	data := map[string]any{"name": name, "type": "NORMAL", "privacy": "0"}
	if privacy {
		data["privacy"] = "10"
	}
	body, err := c.post("/api/playlist/create", data, false)
	if err != nil {
		return 0, err
	}
	id := int64FromAny(body["id"])
	if id == 0 {
		if obj, ok := body["playlist"].(map[string]any); ok {
			id = int64FromAny(obj["id"])
		}
	}
	if id == 0 {
		return 0, fmt.Errorf("create playlist: no id in response")
	}
	return id, nil
}

// PlaylistRename changes the name of one playlist.
//
// PlaylistRename 修改一个歌单的名称。
func (c *Client) PlaylistRename(id int64, name string) error {
	_, err := c.post("/api/playlist/update/name", map[string]any{"id": id, "name": name}, true)
	return err
}

// PlaylistDelete removes one playlist of the logged in account.
//
// PlaylistDelete 删除登录账号的一个歌单。
func (c *Client) PlaylistDelete(id int64) error {
	_, err := c.post("/api/playlist/remove", map[string]any{"ids": fmt.Sprintf("[%d]", id)}, false)
	return err
}

// playlistTrackChunk is the number of song ids one track request carries. The
// endpoint refuses very large batches, so a longer list goes out as several
// requests.
//
// playlistTrackChunk 是单次歌曲增删请求携带的歌曲 ID 数量。
// 接口拒绍过大的批量，更长的列表分多次请求发送。
const playlistTrackChunk = 200

// PlaylistTracksAdd adds songs to one playlist of the logged in account.
//
// PlaylistTracksAdd 把歌曲加入登录账号的一个歌单。
func (c *Client) PlaylistTracksAdd(id int64, trackIDs []int64) error {
	return c.playlistTracks("add", id, trackIDs)
}

// PlaylistTracksRemove removes songs from one playlist of the logged in account.
//
// PlaylistTracksRemove 从登录账号的一个歌单移除歌曲。
func (c *Client) PlaylistTracksRemove(id int64, trackIDs []int64) error {
	return c.playlistTracks("del", id, trackIDs)
}

// playlistTracks sends one track request per chunk of song ids and stops at the
// first failure.
//
// playlistTracks 每个歌曲 ID 分块发一次请求，首次失败即停。
func (c *Client) playlistTracks(op string, id int64, trackIDs []int64) error {
	if len(trackIDs) == 0 {
		return fmt.Errorf("playlist tracks %s: no song id", op)
	}
	for start := 0; start < len(trackIDs); start += playlistTrackChunk {
		end := min(start+playlistTrackChunk, len(trackIDs))
		_, err := c.post("/api/playlist/manipulate/tracks", map[string]any{
			"op":       op,
			"pid":      id,
			"trackIds": playlistTrackIDs(trackIDs[start:end]),
			"imme":     "true",
		}, false)
		if err != nil {
			return err
		}
	}
	return nil
}

// PlaylistSubscribe adds one playlist to the account collection or removes it
// from the collection again.
//
// PlaylistSubscribe 把一个歌单加入账号收藏，或取消收藏。
func (c *Client) PlaylistSubscribe(id int64, subscribe bool) error {
	action := "unsubscribe"
	if subscribe {
		action = "subscribe"
	}
	_, err := c.post("/api/playlist/"+action, map[string]any{"id": id}, false)
	return err
}

// playlistTrackIDs builds the track id list argument of the playlist track
// endpoint.
//
// playlistTrackIDs 构造歌单歌曲增删接口的曲目 ID 参数。
func playlistTrackIDs(trackIDs []int64) string {
	raw, err := json.Marshal(trackIDs)
	if err != nil {
		return "[]"
	}
	return string(raw)
}
