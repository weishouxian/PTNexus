package workflow

import "testing"

// TestResolveExistingTorrentTag 验证「目标站已有该种子」时打的标签口径：
// 没配就用默认「辅种」，配了就用配置值，显式置空表示不打标签。
func TestResolveExistingTorrentTag(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]any
		want   string
	}{
		{name: "空配置回落默认", config: nil, want: "辅种"},
		{name: "没有 tags_config", config: map[string]any{}, want: "辅种"},
		{name: "tags_config 里没有该字段", config: map[string]any{
			"tags_config": map[string]any{"tags": map[string]any{"enabled": true}},
		}, want: "辅种"},
		{name: "自定义标签", config: map[string]any{
			"tags_config": map[string]any{"existing_torrent_tag": "IYUU辅种"},
		}, want: "IYUU辅种"},
		{name: "显式置空表示不打", config: map[string]any{
			"tags_config": map[string]any{"existing_torrent_tag": ""},
		}, want: ""},
	}
	for _, tc := range cases {
		if got := resolveExistingTorrentTag(tc.config); got != tc.want {
			t.Fatalf("%s: got=%q want=%q", tc.name, got, tc.want)
		}
	}
}
