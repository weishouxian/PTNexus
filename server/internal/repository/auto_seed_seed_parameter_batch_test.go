package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newAutoSeedListRepo 构造只含列表回填所需的 torrents / seed_parameters 表的内存库。
// 说明：这两张表在自动发种列表里只做只读查询，用裸表结构即可，避免测试跟着模型字段漂移。
func newAutoSeedListRepo(t *testing.T) *AutoSeedRepository {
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
		is_hidden INTEGER NOT NULL DEFAULT 0
	)`).Error; err != nil {
		t.Fatalf("建 torrents 表失败: %v", err)
	}
	if err := db.Exec(`CREATE TABLE seed_parameters (
		torrent_id TEXT NOT NULL,
		site_name TEXT,
		nickname TEXT,
		title TEXT,
		name TEXT,
		subtitle TEXT,
		type TEXT,
		medium TEXT,
		tags TEXT,
		updated_at TEXT
	)`).Error; err != nil {
		t.Fatalf("建 seed_parameters 表失败: %v", err)
	}
	return NewAutoSeedRepository(&Store{DB: db, DBType: "sqlite"})
}

// 批量查 torrents：必须支持大写 hash 入参（列排序规则大小写不敏感）、过滤 is_hidden，
// 并且不把别的下载器/别的 hash 混进来。
func TestListTorrentsByHashes(t *testing.T) {
	repo := newAutoSeedListRepo(t)
	rows := []map[string]any{
		{"hash": "AAAA1111", "name": "A", "save_path": "/downloads/a", "progress": 100.0, "downloader_id": "dl-1", "is_hidden": 0},
		{"hash": "bbbb2222", "name": "B", "save_path": "/downloads/b", "progress": 50.0, "downloader_id": "dl-1", "is_hidden": 1},
		{"hash": "cccc3333", "name": "C", "save_path": "/downloads/c", "progress": 100.0, "downloader_id": "dl-2", "is_hidden": 0},
	}
	for _, row := range rows {
		if err := repo.store.DB.Table("torrents").Create(row).Error; err != nil {
			t.Fatalf("写入 torrents 失败: %v", err)
		}
	}

	got, err := repo.ListTorrentsByHashes("dl-1", []string{"aaaa1111", "BBBB2222", "dddd4444"})
	if err != nil {
		t.Fatalf("批量查询失败: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("应只命中 dl-1 下未隐藏的 1 条，实际 %d 条: %+v", len(got), got)
	}
	record, ok := got["aaaa1111"]
	if !ok {
		t.Fatalf("小写 hash 索引里应有 aaaa1111，实际: %+v", got)
	}
	if record.SavePath != "/downloads/a" {
		t.Fatalf("保存路径不正确: %+v", record)
	}

	empty, err := repo.ListTorrentsByHashes("", []string{"aaaa1111"})
	if err != nil {
		t.Fatalf("空下载器查询不应报错: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("空下载器应返回空结果，实际: %+v", empty)
	}
}

// 批量查种子参数：同一 torrent_id 多站点时都要返回，交给上层按站点挑；
// 排序必须 updated_at 倒序（上层取第一条命中的就是最新参数）。
func TestListSeedParameterSummaries(t *testing.T) {
	repo := newAutoSeedListRepo(t)
	rows := []map[string]any{
		{"torrent_id": "100", "site_name": "天空", "nickname": "天空", "title": "旧标题", "type": "category.tv_series", "medium": "medium.webdl", "tags": `["tag.中字"]`, "updated_at": "2026-12-01 10:00:00"},
		{"torrent_id": "100", "site_name": "幼儿园", "nickname": "幼儿园", "title": "另一个站", "type": "category.movie", "medium": "medium.bluray", "tags": `["tag.国语"]`, "updated_at": "2026-12-02 10:00:00"},
		{"torrent_id": "100", "site_name": "天空", "nickname": "天空", "title": "新标题", "type": "category.tv_series", "medium": "medium.webdl", "tags": `["tag.HDR","tag.中字"]`, "updated_at": "2026-12-09 10:00:00"},
		{"torrent_id": "200", "site_name": "天空", "nickname": "天空", "title": "别的不相关种子", "updated_at": "2026-12-05 10:00:00"},
	}
	for _, row := range rows {
		if err := repo.store.DB.Table("seed_parameters").Create(row).Error; err != nil {
			t.Fatalf("写入 seed_parameters 失败: %v", err)
		}
	}

	got, err := repo.ListSeedParameterSummaries([]string{"100", "100", "999"})
	if err != nil {
		t.Fatalf("批量查询失败: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("torrent 100 应有 3 条，实际 %d 条: %+v", len(got), got)
	}
	latest, ok := pickLatestForSite(got, "100", "天空")
	if !ok {
		t.Fatalf("未找到 torrent 100 在天空的参数")
	}
	if latest.Title != "新标题" {
		t.Fatalf("应按 updated_at 取最新标题，实际: %s", latest.Title)
	}
}

// pickLatestForSite 按 torrent_id + 站点取出第一条（列表查询结果是 updated_at 倒序）。
func pickLatestForSite(rows []AutoSeedSeedParameterSummary, torrentID, siteName string) (AutoSeedSeedParameterSummary, bool) {
	for _, row := range rows {
		if row.TorrentID != torrentID {
			continue
		}
		if row.SiteName == siteName || row.Nickname == siteName {
			return row, true
		}
	}
	return AutoSeedSeedParameterSummary{}, false
}
