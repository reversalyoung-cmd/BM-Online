package ncm

import "testing"

// TestPlaylistOwned checks the ownership rules of a raw playlist record: the
// subscribed flag and a foreign creator both mark a playlist the account
// cannot modify.
//
// TestPlaylistOwned 检查原始歌单记录的归属规则：订阅标记与别人的创建者
// 都标出账号无法修改的歌单。
func TestPlaylistOwned(t *testing.T) {
	if !playlistOwned(map[string]any{}, 1) {
		t.Fatal("a plain record is not owned")
	}
	if playlistOwned(map[string]any{"subscribed": true}, 1) {
		t.Fatal("a subscribed record counts as owned")
	}
	if playlistOwned(map[string]any{"creator": map[string]any{"userId": float64(2)}}, 1) {
		t.Fatal("a foreign creator counts as owned")
	}
	if !playlistOwned(map[string]any{"creator": map[string]any{"userId": float64(1)}}, 1) {
		t.Fatal("an own creator does not count as owned")
	}
}
