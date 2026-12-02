package sitetask

import (
	"strings"
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// TestBuildSigninDaySummaryCounts 验证三类站点各归各位，并给出人话汇总。
func TestBuildSigninDaySummaryCounts(t *testing.T) {
	day := "2026-12-01"
	states := []repository.SiteTaskState{
		{SiteCode: "zm", Nickname: "织梦", SigninSupport: signinSupportAttendance},
		{SiteCode: "xyg", Nickname: "星陨阁", SigninSupport: signinSupportAttendance},
		{SiteCode: "qg", Nickname: "青蛙", SigninSupport: signinSupportAttendance},
		{SiteCode: "none", Nickname: "没签到的站", SigninSupport: signinSupportNone},
		{SiteCode: "blank", Nickname: "未配置签到页的站"},
	}
	logs := []repository.SiteTaskLog{
		{SiteCode: "zm", TaskID: builtinSigninTaskID, Status: "success", Message: "签到成功", CreatedAt: "2026-12-01 08:03:11"},
		{SiteCode: "xyg", TaskID: builtinSigninTaskID, Status: "fail", Message: "站点未确认签到（页面仍显示可签到）", CreatedAt: "2026-12-01 08:07:40"},
	}
	summary := buildSigninDaySummary(day, states, logs)

	if summary.Total != 3 || summary.Success != 1 || summary.Failed != 1 || summary.Pending != 1 {
		t.Fatalf("counts = total %d / success %d / failed %d / pending %d", summary.Total, summary.Success, summary.Failed, summary.Pending)
	}
	if summary.FailedSites[0].Nickname != "星陨阁" {
		t.Fatalf("失败站点 = %+v", summary.FailedSites)
	}
	want := "签到成功 1 个站，失败 1 个站（星陨阁），待签到 1 个站"
	if summary.Text != want {
		t.Fatalf("text = %q, want %q", summary.Text, want)
	}
}

// TestBuildSigninDaySummaryLatestLogWins 验证同一天多轮执行时以最后一条为准（失败重试成功后算成功）。
func TestBuildSigninDaySummaryLatestLogWins(t *testing.T) {
	states := []repository.SiteTaskState{
		{SiteCode: "zm", Nickname: "织梦", SigninSupport: signinSupportAttendance},
	}
	logs := []repository.SiteTaskLog{
		{SiteCode: "zm", Status: "fail", Message: "请求超时", CreatedAt: "2026-12-01 08:01:00"},
		{SiteCode: "zm", Status: "success", Message: "签到成功", CreatedAt: "2026-12-01 08:06:00"},
	}
	summary := buildSigninDaySummary("2026-12-01", states, logs)
	if summary.Success != 1 || summary.Failed != 0 {
		t.Fatalf("重试成功后应算成功，得到 %+v", summary)
	}
}

// TestBuildSigninDaySummarySkipSignedCountsAsSuccess 验证「今日已签到」的跳过不算失败。
func TestBuildSigninDaySummarySkipSignedCountsAsSuccess(t *testing.T) {
	states := []repository.SiteTaskState{
		{SiteCode: "zm", Nickname: "织梦", SigninSupport: signinSupportAttendance},
	}
	logs := []repository.SiteTaskLog{
		{SiteCode: "zm", Status: "skip", Message: "今日已签到", CreatedAt: "2026-12-01 08:02:00"},
	}
	summary := buildSigninDaySummary("2026-12-01", states, logs)
	if summary.Success != 1 || summary.Text != "签到成功 1 个站" {
		t.Fatalf("summary = %+v", summary)
	}
}

// TestBuildSigninDaySummaryFromStateWhenNoLog 验证没建计划的站点靠快照里的签到时间算成功。
func TestBuildSigninDaySummaryFromStateWhenNoLog(t *testing.T) {
	states := []repository.SiteTaskState{
		{
			SiteCode:      "zm",
			Nickname:      "织梦",
			SigninSupport: signinSupportAttendance,
			SigninStatus:  signinStatusSigned,
			SigninLastAt:  "2026-12-01 07:40:00",
		},
	}
	summary := buildSigninDaySummary("2026-12-01", states, nil)
	if summary.Success != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	// 昨天签的不算今天：这一天应当是 pending。
	other := buildSigninDaySummary("2026-12-02", states, nil)
	if other.Pending != 1 || other.Success != 0 {
		t.Fatalf("跨天误判：%+v", other)
	}
}

// TestSigninSummaryTextEmpty 验证没有可签到站点时的兜底文案。
func TestSigninSummaryTextEmpty(t *testing.T) {
	text := signinSummaryText(SigninDaySummary{Date: "2026-12-01"})
	if !strings.Contains(text, "signin_targets.go") {
		t.Fatalf("text = %q", text)
	}
}

// TestSigninSummaryTextTruncatesNames 验证失败站点太多时只点前 8 个名字。
func TestSigninSummaryTextTruncatesNames(t *testing.T) {
	summary := SigninDaySummary{Failed: 10}
	for index := 0; index < 10; index++ {
		summary.FailedSites = append(summary.FailedSites, SigninSiteBrief{Nickname: string(rune('a' + index))})
	}
	summary.Total = 10
	text := signinSummaryText(summary)
	if !strings.Contains(text, "等 10 站") {
		t.Fatalf("text = %q", text)
	}
}

// TestNextSigninRunTime 验证基准点已过就排到明天，且随机延后不越界。
func TestNextSigninRunTime(t *testing.T) {
	loc := taskLocation()
	morning := time.Date(2026, 12, 1, 7, 0, 0, 0, loc)
	next := nextSigninRunTime(morning, 8, 0, 10)
	if next.Day() != 1 || next.Hour() != 8 || next.Minute() > 10 {
		t.Fatalf("07:00 应排到今天 08:00~08:10，得到 %s", next)
	}
	afternoon := time.Date(2026, 12, 1, 9, 0, 0, 0, loc)
	later := nextSigninRunTime(afternoon, 8, 0, 10)
	if later.Day() != 2 || later.Hour() != 8 {
		t.Fatalf("09:00 应排到明天 08:00~08:10，得到 %s", later)
	}
	// jitter=0 时不加任何随机偏移。
	exact := nextSigninRunTime(morning, 8, 0, 0)
	if exact.Hour() != 8 || exact.Minute() != 0 || exact.Second() != 0 {
		t.Fatalf("jitter=0 应严格 08:00:00，得到 %s", exact)
	}
}

// TestNormalizeSigninBatchInputDefaults 验证空 body 走默认（每天 08:00 + 随机 10 分钟），
// 而不是被零值当成「每天 0 点」。
func TestNormalizeSigninBatchInputDefaults(t *testing.T) {
	hour, minute, jitter, enabled := normalizeSigninBatchInput(SigninPlanBatchInput{})
	if hour != 8 || minute != 0 || jitter != 10 || !enabled {
		t.Fatalf("默认值 = %d:%d jitter=%d enabled=%v", hour, minute, jitter, enabled)
	}
	// 显式传 0:00 与 0 延后要生效（指针非 nil 才算「传了」）。
	zero, zeroMinute, noJitter := 0, 0, 0
	hour, minute, jitter, _ = normalizeSigninBatchInput(SigninPlanBatchInput{
		Hour: &zero, Minute: &zeroMinute, JitterMinutes: &noJitter,
	})
	if hour != 0 || minute != 0 || jitter != 0 {
		t.Fatalf("显式 0 点 = %d:%d jitter=%d", hour, minute, jitter)
	}
}

// TestSigninBatchMessage 验证批量建计划的提示语。
func TestSigninBatchMessage(t *testing.T) {
	message := signinBatchMessage(SigninPlanBatchResult{Created: 3, Kept: 2, NoSupport: 5}, 8, 0, 10)
	for _, want := range []string{"已设置 3 个签到计划", "08:00–08:10 随机", "保留 2 个已有计划", "跳过 5 个未配置签到页的站点"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message = %q，缺少 %q", message, want)
		}
	}
}
