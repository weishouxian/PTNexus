package persist

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/pt-nexus/server/internal/repository"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

// newResourceInfoBridgeTestRepo 构造一个基于内存 SQLite 的资源信息仓储（仅测试用）。
func newResourceInfoBridgeTestRepo(t *testing.T) *repository.MigrateRepository {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&repository.ResourceInfo{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return repository.NewMigrateRepository(&repository.Store{DB: db, DBType: "sqlite"})
}

// TestSavePTGenOverwritesExistingResourceInfo 验证 PTGen 结果强覆盖库内记录：
// 海报/简介/年份/国家都按本次结果更新，而不是像 Upsert 那样「已存在不修改」。
func TestSavePTGenOverwritesExistingResourceInfo(t *testing.T) {
	repo := newResourceInfoBridgeTestRepo(t)
	if err := repo.UpsertResourceInfo(&repository.ResourceInfo{
		Title:     "旧标题",
		Year:      "2020",
		Country:   "美国",
		DoubanID:  "1111111",
		PosterURL: "https://img3.pixhost.to/images/1/old-poster.jpg",
		Summary:   "◎片　　名　旧片名",
	}); err != nil {
		t.Fatalf("预置记录失败: %v", err)
	}

	bridge := NewResourceInfoBridge(repo)
	bridge.SavePTGen(processingshared.ResourceInfoPTGenInput{
		Poster:     "[img]https://img3.pixhost.to/images/2/new-poster.jpg[/img]",
		Body:       "◎片　　名　新片名\n◎年　　代　2024\n◎产　　地　日本",
		DoubanLink: "https://movie.douban.com/subject/1111111/",
	})

	rows, total, err := repo.ListResourceInfos("", 1, 10)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("应只有 1 行记录，实际 total=%d len=%d", total, len(rows))
	}
	got := rows[0]
	if got.PosterURL != "https://img3.pixhost.to/images/2/new-poster.jpg" {
		t.Fatalf("海报未被强覆盖：%q", got.PosterURL)
	}
	if !strings.Contains(got.Summary, "新片名") || strings.Contains(got.Summary, "旧片名") {
		t.Fatalf("简介未被强覆盖：%q", got.Summary)
	}
	if got.Title != "新片名" {
		t.Fatalf("标题应取正文里的「◎片名」：%q", got.Title)
	}
	if got.Year != "2024" {
		t.Fatalf("年份未被强覆盖：%q", got.Year)
	}
	if got.Country != "日本" {
		t.Fatalf("产地未被强覆盖：%q", got.Country)
	}
	if got.DoubanID != "1111111" {
		t.Fatalf("豆瓣 ID 应保留：%q", got.DoubanID)
	}
}

// TestSavePTGenKeepsExistingWhenFieldEmpty 验证本次结果为空时不把库内已有值清空
// （例如只拉到简介没拉到海报的补抓，不能把海报写没）。
func TestSavePTGenKeepsExistingWhenFieldEmpty(t *testing.T) {
	repo := newResourceInfoBridgeTestRepo(t)
	if err := repo.UpsertResourceInfo(&repository.ResourceInfo{
		Title:     "旧片名",
		Year:      "2019",
		Country:   "法国",
		DoubanID:  "2222222",
		PosterURL: "https://img3.pixhost.to/images/3/keep-poster.jpg",
		Summary:   "◎片　　名　旧片名",
	}); err != nil {
		t.Fatalf("预置记录失败: %v", err)
	}

	bridge := NewResourceInfoBridge(repo)
	bridge.SavePTGen(processingshared.ResourceInfoPTGenInput{
		Body:       "◎片　　名　补回简介",
		DoubanLink: "https://movie.douban.com/subject/2222222/",
	})

	rows, _, err := repo.ListResourceInfos("", 1, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("查询失败: err=%v len=%d", err, len(rows))
	}
	got := rows[0]
	if got.PosterURL != "https://img3.pixhost.to/images/3/keep-poster.jpg" {
		t.Fatalf("本次没给海报时不应清空库内海报：%q", got.PosterURL)
	}
	if got.Country != "法国" {
		t.Fatalf("本次没解析出产地时不应清空库内产地：%q", got.Country)
	}
	if !strings.Contains(got.Summary, "补回简介") {
		t.Fatalf("简介应被更新：%q", got.Summary)
	}
}

// TestSavePTGenIgnoresNonPTGenBody 验证非 PTGen 格式的正文不入库（避免源站模板正文污染缓存）。
func TestSavePTGenIgnoresNonPTGenBody(t *testing.T) {
	repo := newResourceInfoBridgeTestRepo(t)
	bridge := NewResourceInfoBridge(repo)
	bridge.SavePTGen(processingshared.ResourceInfoPTGenInput{
		Poster:     "https://img3.pixhost.to/images/4/p.jpg",
		Body:       "[b]片名[/b] 源站模板正文",
		DoubanLink: "https://movie.douban.com/subject/3333333/",
	})

	rows, _, err := repo.ListResourceInfos("", 1, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("查询失败: err=%v len=%d", err, len(rows))
	}
	if rows[0].Summary != "" {
		t.Fatalf("非 PTGen 正文不应入库：%q", rows[0].Summary)
	}
	if rows[0].PosterURL == "" {
		t.Fatalf("海报应仍然入库")
	}
}

// TestFillRowFromResourceInfoOnlyFillsEmpty 验证命中资源信息库后只补空字段，不覆盖本次已有的值。
func TestFillRowFromResourceInfoOnlyFillsEmpty(t *testing.T) {
	row := map[string]any{
		"poster":      "[img]https://img3.pixhost.to/images/5/current.jpg[/img]",
		"douban_link": "https://movie.douban.com/subject/4444444/",
		"type":        "category.movie",
	}
	info := &repository.ResourceInfo{
		DoubanID:  "5555555",
		ImdbID:    "tt9999999",
		TmdbID:    "8888",
		PosterURL: "https://img3.pixhost.to/images/6/library.jpg",
		Summary:   "◎片　　名　库内片名",
		Title:     "库内片名",
	}

	posterFilled, bodyFilled := FillRowFromResourceInfo(row, info)
	if posterFilled {
		t.Fatalf("本次已有海报时不应再补")
	}
	if !bodyFilled {
		t.Fatalf("正文应被库内简介补齐")
	}
	if row["poster"] != "[img]https://img3.pixhost.to/images/5/current.jpg[/img]" {
		t.Fatalf("海报被覆盖：%v", row["poster"])
	}
	if row["body"] != "◎片　　名　库内片名" {
		t.Fatalf("正文未补齐：%v", row["body"])
	}
	if row["douban_link"] != "https://movie.douban.com/subject/4444444/" {
		t.Fatalf("已有豆瓣链接被覆盖：%v", row["douban_link"])
	}
	if row["imdb_link"] != "https://www.imdb.com/title/tt9999999/" {
		t.Fatalf("IMDb 链接未补齐：%v", row["imdb_link"])
	}
	if row["tmdb_link"] != "https://www.themoviedb.org/movie/8888" {
		t.Fatalf("TMDb 链接未按电影路径补齐：%v", row["tmdb_link"])
	}
}

// TestLookupContentWrapsPoster 验证查库结果转成发布快照时海报会被包成 BBCode。
func TestLookupContentWrapsPoster(t *testing.T) {
	repo := newResourceInfoBridgeTestRepo(t)
	if err := repo.UpsertResourceInfo(&repository.ResourceInfo{
		Title:     "库内片名",
		DoubanID:  "6666666",
		PosterURL: "https://img3.pixhost.to/images/7/lib.jpg",
		Summary:   "◎片　　名　库内片名",
	}); err != nil {
		t.Fatalf("预置记录失败: %v", err)
	}

	bridge := NewResourceInfoBridge(repo)
	content := bridge.LookupContent("https://movie.douban.com/subject/6666666/", "", "")
	if content == nil {
		t.Fatalf("应命中资源信息库")
	}
	if content.Poster != "[img]https://img3.pixhost.to/images/7/lib.jpg[/img]" {
		t.Fatalf("海报应包成 BBCode：%q", content.Poster)
	}
	if !content.HasPosterOrSummary() {
		t.Fatalf("快照应判定为有内容")
	}
}
