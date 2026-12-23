package sitetask

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件处理 NexusPHP 老版插件签到 plugin_sign-in.php（皇后 open.cd 就是这一套）。
//
// 为什么不能走通用页面解析（三处都对不上）：
//  1. 入口是个「弹框页」：首页右上角 `onclick="javascript:signin(this)"` 的「簽到」按钮
//     只是用 JS 把 plugin_sign-in.php 塞进 iframe，首页本身没有可提交的表单；
//  2. 提交地址是 `plugin_sign-in.php?cmd=signin`，且必须原样带回表单里的 csrf_token
//     （站点在所有 ajax 上校验 X-CSRF-Token，缺了直接拒）；
//  3. 响应是 JSON `{"state":"success","signindays":"N","integral":"M"}`，
//     通用逻辑会把这段 JSON 当纯文本，判成「签到结果无法确认」。
//
// 状态口径（2026-12-13 在 open.cd 实测三种）：
//   - `{"state":"success","signindays":"0","integral":"10"}` → 签成；
//   - `{"state":"false"}`（没有 msg）                        → 今天已经签过；
//   - `{"state":"false","msg":"验证码错误"}`                  → 验证码没过，旧 hash 已被消费，
//     必须重新取插件页拿新 imagehash 再来（拿旧的必错）。
//
// 省请求的判据：首页未签时是 `javascript:signin(this)` 的「簽到」，
// 签过之后换成 `plugin_sign-in.php?cmd=show-log` 的「查看簽到記錄」。
// 所以清单里把 URL 指向首页 —— 已签的那天只要 1 个请求就收工，
// 不用为了从 JSON 里读出「已签」白跑一轮验证码识别。

const (
	// signinPluginPath 是插件签到页的相对地址。
	signinPluginPath = "plugin_sign-in.php"
	// signinPluginMaxAttempts 与 attendance 链路一致：验证码错一次就要重取页面（hash 一次性）。
	signinPluginMaxAttempts = 3
	// signinPluginCaptchaFrames 是每个验证码抓几帧做噪点投票（皇后站噪点很密，3 帧足够）。
	signinPluginCaptchaFrames = 3
)

// signinPluginLanding 是首页上「签到按钮」的状态。
type signinPluginLanding struct {
	// HasButton 表示首页还挂着可点的「簽到」按钮（= 今天没签）。
	HasButton bool
	// Signed 表示首页已经换成「查看簽到記錄」入口（= 今天签过了）。
	Signed bool
}

// parseSigninPluginLanding 从首页 HTML 判断签到按钮处于哪种状态。
//
// 参数/返回：page 为首页或插件页 HTML；返回两种状态标记（可能都不成立，说明这页跟签到无关）。
// 失败场景：无（纯字符串判断）。
// 副作用：无。
func parseSigninPluginLanding(page string) signinPluginLanding {
	lower := strings.ToLower(page)
	landing := signinPluginLanding{}
	if strings.Contains(lower, "javascript:signin(") {
		landing.HasButton = true
	}
	if strings.Contains(lower, "cmd=show-log") {
		landing.Signed = true
	}
	return landing
}

// isSigninPluginPage 判断一帧页面是不是 plugin_sign-in 签到（插件页本身或带签到按钮的首页）。
//
// 判据优先级：
//  1. 入口 URL 本身就是 plugin_sign-in.php；
//  2. 页面里明确出现 plugin_sign-in.php（插件表单 action / 脚本里拼的地址）；
//  3. 首页里出现了签到按钮或「查看簽到記錄」。
//
// ⚠️ 不能拿「页面含 imagehash」当判据：imagehash 是所有 NexusPHP 图形验证码签到表单的
// 通用字段，带验证码的 attendance.php（樱花 2026-12-19 实测）会被误判成插件签到，
// 结果按 AJAX/JSON 提交普通表单，站点明明签上了却因为响应是 HTML 而报「无法确认」。
//
// 注意第 3 条要有：首页 HTML 里并不会出现 plugin_sign-in.php 字样（iframe 地址拼在
// base.js 的 signin() 里），只有按钮与记录链接，所以不能只靠「页面含文件名」。
func isSigninPluginPage(pageURL, page string) bool {
	lower := strings.ToLower(page)
	if strings.Contains(strings.ToLower(pageURL), signinPluginPath) {
		return true
	}
	if strings.Contains(lower, signinPluginPath) {
		return true
	}
	landing := parseSigninPluginLanding(page)
	return landing.HasButton || landing.Signed
}

// signinSigninPlugin 执行一轮 plugin_sign-in 签到，返回（状态, 说明）。
//
// 参数/返回：page 是刚抓到的页面（首页或插件页均可），spec 提供入口地址。
// 返回状态口径与 signinOnce 一致：success / skip / fail。
// 失败场景：找不到签到按钮、没有表单、验证码识别失败、HTTP 非 2xx、JSON 无法判定。
// 副作用：向站点发起 1~N 次请求并写签到状态。
func (s *Service) signinSigninPlugin(ctx context.Context, target siteTarget, spec signinTargetSpec, pageURL, page string) (string, string) {
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    signinSpecPath(spec),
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
		probe.Message = message
		s.saveSigninState(target, probe, formatTaskTime(time.Now()), "success")
		logx.Infof(logModule, "签到成功 site=%s url=%s", target.Nickname, pageURL)
		return "success", message
	}

	// 这一帧是「首页」还是「插件页」：插件页一定带 imagehash，首页一定没有。
	pluginURL := strings.TrimSpace(pageURL)
	pluginPage := page
	if !strings.Contains(strings.ToLower(page), "imagehash") {
		landing := parseSigninPluginLanding(page)
		switch {
		case !landing.HasButton && landing.Signed:
			return skip("今日已签到")
		case !landing.HasButton:
			return fail("签到入口页上没有找到签到按钮（站点可能改版或登录态异常）")
		}
		base, err := url.Parse(pluginURL)
		if err != nil {
			return fail(fmt.Sprintf("签到入口地址无法解析：%v", err))
		}
		pluginURL = resolveURL(base, signinPluginPath)
		fetched, err := fetchSigninPageURL(ctx, target, pluginURL)
		if err != nil {
			return fail(err.Error())
		}
		pluginPage = fetched
	}

	state := parseNexusPHPAttendance(pluginURL, pluginPage)
	logx.Infof(logModule, "插件签到探测 site=%s form=%v captcha=%v action=%s",
		target.Nickname, state.HasForm, state.CaptchaHash != "", state.ActionURL)

	for attempt := 1; attempt <= signinPluginMaxAttempts; attempt++ {
		if !state.HasForm {
			return fail("签到弹框页上没有识别到签到表单")
		}
		form := cloneFormValues(state.Form)
		if state.CaptchaHash != "" {
			code, err := s.solveNexusPHPCaptcha(ctx, target, state)
			if err != nil {
				return fail(err.Error())
			}
			form.Set("imagehash", state.CaptchaHash)
			form.Set("imagestring", code)
		} else {
			form.Del("imagestring")
		}
		outcome, message := s.postSigninPlugin(ctx, target, pluginURL, state.ActionURL, form)
		switch outcome {
		case "success":
			return succeed(message)
		case "skip":
			return skip(message)
		case "captcha":
			if attempt == signinPluginMaxAttempts {
				return fail(fmt.Sprintf("验证码连续 %d 次未通过：%s", attempt, message))
			}
			// 旧 imagehash 已被站点消费，只能重新打开插件页换一个新的。
			logx.Infof(logModule, "插件签到验证码未通过，重新取页面 site=%s attempt=%d msg=%s", target.Nickname, attempt, message)
			refreshed, err := fetchSigninPageURL(ctx, target, pluginURL)
			if err != nil {
				return fail(fmt.Sprintf("验证码未通过后重新打开签到页失败：%v", err))
			}
			state = parseNexusPHPAttendance(pluginURL, refreshed)
			if !state.HasForm {
				return fail("签到弹框页上没有识别到签到表单")
			}
			continue
		default:
			return fail(message)
		}
	}
	return fail("签到未完成（重试次数已用尽）")
}

// postSigninPlugin 提交插件签到表单并按 JSON 判定结果。
//
// 参数/返回：返回（success / skip / captcha / fail, 说明）。
// 失败场景：跨站提交、网络错误、HTTP 非 2xx、响应既不是 JSON 也不是登录页。
// 副作用：向站点提交一次签到表单。
func (s *Service) postSigninPlugin(ctx context.Context, target siteTarget, pageURL, actionURL string, form url.Values) (string, string) {
	if err := ensureSameHost(pageURL, actionURL); err != nil {
		return "fail", err.Error()
	}
	headers := map[string]string{
		"Content-Type":     "application/x-www-form-urlencoded",
		"Referer":          pageURL,
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"X-Requested-With": "XMLHttpRequest",
	}
	// csrf_token 从表单里原样带回（站点在 ajax 上校验 X-CSRF-Token，缺了直接拒）。
	if token := strings.TrimSpace(form.Get("csrf_token")); token != "" {
		headers["X-CSRF-Token"] = token
	}
	if parsed, err := url.Parse(actionURL); err == nil {
		headers["Origin"] = parsed.Scheme + "://" + parsed.Host
	}
	if strings.TrimSpace(target.Cookie) != "" {
		headers["Cookie"] = target.Cookie
	}
	body, status, err := doTaskRequest(ctx, http.MethodPost, actionURL, headers, form.Encode())
	if err != nil {
		return "fail", err.Error()
	}
	text := strings.TrimSpace(string(body))
	if status < 200 || status >= 300 {
		return "fail", fmt.Sprintf("签到请求返回 HTTP %d：%s", status, snippet(text))
	}
	if outcome, message, ok := parseSigninPluginResponse(text); ok {
		return outcome, message
	}
	if isLoginPage(text) {
		return "fail", "登录态已失效（站点返回登录页）"
	}
	return "fail", fmt.Sprintf("签到结果无法确认：%s", snippet(text))
}

// parseSigninPluginResponse 解析插件签到的 JSON 响应。
//
// 参数/返回：text 为响应原文；返回（success/skip/captcha/fail, 说明, 是否识别成 JSON）。
// 失败场景：响应里没有 JSON 对象时返回 ok=false，交给调用方按登录页/未知响应处理。
// 副作用：无。
//
// signindays / integral 用 RawMessage 接：站点这两个字段现在给的是字符串（"10"），
// 但换皮肤/换版本后可能变成数字，写死 string 会整条解析失败。
func parseSigninPluginResponse(text string) (string, string, bool) {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return "", "", false
	}
	var payload struct {
		State      string          `json:"state"`
		Msg        string          `json:"msg"`
		SigninDays json.RawMessage `json:"signindays"`
		Integral   json.RawMessage `json:"integral"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return "", "", false
	}
	state := strings.ToLower(strings.TrimSpace(payload.State))
	message := strings.TrimSpace(payload.Msg)
	switch {
	case state == "success":
		detail := strings.TrimSpace(jsonScalarText(payload.Integral))
		if detail != "" {
			return "success", fmt.Sprintf("签到成功（+%s 魔力）", detail), true
		}
		return "success", "签到成功", true
	case strings.Contains(message, "验证码") || strings.Contains(message, "驗證碼"):
		return "captcha", message, true
	case state == "false" || state == "error" || state == "fail":
		if message == "" {
			// 实测：今天已经签过时站点只回 {"state":"false"}，不带任何文案。
			// 这不是失败，是「今天不用再签」，按已签处理才不会天天报红。
			return "skip", "今日已签到", true
		}
		return "fail", message, true
	}
	return "", "", false
}

// jsonScalarText 把 RawMessage 里的标量取成纯文本（字符串去引号，数字原样）。
func jsonScalarText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	return strings.Trim(trimmed, `"`)
}
