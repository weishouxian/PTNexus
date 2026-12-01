package sitetask

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 本文件放「音乐乌托邦（musopia）幸运大转盘」的内置动作。
//
// 与 HDvideo 刮刮乐的差异（都实测过）：
//  1. 要 CSRF：POST 必须带 X-CSRF-TOKEN，值只能从页面 <meta name="csrf-token"> 里取；
//  2. 要 revision：站点用它校验「前端拿到的活动配置是不是最新的」，
//     从 GET /plugin/lucky-draw/state 取。实测 spin 前后都是 34（不是乐观锁），所以一轮取一次即可；
//  3. body 是 JSON：{"count":10,"request_key":"<uuid v4>","revision":34}，不是表单；
//  4. count 只能 1 或 10（前端校验写死 [1,10]），当日额度不足 10 时用 1 抽慢慢补齐；
//  5. request_key 是幂等键：同一个 key 重放不会重复扣费，所以「CSRF 过期后重试」必须复用同一个 key。
//
// 单抽成本 666 魔力（state.cost），每日上限 100 抽（state.daily_limit）。

const (
	// luckyDrawSiteCode 是支持幸运大转盘的站点代码。
	luckyDrawSiteCode = "musopia"
	// builtinLuckyDrawTaskID 是幸运大转盘在计划表里的稳定标识。
	builtinLuckyDrawTaskID = "builtin:lucky-draw"
	// luckyDrawRounds 是一轮执行的请求次数（用户口径：循环调用 10 次）。
	luckyDrawRounds = 10
	// luckyDrawBatch 是单次请求抽几次：站点只接受 1 或 10。
	luckyDrawBatch = 10
	// luckyDrawInterval 是两次请求之间的间隔，给站点留点喘息，避免被判成脚本。
	luckyDrawInterval = 5 * time.Second
)

// luckyDrawState 是 GET /plugin/lucky-draw/state 的返回，只取用得到的字段。
//
// 实测：
//
//	{"user_id":12369,"balance":"143200.1","today_count":11,"enabled":true,
//	 "revision":34,"cost":"666.0","daily_limit":100,...}
//
// 注意数字全是字符串（"666.0"），要单独解析。
type luckyDrawState struct {
	UserID     int64  `json:"user_id"`
	Balance    string `json:"balance"`
	TodayCount int    `json:"today_count"`
	Enabled    bool   `json:"enabled"`
	Revision   int    `json:"revision"`
	Cost       string `json:"cost"`
	DailyLimit int    `json:"daily_limit"`
}

// luckyDrawPrize 是一次抽奖里的单个奖品。
//
// 实测：{"id":127578,"prize_id":6,"name":"时光补给卡","type":"attendance_card",
//
//	"label":"1 张补签卡","bonus":"0.0"}
//
// type 决定统计口径：bonus 取 bonus 数值，upload 要从 label（"10 GiB 上传量"）里解析，
//
//	attendance_card / invite / vip / nothing 只计数。
type luckyDrawPrize struct {
	ID      int64  `json:"id"`
	PrizeID int64  `json:"prize_id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Label   string `json:"label"`
	Bonus   string `json:"bonus"`
}

// luckyDrawReceipt 是一次 spin 的返回。
//
// 实测：{"batch_id":14116,"replayed":false,"count":1,"total_cost":"666.0",
//
//	"balance":"143534.1","balance_after":"143534.1","records":[...],
//	"today_count":12,"total_count":412}
type luckyDrawReceipt struct {
	BatchID    int64            `json:"batch_id"`
	Replayed   bool             `json:"replayed"`
	Count      int              `json:"count"`
	TotalCost  string           `json:"total_cost"`
	Balance    string           `json:"balance"`
	Records    []luckyDrawPrize `json:"records"`
	TodayCount int              `json:"today_count"`
	TotalCount int              `json:"total_count"`
}

// luckyDrawTally 是一轮转盘的收支汇总。
type luckyDrawTally struct {
	Rounds  int     // 实际成功请求了几次
	Draws   int     // 实际抽了几次（records 总数）
	Spent   float64 // 消耗魔力合计
	Bonus   float64 // 获得魔力合计（不含成本）
	Upload  float64 // 获得上传量合计（GiB）
	BonusN  int     // 中魔力的次数
	UploadN int     // 中上传量的次数
	Cards   int     // 补签卡张数
	Invites int     // 邀请个数
	VIPs    int     // VIP 天数
	Miss    int     // 谢谢参与次数
	Other   int     // 其它类型次数
	Balance float64 // 最后一次返回的余额
	Stopped string  // 提前停止的原因（空表示跑满）
}

// luckyDrawMetaPattern / luckyDrawContentPattern 从转盘页里取 csrf-token。
// 不直接匹配 name 与 content 的先后顺序，避免站点换属性顺序就失效。
var (
	luckyDrawMetaPattern    = regexp.MustCompile(`(?is)<meta[^>]*name=["']csrf-token["'][^>]*>`)
	luckyDrawContentPattern = regexp.MustCompile(`(?is)content=["']([^"']+)["']`)
)

// luckyDrawSizePattern 从奖品 label（"10 GiB 上传量"）里取数值与单位。
// ⚠️ GiB 必须带 i：缺 i 只捕获裸数字会把 10 GiB 当成 10 字节。
var luckyDrawSizePattern = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*(TiB|GiB|MiB|KiB|TB|GB|MB|KB)`)

// luckyDrawBuiltinTasks 返回音乐乌托邦的内置动作。
func luckyDrawBuiltinTasks() []Task {
	return []Task{{
		ID:         builtinLuckyDrawTaskID,
		Name:       "任务幸运大转盘",
		Status:     "builtin",
		StatusText: "可执行",
		Reward:     "魔力 / 上传量 / 补签卡",
		Columns:    []string{"名称", "指标", "说明"},
		Fields: map[string]string{
			"名称": "任务幸运大转盘",
			"指标": fmt.Sprintf("每轮 %d 次十连抽（单次 %d 抽），每次间隔 %d 秒，消耗站点魔力",
				luckyDrawRounds, luckyDrawBatch, int(luckyDrawInterval/time.Second)),
			"说明": "循环调用 /plugin/lucky-draw/spin，执行完汇总消耗与获得的魔力、上传量、补签卡；站点每日上限 100 抽，用完后自动提前结束",
		},
	}}
}

// isLuckyDrawPlan 判断计划是否指向幸运大转盘。
func isLuckyDrawPlan(taskID string) bool {
	return strings.EqualFold(strings.TrimSpace(taskID), builtinLuckyDrawTaskID)
}

// newLuckyDrawKey 生成 UUID v4 作为幂等键（站点要求这个格式，重放同一 key 不重复扣费）。
func newLuckyDrawKey() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = buf[6]&0x0f | 0x40
	buf[8] = buf[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

// parseLuckyDrawNumber 解析站点返回的字符串数字（"6660.0" / "143,200.1"）。
func parseLuckyDrawNumber(text string) (float64, bool) {
	clean := strings.TrimSpace(strings.ReplaceAll(text, ",", ""))
	if clean == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(clean, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// luckyDrawUploadGiB 把上传量折算成 GiB。站点用 GiB，其它单位按 1024/1000 进制换算。
func luckyDrawUploadGiB(label string) (float64, bool) {
	match := luckyDrawSizePattern.FindStringSubmatch(label)
	if len(match) != 3 {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	// 1 GiB = 2^30 字节，十进制单位按这个基准折算。
	const gib = float64(1 << 30)
	switch strings.ToUpper(match[2]) {
	case "TIB":
		value *= 1024
	case "GIB":
	case "MIB":
		value /= 1024
	case "KIB":
		value /= 1024 * 1024
	case "TB":
		value *= 1e12 / gib
	case "GB":
		value *= 1e9 / gib
	case "MB":
		value *= 1e6 / gib
	case "KB":
		value *= 1e3 / gib
	}
	return value, true
}

// luckyDrawErrorText 从站点错误响应里取一句人话（Laravel 的 message / errors）。
func luckyDrawErrorText(body []byte) string {
	var payload struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	if json.Unmarshal(bytes.TrimSpace(body), &payload) == nil {
		for _, list := range payload.Errors {
			if len(list) > 0 && strings.TrimSpace(list[0]) != "" {
				return list[0]
			}
		}
		if text := strings.TrimSpace(payload.Message); text != "" {
			return text
		}
	}
	return snippet(string(body))
}

// luckyDrawCSRF 打开转盘页，从 meta 里取 X-CSRF-TOKEN。
func (s *Service) luckyDrawCSRF(ctx context.Context, root, cookie string) (string, error) {
	headers := map[string]string{
		"Cookie": cookie,
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	body, status, err := doTaskRequest(ctx, http.MethodGet, root+"/plugin/lucky-draw", headers, "")
	if err != nil {
		return "", fmt.Errorf("打开转盘页失败：%w", err)
	}
	if isLoginPage(string(body)) {
		return "", fmt.Errorf("Cookie 已失效（站点返回登录页）")
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("转盘页返回 HTTP %d", status)
	}
	meta := luckyDrawMetaPattern.Find(body)
	if meta == nil {
		return "", fmt.Errorf("转盘页没有 csrf-token（站点可能改版）")
	}
	content := luckyDrawContentPattern.FindSubmatch(meta)
	if len(content) != 2 || strings.TrimSpace(string(content[1])) == "" {
		return "", fmt.Errorf("转盘页 csrf-token 解析失败")
	}
	return string(content[1]), nil
}

// luckyDrawFetchState 读取活动状态（余额、今日次数、revision、单抽成本、每日上限）。
func (s *Service) luckyDrawFetchState(ctx context.Context, root, cookie string) (luckyDrawState, []byte, int, error) {
	headers := map[string]string{
		"Cookie": cookie,
		"Accept": "application/json",
	}
	body, status, err := doTaskRequest(ctx, http.MethodGet, root+"/plugin/lucky-draw/state", headers, "")
	if err != nil {
		return luckyDrawState{}, body, status, fmt.Errorf("读取活动状态失败：%w", err)
	}
	var state luckyDrawState
	if status >= 200 && status < 300 {
		if err := json.Unmarshal(bytes.TrimSpace(body), &state); err != nil {
			return state, body, status, fmt.Errorf("活动状态解析失败：%w", err)
		}
		if state.Revision <= 0 || state.DailyLimit <= 0 {
			return state, body, status, fmt.Errorf("活动状态缺字段（revision=%d daily_limit=%d）", state.Revision, state.DailyLimit)
		}
	}
	return state, body, status, nil
}

// luckyDrawSpin 发一次抽奖请求。
// 参数：key 为幂等键（失败重试必须复用同一个，站点靠它去重不重复扣费）；
//
//	revision/count 来自 state 与额度计算。
//
// 返回：收据、HTTP 状态码、错误（状态码非 2xx 时同时返回，供上层按 4xx/5xx 区分处理）。
func (s *Service) luckyDrawSpin(ctx context.Context, root, cookie, csrf string, revision, count int, key string) (luckyDrawReceipt, int, error) {
	payload, err := json.Marshal(map[string]any{
		"count":       count,
		"request_key": key,
		"revision":    revision,
	})
	if err != nil {
		return luckyDrawReceipt{}, 0, err
	}
	headers := map[string]string{
		"Cookie":       cookie,
		"Accept":       "application/json",
		"Content-Type": "application/json",
		"X-CSRF-TOKEN": csrf,
		"Referer":      root + "/plugin/lucky-draw",
		"Origin":       root,
	}
	body, status, err := doTaskRequest(ctx, http.MethodPost, root+"/plugin/lucky-draw/spin", headers, string(payload))
	if err != nil {
		return luckyDrawReceipt{}, status, fmt.Errorf("抽奖请求失败：%w", err)
	}
	if status < 200 || status >= 300 {
		return luckyDrawReceipt{}, status, fmt.Errorf("站点返回 HTTP %d：%s", status, truncateRunes(luckyDrawErrorText(body), 120))
	}
	var receipt luckyDrawReceipt
	if err := json.Unmarshal(bytes.TrimSpace(body), &receipt); err != nil {
		return receipt, status, fmt.Errorf("抽奖返回解析失败：%w", err)
	}
	if receipt.BatchID == 0 || len(receipt.Records) != count {
		return receipt, status, fmt.Errorf("抽奖结果未确认（batch=%d records=%d 期望=%d）", receipt.BatchID, len(receipt.Records), count)
	}
	return receipt, status, nil
}

// runLuckyDraw 跑一轮幸运大转盘并把收支汇总成一句话。
func (s *Service) runLuckyDraw(ctx context.Context, target siteTarget, base string) (string, error) {
	return s.runLuckyDrawLoop(ctx, target, base, luckyDrawRounds, luckyDrawInterval)
}

// runLuckyDrawLoop 是 runLuckyDraw 的可注入版本（轮数与间隔可调，便于单测）。
// 参数/返回：target 站点快照，base 站点根地址；返回汇总说明与错误。
// 失败场景：打开转盘页 / 读取状态失败、第一次抽奖就被拒（业务拒绝记 skip，接口故障记 fail）。
// 副作用：向站点提交最多 rounds 次抽奖请求（消耗站点魔力）。
func (s *Service) runLuckyDrawLoop(ctx context.Context, target siteTarget, base string, rounds int, interval time.Duration) (string, error) {
	root := strings.TrimRight(base, "/")

	csrf, err := s.luckyDrawCSRF(ctx, root, target.Cookie)
	if err != nil {
		return "", err
	}
	state, body, status, err := s.luckyDrawFetchState(ctx, root, target.Cookie)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("读取活动状态返回 HTTP %d：%s", status, truncateRunes(luckyDrawErrorText(body), 120))
	}
	if !state.Enabled {
		return summarizeLuckyDraw(luckyDrawTally{Stopped: "站点当前未开放转盘"}),
			claimSkippedError{reason: "站点当前未开放转盘"}
	}

	tally := luckyDrawTally{}
	if value, ok := parseLuckyDrawNumber(state.Balance); ok {
		tally.Balance = value
	}

	for round := 0; round < rounds; round++ {
		// 每轮按最新今日次数重新算额度：站点可能被别处（网页手动点）用掉。
		remain := state.DailyLimit - state.TodayCount
		if remain <= 0 {
			tally.Stopped = fmt.Sprintf("今日次数已用完（%d/%d）", state.TodayCount, state.DailyLimit)
			break
		}
		count := luckyDrawBatch
		if remain < count {
			// count 只能是 1 或 10，额度不足 10 时用单抽补齐。
			count = 1
		}

		if round > 0 && interval > 0 {
			select {
			case <-ctx.Done():
				tally.Stopped = "执行超时，提前结束"
				return summarizeLuckyDraw(tally), nil
			case <-time.After(interval):
			}
		}

		key, err := newLuckyDrawKey()
		if err != nil {
			return "", fmt.Errorf("生成请求标识失败：%w", err)
		}
		receipt, spinStatus, spinErr := s.luckyDrawSpin(ctx, root, target.Cookie, csrf, state.Revision, count, key)
		// 419 是 Laravel 的 CSRF 过期；401/403 是会话失效。这几种都重抓 token 再打一次，
		// 复用同一个 request_key，站点侧幂等不会重复扣费。
		if spinErr != nil && (spinStatus == http.StatusUnauthorized || spinStatus == http.StatusForbidden || spinStatus == 419) {
			if fresh, err := s.luckyDrawCSRF(ctx, root, target.Cookie); err == nil {
				csrf = fresh
				receipt, spinStatus, spinErr = s.luckyDrawSpin(ctx, root, target.Cookie, csrf, state.Revision, count, key)
			}
		}
		if spinErr != nil {
			if tally.Rounds == 0 {
				if spinStatus >= 400 && spinStatus < 500 {
					// 业务侧的拒绝（今日次数用完、魔力不足、活动关闭）：结束调用，不算故障。
					reason := "站点拒绝抽奖（" + truncateRunes(spinErr.Error(), 100) + "）"
					tally.Stopped = reason
					return summarizeLuckyDraw(tally), claimSkippedError{reason: reason}
				}
				return "", spinErr
			}
			tally.Stopped = "第 " + strconv.Itoa(tally.Rounds+1) + " 次请求失败：" + truncateRunes(spinErr.Error(), 80)
			break
		}

		tally.Rounds++
		if cost, ok := parseLuckyDrawNumber(receipt.TotalCost); ok {
			tally.Spent += cost
		}
		if balance, ok := parseLuckyDrawNumber(receipt.Balance); ok && balance > 0 {
			tally.Balance = balance
		}
		if receipt.TodayCount > 0 {
			state.TodayCount = receipt.TodayCount
		}
		for _, prize := range receipt.Records {
			tally.Draws++
			switch strings.ToLower(strings.TrimSpace(prize.Type)) {
			case "bonus":
				tally.BonusN++
				if value, ok := parseLuckyDrawNumber(prize.Bonus); ok {
					tally.Bonus += value
				}
			case "upload":
				tally.UploadN++
				if value, ok := luckyDrawUploadGiB(prize.Label); ok {
					tally.Upload += value
				}
			case "attendance_card":
				if value, ok := parseLuckyDrawNumber(prize.Bonus); ok && value > 0 {
					tally.Cards += int(value)
				} else {
					tally.Cards++
				}
			case "invite":
				tally.Invites++
			case "vip":
				if value, ok := parseLuckyDrawNumber(prize.Bonus); ok && value > 0 {
					tally.VIPs += int(value)
				} else {
					tally.VIPs++
				}
			case "nothing":
				tally.Miss++
			default:
				tally.Other++
			}
		}
	}
	summary := summarizeLuckyDraw(tally)
	if tally.Draws == 0 && tally.Stopped != "" {
		// 一次都没抽成（今日额度已用完 / 站点未开放）：记 skip，别当成执行失败。
		return summary, claimSkippedError{reason: tally.Stopped}
	}
	return summary, nil
}

// summarizeLuckyDraw 把收支汇总成执行日志里的「说明」。
// 参数/返回：tally 为汇总数据；返回一句话（不含换行）。
// 失败场景：无。
// 副作用：无。
func summarizeLuckyDraw(tally luckyDrawTally) string {
	if tally.Draws == 0 {
		if tally.Stopped != "" {
			return "幸运大转盘未执行：" + tally.Stopped
		}
		return "幸运大转盘未执行"
	}
	parts := []string{
		fmt.Sprintf("抽了 %d 次（%d 次请求）", tally.Draws, tally.Rounds),
		fmt.Sprintf("消耗魔力 %s", formatTaskAmount(tally.Spent)),
		fmt.Sprintf("获得魔力 %s（中奖 %d 次）", formatTaskAmount(tally.Bonus), tally.BonusN),
		fmt.Sprintf("获得上传量 %s GiB（中奖 %d 次）", formatTaskAmount(tally.Upload), tally.UploadN),
	}
	if tally.Cards > 0 {
		parts = append(parts, fmt.Sprintf("补签卡 %d 张", tally.Cards))
	}
	if tally.Invites > 0 {
		parts = append(parts, fmt.Sprintf("邀请 %d 个", tally.Invites))
	}
	if tally.VIPs > 0 {
		parts = append(parts, fmt.Sprintf("VIP %d 天", tally.VIPs))
	}
	if tally.Miss > 0 {
		parts = append(parts, fmt.Sprintf("谢谢参与 %d 次", tally.Miss))
	}
	if tally.Other > 0 {
		parts = append(parts, fmt.Sprintf("其它奖项 %d 次", tally.Other))
	}
	net := tally.Bonus - tally.Spent
	netText := formatTaskAmount(net)
	if net > 0 {
		netText = "+" + netText
	}
	parts = append(parts, "净收益 "+netText+" 魔力")
	if tally.Balance > 0 {
		parts = append(parts, "余额 "+formatTaskAmount(tally.Balance))
	}
	summary := strings.Join(parts, "，")
	if tally.Stopped != "" {
		summary += "；" + tally.Stopped
	}
	return summary
}

// runLuckyDrawPlans 执行本轮命中的幸运大转盘计划（通常只有一个）。
// 参数/返回：target 站点快照，base 站点根地址，plans 需要执行的计划，trigger 为 schedule/manual。
// 失败场景：无（结果写进计划状态与日志）。
// 副作用：消耗站点魔力，写库与日志。
func (s *Service) runLuckyDrawPlans(ctx context.Context, target siteTarget, base string, plans []repository.SiteTaskConfig, trigger string) {
	for _, plan := range plans {
		message, err := s.runLuckyDraw(ctx, target, base)
		if err != nil {
			var skipped claimSkippedError
			if errors.As(err, &skipped) {
				logx.Infof(logModule, "幸运大转盘未执行 site=%s reason=%s", target.Nickname, skipped.Error())
				s.finishPlan(plan, trigger, "skip", truncateRunes(message, 480), 0)
				continue
			}
			failure := err.Error()
			if message != "" {
				failure = message + "；" + failure
			}
			logx.Warnf(logModule, "幸运大转盘执行失败 site=%s err=%v", target.Nickname, err)
			s.finishPlan(plan, trigger, "fail", truncateRunes(failure, 480), 0)
			continue
		}
		logx.Infof(logModule, "幸运大转盘执行完成 site=%s msg=%s", target.Nickname, message)
		s.finishPlan(plan, trigger, "success", message, 0)
	}
}
