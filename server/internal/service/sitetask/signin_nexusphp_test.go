package sitetask

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// 本测试覆盖 NexusPHP 签到链路（signin_nexusphp.go）的四类真实形态：
//  1. 带图形验证码的签到页：先抓图识别再提交，站点认了才算签成；
//  2. 验证码没过：必须重新打开签到页拿新 hash 再签（旧 hash 已被站点删掉）；
//  3. 没验证码的站：GET 签到页就把签到做了，要判成「本次签成」而不是「今日已签」；
//  4. 已经签过 / 页面没有表单：前者 skip，后者 fail。
//
// 这些判定都来自 nexusphp-php8 的 public/attendance.php 与 ImageCaptchaDriver 的实际行为。

const nexusPHPSuccessPage = `<html><body><table class="main"><tr><td class="text">
<h2>签到成功</h2>
<p>这是您的第 <b>12</b> 次签到，已连续签到 <b>3</b> 天，本次签到获得 <b>25</b> 个魔力值。</p>
</td></tr></table></body></html>`

const nexusPHPAlreadySignedPage = `<html><body><table class="main"><tr><td class="text">
<b>抱歉</b><p>您今天已经签到过了，请勿重复刷新。</p>
</td></tr></table></body></html>`

const nexusPHPCaptchaErrorPage = `<html><body><table class="main"><tr><td class="text">
<p>输入的安全码不正确，<a href="attendance.php">请点击这里重新签到</a></p>
</td></tr></table></body></html>`

const nexusPHPNoFormPage = `<html><body><table class="main"><tr><td class="text">
<p>今天心情不错</p>
</td></tr></table></body></html>`

// nexusPHPCaptchaFormPage 拼一张跟 NexusPHP 同构的签到表单页（验证码 + 立即签到按钮）。
func nexusPHPCaptchaFormPage(hash string) string {
	return `<html><body><table class="main"><tr><td class="text">
<form method="post" action="" style="display: inline-block;">
<table border="0" cellpadding="5">
<tr><td class="rowhead">验证码</td><td align="left"><img src="image.php?action=regimage&imagehash=` + hash + `" border="0" alt="CAPTCHA" /></td></tr>
<tr><td class="rowhead">验证码</td><td align="left"><input type="text" name="imagestring" value="" /><input type="hidden" name="imagehash" value="` + hash + `" /></td></tr>
<tr><td class="toolbox" colspan="2" align="center"><input type="submit" value="立即签到" class="btn" /></td></tr>
</table>
</form>
</td></tr></table></body></html>`
}

// TestParseNexusPHPAttendanceCaptchaForm 验证验证码表单能被完整解析：
// 表单地址（action 为空要落回签到页）、imagehash、验证码图片地址都要拿到。
func TestParseNexusPHPAttendanceCaptchaForm(t *testing.T) {
	pageURL := "https://demo.test/attendance.php"
	state := parseNexusPHPAttendance(pageURL, nexusPHPCaptchaFormPage("abc123"))
	if !state.HasForm {
		t.Fatal("验证码表单没被识别出来")
	}
	if state.Signed || state.Succeeded {
		t.Fatalf("表单页不该判成已签：signed=%v succeeded=%v", state.Signed, state.Succeeded)
	}
	if state.ActionURL != pageURL {
		t.Fatalf("action = %q, want %q（action 为空要回落到签到页）", state.ActionURL, pageURL)
	}
	if state.CaptchaHash != "abc123" {
		t.Fatalf("captcha hash = %q", state.CaptchaHash)
	}
	wantImage := "https://demo.test/image.php?action=regimage&imagehash=abc123"
	if state.CaptchaURL != wantImage {
		t.Fatalf("captcha url = %q, want %q", state.CaptchaURL, wantImage)
	}
}

// TestParseNexusPHPAttendanceState 验证三种文案判定：成功页 / 已签到页 / 空白页。
func TestParseNexusPHPAttendanceState(t *testing.T) {
	if state := parseNexusPHPAttendance("https://demo.test/attendance.php", nexusPHPSuccessPage); !state.Succeeded {
		t.Fatal("成功页没判成签成")
	}
	if state := parseNexusPHPAttendance("https://demo.test/attendance.php", nexusPHPAlreadySignedPage); !state.Signed {
		t.Fatal("已签到页没判成已签")
	}
	if state := parseNexusPHPAttendance("https://demo.test/attendance.php", nexusPHPNoFormPage); state.Signed || state.Succeeded || state.HasForm {
		t.Fatalf("普通页不该有任何签到状态：%+v", state)
	}
}

// TestIsNexusPHPAttendancePage 验证分流判据。
func TestIsNexusPHPAttendancePage(t *testing.T) {
	if !isNexusPHPAttendancePage("https://demo.test/attendance.php", nexusPHPNoFormPage) {
		t.Fatal("attendance.php 必须走 NexusPHP 链路")
	}
	if !isNexusPHPAttendancePage("https://demo.test/sign_in.php", nexusPHPCaptchaFormPage("h1")) {
		t.Fatal("带 imagehash 的页面必须走 NexusPHP 链路")
	}
	if isNexusPHPAttendancePage("https://demo.test/calendar", `<html><body><button>签到</button></body></html>`) {
		t.Fatal("非 NexusPHP 页面不能误判进来")
	}
}

// captchaStub 是一个「发验证码、认验证码」的假站点。
type captchaStub struct {
	server    *httptest.Server
	code      string
	frames    [][]byte
	hashSeq   int32
	imageSeq  int32
	postCount int32
	// rejectFirstPost 为 true 时，第一次提交一律回「安全码不正确」（模拟识别错误）。
	rejectFirstPost bool
	// currentHash 是当前这一轮页面发出的 imagehash（站点只认这一对）。
	currentHash atomic.Value
	// lastPosted 是最后一次提交收到的字段（用于断言 imagehash/imagestring 对得上）。
	lastPosted string
}

func newCaptchaStub(t *testing.T, code string, rejectFirstPost bool) *captchaStub {
	t.Helper()
	stub := &captchaStub{
		code:            code,
		rejectFirstPost: rejectFirstPost,
		frames: [][]byte{
			renderCaptchaFrame(t, code, 200, 50, 300, 101),
			renderCaptchaFrame(t, code, 200, 50, 300, 102),
			renderCaptchaFrame(t, code, 200, 50, 300, 103),
		},
	}
	stub.currentHash.Store("")
	mux := http.NewServeMux()
	mux.HandleFunc("/attendance.php", func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet {
			// 站点每次渲染签到页都会 issue 一条新记录（旧 hash 只在提交时删）。
			hash := fmt.Sprintf("hash-%d", atomic.AddInt32(&stub.hashSeq, 1))
			stub.currentHash.Store(hash)
			_, _ = writer.Write([]byte(nexusPHPCaptchaFormPage(hash)))
			return
		}
		attempt := atomic.AddInt32(&stub.postCount, 1)
		_ = request.ParseForm()
		hash := request.PostForm.Get("imagehash")
		solved := request.PostForm.Get("imagestring")
		stub.lastPosted = hash + ":" + solved
		expected, _ := stub.currentHash.Load().(string)
		reject := stub.rejectFirstPost && attempt == 1
		if reject || hash != expected || solved != stub.code {
			_, _ = writer.Write([]byte(nexusPHPCaptchaErrorPage))
			return
		}
		_, _ = writer.Write([]byte(nexusPHPSuccessPage))
	})
	mux.HandleFunc("/image.php", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		index := int(atomic.AddInt32(&stub.imageSeq, 1)) % len(stub.frames)
		_, _ = writer.Write(stub.frames[index])
	})
	stub.server = httptest.NewServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

// captchaStubPage 打开假站点的签到页，模拟调度器「先取页面再执行」。
func captchaStubPage(t *testing.T, pageURL string) string {
	t.Helper()
	resp, err := http.Get(pageURL)
	if err != nil {
		t.Fatalf("GET 签到页失败：%v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取签到页失败：%v", err)
	}
	return string(body)
}

// TestSigninNexusPHPWithCaptcha 验证「识别验证码 → 提交 → 站点认了」的完整链路。
func TestSigninNexusPHPWithCaptcha(t *testing.T) {
	const code = "ABC123"
	stub := newCaptchaStub(t, code, false)
	pageURL := stub.server.URL + "/attendance.php"
	target := siteTarget{SiteCode: "demo", Nickname: "演示站", Cookie: "c_secure_uid=1"}
	service := &Service{}

	page := captchaStubPage(t, pageURL)
	status, message := service.signinNexusPHP(context.Background(), target, signinTargetSpec{URL: pageURL}, pageURL, page)
	if status != "success" {
		t.Fatalf("status = %q msg = %q, want success", status, message)
	}
	if got := atomic.LoadInt32(&stub.postCount); got != 1 {
		t.Fatalf("post 次数 = %d, want 1", got)
	}
	if !strings.HasSuffix(stub.lastPosted, ":"+code) {
		t.Fatalf("提交的验证码 = %q, want %q", stub.lastPosted, code)
	}
}

// TestSigninNexusPHPRetryAfterCaptchaFailure 验证验证码没过时：
// 必须重新打开签到页拿新 hash 再签，第二轮 hash 也得跟着换。
func TestSigninNexusPHPRetryAfterCaptchaFailure(t *testing.T) {
	const code = "PRM789"
	stub := newCaptchaStub(t, code, true)
	pageURL := stub.server.URL + "/attendance.php"
	target := siteTarget{SiteCode: "demo", Nickname: "演示站", Cookie: "c_secure_uid=1"}
	service := &Service{}

	page := captchaStubPage(t, pageURL)
	status, message := service.signinNexusPHP(context.Background(), target, signinTargetSpec{URL: pageURL}, pageURL, page)
	if status != "success" {
		t.Fatalf("status = %q msg = %q, want success", status, message)
	}
	if got := atomic.LoadInt32(&stub.postCount); got != 2 {
		t.Fatalf("post 次数 = %d, want 2（第一次失败后要重试一次）", got)
	}
	// 重试时必须用新的 imagehash，不能拿着已被站点删掉的旧 hash 再交一次。
	if !strings.HasPrefix(stub.lastPosted, "hash-2:") {
		t.Fatalf("第二次提交用的 hash = %q, want hash-2", stub.lastPosted)
	}
}

// TestSigninNexusPHPGetAutoSigned 验证没有验证码的站：
// GET 签到页这一下站点就把签到做了（attendance.php 的行为），要记成「本次签成」。
func TestSigninNexusPHPGetAutoSigned(t *testing.T) {
	pageURL := "https://demo.test/attendance.php"
	target := siteTarget{SiteCode: "demo", Nickname: "演示站", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinNexusPHP(context.Background(), target, signinTargetSpec{URL: pageURL}, pageURL, nexusPHPSuccessPage)
	if status != "success" {
		t.Fatalf("status = %q msg = %q, want success", status, message)
	}
}

// TestSigninNexusPHPAlreadySigned 验证已签到页只算 skip，不重复打卡。
func TestSigninNexusPHPAlreadySigned(t *testing.T) {
	pageURL := "https://demo.test/attendance.php"
	target := siteTarget{SiteCode: "demo", Nickname: "演示站", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinNexusPHP(context.Background(), target, signinTargetSpec{URL: pageURL}, pageURL, nexusPHPAlreadySignedPage)
	if status != "skip" {
		t.Fatalf("status = %q msg = %q, want skip", status, message)
	}
	if !strings.Contains(message, "已签到") {
		t.Fatalf("message = %q，应说明今日已签", message)
	}
}

// TestSigninNexusPHPNoForm 验证页面上找不到签到表单时给明确失败原因（而不是静默成功）。
func TestSigninNexusPHPNoForm(t *testing.T) {
	pageURL := "https://demo.test/attendance.php"
	target := siteTarget{SiteCode: "demo", Nickname: "演示站", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinNexusPHP(context.Background(), target, signinTargetSpec{URL: pageURL}, pageURL, nexusPHPNoFormPage)
	if status != "fail" {
		t.Fatalf("status = %q, want fail", status)
	}
	if !strings.Contains(message, "签到表单") {
		t.Fatalf("message = %q，应说明没找到签到表单", message)
	}
}

// TestParseNexusPHPBaoziSignedPage 用包子站（p.t-baozi.cc）的真实已签页面回归。
//
// 这个站值得单测：它跟 Laravel 版同源但换了整套皮肤（attendance-hero 那套 class），
// 并且全站注入了一个 type=submit 的 AI 助手表单 —— 正好检验两件事：
//  1. 定制皮肤的「这是您的第 N 次签到」文案仍被判成签到成功；
//  2. 页面上的 AI 助手表单不会被误当成签到表单提交（否则会往聊天框发签到字段）。
func TestParseNexusPHPBaoziSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "baozi_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	pageURL := "https://p.t-baozi.cc/attendance.php"
	state := parseNexusPHPAttendance(pageURL, string(raw))

	if !state.Succeeded {
		t.Fatalf("Succeeded = false，定制皮肤的签到成功文案没被识别")
	}
	if state.Signed {
		t.Fatalf("Signed = true，成功页不该同时判成「今日已签到」文案")
	}
	if state.HasForm {
		t.Fatalf("HasForm = true，页面上的 AI 助手表单被误判成签到表单（action=%q）", state.ActionURL)
	}
	// 本机记录里今天没签过 → 打开页面这一下就是本次签成（attendance.php:49 的 GET 顺手签到）。
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
	// 本机记录里今天签过 → 同一个成功页只能是「今日已签到」，不能重复记一次 success。
	if outcome, decided := classifyNexusPHPLanding(state, true); !decided || outcome != "skip" {
		t.Fatalf("classify(signedToday=true) = %q decided=%v，want skip", outcome, decided)
	}
}

// TestParseNexusPHPHtptSignedPage 用海棠（www.htpt.cc）已签页的真实片段回归。
//
// 海棠是自定义每日签到页（日历 + 连续签到 + 补签卡），已签时只写「今日已签到 ✓」，
// 没有标准页的「这是您的第 N 次签到」，也不是任何一条旧已签文案；漏掉它会把
// 「已签」判成「没认出成功」，先记 fail。
func TestParseNexusPHPHtptSignedPage(t *testing.T) {
	page := `<html><body><table><tr><td align='center'>` +
		`<span style='font-size:16px;color:#1e7e34;'><b>今日已签到 &#10003;</b>（连续 1 天，今日获得 10 魔力值）</span>` +
		`</td></tr></table></body></html>`
	pageURL := "https://www.htpt.cc/attendance.php"
	state := parseNexusPHPAttendance(pageURL, page)
	if !state.Succeeded {
		t.Fatalf("Succeeded = false，「今日已签到」文案没被识别成已签")
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
	if outcome, decided := classifyNexusPHPLanding(state, true); !decided || outcome != "skip" {
		t.Fatalf("classify(signedToday=true) = %q decided=%v，want skip", outcome, decided)
	}
}

// TestSigninTargetsHtpt 确认海棠站在签到清单里（清单是唯一的能力来源）。
func TestSigninTargetsHtpt(t *testing.T) {
	spec, ok := signinSpecFor("htpt")
	if !ok {
		t.Fatalf("signinSpecFor(htpt) 未命中，整站会被判成不可签到")
	}
	if !strings.Contains(spec.URL, "attendance.php") {
		t.Fatalf("海棠签到入口 = %q，应为 attendance.php", spec.URL)
	}
}

// TestParseNexusPHPPTHiveSignedPage 用 PT Hive（pthive.site）已签页真实片段回归。
//
// 它是 TCloud 主题 NexusPHP（v1.9+）：已签页是「签到成功 / 这是您的第 N 次签到…蜂蜜」+
// 签到日历（FullCalendar），页面里没有标准表单；未签页是 attendance.php 的表单 POST
// （带 imagehash/imagestring 验证码字段，由 NexusPHP 通用链路处理）。
func TestParseNexusPHPPTHiveSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "pthive_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	pageURL := "https://pthive.site/attendance.php"
	state := parseNexusPHPAttendance(pageURL, string(raw))
	if !state.Succeeded {
		t.Fatalf("Succeeded = false，PT Hive 已签页没被识别成签到成功")
	}
	if state.Signed {
		t.Fatalf("Signed = true，成功页不该同时判成「今日已签到」文案")
	}
	if state.HasForm {
		t.Fatalf("HasForm = true，已签页没有签到表单（action=%q）", state.ActionURL)
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
	if outcome, decided := classifyNexusPHPLanding(state, true); !decided || outcome != "skip" {
		t.Fatalf("classify(signedToday=true) = %q decided=%v，want skip", outcome, decided)
	}
}

// TestParseNexusPHPPTHiveUnsignedForm 验证 PT Hive 未签页的 TCloud 表单能被解析：
// 表单 POST 到 attendance.php，带 imagehash/imagestring 与标准验证码图地址。
func TestParseNexusPHPPTHiveUnsignedForm(t *testing.T) {
	const hash = "2f5a1b3c4d5e6f708192a3b4c5d6e7f8"
	page := `<html><body class="console" data-page="attendance"><div id="outer"><table class="main"><tr><td class="embedded">` +
		`<div class="tc-at-hero"><div class="tc-at-hero-body"><div class="tc-at-hero-t">今日签到</div>` +
		`<p class="tc-at-hero-d">今日还未签到，点击下方按钮完成签到。</p></div></div>` +
		`<form method="post" action="attendance.php">` +
		`<input type="hidden" name="imagehash" value="` + hash + `" />` +
		`<input type="text" name="imagestring" value="" autocomplete="off" />` +
		`<img src="image.php?action=regimage&imagehash=` + hash + `&secret=abc" border="0" alt="CAPTCHA" />` +
		`<button type="submit" class="tc-attbtn">签到</button>` +
		`</form></td></tr></table></div></body></html>`
	pageURL := "https://pthive.site/attendance.php"
	state := parseNexusPHPAttendance(pageURL, page)
	if !state.HasForm {
		t.Fatal("HasForm = false，未签页的签到表单没被识别")
	}
	if state.ActionURL != pageURL {
		t.Fatalf("ActionURL = %q，want %q", state.ActionURL, pageURL)
	}
	if state.CaptchaHash != hash {
		t.Fatalf("CaptchaHash = %q，want %q", state.CaptchaHash, hash)
	}
	if !strings.Contains(state.CaptchaURL, "image.php?action=regimage") || !strings.Contains(state.CaptchaURL, hash) {
		t.Fatalf("CaptchaURL = %q，应指向 image.php?action=regimage 并带 hash", state.CaptchaURL)
	}
	if state.Succeeded || state.Signed {
		t.Fatalf("未签页不该被判成 success/skip：Succeeded=%v Signed=%v", state.Succeeded, state.Signed)
	}
}

// TestSigninTargetsPTHive 确认 PT Hive 在签到清单里（清单是唯一的能力来源）。
func TestSigninTargetsPTHive(t *testing.T) {
	spec, ok := signinSpecFor("pthive")
	if !ok {
		t.Fatalf("signinSpecFor(pthive) 未命中，整站会被判成不可签到")
	}
	if !strings.Contains(spec.URL, "pthive.site/attendance.php") {
		t.Fatalf("PT Hive 签到入口 = %q，应为 https://pthive.site/attendance.php", spec.URL)
	}
	if got := signinSupportOf("pthive"); got != signinSupportAttendance {
		t.Fatalf("signinSupportOf(pthive) = %q，want %q", got, signinSupportAttendance)
	}
}

// TestParseNexusPHPDstudioSignedPage 用 DS（dstudio.me，site=DS）已签页真实片段回归。
//
// 它是 NexusPHP 签到日历皮肤（ModernLight）：已签页是「签到成功 / 这是您的第 N 次签到…魔力值」+
// 签到日历（FullCalendar + attendanceRetroactive 补签），页面里没有表单；未签页是
// attendance.php 的 standard 表单（见 TestParseNexusPHPDstudioUnsignedForm）。
func TestParseNexusPHPDstudioSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "dstudio_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	pageURL := "https://dstudio.me/attendance.php"
	state := parseNexusPHPAttendance(pageURL, string(raw))
	if !state.Succeeded {
		t.Fatalf("Succeeded = false，DS 已签页没被识别成签到成功")
	}
	if state.Signed {
		t.Fatalf("Signed = true，已签成功页不该同时判成「今日已签到」文案")
	}
	if state.HasForm {
		t.Fatalf("HasForm = true，已签页没有签到表单（action=%q）", state.ActionURL)
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
	if outcome, decided := classifyNexusPHPLanding(state, true); !decided || outcome != "skip" {
		t.Fatalf("classify(signedToday=true) = %q decided=%v，want skip", outcome, decided)
	}
}

// TestParseNexusPHPDstudioUnsignedForm 验证 DS 未签页的 standard 表单能被解析：
// 表单 POST 到 attendance.php，无验证码时只有提交按钮。
func TestParseNexusPHPDstudioUnsignedForm(t *testing.T) {
	page := `<html><body class="page-attendance">` +
		`<section class="attendance-page"><div class="attendance-shell">` +
		`<div style="margin-top: 20px; text-align: center;">` +
		`<form method="post" action="attendance.php" style="display: inline-block;">` +
		`<table border="0" cellpadding="5">` +
		`<tr><td class="toolbox" colspan="2" align="center"><input type="submit" value="签到" class="btn" /></td></tr>` +
		`</table></form></div></div></section></body></html>`
	pageURL := "https://dstudio.me/attendance.php"
	state := parseNexusPHPAttendance(pageURL, page)
	if !state.HasForm {
		t.Fatal("HasForm = false，未签页的签到表单没被识别")
	}
	if state.ActionURL != pageURL {
		t.Fatalf("ActionURL = %q，want %q", state.ActionURL, pageURL)
	}
	if state.CaptchaHash != "" || state.CaptchaURL != "" {
		t.Fatalf("无验证码页不该有验证码字段：hash=%q url=%q", state.CaptchaHash, state.CaptchaURL)
	}
	if state.Succeeded || state.Signed {
		t.Fatalf("未签页不该被判成 success/skip：Succeeded=%v Signed=%v", state.Succeeded, state.Signed)
	}
}

// TestSigninTargetsDstudio 确认 DS（dstudio.me，站点码是大写 DS）在签到清单里且匹配大小写不敏感。
func TestSigninTargetsDstudio(t *testing.T) {
	spec, ok := signinSpecFor("DS")
	if !ok {
		t.Fatalf("signinSpecFor(DS) 未命中，整站会被判成不可签到")
	}
	if !strings.Contains(spec.URL, "dstudio.me/attendance.php") {
		t.Fatalf("DS 签到入口 = %q，应为 https://dstudio.me/attendance.php", spec.URL)
	}
	if got := signinSupportOf("ds"); got != signinSupportAttendance {
		t.Fatalf("signinSupportOf(ds) = %q，want %q", got, signinSupportAttendance)
	}
}

// TestSigninTargetsBaozi 确认包子站在签到清单里（清单是唯一的能力来源，漏了就等于「不可签到」）。
func TestSigninTargetsBaozi(t *testing.T) {
	spec, ok := signinSpecFor("baozi")
	if !ok {
		t.Fatalf("signinSpecFor(baozi) 未命中，整站会被判成不可签到")
	}
	if !strings.Contains(spec.URL, "attendance.php") {
		t.Fatalf("包子站签到入口 = %q，应为 attendance.php", spec.URL)
	}
	if got := signinSupportOf("baozi"); got != signinSupportAttendance {
		t.Fatalf("signinSupportOf(baozi) = %q，want %q", got, signinSupportAttendance)
	}
}

// TestParseNexusPHPNextAttendanceNotSuccess 验证「下次签到」这类提示语不会被当成签到成功。
//
// 这条是真实风险：早期实现把「次签到」当成功关键词做子串匹配，
// 页面上任何「下次签到时间：明天 00:00」都会命中，导致该签的站一次都不签。
func TestParseNexusPHPNextAttendanceNotSuccess(t *testing.T) {
	page := `<html><body><div><p>下次签到时间：明天 00:00 之后</p></div></body></html>`
	state := parseNexusPHPAttendance("https://demo.test/attendance.php", page)
	if state.Succeeded {
		t.Fatal("「下次签到」被误判成签到成功（会漏签）")
	}
	if state.Signed {
		t.Fatal("「下次签到」不该判成今日已签")
	}
}

// TestParseNexusPHPEnglishPages 验证英文语言包（lang/en/lang_attendance.php）的两种页面。
func TestParseNexusPHPEnglishPages(t *testing.T) {
	success := `<html><body><h2>Success</h2><p>You have already attended <b>12</b> days, Continuous <b>3</b> days, this time you will get <b>25</b> bonus.</p></body></html>`
	state := parseNexusPHPAttendance("https://demo.test/attendance.php", success)
	if !state.Succeeded {
		t.Fatal("英文成功页没判成签成")
	}
	// 英文成功页正文含 "already attended"，不能因为 signed 关键词写宽了而两边都命中。
	if state.Signed {
		t.Fatal("英文成功页被误判成「今日已签到」")
	}
	signed := `<html><body><b>Sorry</b><p>You have already attend, no refresh please.</p></body></html>`
	if state := parseNexusPHPAttendance("https://demo.test/attendance.php", signed); !state.Signed {
		t.Fatal("英文已签页没判成今日已签")
	}
}
