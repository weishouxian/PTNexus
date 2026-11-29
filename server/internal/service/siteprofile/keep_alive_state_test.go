package siteprofile

import (
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// standardLevels 造一份 NexusPHP 标准等级表，保号线设在 Extreme User（刻意与内置默认的
// Elite User 不同，避免判定逻辑误用标准值兜底）。
func standardLevels() []UserLevel {
	names := []string{
		"Peasant", "User", "Power User", "Elite User", "Crazy User",
		"Insane User", "Veteran User", "Extreme User", "Ultimate User", "Nexus Master",
	}
	levels := make([]UserLevel, 0, len(names))
	for index, name := range names {
		levels = append(levels, UserLevel{Name: name, Order: index, KeepAlive: name == "Extreme User"})
	}
	return levels
}

// TestComputeKeepAliveReached 覆盖「是否已保号」判定的全部分支。
func TestComputeKeepAliveReached(t *testing.T) {
	levels := standardLevels()

	cases := []struct {
		name      string
		userClass string
		want      *bool
	}{
		{"正好在保号线", "Extreme User", boolPtr(true)},
		{"高于保号线", "Ultimate User", boolPtr(true)},
		{"最高级", "Nexus Master", boolPtr(true)},
		{"低于保号线", "Veteran User", boolPtr(false)},
		{"最低级", "Peasant", boolPtr(false)},
		// 站点常在等级名前带中文别名/皮肤前缀，靠包含匹配兜住。
		{"带中文前缀", "孟加拉猫 EXTREME USER", boolPtr(true)},
		{"带括号别名", "(军长)Ultimate User", boolPtr(true)},
		{"等级名为空", "", nil},
		{"等级名对不上", "神翼龙", nil},
	}
	for _, tc := range cases {
		got := computeKeepAliveReached(levels, tc.userClass)
		switch {
		case tc.want == nil && got != nil:
			t.Errorf("%s：期望无法判定，实际 %v", tc.name, *got)
		case tc.want != nil && got == nil:
			t.Errorf("%s：期望 %v，实际无法判定", tc.name, *tc.want)
		case tc.want != nil && got != nil && *got != *tc.want:
			t.Errorf("%s：期望 %v，实际 %v", tc.name, *tc.want, *got)
		}
	}
}

// TestComputeKeepAliveReachedUnknown 覆盖三种「无法判定」：没等级表、没保号规则、名字对不上。
// 这三种必须返回 nil 而不是 false —— 否则没有保号概念的站点会被误报成需要养号。
func TestComputeKeepAliveReachedUnknown(t *testing.T) {
	if got := computeKeepAliveReached(nil, "Elite User"); got != nil {
		t.Errorf("无等级表应返回 nil，实际 %v", *got)
	}
	noRule := []UserLevel{{Name: "User", Order: 0}, {Name: "Power User", Order: 1}}
	if got := computeKeepAliveReached(noRule, "Power User"); got != nil {
		t.Errorf("无保号规则应返回 nil，实际 %v", *got)
	}
}

// TestKeepAliveReachedPersisted 验证「保存到站点里」的链路：
// 抓取落库后写 keep_alive_reached；手动改保号线要立刻重算；刷新失败不能把结论冲掉。
func TestKeepAliveReachedPersisted(t *testing.T) {
	svc, profileRepo := newKeepAliveTestService(t)
	levels := standardLevels()
	if err := profileRepo.Upsert(repository.SiteProfile{
		SiteCode:   "hdsky",
		Nickname:   "天空",
		UserClass:  "Ultimate User",
		Status:     "ok",
		LevelsJSON: encodeLevelsCache(levels),
	}); err != nil {
		t.Fatalf("seed profile failed: %v", err)
	}

	// 场景 1：刷新落库后按自动保号线（Extreme User）判定 → 已保号，且值真的写进了库。
	svc.refreshKeepAliveState("hdsky")
	stored, err := profileRepo.GetBySiteCode("hdsky")
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if stored.KeepAliveReached == nil || !*stored.KeepAliveReached {
		t.Fatalf("Ultimate User 应判为已保号，落库值 %v", stored.KeepAliveReached)
	}

	// 场景 2：手动把保号线抬到 Nexus Master → 结论立刻变「未保号」（不用等下次抓取）。
	if err := svc.SetKeepAliveLevel("hdsky", "Nexus Master"); err != nil {
		t.Fatalf("set keep alive failed: %v", err)
	}
	stored, _ = profileRepo.GetBySiteCode("hdsky")
	if stored.KeepAliveReached == nil || *stored.KeepAliveReached {
		t.Fatalf("保号线抬到 Nexus Master 后应判为未保号，落库值 %v", stored.KeepAliveReached)
	}

	// 场景 3：清空手动值回到自动识别 → 结论回到已保号。
	if err := svc.SetKeepAliveLevel("hdsky", ""); err != nil {
		t.Fatalf("clear keep alive failed: %v", err)
	}
	stored, _ = profileRepo.GetBySiteCode("hdsky")
	if stored.KeepAliveReached == nil || !*stored.KeepAliveReached {
		t.Fatalf("清空手动值后应恢复已保号，落库值 %v", stored.KeepAliveReached)
	}

	// 场景 4：抓取失败（Source 为空）走 Upsert 的空值保护，不能把已有结论冲成 NULL。
	if err := profileRepo.Upsert(repository.SiteProfile{
		SiteCode: "hdsky",
		Nickname: "天空",
		Status:   "fail",
		Message:  "cookie 失效",
	}); err != nil {
		t.Fatalf("upsert fail record failed: %v", err)
	}
	stored, _ = profileRepo.GetBySiteCode("hdsky")
	if stored.KeepAliveReached == nil || !*stored.KeepAliveReached {
		t.Fatalf("抓取失败不应冲掉已有保号结论，落库值 %v", stored.KeepAliveReached)
	}
}

func boolPtr(value bool) *bool { return &value }
