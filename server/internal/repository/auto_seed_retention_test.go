package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newRetentionCandidateRepo 构造保种候选查询所需的最小内存库（auto_seed_items / auto_seed_rules）。
// seed_parameters 也建出来：保种计时不该再依赖它，留着是为了证明它写脏了也不影响结果。
func newRetentionCandidateRepo(t *testing.T) (*AutoSeedRepository, *gorm.DB) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	stmts := []string{
		`CREATE TABLE auto_seed_items (
			id INTEGER PRIMARY KEY,
			rule_id INTEGER NOT NULL DEFAULT 0,
			torrent_id TEXT,
			name TEXT,
			status TEXT NOT NULL,
			retention_minutes INTEGER NOT NULL DEFAULT 0,
			downloader_id TEXT,
			downloader_hash TEXT,
			published_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE auto_seed_rules (
			id INTEGER PRIMARY KEY,
			seed_retention_minutes INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE seed_parameters (
			hash TEXT,
			name TEXT,
			last_publish_at TEXT
		)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("建表失败: %v", err)
		}
	}
	return NewAutoSeedRepository(&Store{DB: db, DBType: "sqlite"}), db
}

// 保种候选的排序与计时不能被 seed_parameters.last_publish_at 影响：
// 那个字段发布时按种子名整表回写，同剧不同集共用一个名字时会把别的集的计时一起刷新。
// 这里故意把「较早发布那集」的 last_publish_at 写脏成更晚，排序仍必须按 published_at。
func TestListRetentionCandidatesOrdersByPublishedAtNotSeedParameter(t *testing.T) {
	repo, db := newRetentionCandidateRepo(t)
	mustExec(t, db, `INSERT INTO auto_seed_items (id, rule_id, torrent_id, name, status, retention_minutes, downloader_id, downloader_hash, published_at)
		VALUES (1, 9, '231117', '反诈对决 NHDWEB', 'published', 1440, 'dl-1', 'h-e25', '2026-12-11 13:10:00'),
		       (2, 9, '231364', '反诈对决 NHDWEB', 'published', 1440, 'dl-1', 'h-e26', '2026-12-12 13:33:00')`)
	mustExec(t, db, `INSERT INTO seed_parameters (hash, name, last_publish_at) VALUES
		('h-e25', '反诈对决 NHDWEB', '2026-12-12 16:23:18'),
		('h-e26', '反诈对决 NHDWEB', '2026-12-12 16:23:18')`)

	rows, err := repo.ListRetentionCandidates(10)
	if err != nil {
		t.Fatalf("查询保种候选失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("期望 2 条候选，实际 %d", len(rows))
	}
	if rows[0].ID != 1 || rows[1].ID != 2 {
		t.Fatalf("应按 published_at 升序先返回较早的 E25，实际 %d,%d", rows[0].ID, rows[1].ID)
	}
	if rows[0].SeedRetentionMinutes != 1440 {
		t.Fatalf("保种分钟数应为 1440，实际 %d", rows[0].SeedRetentionMinutes)
	}
}

// 候选口径：只收 published、有下载器、保种时间 > 0（快照为空时回退规则值）。
func TestListRetentionCandidatesFilters(t *testing.T) {
	repo, db := newRetentionCandidateRepo(t)
	mustExec(t, db, `INSERT INTO auto_seed_rules (id, seed_retention_minutes) VALUES (9, 1440)`)
	mustExec(t, db, `INSERT INTO auto_seed_items (id, rule_id, torrent_id, name, status, retention_minutes, downloader_id, downloader_hash, published_at)
		VALUES (1, 9, 't-1', '快照为空回退规则值', 'published', 0, 'dl-1', 'h-1', '2026-12-11 10:00:00'),
		       (2, 9, 't-2', '已保种到期不再清理', 'retained', 1440, 'dl-1', 'h-2', '2026-12-10 10:00:00'),
		       (3, 9, 't-3', '没有下载器信息', 'published', 1440, '', 'h-3', '2026-12-10 10:00:00'),
		       (4, 77, 't-4', '规则与快照都没配保种', 'published', 0, 'dl-1', 'h-4', '2026-12-10 10:00:00')`)

	rows, err := repo.ListRetentionCandidates(10)
	if err != nil {
		t.Fatalf("查询保种候选失败: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != 1 {
		t.Fatalf("期望只有 id=1 命中候选，实际 %+v", rows)
	}
	if rows[0].SeedRetentionMinutes != 1440 {
		t.Fatalf("规则兜底应给出 1440，实际 %d", rows[0].SeedRetentionMinutes)
	}
}

func mustExec(t *testing.T, db *gorm.DB, sql string) {
	t.Helper()
	if err := db.Exec(sql).Error; err != nil {
		t.Fatalf("写入测试数据失败: %v", err)
	}
}
