package autoseed

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/repository"
)

// newDueRulesTestService 构造一个基于内存 SQLite 的自动发种服务（仅测试用）。
func newDueRulesTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&repository.AutoSeedRule{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	repo := repository.NewAutoSeedRepository(&repository.Store{DB: db, DBType: "sqlite"})
	manager, err := config.NewManager(config.RuntimePaths{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewService(repo, manager), db
}

// insertRule 写入一条规则；nextRunAt 为下次拉取时间（格式 yyyy-MM-dd HH:mm:ss）。
func insertRule(t *testing.T, db *gorm.DB, enabled bool, nextRunAt string) {
	t.Helper()
	rule := repository.AutoSeedRule{
		Name:                   "测试规则",
		Enabled:                enabled,
		SourceSite:             "测试站",
		RSSURL:                 "https://example.invalid/rss",
		DownloaderID:           "dl-1",
		PullIntervalMinutes:    30,
		PublishIntervalMinutes: 30,
		NextRunAt:              nextRunAt,
	}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatalf("写入规则失败: %v", err)
	}
}

// 没有配置任何规则时，调度器不应该去拉取：RSS 请求、详情抓取、下载器操作一律不发生。
func TestPullDueRulesSkipsWhenNoRules(t *testing.T) {
	svc, _ := newDueRulesTestService(t)

	pulled, err := svc.pullDueRules(time.Now())
	if err != nil {
		t.Fatalf("查询到期规则不应报错: %v", err)
	}
	if pulled != 0 {
		t.Fatalf("没有任何规则时不应拉取，实际拉取 %d 条", pulled)
	}
}

// 规则被暂停时同样不拉取。
func TestPullDueRulesSkipsDisabledRules(t *testing.T) {
	svc, db := newDueRulesTestService(t)
	past := "2026-01-01 00:00:00"
	insertRule(t, db, false, past)

	pulled, err := svc.pullDueRules(time.Now())
	if err != nil {
		t.Fatalf("查询到期规则不应报错: %v", err)
	}
	if pulled != 0 {
		t.Fatalf("暂停的规则不应拉取，实际拉取 %d 条", pulled)
	}
}

// 规则还没到下次拉取时间时不拉取。
func TestPullDueRulesSkipsFutureRules(t *testing.T) {
	svc, db := newDueRulesTestService(t)
	future := time.Now().Add(2 * time.Hour).Format(repository.PublishQueueTimeLayout)
	insertRule(t, db, true, future)

	pulled, err := svc.pullDueRules(time.Now())
	if err != nil {
		t.Fatalf("查询到期规则不应报错: %v", err)
	}
	if pulled != 0 {
		t.Fatalf("未到期的规则不应拉取，实际拉取 %d 条", pulled)
	}
}

// 只有「已启用 + 已到期」的规则会被拉取，暂停的规则不参与计数。
func TestPullDueRulesCountsOnlyDueRules(t *testing.T) {
	svc, db := newDueRulesTestService(t)
	past := "2026-01-01 00:00:00"
	future := time.Now().Add(2 * time.Hour).Format(repository.PublishQueueTimeLayout)
	insertRule(t, db, true, past)   // 到期 -> 会被拉取
	insertRule(t, db, false, past)  // 暂停 -> 不拉取
	insertRule(t, db, true, future) // 未到期 -> 不拉取

	// RSS 地址是 example.invalid，拉取必然失败，但失败也会计入「已尝试拉取」的条数，
	// 这里只验证门禁筛选结果，不关心网络结果。
	pulled, err := svc.pullDueRules(time.Now())
	if err != nil {
		t.Fatalf("查询到期规则不应报错: %v", err)
	}
	if pulled != 1 {
		t.Fatalf("应只拉取 1 条到期规则，实际 %d 条", pulled)
	}
}
