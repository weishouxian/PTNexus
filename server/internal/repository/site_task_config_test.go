package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newSiteTaskConfigTestRepo 建一个内存 sqlite 的任务级计划仓库。
func newSiteTaskConfigTestRepo(t *testing.T) *SiteTaskConfigRepository {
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
	repo := NewSiteTaskConfigRepository(&Store{DB: db, DBType: "sqlite"})
	if err := repo.Migrate(); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}
	return repo
}

// TestSiteTaskConfigSaveKeepsSingleRow 验证同一（站点 + 任务）反复保存只保留一行。
func TestSiteTaskConfigSaveKeepsSingleRow(t *testing.T) {
	repo := newSiteTaskConfigTestRepo(t)
	item := SiteTaskConfig{
		SiteCode:      "xingyunge",
		Nickname:      "星陨阁",
		TaskID:        "5",
		TaskName:      "发种发种",
		Enabled:       true,
		FirstRunAt:    "2026-11-28 10:10:10",
		IntervalValue: 1,
		IntervalUnit:  "day",
		DelayMinutes:  10,
		RunsDone:      0,
		NextRunAt:     "2026-11-29 10:20:10",
	}
	if err := repo.Save(item); err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	item.RunsDone = 1
	item.NextRunAt = "2026-11-30 10:30:10"
	if err := repo.Save(item); err != nil {
		t.Fatalf("再次保存失败: %v", err)
	}

	list, err := repo.List()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("行数不符 期望=1 实际=%d", len(list))
	}
	if list[0].RunsDone != 1 || list[0].NextRunAt != "2026-11-30 10:30:10" {
		t.Fatalf("轮次/下次时间未更新 实际=%+v", list[0])
	}

	// 同站不同任务必须是两行。
	if err := repo.Save(SiteTaskConfig{SiteCode: "xingyunge", TaskID: "6", TaskName: "刷刷刷"}); err != nil {
		t.Fatalf("保存第二个任务失败: %v", err)
	}
	if list, err = repo.List(); err != nil || len(list) != 2 {
		t.Fatalf("同站两个任务应有 2 行 实际=%d err=%v", len(list), err)
	}

	// 按 (site, task) 精确取，且不存在时返回空结构。
	got, err := repo.Get("xingyunge", "5")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got.TaskName != "发种发种" {
		t.Fatalf("查询结果不符 实际=%+v", got)
	}
	missing, err := repo.Get("xingyunge", "999")
	if err != nil {
		t.Fatalf("查询不存在的任务应返回空值而非错误: %v", err)
	}
	if missing.ID != 0 {
		t.Fatalf("不存在的任务应返回空结构 实际=%+v", missing)
	}
}

// TestSiteTaskConfigDeleteBySite 验证按站点清理计划。
func TestSiteTaskConfigDeleteBySite(t *testing.T) {
	repo := newSiteTaskConfigTestRepo(t)
	for _, id := range []string{"1", "2"} {
		if err := repo.Save(SiteTaskConfig{SiteCode: "hdsky", TaskID: id, TaskName: "t" + id}); err != nil {
			t.Fatalf("保存失败: %v", err)
		}
	}
	if err := repo.Save(SiteTaskConfig{SiteCode: "keep", TaskID: "1", TaskName: "other"}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if err := repo.DeleteBySite("hdsky"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	list, err := repo.List()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(list) != 1 || list[0].SiteCode != "keep" {
		t.Fatalf("应只剩另一个站点 实际=%+v", list)
	}
}

// TestSiteTaskLogQueryAndPrune 验证日志分页、条件过滤与过期清理。
func TestSiteTaskLogQueryAndPrune(t *testing.T) {
	repo := newSiteTaskConfigTestRepo(t)
	rows := []SiteTaskLog{
		{SiteCode: "xingyunge", Nickname: "星陨阁", TaskID: "5", TaskName: "发种发种", TriggerType: "schedule", Status: "success", Message: "已领取", Claimed: 1, CreatedAt: "2026-11-28 10:20:10"},
		{SiteCode: "xingyunge", Nickname: "星陨阁", TaskID: "6", TaskName: "刷刷刷", TriggerType: "manual", Status: "skip", Message: "任务进行中", CreatedAt: "2026-11-28 11:20:10"},
		{SiteCode: "hdsky", Nickname: "天空", TaskID: "9", TaskName: "签到", TriggerType: "schedule", Status: "fail", Message: "Cookie 已失效", CreatedAt: "2026-11-28 12:20:10"},
		{SiteCode: "hdsky", Nickname: "天空", TaskID: "9", TaskName: "签到", TriggerType: "schedule", Status: "success", Message: "已领取", Claimed: 1, CreatedAt: "2020-01-01 00:00:00"},
	}
	for _, row := range rows {
		if err := repo.InsertLog(row); err != nil {
			t.Fatalf("写日志失败: %v", err)
		}
	}

	// 分页：时间倒序。
	page, err := repo.QueryLogs(SiteTaskLogQuery{Page: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 4 || len(page.Items) != 2 {
		t.Fatalf("分页不符 total=%d items=%d", page.Total, len(page.Items))
	}
	if page.Items[0].CreatedAt != "2026-11-28 12:20:10" {
		t.Fatalf("应按时间倒序 实际首条=%s", page.Items[0].CreatedAt)
	}

	// 按站点 + 任务过滤。
	page, err = repo.QueryLogs(SiteTaskLogQuery{SiteCode: "xingyunge", TaskID: "6", Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 1 || page.Items[0].Status != "skip" {
		t.Fatalf("站点+任务过滤不符 实际=%+v", page.Items)
	}

	// 按状态过滤。
	page, err = repo.QueryLogs(SiteTaskLogQuery{Status: "fail", Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 1 || page.Items[0].TaskName != "签到" {
		t.Fatalf("状态过滤不符 实际=%+v", page.Items)
	}

	// 关键字匹配说明文字。
	page, err = repo.QueryLogs(SiteTaskLogQuery{Keyword: "Cookie", Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("关键字过滤不符 total=%d", page.Total)
	}

	// 时间区间过滤。
	page, err = repo.QueryLogs(SiteTaskLogQuery{From: "2026-11-28 11:00:00", To: "2026-11-28 23:59:59", Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 2 {
		t.Fatalf("时间区间过滤不符 total=%d", page.Total)
	}

	// 清理 30 天前的日志：2020 年那条应被删除。
	removed, err := repo.PruneLogs(30)
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if removed != 1 {
		t.Fatalf("应删除 1 条过期日志 实际=%d", removed)
	}
	page, err = repo.QueryLogs(SiteTaskLogQuery{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if page.Total != 3 {
		t.Fatalf("清理后总数不符 total=%d", page.Total)
	}
}

// TestSiteTaskLogClear 验证清空日志：带条件只删命中行，无条件下清空整表。
func TestSiteTaskLogClear(t *testing.T) {
	repo := newSiteTaskConfigTestRepo(t)
	rows := []SiteTaskLog{
		{SiteCode: "xingyunge", Nickname: "星陨阁", TaskID: "5", TaskName: "发种发种", Status: "success", Message: "已领取", Claimed: 1, CreatedAt: "2026-11-28 10:20:10"},
		{SiteCode: "xingyunge", Nickname: "星陨阁", TaskID: "6", TaskName: "刷刷刷", Status: "skip", Message: "任务进行中", CreatedAt: "2026-11-28 11:20:10"},
		{SiteCode: "hdsky", Nickname: "天空", TaskID: "9", TaskName: "签到", Status: "fail", Message: "Cookie 已失效", CreatedAt: "2026-11-28 12:20:10"},
		{SiteCode: "hdsky", Nickname: "天空", TaskID: "9", TaskName: "签到", Status: "success", Message: "已领取", Claimed: 1, CreatedAt: "2026-11-28 13:20:10"},
	}
	for _, row := range rows {
		if err := repo.InsertLog(row); err != nil {
			t.Fatalf("写日志失败: %v", err)
		}
	}

	// 带站点条件：只删该站点的两条。
	removed, err := repo.ClearLogs(SiteTaskLogQuery{SiteCode: "hdsky"})
	if err != nil {
		t.Fatalf("按站点清空失败: %v", err)
	}
	if removed != 2 {
		t.Fatalf("应删除 2 条 实际=%d", removed)
	}
	page, _ := repo.QueryLogs(SiteTaskLogQuery{Page: 1, PageSize: 20})
	if page.Total != 2 {
		t.Fatalf("剩余应为 2 条 实际=%d", page.Total)
	}
	for _, item := range page.Items {
		if item.SiteCode != "xingyunge" {
			t.Fatalf("不该删掉其他站点 实际=%+v", page.Items)
		}
	}

	// 无条件：清空整表（要能越过 GORM 的全局删除保护）。
	removed, err = repo.ClearLogs(SiteTaskLogQuery{})
	if err != nil {
		t.Fatalf("清空全部失败: %v", err)
	}
	if removed != 2 {
		t.Fatalf("应删除剩余 2 条 实际=%d", removed)
	}
	page, _ = repo.QueryLogs(SiteTaskLogQuery{Page: 1, PageSize: 20})
	if page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("清空后应为空 实际 total=%d", page.Total)
	}

	// 空表再清一次：删除 0 条且不报错。
	removed, err = repo.ClearLogs(SiteTaskLogQuery{})
	if err != nil || removed != 0 {
		t.Fatalf("空表清空应无害 实际 removed=%d err=%v", removed, err)
	}

	// 带状态条件：只删命中的。
	if err := repo.InsertLog(SiteTaskLog{SiteCode: "hdsky", TaskID: "9", TaskName: "签到", Status: "fail", Message: "x", CreatedAt: "2026-11-28 12:20:10"}); err != nil {
		t.Fatalf("写日志失败: %v", err)
	}
	if err := repo.InsertLog(SiteTaskLog{SiteCode: "hdsky", TaskID: "9", TaskName: "签到", Status: "success", Message: "y", CreatedAt: "2026-11-28 13:20:10"}); err != nil {
		t.Fatalf("写日志失败: %v", err)
	}
	removed, err = repo.ClearLogs(SiteTaskLogQuery{Status: "fail"})
	if err != nil || removed != 1 {
		t.Fatalf("按状态清空应删 1 条 实际 removed=%d err=%v", removed, err)
	}
}
