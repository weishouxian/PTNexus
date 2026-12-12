package sitetask

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 本文件放「PlayLet（playlet.cc）抽卡」的内置动作。
//
// 站点形态（实测 2026-12）：
//   - 抽卡页 /cards.php，按钮走同一路径的 AJAX，即 POST /cards.php?action=api；
//   - 请求体是表单：method=draw&pool_id=12&draw_type=single&draw_count=1，
//     pool_id 是卡池（series_id），single/ten 两种档位，这里只做单抽；
//   - 返回 JSON：{"success":true,"cards":[{...}],"summary":{...},"cost":3000,
//     "remaining_bonus":47246.7,"free_draw_status":{...}}；
//     失败时 success=false 并把原因放在 message / error / msg 之一。
//   - 每日有免费次数（free_draw_status.daily_limit=2），用完之后每次扣 bonus（实测 3000）。
//
// 为什么做成内置动作而不是普通任务：抽卡按钮不是 /task.php 里的任务条目，
// 页面上的按钮点一次扣一次积分，手点不现实；挂在计划里就能到点自动抽。

const (
	// playletDrawSiteCode 是支持抽卡的站点代码（键统一小写，与站点管理里一致）。
	playletDrawSiteCode = "playletpt"
	// builtinPlayletDrawTaskID 是抽卡在计划表里的稳定标识（不会和站点任务 id 冲突）。
	builtinPlayletDrawTaskID = "builtin:playlet-draw"
	// playletDrawPoolID 是卡池编号（对应 cards.php 的 pool_id / 返回里的 series_id）。
	playletDrawPoolID = 12
	// playletDrawRounds 是一轮执行的请求次数（用户口径：执行 2 次）。
	playletDrawRounds = 2
	// playletDrawBatch 是单次请求抽几张：页面只提供单抽与十连，这里固定单抽。
	playletDrawBatch = 1
	// playletDrawInterval 是两次请求之间的间隔（用户口径：2 秒）。
	playletDrawInterval = 2 * time.Second
)

// playletDrawCard 是一次抽卡得到的单张卡牌。
//
// 实测：{"id":355,"series_id":12,"name":"吉泽明步","description":"…","rarity":"R",
//
//	"image_url":"https://image.filmpatio.online/avatar/AkihoYoshizawa.jpg",
//	"attack":145,"defense":136,"special_skill":"收藏共鸣",...}
type playletDrawCard struct {
	ID           int64  `json:"id"`
	SeriesID     int64  `json:"series_id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Rarity       string `json:"rarity"`
	ImageURL     string `json:"image_url"`
	Attack       int    `json:"attack"`
	Defense      int    `json:"defense"`
	SpecialSkill string `json:"special_skill"`
}

// playletDrawSummary 是本次请求的统计段，只取用得到的字段。
type playletDrawSummary struct {
	DrawCount    int            `json:"draw_count"`
	UniqueCards  int            `json:"unique_cards"`
	RarityCounts map[string]int `json:"rarity_counts"`
}

// playletDrawReceipt 是一次抽卡的返回。
//
// 注意 cost / remaining_bonus 实测是数字，但站点别处有过字符串金额的先例，
// 所以用 playletFlexFloat 兼容 "3000" / "3,000" 这类写法。
type playletDrawReceipt struct {
	Success        bool               `json:"success"`
	Cards          []playletDrawCard  `json:"cards"`
	Summary        playletDrawSummary `json:"summary"`
	Cost           playletFlexFloat   `json:"cost"`
	RemainingBonus playletFlexFloat   `json:"remaining_bonus"`
	Message        string             `json:"message"`
	Error          string             `json:"error"`
	Msg            string             `json:"msg"`
}

// playletFlexFloat 兼容站点把数字写成 3000 / 3000.0 / "3000" / "3,000" 几种形态。
// 解析失败时按 0 处理且不报错：金额只是日志里的参考值，不该因为它让整次抽卡判失败。
type playletFlexFloat float64

// UnmarshalJSON 实现宽松数字解析。
func (f *playletFlexFloat) UnmarshalJSON(data []byte) error {
	text := strings.Trim(strings.TrimSpace(string(data)), `"`)
	text = strings.ReplaceAll(text, ",", "")
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = playletFlexFloat(value)
	return nil
}

// playletDrawTally 是一轮抽卡的汇总。
type playletDrawTally struct {
	Rounds    int            // 实际成功请求了几次
	Cards     int            // 实际抽到几张卡
	Spent     float64        // 消耗积分合计
	Remaining float64        // 最后一次返回的剩余积分
	Rarity    map[string]int // 稀有度 → 张数
	Names     []string       // 抽到的卡名（按顺序，用于日志展示）
	Stopped   string         // 提前停止的原因（空表示跑满）
}

// playletDrawBuiltinTasks 返回 PlayLet 抽卡的内置动作。
func playletDrawBuiltinTasks() []Task {
	return []Task{{
		ID:         builtinPlayletDrawTaskID,
		Name:       "任务抽卡",
		Status:     "builtin",
		StatusText: "可执行",
		Reward:     "卡牌收藏",
		Columns:    []string{"名称", "指标", "说明"},
		Fields: map[string]string{
			"名称": "任务抽卡",
			"指标": fmt.Sprintf("每轮抽 %d 次（卡池 %d，单抽），每次间隔 %d 秒，消耗站点积分",
				playletDrawRounds, playletDrawPoolID, int(playletDrawInterval/time.Second)),
			// 免费次数用完后每次扣 3000 积分（实测），积分不足时站点会拒绝，这里提前结束不报失败。
			"说明": "循环调用 /cards.php?action=api（method=draw），执行完汇总抽到的卡牌、稀有度与消耗；积分不足或当日次数用完时自动提前结束",
		},
	}}
}

// isPlayletDrawPlan 判断计划是否指向 PlayLet 抽卡。
func isPlayletDrawPlan(taskID string) bool {
	return strings.EqualFold(strings.TrimSpace(taskID), builtinPlayletDrawTaskID)
}

// runPlayletDrawPlans 执行本轮命中的抽卡计划（通常只有一个）。
// 参数/返回：target 站点快照，base 站点根地址，plans 需要执行的计划，trigger 为 schedule/manual。
// 失败场景：无（结果写进计划状态与日志）。
// 副作用：消耗站点积分，写库与日志。
func (s *Service) runPlayletDrawPlans(ctx context.Context, target siteTarget, base string, plans []repository.SiteTaskConfig, trigger string) {
	for _, plan := range plans {
		message, err := s.runPlayletDraw(ctx, target, base)
		if err != nil {
			var skipped claimSkippedError
			if errors.As(err, &skipped) {
				// 站点侧不让抽（积分不足、当日次数用完等）：记 skip 并把原因写进说明。
				logx.Infof(logModule, "抽卡未执行 site=%s reason=%s", target.Nickname, skipped.Error())
				s.finishPlan(plan, trigger, "skip", truncateRunes(message, 480), 0)
				continue
			}
			failure := err.Error()
			if message != "" {
				failure = message + "；" + failure
			}
			logx.Warnf(logModule, "抽卡执行失败 site=%s err=%v", target.Nickname, err)
			s.finishPlan(plan, trigger, "fail", truncateRunes(failure, 480), 0)
			continue
		}
		logx.Infof(logModule, "抽卡执行完成 site=%s msg=%s", target.Nickname, message)
		s.finishPlan(plan, trigger, "success", message, 0)
	}
}

// runPlayletDraw 连续抽卡并把结果汇总成一句话。
// 参数/返回：target 站点快照（取 Cookie），base 站点根地址；返回汇总说明与错误。
// 失败场景：第一次就请求失败 / Cookie 失效 / 站点返回非 JSON（返回 error，整轮记失败）。
// 副作用：向站点提交最多 playletDrawRounds 次抽卡请求（会消耗积分）。
func (s *Service) runPlayletDraw(ctx context.Context, target siteTarget, base string) (string, error) {
	return s.runPlayletDrawLoop(ctx, target, base, playletDrawRounds, playletDrawInterval)
}

// runPlayletDrawLoop 是 runPlayletDraw 的可注入版本（次数与间隔可调，便于单测）。
func (s *Service) runPlayletDrawLoop(ctx context.Context, target siteTarget, base string, rounds int, interval time.Duration) (string, error) {
	root := strings.TrimRight(base, "/")
	pageURL := root + "/cards.php"
	endpoint := pageURL + "?action=api"
	headers := map[string]string{
		"Cookie":         target.Cookie,
		"Referer":        pageURL,
		"Origin":         root,
		"Accept":         "*/*",
		"Priority":       "u=0",
		"TE":             "trailers",
		"Sec-Fetch-Dest": "empty",
		"Sec-Fetch-Mode": "cors",
		"Sec-Fetch-Site": "same-origin",
		// 表单请求必须声明 Content-Type，否则 PHP 侧解析不到 method=draw。
		"Content-Type": "application/x-www-form-urlencoded",
	}
	form := url.Values{}
	form.Set("method", "draw")
	form.Set("pool_id", strconv.Itoa(playletDrawPoolID))
	form.Set("draw_type", "single")
	form.Set("draw_count", strconv.Itoa(playletDrawBatch))
	payload := form.Encode()

	tally := playletDrawTally{Rarity: map[string]int{}}
	for index := 0; index < rounds; index++ {
		// 第一次立刻打，之后每次歇一下：连着抽会被站点风控，也避免两次请求叠在同一秒。
		if index > 0 && interval > 0 {
			select {
			case <-ctx.Done():
				tally.Stopped = "执行超时，提前结束"
				return summarizePlayletDraw(tally), nil
			case <-time.After(interval):
			}
		}

		body, status, err := doTaskRequest(ctx, http.MethodPost, endpoint, headers, payload)
		if err != nil {
			if tally.Rounds == 0 {
				return "", fmt.Errorf("抽卡请求失败：%w", err)
			}
			tally.Stopped = fmt.Sprintf("第 %d 次请求失败：%v", tally.Rounds+1, err)
			break
		}
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			tally.Stopped = fmt.Sprintf("站点限流（HTTP %d），提前结束", status)
			break
		}
		if status < 200 || status >= 300 {
			if tally.Rounds == 0 {
				return "", fmt.Errorf("站点返回 HTTP %d：%s", status, snippet(string(body)))
			}
			tally.Stopped = fmt.Sprintf("站点返回 HTTP %d，提前结束", status)
			break
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			// 最常见的是 Cookie 过期被重定向到登录页（返回 HTML）。
			if isLoginPage(string(body)) {
				if tally.Rounds == 0 {
					return "", fmt.Errorf("Cookie 已失效（站点返回登录页）")
				}
				tally.Stopped = "Cookie 已失效，提前结束"
				break
			}
			if tally.Rounds == 0 {
				return "", fmt.Errorf("抽卡接口没有返回 JSON：%s", snippet(string(body)))
			}
			tally.Stopped = "接口返回非 JSON，提前结束"
			break
		}
		var receipt playletDrawReceipt
		if err := json.Unmarshal(trimmed, &receipt); err != nil {
			if tally.Rounds == 0 {
				return "", fmt.Errorf("抽卡返回解析失败：%w", err)
			}
			tally.Stopped = "返回解析失败，提前结束"
			break
		}
		if !receipt.Success {
			// 积分不足 / 当日次数用完 / 活动结束之类：站点用 success=false 表达，不算执行错误。
			reason := firstNonEmptyText(
				strings.TrimSpace(receipt.Message),
				strings.TrimSpace(receipt.Error),
				strings.TrimSpace(receipt.Msg),
			)
			if reason == "" {
				reason = "站点未说明原因"
			}
			if tally.Rounds == 0 {
				// 一次都没抽成：这不是接口故障，而是站点侧不让抽（积分不足、当日次数用完）。
				// 用 skip 而不是 fail，否则一天安排两轮时第二轮会一直被记成失败。
				reason = "站点拒绝抽卡（" + truncateRunes(reason, 100) + "）"
				return summarizePlayletDraw(playletDrawTally{Rarity: map[string]int{}, Stopped: reason}), claimSkippedError{reason: reason}
			}
			tally.Stopped = "站点拒绝继续抽卡（" + truncateRunes(reason, 60) + "）"
			break
		}

		tally.Rounds++
		tally.Spent += float64(receipt.Cost)
		if receipt.RemainingBonus > 0 {
			tally.Remaining = float64(receipt.RemainingBonus)
		}
		for _, card := range receipt.Cards {
			tally.Cards++
			rarity := strings.ToUpper(strings.TrimSpace(card.Rarity))
			if rarity == "" {
				rarity = "未标注"
			}
			tally.Rarity[rarity]++
			if name := strings.TrimSpace(card.Name); name != "" {
				tally.Names = append(tally.Names, name)
			}
		}
	}
	return summarizePlayletDraw(tally), nil
}

// summarizePlayletDraw 把抽卡结果汇总成执行日志里的「说明」。
// 参数/返回：tally 为汇总数据；返回一句话（不含换行，日志和计划列表都用它）。
// 失败场景：无。
// 副作用：无。
func summarizePlayletDraw(tally playletDrawTally) string {
	if tally.Cards == 0 {
		if tally.Stopped != "" {
			return "抽卡未执行：" + tally.Stopped
		}
		return "抽卡未执行"
	}
	parts := []string{
		fmt.Sprintf("抽卡 %d 次（%d 次请求）", tally.Cards, tally.Rounds),
	}
	if len(tally.Names) > 0 {
		// 卡名最多列 3 个，剩下的用「等 N 张」收口，避免日志一行过长。
		shown := tally.Names
		suffix := ""
		if len(shown) > 3 {
			suffix = fmt.Sprintf(" 等 %d 张", len(shown))
			shown = shown[:3]
		}
		parts = append(parts, "获得："+strings.Join(shown, "、")+suffix)
	}
	if len(tally.Rarity) > 0 {
		order := []string{"UR", "SSR", "SR", "R", "N"}
		rarityParts := make([]string, 0, len(tally.Rarity))
		for _, rarity := range order {
			if count := tally.Rarity[rarity]; count > 0 {
				rarityParts = append(rarityParts, fmt.Sprintf("%s×%d", rarity, count))
			}
		}
		for rarity, count := range tally.Rarity {
			if count <= 0 || containsString(order, rarity) {
				continue
			}
			rarityParts = append(rarityParts, fmt.Sprintf("%s×%d", rarity, count))
		}
		if len(rarityParts) > 0 {
			parts = append(parts, "稀有度 "+strings.Join(rarityParts, "、"))
		}
	}
	if tally.Spent > 0 {
		parts = append(parts, "消耗积分 "+formatTaskAmount(tally.Spent))
	}
	if tally.Remaining > 0 {
		parts = append(parts, "剩余积分 "+formatTaskAmount(tally.Remaining))
	}
	summary := strings.Join(parts, "，")
	if tally.Stopped != "" {
		summary += "；" + tally.Stopped
	}
	return summary
}

// containsString 判断切片里是否有指定值（稀有度排序去重用）。
func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
