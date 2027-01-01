package sitetask

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件是「NexusPHP 站点」的签到专用实现（attendance.php 这一套）。
//
// 为什么单独写一条链路，而不是继续用通用页面解析（parseSigninPage + executeSigninAction）：
// NexusPHP 的签到行为有三处跟别的站不一样，通用逻辑会判错：
//  1. 验证码关掉的站（绝大多数），**打开签到页这一下就把签到做了**
//     （attendance.php: `if (!$attendanceCaptchaEnabled && !$hasAttendedToday) attend()`）。
//     通用逻辑看到「没有可提交的动作」会判失败，实际已经签成了；
//  2. 页面文案不能当唯一判据：1.8 的 attendance.php 在「今天签过」和「刚刚签成」
//     两种情况渲染的是同一个成功页，只看 HTML 分不出来，必须结合本机上次签到时间；
//  3. 验证码站要带 imagehash + imagestring 提交，imagestring 得从图上抄 —— 通用逻辑
//     会把空 imagestring 发上去，站点回一句「安全码不正确」，看起来像 Cookie 失效。
//
// 判定口径（与站点源码对齐）：
//   - 「签到成功 / 这是您的第 N 次签到 / 本次签到获得」= 签成；
//   - 「今天已经签到 / 请勿重复刷新 / 明天再来」= 今日已签（skip，不算失败）；
//   - 「安全码 / 验证码」= 这一次验证码没过，旧 hash 已被站点删除，
//     必须重开签到页拿新 hash 再签，最多 maxNexusPHPAttempts 轮；
//   - 登录页 / parked / 其它 = fail，带上站点原文片段。

const (
	// maxNexusPHPAttempts 是一次签到最多尝试几轮。
	// 验证码错一次就要重新取页面（hash 一次性），3 轮够覆盖偶发识别失败，
	// 又不至于在站点改字体时白刷一串请求。
	maxNexusPHPAttempts = 3
	// nexusPHPCaptchaFrames 是每个验证码抓几帧做噪点投票（见 signin_captcha.go）。
	nexusPHPCaptchaFrames = 3
)

var (
	// nexusPHPSignedKeywords 是「今天已经签过」的文案，stderr 页与正常页两种写法都要认。
	// 英文取 "no refresh please"（lang/en 的 already_attended）：不能写 "already attend" ——
	// 英文成功页的 attend_info 里也有 "You have already attended N days"，会两边都命中。
	nexusPHPSignedKeywords = []string{
		"今天已经签到", "今日已经签到", "已经签到过", "您已经签到",
		"请勿重复刷新", "明天再来", "明日再来",
		// 繁体站（老師 nicept / 蝶粉 discfan 等 NexusPHP 繁体语言包）同一批文案的繁体写法。
		"今天已經簽到", "今日已經簽到", "已經簽到過", "您已經簽到",
		"請勿重複刷新", "明天再來", "明日再來",
		"no refresh please",
	}
	// nexusPHPSuccessKeywords 是「本次签到成功」的文案。
	// 这里刻意不收「次签到」这种短片段：站点的提示语里可能出现「下次签到」，
	// 子串匹配会把它当成成功页，结果该签的站一次都不签。次数信息交给
	// nexusPHPSuccessPattern 精确匹配「第 N 次签到」。
	// 「签到获得」同样不收：规则列表里的「首次签到获得 X 魔力」在部分皮肤上会出现在未签页。
	nexusPHPSuccessKeywords = []string{
		"签到成功",
		"本次签到获得",
		// 繁体语言包：頁面寫「簽到成功」「本次簽到獲得」。
		"簽到成功",
		"本次簽到獲得",
		// 海棠（htpt）自定义签到页：签完/已签都只写「今日已签到 ✓（连续 N 天，今日获得 M 魔力值）」，
		// 没有标准页那套「这是您的第 N 次签到」。放在成功表里而不是已签表：
		// 本机当天首次看到它记 success（更新 last_sign_at），再次看到由 signedToday 判 skip。
		"今日已签到",
		"今日已簽到",
		"this time you will get",
	}
	// nexusPHPSuccessPattern 匹配 attend_info 正文「这是您的第 <b>391</b> 次签到」。
	// 皮肤改得动标题（「签到成功」可能被换掉），但这段正文由语言包填充，改不动。
	nexusPHPSuccessPattern = regexp.MustCompile(`第\s*[0-9,]+\s*次[签簽]到`)
	// nexusPHPCaptchaErrorKeywords 是验证码没过时站点吐的文案（check_code 走 stderr）。
	nexusPHPCaptchaErrorKeywords = []string{"安全码", "验证码", "图片代码", "安全碼", "驗證碼", "圖片代碼", "image code", "captcha"}
	// nexusPHPTurnstileSiteKeyPattern 抓 Turnstile 组件的 data-sitekey。
	// 实测 OurBits 的写法：<div class="cf-turnstile" data-sitekey="0x4AAAAAAAD..." data-callback="...">
	nexusPHPTurnstileSiteKeyPattern = regexp.MustCompile(`(?i)data-sitekey="([^"]+)"`)
)

// nexusPHPAttendancePage 是一个 NexusPHP 签到页的解析结果。
type nexusPHPAttendancePage struct {
	// Succeeded / Signed 为页面文案给出的状态；两者都 false 表示「今天还能签」。
	Succeeded bool
	Signed    bool
	// HasForm 表示页面上有可以提交的签到表单。
	HasForm bool
	// ActionURL 是表单提交地址（action 为空时回落到签到页本身，NexusPHP 就是这么写的）。
	ActionURL string
	// Form 是表单要原样带回的字段（隐藏域 + 具名按钮）。
	Form url.Values
	// CaptchaHash / CaptchaURL 是图形验证码的标识与图片地址；没有验证码时为空。
	CaptchaHash string
	CaptchaURL  string
	// Turnstile 表示页面上挂的是 Cloudflare Turnstile 人机验证（而不是图片验证码）。
	// 这种表单服务端提交不了：站点会把 cf-turnstile-response 拿去 challenges.cloudflare.com
	// 做 siteverify，token 只能由真实浏览器执行 CF 的 JS 换出来。
	Turnstile bool
	// TurnstileSiteKey 是 data-sitekey（排查用：能直接确认站点用的是哪个 CF 站点密钥）。
	TurnstileSiteKey string
	// SlideCheck 表示签到页被站点的「滑动认证」门挡住了（pt0ffcc 自研滑块验证）：
	// 页面没有签到表单，只有一个拖滑块的 div + slide_check JS，验证通过后站点下发
	// access_token cookie 再 reload 到签到页。set_access_token 接口对非浏览器 TLS
	// 指纹一律 520（CF 边缘拒），服务端无法穿透，和 Turnstile 一样只能交给浏览器代签。
	SlideCheck bool
}

// visiblePageText 提取页面可见正文（供关键词判定用）。
//
// 为什么不用 stripHTMLTags：它按「< 进、> 出」数尖括号，页面脚本里只要出现
// `i<c` / `k<ds.length` 这类小于号，就会把后面整页正文都当成标签吞掉。
// 海棠（htpt）的轮播脚本恰好排在签到内容之前，导致已签页的「今日已签到」完全提取不到。
// 这里改用 xhtml 解析，跳过 script/style/noscript/template 节点，只保留文本节点。
// 解析失败时退回 stripHTMLTags（老行为，不更差）。
func visiblePageText(page string) string {
	if strings.TrimSpace(page) == "" {
		return ""
	}
	root, err := xhtml.Parse(strings.NewReader(page))
	if err != nil {
		return normalizeText(stripHTMLTags(page))
	}
	var builder strings.Builder
	var walk func(node *xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode {
			switch node.Data {
			case "script", "style", "noscript", "template":
				return
			}
		}
		if node.Type == xhtml.TextNode {
			builder.WriteString(node.Data)
			builder.WriteString(" ")
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return normalizeText(builder.String())
}

// isNexusPHPSuccessText 判断一段纯文本是不是「签到成功」页。
//
// 两种命中方式：标题类文案（签到成功 / 本次签到获得）或 attend_info 正文的「第 N 次签到」。
// 抽成函数是为了让「打开页面时判定」与「提交后判定」用完全同一套口径，避免两边漂移。
func isNexusPHPSuccessText(text string) bool {
	if hasAnyKeyword(text, nexusPHPSuccessKeywords) {
		return true
	}
	return nexusPHPSuccessPattern.MatchString(text)
}

// isNexusPHPAttendancePage 判断一个签到页是不是 NexusPHP 的 attendance 页。
//
// 判据取「页面里有 imagehash/imagestring 字段」或「URL 路径含 attendance」：
// 前者是 NexusPHP 验证码表单的强特征，后者是标准签到页文件名。
// 不用「页面里有『签到』」这种弱特征 —— 别的站也这么写，会把非 NexusPHP 站点误拉进来。
func isNexusPHPAttendancePage(pageURL, page string) bool {
	lower := strings.ToLower(page)
	if strings.Contains(lower, "imagehash") || strings.Contains(lower, "imagestring") {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(parsed.Path), "attendance")
}

// parseNexusPHPAttendance 解析 NexusPHP 签到页：今天签没签、怎么签、要不要验证码。
//
// 参数/返回：pageURL 用于补全相对地址，page 为原始 HTML。
// 失败场景：HTML 解析失败时只返回文案判定结果（没有表单）。
// 副作用：无（纯解析，测试可直接喂样本 HTML）。
func parseNexusPHPAttendance(pageURL, page string) nexusPHPAttendancePage {
	result := nexusPHPAttendancePage{Form: url.Values{}}
	if strings.TrimSpace(page) == "" {
		return result
	}
	text := visiblePageText(page)
	result.Signed = hasAnyKeyword(text, nexusPHPSignedKeywords)
	result.Succeeded = isNexusPHPSuccessText(text)
	result.Turnstile, result.TurnstileSiteKey = detectNexusPHPTurnstile(page)
	result.SlideCheck = detectNexusPHPSlideCheck(page)
	root, err := xhtml.Parse(strings.NewReader(page))
	if err != nil {
		return result
	}
	base, _ := url.Parse(strings.TrimSpace(pageURL))
	walkHTML(root, func(node *xhtml.Node) {
		if result.HasForm || node.Type != xhtml.ElementNode || node.Data != "form" {
			return
		}
		values := url.Values{}
		collectSigninFormValues(node, values)
		if !looksLikeNexusPHPAttendanceForm(node, values) {
			return
		}
		action := resolveURL(base, attrValue(node, "action"))
		if action == "" {
			action = pageURL
		}
		hash := strings.TrimSpace(values.Get("imagehash"))
		result.HasForm = true
		result.ActionURL = action
		result.Form = values
		result.CaptchaHash = hash
		if hash != "" {
			result.CaptchaURL = findNexusPHPCaptchaImage(root, base, hash)
		}
	})
	return result
}

// detectNexusPHPTurnstile 判断签到页上挂的是不是 Cloudflare Turnstile 人机验证。
//
// 判据取「组件 class=cf-turnstile」或「引了 challenges.cloudflare.com 的 turnstile 脚本」
// 或「表单字段 cf-turnstile-response」——三者出现任一即认定是 Turnstile 形态。
// 这三个特征都来自 Wing/driver 的标准输出，站点换皮肤不会改；只有换掉验证方案才会消失，
// 那时会自然回到图片验证码或直接提交的链路。
//
// 参数/返回：page 为原始 HTML；返回是否命中与 data-sitekey（取不到时为空）。
// 失败场景：无（纯字符串判定）。
// 副作用：无。
func detectNexusPHPTurnstile(page string) (bool, string) {
	lower := strings.ToLower(page)
	hit := strings.Contains(lower, "cf-turnstile") ||
		strings.Contains(lower, "challenges.cloudflare.com/turnstile")
	if !hit {
		return false, ""
	}
	siteKey := ""
	if match := nexusPHPTurnstileSiteKeyPattern.FindStringSubmatch(page); len(match) > 1 {
		siteKey = strings.TrimSpace(match[1])
	}
	return true, siteKey
}

// detectNexusPHPSlideCheck 判断签到页是不是被站点的「滑动认证」门挡住了。
//
// 判据：页面 title 含「滑动认证」、或出现 id="dragContainer"（滑块容器）、
// 或引了 /slide_check-*.js —— 三者任一命中即认定是自研滑动验证形态。
// 这种页面没有签到表单，服务端拿不到 set_access_token 下发的 access_token
// （该接口对非浏览器 TLS 指纹一律返回 CF 520），和 Turnstile 一样只能交给浏览器代签。
func detectNexusPHPSlideCheck(page string) bool {
	lower := strings.ToLower(page)
	return strings.Contains(lower, "滑动认证") || strings.Contains(lower, "滑動認證") ||
		strings.Contains(lower, `id="dragcontainer"`) ||
		strings.Contains(lower, "slide_check")
}

// looksLikeNexusPHPAttendanceForm 判断一个 form 是不是签到表单。
// 优先认字段：NexusPHP 签到表单哪怕没有按钮文案（英文皮肤写 Check in），
// 也一定带 imagehash/imagestring 隐藏域。没有验证码的站则退回看按钮文案与 action。
func looksLikeNexusPHPAttendanceForm(form *xhtml.Node, values url.Values) bool {
	if values.Get("imagehash") != "" || values.Get("imagestring") != "" {
		return true
	}
	action := strings.ToLower(attrValue(form, "action"))
	if strings.Contains(action, "attendance") {
		return true
	}
	label := compactText(nexusPHPFormButtonLabel(form))
	if label == "" {
		return false
	}
	for _, keyword := range []string{"签到", "簽到", "打卡", "check in", "checkin", "sign in", "signin", "attendance"} {
		if strings.Contains(strings.ToLower(label), keyword) {
			return true
		}
	}
	return false
}

// nexusPHPFormButtonLabel 取表单里提交按钮的文案（value 优先，其次按钮内文本）。
func nexusPHPFormButtonLabel(form *xhtml.Node) string {
	label := ""
	walkHTML(form, func(node *xhtml.Node) {
		if label != "" || node.Type != xhtml.ElementNode {
			return
		}
		switch node.Data {
		case "input":
			kind := strings.ToLower(strings.TrimSpace(attrValue(node, "type")))
			if kind != "submit" && kind != "button" && kind != "image" {
				return
			}
			label = firstNonEmptyText(attrValue(node, "value"), attrValue(node, "alt"))
		case "button":
			kind := strings.ToLower(strings.TrimSpace(attrValue(node, "type")))
			if kind != "" && kind != "submit" && kind != "button" {
				return
			}
			label = nodeText(node)
		}
	})
	return label
}

// findNexusPHPCaptchaImage 找出验证码图片地址。
//
// 优先从页面的 <img src> 里取：NexusPHP 会带上 secret 参数（image.php?action=regimage
// &imagehash=xxx&secret=yyy），照抄最稳。取不到再按已知规则拼一个。
func findNexusPHPCaptchaImage(root *xhtml.Node, base *url.URL, hash string) string {
	found := ""
	walkHTML(root, func(node *xhtml.Node) {
		if found != "" || node.Type != xhtml.ElementNode || node.Data != "img" {
			return
		}
		src := strings.TrimSpace(attrValue(node, "src"))
		if src == "" || !strings.Contains(strings.ToLower(src), "regimage") {
			return
		}
		found = resolveURL(base, src)
	})
	if found != "" {
		return found
	}
	if strings.TrimSpace(hash) == "" {
		return ""
	}
	return resolveURL(base, "image.php?action=regimage&imagehash="+url.QueryEscape(hash))
}

// signinNexusPHP 执行一轮 NexusPHP 签到，返回（状态, 说明）。
//
// 参数/返回：page 是刚刚抓到的签到页 HTML（避免重复请求），spec/spec.URL 给出入口地址。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
// 失败场景：签到页没有表单、验证码识别失败、HTTP 非 2xx、站点文案无法确认。
// 副作用：向站点发起 1~N 次请求，并写签到状态。
func (s *Service) signinNexusPHP(ctx context.Context, target siteTarget, spec signinTargetSpec, pageURL, page string) (string, string) {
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

	signedToday := s.signinSignedToday(target.SiteCode)
	state := parseNexusPHPAttendance(pageURL, page)
	logx.Infof(logModule, "NexusPHP 签到探测 site=%s signed_today=%v succeeded=%v signed=%v form=%v captcha=%v slide=%v",
		target.Nickname, signedToday, state.Succeeded, state.Signed, state.HasForm, state.CaptchaHash != "", state.SlideCheck)
	// 刚打开签到页就已经是「签完」的状态：先按下面的口径定性，没法定性才继续提交。
	// 这一段不能省 —— 关掉验证码的站（绝大多数）就是在这次 GET 里把签到做掉的，
	// 通用逻辑会把它判成「没有可提交的动作 = 失败」。
	if outcome, decided := classifyNexusPHPLanding(state, signedToday); decided {
		if outcome == "success" {
			return succeed("签到成功")
		}
		return skip("今日已签到")
	}
	// Cloudflare Turnstile 挡在表单前：站点会把 cf-turnstile-response 交回 CF 做 siteverify，
	// 而那个 token 只能由真实浏览器执行 CF 的 JS 换出来 —— 服务端无论怎么拼请求都拿不到。
	// 这里不再当成失败反复重试，而是标成「需浏览器代签」，交给浏览器扩展去点。
	if state.Turnstile {
		return s.signinNeedsBrowser(target, probe, pageURL, state.TurnstileSiteKey)
	}
	// 自研滑动认证门（pt0ffcc 这类）：页面没有签到表单，只有一个滑块组件，
	// 验证通过后站点下发 access_token cookie 再 reload 到签到页。set_access_token
	// 接口对非浏览器 TLS 指纹一律 520，服务端穿不透，和 Turnstile 一样交给浏览器代签。
	if state.SlideCheck {
		return s.signinNeedsBrowser(target, probe, pageURL, "slide-check")
	}
	if !state.HasForm {
		return fail("签到页上没有识别到签到表单")
	}

	for attempt := 1; attempt <= maxNexusPHPAttempts; attempt++ {
		form := cloneFormValues(state.Form)
		if state.CaptchaHash != "" {
			code, err := s.solveNexusPHPCaptcha(ctx, target, state)
			if err != nil {
				return fail(err.Error())
			}
			// 站点校验的就是这一对：imagehash 从页面来，imagestring 从图上抄。
			form.Set("imagehash", state.CaptchaHash)
			form.Set("imagestring", code)
		} else {
			// 没有验证码的站：别把空 imagestring 发上去（老皮肤会因此报「安全码不正确」）。
			form.Del("imagestring")
		}
		outcome, message, _ := s.postNexusPHPAttendance(ctx, target, pageURL, state.ActionURL, form)
		switch outcome {
		case "success":
			return succeed(message)
		case "skip":
			return skip(message)
		case "captcha":
			if attempt == maxNexusPHPAttempts {
				return fail(fmt.Sprintf("验证码连续 %d 次未通过：%s", attempt, message))
			}
			// 旧 hash 已被站点删除（verify 里 deleteByHash 无条件执行），只能重新取页面。
			logx.Infof(logModule, "签到验证码未通过，重新取页面 site=%s attempt=%d msg=%s", target.Nickname, attempt, message)
			refreshed, err := fetchSigninPage(ctx, target, spec)
			if err != nil {
				return fail(fmt.Sprintf("验证码未通过后重新打开签到页失败：%v", err))
			}
			pageURL = strings.TrimSpace(spec.URL)
			state = parseNexusPHPAttendance(pageURL, refreshed)
			// 新页面已经是签完状态，说明上一轮其实签成了（只是响应文案没认出来）。
			if landing, decided := classifyNexusPHPLanding(state, signedToday); decided {
				if landing == "success" {
					return succeed("签到成功")
				}
				return skip("今日已签到")
			}
			if !state.HasForm {
				return fail("签到页上没有识别到签到表单")
			}
			continue
		default:
			return fail(message)
		}
	}
	return fail("签到未完成（重试次数用尽）")
}

// classifyNexusPHPLanding 判断「打开签到页时看到的这一帧」意味着什么。
//
// 参数/返回：state 为页面解析结果，signedToday 是本机记录的「今天签过没有」；
// 返回 success（本次签成）/ skip（今日已签）与「是否已有定论」。
// 失败场景：页面既没签成也没签过时返回 decided=false，调用方继续提交表单。
// 副作用：无。
//
// 为什么要 signedToday：NexusPHP 1.8 的 attendance.php 对「今天签过」和「刚刚签成」
// 渲染同一个成功页（同一个 $hasAttendedToday 分支），只读 HTML 分不出是谁的功劳。
// 「页面还挂着验证码」是第二条判据：带验证码的站，GET 不可能提交成功，那只能是本来就签过。
func classifyNexusPHPLanding(state nexusPHPAttendancePage, signedToday bool) (string, bool) {
	switch {
	case state.Succeeded:
		if signedToday || state.CaptchaHash != "" {
			return "skip", true
		}
		return "success", true
	case state.Signed:
		return "skip", true
	}
	return "", false
}

// solveNexusPHPCaptcha 抓图并还原验证码，返回 6 位明文。
//
// 参数/返回：state 提供 imagehash 与图片地址；返回识别出的字符串。
// 失败场景：取图失败、解码失败、置信度不足（宁可不提交，也不拿错码去撞站点）。
// 副作用：向站点发起 nexusPHPCaptchaFrames 次图片 GET。
func (s *Service) solveNexusPHPCaptcha(ctx context.Context, target siteTarget, state nexusPHPAttendancePage) (string, error) {
	imageURL := strings.TrimSpace(state.CaptchaURL)
	if imageURL == "" {
		return "", fmt.Errorf("签到页给了 imagehash 但找不到验证码图片地址")
	}
	frames, err := fetchCaptchaFrames(ctx, target.Cookie, imageURL, nexusPHPCaptchaFrames)
	if err != nil {
		return "", fmt.Errorf("获取签到验证码失败：%v", err)
	}
	code, confidence, err := solveNexusPHPCaptcha(frames)
	if err != nil {
		return "", fmt.Errorf("签到验证码识别失败：%v（%d 帧）", err, len(frames))
	}
	logx.Infof(logModule, "签到验证码识别 site=%s hash=%s code=%s confidence=%.2f frames=%d",
		target.Nickname, state.CaptchaHash, code, confidence, len(frames))
	return code, nil
}

// postNexusPHPAttendance 提交签到表单并按站点文案判定结果。
//
// 参数/返回：返回（success / skip / captcha / fail, 说明, 响应体）。
// postNexusPHPAttendance 的参数 page 只用于 Referer，站点用它做同源校验。
// 失败场景：网络错误、HTTP 非 2xx、登录态失效、文案无法确认。
// 副作用：向站点提交一次签到表单。
func (s *Service) postNexusPHPAttendance(ctx context.Context, target siteTarget, pageURL, actionURL string, form url.Values) (string, string, string) {
	if err := ensureSameHost(pageURL, actionURL); err != nil {
		return "fail", err.Error(), ""
	}
	headers := map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Referer":      pageURL,
		"Accept":       "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	if strings.TrimSpace(target.Cookie) != "" {
		headers["Cookie"] = target.Cookie
	}
	if parsed, err := url.Parse(actionURL); err == nil {
		headers["Origin"] = parsed.Scheme + "://" + parsed.Host
	}
	body, status, err := doTaskRequest(ctx, http.MethodPost, actionURL, headers, form.Encode())
	if err != nil {
		return "fail", err.Error(), ""
	}
	text := string(body)
	if status < 200 || status >= 300 {
		return "fail", fmt.Sprintf("签到请求返回 HTTP %d：%s", status, snippet(text)), text
	}
	if isLoginPage(text) {
		return "fail", "登录态已失效（站点返回登录页）", text
	}
	plain := visiblePageText(text)
	if hasAnyKeyword(plain, nexusPHPCaptchaErrorKeywords) && !isNexusPHPSuccessText(plain) {
		// 验证码没过：站点同时给「安全码不正确」和「重新签到」的链接，不算 Cookie 问题。
		return "captcha", firstNonEmptyText(snippet(plain), "站点提示验证码不正确"), text
	}
	if hasAnyKeyword(plain, nexusPHPSignedKeywords) {
		return "skip", "今日已签到", text
	}
	if isNexusPHPSuccessText(plain) {
		return "success", "签到成功", text
	}
	// 提交结果不明（成功页文案认不出、或站点返回了重绘后的签到页）：回读签到页按状态确认，
	// 不把「站点其实已经签成」记成失败（2026-12-18 樱花实测：提交后页面已显示签到成功，响应却认不出）。
	if confirmURL := strings.TrimSpace(pageURL); confirmURL != "" {
		confirmHeaders := map[string]string{
			"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		}
		if strings.TrimSpace(target.Cookie) != "" {
			confirmHeaders["Cookie"] = target.Cookie
		}
		if confirmBody, _, confirmErr := doTaskRequest(ctx, http.MethodGet, confirmURL, confirmHeaders, ""); confirmErr == nil && len(confirmBody) > 0 {
			confirm := parseNexusPHPAttendance(confirmURL, string(confirmBody))
			if confirm.Succeeded {
				return "success", "签到成功", text
			}
			if confirm.Signed {
				return "skip", "今日已签到", text
			}
		}
	}
	return "fail", fmt.Sprintf("签到结果无法确认：%s", snippet(plain)), text
}

// signinSignedToday 判断本机记录里该站今天是不是已经签过。
//
// 为什么必须有这一步：NexusPHP 1.8 的 attendance.php 对「今天签过」和「刚刚签成」
// 渲染同一个成功页，纯看 HTML 分不出来。本机记录（site_signin_caps.last_sign_at）
// 是唯一能区分两者的信息。
func (s *Service) signinSignedToday(siteCode string) bool {
	if s == nil || s.capRepo == nil {
		return false
	}
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return false
	}
	cap, err := s.capRepo.GetBySiteCode(code)
	if err != nil || strings.TrimSpace(cap.LastSignAt) == "" {
		return false
	}
	return signinStatusToday(signinStatusSigned, cap.LastSignAt, time.Now()) == signinStatusSigned
}

// cloneFormValues 复制一份表单值，避免多轮重试互相污染。
func cloneFormValues(values url.Values) url.Values {
	cloned := make(url.Values, len(values)+2)
	for key, items := range values {
		cloned[key] = append([]string(nil), items...)
	}
	return cloned
}
