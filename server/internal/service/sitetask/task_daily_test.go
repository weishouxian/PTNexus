package sitetask

import (
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// TestBuildTaskDaySummaryCounts 验证「需执行/成功/失败/待执行」四档计数与直出文案。
func TestBuildTaskDaySummaryCounts(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 50, 0, 0, taskLocation())
	day := "2026-12-04"

	configs := make([]repository.SiteTaskConfig, 0, 8)
	logs := make([]repository.SiteTaskLog, 0, 6)
	// 5 个今天已经成功的计划：下次执行已排到明天。
	for _, code := range []string{"a", "b", "c", "d", "e"} {
		configs = append(configs, repository.SiteTaskConfig{
			SiteCode: code, Nickname: "站" + code, TaskID: "1", TaskName: "任务" + code,
			Enabled: true, FirstRunAt: "2026-12-04 08:00:00", NextRunAt: "2026-12-05 08:00:00",
		})
		logs = append(logs, repository.SiteTaskLog{
			SiteCode: code, TaskID: "1", Status: "success", Message: "已领取", CreatedAt: "2026-12-04 08:01:00",
		})
	}
	// 1 个今天失败的：重试用尽，回到正常间隔（明天 09:00）。
	configs = append(configs, repository.SiteTaskConfig{
		SiteCode: "f", Nickname: "站f", TaskID: "2", TaskName: "任务f",
		Enabled: true, FirstRunAt: "2026-12-04 09:00:00", NextRunAt: "2026-12-05 09:00:00",
	})
	logs = append(logs, repository.SiteTaskLog{
		SiteCode: "f", TaskID: "2", Status: "fail", Message: "站点限流", CreatedAt: "2026-12-04 09:05:00",
	})
	// 2 个今天还没跑的：下次执行 13:30 / 15:00。
	configs = append(configs, repository.SiteTaskConfig{
		SiteCode: "g", Nickname: "站g", TaskID: "3", TaskName: "任务g",
		Enabled: true, FirstRunAt: "2026-12-04 13:30:00", NextRunAt: "2026-12-04 13:30:00",
	})
	configs = append(configs, repository.SiteTaskConfig{
		SiteCode: "h", Nickname: "站h", TaskID: "4", TaskName: "任务h",
		Enabled: true, FirstRunAt: "2026-12-04 15:00:00", NextRunAt: "2026-12-04 15:00:00",
	})

	summary := buildTaskDaySummary(day, configs, logs, now)

	if summary.Total != 8 || summary.Success != 5 || summary.Failed != 1 || summary.Pending != 2 {
		t.Fatalf("counts = total %d / success %d / failed %d / pending %d",
			summary.Total, summary.Success, summary.Failed, summary.Pending)
	}
	if summary.NextRunAt != "2026-12-04 13:30:00" || summary.NextRunLabel != "13:30" {
		t.Fatalf("next run = %q / %q", summary.NextRunAt, summary.NextRunLabel)
	}
	// 待执行按「快到点」排前面。
	if summary.PendingTasks[0].Nickname != "站g" {
		t.Fatalf("待执行顺序 = %+v", summary.PendingTasks)
	}
	want := "今日需执行 8 个任务，成功 5 个，失败 1 个，待执行 2 个，下一个任务 13:30"
	if summary.Text != want {
		t.Fatalf("text = %q, want %q", summary.Text, want)
	}
}

// TestBuildTaskDaySummarySkipSignedCountsAsSuccess 验证「站点显示已领取」的跳过算成功，
// 而「任务进行中」这类还没有结论的跳过留在待执行里。
func TestBuildTaskDaySummarySkipSignedCountsAsSuccess(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 50, 0, 0, taskLocation())
	configs := []repository.SiteTaskConfig{
		{SiteCode: "zm", Nickname: "织梦", TaskID: "1", Enabled: true, FirstRunAt: "2026-12-04 08:00:00", NextRunAt: "2026-12-05 08:00:00"},
		{SiteCode: "xyg", Nickname: "星陨阁", TaskID: "2", Enabled: true, FirstRunAt: "2026-12-04 08:00:00", NextRunAt: "2026-12-04 13:00:00"},
	}
	logs := []repository.SiteTaskLog{
		{SiteCode: "zm", TaskID: "1", Status: "skip", Message: "站点显示已领取", CreatedAt: "2026-12-04 08:02:00"},
		{SiteCode: "xyg", TaskID: "2", Status: "skip", Message: "任务进行中", CreatedAt: "2026-12-04 08:03:00"},
	}
	summary := buildTaskDaySummary("2026-12-04", configs, logs, now)
	if summary.Success != 1 || summary.Failed != 0 || summary.Pending != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.PendingTasks[0].Nickname != "星陨阁" {
		t.Fatalf("进行中应留在待执行：%+v", summary.PendingTasks)
	}
}

// TestBuildTaskDaySummarySkipsPlanStartingTomorrow 验证明天才开始跑的计划不算进「今日需执行」。
func TestBuildTaskDaySummarySkipsPlanStartingTomorrow(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 50, 0, 0, taskLocation())
	configs := []repository.SiteTaskConfig{
		{SiteCode: "new", Nickname: "新站", TaskID: "1", Enabled: true, FirstRunAt: "2026-12-05 08:00:00", NextRunAt: "2026-12-05 08:00:00"},
	}
	summary := buildTaskDaySummary("2026-12-04", configs, nil, now)
	if summary.Total != 0 {
		t.Fatalf("明天才跑的计划不该进今天的清单：%+v", summary)
	}
	if summary.Text != "今日没有需要执行的任务计划" {
		t.Fatalf("text = %q", summary.Text)
	}
}

// TestBuildTaskDaySummaryJustDueShowsImminent 验证「刚过点、调度器还没巡检」的计划
// 仍然算下一个执行（写成「即将执行」），而不是被更晚的任务顶掉。
func TestBuildTaskDaySummaryJustDueShowsImminent(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 50, 0, 0, taskLocation())
	configs := []repository.SiteTaskConfig{
		{SiteCode: "due", Nickname: "到点站", TaskID: "1", Enabled: true, FirstRunAt: "2026-12-04 12:47:00", NextRunAt: "2026-12-04 12:47:00"},
		{SiteCode: "later", Nickname: "晚点站", TaskID: "2", Enabled: true, FirstRunAt: "2026-12-04 18:00:00", NextRunAt: "2026-12-04 18:00:00"},
	}
	summary := buildTaskDaySummary("2026-12-04", configs, nil, now)
	if summary.NextRunAt != "2026-12-04 12:47:00" || summary.NextRunLabel != "即将执行" {
		t.Fatalf("next run = %q / %q", summary.NextRunAt, summary.NextRunLabel)
	}
	// 昨天的到点计划已经过期，不能再当成「下一个」。
	stale := []repository.SiteTaskConfig{
		{SiteCode: "stale", Nickname: "过期站", TaskID: "1", Enabled: true, FirstRunAt: "2026-12-03 08:00:00", NextRunAt: "2026-12-03 08:00:00"},
	}
	if got := buildTaskDaySummary("2026-12-04", stale, nil, now); got.NextRunAt != "" {
		t.Fatalf("过期计划不该成为下一个执行：%+v", got)
	}
}

// TestNextRunLabel 验证横条上的时间文案：今天只显示时分，跨天带上日期。
func TestNextRunLabel(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 50, 0, 0, taskLocation())
	if got := nextRunLabel("2026-12-04 13:30:00", now); got != "13:30" {
		t.Fatalf("今天 = %q", got)
	}
	if got := nextRunLabel("2026-12-05 08:00:00", now); got != "明天 08:00" {
		t.Fatalf("明天 = %q", got)
	}
	if got := nextRunLabel("2026-12-06 08:00:00", now); got != "12-06 08:00" {
		t.Fatalf("跨天 = %q", got)
	}
	if got := nextRunLabel("", now); got != "" {
		t.Fatalf("空时间 = %q", got)
	}
}
