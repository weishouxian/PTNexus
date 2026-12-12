package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newSeriesBackfillTestStore 构造一个只含剧集坐标相关列的内存 SQLite。
func newSeriesBackfillTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.Exec(`CREATE TABLE torrents (
		hash TEXT NOT NULL,
		downloader_id TEXT NOT NULL,
		name TEXT NOT NULL,
		series_key TEXT NULL,
		series_season INTEGER NOT NULL DEFAULT 0,
		series_episodes TEXT NOT NULL DEFAULT '',
		series_pack INTEGER NOT NULL DEFAULT 0
	)`).Error; err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Store{DB: db, DBType: "sqlite"}
}

// 回填必须覆盖全部行：早期实现把 WHERE 筛选和 offset 分页混用，
// 每处理完一批剩余集合就缩小、offset 又照常递增，直接漏掉一半行。
func TestBackfillTorrentSeriesKeysCoversAllRows(t *testing.T) {
	store := newSeriesBackfillTestStore(t)

	// 跨过两批（批量 500），确保分页漂移问题一旦回归就会失败。
	const total = seriesBackfillBatchSize + 37
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("Probe.Show.%02d.S01E%02d.2020.1080p.WEB-DL.x264-GRP", i%50, i%20+1)
		if err := store.DB.Exec(
			`INSERT INTO torrents (hash, downloader_id, name, series_key) VALUES (?, ?, ?, NULL)`,
			fmt.Sprintf("hash%04d", i), "dl-1", name,
		).Error; err != nil {
			t.Fatalf("插入第 %d 行失败: %v", i, err)
		}
	}

	BackfillTorrentSeriesKeys(store)

	var nullCount int64
	if err := store.DB.Raw(`SELECT COUNT(*) FROM torrents WHERE series_key IS NULL`).Scan(&nullCount).Error; err != nil {
		t.Fatalf("统计未回填行失败: %v", err)
	}
	if nullCount != 0 {
		t.Fatalf("回填有遗漏：仍有 %d 行为 NULL（应全部写过）", nullCount)
	}

	var filled int64
	if err := store.DB.Raw(`SELECT COUNT(*) FROM torrents WHERE series_key <> ''`).Scan(&filled).Error; err != nil {
		t.Fatalf("统计已解析行失败: %v", err)
	}
	if filled != total {
		t.Fatalf("解析命中数不符合预期：got=%d want=%d", filled, total)
	}

	// 第二次调用不应再进入回填（已无 NULL 行）。
	BackfillTorrentSeriesKeys(store)
}
