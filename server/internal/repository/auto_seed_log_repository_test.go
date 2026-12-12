package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newAutoSeedLogTestRepo 构造基于内存 SQLite 的自动发种日志仓储（仅测试用）。
func newAutoSeedLogTestRepo(t *testing.T) *AutoSeedLogRepository {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&AutoSeedLog{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return NewAutoSeedLogRepository(&Store{DB: db, DBType: "sqlite"})
}

// 日志按 downloader_id 过滤：前端「自动发种日志」默认跟随顶部全局下载器，
// 未选下载器时必须返回全部，选了只返回该下载器的记录。
func TestAutoSeedLogListFiltersByDownloader(t *testing.T) {
	repo := newAutoSeedLogTestRepo(t)
	rows := []AutoSeedLog{
		{Stage: AutoSeedLogStagePull, Status: AutoSeedLogStatusInfo, Message: "A 拉取", DownloaderID: "dl-1"},
		{Stage: AutoSeedLogStagePublish, Status: AutoSeedLogStatusSuccess, Message: "A 发种", DownloaderID: "dl-1"},
		{Stage: AutoSeedLogStagePull, Status: AutoSeedLogStatusInfo, Message: "B 拉取", DownloaderID: "dl-2"},
		{Stage: AutoSeedLogStageProgress, Status: AutoSeedLogStatusInfo, Message: "旧日志（无下载器）"},
	}
	for _, row := range rows {
		if err := repo.Add(row); err != nil {
			t.Fatalf("写入日志失败: %v", err)
		}
	}

	got, total, err := repo.List(AutoSeedLogQuery{DownloaderID: "dl-1", PageSize: 50})
	if err != nil {
		t.Fatalf("查询日志失败: %v", err)
	}
	if total != 2 || len(got) != 2 {
		t.Fatalf("dl-1 日志应有 2 条，实际 total=%d len=%d", total, len(got))
	}
	for _, row := range got {
		if row.DownloaderID != "dl-1" {
			t.Fatalf("返回了其它下载器的日志: %+v", row)
		}
	}

	all, allTotal, err := repo.List(AutoSeedLogQuery{PageSize: 50})
	if err != nil {
		t.Fatalf("查询全部日志失败: %v", err)
	}
	if allTotal != 4 || len(all) != 4 {
		t.Fatalf("未选下载器应返回全部 4 条，实际 total=%d len=%d", allTotal, len(all))
	}
}
