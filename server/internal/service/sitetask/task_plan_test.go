package sitetask

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/repository"
)

// newPlanTestService 建一个只带计划仓库的服务（用于测计划推进与日志）。
func newPlanTestService(t *testing.T) (*Service, *repository.SiteTaskConfigRepository) {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql.DB failed: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	store := &repository.Store{DB: db, DBType: "sqlite"}
	configRepo := repository.NewSiteTaskConfigRepository(store)
	if err := configRepo.Migrate(); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}
	service := NewService(nil, repository.NewSiteTaskRepository(store), configRepo, repository.NewSiteSigninCapRepository(store))
	return service, configRepo
}

// TestPlanKeyPrefersSiteID 校验任务标识口径：有站点 id 用 id，没有退回名字。
func TestPlanKeyPrefersSiteID(t *testing.T) {
	if got := planKey(Task{ID: "7", Name: "发种"}); got != "7" {
		t.Errorf("有 id 时应用 id，实际=%s", got)
	}
	if got := planKey(Task{Name: "签到"}); got != "name:签到" {
		t.Errorf("无 id 时应用名字，实际=%s", got)
	}
	if got := planKeyOf("", "签到"); got != "name:签到" {
		t.Errorf("planKeyOf 应与 planKey 一致，实际=%s", got)
	}
	if got := planKeyOf("7", "发种"); got != "7" {
		t.Errorf("planKeyOf 有 id 时应用 id，实际=%s", got)
	}
}

// TestFinishPlanAdvancesRunsOnSchedule 校验定时执行后轮次与下次时间被推进，并写入日志。
func TestFinishPlanAdvancesRunsOnSchedule(t *testing.T) {
	service, repo := newPlanTestService(t)

	first := formatTaskTime(time.Now().Add(-25 * time.Hour))
	plan := repository.SiteTaskConfig{
		SiteCode:      "xingyunge",
		Nickname:      "星陨阁",
		TaskID:        "5",
		TaskName:      "发种发种",
		Enabled:       true,
		FirstRunAt:    first,
		IntervalValue: 1,
		IntervalUnit:  intervalUnitDay,
		DelayMinutes:  10,
		RunsDone:      0,
		NextRunAt:     first,
	}
	if err := repo.Save(plan); err != nil {
		t.Fatalf("保存计划失败: %v", err)
	}

	service.finishPlan(plan, "schedule", "success", "已领取", 1)

	latest, err := repo.Get("xingyunge", "5")
	if err != nil {
		t.Fatalf("读取计划失败: %v", err)
	}
	if latest.LastStatus != "success" || latest.LastClaimed != 1 {
		t.Fatalf("执行结果未写入 实际=%+v", latest)
	}
	if latest.RunsDone < 1 {
		t.Fatalf("轮次应被推进 实际=%d", latest.RunsDone)
	}
	next, ok := parseTaskTime(latest.NextRunAt)
	if !ok || !next.After(time.Now()) {
		t.Fatalf("下次执行时间应是未来时间 实际=%s", latest.NextRunAt)
	}

	page, err := repo.QueryLogs(repository.SiteTaskLogQuery{SiteCode: "xingyunge", TaskID: "5", Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("查询日志失败: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("应写入 1 条日志 实际=%d", page.Total)
	}
	if page.Items[0].Status != "success" || page.Items[0].TriggerType != "schedule" || page.Items[0].Claimed != 1 {
		t.Fatalf("日志内容不符 实际=%+v", page.Items[0])
	}
}

// TestResolvePlanProgressRetriesOnFailure 校验领取失败走重试间隔、正常轮次不推进。
// 口径：失败 → 下次 = now + 重试间隔，runs_done 不变，retry_count +1。
func TestResolvePlanProgressRetriesOnFailure(t *testing.T) {
	now := mustParse(t, "2026-11-29 10:00:00")
	plan := repository.SiteTaskConfig{
		FirstRunAt:           "2026-11-29 09:00:00",
		IntervalValue:        1,
		IntervalUnit:         intervalUnitDay,
		DelayMinutes:         0,
		RunsDone:             0,
		RetryIntervalMinutes: 5,
		RetryMax:             3,
		RetryCount:           0,
	}

	progress, err := resolvePlanProgress(plan, "fail", "站点返回 HTTP 502", now)
	if err != nil {
		t.Fatalf("resolvePlanProgress 失败: %v", err)
	}
	if !progress.Retried || progress.RetryCount != 1 {
		t.Fatalf("失败应进入第 1 次重试 实际=%+v", progress)
	}
	if progress.NextRunAt != "2026-11-29 10:05:00" {
		t.Fatalf("重试时间应为 now+5 分钟 实际=%s", progress.NextRunAt)
	}
	if progress.RunsDone != 0 {
		t.Fatalf("重试期间不应推进正常轮次 实际=%d", progress.RunsDone)
	}
}

// TestResolvePlanProgressSkipsAlreadyClaimed 校验「已领取」类失败不重试。
func TestResolvePlanProgressSkipsAlreadyClaimed(t *testing.T) {
	now := mustParse(t, "2026-11-29 10:00:00")
	base := repository.SiteTaskConfig{
		FirstRunAt:           "2026-11-29 09:00:00",
		IntervalValue:        1,
		IntervalUnit:         intervalUnitDay,
		RunsDone:             0,
		RetryIntervalMinutes: 5,
		RetryMax:             3,
	}

	for _, item := range []struct {
		status  string
		message string
	}{
		{"skip", "站点显示已领取"},
		{"fail", "站点提示：您已领取过该任务"},
		{"skip", "任务进行中"},
	} {
		progress, err := resolvePlanProgress(base, item.status, item.message, now)
		if err != nil {
			t.Fatalf("resolvePlanProgress 失败: %v", err)
		}
		if progress.Retried {
			t.Errorf("status=%s msg=%s 不应重试 实际=%+v", item.status, item.message, progress)
		}
		if progress.RunsDone != 1 || progress.RetryCount != 0 {
			t.Errorf("status=%s msg=%s 应按正常序列推进 实际=%+v", item.status, item.message, progress)
		}
		if progress.NextRunAt != "2026-11-30 09:00:00" {
			t.Errorf("下次应为下一个正常周期 实际=%s", progress.NextRunAt)
		}
	}
}

// TestResolvePlanProgressStopsAfterRetryMax 校验重试用尽后回到正常间隔。
func TestResolvePlanProgressStopsAfterRetryMax(t *testing.T) {
	now := mustParse(t, "2026-11-29 10:00:00")
	plan := repository.SiteTaskConfig{
		FirstRunAt:           "2026-11-29 09:00:00",
		IntervalValue:        1,
		IntervalUnit:         intervalUnitDay,
		RunsDone:             0,
		RetryIntervalMinutes: 5,
		RetryMax:             3,
		RetryCount:           3,
	}

	progress, err := resolvePlanProgress(plan, "fail", "Cookie 已失效（站点返回登录页）", now)
	if err != nil {
		t.Fatalf("resolvePlanProgress 失败: %v", err)
	}
	if !progress.Exhausted || progress.Retried {
		t.Fatalf("重试用尽应回到正常序列 实际=%+v", progress)
	}
	if progress.RunsDone != 1 || progress.RetryCount != 0 || progress.NextRunAt != "2026-11-30 09:00:00" {
		t.Fatalf("重试用尽后的排期不符 实际=%+v", progress)
	}
}

// TestResolvePlanProgressRetryDisabled 校验 retry_max=0 时失败直接按正常间隔推进（旧行为）。
func TestResolvePlanProgressRetryDisabled(t *testing.T) {
	now := mustParse(t, "2026-11-29 10:00:00")
	plan := repository.SiteTaskConfig{
		FirstRunAt:    "2026-11-29 09:00:00",
		IntervalValue: 1,
		IntervalUnit:  intervalUnitDay,
		RunsDone:      0,
		RetryMax:      0,
	}
	progress, err := resolvePlanProgress(plan, "fail", "站点返回 HTTP 502", now)
	if err != nil {
		t.Fatalf("resolvePlanProgress 失败: %v", err)
	}
	if progress.Retried || progress.Exhausted || progress.RunsDone != 1 {
		t.Fatalf("关闭重试时应直接推进正常序列 实际=%+v", progress)
	}
}

// TestFinishPlanRetriesOnScheduleFailure 校验定时失败后落库的重试状态与文案。
func TestFinishPlanRetriesOnScheduleFailure(t *testing.T) {
	service, repo := newPlanTestService(t)

	first := formatTaskTime(time.Now().Add(-2 * time.Hour))
	plan := repository.SiteTaskConfig{
		SiteCode:             "xingyunge",
		Nickname:             "星陨阁",
		TaskID:               "5",
		TaskName:             "发种发种",
		Enabled:              true,
		FirstRunAt:           first,
		IntervalValue:        1,
		IntervalUnit:         intervalUnitDay,
		RunsDone:             0,
		NextRunAt:            first,
		RetryIntervalMinutes: 5,
		RetryMax:             3,
	}
	if err := repo.Save(plan); err != nil {
		t.Fatalf("保存计划失败: %v", err)
	}

	service.finishPlan(plan, "schedule", "fail", "站点返回 HTTP 502", 0)

	latest, err := repo.Get("xingyunge", "5")
	if err != nil {
		t.Fatalf("读取计划失败: %v", err)
	}
	if latest.RetryCount != 1 {
		t.Fatalf("应记录 1 次重试 实际=%d", latest.RetryCount)
	}
	if latest.RunsDone != 0 {
		t.Fatalf("重试期间不应推进轮次 实际=%d", latest.RunsDone)
	}
	next, ok := parseTaskTime(latest.NextRunAt)
	if !ok || !next.After(time.Now()) {
		t.Fatalf("重试时间应在未来 实际=%s", latest.NextRunAt)
	}
	if delta := time.Until(next); delta > 6*time.Minute {
		t.Fatalf("重试间隔应约为 5 分钟 实际=%s", delta)
	}
	if !strings.Contains(latest.LastMessage, "分钟后重试") {
		t.Fatalf("执行说明应包含重试提示 实际=%s", latest.LastMessage)
	}
}

// TestFinishPlanManualSuccessClearsRetry 校验重试期间手动跑成功后清零重试并回到正常序列。
func TestFinishPlanManualSuccessClearsRetry(t *testing.T) {
	service, repo := newPlanTestService(t)

	first := formatTaskTime(time.Now().Add(-2 * time.Hour))
	plan := repository.SiteTaskConfig{
		SiteCode:             "hdsky",
		Nickname:             "天空",
		TaskID:               "3",
		TaskName:             "签到",
		Enabled:              true,
		FirstRunAt:           first,
		IntervalValue:        1,
		IntervalUnit:         intervalUnitDay,
		RunsDone:             0,
		NextRunAt:            formatTaskTime(time.Now().Add(3 * time.Minute)),
		RetryIntervalMinutes: 5,
		RetryMax:             3,
		RetryCount:           2,
	}
	if err := repo.Save(plan); err != nil {
		t.Fatalf("保存计划失败: %v", err)
	}

	service.finishPlan(plan, "manual", "success", "已领取", 1)

	latest, err := repo.Get("hdsky", "3")
	if err != nil {
		t.Fatalf("读取计划失败: %v", err)
	}
	if latest.RetryCount != 0 {
		t.Fatalf("手动成功后应清零重试计数 实际=%d", latest.RetryCount)
	}
	if latest.RunsDone != 1 {
		t.Fatalf("手动成功后应推进一轮 实际=%d", latest.RunsDone)
	}
}

// TestFinishPlanManualKeepsSchedule 校验手动执行不改变排期，只更新结果。
func TestFinishPlanManualKeepsSchedule(t *testing.T) {
	service, repo := newPlanTestService(t)

	plan := repository.SiteTaskConfig{
		SiteCode:      "hdsky",
		Nickname:      "天空",
		TaskID:        "3",
		TaskName:      "签到",
		Enabled:       true,
		FirstRunAt:    "2026-11-28 10:10:10",
		IntervalValue: 1,
		IntervalUnit:  intervalUnitDay,
		DelayMinutes:  0,
		RunsDone:      4,
		NextRunAt:     "2026-12-03 10:10:10",
	}
	if err := repo.Save(plan); err != nil {
		t.Fatalf("保存计划失败: %v", err)
	}

	service.finishPlan(plan, "manual", "skip", "站点显示已领取", 0)

	latest, err := repo.Get("hdsky", "3")
	if err != nil {
		t.Fatalf("读取计划失败: %v", err)
	}
	if latest.RunsDone != 4 || latest.NextRunAt != "2026-12-03 10:10:10" {
		t.Fatalf("手动执行不应改动排期 实际 runs=%d next=%s", latest.RunsDone, latest.NextRunAt)
	}
	if latest.LastStatus != "skip" {
		t.Fatalf("执行结果未写入 实际=%+v", latest)
	}

	page, err := repo.QueryLogs(repository.SiteTaskLogQuery{SiteCode: "hdsky", Page: 1, PageSize: 10})
	if err != nil || page.Total != 1 {
		t.Fatalf("应写入 1 条日志 total=%d err=%v", page.Total, err)
	}
	if page.Items[0].TriggerType != "manual" || page.Items[0].Status != "skip" {
		t.Fatalf("日志内容不符 实际=%+v", page.Items[0])
	}
}

// TestClaimOneStatusHandling 校验 claimOne 对站点侧状态的判定（已领取/进行中/找不到）。
func TestClaimOneStatusHandling(t *testing.T) {
	service, _ := newPlanTestService(t)
	target := siteTarget{SiteCode: "xingyunge", BaseURL: "https://pt.xingyungept.org"}
	tasks := []Task{
		{ID: "1", Name: "已领的", Status: "claimed", StatusText: "已经认领"},
		{ID: "2", Name: "在跑的", Status: "running", StatusText: "进行中"},
		{ID: "3", Name: "怪状态", Status: "unknown", StatusText: "???"},
	}

	cases := []struct {
		taskID string
		want   string
	}{
		{"1", "skip"},
		{"2", "skip"},
		{"3", "skip"},
		{"404", "fail"},
	}
	for _, item := range cases {
		status, _, _ := service.claimOne(nil, target, target.BaseURL, target.BaseURL+"/task.php", tasks, repository.SiteTaskConfig{
			SiteCode: "xingyunge",
			TaskID:   item.taskID,
		})
		if status != item.want {
			t.Errorf("task=%s 期望 %s 实际 %s", item.taskID, item.want, status)
		}
	}
}

// TestTaskRequirement 校验「指标」列的提取：跳过目标用户、兼容繁体列名。
func TestTaskRequirement(t *testing.T) {
	simple := Task{
		Columns: []string{"名称", "指标", "开始时间", "目标用户", "完成奖励魔力", "描述"},
		Fields: map[string]string{
			"名称":     "发种发种",
			"指标":     "发种增量: 10",
			"目标用户":   "用户等级: Power User",
			"完成奖励魔力": "66,666",
		},
	}
	if got := taskRequirement(simple); got != "发种增量: 10" {
		t.Fatalf("指标提取不符 期望=发种增量: 10 实际=%q", got)
	}

	traditional := Task{
		Columns: []string{"名稱", "考核指標", "目標用戶"},
		Fields: map[string]string{
			"名稱":   "發種",
			"考核指標": "發種增量: 5",
			"目標用戶": "全體用戶",
		},
	}
	if got := taskRequirement(traditional); got != "發種增量: 5" {
		t.Fatalf("繁体指标提取不符 实际=%q", got)
	}

	// 没有指标列时返回空串（前端不显示这一行）。
	if got := taskRequirement(Task{Columns: []string{"名称"}, Fields: map[string]string{"名称": "x"}}); got != "" {
		t.Fatalf("无指标列应返回空串 实际=%q", got)
	}
}

// TestShouldRunImmediately 校验「此刻 / 开始时间已到点」的立即执行判定。
func TestShouldRunImmediately(t *testing.T) {
	now := time.Date(2026, 11, 29, 22, 0, 0, 0, time.Local)
	past := formatTaskTime(now.Add(-time.Hour))
	future := formatTaskTime(now.Add(time.Hour))
	almost := formatTaskTime(now.Add(5 * time.Second))
	soon := formatTaskTime(now.Add(30 * time.Second))
	existingPast := repository.SiteTaskConfig{ID: 1, FirstRunAt: past}

	cases := []struct {
		name      string
		enabled   bool
		runNow    bool
		firstRun  string
		existing  repository.SiteTaskConfig
		wantValue bool
	}{
		{"此刻开关直接立即执行", true, true, "", repository.SiteTaskConfig{}, true},
		{"将来的时间按计划执行", true, false, future, repository.SiteTaskConfig{}, false},
		{"新建计划但开始时间在过去", true, false, past, repository.SiteTaskConfig{}, true},
		{"开始时间落在 10 秒内", true, false, almost, repository.SiteTaskConfig{}, true},
		{"开始时间在 10 秒之外", true, false, soon, repository.SiteTaskConfig{}, false},
		{"未改动旧基准时间不重复执行", true, false, past, existingPast, false},
		{"未启用时不执行", false, true, "", repository.SiteTaskConfig{}, false},
	}
	for _, tc := range cases {
		if got := shouldRunImmediately(tc.enabled, tc.runNow, tc.firstRun, tc.existing, now); got != tc.wantValue {
			t.Errorf("%s: 期望=%v 实际=%v", tc.name, tc.wantValue, got)
		}
	}
}

// TestDeleteTaskPlan 校验删除单条计划：删掉后查不到，重复删除报错。
func TestDeleteTaskPlan(t *testing.T) {
	service, repo := newPlanTestService(t)
	if err := repo.Save(repository.SiteTaskConfig{
		SiteCode:      "xingyunge",
		TaskID:        "5",
		TaskName:      "发种发种",
		Enabled:       true,
		FirstRunAt:    formatTaskTime(time.Now().Add(time.Hour)),
		IntervalValue: 1,
		IntervalUnit:  intervalUnitDay,
		NextRunAt:     formatTaskTime(time.Now().Add(time.Hour)),
	}); err != nil {
		t.Fatalf("准备计划失败: %v", err)
	}

	if err := service.DeleteTaskPlan("xingyunge", "5"); err != nil {
		t.Fatalf("删除计划失败: %v", err)
	}
	after, err := repo.Get("xingyunge", "5")
	if err != nil {
		t.Fatalf("删除后查询失败: %v", err)
	}
	if after.ID != 0 {
		t.Fatalf("计划应已删除，实际 ID=%d", after.ID)
	}
	// 再删一次：应提示「还没有设置执行计划」，而不是静默成功。
	if err := service.DeleteTaskPlan("xingyunge", "5"); err == nil {
		t.Fatal("重复删除应返回错误")
	}
}

// TestSigninPlansAreScheduled 校验签到恢复后的口径：
// 签到计划重新参与调度（DueTaskPlans）、出现在计划列表（ListTaskPlans），
// 保存时只按站点是否有签到入口把关。
func TestSigninPlansAreScheduled(t *testing.T) {
	service, repo := newPlanTestService(t)
	due := formatTaskTime(time.Now().Add(-time.Minute))
	for _, plan := range []repository.SiteTaskConfig{
		{SiteCode: "zm", TaskID: "5", TaskName: "发种发种", Enabled: true, FirstRunAt: due, IntervalValue: 1, IntervalUnit: intervalUnitDay, NextRunAt: due},
		{SiteCode: "zm", TaskID: builtinSigninTaskID, TaskName: "每日签到", Enabled: true, FirstRunAt: due, IntervalValue: 1, IntervalUnit: intervalUnitDay, NextRunAt: due},
	} {
		if err := repo.Save(plan); err != nil {
			t.Fatalf("准备计划失败: %v", err)
		}
	}

	plans, err := service.DueTaskPlans(time.Now())
	if err != nil {
		t.Fatalf("读取到点计划失败: %v", err)
	}
	if len(plans) != 2 {
		t.Fatalf("签到计划应参与调度，实际到点=%d 条: %+v", len(plans), plans)
	}
	signinSeen := false
	for _, plan := range plans {
		if isSigninPlan(plan.TaskID) {
			signinSeen = true
		}
	}
	if !signinSeen {
		t.Fatal("签到计划没有出现在到点列表里")
	}

	rows, err := service.ListTaskPlans()
	if err != nil {
		t.Fatalf("读取计划列表失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("签到计划应出现在计划列表，实际=%d 条", len(rows))
	}

	// 保存校验只看清单：没配签到入口的站不允许建签到计划，配了（TTG）就放行。
	if err := service.validateSigninPlan(siteTarget{SiteCode: "zm"}, builtinSigninTaskID); err == nil {
		t.Fatal("未配置签到页的站点不该允许建签到计划")
	}
	if err := service.validateSigninPlan(siteTarget{SiteCode: "ttg"}, builtinSigninTaskID); err != nil {
		t.Fatalf("TTG 已配置签到入口，应允许建计划: %v", err)
	}
	if err := service.validateSigninPlan(siteTarget{SiteCode: "zm"}, "5"); err != nil {
		t.Fatalf("普通任务不该受签到校验影响: %v", err)
	}
}

// TestFinishPlanSkipsDuplicateRound 是 12-10 HDvideo 刮刮乐的回归用例：
// 同一个计划到点后被两个执行实体各跑一遍，两次 finishPlan 各推进一次轮次，
// runs_done 多算 1、next_run_at 直接跳过一整天。第二次收尾必须只写结果、不推轮次。
func TestFinishPlanSkipsDuplicateRound(t *testing.T) {
	service, repo := newPlanTestService(t)

	due := formatTaskTime(time.Now().Add(-10 * time.Minute))
	plan := repository.SiteTaskConfig{
		SiteCode:      "hdvideo",
		Nickname:      "HDvideo",
		TaskID:        builtinScratchTaskID,
		TaskName:      "任务刮刮乐",
		Enabled:       true,
		FirstRunAt:    due,
		IntervalValue: 1,
		IntervalUnit:  intervalUnitDay,
		RunsDone:      0,
		NextRunAt:     due,
	}
	if err := repo.Save(plan); err != nil {
		t.Fatalf("保存计划失败: %v", err)
	}

	// 第一个执行实体收尾：正常推进一轮。
	service.finishPlan(plan, "schedule", "success", "刮了 52 次", 0)
	after, err := repo.Get("hdvideo", builtinScratchTaskID)
	if err != nil {
		t.Fatalf("读取计划失败: %v", err)
	}
	if after.RunsDone != 1 {
		t.Fatalf("第一轮应推进到 1 实际=%d", after.RunsDone)
	}
	firstNext := after.NextRunAt

	// 第二个执行实体用同一份旧快照收尾：轮次与下次时间都不许再动。
	service.finishPlan(plan, "schedule", "success", "刮了 48 次", 0)
	dup, err := repo.Get("hdvideo", builtinScratchTaskID)
	if err != nil {
		t.Fatalf("读取计划失败: %v", err)
	}
	if dup.RunsDone != 1 {
		t.Fatalf("重复收尾不该推进轮次 实际=%d", dup.RunsDone)
	}
	if dup.NextRunAt != firstNext {
		t.Fatalf("重复收尾不该改下次时间 期望=%s 实际=%s", firstNext, dup.NextRunAt)
	}
	if !strings.Contains(dup.LastMessage, "跳过轮次推进") {
		t.Fatalf("结论里应说明跳过轮次推进 实际=%s", dup.LastMessage)
	}

	page, err := repo.QueryLogs(repository.SiteTaskLogQuery{SiteCode: "hdvideo", TaskID: builtinScratchTaskID, Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("查询日志失败: %v", err)
	}
	if page.Total != 2 {
		t.Fatalf("两次执行应各留一条日志 实际=%d", page.Total)
	}
}

// TestRoundAlreadyConsumed 校验「本轮是否已被收尾」的判据边界。
func TestRoundAlreadyConsumed(t *testing.T) {
	now := mustParse(t, "2026-12-10 01:08:19")
	base := "2026-12-10 01:02:51"
	nextDay := "2026-12-11 01:02:51"

	cases := []struct {
		name string
		plan repository.SiteTaskConfig
		live repository.SiteTaskConfig
		want bool
	}{
		{
			name: "快照与库一致：正常推进",
			plan: repository.SiteTaskConfig{NextRunAt: base},
			live: repository.SiteTaskConfig{ID: 1, NextRunAt: base},
			want: false,
		},
		{
			name: "库里已被推到下一轮：判重复",
			plan: repository.SiteTaskConfig{NextRunAt: base},
			live: repository.SiteTaskConfig{ID: 1, NextRunAt: nextDay},
			want: true,
		},
		{
			name: "库里时间不同但在过去：交给正常推进兜底",
			plan: repository.SiteTaskConfig{NextRunAt: base},
			live: repository.SiteTaskConfig{ID: 1, NextRunAt: "2026-12-09 01:02:51"},
			want: false,
		},
		{
			name: "库里时间格式非法：不误判",
			plan: repository.SiteTaskConfig{NextRunAt: base},
			live: repository.SiteTaskConfig{ID: 1, NextRunAt: "not-a-time"},
			want: false,
		},
		{
			name: "计划缺失（ID=0）：不误判",
			plan: repository.SiteTaskConfig{NextRunAt: base},
			live: repository.SiteTaskConfig{},
			want: false,
		},
	}
	for _, tc := range cases {
		got, _ := roundAlreadyConsumed(tc.plan, tc.live, now)
		if got != tc.want {
			t.Errorf("%s：期望 %v 实际 %v", tc.name, tc.want, got)
		}
	}
}
