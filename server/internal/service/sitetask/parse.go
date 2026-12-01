package sitetask

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	xhtml "golang.org/x/net/html"
)

// 本文件实现站点任务页（默认 /task.php，部分站是 /tasks.php）的解析与领取动作识别。
//
// 为什么要写成「通用结构识别」而不是按站点写死：
// NT 系站点的任务页没有统一模板 —— 有的把任务放在 <table> 里每行一个，
// 有的用 <div class="task-item">，领取按钮有的是 <form> 提交（带 CSRF/action 隐藏域），
// 有的是 <a href="task.php?action=claim&id=5">领取</a>，还有的写在 onclick 的 JS 里。
// 这里按「行/块 → 其中的表单/链接 → 按钮文案」三层识别：
//  1. 只有文案是「领取/接受/申请」这一类动作的控件才会被当成领取按钮，避免误点「放弃/取消」；
//  2. 表单提交时把隐藏域原样带回去（CSRF、action、id 都在里面），站点改字段也不用改代码；
//  3. 识别不出状态但确实有领取按钮的，按「可领取」处理（按钮文案本身就是用户的意图）。

// Task 是任务页里的一条任务快照。
type Task struct {
	// ID 是站点侧任务标识（表单隐藏域或链接里的 id/taskid），识别不到时为空。
	ID string `json:"id"`
	// Name 是任务名（优先取任务链接文案，取不到时退回首个单元格文本）。
	Name string `json:"name"`
	// Status 为归一化状态：claimable 可领取 / claimed 已领取 / running 进行中 / unknown 未识别。
	Status string `json:"status"`
	// StatusText 是页面上原始的状态文案，便于用户对照。
	StatusText string `json:"status_text"`
	Reward     string `json:"reward"`
	Progress   string `json:"progress"`
	// ClaimKind 说明该任务用哪种方式领取：form / link / none（仅展示，便于排查）。
	ClaimKind string `json:"claim_kind"`
	// ClaimedAt 是本应用最近一次成功领取的时间（"2006-01-02 15:04:05"），未成功领取为空。
	ClaimedAt string `json:"claimed_at"`
	// Message 记录最近一次领取的结果说明（失败原因 / 站点返回的提示）。
	Message string `json:"message"`
	// ButtonID 是「按钮型领取」控件上的任务标识（data-id），供站点适配层拼请求用。
	ButtonID string `json:"button_id,omitempty"`

	// Columns 是任务所在页面表格的表头列名，按站点原样保留
	// （例如 名称/指标/开始时间/结束时间/目标用户/完成奖励星焱/失败扣除星焱/认领人数/描述）。
	// 前端据此渲染任务列表的列，站点加列/改列名都不用改代码。
	Columns []string `json:"columns,omitempty"`
	// Fields 是各列对应的值，key 为 Columns 里的列名。
	Fields map[string]string `json:"fields,omitempty"`

	// plan 是执行领取所需的动作（不对外序列化）。
	plan *claimPlan
}

// claimPlan 描述一次领取动作：POST 表单或 GET 链接。
type claimPlan struct {
	method string
	url    string
	form   url.Values
	label  string
	// headers 是站点适配层要求的额外请求头（例如 ajax 接口要 X-Requested-With）。
	headers map[string]string
}

// claimProtocol 是「按钮型领取」站点在页面脚本里声明的领取接口。
//
// 为什么从脚本里认而不是逐站写死：NexusPHP 的「任务中心」插件用的是同一份前端代码，
// 页面里必然出现
//
//	jQuery.post('ajax.php', {action: "claimTask", params: {exam_id: id}}, cb, 'json')
//
// 只要认出这三个要素（接口地址 / action / id 字段名），按钮型领取就能通用地拼出来，
// 站点换皮、换域名都不用改代码。认不出来时再退回站点适配层（sites.go）。
type claimProtocol struct {
	// endpoint 是接口绝对地址（已按任务页地址补全）。
	endpoint string
	// action 是接口动作名（task center 插件固定 claimTask）。
	action string
	// idField 是任务 id 在 params 里的字段名（task center 插件固定 exam_id）。
	idField string
	// csrfToken 是任务页里的 CSRF token（新版 NexusPHP 的 ajax.php 会校验，见 extractCSRFToken）。
	csrfToken string
}

var (
	protocolClaimActionRe = regexp.MustCompile(`action\s*:\s*["']claimTask["']`)
	protocolParamIDRe     = regexp.MustCompile(`params\s*:\s*\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*:\s*id`)
	protocolEndpointRe    = regexp.MustCompile(`(?:\$|jQuery)\.post\(\s*["']([^"']+\.php)["']`)
	// csrfAssignRe 是脚本里的 token 赋值（`params.csrf_token = 'xxx'` / `csrf_token: 'xxx'`），
	// 要求值≥8 位并带引号 —— 页面 URL 里那种 `csrf_token=xxx&csrf_token=yyy` 不会被误取。
	csrfAssignRe = regexp.MustCompile(`csrf_token["']?\s*[=:]\s*["']([A-Za-z0-9_\-]{8,})["']`)
)

// detectClaimProtocol 从任务页脚本里识别按钮型领取接口（识别不到返回 nil）。
func detectClaimProtocol(page, pageURL, csrfToken string) *claimProtocol {
	if !protocolClaimActionRe.MatchString(page) {
		return nil
	}
	paramMatch := protocolParamIDRe.FindStringSubmatch(page)
	if len(paramMatch) != 2 {
		return nil
	}
	endpointMatch := protocolEndpointRe.FindStringSubmatch(page)
	if len(endpointMatch) != 2 {
		return nil
	}
	base, _ := url.Parse(pageURL)
	endpoint := resolveURL(base, endpointMatch[1])
	if endpoint == "" {
		return nil
	}
	return &claimProtocol{endpoint: endpoint, action: "claimTask", idField: paramMatch[1], csrfToken: csrfToken}
}

// extractCSRFToken 从任务页里取 CSRF token（取不到返回空串）。
//
// 为什么需要：新版 NexusPHP 给 ajax.php 加了 CSRF 校验，POST 不带 csrf_token 会被
// 安全层直接拦下（HTTP 403「出于安全原因，本次请求已被拦截」，梓喵即如此）。
// 页面上同一份 token 有三种写法，按可靠性依次取：
// <meta name="csrf-token" content="…"> → <input name="csrf_token" value="…"> → 脚本赋值。
func extractCSRFToken(root *xhtml.Node, page string) string {
	var metaToken, inputToken string
	walkHTML(root, func(node *xhtml.Node) {
		if node.Type != xhtml.ElementNode {
			return
		}
		switch node.Data {
		case "meta":
			if metaToken == "" && strings.EqualFold(strings.TrimSpace(attrValue(node, "name")), "csrf-token") {
				metaToken = strings.TrimSpace(attrValue(node, "content"))
			}
		case "input":
			if inputToken == "" && strings.EqualFold(strings.TrimSpace(attrValue(node, "name")), "csrf_token") {
				inputToken = strings.TrimSpace(attrValue(node, "value"))
			}
		}
	})
	if metaToken != "" {
		return metaToken
	}
	if inputToken != "" {
		return inputToken
	}
	if matched := csrfAssignRe.FindStringSubmatch(page); len(matched) == 2 {
		return matched[1]
	}
	return ""
}

// buildPlan 用识别到的协议为某个任务拼出领取请求（协议或 id 缺失时返回 nil）。
func (p *claimProtocol) buildPlan(id string) *claimPlan {
	if p == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	form := url.Values{}
	form.Set("action", p.action)
	// url.Values.Encode 会把方括号转义成 params%5Bexam_id%5D，与浏览器/jQuery 提交一致。
	form.Set("params["+p.idField+"]", id)
	// 新版 NexusPHP（梓喵等）的 ajax.php 会校验 CSRF：不带 token 直接 403 拦在安全层，
	// 页面脚本里就是把 csrf_token 和 action 一起提交的。
	if p.csrfToken != "" {
		form.Set("csrf_token", p.csrfToken)
	}
	return &claimPlan{
		method: "POST",
		url:    p.endpoint,
		form:   form,
		label:  p.action,
		headers: map[string]string{
			"X-Requested-With": "XMLHttpRequest",
			"Accept":           "application/json, text/javascript, */*; q=0.01",
		},
	}
}

// 任务状态关键字。
//
// ⚠️ 判定顺序必须是「已领取 → 可领取 → 进行中」：
// 「已领取」里含「领取」二字，先判可领取会把它误判成还能再领。
var (
	claimedKeywords = []string{
		"已领取", "已領取", "领取完毕", "已领完", "已领取奖励", "已完成", "已完成任务",
		"已认领", "已認領", "已经认领", "已结束", "已过期", "已失效", "不可领取", "不能领取",
		"已达标", "已发放", "已兑换",
	}
	claimableKeywords = []string{
		"可领取", "可領取", "未领取", "待领取", "立即领取", "点击领取", "去领取",
		"领取奖励", "领取任务", "可领取奖励", "已完成可领取",
	}
	runningKeywords = []string{
		"进行中", "正在进行", "未完成", "待完成", "任务进行", "进行中任务",
	}
)

// claimLabelKeywords 是「这确实是一个领取按钮」的文案关键字（大小写不敏感）。
var claimLabelKeywords = []string{
	"领取", "領取", "接受任务", "接受", "申请任务", "立即申请", "申请", "claim", "apply", "take", "accept",
}

// claimActionRe 匹配链接/onclick 里的领取动作（覆盖 NexusPHP 常见的 action=claim / do=claim 写法）。
var (
	claimActionRe = regexp.MustCompile(`(?i)(action=(claim|take|apply|accept)|do=claim|op=claim|/claim\b|claimreward)`)
	onclickURLRe  = regexp.MustCompile(`(?i)['"]([^'"]*(?:task|claim|take|apply)[^'"]*)['"]`)
	taskIDRe      = regexp.MustCompile(`(?i)[?&](?:id|taskid|task_id)=([0-9]+)`)
	rewardRe      = regexp.MustCompile(`([+＋]?\d[\d,]*(?:\.\d+)?\s*(?:[KMGTPE]i?B|魔力值|魔力|积分|茉莉|金币|影币|邀请|上传量|天|小时))`)
	progressRe    = regexp.MustCompile(`(\d+\s*/\s*\d+|\d+(?:\.\d+)?\s*%)`)
	spaceRe       = regexp.MustCompile(`\s+`)
)

// parseTaskPage 解析任务页 HTML，返回识别到的任务列表。
// 参数/返回：page 为原始 HTML，pageURL 为页面地址（用于把相对链接/表单 action 补成绝对地址）。
// 失败场景：HTML 解析失败返回错误；解析成功但没有任务条目时返回空切片（由调用方提示结构变更）。
// 副作用：无。
func parseTaskPage(page, pageURL string) ([]Task, error) {
	root, err := xhtml.Parse(strings.NewReader(page))
	if err != nil {
		return nil, fmt.Errorf("任务页解析失败: %w", err)
	}
	// 新版 NexusPHP 的 ajax 接口会校验 CSRF，先把任务页里的 token 取出来，
	// 之后每种领取方式（脚本协议 / 表单）都带上它，缺了会被站点安全层 403 挡掉。
	csrfToken := extractCSRFToken(root, page)
	// 按钮型领取的站点会在页面脚本里写清接口，先认出来，后面每个任务直接带上请求。
	protocol := detectClaimProtocol(page, pageURL, csrfToken)

	var containers []*xhtml.Node
	walkHTML(root, func(node *xhtml.Node) {
		if node.Type != xhtml.ElementNode {
			return
		}
		switch node.Data {
		case "tr":
			containers = append(containers, node)
		default:
			// 非表格皮肤的兜底：class 里带 task 的块级元素。
			if className(node).Matches("task") || attrValue(node, "data-task-id") != "" {
				containers = append(containers, node)
			}
		}
	})

	tasks := make([]Task, 0, 8)
	seen := make(map[string]struct{}, 8)
	for _, node := range containers {
		task, ok := analyzeTaskNode(node, pageURL, protocol, csrfToken)
		if !ok {
			continue
		}
		key := task.ID
		if key == "" {
			key = "name:" + task.Name
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

// analyzeTaskNode 判断一个行/块是不是任务条目，并抽出名称、状态、奖励与领取动作。
// 参数/返回：node 为候选容器，pageURL 为页面地址；返回任务与是否命中。
// 失败场景：无（不命中返回 false）。
// 副作用：无。
func analyzeTaskNode(node *xhtml.Node, pageURL string, protocol *claimProtocol, csrfToken string) (Task, bool) {
	// 表头行（全是 th、或文案本身就是列名）直接跳过。
	if node.Data == "tr" {
		allHeader := true
		walkHTML(node, func(child *xhtml.Node) {
			if child.Type == xhtml.ElementNode && child.Data == "td" {
				allHeader = false
			}
		})
		if allHeader {
			return Task{}, false
		}
		if className(node).Matches("colhead", "head", "thead") {
			return Task{}, false
		}
		// 表头行还有一种常见写法：普通 <tr> 里全是 <td class="colhead">名称</td>…
		// 这类行现在能读出列名，不显式跳过就会被当成一条名字叫「名称」的任务。
		if isHeaderRow(node) {
			return Task{}, false
		}
		// 整页排版用的壳行（td 里再套一张任务表）：不跳过的话，
		// 这一行会把「页面顶部的当前任务说明 + 整张表的第一条任务」混成一条。
		if isLayoutRow(node) {
			return Task{}, false
		}
	}

	rowText := normalizeText(textOf(node))
	if rowText == "" {
		return Task{}, false
	}
	if looksLikeHeaderRow(rowText) {
		return Task{}, false
	}

	forms, links, buttons := collectControls(node)
	// 非表格皮肤的兜底容器（class 带 task 的 div/li）可能只是一层「任务列表」外壳，
	// 里面套着多个任务：这种外壳不能整体当成一条任务，否则任务名/状态都会被第一条带偏。
	// 判定口径：容器里出现多个领取动作，就说明它是外壳，跳过（真正的条目在自己的节点上）。
	if node.Data != "tr" && countClaimControls(forms, links, buttons) > 1 {
		return Task{}, false
	}
	// 包着整张任务表的 div（class 里常带 task，例如 baozi-task-table-scroll）同样是外壳：
	// 认了它会抢先把表里第一条任务的 id 占掉（去重按 id），真正的行反而被丢掉，
	// 名字还会被页面上的导航链接（「首 页」之类）带偏。
	if node.Data != "tr" && containsDescendantRow(node) {
		return Task{}, false
	}
	plan := buildClaimPlan(forms, links, pageURL, csrfToken)
	button := pickClaimButton(buttons)

	taskID := ""
	hasTaskLink := false
	if plan != nil {
		taskID = taskIDFromPlan(plan)
	}
	if taskID == "" && button != nil {
		// 按钮型领取（无 form、无链接）的任务标识只存在于 data-id 上。
		taskID = button.id
	}
	if taskID == "" {
		// 已领取/进行中的任务，领取按钮变成了「正在进行」「放弃任务」，pickClaimButton 认不出来，
		// 但 data-id 还在 —— 带上它才能让任务级计划按 id 对上号。
		taskID = firstDataID(node)
	}
	if taskID == "" {
		for _, link := range links {
			href := strings.ToLower(link.href)
			if !strings.Contains(href, "task") {
				continue
			}
			if matched := taskIDRe.FindStringSubmatch(link.href); len(matched) == 2 {
				taskID = matched[1]
				hasTaskLink = true
				break
			}
		}
	}

	// 列名/列值（站点原表头）也要参与「这行是不是任务」的判断，先取出来。
	columns, fields := rowColumns(node)

	// 既没有领取动作、也没有任务链接、也没有领取按钮的「行」基本是普通表格行（站点统计、页头用户栏、说明文字等）。
	// 判据：必须确实是任务表格的数据行（能读到任务表头列），或者行文本明显是任务条目。
	// 否则站点把「名称：… 时间：… 指标1：…」这种说明块放在一行里时，会被当成一条空任务挂进列表。
	if plan == nil && button == nil && !hasTaskLink && len(columns) == 0 && !looksLikeTaskRow(rowText) {
		return Task{}, false
	}

	name := pickTaskName(node, links)
	if name == "" {
		return Task{}, false
	}
	// 没有领取动作的行如果名字/整行文本本身就是一段说明（以「名称：」开头），一定不是任务。
	// 典型是站点在有进行中任务时，页面顶部渲染的那块「名称：… 时间：… 指标1：…」进度框：
	// 它是当前任务的镜像，混进列表就会多出一条同名、无 id 的「未识别」任务。
	if plan == nil && button == nil && (looksLikeTaskDescriptionName(name) || looksLikeTaskDescriptionName(rowText)) {
		return Task{}, false
	}

	status, statusText := detectButtonStatus(button)
	if status == "" {
		status, statusText = detectStatus(rowText)
	}
	if status == "" {
		// 已认领/进行中的任务，按钮文案（「正在进行」「已领取」）在 value 属性上，
		// textOf 取不到，只能从控件再捞一次。
		status, statusText = detectControlsStatus(buttons)
	}
	if plan != nil && status == "" {
		status = "claimable"
		statusText = ""
	}
	if status == "" {
		status = "unknown"
	}
	statusText = firstNonEmptyText(statusText, statusLabel(status))

	task := Task{
		ID:         taskID,
		Name:       name,
		Status:     status,
		StatusText: statusText,
		// 奖励/进度优先按表头取列值：正则容易把描述里的数字当成奖励，
		// 而任务表本身就有「完成奖励 / 失败扣除 / 认领人数」这些列。
		Reward:    firstNonEmptyText(cellTextByHeader(node, "奖励", "报酬", "奖品", "收益"), firstMatch(rewardRe, rowText)),
		Progress:  firstNonEmptyText(cellTextByHeader(node, "进度", "完成情况", "认领人数"), firstMatch(progressRe, rowText)),
		ClaimKind: "none",
		plan:      plan,
		Columns:   columns,
		Fields:    fields,
	}
	if plan != nil {
		task.ClaimKind = plan.method
		if strings.EqualFold(plan.method, "GET") {
			task.ClaimKind = "link"
		} else {
			task.ClaimKind = "form"
		}
	} else if button != nil {
		// 按钮型领取：页面脚本声明的接口能认出来就直接带上请求（见 detectClaimProtocol）。
		task.ClaimKind = "button"
		if protocolPlan := protocol.buildPlan(firstNonEmptyText(button.id, taskID)); protocolPlan != nil {
			task.plan = protocolPlan
			task.ClaimKind = "ajax"
		}
	}
	if button != nil && button.id != "" {
		task.ButtonID = button.id
	}
	return task, true
}

// firstDataID 取行内任意元素上的 data-id（任务中心插件用它标识任务）。
func firstDataID(node *xhtml.Node) string {
	id := ""
	walkHTML(node, func(child *xhtml.Node) {
		if id != "" || child.Type != xhtml.ElementNode {
			return
		}
		id = strings.TrimSpace(attrValue(child, "data-id"))
	})
	return id
}

// containsDescendantRow 判断容器里是否套着表格行（即它是一张表的壳，而不是一条任务）。
func containsDescendantRow(node *xhtml.Node) bool {
	found := false
	walkHTML(node, func(child *xhtml.Node) {
		if found || child == node || child.Type != xhtml.ElementNode || child.Data != "tr" {
			return
		}
		found = true
	})
	return found
}

// looksLikeTaskDescriptionName 判断「任务名」其实是一段任务说明。
//
// 有的站把任务说明整段塞在一个单元格里（「名称：测试任务 时间：… 指标1：…」），
// 这种行没有领取按钮，如果被当成任务，列表里就会多出一条名字很长的空任务。
func looksLikeTaskDescriptionName(name string) bool {
	if strings.Contains(name, "名称：") || strings.Contains(name, "名称:") {
		return true
	}
	return strings.Contains(name, "指标1") && strings.Contains(name, "时间")
}

// rowColumns 读取任务行所在表格的「列名 → 列值」。
//
// 为什么要带回去：任务页表格本身就是最好的展示口径（星陨阁这类站点的列是
// 名称/指标/开始时间/结束时间/目标用户/完成奖励星焱/失败扣除星焱/认领人数/描述）。
// 与其在前端猜列，不如按站点自己的表头原样展示，站点改列也不用改代码。
// 参数/返回：row 为任务行；返回列名列表（页面顺序）与列值映射，识别不出版头时返回 nil。
// 失败场景：无。
// 副作用：无。
func rowColumns(row *xhtml.Node) ([]string, map[string]string) {
	headers := tableHeaders(row)
	if len(headers) == 0 || !looksLikeTaskHeader(headers) {
		return nil, nil
	}
	cells := directCells(row)
	if len(cells) == 0 {
		return nil, nil
	}
	// 「暂无任务」这类占位行只有一个 colspan 单元格（内容通常是 Nothing / 无数据），不是任务。
	if len(cells)*2 < len(headers) {
		return nil, nil
	}
	columns := make([]string, 0, len(headers))
	fields := make(map[string]string, len(headers))
	for index, header := range headers {
		name := normalizeText(header)
		if name == "" {
			continue
		}
		// 「操作/领取」列放的是按钮，没有可展示的文本，跳过。
		if isClaimLabel(name) {
			continue
		}
		// 重名列（极少见）只保留第一列，避免前端渲染重复 key。
		if _, exists := fields[name]; exists {
			continue
		}
		value := ""
		if index < len(cells) {
			value = normalizeText(textOf(cells[index]))
		}
		columns = append(columns, name)
		// 描述列可能很长，截断保存，前端用 tooltip 展示全文。
		fields[name] = truncateRunes(value, 300)
	}
	if len(columns) == 0 {
		return nil, nil
	}
	return columns, fields
}

// detectButtonStatus 用领取按钮的文案/禁用态判定状态（比整行关键字更准）。//
// 星陨阁这类站点的按钮就是状态本身：可领取是 `<input class="claim" value="领取">`，
// 已认领是 `<input value="已经认领" disabled>`；整行文本里还有任务描述，
// 靠整行关键字容易把描述里的字当成状态。
func detectButtonStatus(button *buttonControl) (string, string) {
	if button == nil {
		return "", ""
	}
	text := strings.TrimSpace(button.text)
	if hasAnyKeyword(text, claimedKeywords) {
		return "claimed", text
	}
	if button.disabled {
		// 文案没命中已领取关键字，但按钮被禁用 ⇒ 站点认为这轮不能再领。
		return "claimed", firstNonEmptyText(text, "已认领")
	}
	if isClaimLabel(text) {
		return "claimable", text
	}
	return "", ""
}

// detectControlsStatus 用行内按钮文案兜底判状态（见 analyzeTaskNode 里的调用说明）。
func detectControlsStatus(buttons []buttonControl) (string, string) {
	for _, want := range []struct {
		status   string
		keywords []string
	}{
		{"claimed", claimedKeywords},
		{"running", runningKeywords},
	} {
		for _, button := range buttons {
			if hit := firstKeyword(button.text, want.keywords); hit != "" {
				return want.status, button.text
			}
		}
	}
	return "", ""
}

// buildClaimPlan 从行内的表单/链接里挑出一个「领取」动作。
// 参数/返回：forms/links 为行内控件，pageURL 用于补全相对地址，
// csrfToken 为任务页的 CSRF token（表单自身没带时补上）；返回动作或 nil。
// 失败场景：无。
// 副作用：无。
func buildClaimPlan(forms []formControl, links []linkControl, pageURL, csrfToken string) *claimPlan {
	base, _ := url.Parse(pageURL)

	for _, form := range forms {
		action := form.action
		if action == "" {
			action = pageURL
		}
		target := resolveURL(base, action)
		method := strings.ToUpper(firstNonEmptyText(form.method, "POST"))
		values := url.Values{}
		for _, field := range form.fields {
			if strings.TrimSpace(field.name) == "" {
				continue
			}
			values.Add(field.name, field.value)
		}
		// 表单自己没带 token 时用页面级的补上（有些皮肤把 token 放在 <head> 的 meta 里）。
		if csrfToken != "" && values.Get("csrf_token") == "" {
			values.Set("csrf_token", csrfToken)
		}
		if form.button != nil {
			if strings.TrimSpace(form.button.name) != "" {
				values.Add(form.button.name, form.button.value)
			}
			if isClaimLabel(form.button.label) {
				return &claimPlan{method: method, url: target, form: values, label: form.button.label}
			}
			// 按钮文案不含「领取」（例如「提交」），但表单隐藏域里 action=claim 也算数。
			if isClaimActionValue(values.Get("action")) || claimActionRe.MatchString(form.action) {
				return &claimPlan{method: method, url: target, form: values, label: form.button.label}
			}
			continue
		}
		if isClaimActionValue(values.Get("action")) || claimActionRe.MatchString(form.action) {
			return &claimPlan{method: method, url: target, form: values, label: values.Get("action")}
		}
	}

	for _, link := range links {
		if strings.TrimSpace(link.href) == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(link.href)), "javascript:") {
			// javascript: 链接先按 onclick 里的 URL 再兜一次（见 collectControls）。
			continue
		}
		if isClaimLabel(link.text) || claimActionRe.MatchString(link.href) {
			return &claimPlan{method: "GET", url: resolveURL(base, link.href), label: link.text}
		}
	}
	return nil
}

// taskIDFromPlan 从领取动作里取任务标识（表单隐藏域优先，其次链接 query）。
func taskIDFromPlan(plan *claimPlan) string {
	if plan == nil {
		return ""
	}
	if plan.form != nil {
		for _, key := range []string{"id", "taskid", "task_id"} {
			if value := strings.TrimSpace(plan.form.Get(key)); value != "" {
				return value
			}
		}
	}
	if matched := taskIDRe.FindStringSubmatch(plan.url); len(matched) == 2 {
		return matched[1]
	}
	return ""
}

// countClaimControls 统计容器里像「领取动作」的控件数量（用于识别列表外壳）。
func countClaimControls(forms []formControl, links []linkControl, buttons []buttonControl) int {
	count := 0
	for _, form := range forms {
		if form.button == nil {
			count++
			continue
		}
		if isClaimLabel(form.button.label) || claimActionRe.MatchString(form.action) {
			count++
		}
	}
	for _, link := range links {
		if isClaimLabel(link.text) || claimActionRe.MatchString(link.href) {
			count++
		}
	}
	for _, button := range buttons {
		if isClaimLabel(button.text) || hasAnyKeyword(button.text, claimedKeywords) {
			count++
		}
	}
	return count
}

// formField 是表单里的一个字段（label 仅提交按钮用，取按钮文案/alt）。
type formField struct {
	name  string
	value string
	label string
}

// formControl 是行内识别到的一个表单。
type formControl struct {
	action string
	method string
	fields []formField
	button *formField
}

// linkControl 是行内识别到的一个链接。
type linkControl struct {
	href string
	text string
}

// buttonControl 是行内识别到的独立按钮（不在 <form> 里）。
//
// 为什么要单独收：有的站点（如星陨阁）领取按钮是
// `<input type="button" class="claim" data-id="7" value="领取">`，
// 点击后由页面 JS 发 ajax.php 请求 —— 既没有 form 也没有链接，
// 只能先记住「按钮文案 + data-id」，再由站点适配层拼出真正的请求。
type buttonControl struct {
	// id 是 data-id / data-task-id / data-taskid 里的任务标识。
	id string
	// text 是按钮文案（input 取 value，button 取文本）。
	text string
	// disabled 表示按钮已禁用（站点用它表示「已经认领」）。
	disabled bool
	// class 是按钮的 class 属性（很多站点写 class="claim"）。
	class string
	// hint 是 data-action / data-url / onclick 里能看出的请求线索（可能为空）。
	hint string
}

// collectControls 收集容器内的表单、链接与独立按钮。
func collectControls(node *xhtml.Node) ([]formControl, []linkControl, []buttonControl) {
	forms := make([]formControl, 0, 2)
	links := make([]linkControl, 0, 6)
	buttons := make([]buttonControl, 0, 2)

	var walk func(current *xhtml.Node)
	walk = func(current *xhtml.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != xhtml.ElementNode {
				walk(child)
				continue
			}
			switch child.Data {
			case "form":
				forms = append(forms, readForm(child))
				continue
			case "a":
				text := strings.TrimSpace(textOf(child))
				href := strings.TrimSpace(attrValue(child, "href"))
				if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") {
					if matched := onclickURLRe.FindStringSubmatch(attrValue(child, "onclick")); len(matched) == 2 {
						href = matched[1]
					}
				}
				if href != "" {
					links = append(links, linkControl{href: href, text: text})
				}
			case "input":
				// 表单里的提交按钮由 readForm 处理，这里只收「裸」按钮（无 form 包裹）。
				kind := strings.ToLower(strings.TrimSpace(attrValue(child, "type")))
				if kind != "button" && kind != "submit" {
					break
				}
				if nearestAncestor(child, "form") != nil {
					break
				}
				label := firstNonEmptyText(attrValue(child, "value"), strings.TrimSpace(textOf(child)))
				_, disabled := attrMap(child)["disabled"]
				buttons = append(buttons, buttonControl{
					id:       buttonTaskID(child),
					text:     label,
					disabled: disabled,
					class:    strings.ToLower(attrValue(child, "class")),
					hint:     firstNonEmptyText(attrValue(child, "data-action"), attrValue(child, "data-url")),
				})
			case "button":
				if nearestAncestor(child, "form") != nil {
					break
				}
				kind := strings.ToLower(strings.TrimSpace(attrValue(child, "type")))
				if kind != "" && kind != "button" && kind != "submit" {
					break
				}
				_, disabled := attrMap(child)["disabled"]
				buttons = append(buttons, buttonControl{
					id:       buttonTaskID(child),
					text:     firstNonEmptyText(strings.TrimSpace(textOf(child)), attrValue(child, "value")),
					disabled: disabled,
					class:    strings.ToLower(attrValue(child, "class")),
					hint:     firstNonEmptyText(attrValue(child, "data-action"), attrValue(child, "data-url")),
				})
			}
			walk(child)
		}
	}
	walk(node)
	return forms, links, buttons
}

// buttonTaskID 取按钮上携带的任务标识（data-id / data-task-id / data-taskid）。
func buttonTaskID(node *xhtml.Node) string {
	for _, key := range []string{"data-id", "data-task-id", "data-taskid", "data-exam-id"} {
		if value := strings.TrimSpace(attrValue(node, key)); value != "" {
			return value
		}
	}
	return ""
}

// pickClaimButton 从按钮里挑出「领取」那一个（文案含领取类关键字，或 class 带 claim）。
func pickClaimButton(buttons []buttonControl) *buttonControl {
	for index := range buttons {
		button := &buttons[index]
		if isClaimLabel(button.text) || hasAnyKeyword(button.text, claimedKeywords) {
			return button
		}
	}
	// 文案不是领取类（例如「接受」「申请」已被 isClaimLabel 覆盖），
	// 再按 class/data-hint 兜一次：有些站点按钮写成 class="claim" value="立即参与"。
	for index := range buttons {
		button := &buttons[index]
		if strings.Contains(button.class, "claim") || strings.Contains(strings.ToLower(button.hint), "claim") {
			return button
		}
	}
	return nil
}

// readForm 读取表单的 action/method、字段与提交按钮。
func readForm(node *xhtml.Node) formControl {
	form := formControl{
		action: strings.TrimSpace(attrValue(node, "action")),
		method: strings.TrimSpace(attrValue(node, "method")),
		fields: make([]formField, 0, 4),
	}
	walkHTML(node, func(child *xhtml.Node) {
		if child.Type != xhtml.ElementNode {
			return
		}
		switch child.Data {
		case "input":
			name := strings.TrimSpace(attrValue(child, "name"))
			kind := strings.ToLower(attrValue(child, "type"))
			value := attrValue(child, "value")
			if name == "" {
				return
			}
			switch kind {
			case "submit", "button", "image":
				if form.button == nil {
					label := firstNonEmptyText(value, attrValue(child, "alt"))
					form.button = &formField{name: name, value: value, label: label}
				}
			case "checkbox", "radio":
				if _, checked := attrMap(child)["checked"]; !checked {
					return
				}
				form.fields = append(form.fields, formField{name: name, value: value})
			case "file", "reset":
				return
			default:
				form.fields = append(form.fields, formField{name: name, value: value})
			}
		case "button":
			if form.button == nil {
				kind := strings.ToLower(attrValue(child, "type"))
				if kind == "" || kind == "submit" {
					form.button = &formField{
						name:  strings.TrimSpace(attrValue(child, "name")),
						value: attrValue(child, "value"),
						label: firstNonEmptyText(strings.TrimSpace(textOf(child)), attrValue(child, "value")),
					}
				}
			}
		}
	})
	return form
}

// pickTaskName 取任务名：优先第一个「像名字」的单元格，其次非领取类链接文案。
//
// 为什么不再优先链接：不少站点在行内挂了详情/说明弹窗链接，文案是整段任务说明
// （例如「名称：发种发种 时间：… 指标1：…」），先取链接会把名字抓成一大段描述；
// 而任务名几乎总在第一个单元格里（<strong>/<a> 包着）。
func pickTaskName(node *xhtml.Node, links []linkControl) string {
	for _, cell := range directCells(node) {
		text := normalizeText(textOf(cell))
		if isUsableTaskName(text) {
			return truncateRunes(text, 80)
		}
	}
	for _, link := range links {
		text := normalizeText(link.text)
		if !isUsableTaskName(text) || claimActionRe.MatchString(link.href) {
			continue
		}
		return truncateRunes(text, 80)
	}
	return ""
}

// isUsableTaskName 判断文本能不能当任务名（排除空、纯符号、纯数字的序号/勾选列）。
func isUsableTaskName(text string) bool {
	if text == "" || isClaimLabel(text) {
		return false
	}
	hasLetter := false
	for _, char := range text {
		if unicode.IsLetter(char) {
			hasLetter = true
			break
		}
	}
	return hasLetter
}

// isLayoutRow 判断这一行是不是「整页排版」用的壳行。
//
// 判据：所在表格不是任务表（表头里看不到任务/奖励/状态/领取这类列名），
// 而这一行的单元格里又套着表格 —— 典型的 `<table><tr><td>…<table>任务列表</table>…</td></tr></table>`。
// 任务表本身的行不会嵌套表格，所以不会误杀。
func isLayoutRow(row *xhtml.Node) bool {
	if looksLikeTaskHeader(tableHeaders(row)) {
		return false
	}
	found := false
	walkHTML(row, func(node *xhtml.Node) {
		if found || node.Type != xhtml.ElementNode || node.Data != "table" {
			return
		}
		if nearestAncestor(node, "tr") == row {
			found = true
		}
	})
	return found
}

// looksLikeTaskHeader 判断表头列名像不像任务表（任一列命中即算）。
func looksLikeTaskHeader(headers []string) bool {
	for _, header := range headers {
		for _, keyword := range []string{"任务", "名称", "奖励", "状态", "领取", "指标", "进度", "操作", "期限"} {
			if strings.Contains(header, keyword) {
				return true
			}
		}
	}
	return false
}

// tableHeaders 返回当前行所属表格的表头列名（无 thead 时退回首个全 td 行）。
func tableHeaders(row *xhtml.Node) []string {
	table := nearestAncestor(row, "table")
	if table == nil {
		return nil
	}
	headerRow := findHeaderRow(table)
	if headerRow == nil {
		return nil
	}
	cells := directCells(headerRow)
	headers := make([]string, 0, len(cells))
	for _, cell := range cells {
		headers = append(headers, normalizeText(textOf(cell)))
	}
	return headers
}

// isHeaderRow 判断这一行是不是它所属表格的表头行（用于把表头行从任务里剔掉）。
func isHeaderRow(row *xhtml.Node) bool {
	table := nearestAncestor(row, "table")
	if table == nil {
		return false
	}
	return findHeaderRow(table) == row
}

// findHeaderRow 找表格的表头行：优先 thead / class 带 colhead 的行，
// 没有时用「整行都是列名」的普通 <tr> 兜底（部分皮肤的表头不带任何标记）。
func findHeaderRow(table *xhtml.Node) *xhtml.Node {
	var headerRow *xhtml.Node
	walkHTML(table, func(node *xhtml.Node) {
		if headerRow != nil || node.Type != xhtml.ElementNode || node.Data != "tr" {
			return
		}
		if nearestAncestor(node, "table") != table {
			return
		}
		if nearestAncestor(node, "thead") != nil || className(node).Matches("colhead") {
			headerRow = node
		}
	})
	if headerRow == nil {
		walkHTML(table, func(node *xhtml.Node) {
			if headerRow != nil || node.Type != xhtml.ElementNode || node.Data != "tr" {
				return
			}
			if nearestAncestor(node, "table") != table {
				return
			}
			if looksLikeColumnNameRow(node) {
				headerRow = node
			}
		})
	}
	return headerRow
}

// columnNameKeywords 是「这一格是列名」的判定词。
var columnNameKeywords = []string{
	"名称", "任务", "时间", "奖励", "扣除", "人数", "目标", "描述", "指标",
	"状态", "进度", "周期", "类型", "操作", "期限", "用户", "积分",
}

// looksLikeColumnNameRow 判断一行是不是表头（整行都是短列名）。
//
// 判据：单元格不少于 2 个、每格都是短文本、且至少两格命中列名关键字。
// 任务数据行不会满足「每格都短 + 两格是列名」，所以兜底不会把数据行当成表头。
func looksLikeColumnNameRow(row *xhtml.Node) bool {
	cells := directCells(row)
	if len(cells) < 2 {
		return false
	}
	hits := 0
	for _, cell := range cells {
		text := normalizeText(textOf(cell))
		if text == "" || len([]rune(text)) > 12 {
			return false
		}
		for _, keyword := range columnNameKeywords {
			if strings.Contains(text, keyword) {
				hits++
				break
			}
		}
	}
	return hits >= 2
}

// cellTextByHeader 按表头关键字取同一列的值（找不到列时返回空串）。
func cellTextByHeader(row *xhtml.Node, keywords ...string) string {
	headers := tableHeaders(row)
	if len(headers) == 0 {
		return ""
	}
	index := -1
	for position, header := range headers {
		for _, keyword := range keywords {
			if strings.Contains(header, keyword) {
				index = position
				break
			}
		}
		if index >= 0 {
			break
		}
	}
	if index < 0 {
		return ""
	}
	cells := directCells(row)
	if index >= len(cells) {
		return ""
	}
	return normalizeText(textOf(cells[index]))
}

// directCells 返回「最近 tr 祖先就是当前节点」的单元格（跳过嵌套表格的单元格）。
func directCells(row *xhtml.Node) []*xhtml.Node {
	cells := make([]*xhtml.Node, 0, 6)
	walkHTML(row, func(node *xhtml.Node) {
		if node.Type != xhtml.ElementNode {
			return
		}
		if node.Data != "td" && node.Data != "th" {
			return
		}
		if nearestAncestor(node, "tr") != row {
			return
		}
		cells = append(cells, node)
	})
	return cells
}

// detectStatus 从整行文本里判定任务状态。
// 参数/返回：rowText 为归一化后的行文本；返回 status 与原文状态片段（可能为空）。
// 失败场景：无（识别不到返回空串）。
// 副作用：无。
func detectStatus(rowText string) (string, string) {
	if hit := firstKeyword(rowText, claimedKeywords); hit != "" {
		return "claimed", hit
	}
	if hit := firstKeyword(rowText, claimableKeywords); hit != "" {
		return "claimable", hit
	}
	if hit := firstKeyword(rowText, runningKeywords); hit != "" {
		return "running", hit
	}
	return "", ""
}

// statusLabel 给前端兜底展示的状态文案。
func statusLabel(status string) string {
	switch status {
	case "claimable":
		return "可领取"
	case "claimed":
		return "已领取"
	case "running":
		return "进行中"
	default:
		return "未识别"
	}
}

// looksLikeHeaderRow 判断整行是不是列名（任务/奖励/状态/操作）。
func looksLikeHeaderRow(rowText string) bool {
	if !strings.Contains(rowText, "任务") {
		return false
	}
	// 列名行里通常同时出现两个以上列名，且没有任何动作文案。
	hits := 0
	for _, word := range []string{"任务名称", "任务名", "奖励", "状态", "操作", "进度", "期限", "说明"} {
		if strings.Contains(rowText, word) {
			hits++
		}
	}
	return hits >= 2 && !hasAnyKeyword(rowText, claimableKeywords) && !hasAnyKeyword(rowText, claimedKeywords)
}

// looksLikeTaskRow 判断行文本是否像任务条目（没有动作控件、也读不出任务表头时用于兜底）。
//
// ⚠️ 词表里刻意不放「进度」：站点页头/页脚的「捐赠进度、上传进度」之类太常见，
// 配上导航里的「[任务]」链接就会把整行用户信息栏误判成任务（13City 实例）。
func looksLikeTaskRow(rowText string) bool {
	if strings.Contains(rowText, "任务") {
		for _, word := range []string{"奖励", "状态", "期限", "完成", "任务名"} {
			if strings.Contains(rowText, word) {
				return true
			}
		}
	}
	return false
}

// isClaimLabel 判断控件文案是不是「领取」类动作。
func isClaimLabel(label string) bool {
	text := strings.ToLower(strings.TrimSpace(label))
	if text == "" {
		return false
	}
	for _, keyword := range claimLabelKeywords {
		if strings.Contains(text, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

// isClaimActionValue 判断表单 action 隐藏域的值是不是领取动作。
func isClaimActionValue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "claim", "take", "apply", "accept", "claimreward", "getreward":
		return true
	default:
		return false
	}
}

// firstKeyword 返回文本里第一个命中的关键字（按给定顺序）。
func firstKeyword(text string, keywords []string) string {
	for _, keyword := range keywords {
		if strings.Contains(text, keyword) {
			return keyword
		}
	}
	return ""
}

// hasAnyKeyword 判断文本是否命中任一关键字。
func hasAnyKeyword(text string, keywords []string) bool {
	return firstKeyword(text, keywords) != ""
}

// firstMatch 返回正则的第一个命中（无命中返回空串）。
func firstMatch(re *regexp.Regexp, text string) string {
	if matched := re.FindStringSubmatch(text); len(matched) >= 2 {
		return strings.TrimSpace(matched[1])
	}
	return ""
}

// resolveURL 把相对地址按页面地址补成绝对地址。
func resolveURL(base *url.URL, ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if base == nil {
		return parsed.String()
	}
	return base.ResolveReference(parsed).String()
}

// isLoginPage 判断响应是不是「登录页 / 无权限页」（Cookie 失效的典型表现，HTTP 仍是 200）。
func isLoginPage(page string) bool {
	lower := strings.ToLower(page)
	if strings.Contains(lower, "takelogin.php") {
		return true
	}
	if strings.Contains(lower, `name="password"`) && (strings.Contains(page, "登录") || strings.Contains(page, "登錄")) {
		return true
	}
	return false
}

// walkHTML 深度优先遍历节点。
func walkHTML(node *xhtml.Node, fn func(*xhtml.Node)) {
	if node == nil {
		return
	}
	fn(node)
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		walkHTML(child, fn)
	}
}

// attrMap 返回节点的属性表。
func attrMap(node *xhtml.Node) map[string]string {
	result := make(map[string]string, len(node.Attr))
	for _, attr := range node.Attr {
		result[strings.ToLower(attr.Key)] = attr.Val
	}
	return result
}

// attrValue 取节点属性值（大小写不敏感）。
func attrValue(node *xhtml.Node, key string) string {
	return attrMap(node)[strings.ToLower(key)]
}

// className 返回 class 属性（按空格切分后的小写集合）。
func className(node *xhtml.Node) classSet {
	return classSet(strings.ToLower(attrValue(node, "class")))
}

// classSet 是 class 属性的简单封装，提供「包含某个词」的判断。
type classSet string

// Matches 判断 class 里是否包含任一关键字。
func (c classSet) Matches(keywords ...string) bool {
	text := string(c)
	if text == "" {
		return false
	}
	for _, keyword := range keywords {
		if strings.Contains(text, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

// textOf 返回节点下所有可见文本（跳过 script/style）。
func textOf(node *xhtml.Node) string {
	var builder strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current.Type == xhtml.ElementNode && (current.Data == "script" || current.Data == "style") {
			return
		}
		if current.Type == xhtml.TextNode {
			builder.WriteString(current.Data)
			builder.WriteString(" ")
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return builder.String()
}

// normalizeText 压缩空白并去掉首尾空格。
func normalizeText(text string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(text, " "))
}

// nearestAncestor 向上找最近的指定标签祖先。
func nearestAncestor(node *xhtml.Node, tag string) *xhtml.Node {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == xhtml.ElementNode && parent.Data == tag {
			return parent
		}
	}
	return nil
}

// truncateRunes 按字符数截断（避免把 UTF-8 字符切坏）。
func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// firstNonEmptyText 返回第一个非空字符串（去空格）。
func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
