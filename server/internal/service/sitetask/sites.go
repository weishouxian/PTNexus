package sitetask

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// 本文件放「站点专属」的任务页差异：通用解析认不出的领取方式在这里翻译成 claimPlan。
//
// 第一层是 parse.go:detectClaimProtocol —— 从页面脚本里认出「按钮 + ajax 接口」的站
//（NexusPHP 任务中心插件的那套 action=claimTask），目前覆盖星陨阁/13City/藏宝阁/HDvideo 等一批站，
// 这部分不需要在这里逐站登记。
//
// 这里只兜「脚本里看不出接口」的站点：给它们注册一个手工适配器，把按钮翻译成具体请求。
// 未注册的站点仍走通用逻辑（表单/链接），按钮型任务会明确报「暂不支持自动领取」。
//
// 另外，页面结构不是「任务表格」的站点（彩虹岛 selfassess.php 是价格卡 + 报名表单），
// 通用解析认不出任务，这类站点在 siteTaskParsers 里注册专属解析器。

// siteTaskParser 把「非表格形态」的任务页解析成任务快照。
type siteTaskParser func(page, pageURL string) ([]Task, error)

// siteTaskParsers 按站点代码注册专属解析器（键统一小写，未注册的走通用 parseTaskPage）。
var siteTaskParsers = map[string]siteTaskParser{
	"chdbits": parseChdbitsSelfAssess,
}

// parseTaskPageForSite 优先用站点专属解析器，没有时退回通用解析。
// 参数/返回：siteCode 为站点代码，page 为页面 HTML，pageURL 为页面地址；返回任务快照。
// 失败场景：解析器报错时原样返回；站点未注册时与 parseTaskPage 一致。
// 副作用：无。
func parseTaskPageForSite(siteCode, page, pageURL string) ([]Task, error) {
	code := strings.ToLower(strings.TrimSpace(siteCode))
	if parser, ok := siteTaskParsers[code]; ok {
		return parser(page, pageURL)
	}
	return parseTaskPage(page, pageURL)
}

// siteClaimAdapter 把「按钮型领取」翻译成具体请求。
type siteClaimAdapter func(baseURL, pageURL string, task *Task) (*claimPlan, error)

// siteClaimBudgets 是「站点级领取」的单轮上限（未登记的站点用 maxClaimsPerRun）。
//
// 为什么要按站点收紧：彩虹岛的考核任务是「报名」，同一时间只能有一个进行中，
// 而且报名要扣魔力值（Master 报名费 10 万魔力）。一次页面里有 5 个可报名任务，
// 若按通用逻辑一路领下去，站点没拦住就是白扣 5 份报名费 —— 单轮只报一个最稳妥。
var siteClaimBudgets = map[string]int{
	"chdbits": 1,
}

// siteClaimBudget 返回站点单轮最多领取多少个任务。
// 参数/返回：siteCode 为站点代码；返回上限（至少为 1）。
// 失败场景：无。
// 副作用：无。
func siteClaimBudget(siteCode string) int {
	if budget, ok := siteClaimBudgets[strings.ToLower(strings.TrimSpace(siteCode))]; ok && budget > 0 {
		return budget
	}
	return maxClaimsPerRun
}

// siteClaimAdapters 按站点代码注册（键统一小写）。
var siteClaimAdapters = map[string]siteClaimAdapter{
	// 星陨阁：协议识别（parse.go:detectClaimProtocol）已经能认出 ajax.php + claimTask，
	// 这里留一份等价实现作为脚本改版时的兜底 —— 两者生成的请求完全一致。
	"xingyunge": buildXingyungeClaim,
}

// buildSiteClaimPlan 为按钮型领取构造请求。
// 参数/返回：siteCode 为站点代码，baseURL 为站点根地址，pageURL 为任务页地址，task 为任务快照。
// 失败场景：站点没有适配器（返回 error，由调用方记为「暂不支持」）。
// 副作用：无。
func buildSiteClaimPlan(siteCode, baseURL, pageURL string, task *Task) (*claimPlan, error) {
	code := strings.ToLower(strings.TrimSpace(siteCode))
	if adapter, ok := siteClaimAdapters[code]; ok {
		return adapter(baseURL, pageURL, task)
	}
	return nil, fmt.Errorf("该站点的领取按钮由页面脚本处理，暂不支持自动领取（site=%s）", code)
}

// buildXingyungeClaim 构造星陨阁的领取请求。
//
// 站点实现（task.php 内联 JS）：
//
//	jQuery.post('ajax.php', {action: 'claimTask', params: {exam_id: id}}, cb, 'json')
//	cb: ret != 0 ⇒ layer.alert(msg)；ret == 0 ⇒ 刷新页面
//
// 即表单编码 action=claimTask&params[exam_id]=<id>，成功返回 {"ret":0}。
func buildXingyungeClaim(baseURL, pageURL string, task *Task) (*claimPlan, error) {
	id := firstNonEmptyText(task.ButtonID, task.ID)
	if id == "" {
		return nil, fmt.Errorf("任务缺少标识（页面上没有 data-id）")
	}
	form := url.Values{}
	form.Set("action", "claimTask")
	// url.Values.Encode 会把方括号转义成 params%5Bexam_id%5D，与浏览器提交一致。
	form.Set("params[exam_id]", id)
	return &claimPlan{
		method: http.MethodPost,
		url:    strings.TrimRight(baseURL, "/") + "/ajax.php",
		form:   form,
		label:  "claimTask",
		headers: map[string]string{
			"X-Requested-With": "XMLHttpRequest",
			"Accept":           "application/json, text/javascript, */*; q=0.01",
		},
	}, nil
}

// claimSkippedError 表示「这次没领成但不算失败」（例如站点已有进行中的任务）。
type claimSkippedError struct {
	reason string
}

func (e claimSkippedError) Error() string { return e.reason }

// claimBackoffError 表示站点限流（HTTP 429/503）：不是任务问题，本轮应停止领取、下次再来。
type claimBackoffError struct {
	reason string
}

func (e claimBackoffError) Error() string { return e.reason }

// claimBusyError 表示「站点已有进行中的任务」。
//
// NexusPHP 任务中心同一时刻只允许一个进行中的任务，所以站点级批量领取时：
// 第 1 个领到之后，后面每一条都会返回这个拒绝。这不是失败，继续请求也没意义，
// 上层应当立刻结束本轮剩余领取（否则白打十几次请求，还容易被站点风控）。
type claimBusyError struct {
	reason string
}

func (e claimBusyError) Error() string { return e.reason }

// judgeAjaxClaimResponse 解析「领取接口返回 JSON」的站点响应。
//
// 约定（星陨阁 ajax.php）：{"ret":0} 成功；{"ret":-1,"msg":"..."} 失败，msg 是原因。
// 梓喵这类新版站点则把 msg 固定成 "ERROR"，真正原因放在 data 里
// （例如 {"ret":-1,"msg":"ERROR","data":"在任务周期内你已经领取过这个任务了，请在…后再来"}），
// 所以 msg 无信息量时用 data 顶上。
// 非 JSON 响应直接返回 nil，交给通用判定继续走 HTML 关键字检查。
func judgeAjaxClaimResponse(body []byte) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var payload struct {
		Ret  *int            `json:"ret"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil || payload.Ret == nil {
		// 不是「ret/msg」形状的 JSON（例如站点接口返回别的结构）就别乱判。
		return nil
	}
	message := normalizeText(stripHTMLTags(payload.Msg))
	// msg 是占位词（ERROR / error / 空）时，用 data 里的具体原因。
	if detail := jsonMessageText(payload.Data); detail != "" && (message == "" || strings.EqualFold(message, "error")) {
		message = detail
	}
	if *payload.Ret == 0 {
		return nil
	}
	if message == "" {
		message = fmt.Sprintf("站点返回 ret=%d", *payload.Ret)
	}
	// 「有其他进行中的任务」不是本次请求出错，而是站点状态限制：任务中心同一时刻只允许
	// 一个进行中的任务，遇到就该结束本轮剩余领取 —— 单独一类，让上层别继续打请求。
	if strings.Contains(message, "进行中") {
		return claimBusyError{reason: message}
	}
	// 「已经认领过 / 目标用户不符」是站点侧就领不了（重复领取、等级不够），
	// 记成跳过，别把整站结果标成失败（否则每轮都会刷一条红色失败）。
	// 「认领人数已达上限」同属站点名额限制（不是请求出错），也记跳过。
	for _, keyword := range []string{"已认领", "已领取", "领取过", "已完成", "已结束", "目标用户", "已达上限", "名额已满"} {
		if strings.Contains(message, keyword) {
			return claimSkippedError{reason: message}
		}
	}
	return fmt.Errorf("站点提示：%s", truncateRunes(message, 80))
}

// jsonMessageText 把接口返回的 data 字段摊平成一句可读文本（取不到返回空串）。
// 站点给 data 的形态不一：字符串（最常见）、数组/对象（原样转文本）、null。
func jsonMessageText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return normalizeText(stripHTMLTags(text))
	}
	return normalizeText(stripHTMLTags(string(trimmed)))
}
