package torrentdata

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/seriespack"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newSeriesGuardTestService 构造只带种子仓储的 TorrentDataService（内存 SQLite），用于验证删种前的合集覆盖检查。
func newSeriesGuardTestService(t *testing.T) (*TorrentDataService, *gorm.DB) {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	ddl := `CREATE TABLE torrents (
		hash TEXT NOT NULL,
		name TEXT NOT NULL,
		save_path TEXT,
		size INTEGER,
		progress REAL,
		state TEXT,
		sites TEXT,
		"group" TEXT,
		official_site TEXT,
		details TEXT,
		downloader_id TEXT NOT NULL,
		last_seen TEXT,
		first_seen TEXT,
		iyuu_last_check TEXT,
		seeders INTEGER DEFAULT 0,
		is_hidden INTEGER NOT NULL DEFAULT 0,
		hidden_reason TEXT,
		hidden_at TEXT,
		series_key TEXT,
		series_season INTEGER DEFAULT 0,
		series_episodes TEXT,
		series_pack INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (hash, downloader_id)
	)`
	if err := db.Exec(ddl).Error; err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	repo := repository.NewTorrentDataRepository(&repository.Store{DB: db, DBType: "sqlite"})
	return &TorrentDataService{repo: repo}, db
}

// insertSeriesTorrent 写入一条带剧集坐标的种子记录（坐标按生产链路的口径由种子名解析）。
func insertSeriesTorrent(t *testing.T, db *gorm.DB, hash, name string, size int64) {
	t.Helper()
	key := seriespack.FromName(name)
	pack := 0
	if key.Pack || key.SeasonOnly {
		pack = 1
	}
	err := db.Exec(
		`INSERT INTO torrents (hash, name, size, state, downloader_id, last_seen, series_key, series_season, series_episodes, series_pack)
		 VALUES (?, ?, ?, '做种中', 'dl-1', '2026-12-11 20:00:00', ?, ?, ?, ?)`,
		hash, name, size, key.SeriesID(), key.Season, seriespack.EncodeEpisodes(key.Episodes), pack,
	).Error
	if err != nil {
		t.Fatalf("写入种子失败 hash=%s err=%v", hash, err)
	}
}

// 分集被同剧同季的整季包覆盖时，必须判为「已被合集覆盖」。
func TestCheckSeriesPackCoverageBlocksEpisodeCoveredByPack(t *testing.T) {
	svc, db := newSeriesGuardTestService(t)
	insertSeriesTorrent(t, db, "hash-ep05", "Test.Show.S01E05.1080p.BluRay.x264-GROUP", 2*1024*1024*1024)
	insertSeriesTorrent(t, db, "hash-pack", "Test.Show.S01.COMPLETE.1080p.BluRay.x264-GROUP", 24*1024*1024*1024)

	guard, err := svc.CheckSeriesPackCoverage([]string{"hash-ep05"})
	if err != nil {
		t.Fatalf("检查失败: %v", err)
	}
	if !guard.Blocked {
		t.Fatalf("分集应被判为已被合集覆盖，实际未拦截（resource=%q）", guard.Resource)
	}
	if len(guard.Packs) != 1 || guard.Packs[0].Hash != "hash-pack" {
		t.Fatalf("覆盖它的合集应为 hash-pack，实际 %+v", guard.Packs)
	}
	if guard.SeriesKey == "" {
		t.Fatal("跳转参数 series_key 不应为空")
	}
	if guard.Season != 1 {
		t.Fatalf("季号应为 1，实际 %d", guard.Season)
	}
}

// 没有合集时不能拦；正在一起删除的合集也不能当成「还在」。
func TestCheckSeriesPackCoverageIgnoresWhenPackDeletedTogether(t *testing.T) {
	svc, db := newSeriesGuardTestService(t)
	insertSeriesTorrent(t, db, "hash-ep05", "Test.Show.S01E05.1080p.BluRay.x264-GROUP", 2*1024*1024*1024)
	insertSeriesTorrent(t, db, "hash-pack", "Test.Show.S01.COMPLETE.1080p.BluRay.x264-GROUP", 24*1024*1024*1024)

	guard, err := svc.CheckSeriesPackCoverage([]string{"hash-ep05", "hash-pack"})
	if err != nil {
		t.Fatalf("检查失败: %v", err)
	}
	if guard.Blocked {
		t.Fatalf("合集与被覆盖分集一起删除时不应拦截，实际拦下了 %+v", guard.Packs)
	}
}

// 不同剧、不同季、电影都不能被误拦。
func TestCheckSeriesPackCoverageDoesNotBlockUnrelated(t *testing.T) {
	svc, db := newSeriesGuardTestService(t)
	insertSeriesTorrent(t, db, "hash-ep05", "Test.Show.S01E05.1080p.BluRay.x264-GROUP", 2*1024*1024*1024)
	insertSeriesTorrent(t, db, "hash-season2", "Test.Show.S02.COMPLETE.1080p.BluRay.x264-GROUP", 24*1024*1024*1024)
	insertSeriesTorrent(t, db, "hash-movie", "Another.Movie.2024.1080p.BluRay.x264-GROUP", 8*1024*1024*1024)

	guard, err := svc.CheckSeriesPackCoverage([]string{"hash-ep05"})
	if err != nil {
		t.Fatalf("检查失败: %v", err)
	}
	if guard.Blocked {
		t.Fatalf("不同季/不同剧不应拦截，实际 %+v", guard.Packs)
	}
}
