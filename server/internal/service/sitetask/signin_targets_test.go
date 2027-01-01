package sitetask

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/repository"
)

// 本文件覆盖「签到入口静态清单」这条链路：
// 站点代码怎么查、路径怎么展示、能力怎么判、状态怎么和清单对齐。
//
// 之所以重点测这里：签到能力已经完全由清单决定（不再探测），
// 清单查错一个站点，页面上就会出现「可签到但点了必失败」或「明明有签到却显示无签到」。

// newSigninCapTestService 建一个只带签到能力仓库的服务（站点仓库留空，HasCookie 全 false）。
func newSigninCapTestService(t *testing.T) (*Service, *repository.SiteSigninCapRepository) {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("取 sql.DB 失败: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	store := &repository.Store{DB: db, DBType: "sqlite"}
	capRepo := repository.NewSiteSigninCapRepository(store)
	if err := capRepo.Migrate(); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return NewService(nil, nil, nil, capRepo), capRepo
}

// TestSigninSpecForNormalizesCode 验证站点代码匹配：大小写、首尾空格都不影响。
func TestSigninSpecForNormalizesCode(t *testing.T) {
	cases := map[string]bool{
		"zmpt":      true,
		" ZMPT ":    true,
		"ZmPt":      true,
		"hdarea":    true,
		"sunny":     true,
		"":          false,
		"not-exist": false,
	}
	for code, want := range cases {
		_, ok := signinSpecFor(code)
		if ok != want {
			t.Fatalf("signinSpecFor(%q) ok = %v, want %v", code, ok, want)
		}
	}
}

// TestSigninSpecForEveryEntryHasURL 验证清单里没有半成品条目（URL 必填，Method 只允许 GET/POST）。
func TestSigninSpecForEveryEntryHasURL(t *testing.T) {
	if len(signinTargetSpecs) < 30 {
		t.Fatalf("清单只有 %d 条，站点覆盖明显不全", len(signinTargetSpecs))
	}
	for code, spec := range signinTargetSpecs {
		if _, ok := signinSpecFor(code); !ok {
			t.Fatalf("%s 的 URL 为空，等于没配置", code)
		}
		switch spec.Method {
		case "", http.MethodGet, http.MethodPost:
		default:
			t.Fatalf("%s 的 Method = %q，只支持空/GET/POST", code, spec.Method)
		}
		// 清单里的 key 必须是规范的小写代码，否则运行时永远查不到。
		if lowered := normalizeSiteCodeForTest(code); lowered != code {
			t.Fatalf("清单 key %q 应为小写去空格形式 %q", code, lowered)
		}
	}
}

// normalizeSiteCodeForTest 只用于断言清单 key 的书写规范。
func normalizeSiteCodeForTest(code string) string {
	out := make([]rune, 0, len(code))
	for _, r := range code {
		if r == ' ' || r == '\t' {
			continue
		}
		if r >= 'A' && r <= 'Z' {
			r = r - 'A' + 'a'
		}
		out = append(out, r)
	}
	return string(out)
}

// TestSigninSupportOf 验证能力判定只取决于「清单里有没有这个站」。
func TestSigninSupportOf(t *testing.T) {
	if got := signinSupportOf("zmpt"); got != signinSupportAttendance {
		t.Fatalf("zmpt support = %q, want attendance", got)
	}
	if got := signinSupportOf("unknown-site"); got != signinSupportNone {
		t.Fatalf("unknown-site support = %q, want none", got)
	}
}

// TestSigninSpecPath 验证写进状态/页面展示的路径：普通路径、SPA hash、根路径。
func TestSigninSpecPath(t *testing.T) {
	cases := []struct {
		url, want string
	}{
		{"https://zmpt.cc/attendance.php", "/attendance.php"},
		{"https://www.yemapt.org/#/user/growth", "/#/user/growth"},
		{"https://piggo.me/calendar", "/calendar"},
		{"https://demo.test", "/"},
	}
	for _, item := range cases {
		spec := signinTargetSpec{URL: item.url}
		if got := signinSpecPath(spec); got != item.want {
			t.Fatalf("signinSpecPath(%q) = %q, want %q", item.url, got, item.want)
		}
	}
}

// TestSigninSpecsForSpecialSites 验证两类特殊形态的声明式配置没被写错。
func TestSigninSpecsForSpecialSites(t *testing.T) {
	// 好大：AJAX 接口，POST action=sign_in，必须带 X-Requested-With 才会被当成 AJAX 处理。
	hdarea, ok := signinSpecFor("hdarea")
	if !ok {
		t.Fatal("好大（hdarea）没配置签到入口")
	}
	if hdarea.Method != http.MethodPost || hdarea.Body != "action=sign_in" {
		t.Fatalf("好大配置不对: %+v", hdarea)
	}
	if hdarea.Headers["X-Requested-With"] != "XMLHttpRequest" {
		t.Fatalf("好大缺少 X-Requested-With: %+v", hdarea.Headers)
	}
	if hdarea.TokenFromCredential {
		t.Fatal("好大是 Cookie 鉴权，不该走 JWT 分支")
	}

	// sunnypt：Cookie 换 session accessToken 的专用链路（Flow sunny），API 在 api.sunnypt.top。
	sunny, ok := signinSpecFor("sunny")
	if !ok {
		t.Fatal("sunnypt（sunny）没配置签到入口")
	}
	if sunny.Flow != "sunny" || sunny.APIBase != "https://api.sunnypt.top" {
		t.Fatalf("sunnypt 配置不对: %+v", sunny)
	}
	if sunny.URL != "https://sunnypt.top/home" {
		t.Fatalf("sunnypt 签到入口地址不对: %q", sunny.URL)
	}
}

// TestSigninSnapshotForUsesSpec 验证快照口径：能力查清单，状态取能力表的历史记录。
func TestSigninSnapshotForUsesSpec(t *testing.T) {
	// 清单里没有的站：即使旧行里残留 attendance/signed，也要归成 none 并清掉状态。
	stale := signinSnapshotFor(repository.SiteSigninCap{
		SiteCode: "removed-site", Support: signinSupportAttendance, Status: signinStatusSigned,
	}, repository.SiteTaskState{SiteCode: "removed-site", SigninSupport: signinSupportAttendance, SigninStatus: signinStatusSigned})
	if stale.Support != signinSupportNone || stale.Status != signinStatusUnknown || stale.Label != "无签到" {
		t.Fatalf("移出清单的站应归为无签到，实际 %+v", stale)
	}

	// 清单里有、能力表有记录：状态取能力表，路径缺省时用清单路径补齐。
	// 当日状态按 last_sign_at 是否落在今天判定，所以日期要用今天，不能用固定历史日期。
	lastSignAt := time.Now().In(taskLocation()).Format("2006-01-02") + " 08:02:17"
	cap := repository.SiteSigninCap{
		SiteCode: "zmpt", Support: signinSupportAttendance, Status: signinStatusSigned,
		LastSignAt: lastSignAt,
	}
	snapshot := signinSnapshotFor(cap, repository.SiteTaskState{SiteCode: "zmpt"})
	if snapshot.Support != signinSupportAttendance || snapshot.Status != signinStatusSigned {
		t.Fatalf("快照不对: %+v", snapshot)
	}
	if snapshot.Label != "今日已签到" {
		t.Fatalf("label = %q", snapshot.Label)
	}
	if snapshot.Path != signinSpecPath(mustSpecForTest(t, "zmpt")) {
		t.Fatalf("路径没从清单补齐: %q", snapshot.Path)
	}
	if snapshot.LastSignAt != lastSignAt {
		t.Fatalf("上次签到时间没带上: %+v", snapshot)
	}

	// 清单里有、还没执行过：显示「可签到」，不能是「未探测」。
	fresh := signinSnapshotFor(repository.SiteSigninCap{}, repository.SiteTaskState{SiteCode: "zmpt"})
	if fresh.Label != "可签到" {
		t.Fatalf("未执行过的站应显示可签到，实际 %q", fresh.Label)
	}
}

// mustSpecForTest 取清单条目，取不到直接失败（测试辅助）。
func mustSpecForTest(t *testing.T, siteCode string) signinTargetSpec {
	t.Helper()
	spec, ok := signinSpecFor(siteCode)
	if !ok {
		t.Fatalf("%s 没配置签到入口", siteCode)
	}
	return spec
}

// TestSaveSigninStateTracksCounts 验证落库口径：
// 执行次数累加、只有真签成才累加 sign_count、能力为 none 时清掉签到入口与当日状态。
func TestSaveSigninStateTracksCounts(t *testing.T) {
	service, capRepo := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "zmpt", Nickname: "织梦", BaseURL: "https://demo.test"}

	// 第 1 轮：打开签到页，发现今天还没签（不算签到成功）。
	service.saveSigninState(target, signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnsigned,
		Path:    "/attendance.php",
		Message: "可签到",
		Action:  &signinAction{method: http.MethodPost, url: "https://demo.test/attendance.php"},
	}, "", "")
	cap1, err := capRepo.GetBySiteCode("zmpt")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if cap1.ProbeCount != 1 || cap1.Method != http.MethodPost || cap1.Path != "/attendance.php" {
		t.Fatalf("首轮落库不对: %+v", cap1)
	}
	if cap1.SignCount != 0 || cap1.LastResult != "" {
		t.Fatalf("没签成不该计数: %+v", cap1)
	}

	// 第 2 轮：真的签成了。
	service.saveSigninState(target, signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusSigned,
		Path:    "/attendance.php",
	}, "2026-12-01 08:02:17", "success")
	cap2, err := capRepo.GetBySiteCode("zmpt")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if cap2.SignCount != 1 || cap2.LastSignAt != "2026-12-01 08:02:17" || cap2.LastResult != "success" {
		t.Fatalf("签到成功落库不对: %+v", cap2)
	}
	if cap2.ProbeCount != 2 {
		t.Fatalf("ProbeCount 应累计到 2，实际 %d", cap2.ProbeCount)
	}

	// 第 3 轮：同一秒重复写入（手动连点）不重复计数。
	service.saveSigninState(target, signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusSigned,
		Path:    "/attendance.php",
	}, "2026-12-01 08:02:17", "success")
	cap3, err := capRepo.GetBySiteCode("zmpt")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if cap3.SignCount != 1 {
		t.Fatalf("同一次签到不应重复计数，实际 %d", cap3.SignCount)
	}

	// 第 4 轮：站点被移出清单 → 能力降级，入口与当日状态一起清掉。
	service.saveSigninState(target, signinProbe{
		Support: signinSupportNone,
		Message: "未配置签到页",
	}, "", "skip")
	cap4, err := capRepo.GetBySiteCode("zmpt")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if cap4.Support != signinSupportNone || cap4.Status != signinStatusUnknown {
		t.Fatalf("降级后状态不对: %+v", cap4)
	}
	if cap4.Path != "" || cap4.Method != "" {
		t.Fatalf("无签到的站不应留着签到入口: %+v", cap4)
	}
	if cap4.ProbedAt != cap1.ProbedAt || cap4.CreatedAt != cap1.CreatedAt {
		t.Fatalf("审计时间被改写了: %+v", cap4)
	}
	if cap4.LastResult != "skip" {
		t.Fatalf("最近结果应为 skip，实际 %q", cap4.LastResult)
	}
}
