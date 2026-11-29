package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newSiteTaskTestRepo 建一个内存 sqlite 的 site_task_states 仓库。
func newSiteTaskTestRepo(t *testing.T) *SiteTaskRepository {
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
	repo := NewSiteTaskRepository(&Store{DB: db, DBType: "sqlite"})
	if err := repo.Migrate(); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}
	return repo
}

// TestSiteTaskSaveKeepsSingleRow 验证同一站点反复保存只保留一行（site_code 唯一）。
func TestSiteTaskSaveKeepsSingleRow(t *testing.T) {
	repo := newSiteTaskTestRepo(t)
	state := SiteTaskState{
		SiteCode:      "hdsky",
		Nickname:      "天空",
		Enabled:       true,
		FirstRunAt:    "2026-11-28 10:10:10",
		IntervalValue: 1,
		IntervalUnit:  "day",
		DelayMinutes:  10,
		RunsDone:      0,
		NextRunAt:     "2026-11-29 10:20:10",
	}
	if err := repo.Save(state); err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	state.RunsDone = 1
	state.NextRunAt = "2026-11-30 10:30:10"
	if err := repo.Save(state); err != nil {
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
	if list[0].CreatedAt == "" || list[0].UpdatedAt == "" {
		t.Fatalf("时间戳未写入 实际=%+v", list[0])
	}

	got, err := repo.GetBySiteCode("hdsky")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got.ID != list[0].ID {
		t.Fatalf("按站点代码查询结果不一致 id=%d vs %d", got.ID, list[0].ID)
	}
	missing, err := repo.GetBySiteCode("nope")
	if err != nil {
		t.Fatalf("查询不存在的站点应返回空值而非错误: %v", err)
	}
	if missing.ID != 0 {
		t.Fatalf("不存在的站点应返回空结构 实际=%+v", missing)
	}
}
