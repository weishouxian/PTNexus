package sitetask

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现「今日任务执行情况」：页面顶部一行数字 —— 今天要跑几个任务、
// 成了几个、败了几个、还剩几个、下一个几点执行。
//
// 为什么以「计划」为单位而不是以「日志条数」为单位：用户的口径是任务清单
//（今天这 8 个任务跑到什么程度了），而一个按小时跑的计划一天会写十几条日志，
// 按日志计数会把「8 个任务」变成「30 次执行」，看的人反而不知道还剩哪些没做。
// 所以同一个计划当天跑多轮时以最后一条日志为准（与签到日汇总同口径）。

// TaskDayBrief 是今日任务执行情况里的一条任务记录。
type TaskDayBrief struct {
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	TaskID   string `json:"task_id"`
	TaskName string `json:"task_name"`
	// Status: success（含站点已领取这类跳过）/ failed / pending
	Status  string `json:"status"`
	Message string `json:"message"`
	// At 是今天最后一次执行时间（待执行时为空）。
	At string `json:"at"`
	// NextRunAt 是该计划的下次执行时间（待执行时前端用它提示「几点跑」）。
	NextRunAt string `json:"next_run_at"`
}

// TaskDaySummary 是某一天的自动领取任务汇总（页面顶部横条直接消费）。
type TaskDaySummary struct {
	Date string `json:"date"`
	// Total = Success + Failed + Pending，口径是「今天有排期或有当天执行记录的计划数」。
	Total   int `json:"total"`
	Success int `json:"success"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`

	SuccessTasks []TaskDayBrief `json:"success_tasks"`
	FailedTasks  []TaskDayBrief `json:"failed_tasks"`
	PendingTasks []TaskDayBrief `json:"pending_tasks"`

	// NextRunAt 是全部已启用计划里最早的下次执行时间（完整时间戳）。
	NextRunAt string `json:"next_run_at"`
	// NextRunLabel 是给横条直接显示的时间（今天只显示 HH:mm，跨天带日期）。
	NextRunLabel string `json:"next_run_label"`

	// Text 是直出的一句话：今日需执行 8 个任务，成功 5 个，失败 1 个，待执行 2 个，下一个任务 13:30
	Text        string `json:"text"`
	GeneratedAt string `json:"generated_at"`
}

// emptyTaskDaySummary 返回一个字段齐全的空汇总（前端不用判空数组）。
func emptyTaskDaySummary(date string) TaskDaySummary {
	return TaskDaySummary{
		Date:         date,
		SuccessTasks: []TaskDayBrief{},
		FailedTasks:  []TaskDayBrief{},
		PendingTasks: []TaskDayBrief{},
	}
}

// TaskSummary 汇总某一天的自动领取任务执行情况（day 为空表示今天）。
// 参数/返回：day 为 "YYYY-MM-DD"；返回计数、任务清单、下一个执行时间与一句话结论。
// 失败场景：日期格式非法、读取计划或日志失败。
// 副作用：无（只读）。
func (s *Service) TaskSummary(day string) (TaskDaySummary, error) {
	now := time.Now().In(taskLocation())
	date := strings.TrimSpace(day)
	if date == "" {
		date = now.Format("2006-01-02")
	}
	if _, err := time.ParseInLocation("2006-01-02", date, taskLocation()); err != nil {
		return TaskDaySummary{}, fmt.Errorf("日期格式必须是 YYYY-MM-DD")
	}
	if s == nil || s.configRepo == nil {
		return emptyTaskDaySummary(date), nil
	}
	configs, err := s.configRepo.List()
	if err != nil {
		return TaskDaySummary{}, err
	}
	// 签到计划已下线：历史行不进今日汇总（既不占「需执行」，也不占「下一任务」）。
	configs = excludeSigninPlans(configs)
	// 不按任务过滤：今日汇总要的是全部计划的当天记录，而 ListLogsBetween 不分页，
	// 用 QueryLogs 会撞上 200 条上限（按小时跑的计划一天就能写满）。
	logs, err := s.configRepo.ListLogsBetween("", date+" 00:00:00", date+" 23:59:59")
	if err != nil {
		return TaskDaySummary{}, err
	}
	summary := buildTaskDaySummary(date, configs, logs, now)
	summary.GeneratedAt = formatTaskTime(now)
	return summary, nil
}

// taskLogKey 把「站点 + 任务」拼成日志与计划的匹配键（与库里唯一索引同口径）。
func taskLogKey(siteCode, taskID string) string {
	return strings.ToLower(strings.TrimSpace(siteCode)) + "|" + strings.TrimSpace(taskID)
}

// taskBriefStatus 把一条当天日志归一成 success / failed / pending 三档。
// 参数/返回：entry 为当天最后一条日志，hasLog 表示是否真的有记录；返回状态与展示文案。
// 失败场景：无。
// 副作用：无。
//
// 口径：
//   - success / fail 直接对应；
//   - skip 要看原因：「已领取 / 已认领」是站点侧已经到位，算成功（与签到里「已签到」同处理）；
//     「任务进行中 / 状态未识别」还没结论，留在待执行里等下一轮；
//   - 没有当天日志 → 待执行。
func taskBriefStatus(entry repository.SiteTaskLog, hasLog bool) (string, string) {
	if !hasLog {
		return "pending", "今日尚未执行"
	}
	switch entry.Status {
	case "success":
		return "success", firstNonEmptyText(entry.Message, "执行成功")
	case "fail":
		return "failed", firstNonEmptyText(entry.Message, "执行失败")
	case "skip":
		for _, keyword := range []string{"已领取", "已领过", "已认领"} {
			if strings.Contains(entry.Message, keyword) {
				return "success", entry.Message
			}
		}
		return "pending", firstNonEmptyText(entry.Message, "等待下一次执行")
	default:
		return "pending", firstNonEmptyText(entry.Message, "今日尚未执行")
	}
}

// planNextRun 取计划的下次执行时间（库里为空时按公式现算）。
// 参数/返回：config 计划，now 当前时间；返回 "YYYY-MM-DD HH:mm:ss"（算不出来时为空）。
// 失败场景：无（基准时间非法/间隔非法时返回空串，调用方跳过）。
// 副作用：无。
func planNextRun(config repository.SiteTaskConfig, now time.Time) string {
	if next := strings.TrimSpace(config.NextRunAt); next != "" {
		return next
	}
	if strings.TrimSpace(config.FirstRunAt) == "" {
		return ""
	}
	next, _, err := resolveNextRun(config.FirstRunAt, config.IntervalValue, config.IntervalUnit, config.DelayMinutes, config.RunsDone, now)
	if err != nil {
		return ""
	}
	return next
}

// nextRunLabel 把下次执行时间转成横条上的一句话。
// 参数/返回：next 为完整时间串，now 当前时间；返回 "13:30" / "明天 13:30" / "12-06 13:30"。
// 失败场景：时间串非法时返回空串。
// 副作用：无。
func nextRunLabel(next string, now time.Time) string {
	parsed, ok := parseTaskTime(next)
	if !ok {
		return ""
	}
	local := parsed.In(taskLocation())
	today := now.In(taskLocation())
	// 已到点但调度器还没巡检到（10 分钟宽限内）：写成具体时刻会显示成一个过去的时间，
	// 对用户来说等价于「马上就跑」。
	if !local.After(today) {
		return "即将执行"
	}
	clock := local.Format("15:04")
	switch {
	case local.Format("2006-01-02") == today.Format("2006-01-02"):
		return clock
	case local.Format("2006-01-02") == today.AddDate(0, 0, 1).Format("2006-01-02"):
		return "明天 " + clock
	default:
		return local.Format("01-02") + " " + clock
	}
}

// buildTaskDaySummary 由计划列表 + 当天日志算出今日汇总（纯函数，便于单测）。
// 参数/返回：date 统计日期，configs 全部计划，logs 当天全部日志（时间升序），now 当前时间。
// 失败场景：无。
// 副作用：无。
//
// 哪些计划算「今天要执行」：
//   - 已启用，且（今天有执行记录 / 下次执行在今天 / 基准时间在今天）；
//   - 已停用但今天有执行记录（今天确实跑过，不该从统计里凭空消失）。
//
// 这条规则的意义：明天才开始跑的计划不会把「今日需执行」撑大，
// 而按天跑、今天已经跑完的计划（下次执行已经排到明天）仍会留在今天的清单里。
func buildTaskDaySummary(date string, configs []repository.SiteTaskConfig, logs []repository.SiteTaskLog, now time.Time) TaskDaySummary {
	summary := emptyTaskDaySummary(date)
	latest := make(map[string]repository.SiteTaskLog, len(logs))
	for _, entry := range logs {
		key := taskLogKey(entry.SiteCode, entry.TaskID)
		if key == "|" {
			continue
		}
		// 日志按时间升序返回，直接覆盖即为「当天最后一条」。
		latest[key] = entry
	}

	nextRunAt := ""
	for _, config := range configs {
		key := taskLogKey(config.SiteCode, config.TaskID)
		entry, hasLog := latest[key]
		nextRun := planNextRun(config, now)
		dueToday := hasLog || (config.Enabled && (strings.HasPrefix(nextRun, date) || strings.HasPrefix(config.FirstRunAt, date)))
		if !dueToday {
			continue
		}

		status, message := taskBriefStatus(entry, hasLog)
		brief := TaskDayBrief{
			SiteCode:  config.SiteCode,
			Nickname:  firstNonEmptyText(config.Nickname, config.SiteCode),
			TaskID:    config.TaskID,
			TaskName:  firstNonEmptyText(config.TaskName, config.TaskID),
			Status:    status,
			Message:   message,
			NextRunAt: nextRun,
		}
		if hasLog {
			brief.At = entry.CreatedAt
		}
		switch status {
		case "success":
			summary.SuccessTasks = append(summary.SuccessTasks, brief)
		case "failed":
			summary.FailedTasks = append(summary.FailedTasks, brief)
		default:
			summary.PendingTasks = append(summary.PendingTasks, brief)
		}

		// 下一个执行时间只看已启用的计划：停用的计划不会再跑，不能出现在横条上。
		// 允许 scheduleGrace 内的「刚过点」也算下一个：调度器下一轮巡检就会跑它，
		// 若直接排除，横条会显示成更晚的那个任务，看起来像「这个任务被跳过了」。
		if !config.Enabled || nextRun == "" {
			continue
		}
		parsed, ok := parseTaskTime(nextRun)
		if !ok || !parsed.Add(scheduleGrace).After(now) {
			continue
		}
		if nextRunAt == "" || nextRun < nextRunAt {
			nextRunAt = nextRun
		}
	}

	// 待执行按「快到点」排前面，已完成的按「最近跑过」排前面，用户最关心的是这几条。
	sort.SliceStable(summary.PendingTasks, func(i, j int) bool {
		left, right := summary.PendingTasks[i], summary.PendingTasks[j]
		if left.NextRunAt != right.NextRunAt {
			return left.NextRunAt < right.NextRunAt
		}
		return left.Nickname < right.Nickname
	})
	sortByRunDesc := func(items []TaskDayBrief) {
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].At != items[j].At {
				return items[i].At > items[j].At
			}
			return items[i].Nickname < items[j].Nickname
		})
	}
	sortByRunDesc(summary.SuccessTasks)
	sortByRunDesc(summary.FailedTasks)

	summary.Success = len(summary.SuccessTasks)
	summary.Failed = len(summary.FailedTasks)
	summary.Pending = len(summary.PendingTasks)
	summary.Total = summary.Success + summary.Failed + summary.Pending
	summary.NextRunAt = nextRunAt
	summary.NextRunLabel = nextRunLabel(nextRunAt, now)
	summary.Text = taskSummaryText(summary)
	return summary
}

// taskSummaryText 把汇总拼成一句话（页面顶部直接显示，不再由前端拼文案）。
// 参数/返回：summary 为汇总；返回人话结论。
// 失败场景：无。
// 副作用：无。
func taskSummaryText(summary TaskDaySummary) string {
	if summary.Total == 0 {
		return "今日没有需要执行的任务计划"
	}
	parts := []string{
		fmt.Sprintf("今日需执行 %d 个任务", summary.Total),
		fmt.Sprintf("成功 %d 个", summary.Success),
		fmt.Sprintf("失败 %d 个", summary.Failed),
		fmt.Sprintf("待执行 %d 个", summary.Pending),
	}
	if summary.NextRunLabel != "" {
		parts = append(parts, "下一个任务 "+summary.NextRunLabel)
	} else if summary.Pending == 0 {
		parts = append(parts, "今日任务已全部跑完")
	}
	return strings.Join(parts, "，")
}
