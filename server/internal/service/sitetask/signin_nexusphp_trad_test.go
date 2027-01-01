package sitetask

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParseNexusPHPNiceptTraditionalSignedPage 老师（nicept）是繁体 NexusPHP 语言包：
// 已签页文案是「簽到成功 / 這是您的第 N 次簽到」，旧的简体关键词认不出来，
// 线上表现为「签到页上没有识别到签到表单」fail（实际 GET 已经把签到做了）。
func TestParseNexusPHPNiceptTraditionalSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "nicept_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	state := parseNexusPHPAttendance("https://www.nicept.net/attendance.php", string(raw))
	if !state.Succeeded {
		t.Fatal("Succeeded = false，繁体已签页「簽到成功」没被识别")
	}
	if state.Signed {
		t.Fatal("Signed = true，已签成功页不该同时判成「今日已签到」")
	}
	if state.HasForm {
		t.Fatal("HasForm = true，已签页没有签到表单")
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
	if outcome, decided := classifyNexusPHPLanding(state, true); !decided || outcome != "skip" {
		t.Fatalf("classify(signedToday=true) = %q decided=%v，want skip", outcome, decided)
	}
}

// TestParseNexusPHPDiscfanTraditionalSignedPage 蝶粉（discfan）同样是繁体页；
// 页面上唯一的 form 是全站搜索，不能被当成签到表单。
func TestParseNexusPHPDiscfanTraditionalSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "discfan_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	state := parseNexusPHPAttendance("https://discfan.net/attendance.php", string(raw))
	if !state.Succeeded {
		t.Fatal("Succeeded = false，繁体已签页「簽到成功」没被识别")
	}
	if state.HasForm {
		t.Fatal("HasForm = true，搜索表单被误认成签到表单")
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
}

// TestParseNexusPHPTraditionalUnsignedForm 繁体未签页：按钮文案「簽到」也要能识别表单。
func TestParseNexusPHPTraditionalUnsignedForm(t *testing.T) {
	page := `<html><body><form method="post" action="attendance.php">` +
		`<input type="submit" value="簽到" class="btn" /></form></body></html>`
	state := parseNexusPHPAttendance("https://www.nicept.net/attendance.php", page)
	if !state.HasForm {
		t.Fatal("HasForm = false，繁体「簽到」按钮的签到表单没被识别")
	}
	if state.Succeeded || state.Signed {
		t.Fatalf("Succeeded=%v Signed=%v，未签页不该判成已签", state.Succeeded, state.Signed)
	}
}

// TestParseNexusPHPTraditionalCaptchaError 繁体验证码文案要落进 captcha 分支而不是 fail。
func TestParseNexusPHPTraditionalCaptchaError(t *testing.T) {
	page := `<html><body><p>安全碼不正確，請返回重新簽到。</p></body></html>`
	text := visiblePageText(page)
	if !hasAnyKeyword(text, nexusPHPCaptchaErrorKeywords) {
		t.Fatal("繁体「安全碼」没被验证码错误关键词命中")
	}
	if isNexusPHPSuccessText(text) {
		t.Fatal("验证码错误页不该被当成签到成功")
	}
}
