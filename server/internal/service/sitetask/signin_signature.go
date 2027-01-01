package sitetask

import (
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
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
//
// ⚠️ 为什么提交后要多次回读、整轮还要重试（2026-12-14 定位）：
// TTG 的 signed_token 是一次性的，且与会话绑定得紧。实测同一个 token：
// 用原会话提交 → 「今天已签到过」（正常），用站点新下发的 PHPSESSID 提交 → HTTP 200 但
// **0 字节空响应**。站点偶发给出空响应的同时签到其实已经落库，此时一次性回读页面
// 还停在「未签到」的旧渲染上，于是「其实签成了」被记成「签到未生效」。
// 线上 2026-12-14 00:04 就是这么记错的：数据库里当天已签到，签到记录却是 fail。
var (
	// signinSignatureRounds 是「取参数 → 提交 → 回读确认」的整轮重试次数。
	// 空响应 / 回读未生效时重新取一页换新 token 再试，比放宽成功判据安全。
	signinSignatureRounds = 2
	// signinSignatureConfirmAttempts 是提交后回读签到页的次数：
	// 签到落库与页面渲染之间有秒级延迟，读一次就判失败太容易误伤。
	signinSignatureConfirmAttempts = 3
	// signinSignatureConfirmDelay 是两次回读之间的间隔。
	signinSignatureConfirmDelay = 1500 * time.Millisecond
	// signinSignatureRetryDelay 是整轮重试前的等待。
	signinSignatureRetryDelay = 2 * time.Second
)

// signinSignatureSession 保存一次签名签到流程的 HTTP 会话。
// TTG 会把 signed_token 绑到 PHPSESSID；首页还可能轮换 PHPSESSID，所以初始 Cookie
// 和响应 Set-Cookie 都必须进入同一个 Jar，后续 POST /signed.php 与回读继续复用。
type signinSignatureSession struct {
	client *http.Client
}

// newSigninSignatureSession 用站点管理里保存的 Cookie 初始化会话。
func newSigninSignatureSession(target siteTarget, rawURL string) (*signinSignatureSession, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("创建签到会话失败: %w", err)
	}
	pageURL, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("签到页地址无效: %w", err)
	}
	cookies := make([]*http.Cookie, 0, 8)
	for _, pair := range strings.Split(target.Cookie, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			continue
		}
		cookies = append(cookies, &http.Cookie{Name: name, Value: strings.TrimSpace(value)})
	}
	jar.SetCookies(pageURL, cookies)
	return &signinSignatureSession{client: &http.Client{Timeout: taskRequestTimeout, Jar: jar}}, nil
}

func (s *signinSignatureSession) request(ctx context.Context, method, rawURL string, headers map[string]string, body string) ([]byte, int, error) {
	return doTaskRequestWithClient(ctx, s.client, method, rawURL, headers, body)
}

// signinByPageSignature 执行「签名接口」签到，返回（状态, 说明）。
//
// 参数/返回：target 提供 Cookie，spec 提供 URL / SignURL / SignFields / SignedMarkRegex。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
// 失败场景：页面打不开、签名参数缺失、接口非 2xx、多轮回读后状态仍是未签到。
// 副作用：向站点发起 2~8 次请求，并写签到状态。
func (s *Service) signinByPageSignature(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, string) {
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    signinSpecPath(spec),
		PageURL: strings.TrimSpace(spec.URL),
	}
	message := "签到未完成"
	session, err := newSigninSignatureSession(target, spec.URL)
	if err != nil {
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(err.Error(), 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", err.Error()
	}
	for round := 1; round <= signinSignatureRounds; round++ {
		outcome, detail := s.signinSignatureAttempt(ctx, target, session, spec)
		message = detail
		switch outcome {
		case "success":
			probe.Status = signinStatusSigned
			probe.Message = truncateRunes(detail, 200)
			s.saveSigninState(target, probe, formatTaskTime(time.Now()), "success")
			logx.Infof(logModule, "签名签到成功 site=%s url=%s round=%d", target.Nickname, strings.TrimSpace(spec.SignURL), round)
			return "success", "签到成功"
		case "skip":
			probe.Status = signinStatusSigned
			probe.Message = detail
			s.saveSigninState(target, probe, "", "skip")
			return "skip", detail
		default:
			if round < signinSignatureRounds {
				logx.Infof(logModule, "签名签到未确认，换新参数重试 site=%s round=%d msg=%s", target.Nickname, round, detail)
				if waitSigninDelay(ctx, signinSignatureRetryDelay) {
					continue
				}
				detail = "签到已中止（上下文取消）"
				message = detail
			}
			probe.Status = signinStatusUnsigned
			probe.Message = truncateRunes(detail, 200)
			s.saveSigninState(target, probe, "", "fail")
			return "fail", detail
		}
	}
	// 理论不可达：循环每轮都会 return 或 continue。
	probe.Status = signinStatusUnsigned
	probe.Message = truncateRunes(message, 200)
	s.saveSigninState(target, probe, "", "fail")
	return "fail", message
}

// signinSignatureAttempt 跑一轮「取参数 → 提交 → 回读确认」。
//
// 参数/返回：返回 success / skip / fail，以及给用户看的说明。
// 失败场景与副作用同 signinByPageSignature，但不写库（由调用方落状态）。
func (s *Service) signinSignatureAttempt(ctx context.Context, target siteTarget, session *signinSignatureSession, spec signinTargetSpec) (string, string) {
	pageURL := strings.TrimSpace(spec.URL)
	page, err := loadSigninSignaturePage(ctx, session, pageURL)
	if err != nil {
		return "fail", err.Error()
	}
	if signinSignaturePageSigned(page, spec.SignedMarkRegex) {
		return "skip", "今日已签到"
	}
	form, err := extractSigninSignatureFields(page, spec.SignFields)
	if err != nil {
		return "fail", err.Error()
	}

	actionURL := strings.TrimSpace(spec.SignURL)
	headers := map[string]string{
		// 必须显式声明表单类型：签名接口按 x-www-form-urlencoded 读参数，
		// 少了它服务端拿到的是空表单，签到会以「参数缺失」失败。
		"Content-Type": "application/x-www-form-urlencoded",
		"Accept":       "*/*",
		"Referer":      pageURL,
	}
	for key, value := range spec.Headers {
		if strings.TrimSpace(value) != "" {
			headers[key] = resolveSigninHeaderValue(value, target)
		}
	}
	body, status, err := session.request(ctx, http.MethodPost, actionURL, headers, form.Encode())
	if err != nil {
		return "fail", err.Error()
	}
	text := string(body)
	logx.Infof(logModule, "签名签到接口响应 url=%s status=%d bytes=%d", actionURL, status, len(body))
	if status < 200 || status >= 300 {
		return "fail", fmt.Sprintf("签到接口返回 HTTP %d：%s", status, snippet(text))
	}
	if isLoginPage(text) {
		return "fail", "登录态已失效（签到接口返回登录页）"
	}
	plain := normalizeText(stripHTMLTags(text))
	// 接口明确回「今天已经签过」：这是跳过，不是本次签成，也不能改写上次签到时间。
	if hasAnyKeyword(plain, signinSignedKeywords) {
		return "skip", "今日已签到"
	}

	var confirmErr error
	for attempt := 1; attempt <= signinSignatureConfirmAttempts; attempt++ {
		if attempt > 1 && !waitSigninDelay(ctx, signinSignatureConfirmDelay) {
			return "fail", "签到确认已中止（上下文取消）"
		}
		confirm, err := loadSigninSignaturePage(ctx, session, pageURL)
		if err != nil {
			confirmErr = err
			continue
		}
		confirmErr = nil
		if signinSignaturePageSigned(confirm, spec.SignedMarkRegex) {
			return "success", firstNonEmptyText(plain, "签到成功")
		}
	}
	if confirmErr != nil {
		return "fail", fmt.Sprintf("签到已提交但无法确认结果：%v", confirmErr)
	}
	if strings.TrimSpace(plain) == "" {
		// 空响应 + 回读仍未签到：多数是一次性 token 与会话不同步，换一页新参数再试一轮。
		return "fail", "签到接口返回空响应，且页面仍显示未签到"
	}
	return "fail", fmt.Sprintf("签到未生效（页面仍显示未签到）：%s", snippet(plain))
}

// waitSigninDelay 等待一段时间，期间可被上下文取消。
//
// 参数/返回：delay 为等待时长；返回 false 表示上下文已取消。
// 副作用：阻塞当前 goroutine。
func waitSigninDelay(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// loadSigninSignaturePage 在同一个会话内打开签名页（说明页/首页），返回 HTML。
//
// 参数/返回：session 负责携带初始 Cookie 并接收 Set-Cookie，pageURL 为页面绝对地址。
// 失败场景：网络失败、HTTP 非 2xx、返回登录页。
// 副作用：向站点发起 1 次 GET，并更新会话 Cookie。
func loadSigninSignaturePage(ctx context.Context, session *signinSignatureSession, pageURL string) (string, error) {
	headers := map[string]string{
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "zh-CN,zh;q=0.9,zh-TW;q=0.8",
	}
	body, status, err := session.request(ctx, http.MethodGet, pageURL, headers, "")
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
