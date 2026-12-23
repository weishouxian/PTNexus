package sitetask

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// 皇后首页两种状态的真实片段（繁体：未签是「簽到」按钮，签过换成「查看簽到記錄」）。
const (
	opencdIndexUnsigned = `<html><body><div class="infos-bar">[<a href='#' onclick='javascript:signin(this);' style='color:red;font-weight:bold;'>簽到</a>] [<a href="blackjack.php"><b style="color: red">21點</b></a>]</div></body></html>`
	opencdIndexSigned   = `<html><body><div class="infos-bar">[<a href='/plugin_sign-in.php?cmd=show-log' style='color:blue;' target='_blank'>查看簽到記錄</a>] [<a href="blackjack.php"><b style="color: red">21點</b></a>]</div></body></html>`
	// opencdSampleHash 是 testdata 样本里的固定 imagehash，测试时会被替换成每轮新值。
	opencdSampleHash = "0e17fcb68ae2ed7c357662b6f42d169a"
	// opencdSampleToken 是 testdata 样本里的 csrf_token，同样替换成 stub 自己的值。
	opencdSampleToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// TestIsSigninPluginPage 验证分流判据：插件页与带签到按钮的首页都要分进来，attendance 页不能。
func TestIsSigninPluginPage(t *testing.T) {
	plugin, err := os.ReadFile(filepath.Join("testdata", "opencd_signin_plugin.html"))
	if err != nil {
		t.Fatalf("读取插件页样本失败：%v", err)
	}
	if !isSigninPluginPage("https://open.cd/plugin_sign-in.php", string(plugin)) {
		t.Fatal("插件表单页必须走 plugin_sign-in 链路")
	}
	if !isSigninPluginPage("https://open.cd/index.php", opencdIndexUnsigned) {
		t.Fatal("带「簽到」按钮的首页必须走 plugin_sign-in 链路")
	}
	if !isSigninPluginPage("https://open.cd/index.php", opencdIndexSigned) {
		t.Fatal("带「查看簽到記錄」的首页必须走 plugin_sign-in 链路")
	}
	if isSigninPluginPage("https://demo.test/attendance.php", nexusPHPSuccessPage) {
		t.Fatal("attendance.php 不该被插件链路抢走")
	}
	// 带图形验证码的 attendance.php（樱花）：页面有 imagehash，但没有 plugin_sign-in 的任何痕迹。
	if isSigninPluginPage("https://pt.yinghuapt.top/attendance.php", nexusPHPCaptchaFormPage("hash-abc")) {
		t.Fatal("带图形验证码的 attendance.php 不该被插件链路抢走")
	}
	if !isNexusPHPAttendancePage("https://pt.yinghuapt.top/attendance.php", nexusPHPCaptchaFormPage("hash-abc")) {
		t.Fatal("带图形验证码的 attendance.php 必须走 NexusPHP 链路")
	}
}

// TestParseSigninPluginLanding 验证首页按钮状态的两种识别。
func TestParseSigninPluginLanding(t *testing.T) {
	if landing := parseSigninPluginLanding(opencdIndexUnsigned); !landing.HasButton || landing.Signed {
		t.Fatalf("未签首页 = %+v，want HasButton=true Signed=false", landing)
	}
	if landing := parseSigninPluginLanding(opencdIndexSigned); landing.HasButton || !landing.Signed {
		t.Fatalf("已签首页 = %+v，want HasButton=false Signed=true", landing)
	}
}

// TestParseSigninPluginResponse 验证 JSON 响应判定（样本都是 open.cd 实测返回）。
func TestParseSigninPluginResponse(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		outcome string
		wantOK  bool
	}{
		{"签成", `{"state":"success","signindays":"0","integral":"10"}`, "success", true},
		{"签成-数字型字段", `{"state":"success","signindays":3,"integral":25}`, "success", true},
		{"今日已签（无 msg）", `{"state":"false"}`, "skip", true},
		{"验证码错误", `{"state":"false","msg":"验证码错误"}`, "captcha", true},
		{"验证码错误-繁体", `{"state":"false","msg":"驗證碼錯誤"}`, "captcha", true},
		{"其它失败", `{"state":"false","msg":"您已被禁言"}`, "fail", true},
		{"不是 JSON", `<html><body>登录</body></html>`, "", false},
	}
	for _, item := range cases {
		outcome, message, ok := parseSigninPluginResponse(item.body)
		if ok != item.wantOK {
			t.Fatalf("%s: ok = %v, want %v", item.name, ok, item.wantOK)
		}
		if ok && outcome != item.outcome {
			t.Fatalf("%s: outcome = %q msg = %q, want %q", item.name, outcome, message, item.outcome)
		}
	}
}

// pluginStub 是「发验证码、认验证码、回 JSON」的假插件站。
//
// 每次 GET 插件页都会换一个 imagehash（跟真站一样一次性），提交时校验的正是
// 「当前这轮的 hash + 图上那串字符」—— 拿旧 hash 重试会直接被拒。
type pluginStub struct {
	server     *httptest.Server
	code       string
	token      string
	hashSeq    int32
	pluginHits int32
	postHits   int32
	// rejectFirstPost 为 true 时，第一次提交一律回「验证码错误」。
	rejectFirstPost bool
	lastImage       string
	lastToken       string
}

func newPluginStub(t *testing.T, code string, alreadySigned bool) *pluginStub {
	t.Helper()
	stub := &pluginStub{code: code, token: "csrf0000aaaabbbbccccdddd"}
	frame := renderCaptchaFrame(t, code, 150, 40, 120, 2026)
	template, err := os.ReadFile(filepath.Join("testdata", "opencd_signin_plugin.html"))
	if err != nil {
		t.Fatalf("读取插件页样本失败：%v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/index.php", func(writer http.ResponseWriter, request *http.Request) {
		if alreadySigned {
			_, _ = writer.Write([]byte(opencdIndexSigned))
			return
		}
		_, _ = writer.Write([]byte(opencdIndexUnsigned))
	})
	mux.HandleFunc("/plugin_sign-in.php", func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet {
			atomic.AddInt32(&stub.pluginHits, 1)
			seq := atomic.AddInt32(&stub.hashSeq, 1)
			page := strings.ReplaceAll(string(template), opencdSampleHash, fmt.Sprintf("hash%d", seq))
			page = strings.ReplaceAll(page, opencdSampleToken, stub.token)
			_, _ = writer.Write([]byte(page))
			return
		}
		atomic.AddInt32(&stub.postHits, 1)
		_ = request.ParseForm()
		stub.lastToken = request.Header.Get("X-CSRF-Token")
		stub.lastImage = request.PostForm.Get("imagehash") + ":" + request.PostForm.Get("imagestring")
		if request.PostForm.Get("csrf_token") != stub.token || stub.lastToken != stub.token {
			_, _ = writer.Write([]byte(`{"state":"false","msg":"CSRF 校验失败"}`))
			return
		}
		if stub.rejectFirstPost && atomic.LoadInt32(&stub.postHits) == 1 {
			_, _ = writer.Write([]byte(`{"state":"false","msg":"验证码错误"}`))
			return
		}
		wantHash := fmt.Sprintf("hash%d", atomic.LoadInt32(&stub.hashSeq))
		if request.PostForm.Get("imagehash") != wantHash || request.PostForm.Get("imagestring") != stub.code {
			_, _ = writer.Write([]byte(`{"state":"false","msg":"验证码错误"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"state":"success","signindays":"5","integral":"10"}`))
	})
	mux.HandleFunc("/image.php", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(frame)
	})
	stub.server = httptest.NewServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

// TestSigninPluginFlow 验证完整链路：首页判未签 → 插件页 → 识别验证码 → 带 csrf 提交 → JSON 判签成。
func TestSigninPluginFlow(t *testing.T) {
	const code = "A7958A"
	stub := newPluginStub(t, code, false)
	pageURL := stub.server.URL + "/index.php"
	target := siteTarget{SiteCode: "opencd", Nickname: "皇后", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinSigninPlugin(context.Background(), target,
		signinTargetSpec{URL: pageURL}, pageURL, opencdIndexUnsigned)
	if status != "success" {
		t.Fatalf("status = %q msg = %q, want success", status, message)
	}
	if got := atomic.LoadInt32(&stub.pluginHits); got != 1 {
		t.Fatalf("插件页请求次数 = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&stub.postHits); got != 1 {
		t.Fatalf("提交次数 = %d, want 1", got)
	}
	// 提交的验证码必须与图一致，且 csrf 头要原样带上（站点缺了会直接回 CSRF 失败）。
	if stub.lastImage != "hash1:"+code {
		t.Fatalf("提交的 imagehash:imagestring = %q, want %q", stub.lastImage, "hash1:"+code)
	}
	if stub.lastToken != stub.token {
		t.Fatalf("X-CSRF-Token = %q, want %q", stub.lastToken, stub.token)
	}
}

// TestSigninPluginAlreadySigned 验证首页已签时一个请求都不发就收工。
//
// 这是本链路省请求的关键：已签的那天若还去开插件页、识别验证码、再提交，
// 每天会白花 4~5 个请求，验证码识别失败还会记一条假失败。
func TestSigninPluginAlreadySigned(t *testing.T) {
	stub := newPluginStub(t, "ABCDEF", true)
	pageURL := stub.server.URL + "/index.php"
	target := siteTarget{SiteCode: "opencd", Nickname: "皇后", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinSigninPlugin(context.Background(), target,
		signinTargetSpec{URL: pageURL}, pageURL, opencdIndexSigned)
	if status != "skip" {
		t.Fatalf("status = %q msg = %q, want skip", status, message)
	}
	if got := atomic.LoadInt32(&stub.pluginHits); got != 0 {
		t.Fatalf("已签时不该再请求插件页，实际 %d 次", got)
	}
	if got := atomic.LoadInt32(&stub.postHits); got != 0 {
		t.Fatalf("已签时不该提交，实际 %d 次", got)
	}
}

// TestSigninPluginRetryAfterCaptchaFailure 验证验证码错时必须重开插件页换新 hash 再签。
func TestSigninPluginRetryAfterCaptchaFailure(t *testing.T) {
	const code = "PN5F6B"
	stub := newPluginStub(t, code, false)
	stub.rejectFirstPost = true
	pageURL := stub.server.URL + "/index.php"
	target := siteTarget{SiteCode: "opencd", Nickname: "皇后", Cookie: "c_secure_uid=1"}
	service := &Service{}

	status, message := service.signinSigninPlugin(context.Background(), target,
		signinTargetSpec{URL: pageURL}, pageURL, opencdIndexUnsigned)
	if status != "success" {
		t.Fatalf("status = %q msg = %q, want success", status, message)
	}
	if got := atomic.LoadInt32(&stub.postHits); got != 2 {
		t.Fatalf("提交次数 = %d, want 2（第一次被拒后要重试一次）", got)
	}
	// 第二轮必须用新 hash：旧 hash 已被站点消费，拿旧的重试在真站上必然再错。
	if got := atomic.LoadInt32(&stub.pluginHits); got != 2 {
		t.Fatalf("插件页请求次数 = %d, want 2（验证码错要重开页面）", got)
	}
	if stub.lastImage != "hash2:"+code {
		t.Fatalf("第二次提交 = %q, want %q", stub.lastImage, "hash2:"+code)
	}
}
