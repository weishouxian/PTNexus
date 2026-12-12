package autoseed

import "testing"

// TestAutoSeedPosterNeedsImageHostTransfer 校验海报「需要转存图床」的判定口径。
// 参数/返回：无。
// 失败场景：判定与图床选择/域名归属不一致时 t.Fatalf。
// 副作用：无（纯字符串与 URL 解析）。
func TestAutoSeedPosterNeedsImageHostTransfer(t *testing.T) {
	pixhostConfig := map[string]any{
		"cross_seed": map[string]any{"image_hoster": "pixhost"},
	}
	agsvConfig := map[string]any{
		"cross_seed": map[string]any{"image_hoster": "agsv"},
	}

	cases := []struct {
		name    string
		poster  string
		config  map[string]any
		needs   bool
		comment string
	}{
		{
			name:   "豆瓣原图需要转存",
			poster: "[img]https://img9.doubanio.com/view/photo/s_ratio_poster/public/p2900316827.jpg[/img]",
			config: pixhostConfig,
			needs:  true,
		},
		{
			name:   "纯链接形式的豆瓣原图需要转存",
			poster: "https://img1.doubanio.com/view/photo/s_ratio_poster/public/p1.jpg",
			config: pixhostConfig,
			needs:  true,
		},
		{
			name:   "已是 Pixhost 直链不再转存",
			poster: "[img]https://img69.pixhost.to/images/1/123456789_poster.jpg[/img]",
			config: pixhostConfig,
			needs:  false,
		},
		{
			name:   "Pixhost 备用域名不再转存",
			poster: "[img]https://img69.pixhost.cc/images/1/123456789_poster.jpg[/img]",
			config: pixhostConfig,
			needs:  false,
		},
		{
			name:   "末日图床模式下自家域名不再转存",
			poster: "[img]https://img.seedvault.cn/i/2026/12/07/poster.jpg[/img]",
			config: agsvConfig,
			needs:  false,
		},
		{
			name:   "末日图床模式下第三方原图仍要转存",
			poster: "[img]https://img9.doubanio.com/view/photo/public/p2.jpg[/img]",
			config: agsvConfig,
			needs:  true,
		},
		{
			name:   "空海报不转存",
			poster: "   ",
			config: pixhostConfig,
			needs:  false,
		},
		{
			name:   "没有图片链接不转存",
			poster: "暂无海报",
			config: pixhostConfig,
			needs:  false,
		},
		{
			name:   "配置缺失时按 Pixhost 口径判定",
			poster: "[img]https://img9.doubanio.com/view/photo/public/p3.jpg[/img]",
			config: nil,
			needs:  true,
		},
	}

	for _, tc := range cases {
		if got := autoSeedPosterNeedsImageHostTransfer(tc.poster, tc.config); got != tc.needs {
			t.Fatalf("%s：期望 %t，实际 %t（poster=%s）", tc.name, tc.needs, got, tc.poster)
		}
	}
}
