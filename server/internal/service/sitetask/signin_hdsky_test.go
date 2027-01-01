package sitetask

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// 本测试覆盖 HDSky 弹框签到链路（signin_hdsky.go）：
//  1. 首页解析：未签 = 有 id="showup" 链接，已签 = 服务端渲染的「已签到」；
//  2. showup.php 的 JSON 响应三态（成功 / 验证码错 / 其它失败）；
//  3. 端到端：首页 → image_code_ajax.php 取 hash → image.php 三帧投票还原验证码
//     （150×40 画布）→ showup.php 提交；以及验证码错一次后换新 hash 重试；
//  4. 已签首页直接 skip、没有签到入口直接 fail。

const hdskyUnsignedIndex = `<html><head><script src="common.js?55"></script></head><body>
<td class="bottom" align="left"><span class="medium">欢迎回来, <a href="userdetails.php?id=1">user</a>
[<a href="logout.php">退出</a>] 魔力值：718,802.5 0 [<a id="showup" style="cursor:pointer">签到</a>]
</span></td></body></html>`

const hdskySignedIndex = `<html><head><script src="common.js?55"></script></head><body>
<td class="bottom" align="left"><span class="medium">欢迎回来, <a href="userdetails.php?id=1">user</a>
[<a href="logout.php">退出</a>] 魔力值：718,822.5 0 [已签到]
</span></td></body></html>`

func TestParseHDSkyLanding(t *testing.T) {
	unsigned := parseHDSkyLanding(hdskyUnsignedIndex)
	if unsigned.Signed || !unsigned.HasShowup {
		t.Fatalf("未签首页解析错误：%+v", unsigned)
	}
	signed := parseHDSkyLanding(hdskySignedIndex)
	if !signed.Signed || signed.HasShowup {
		t.Fatalf("已签首页解析错误：%+v", signed)
	}
}

func TestParseHDSkyShowupResponse(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		outcome string
		message string
	}{
		{"成功(数字魔力)", `{"success":true,"message":20}`, "success", "签到成功（+20 魔力）"},
		{"成功(字符串魔力)", `{"success":true,"message":"18"}`, "success", "签到成功（+18 魔力）"},
		{"成功无魔力", `{"success":true}`, "success", "签到成功"},
		{"验证码错", `{"success":false,"message":"invalid_imagehash"}`, "captcha", "invalid_imagehash"},
		{"其它失败", `{"success":false,"message":"今天已经签过了"}`, "fail", "今天已经签过了"},
		{"非JSON", `<html>oops</html>`, "fail", "签到结果无法确认"},
	}
	for _, tc := range cases {
		outcome, message := parseHDSkyShowupResponse(tc.body)
		if outcome != tc.outcome || !strings.Contains(message, tc.message) {
			t.Errorf("%s: got (%q, %q)，期望 (%q, 含 %q)", tc.name, outcome, message, tc.outcome, tc.message)
		}
	}
}

func TestSigninTargetsHDSky(t *testing.T) {
	spec, ok := signinSpecFor("hdsky")
	if !ok {
		t.Fatal("hdsky 未登记到签到清单")
	}
	if spec.Flow != "hdsky" {
		t.Fatalf("hdsky Flow=%q，期望 hdsky", spec.Flow)
	}
	if !strings.Contains(spec.URL, "hdsky.me/index.php") {
		t.Fatalf("hdsky URL=%q，期望指向首页", spec.URL)
	}
	if signinSupportOf("hdsky") != signinSupportAttendance {
		t.Fatal("hdsky 签到能力应为 attendance")
	}
}

// TestSolveHDSkyCaptcha 验证 150×40 画布的 HDSky 验证码能被同一套位图还原算法认出。
func TestSolveHDSkyCaptcha(t *testing.T) {
	frames := make([][]byte, 0, 3)
	for _, name := range []string{"hdsky_captcha_1.png", "hdsky_captcha_2.png", "hdsky_captcha_3.png"} {
		raw, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", name, err)
		}
		frames = append(frames, raw)
	}
	code, confidence, err := solveNexusPHPCaptcha(frames)
	if err != nil {
		t.Fatalf("验证码还原失败：%v", err)
	}
	if code != "N939BF" {
		t.Fatalf("验证码还原为 %q，期望 N939BF", code)
	}
	if confidence < 0.9 {
		t.Fatalf("置信度 %.2f 偏低", confidence)
	}
}

// hdskyStub 是模拟 HDSky 的假站点：image_code_ajax.php 发 hash，image.php 按帧序号
// 轮流出 testdata 里那三张同 hash 的验证码图，showup.php 校验验证码后回 JSON。
type hdskyStub struct {
	server       *httptest.Server
	frameIndex   atomic.Int32
	codeCalls    atomic.Int32
	showupCalls  atomic.Int32
	wrongFirst   bool // 第一次提交故意回 invalid_imagehash，测「换 hash 重试」
	gotImageHash atomic.Value
	gotCaptcha   atomic.Value
}

func newHDSkyStub(t *testing.T, wrongFirst bool) *hdskyStub {
	t.Helper()
	stub := &hdskyStub{wrongFirst: wrongFirst}
	frames := make([][]byte, 0, 3)
	for _, name := range []string{"hdsky_captcha_1.png", "hdsky_captcha_2.png", "hdsky_captcha_3.png"} {
		raw, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", name, err)
		}
		frames = append(frames, raw)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/index.php", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(hdskyUnsignedIndex))
	})
	mux.HandleFunc("/image_code_ajax.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.FormValue("action") != "new" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		call := stub.codeCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"code":"hash` + string(rune('0'+call)) + `0000000000000000000000000000"}`))
	})
	mux.HandleFunc("/image.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("action") != "regimage" || r.URL.Query().Get("imagehash") == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		idx := int(stub.frameIndex.Add(1)-1) % len(frames)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(frames[idx])
	})
	mux.HandleFunc("/showup.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		call := stub.showupCalls.Add(1)
		hash := r.FormValue("imagehash")
		code := r.FormValue("imagestring")
		stub.gotImageHash.Store(hash)
		stub.gotCaptcha.Store(code)
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("action") != "showup" {
			_, _ = w.Write([]byte(`{"success":false,"message":"bad_action"}`))
			return
		}
		if stub.wrongFirst && call == 1 {
			_, _ = w.Write([]byte(`{"success":false,"message":"invalid_imagehash"}`))
			return
		}
		if code != "N939BF" || !strings.HasPrefix(hash, "hash") {
			_, _ = w.Write([]byte(`{"success":false,"message":"invalid_imagehash"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"message":20}`))
	})
	stub.server = httptest.NewServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

func TestSigninHDSkySuccess(t *testing.T) {
	stub := newHDSkyStub(t, false)
	pageURL := stub.server.URL + "/index.php"
	target := siteTarget{SiteCode: "hdsky", Nickname: "天空", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinHDSky(context.Background(), target, signinTargetSpec{URL: pageURL, Flow: "hdsky"}, pageURL, hdskyUnsignedIndex)
	if status != "success" {
		t.Fatalf("期望 success，实际 (%q, %q)", status, message)
	}
	if !strings.Contains(message, "+20 魔力") {
		t.Fatalf("成功说明缺少魔力值：%q", message)
	}
	if stub.codeCalls.Load() != 1 || stub.showupCalls.Load() != 1 {
		t.Fatalf("请求次数不对：code=%d showup=%d", stub.codeCalls.Load(), stub.showupCalls.Load())
	}
	if got := stub.gotCaptcha.Load(); got != "N939BF" {
		t.Fatalf("提交的验证码=%v，期望 N939BF", got)
	}
	if got := stub.gotImageHash.Load(); !strings.HasPrefix(got.(string), "hash1") {
		t.Fatalf("提交的 imagehash=%v，期望来自 image_code_ajax", got)
	}
}

func TestSigninHDSkyRetryAfterWrongCaptcha(t *testing.T) {
	stub := newHDSkyStub(t, true)
	pageURL := stub.server.URL + "/index.php"
	target := siteTarget{SiteCode: "hdsky", Nickname: "天空", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinHDSky(context.Background(), target, signinTargetSpec{URL: pageURL, Flow: "hdsky"}, pageURL, hdskyUnsignedIndex)
	if status != "success" {
		t.Fatalf("期望重试后 success，实际 (%q, %q)", status, message)
	}
	if stub.codeCalls.Load() != 2 || stub.showupCalls.Load() != 2 {
		t.Fatalf("验证码错后应重新取 hash 再提交：code=%d showup=%d", stub.codeCalls.Load(), stub.showupCalls.Load())
	}
	if got := stub.gotImageHash.Load(); !strings.HasPrefix(got.(string), "hash2") {
		t.Fatalf("重试应使用新 imagehash，实际 %v", got)
	}
}

func TestSigninHDSkyAlreadySigned(t *testing.T) {
	pageURL := "https://hdsky.me/index.php"
	service := &Service{}
	status, _ := service.signinHDSky(context.Background(), siteTarget{SiteCode: "hdsky", Nickname: "天空"}, signinTargetSpec{URL: pageURL, Flow: "hdsky"}, pageURL, hdskySignedIndex)
	if status != "skip" {
		t.Fatalf("已签首页应 skip，实际 %q", status)
	}
}

func TestSigninHDSkyNoEntry(t *testing.T) {
	pageURL := "https://hdsky.me/index.php"
	service := &Service{}
	status, message := service.signinHDSky(context.Background(), siteTarget{SiteCode: "hdsky", Nickname: "天空"}, signinTargetSpec{URL: pageURL, Flow: "hdsky"}, pageURL, "<html><body>维护中</body></html>")
	if status != "fail" {
		t.Fatalf("没有签到入口应 fail，实际 (%q, %q)", status, message)
	}
	if !strings.Contains(message, "签到入口") {
		t.Fatalf("失败说明应提示签到入口：%q", message)
	}
}
