package persist

import "testing"

func TestBuildSeedDataRefreshPlan(t *testing.T) {
	tests := []struct {
		name            string
		row             map[string]any
		screenshotCount int
		want            SeedDataRefreshPlan
	}{
		{
			name: "字段完整时不需要刷新",
			row: map[string]any{
				"poster":           "[img]https://img/a.jpg[/img]",
				"body":             "◎片　　名　测试",
				"mediainfo":        "General\nVideo\nCodec ID: x",
				"mediainfo_status": "completed",
				"screenshots":      "[img]https://img/1.jpg[/img][img]https://img/2.jpg[/img][img]https://img/3.jpg[/img]",
			},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{},
		},
		{
			name: "缺海报只补内容",
			row: map[string]any{
				"poster":           "",
				"body":             "◎片　　名　测试",
				"mediainfo":        "General",
				"mediainfo_status": "completed",
				"screenshots":      "[img]https://img/1.jpg[/img][img]https://img/2.jpg[/img][img]https://img/3.jpg[/img]",
			},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{Content: true},
		},
		{
			name: "截图数量不足要重跑",
			row: map[string]any{
				"poster":           "[img]https://img/a.jpg[/img]",
				"body":             "◎片　　名　测试",
				"mediainfo":        "General",
				"mediainfo_status": "completed",
				"screenshots":      "[img]https://img/1.jpg[/img]",
			},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{Screenshots: true},
		},
		{
			name: "媒体信息排队中要重跑",
			row: map[string]any{
				"poster":           "[img]https://img/a.jpg[/img]",
				"body":             "◎片　　名　测试",
				"mediainfo":        "",
				"mediainfo_status": "queued",
				"screenshots":      "[img]https://img/1.jpg[/img][img]https://img/2.jpg[/img][img]https://img/3.jpg[/img]",
			},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{Mediainfo: true},
		},
		{
			name: "BDInfo 正在跑时不重复触发",
			row: map[string]any{
				"poster":           "[img]https://img/a.jpg[/img]",
				"body":             "◎片　　名　测试",
				"mediainfo":        "",
				"mediainfo_status": "processing",
				"screenshots":      "[img]https://img/1.jpg[/img][img]https://img/2.jpg[/img][img]https://img/3.jpg[/img]",
			},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{},
		},
		{
			name: "已审核整行跳过",
			row: map[string]any{
				"poster":           "",
				"body":             "",
				"mediainfo":        "",
				"mediainfo_status": "queued",
				"screenshots":      "",
				"is_reviewed":      true,
			},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{},
		},
		{
			name:            "空行不刷新",
			row:             map[string]any{},
			screenshotCount: 3,
			want:            SeedDataRefreshPlan{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildSeedDataRefreshPlan(tt.row, tt.screenshotCount)
			if got != tt.want {
				t.Fatalf("BuildSeedDataRefreshPlan() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSeedDataRefreshPlanDescribe(t *testing.T) {
	if got := (SeedDataRefreshPlan{}).Describe(); got != "数据完整" {
		t.Fatalf("空计划描述 = %q", got)
	}
	if got := (SeedDataRefreshPlan{Content: true, Mediainfo: true, Screenshots: true}).Describe(); got != "海报/正文、媒体信息、截图" {
		t.Fatalf("完整计划描述 = %q", got)
	}
}
