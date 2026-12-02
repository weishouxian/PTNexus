package repository

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newDeleteSiteTestRepos 构造一组共享同一个内存库的站点/签到能力仓储。
//
// 参数/返回：t 为测试上下文；返回站点仓储与签到能力仓储（同一个 Store）。
// 失败场景：打开数据库、建表失败时直接 Fatal。
//
// 说明：sites 表在真实库里有几十列，这里只建删除链路用得到的三列 ——
// 被测逻辑只按 id 删行、按 id 取 site 字段，多余列不影响结论。
func newDeleteSiteTestRepos(t *testing.T) (*SiteRepository, *SiteSigninCapRepository) {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("取 sql.DB 失败: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.Exec("CREATE TABLE sites (id INTEGER PRIMARY KEY AUTOINCREMENT, site TEXT, nickname TEXT)").Error; err != nil {
		t.Fatalf("建 sites 表失败: %v", err)
	}
	store := &Store{DB: db, DBType: "sqlite"}
	capRepo := NewSiteSigninCapRepository(store)
	if err := capRepo.Migrate(); err != nil {
		t.Fatalf("建 site_signin_caps 表失败: %v", err)
	}
	return NewSiteRepository(store), capRepo
}

// TestDeleteSiteClearsSigninCap 验证删除站点时联动清理签到能力记录：
// 被删站点的能力行消失，其他站点不受影响。
func TestDeleteSiteClearsSigninCap(t *testing.T) {
	siteRepo, capRepo := newDeleteSiteTestRepos(t)

	for _, item := range []struct{ code, nickname string }{{"zm", "织梦"}, {"xyg", "星陨阁"}} {
		if err := siteRepo.store.DB.Exec("INSERT INTO sites (site, nickname) VALUES (?, ?)", item.code, item.nickname).Error; err != nil {
			t.Fatalf("插入站点 %s 失败: %v", item.code, err)
		}
		if err := capRepo.Save(SiteSigninCap{
			SiteCode:   item.code,
			Nickname:   item.nickname,
			Support:    "attendance",
			Path:       "/attendance.php",
			SignCount:  3,
			ProbeCount: 2,
		}); err != nil {
			t.Fatalf("写入 %s 的签到能力失败: %v", item.code, err)
		}
	}

	var siteID int64
	if err := siteRepo.store.DB.Table("sites").Where("site = ?", "zm").Limit(1).Pluck("id", &siteID).Error; err != nil {
		t.Fatalf("取站点 id 失败: %v", err)
	}

	deleted, err := siteRepo.DeleteSite(siteID)
	if err != nil {
		t.Fatalf("删除站点失败: %v", err)
	}
	if !deleted {
		t.Fatal("应该删除成功")
	}

	gone, err := capRepo.GetBySiteCode("zm")
	if err != nil {
		t.Fatalf("读取被删站点能力失败: %v", err)
	}
	if gone.ID != 0 {
		t.Fatalf("站点已删除但签到能力仍残留: %+v", gone)
	}

	kept, err := capRepo.GetBySiteCode("xyg")
	if err != nil {
		t.Fatalf("读取其他站点能力失败: %v", err)
	}
	if kept.ID == 0 || kept.SignCount != 3 {
		t.Fatalf("不应该动其他站点的能力记录: %+v", kept)
	}
}

// TestDeleteSiteMissingIDKeepsCaps 验证删除不存在的站点时，不会误删同名/无关的能力记录。
func TestDeleteSiteMissingIDKeepsCaps(t *testing.T) {
	siteRepo, capRepo := newDeleteSiteTestRepos(t)

	if err := siteRepo.store.DB.Exec("INSERT INTO sites (site, nickname) VALUES ('zm', '织梦')").Error; err != nil {
		t.Fatalf("插入站点失败: %v", err)
	}
	if err := capRepo.Save(SiteSigninCap{SiteCode: "zm", Nickname: "织梦", Support: "attendance"}); err != nil {
		t.Fatalf("写入能力失败: %v", err)
	}

	deleted, err := siteRepo.DeleteSite(99999)
	if err != nil {
		t.Fatalf("删除不存在的站点不应报错: %v", err)
	}
	if deleted {
		t.Fatal("不存在的 id 不应报告删除成功")
	}

	kept, err := capRepo.GetBySiteCode("zm")
	if err != nil {
		t.Fatalf("读取能力失败: %v", err)
	}
	if kept.ID == 0 {
		t.Fatal("删除不存在的站点不应清掉任何能力记录")
	}
}
