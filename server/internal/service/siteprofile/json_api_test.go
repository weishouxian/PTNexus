package siteprofile

import (
	"encoding/base64"
	"testing"
)

// M-Team 的接口域名与网页域不同：网页域 kp.m-team.cc 对 /api/* 直接 403，
// 之前「接口返回 HTTP 403（Cookie/令牌可能已失效）」就是请求打到了网页域。
func TestJSONRequestBaseMTeam(t *testing.T) {
	if got := jsonRequestBase(jsonChannelMTeam, "https://kp.m-team.cc"); got != mteamAPIBase {
		t.Errorf("M-Team 应走接口域名 %q，实际 %q", mteamAPIBase, got)
	}
	if got := jsonRequestBase(jsonChannelHxpt, "https://hxpt.example"); got != "https://hxpt.example" {
		t.Errorf("其它站点应沿用自己的域名，实际 %q", got)
	}
}

// M-Team 接口只回 role（1-9）这个数字，等级名/门槛/保号线按站点官方说明内置。
func TestMTeamLevels(t *testing.T) {
	levels := mteamLevels()
	if len(levels) != 9 {
		t.Fatalf("M-Team 应有 9 级，实际 %d", len(levels))
	}
	want := []string{
		"小卒(User)", "捕頭(Power User)", "知縣(Elite User)", "通判(Crazy User)",
		"知州(Insane User)", "府丞(Veteran User)", "府尹(Extreme User)",
		"總督(Ultimate User)", "大臣(mTorrent Master)",
	}
	for index, name := range want {
		if levels[index].Name != name {
			t.Errorf("第 %d 级应为 %q，实际 %q", index, name, levels[index].Name)
		}
	}
	// 保号只认「府尹(Extreme User)」：府丞的「封存時永久保號」只是封存豁免。
	for _, level := range levels {
		if level.KeepAlive != (level.Name == "府尹(Extreme User)") {
			t.Errorf("保号等级应为府尹(Extreme User)，实际 %q keep=%v", level.Name, level.KeepAlive)
		}
	}
	if levels[1].Requirements == "" || levels[1].Privileges != "同小卒(User)" {
		t.Errorf("捕頭的升级条件/权限未填：%+v", levels[1])
	}
}

func TestMTeamRoleName(t *testing.T) {
	cases := map[string]string{
		"1":  "小卒(User)",
		"7":  "府尹(Extreme User)",
		"9":  "大臣(mTorrent Master)",
		" 9": "大臣(mTorrent Master)",
		"0":  "",
		"":   "",
		"x":  "",
	}
	for role, want := range cases {
		if got := mteamRoleName(role); got != want {
			t.Errorf("role %q 应映射为 %q，实际 %q", role, want, got)
		}
	}
}

// Sunny 的接口域名在 api 子域：网页域是 Next.js SPA，未匹配路由会回落成 HTML。
func TestJSONRequestBaseSunny(t *testing.T) {
	if got := jsonRequestBase(jsonChannelSunny, "https://sunnypt.top"); got != sunnyAPIBase {
		t.Errorf("Sunny 应走接口域名 %q，实际 %q", sunnyAPIBase, got)
	}
	endpoint, ok := detectJSONChannel("sunny", "sunnypt.top")
	if !ok || endpoint.Channel != jsonChannelSunny || endpoint.Path != "/api/v1/user/details/info" {
		t.Fatalf("sunny 应命中 JSON 通道，实际 %+v / %v", endpoint, ok)
	}
}

// Sunny 的 Cookie 里 AuthSession 是个 JWT，API 真正要的是 payload 里的 accessToken。
// 直接把 Cookie / passkey 发过去一律 401「用户未登录」。
func TestSunnyAccessToken(t *testing.T) {
	// {"accessToken":"<token>","userId":12336,"class":4}
	const accessToken = "eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjEyMzM2fQ.signature"
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"accessToken":"` + accessToken + `","userId":12336}`))
	session := "eyJhbGciOiJIUzI1NiJ9." + payload + ".sig"

	cases := map[string]string{
		"AuthSession=" + session:                   accessToken,
		"foo=1; AuthSession=" + session + "; bar=2": accessToken,
		"  AuthSession=" + session + "  ":          accessToken,
		// 用户直接贴裸 accessToken（payload 里没有 accessToken 字段）时原样返回
		accessToken: accessToken,
		"":          "",
	}
	for raw, want := range cases {
		if got := sunnyAccessToken(raw); got != want {
			t.Errorf("sunnyAccessToken(%.40q) = %q，期望 %q", raw, got, want)
		}
	}
}

// Sunny 的 class 是裸数字、seed_bonus/seed_points 语义与通用别名相反、added 是 unix 时间戳。
func TestSunnyApplyProfile(t *testing.T) {
	root := map[string]any{
		"code": float64(0),
		"msg":  "ok",
		"data": map[string]any{
			"id":          float64(12336),
			"username":    "fenglaile",
			"class":       float64(4),
			"ratio":       4.632,
			"uploaded":    "1.809 TB",
			"downloaded":  "400.00 GB",
			"seed_points": 281385.47757624957,
			"seed_bonus":  170445.87756702665,
			"invites":     float64(3),
			"added":       float64(1760739204),
		},
	}
	profile := Profile{Source: "json"}
	applyJSONPayload(&profile, root)
	sunnyApplyProfile(&profile, root)

	if profile.Username != "fenglaile" || profile.UserID != "12336" {
		t.Errorf("用户名/ID 解析错误：%q / %q", profile.Username, profile.UserID)
	}
	// class=4 → Crazy User（过亿海贼），不能停在空值上。
	if profile.UserClass != "Crazy User（过亿海贼）" {
		t.Errorf("class=4 应映射为 Crazy User（过亿海贼），实际 %q", profile.UserClass)
	}
	// 做种积分取 seed_points、魔力值取 seed_bonus（与通用别名相反，不覆写就反了）。
	if profile.SeedBonus != 281385.47757624957 {
		t.Errorf("做种积分应取 seed_points，实际 %v", profile.SeedBonus)
	}
	if profile.Bonus != 170445.87756702665 {
		t.Errorf("魔力值应取 seed_bonus，实际 %v", profile.Bonus)
	}
	// "1.809 TB" / "400.00 GB" 是带单位字符串，必须换成字节。
	if profile.Uploaded <= 0 || profile.Downloaded <= 0 {
		t.Errorf("上传/下载未解析：%d / %d", profile.Uploaded, profile.Downloaded)
	}
	if profile.JoinDate == "" || looksNumeric(profile.JoinDate) {
		t.Errorf("added 应格式化成日期，实际 %q", profile.JoinDate)
	}
	if len(profile.Levels) != 10 {
		t.Fatalf("Sunny 内置 10 级，实际 %d", len(profile.Levels))
	}
	// 站点没有「永远保留账号」表述，不能凭空标保号。
	for _, level := range profile.Levels {
		if level.KeepAlive {
			t.Errorf("Sunny 不应标保号，实际标在 %q", level.Name)
		}
	}
	if profile.Levels[4].Name != "Crazy User（过亿海贼）" {
		t.Errorf("第 5 级应为 Crazy User（过亿海贼），实际 %q", profile.Levels[4].Name)
	}
	if profile.Levels[9].Requirements == "" {
		t.Errorf("Nexus Master 的门槛未填")
	}
}
