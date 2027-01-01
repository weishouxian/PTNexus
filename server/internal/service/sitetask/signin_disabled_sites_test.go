package sitetask

import "testing"

// TestSigninDisabledSites 验证已下线的签到站点回到「未配置签到页」：
// YemaPT / 猪猪 / 52pt / 我堡 / 自由农场（2026-12-31 老卫要求取消签到）。
func TestSigninDisabledSites(t *testing.T) {
	for _, code := range []string{"yemapt", "piggo", "52pt", "ourbits", "pt0ffcc"} {
		if _, ok := signinSpecFor(code); ok {
			t.Fatalf("%s 仍能查到签到入口，应已从清单移除", code)
		}
		if got := signinSupportOf(code); got != signinSupportNone {
			t.Fatalf("%s support = %q, want none", code, got)
		}
	}
}
