package sitetask

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// 本文件实现彩虹岛（CHDBits, ptchdbits.co）任务页 selfassess.php 的解析。
//
// 为什么不能走通用解析：这个页面的任务不是「表格一行一个」，而是「价格卡 + 报名表单」——
// 每个考核任务是一段 <form action="selfassess.php">（隐藏域 action=order&id=N），
// 卡片里用 <li>上传指标：<span>2000G</span></li> 这种写法列指标，提交按钮文案是「报名」。
// 「报名」「order」都不在通用领取词表里，通用解析既认不出领取动作，还会把 VIP 商品卡
// 和页面统计区块当成任务（实测会产出 3 条名字是一整段文本的垃圾任务），所以按站点单独解析。
//
// 页面上两个关键事实：
//  1. 同一时间只能报名一个考核任务 —— 页面脚本里注入的 state=tasking 会直接拦掉所有报名按钮；
//  2. 商品区（action=price：VIP / 永久邀请 / 修改用户名 / 射魔）不是任务，绝不能自动提交 ——
//     它们要花魔力值，语义是「购买」而不是「领取」，所以这里只解析 action=order 的表单。

var (
	// chdbitsFormRe 匹配 selfassess.php 的表单块（先整块取出，再按隐藏域 action 区分报名/购买）。
	chdbitsFormRe = regexp.MustCompile(`(?is)<form[^>]*action=["']?(?:\./)?selfassess\.php["']?[^>]*>(.*?)</form>`)
	// chdbitsTitleRe 取任务卡标题（Master / Ultimate / Extreme / Veteran / Insane）。
	chdbitsTitleRe = regexp.MustCompile(`(?is)<h2[^>]*>(.*?)</h2>`)
	// chdbitsStateRe 取页面脚本注入的任务系统状态（tasking=已有进行中的任务，close=已关闭，excess=名额满）。
	chdbitsStateRe = regexp.MustCompile(`(?i)var\s+state\s*=\s*["']([A-Za-z]+)["']`)
	// chdbitsInputTagRe 取表单里的 <input> 标签（隐藏域 name/value 的属性顺序不固定）。
	chdbitsInputTagRe = regexp.MustCompile(`(?is)<input[^>]*>`)
	// chdbitsAttrRe 逐个抓标签属性（属性顺序不固定，必须连 type 一起取，否则认不出隐藏域）。
	chdbitsAttrRe = regexp.MustCompile(`(?i)([A-Za-z_:][-A-Za-z0-9_:.]*)\s*=\s*["']([^"']*)["']`)
	// chdbitsTagRe 把标签替换成空格：直接删标签会让「2000G」和「下载指标」粘在一起。
	chdbitsTagRe = regexp.MustCompile(`(?s)<[^>]*>`)
)

// chdbitsFieldPattern 描述卡片里一项指标（文案 → 取值正则）。
type chdbitsFieldPattern struct {
	key string
	re  *regexp.Regexp
}

// chdbitsFieldPatterns 是卡片上会出现的指标，按页面原始文案匹配（中英文冒号都认）。
var chdbitsFieldPatterns = []chdbitsFieldPattern{
	{key: "上传指标", re: regexp.MustCompile(`上传指标[:：]\s*([0-9.,]+\s*[A-Za-z]*)`)},
	{key: "下载指标", re: regexp.MustCompile(`下载指标[:：]\s*([0-9.,]+\s*[A-Za-z]*)`)},
	{key: "做种积分指标", re: regexp.MustCompile(`做种积分指标[:：]\s*([0-9.,]+)`)},
	{key: "任务期限", re: regexp.MustCompile(`任务期限[:：]\s*([0-9]+\s*天)`)},
	{key: "奖励魔力", re: regexp.MustCompile(`奖励魔力[:：]\s*([0-9.,]+)`)},
	{key: "失败扣除魔力", re: regexp.MustCompile(`失败扣除魔力[:：]\s*([0-9.,]+)`)},
	{key: "报名费", re: regexp.MustCompile(`报名费[:：]\s*([0-9.,]+)`)},
}

// parseChdbitsSelfAssess 解析彩虹岛 selfassess.php 的考核任务列表。
// 参数/返回：page 为页面 HTML，pageURL 为页面地址（用于补全报名接口地址）；返回任务快照。
// 失败场景：页面里没有任何 action=order 表单时返回空切片（由调用方提示结构变更）。
// 副作用：无。
func parseChdbitsSelfAssess(page, pageURL string) ([]Task, error) {
	state := ""
	if matched := chdbitsStateRe.FindStringSubmatch(page); len(matched) == 2 {
		state = strings.ToLower(strings.TrimSpace(matched[1]))
	}
	base, _ := url.Parse(pageURL)
	endpoint := resolveURL(base, "selfassess.php")
	if endpoint == "" {
		endpoint = pageURL
	}
	status, statusText := chdbitsOrderStatus(state)

	tasks := make([]Task, 0, 6)
	seen := make(map[string]struct{}, 6)
	for _, block := range chdbitsFormRe.FindAllStringSubmatch(page, -1) {
		body := block[1]
		hidden := chdbitsHiddenFields(body)
		// 商品区（VIP / 永久邀请 …）用 action=price，提交要花魔力，不是任务，直接跳过。
		if !strings.EqualFold(strings.TrimSpace(hidden["action"]), "order") {
			continue
		}
		id := strings.TrimSpace(hidden["id"])
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}

		name := ""
		if matched := chdbitsTitleRe.FindStringSubmatch(body); len(matched) == 2 {
			name = normalizeText(chdbitsTagRe.ReplaceAllString(matched[1], " "))
		}
		if name == "" {
			name = "考核任务 " + id
		}

		fields := chdbitsPlanFields(body)
		columns, display := chdbitsPlanColumns(fields)

		// 报名请求就是页面上那个表单：POST selfassess.php，action=order + id=N。
		form := url.Values{}
		form.Set("action", "order")
		form.Set("id", id)
		tasks = append(tasks, Task{
			ID:         id,
			Name:       name,
			Status:     status,
			StatusText: statusText,
			Reward:     fields["奖励魔力"],
			ClaimKind:  "form",
			Columns:    columns,
			Fields:     display,
			plan: &claimPlan{
				method: http.MethodPost,
				url:    endpoint,
				form:   form,
				label:  "报名",
			},
		})
	}
	return tasks, nil
}

// chdbitsOrderStatus 把页面注入的任务系统状态翻译成任务状态。
// 参数/返回：state 为页面脚本里的 state 值；返回归一化状态与展示文案。
// 失败场景：无（未知状态按可报名处理）。
// 副作用：无。
//
// 口径：tasking 表示该用户已有进行中的考核任务，页面会把所有「报名」按钮拦掉，
// 所以这里整体标成「进行中」而不是可报名 —— 否则每轮都会去撞一次「不能同时领取多个任务」。
func chdbitsOrderStatus(state string) (string, string) {
	switch state {
	case "tasking":
		return "running", "已有进行中的考核任务"
	case "close":
		return "unknown", "任务系统已关闭"
	case "excess":
		return "unknown", "任务名额已满"
	default:
		return "claimable", ""
	}
}

// chdbitsHiddenFields 取表单里的隐藏域（key 统一小写）。
// 参数/返回：body 为单个表单的 HTML 片段；返回 name → value。
// 失败场景：无。
// 副作用：无。
func chdbitsHiddenFields(body string) map[string]string {
	fields := map[string]string{}
	for _, tag := range chdbitsInputTagRe.FindAllString(body, -1) {
		attrs := map[string]string{}
		for _, matched := range chdbitsAttrRe.FindAllStringSubmatch(tag, -1) {
			attrs[strings.ToLower(matched[1])] = matched[2]
		}
		if !strings.EqualFold(strings.TrimSpace(attrs["type"]), "hidden") {
			continue
		}
		if name := strings.TrimSpace(attrs["name"]); name != "" {
			fields[strings.ToLower(name)] = attrs["value"]
		}
	}
	return fields
}

// chdbitsPlanFields 从卡片正文里取各项指标。
// 参数/返回：body 为单个表单的 HTML 片段；返回指标名 → 取值（取不到的项不出现）。
// 失败场景：无。
// 副作用：无。
func chdbitsPlanFields(body string) map[string]string {
	text := normalizeText(chdbitsTagRe.ReplaceAllString(body, " "))
	fields := make(map[string]string, len(chdbitsFieldPatterns))
	for _, item := range chdbitsFieldPatterns {
		if matched := item.re.FindStringSubmatch(text); len(matched) == 2 {
			fields[item.key] = normalizeText(matched[1])
		}
	}
	return fields
}

// chdbitsPlanColumns 把指标拼成前端展示用的列。
// 参数/返回：fields 为卡片指标；返回列名切片与列名 → 值。
// 失败场景：无。
// 副作用：无。
//
// 「任务要求」是三项指标合成的一句话：任务计划列表的「要求」列取的就是名字里带
// 「要求/指标」的列（见 taskRequirement），只给「上传指标」会让那列显示成孤零零的 2000G。
func chdbitsPlanColumns(fields map[string]string) ([]string, map[string]string) {
	columns := make([]string, 0, 4)
	display := map[string]string{}

	parts := make([]string, 0, 3)
	for _, key := range []string{"上传指标", "下载指标", "做种积分指标"} {
		if value := fields[key]; value != "" {
			parts = append(parts, strings.TrimSuffix(key, "指标")+" "+value)
		}
	}
	if len(parts) > 0 {
		columns = append(columns, "任务要求")
		display["任务要求"] = strings.Join(parts, " / ")
	}
	for _, key := range []string{"任务期限", "奖励魔力", "报名费"} {
		if value := fields[key]; value != "" {
			columns = append(columns, key)
			display[key] = value
		}
	}
	return columns, display
}
