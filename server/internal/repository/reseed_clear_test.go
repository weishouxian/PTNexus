package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newReseedTestRepo 建一个内存 sqlite 的 reseed_records 仓库。
func newReseedTestRepo(t *testing.T) *ReseedRepository {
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
	repo := NewReseedRepository(&Store{DB: db, DBType: "sqlite"})
	if err := repo.Migrate(); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}
	return repo
}

// TestReseedClearRemovesAllRecords 校验清空记录返回删除条数并把表清干净。
func TestReseedClearRemovesAllRecords(t *testing.T) {
	repo := newReseedTestRepo(t)

	for i, status := range []string{"added", "duplicate", "failed"} {
		err := repo.Add(ReseedRecord{
			TaskID:      "task-1",
			TorrentName: fmt.Sprintf("种子-%d", i),
			TargetSite:  "不可说",
			Status:      status,
		})
		if err != nil {
			t.Fatalf("add record failed: %v", err)
		}
	}

	rows, total, err := repo.List(ReseedRecordFilter{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if total != 3 || len(rows) != 3 {
		t.Fatalf("expected 3 records, got total=%d rows=%d", total, len(rows))
	}

	deleted, err := repo.Clear()
	if err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	if deleted != 3 {
		t.Fatalf("expected 3 deleted rows, got %d", deleted)
	}

	rows, total, err = repo.List(ReseedRecordFilter{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("list after clear failed: %v", err)
	}
	if total != 0 || len(rows) != 0 {
		t.Fatalf("expected empty after clear, got total=%d rows=%d", total, len(rows))
	}
}

// TestReseedClearOnEmptyTable 校验空表清空不报错、返回 0。
func TestReseedClearOnEmptyTable(t *testing.T) {
	repo := newReseedTestRepo(t)
	deleted, err := repo.Clear()
	if err != nil {
		t.Fatalf("clear on empty table failed: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("expected 0 deleted rows, got %d", deleted)
	}
}
