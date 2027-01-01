package sitetask

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 本文件覆盖 Sunny（sunnypt）这类「自研 REST + 状态接口回读」的签到链路：
//   - 站点 Cookie 字段里存的是 "AuthSession=eyJ…" 整串时，也要能取出 JWT；
//   - 状态接口显示今天已签 → 直接 skip，不再发提交请求；
//   - 提交后状态接口确认已签 → success；仍未签 → fail（不认响应文案）。

const probeJWT = "eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjEyMzM2fQ.c2ln"

// TestResolveSigninTokenFromAuthSessionCookie 确认 AuthSession 这类非白名单键名也能取到 JWT。
func TestResolveSigninTokenFromAuthSessionCookie(t *testing.T) {
	cases := map[string]string{
		probeJWT:                  probeJWT,
		"Bearer " + probeJWT:      probeJWT,
		"AuthSession=" + probeJWT: probeJWT,
		"foo=1; AuthSession=" + probeJWT + "; b=2": probeJWT,
		"token=" + probeJWT:                        probeJWT,
	}
	for input, want := range cases {
		if got := resolveSigninToken(input); got != want {
			t.Fatalf("resolveSigninToken(%q) = %q，期望 %q", input, got, want)
		}
	}
	if got := resolveSigninToken("uid=12336; lang=zh"); got != "" {
		t.Fatalf("没有 JWT 的 Cookie 串应返回空，实际 %q", got)
	}
}

// TestResolveSigninTokenUnwrapsAuthSession 确认外层会话 JWT 会被解成 payload 里的 accessToken。
//
// Sunny 的 AuthSession 是 HS256 会话 JWT，真正能过 API 鉴权的是 payload.accessToken；
// 拿外层当 Bearer 一律 401 {"code":401000,"msg":"用户未登录"}。
func TestResolveSigninTokenUnwrapsAuthSession(t *testing.T) {
	const inner = "eyJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjEyMzM2fQ.aW5uZXI"
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"accessToken":"` + inner + `","userId":12336}`))
	outer := "eyJhbGciOiJIUzI1NiJ9." + payload + ".b3V0ZXI"
	for _, input := range []string{outer, "AuthSession=" + outer, "other=1; AuthSession=" + outer} {
		if got := resolveSigninToken(input); got != inner {
			t.Fatalf("应取到内层 accessToken，实际 %q（输入 %q）", got, input)
		}
	}
}

// TestSunnySpecUsesSessionFlow 确认 Sunny 走专用 Flow（新版必须先用 Cookie 换 accessToken）。
func TestSunnySpecUsesSessionFlow(t *testing.T) {
	spec, ok := signinSpecFor("sunny")
	if !ok {
		t.Fatal("sunny 未配置签到入口")
	}
	if spec.Flow != "sunny" {
		t.Fatalf("sunny Flow=%q，期望 sunny", spec.Flow)
	}
	if spec.URL != "https://sunnypt.top/home" {
		t.Fatalf("sunny URL=%q，期望站点网页首页", spec.URL)
	}
	if spec.APIBase != "https://api.sunnypt.top" {
		t.Fatalf("sunny APIBase=%q，期望 https://api.sunnypt.top", spec.APIBase)
	}
}

// fakeSunny 是假站点：status 报签到状态，check-in 收到就按 signOnCheckin 决定是否「签上」。
type fakeSunny struct {
	checked       atomic.Bool
	checkins      atomic.Int32
	signOnCheckin bool
}

func (f *fakeSunny) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			if f.checked.Load() {
				w.Write([]byte(`{"code":0,"data":{"checked_in":true,"days":1}}`))
				return
			}
			w.Write([]byte(`{"code":0,"data":{"checked_in":false}}`))
		case "/check-in":
			f.checkins.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+probeJWT {
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(`{"code":401001,"msg":"未登录"}`))
				return
			}
			if f.signOnCheckin {
				f.checked.Store(true)
			}
			w.Write([]byte(`{"code":0,"msg":"签到成功"}`))
		default:
			http.NotFound(w, r)
		}
	})
}

// TestSigninByAPIStatusSkipsWhenAlreadySigned 今天已签时不提交，返回 skip。
func TestSigninByAPIStatusSkipsWhenAlreadySigned(t *testing.T) {
	fake := &fakeSunny{}
	fake.checked.Store(true)
	status, message := runProbeAPISignin(t, fake)
	if status != "skip" || message != "今日已签到" {
		t.Fatalf("已签站点应 skip/今日已签到，实际 %s/%s", status, message)
	}
	if got := fake.checkins.Load(); got != 0 {
		t.Fatalf("已签站点不应再发提交请求，实际提交 %d 次", got)
	}
}

// TestSigninByAPIStatusSuccessAfterCheckin 提交后状态接口确认已签 → success。
func TestSigninByAPIStatusSuccessAfterCheckin(t *testing.T) {
	fake := &fakeSunny{signOnCheckin: true}
	status, message := runProbeAPISignin(t, fake)
	if status != "success" {
		t.Fatalf("提交后已签应判 success，实际 %s/%s", status, message)
	}
	if got := fake.checkins.Load(); got != 1 {
		t.Fatalf("应提交 1 次，实际 %d 次", got)
	}
}

// TestSigninByAPIStatusFailsWhenStillUnsigned 响应说成功但状态接口仍显示未签 → fail。
func TestSigninByAPIStatusFailsWhenStillUnsigned(t *testing.T) {
	fake := &fakeSunny{} // 提交后仍不签
	status, message := runProbeAPISignin(t, fake)
	if status != "fail" {
		t.Fatalf("状态接口未签应判 fail，实际 %s/%s", status, message)
	}
	if !strings.Contains(message, "未签到") {
		t.Fatalf("失败说明应指出仍未签到，实际 %q", message)
	}
}

// TestSigninByAPIStatusRejectsTokenMissing 无凭据时应报「缺少签到令牌」而不是发请求。
// （sunny 已改走 Flow 专用链路，这里用内联 spec 覆盖 TokenFromCredential 通用能力。）
func TestSigninByAPIStatusRejectsTokenMissing(t *testing.T) {
	spec := signinTargetSpec{
		URL:                 "https://api.example.test/check-in",
		Method:              http.MethodPost,
		TokenFromCredential: true,
	}
	if _, err := buildSpecSigninAction(siteTarget{SiteCode: "example"}, spec); err == nil {
		t.Fatal("空凭据应报缺少签到令牌")
	}
}

// runProbeAPISignin 用假站点跑一轮 signinByAPIStatus（Service 未注入仓库，不写库）。
func runProbeAPISignin(t *testing.T, fake *fakeSunny) (string, string) {
	t.Helper()
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	spec := signinTargetSpec{
		URL:                 srv.URL + "/check-in",
		Method:              http.MethodPost,
		TokenFromCredential: true,
		VerifyURL:           srv.URL + "/status",
		Headers: map[string]string{
			"Accept":  "*/*",
			"Origin":  srv.URL,
			"Referer": srv.URL + "/",
		},
	}
	target := siteTarget{SiteCode: "sunny", Nickname: "Sunny", Cookie: "AuthSession=" + probeJWT}
	action, err := buildSpecSigninAction(target, spec)
	if err != nil {
		t.Fatalf("构建签到动作失败: %v", err)
	}
	probe := signinProbe{Support: signinSupportAttendance, Status: signinStatusUnknown, PageURL: spec.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return (&Service{}).signinByAPIStatus(ctx, target, probe, action, spec.VerifyURL)
}
