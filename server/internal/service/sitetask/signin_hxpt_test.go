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

// 本测试覆盖好学（hxpt）FluxTorrent API 签到链路（signin_hxpt.go）：
//  1. 状态响应 / 提交响应的 JSON 解析与错误码（2001 未认证等）；
//  2. 端到端：GET 状态未签 → POST checkin（必须带 x-csrf-token 与 Cookie）→ 回读状态确认；
//  3. 已签直接 skip 不发 POST、缺 flux_csrf 直接 fail、401 给出登录态失效文案。

const hxptTestCookie = "flux_token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOjEwOTU5fQ.sig; flux.session=1"

func TestParseHXPTAttendanceStatus(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantChecked bool
		wantErr     string
	}{
		{"已签到", `{"code":0,"message":"","data":{"checked_today":true,"streak":3,"makeup_cards":1}}`, true, ""},
		{"未签到", `{"code":0,"message":"","data":{"checked_today":false,"streak":0,"makeup_cards":0}}`, false, ""},
		{"未认证", `{"code":2001,"data":null,"message":"未认证"}`, false, "登录态已失效"},
		{"缺字段", `{"code":0,"data":{"streak":1}}`, false, "checked_today"},
		{"非JSON", `<html>oops</html>`, false, "非 JSON"},
	}
	for _, tc := range cases {
		status, err := parseHXPTAttendanceStatus([]byte(tc.body))
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: 期望错误含 %q，实际 err=%v", tc.name, tc.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: 不应出错，实际 %v", tc.name, err)
			continue
		}
		if status.CheckedToday != tc.wantChecked {
			t.Errorf("%s: checked_today=%v，期望 %v", tc.name, status.CheckedToday, tc.wantChecked)
		}
	}
}

func TestParseHXPTCheckinResult(t *testing.T) {
	result, err := parseHXPTCheckinResult([]byte(`{"code":0,"message":"","data":{"reward":30,"streak":2}}`))
	if err != nil {
		t.Fatalf("成功响应解析失败：%v", err)
	}
	if result.Reward != 30 || result.Streak != 2 {
		t.Fatalf("解析结果=%+v，期望 reward=30 streak=2", result)
	}
	if _, err := parseHXPTCheckinResult([]byte(`{"code":1002,"message":"今日已签到","data":null}`)); err == nil {
		t.Fatal("code 1002 应返回错误")
	}
	if _, err := parseHXPTCheckinResult([]byte(`{"code":0,"data":null}`)); err != nil {
		t.Fatalf("data 为空不应报错（成功与否靠回读状态）：%v", err)
	}
}

func TestParseHXPTCSRFToken(t *testing.T) {
	// 真站实测响应：裸的 {"csrf_token":"…"}（无 code/data 外壳）。
	token, err := parseHXPTCSRFToken([]byte(`{"csrf_token":"abc123"}`))
	if err != nil || token != "abc123" {
		t.Fatalf("裸 csrf_token 解析=(%q,%v)，期望 abc123", token, err)
	}
	// 兼容带外壳的写法。
	if token, err = parseHXPTCSRFToken([]byte(`{"code":0,"data":{"csrf_token":"wrapped"}}`)); err != nil || token != "wrapped" {
		t.Fatalf("外壳 csrf_token 解析=(%q,%v)，期望 wrapped", token, err)
	}
	// 非 0 code 应报错并保留 code 语义。
	if _, err = parseHXPTCSRFToken([]byte(`{"code":2001,"message":"未认证"}`)); err == nil || !strings.Contains(err.Error(), "登录态已失效") {
		t.Fatalf("code 2001 应转成登录态失效，实际 err=%v", err)
	}
	if _, err = parseHXPTCSRFToken([]byte(`{}`)); err == nil {
		t.Fatal("缺 csrf_token 应报错")
	}
	if _, err = parseHXPTCSRFToken([]byte(`<html>`)); err == nil {
		t.Fatal("非 JSON 应报错")
	}
}

func TestWithHXPTCookieValue(t *testing.T) {
	got := withHXPTCookieValue("flux_token=a; flux.session=1", "flux_csrf", "tok")
	if got != "flux_token=a; flux.session=1; flux_csrf=tok" {
		t.Fatalf("追加 flux_csrf=%q", got)
	}
	// 同名旧值必须剔除，避免 Cookie 里出现两个 flux_csrf。
	got = withHXPTCookieValue("flux_token=a; flux_csrf=old; flux.session=1", "flux_csrf", "new")
	if got != "flux_token=a; flux.session=1; flux_csrf=new" {
		t.Fatalf("覆盖 flux_csrf=%q", got)
	}
}

func TestSigninTargetsHXPT(t *testing.T) {
	spec, ok := signinSpecFor("hxpt")
	if !ok {
		t.Fatal("hxpt 未登记到签到清单")
	}
	if spec.Flow != "hxpt" {
		t.Fatalf("hxpt Flow=%q，期望 hxpt", spec.Flow)
	}
	if !strings.Contains(spec.URL, "hxpt.org/checkin") {
		t.Fatalf("hxpt URL=%q，期望指向 /checkin", spec.URL)
	}
	if signinSupportOf("hxpt") != signinSupportAttendance {
		t.Fatal("hxpt 签到能力应为 attendance")
	}
}

// hxptStub 是模拟好学 FluxTorrent 签到 API 的假站点。
type hxptStub struct {
	server     *httptest.Server
	checked    atomic.Bool
	statusCall atomic.Int32
	csrfCall   atomic.Int32
	checkinAsk atomic.Int32
	gotCSRF    atomic.Value
	gotCookie  atomic.Value
	gotBody    atomic.Value
	// unauthorized 为 true 时状态接口一律 401（模拟 flux_token 过期）。
	unauthorized bool
	// csrfFail 为 true 时 /api/v1/me/csrf 一律 500（模拟现取 CSRF 失败）。
	csrfFail bool
}

func newHXPTStub(t *testing.T, checked bool, unauthorized bool) *hxptStub {
	t.Helper()
	stub := &hxptStub{unauthorized: unauthorized}
	stub.checked.Store(checked)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/attendance", func(w http.ResponseWriter, r *http.Request) {
		stub.statusCall.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if stub.unauthorized {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":2001,"data":null,"message":"未认证","request_id":"t"}`))
			return
		}
		checkedStr := "false"
		if stub.checked.Load() {
			checkedStr = "true"
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"","data":{"checked_today":` + checkedStr + `,"streak":2,"makeup_cards":0}}`))
	})
	mux.HandleFunc("/api/v1/me/csrf", func(w http.ResponseWriter, r *http.Request) {
		stub.csrfCall.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if stub.csrfFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":5000,"message":"boom"}`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "flux_csrf", Value: "csrf-token-123", Path: "/"})
		_, _ = w.Write([]byte(`{"csrf_token":"csrf-token-123"}`))
	})
	mux.HandleFunc("/api/v1/attendance/checkin", func(w http.ResponseWriter, r *http.Request) {
		stub.checkinAsk.Add(1)
		stub.gotCSRF.Store(r.Header.Get("x-csrf-token"))
		stub.gotCookie.Store(r.Header.Get("Cookie"))
		raw, _ := io.ReadAll(r.Body)
		stub.gotBody.Store(string(raw))
		w.Header().Set("Content-Type", "application/json")
		// 真站口径：Cookie 里的 flux_csrf 与 x-csrf-token 头必须同时存在且一致。
		if r.Method != http.MethodPost ||
			r.Header.Get("x-csrf-token") != "csrf-token-123" ||
			!strings.Contains(r.Header.Get("Cookie"), "flux_csrf=csrf-token-123") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":2003,"data":null,"message":"无权限"}`))
			return
		}
		if stub.checked.Load() {
			_, _ = w.Write([]byte(`{"code":1002,"data":null,"message":"今日已签到"}`))
			return
		}
		stub.checked.Store(true)
		_, _ = w.Write([]byte(`{"code":0,"message":"","data":{"reward":30,"streak":2}}`))
	})
	stub.server = httptest.NewServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

func TestSigninHXPTSuccess(t *testing.T) {
	stub := newHXPTStub(t, false, false)
	spec := signinTargetSpec{URL: stub.server.URL + "/checkin", Flow: "hxpt"}
	target := siteTarget{SiteCode: "hxpt", Nickname: "好学", Cookie: hxptTestCookie}
	service := &Service{}

	status, message := service.signinHXPT(context.Background(), target, spec)
	if status != "success" {
		t.Fatalf("期望 success，实际 (%q, %q)", status, message)
	}
	if !strings.Contains(message, "+30 魔力") || !strings.Contains(message, "连签 2 天") {
		t.Fatalf("成功说明不完整：%q", message)
	}
	if stub.checkinAsk.Load() != 1 {
		t.Fatalf("POST 次数=%d，期望 1", stub.checkinAsk.Load())
	}
	if got := stub.gotCSRF.Load(); got != "csrf-token-123" {
		t.Fatalf("x-csrf-token=%v，期望取自 /api/v1/me/csrf 现取的令牌", got)
	}
	if got := stub.gotCookie.Load(); !strings.Contains(got.(string), "flux_token=") || !strings.Contains(got.(string), "flux_csrf=csrf-token-123") {
		t.Fatalf("请求 Cookie 应透传会话并补 flux_csrf：%v", got)
	}
	if stub.csrfCall.Load() != 1 {
		t.Fatalf("CSRF 接口调用次数=%d，期望 1", stub.csrfCall.Load())
	}
	if got := stub.gotBody.Load(); !strings.Contains(got.(string), "{") {
		t.Fatalf("POST 体应为 JSON 对象，实际 %v", got)
	}
	if stub.statusCall.Load() != 2 {
		t.Fatalf("状态接口调用次数=%d，期望 2（提交前 + 提交后回读）", stub.statusCall.Load())
	}
}

func TestSigninHXPTAlreadySigned(t *testing.T) {
	stub := newHXPTStub(t, true, false)
	spec := signinTargetSpec{URL: stub.server.URL + "/checkin", Flow: "hxpt"}
	target := siteTarget{SiteCode: "hxpt", Nickname: "好学", Cookie: hxptTestCookie}
	service := &Service{}

	status, message := service.signinHXPT(context.Background(), target, spec)
	if status != "skip" {
		t.Fatalf("已签应 skip，实际 (%q, %q)", status, message)
	}
	if stub.checkinAsk.Load() != 0 {
		t.Fatalf("已签不应再 POST，实际 %d 次", stub.checkinAsk.Load())
	}
	if stub.csrfCall.Load() != 0 {
		t.Fatalf("已签不应再取 CSRF，实际 %d 次", stub.csrfCall.Load())
	}
}

func TestSigninHXPTUnauthorized(t *testing.T) {
	stub := newHXPTStub(t, false, true)
	spec := signinTargetSpec{URL: stub.server.URL + "/checkin", Flow: "hxpt"}
	target := siteTarget{SiteCode: "hxpt", Nickname: "好学", Cookie: hxptTestCookie}
	service := &Service{}

	status, message := service.signinHXPT(context.Background(), target, spec)
	if status != "fail" {
		t.Fatalf("401 应 fail，实际 (%q, %q)", status, message)
	}
	if !strings.Contains(message, "登录态已失效") {
		t.Fatalf("失败说明应点明登录态失效：%q", message)
	}
}

func TestSigninHXPTCSRFFetchFailure(t *testing.T) {
	// 1) 现取 CSRF 失败 + Cookie 里也没有 flux_csrf → fail，不发 POST。
	stub := newHXPTStub(t, false, false)
	stub.csrfFail = true
	spec := signinTargetSpec{URL: stub.server.URL + "/checkin", Flow: "hxpt"}
	target := siteTarget{SiteCode: "hxpt", Nickname: "好学", Cookie: hxptTestCookie}
	service := &Service{}

	status, message := service.signinHXPT(context.Background(), target, spec)
	if status != "fail" || !strings.Contains(message, "CSRF 令牌") {
		t.Fatalf("取不到 CSRF 应 fail 并点明，实际 (%q, %q)", status, message)
	}
	if stub.checkinAsk.Load() != 0 {
		t.Fatalf("取不到 CSRF 不应发 POST，实际 %d 次", stub.checkinAsk.Load())
	}

	// 2) 现取失败但 Cookie 里有 7 天内的旧 flux_csrf → 退回旧值仍能签上。
	stub2 := newHXPTStub(t, false, false)
	stub2.csrfFail = true
	spec2 := signinTargetSpec{URL: stub2.server.URL + "/checkin", Flow: "hxpt"}
	target2 := siteTarget{SiteCode: "hxpt", Nickname: "好学", Cookie: hxptTestCookie + "; flux_csrf=csrf-token-123"}
	status2, message2 := service.signinHXPT(context.Background(), target2, spec2)
	if status2 != "success" {
		t.Fatalf("Cookie 带旧 flux_csrf 时应退回旧值成功，实际 (%q, %q)", status2, message2)
	}
}
