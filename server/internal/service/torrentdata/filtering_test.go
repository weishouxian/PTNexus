package torrentdata

import (
	"testing"
)

// 覆盖「一种多站」筛选弹窗新增的做种数范围与最后发种时间范围筛选。
// 参数/返回：无入参；断言不满足条件的行被过滤掉。
// 失败场景：区间边界（等于上下限）、空时间、从未发种等情况处理错误时测试失败。
// 副作用：无。
func TestApplyFiltersSiteCountAndLastPublishRange(t *testing.T) {
	svc := &TorrentDataService{}
	rows := []map[string]any{
		{"name": "zero-sites-never", "site_count": 0, "last_publish_at": ""},
		{"name": "one-site-old", "site_count": 1, "last_publish_at": "2026-01-01 10:00:00"},
		{"name": "three-sites-recent", "site_count": 3, "last_publish_at": "2026-12-05 09:30:00"},
		{"name": "five-sites-recent", "site_count": 5, "last_publish_at": "2026-12-06 21:00:00"},
	}

	t.Run("做种数区间含边界", func(t *testing.T) {
		got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{MinSiteCount: 3, MaxSiteCount: 5}, nil)
		if len(got) != 2 {
			t.Fatalf("期望 2 行，实际 %d 行：%v", len(got), names(got))
		}
	})

	t.Run("只设下限时上限不限", func(t *testing.T) {
		got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{MinSiteCount: 3, MaxSiteCount: -1}, nil)
		if len(got) != 2 {
			t.Fatalf("期望 2 行，实际 %d 行：%v", len(got), names(got))
		}
	})

	t.Run("做种数为 0 可被选中", func(t *testing.T) {
		got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{MinSiteCount: 0, MaxSiteCount: 0}, nil)
		if len(got) != 1 || stringValue(got[0]["name"], "") != "zero-sites-never" {
			t.Fatalf("期望只剩 0 做种的行，实际：%v", names(got))
		}
	})

	t.Run("最后发种时间闭区间", func(t *testing.T) {
		got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{
			MinSiteCount:    -1,
			MaxSiteCount:    -1,
			LastPublishFrom: "2026-12-05 00:00:00",
			LastPublishTo:   "2026-12-06 21:00:00",
		}, nil)
		if len(got) != 2 {
			t.Fatalf("期望 2 行，实际 %d 行：%v", len(got), names(got))
		}
	})

	t.Run("结束端只给日期时补到当天末秒", func(t *testing.T) {
		got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{
			MinSiteCount:  -1,
			MaxSiteCount:  -1,
			LastPublishTo: "2026-12-06",
		}, nil)
		// 只设上限：当天 21:00 发种的记录也必须算在区间内（补到 23:59:59）。
		if len(got) != 3 {
			t.Fatalf("期望 3 行，实际 %d 行：%v", len(got), names(got))
		}
	})

	t.Run("从未发种", func(t *testing.T) {
		got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{
			MinSiteCount:     -1,
			MaxSiteCount:     -1,
			LastPublishNever: true,
		}, nil)
		if len(got) != 1 || stringValue(got[0]["name"], "") != "zero-sites-never" {
			t.Fatalf("期望只剩未发种的行，实际：%v", names(got))
		}
	})
}

func TestApplyFiltersHasWarning(t *testing.T) {
	svc := &TorrentDataService{}
	rows := []map[string]any{
		{"name": "clean", "warning_count": 0},
		{"name": "warned", "warning_count": 1},
		{"name": "missing-field"},
	}

	got := svc.applyFilters(cloneRows(rows), TorrentsDataParams{HasWarning: true}, nil)
	if len(got) != 1 || stringValue(got[0]["name"], "") != "warned" {
		t.Fatalf("期望只保留有告警的行，实际：%v", names(got))
	}
}

func cloneRows(rows []map[string]any) []map[string]any {
	cloned := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := map[string]any{}
		for key, value := range row {
			item[key] = value
		}
		cloned = append(cloned, item)
	}
	return cloned
}

func names(rows []map[string]any) []string {
	result := make([]string, 0, len(rows))
	for _, row := range rows {
		result = append(result, stringValue(row["name"], ""))
	}
	return result
}
