package sitetask

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现「每日签到」的两件运营级工作：
//  1. 一键给所有「确认有签到页」的站点建每日签到计划（默认 08:00，随机延后 10 分钟）；
//  2. 汇总某一天哪些站点签成了、哪些失败了、哪些还没签。
//
// 为什么随机延后：几十个站同时 08:00:00 发请求，既容易被站点风控记账，
// 也会把容器的出口连接一瞬间打满。延后值落进每条计划自己的基准时间里
//（而不是用计划的 delay_minutes）——delay_minutes 是「每轮累计」的语义，
// 按天跑会每天再往后飘 10 分钟，一个月后签到时间就漂到下午去了。

const (
	// 一键建签到的默认基准点（与用户口径一致：每天 8 点）。
	defaultSigninHour   = 8
	defaultSigninMinute = 0
	// 默认随机延后窗口（分钟）。
	defaultSigninJitterMinutes = 10
	// 随机延后的上限：超过三小时就不叫「延后」了，等于把签到挪到别的时段。
	maxSigninJitterMinutes = 180
)

// SigninPlanBatchInput 是「一键建签到计划」的入参（全部可选，缺省走默认值）。
//
// Hour / Minute / JitterMinutes 用指针：空 body 时零值 0 会被当成「每天 0 点」，
// 而用户要的默认是 08:00 —— 只有 nil 才能区分「没传」和「传了 0」。
type SigninPlanBatchInput struct {
	Hour   *int `json:"hour"`
	Minute *int `json:"minute"`
	// JitterMinutes 是各站点之间打散的随机窗口（0 表示所有站点同一时刻执行）。
	JitterMinutes *int `json:"jitter_minutes"`
	// Overwrite 为 true 时连已有计划一起重置（重新按今天的时间点排期）。
	Overwrite bool `json:"overwrite"`
	// Enabled 缺省为 true；传 false 表示建好但先不启用。
	Enabled *bool `json:"enabled"`
	// Sites 为空表示处理全部站点；传了则只给这批站点建计划（前端「选中站点自动签到」）。
	// 未在列表里的站点直接跳过，不算失败——用户只勾了几个站，其余站本来就不该动。
	Sites []string `json:"sites"`
}

// SigninPlanIssue 是一条「没能建计划」的站点记录。
type SigninPlanIssue struct {
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	Reason   string `json:"reason"`
}

// SigninPlanBatchResult 是「一键建签到计划」的结论，前端据此给一句人话。
type SigninPlanBatchResult struct {
	Created int `json:"created"`
	Updated int `json:"updated"`
	// Kept 是已有签到计划、本次未动的站点数。
	Kept int `json:"kept"`
	// NoSupport 是没有配置签到页的站点数（signin_targets.go 清单里没有）。
	NoSupport int `json:"no_support"`
	// NoCookie 是没配 Cookie、无法签到的站点数。
	NoCookie int               `json:"no_cookie"`
	Failed   []SigninPlanIssue `json:"failed"`
	// WindowStart / WindowEnd 是这一批计划实际落在的时间区间（含随机延后）。
	WindowStart string `json:"window_start"`
	WindowEnd   string `json:"window_end"`
	Message     string `json:"message"`
}

// nextSigninRunTime 算出「下一天的基准点 + 随机延后」的绝对时间。
// 参数/返回：now 当前时间，hour/minute 基准点，jitterMinutes 随机窗口（分钟）；
// 返回晚于 now 的执行时间。
// 失败场景：无（参数越界由调用方归一）。
// 副作用：使用全局随机源取延后秒数。
func nextSigninRunTime(now time.Time, hour, minute, jitterMinutes int) time.Time {
	loc := taskLocation()
	base := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, loc)
	if !base.After(now) {
		// 基准点已过（或正好是现在）：今天这次已经错过了，排到明天。
		base = base.AddDate(0, 0, 1)
	}
	if jitterMinutes <= 0 {
		return base
	}
	return base.Add(time.Duration(rand.Intn(jitterMinutes*60+1)) * time.Second)
}

// normalizeSigninBatchInput 归一化入参：没传的走默认（每天 08:00 + 随机延后 10 分钟），
// 越界值也退回默认，避免建出一批错时间的计划。
func normalizeSigninBatchInput(input SigninPlanBatchInput) (hour, minute, jitter int, enabled bool) {
	hour = defaultSigninHour
	if input.Hour != nil && *input.Hour >= 0 && *input.Hour <= 23 {
		hour = *input.Hour
	}
	minute = defaultSigninMinute
	if input.Minute != nil && *input.Minute >= 0 && *input.Minute <= 59 {
		minute = *input.Minute
	}
	jitter = defaultSigninJitterMinutes
	if input.JitterMinutes != nil {
		jitter = *input.JitterMinutes
		if jitter < 0 {
			jitter = 0
		}
		if jitter > maxSigninJitterMinutes {
			jitter = maxSigninJitterMinutes
		}
	}
	enabled = true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	return hour, minute, jitter, enabled
}

// AutoCreateSigninPlans 给「已配置签到页」的站点建每日签到计划。
//
// 参数/返回：input 见 SigninPlanBatchInput；返回建/更新/跳过的数量与一点说明。
// input.Sites 非空时只处理这批站点（选中站点自动签到），空表示全部站点。
// 失败场景：服务或仓储未初始化、写库失败（逐条记进 Failed，不中断整批）。
// 副作用：写入 site_task_configs（task_id 固定为 builtin:signin）。
//
// 只处理签到清单（signin_targets.go）里有的站点：清单里没有的站点没有签到动作，
// 给它们建计划只会每天刷一条「未配置签到页」。
func (s *Service) AutoCreateSigninPlans(input SigninPlanBatchInput) (SigninPlanBatchResult, error) {
	result := SigninPlanBatchResult{Failed: []SigninPlanIssue{}}
	if s == nil || s.configRepo == nil {
		return result, fmt.Errorf("自动领取任务服务未初始化")
	}
	hour, minute, jitter, enabled := normalizeSigninBatchInput(input)
	// 只给勾选的站点建计划：用站点代码小写集合过滤，空集合表示不限制。
	selected := make(map[string]bool, len(input.Sites))
	for _, code := range input.Sites {
		if key := strings.ToLower(strings.TrimSpace(code)); key != "" {
			selected[key] = true
		}
	}
	// 站点清单（含昵称/域名/凭据）是权威来源：签到能力不再依赖任务快照或历史探测结论。
	targets, err := s.credentialTargets()
	if err != nil {
		return result, err
	}

	now := time.Now().In(taskLocation())
	var earliest, latest time.Time
	for _, target := range targets {
		code := strings.TrimSpace(target.SiteCode)
		if code == "" {
			continue
		}
		key := strings.ToLower(code)
		// 只处理被勾选的站点：未勾选的站点保持原状（不动它们的计划）。
		if len(selected) > 0 && !selected[key] {
			continue
		}
		nickname := firstNonEmptyText(target.Nickname, code)
		if _, ok := signinSpecFor(code); !ok {
			result.NoSupport++
			continue
		}
		if target.Cookie == "" {
			result.NoCookie++
			continue
		}
		existing, err := s.configRepo.Get(code, builtinSigninTaskID)
		if err != nil {
			result.Failed = append(result.Failed, SigninPlanIssue{SiteCode: code, Nickname: nickname, Reason: err.Error()})
			continue
		}
		if existing.ID > 0 && !input.Overwrite {
			result.Kept++
			continue
		}

		first := nextSigninRunTime(now, hour, minute, jitter)
		config := existing
		config.SiteCode = code
		config.Nickname = nickname
		config.BaseURL = firstNonEmptyText(target.BaseURL, config.BaseURL)
		config.TaskID = builtinSigninTaskID
		config.TaskName = "每日签到"
		config.Enabled = enabled
		config.FirstRunAt = formatTaskTime(first)
		config.IntervalValue = 1
		config.IntervalUnit = intervalUnitDay
		// 延后已经揉进 first_run_at：这里必须留 0，否则每天的签到时间会继续向后漂。
		config.DelayMinutes = 0
		config.RetryIntervalMinutes = defaultRetryIntervalMinutes
		config.RetryMax = defaultRetryMax
		config.RunsDone = 0
		config.RetryCount = 0
		config.NextRunAt = ""
		if enabled {
			next, runs, err := resolveNextRun(config.FirstRunAt, config.IntervalValue, config.IntervalUnit, config.DelayMinutes, 0, now)
			if err != nil {
				result.Failed = append(result.Failed, SigninPlanIssue{SiteCode: code, Nickname: nickname, Reason: err.Error()})
				continue
			}
			config.NextRunAt = next
			config.RunsDone = runs
		}
		if err := s.configRepo.Save(config); err != nil {
			result.Failed = append(result.Failed, SigninPlanIssue{SiteCode: code, Nickname: nickname, Reason: err.Error()})
			continue
		}
		if existing.ID > 0 {
			result.Updated++
		} else {
			result.Created++
		}
		if earliest.IsZero() || first.Before(earliest) {
			earliest = first
		}
		if latest.IsZero() || first.After(latest) {
			latest = first
		}
	}
	if !earliest.IsZero() {
		result.WindowStart = formatTaskTime(earliest)
		result.WindowEnd = formatTaskTime(latest)
	}
	result.Message = signinBatchMessage(result, hour, minute, jitter)
	logx.Infof(logModule, "一键建签到计划 created=%d updated=%d kept=%d no_support=%d no_cookie=%d failed=%d window=%s~%s",
		result.Created, result.Updated, result.Kept, result.NoSupport, result.NoCookie, len(result.Failed),
		result.WindowStart, result.WindowEnd)
	return result, nil
}

// signinBatchMessage 把批量建计划的结果拼成一句人话（前端直接弹这条）。
func signinBatchMessage(result SigninPlanBatchResult, hour, minute, jitter int) string {
	clock := fmt.Sprintf("%02d:%02d", hour, minute)
	window := clock
	if jitter > 0 {
		window = fmt.Sprintf("%s–%s 随机", clock, time.Date(2000, 1, 1, hour, minute+jitter, 0, 0, time.UTC).Format("15:04"))
	}
	var parts []string
	if result.Created > 0 || result.Updated > 0 {
		parts = append(parts, fmt.Sprintf("已设置 %d 个签到计划（每天 %s 执行）", result.Created+result.Updated, window))
	}
	if result.Kept > 0 {
		parts = append(parts, fmt.Sprintf("保留 %d 个已有计划", result.Kept))
	}
	if result.NoSupport > 0 {
		parts = append(parts, fmt.Sprintf("跳过 %d 个未配置签到页的站点", result.NoSupport))
	}
	if result.NoCookie > 0 {
		parts = append(parts, fmt.Sprintf("%d 个站点未配置 Cookie", result.NoCookie))
	}
	if len(result.Failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d 个站点写入失败", len(result.Failed)))
	}
	if len(parts) == 0 {
		return "没有可建计划的站点：签到入口在 signin_targets.go 的清单里配置"
	}
	return strings.Join(parts, "，")
}

// SigninSiteBrief 是日汇总里的一条站点记录。
type SigninSiteBrief struct {
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	// Status: signed（今天签成了，含「今日已签到」）/ failed（执行报错）/ pending（还没签）
	Status  string `json:"status"`
	Message string `json:"message"`
	At      string `json:"at"`
}

// SigninDaySummary 是某一天的签到汇总（前端顶部横条直接消费）。
type SigninDaySummary struct {
	Date string `json:"date"`
	// Total 是参与统计的站点数（= 已配置签到页的站点数）。
	Total   int `json:"total"`
	Success int `json:"success"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`

	SuccessSites []SigninSiteBrief `json:"success_sites"`
	FailedSites  []SigninSiteBrief `json:"failed_sites"`
	PendingSites []SigninSiteBrief `json:"pending_sites"`

	// Text 是直出的一句话，例如「签到成功 10 个站，失败 2 个站（织梦、星陨阁）」。
	Text        string `json:"text"`
	GeneratedAt string `json:"generated_at"`
}

// SigninSummary 汇总某一天的签到结果（day 为空表示今天）。
//
// 参数/返回：day 为 "YYYY-MM-DD"；返回汇总结论。
// 失败场景：日期格式非法、仓储查询失败。
// 副作用：无（只读）。
func (s *Service) SigninSummary(day string) (SigninDaySummary, error) {
	if s == nil || s.stateRepo == nil {
		return SigninDaySummary{}, nil
	}
	now := time.Now().In(taskLocation())
	date := strings.TrimSpace(day)
	if date == "" {
		date = now.Format("2006-01-02")
	}
	if _, err := time.ParseInLocation("2006-01-02", date, taskLocation()); err != nil {
		return SigninDaySummary{}, fmt.Errorf("日期格式必须是 YYYY-MM-DD")
	}
	states, err := s.signinStates()
	if err != nil {
		return SigninDaySummary{}, err
	}
	var logs []repository.SiteTaskLog
	if s.configRepo != nil {
		items, err := s.configRepo.ListLogsBetween(builtinSigninTaskID, date+" 00:00:00", date+" 23:59:59")
		if err != nil {
			return SigninDaySummary{}, err
		}
		logs = items
	}
	summary := buildSigninDaySummary(date, states, logs)
	summary.GeneratedAt = formatTaskTime(now)
	return summary, nil
}

// signinStates 汇总「已配置签到页」站点的签到状态（站点清单 + 任务快照 + 历史结果）。
//
// 参数/返回：返回每个已配置签到页的站点一行；未配置的站点不进汇总。
// 失败场景：读取站点或任务快照失败。
// 副作用：无（只读）。
//
// 为什么以站点清单为主：签到能力由 signin_targets.go 静态决定，
// 站点清单才是全量来源；能力表/任务快照只提供「上次签到时间、最近结果」这类历史状态。
func (s *Service) signinStates() ([]repository.SiteTaskState, error) {
	targets, err := s.credentialTargets()
	if err != nil {
		return nil, err
	}
	statesByCode := map[string]repository.SiteTaskState{}
	if s.stateRepo != nil {
		items, err := s.stateRepo.List()
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			statesByCode[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
		}
	}
	caps := map[string]repository.SiteSigninCap{}
	if s.capRepo != nil {
		if items, err := s.capRepo.List(); err == nil {
			for _, item := range items {
				caps[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
			}
		} else {
			logx.Warnf(logModule, "读取签到能力表失败 err=%v", err)
		}
	}
	rows := make([]repository.SiteTaskState, 0, len(targets))
	for _, target := range targets {
		key := strings.ToLower(strings.TrimSpace(target.SiteCode))
		state := statesByCode[key]
		state.SiteCode = target.SiteCode
		state.Nickname = firstNonEmptyText(target.Nickname, state.Nickname, target.SiteCode)
		state.SigninSupport = signinSupportOf(target.SiteCode)
		if cap, ok := caps[key]; ok {
			state.SigninStatus = firstNonEmptyText(cap.Status, state.SigninStatus)
			state.SigninMessage = firstNonEmptyText(cap.Message, state.SigninMessage)
			state.SigninCheckedAt = firstNonEmptyText(cap.CheckedAt, state.SigninCheckedAt)
			state.SigninLastAt = firstNonEmptyText(cap.LastSignAt, state.SigninLastAt)
		}
		if state.SigninSupport != signinSupportAttendance {
			state.SigninStatus = signinStatusUnknown
		}
		rows = append(rows, state)
	}
	return rows, nil
}

// buildSigninDaySummary 由站点快照 + 当天执行日志算出汇总（纯函数，便于单测）。
func buildSigninDaySummary(date string, states []repository.SiteTaskState, logs []repository.SiteTaskLog) SigninDaySummary {
	summary := SigninDaySummary{
		Date:         date,
		SuccessSites: []SigninSiteBrief{},
		FailedSites:  []SigninSiteBrief{},
		PendingSites: []SigninSiteBrief{},
	}
	// 同一站点一天可能跑多轮（失败重试）：以最后一条为准。
	latest := make(map[string]repository.SiteTaskLog, len(logs))
	for _, item := range logs {
		latest[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
	}

	for _, state := range states {
		if strings.TrimSpace(state.SigninSupport) != signinSupportAttendance {
			continue
		}
		code := strings.TrimSpace(state.SiteCode)
		if code == "" {
			continue
		}
		brief := SigninSiteBrief{
			SiteCode: code,
			Nickname: firstNonEmptyText(state.Nickname, code),
		}
		if entry, ok := latest[strings.ToLower(code)]; ok && entry.CreatedAt >= date {
			switch {
			case entry.Status == "success":
				brief.Status = "signed"
				brief.Message = firstNonEmptyText(entry.Message, "签到成功")
				brief.At = entry.CreatedAt
			case entry.Status == "fail":
				brief.Status = "failed"
				brief.Message = firstNonEmptyText(entry.Message, "签到失败")
				brief.At = entry.CreatedAt
			case entry.Status == "browser":
				// 不是失败：站点没拒绝，只是 Turnstile 这类验证服务端过不去，已交给浏览器扩展。
				brief.Status = "pending"
				brief.Message = firstNonEmptyText(entry.Message, "需浏览器代签")
				brief.At = entry.CreatedAt
			case strings.Contains(entry.Message, "已签"):
				// 站点自己就显示今天签过了：对用户来说和签成功一样，不该算失败。
				brief.Status = "signed"
				brief.Message = entry.Message
				brief.At = entry.CreatedAt
			default:
				brief.Status = "pending"
				brief.Message = firstNonEmptyText(entry.Message, "今日尚未签到")
			}
		} else if state.SigninStatus == signinStatusSigned && strings.HasPrefix(strings.TrimSpace(state.SigninLastAt), date) {
			// 没有当天日志（例如手动签到但没建计划）：看快照里的「上次签到时间」。
			brief.Status = "signed"
			brief.Message = "今日已签到"
			brief.At = state.SigninLastAt
		} else {
			brief.Status = "pending"
			brief.Message = "今日尚未签到"
		}

		switch brief.Status {
		case "signed":
			summary.SuccessSites = append(summary.SuccessSites, brief)
		case "failed":
			summary.FailedSites = append(summary.FailedSites, brief)
		default:
			summary.PendingSites = append(summary.PendingSites, brief)
		}
	}

	sortBriefs := func(items []SigninSiteBrief) {
		sort.SliceStable(items, func(i, j int) bool {
			return items[i].Nickname < items[j].Nickname
		})
	}
	sortBriefs(summary.SuccessSites)
	sortBriefs(summary.FailedSites)
	sortBriefs(summary.PendingSites)

	summary.Total = len(summary.SuccessSites) + len(summary.FailedSites) + len(summary.PendingSites)
	summary.Success = len(summary.SuccessSites)
	summary.Failed = len(summary.FailedSites)
	summary.Pending = len(summary.PendingSites)
	summary.Text = signinSummaryText(summary)
	return summary
}

// signinSummaryText 把汇总拼成一句话（形如「签到成功 10 个站，失败 2 个站（织梦、星陨阁）」）。
// 失败站点最多点 8 个名字，再多就写「等 N 站」，否则一条横幅会占满整行。
func signinSummaryText(summary SigninDaySummary) string {
	if summary.Total == 0 {
		return "还没有可签到的站点：签到入口由 signin_targets.go 的清单决定"
	}
	parts := []string{fmt.Sprintf("签到成功 %d 个站", summary.Success)}
	if summary.Failed > 0 {
		names := make([]string, 0, len(summary.FailedSites))
		for _, site := range summary.FailedSites {
			names = append(names, site.Nickname)
		}
		if len(names) > 8 {
			names = append(names[:8], fmt.Sprintf("等 %d 站", len(summary.FailedSites)))
		}
		parts = append(parts, fmt.Sprintf("失败 %d 个站（%s）", summary.Failed, strings.Join(names, "、")))
	}
	if summary.Pending > 0 {
		parts = append(parts, fmt.Sprintf("待签到 %d 个站", summary.Pending))
	}
	return strings.Join(parts, "，")
}
