package sitetask

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件处理 Sunny（sunnypt.top）的签到。
//
// 站点 2026-12 升级到 Next.js + REST 新框架（app 0.0.24）后，鉴权分了两层：
//  1. 浏览器会话：Cookie `AuthSession=<会话 JWT>`；
//  2. 业务 API：`GET /api/auth/session` 用会话 Cookie 换一次性/短效 `data.accessToken`，
//     再拿它做 `Authorization: Bearer <accessToken>` 调 api.sunnypt.top。
//
// ⚠️ 直接把 Cookie 里的 AuthSession 当 Bearer 发，旧版能过、新版一律
// 401 {"code":401000,"msg":"用户未登录"}（实测 2026-12-29）。
//
// 签到链路（2026-12-29 用线上 Cookie 实测）：
//  1. GET  {web}/api/auth/session（Cookie: AuthSession=…）→ data.accessToken；
//  2. GET  {api}/api/v1/attendance/status（Bearer）→ data.checked_in 判是否今日已签；
//  3. POST {api}/api/v1/attendance/check-in（Bearer + Content-Type: application/json，
//     body `{}`）→ data.points / base_points / days；
//  4. 再 GET status 确认 checked_in=true 才记成功（响应文案只用来拼提示）。
//
// 判定口径与好学（hxpt）、TTG 同构：先读状态（已签 skip），提交后回读确认。

const (
	// sunnyDefaultAPIBase 是业务 API 的默认域名（站点网页在 sunnypt.top，API 在 api.sunnypt.top）。
	sunnyDefaultAPIBase = "https://api.sunnypt.top"
	// sunnySessionPath 是「Cookie 换 accessToken」的接口（站点网页域）。
	sunnySessionPath = "/api/auth/session"
	// sunnyStatusPath 是签到状态接口（GET，API 域）。
	sunnyStatusPath = "/api/v1/attendance/status"
	// sunnyCheckinPath 是签到提交接口（POST JSON，API 域）。
	sunnyCheckinPath = "/api/v1/attendance/check-in"
	// sunnyConfirmRetryDelay 是提交后第一次回读仍未签时的等待。
	sunnyConfirmRetryDelay = 1200 * time.Millisecond
)

// sunnyStatus 是 GET /api/v1/attendance/status 的 data 里签到流程关心的字段。
type sunnyStatus struct {
	// CheckedIn 用指针区分「false」与「字段缺失」——缺失时不能当未签，否则会重复提交。
	CheckedIn *bool `json:"checked_in"`
	Days      int   `json:"days"`
	TotalDays int   `json:"total_days"`
}

// sunnyCheckinResult 是 POST /api/v1/attendance/check-in 的 data。
type sunnyCheckinResult struct {
	Points      int `json:"points"`
	BasePoints  int `json:"base_points"`
	StreakBonus int `json:"streak_bonus"`
	Days        int `json:"days"`
}

// sunnyAPIEnvelope 是 Sunny API 的统一响应外壳：{code, msg, data}。
type sunnyAPIEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// sunnySessionCookie 把站点管理里填的凭据整理成请求 /api/auth/session 的 Cookie 头。
//
// 兼容三种填法：完整 Cookie 串（AuthSession=…）、裸会话 JWT（eyJ…）、
// Bearer/AuthSession 包装。空返回空串。
func sunnySessionCookie(credential string) string {
	raw := strings.TrimSpace(credential)
	if raw == "" {
		return ""
	}
	if lower := strings.ToLower(raw); strings.HasPrefix(lower, "authorization:") {
		raw = strings.TrimSpace(raw[len("authorization:"):])
	}
	if lower := strings.ToLower(raw); strings.HasPrefix(lower, "bearer ") {
		raw = strings.TrimSpace(raw[len("bearer "):])
	}
	if len(raw) > 0 && !strings.Contains(raw, "=") && strings.Count(raw, ".") == 2 {
		return "AuthSession=" + raw
	}
	return raw
}

// parseSunnySessionToken 解析 /api/auth/session 响应里的 accessToken。
//
// 实测响应：{"data":{"accessToken":"eyJ…","capabilities":[],"sessionVersion":2,…}}；
// 同时兼容顶层 accessToken（旧版）。未登录时 data 为空/无 accessToken → 返回错误。
func parseSunnySessionToken(body []byte) (string, error) {
	var payload struct {
		AccessToken string `json:"accessToken"`
		Data        struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("Sunny 会话接口响应非 JSON：%s", snippet(string(body)))
	}
	token := strings.TrimSpace(payload.Data.AccessToken)
	if token == "" {
		token = strings.TrimSpace(payload.AccessToken)
	}
	if token == "" {
		return "", fmt.Errorf("Sunny 登录态已失效（/api/auth/session 无 accessToken）：请重新登录 sunnypt.top 并更新站点 Cookie")
	}
	return token, nil
}

// sunnyAPIError 把非 0 的 code/msg 翻成给用户看的错误。
func sunnyAPIError(code int, msg string) error {
	message := strings.TrimSpace(msg)
	if code == 401000 || code == 401001 {
		return fmt.Errorf("Sunny 登录态已失效（code=%d，%s）：请重新登录 sunnypt.top 并更新站点 Cookie", code, firstNonEmptyText(message, "用户未登录"))
	}
	return fmt.Errorf("Sunny 接口返回 code=%d：%s", code, firstNonEmptyText(message, "未知错误"))
}

// parseSunnyStatusBody 解析状态接口响应；code 非 0 返回 sunnyAPIError。
func parseSunnyStatusBody(body []byte) (sunnyStatus, error) {
	var env sunnyAPIEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return sunnyStatus{}, fmt.Errorf("Sunny 状态接口响应非 JSON：%s", snippet(string(body)))
	}
	if env.Code != 0 {
		return sunnyStatus{}, sunnyAPIError(env.Code, env.Msg)
	}
	var status sunnyStatus
	if err := json.Unmarshal(env.Data, &status); err != nil {
		return sunnyStatus{}, fmt.Errorf("Sunny 状态接口 data 解析失败：%w", err)
	}
	if status.CheckedIn == nil {
		return sunnyStatus{}, fmt.Errorf("Sunny 状态接口缺少 checked_in 字段：%s", snippet(string(body)))
	}
	return status, nil
}

// parseSunnyCheckinBody 解析签到提交响应；code 非 0 返回 sunnyAPIError。
func parseSunnyCheckinBody(body []byte) (sunnyCheckinResult, error) {
	var env sunnyAPIEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return sunnyCheckinResult{}, fmt.Errorf("Sunny 提交接口响应非 JSON：%s", snippet(string(body)))
	}
	if env.Code != 0 {
		return sunnyCheckinResult{}, sunnyAPIError(env.Code, env.Msg)
	}
	var result sunnyCheckinResult
	if len(env.Data) > 0 && string(env.Data) != "null" {
		_ = json.Unmarshal(env.Data, &result)
	}
	return result, nil
}

// signinSunny 执行一轮 Sunny 签到，返回（状态, 说明）。
//
// 参数/返回：spec.URL 是站点网页地址（取 origin 调 /api/auth/session），
// spec.APIBase 是 API 域名（空则用 sunnyDefaultAPIBase）。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
func (s *Service) signinSunny(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, string) {
	webOrigin := hxptOrigin(spec.URL)
	pageURL := strings.TrimSpace(spec.URL)
	if webOrigin == "" {
		pageURL = "https://sunnypt.top/home"
		webOrigin = "https://sunnypt.top"
	}
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    sunnyStatusPath,
		PageURL: pageURL,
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
		logx.Infof(logModule, "签到成功 site=%s url=%s msg=%s", target.Nickname, probe.PageURL, message)
		return "success", message
	}

	cookie := sunnySessionCookie(target.Cookie)
	if cookie == "" {
		return fail("缺少 Sunny 站点 Cookie：请粘贴登录后的 Cookie（含 AuthSession）")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(spec.APIBase), "/")
	if apiBase == "" {
		apiBase = sunnyDefaultAPIBase
	}
	webHeaders := map[string]string{
		"Cookie":          cookie,
		"Accept":          "application/json",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Origin":          webOrigin,
		"Referer":         webOrigin + "/home",
	}

	// 1) Cookie 换 accessToken。
	body, code, err := doTaskRequest(ctx, http.MethodGet, webOrigin+sunnySessionPath, webHeaders, "")
	if err != nil {
		return fail("Sunny 会话接口请求失败：" + err.Error())
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fail("Sunny 登录态已失效（/api/auth/session 返回 HTTP " + fmt.Sprint(code) + "）：请重新登录 sunnypt.top 并更新站点 Cookie")
	}
	if code < 200 || code >= 300 {
		return fail(fmt.Sprintf("Sunny 会话接口返回 HTTP %d：%s", code, snippet(string(body))))
	}
	accessToken, err := parseSunnySessionToken(body)
	if err != nil {
		return fail(err.Error())
	}
	apiHeaders := map[string]string{
		"Authorization":   "Bearer " + accessToken,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Origin":          webOrigin,
		"Referer":         webOrigin + "/home",
	}

	// 2) 先读状态：今日已签 → skip。
	statusURL := apiBase + sunnyStatusPath
	status, err := fetchSunnyStatus(ctx, statusURL, apiHeaders)
	if err != nil {
		return fail(err.Error())
	}
	logx.Infof(logModule, "Sunny 签到探测 site=%s checked_in=%v days=%d", target.Nickname, *status.CheckedIn, status.Days)
	if *status.CheckedIn {
		return skip("今日已签到")
	}

	// 3) 提交签到（POST JSON {}）。
	checkinHeaders := map[string]string{
		"Authorization":   "Bearer " + accessToken,
		"Accept":          "*/*",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Content-Type":    "application/json",
		"Origin":          webOrigin,
		"Referer":         webOrigin + "/home",
	}
	body, code, err = doTaskRequest(ctx, http.MethodPost, apiBase+sunnyCheckinPath, checkinHeaders, "{}")
	if err != nil {
		return fail("Sunny 签到提交失败：" + err.Error())
	}
	text := string(body)
	result, parseErr := parseSunnyCheckinBody(body)
	if code == http.StatusUnauthorized {
		return fail(sunnyAPIError(401000, "用户未登录").Error())
	}
	if code < 200 || code >= 300 {
		if parseErr != nil {
			return fail(fmt.Sprintf("Sunny 签到接口返回 HTTP %d：%s", code, snippet(text)))
		}
		return fail(parseErr.Error())
	}
	if parseErr != nil {
		logx.Warnf(logModule, "Sunny 签到提交响应异常 site=%s err=%v body=%s", target.Nickname, parseErr, snippet(text))
	}

	// 4) 回读状态确认：以 checked_in 为准，提交响应只当提示。
	confirmed := false
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 && !waitSigninDelay(ctx, sunnyConfirmRetryDelay) {
			return fail("签到确认已中止（上下文取消）")
		}
		after, err := fetchSunnyStatus(ctx, statusURL, apiHeaders)
		if err != nil {
			if attempt == 2 {
				return fail("提交后复查 Sunny 签到状态失败：" + err.Error())
			}
			continue
		}
		if *after.CheckedIn {
			confirmed = true
			if result.Days == 0 && after.Days > 0 {
				result.Days = after.Days
			}
			break
		}
	}
	if !confirmed {
		if parseErr != nil {
			return fail("提交后状态仍显示今天未签到（响应：" + parseErr.Error() + "）")
		}
		return fail("提交后状态仍显示今天未签到")
	}
	points := result.Points
	if points <= 0 {
		points = result.BasePoints
	}
	message := "签到成功"
	if points > 0 {
		message = fmt.Sprintf("签到成功（+%d 魔力）", points)
		if result.Days > 0 {
			message += fmt.Sprintf("，连签 %d 天", result.Days)
		}
	}
	return succeed(message)
}

// fetchSunnyStatus 请求签到状态接口并解析 checked_in。
func fetchSunnyStatus(ctx context.Context, statusURL string, headers map[string]string) (sunnyStatus, error) {
	body, code, err := doTaskRequest(ctx, http.MethodGet, statusURL, headers, "")
	if err != nil {
		return sunnyStatus{}, err
	}
	if code == http.StatusUnauthorized {
		return sunnyStatus{}, sunnyAPIError(401000, "用户未登录")
	}
	if code < 200 || code >= 300 {
		return sunnyStatus{}, fmt.Errorf("Sunny 签到状态接口返回 HTTP %d：%s", code, snippet(string(body)))
	}
	return parseSunnyStatusBody(body)
}
