package siteprofile

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 猪猪改版成 SPA 后没有 userdetails.php，必须命中 JSON 通道，且接口在独立域名上。
func TestPiggoDetectChannel(t *testing.T) {
	endpoint, ok := detectJSONChannel("piggo", "piggo.me")
	if !ok {
		t.Fatal("piggo 应命中 JSON 通道")
	}
	if endpoint.Channel != jsonChannelPiggo {
		t.Fatalf("通道应为 %q，实际 %q", jsonChannelPiggo, endpoint.Channel)
	}
	if endpoint.Path != piggoMePath || endpoint.Method != http.MethodPost {
		t.Fatalf("猪猪应走 POST %s，实际 %s %s", piggoMePath, endpoint.Method, endpoint.Path)
	}
	// 昵称也要能识别（站点代码被改名时仍有兜底）。
	if endpoint, ok := detectJSONChannel("", "猪猪"); !ok || endpoint.Channel != jsonChannelPiggo {
		t.Fatalf("按昵称「猪猪」也应命中，实际 %+v / %v", endpoint, ok)
	}
	if got := jsonRequestBase(jsonChannelPiggo, "https://piggo.me"); got != piggoAPIBase {
		t.Errorf("猪猪接口应走 %q，实际 %q", piggoAPIBase, got)
	}
}

func TestPiggoToken(t *testing.T) {
	cases := map[string]string{
		"  Bearer abc123  ": "abc123",
		"bearer abc123":     "abc123",
		"abc123":            "abc123",
		"":                  "",
		"   ":               "",
	}
	for raw, want := range cases {
		if got := piggoToken(raw); got != want {
			t.Errorf("piggoToken(%q) 应为 %q，实际 %q", raw, want, got)
		}
	}
}

// /me 的真实响应（字段按 PT-depiler 的 piggo 定义）：资料在 data.user、流量在 data.user.stats、
// 等级名在 data.user.class.name，全部靠通用别名探测取值。
const piggoMeSample = `{
  "code": 0,
  "msg": "ok",
  "time": 0.1,
  "data": {
    "user": {
      "id": 12345,
      "username": "tester",
      "class": {"id": 3, "name": "猪仔"},
      "created_at": "2024-05-01 10:00:00",
      "last_access": "2026-11-11 11:13:06 (2分钟前)",
      "donor": false,
      "mail_unread": {"total": 2},
      "stats": {
        "uploaded": 1099511627776,
        "downloaded": 549755813888,
        "true_uploaded": 1099511627776,
        "true_downloaded": 549755813888,
        "ratio": 2,
        "true_ratio": 2,
        "uploads": 12,
        "seeding": 34,
        "leeching": 5,
        "seed_time": "70304天03:56:03",
        "seeding_size": 2199023255552,
        "bonus": 123456.5,
        "seed_points": 67890,
        "seed_points_per_hour": 12.5,
        "seedbonus_per_hour": 20,
        "invites": 3
      }
    }
  }
}`

func TestPiggoApplyPayload(t *testing.T) {
	var envelope piggoEnvelope
	if err := json.Unmarshal([]byte(piggoMeSample), &envelope); err != nil {
		t.Fatalf("样例响应解析失败: %v", err)
	}
	if envelope.Code != 0 {
		t.Fatalf("样例外层 code 应为 0，实际 %d", envelope.Code)
	}
	var root any
	if err := json.Unmarshal(envelope.Data, &root); err != nil {
		t.Fatalf("样例 data 解析失败: %v", err)
	}

	profile := Profile{Source: "json"}
	applyJSONPayload(&profile, root)

	if profile.UserID != "12345" {
		t.Errorf("用户 ID 应为 12345，实际 %q", profile.UserID)
	}
	if profile.Username != "tester" {
		t.Errorf("用户名应为 tester，实际 %q", profile.Username)
	}
	// class 是对象：必须取 class.name，不能被 class.id 或别的 name 抢走。
	if profile.UserClass != "猪仔" {
		t.Errorf("等级应为 猪仔，实际 %q", profile.UserClass)
	}
	if profile.Uploaded != 1099511627776 {
		t.Errorf("上传量应为 1099511627776，实际 %d", profile.Uploaded)
	}
	if profile.Downloaded != 549755813888 {
		t.Errorf("下载量应为 549755813888，实际 %d", profile.Downloaded)
	}
	if profile.Ratio != 2 {
		t.Errorf("分享率应为 2，实际 %v", profile.Ratio)
	}
	if profile.Seeding != 34 || profile.Leeching != 5 {
		t.Errorf("做种/下载中应为 34/5，实际 %d/%d", profile.Seeding, profile.Leeching)
	}
	// 做种体积不能被「seeding + size」的后缀规则当成做种数。
	if profile.SeedingSize != 2199023255552 {
		t.Errorf("做种体积应为 2199023255552，实际 %d", profile.SeedingSize)
	}
	if profile.Uploads != 12 {
		t.Errorf("发种数应为 12，实际 %d", profile.Uploads)
	}
	// 实际流量与真实分享率（猪猪的 true_* 口径）。
	if profile.TrueUploaded != 1099511627776 || profile.TrueDownloaded != 549755813888 {
		t.Errorf("实际流量解析错误: %d / %d", profile.TrueUploaded, profile.TrueDownloaded)
	}
	if profile.TrueRatio != 2 {
		t.Errorf("实际分享率应为 2，实际 %v", profile.TrueRatio)
	}
	// 时魔取 seedbonus_per_hour（基础值），不能被当成魔力值。
	if profile.BonusPerHour != 20 {
		t.Errorf("时魔应为 20，实际 %v", profile.BonusPerHour)
	}
	// 三项积分口径：bonus 是魔力值，seed_points 是做种积分（两者不能串）。
	if profile.Bonus != 123456.5 {
		t.Errorf("魔力值应为 123456.5，实际 %v", profile.Bonus)
	}
	if profile.SeedBonus != 67890 {
		t.Errorf("做种积分应为 67890，实际 %v", profile.SeedBonus)
	}
	if profile.Invites != 3 {
		t.Errorf("邀请数应为 3，实际 %d", profile.Invites)
	}
	if profile.JoinDate != "2024-05-01 10:00:00" {
		t.Errorf("注册时间应为原始时间串，实际 %q", profile.JoinDate)
	}
}

// 403 的两种含义必须分开：令牌失效（401）和「必读公告未读」（403 notice_unread），
// 后者令牌是好的，报成失效会让用户白换令牌。
func TestPiggoStatusError(t *testing.T) {
	gate := []byte(`{"code":0,"msg":"","time":0,"data":{"code":"notice_unread","notice_gate":{"title":"站点搬迁公告","read_wait":10}}}`)
	err := piggoStatusError(http.StatusForbidden, gate)
	if err == nil || !strings.Contains(err.Error(), "必读公告") || !strings.Contains(err.Error(), "站点搬迁公告") {
		t.Fatalf("403 必读公告应给出公告提示，实际 %v", err)
	}

	err = piggoStatusError(http.StatusUnauthorized, []byte(`{"code":401,"msg":"Unauthenticated."}`))
	if err == nil || !strings.Contains(err.Error(), "令牌") {
		t.Fatalf("401 应提示令牌无效，实际 %v", err)
	}

	err = piggoStatusError(http.StatusTooManyRequests, nil)
	if err == nil || !strings.Contains(err.Error(), "限流") {
		t.Fatalf("429 应提示限流，实际 %v", err)
	}
}

// 站点没有等级表接口，等级阶梯靠内置表；保号线只认「天蓬元帅」，
// 隐藏组（保种员 / 发布员 / 管理组…）标 Special，只在当前角色时由前端显示。
func TestPiggoBuiltinLevels(t *testing.T) {
	levels, ok := builtinSiteLevels("piggo")
	if !ok {
		t.Fatal("piggo 应有内置等级表")
	}
	// 10 级普通阶梯 + 13 个隐藏等级
	if len(levels) != 23 {
		t.Fatalf("猪猪应有 23 行（10 级 + 13 个隐藏组），实际 %d", len(levels))
	}
	want := []string{"烤乳猪", "乳猪", "猪仔", "香猪", "野猪", "猪王", "猪妖", "二师兄", "净坛使者", "天蓬元帅"}
	for index, name := range want {
		if levels[index].Name != name {
			t.Errorf("第 %d 级应为 %q，实际 %q", index, name, levels[index].Name)
		}
		if levels[index].Special {
			t.Errorf("普通等级 %q 不应标为隐藏组", name)
		}
		if levels[index].Requirements == "" {
			t.Errorf("等级 %q 缺升级条件", name)
		}
	}
	for _, level := range levels[10:] {
		if !level.Special {
			t.Errorf("隐藏组 %q 应标 Special", level.Name)
		}
	}
	for _, level := range levels {
		if level.KeepAlive != (level.Name == "天蓬元帅") {
			t.Errorf("保号等级应为天蓬元帅，实际 %q keep=%v", level.Name, level.KeepAlive)
		}
	}

	// 隐藏组排在阶梯之后：按下标比会被算成「已保号」，必须判成无法判定。
	if got := computeKeepAliveReached(levels, "保种员"); got != nil {
		t.Errorf("当前等级是隐藏组时应返回 nil（无法判定），实际 %v", *got)
	}
	if got := computeKeepAliveReached(levels, "天蓬元帅"); got == nil || !*got {
		t.Errorf("天蓬元帅应判为已保号，实际 %v", got)
	}
	if got := computeKeepAliveReached(levels, "猪仔"); got == nil || *got {
		t.Errorf("猪仔应判为未保号，实际 %v", got)
	}
}
