package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newOfficialSiteTestRepo 构造只含 sites 表的最小仓储，供官种禁转口径测试使用。
func newOfficialSiteTestRepo(t *testing.T) *MigrateRepository {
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
		nickname TEXT, site TEXT, "group" TEXT, forbidden_transfer_sites TEXT
	)`
	if err := db.Exec(create).Error; err != nil {
		t.Fatalf("create sites failed: %v", err)
	}
	return NewMigrateRepository(&Store{DB: db, DBType: "sqlite"})
}

// TestTransferForbiddenByOfficialBackflow 验证官组资源默认不允许回传到它的官种站。
// 这条是硬规则，不依赖站点自己的「禁转站点」名单（名单为空也必须拦）。
func TestTransferForbiddenByOfficialBackflow(t *testing.T) {
	repo := newOfficialSiteTestRepo(t)
	insert := `INSERT INTO sites (nickname, site, "group", forbidden_transfer_sites) VALUES
		('官种站A', 'offsitea', '-TeamA', '[]'),
		('普通站B', 'offsiteb', NULL, '[]')`
	if err := repo.store.DB.Exec(insert).Error; err != nil {
		t.Fatalf("insert sites failed: %v", err)
	}

	// 官种站 = 目标站（nickname 与 site 互换也要命中）→ 拦截。
	for _, target := range []string{"官种站A", "offsitea", "OFFSITEA"} {
		forbidden, matched, err := repo.IsTransferForbiddenByOfficialSite("官种站A", target)
		if err != nil {
			t.Fatalf("check failed target=%s err=%v", target, err)
		}
		if !forbidden {
			t.Fatalf("官种回传应被拦截 target=%s", target)
		}
		if matched != "官种站A" {
			t.Fatalf("命中目标应为官种站自身 target=%s matched=%s", target, matched)
		}
	}

	// 官种站 ≠ 目标站且黑名单为空 → 放行。
	forbidden, _, err := repo.IsTransferForbiddenByOfficialSite("官种站A", "普通站B")
	if err != nil {
		t.Fatalf("check failed err=%v", err)
	}
	if forbidden {
		t.Fatal("不同站点且未配禁转名单时不应拦截")
	}
}

// TestTransferForbiddenByForbiddenList 验证「站点管理」里配的禁转名单仍然生效（不能因新增回传规则被覆盖）。
func TestTransferForbiddenByForbiddenList(t *testing.T) {
	repo := newOfficialSiteTestRepo(t)
	insert := `INSERT INTO sites (nickname, site, "group", forbidden_transfer_sites) VALUES
		('官种站A', 'offsitea', '-TeamA', '["普通站B","offsitec"]'),
		('普通站B', 'offsiteb', NULL, '[]'),
		('普通站C', 'offsitec', NULL, '[]')`
	if err := repo.store.DB.Exec(insert).Error; err != nil {
		t.Fatalf("insert sites failed: %v", err)
	}

	cases := []struct{ target, want string }{
		{"普通站B", "普通站B"},
		{"offsitec", "offsitec"},
	}
	for _, tc := range cases {
		forbidden, matched, err := repo.IsTransferForbiddenByOfficialSite("官种站A", tc.target)
		if err != nil {
			t.Fatalf("check failed target=%s err=%v", tc.target, err)
		}
		if !forbidden {
			t.Fatalf("禁转名单命中的目标站应被拦截 target=%s", tc.target)
		}
		if matched != tc.want {
			t.Fatalf("命中的禁转站点不符 target=%s got=%s want=%s", tc.target, matched, tc.want)
		}
	}
}

// TestFindOfficialSiteByGroupRejectsStandardTeamKey 验证 team.* 枚举键与占位符不会被当成真实制作组匹配官组。
// 回归：team.nhdweb 剥前缀后撞上 -NHDWeb，导致 NOGROUP 标题的普通种子被误判成 NovaHD 官种。
func TestFindOfficialSiteByGroupRejectsStandardTeamKey(t *testing.T) {
	repo := newOfficialSiteTestRepo(t)
	insert := `INSERT INTO sites (nickname, site, "group", forbidden_transfer_sites) VALUES
		('NovaHD', 'novahd', '-NHDWeb', '[]')`
	if err := repo.store.DB.Exec(insert).Error; err != nil {
		t.Fatalf("insert sites failed: %v", err)
	}

	for _, raw := range []string{"team.nhdweb", "TEAM.NHDWeb", "NOGROUP", "-NOGROUP", "N/A", ""} {
		got, err := repo.FindOfficialSiteByGroup(raw)
		if err != nil {
			t.Fatalf("解析失败 raw=%q err=%v", raw, err)
		}
		if got != "" {
			t.Fatalf("枚举键/占位符不应命中官种站 raw=%q got=%q", raw, got)
		}
	}

	// 真实官组名仍应正常命中。
	for _, raw := range []string{"-NHDWeb", "NHDWeb", "team@NHDWeb"} {
		got, err := repo.FindOfficialSiteByGroup(raw)
		if err != nil {
			t.Fatalf("解析失败 raw=%q err=%v", raw, err)
		}
		if got != "NovaHD" {
			t.Fatalf("真实官组应命中 NovaHD raw=%q got=%q", raw, got)
		}
	}
}
