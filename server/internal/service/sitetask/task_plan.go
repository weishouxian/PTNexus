package sitetask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现「任务级」自动领取：计划挂在（站点 + 任务）上，而不是整个站点。
//
// 为什么从站点级改成任务级：一个站点通常有好几个任务，节奏并不一样
//（每日签到的任务按天、限时任务按小时）。站点级只能存一套基准时间，
// 用户实际想控制的是「这个任务每隔多久试一次」。

// TaskPlanRow 是「已设置任务」列表的一行：计划 + 站点侧当前状态。
type TaskPlanRow struct {
	ID       int64  `json:"id"`
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	TaskID   string `json:"task_id"`
	TaskName string `json:"task_name"`

	Enabled       bool   `json:"enabled"`
	FirstRunAt    string `json:"first_run_at"`
	IntervalValue int    `json:"interval_value"`
	IntervalUnit  string `json:"interval_unit"`
	DelayMinutes  int    `json:"delay_minutes"`
	NextRunAt     string `json:"next_run_at"`

	// 失败重试策略：领取失败（不含「已领取」这类跳过）时按 retry_interval_minutes
	// 重试，最多 retry_max 次；retry_count 是当前这一轮已经重试的次数。
	RetryIntervalMinutes int `json:"retry_interval_minutes"`
	RetryMax             int `json:"retry_max"`
	RetryCount           int `json:"retry_count"`

	LastRunAt   string `json:"last_run_at"`
	LastStatus  string `json:"last_status"`
	LastMessage string `json:"last_message"`
	LastClaimed int    `json:"last_claimed"`

	// 站点侧任务状态（来自最近一次抓取快照，便于判断任务是否还在/是否还能领）。
	TaskStatus     string `json:"task_status"`
	TaskStatusText string `json:"task_status_text"`
	TaskReward     string `json:"task_reward"`
	TaskProgress   string `json:"task_progress"`
	// TaskRequirement 是站点的任务指标（表格里的「指标/要求」列，如「发种增量: 2000」）。
	// 计划列表只看任务名时看不出这个任务到底要做什么，指标要跟着一起显示。
	TaskRequirement string `json:"task_requirement"`
	TaskFound       bool   `json:"task_found"`

	// Running 表示该站点正在执行（同一站点同一时刻只跑一轮）。
	Running bool `json:"running"`
}

// TaskPlanInput 是前端提交的单任务计划。
type TaskPlanInput struct {
	Site          string `json:"site"`
	SiteCode      string `json:"site_code"`
	TaskID        string `json:"task_id"`
	TaskName      string `json:"task_name"`
	Enabled       bool   `json:"enabled"`
	FirstRunAt    string `json:"first_run_at"`
	IntervalValue int    `json:"interval_value"`
	IntervalUnit  string `json:"interval_unit"`
	DelayMinutes  int    `json:"delay_minutes"`
	// RetryIntervalMinutes / RetryMax 是失败重试策略；RetryMax=0 表示不重试。
	RetryIntervalMinutes int `json:"retry_interval_minutes"`
	RetryMax             int `json:"retry_max"`
	// RunNow 对应前端「此刻」开关：勾上时不需要开始时间，保存后立刻执行第 1 次。
	// 即使没勾，只要提交的开始时间已经到点（或落在 10 秒内），也按立即执行处理。
	RunNow bool `json:"run_now"`
}

// SiteCodeValue 返回前端可能写在两个字段里的站点代码。
func (i TaskPlanInput) SiteCodeValue() string {
	return strings.TrimSpace(firstNonEmptyText(i.SiteCode, i.Site))
}

// planKey 是任务在库里的稳定标识：有站点侧 id 用 id，没有则退回任务名。
// 参数/返回：task 为解析出的任务快照；返回非空字符串。
// 失败场景：无（名字也为空时返回 "name:" 前缀，由调用方再校验）。
// 副作用：无。
//
// 说明：部分站点的任务表格没有 id（纯 HTML 表格），这类只能按名字匹配，
// 名字变了就会认不出 —— 此时会记一条「任务页上找不到该任务」，用户重新设置即可。
func planKey(task Task) string {
	if id := strings.TrimSpace(task.ID); id != "" {
		return id
	}
	return "name:" + strings.TrimSpace(task.Name)
}

// planKeyOf 从库里存的 task_id 与 task_name 还原匹配键。
func planKeyOf(taskID, taskName string) string {
	trimmed := strings.TrimSpace(taskID)
	if trimmed != "" {
		return trimmed
	}
	return "name:" + strings.TrimSpace(taskName)
}

// taskRequirement 取任务快照里的「指标」文本。
//
// 为什么按列名找而不是按位置：各站的任务表列名不一样（星陨阁叫「指标」，
// 有的站叫「任务要求」「需求」），列顺序也不固定；按关键字取列名最稳。
// 「目标用户」也含「目标」二字，必须排除，否则指标会变成一长串等级列表。
func taskRequirement(task Task) string {
	// 繁体站把「指标」写成「考核指標」，两套写法都要认。
	for _, keyword := range []string{"指标", "指標", "任务要求", "任務要求", "要求", "需求", "任务内容", "任務內容"} {
		for _, key := range task.Columns {
			if strings.Contains(key, "用户") || !strings.Contains(key, keyword) {
				continue
			}
			if value := strings.TrimSpace(task.Fields[key]); value != "" {
				return truncateRunes(value, 120)
			}
		}
	}
	return ""
}

// ListTaskPlans 返回全部任务级计划（含根据公式现算的下次执行时间）。
// 参数/返回：无参数；返回按站点昵称 + 任务名排序的行。
// 失败场景：查询失败。
// 副作用：无（只读）。
func (s *Service) ListTaskPlans() ([]TaskPlanRow, error) {
	if s == nil || s.configRepo == nil {
		return []TaskPlanRow{}, nil
	}
	configs, err := s.configRepo.List()
	if err != nil {
		return nil, err
	}
	states := map[string]repository.SiteTaskState{}
	if s.stateRepo != nil {
		if items, err := s.stateRepo.List(); err == nil {
			for _, item := range items {
				states[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
			}
		}
	}
	// 签到能力在独立表里：计划列表判断「签到任务是否还在」必须用它，不能用任务快照的兼容列。
	caps := map[string]repository.SiteSigninCap{}
	if s.capRepo != nil {
		if items, err := s.capRepo.List(); err == nil {
			for _, item := range items {
				caps[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
			}
		}
	}

	now := time.Now()
	rows := make([]TaskPlanRow, 0, len(configs))
	for _, config := range configs {
		row := TaskPlanRow{
			ID:            config.ID,
			SiteCode:      config.SiteCode,
			Nickname:      firstNonEmptyText(config.Nickname, config.SiteCode),
			TaskID:        config.TaskID,
			TaskName:      config.TaskName,
			Enabled:       config.Enabled,
			FirstRunAt:    config.FirstRunAt,
			IntervalValue: config.IntervalValue,
			IntervalUnit:  config.IntervalUnit,
			DelayMinutes:  config.DelayMinutes,
			NextRunAt:     config.NextRunAt,
			LastRunAt:     config.LastRunAt,
			LastStatus:    config.LastStatus,
			LastMessage:   config.LastMessage,
			LastClaimed:   config.LastClaimed,
			Running:       s.isRunning(config.SiteCode),

			RetryIntervalMinutes: retryIntervalMinutesOrDefault(config.RetryIntervalMinutes),
			RetryMax:             retryMaxOrDefault(config.RetryMax),
			RetryCount:           config.RetryCount,
		}
		if row.IntervalValue <= 0 {
			row.IntervalValue = 1
		}
		if strings.TrimSpace(row.IntervalUnit) == "" {
			row.IntervalUnit = intervalUnitDay
		}
		// next_run_at 每次现算：库里的值可能是上一轮写的，配置改过但还没执行时也能显示正确时间。
		// 例外 1：库里那个时间已经到点（调度器下一轮巡检就会跑）就照原样显示 ——
		// 此时按公式重算会把它推到下一个周期，页面上看就像「第一次被跳过了」。
		// 例外 2：正在重试（RetryCount>0）期间下次时间是「现在 + 重试间隔」，
		// 不在正常序列上，按公式重算会把它显示成下一个正常周期。
		storedNext := strings.TrimSpace(row.NextRunAt)
		dueAlready := storedNext != "" && storedNext <= formatTaskTime(now)
		if row.Enabled && strings.TrimSpace(row.FirstRunAt) != "" && !dueAlready && config.RetryCount <= 0 {
			if next, _, err := resolveNextRun(row.FirstRunAt, row.IntervalValue, row.IntervalUnit, row.DelayMinutes, config.RunsDone, now); err == nil {
				row.NextRunAt = next
			}
		}
		if !row.Enabled {
			row.NextRunAt = ""
		}
		// 从站点快照里补当前状态（找不到说明任务可能已下架）。
		if state, ok := states[strings.ToLower(config.SiteCode)]; ok {
			key := planKeyOf(config.TaskID, config.TaskName)
			signin := signinSnapshotFor(caps[strings.ToLower(config.SiteCode)], state)
			// 内置动作（刮刮乐 / 每日签到）不在快照里，要靠 mergeSiteTasks 现拼才能匹配上。
			for _, task := range mergeSiteTasks(signin, state, decodeTasks(state.TasksJSON)) {
				if planKey(task) != key {
					continue
				}
				row.TaskFound = true
				row.TaskStatus = task.Status
				row.TaskStatusText = task.StatusText
				row.TaskReward = task.Reward
				row.TaskProgress = task.Progress
				row.TaskRequirement = taskRequirement(task)
				break
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// validateSigninPlan 在保存签到计划前按站点真实能力把关。
//
// 为什么要在保存时挡：不是所有站点都有签到。没配签到入口的站点在「站点任务」里连签到行都不展示，
// 正常点击进不来；这里挡的是直接调接口、以及站点改版后能力降级但旧计划还留着的情况 ——
// 否则用户会在列表里看到一个每天刷红的签到计划，却不知道是自己那个站根本没有签到。
func (s *Service) validateSigninPlan(target siteTarget, taskID string) error {
	if !isSigninPlan(taskID) {
		return nil
	}
	// 签到能力由静态清单决定（signin_targets.go）：清单里没有这个站就不允许建签到计划，
	// 免得计划每天跑一轮都只记「未配置签到页」。
	if _, ok := signinSpecFor(target.SiteCode); !ok {
		return fmt.Errorf("该站点未配置签到页，无法设置签到计划（请先在 signin_targets.go 里补充签到入口）")
	}
	return nil
}

// shouldRunImmediately 判断本次保存是否应该「立即执行第 1 次」。
// 参数/返回：enabled 是否启用，runNow 为前端「此刻」开关，firstRunAt 提交的开始时间，
// existing 为库里已有的计划（没有则 ID=0），now 为当前时间；返回 true 表示立刻跑一轮。
// 失败场景：无。
// 副作用：无（纯判断）。
//
// 口径：
//   - 「此刻」开关直接成立；
//   - 否则只认「开始时间被改到已到点（含 10 秒内）」：行内开关启停也走同一个保存接口，
//     若对未改动的旧基准时间（通常在几小时前）也判成立即执行，一开开关就会意外跑一轮。
func shouldRunImmediately(enabled, runNow bool, firstRunAt string, existing repository.SiteTaskConfig, now time.Time) bool {
	if !enabled {
		return false
	}
	if runNow {
		return true
	}
	parsed, ok := parseTaskTime(firstRunAt)
	if !ok {
		return false
	}
	changed := existing.ID == 0 || strings.TrimSpace(existing.FirstRunAt) != strings.TrimSpace(firstRunAt)
	return changed && !parsed.After(now.Add(immediateRunWindow))
}

// SaveTaskPlan 保存单个任务的自动领取计划。
// 参数/返回：input 为前端提交的配置；返回保存后的行。
// 失败场景：站点不存在/无凭据、参数非法、写库失败。
// 副作用：写入 site_task_configs 并重置轮次（改配置后按新基准重新计时）。
func (s *Service) SaveTaskPlan(input TaskPlanInput) (TaskPlanRow, error) {
	if s == nil || s.configRepo == nil {
		return TaskPlanRow{}, fmt.Errorf("自动领取任务服务未初始化")
	}
	code := input.SiteCodeValue()
	if code == "" {
		return TaskPlanRow{}, fmt.Errorf("缺少站点代码")
	}
	if strings.TrimSpace(input.TaskID) == "" && strings.TrimSpace(input.TaskName) == "" {
		return TaskPlanRow{}, fmt.Errorf("缺少任务标识")
	}
	target, err := s.findTarget(code)
	if err != nil {
		return TaskPlanRow{}, err
	}
	if target.Cookie == "" {
		return TaskPlanRow{}, fmt.Errorf("该站点未配置 Cookie，无法登录任务页")
	}

	interval := input.IntervalValue
	if interval <= 0 {
		interval = 1
	}
	unit := normalizeIntervalUnit(input.IntervalUnit)
	if err := validateSchedule(interval, unit, input.DelayMinutes); err != nil {
		return TaskPlanRow{}, err
	}
	// 重试次数为 0 表示不重试，此时仍把间隔写成默认值，保证「两列都为 0」只代表旧数据。
	retryMax := retryMaxOrDefault(input.RetryMax)
	retryInterval := retryIntervalMinutesOrDefault(input.RetryIntervalMinutes)
	if err := validateRetry(retryInterval, retryMax); err != nil {
		return TaskPlanRow{}, err
	}
	firstRunAt := strings.TrimSpace(input.FirstRunAt)
	if input.Enabled && firstRunAt == "" && !input.RunNow {
		return TaskPlanRow{}, fmt.Errorf("启用自动领取前请先设置开始时间（或打开「此刻」立即执行）")
	}
	if firstRunAt != "" {
		if _, ok := parseTaskTime(firstRunAt); !ok {
			return TaskPlanRow{}, fmt.Errorf("开始时间格式必须是 YYYY-MM-DD HH:mm:ss")
		}
	}

	taskID := strings.TrimSpace(input.TaskID)
	if taskID == "" {
		taskID = planKeyOf("", input.TaskName)
	}
	if err := s.validateSigninPlan(target, taskID); err != nil {
		return TaskPlanRow{}, err
	}
	config, err := s.configRepo.Get(target.SiteCode, taskID)
	if err != nil {
		return TaskPlanRow{}, err
	}

	// 「此刻」开关 / 开始时间被改到已到点（含 10 秒内）→ 立刻执行第 1 次。
	// 开始时间只允许设成将来，落到过去不报错而是折成立即执行，避免用户白填一遍表单。
	now := time.Now()
	immediate := shouldRunImmediately(input.Enabled, input.RunNow, firstRunAt, config, now)
	if immediate {
		// 基准时间归一成「现在」：第 1 次就是这次立即执行，之后按间隔推进。
		firstRunAt = formatTaskTime(now)
	}

	config.SiteCode = target.SiteCode
	config.Nickname = firstNonEmptyText(target.Nickname, config.Nickname)
	config.BaseURL = target.BaseURL
	config.TaskID = taskID
	config.TaskName = firstNonEmptyText(strings.TrimSpace(input.TaskName), config.TaskName)
	config.Enabled = input.Enabled
	config.FirstRunAt = firstRunAt
	config.IntervalValue = interval
	config.IntervalUnit = unit
	config.DelayMinutes = input.DelayMinutes
	config.RetryIntervalMinutes = retryInterval
	config.RetryMax = retryMax
	// 改配置即重置序列：用户改基准时间的意思就是「从新的时间点重新排期」。
	config.RunsDone = 0
	config.RetryCount = 0
	config.NextRunAt = ""
	if input.Enabled {
		if immediate {
			// 立即执行：下次时间就是现在，调度器下一轮巡检也能补上（本轮执行失败/被占用时兜底）。
			config.NextRunAt = firstRunAt
		} else {
			next, runs, err := resolveNextRun(firstRunAt, interval, unit, input.DelayMinutes, 0, now)
			if err != nil {
				return TaskPlanRow{}, err
			}
			config.NextRunAt = next
			config.RunsDone = runs
		}
	}
	if err := s.configRepo.Save(config); err != nil {
		return TaskPlanRow{}, err
	}
	if immediate {
		// 按「定时轮次」执行，而不是 manual：manual 不改排期，会让 next_run_at 一直停在现在，
		// 调度器每 30 秒就重跑一遍同一个任务。
		if err := s.runPlanOnce(target.SiteCode, taskID, "schedule"); err != nil {
			logx.Warnf(logModule, "计划已保存，但立即执行未启动 site=%s task=%s err=%v", target.SiteCode, taskID, err)
		}
	}

	rows, err := s.ListTaskPlans()
	if err != nil {
		return TaskPlanRow{}, err
	}
	for _, row := range rows {
		if strings.EqualFold(row.SiteCode, target.SiteCode) && strings.TrimSpace(row.TaskID) == taskID {
			return row, nil
		}
	}
	return TaskPlanRow{
		SiteCode:      target.SiteCode,
		Nickname:      target.Nickname,
		TaskID:        taskID,
		TaskName:      config.TaskName,
		Enabled:       config.Enabled,
		FirstRunAt:    config.FirstRunAt,
		IntervalValue: config.IntervalValue,
		IntervalUnit:  config.IntervalUnit,
		DelayMinutes:  config.DelayMinutes,
		NextRunAt:     config.NextRunAt,

		RetryIntervalMinutes: retryIntervalMinutesOrDefault(config.RetryIntervalMinutes),
		RetryMax:             retryMaxOrDefault(config.RetryMax),
		RetryCount:           config.RetryCount,
	}, nil
}

// RunTaskNow 立即执行单个任务（异步）。
// 参数/返回：siteCode 站点代码，taskID 任务标识；返回是否成功启动。
// 失败场景：计划不存在、站点无凭据（返回 error）。
// 副作用：后台抓取任务页、领取并写库/写日志。
func (s *Service) RunTaskNow(siteCode, taskID string) error {
	// 手动执行不改排期：用户点几次「立即执行」不该把计划序列带偏。
	return s.runPlanOnce(siteCode, taskID, "manual")
}

// runPlanOnce 以指定触发方式执行单个任务（异步）。
// 参数/返回：trigger 为 schedule / manual —— schedule 会按本次结果推进排期。
// 失败场景：计划不存在、站点无凭据、站点正在执行。
// 副作用：后台抓取任务页、领取、写库与日志。
func (s *Service) runPlanOnce(siteCode, taskID, trigger string) error {
	if s == nil || s.configRepo == nil {
		return fmt.Errorf("自动领取任务服务未初始化")
	}
	config, err := s.configRepo.Get(siteCode, taskID)
	if err != nil {
		return err
	}
	if config.ID == 0 {
		return fmt.Errorf("该任务还没有设置执行计划")
	}
	target, err := s.findTarget(config.SiteCode)
	if err != nil {
		return err
	}
	if target.Cookie == "" {
		return fmt.Errorf("该站点未配置 Cookie，无法登录任务页")
	}
	if !s.acquire(strings.ToLower(target.SiteCode)) {
		return fmt.Errorf("该站点正在执行，请稍后再试")
	}
	go func() {
		s.acquireSlot()
		defer func() {
			if recovered := recover(); recovered != nil {
				logx.Warnf(logModule, "执行任务 panic site=%s task=%s err=%v", target.Nickname, config.TaskID, recovered)
			}
			s.releaseSlot()
			s.release(strings.ToLower(target.SiteCode))
		}()
		ctx, cancel := context.WithTimeout(context.Background(), runTimeoutFor([]repository.SiteTaskConfig{config}))
		defer cancel()
		s.runTaskPlans(ctx, target, []repository.SiteTaskConfig{config}, trigger)
	}()
	return nil
}

// DeleteTaskPlan 删除单个任务的自动领取计划。
// 参数/返回：siteCode 站点代码，taskID 任务标识；返回 error 表示删除失败。
// 失败场景：计划不存在、站点正在执行（执行中删除会被本次结果回写成一条新计划）。
// 副作用：删除 site_task_configs 一行；站点、任务本身与执行日志都不受影响。
func (s *Service) DeleteTaskPlan(siteCode, taskID string) error {
	if s == nil || s.configRepo == nil {
		return fmt.Errorf("自动领取任务服务未初始化")
	}
	code := strings.TrimSpace(siteCode)
	id := strings.TrimSpace(taskID)
	if code == "" || id == "" {
		return fmt.Errorf("请指定站点与任务（site / task_id）")
	}
	config, err := s.configRepo.Get(code, id)
	if err != nil {
		return err
	}
	if config.ID == 0 {
		return fmt.Errorf("该任务还没有设置执行计划")
	}
	// 正在执行时不能删：finishPlan 会把结果写回同一行，删掉的计划会被重新创建。
	if s.isRunning(config.SiteCode) {
		return fmt.Errorf("该站点正在执行，请稍后再删除")
	}
	if err := s.configRepo.Delete(config.SiteCode, config.TaskID); err != nil {
		return err
	}
	logx.Infof(logModule, "已删除任务计划 site=%s task=%s", config.SiteCode, config.TaskID)
	return nil
}

// ListLogs 分页查询执行日志。
// 签到有独立的签到页与日汇总，执行日志页不展示 task_id=builtin:signin 的成功/跳过记录；
// 但签到失败要留在执行日志里让人看到（老卫 2026-12-31 要求）。
func (s *Service) ListLogs(query repository.SiteTaskLogQuery) (repository.SiteTaskLogPage, error) {
	if s == nil || s.configRepo == nil {
		return repository.SiteTaskLogPage{Items: []repository.SiteTaskLog{}}, nil
	}
	query.ExcludeTaskID = builtinSigninTaskID
	query.ExcludeTaskKeepStatus = signinLogStatusFail
	return s.configRepo.QueryLogs(query)
}

// ClearLogs 按条件清空执行日志，返回删除行数。
// 参数/返回：query 的条件全为空时清空整表；返回删除行数。
// 失败场景：仓储未就绪返回 0；删除失败返回错误。
// 副作用：删除 site_task_logs 行（不可恢复）。
func (s *Service) ClearLogs(query repository.SiteTaskLogQuery) (int64, error) {
	if s == nil || s.configRepo == nil {
		return 0, nil
	}
	// 清空时保留签到全部记录（含失败）：签到页/日汇总还要用，清空执行日志不动签到数据。
	query.ExcludeTaskID = builtinSigninTaskID
	query.ExcludeTaskKeepStatus = ""
	removed, err := s.configRepo.ClearLogs(query)
	if err != nil {
		return removed, err
	}
	logx.Infof(logModule, "清空执行日志 site=%s task_id=%s status=%s removed=%d",
		strings.TrimSpace(query.SiteCode), strings.TrimSpace(query.TaskID), strings.TrimSpace(query.Status), removed)
	return removed, nil
}

// DueTaskPlans 返回已到点（next_run_at <= now）且启用的任务计划，供调度器使用。
// 参数/返回：now 为当前时间；返回按 next_run_at 升序的计划列表。
// 失败场景：查询失败返回错误。
// 副作用：无（只读）。
func (s *Service) DueTaskPlans(now time.Time) ([]repository.SiteTaskConfig, error) {
	if s == nil || s.configRepo == nil {
		return nil, nil
	}
	configs, err := s.configRepo.ListEnabled()
	if err != nil {
		return nil, err
	}
	current := formatTaskTime(now)
	due := make([]repository.SiteTaskConfig, 0, len(configs))
	for _, config := range configs {
		// 缺开始时间的脏数据不参与调度，否则每次检查都会被判为「已到点」。
		if strings.TrimSpace(config.FirstRunAt) == "" {
			continue
		}
		next := strings.TrimSpace(config.NextRunAt)
		if next == "" || next > current {
			continue
		}
		due = append(due, config)
	}
	return due, nil
}

// RunScheduledPlans 由调度器调用：把同一站点的多个到点任务合并成一轮执行。
// 参数/返回：plans 为到点的计划（可跨站点）；无返回值（阻塞到本轮结束）。
// 失败场景：无（失败写计划的状态列与日志）。
// 副作用：抓取站点任务页、领取并写库。
//
// 为什么要按站点分组：一轮执行的开销主要在「抓一次任务页」，
// 同站 3 个任务到点时抓 3 次页面既慢又容易被站点限流。
func (s *Service) RunScheduledPlans(plans []repository.SiteTaskConfig) {
	if s == nil || len(plans) == 0 {
		return
	}
	groups := make(map[string][]repository.SiteTaskConfig, len(plans))
	order := make([]string, 0, len(plans))
	for _, plan := range plans {
		key := strings.ToLower(strings.TrimSpace(plan.SiteCode))
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], plan)
	}

	for _, key := range order {
		batch := groups[key]
		target, err := s.findTarget(key)
		if err != nil {
			logx.Warnf(logModule, "定时执行跳过 site=%s err=%v", key, err)
			for _, plan := range batch {
				s.finishPlan(plan, "schedule", "fail", truncateRunes(err.Error(), 480), 0)
			}
			continue
		}
		if target.Cookie == "" {
			logx.Warnf(logModule, "定时执行跳过 site=%s err=未配置 Cookie", target.Nickname)
			for _, plan := range batch {
				s.finishPlan(plan, "schedule", "fail", "未配置 Cookie，无法登录任务页", 0)
			}
			continue
		}
		if !s.acquire(key) {
			// 该站正在手动执行：本轮不叠加请求，下次检查再补（不推进轮次，所以下一轮还会到点）。
			logx.Infof(logModule, "定时执行跳过 site=%s reason=正在执行", target.Nickname)
			continue
		}
		if hasBuiltinPlan(batch) {
			// 内置动作一轮十几分钟（100 次 × 5 秒间隔），同步跑会把后面到点的站点一起拖住。
			// acquire 已经占住站点位，调度器下一轮再捞到同一批计划会因「正在执行」跳过，不会重复执行。
			go func(key string, target siteTarget, batch []repository.SiteTaskConfig) {
				defer s.release(key)
				ctx, cancel := context.WithTimeout(context.Background(), runTimeoutFor(batch))
				defer cancel()
				s.runTaskPlans(ctx, target, batch, "schedule")
			}(key, target, batch)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), taskRunTimeout)
		s.runTaskPlans(ctx, target, batch, "schedule")
		cancel()
		s.release(key)
	}
}

// runTaskPlans 执行一轮：抓一次任务页，然后逐个任务判断状态并领取。
// 参数/返回：target 站点快照，plans 本轮要处理的任务计划，trigger 为 schedule/manual。
// 失败场景：抓页失败时把本轮所有计划记失败（避免调度器反复重试）。
// 副作用：向站点发请求、写库与日志。
func (s *Service) runTaskPlans(ctx context.Context, target siteTarget, plans []repository.SiteTaskConfig, trigger string) {
	base := normalizeBaseURL(target.BaseURL)
	if base == "" {
		for _, plan := range plans {
			s.finishPlan(plan, trigger, "fail", "站点缺少域名（base_url）", 0)
		}
		return
	}
	if strings.TrimSpace(target.Cookie) == "" {
		for _, plan := range plans {
			s.finishPlan(plan, trigger, "fail", "未配置 Cookie，任务页需要登录态", 0)
		}
		return
	}

	// 内置动作（站点的活动接口，例如 HDvideo 刮刮乐、音乐乌托邦幸运大转盘）不依赖任务页：
	// 先按类型单独跑掉，剩下的计划再走「抓任务页 → 逐个领取」的原流程。
	// 每日签到也走这条旁路：它压根不需要任务页，签到入口由 signin_targets.go 的清单决定。
	signinPlans := make([]repository.SiteTaskConfig, 0, 1)
	scratchPlans := make([]repository.SiteTaskConfig, 0, 1)
	drawPlans := make([]repository.SiteTaskConfig, 0, 1)
	cardPlans := make([]repository.SiteTaskConfig, 0, 1)
	rest := make([]repository.SiteTaskConfig, 0, len(plans))
	for _, plan := range plans {
		switch {
		case isSigninPlan(plan.TaskID):
			signinPlans = append(signinPlans, plan)
		case isScratchPlan(plan.TaskID):
			scratchPlans = append(scratchPlans, plan)
		case isLuckyDrawPlan(plan.TaskID):
			drawPlans = append(drawPlans, plan)
		case isPlayletDrawPlan(plan.TaskID):
			cardPlans = append(cardPlans, plan)
		default:
			rest = append(rest, plan)
		}
	}
	if len(signinPlans) > 0 {
		s.runSigninPlans(ctx, target, base, signinPlans, trigger)
	}
	if len(scratchPlans) > 0 {
		s.runScratchPlans(ctx, target, base, scratchPlans, trigger)
	}
	if len(drawPlans) > 0 {
		s.runLuckyDrawPlans(ctx, target, base, drawPlans, trigger)
	}
	if len(cardPlans) > 0 {
		s.runPlayletDrawPlans(ctx, target, base, cardPlans, trigger)
	}
	if len(rest) == 0 {
		return
	}
	plans = rest

	preferPath := ""
	state, stateErr := s.stateRepo.GetBySiteCode(target.SiteCode)
	if stateErr == nil {
		preferPath = state.TaskPath
	}

	pageURL, page, path, err := fetchTaskPage(ctx, target.SiteCode, base, target.Cookie, preferPath)
	if err != nil {
		for _, plan := range plans {
			s.finishPlan(plan, trigger, "fail", err.Error(), 0)
		}
		s.saveSiteSnapshot(state, target, "", nil, err.Error())
		return
	}
	dumpTaskPage(target.SiteCode, path, page)

	tasks, parseErr := parseTaskPageForSite(target.SiteCode, page, pageURL)
	if parseErr != nil {
		for _, plan := range plans {
			s.finishPlan(plan, trigger, "fail", parseErr.Error(), 0)
		}
		s.saveSiteSnapshot(state, target, path, nil, parseErr.Error())
		return
	}
	if len(tasks) == 0 {
		message := "任务页没有识别到任务条目（站点可能已改版，或该站没有任务系统）"
		for _, plan := range plans {
			s.finishPlan(plan, trigger, "fail", message, 0)
		}
		s.saveSiteSnapshot(state, target, path, nil, message)
		return
	}

	claimedTotal := 0
	for _, plan := range plans {
		status, message, claimed := s.claimOne(ctx, target, base, pageURL, tasks, plan)
		claimedTotal += claimed
		s.finishPlan(plan, trigger, status, message, claimed)
		if status != "skip" {
			// 两次领取之间歇一下：站点 ajax 接口普遍有速率限制（连点会 429）。
			time.Sleep(claimInterval)
		}
	}

	// 领取过就复核一次页面，用站点真实状态覆盖本地乐观标记。
	if claimedTotal > 0 {
		if _, refreshed, _, err := fetchTaskPage(ctx, target.SiteCode, base, target.Cookie, path); err == nil {
			if latest, err := parseTaskPageForSite(target.SiteCode, refreshed, pageURL); err == nil {
				tasks = mergeClaimed(tasks, latest)
			}
		}
	}
	s.saveSiteSnapshot(state, target, path, tasks, "")
	logx.Infof(logModule, "任务执行完成 site=%s tasks=%d claimed=%d trigger=%s", target.Nickname, len(plans), claimedTotal, trigger)
}

// claimOne 处理单个计划：定位任务 → 判断状态 → 必要时领取。
// 参数/返回：tasks 为本轮解析出的任务列表；返回状态（success/fail/skip）、说明与领取数。
// 失败场景：任务不在页面上、领取请求失败、站点限流。
// 副作用：可能向站点提交一次领取请求，并给 task 打上本地结论。
func (s *Service) claimOne(ctx context.Context, target siteTarget, base, pageURL string, tasks []Task, plan repository.SiteTaskConfig) (string, string, int) {
	key := planKeyOf(plan.TaskID, plan.TaskName)
	var matched *Task
	for index := range tasks {
		if planKey(tasks[index]) == key {
			matched = &tasks[index]
			break
		}
	}
	if matched == nil {
		return "fail", "任务页上已找不到该任务（可能已结束或被站点移除），请重新抓取后设置", 0
	}

	switch matched.Status {
	case "claimed":
		return "skip", "站点显示已领取" + statusSuffix(matched), 0
	case "running":
		return "skip", "任务进行中" + statusSuffix(matched), 0
	case "claimable":
		// 继续走领取
	default:
		return "skip", "任务状态未识别" + statusSuffix(matched), 0
	}

	if matched.plan == nil {
		claimPlan, err := buildSiteClaimPlan(target.SiteCode, base, pageURL, matched)
		if err != nil {
			matched.Message = truncateRunes(err.Error(), 200)
			return "fail", err.Error(), 0
		}
		matched.plan = claimPlan
	}
	if err := claimTask(ctx, target.Cookie, pageURL, matched); err != nil {
		var busy claimBusyError
		if errors.As(err, &busy) {
			// 站点已有进行中的任务：不是这个计划本身的问题，按「跳过」处理，下一轮再来。
			matched.Message = "跳过：" + busy.Error()
			return "skip", "站点已有进行中的任务" + statusSuffix(matched), 0
		}
		var skipped claimSkippedError
		if errors.As(err, &skipped) {
			matched.Message = "跳过：" + skipped.Error()
			return "skip", "跳过：" + truncateRunes(skipped.Error(), 240), 0
		}
		var backoff claimBackoffError
		if errors.As(err, &backoff) {
			// 限流属于「这次没领成」，交给失败重试（几分钟后再试比等一个间隔务实得多）。
			matched.Message = "站点限流（" + backoff.Error() + "），稍后重试"
			return "fail", truncateRunes(matched.Message, 240), 0
		}
		matched.Message = truncateRunes(err.Error(), 200)
		return "fail", truncateRunes(err.Error(), 480), 0
	}

	matched.Status = "claimed"
	matched.StatusText = statusLabel("claimed")
	matched.ClaimedAt = formatTaskTime(time.Now())
	matched.Message = "已领取"
	return "success", "已领取", 1
}

// statusSuffix 把站点的原始状态文案拼进说明里（有就带上，便于对照）。
func statusSuffix(task *Task) string {
	if task == nil {
		return ""
	}
	text := strings.TrimSpace(task.StatusText)
	if text == "" || text == statusLabel(task.Status) {
		return ""
	}
	return "（" + truncateRunes(text, 40) + "）"
}

// planProgress 是一次执行完成后对排期的推进结论。
type planProgress struct {
	NextRunAt  string
	RunsDone   int
	RetryCount int
	// Retried 表示本次走了「失败重试」分支（下次时间 = 现在 + 重试间隔）。
	Retried bool
	// Exhausted 表示重试次数已用尽，本次失败按正常间隔进入下一轮。
	Exhausted bool
}

// isRetryableFailure 判断本次失败值不值得重试。
// 参数/返回：status 为 success/fail/skip，message 为执行结论。
// 失败场景：无。
// 副作用：无。
//
// 「已领取 / 已认领 / 进行中」这类不是失败：站点侧状态已经到位，
// 重试只会再撞一次同样的回答，等下一个正常周期即可（用户口径：已领取的错误不重试）。
func isRetryableFailure(status, message string) bool {
	if status != "fail" {
		return false
	}
	for _, keyword := range []string{"已领取", "已领过", "已认领", "进行中"} {
		if strings.Contains(message, keyword) {
			return false
		}
	}
	return true
}

// resolvePlanProgress 决定本次执行后计划的下次执行时间。
// 参数/返回：plan 为执行前的计划快照，status/message 为本次结论，now 为当前时间。
// 失败场景：基准时间/间隔非法时返回错误（调用方清空 next_run_at，停止自动执行）。
// 副作用：无（纯计算）。
//
// 口径：
//   - 领取成功：按正常序列推进一轮，重试计数清零 —— 成功之后才计算正常的下次执行时间；
//   - 领取失败（不含已领取这类跳过）：下次 = now + 重试间隔，正常轮次不推进，
//     重试计数 +1；重试期间仍按用户设定的正常节奏验收，成功即回到正常序列；
//   - 重试用尽 / 跳过：按正常序列推进一轮，重试计数清零（否则会一直卡在重试里）。
func resolvePlanProgress(plan repository.SiteTaskConfig, status, message string, now time.Time) (planProgress, error) {
	retryable := isRetryableFailure(status, message)
	retryMax := retryMaxOrDefault(plan.RetryMax)
	if retryable && retryMax > 0 && plan.RetryCount < retryMax {
		return planProgress{
			NextRunAt:  formatTaskTime(now.Add(retryIntervalOrDefault(plan.RetryIntervalMinutes))),
			RunsDone:   plan.RunsDone,
			RetryCount: plan.RetryCount + 1,
			Retried:    true,
		}, nil
	}

	next, runs, err := resolveNextRun(plan.FirstRunAt, plan.IntervalValue, plan.IntervalUnit, plan.DelayMinutes, plan.RunsDone+1, now)
	if err != nil {
		return planProgress{}, err
	}
	return planProgress{
		NextRunAt:  next,
		RunsDone:   runs,
		RetryCount: 0,
		Exhausted:  retryable && retryMax > 0,
	}, nil
}

// roundAlreadyConsumed 判断「这一轮是否已被另一次执行收尾」。
// 参数/返回：plan 为本轮捞取时的计划快照（NextRunAt 即本轮计划时刻），latest 为库里最新一行，
// now 为当前时间；返回是否已被收尾与一句给用户看的说明。
// 失败场景：无（时间格式异常时按「未被收尾」处理，宁可多推进一次也不要把任务卡死）。
// 副作用：无。
//
// 判据：本轮计划时刻与库里的 next_run_at 不一致，且库里的已被推到未来。
// 这个组合只会出现在「另一个执行实体已经为同一轮收尾」的场景 —— 正常重试会先把
// next_run_at 改成重试时刻，下一轮捞取时快照与库值一致，不会被误判；手动执行
// （runPlanOnce）读的就是库里的最新值，同样一致。
func roundAlreadyConsumed(plan, latest repository.SiteTaskConfig, now time.Time) (bool, string) {
	if latest.ID == 0 {
		return false, ""
	}
	planNextText := strings.TrimSpace(plan.NextRunAt)
	latestNextText := strings.TrimSpace(latest.NextRunAt)
	if planNextText == "" || latestNextText == "" || planNextText == latestNextText {
		return false, ""
	}
	planNext, ok := parseTaskTime(planNextText)
	if !ok {
		return false, ""
	}
	latestNext, ok := parseTaskTime(latestNextText)
	if !ok || !latestNext.After(planNext) || !latestNext.After(now) {
		// 库里的时间没往前走、或者仍落在过去（用户把计划改到过去）；
		// 这种情况交给正常推进逻辑兜底，避免 next_run_at 一直停在过去被每 30 秒重跑。
		return false, ""
	}
	return true, fmt.Sprintf("本轮已由另一次执行收尾，跳过轮次推进（已跑轮次 %d，下次 %s）", latest.RunsDone, latestNextText)
}

// finishPlan 写入单次执行结论、追加日志，并按触发方式推进排期。
// 参数/返回：plan 计划，trigger 为 schedule/manual，status 为 success/fail/skip；
// message 是一句话结论，claimed 为本次领取数量。
// 失败场景：写库失败只写日志告警，不影响其它任务。
// 副作用：更新 site_task_configs 并追加 site_task_logs。
func (s *Service) finishPlan(plan repository.SiteTaskConfig, trigger, status, message string, claimed int) {
	if s == nil || s.configRepo == nil {
		return
	}
	nowText := formatTaskTime(time.Now())
	latest, err := s.configRepo.Get(plan.SiteCode, plan.TaskID)
	if err != nil {
		logx.Warnf(logModule, "读取任务计划失败 site=%s task=%s err=%v", plan.SiteCode, plan.TaskID, err)
		latest = plan
	}
	if latest.ID == 0 {
		latest = plan
	}

	// 手动执行原则上不改排期（用户点几次「立即执行」不该把序列带偏），
	// 但如果这一轮正在重试、用户手动跑成功了，说明任务已经领掉，重试就没意义了 ——
	// 此时按「成功」收尾，清零重试计数并回到正常序列。
	advanceSchedule := trigger == "schedule" || (trigger == "manual" && status == "success" && latest.RetryCount > 0)
	if advanceSchedule {
		// 同一轮的并发保护：plan 是本轮「捞取时」的快照，plan.NextRunAt 就是这一轮的计划时刻。
		// 如果库里已经指向一个更晚的时间，说明这一轮已经被另一个执行实体收尾过（并发实例、
		// 部署切换期间的新旧进程并存等），此时再推进一次轮次会把序列推快一整轮。
		// 12-10 HDvideo 刮刮乐就是这么被多算的：两个执行各刮 52/48 次（合计正好 100 的每日上限），
		// 两次 finishPlan 各 +1 轮，runs_done 从 0 变 2，next_run_at 直接跳过 12-11 那天。
		if consumed, note := roundAlreadyConsumed(plan, latest, time.Now()); consumed {
			advanceSchedule = false
			message = truncateRunes(message, 380) + "；" + note
			logx.Warnf(logModule, "本轮任务已由另一次执行收尾，跳过轮次推进 site=%s task=%s plan_next=%s db_next=%s",
				plan.SiteCode, plan.TaskID, plan.NextRunAt, latest.NextRunAt)
		}
	}
	if advanceSchedule {
		// 定时轮次（以及「重试中被手动跑成功」）的推进口径：
		//   - 领取成功 → 按正常序列推进一轮（成功后才轮到「按间隔算下一次」）；
		//   - 领取失败（「已领取」这类跳过不算）→ 按重试间隔重试，最多 retry_max 次，
		//     期间正常轮次不推进，避免一次小故障就被记成「今天已经跑过了」；
		//   - 重试用尽 / 跳过 → 按正常序列推进一轮，重试计数清零。
		// 无论走哪条都一定把 next_run_at 推到未来，否则调度器每 30 秒会重跑同一个失败任务。
		progress, err := resolvePlanProgress(latest, status, message, time.Now())
		if err != nil {
			logx.Warnf(logModule, "任务计划无效，已停止自动执行 site=%s task=%s err=%v", plan.SiteCode, plan.TaskID, err)
			latest.NextRunAt = ""
			latest.RetryCount = 0
		} else {
			latest.NextRunAt = progress.NextRunAt
			latest.RunsDone = progress.RunsDone
			latest.RetryCount = progress.RetryCount
			if progress.Retried {
				note := fmt.Sprintf("；%d 分钟后重试（第 %d/%d 次）",
					retryIntervalMinutesOrDefault(latest.RetryIntervalMinutes), progress.RetryCount, retryMaxOrDefault(latest.RetryMax))
				message = truncateRunes(message, 400) + note
			}
			if progress.Exhausted {
				note := fmt.Sprintf("；已重试 %d 次仍失败，回到正常间隔", retryMaxOrDefault(latest.RetryMax))
				message = truncateRunes(message, 400) + note
			}
		}
	}

	latest.LastRunAt = nowText
	latest.LastStatus = status
	latest.LastMessage = truncateRunes(message, 480)
	latest.LastClaimed = claimed

	if err := s.configRepo.Save(latest); err != nil {
		logx.Warnf(logModule, "写入任务执行结果失败 site=%s task=%s err=%v", plan.SiteCode, plan.TaskID, err)
	}

	logStatus := status
	switch status {
	case "success":
		logStatus = "success"
	case "skip":
		logStatus = "skip"
	default:
		logStatus = "fail"
	}
	if err := s.configRepo.InsertLog(repository.SiteTaskLog{
		SiteCode:    latest.SiteCode,
		Nickname:    firstNonEmptyText(latest.Nickname, plan.Nickname),
		TaskID:      latest.TaskID,
		TaskName:    firstNonEmptyText(latest.TaskName, plan.TaskName),
		TriggerType: trigger,
		Status:      logStatus,
		Message:     truncateRunes(message, 1000),
		Claimed:     claimed,
		CreatedAt:   nowText,
	}); err != nil {
		logx.Warnf(logModule, "写入任务执行日志失败 site=%s task=%s err=%v", plan.SiteCode, plan.TaskID, err)
	}
}

// saveSiteSnapshot 刷新站点级任务快照（供「站点任务」列表与任务状态展示）。
// 参数/返回：state 为旧快照，target 站点，path 命中的任务页路径，tasks 最新任务列表，
// extraErr 非空时作为失败说明写入。
// 失败场景：无（写库失败只告警）。
// 副作用：更新 site_task_states 一行。
func (s *Service) saveSiteSnapshot(state repository.SiteTaskState, target siteTarget, path string, tasks []Task, extraErr string) {
	if s == nil || s.stateRepo == nil {
		return
	}
	// 重新读一次最新行再写：同一轮里签到已经先写过 signin_* 列，
	// 用调用方手里的旧 state 全量 Save 会把这些结论覆盖回旧值（签到能力忽有忽无）。
	// 站点行不存在时（首次执行）读回来是空结构，就用传入的 state 走新建。
	if latest, err := s.stateRepo.GetBySiteCode(target.SiteCode); err == nil && latest.ID > 0 {
		state = latest
	}
	state.SiteCode = target.SiteCode
	state.Nickname = firstNonEmptyText(target.Nickname, state.Nickname)
	state.TaskPath = firstNonEmptyText(path, state.TaskPath)
	state.TasksFetchedAt = formatTaskTime(time.Now())
	if tasks != nil {
		state.TasksJSON = encodeTasks(tasks)
	}
	if extraErr != "" {
		state.LastMessage = truncateRunes(extraErr, 480)
	}
	state.LastRunAt = formatTaskTime(time.Now())
	if err := s.stateRepo.Save(state); err != nil {
		logx.Warnf(logModule, "写入站点任务快照失败 site=%s err=%v", target.Nickname, err)
	}
}

// countClaimed 统计快照里「已领取」的任务数（用于站点行的辅助展示）。
func countClaimed(tasks []Task) int {
	count := 0
	for _, task := range tasks {
		if task.Status == "claimed" {
			count++
		}
	}
	return count
}
