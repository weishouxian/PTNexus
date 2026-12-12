package autoseed

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/repository"
)

// newAutoSeedListService 构造只挂了仓储的 Service，并返回内存库句柄用于造数据。
func newAutoSeedListService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.Exec(`CREATE TABLE torrents (
		hash TEXT NOT NULL,
		name TEXT,
		save_path TEXT,
		progress REAL,
		downloader_id TEXT NOT NULL,
		last_seen TEXT,
		is_hidden INTEGER NOT NULL DEFAULT 0
	)`).Error; err != nil {
		t.Fatalf("建 torrents 表失败: %v", err)
	}
	repo := repository.NewAutoSeedRepository(&repository.Store{DB: db, DBType: "sqlite"})
	return &Service{repo: repo}, db
}

// 列表回填保存路径必须只查本地表：命中回填路径，查不到且推送已久才标记「已删除」，
// 刚推送的条目不标记（torrents 表还没同步进来）。
func TestEnrichItemSavePathsUsesLocalTableOnly(t *testing.T) {
	service, db := newAutoSeedListService(t)
	if err := db.Table("torrents").Create(map[string]any{
		"hash": "AAAA1111", "name": "A", "save_path": "/downloads/a", "progress": 100.0,
		"downloader_id": "dl-1", "is_hidden": 0,
		// 同步水位：这次同步已经扫过「推送后 10 分钟」,所以查不到才能算删除。
		"last_seen": time.Now().Add(-5 * time.Minute).Format("2006-01-02 15:04:05"),
	}).Error; err != nil {
		t.Fatalf("写入 torrents 失败: %v", err)
	}

	oldPushed := time.Now().Add(-30 * time.Minute).Format(repository.PublishQueueTimeLayout)
	freshPushed := time.Now().Add(-time.Minute).Format(repository.PublishQueueTimeLayout)

	items := []repository.AutoSeedItem{
		{ID: 1, DownloaderID: "dl-1", DownloaderHash: "aaaa1111", Status: repository.AutoSeedItemStatusPublished, PushedAt: &oldPushed},
		{ID: 2, DownloaderID: "dl-1", DownloaderHash: "bbbb2222", Status: repository.AutoSeedItemStatusPublished, PushedAt: &oldPushed},
		{ID: 3, DownloaderID: "dl-1", DownloaderHash: "cccc3333", Status: repository.AutoSeedItemStatusPushed, PushedAt: &freshPushed},
		{ID: 4, DownloaderID: "dl-1", DownloaderHash: "dddd4444", Status: repository.AutoSeedItemStatusRetained},
	}
	service.enrichItemSavePaths(items)

	if items[0].SavePath != "/downloads/a" {
		t.Fatalf("命中的条目应回填保存路径，实际: %q", items[0].SavePath)
	}
	if items[0].DeletedFromDownloader {
		t.Fatalf("命中的条目不应标记已删除")
	}
	if !items[1].DeletedFromDownloader {
		t.Fatalf("推送 30 分钟仍不在 torrents 表，应标记已删除")
	}
	if items[2].DeletedFromDownloader {
		t.Fatalf("刚推送 1 分钟的条目不应标记已删除")
	}
	if !items[3].DeletedFromDownloader {
		t.Fatalf("保种到期的条目应始终视为已从下载器删除")
	}
}

// 批量回填种子参数：按站点挑行、忽略大小写、取最新，且不会拿别的站点的参数顶替。
func TestEnrichItemSeedParametersMatchesBySite(t *testing.T) {
	service, db := newAutoSeedListService(t)
	if err := db.Exec(`CREATE TABLE seed_parameters (
		torrent_id TEXT NOT NULL, site_name TEXT, nickname TEXT, title TEXT, name TEXT,
		subtitle TEXT, type TEXT, medium TEXT, tags TEXT, updated_at TEXT)`).Error; err != nil {
		t.Fatalf("建 seed_parameters 表失败: %v", err)
	}
	rows := []map[string]any{
		{"torrent_id": "100", "site_name": "天空", "nickname": "天空", "title": "旧标题", "type": "category.tv_series", "medium": "medium.webdl", "tags": `["tag.中字"]`, "updated_at": "2026-12-01 10:00:00"},
		{"torrent_id": "100", "site_name": "天空", "nickname": "天空", "title": "新标题", "subtitle": "副标题", "type": "category.tv_series", "medium": "medium.webdl", "tags": `["tag.HDR"]`, "updated_at": "2026-12-09 10:00:00"},
		{"torrent_id": "200", "site_name": "幼儿园", "nickname": "幼儿园", "title": "别的站", "updated_at": "2026-12-09 10:00:00"},
	}
	for _, row := range rows {
		if err := db.Table("seed_parameters").Create(row).Error; err != nil {
			t.Fatalf("写入 seed_parameters 失败: %v", err)
		}
	}

	items := []repository.AutoSeedItem{
		{ID: 1, TorrentID: "100", SiteName: "天空", SourceSite: "hdsky"},
		{ID: 2, TorrentID: "200", SiteName: "天空", SourceSite: "hdsky"},
	}
	service.enrichItemSeedParameters(items)

	if items[0].Name != "新标题" || items[0].Subtitle != "副标题" {
		t.Fatalf("应从最新一条回填标题/副标题，实际: %q / %q", items[0].Name, items[0].Subtitle)
	}
	if items[0].ResourceType != "category.tv_series" || items[0].Medium != "medium.webdl" {
		t.Fatalf("类型/媒介回填不正确: %q / %q", items[0].ResourceType, items[0].Medium)
	}
	if items[1].Name != "" {
		t.Fatalf("站点不匹配时不应回填其它站点的参数，实际: %q", items[1].Name)
	}
}

// 同步水位落后于「推送时间 + 宽限期」时不能标已删除：本地表查不到只说明同步还没扫到这颗种子。
// 线上事故：NovaHD 的种子 12:12 推送，该下载器最近一次同步停在 12:03，列表 20 多分钟后就把
// 一颗还在下载（progress 3.6%）的种子标成「已删除」。
func TestEnrichItemSavePathsSkipsWhenSyncLagging(t *testing.T) {
	service, db := newAutoSeedListService(t)
	if err := db.Table("torrents").Create(map[string]any{
		"hash": "EEEE5555", "name": "E", "save_path": "/downloads/e", "progress": 100.0,
		"downloader_id": "dl-1", "is_hidden": 0,
		"last_seen": time.Now().Add(-40 * time.Minute).Format("2006-01-02 15:04:05"),
	}).Error; err != nil {
		t.Fatalf("写入 torrents 失败: %v", err)
	}
	pushed := time.Now().Add(-20 * time.Minute).Format(repository.PublishQueueTimeLayout)
	items := []repository.AutoSeedItem{
		{ID: 1, DownloaderID: "dl-1", DownloaderHash: "ffff6666", Status: repository.AutoSeedItemStatusPushed, PushedAt: &pushed},
	}
	service.enrichItemSavePaths(items)
	if items[0].DeletedFromDownloader {
		t.Fatalf("同步水位早于「推送 + 宽限期」时不能判定为已删除")
	}
}
