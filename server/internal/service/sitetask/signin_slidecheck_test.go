package sitetask

import (
	"os"
	"path/filepath"
	"testing"
)

// pt0ffcc（自由农场）的签到页是站点自研的「滑动认证」门：页面没有签到表单，
// 只有一个拖滑块组件 + slide_check JS，验证通过后 JS 调 set_access_token 拿
// access_token cookie 再 reload。set_access_token 对非浏览器 TLS 指纹一律 CF 520，
// 服务端穿不透，和 Turnstile 一样交给浏览器代签。这组测试确认识别链路不误判。

func TestDetectNexusPHPSlideCheck(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "pt0ffcc_slide_check.html"))
	if err != nil {
		t.Fatalf("读取滑动验证页样本失败: %v", err)
	}
	page := string(raw)
	if !detectNexusPHPSlideCheck(page) {
		t.Fatal("pt0ffcc 滑动认证页应识别为 slide-check")
	}
	// ourbits Turnstile 页不能误判成滑动验证（两者都走浏览器代签但检测条件不同）。
	turnstileRaw, err := os.ReadFile(filepath.Join("testdata", "ourbits_attendance_turnstile.html"))
	if err != nil {
		t.Fatalf("读取 ourbits turnstile 样本失败: %v", err)
	}
	if detectNexusPHPSlideCheck(string(turnstileRaw)) {
		t.Fatal("ourbits Turnstile 页不应识别为 slide-check")
	}
	// 空页面不命中。
	if detectNexusPHPSlideCheck("") {
		t.Fatal("空页面不应识别为 slide-check")
	}
}

func TestParseNexusPHPSlideCheckPage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "pt0ffcc_slide_check.html"))
	if err != nil {
		t.Fatalf("读取滑动验证页样本失败: %v", err)
	}
	state := parseNexusPHPAttendance("https://pt.0ff.cc/attendance.php", string(raw))
	if !state.SlideCheck {
		t.Fatal("SlideCheck 应为 true")
	}
	if state.HasForm {
		t.Fatal("滑动验证页不应有签到表单")
	}
	if state.Turnstile {
		t.Fatal("滑动验证页不应误判为 Turnstile")
	}
	if state.Succeeded || state.Signed {
		t.Fatal("滑动验证页不应被判成已签/成功")
	}
	// classifyNexusPHPLanding 对滑动页应返回 decided=false，
	// 让主流程走到 SlideCheck 分流而不是被提前判 fail/skip。
	if outcome, decided := classifyNexusPHPLanding(state, false); decided {
		t.Fatalf("滑动页不应被 classifyNexusPHPLanding 提前判定，got outcome=%s", outcome)
	}
}
