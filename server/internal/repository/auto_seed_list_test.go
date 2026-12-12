package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newAutoSeedItemTestRepo 构造基于内存 SQLite 的自动发种记录仓储（仅测试用）。
func newAutoSeedItemTestRepo(t *testing.T) *AutoSeedRepository {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&AutoSeedItem{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return NewAutoSeedRepository(&Store{DB: db, DBType: "sqlite"})
}

// 列表按 rule_id 筛选：自动发种列表新增「按规则筛选」，未指定规则（0）时必须返回全部，
// 含手动添加（rule_id=0）的条目，避免默认收起数据。
func TestAutoSeedListFiltersByRule(t *testing.T) {
	repo := newAutoSeedItemTestRepo(t)
	rows := []AutoSeedItem{
		{RuleID: 8, Name: "规则 8 的 A", Status: AutoSeedItemStatusPending},
		{RuleID: 8, Name: "规则 8 的 B", Status: AutoSeedItemStatusPushed},
		{RuleID: 9, Name: "规则 9 的 C", Status: AutoSeedItemStatusPending},
		{RuleID: 0, Name: "手动添加的 D", Status: AutoSeedItemStatusPending},
	}
	for i := range rows {
		if err := repo.store.DB.Create(&rows[i]).Error; err != nil {
			t.Fatalf("写入记录失败: %v", err)
		}
	}

	got, total, err := repo.ListItems(AutoSeedListQuery{RuleID: 8, PageSize: 50})
	if err != nil {
		t.Fatalf("按规则查询失败: %v", err)
	}
	if total != 2 || len(got) != 2 {
		t.Fatalf("规则 8 应有 2 条，实际 total=%d len=%d", total, len(got))
	}
	for _, row := range got {
		if row.RuleID != 8 {
			t.Fatalf("返回了其它规则的记录: %+v", row)
		}
	}

	all, allTotal, err := repo.ListItems(AutoSeedListQuery{PageSize: 50})
	if err != nil {
		t.Fatalf("查询全部失败: %v", err)
	}
	if allTotal != 4 || len(all) != 4 {
		t.Fatalf("未指定规则应返回全部 4 条，实际 total=%d len=%d", allTotal, len(all))
	}

	manual, manualTotal, err := repo.ListItems(AutoSeedListQuery{RuleID: 0, PageSize: 50})
	if err != nil {
		t.Fatalf("rule_id=0 查询失败: %v", err)
	}
	if manualTotal != 4 || len(manual) != 4 {
		t.Fatalf("rule_id=0 应等价于全部 4 条，实际 total=%d len=%d", manualTotal, len(manual))
	}
}
