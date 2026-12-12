package siteprofile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

// 好学 2026-11 迁到 FluxTorrent 后账号数据走兼容层（开放 API Token 鉴权）。
// /api/v1/me 只认网页会话（flux_token 过期即 401），也不认 Token，不适合做资料抓取。
func TestDetectHxptChannel(t *testing.T) {
	for _, code := range []string{"hxpt", "haoxue", "好学"} {
		endpoint, ok := detectJSONChannel(code, "www.hxpt.org")
		if !ok || endpoint.Channel != jsonChannelHxpt {
			t.Fatalf("%q 应命中好学 JSON 通道，实际 %+v / %v", code, endpoint, ok)
		}
		if endpoint.Path != "/api/v1/compat/nexusphp/user.json" {
			t.Errorf("好学应走兼容层 user.json，实际 %q", endpoint.Path)
		}
	}
}

func TestHxptAPIToken(t *testing.T) {
	cases := []struct{ passkey, cookie, want string }{
		{"abc123", "", "abc123"},
		{"", "abc123", "abc123"},
		{"Token abc123", "", "abc123"},
		{"Bearer abc123", "cookie-value", "abc123"},
		{"  ", "", ""},
	}
	for _, c := range cases {
		got := hxptAPIToken(SiteTarget{Passkey: c.passkey, Cookie: c.cookie})
		if got != c.want {
			t.Errorf("hxptAPIToken(passkey=%q, cookie=%q) = %q，期望 %q", c.passkey, c.cookie, got, c.want)
		}
	}
}

// 兼容层有两处与通用别名相反/缺失的字段：seedbonus 是魔力值、seedingPoints 才是做种积分，
// join_at 是 RFC3339 且别名表里没有该拼写。
func TestHxptApplyProfile(t *testing.T) {
	root := map[string]any{
		"code":    float64(0),
		"message": "ok",
		"data": map[string]any{
			"id":            float64(10959),
			"username":      "fenglaile",
			"class":         float64(7),
			"class_name":    "Extreme User",
			"uploaded":      float64(2866392253539),
			"downloaded":    float64(316881927033),
			"seedbonus":     float64(799847),
			"seedingPoints": float64(35450),
			"seed_points":   float64(35450),
			"seeding":       float64(2),
			"seeding_size":  float64(30362377431),
			"uploads":       float64(15),
			"join_at":       "2025-08-05T00:46:24+00:00",
		},
	}
	profile := Profile{Source: "json"}
	applyJSONPayload(&profile, root)
	hxptApplyProfile(&profile, root)

	if profile.UserClass != "Extreme User" {
		t.Errorf("class 是裸数字时应取 class_name，实际 %q", profile.UserClass)
	}
	if profile.Uploads != 15 {
		t.Errorf("发种数应取 uploads=15，实际 %d", profile.Uploads)
	}
	if profile.Bonus != 799847 {
		t.Errorf("魔力值应取 seedbonus=799847，实际 %v", profile.Bonus)
	}
	if profile.SeedBonus != 35450 {
		t.Errorf("做种积分应取 seedingPoints=35450，实际 %v", profile.SeedBonus)
	}
	if profile.Seeding != 2 {
		t.Errorf("做种数应取 seeding=2，实际 %d", profile.Seeding)
	}
	// join_at 是 UTC 的 RFC3339，落库统一按 Asia/Shanghai 展示（00:46:24Z → 08:46:24）。
	if profile.JoinDate != "2025-08-05 08:46:24" {
		t.Errorf("join_at 应格式化成 2025-08-05 08:46:24，实际 %q", profile.JoinDate)
	}
}

// 好学等级门槛拼成前端能解析的文本（上传量 / 做种时间 / 完成下载数 / 注册天数）。
func TestHxptRequirementsText(t *testing.T) {
	rule := hxptClassRule{
		Name:              "Power User",
		HasRule:           true,
		MinUploaded:       53687091200,
		MinSeedHours:      240,
		MinDownloadCount:  241,
		MinAccountAgeDays: 28,
	}
	text := hxptRequirementsText(rule)
	for _, want := range []string{"上传量 50 GiB", "做种时间 240 小时", "完成下载数 241 个", "注册 28 天"} {
		if !strings.Contains(text, want) {
			t.Errorf("门槛文本缺少 %q，实际 %q", want, text)
		}
	}
	// 全 0 门槛（Peasant / User）不应产出假指标。
	if got := hxptRequirementsText(hxptClassRule{Name: "User", HasRule: true}); got != "" {
		t.Errorf("无门槛等级应返回空文本，实际 %q", got)
	}
	// 1 TiB 以上走 TiB，避免前端显示成 1024 GiB。
	if got := hxptRequirementsText(hxptClassRule{MinUploaded: 1099511627776}); !strings.Contains(got, "1 TiB") {
		t.Errorf("大体积应写成 TiB，实际 %q", got)
	}
}

// 等级表由 /api/v1/open/me/classes 动态下发：普通等级进阶梯，
// 贵宾 / 养老组与 staff_classes 标 Special（前端默认隐藏）。
func TestFetchHxptLevels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/open/me/classes" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Token abc123" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":2001,"message":"未认证"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{
			"classes":[
				{"id":0,"name":"Peasant","has_rule":true,"demotable":false,"min_uploaded":0,"min_seed_hours":0,"min_account_age_days":0,"min_download_count":0},
				{"id":2,"name":"Power User","has_rule":true,"demotable":true,"min_uploaded":53687091200,"min_seed_hours":240,"min_account_age_days":28,"min_download_count":241},
				{"id":20,"name":"贵宾","has_rule":false,"demotable":false,"min_uploaded":0,"min_seed_hours":0,"min_account_age_days":0,"min_download_count":0}
			],
			"me_class":7,
			"staff_classes":[{"id":91,"name":"发布员"},{"id":99,"name":"站长"}]
		}}`))
	}))
	defer server.Close()

	headers := map[string]string{"Authorization": "Token abc123"}
	levels := fetchHxptLevels(context.Background(), server.URL, headers)
	if len(levels) != 5 {
		t.Fatalf("应解析出 3 个 classes + 2 个 staff，实际 %d：%+v", len(levels), levels)
	}
	if levels[0].Name != "Peasant" || levels[0].Special {
		t.Errorf("Peasant 应是普通等级，实际 %+v", levels[0])
	}
	if levels[1].Name != "Power User" || !strings.Contains(levels[1].Requirements, "上传量 50 GiB") {
		t.Errorf("Power User 门槛未取到：%+v", levels[1])
	}
	if !levels[2].Special {
		t.Errorf("贵宾（has_rule=false）应标 Special")
	}
	if levels[4].Name != "站长" || !levels[4].Special {
		t.Errorf("管理组应排在末尾并标 Special，实际 %+v", levels[4])
	}
	// Token 错误时退回 nil，由调用方补单条当前等级，不能编造等级表。
	if got := fetchHxptLevels(context.Background(), server.URL, map[string]string{"Authorization": "Token bad"}); len(got) != 0 {
		t.Errorf("鉴权失败时应返回空等级表，实际 %+v", got)
	}
}

// 可乐的发种数在个人资料的 contributions.torrents 里；补充接口失败时不能把整站判失败。
func TestApplyUploadsFromJSON(t *testing.T) {
	root := map[string]any{
		"contributions": map[string]any{
			"torrents":        float64(88),
			"published_bytes": "4855543507324",
		},
		"stats": map[string]any{"uploaded_bytes": "7840815388848"},
	}
	profile := Profile{}
	applyUploadsFromJSON(&profile, root)
	if profile.Uploads != 88 {
		t.Errorf("可乐发种数应取 contributions.torrents=88，实际 %d", profile.Uploads)
	}
	// 响应里没有发种数时保持原值（不写 0）。
	other := Profile{Uploads: 7}
	applyUploadsFromJSON(&other, map[string]any{"stats": map[string]any{"uploaded_bytes": "1"}})
	if other.Uploads != 7 {
		t.Errorf("取不到时应保持原值 7，实际 %d", other.Uploads)
	}
}

// M-Team 的 myPeerStatistics 同时给发种数与做种数/做种体积，已有的值不被覆盖。
func TestApplyMTeamTrackerStats(t *testing.T) {
	root := map[string]any{
		"code": "0",
		"data": map[string]any{
			"uid":          "363465",
			"uploadCount":  "419",
			"seederCount":  "159",
			"seederSize":   "3607818546562",
			"leecherCount": "0",
		},
	}
	profile := Profile{}
	applyUploadsFromJSON(&profile, root)
	applyMTeamTrackerStats(&profile, root)
	if profile.Uploads != 419 || profile.Seeding != 159 || profile.SeedingSize != 3607818546562 {
		t.Errorf("M-Team 统计解析错误：uploads=%d seeding=%d seedingSize=%d", profile.Uploads, profile.Seeding, profile.SeedingSize)
	}
	// 已有做种数（来自资料页等）时不被接口值覆盖。
	keep := Profile{Seeding: 12}
	applyMTeamTrackerStats(&keep, root)
	if keep.Seeding != 12 {
		t.Errorf("已有做种数不应被覆盖，实际 %d", keep.Seeding)
	}
}

// 肉丝 PeerGo：会话只给身份，其余三个接口补流量 / 发种数 / 魔力值 / 等级 / 保种体积。
func TestRousiApplyPeerGo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "__Host-peergo_session=abc" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch r.URL.Path {
		case "/api/v1/session":
			_, _ = w.Write([]byte(`{"csrf_token":"c1","user":{"id":"uuid-1","username":"OldWei","display_name":"老卫"}}`))
		case "/api/v1/users/OldWei":
			// 会员资料：根对象直接是用户（没有 data 包裹）。
			_, _ = w.Write([]byte(`{
				"username":"OldWei","display_name":"老卫","numeric_id":1024,
				"joined_at":"2024-03-01T12:30:00+08:00",
				"credited_uploaded_bytes":"7840815388848","charged_downloaded_bytes":316881927033,
				"published_torrent_count":88,"role_names":["Member"]
			}`))
		case "/api/v1/me/economy":
			_, _ = w.Write([]byte(`{
				"magic_balance":"799847","online_seeding_count":159,
				"progress":{"level":5,"experience":"12800.5","current_minimum_experience":"10000",
					"next":{"level":6,"minimum_experience":"20000"}},
				"rules":{"seeding_reward":{"base_linear_torrent_limit":100},
					"levels":[
						{"level":1,"minimum_experience":"0","karma_bonus_bps":0,"seeding_count_bonus":0},
						{"level":5,"minimum_experience":"10000","karma_bonus_bps":250,"seeding_count_bonus":20},
						{"level":6,"minimum_experience":"20000","karma_bonus_bps":500,"seeding_count_bonus":40}
					]}
			}`))
		case "/api/v1/me/tracker-activity":
			_, _ = w.Write([]byte(`{"items":[
				{"seeding_connections":3,"leeching_connections":0,"total_size_bytes":"3000000000000"},
				{"seeding_connections":1,"leeching_connections":2,"total_size_bytes":"1000000000000"},
				{"seeding_connections":0,"leeching_connections":1,"total_size_bytes":"500"}
			],"truncated":false,"total_connections":7}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	headers := map[string]string{"Cookie": "__Host-peergo_session=abc"}
	root, err := requestJSON(context.Background(), http.MethodGet, server.URL+"/api/v1/session", headers)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	profile := Profile{Source: "json"}
	applyJSONPayload(&profile, root)
	rousiApplyPeerGo(context.Background(), server.URL, headers, root, &profile)

	if profile.Uploaded != 7840815388848 {
		t.Errorf("上传量应取 credited_uploaded_bytes（有效口径），实际 %d", profile.Uploaded)
	}
	if profile.Downloaded != 316881927033 {
		t.Errorf("下载量应取 charged_downloaded_bytes，实际 %d", profile.Downloaded)
	}
	if profile.Uploads != 88 {
		t.Errorf("发种数应取 published_torrent_count=88，实际 %d", profile.Uploads)
	}
	if profile.Bonus != 799847 {
		t.Errorf("魔力值应取 magic_balance=799847，实际 %v", profile.Bonus)
	}
	if profile.Seeding != 159 {
		t.Errorf("做种数应取 online_seeding_count=159，实际 %d", profile.Seeding)
	}
	// 两张做种种子合计 4TB，下载中的那张不算体积。
	if profile.SeedingSize != 4000000000000 {
		t.Errorf("保种体积应为 4TB，实际 %d", profile.SeedingSize)
	}
	// 两条种子里有两条同时在下载（一条边做种边下载），下载中的不算体积。
	if profile.Leeching != 2 {
		t.Errorf("下载中应为 2，实际 %d", profile.Leeching)
	}
	if profile.UserClass != "Lv.5" {
		t.Errorf("等级应写成 Lv.5，实际 %q", profile.UserClass)
	}
	if profile.JoinDate != "2024-03-01 12:30:00" {
		t.Errorf("注册时间格式化为本地时区，实际 %q", profile.JoinDate)
	}
	if profile.UserID != "1024" {
		t.Errorf("数字 ID 应取 numeric_id，实际 %q", profile.UserID)
	}
	if len(profile.Levels) != 3 || profile.Levels[1].Name != "Lv.5" || profile.Levels[1].Requirements != "经验值 10000" {
		t.Errorf("等级表解析错误：%+v", profile.Levels)
	}
	if !strings.Contains(profile.Levels[1].Privileges, "魔力值 +2.5%") || !strings.Contains(profile.Levels[1].Privileges, "120 个") {
		t.Errorf("等级权益应含魔力加成与计数上限，实际 %q", profile.Levels[1].Privileges)
	}
}

// 会话拿不到用户名时不应再打三个接口，保持通用解析结果。
func TestRousiApplyPeerGoWithoutUsername(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
	}))
	defer server.Close()
	profile := Profile{}
	rousiApplyPeerGo(context.Background(), server.URL, nil, map[string]any{"csrf_token": "c"}, &profile)
	if requests != 0 {
		t.Errorf("无用户名时不应发起请求，实际 %d 次", requests)
	}
}

// 肉丝 PeerGo 走会话接口取身份（旧 NexusPHP 的 userdetails.php 已不存在）。
func TestDetectRousiChannel(t *testing.T) {
	for _, code := range []string{"rousi", "肉丝"} {
		endpoint, ok := detectJSONChannel(code, "rousi.pro")
		if !ok || endpoint.Channel != jsonChannelRousi {
			t.Fatalf("%q 应命中肉丝 JSON 通道，实际 %+v / %v", code, endpoint, ok)
		}
		if endpoint.Path != "/api/v1/session" {
			t.Errorf("肉丝应从会话接口取身份，实际 %q", endpoint.Path)
		}
	}
}

// YemaPT 会话过期时接口回 HTTP 200 + {"success":false,"errorCode":400}。
// 之前这条路径被当成抓取成功：字段全空、Status 仍记 ok（UserID 被历史 uid 兜底），
// 页面上只剩一片空白，看不出 Cookie 已过期。
func TestYemaPTEnvelopeFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":false,"showType":2,"errorMessage":"","errorCode":400}`))
	}))
	defer server.Close()

	target := SiteTarget{
		SiteCode: "yemapt",
		Nickname: "YemaPT",
		BaseURL:  server.URL,
		Cookie:   "auth=stale",
		UserID:   "4073",
	}
	endpoint := jsonEndpoint{Channel: jsonChannelYemaPT, Path: "/api/user/profile", Method: http.MethodGet}
	_, err := fetchJSONProfile(context.Background(), target, endpoint)
	if err == nil {
		t.Fatalf("会话失效应报错，实际返回 nil")
	}
	if !strings.Contains(err.Error(), "Cookie") {
		t.Errorf("错误信息应提示 Cookie 过期，实际 %q", err.Error())
	}
}

// 正常信封（success=true / code=200）不能被当成业务失败。
func TestJSONEnvelopeFailure(t *testing.T) {
	cases := map[string]string{
		`{"success":false,"errorCode":400}`:      "errorcode=400,success=false",
		`{"success":true,"data":{"uploaded":1}}`: "",
		`{"code":200,"data":{}}`:                 "",
		`{"code":0,"data":{}}`:                   "",
		`{"errorCode":0}`:                        "",
		`"plain-string"`:                         "",
	}
	for body, want := range cases {
		var root any
		if err := json.Unmarshal([]byte(body), &root); err != nil {
			t.Fatalf("测试数据不是合法 JSON: %s", body)
		}
		if got := jsonEnvelopeFailure(root); got != want {
			t.Errorf("%s => 期望 %q，实际 %q", body, want, got)
		}
	}
}
