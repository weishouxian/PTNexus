package sitetask

import (
	"os"
	"path/filepath"
	"testing"
)

// 躺平（TangPT）是 NexusPHP 标准签到页：
//   - 未签页：POST attendance.php 的空表单，按钮「立即签到」（无验证码、无隐藏域）；
//   - 已签页：「签到成功 / 这是您的第 N 次签到，已连续签到 N 天，本次签到获得 N 个魔力值」。
//
// 样本来自 2026-12-30 真站抓取（已签页为实际提交后的响应页）。
func TestSigninTargetsTangpt(t *testing.T) {
	spec, ok := signinSpecFor("tangpt")
	if !ok {
		t.Fatal("tangpt 未配置签到入口")
	}
	if spec.URL != "https://www.tangpt.top/attendance.php" {
		t.Fatalf("tangpt 签到地址不对: %q", spec.URL)
	}
	if spec.Method != "" || spec.Flow != "" {
		t.Fatalf("tangpt 应走通用 NexusPHP 页面链路: %+v", spec)
	}
}

func TestParseNexusPHPTangptUnsignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "tangpt_attendance_unsigned.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	pageURL := "https://www.tangpt.top/attendance.php"
	state := parseNexusPHPAttendance(pageURL, string(raw))
	if !state.HasForm {
		t.Fatal("HasForm = false，躺平未签页的「立即签到」表单没被识别")
	}
	if state.ActionURL != pageURL {
		t.Fatalf("ActionURL = %q，want %q", state.ActionURL, pageURL)
	}
	if state.CaptchaHash != "" || state.Turnstile || state.SlideCheck {
		t.Fatalf("躺平签到页没有验证：captcha=%q turnstile=%v slide=%v", state.CaptchaHash, state.Turnstile, state.SlideCheck)
	}
	if state.Succeeded || state.Signed {
		t.Fatalf("Succeeded=%v Signed=%v，未签页不该判成已签", state.Succeeded, state.Signed)
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); decided {
		t.Fatalf("未签页不该直接定性为 %q", outcome)
	}
}

func TestParseNexusPHPTangptSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "tangpt_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	pageURL := "https://www.tangpt.top/attendance.php"
	state := parseNexusPHPAttendance(pageURL, string(raw))
	if !state.Succeeded {
		t.Fatal("Succeeded = false，躺平已签页「签到成功」没被识别")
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
