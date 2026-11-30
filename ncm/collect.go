package ncm

// PlaylistUnsubscribe removes one playlist from the account collection. The
// playlist itself stays alive on the server; only the collection entry goes
// away.
//
// PlaylistUnsubscribe 把一个歌单移出账号收藏。歌单本身在服务端继续存在，
// 只是收藏条目消失。
func (c *Client) PlaylistUnsubscribe(id int64) error {
	_, err := c.post("/api/playlist/unsubscribe", map[string]any{"id": id}, false)
	return err
}

// AlbumUnsubscribe removes one album from the account collection. The album
// itself stays alive on the server; only the collection entry goes away.
//
// AlbumUnsubscribe 把一个专辑移出账号收藏。专辑本身在服务端继续存在，
// 只是收藏条目消失。
func (c *Client) AlbumUnsubscribe(id int64) error {
	_, err := c.post("/api/album/unsub", map[string]any{"id": id}, false)
	return err
}
