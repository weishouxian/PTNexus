package sitetask

import (
	"os"
	"path/filepath"
	"testing"
)

// 三月传媒（March，站点代码 march）是 NexusPHP 新版标准签到页（带补签日历）：
//   - 打开 attendance.php 这一下就把签到做完（无验证码）；
//   - 已签/签成页：「签到成功 / 这是您的第 N 次签到，已连续签到 N 天，本次签到获得 N 个魔力值」。
//
// 样本来自 2027-01-01 真站抓取（已签页）。
func TestSigninTargetsMarch(t *testing.T) {
	spec, ok := signinSpecFor("march")
	if !ok {
		t.Fatal("march（三月传媒）未配置签到入口")
	}
	if spec.URL != "https://duckboobee.org/attendance.php" {
		t.Fatalf("march 签到地址不对: %q", spec.URL)
	}
	if spec.Method != "" || spec.Flow != "" {
		t.Fatalf("march 应走通用 NexusPHP 页面链路: %+v", spec)
	}
}

func TestParseNexusPHPMarchSignedPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "march_attendance_signed.html"))
	if err != nil {
		t.Fatalf("读取样本失败：%v", err)
	}
	pageURL := "https://duckboobee.org/attendance.php"
	state := parseNexusPHPAttendance(pageURL, string(raw))
	if !state.Succeeded {
		t.Fatal("Succeeded = false，三月传媒已签页「签到成功」没被识别")
	}
	if state.HasForm {
		t.Fatal("HasForm = true，已签页没有签到表单")
	}
	if state.CaptchaHash != "" || state.Turnstile || state.SlideCheck {
		t.Fatalf("三月传媒签到页无验证：captcha=%q turnstile=%v slide=%v", state.CaptchaHash, state.Turnstile, state.SlideCheck)
	}
	if outcome, decided := classifyNexusPHPLanding(state, false); !decided || outcome != "success" {
		t.Fatalf("classify(signedToday=false) = %q decided=%v，want success", outcome, decided)
	}
	if outcome, decided := classifyNexusPHPLanding(state, true); !decided || outcome != "skip" {
		t.Fatalf("classify(signedToday=true) = %q decided=%v，want skip", outcome, decided)
	}
}
