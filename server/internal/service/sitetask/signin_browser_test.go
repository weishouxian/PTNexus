package sitetask

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// 本文件覆盖「浏览器代签」这条链路（OurBits = Cloudflare Turnstile）：
//
//  1. 能认出签到页挂的是 Turnstile（而不是图片验证码），并取出 data-sitekey；
//  2. 撞上 Turnstile 时记成「需浏览器代签」而不是失败，也不反复重试；
//  3. 待代签清单只收「确实需要浏览器、且今天还没签」的站；
//  4. 扩展回报后复查：页面真签成了才记 success，没签成保持待处理并写清原因。

// loadOurbitsTurnstilePage 读取真实签到页样本（未签到 + Turnstile）。
func loadOurbitsTurnstilePage(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "ourbits_attendance_turnstile.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	return string(raw)
}

// TestParseNexusPHPOurbitsTurnstilePage 确认 Turnstile 形态被正确识别。
//
// 这个站值得单测：它虽然是 NexusPHP 的 attendance.php，但表单里既没有 imagehash，
// 也没有提交按钮 —— 只有 cf-turnstile 组件，验证通过后由页面自己的 JS 提交。
// 旧实现会判成「签到页上没有识别到签到表单」，看起来像站点改版了。
func TestParseNexusPHPOurbitsTurnstilePage(t *testing.T) {
	page := loadOurbitsTurnstilePage(t)
	state := parseNexusPHPAttendance("https://ourbits.club/attendance.php", page)

	if !state.Turnstile {
		t.Fatal("Turnstile = false，签到页上的 cf-turnstile 组件没被识别")
	}
	if state.TurnstileSiteKey == "" {
		t.Fatal("TurnstileSiteKey 为空，data-sitekey 没解析出来")
	}
	if !strings.HasPrefix(state.TurnstileSiteKey, "0x") {
		t.Fatalf("TurnstileSiteKey = %q，不像 Cloudflare 的站点密钥", state.TurnstileSiteKey)
	}
	// 未签到的页面不能判成「已签」或「签成」，否则会漏签。
	if state.Succeeded || state.Signed {
		t.Fatalf("未签到页被判成成功：succeeded=%v signed=%v", state.Succeeded, state.Signed)
	}
	// 页面上确实没有可提交的签到表单（字段为空、无按钮）。
	if state.HasForm {
		t.Fatalf("HasForm = true，Turnstile 表单不该被当成可提交表单（action=%q）", state.ActionURL)
	}
}

// TestDetectNexusPHPTurnstileOnlyForTurnstilePages 确认不会把图片验证码站误判成 Turnstile。
func TestDetectNexusPHPTurnstileOnlyForTurnstilePages(t *testing.T) {
	imageCaptchaPage := `<form method="POST" action="attendance.php">
<input type="hidden" name="imagehash" value="abc" />
<img src="image.php?action=regimage&imagehash=abc" />
<input type="text" name="imagestring" />
<input type="submit" value="签到" />
</form>`
	if hit, _ := detectNexusPHPTurnstile(imageCaptchaPage); hit {
		t.Fatal("图片验证码页被判成 Turnstile 了")
	}
	plainPage := `<html><body><p>今天已经签到</p></body></html>`
	if hit, _ := detectNexusPHPTurnstile(plainPage); hit {
		t.Fatal("普通页面被判成 Turnstile 了")
	}
}

// TestSigninNexusPHPOurbitsMarksBrowser 验证：撞上 Turnstile 记「需浏览器代签」，
// 既不记失败（避免计划按重试间隔反复重签），也不记成功（那会漏掉真正该签的一天）。
func TestSigninNexusPHPOurbitsMarksBrowser(t *testing.T) {
	page := loadOurbitsTurnstilePage(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	}))
	defer server.Close()

	service, capRepo := newSigninCapTestService(t)
	pageURL := server.URL + "/attendance.php"
	target := siteTarget{SiteCode: "ourbits", Nickname: "我堡", Cookie: "ourbits_jwt=xxx"}
	spec := signinTargetSpec{URL: pageURL}

	status, message := service.signinNexusPHP(context.Background(), target, spec, pageURL, page)
	if status != "skip" {
		t.Fatalf("status = %q msg = %q，want skip（撞上人机验证不是失败）", status, message)
	}
	if !strings.Contains(message, "Turnstile") && !strings.Contains(message, "浏览器") {
		t.Fatalf("说明文案没讲清是浏览器代签：%q", message)
	}
	cap, err := capRepo.GetBySiteCode("ourbits")
	if err != nil {
		t.Fatalf("读取签到能力失败：%v", err)
	}
	if !cap.BrowserRequired {
		t.Fatal("BrowserRequired = false，扩展拿不到这条待代签记录")
	}
	if cap.LastResult != signinResultBrowser {
		t.Fatalf("LastResult = %q，want %q", cap.LastResult, signinResultBrowser)
	}
	if cap.Status != signinStatusUnsigned {
		t.Fatalf("Status = %q，want unsigned", cap.Status)
	}
}

// TestBrowserSigninTargetsFilters 验证待代签清单的过滤口径：
// 只要「确实需要浏览器」且「今天还没签」的站，别的站一律不进清单。
func TestBrowserSigninTargetsFilters(t *testing.T) {
	service, capRepo := newSigninCapTestService(t)
	today := time.Now().In(taskLocation()).Format("2006-01-02")
	yesterday := time.Now().In(taskLocation()).AddDate(0, 0, -1).Format("2006-01-02") + " 08:00:00"

	seed := []repository.SiteSigninCap{
		// 今天还没签、需要浏览器 → 进清单（ourbits 2026-12-31 已下线签到，改用清单内的 pthive）
		{SiteCode: "pthive", Nickname: "PT Hive", Support: signinSupportAttendance, Status: signinStatusUnsigned, BrowserRequired: true, LastResult: signinResultBrowser},
		// 今天已经签过（浏览器代签成功过） → 不进
		{SiteCode: "baozi", Nickname: "包子", Support: signinSupportAttendance, Status: signinStatusSigned, BrowserRequired: true, LastSignAt: today + " 09:00:00"},
		// 不需要浏览器（服务端自己能签） → 不进
		{SiteCode: "opencd", Nickname: "皇后", Support: signinSupportAttendance, Status: signinStatusUnsigned, BrowserRequired: false},
		// 昨天签过、今天还没签 → 进
		{SiteCode: "xingyunge", Nickname: "星陨阁", Support: signinSupportAttendance, Status: signinStatusUnsigned, BrowserRequired: true, LastSignAt: yesterday},
	}
	for _, item := range seed {
		if err := capRepo.Save(item); err != nil {
			t.Fatalf("写入签到能力失败：%v", err)
		}
	}

	targets, err := service.BrowserSigninTargets()
	if err != nil {
		t.Fatalf("取待代签清单失败：%v", err)
	}
	got := map[string]BrowserSigninTarget{}
	for _, item := range targets {
		got[item.SiteCode] = item
	}
	if _, ok := got["pthive"]; !ok {
		t.Fatal("pthive 应进待代签清单")
	}
	if _, ok := got["xingyunge"]; !ok {
		t.Fatal("xingyunge（昨天签过、今天没签）应进待代签清单")
	}
	if _, ok := got["baozi"]; ok {
		t.Fatal("baozi 今天已签，不该进待代签清单")
	}
	if _, ok := got["opencd"]; ok {
		t.Fatal("opencd 不需要浏览器，不该进待代签清单")
	}
	if !strings.Contains(got["pthive"].URL, "attendance.php") {
		t.Fatalf("代签地址 = %q，应为签到页地址", got["pthive"].URL)
	}
}

// TestVerifyBrowserSigninTurnstileStillPending 验证：扩展打开过页面但站点仍未签上时，
// 保持「需浏览器代签」并写清原因，不要退回成一句笼统的失败。
func TestVerifyBrowserSigninTurnstileStillPending(t *testing.T) {
	page := loadOurbitsTurnstilePage(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	}))
	defer server.Close()

	service, capRepo := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "ourbits", Nickname: "我堡", Cookie: "ourbits_jwt=xxx"}
	spec := signinTargetSpec{URL: server.URL + "/attendance.php"}

	status, message := service.verifyBrowserSigninWithSpec(context.Background(), target, spec)
	if status != signinResultBrowser {
		t.Fatalf("status = %q msg = %q，want %q", status, message, signinResultBrowser)
	}
	if strings.TrimSpace(message) == "" {
		t.Fatal("说明为空，用户看不出为什么还没签上")
	}
	cap, err := capRepo.GetBySiteCode("ourbits")
	if err != nil {
		t.Fatalf("读取签到能力失败：%v", err)
	}
	if !cap.BrowserRequired {
		t.Fatal("BrowserRequired 被清掉了，扩展下次不会再试")
	}
}

// TestVerifyBrowserSigninSuccess 验证：扩展访问后站点确实签上了，复查记 success 并清标记。
func TestVerifyBrowserSigninSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(nexusPHPSuccessPage))
	}))
	defer server.Close()

	service, capRepo := newSigninCapTestService(t)
	if err := capRepo.Save(repository.SiteSigninCap{
		SiteCode:        "ourbits",
		Nickname:        "我堡",
		Support:         signinSupportAttendance,
		Status:          signinStatusUnsigned,
		BrowserRequired: true,
		LastResult:      signinResultBrowser,
	}); err != nil {
		t.Fatalf("写入签到能力失败：%v", err)
	}
	target := siteTarget{SiteCode: "ourbits", Nickname: "我堡", Cookie: "ourbits_jwt=xxx"}
	spec := signinTargetSpec{URL: server.URL + "/attendance.php"}

	status, message := service.verifyBrowserSigninWithSpec(context.Background(), target, spec)
	if status != "success" {
		t.Fatalf("status = %q msg = %q，want success", status, message)
	}
	cap, err := capRepo.GetBySiteCode("ourbits")
	if err != nil {
		t.Fatalf("读取签到能力失败：%v", err)
	}
	if cap.BrowserRequired {
		t.Fatal("签成后 BrowserRequired 应清零，否则扩展每天白开一次标签页")
	}
	if cap.LastResult != "success" || cap.SignCount != 1 {
		t.Fatalf("签到结果没落库：result=%q count=%d", cap.LastResult, cap.SignCount)
	}
	if !strings.HasPrefix(cap.LastSignAt, time.Now().In(taskLocation()).Format("2006-01-02")) {
		t.Fatalf("LastSignAt = %q，应写今天的日期", cap.LastSignAt)
	}
}
