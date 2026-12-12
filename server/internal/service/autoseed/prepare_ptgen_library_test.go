package autoseed

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/repository"
)

// newPTGenLibraryTestService 构造一个带资源信息库的自动发种服务（仅测试用）。
func newPTGenLibraryTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&repository.ResourceInfo{}); err != nil {
		t.Fatalf("建资源信息表失败: %v", err)
	}
	if err := db.Exec(`CREATE TABLE seed_parameters (
		torrent_id TEXT, site_name TEXT, nickname TEXT, title TEXT, name TEXT,
		poster TEXT, body TEXT, douban_link TEXT, imdb_link TEXT, tmdb_link TEXT,
		source TEXT, screenshots TEXT, updated_at TEXT
	)`).Error; err != nil {
		t.Fatalf("建种子参数表失败: %v", err)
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

// TestEnsureItemPTGenReusesResourceInfoAndPersists 验证自动发种取 PTGen 数据时：
//  1. 资源信息库命中后直接复用海报/简介，不再请求 PTGen；
//  2. 补齐的字段会写回 seed_parameters（只在内存 row 里补会导致后续流程又读回空值）。
//
// 测试刻意不配置任何 PTGen 节点：如果代码走了网络请求，海报/简介会取不到，断言自然失败。
func TestEnsureItemPTGenReusesResourceInfoAndPersists(t *testing.T) {
	service, db := newPTGenLibraryTestService(t)

	if err := db.Exec(`INSERT INTO seed_parameters (torrent_id, site_name, title, name, updated_at)
		VALUES ('777', 'hdsky', 'Some Movie 2024 2160p UHD BluRay HEVC', 'Some.Movie.2024.2160p.UHD.BluRay.HEVC', '2026-01-01 00:00:00')`).Error; err != nil {
		t.Fatalf("写入种子参数失败: %v", err)
	}
	if err := service.repo.ResourceInfoStore().UpsertResourceInfo(&repository.ResourceInfo{
		Title:     "某部电影",
		Year:      "2024",
		Country:   "美国",
		DoubanID:  "36123456",
		ImdbID:    "tt1234567",
		TmdbID:    "98765",
		PosterURL: "https://img3.pixhost.to/images/9/ptnexus-poster-library.jpg",
		Summary:   "◎片　　名　某部电影\n◎年　　代　2024",
	}); err != nil {
		t.Fatalf("预置资源信息失败: %v", err)
	}

	row, err := service.repo.GetSeedParameter("777", "hdsky")
	if err != nil || len(row) == 0 {
		t.Fatalf("读取种子参数失败: err=%v row=%v", err, row)
	}
	// 种子参数里只有豆瓣链接，没有 IMDb/TMDb，用来验证外链补齐。
	row["douban_link"] = "https://movie.douban.com/subject/36123456/"

	item := &repository.AutoSeedItem{ID: 1, TorrentID: "777", Name: "Some Movie 2024"}
	service.ensureItemPTGen(item, "777", "hdsky", row)

	if got := toString(row["poster"], ""); got != "[img]https://img3.pixhost.to/images/9/ptnexus-poster-library.jpg[/img]" {
		t.Fatalf("海报未从资源信息库复用：%q", got)
	}
	if got := toString(row["body"], ""); got == "" || !strings.Contains(got, "某部电影") {
		t.Fatalf("简介未从资源信息库复用：%q", got)
	}
	if got := toString(row["imdb_link"], ""); got != "https://www.imdb.com/title/tt1234567/" {
		t.Fatalf("IMDb 外链未补齐：%q", got)
	}

	reloaded, err := service.repo.GetSeedParameter("777", "hdsky")
	if err != nil {
		t.Fatalf("回读种子参数失败: %v", err)
	}
	if got := toString(reloaded["poster"], ""); got == "" {
		t.Fatalf("补齐的海报没有写回 seed_parameters：%v", reloaded)
	}
	if got := toString(reloaded["body"], ""); got == "" {
		t.Fatalf("补齐的简介没有写回 seed_parameters：%v", reloaded)
	}
}
