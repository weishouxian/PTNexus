package downloaderclient

import "testing"

// TestMinFreeSpaceBytes 覆盖最低剩余空间的字节换算与「0 表示不限制」语义。
func TestMinFreeSpaceBytes(t *testing.T) {
	cases := []struct {
		name string
		gb   int
		want int64
	}{
		{name: "未设置视为不限制", gb: 0, want: 0},
		{name: "负数视为不限制", gb: -5, want: 0},
		{name: "10GB", gb: 10, want: 10 * 1024 * 1024 * 1024},
		{name: "1024GB", gb: 1024, want: 1024 * 1024 * 1024 * 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Downloader{MinFreeSpaceGB: tc.gb}
			if got := d.MinFreeSpaceBytes(); got != tc.want {
				t.Fatalf("MinFreeSpaceBytes() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestFromConfigMinFreeSpace 校验下载器配置里 min_free_space_gb 的解析口径。
func TestFromConfigMinFreeSpace(t *testing.T) {
	build := func(extra map[string]any) map[string]any {
		downloader := map[string]any{
			"id":       "dl-1",
			"name":     "主下载器",
			"type":     "qbittorrent",
			"host":     "127.0.0.1:8080",
			"enabled":  true,
			"username": "admin",
			"password": "pwd",
		}
		for key, value := range extra {
			downloader[key] = value
		}
		return map[string]any{"downloaders": []any{downloader}}
	}

	cases := []struct {
		name string
		raw  map[string]any
		want int
	}{
		{name: "未配置回落默认 10GB", raw: build(nil), want: defaultMinFreeSpaceGB},
		{name: "显式 0 表示不限制", raw: build(map[string]any{"min_free_space_gb": 0}), want: 0},
		{name: "显式 50GB", raw: build(map[string]any{"min_free_space_gb": 50}), want: 50},
		{name: "字符串数字按数字解析", raw: build(map[string]any{"min_free_space_gb": "20"}), want: 20},
		{name: "负数按不限制处理", raw: build(map[string]any{"min_free_space_gb": -3}), want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := FromConfig(tc.raw, "dl-1")
			if err != nil {
				t.Fatalf("FromConfig() error = %v", err)
			}
			if d.MinFreeSpaceGB != tc.want {
				t.Fatalf("MinFreeSpaceGB = %d, want %d", d.MinFreeSpaceGB, tc.want)
			}
		})
	}
}
