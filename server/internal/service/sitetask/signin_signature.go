package sitetask

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件处理「签名接口」型签到：签到参数（时间戳 / 校验 token）由签到页现生成，
// 必须先打开页面取参数，再 POST 到正式接口。TTG（/signed.php）是第一个实例。
//
// 与 spec.Method 直发型的区别：那边参数固定（action=sign_in 之类），可以写死在清单里；
// 这边的 signed_token 每次刷新页面都会变，写死必然失效，所以只能「先取后发」。
//
// 判定口径：
//   - 先看页面状态块（SignedMarkRegex）是不是已签到：是就跳过，不重复打卡；
//   - 提交后接口明说「已签到」→ 记为跳过（今天签过了，不是本次签成）；
//   - 其余情况一律回读签到页状态块确认，只有状态真的变成「已签到」才记成功 ——
//     接口文案各家不一（可能只有「签到成功」，也可能只是提示语），不能凭文案记账。

// signinByPageSignature 执行一轮「签名接口」签到，返回（状态, 说明）。
//
// 参数/返回：target 提供 Cookie，spec 提供 URL / SignURL / SignFields / SignedMarkRegex。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
// 失败场景：页面打不开、签名参数缺失、接口非 2xx、提交后状态未变化。
// 副作用：向站点发起 2~3 次请求，并写签到状态。
func (s *Service) signinByPageSignature(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, string) {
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

	page, err := loadSigninSignaturePage(ctx, target, probe.PageURL)
	if err != nil {
		return fail(err.Error())
	}
	if signinSignaturePageSigned(page, spec.SignedMarkRegex) {
		return skip("今日已签到")
	}
	form, err := extractSigninSignatureFields(page, spec.SignFields)
	if err != nil {
		return fail(err.Error())
	}

	actionURL := strings.TrimSpace(spec.SignURL)
	headers := map[string]string{
		// 必须显式声明表单类型：签名接口按 x-www-form-urlencoded 读参数，
		// 少了它服务端拿到的是空表单，签到会以「参数缺失」失败。
		"Content-Type": "application/x-www-form-urlencoded",
		"Accept":       "*/*",
		"Referer":      probe.PageURL,
	}
	for key, value := range spec.Headers {
		if strings.TrimSpace(value) != "" {
			headers[key] = resolveSigninHeaderValue(value, target)
		}
	}
	body, status, err := doTaskRequest(ctx, http.MethodPost, actionURL, headers, form.Encode())
	if err != nil {
		return fail(err.Error())
	}
	text := string(body)
	if status < 200 || status >= 300 {
		return fail(fmt.Sprintf("签到接口返回 HTTP %d：%s", status, snippet(text)))
	}
	if isLoginPage(text) {
		return fail("登录态已失效（签到接口返回登录页）")
	}
	plain := normalizeText(stripHTMLTags(text))
	// 接口明确回「今天已经签过」：这是跳过，不是本次签成，也不能改写上次签到时间。
	if hasAnyKeyword(plain, signinSignedKeywords) {
		return skip("今日已签到")
	}

	confirm, confirmErr := loadSigninSignaturePage(ctx, target, probe.PageURL)
	if confirmErr != nil {
		return fail(fmt.Sprintf("签到已提交但无法确认结果：%v", confirmErr))
	}
	if !signinSignaturePageSigned(confirm, spec.SignedMarkRegex) {
		return fail(fmt.Sprintf("签到未生效（页面仍显示未签到）：%s", firstNonEmptyText(plain, "接口无返回文案")))
	}
	probe.Status = signinStatusSigned
	probe.Message = truncateRunes(firstNonEmptyText(plain, "签到成功"), 200)
	s.saveSigninState(target, probe, formatTaskTime(time.Now()), "success")
	logx.Infof(logModule, "签名签到成功 site=%s url=%s", target.Nickname, actionURL)
	return "success", "签到成功"
}

// loadSigninSignaturePage 打开签名页（说明页/首页），返回 HTML。
//
// 参数/返回：target 提供 Cookie，pageURL 为页面绝对地址；返回页面 HTML。
// 失败场景：网络失败、HTTP 非 2xx、返回登录页。
// 副作用：向站点发起 1 次 GET。
func loadSigninSignaturePage(ctx context.Context, target siteTarget, pageURL string) (string, error) {
	headers := map[string]string{
		"Cookie":          target.Cookie,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "zh-CN,zh;q=0.9,zh-TW;q=0.8",
	}
	body, status, err := doTaskRequest(ctx, http.MethodGet, pageURL, headers, "")
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("签到页返回 HTTP %d：%s", status, snippet(string(body)))
	}
	text := string(body)
	if isLoginPage(text) {
		return "", fmt.Errorf("登录态已失效（签到页返回登录页）")
	}
	return text, nil
}

// signinSignaturePageSigned 用状态块正则判断页面是否已显示「已签到」。
//
// 参数/返回：page 为页面 HTML，pattern 为 SignedMarkRegex；返回 true 表示今天已签到。
// 失败场景：正则缺失或写错时一律返回 false（宁可多试一次提交，也别把未签判成已签）。
// 副作用：无（纯函数）。
func signinSignaturePageSigned(page, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || strings.TrimSpace(page) == "" {
		return false
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		logx.Warnf(logModule, "签到状态正则无效 pattern=%s err=%v", pattern, err)
		return false
	}
	for _, match := range re.FindAllStringSubmatch(page, 4) {
		block := match[0]
		if len(match) > 1 {
			block = match[1]
		}
		if hasAnyKeyword(normalizeText(stripHTMLTags(block)), signinSignedKeywords) {
			return true
		}
	}
	return false
}

// extractSigninSignatureFields 按「字段名 → 正则」从页面提取签名参数。
//
// 参数/返回：page 为页面 HTML，patterns 为字段定义；返回可直接提交的表单值。
// 失败场景：正则无效、任一字段提不到（页面改版 / 登录态失效）。
// 副作用：无（纯函数）。
func extractSigninSignatureFields(page string, patterns map[string]string) (url.Values, error) {
	values := url.Values{}
	if len(patterns) == 0 {
		return values, nil
	}
	missing := make([]string, 0, len(patterns))
	for name, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("签到参数正则无效（%s）：%w", name, err)
		}
		match := re.FindStringSubmatch(page)
		if len(match) < 2 || strings.TrimSpace(match[1]) == "" {
			missing = append(missing, name)
			continue
		}
		values.Set(name, strings.TrimSpace(match[1]))
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("签到页缺少签名参数 %s：页面可能改版，或登录态已失效", strings.Join(missing, " / "))
	}
	return values, nil
}
