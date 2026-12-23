package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestClearExceptPendingKeepsQueuedAndPendingAutoAdd 清空日志只保留「待发布」与「待补偿」。
func TestClearExceptPendingKeepsQueuedAndPendingAutoAdd(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:clear_except_pending?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&PublishLogEntry{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	repo := NewPublishLogRepository(&Store{DB: db, DBType: "sqlite"})

	rows := []PublishLogEntry{
		{Trigger: "manual", TargetSite: "a", Status: "queued"},
		{Trigger: "manual", TargetSite: "b", Status: "failed", AutoAddStatus: AutoAddStatusFailed},
		{Trigger: "manual", TargetSite: "c", Status: "success", AutoAddStatus: AutoAddStatusRetrying},
		{Trigger: "manual", TargetSite: "d", Status: "success", AutoAddStatus: AutoAddStatusOK},
		{Trigger: "manual", TargetSite: "e", Status: "failed", AutoAddStatus: AutoAddStatusAbandoned},
		{Trigger: "manual", TargetSite: "f", Status: "success"},
		{Trigger: "manual", TargetSite: "g", Status: "cancelled", AutoAddStatus: AutoAddStatusIgnored},
		{Trigger: "manual", TargetSite: "h"},
	}
	for i := range rows {
		if _, err := repo.Insert(&rows[i]); err != nil {
			t.Fatalf("写入日志失败: %v", err)
		}
	}

	deleted, err := repo.ClearExceptPending()
	if err != nil {
		t.Fatalf("清空日志失败: %v", err)
	}
	if deleted != 5 {
		t.Fatalf("期望删除 5 条，实际 %d", deleted)
	}

	var kept []PublishLogEntry
	if err := db.Order("id ASC").Find(&kept).Error; err != nil {
		t.Fatalf("读取剩余日志失败: %v", err)
	}
	if len(kept) != 3 {
		t.Fatalf("期望保留 3 条，实际 %d", len(kept))
	}
	wantSites := map[string]bool{"a": true, "b": true, "c": true}
	for _, row := range kept {
		if !wantSites[row.TargetSite] {
			t.Fatalf("不应保留站点 %q（status=%q auto_add_status=%q）", row.TargetSite, row.Status, row.AutoAddStatus)
		}
	}
}
