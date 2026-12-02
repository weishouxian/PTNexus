package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newSigninCapTestRepo 构造一个基于内存 SQLite 的签到能力仓储（仅测试用）。
func newSigninCapTestRepo(t *testing.T) *SiteSigninCapRepository {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("取 sql.DB 失败: %v", err)
	}
	// 内存库共享缓存下必须单连接，否则每个连接看到的是不同的库。
	sqlDB.SetMaxOpenConns(1)
	repo := NewSiteSigninCapRepository(&Store{DB: db, DBType: "sqlite"})
	if err := repo.Migrate(); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return repo
}

// TestSaveSigninCapUpsertKeepsProbedAt 验证按 site_code upsert：新建后再写是更新而不是插新行，
// 且 ProbedAt（首次确认能力的时间）不会被后续探测覆盖。
func TestSaveSigninCapUpsertKeepsProbedAt(t *testing.T) {
	repo := newSigninCapTestRepo(t)

	if err := repo.Save(SiteSigninCap{
		SiteCode:   "zm",
		Nickname:   "织梦",
		Support:    "attendance",
		Path:       "/attendance.php",
		Method:     "POST",
		Status:     "unsigned",
		ProbedAt:   "2026-12-01 08:00:00",
		CheckedAt:  "2026-12-01 08:00:00",
		ProbeCount: 1,
	}); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}

	first, err := repo.GetBySiteCode("zm")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if first.ID == 0 || first.ProbedAt != "2026-12-01 08:00:00" || first.CreatedAt == "" {
		t.Fatalf("首次记录不完整: %+v", first)
	}

	// 第二轮：能力降级成 none，ProbedAt 不传（调用方不覆盖首次时间）。
	if err := repo.Save(SiteSigninCap{
		SiteCode:   "zm",
		Nickname:   "织梦",
		Support:    "none",
		CheckedAt:  "2026-12-02 08:00:00",
		ProbeCount: 2,
	}); err != nil {
		t.Fatalf("二次写入失败: %v", err)
	}

	second, err := repo.GetBySiteCode("zm")
	if err != nil {
		t.Fatalf("二次读取失败: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("应该是更新同一行，ID 从 %d 变成 %d", first.ID, second.ID)
	}
	if second.ProbedAt != "2026-12-01 08:00:00" {
		t.Fatalf("ProbedAt 被覆盖成 %q", second.ProbedAt)
	}
	if second.CreatedAt != first.CreatedAt {
		t.Fatalf("CreatedAt 被覆盖成 %q", second.CreatedAt)
	}
	if second.Support != "none" || second.ProbeCount != 2 {
		t.Fatalf("二次写入未生效: %+v", second)
	}

	// 全表只有一行。
	items, err := repo.List()
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("upsert 应保持一行，实际 %d 行", len(items))
	}
}

// TestListSigninCapsOrdersByNickname 验证清单按昵称排序（前端/脚本直接遍历）。
func TestListSigninCapsOrdersByNickname(t *testing.T) {
	repo := newSigninCapTestRepo(t)
	for _, item := range []SiteSigninCap{
		{SiteCode: "b", Nickname: "B站", Support: "attendance"},
		{SiteCode: "a", Nickname: "A站", Support: "none"},
	} {
		if err := repo.Save(item); err != nil {
			t.Fatalf("写入 %s 失败: %v", item.SiteCode, err)
		}
	}
	items, err := repo.List()
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(items) != 2 || items[0].Nickname != "A站" || items[1].Nickname != "B站" {
		t.Fatalf("排序不对: %+v", items)
	}
}

// TestDeleteSigninCap 验证站点删除后能力记录不留脏行。
func TestDeleteSigninCap(t *testing.T) {
	repo := newSigninCapTestRepo(t)
	if err := repo.Save(SiteSigninCap{SiteCode: "zm", Nickname: "织梦", Support: "attendance"}); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := repo.Delete("zm"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	got, err := repo.GetBySiteCode("zm")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.ID != 0 {
		t.Fatalf("删除后仍有记录: %+v", got)
	}
}
