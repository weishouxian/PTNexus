package autoseed

import (
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/pt-nexus/server/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newRetentionLogTestService 构造只带日志仓储的 Service（内存 SQLite），用于验证保种清理日志的落库与去重。
func newRetentionLogTestService(t *testing.T) (*Service, *repository.AutoSeedLogRepository) {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&repository.AutoSeedLog{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	repo := repository.NewAutoSeedLogRepository(&repository.Store{DB: db, DBType: "sqlite"})
	return &Service{logRepo: repo}, repo
}

// 保种清理的「跳过」是每轮 tick 都会遇到的状态，必须按冷却期去重，否则会把 2 万条的日志表刷满。
func TestLogRetentionEventDedupesSkipReasons(t *testing.T) {
	svc, repo := newRetentionLogTestService(t)
	item := repository.AutoSeedItem{ID: 42, TorrentID: "t-42", Name: "某资源"}

	for i := 0; i < 3; i++ {
		svc.logRetentionEvent(&item, "not_due", repository.AutoSeedLogStatusInfo, "保种未到期：某资源 还剩 30 分钟")
	}
	// 不同原因应各自留一条，不能因为同一条记录就互相顶掉。
	svc.logRetentionEvent(&item, "no_publish_time", repository.AutoSeedLogStatusFailed, "保种清理跳过：某资源 算不出到期时间")

	logs, total, err := repo.List(repository.AutoSeedLogQuery{Stage: repository.AutoSeedLogStageRetention, PageSize: 100})
	if err != nil {
		t.Fatalf("查询日志失败: %v", err)
	}
	if total != 2 || len(logs) != 2 {
		t.Fatalf("期望 2 条保种清理日志，实际 total=%d len=%d", total, len(logs))
	}
	for _, row := range logs {
		if row.Stage != repository.AutoSeedLogStageRetention {
			t.Fatalf("阶段应为 retention，实际 %s", row.Stage)
		}
		if row.ItemID != 42 || row.TorrentID != "t-42" {
			t.Fatalf("日志未带上记录归属: item_id=%d torrent_id=%s", row.ItemID, row.TorrentID)
		}
	}
}

// 删除成功是可追溯的关键事件，重复出现也必须每次都留痕（不受冷却期影响）。
func TestLogRetentionEventKeepsEverySuccess(t *testing.T) {
	svc, repo := newRetentionLogTestService(t)
	item := repository.AutoSeedItem{ID: 7, TorrentID: "t-7", Name: "某资源"}

	svc.logRetentionEvent(&item, "retired", repository.AutoSeedLogStatusSuccess, "保种到期已删种：某资源")
	svc.logRetentionEvent(&item, "retired", repository.AutoSeedLogStatusSuccess, "保种到期已删种：某资源")

	_, total, err := repo.List(repository.AutoSeedLogQuery{Stage: repository.AutoSeedLogStageRetention, PageSize: 100})
	if err != nil {
		t.Fatalf("查询日志失败: %v", err)
	}
	if total != 2 {
		t.Fatalf("成功事件不应被去重，期望 2 条，实际 %d", total)
	}
}

// 清理方式不同，文案必须区分「真删了」与「只标记」，否则会让人以为文件已清掉。
func TestRetentionRetiredMessageDistinguishesNote(t *testing.T) {
	ts := time.Date(2026, 12, 10, 19, 0, 0, 0, time.Local)
	cases := map[string]string{
		"deleted":         "已从下载器删除任务与文件",
		"no_downloader":   "没有下载器信息",
		"hash_unresolved": "文件可能仍在下载器",
	}
	for note, want := range cases {
		got := retentionRetiredMessage("某资源", note, 1440, ts, 0)
		if !strings.Contains(got, want) {
			t.Fatalf("note=%s 文案缺少 %q：%s", note, want, got)
		}
		if !strings.Contains(got, "1440 分钟") {
			t.Fatalf("note=%s 文案缺少保种时长：%s", note, got)
		}
	}
}

// 一起删掉的同内容副本（转种/辅种产生的另一 infohash）必须在文案里可见，否则无法判断是否删干净。
func TestRetentionRetiredMessageMentionsCopies(t *testing.T) {
	ts := time.Date(2026, 12, 10, 19, 0, 0, 0, time.Local)
	got := retentionRetiredMessage("某资源", "deleted", 1440, ts, 2)
	if !strings.Contains(got, "含 2 个同内容副本") {
		t.Fatalf("文案缺少副本数量：%s", got)
	}
	if plain := retentionRetiredMessage("某资源", "deleted", 1440, ts, 0); strings.Contains(plain, "同内容副本") {
		t.Fatalf("没有副本时不应提副本：%s", plain)
	}
}

// 时长文案用于「还剩多久到期」的提示，需要按天/小时/分钟分级，负数收敛到 0。
func TestFormatRetentionSpan(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{45 * time.Minute, "45 分钟"},
		{3*time.Hour + 20*time.Minute, "3 小时 20 分"},
		{26 * time.Hour, "1 天 2 小时"},
		{-time.Minute, "0 分钟"},
	}
	for _, c := range cases {
		if got := formatRetentionSpan(c.in); got != c.want {
			t.Fatalf("formatRetentionSpan(%v)=%q，期望 %q", c.in, got, c.want)
		}
	}
}
