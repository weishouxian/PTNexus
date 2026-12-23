package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestSeedParameterBasicsWarnings 校验「一种多站」列表使用的告警聚合：
// 同一种子名跨站点行的 warnings_json 去重并集，空值/非法 JSON 不报错。
func TestSeedParameterBasicsWarnings(t *testing.T) {
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.Exec(`CREATE TABLE seed_parameters (
		name TEXT,
		type TEXT,
		medium TEXT,
		source TEXT,
		tags TEXT,
		warning_count INTEGER NOT NULL DEFAULT 0,
		warnings_json TEXT,
		is_reviewed INTEGER NOT NULL DEFAULT 0,
		updated_at TEXT
	)`).Error; err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	rows := []struct {
		name         string
		warningCount int
		warningsJSON string
		isReviewed   int
		updatedAt    string
	}{
		{"Show.A", 1, `[{"key":"poster-empty","label":"缺少海报","message":"缺海报"}]`, 0, "2026-12-17 10:00:00"},
		{"Show.A", 2, `[{"key":"poster-empty","label":"缺少海报","message":"缺海报"},{"key":"summary-empty","label":"缺少简介","message":"缺简介"}]`, 1, "2026-12-17 11:00:00"},
		{"Show.B", 0, ``, 0, "2026-12-17 10:00:00"},
		{"Show.BadJSON", 0, `not-json`, 0, "2026-12-17 10:00:00"},
	}
	for _, row := range rows {
		if err := db.Exec(
			`INSERT INTO seed_parameters (name, type, medium, source, tags, warning_count, warnings_json, is_reviewed, updated_at)
			 VALUES (?, '', '', '', '', ?, ?, ?, ?)`,
			row.name, row.warningCount, row.warningsJSON, row.isReviewed, row.updatedAt,
		).Error; err != nil {
			t.Fatalf("写入测试数据失败: %v", err)
		}
	}

	repo := NewTorrentDataRepository(&Store{DB: db, DBType: "sqlite"})
	basics, err := repo.SeedParameterBasicsByNames()
	if err != nil {
		t.Fatalf("汇总失败: %v", err)
	}

	a := basics["Show.A"]
	if len(a.Warnings) != 2 {
		t.Fatalf("期望去重并集 2 条告警，实际 %d 条：%+v", len(a.Warnings), a.Warnings)
	}
	if a.Warnings[0].Key != "poster-empty" || a.Warnings[1].Key != "summary-empty" {
		t.Fatalf("告警顺序或内容不符: %+v", a.Warnings)
	}
	if len(basics["Show.B"].Warnings) != 0 {
		t.Fatalf("无告警种子不应有告警: %+v", basics["Show.B"].Warnings)
	}
	if len(basics["Show.BadJSON"].Warnings) != 0 {
		t.Fatalf("非法 JSON 应降级为空告警: %+v", basics["Show.BadJSON"].Warnings)
	}
}
