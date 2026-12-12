package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newLastPublishRepo 构造只含 seed_parameters 的内存库，用于验证「最后发布时间」的匹配顺序。
func newLastPublishRepo(t *testing.T) (*MigrateRepository, *gorm.DB) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.Exec(`CREATE TABLE seed_parameters (
		hash TEXT,
		torrent_id TEXT,
		site_name TEXT,
		nickname TEXT,
		name TEXT,
		last_publish_at TEXT
	)`).Error; err != nil {
		t.Fatalf("建 seed_parameters 表失败: %v", err)
	}
	return NewMigrateRepository(&Store{DB: db, DBType: "sqlite"}), db
}

// 回写最后发布时间必须按 hash 精确定位：同剧不同集共用同一个种子名，
// 按名字更新会把 E25 的发布时间写到 E26 那行上（线上就是因此让保种计时永远差一天）。
func TestUpdateSeedParameterLastPublishAtPrefersHash(t *testing.T) {
	repo, db := newLastPublishRepo(t)
	const name = "反诈对决 Anti-Fraud Showdown S01 2026 2160p WEB-DL H.265 HDRVivid HFR 10BIT AAC 2.0 3Audio-NHDWEB"
	mustExec(t, db, `INSERT INTO seed_parameters (hash, torrent_id, site_name, nickname, name, last_publish_at) VALUES
		('h-e25', '231117', 'novahd', '', '`+name+`', NULL),
		('h-e26', '231364', 'novahd', '', '`+name+`', NULL)`)

	affected, err := repo.UpdateSeedParameterLastPublishAt(name, "h-e25", "231117", "novahd", "2026-12-12 16:23:18")
	if err != nil {
		t.Fatalf("回写失败: %v", err)
	}
	if affected != 1 {
		t.Fatalf("按 hash 应只命中 1 行，实际 %d", affected)
	}
	if got := queryLastPublishAt(t, db, "h-e25"); got != "2026-12-12 16:23:18" {
		t.Fatalf("h-e25 应写入新的发布时间，实际 %q", got)
	}
	if got := queryLastPublishAt(t, db, "h-e26"); got != "" {
		t.Fatalf("同名另一集 h-e26 不应被连带刷新，实际 %q", got)
	}
}

// 有精确键却匹配不上时宁可不写，也不能退化成按名字整表更新（那正是串集的来源）。
func TestUpdateSeedParameterLastPublishAtDoesNotFallBackToNameWithKeys(t *testing.T) {
	repo, db := newLastPublishRepo(t)
	const name = "同名剧集"
	mustExec(t, db, `INSERT INTO seed_parameters (hash, torrent_id, site_name, nickname, name, last_publish_at) VALUES
		('h-a', '111', 'novahd', '', '`+name+`', NULL),
		('h-b', '222', 'novahd', '', '`+name+`', NULL)`)

	affected, err := repo.UpdateSeedParameterLastPublishAt(name, "h-missing", "999", "novahd", "2026-12-12 16:23:18")
	if err != nil {
		t.Fatalf("回写失败: %v", err)
	}
	if affected != 0 {
		t.Fatalf("精确键未命中时不应按名字更新，实际命中 %d 行", affected)
	}
	if got := queryLastPublishAt(t, db, "h-a"); got != "" {
		t.Fatalf("h-a 被误改：%q", got)
	}

	// 调用方只有名字（hash、torrent_id 都没有）时，名字兜底仍要能用。
	affected, err = repo.UpdateSeedParameterLastPublishAt(name, "", "", "", "2026-12-12 17:00:00")
	if err != nil {
		t.Fatalf("名字兜底回写失败: %v", err)
	}
	if affected != 2 {
		t.Fatalf("名字兜底应命中 2 行，实际 %d", affected)
	}
}

func queryLastPublishAt(t *testing.T, db *gorm.DB, hash string) string {
	t.Helper()
	var value *string
	if err := db.Raw(`SELECT last_publish_at FROM seed_parameters WHERE hash = ?`, hash).Scan(&value).Error; err != nil {
		t.Fatalf("查询 last_publish_at 失败: %v", err)
	}
	if value == nil {
		return ""
	}
	return *value
}
