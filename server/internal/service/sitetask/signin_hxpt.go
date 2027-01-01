package sitetask

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件处理好学（hxpt，www.hxpt.org）的签到。
//
// 站点 2026-11 已从 NexusPHP 迁到 FluxTorrent（Rust + Next.js），/checkin 是前端页，
// 签到必须走 JSON API（2026-12-29 从前端 chunk 还原）：
//  1. GET  /api/v1/attendance           → data.checked_today / streak / makeup_cards；
//  2. GET  /api/v1/me/csrf              → {csrf_token}（同时 Set-Cookie flux_csrf，7 天有效）；
//  3. POST /api/v1/attendance/checkin   body {} → data.reward / streak；
//  4. GET  /api/v1/attendance/calendar?ym=YYYY-MM （页面日历，签到流程用不上）。
//
// 鉴权与发种一致：**网页会话 Cookie**（flux_token JWT + flux.session），
// 开放 API Token（fxo_…）不认这两个端点（实测 401/2001 未认证）。POST 必须
// **同时**带 Cookie 里的 `flux_csrf=<令牌>` 和请求头 `x-csrf-token: <同一令牌>`，
// 缺任一个或两者不一致站点都回 403 {"code":2003,"message":"无权限"}。
// 令牌不要求老卫粘贴的 Cookie 里自带（实测线上 Cookie 只有 flux_token/flux.session，
// 站点常态不带）——签到前固定调一次 /api/v1/me/csrf 现取，并补进 POST 的 Cookie 头。
//
// ⚠️ flux_token 是 JWT，约 30 天过期（线上那把 2026-12-08 已过期 → 全部 401），
// 过期后必须重新登录站点、把新 Cookie 贴回站点管理。
//
// 判定口径与 Sunny 的 API 状态链路同构：先 GET 状态判已签（已签 skip），提交后
// 再 GET 状态确认 checked_today=true 才记成功；POST 的响应（reward/streak）只用来
// 拼提示文案，不单独当成功依据。

const (
	// hxptAttendancePath 是签到状态接口（GET）。
	hxptAttendancePath = "/api/v1/attendance"
	// hxptCheckinPath 是签到提交接口（POST JSON）。
	hxptCheckinPath = "/api/v1/attendance/checkin"
	// hxptCSRFPath 是「现取 CSRF 令牌」的接口（GET，同时下发 flux_csrf cookie）。
	hxptCSRFPath = "/api/v1/me/csrf"
	// hxptCSRFCookie 是站点放 CSRF 令牌的 Cookie 名（值与 x-csrf-token 头一致）。
	hxptCSRFCookie = "flux_csrf"
	// hxptCSRFHeader 是写请求必须带的 CSRF 头。
	hxptCSRFHeader = "x-csrf-token"
	// hxptConfirmRetryDelay 是提交后第一次回读仍未签时的等待（落库与可见可能差秒级）。
	hxptConfirmRetryDelay = 1200 * time.Millisecond
)

// hxptEnvelope 是 FluxTorrent API 的统一响应外壳：{code, message, data}。
// code=0 成功；2001 未认证（会话失效）；2003 无权限（缺/错 CSRF）；
// 1004 接口不存在；1002 业务错误（签到场景多为「今天已签到」）。
type hxptEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// hxptAttendanceStatus 是 GET /api/v1/attendance 的 data 里签到流程关心的字段。
type hxptAttendanceStatus struct {
	CheckedToday bool `json:"checked_today"`
	Streak       int  `json:"streak"`
	MakeupCards  int  `json:"makeup_cards"`
}

// hxptCheckinResult 是 POST /api/v1/attendance/checkin 的 data 里签到流程关心的字段。
type hxptCheckinResult struct {
	Reward int `json:"reward"`
	Streak int `json:"streak"`
}

// hxptCookieValue 从 Cookie 串里取指定键的值（站点把 CSRF 令牌放在 flux_csrf 里）。
func hxptCookieValue(cookie, name string) string {
	for _, pair := range strings.Split(cookie, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok || strings.TrimSpace(key) != name {
			continue
		}
		return strings.TrimSpace(value)
	}
	return ""
}

// withHXPTCookieValue 返回把 name=value 写进 Cookie 串（同名旧值剔除）后的结果。
// 用来把 /api/v1/me/csrf 现取的 flux_csrf 补进 POST 的 Cookie 头：站点要求
// Cookie 与 x-csrf-token 头里的令牌同时存在且一致（2026-12-29 实测）。
func withHXPTCookieValue(cookie, name, value string) string {
	parts := make([]string, 0, 4)
	for _, pair := range strings.Split(cookie, ";") {
		trimmed := strings.TrimSpace(pair)
		if trimmed == "" {
			continue
		}
		key, _, ok := strings.Cut(trimmed, "=")
		if ok && strings.TrimSpace(key) == name {
			continue
		}
		parts = append(parts, trimmed)
	}
	parts = append(parts, name+"="+value)
	return strings.Join(parts, "; ")
}

// parseHXPTCSRFToken 解析 /api/v1/me/csrf 响应里的 CSRF 令牌。
//
// 实测响应体是裸的 {"csrf_token":"…"}（没有 {code,data} 外壳）；也兼容带外壳的写法。
// 失败场景：非 JSON、code 非 0、token 为空。
func parseHXPTCSRFToken(body []byte) (string, error) {
	var payload struct {
		CSRFToken string `json:"csrf_token"`
		Code      *int   `json:"code"`
		Message   string `json:"message"`
		Data      struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("好学 CSRF 接口响应非 JSON：%s", snippet(string(body)))
	}
	if payload.Code != nil && *payload.Code != 0 {
		return "", newHXPTAPIError(hxptEnvelope{Code: *payload.Code, Message: payload.Message})
	}
	token := strings.TrimSpace(payload.CSRFToken)
	if token == "" {
		token = strings.TrimSpace(payload.Data.CSRFToken)
	}
	if token == "" {
		return "", fmt.Errorf("好学 CSRF 接口响应缺少 csrf_token：%s", snippet(string(body)))
	}
	return token, nil
}

// fetchHXPTCSRF 向站点现取一个 CSRF 令牌。
//
// 参数/返回：csrfURL 为 /api/v1/me/csrf 地址，headers 必须含会话 Cookie。
// 失败场景：网络错误、HTTP 非 2xx（401 会话失效单独点明）、响应里没有令牌。
// 副作用：向站点发起 1 次 GET（站点会顺带 Set-Cookie flux_csrf）。
func fetchHXPTCSRF(ctx context.Context, csrfURL string, headers map[string]string) (string, error) {
	body, code, err := doTaskRequest(ctx, http.MethodGet, csrfURL, headers, "")
	if err != nil {
		return "", err
	}
	if code == http.StatusUnauthorized {
		return "", newHXPTAPIError(hxptEnvelope{Code: 2001, Message: "未认证"})
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("好学 CSRF 接口返回 HTTP %d：%s", code, snippet(string(body)))
	}
	return parseHXPTCSRFToken(body)
}

// parseHXPTEnvelope 解析 FluxTorrent API 的响应外壳（非 JSON 时返回错误，交给调用方拼提示）。
func parseHXPTEnvelope(body []byte) (hxptEnvelope, error) {
	var env hxptEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return hxptEnvelope{}, fmt.Errorf("响应非 JSON：%s", snippet(string(body)))
	}
	return env, nil
}

// parseHXPTAttendanceStatus 解析 GET /api/v1/attendance 的 data，回答「今天签没签」。
//
// 失败场景：非 JSON、code 非 0（2001 会话失效 / 其它）、data 里没有 checked_today 字段。
// 副作用：无（纯函数）。
func parseHXPTAttendanceStatus(body []byte) (hxptAttendanceStatus, error) {
	env, err := parseHXPTEnvelope(body)
	if err != nil {
		return hxptAttendanceStatus{}, err
	}
	if env.Code != 0 {
		return hxptAttendanceStatus{}, newHXPTAPIError(env)
	}
	var status hxptAttendanceStatus
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return hxptAttendanceStatus{}, fmt.Errorf("状态接口 data 为空：%s", snippet(string(body)))
	}
	if err := json.Unmarshal(env.Data, &status); err != nil {
		return hxptAttendanceStatus{}, fmt.Errorf("状态接口 data 解析失败：%w", err)
	}
	// checked_today 缺失时不能当成 false（会误判成未签并重复提交），回读原文报错。
	if !strings.Contains(string(env.Data), `"checked_today"`) {
		return hxptAttendanceStatus{}, fmt.Errorf("状态接口没有 checked_today 字段：%s", snippet(string(body)))
	}
	return status, nil
}

// parseHXPTCheckinResult 解析 POST /api/v1/attendance/checkin 的 data（reward/streak）。
//
// 放宽：data 缺失或字段缺失时返回零值（成功与否由调用方回读状态接口判定）。
// 失败场景：非 JSON、code 非 0（返回 newHXPTAPIError）。
// 副作用：无（纯函数）。
func parseHXPTCheckinResult(body []byte) (hxptCheckinResult, error) {
	env, err := parseHXPTEnvelope(body)
	if err != nil {
		return hxptCheckinResult{}, err
	}
	if env.Code != 0 {
		return hxptCheckinResult{}, newHXPTAPIError(env)
	}
	var result hxptCheckinResult
	if len(env.Data) > 0 && string(env.Data) != "null" {
		_ = json.Unmarshal(env.Data, &result)
	}
	return result, nil
}

// newHXPTAPIError 把非 0 的 code/message 翻成给用户看的错误。
//
// 2001 单独点明登录态失效（FluxTorrent 会话 Cookie 过期是线上最常见的情况），
// 其余按原样把 code/message 带出去排查。
func newHXPTAPIError(env hxptEnvelope) error {
	message := strings.TrimSpace(env.Message)
	switch env.Code {
	case 2001:
		return fmt.Errorf("好学登录态已失效（%s，HTTP 401）：请重新登录 hxpt.org 并更新站点 Cookie", firstNonEmptyText(message, "未认证"))
	case 2003:
		return fmt.Errorf("好学 CSRF 校验失败（%s，code 2003）：CSRF 令牌与 Cookie 不匹配，请重新登录 hxpt.org 并更新站点 Cookie", firstNonEmptyText(message, "无权限"))
	}
	return fmt.Errorf("好学接口返回 code=%d：%s", env.Code, firstNonEmptyText(message, "未知错误"))
}

// errorsIsHXPTUnauthorized 判断错误是不是「好学登录态失效（code 2001）」。
func errorsIsHXPTUnauthorized(err error) bool {
	return err != nil && strings.Contains(err.Error(), "好学登录态已失效")
}

// signinHXPT 执行一轮好学签到，返回（状态, 说明）。
//
// 参数/返回：target 提供会话 Cookie（含 flux_csrf），spec.URL 为签到页地址（取 origin）。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
// 失败场景：Cookie 缺失或失效、缺 flux_csrf、接口非 2xx、提交后状态仍显示未签到。
// 副作用：向站点发起 2~3 次请求并写签到状态。
func (s *Service) signinHXPT(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, string) {
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    signinSpecPath(spec),
		PageURL: strings.TrimSpace(spec.URL),
	}
	fail := func(message string) (string, string) {
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(message, 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", message
	}
	skip := func(message string) (string, string) {
		probe.Status = signinStatusSigned
		probe.Message = message
		s.saveSigninState(target, probe, "", "skip")
		return "skip", message
	}
	succeed := func(message string) (string, string) {
		probe.Status = signinStatusSigned
		probe.Message = truncateRunes(message, 200)
		s.saveSigninState(target, probe, formatTaskTime(time.Now()), "success")
		logx.Infof(logModule, "签到成功 site=%s url=%s msg=%s", target.Nickname, hxptOrigin(spec.URL)+hxptCheckinPath, message)
		return "success", message
	}

	origin := hxptOrigin(spec.URL)
	if origin == "" {
		return fail("好学签到入口地址无效")
	}
	cookie := strings.TrimSpace(target.Cookie)
	if cookie == "" {
		return fail("缺少好学站点 Cookie：请粘贴登录后的完整 Cookie（含 flux_token）")
	}
	statusURL := origin + hxptAttendancePath
	checkinURL := origin + hxptCheckinPath
	csrfURL := origin + hxptCSRFPath
	headers := map[string]string{
		"Cookie":          cookie,
		"Accept":          "application/json",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Referer":         strings.TrimSpace(spec.URL),
		"Origin":          origin,
	}

	// 1) 先读状态：已签直接跳过，不重复打卡。
	status, err := fetchHXPTAttendanceStatus(ctx, statusURL, headers)
	if err != nil {
		return fail(err.Error())
	}
	logx.Infof(logModule, "好学签到探测 site=%s checked_today=%v streak=%d", target.Nickname, status.CheckedToday, status.Streak)
	if status.CheckedToday {
		return skip("今日已签到")
	}

	// 2) 现取 CSRF 令牌：POST 必须同时带 Cookie 里的 flux_csrf 与 x-csrf-token 头
	//    （缺一或值不一致都回 403/2003）。不依赖老卫粘贴的 Cookie 是否含 flux_csrf。
	csrf, csrfErr := fetchHXPTCSRF(ctx, csrfURL, headers)
	if csrfErr != nil {
		if errorsIsHXPTUnauthorized(csrfErr) {
			return fail(csrfErr.Error())
		}
		// 取新令牌失败时退回 Cookie 里可能已有的旧值（7 天内有效）。
		if existing := hxptCookieValue(cookie, hxptCSRFCookie); existing != "" {
			csrf = existing
		} else {
			return fail("获取好学 CSRF 令牌失败：" + csrfErr.Error())
		}
	}

	// 3) 提交签到（POST JSON {}，Cookie 补 flux_csrf，带 x-csrf-token）。
	postHeaders := map[string]string{
		"Cookie":          withHXPTCookieValue(cookie, hxptCSRFCookie, csrf),
		"Accept":          "*/*",
		"Content-Type":    "application/json",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Referer":         strings.TrimSpace(spec.URL),
		"Origin":          origin,
		hxptCSRFHeader:    csrf,
	}
	body, code, err := doTaskRequest(ctx, http.MethodPost, checkinURL, postHeaders, "{}")
	if err != nil {
		return fail("好学签到提交失败：" + err.Error())
	}
	if code == http.StatusUnauthorized {
		return fail(newHXPTAPIError(hxptEnvelope{Code: 2001, Message: "未认证"}).Error())
	}
	text := string(body)
	result, parseErr := parseHXPTCheckinResult(body)
	if code < 200 || code >= 300 {
		if parseErr != nil {
			return fail(fmt.Sprintf("好学签到接口返回 HTTP %d：%s", code, snippet(text)))
		}
		return fail(parseErr.Error())
	}
	if parseErr != nil {
		logx.Warnf(logModule, "好学签到提交响应异常 site=%s err=%v body=%s", target.Nickname, parseErr, snippet(text))
	}

	// 4) 回读状态确认：以 checked_today 为准，提交响应只当提示。
	confirmed := false
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 && !waitSigninDelay(ctx, hxptConfirmRetryDelay) {
			return fail("签到确认已中止（上下文取消）")
		}
		after, err := fetchHXPTAttendanceStatus(ctx, statusURL, headers)
		if err != nil {
			if attempt == 2 {
				return fail("提交后复查好学签到状态失败：" + err.Error())
			}
			continue
		}
		if after.CheckedToday {
			confirmed = true
			break
		}
	}
	if !confirmed {
		if parseErr != nil {
			return fail("提交后状态仍显示今天未签到（响应：" + parseErr.Error() + "）")
		}
		return fail("提交后状态仍显示今天未签到")
	}
	message := "签到成功"
	if result.Reward > 0 {
		message = "签到成功（+" + strconv.Itoa(result.Reward) + " 魔力）"
		if result.Streak > 0 {
			message += "，连签 " + strconv.Itoa(result.Streak) + " 天"
		}
	}
	return succeed(message)
}

// fetchHXPTAttendanceStatus 请求签到状态接口并解析 checked_today。
//
// 参数/返回：statusURL 为状态接口地址，headers 必须含 Cookie；返回解析后的状态。
// 失败场景：网络错误、HTTP 非 2xx（401 会话失效单独点明）、非 JSON、code 非 0。
// 副作用：向站点发起 1 次 GET。
func fetchHXPTAttendanceStatus(ctx context.Context, statusURL string, headers map[string]string) (hxptAttendanceStatus, error) {
	body, code, err := doTaskRequest(ctx, http.MethodGet, statusURL, headers, "")
	if err != nil {
		return hxptAttendanceStatus{}, err
	}
	if code == http.StatusUnauthorized {
		return hxptAttendanceStatus{}, newHXPTAPIError(hxptEnvelope{Code: 2001, Message: "未认证"})
	}
	if code < 200 || code >= 300 {
		return hxptAttendanceStatus{}, fmt.Errorf("好学签到状态接口返回 HTTP %d：%s", code, snippet(string(body)))
	}
	return parseHXPTAttendanceStatus(body)
}

// hxptOrigin 从签到页地址取 origin（scheme://host），后续拼 API 路径。
func hxptOrigin(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}
