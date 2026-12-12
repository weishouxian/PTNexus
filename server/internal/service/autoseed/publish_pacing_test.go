package autoseed

import (
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// 自动发种入队 payload 必须带 strict 节奏，并只在规则显式配置时覆盖下载器节奏。
func TestNewAutoSeedPublishPayloadPacing(t *testing.T) {
	seed := map[string]any{"torrent_id": "123", "site_name": "源站"}
	cases := []struct {
		name        string
		rule        *repository.AutoSeedRule
		wantMinutes any
		wantConc    any
	}{
		{name: "无规则", rule: nil, wantMinutes: nil, wantConc: nil},
		{name: "节奏全为 0 沿用下载器", rule: &repository.AutoSeedRule{ID: 1}, wantMinutes: nil, wantConc: nil},
		{name: "历史默认 0/1 视为沿用", rule: &repository.AutoSeedRule{ID: 1, PublishConcurrency: 1}, wantMinutes: nil, wantConc: nil},
		{name: "只设间隔", rule: &repository.AutoSeedRule{ID: 1, PublishIntervalMinutes: 30}, wantMinutes: 30, wantConc: nil},
		{name: "只设并发", rule: &repository.AutoSeedRule{ID: 1, PublishConcurrency: 4}, wantMinutes: nil, wantConc: 4},
		{name: "间隔加并发", rule: &repository.AutoSeedRule{ID: 1, PublishIntervalMinutes: 15, PublishConcurrency: 3}, wantMinutes: 15, wantConc: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := newAutoSeedPublishPayload(9, "目标站", seed, tc.rule)
			if got := payload["queue_pacing"]; got != "strict" {
				t.Fatalf("queue_pacing = %v, want strict", got)
			}
			if got := payload["publish_trigger"]; got != "auto:9" {
				t.Fatalf("publish_trigger = %v, want auto:9", got)
			}
			if got := payload["target_site_name"]; got != "目标站" {
				t.Fatalf("target_site_name = %v", got)
			}
			if tc.wantMinutes == nil {
				if _, exists := payload["publish_interval_minutes"]; exists {
					t.Fatalf("不应带 publish_interval_minutes: %+v", payload)
				}
			} else if payload["publish_interval_minutes"] != tc.wantMinutes {
				t.Fatalf("publish_interval_minutes = %v, want %v", payload["publish_interval_minutes"], tc.wantMinutes)
			}
			if tc.wantConc == nil {
				if _, exists := payload["publish_concurrency"]; exists {
					t.Fatalf("不应带 publish_concurrency: %+v", payload)
				}
			} else if payload["publish_concurrency"] != tc.wantConc {
				t.Fatalf("publish_concurrency = %v, want %v", payload["publish_concurrency"], tc.wantConc)
			}
		})
	}
}

// 规则保存时的节奏归一化：0 保留为「沿用下载器」，负数归零，超上限收敛。
func TestNormalizeRulePublishPacing(t *testing.T) {
	cases := []struct {
		name         string
		interval     int
		concurrency  int
		wantInterval int
		wantConc     int
	}{
		{name: "默认沿用", interval: 0, concurrency: 0, wantInterval: 0, wantConc: 0},
		{name: "正常值保留", interval: 30, concurrency: 4, wantInterval: 30, wantConc: 4},
		{name: "负数归零", interval: -10, concurrency: -3, wantInterval: 0, wantConc: 0},
		{name: "超上限收敛", interval: 5000, concurrency: 50, wantInterval: 1440, wantConc: 20},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule := &repository.AutoSeedRule{PublishIntervalMinutes: tc.interval, PublishConcurrency: tc.concurrency}
			normalizeRule(rule)
			if rule.PublishIntervalMinutes != tc.wantInterval || rule.PublishConcurrency != tc.wantConc {
				t.Fatalf("pacing = (%d, %d), want (%d, %d)", rule.PublishIntervalMinutes, rule.PublishConcurrency, tc.wantInterval, tc.wantConc)
			}
		})
	}
}

// 日志文案：未配置间隔时不提节奏，避免误导成「已按规则节奏发种」。
func TestAutoSeedPacingLabel(t *testing.T) {
	if got := autoSeedPacingLabel(nil); got != "" {
		t.Fatalf("nil 规则应返回空串，实际 %q", got)
	}
	if got := autoSeedPacingLabel(&repository.AutoSeedRule{PublishConcurrency: 3}); got != "" {
		t.Fatalf("仅并发（间隔 0）应返回空串，实际 %q", got)
	}
	if got := autoSeedPacingLabel(&repository.AutoSeedRule{PublishIntervalMinutes: 30}); got != "每 30 分钟一波" {
		t.Fatalf("仅间隔文案不对: %q", got)
	}
	if got := autoSeedPacingLabel(&repository.AutoSeedRule{PublishIntervalMinutes: 15, PublishConcurrency: 4}); got != "每 15 分钟一波，每波最多 4 个" {
		t.Fatalf("间隔+并发文案不对: %q", got)
	}
}

// 节奏解析：间隔 0 但并发 >1 时仍保留并发（沿用下载器间隔），历史 0/1 视为未配置。
func TestAutoSeedRulePacing(t *testing.T) {
	cases := []struct {
		name        string
		rule        *repository.AutoSeedRule
		wantMinutes int
		wantConc    int
	}{
		{name: "nil", rule: nil, wantMinutes: 0, wantConc: 0},
		{name: "未配置", rule: &repository.AutoSeedRule{}, wantMinutes: 0, wantConc: 0},
		{name: "历史 0/1", rule: &repository.AutoSeedRule{PublishConcurrency: 1}, wantMinutes: 0, wantConc: 0},
		{name: "只设间隔", rule: &repository.AutoSeedRule{PublishIntervalMinutes: 30}, wantMinutes: 30, wantConc: 0},
		{name: "只设并发（沿用下载器间隔）", rule: &repository.AutoSeedRule{PublishConcurrency: 4}, wantMinutes: 0, wantConc: 4},
		{name: "间隔加并发", rule: &repository.AutoSeedRule{PublishIntervalMinutes: 15, PublishConcurrency: 3}, wantMinutes: 15, wantConc: 3},
		{name: "负数归零", rule: &repository.AutoSeedRule{PublishIntervalMinutes: -1, PublishConcurrency: -2}, wantMinutes: 0, wantConc: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			minutes, concurrency := autoSeedRulePacing(tc.rule)
			if minutes != tc.wantMinutes || concurrency != tc.wantConc {
				t.Fatalf("pacing = (%d, %d), want (%d, %d)", minutes, concurrency, tc.wantMinutes, tc.wantConc)
			}
		})
	}
}
