package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newAutoSeedTestRepo 构造一个基于内存 SQLite 的自动发种仓储（仅测试用）。
func newAutoSeedTestRepo(t *testing.T) *AutoSeedRepository {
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

func insertProgressItem(t *testing.T, repo *AutoSeedRepository, status, downloaderID string) {
	t.Helper()
	item := AutoSeedItem{
		RuleID:       1,
		SourceSite:   "测试站",
		Name:         "测试种子",
		Status:       status,
		DownloaderID: downloaderID,
		UpdatedAt:    "2026-12-03 20:00:00",
	}
	if err := repo.store.DB.Create(&item).Error; err != nil {
		t.Fatalf("写入记录失败: %v", err)
	}
}

// 进度同步只取还在流程里的记录：已发布/已清理/已拒绝的不再同步，
// 否则没有规则时仍会每分钟调用下载器并回写一堆没变化的进度。
func TestListProgressSyncItemsSkipsTerminalStatuses(t *testing.T) {
	repo := newAutoSeedTestRepo(t)
	insertProgressItem(t, repo, AutoSeedItemStatusPending, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusPushed, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusOrganized, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusPublished, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusRetained, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusRejected, "dl-1")

	rows, err := repo.ListProgressSyncItems("")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("应只返回 3 条在流程中的记录，实际 %d 条", len(rows))
	}
	for _, row := range rows {
		switch row.Status {
		case AutoSeedItemStatusPending, AutoSeedItemStatusPushed, AutoSeedItemStatusOrganized:
		default:
			t.Fatalf("不应返回 %q 状态的记录", row.Status)
		}
	}
}

// 只剩已发布/已清理的记录时（例如规则全删了），同步列表必须为空，调度器才不会去碰下载器。
func TestListProgressSyncItemsEmptyWhenOnlyTerminal(t *testing.T) {
	repo := newAutoSeedTestRepo(t)
	insertProgressItem(t, repo, AutoSeedItemStatusPublished, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusRetained, "dl-2")

	rows, err := repo.ListProgressSyncItems("")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("只剩终态记录时应返回空，实际 %d 条", len(rows))
	}
}

// 展示用的 ListProgressItems 仍然返回全部记录，下载器进度页不受影响。
func TestListProgressItemsStillReturnsAll(t *testing.T) {
	repo := newAutoSeedTestRepo(t)
	insertProgressItem(t, repo, AutoSeedItemStatusPublished, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusRetained, "dl-1")

	rows, err := repo.ListProgressItems("")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("展示列表应返回全部 2 条记录，实际 %d 条", len(rows))
	}
}

// 指定下载器时按下载器过滤。
func TestListProgressSyncItemsFiltersByDownloader(t *testing.T) {
	repo := newAutoSeedTestRepo(t)
	insertProgressItem(t, repo, AutoSeedItemStatusPushed, "dl-1")
	insertProgressItem(t, repo, AutoSeedItemStatusPushed, "dl-2")

	rows, err := repo.ListProgressSyncItems("dl-2")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 1 || rows[0].DownloaderID != "dl-2" {
		t.Fatalf("应只返回 dl-2 的 1 条记录，实际 %d 条", len(rows))
	}
}
