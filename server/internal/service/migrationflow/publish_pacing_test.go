package migrationflow

import (
	"testing"
	"time"
)

// 发布节奏覆盖参数解析：缺失/负数按「不覆盖」处理，超过上限收敛。
func TestResolvePayloadPublishPacing(t *testing.T) {
	cases := []struct {
		name        string
		payload     map[string]any
		wantMinutes int
		wantConc    int
	}{
		{name: "空 payload", payload: nil, wantMinutes: 0, wantConc: 0},
		{name: "未设置", payload: map[string]any{}, wantMinutes: 0, wantConc: 0},
		{name: "正常值", payload: map[string]any{"publish_interval_minutes": 30, "publish_concurrency": 3}, wantMinutes: 30, wantConc: 3},
		{name: "字符串数字", payload: map[string]any{"publish_interval_minutes": "15", "publish_concurrency": "2"}, wantMinutes: 15, wantConc: 2},
		{name: "零值表示沿用", payload: map[string]any{"publish_interval_minutes": 0, "publish_concurrency": 0}, wantMinutes: 0, wantConc: 0},
		{name: "负数视为未设置", payload: map[string]any{"publish_interval_minutes": -5, "publish_concurrency": -1}, wantMinutes: 0, wantConc: 0},
		{name: "超上限收敛", payload: map[string]any{"publish_interval_minutes": 99999, "publish_concurrency": 999}, wantMinutes: publishPacingMaxIntervalMinutes, wantConc: publishPacingMaxConcurrency},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvePayloadPublishIntervalMinutes(tc.payload); got != tc.wantMinutes {
				t.Fatalf("interval = %d, want %d", got, tc.wantMinutes)
			}
			if got := resolvePayloadPublishConcurrency(tc.payload); got != tc.wantConc {
				t.Fatalf("concurrency = %d, want %d", got, tc.wantConc)
			}
		})
	}
}

// 规则级覆盖优先于下载器配置；未覆盖的项仍取下载器配置（此处下载器不存在 ⇒ 0/1）。
func TestResolvePublishPacingOverride(t *testing.T) {
	svc := &MigrateService{}
	cases := []struct {
		name          string
		overrideMin   int
		overrideConc  int
		wantInterval  time.Duration
		wantConcurren int
	}{
		{name: "都不覆盖", overrideMin: 0, overrideConc: 0, wantInterval: 0, wantConcurren: 1},
		{name: "只覆盖间隔", overrideMin: 45, overrideConc: 0, wantInterval: 45 * time.Minute, wantConcurren: 1},
		{name: "只覆盖并发", overrideMin: 0, overrideConc: 5, wantInterval: 0, wantConcurren: 5},
		{name: "两者都覆盖", overrideMin: 45, overrideConc: 5, wantInterval: 45 * time.Minute, wantConcurren: 5},
		{name: "并发超上限收敛", overrideMin: 10, overrideConc: 99, wantInterval: 10 * time.Minute, wantConcurren: publishPacingMaxConcurrency},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			interval, concurrency := svc.resolvePublishPacing("not-exist", tc.overrideMin, tc.overrideConc)
			if interval != tc.wantInterval || concurrency != tc.wantConcurren {
				t.Fatalf("pacing = (%s, %d), want (%s, %d)", interval, concurrency, tc.wantInterval, tc.wantConcurren)
			}
		})
	}
}
