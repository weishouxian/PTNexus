package repository

import (
	"strings"
	"testing"
)

// TestSiteTaskLogQueryExcludesSignin 验证执行日志的签到过滤口径：
// 默认排除签到；配 ExcludeTaskKeepStatus 后只隐藏签到成功/跳过、保留签到失败；清空时签到全部保留。
func TestSiteTaskLogQueryExcludesSignin(t *testing.T) {
	repo := newSiteTaskConfigTestRepo(t)
	rows := []SiteTaskLog{
		{SiteCode: "nicept", Nickname: "老师", TaskID: "builtin:signin", TaskName: "每日签到", Status: "success", Message: "签到成功", CreatedAt: "2026-12-31 00:05:00"},
		{SiteCode: "hdarea", Nickname: "好大", TaskID: "builtin:signin", TaskName: "每日签到", Status: "skip", Message: "今日已签到", CreatedAt: "2026-12-31 00:05:10"},
		{SiteCode: "tangpt", Nickname: "躺平", TaskID: "builtin:signin", TaskName: "每日签到", Status: "fail", Message: "签到页上没有识别到签到表单", CreatedAt: "2026-12-31 00:05:20"},
		{SiteCode: "xingyunge", Nickname: "星陨阁", TaskID: "5", TaskName: "发种发种", Status: "success", Message: "已领取", Claimed: 1, CreatedAt: "2026-12-31 00:06:00"},
	}
	for _, row := range rows {
		if err := repo.InsertLog(row); err != nil {
			t.Fatalf("写日志失败: %v", err)
		}
	}

	// 不排除：四条都在（确认排除逻辑真起作用，而不是本来就没有签到行）。
	all, err := repo.QueryLogs(SiteTaskLogQuery{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if all.Total != 4 {
		t.Fatalf("未排除时 total = %d, want 4", all.Total)
	}

	// 整类排除签到：只剩普通任务日志。
	page, err := repo.QueryLogs(SiteTaskLogQuery{ExcludeTaskID: "builtin:signin", Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].TaskID != "5" {
		t.Fatalf("排除签到后结果不符: total=%d items=%+v", page.Total, page.Items)
	}

	// 只保留签到失败：成功/跳过隐藏，失败与普通任务日志仍展示。
	kept, err := repo.QueryLogs(SiteTaskLogQuery{
		ExcludeTaskID:         "builtin:signin",
		ExcludeTaskKeepStatus: "fail",
		Page:                  1,
		PageSize:              20,
	})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if kept.Total != 2 {
		t.Fatalf("保留签到失败后 total = %d, want 2: %+v", kept.Total, kept.Items)
	}
	var sawFail, sawTask bool
	for _, item := range kept.Items {
		if item.TaskID == "builtin:signin" {
			if item.Status != "fail" {
				t.Fatalf("只应保留签到 fail，实际: %+v", item)
			}
			sawFail = true
			continue
		}
		if item.TaskID == "5" {
			sawTask = true
		}
	}
	if !sawFail || !sawTask {
		t.Fatalf("结果应含签到失败与普通任务日志: %+v", kept.Items)
	}

	// 清空同样排除签到（不传 keepStatus）：所有签到日志都应保留。
	removed, err := repo.ClearLogs(SiteTaskLogQuery{ExcludeTaskID: "builtin:signin"})
	if err != nil {
		t.Fatalf("清空失败: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	left, err := repo.QueryLogs(SiteTaskLogQuery{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if left.Total != 3 {
		t.Fatalf("清空后应剩 3 条签到日志: total=%d items=%+v", left.Total, left.Items)
	}
	for _, item := range left.Items {
		if !strings.EqualFold(item.TaskID, "builtin:signin") {
			t.Fatalf("清空不应删掉普通任务日志: %+v", item)
		}
	}
}
