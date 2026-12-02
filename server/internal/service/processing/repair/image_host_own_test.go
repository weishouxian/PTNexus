package repair

import "testing"

// 截图复用只认自有图床：Pixhost 与末日图床算自有，站点站内图/第三方图床一律不算。
func TestFilterOwnImageHostURLs(t *testing.T) {
	rootConfig := map[string]any{
		"cross_seed": map[string]any{
			"image_hoster":   "pixhost",
			"pixhost_domain": "img2.pixhost.cc",
		},
	}

	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"pixhost 直链", "https://img2.pixhost.cc/images/12/abc.jpg", true},
		{"pixhost 备用直链域名", "https://img9.pixhost.to/images/12/abc.jpg", true},
		{"pixhost show 页", "https://pixhost.to/show/12/abc.jpg", true},
		{"末日图床直链", "https://img.seedvault.cn/i/2026/01/02/abc.jpg", true},
		{"站点站内截图", "https://hdsky.me/attachments/screenshot/abc.jpg", false},
		{"站点站标", "https://hdsky.me/pic/hds_logo.png", false},
		{"第三方图床", "https://i.ibb.co/abc/shot.jpg", false},
		{"伪造后缀", "https://pixhost.cc.evil.com/images/12/abc.jpg", false},
		{"空地址", "   ", false},
	}

	for _, tc := range cases {
		if got := isOwnImageHostURL(tc.in, rootConfig); got != tc.want {
			t.Fatalf("%s: 期望 %v，实际 %v（%s）", tc.name, tc.want, got, tc.in)
		}
	}

	urls := []string{
		"https://img2.pixhost.cc/images/12/a.jpg",
		"https://hdsky.me/pic/hds_logo.png",
		"https://img.seedvault.cn/i/2026/01/02/b.jpg",
		"https://img2.pixhost.cc/images/12/a.jpg",
		"",
	}
	got := filterOwnImageHostURLs(urls, rootConfig)
	want := []string{
		"https://img2.pixhost.cc/images/12/a.jpg",
		"https://img.seedvault.cn/i/2026/01/02/b.jpg",
	}
	if len(got) != len(want) {
		t.Fatalf("过滤结果数量应为 %d，实际 %d（%v）", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("过滤结果第 %d 项应为 %s，实际 %s", i, want[i], got[i])
		}
	}

	if rest := excludeImageURLs(urls, got); len(rest) != 1 || rest[0] != "https://hdsky.me/pic/hds_logo.png" {
		t.Fatalf("剔除自有图床后应只剩源站截图，实际 %v", rest)
	}
}

// 图床配置缺省时也要能识别 Pixhost 域名，避免配置缺失导致自家截图被当成第三方全量重建。
func TestOwnImageHostAllowlistDefaults(t *testing.T) {
	allowlist := ownImageHostAllowlist(nil)
	if len(allowlist) == 0 {
		t.Fatalf("默认白名单不应为空")
	}
	if !isOwnImageHostURL("https://img2.pixhost.cc/images/1/a.jpg", nil) {
		t.Fatalf("默认配置下 Pixhost 直链应判定为自有图床")
	}
}
