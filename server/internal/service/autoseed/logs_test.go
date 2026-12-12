package autoseed

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/repository"
)

// newAutoSeedLogRepoForTest 构造基于内存 SQLite 的自动发种日志仓储（仅测试用）。
func newAutoSeedLogRepoForTest(t *testing.T) *repository.AutoSeedLogRepository {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&repository.AutoSeedLog{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return repository.NewAutoSeedLogRepository(&repository.Store{DB: db, DBType: "sqlite"})
}

// 规则级日志（RSS 拉取）要带上规则的 downloader_id，记录级日志优先用记录自身的下载器：
// 前端日志页签默认跟随顶部全局下载器，缺了这个字段就筛不出来。
func TestAppendRuleLogFillsDownloader(t *testing.T) {
	logRepo := newAutoSeedLogRepoForTest(t)
	service := &Service{logRepo: logRepo}

	rule := &repository.AutoSeedRule{ID: 1, Name: "规则A", DownloaderID: "dl-1", SourceSite: "站A"}
	service.appendRuleLog(rule, nil, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusInfo, "RSS 拉取完成")
	item := &repository.AutoSeedItem{ID: 9, Name: "资源A", TorrentID: "123", SourceSite: "站A", DownloaderID: "dl-2"}
	service.appendRuleLog(rule, item, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusSuccess, "已加入下载器")

	rows, total, err := logRepo.List(repository.AutoSeedLogQuery{PageSize: 50})
	if err != nil {
		t.Fatalf("查询日志失败: %v", err)
	}
	if total != 2 {
		t.Fatalf("应写入 2 条日志，实际 %d", total)
	}
	byMessage := map[string]repository.AutoSeedLog{}
	for _, row := range rows {
		byMessage[row.Message] = row
	}
	ruleLog, ok := byMessage["RSS 拉取完成"]
	if !ok {
		t.Fatalf("缺少规则级日志: %+v", rows)
	}
	if ruleLog.DownloaderID != "dl-1" || ruleLog.SourceSite != "站A" || ruleLog.Name != "规则A" {
		t.Fatalf("规则级日志归属不正确: %+v", ruleLog)
	}
	itemLog, ok := byMessage["已加入下载器"]
	if !ok {
		t.Fatalf("缺少记录级日志: %+v", rows)
	}
	if itemLog.DownloaderID != "dl-2" || itemLog.ItemID != 9 || itemLog.Name != "资源A" {
		t.Fatalf("记录级日志归属不正确: %+v", itemLog)
	}
}
