package repository

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newSitesSyncTestManager(t *testing.T) *SchemaManager {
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
	create := `CREATE TABLE sites (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		nickname TEXT, site TEXT, base_url TEXT, special_tracker_domain TEXT,
		"group" TEXT, description TEXT, cookie TEXT, passkey TEXT,
		migration INTEGER DEFAULT 0,
		speed_limit INTEGER DEFAULT 0, ratio_threshold REAL DEFAULT 3,
		seed_speed_limit INTEGER DEFAULT 5, can_publish INTEGER DEFAULT 1,
		forbidden_transfer_sites TEXT, dupe_check_enabled INTEGER DEFAULT 0,
		dupe_size_tolerance_bytes INTEGER DEFAULT 0, dupe_rules TEXT,
		audio_track_policy INTEGER DEFAULT 0, tags TEXT, sort_order INTEGER DEFAULT 0,
		check_cookie_enabled INTEGER DEFAULT 1, publish_mode INTEGER DEFAULT 0
	)`
	if err := db.Exec(create).Error; err != nil {
		t.Fatalf("create sites failed: %v", err)
	}
	return NewSchemaManager(&Store{DB: db, DBType: "sqlite"})
}

func writeSeedFile(t *testing.T, rows []map[string]any) string {
	t.Helper()
	content, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal seed failed: %v", err)
	}
	path := filepath.Join(t.TempDir(), "sites_data.json")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write seed failed: %v", err)
	}
	return path
}

// TestSyncSitesSeedDefaultsInserted 验证新增站点会带上种子文件里的 dupe / 禁转 / 多音轨默认配置。
func TestSyncSitesSeedDefaultsInserted(t *testing.T) {
	manager := newSitesSyncTestManager(t)
	path := writeSeedFile(t, []map[string]any{
		{
			"site":                      "demo",
			"nickname":                  "演示",
			"base_url":                  "demo.example",
			"dupe_check_enabled":        true,
			"dupe_size_tolerance_bytes": 0,
			"dupe_rules": map[string]any{
				"*": []string{"medium", "resolution"},
			},
			"forbidden_transfer_sites": []string{"不可说"},
		},
		{
			"site":               "plain",
			"nickname":           "普通",
			"base_url":           "plain.example",
			"audio_track_policy": 3,
		},
	})
	if err := manager.SyncSitesFromJSON(path); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	type row struct {
		Site                   string
		AudioTrackPolicy       int
		DupeCheckEnabled       int
		DupeSizeToleranceBytes int64
		DupeRules              string
		ForbiddenTransferSites string
	}
	rows := make([]row, 0)
	if err := manager.store.DB.Raw(
		"SELECT site, audio_track_policy, dupe_check_enabled, dupe_size_tolerance_bytes, dupe_rules, forbidden_transfer_sites FROM sites ORDER BY site",
	).Scan(&rows).Error; err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(rows))
	}
	demo, plain := rows[0], rows[1]
	if demo.Site != "demo" || plain.Site != "plain" {
		t.Fatalf("unexpected order: %+v", rows)
	}
	if demo.DupeCheckEnabled != 1 {
		t.Fatalf("demo dupe_check_enabled=%d want 1", demo.DupeCheckEnabled)
	}
	if demo.DupeSizeToleranceBytes != 0 {
		t.Fatalf("demo tolerance=%d want 0（0 是合法配置）", demo.DupeSizeToleranceBytes)
	}
	if demo.DupeRules != `{"*":["medium","resolution"]}` {
		t.Fatalf("demo dupe_rules=%q", demo.DupeRules)
	}
	if demo.ForbiddenTransferSites != `["不可说"]` {
		t.Fatalf("demo forbidden=%q", demo.ForbiddenTransferSites)
	}
	if demo.AudioTrackPolicy != defaultSeedAudioTrackPolicy {
		t.Fatalf("demo audio policy=%d want default %d", demo.AudioTrackPolicy, defaultSeedAudioTrackPolicy)
	}
	if plain.AudioTrackPolicy != 3 {
		t.Fatalf("plain audio policy=%d want 3", plain.AudioTrackPolicy)
	}
}

// TestSyncSitesKeepsUserOverrides 验证重同步不会覆盖用户在站点管理页配好的值。
func TestSyncSitesKeepsUserOverrides(t *testing.T) {
	manager := newSitesSyncTestManager(t)
	if err := manager.store.DB.Exec(`INSERT INTO sites
		(nickname, site, base_url, forbidden_transfer_sites, dupe_check_enabled, dupe_size_tolerance_bytes, dupe_rules, audio_track_policy)
		VALUES ('演示', 'demo', 'demo.example', '["不可说"]', 1, 2048, '{"*":["medium"]}', 3)`).Error; err != nil {
		t.Fatalf("seed row failed: %v", err)
	}

	path := writeSeedFile(t, []map[string]any{
		{
			"site":                      "demo",
			"nickname":                  "演示",
			"base_url":                  "demo.example",
			"dupe_check_enabled":        false,
			"dupe_size_tolerance_bytes": 1073741824,
			"dupe_rules":                map[string]any{},
		},
	})
	if err := manager.SyncSitesFromJSON(path); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	type row struct {
		AudioTrackPolicy       int
		DupeCheckEnabled       int
		DupeSizeToleranceBytes int64
		DupeRules              string
		ForbiddenTransferSites string
	}
	var got row
	if err := manager.store.DB.Raw(
		"SELECT audio_track_policy, dupe_check_enabled, dupe_size_tolerance_bytes, dupe_rules, forbidden_transfer_sites FROM sites WHERE site='demo'",
	).Scan(&got).Error; err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if got.DupeCheckEnabled != 1 || got.DupeSizeToleranceBytes != 2048 || got.DupeRules != `{"*":["medium"]}` {
		t.Fatalf("dupe 配置被覆盖: %+v", got)
	}
	if got.ForbiddenTransferSites != `["不可说"]` {
		t.Fatalf("禁转名单被覆盖: %q", got.ForbiddenTransferSites)
	}
	if got.AudioTrackPolicy != 3 {
		t.Fatalf("多音轨策略被覆盖: %d", got.AudioTrackPolicy)
	}
}
