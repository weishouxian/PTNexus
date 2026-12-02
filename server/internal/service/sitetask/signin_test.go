package sitetask

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// 本测试覆盖签到页解析与动作提交的三类真实页面形态：
//  1. 已签到的 attendance.php（只有文案、没有按钮）；
//  2. 可签到的 attendance.php（POST 表单，带 action/CSRF 隐藏域，或 GET 链接）；
//  3. 签到页上没有入口（只配了地址、接口型站点还没补 Method/Body）。
//
// 签到入口已改为静态清单（signin_targets.go），这里不再有「探测路径」的用例；
// 解析层只负责「这个页面今天签没签、怎么签」。

const signinSampleSigned = `<html><body>
<div id="nav"><a href="index.php">首页</a><a href="attendance.php">签到</a></div>
<table class="main"><tr><td class="text">
<b>你今天已经签到过了，明天再来吧！</b>
</td></tr></table>
</body></html>`

const signinSampleForm = `<html><body>
<form method="post" action="attendance.php">
  <input type="hidden" name="action" value="sign">
  <input type="hidden" name="csrf_token" value="abc12345678">
  <input type="submit" value="签 到" class="btn">
</form>
</body></html>`

const signinSampleLink = `<html><body>
<a class="btn" href="attendance.php?action=sign">立即签到</a>
</body></html>`

const signinSampleNoSignin = `<html><body>
<div id="nav"><a href="torrents.php">种子</a><a href="forums.php">论坛</a></div>
<form action="torrents.php"><input type="text" name="search"><input type="submit" value="搜索"></form>
</body></html>`

// TestParseSigninPageSigned 验证「已签到」页面：没有按钮也要认出这是已签。
func TestParseSigninPageSigned(t *testing.T) {
	probe := parseSigninPage("https://demo.test/attendance.php", signinSampleSigned)
	if probe.Support != signinSupportAttendance {
		t.Fatalf("support = %q, want attendance", probe.Support)
	}
	if probe.Status != signinStatusSigned {
		t.Fatalf("status = %q, want signed", probe.Status)
	}
}

// TestParseSigninPageForm 验证表单型签到：必须带出隐藏域（action / CSRF）与 POST 方法。
func TestParseSigninPageForm(t *testing.T) {
	probe := parseSigninPage("https://demo.test/attendance.php", signinSampleForm)
	if probe.Support != signinSupportAttendance || probe.Status != signinStatusUnsigned {
		t.Fatalf("support/status = %q/%q, want attendance/unsigned", probe.Support, probe.Status)
	}
	if probe.Action == nil {
		t.Fatal("没有解析出签到动作")
	}
	if probe.Action.method != http.MethodPost {
		t.Fatalf("method = %q, want POST", probe.Action.method)
	}
	if got := probe.Action.url; got != "https://demo.test/attendance.php" {
		t.Fatalf("url = %q", got)
	}
	if got := probe.Action.form.Get("action"); got != "sign" {
		t.Fatalf("action 隐藏域 = %q, want sign", got)
	}
	if got := probe.Action.form.Get("csrf_token"); got != "abc12345678" {
		t.Fatalf("csrf_token 隐藏域 = %q", got)
	}
	// 无名提交按钮的 value 不属于表单数据，不能带上去（站点会把多余字段当成参数）。
	if got := probe.Action.form.Get("btn"); got != "" {
		t.Fatalf("不应该带入无名按钮字段，got %q", got)
	}
}

// TestParseSigninPageLink 验证链接型签到。
func TestParseSigninPageLink(t *testing.T) {
	probe := parseSigninPage("https://demo.test/attendance.php", signinSampleLink)
	if probe.Support != signinSupportAttendance || probe.Status != signinStatusUnsigned {
		t.Fatalf("support/status = %q/%q", probe.Support, probe.Status)
	}
	if probe.Action == nil || probe.Action.method != http.MethodGet {
		t.Fatalf("action = %+v, want GET", probe.Action)
	}
	if !strings.Contains(probe.Action.url, "action=sign") {
		t.Fatalf("url = %q, want 带 action=sign", probe.Action.url)
	}
}

// TestParseSigninPageNoSignin 验证页面上没有签到入口：搜索按钮不能被当成签到按钮。
func TestParseSigninPageNoSignin(t *testing.T) {
	probe := parseSigninPage("https://demo.test/attendance.php", signinSampleNoSignin)
	if probe.Support != signinSupportNone {
		t.Fatalf("support = %q, want none", probe.Support)
	}
	if probe.Action != nil {
		t.Fatalf("不应该识别出签到动作：%+v", probe.Action)
	}
}

// TestParseSigninPageNavLinkOnly 验证「页面里只有一条导航签到链接」的情况：
// 这类页面本身就是签到入口（GET 过去再判断签没签），不能判成 none。
func TestParseSigninPageNavLinkOnly(t *testing.T) {
	probe := parseSigninPage("https://demo.test/index.php", `<html><body><a href="attendance.php">签到</a></body></html>`)
	if probe.Support != signinSupportAttendance {
		t.Fatalf("support = %q, want attendance", probe.Support)
	}
	if probe.Status != signinStatusUnknown && probe.Status != signinStatusUnsigned {
		t.Fatalf("status = %q, 不应判成已签到", probe.Status)
	}
}

// TestSigninLabelAndSnapshot 验证前端文案与「无签到站点不展示状态」的口径。
func TestSigninLabelAndSnapshot(t *testing.T) {
	cases := []struct {
		support, status, want string
	}{
		{signinSupportAttendance, signinStatusSigned, "今日已签到"},
		{signinSupportAttendance, signinStatusUnsigned, "可签到"},
		{signinSupportAttendance, signinStatusUnknown, "可签到"},
		{signinSupportNone, signinStatusUnknown, "无签到"},
		{"", "", "无签到"},
	}
	for _, item := range cases {
		if got := signinLabel(item.support, item.status); got != item.want {
			t.Fatalf("signinLabel(%q,%q) = %q, want %q", item.support, item.status, got, item.want)
		}
	}

	// 能力为 none：残留的 signed 状态必须被抹掉，否则页面显示「无签到 / 今日已签到」。
	snapshot := signinSnapshotOf(repository.SiteTaskState{
		SiteCode:      "demo",
		SigninSupport: signinSupportNone,
		SigninStatus:  signinStatusSigned,
		SigninLastAt:  "2026-12-01 08:00:00",
	})
	if snapshot.Status != signinStatusUnknown {
		t.Fatalf("status = %q, want unknown", snapshot.Status)
	}
	if snapshot.Label != "无签到" {
		t.Fatalf("label = %q", snapshot.Label)
	}
}

// TestSigninTaskRowFromSnapshotHiddenWhenNoSupport 验证「只有能签到的站点才生成签到行」。
func TestSigninTaskRowFromSnapshotHiddenWhenNoSupport(t *testing.T) {
	none := normalizeSigninSnapshot(SigninSnapshot{Support: signinSupportNone})
	if _, ok := signinTaskRowFromSnapshot(none); ok {
		t.Fatal("无签到的站点不应该生成签到任务行")
	}
	empty := normalizeSigninSnapshot(SigninSnapshot{})
	if _, ok := signinTaskRowFromSnapshot(empty); ok {
		t.Fatal("未配置签到页的站点不应该生成签到任务行")
	}
	row, ok := signinTaskRowFromSnapshot(normalizeSigninSnapshot(SigninSnapshot{
		Support: signinSupportAttendance,
		Status:  signinStatusUnsigned,
		Path:    "/attendance.php",
	}))
	if !ok || row.ID != builtinSigninTaskID || row.StatusText != "可签到" {
		t.Fatalf("row = %+v, ok = %v", row, ok)
	}
}

// TestIsSigninPlan 验证计划标识识别（大小写/空格不该影响判断）。
func TestIsSigninPlan(t *testing.T) {
	for _, value := range []string{builtinSigninTaskID, " Builtin:Signin ", "BUILTIN:SIGNIN"} {
		if !isSigninPlan(value) {
			t.Fatalf("isSigninPlan(%q) = false", value)
		}
	}
	if isSigninPlan("builtin:scratch") {
		t.Fatal("刮刮乐不能被当成签到")
	}
}

// TestExecuteSigninActionPostsHiddenFields 验证真实提交：隐藏域、Cookie、Referer 都要带上，
// 并且站点返回「签到成功」时结论是 signed。
func TestExecuteSigninActionPostsHiddenFields(t *testing.T) {
	var gotCookie, gotReferer, gotBody, gotContentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotReferer = r.Header.Get("Referer")
		gotContentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		_, _ = io.WriteString(w, `<html><body><b>签到成功</b>，获得 8 个魔力值</body></html>`)
	}))
	defer server.Close()

	pageURL := server.URL + "/attendance.php"
	action := &signinAction{
		method: http.MethodPost,
		url:    pageURL,
		form:   url.Values{"action": {"sign"}, "csrf_token": {"abc12345678"}},
	}
	probe, err := executeSigninAction(context.Background(), "uid=9527", pageURL, action)
	if err != nil {
		t.Fatalf("executeSigninAction err = %v", err)
	}
	if probe.Status != signinStatusSigned || probe.Support != signinSupportAttendance {
		t.Fatalf("probe = %+v", probe)
	}
	if gotCookie != "uid=9527" {
		t.Fatalf("Cookie = %q", gotCookie)
	}
	if gotReferer != pageURL {
		t.Fatalf("Referer = %q", gotReferer)
	}
	if !strings.Contains(gotContentType, "application/x-www-form-urlencoded") {
		t.Fatalf("Content-Type = %q", gotContentType)
	}
	if !strings.Contains(gotBody, "action=sign") || !strings.Contains(gotBody, "csrf_token=abc12345678") {
		t.Fatalf("请求体 = %q，隐藏域没带全", gotBody)
	}
}

// TestExecuteSigninActionRejectsCrossHost 验证外域表单不会带上 Cookie（安全约束）。
func TestExecuteSigninActionRejectsCrossHost(t *testing.T) {
	pageURL := "https://demo.test/attendance.php"
	action := &signinAction{method: http.MethodGet, url: "https://evil.test/attendance.php?action=sign"}
	if _, err := executeSigninAction(context.Background(), "uid=1", pageURL, action); err == nil {
		t.Fatal("跨域签到动作应该被拒绝")
	}
}

// TestExecuteSigninActionOmitsCookieForJWT 验证 JWT 站点只发 Authorization、不发 Cookie。
func TestExecuteSigninActionOmitsCookieForJWT(t *testing.T) {
	var gotCookie, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"success":true,"message":"签到成功"}`)
	}))
	defer server.Close()

	action := &signinAction{
		method:     http.MethodPost,
		url:        server.URL + "/api/v1/attendance/check-in",
		headers:    map[string]string{"Authorization": "Bearer eyJhbGciOi.test.sig"},
		omitCookie: true,
	}
	probe, err := executeSigninAction(context.Background(), "eyJhbGciOi.test.sig", server.URL+"/", action)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if probe.Status != signinStatusSigned {
		t.Fatalf("probe = %+v", probe)
	}
	if gotCookie != "" {
		t.Fatalf("JWT 站点不该发 Cookie，实际 %q", gotCookie)
	}
	if gotAuth != "Bearer eyJhbGciOi.test.sig" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
}

// TestLoadSigninPageParsesForm 验证页面模式：打开签到页拿到表单动作，能力仍是 attendance。
func TestLoadSigninPageParsesForm(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "uid=1" {
			t.Errorf("Cookie 没带上: %q", r.Header.Get("Cookie"))
		}
		_, _ = io.WriteString(w, signinSampleForm)
	}))
	defer server.Close()

	spec := signinTargetSpec{URL: server.URL + "/attendance.php"}
	probe, err := loadSigninPage(context.Background(), siteTarget{SiteCode: "demo", Cookie: "uid=1"}, spec)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if probe.Support != signinSupportAttendance || probe.Status != signinStatusUnsigned {
		t.Fatalf("probe = %+v", probe)
	}
	if probe.Action == nil || probe.Action.form.Get("csrf_token") != "abc12345678" {
		t.Fatalf("动作解析不对: %+v", probe.Action)
	}
	if probe.Path != "/attendance.php" || probe.PageURL != spec.URL {
		t.Fatalf("路径/地址没回填: %+v", probe)
	}
}

// TestLoadSigninPageKeepsSupportWithoutAction 验证「页面打开了但没有入口」：
// 能力由清单决定，不能因为解析不出按钮就降级成无签到。
func TestLoadSigninPageKeepsSupportWithoutAction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, signinSampleNoSignin)
	}))
	defer server.Close()

	probe, err := loadSigninPage(context.Background(), siteTarget{SiteCode: "demo"}, signinTargetSpec{URL: server.URL + "/calendar"})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if probe.Support != signinSupportAttendance {
		t.Fatalf("support = %q, want attendance（能力来自清单）", probe.Support)
	}
	if probe.Action != nil {
		t.Fatalf("不该识别出动作: %+v", probe.Action)
	}
}

// TestLoadSigninPageErrors 验证两种必须报错的情况：HTTP 非 2xx、返回登录页。
func TestLoadSigninPageErrors(t *testing.T) {
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer notFound.Close()
	if _, err := loadSigninPage(context.Background(), siteTarget{SiteCode: "demo"}, signinTargetSpec{URL: notFound.URL + "/sign"}); err == nil {
		t.Fatal("HTTP 404 应该报错")
	}

	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><body><form action="takelogin.php"><input name="password" type="password">登录</form></body></html>`)
	}))
	defer login.Close()
	_, err := loadSigninPage(context.Background(), siteTarget{SiteCode: "demo", Cookie: "stale=1"}, signinTargetSpec{URL: login.URL + "/attendance.php"})
	if err == nil || !strings.Contains(err.Error(), "登录态已失效") {
		t.Fatalf("Cookie 失效应报登录态失效，实际 err = %v", err)
	}
}

// TestBuildSpecSigninActionForHDArea 验证「好大」这类 AJAX 接口的请求构造。
func TestBuildSpecSigninActionForHDArea(t *testing.T) {
	spec := mustSpecForTest(t, "hdarea")
	action, err := buildSpecSigninAction(siteTarget{SiteCode: "hdarea", Cookie: "c_secure_uid=1"}, spec)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if action.method != http.MethodPost {
		t.Fatalf("method = %q", action.method)
	}
	if got := action.form.Get("action"); got != "sign_in" {
		t.Fatalf("body action = %q", got)
	}
	if action.headers["X-Requested-With"] != "XMLHttpRequest" {
		t.Fatalf("headers = %+v", action.headers)
	}
	if action.omitCookie {
		t.Fatal("好大走 Cookie 鉴权，不能省略 Cookie")
	}
}

// TestBuildSpecSigninActionForSunnyJWT 验证「sunnypt」这类 API 站点的 Bearer 鉴权。
func TestBuildSpecSigninActionForSunnyJWT(t *testing.T) {
	spec := mustSpecForTest(t, "sunny")
	action, err := buildSpecSigninAction(siteTarget{SiteCode: "sunny", Cookie: "eyJhbGciOiJIUzI1NiJ9.payload.sig"}, spec)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := action.headers["Authorization"]; got != "Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig" {
		t.Fatalf("Authorization = %q", got)
	}
	if !action.omitCookie {
		t.Fatal("JWT 站点应该省略 Cookie")
	}

	// 没填令牌时要报错，而不是发一个空 Authorization 出去。
	if _, err := buildSpecSigninAction(siteTarget{SiteCode: "sunny"}, spec); err == nil {
		t.Fatal("缺少 JWT 应该报错")
	}
}

// TestResolveSigninToken 验证三种凭据填法都能取出 JWT。
func TestResolveSigninToken(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig"
	cases := []struct{ credential, want string }{
		{jwt, jwt},
		{"  " + jwt + "  ", jwt},
		{"Authorization: Bearer " + jwt, jwt},
		{"authorization=bearer%20" + jwt + "; uid=1", "bearer " + jwt},
		{"uid=1; token=" + jwt + "; sid=2", jwt},
		{"uid=1; access_token=" + jwt, jwt},
		{"uid=1", ""},
		{"", ""},
	}
	for _, item := range cases {
		if got := resolveSigninToken(item.credential); got != item.want {
			t.Fatalf("resolveSigninToken(%q) = %q, want %q", item.credential, got, item.want)
		}
	}
}

// TestInterpretSigninJSON 验证接口返回的 JSON 怎么翻成结论（覆盖各家不同的字段口径）。
func TestInterpretSigninJSON(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		ok     bool
		status string
	}{
		{"success=true", `{"success":true,"message":"签到成功"}`, true, signinStatusSigned},
		{"success=false", `{"success":false,"message":"请先登录"}`, true, signinStatusUnsigned},
		{"ret=0", `{"ret":0,"msg":"ok"}`, true, signinStatusSigned},
		{"ret=1", `{"ret":1,"msg":"已经签到"}`, true, signinStatusSigned},
		{"code=0", `{"code":0,"data":{}}`, true, signinStatusSigned},
		{"errno=1", `{"errno":1,"error":"签到失败"}`, true, signinStatusUnsigned},
		{"status=ok", `{"status":"ok"}`, true, signinStatusSigned},
		{"status=fail", `{"status":"fail"}`, true, signinStatusUnsigned},
		{"只有文案", `{"message":"签到成功，获得 5 个积分"}`, true, signinStatusSigned},
		{"无法判定", `{"foo":"bar"}`, true, signinStatusUnsigned},
		{"不是 JSON", `<html><body>签到</body></html>`, false, ""},
		{"坏 JSON", `{"success":`, false, ""},
	}
	for _, item := range cases {
		probe, ok := interpretSigninJSON(item.body)
		if ok != item.ok {
			t.Fatalf("%s: ok = %v, want %v", item.name, ok, item.ok)
		}
		if !ok {
			continue
		}
		if probe.Status != item.status {
			t.Fatalf("%s: status = %q, want %q（message=%q）", item.name, probe.Status, item.status, probe.Message)
		}
		if probe.Support != signinSupportAttendance {
			t.Fatalf("%s: support = %q", item.name, probe.Support)
		}
	}
}

// TestSigninOnceSkipsUnconfiguredSite 验证清单里没有的站点：记 skip 而不是 fail。
func TestSigninOnceSkipsUnconfiguredSite(t *testing.T) {
	service, capRepo := newSigninCapTestService(t)
	status, message := service.signinOnce(context.Background(), siteTarget{SiteCode: "not-in-list", Nickname: "未配置站"}, "")
	if status != "skip" {
		t.Fatalf("status = %q, want skip（message=%q）", status, message)
	}
	cap, err := capRepo.GetBySiteCode("not-in-list")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if cap.Support != signinSupportNone || cap.LastResult != "skip" {
		t.Fatalf("落库不对: %+v", cap)
	}
}
