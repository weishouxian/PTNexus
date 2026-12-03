package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newResourceInfoTestRepo 构造一个基于内存 SQLite 的资源信息仓储（仅测试用）。
func newResourceInfoTestRepo(t *testing.T) *MigrateRepository {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&ResourceInfo{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return NewMigrateRepository(&Store{DB: db, DBType: "sqlite"})
}

// 已存在的记录默认不改，但抓到年份时要覆盖旧值（片名含年份曾被存成 2049）。
func TestUpsertResourceInfoOverwritesYear(t *testing.T) {
	repo := newResourceInfoTestRepo(t)

	first := &ResourceInfo{
		Title:    "银翼杀手2049",
		Year:     "2049",
		DoubanID: "10512661",
		Summary:  "◎年　　代　2017",
	}
	if err := repo.UpsertResourceInfo(first); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}

	second := &ResourceInfo{
		Title:    "银翼杀手2049",
		Year:     "2017",
		DoubanID: "10512661",
		Summary:  "◎年　　代　2017",
	}
	if err := repo.UpsertResourceInfo(second); err != nil {
		t.Fatalf("二次写入失败: %v", err)
	}

	rows, _, err := repo.ListResourceInfos("银翼杀手", 1, 20)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("应只有 1 条记录，实际 %d 条", len(rows))
	}
	if rows[0].Year != "2017" {
		t.Fatalf("年份应被覆盖为 2017，实际 %q", rows[0].Year)
	}
}

// 本次没解析出年份时不能把已有年份清空。
func TestUpsertResourceInfoKeepsYearWhenEmpty(t *testing.T) {
	repo := newResourceInfoTestRepo(t)

	if err := repo.UpsertResourceInfo(&ResourceInfo{Title: "某片", Year: "1994", DoubanID: "1"}); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	if err := repo.UpsertResourceInfo(&ResourceInfo{Title: "某片", Year: "", DoubanID: "1"}); err != nil {
		t.Fatalf("二次写入失败: %v", err)
	}

	rows, _, err := repo.ListResourceInfos("某片", 1, 20)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 1 || rows[0].Year != "1994" {
		t.Fatalf("空年份不应覆盖旧值，实际 %+v", rows)
	}
}

// 年份没变化时不做无谓写入（updated_at 保持不变）。
func TestUpsertResourceInfoSkipsIdenticalYear(t *testing.T) {
	repo := newResourceInfoTestRepo(t)

	if err := repo.UpsertResourceInfo(&ResourceInfo{Title: "某片", Year: "2026", DoubanID: "2"}); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	rows, _, err := repo.ListResourceInfos("某片", 1, 20)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	before := rows[0].UpdatedAt

	if err := repo.UpsertResourceInfo(&ResourceInfo{Title: "某片", Year: "2026", DoubanID: "2"}); err != nil {
		t.Fatalf("二次写入失败: %v", err)
	}
	rows, _, err = repo.ListResourceInfos("某片", 1, 20)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if rows[0].UpdatedAt != before {
		t.Fatalf("年份未变化时不应更新 updated_at：before=%s after=%s", before, rows[0].UpdatedAt)
	}
}
