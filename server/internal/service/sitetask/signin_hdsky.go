package sitetask

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件处理 HDSky（hdsky.me）的「弹框签到」（showup.php）。
//
// 它跟标准 NexusPHP attendance.php 的差别（2026-12-29 实测）：
//  1. 入口在首页头部：未签时是 `<a id="showup" style="cursor:pointer">签到</a>`，
//     点击后 POST image_code_ajax.php (action=new) 拿 imagehash，再用 layer 弹框显示
//     image.php?action=regimage&imagehash=… 的验证码；已签后服务端直接渲染「已签到」，
//     连链接都不给（所以首页一帧就能判今天签没签，不必白跑一轮验证码）；
//  2. 提交地址是 showup.php（不是 attendance.php），表单是 action=showup +
//     imagehash + imagestring，并带 X-Requested-With: XMLHttpRequest；
//  3. 响应是 JSON：{"success":true,"message":20}（message 是本次加的魔力值），
//     验证码错/过期是 {"success":false,"message":"invalid_imagehash"}，
//     且验证码错后旧 imagehash 已作废，必须重新走 image_code_ajax.php 换新的。
//
// 验证码图仍是 NexusPHP 的位图字体（9×15 font 5），只是画布是 150×40（普通站 120×30），
// 同 hash 连取多帧投票去噪的还原算法（signin_captcha.go）可直接复用。

const (
	// hdskyMaxAttempts 与 attendance 链路一致：验证码错一次就换新 hash 重来。
	hdskyMaxAttempts = 3
	// hdskyImageCodePath 是「取一个新 imagehash」的 AJAX 接口（相对首页）。
	hdskyImageCodePath = "image_code_ajax.php"
	// hdskyShowupPath 是签到提交接口（相对首页）。
	hdskyShowupPath = "showup.php"
)

// hdskyShowupLinkPattern 匹配首页头部未签到时的签到链接（`<a id="showup">签到</a>`）。
// 已签后服务端不渲染这个 id，所以它只代表「今天还能点签到」。
var hdskyShowupLinkPattern = regexp.MustCompile(`(?i)id\s*=\s*["']?showup["']?`)

// hdskyLanding 是首页头部签到入口的状态。
type hdskyLanding struct {
	// Signed 表示首页已显示「已签到」（服务端渲染，说明今天已签过）。
	Signed bool
	// HasShowup 表示首页还挂着可点的签到链接（id="showup"）。
	HasShowup bool
}

// parseHDSkyLanding 从首页 HTML 判断今天签没签、签到入口还在不在。
//
// 参数/返回：page 为首页 HTML（原始页面）；返回两种状态标记。
// 失败场景：无（纯文本/正则判定）。
// 副作用：无。
func parseHDSkyLanding(page string) hdskyLanding {
	if strings.TrimSpace(page) == "" {
		return hdskyLanding{}
	}
	text := visiblePageText(page)
	return hdskyLanding{
		Signed:    strings.Contains(text, "已签到"),
		HasShowup: hdskyShowupLinkPattern.MatchString(page),
	}
}

// signinHDSky 执行一轮 HDSky 弹框签到，返回（状态, 说明）。
//
// 参数/返回：page 是刚抓到的首页 HTML（fetchSigninPage 已确保不是登录页）；spec 提供入口地址。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
// 失败场景：首页没有签到链接、取验证码失败、验证码识别失败、提交出错、JSON 无法判定。
// 副作用：向站点发起 2~N 次请求并写签到状态。
func (s *Service) signinHDSky(ctx context.Context, target siteTarget, spec signinTargetSpec, pageURL, page string) (string, string) {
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

	landing := parseHDSkyLanding(page)
	logx.Infof(logModule, "HDSky 签到探测 site=%s signed=%v showup=%v", target.Nickname, landing.Signed, landing.HasShowup)
	if landing.Signed {
		return skip("今日已签到")
	}
	if !landing.HasShowup {
		return fail("首页上没有找到签到入口（站点改版或登录态异常）")
	}

	for attempt := 1; attempt <= hdskyMaxAttempts; attempt++ {
		imageHash, err := s.requestHDSkyImageCode(ctx, target, pageURL)
		if err != nil {
			return fail(err.Error())
		}
		captchaState := nexusPHPAttendancePage{
			CaptchaHash: imageHash,
			CaptchaURL:  resolveHDSkyURL(pageURL, "image.php?action=regimage&imagehash="+url.QueryEscape(imageHash)),
		}
		code, err := s.solveNexusPHPCaptcha(ctx, target, captchaState)
		if err != nil {
			return fail(err.Error())
		}
		outcome, message := s.postHDSkyShowup(ctx, target, pageURL, imageHash, code)
		switch outcome {
		case "success":
			return succeed(message)
		case "skip":
			return skip(message)
		case "captcha":
			if attempt == hdskyMaxAttempts {
				return fail(fmt.Sprintf("验证码连续 %d 次未通过：%s", attempt, message))
			}
			// 旧 imagehash 已被站点作废，只能重新走接口拿一个新的。
			logx.Infof(logModule, "HDSky 验证码未通过，重新取验证码 site=%s attempt=%d msg=%s", target.Nickname, attempt, message)
			continue
		default:
			return fail(message)
		}
	}
	return fail("签到未完成（重试次数用尽）")
}

// requestHDSkyImageCode 调 image_code_ajax.php 拿一个新的 imagehash。
//
// 参数/返回：pageURL 为首页地址（用于相对地址与 Referer）；返回 32 位 imagehash。
// 失败场景：网络错误、HTTP 非 2xx、返回登录页、JSON 解析失败或 success=false。
// 副作用：向站点发起 1 次 POST（不会消耗已有验证码）。
func (s *Service) requestHDSkyImageCode(ctx context.Context, target siteTarget, pageURL string) (string, error) {
	actionURL := resolveHDSkyURL(pageURL, hdskyImageCodePath)
	if actionURL == "" {
		return "", fmt.Errorf("无法解析 HDSky 验证码接口地址")
	}
	headers := map[string]string{
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Content-Type":     "application/x-www-form-urlencoded",
		"Referer":          pageURL,
		"X-Requested-With": "XMLHttpRequest",
	}
	if parsed, err := url.Parse(actionURL); err == nil {
		headers["Origin"] = parsed.Scheme + "://" + parsed.Host
	}
	if strings.TrimSpace(target.Cookie) != "" {
		headers["Cookie"] = target.Cookie
	}
	body, status, err := doTaskRequest(ctx, http.MethodPost, actionURL, headers, "action=new")
	if err != nil {
		return "", fmt.Errorf("获取签到验证码失败：%v", err)
	}
	text := strings.TrimSpace(string(body))
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("获取签到验证码返回 HTTP %d：%s", status, snippet(text))
	}
	if isLoginPage(text) {
		return "", fmt.Errorf("登录态已失效（站点返回登录页）")
	}
	var payload struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return "", fmt.Errorf("签到验证码接口返回无法解析：%s", snippet(text))
	}
	hash := strings.TrimSpace(payload.Code)
	if !payload.Success || hash == "" {
		return "", fmt.Errorf("获取签到验证码失败：%s", snippet(text))
	}
	return hash, nil
}

// postHDSkyShowup 提交 showup.php 并解析 JSON 响应。
//
// 参数/返回：返回（success / skip / captcha / fail, 说明）。
// 失败场景：跨站提交、网络错误、HTTP 非 2xx、登录态失效、响应无法判定。
// 副作用：向站点提交一次签到请求（imagehash 会被消费）。
func (s *Service) postHDSkyShowup(ctx context.Context, target siteTarget, pageURL, imageHash, code string) (string, string) {
	actionURL := resolveHDSkyURL(pageURL, hdskyShowupPath)
	if actionURL == "" {
		return "fail", "无法解析 HDSky 签到提交地址"
	}
	if err := ensureSameHost(pageURL, actionURL); err != nil {
		return "fail", err.Error()
	}
	form := url.Values{}
	form.Set("action", "showup")
	form.Set("imagehash", imageHash)
	form.Set("imagestring", code)
	headers := map[string]string{
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Content-Type":     "application/x-www-form-urlencoded",
		"Referer":          pageURL,
		"X-Requested-With": "XMLHttpRequest",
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
	if isLoginPage(text) {
		return "fail", "登录态已失效（站点返回登录页）"
	}
	return parseHDSkyShowupResponse(text)
}

// parseHDSkyShowupResponse 解析 showup.php 的 JSON 响应。
//
// 参数/返回：text 为响应原文；返回（success / skip / captcha / fail, 说明）。
// 失败场景：响应里没有 JSON 对象或字段类型不符时返回 fail 并附原文片段。
// 副作用：无。
//
// 实测成功：{"success":true,"message":20}（message 是本次加的魔力值，可能给数字或字符串）；
// 验证码错/过期：{"success":false,"message":"invalid_imagehash"}。
// message 用 RawMessage 接，避免数字/字符串切换时整条解析失败。
func parseHDSkyShowupResponse(text string) (string, string) {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return "fail", fmt.Sprintf("签到结果无法确认：%s", snippet(text))
	}
	var payload struct {
		Success bool            `json:"success"`
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return "fail", fmt.Sprintf("签到结果无法确认：%s", snippet(text))
	}
	message := strings.TrimSpace(jsonScalarText(payload.Message))
	if payload.Success {
		if message != "" {
			return "success", fmt.Sprintf("签到成功（+%s 魔力）", message)
		}
		return "success", "签到成功"
	}
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "invalid_imagehash"), strings.Contains(message, "验证码"), strings.Contains(message, "驗證碼"):
		return "captcha", firstNonEmptyText(message, "验证码未通过")
	case message != "":
		return "fail", message
	}
	return "fail", fmt.Sprintf("签到结果无法确认：%s", snippet(text))
}

// resolveHDSkyURL 把相对首页的路径补成绝对地址。
func resolveHDSkyURL(pageURL, ref string) string {
	base, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil {
		return ""
	}
	return resolveURL(base, ref)
}
