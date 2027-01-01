package sitetask

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// 本测试覆盖猫站（pterclub.net）签到链路（signin_pterclub.go）：
// 首页「签到得猫粮」按钮实际是 GET attendance-ajax.php 返回 JSON：
//   - status=1 签成（message 带第 N 次/连续 N 天/本次获得 N 克猫粮）；
//   - status=0 且 message 含「已经签到」→ 今日已签 skip；
//   - status=0 其它 → fail（带 data 标题 + message）。
//
// 2027-01-01 真站实测响应：
//   {"status":"1","data":"&nbsp;(签到已得100)","message":"<p>这是您的第 <b>403</b> 次签到，已连续签到 <b>1</b> 天。</p><p>本次签到获得 <b>100</b> 克猫粮。</p>"}
//   {"status":"0","data":"抱歉","message":"您今天已经签到过了，请勿重复刷新。"}

const (
	pterclubTestSuccessBody = `{"status":"1","data":"&nbsp;(签到已得100)","message":"<p>这是您的第 <b>403</b> 次签到，已连续签到 <b>1</b> 天。</p><p>本次签到获得 <b>100</b> 克猫粮。</p>"}`
	pterclubTestSignedBody  = `{"status":"0","data":"抱歉","message":"您今天已经签到过了，请勿重复刷新。"}`
	pterclubTestErrorBody   = `{"status":"0","data":"抱歉","message":"系统繁忙，请稍后再试"}`
)

func TestSigninTargetsPterclub(t *testing.T) {
	spec, ok := signinSpecFor("pterclub")
	if !ok {
		t.Fatal("pterclub（猫站）未配置签到入口")
	}
	if spec.URL != "https://pterclub.net/" || spec.Flow != "pterclub" {
		t.Fatalf("pterclub 配置不对: %+v", spec)
	}
	if spec.Method != "" {
		t.Fatalf("pterclub 应走 Flow 专用链路而不是静态 Method: %+v", spec)
	}
}

func TestParsePterclubAttendanceBody(t *testing.T) {
	resp, err := parsePterclubAttendanceBody([]byte(pterclubTestSuccessBody))
	if err != nil || resp.Status != "1" {
		t.Fatalf("签成响应解析=(%+v, %v)", resp, err)
	}
	if got := pterclubPlainText(resp.Message); !strings.Contains(got, "第 403 次签到") || !strings.Contains(got, "100 克猫粮") {
		t.Fatalf("message 清洗后 = %q", got)
	}
	if isPterclubAlreadySigned(resp) {
		t.Fatal("status=1 不应判成已签")
	}

	signed, err := parsePterclubAttendanceBody([]byte(pterclubTestSignedBody))
	if err != nil || signed.Status != "0" {
		t.Fatalf("已签响应解析=(%+v, %v)", signed, err)
	}
	if !isPterclubAlreadySigned(signed) {
		t.Fatalf("已签响应应判成 already signed: %+v", signed)
	}

	if _, err := parsePterclubAttendanceBody([]byte(`<html><body>login</body></html>`)); err == nil {
		t.Fatal("非 JSON 应报错")
	}
	if _, err := parsePterclubAttendanceBody([]byte(`{"data":"x"}`)); err == nil || !strings.Contains(err.Error(), "status") {
		t.Fatalf("缺 status 应报错，实际 %v", err)
	}
}

// pterclubStub 模拟 pterclub.net 首页 + attendance-ajax.php。
type pterclubStub struct {
	server     *httptest.Server
	body       string
	code       int
	calls      atomic.Int32
	gotPath    atomic.Value
	gotMethod  atomic.Value
	gotXHR     atomic.Value
	gotCookie  atomic.Value
	gotReferer atomic.Value
}

func newPterclubStub(t *testing.T, body string) *pterclubStub {
	t.Helper()
	stub := &pterclubStub{body: body, code: http.StatusOK}
	mux := http.NewServeMux()
	mux.HandleFunc(pterclubAttendancePath, func(w http.ResponseWriter, r *http.Request) {
		stub.calls.Add(1)
		stub.gotPath.Store(r.URL.Path)
		stub.gotMethod.Store(r.Method)
		stub.gotXHR.Store(r.Header.Get("X-Requested-With"))
		stub.gotCookie.Store(r.Header.Get("Cookie"))
		stub.gotReferer.Store(r.Header.Get("Referer"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if stub.code != http.StatusOK {
			w.WriteHeader(stub.code)
		}
		_, _ = w.Write([]byte(stub.body))
	})
	stub.server = httptest.NewServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

func pterclubTestSpec(stub *pterclubStub) signinTargetSpec {
	return signinTargetSpec{URL: stub.server.URL + "/", Flow: "pterclub"}
}

func TestSigninPterclubSuccess(t *testing.T) {
	stub := newPterclubStub(t, pterclubTestSuccessBody)
	target := siteTarget{SiteCode: "pterclub", Nickname: "猫站", Cookie: "c_secure_uid=1; c_secure_pass=abc"}
	status, message := (&Service{}).signinPterclub(context.Background(), target, pterclubTestSpec(stub))
	if status != "success" || message != "签到成功" {
		t.Fatalf("期望 success/签到成功，实际 (%q, %q)", status, message)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("应只请求一次 attendance-ajax.php，实际 %d", stub.calls.Load())
	}
	if got := stub.gotMethod.Load(); got != http.MethodGet {
		t.Fatalf("请求方法=%v，期望 GET", got)
	}
	if got := stub.gotXHR.Load(); got != "XMLHttpRequest" {
		t.Fatalf("X-Requested-With=%v，期望 XMLHttpRequest", got)
	}
	if got := stub.gotCookie.Load(); got != target.Cookie {
		t.Fatalf("Cookie=%v，期望原样透传", got)
	}
	if got, _ := stub.gotReferer.Load().(string); !strings.HasSuffix(got, "/") {
		t.Fatalf("Referer=%q，期望首页", got)
	}
}

func TestSigninPterclubAlreadySigned(t *testing.T) {
	stub := newPterclubStub(t, pterclubTestSignedBody)
	target := siteTarget{SiteCode: "pterclub", Nickname: "猫站", Cookie: "c_secure_uid=1"}
	status, message := (&Service{}).signinPterclub(context.Background(), target, pterclubTestSpec(stub))
	if status != "skip" || message != "今日已签到" {
		t.Fatalf("已签应 skip/今日已签到，实际 (%q, %q)", status, message)
	}
}

func TestSigninPterclubStatusZeroOtherError(t *testing.T) {
	stub := newPterclubStub(t, pterclubTestErrorBody)
	target := siteTarget{SiteCode: "pterclub", Nickname: "猫站", Cookie: "c_secure_uid=1"}
	status, message := (&Service{}).signinPterclub(context.Background(), target, pterclubTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "抱歉") || !strings.Contains(message, "系统繁忙") {
		t.Fatalf("status=0 非已签应 fail 并带标题+内容，实际 (%q, %q)", status, message)
	}
}

func TestSigninPterclubInvalidLogin(t *testing.T) {
	// HTTP 401 → 点名登录态失效
	stub := newPterclubStub(t, `{}`)
	stub.code = http.StatusUnauthorized
	target := siteTarget{SiteCode: "pterclub", Nickname: "猫站", Cookie: "c_secure_uid=1"}
	status, message := (&Service{}).signinPterclub(context.Background(), target, pterclubTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "登录态已失效") {
		t.Fatalf("401 应 fail 并点明登录失效，实际 (%q, %q)", status, message)
	}

	// 200 返回 HTML（重定向到登录页）→ 非 JSON 报错
	htmlStub := newPterclubStub(t, `<html><title>登录</title></html>`)
	status2, message2 := (&Service{}).signinPterclub(context.Background(), target, pterclubTestSpec(htmlStub))
	if status2 != "fail" || !strings.Contains(message2, "非 JSON") {
		t.Fatalf("HTML 响应应 fail 并提示非 JSON，实际 (%q, %q)", status2, message2)
	}
}

func TestSigninPterclubRejectsEmptyCookie(t *testing.T) {
	stub := newPterclubStub(t, pterclubTestSuccessBody)
	target := siteTarget{SiteCode: "pterclub", Nickname: "猫站"}
	status, message := (&Service{}).signinPterclub(context.Background(), target, pterclubTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "缺少") {
		t.Fatalf("空 Cookie 应 fail 并提示缺少，实际 (%q, %q)", status, message)
	}
	if stub.calls.Load() != 0 {
		t.Fatalf("空 Cookie 不应发请求，实际 %d", stub.calls.Load())
	}
}
