package sitetask

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 本文件放「站点内置动作」：不是 /task.php 里的任务，而是由本应用直接调站点接口的动作。
//
// 目前只有 HDvideo 的刮刮乐（games/scratch）：页面上的按钮点一次扣一次电影票，
// 返回 电影票 / 上传量 / 谢谢惠顾 三种结果。手动连点 100 次不现实，
// 所以把它做成一个「任务」挂在计划里：到点自动刮 N 次，执行完在说明里汇总收支。
//
// 为什么塞进 tasks 快照而不是单开一套表：它和普通任务一样需要「设置开始时间/间隔/延后/重试」，
// 复用 site_task_configs 与执行日志，前端不用多一套 UI。

const (
	// scratchSiteCode 是支持刮刮乐的站点代码（键统一小写）。
	scratchSiteCode = "hdvideo"
	// builtinScratchTaskID 是刮刮乐在计划表里的稳定标识（不会和站点任务 id 冲突）。
	builtinScratchTaskID = "builtin:scratch"
	// scratchMaxDraws 是单轮最多刮多少次（用户口径：一轮 100 次）。
	scratchMaxDraws = 100
	// scratchDrawInterval 是两次刮奖之间的间隔：连着快速点会被站点风控，
	// 5 秒一次跑满 100 次约 8 分钟（加上请求耗时约 12 分钟，预算见 builtinRunTimeout）。
	scratchDrawInterval = 5 * time.Second
)

// scratchBuiltinTasks 返回刮刮乐的内置动作。
func scratchBuiltinTasks() []Task {
	return []Task{{
		ID:         builtinScratchTaskID,
		Name:       "任务刮刮乐",
		Status:     "builtin",
		StatusText: "可执行",
		Reward:     "电影票 / 上传量",
		Columns:    []string{"名称", "指标", "说明"},
		Fields: map[string]string{
			"名称": "任务刮刮乐",
			"指标": fmt.Sprintf("每轮最多刮 %d 次，每次间隔 %d 秒、消耗站点电影票",
				scratchMaxDraws, int(scratchDrawInterval/time.Second)),
			// 站点有每日次数上限（实测文案：今天的刮卡次数已用完，每日上限 100 次），
			// 当天已经刮过几次时这里会提前结束，不是故障。
			"说明": "循环调用 /games/scratch/，执行完汇总消耗与获得的电影票、上传量；站点每日上限 100 次，用完后自动提前结束",
		},
	}}
}

// builtinTasks 返回站点内置动作（拼进「站点任务」列表，供用户设置计划）。
// 参数/返回：siteCode 为站点代码；不支持的站点返回 nil。
//
// 新增一个站点的内置玩法：在对应文件里写 xxxBuiltinTasks()，然后在这里挂一行。
// 内置动作不来自任务页，所以永远不写进 tasks_json，只在读取时拼上。
//
// 失败场景：无。
// 副作用：无。
func builtinTasks(siteCode string) []Task {
	switch strings.ToLower(strings.TrimSpace(siteCode)) {
	case scratchSiteCode:
		return scratchBuiltinTasks()
	case luckyDrawSiteCode:
		return luckyDrawBuiltinTasks()
	case playletDrawSiteCode:
		return playletDrawBuiltinTasks()
	}
	return nil
}

// mergeBuiltinTasks 把内置动作拼到抓取结果前面。
//
// 为什么每次现拼而不写进 tasks_json：站点任务快照每次抓取都会整体覆盖，
// 内置动作进去就会被冲掉；它本来也不来自页面，放在读取时拼最稳。
func mergeBuiltinTasks(siteCode string, tasks []Task) []Task {
	builtin := builtinTasks(siteCode)
	if len(builtin) == 0 {
		return tasks
	}
	merged := make([]Task, 0, len(builtin)+len(tasks))
	merged = append(merged, builtin...)
	return append(merged, tasks...)
}

// isScratchPlan 判断计划是否指向内置刮刮乐。
func isScratchPlan(taskID string) bool {
	return strings.EqualFold(strings.TrimSpace(taskID), builtinScratchTaskID)
}

// isBuiltinPlan 判断这个计划是不是「站点内置动作」（刮刮乐 / 幸运大转盘 / 抽卡等），
// 内置动作不依赖 /task.php，要走独立执行链路。
func isBuiltinPlan(taskID string) bool {
	return isScratchPlan(taskID) || isLuckyDrawPlan(taskID) || isPlayletDrawPlan(taskID)
}

// runTimeoutFor 按本轮计划类型取超时预算。
// 普通任务一轮只抓一次页面 + 领几次，3 分钟足够；
// 内置动作要连打几十上百次（每次间隔 5 秒），用 3 分钟会被中途取消、只跑完一小半。
func runTimeoutFor(plans []repository.SiteTaskConfig) time.Duration {
	if hasBuiltinPlan(plans) {
		return builtinRunTimeout
	}
	return taskRunTimeout
}

// hasBuiltinPlan 判断这批到点计划里是否含内置动作（决定要不要异步执行，别拖住其它站点）。
func hasBuiltinPlan(plans []repository.SiteTaskConfig) bool {
	for _, plan := range plans {
		if isBuiltinPlan(plan.TaskID) {
			return true
		}
	}
	return false
}

// scratchDraw 是 /games/scratch/ 一次刮奖的响应。
//
// 实测返回：
//
//	{"ok":true,"name":"500电影票","type":"bonus","reward":"电影票 +500","cost":100,"delta":400,"balance":2431457.4}
//	{"ok":true,"name":"50G上传量","type":"upload","reward":"上传量 +50.00 GB","cost":100,"delta":-100,"balance":2433187.9}
//	{"ok":true,"name":"谢谢惠顾","type":"none","reward":"谢谢惠顾","cost":100,"delta":-100,"balance":2433087.9}
//
// cost 是本次消耗的电影票，delta 是扣掉成本后的净变化；reward 里的人话数值才是「获得了多少」。
type scratchDraw struct {
	OK      bool    `json:"ok"`
	Name    string  `json:"name"`
	Type    string  `json:"type"`
	Reward  string  `json:"reward"`
	Cost    float64 `json:"cost"`
	Delta   float64 `json:"delta"`
	Balance float64 `json:"balance"`
	Msg     string  `json:"msg"`
	// Error 是站点拒绝时的原因（ok=false 时返回），
	// 实测文案：{"ok":false,"error":"今天的刮卡次数已用完（每日上限 100 次），明天再来。"}。
	Error string `json:"error"`
}

// scratchTally 是一轮刮奖的收支汇总。
type scratchTally struct {
	Draws   int     // 实际成功刮了几次
	Spent   float64 // 消耗电影票合计
	Bonus   float64 // 刮到电影票合计（不含成本）
	Upload  float64 // 刮到上传量合计（GB）
	Miss    int     // 谢谢惠顾次数
	BonusN  int     // 中电影票的次数
	UploadN int     // 中上传量的次数
	Balance float64 // 最后一次返回的余额
	Stopped string  // 提前停止的原因（空表示正常跑满）
}

// scratchNumberPattern 从 reward 文案里取数值（"电影票 +500" / "上传量 +50.00 GB"）。
var scratchNumberPattern = regexp.MustCompile(`[-+]?\d[\d,]*(?:\.\d+)?`)

// scratchRewardValue 解析 reward 文案里的数值，取不到时返回 false。
func scratchRewardValue(reward string) (float64, bool) {
	match := scratchNumberPattern.FindString(reward)
	if match == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(match, ",", ""), 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// runScratch 连续刮奖并把收支汇总成一句话。
// 参数/返回：target 站点快照（取 Cookie），base 站点根地址；返回汇总说明与错误。
// 失败场景：第一次就请求失败 / Cookie 失效 / 站点返回非 JSON（返回 error，整轮记失败）。
// 副作用：向站点提交最多 scratchMaxDraws 次刮奖请求（会消耗站点电影票）。
func (s *Service) runScratch(ctx context.Context, target siteTarget, base string) (string, error) {
	return s.runScratchLoop(ctx, target, base, scratchMaxDraws, scratchDrawInterval)
}

// runScratchLoop 是 runScratch 的可注入版本（次数与间隔可调，便于单测）。
func (s *Service) runScratchLoop(ctx context.Context, target siteTarget, base string, draws int, interval time.Duration) (string, error) {
	root := strings.TrimRight(base, "/")
	endpoint := root + "/games/scratch/"
	headers := map[string]string{
		"Cookie":           target.Cookie,
		"Referer":          endpoint,
		"Origin":           root,
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"X-Requested-With": "XMLHttpRequest",
		// 表单请求必须声明 Content-Type，否则 PHP 侧解析不到 action=buy。
		"Content-Type": "application/x-www-form-urlencoded",
	}
	form := url.Values{}
	form.Set("action", "buy")
	payload := form.Encode()

	tally := scratchTally{}
	for index := 0; index < draws; index++ {
		// 第一次立刻打，之后每次歇一下：连点 100 次中间不留空档会被站点当脚本刷分。
		if index > 0 && interval > 0 {
			select {
			case <-ctx.Done():
				tally.Stopped = "执行超时，提前结束"
				return summarizeScratch(tally), nil
			case <-time.After(interval):
			}
		}

		body, status, err := doTaskRequest(ctx, http.MethodPost, endpoint, headers, payload)
		if err != nil {
			if tally.Draws == 0 {
				return "", fmt.Errorf("刮刮乐请求失败：%w", err)
			}
			tally.Stopped = fmt.Sprintf("第 %d 次请求失败：%v", tally.Draws+1, err)
			break
		}
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			tally.Stopped = fmt.Sprintf("站点限流（HTTP %d），提前结束", status)
			break
		}
		if status < 200 || status >= 300 {
			if tally.Draws == 0 {
				return "", fmt.Errorf("站点返回 HTTP %d：%s", status, snippet(string(body)))
			}
			tally.Stopped = fmt.Sprintf("站点返回 HTTP %d，提前结束", status)
			break
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			// 最常见的是 Cookie 过期被重定向到登录页（返回 HTML）。
			if isLoginPage(string(body)) {
				if tally.Draws == 0 {
					return "", fmt.Errorf("Cookie 已失效（站点返回登录页）")
				}
				tally.Stopped = "Cookie 已失效，提前结束"
				break
			}
			if tally.Draws == 0 {
				return "", fmt.Errorf("刮刮乐接口没有返回 JSON：%s", snippet(string(body)))
			}
			tally.Stopped = "接口返回非 JSON，提前结束"
			break
		}
		var draw scratchDraw
		if err := json.Unmarshal(trimmed, &draw); err != nil {
			if tally.Draws == 0 {
				return "", fmt.Errorf("刮刮乐返回解析失败：%w", err)
			}
			tally.Stopped = "返回解析失败，提前结束"
			break
		}
		if !draw.OK {
			// 余额不足 / 每日次数用完 / 活动结束之类：站点用 ok=false 表达，不算执行错误。
			// 原因字段站点用的是 error（部分皮肤用 msg/reward），三个都试一遍。
			reason := firstNonEmptyText(
				strings.TrimSpace(draw.Error),
				strings.TrimSpace(draw.Msg),
				strings.TrimSpace(draw.Reward),
				strings.TrimSpace(draw.Name),
			)
			if reason == "" {
				reason = "站点未说明原因"
			}
			if tally.Draws == 0 {
				// 一次都没刮成：这不是接口故障，而是站点侧不让刮
				// （最常见是「今天的刮卡次数已用完（每日上限 100 次）」）。
				// 用 skip 而不是 fail，否则一天安排两轮时第二轮会一直被记成失败。
				reason = "站点拒绝刮奖（" + truncateRunes(reason, 100) + "）"
				return summarizeScratch(scratchTally{Stopped: reason}), claimSkippedError{reason: reason}
			}
			tally.Stopped = "站点拒绝继续刮（" + truncateRunes(reason, 60) + "）"
			break
		}

		tally.Draws++
		tally.Spent += draw.Cost
		if draw.Balance > 0 {
			tally.Balance = draw.Balance
		}
		switch strings.ToLower(strings.TrimSpace(draw.Type)) {
		case "bonus":
			tally.BonusN++
			if value, ok := scratchRewardValue(draw.Reward); ok {
				tally.Bonus += value
			}
		case "upload":
			tally.UploadN++
			if value, ok := scratchRewardValue(draw.Reward); ok {
				tally.Upload += value
			}
		default:
			tally.Miss++
		}
	}
	return summarizeScratch(tally), nil
}

// summarizeScratch 把收支汇总成执行日志里的「说明」。
// 参数/返回：tally 为汇总数据；返回一句话（不含换行，日志和计划列表都用它）。
// 失败场景：无。
// 副作用：无。
func summarizeScratch(tally scratchTally) string {
	if tally.Draws == 0 {
		if tally.Stopped != "" {
			return "刮刮乐未执行：" + tally.Stopped
		}
		return "刮刮乐未执行"
	}
	parts := []string{
		fmt.Sprintf("刮了 %d 次", tally.Draws),
		fmt.Sprintf("消耗电影票 %s", formatTaskAmount(tally.Spent)),
		fmt.Sprintf("获得电影票 %s（中奖 %d 次）", formatTaskAmount(tally.Bonus), tally.BonusN),
		fmt.Sprintf("获得上传量 %s GB（中奖 %d 次）", formatTaskAmount(tally.Upload), tally.UploadN),
	}
	if tally.Miss > 0 {
		parts = append(parts, fmt.Sprintf("谢谢惠顾 %d 次", tally.Miss))
	}
	net := tally.Bonus - tally.Spent
	netText := formatTaskAmount(net)
	if net > 0 {
		netText = "+" + netText
	}
	parts = append(parts, "净收益 "+netText+" 电影票")
	if tally.Balance > 0 {
		parts = append(parts, "余额 "+formatTaskAmount(tally.Balance))
	}
	summary := strings.Join(parts, "，")
	if tally.Stopped != "" {
		summary += "；" + tally.Stopped
	}
	return summary
}

// formatTaskAmount 把金额格式化成不带多余小数点的形式（1000 → 1,000，50.00 → 50）。
func formatTaskAmount(value float64) string {
	rounded := strconv.FormatFloat(value, 'f', 2, 64)
	rounded = strings.TrimRight(rounded, "0")
	rounded = strings.TrimRight(rounded, ".")
	if rounded == "" || rounded == "-" {
		rounded = "0"
	}
	// 整数部分补千分位，余额动辄七位数，不加逗号很难读。
	negative := strings.HasPrefix(rounded, "-")
	unsigned := strings.TrimPrefix(rounded, "-")
	intPart := unsigned
	fracPart := ""
	if dot := strings.Index(unsigned, "."); dot >= 0 {
		intPart = unsigned[:dot]
		fracPart = unsigned[dot:]
	}
	var builder strings.Builder
	for index, char := range intPart {
		if index > 0 && (len(intPart)-index)%3 == 0 {
			builder.WriteByte(',')
		}
		builder.WriteRune(char)
	}
	result := builder.String() + fracPart
	if negative {
		return "-" + result
	}
	return result
}

// runScratchPlans 执行本轮命中的刮刮乐计划（通常只有一个）。
// 参数/返回：target 站点快照，base 站点根地址，plans 需要执行的计划，trigger 为 schedule/manual。
// 失败场景：无（结果写进计划状态与日志）。
// 副作用：消耗站点电影票，写库与日志。
func (s *Service) runScratchPlans(ctx context.Context, target siteTarget, base string, plans []repository.SiteTaskConfig, trigger string) {
	for _, plan := range plans {
		message, err := s.runScratch(ctx, target, base)
		if err != nil {
			var skipped claimSkippedError
			if errors.As(err, &skipped) {
				// 站点侧不让刮（当天次数已用完等）：记 skip 并把原因写进说明。
				logx.Infof(logModule, "刮刮乐未执行 site=%s reason=%s", target.Nickname, skipped.Error())
				s.finishPlan(plan, trigger, "skip", truncateRunes(message, 480), 0)
				continue
			}
			failure := err.Error()
			if message != "" {
				failure = message + "；" + failure
			}
			logx.Warnf(logModule, "刮刮乐执行失败 site=%s err=%v", target.Nickname, err)
			s.finishPlan(plan, trigger, "fail", truncateRunes(failure, 480), 0)
			continue
		}
		logx.Infof(logModule, "刮刮乐执行完成 site=%s msg=%s", target.Nickname, message)
		s.finishPlan(plan, trigger, "success", message, 0)
	}
}
