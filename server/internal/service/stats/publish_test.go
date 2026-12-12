package stats

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/pt-nexus/server/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// publishTestDBSeq 保证同一个测试里多次建库时内存库名不冲突（sqlite shared cache 按名字共享）。
var publishTestDBSeq int64

// newPublishTestService 构造一个跑在内存 sqlite 上的 stats.Service，建好查询需要的三张表。
func newPublishTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	seq := atomic.AddInt64(&publishTestDBSeq, 1)
	dsn := fmt.Sprintf("file:%s-%d?mode=memory&cache=shared", t.Name(), seq)
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql.DB failed: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	if err := db.Exec(`
		CREATE TABLE publish_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			target_site TEXT,
			status TEXT,
			hash TEXT,
			created_at TEXT,
			finished_at TEXT
		)
	`).Error; err != nil {
		t.Fatalf("create publish_logs: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE sites (
			site TEXT,
			nickname TEXT,
			sort_order INTEGER,
			tags TEXT
		)
	`).Error; err != nil {
		t.Fatalf("create sites: %v", err)
	}
	store := &repository.Store{DB: db, DBType: "sqlite"}
	repo := repository.NewStatsRepository(store)
	if err := repo.MigratePublishStatsDaily(); err != nil {
		t.Fatalf("migrate publish_stats_daily: %v", err)
	}
	return &Service{repo: repo}, db
}

// insertPublishLog 写一条发布记录，status 为空时默认 success。
func insertPublishLog(t *testing.T, db *gorm.DB, site, status, createdAt string) {
	t.Helper()
	if status == "" {
		status = "success"
	}
	if err := db.Exec(
		`INSERT INTO publish_logs (target_site, status, hash, created_at) VALUES (?, ?, ?, ?)`,
		site, status, "hash-"+createdAt+status, createdAt,
	).Error; err != nil {
		t.Fatalf("insert publish log: %v", err)
	}
}

// insertQueuedThenFinishedLog 写一条「先入队、后完成」的发布记录：
// created_at 是入队时间，finished_at 是真正出结果的时刻。
func insertQueuedThenFinishedLog(t *testing.T, db *gorm.DB, site, status, createdAt, finishedAt string) {
	t.Helper()
	if err := db.Exec(
		`INSERT INTO publish_logs (target_site, status, hash, created_at, finished_at) VALUES (?, ?, ?, ?, ?)`,
		site, status, "hash-"+createdAt+finishedAt, createdAt, finishedAt,
	).Error; err != nil {
		t.Fatalf("insert publish log: %v", err)
	}
}

// findSite 按站点代码取统计结果。
func findSite(stats PublishStats, code string) (PublishSiteStat, bool) {
	for _, item := range stats.Sites {
		if item.SiteCode == code {
			return item, true
		}
	}
	return PublishSiteStat{}, false
}

// TestPublishStatsAggregatesBySite 验证：按站点汇总成功/已存在/失败，昵称能映射回代码，
// 作废与排队状态不计入，没有记录的站点不出现在列表里，聚合结果落到了 publish_stats_daily。
func TestPublishStatsAggregatesBySite(t *testing.T) {
	service, db := newPublishTestService(t)
	if err := db.Exec(`INSERT INTO sites (site, nickname, sort_order, tags) VALUES ('hdsky','天空',1,'["电影","剧集"]'),('hxpt','好学',2,'[]'),('mteam','馒头',3,'')`).Error; err != nil {
		t.Fatalf("insert sites: %v", err)
	}

	// 真实库里 publish_logs.target_site 存的是站点昵称（不是代码），这里按昵称写，验证会归并回代码。
	insertPublishLog(t, db, "天空", "", "2026-11-24 10:00:00")
	insertPublishLog(t, db, "天空", "", "2026-11-24 11:00:00")
	insertPublishLog(t, db, "天空", "edited", "2026-11-25 10:00:00")
	insertPublishLog(t, db, "好学", "exists", "2026-11-25 09:00:00")
	insertPublishLog(t, db, "好学", "failed", "2026-11-25 12:00:00")
	insertPublishLog(t, db, "好学", "pre_check_limit", "2026-11-25 13:00:00")
	// 作废 / 排队中不计入。
	insertPublishLog(t, db, "天空", "invalidated", "2026-11-25 14:00:00")
	insertPublishLog(t, db, "天空", "queued", "2026-11-25 15:00:00")

	stats, err := service.GetPublishStats("2026-11-24", "2026-11-26")
	if err != nil {
		t.Fatalf("publish stats: %v", err)
	}
	if stats.From != "2026-11-24" || stats.To != "2026-11-26" || stats.Days != 3 {
		t.Fatalf("区间应为 11-24 ~ 11-26 共 3 天，实际 %s ~ %s / %d", stats.From, stats.To, stats.Days)
	}

	sky, ok := findSite(stats, "hdsky")
	if !ok {
		t.Fatalf("天空应出现在结果里，实际 %+v", stats.Sites)
	}
	if sky.Nickname != "天空" || sky.Success != 3 || sky.Exists != 0 || sky.Failed != 0 || sky.Total != 3 {
		t.Fatalf("天空应为 成功3/已存在0/失败0，实际 %+v", sky)
	}
	// 站点标签要一起返回，前端才能按标签筛站点。
	if len(sky.Tags) != 2 || sky.Tags[0] != "电影" || sky.Tags[1] != "剧集" {
		t.Fatalf("天空标签应为 [电影 剧集]，实际 %+v", sky.Tags)
	}

	hx, ok := findSite(stats, "hxpt")
	if !ok {
		t.Fatalf("好学应出现在结果里，实际 %+v", stats.Sites)
	}
	if hx.Success != 0 || hx.Exists != 1 || hx.Failed != 2 || hx.Total != 3 {
		t.Fatalf("好学应为 成功0/已存在1/失败2，实际 %+v", hx)
	}

	if _, ok := findSite(stats, "mteam"); ok {
		t.Fatalf("区间内没有发布记录的站点不应出现")
	}
	if len(stats.Sites) != 2 {
		t.Fatalf("应只有 2 个站点，实际 %d（%+v）", len(stats.Sites), stats.Sites)
	}
	if stats.TotalSuccess != 3 || stats.TotalExists != 1 || stats.TotalFailed != 2 || stats.Total != 6 {
		t.Fatalf("合计应为 成功3/已存在1/失败2/总6，实际 %+v", stats)
	}

	// 聚合结果必须落到汇总表：11-24 只有天空一行，11-25 有两个站点。
	var rows []repository.PublishStatsDaily
	if err := db.Order("stat_date, site_code").Find(&rows).Error; err != nil {
		t.Fatalf("read publish_stats_daily: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("publish_stats_daily 应有 3 行，实际 %d（%+v）", len(rows), rows)
	}
	if rows[0].StatDate != "2026-11-24" || rows[0].SiteCode != "hdsky" || rows[0].SuccessCount != 2 {
		t.Fatalf("11-24 天空应成功 2 条，实际 %+v", rows[0])
	}
	if rows[1].StatDate != "2026-11-25" || rows[1].SiteCode != "hdsky" || rows[1].SuccessCount != 1 {
		t.Fatalf("11-25 天空应成功 1 条，实际 %+v", rows[1])
	}
	if rows[2].StatDate != "2026-11-25" || rows[2].SiteCode != "hxpt" || rows[2].ExistsCount != 1 || rows[2].FailedCount != 2 {
		t.Fatalf("11-25 好学应为 已存在1/失败2，实际 %+v", rows[2])
	}

	// 再查一次走「已结算」路径，结果必须一致（幂等）。
	again, err := service.GetPublishStats("2026-11-24", "2026-11-26")
	if err != nil {
		t.Fatalf("publish stats second: %v", err)
	}
	if again.Total != stats.Total || len(again.Sites) != len(stats.Sites) {
		t.Fatalf("重复查询结果应一致，首次 %+v 二次 %+v", stats, again)
	}
}

// TestPublishStatsAllRange 验证 from=all 从最早一条统计记录开始。
func TestPublishStatsAllRange(t *testing.T) {
	service, db := newPublishTestService(t)
	if err := db.Exec(`INSERT INTO sites (site, nickname, sort_order) VALUES ('hdsky','天空',1)`).Error; err != nil {
		t.Fatalf("insert sites: %v", err)
	}

	insertPublishLog(t, db, "天空", "failed", "2025-01-01 10:00:00")
	insertPublishLog(t, db, "天空", "", "2025-06-15 10:00:00")
	insertPublishLog(t, db, "天空", "", "2025-07-02 10:00:00")

	stats, err := service.GetPublishStats(PublishRangeAll, "2025-07-31")
	if err != nil {
		t.Fatalf("publish stats all: %v", err)
	}
	if stats.From != "2025-01-01" {
		t.Fatalf("全部时间应从最早一条记录开始，实际 %s", stats.From)
	}
	sky, ok := findSite(stats, "hdsky")
	if !ok {
		t.Fatalf("天空应出现在结果里")
	}
	if sky.Success != 2 || sky.Failed != 1 || sky.Total != 3 {
		t.Fatalf("天空应为 成功2/失败1，实际 %+v", sky)
	}

	// 空表时 from=all 退回默认跨度，不能报错。
	empty, _ := newPublishTestService(t)
	if _, err := empty.GetPublishStats("all", ""); err != nil {
		t.Fatalf("空表 all 不应报错: %v", err)
	}
}

// TestPublishStatsRejectsInvalidParams 校验非法参数返回 ErrInvalidPublishRange（接口层据此转 400）。
func TestPublishStatsRejectsInvalidParams(t *testing.T) {
	service, _ := newPublishTestService(t)

	cases := []struct{ from, to string }{
		{"2026/11/01", "2026-11-30"},
		{"2026-12-01", "2026-11-01"},
		{"2000-01-01", "2026-11-01"},
	}
	for _, item := range cases {
		if _, err := service.GetPublishStats(item.from, item.to); !errors.Is(err, ErrInvalidPublishRange) {
			t.Fatalf("参数 %+v 应返回 ErrInvalidPublishRange，实际 %v", item, err)
		}
	}

	defaults, err := service.GetPublishStats("", "")
	if err != nil {
		t.Fatalf("默认参数不应报错: %v", err)
	}
	if defaults.Days != publishDefaultRangeDays {
		t.Fatalf("默认应为近 %d 天，实际 %d 天", publishDefaultRangeDays, defaults.Days)
	}
}

// TestPublishStatsUsesFinishedAt 验证发布数按「完成时间」归日，而不是入队时间。
//
// 背景（2026-12-08 线上实测）：定时发种一次性入队上百条任务，再按间隔一条条发，
// 当天的 17 条成功记录 created_at 全是前一天，报表「当日」因此是空的；
// 更糟的是前一天已经结算过，这些迟到完成的记录永远不会被补算。
func TestPublishStatsUsesFinishedAt(t *testing.T) {
	service, db := newPublishTestService(t)
	if err := db.Exec(`INSERT INTO sites (site, nickname, sort_order) VALUES ('hdsky','天空',1)`).Error; err != nil {
		t.Fatalf("insert sites: %v", err)
	}

	now := time.Now().In(repository.DatabaseTimeZone)
	today := now.Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")

	// 昨天入队、今天才真正发出去的记录：应当算今天。
	insertQueuedThenFinishedLog(t, db, "天空", "success", yesterday+" 00:28:43", today+" 08:47:17")
	insertQueuedThenFinishedLog(t, db, "天空", "failed", yesterday+" 00:28:21", today+" 01:47:13")
	// 今天入队、今天完成。
	insertQueuedThenFinishedLog(t, db, "天空", "exists", today+" 09:10:00", today+" 09:12:00")

	todayStats, err := service.GetPublishStats(today, today)
	if err != nil {
		t.Fatalf("publish stats today: %v", err)
	}
	sky, ok := findSite(todayStats, "hdsky")
	if !ok {
		t.Fatalf("今天的发布应出现在当日报表里，实际 %+v", todayStats.Sites)
	}
	if sky.Success != 1 || sky.Exists != 1 || sky.Failed != 1 || sky.Total != 3 {
		t.Fatalf("当日应为 成功1/已存在1/失败1，实际 %+v", sky)
	}

	// 昨天只有入队记录、没有完成记录，报表里不该有它。
	yesterdayStats, err := service.GetPublishStats(yesterday, yesterday)
	if err != nil {
		t.Fatalf("publish stats yesterday: %v", err)
	}
	if _, ok := findSite(yesterdayStats, "hdsky"); ok {
		t.Fatalf("入队但未完成的记录不应算到入队那天，实际 %+v", yesterdayStats.Sites)
	}
	if yesterdayStats.Total != 0 {
		t.Fatalf("昨天合计应为 0，实际 %d", yesterdayStats.Total)
	}
}

// TestPublishStatsResettlesRecentDays 验证「迟到完成」的记录会被补算进已结算过的日期。
//
// 场景：先查了一次昨天（结算时那条记录还在排队），之后任务才发完；再查昨天时必须把新完成的那条算进去。
func TestPublishStatsResettlesRecentDays(t *testing.T) {
	service, db := newPublishTestService(t)
	if err := db.Exec(`INSERT INTO sites (site, nickname, sort_order) VALUES ('hdsky','天空',1)`).Error; err != nil {
		t.Fatalf("insert sites: %v", err)
	}

	now := time.Now().In(repository.DatabaseTimeZone)
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")

	// 只有一条排队中的记录：此时结算，昨天没有任何完成记录。
	insertPublishLog(t, db, "天空", "queued", yesterday+" 00:28:43")
	if _, err := service.GetPublishStats(yesterday, yesterday); err != nil {
		t.Fatalf("first query: %v", err)
	}

	// 队列跑完，把这条记录改成昨天完成（模拟迟到完成）。
	if err := db.Exec(
		`UPDATE publish_logs SET status = 'success', finished_at = ? WHERE status = 'queued'`,
		yesterday+" 23:59:00",
	).Error; err != nil {
		t.Fatalf("update log: %v", err)
	}

	again, err := service.GetPublishStats(yesterday, yesterday)
	if err != nil {
		t.Fatalf("second query: %v", err)
	}
	sky, ok := findSite(again, "hdsky")
	if !ok || sky.Success != 1 {
		t.Fatalf("已结算过的日期也要能补上迟到完成的记录，实际 %+v", again.Sites)
	}
}

// TestPublishStatsMonthlyBreakdown 验证逐月明细：月份轴铺满区间、缺月补 0、逐月合计等于站点合计。
func TestPublishStatsMonthlyBreakdown(t *testing.T) {
	service, db := newPublishTestService(t)
	if err := db.Exec(`INSERT INTO sites (site, nickname, sort_order) VALUES ('hdsky','天空',1)`).Error; err != nil {
		t.Fatalf("insert sites: %v", err)
	}

	insertPublishLog(t, db, "天空", "failed", "2025-01-10 10:00:00")
	insertPublishLog(t, db, "天空", "", "2025-03-02 10:00:00")
	insertPublishLog(t, db, "天空", "", "2025-03-20 10:00:00")
	insertPublishLog(t, db, "天空", "exists", "2025-05-31 23:00:00")

	stats, err := service.GetPublishStats("2025-01-01", "2025-05-31")
	if err != nil {
		t.Fatalf("publish stats: %v", err)
	}

	wantAxis := []string{"2025-01", "2025-02", "2025-03", "2025-04", "2025-05"}
	if len(stats.MonthAxis) != len(wantAxis) {
		t.Fatalf("月份轴应有 %d 个月，实际 %+v", len(wantAxis), stats.MonthAxis)
	}
	for i, want := range wantAxis {
		if stats.MonthAxis[i] != want {
			t.Fatalf("月份轴第 %d 个应为 %s，实际 %s", i, want, stats.MonthAxis[i])
		}
	}

	sky, ok := findSite(stats, "hdsky")
	if !ok {
		t.Fatalf("天空应出现在结果里，实际 %+v", stats.Sites)
	}
	if len(sky.Months) != len(wantAxis) {
		t.Fatalf("逐月明细应有 %d 项，实际 %+v", len(wantAxis), sky.Months)
	}

	// 2 月、4 月没有发布记录，也要有对应的一项且计数为 0。
	expect := []PublishSiteMonthStat{
		{Month: "2025-01", Failed: 1, Total: 1},
		{Month: "2025-02"},
		{Month: "2025-03", Success: 2, Total: 2},
		{Month: "2025-04"},
		{Month: "2025-05", Exists: 1, Total: 1},
	}
	for i, want := range expect {
		got := sky.Months[i]
		if got.Month != want.Month || got.Success != want.Success || got.Exists != want.Exists || got.Failed != want.Failed || got.Total != want.Total {
			t.Fatalf("第 %d 个月应为 %+v，实际 %+v", i, want, got)
		}
	}

	var sum int64
	for _, month := range sky.Months {
		sum += month.Total
	}
	if sum != sky.Total {
		t.Fatalf("逐月合计 %d 应等于站点合计 %d", sum, sky.Total)
	}

	// 单月区间：月份轴只有一个月，逐月明细就是区间合计。
	single, err := service.GetPublishStats("2025-03-01", "2025-03-31")
	if err != nil {
		t.Fatalf("single month: %v", err)
	}
	if len(single.MonthAxis) != 1 || single.MonthAxis[0] != "2025-03" {
		t.Fatalf("单月区间月份轴应为 [2025-03]，实际 %+v", single.MonthAxis)
	}
	skySingle, ok := findSite(single, "hdsky")
	if !ok {
		t.Fatalf("单月区间天空应出现在结果里")
	}
	if len(skySingle.Months) != 1 || skySingle.Months[0].Total != skySingle.Total {
		t.Fatalf("单月区间逐月明细应等于合计，实际 %+v / 合计 %d", skySingle.Months, skySingle.Total)
	}
}
