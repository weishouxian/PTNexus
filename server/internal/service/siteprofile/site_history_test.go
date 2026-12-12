package siteprofile

import (
	"errors"
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// TestSiteHistory 验证单站历史：时间轴连续占位、只返回指定站点、增量与当日增量同口径。
func TestSiteHistory(t *testing.T) {
	service := newDailyTestService(t)

	samples := []repository.SiteProfileDaily{
		{SiteCode: "hdsky", Nickname: "天空", StatDate: "2026-11-24", Uploaded: 1000, Downloaded: 200},
		{SiteCode: "hxpt", Nickname: "好学", StatDate: "2026-11-24", Uploaded: 800, Downloaded: 100},
		{SiteCode: "hdsky", Nickname: "天空", StatDate: "2026-11-25", Uploaded: 1500, Downloaded: 260},
		{SiteCode: "hxpt", Nickname: "好学", StatDate: "2026-11-25", Uploaded: 900, Downloaded: 140},
	}
	for _, sample := range samples {
		if _, err := service.dailyRepo.SaveSample(sample); err != nil {
			t.Fatalf("save sample: %v", err)
		}
	}

	history, err := service.SiteHistory("hdsky", "2026-11-24", "2026-11-28")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if history.SiteCode != "hdsky" || history.Days != 5 || len(history.Points) != 5 {
		t.Fatalf("应返回 hdsky 的 5 天，实际 %s / %d / %d", history.SiteCode, history.Days, len(history.Points))
	}
	if len(history.Labels) != 5 || history.Labels[0] != "11-24" || history.Labels[4] != "11-28" {
		t.Fatalf("标签应为 11-24…11-28，实际 %v", history.Labels)
	}
	// 24 日没有更早快照（无基线）：增量应为 null，不能把累计量当增量。
	if history.Points[0].UploadedDelta != nil || history.Points[0].HasBaseline {
		t.Fatalf("首日不应有基线，实际 delta=%v baseline=%v", history.Points[0].UploadedDelta, history.Points[0].HasBaseline)
	}
	// 25 日：上传 +500、下载 +60；26~28 日没采样。
	if value := trendValue(history.Points[1].UploadedDelta); value != 500 {
		t.Fatalf("25 日上传增量应为 500，实际 %d", value)
	}
	if value := trendValue(history.Points[1].DownloadedDelta); value != 60 {
		t.Fatalf("25 日下载增量应为 60，实际 %d", value)
	}
	if !history.Points[1].HasSample || history.Points[1].Samples != 1 {
		t.Fatalf("25 日应有 1 次采样，实际 has_sample=%v samples=%d", history.Points[1].HasSample, history.Points[1].Samples)
	}
	for index := 2; index < 5; index++ {
		if history.Points[index].HasSample || history.Points[index].UploadedDelta != nil {
			t.Fatalf("第 %d 天没有采样，应为空点", index)
		}
	}
	if history.TotalUploadedDelta != 500 || history.TotalDownloadedDelta != 60 || history.SampledDays != 2 {
		t.Fatalf("合计应为 500/60、2 天采样，实际 %d/%d、%d", history.TotalUploadedDelta, history.TotalDownloadedDelta, history.SampledDays)
	}

	// 好学是另一个站点，不应混进 hdsky 的序列。
	if history.Points[1].Uploaded != 1500 {
		t.Fatalf("25 日累计上传应为 1500，实际 %d", history.Points[1].Uploaded)
	}
}

// TestSiteHistoryRange 验证日期范围与站点参数的校验。
func TestSiteHistoryRange(t *testing.T) {
	service := newDailyTestService(t)

	if _, err := service.SiteHistory("", "", ""); !errors.Is(err, ErrSiteHistoryMissingSite) {
		t.Fatalf("缺站点应返回 ErrSiteHistoryMissingSite，实际 %v", err)
	}
	if _, err := service.SiteHistory("hdsky", "2026-11-28", "2026-11-24"); !errors.Is(err, ErrInvalidTrendRange) {
		t.Fatalf("区间倒置应返回 ErrInvalidTrendRange，实际 %v", err)
	}
	if _, err := service.SiteHistory("hdsky", "2026/11/24", ""); !errors.Is(err, ErrInvalidTrendRange) {
		t.Fatalf("日期格式非法应返回 ErrInvalidTrendRange，实际 %v", err)
	}

	// 不传 from：默认近 7 天（含 to），保证弹框打开就有 7 个点。
	history, err := service.SiteHistory("hdsky", "", "2026-11-28")
	if err != nil {
		t.Fatalf("history default range: %v", err)
	}
	if history.From != "2026-11-22" || history.Days != 7 || len(history.Points) != 7 {
		t.Fatalf("默认区间应为 2026-11-22 ~ 2026-11-28（7 天），实际 %s / %d / %d", history.From, history.Days, len(history.Points))
	}
}
