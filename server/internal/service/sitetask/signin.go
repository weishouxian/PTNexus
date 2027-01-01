package sitetask

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现「每日签到」：按 signin_targets.go 里用户指定的签到页执行，不再自动探测。
//
// 口径：
//   - 站点是否可签到完全由静态清单决定（signinSpecFor）：清单里有 = attendance，没有 = none；
//   - 执行时打开清单里的页面，解析表单/链接后提交；AJAX / API 型站点按清单里的
//     Method / Body / Headers 直接请求（见 buildSpecSigninAction）；
//   - 签名接口型（先取页面参数再提交）走 signin_signature.go；
//   - NexusPHP 的 attendance.php 走 signin_nexusphp.go 的专用链路：它能「GET 即签到」、
//     可能带图片验证码（signin_captcha.go 识别）、且「刚签成」与「今天已签」同一个页面，
//     通用解析在这三点上都会判错，所以先分流；
//   - 结果（今日已签 / 签到成功 / 失败原因 / 上次签到时间）写进 site_task_states，
//     并同步一份到 site_signin_caps 作为审计记录；
//   - 未配置签到页的站点一律 skip，不记 fail —— 那本来就不该有签到。
//
// 页面解析与动作提交仍是同一套函数：签到页本身能看出「今天签没签」，
// 已签到的页面通常把按钮收起来了，所以执行前先打开页面判断，避免重复打卡。

const (
	// builtinSigninTaskID 是签到在计划表里的稳定标识（与站点任务 id 不会冲突）。
	builtinSigninTaskID = "builtin:signin"

	// 站点签到能力（signin_support）。
	signinSupportAttendance = "attendance" // 已配置签到页
	signinSupportNone       = "none"       // 没有配置签到页

	// 签到失败的日志状态（site_task_logs.status 的取值；其余为 success / skip）。
	signinLogStatusFail = "fail"

	// 当日签到状态（signin_status）。
	signinStatusSigned   = "signed"
	signinStatusUnsigned = "unsigned"
	signinStatusUnknown  = "unknown"
)

var (
	// signinSignedKeywords 是「今天已经签过」的页面文案。
	// 注意不能只认「已签到」三个字：繁体和不同皮肤写法差异很大（今天已经签到过了 / 您今日已签到 / 明天再来）。
	signinSignedKeywords = []string{
		"今天已经签", "今日已经签", "今天已签", "今日已签",
		"已签到", "已经签到", "签到过了", "明天再来", "明日再来",
		"签到已结束", "已完成签到",
		// 好大：重复提交时接口回纯文本「请不要重复签到哦！」。
		"请不要重复签到", "不要重复签到",
	}
	// signinActionKeywords 是签到按钮/链接的文案。
	signinActionKeywords = []string{"签到", "打卡"}
	// signinSuccessKeywords 是签到响应里的「成功」文案。
	// 「获得」不列入：页面上到处都是它，会把失败页误判成功。
	signinSuccessKeywords = []string{
		"签到成功", "签到完成", "签到奖励", "签到获得",
		// 好大：接口签成后回纯文本「已连续签到 N 天，此次签到您获得了 M 魔力值奖励!」，
		// 没有「签到成功/获得」这些通用词，只能认「此次签到您获得」。
		"此次签到您获得", "此次签到你获得",
	}
)

// signinAction 描述一次签到动作（GET 链接或 POST 表单）。
type signinAction struct {
	method  string
	url     string
	form    url.Values
	headers map[string]string
	label   string
	// omitCookie 为 true 时不发 Cookie 头（JWT 站点用 Authorization 鉴权，
	// 把 JWT 当 Cookie 发出去既没用又可能被站点判成异常请求）。
	omitCookie bool
}

// signinProbe 是一次签到执行的结论。
//
// Support 回答「这个站有没有签到页」，Status 回答「今天签了没有」；
// 能力由静态清单决定，所以执行失败时 Support 仍是 attendance（只是当日状态为 unsigned）。
type signinProbe struct {
	Support string
	Status  string
	// Path 是签到页路径（写回 state，页面展示用，如 /attendance.php）。
	Path string
	// PageURL 是签到页的绝对地址（补 Referer 用）。
	PageURL string
	Message string
	Action  *signinAction
	// BrowserRequired 表示这一次签到撞上了「必须真实浏览器」的人机验证
	// （Cloudflare Turnstile 等），服务端拿不到 token，需要浏览器扩展代签。
	// 它不是失败：站点没拒绝我们，只是这道关服务端过不去。写进 site_signin_caps
	// 供扩展拉取代签清单，签成后自动清零。
	BrowserRequired bool
}

// SigninSnapshot 是给前端看的签到快照（挂在「站点任务」每一行上）。
type SigninSnapshot struct {
	Support string `json:"support"`
	Status  string `json:"status"`
	Path    string `json:"path"`
	Message string `json:"message"`
	// Label 是直出中文（前端不再重复一套映射，改口径只改这里）。
	Label      string `json:"label"`
	CheckedAt  string `json:"checked_at"`
	LastSignAt string `json:"last_sign_at"`
	// BrowserRequired 表示该站签到撞上了 Cloudflare Turnstile 这类人机验证，
	// 服务端签不了，必须由用户在真实浏览器里打开签到页完成（见 signin_browser.go）。
	// 透传给前端后，签到列表会给这种站显示「去签到 / 复查」按钮而不是普通「签到」。
	BrowserRequired bool `json:"browser_required"`
}

// signinLabel 把「能力 + 当日状态」翻成一句中文。
//
// 能力现在只有两种：配置了签到页（attendance）和没配置（none）。
// 已配置但今天还没执行过时直接显示「可签到」，不再有「未探测」这种中间态。
func signinLabel(support, status string) string {
	switch support {
	case signinSupportAttendance:
		if status == signinStatusSigned {
			return "今日已签到"
		}
		return "可签到"
	case signinSupportNone:
		return "无签到"
	default:
		return "无签到"
	}
}

// signinSnapshotOf 由 site_task_states 的兼容列拼出前端快照。
//
// 用途仅限「老库升级后还没写新表」的兜底：签到能力的权威来源是 site_signin_caps
// （见 signinSnapshotFromCap），这两列只为兼容历史数据保留。
func signinSnapshotOf(state repository.SiteTaskState) SigninSnapshot {
	return normalizeSigninSnapshot(SigninSnapshot{
		Support:    strings.TrimSpace(state.SigninSupport),
		Status:     strings.TrimSpace(state.SigninStatus),
		Path:       strings.TrimSpace(state.SigninPath),
		Message:    strings.TrimSpace(state.SigninMessage),
		CheckedAt:  strings.TrimSpace(state.SigninCheckedAt),
		LastSignAt: strings.TrimSpace(state.SigninLastAt),
	})
}

// signinSnapshotFromCap 由独立的签到能力表拼出前端快照。
func signinSnapshotFromCap(cap repository.SiteSigninCap) SigninSnapshot {
	return normalizeSigninSnapshot(SigninSnapshot{
		Support:         strings.TrimSpace(cap.Support),
		Status:          strings.TrimSpace(cap.Status),
		Path:            strings.TrimSpace(cap.Path),
		Message:         strings.TrimSpace(cap.Message),
		CheckedAt:       strings.TrimSpace(cap.CheckedAt),
		LastSignAt:      strings.TrimSpace(cap.LastSignAt),
		BrowserRequired: cap.BrowserRequired,
	})
}

// signinSnapshotFor 取该站的签到快照：能力查静态清单，状态优先取能力表的审计记录。
//
// 参数/返回：cap 为签到能力表记录（可为空），state 为站点任务快照；返回归一化后的快照。
// 失败场景：无。
// 副作用：无。
//
// 为什么能力不从 cap/state 读：历史行里可能残留旧探测结论（none / task / unknown），
// 而现在的口径是「配置了签到页就能签到」，必须以清单为准，否则删掉配置后旧行还会显示可签到。
func signinSnapshotFor(cap repository.SiteSigninCap, state repository.SiteTaskState) SigninSnapshot {
	siteCode := firstNonEmptyText(state.SiteCode, cap.SiteCode)
	spec, ok := signinSpecFor(siteCode)
	if !ok {
		return normalizeSigninSnapshot(SigninSnapshot{Support: signinSupportNone})
	}
	snapshot := signinSnapshotOf(state)
	if strings.TrimSpace(cap.SiteCode) != "" {
		snapshot = signinSnapshotFromCap(cap)
	}
	snapshot.Support = signinSupportAttendance
	if strings.TrimSpace(snapshot.Path) == "" {
		snapshot.Path = signinSpecPath(spec)
	}
	return normalizeSigninSnapshot(snapshot)
}

// signinStatusToday 按「今天」（Asia/Shanghai）校正落库的签到状态。
//
// 为什么必须有：site_signin_caps.status 只在执行签到那一刻写（签成 → signed），0 点不会自动归零。
// 前一天签成后，次日凌晨页面仍会拿到 signed → 显示「今日已签到」、前端藏掉「签到」按钮，
// 只能等当天的计划时间（默认 08:00 起）跑完才恢复。这里按 last_sign_at 是否落在今天降回 unsigned。
func signinStatusToday(status, lastSignAt string, now time.Time) string {
	trimmed := strings.TrimSpace(status)
	if trimmed != signinStatusSigned {
		return trimmed
	}
	at, ok := parseTaskTime(lastSignAt)
	if !ok {
		return signinStatusUnsigned
	}
	location := taskLocation()
	return statusForSigninDay(at.In(location).Format("2006-01-02"), now.In(location).Format("2006-01-02"))
}

func statusForSigninDay(signedDay, today string) string {
	if signedDay != "" && signedDay == today {
		return signinStatusSigned
	}
	return signinStatusUnsigned
}

// normalizeSigninSnapshot 统一口径：空值归 none/unknown，能力为 none 时强制清掉当日状态；
// 能力为 attendance 时按 last_sign_at 校正「今天」的签到状态（跨过 0 点旧 signed 自动失效）。
//
// 为什么要清：站点被移出签到清单后，残留的 signed 会让页面出现「无签到 / 今日已签到」
// 这种自相矛盾的组合。所有读取路径都必须过这一层，避免某处漏判。
func normalizeSigninSnapshot(snapshot SigninSnapshot) SigninSnapshot {
	support := strings.TrimSpace(snapshot.Support)
	if support != signinSupportAttendance {
		support = signinSupportNone
	}
	status := strings.TrimSpace(snapshot.Status)
	if status == "" {
		status = signinStatusUnknown
	}
	if support == signinSupportNone {
		status = signinStatusUnknown
	} else {
		status = signinStatusToday(status, snapshot.LastSignAt, time.Now())
	}
	snapshot.Support = support
	snapshot.Status = status
	snapshot.Label = signinLabel(support, status)
	// 撞 Turnstile 的站今天还没签时，标签换成「需浏览器代签」，
	// 让前端签到列表一眼能看出这种站不能直接点签到、得走浏览器。
	if snapshot.BrowserRequired && status != signinStatusSigned {
		snapshot.Label = "需浏览器代签"
	}
	return snapshot
}

// signinTaskRowFromSnapshot 由签到快照生成内置任务行。
//
// 参数/返回：snapshot 为归一化后的签到快照；返回任务行与「是否要在列表里展示」。
// 只有配置了签到页（attendance）的站点才生成这一行；没配置的站点不出现。
func signinTaskRowFromSnapshot(snapshot SigninSnapshot) (Task, bool) {
	if snapshot.Support != signinSupportAttendance {
		return Task{}, false
	}
	how := fmt.Sprintf("签到页 %s，到点自动完成签到", firstNonEmptyText(snapshot.Path, "/attendance.php"))
	if snapshot.Status == signinStatusSigned && snapshot.LastSignAt != "" {
		how = fmt.Sprintf("%s；上次签到 %s", how, snapshot.LastSignAt)
	}
	return Task{
		ID:         builtinSigninTaskID,
		Name:       "每日签到",
		Status:     "builtin",
		StatusText: snapshot.Label,
		Reward:     "魔力值 / 积分",
		Columns:    []string{"名称", "签到能力", "说明"},
		Fields: map[string]string{
			"名称":   "每日签到",
			"签到能力": snapshot.Label,
			"说明":   how,
		},
	}, true
}

// appendSigninTask 把签到行拼到站点任务列表前面（与 mergeBuiltinTasks 同口径）。
func appendSigninTask(snapshot SigninSnapshot, tasks []Task) []Task {
	row, ok := signinTaskRowFromSnapshot(snapshot)
	if !ok {
		return tasks
	}
	merged := make([]Task, 0, len(tasks)+1)
	merged = append(merged, row)
	return append(merged, tasks...)
}

// mergeSiteTasks 汇总一个站点在「站点任务」里应展示的全部任务行：
// 内置动作（刮刮乐 / 大转盘，按站点静态注册）+ 每日签到（按签到清单判定）+ 页面任务快照。
//
// 参数/返回：snapshot 必须是该站最新的签到快照（能力表优先），state 只用来取站点代码与任务快照。
func mergeSiteTasks(snapshot SigninSnapshot, state repository.SiteTaskState, tasks []Task) []Task {
	return appendSigninTask(snapshot, mergeBuiltinTasks(state.SiteCode, tasks))
}

// isSigninPlan 判断计划是不是「每日签到」。
func isSigninPlan(taskID string) bool {
	return strings.EqualFold(strings.TrimSpace(taskID), builtinSigninTaskID)
}

// parseSigninPage 解析一个签到页，得出「有没有签到 + 今天签没签 + 怎么签」。
//
// 参数/返回：pageURL 为页面绝对地址（补全相对链接用），page 为 HTML；返回探测结论。
// 失败场景：HTML 解析失败时返回 Support=unknown。
// 副作用：无（纯解析，测试可直接喂样本 HTML）。
func parseSigninPage(pageURL, page string) signinProbe {
	result := signinProbe{
		Support: signinSupportNone,
		Status:  signinStatusUnknown,
		PageURL: pageURL,
	}
	if strings.TrimSpace(page) == "" {
		result.Message = "签到页面为空"
		return result
	}
	root, err := xhtml.Parse(strings.NewReader(page))
	if err != nil {
		result.Message = "签到页面解析失败"
		return result
	}
	text := normalizeText(stripHTMLTags(page))
	alreadySigned := hasAnyKeyword(text, signinSignedKeywords)
	action := findSigninAction(root, pageURL)
	if action == nil {
		if alreadySigned {
			// 没有按钮但文案说已签到：签到了的页面本来就会把按钮收起来。
			result.Support = signinSupportAttendance
			result.Status = signinStatusSigned
			result.Message = "今日已签到"
			return result
		}
		result.Support = signinSupportNone
		result.Message = "页面上没有签到入口"
		return result
	}
	result.Support = signinSupportAttendance
	result.Action = action
	if alreadySigned {
		result.Status = signinStatusSigned
		result.Message = "今日已签到"
		return result
	}
	result.Status = signinStatusUnsigned
	result.Message = "可签到"
	return result
}

// findSigninAction 在签到页里找「怎么签」：优先表单，其次链接。
//
// 为什么表单优先：签到插件里真正生效的是表单提交（带 action/CSRF 隐藏域），
// 页头同时会有一条同名导航链接；先抓到链接会漏掉隐藏域，新版站点会直接 403。
func findSigninAction(root *xhtml.Node, pageURL string) *signinAction {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	var found *signinAction
	walkHTML(root, func(node *xhtml.Node) {
		if found != nil || node.Type != xhtml.ElementNode {
			return
		}
		switch node.Data {
		case "form":
			if !formHasSigninButton(node) {
				return
			}
			method := strings.ToUpper(strings.TrimSpace(attrValue(node, "method")))
			if method == "" {
				method = http.MethodGet
			}
			target := resolveURL(base, attrValue(node, "action"))
			if target == "" {
				// action 留空的表单提交回当前页，这正是多数签到插件的写法。
				target = pageURL
			}
			values := url.Values{}
			collectSigninFormValues(node, values)
			found = &signinAction{method: method, url: target, form: values, label: "form"}
		case "a":
			href := strings.TrimSpace(attrValue(node, "href"))
			if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") {
				return
			}
			label := normalizeText(nodeText(node))
			if !looksLikeSigninLink(href, label) {
				return
			}
			target := resolveURL(base, href)
			if target == "" {
				return
			}
			found = &signinAction{method: http.MethodGet, url: target, label: firstNonEmptyText(label, "link")}
		}
	})
	return found
}

// formHasSigninButton 判断表单里是否真有签到按钮（避免把搜索框、登录表单当成签到）。
func formHasSigninButton(form *xhtml.Node) bool {
	hit := false
	walkHTML(form, func(node *xhtml.Node) {
		if hit || node.Type != xhtml.ElementNode {
			return
		}
		switch node.Data {
		case "input":
			kind := strings.ToLower(strings.TrimSpace(attrValue(node, "type")))
			if kind != "submit" && kind != "button" && kind != "image" {
				return
			}
			label := firstNonEmptyText(attrValue(node, "value"), attrValue(node, "alt"))
			if hasAnyKeyword(compactText(label), signinActionKeywords) {
				hit = true
			}
		case "button":
			kind := strings.ToLower(strings.TrimSpace(attrValue(node, "type")))
			if kind != "" && kind != "submit" && kind != "button" {
				return
			}
			if hasAnyKeyword(compactText(nodeText(node)), signinActionKeywords) {
				hit = true
			}
		}
	})
	return hit
}

// collectSigninFormValues 收集表单要带回的字段。
//
// 口径：隐藏域全带（action / CSRF / id 都在里面，站点改字段也不用改代码）；
// 提交按钮只在它有 name 时带上（无名按钮的 value 不属于表单数据）。
func collectSigninFormValues(form *xhtml.Node, values url.Values) {
	walkHTML(form, func(node *xhtml.Node) {
		if node.Type != xhtml.ElementNode || node.Data != "input" {
			return
		}
		name := strings.TrimSpace(attrValue(node, "name"))
		if name == "" {
			return
		}
		kind := strings.ToLower(strings.TrimSpace(attrValue(node, "type")))
		switch kind {
		case "submit", "button", "image", "reset", "file":
			// 只带提交按钮，其余是交互控件不是数据；按钮没 name 时跳过。
			if kind == "submit" || kind == "button" {
				values.Set(name, attrValue(node, "value"))
			}
		case "checkbox", "radio":
			// 未勾选的复选框不该带值；签到表单里几乎没有，保守跳过。
			return
		default:
			values.Set(name, attrValue(node, "value"))
		}
	})
}

// looksLikeSigninLink 判断一条链接是不是签到入口。
//
// 只认签到页文件本身（attendance.php / signin.php / sign_in.php）或 action=sign 这类明确动作，
// 不用「href 含 sign」这种宽匹配 —— 注册链接 signup.php 会被误判成签到。
func looksLikeSigninLink(href, label string) bool {
	lower := strings.ToLower(href)
	compact := compactText(label)
	for _, keyword := range signinActionKeywords {
		if strings.Contains(compact, keyword) {
			return true
		}
	}
	if strings.Contains(lower, "attendance.php") {
		return true
	}
	if strings.Contains(lower, "signin.php") || strings.Contains(lower, "sign_in.php") {
		return true
	}
	return strings.Contains(lower, "action=sign")
}

// compactText 去掉文本里的所有空白。
//
// 为什么需要：NexusPHP 的按钮文案常写成「签 到」「签  到」（排版对齐用的空格），
// 直接按「签到」匹配会漏掉，导致有签到页的站点被误判成「没有签到」。
func compactText(text string) string {
	return strings.Join(strings.Fields(text), "")
}

// nodeText 拼接节点子树里的文本。
func nodeText(node *xhtml.Node) string {
	var builder strings.Builder
	walkHTML(node, func(item *xhtml.Node) {
		if item.Type == xhtml.TextNode {
			builder.WriteString(item.Data)
			builder.WriteString(" ")
		}
	})
	return builder.String()
}

// executeSigninAction 提交一次签到动作并判定结果。
//
// 参数/返回：action 为解析出的签到动作，pageURL 用于补 Referer；返回签到后的结论。
// 失败场景：网络失败、HTTP 非 2xx、站点未确认签到、Cookie/Token 失效。
// 副作用：向站点提交一次签到请求。
func executeSigninAction(ctx context.Context, cookie, pageURL string, action *signinAction) (signinProbe, error) {
	if action == nil {
		return signinProbe{}, fmt.Errorf("没有可执行的签到动作")
	}
	// 与领取同口径：只向签到页同域提交，页面里出现外站表单时绝不能把 Cookie 送出去。
	if err := ensureSameHost(pageURL, action.url); err != nil {
		return signinProbe{}, err
	}
	headers := map[string]string{
		"Referer": pageURL,
		"Accept":  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	// JWT 站点只发 Authorization，不发 Cookie：把 token 当 Cookie 发既无效又容易被判异常。
	if !action.omitCookie && strings.TrimSpace(cookie) != "" {
		headers["Cookie"] = cookie
	}
	for key, value := range action.headers {
		if strings.TrimSpace(value) != "" {
			headers[key] = value
		}
	}
	method := strings.ToUpper(firstNonEmptyText(action.method, http.MethodGet))
	var body []byte
	var status int
	var err error
	if method == http.MethodGet {
		body, status, err = doTaskRequest(ctx, http.MethodGet, action.url, headers, "")
	} else {
		if strings.TrimSpace(headers["Content-Type"]) == "" {
			headers["Content-Type"] = "application/x-www-form-urlencoded"
		}
		if strings.TrimSpace(headers["Origin"]) == "" {
			if parsed, parseErr := url.Parse(action.url); parseErr == nil {
				headers["Origin"] = parsed.Scheme + "://" + parsed.Host
			}
		}
		payload := ""
		if action.form != nil {
			payload = action.form.Encode()
		}
		body, status, err = doTaskRequest(ctx, http.MethodPost, action.url, headers, payload)
	}
	if err != nil {
		return signinProbe{}, err
	}
	text := string(body)
	if status < 200 || status >= 300 {
		// 403 + 安全拦截页是 CSRF 过期的典型表现（隐藏域没抓到），单独点明。
		if status == http.StatusForbidden && (strings.Contains(text, "出于安全原因") || strings.Contains(text, "请求已被拦截")) {
			return signinProbe{}, fmt.Errorf("站点安全策略拦截（HTTP 403）：签到表单缺少 csrf_token 或 token 已失效")
		}
		return signinProbe{}, fmt.Errorf("签到请求返回 HTTP %d：%s", status, snippet(text))
	}
	if isLoginPage(text) {
		return signinProbe{}, fmt.Errorf("登录态已失效（站点返回登录页）")
	}
	// 接口型站点（好大 / sunnypt）返回 JSON：直接按字段判断，别拿 HTML 解析器去啃 JSON。
	if result, ok := interpretSigninJSON(text); ok {
		result.PageURL = pageURL
		if result.Status == signinStatusSigned {
			return result, nil
		}
		return result, fmt.Errorf("%s", firstNonEmptyText(result.Message, "站点未确认签到"))
	}
	result := parseSigninPage(action.url, text)
	result.Path = ""
	result.PageURL = pageURL
	plain := normalizeText(stripHTMLTags(text))
	if result.Status == signinStatusSigned || hasAnyKeyword(plain, signinSuccessKeywords) {
		result.Support = signinSupportAttendance
		result.Status = signinStatusSigned
		result.Message = "签到成功"
		return result, nil
	}
	if result.Status == signinStatusUnsigned {
		return result, fmt.Errorf("站点未确认签到（页面仍显示可签到）")
	}
	return result, fmt.Errorf("签到结果无法确认：%s", snippet(text))
}

// interpretSigninJSON 把接口返回的 JSON 翻成签到结论。
//
// 参数/返回：text 为响应体；返回结论与「这是不是一个 JSON 响应」。
// 失败场景：不是 JSON 或解析失败时返回 false（调用方回退到 HTML 解析）。
// 副作用：无（纯函数）。
//
// 字段口径尽量宽：success=true / ret=0 / code=0 / errno=0 都算成功；
// message 里出现「已签到 / 明天再来」算「今日已签到」（不记失败）。
func interpretSigninJSON(text string) (signinProbe, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return signinProbe{}, false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return signinProbe{}, false
	}
	message := firstNonEmptyText(
		jsonString(payload, "message"),
		jsonString(payload, "msg"),
		jsonString(payload, "error"),
		jsonString(payload, "tip"),
		jsonString(payload, "info"),
		jsonString(payload, "retmsg"),
	)
	result := signinProbe{Support: signinSupportAttendance, Status: signinStatusUnsigned, Message: message}
	if message != "" && hasAnyKeyword(normalizeText(message), signinSignedKeywords) {
		result.Status = signinStatusSigned
		return result, true
	}
	if success, decided := jsonSuccess(payload); decided {
		if success {
			result.Status = signinStatusSigned
			result.Message = firstNonEmptyText(message, "签到成功")
			return result, true
		}
		result.Message = firstNonEmptyText(message, "站点返回失败")
		return result, true
	}
	// JSON 里没有任何可判定字段：如果文案带成功关键词就按成功算，否则交给调用方报错。
	if hasAnyKeyword(normalizeText(message), signinSuccessKeywords) {
		result.Status = signinStatusSigned
		result.Message = message
		return result, true
	}
	if message == "" {
		result.Message = "站点返回的 JSON 无法判断结果"
	}
	return result, true
}

// jsonString 取 JSON 对象里第一个存在的字符串字段。
func jsonString(payload map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := payload[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return typed
			}
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(typed)
		}
	}
	return ""
}

// jsonSuccess 从常见字段里判断接口是否成功；decided=false 表示没有任何可判定字段。
func jsonSuccess(payload map[string]any) (success bool, decided bool) {
	if value, ok := payload["success"]; ok {
		if typed, isBool := value.(bool); isBool {
			return typed, true
		}
	}
	for _, key := range []string{"ret", "code", "errno", "status_code"} {
		value, ok := payload[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case float64:
			return typed == 0, true
		case string:
			text := strings.ToLower(strings.TrimSpace(typed))
			if text == "0" || text == "ok" || text == "success" {
				return true, true
			}
			if text == "1" || text == "error" || text == "fail" {
				return false, true
			}
		}
	}
	if status := strings.ToLower(jsonString(payload, "status", "result")); status != "" {
		switch status {
		case "ok", "success", "signed", "checked":
			return true, true
		case "error", "fail", "failed", "unsigned":
			return false, true
		}
	}
	return false, false
}

// saveSigninState 把探测/签到结论写回库：独立能力表（权威）+ 站点快照的兼容列。
//
// 参数/返回：probe 为结论，signedAt 非空表示本次真的签成了（记「上次签到时间」），
// outcome 是本轮执行结果（success / skip / fail）。
// 失败场景：写库失败只记日志，不影响执行结论。
// 副作用：更新 site_signin_caps 一行（审计：执行次数/累计签到次数/最近结果），
// 并同步 site_task_states 的 signin_* 列（页面读取的主来源）。
//
// 为什么两处都写：任务快照是页面直接读的列，能力表保留审计与历史（sign_count/last_result），
// 两者互相兜底，避免某一次写失败就把「今日已签到」弄丢。
func (s *Service) saveSigninState(target siteTarget, probe signinProbe, signedAt, outcome string) {
	if s == nil {
		return
	}
	s.saveSigninCap(target, probe, signedAt, outcome)
	if s.stateRepo == nil {
		return
	}
	state, err := s.stateRepo.GetBySiteCode(target.SiteCode)
	if err != nil {
		logx.Warnf(logModule, "读取站点快照失败 site=%s err=%v", target.Nickname, err)
		return
	}
	state.SiteCode = target.SiteCode
	state.Nickname = firstNonEmptyText(target.Nickname, state.Nickname)
	if probe.Support != "" {
		state.SigninSupport = probe.Support
	}
	if path := strings.TrimSpace(probe.Path); path != "" {
		state.SigninPath = path
	}
	// support=none 时清掉 status：能力没了还留着「已签到」会让页面显示自相矛盾的状态。
	if probe.Support == signinSupportNone {
		state.SigninStatus = signinStatusUnknown
	} else if probe.Status != "" {
		state.SigninStatus = probe.Status
	}
	state.SigninMessage = truncateRunes(probe.Message, 480)
	state.SigninCheckedAt = formatTaskTime(time.Now())
	if signedAt != "" {
		state.SigninLastAt = signedAt
	}
	if err := s.stateRepo.Save(state); err != nil {
		logx.Warnf(logModule, "写入签到状态失败 site=%s err=%v", target.Nickname, err)
	}
}

// saveSigninCap 把本轮结论写进独立的签到能力表（site_signin_caps）。
//
// 参数/返回：signedAt 非空表示真签成了，累加 SignCount；outcome 为空表示不更新最近结果。
// 失败场景：读写失败只记日志（执行结论已在 state 列兜底）。
// 副作用：新增或更新 site_signin_caps 一行。
func (s *Service) saveSigninCap(target siteTarget, probe signinProbe, signedAt, outcome string) {
	if s == nil || s.capRepo == nil {
		return
	}
	existing, err := s.capRepo.GetBySiteCode(target.SiteCode)
	if err != nil {
		logx.Warnf(logModule, "读取签到能力失败 site=%s err=%v", target.Nickname, err)
		return
	}
	cap := existing
	cap.SiteCode = target.SiteCode
	cap.Nickname = firstNonEmptyText(target.Nickname, existing.Nickname)
	if probe.Support != "" {
		cap.Support = probe.Support
	}
	if path := strings.TrimSpace(probe.Path); path != "" {
		cap.Path = path
	}
	if probe.Action != nil {
		if method := strings.ToUpper(strings.TrimSpace(probe.Action.method)); method != "" {
			cap.Method = method
		}
	}
	switch cap.Support {
	case signinSupportNone:
		// 能力不是「独立签到页」时，签到入口路径与方法都失去意义，留着只会误导排查。
		cap.Status = signinStatusUnknown
		cap.Path = ""
		cap.Method = ""
	default:
		if probe.Status != "" {
			cap.Status = probe.Status
		}
	}
	cap.Message = truncateRunes(probe.Message, 480)
	cap.CheckedAt = formatTaskTime(time.Now())
	cap.ProbeCount++
	// 只要这一轮给了结论就重写浏览器代签标记：签成/已签/普通失败都要把它清掉，
	// 否则站点换了验证方式之后这一列会永远挂着 true，扩展每天白开一次标签页。
	cap.BrowserRequired = probe.BrowserRequired
	if outcome != "" {
		cap.LastResult = outcome
	}
	if signedAt != "" {
		cap.LastSignAt = signedAt
		// 同一秒的重复写入不重复计数（手动连点 / 计划与手动撞车时都可能发生）。
		if existing.LastSignAt != signedAt {
			cap.SignCount++
		}
	}
	if err := s.capRepo.Save(cap); err != nil {
		logx.Warnf(logModule, "写入签到能力失败 site=%s err=%v", target.Nickname, err)
	}
}

// signinOnce 对一个站点执行一轮签到，返回（状态, 说明）。
//
// 状态口径与领取一致：success 真签成了 / skip 无需执行（今日已签、未配置签到页）/ fail 执行出错。
// 关键点：未配置签到页记 skip 不记 fail —— 那本来就不该有签到，标红只会让人以为工具坏了。
func (s *Service) signinOnce(ctx context.Context, target siteTarget, base string) (string, string) {
	spec, ok := signinSpecFor(target.SiteCode)
	if !ok {
		s.saveSigninState(target, signinProbe{Support: signinSupportNone, Message: "未配置签到页"}, "", "skip")
		return "skip", "该站点未配置签到页，跳过"
	}
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    signinSpecPath(spec),
		PageURL: spec.URL,
	}
	// 0) Sunny（sunnypt）：新版先 Cookie 换 /api/auth/session 的 accessToken，再调 API，
	//    不能按静态 Method 直接发（AuthSession 当 Bearer 会 401），专用链路见 signin_sunny.go。
	if strings.EqualFold(strings.TrimSpace(spec.Flow), "sunny") {
		return s.signinSunny(ctx, target, spec)
	}
	// 1) 显式接口（AJAX / API）：直接提交，是否已签由响应判断。
	if strings.TrimSpace(spec.Method) != "" {
		action, err := buildSpecSigninAction(target, spec)
		if err != nil {
			probe.Status = signinStatusUnsigned
			probe.Message = truncateRunes(err.Error(), 200)
			s.saveSigninState(target, probe, "", "fail")
			return "fail", err.Error()
		}
		// 配了状态接口的站（Sunny 这类自研 REST）：先读状态、再提交、再回读，
		// 响应里的 code/msg 只当提示，签没签上以状态接口为准。
		if verifyURL := strings.TrimSpace(spec.VerifyURL); verifyURL != "" {
			return s.signinByAPIStatus(ctx, target, probe, action, verifyURL)
		}
		return s.finishSignin(ctx, target, probe, action)
	}
	// 1.5) 签名接口（TTG 这类）：参数由签到页现生成，先取页面再提交。
	if strings.TrimSpace(spec.SignURL) != "" {
		return s.signinByPageSignature(ctx, target, spec)
	}
	// 1.6) 好学（hxpt）：签到只走 JSON API（/api/v1/attendance*），/checkin 只是 Next.js 前端页。
	// 不需要先抓页面（抓了也只是骨架，多了 170KB 和一个失效时的误报入口），直接进专用链路。
	if strings.EqualFold(strings.TrimSpace(spec.Flow), "hxpt") {
		return s.signinHXPT(ctx, target, spec)
	}
	// 1.7) 猫站（pterclub）：首页按钮点击后 GET attendance-ajax.php 返回 JSON，
	// 没有可提交的页面表单（抓首页只会得到「首页无签到入口」），直接进专用链路。
	if strings.EqualFold(strings.TrimSpace(spec.Flow), "pterclub") {
		return s.signinPterclub(ctx, target, spec)
	}
	// 2) 页面模式：先打开签到页，已签就直接跳过，否则按页面里的表单/链接提交。
	page, err := fetchSigninPage(ctx, target, spec)
	if err != nil {
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(err.Error(), 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", err.Error()
	}
	// 2.3) 专用链路（spec.Flow 非空，如 HDSky 首页弹框签到）：页面不是签到表单本身，
	// 走平台自带界面里点按钮才弹出来的接口，必须由各站自己的流程处理。
	switch strings.ToLower(strings.TrimSpace(spec.Flow)) {
	case "hdsky":
		return s.signinHDSky(ctx, target, spec, strings.TrimSpace(spec.URL), page)
	}
	// 2.4) NexusPHP 老版插件签到（plugin_sign-in.php，皇后那套）先分流：
	// 它返回 JSON、必须带 csrf_token、验证码仍是 imagehash/imagestring，
	// 通用表单提交会把 JSON 当纯文本，判成「签到结果无法确认」。
	if isSigninPluginPage(spec.URL, page) {
		return s.signinSigninPlugin(ctx, target, spec, strings.TrimSpace(spec.URL), page)
	}
	// 2.5) NexusPHP 的 attendance.php 单独一条链路（signin_nexusphp.go）：
	// 它能「GET 即签到」、可能带图片验证码、且「刚签成」与「今天已签」渲染同一页，
	// 通用解析在这三点上都会判错，所以先分流。
	if isNexusPHPAttendancePage(spec.URL, page) {
		return s.signinNexusPHP(ctx, target, spec, strings.TrimSpace(spec.URL), page)
	}
	pageProbe := parseSigninPage(spec.URL, page)
	pageProbe.Support = signinSupportAttendance
	pageProbe.Path = signinSpecPath(spec)
	pageProbe.PageURL = strings.TrimSpace(spec.URL)
	if pageProbe.Status == signinStatusSigned {
		s.saveSigninState(target, pageProbe, "", "skip")
		return "skip", "今日已签到"
	}
	if pageProbe.Action == nil {
		pageProbe.Status = signinStatusUnsigned
		pageProbe.Message = "签到页上没有识别到签到入口"
		s.saveSigninState(target, pageProbe, "", "fail")
		return "fail", "签到页上没有识别到签到入口（接口型站点请在 signin_targets.go 里补 Method/Body）"
	}
	return s.finishSignin(ctx, target, pageProbe, pageProbe.Action)
}

// finishSignin 提交签到动作并落库，返回（状态, 说明）。
func (s *Service) finishSignin(ctx context.Context, target siteTarget, probe signinProbe, action *signinAction) (string, string) {
	result, err := executeSigninAction(ctx, target.Cookie, probe.PageURL, action)
	if err != nil {
		// 失败时保留「已配置签到页」这个结论，但状态不要写成已签（页面仍是可签）。
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(err.Error(), 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", err.Error()
	}
	result.Path = probe.Path
	result.PageURL = probe.PageURL
	s.saveSigninState(target, result, formatTaskTime(time.Now()), "success")
	logx.Infof(logModule, "签到成功 site=%s url=%s", target.Nickname, probe.PageURL)
	return "success", "签到成功"
}

// signinByAPIStatus 执行「有状态接口可回读」的 API 型签到，返回（状态, 说明）。
//
// 为什么要回读：这类站点（Sunny 这类自研 REST）既没有签到页可复查，响应也只有 code/msg，
// 光看文案分不清「真签上了」和「操作成功但业务没落库」。流程与 TTG 的签名签到同构：
//  1. 先读状态：今天已签 → skip（不再发提交请求，避免重复打卡）；
//  2. 提交签到；
//  3. 再读状态：已签 → success；仍未签 → fail（绝不把「响应说成功」当成签到成功）。
//
// 参数/返回：action 为已构建的提交动作，verifyURL 为状态接口绝对地址。
// 失败场景：状态接口不可用 / 提交报错 / 提交后仍未签——都记 fail 并写明原因。
// 副作用：向站点发起 2~3 次请求，写签到状态。
func (s *Service) signinByAPIStatus(ctx context.Context, target siteTarget, probe signinProbe, action *signinAction, verifyURL string) (string, string) {
	fail := func(message string) (string, string) {
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(message, 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", message
	}
	signed, err := readSpecSigninStatus(ctx, action, verifyURL)
	if err != nil {
		return fail("读取签到状态失败：" + err.Error())
	}
	if signed {
		probe.Status = signinStatusSigned
		probe.Message = "今日已签到"
		s.saveSigninState(target, probe, "", "skip")
		return "skip", "今日已签到"
	}
	result, err := executeSigninAction(ctx, target.Cookie, probe.PageURL, action)
	if err != nil {
		return fail(err.Error())
	}
	// 提交后回读：站点的响应文案只是提示，签没签上以状态接口为准。
	signed, err = readSpecSigninStatus(ctx, action, verifyURL)
	if err != nil {
		return fail("提交后复查签到状态失败：" + err.Error())
	}
	if !signed {
		return fail("提交后站点状态仍显示今天未签到（响应：" + truncateRunes(result.Message, 120) + "）")
	}
	result.Path = probe.Path
	result.PageURL = probe.PageURL
	result.Status = signinStatusSigned
	result.Message = firstNonEmptyText(result.Message, "签到成功")
	s.saveSigninState(target, result, formatTaskTime(time.Now()), "success")
	logx.Infof(logModule, "签到成功（状态接口确认） site=%s url=%s", target.Nickname, action.url)
	return "success", "签到成功"
}

// readSpecSigninStatus 读状态接口，回答「今天到底签没签」。
//
// 参数/返回：action 提供鉴权与来源头（JWT 站点只发 Authorization），verifyURL 为状态接口地址；
// 返回是否已签与错误。
// 失败场景：HTTP 非 2xx、返回非 JSON、JSON 里没有可判定的签到字段。
// 副作用：向站点发起 1 次 GET。
func readSpecSigninStatus(ctx context.Context, action *signinAction, verifyURL string) (bool, error) {
	if err := ensureSameHost(action.url, verifyURL); err != nil {
		return false, err
	}
	headers := map[string]string{"Accept": "*/*"}
	// 鉴权头照搬提交动作：JWT 站点靠 Authorization，普通站点靠 Cookie（omitCookie 时不带）。
	if value := strings.TrimSpace(action.headers["Authorization"]); value != "" {
		headers["Authorization"] = value
	}
	for _, key := range []string{"Origin", "Referer"} {
		if value := strings.TrimSpace(action.headers[key]); value != "" {
			headers[key] = value
		}
	}
	body, status, err := doTaskRequest(ctx, http.MethodGet, verifyURL, headers, "")
	if err != nil {
		return false, err
	}
	if status < 200 || status >= 300 {
		return false, fmt.Errorf("状态接口返回 HTTP %d：%s", status, snippet(string(body)))
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return false, fmt.Errorf("状态接口返回非 JSON：%s", snippet(string(body)))
	}
	// 字段可能在 data 里也可能在顶层：先看 data，再看顶层。
	candidates := make([]map[string]any, 0, 2)
	if data, ok := payload["data"].(map[string]any); ok {
		candidates = append(candidates, data)
	}
	candidates = append(candidates, payload)
	for _, candidate := range candidates {
		for _, key := range []string{"checked_in", "signed", "checked", "is_signed", "has_signed"} {
			if value, ok := candidate[key].(bool); ok {
				return value, nil
			}
		}
	}
	return false, fmt.Errorf("状态接口没有可判定的签到字段：%s", snippet(string(body)))
}

// loadSigninPage 打开签到页并解析出「今天签没签 + 怎么签」。
//
// 参数/返回：target 提供登录态，spec 提供签到页地址；返回页面解析结论。
// 失败场景：网络失败、HTTP 非 2xx、返回登录页。
// 副作用：向站点发起 1 次 GET。
func loadSigninPage(ctx context.Context, target siteTarget, spec signinTargetSpec) (signinProbe, error) {
	pageURL := strings.TrimSpace(spec.URL)
	text, err := fetchSigninPage(ctx, target, spec)
	if err != nil {
		return signinProbe{}, err
	}
	probe := parseSigninPage(pageURL, text)
	// 页面解析不出入口时也保留「已配置签到页」的能力：能力由清单决定，不因一次解析失败降级。
	probe.Support = signinSupportAttendance
	probe.Path = signinSpecPath(spec)
	probe.PageURL = pageURL
	return probe, nil
}

// fetchSigninPage 打开签到页并返回原始 HTML。
//
// 为什么单独抽出来：解析层有两条（通用 parseSigninPage / NexusPHP 专用），
// 后者要自己看原始 HTML（找 imagehash、找验证码图片），不能只拿解析后的 probe。
//
// 参数/返回：target 提供 Cookie，spec 提供地址；返回页面 HTML。
// 失败场景：网络失败、HTTP 非 2xx、返回登录页。
// 副作用：向站点发起 1 次 GET。
func fetchSigninPage(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, error) {
	return fetchSigninPageURL(ctx, target, strings.TrimSpace(spec.URL))
}

// fetchSigninPageURL 打开任意签到相关地址并返回 HTML（同一个站可能要先看首页再看插件页）。
//
// 参数/返回：target 提供 Cookie，pageURL 为完整地址；返回页面 HTML。
// 失败场景：网络失败、HTTP 非 2xx、返回登录页。
// 副作用：向站点发起 1 次 GET。
func fetchSigninPageURL(ctx context.Context, target siteTarget, pageURL string) (string, error) {
	headers := map[string]string{
		"Cookie": target.Cookie,
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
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

// buildSpecSigninAction 按静态清单构造请求（AJAX / API 型站点）。
//
// 参数/返回：target 提供凭据，spec 提供 URL/Method/Body/Headers；返回可直接提交的动作。
// 失败场景：请求体解析失败、需要令牌但凭据里没有。
// 副作用：无。
func buildSpecSigninAction(target siteTarget, spec signinTargetSpec) (*signinAction, error) {
	action := &signinAction{
		method:  strings.ToUpper(strings.TrimSpace(spec.Method)),
		url:     strings.TrimSpace(spec.URL),
		label:   "spec",
		headers: map[string]string{},
	}
	if action.method == "" {
		action.method = http.MethodGet
	}
	if strings.TrimSpace(spec.Body) != "" {
		values, err := url.ParseQuery(spec.Body)
		if err != nil {
			return nil, fmt.Errorf("签到请求体解析失败：%w", err)
		}
		action.form = values
	}
	for key, value := range spec.Headers {
		action.headers[key] = resolveSigninHeaderValue(value, target)
	}
	if spec.TokenFromCredential {
		token := resolveSigninToken(target.Cookie)
		if token == "" {
			return nil, fmt.Errorf("缺少签到令牌：请在站点 Cookie 里填写登录 JWT")
		}
		action.headers["Authorization"] = "Bearer " + token
		// JWT 站点只发 Authorization，不发 Cookie。
		action.omitCookie = true
	}
	return action, nil
}

// resolveSigninHeaderValue 替换请求头里的 ${token} 占位。
func resolveSigninHeaderValue(value string, target siteTarget) string {
	if !strings.Contains(value, "${token}") {
		return value
	}
	return strings.ReplaceAll(value, "${token}", resolveSigninToken(target.Cookie))
}

// resolveSigninToken 从站点凭据里取真正能过 API 鉴权的令牌。
//
// 支持四种填法（都能直接塞进站点 Cookie 字段）：
//   - 直接填 JWT（eyJ 开头）；
//   - 填 "Authorization: Bearer xxx"；
//   - 填 Cookie 串，取 token / access_token / auth / jwt / AuthSession 等字段的值；
//   - 值本身是 JWT 但键名不认识 —— 按「长得像 JWT」兜底（Cookie 名不该让整站签不了）。
//
// 取到候选值后再统一解一层：Sunny 的 AuthSession 是外层会话 JWT，payload 里才装着
// API 真正要的 accessToken（见 normalizeSigninToken）。
func resolveSigninToken(credential string) string {
	raw := strings.TrimSpace(credential)
	if raw == "" {
		return ""
	}
	if idx := strings.Index(strings.ToLower(raw), "bearer "); idx >= 0 {
		return normalizeSigninToken(strings.TrimSpace(raw[idx+len("bearer "):]))
	}
	// 裸 JWT：外层 AuthSession 也是这个形状，统一交给 normalize 决定要不要再解一层。
	if strings.HasPrefix(raw, "eyJ") && strings.Count(raw, ".") == 2 {
		return normalizeSigninToken(raw)
	}
	for _, pair := range strings.Split(raw, ";") {
		parts := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(parts) != 2 {
			continue
		}
		value := strings.TrimSpace(parts[1])
		if decoded, err := url.QueryUnescape(value); err == nil {
			value = decoded
		}
		switch strings.ToLower(strings.TrimSpace(parts[0])) {
		case "token", "access_token", "accesstoken", "auth", "jwt", "authorization",
			// Sunny 这类站把会话放在 AuthSession 里，站点 Cookie 字段原样存的就是
			// "AuthSession=eyJ…"。
			"authsession", "session", "sessionid", "sid":
			if value != "" {
				return normalizeSigninToken(value)
			}
		}
		if strings.HasPrefix(value, "eyJ") && strings.Count(value, ".") == 2 {
			return normalizeSigninToken(value)
		}
	}
	return ""
}

// normalizeSigninToken 把「会话 JWT」解成「能直接发出去的业务令牌」。
//
// 为什么需要：Sunny 的 AuthSession 是个 HS256 JWT，payload 里才装着 accessToken，
// 拿外层会话 JWT 当 Bearer 一律 401 {"code":401000,"msg":"用户未登录"}。
// 这里只解 payload 取字段，不校验签名 —— 真假由站点接口判定。
// 解不出来（不是三段 JWT / payload 里没有 accessToken）时原样返回。
func normalizeSigninToken(token string) string {
	value := strings.TrimSpace(token)
	segments := strings.Split(value, ".")
	if len(segments) != 3 {
		return value
	}
	payload, ok := decodeSigninJWTPayload(segments[1])
	if !ok {
		return value
	}
	if inner, ok := payload["accessToken"].(string); ok && strings.TrimSpace(inner) != "" {
		return strings.TrimSpace(inner)
	}
	return value
}

// decodeSigninJWTPayload 解出 JWT 的 payload 段（base64url，不校验签名）。
func decodeSigninJWTPayload(segment string) (map[string]any, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(segment), "="))
	if err != nil {
		return nil, false
	}
	var payload map[string]any
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return nil, false
	}
	return payload, true
}

// runSigninPlans 执行一批签到计划（同一站点通常只有一条）。
//
// 参数/返回：plans 为本轮到点的签到计划，trigger 为 schedule/manual。
// 失败场景：探测/签到的失败逐条写进计划结果与日志。
// 副作用：访问站点、写 site_task_states 与执行日志。
func (s *Service) runSigninPlans(ctx context.Context, target siteTarget, base string, plans []repository.SiteTaskConfig, trigger string) {
	status, message := s.signinOnce(ctx, target, base)
	claimed := 0
	if status == "success" {
		claimed = 1
	}
	for _, plan := range plans {
		s.finishPlan(plan, trigger, status, truncateRunes(message, 480), claimed)
	}
}

// runForTargets 遍历「已配置签到页」的目标站点，并发执行 fn（站点级锁 + 全局并发上限）。
//
// 参数/返回：siteCodes 为空表示全部已配置签到页的站点；fn 在独立 goroutine 里跑；
// 返回实际启动的站点数。未配置签到页的站点直接跳过（不再探测，也就没有可做的事）。
// 失败场景：读取站点列表失败时返回 0。
// 副作用：由 fn 决定。
func (s *Service) runForTargets(siteCodes []string, fn func(ctx context.Context, target siteTarget, base string)) int {
	if s == nil || s.stateRepo == nil {
		return 0
	}
	wanted := make(map[string]struct{}, len(siteCodes))
	for _, code := range siteCodes {
		if trimmed := strings.TrimSpace(code); trimmed != "" {
			wanted[strings.ToLower(trimmed)] = struct{}{}
		}
	}
	targets, err := s.credentialTargets()
	if err != nil {
		logx.Warnf(logModule, "读取站点列表失败 err=%v", err)
		return 0
	}
	started := 0
	for _, target := range targets {
		if len(wanted) > 0 {
			if _, ok := wanted[strings.ToLower(target.SiteCode)]; !ok {
				if _, ok := wanted[strings.ToLower(target.Nickname)]; !ok {
					continue
				}
			}
		}
		if strings.TrimSpace(target.Cookie) == "" {
			continue
		}
		// 没配置签到页的站点没有签到动作可执行，直接跳过（避免把「未配置」算成一次失败）。
		if _, ok := signinSpecFor(target.SiteCode); !ok {
			continue
		}
		key := strings.ToLower(target.SiteCode)
		// 与任务执行共用站点锁：签到、领取同时打同一个站既没必要也容易被风控。
		if !s.acquire(key) {
			continue
		}
		base := normalizeBaseURL(target.BaseURL)
		go func(target siteTarget, base string) {
			s.acquireSlot()
			defer func() {
				if recovered := recover(); recovered != nil {
					logx.Warnf(logModule, "签到任务 panic site=%s err=%v", target.Nickname, recovered)
				}
				s.releaseSlot()
				s.release(strings.ToLower(target.SiteCode))
			}()
			ctx, cancel := context.WithTimeout(context.Background(), taskRunTimeout)
			defer cancel()
			fn(ctx, target, base)
		}(target, base)
		started++
	}
	return started
}

// SigninNow 立即对指定站点执行一次签到（异步，不要求已建计划）。
//
// 参数/返回：siteCodes 为空表示全部已配置签到页的站点；返回实际启动的站点数。
// 失败场景：无（结论写进站点状态与该站的签到计划）。
// 副作用：访问站点、写 site_task_states，并在存在签到计划时追加一条执行日志。
func (s *Service) SigninNow(siteCodes []string) int {
	return s.runForTargets(siteCodes, func(ctx context.Context, target siteTarget, base string) {
		status, message := s.signinOnce(ctx, target, base)
		// 已建签到计划时把这次手动执行的结论也写进计划（trigger=manual 不改排期）。
		if s.configRepo != nil {
			if plan, err := s.configRepo.Get(target.SiteCode, builtinSigninTaskID); err == nil && plan.ID > 0 {
				claimed := 0
				if status == "success" {
					claimed = 1
				}
				s.finishPlan(plan, "manual", status, truncateRunes(message, 480), claimed)
			}
		}
		logx.Infof(logModule, "手动签到完成 site=%s status=%s msg=%s", target.Nickname, status, message)
	})
}
