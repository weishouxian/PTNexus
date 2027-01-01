package sitetask

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// 本测试覆盖 Sunny（sunnypt.top）新版签到链路（signin_sunny.go）：
//  1. 会话 Cookie 规范化、/api/auth/session 的 accessToken 解析；
//  2. 端到端：Cookie 换 accessToken → GET 状态 → POST check-in（Bearer+JSON {}）→ 回读确认；
//  3. 已签 skip 不提交、会话/API 401 点明登录失效、提交后仍未签判 fail。
//
// 2026-12-29 真站契约：AuthSession 直接当 Bearer 已被拒（401 用户未登录），
// 必须先 GET https://sunnypt.top/api/auth/session 换 data.accessToken。

const (
	sunnyTestSessionCookie = "AuthSession=eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjEyMzM2fQ.sig"
	sunnyTestAccessToken   = "access-token-abc"
)

func TestSunnySessionCookie(t *testing.T) {
	cases := map[string]string{
		sunnyTestSessionCookie:                                        sunnyTestSessionCookie,
		"AuthSession=a; other=1":                                      "AuthSession=a; other=1",
		"eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjF9.sig":                       "AuthSession=eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjF9.sig",
		"Bearer eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjF9.sig":                "AuthSession=eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjF9.sig",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjF9.sig": "AuthSession=eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjF9.sig",
		"  ": "",
	}
	for input, want := range cases {
		if got := sunnySessionCookie(input); got != want {
			t.Errorf("sunnySessionCookie(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestParseSunnySessionToken(t *testing.T) {
	if tok, err := parseSunnySessionToken([]byte(`{"data":{"accessToken":"tok1","sessionVersion":2,"userId":1}}`)); err != nil || tok != "tok1" {
		t.Fatalf("data.accessToken 解析=(%q,%v)，期望 tok1", tok, err)
	}
	if tok, err := parseSunnySessionToken([]byte(`{"accessToken":"tok2"}`)); err != nil || tok != "tok2" {
		t.Fatalf("顶层 accessToken 解析=(%q,%v)，期望 tok2", tok, err)
	}
	if _, err := parseSunnySessionToken([]byte(`{"data":null}`)); err == nil || !strings.Contains(err.Error(), "登录态已失效") {
		t.Fatalf("无 accessToken 应报登录态失效，实际 %v", err)
	}
	if _, err := parseSunnySessionToken([]byte(`<html>`)); err == nil {
		t.Fatal("非 JSON 应报错")
	}
}

func TestParseSunnyStatusBody(t *testing.T) {
	st, err := parseSunnyStatusBody([]byte(`{"code":0,"data":{"checked_in":true,"days":1,"total_days":207},"msg":"ok"}`))
	if err != nil || st.CheckedIn == nil || !*st.CheckedIn || st.TotalDays != 207 {
		t.Fatalf("已签状态解析=(%+v,%v)", st, err)
	}
	if _, err := parseSunnyStatusBody([]byte(`{"code":0,"data":{"days":0}}`)); err == nil || !strings.Contains(err.Error(), "checked_in") {
		t.Fatalf("缺 checked_in 应报错，实际 %v", err)
	}
	if _, err := parseSunnyStatusBody([]byte(`{"code":401000,"msg":"用户未登录"}`)); err == nil || !strings.Contains(err.Error(), "登录态已失效") {
		t.Fatalf("401000 应转成登录态失效，实际 %v", err)
	}
}

func TestParseSunnyCheckinBody(t *testing.T) {
	r, err := parseSunnyCheckinBody([]byte(`{"code":0,"data":{"points":30,"base_points":30,"streak_bonus":0,"days":1},"msg":"ok"}`))
	if err != nil || r.Points != 30 || r.Days != 1 {
		t.Fatalf("签到结果解析=(%+v,%v)", r, err)
	}
	if _, err := parseSunnyCheckinBody([]byte(`{"code":400001,"msg":"今天已经签到过了"}`)); err == nil {
		t.Fatal("非 0 code 应报错")
	}
}

// sunnyStub 模拟 sunnypt.top 网页域 + api.sunnypt.top API 域（测试同服不同路径）。
type sunnyStub struct {
	server      *httptest.Server
	checked     atomic.Bool
	sessionCall atomic.Int32
	statusCall  atomic.Int32
	checkinCall atomic.Int32
	gotCookie   atomic.Value
	gotAuth     atomic.Value
	gotBody     atomic.Value
	gotMethod   atomic.Value
	gotCT       atomic.Value
	// sessionStatus 非 0 时 /api/auth/session 直接返回该 HTTP 状态。
	sessionStatus int
	// sessionNoToken 为 true 时会话接口 200 但不带 accessToken。
	sessionNoToken bool
	// apiUnauthorized 为 true 时状态/提交接口一律 401。
	apiUnauthorized bool
	// checkinNoop 为 true 时提交成功但状态不变（签不上）。
	checkinNoop bool
}

func newSunnyStub(t *testing.T, checked bool) *sunnyStub {
	t.Helper()
	stub := &sunnyStub{}
	stub.checked.Store(checked)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		stub.sessionCall.Add(1)
		stub.gotCookie.Store(r.Header.Get("Cookie"))
		w.Header().Set("Content-Type", "application/json")
		if stub.sessionStatus != 0 {
			w.WriteHeader(stub.sessionStatus)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if stub.sessionNoToken {
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"accessToken":"` + sunnyTestAccessToken + `","capabilities":[],"class":4,"sessionVersion":2,"userId":12336}}`))
	})
	mux.HandleFunc("/api/v1/attendance/status", func(w http.ResponseWriter, r *http.Request) {
		stub.statusCall.Add(1)
		stub.gotAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if stub.apiUnauthorized {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401000,"msg":"用户未登录"}`))
			return
		}
		checkedStr := "false"
		if stub.checked.Load() {
			checkedStr = "true"
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"checked_in":` + checkedStr + `,"days":1,"total_days":207},"msg":"ok"}`))
	})
	mux.HandleFunc("/api/v1/attendance/check-in", func(w http.ResponseWriter, r *http.Request) {
		stub.checkinCall.Add(1)
		stub.gotAuth.Store(r.Header.Get("Authorization"))
		stub.gotMethod.Store(r.Method)
		stub.gotCT.Store(r.Header.Get("Content-Type"))
		raw, _ := io.ReadAll(r.Body)
		stub.gotBody.Store(string(raw))
		w.Header().Set("Content-Type", "application/json")
		if stub.apiUnauthorized {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401000,"msg":"用户未登录"}`))
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+sunnyTestAccessToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401000,"msg":"用户未登录"}`))
			return
		}
		if !stub.checkinNoop {
			stub.checked.Store(true)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"points":30,"base_points":30,"streak_bonus":0,"days":1},"msg":"ok"}`))
	})
	stub.server = httptest.NewServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

func sunnyTestSpec(stub *sunnyStub) signinTargetSpec {
	return signinTargetSpec{URL: stub.server.URL + "/home", APIBase: stub.server.URL, Flow: "sunny"}
}

func TestSigninSunnySuccess(t *testing.T) {
	stub := newSunnyStub(t, false)
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny", Cookie: sunnyTestSessionCookie}
	status, message := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub))
	if status != "success" {
		t.Fatalf("期望 success，实际 (%q, %q)", status, message)
	}
	if !strings.Contains(message, "+30 魔力") || !strings.Contains(message, "连签 1 天") {
		t.Fatalf("成功说明不完整：%q", message)
	}
	if got := stub.gotCookie.Load(); got != sunnyTestSessionCookie {
		t.Fatalf("会话接口 Cookie=%v，期望原样透传 %q", got, sunnyTestSessionCookie)
	}
	if got := stub.gotAuth.Load(); got != "Bearer "+sunnyTestAccessToken {
		t.Fatalf("API Authorization=%v，期望 Bearer accessToken（不能拿 AuthSession 当 Bearer）", got)
	}
	if got := stub.gotMethod.Load(); got != http.MethodPost {
		t.Fatalf("提交方法=%v，期望 POST", got)
	}
	if got, _ := stub.gotCT.Load().(string); !strings.Contains(got, "application/json") {
		t.Fatalf("提交 Content-Type=%q，期望 application/json", got)
	}
	if got, _ := stub.gotBody.Load().(string); got != "{}" {
		t.Fatalf("提交 body=%q，期望 {}", got)
	}
	if stub.sessionCall.Load() != 1 || stub.statusCall.Load() != 2 || stub.checkinCall.Load() != 1 {
		t.Fatalf("调用次数 session=%d status=%d checkin=%d，期望 1/2/1", stub.sessionCall.Load(), stub.statusCall.Load(), stub.checkinCall.Load())
	}
}

func TestSigninSunnyAlreadySigned(t *testing.T) {
	stub := newSunnyStub(t, true)
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny", Cookie: sunnyTestSessionCookie}
	status, message := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub))
	if status != "skip" || message != "今日已签到" {
		t.Fatalf("已签应 skip/今日已签到，实际 (%q, %q)", status, message)
	}
	if stub.checkinCall.Load() != 0 {
		t.Fatalf("已签不应提交，实际 %d 次", stub.checkinCall.Load())
	}
	if stub.statusCall.Load() != 1 {
		t.Fatalf("已签只需读一次状态，实际 %d 次", stub.statusCall.Load())
	}
}

func TestSigninSunnySessionInvalid(t *testing.T) {
	// 1) 会话接口 401 → 登录态失效，不发任何 API 请求。
	stub := newSunnyStub(t, false)
	stub.sessionStatus = http.StatusUnauthorized
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny", Cookie: sunnyTestSessionCookie}
	status, message := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "登录态已失效") {
		t.Fatalf("会话 401 应 fail 并点明登录失效，实际 (%q, %q)", status, message)
	}
	if stub.statusCall.Load() != 0 || stub.checkinCall.Load() != 0 {
		t.Fatalf("会话失效不应再调 API，status=%d checkin=%d", stub.statusCall.Load(), stub.checkinCall.Load())
	}

	// 2) 会话 200 但无 accessToken → 同样判登录态失效。
	stub2 := newSunnyStub(t, false)
	stub2.sessionNoToken = true
	status2, message2 := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub2))
	if status2 != "fail" || !strings.Contains(message2, "登录态已失效") {
		t.Fatalf("无 accessToken 应 fail 并点明登录失效，实际 (%q, %q)", status2, message2)
	}
}

func TestSigninSunnyAPIUnauthorized(t *testing.T) {
	stub := newSunnyStub(t, false)
	stub.apiUnauthorized = true
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny", Cookie: sunnyTestSessionCookie}
	status, message := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "登录态已失效") {
		t.Fatalf("API 401 应 fail 并点明登录失效，实际 (%q, %q)", status, message)
	}
	if stub.checkinCall.Load() != 0 {
		t.Fatalf("状态接口 401 后不应提交，实际 %d 次", stub.checkinCall.Load())
	}
}

func TestSigninSunnyStillUnsigned(t *testing.T) {
	stub := newSunnyStub(t, false)
	stub.checkinNoop = true
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny", Cookie: sunnyTestSessionCookie}
	status, message := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "未签到") {
		t.Fatalf("提交后仍未签应 fail 并点明，实际 (%q, %q)", status, message)
	}
}

func TestSigninSunnyRejectsEmptyCookie(t *testing.T) {
	stub := newSunnyStub(t, false)
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny"}
	status, message := (&Service{}).signinSunny(context.Background(), target, sunnyTestSpec(stub))
	if status != "fail" || !strings.Contains(message, "缺少") {
		t.Fatalf("空 Cookie 应 fail 并提示缺少，实际 (%q, %q)", status, message)
	}
	if stub.sessionCall.Load() != 0 {
		t.Fatalf("空 Cookie 不应发请求，实际 %d 次", stub.sessionCall.Load())
	}
}
