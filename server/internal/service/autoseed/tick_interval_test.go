package autoseed

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/config"
)

func newTickTestService(t *testing.T) *Service {
	t.Helper()
	manager, err := config.NewManager(config.RuntimePaths{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewService(nil, manager)
}

// 未配置时兜底 1 分钟：低于 1 分钟会让调度器空转，也拉不动任何规则。
func TestNextTickIntervalDefaultsToOneMinute(t *testing.T) {
	svc := newTickTestService(t)
	if got := svc.nextTickInterval(); got != time.Minute {
		t.Fatalf("未配置时应为 1 分钟，实际 %s", got)
	}
}

// 调度间隔只由设置页的 tick_interval_minutes 决定，与规则拉取频率无关。
func TestNextTickIntervalFollowsSetting(t *testing.T) {
	svc := newTickTestService(t)

	cases := []struct {
		minutes int
		want    time.Duration
	}{
		{1, time.Minute},
		{7, 7 * time.Minute},
		{120, 120 * time.Minute},
		{0, time.Minute},           // 低于下限按 1 分钟
		{-3, time.Minute},          // 负数按 1 分钟
		{5000, 1440 * time.Minute}, // 超过上限按 1440 分钟
	}
	for _, item := range cases {
		cfg := svc.cfg.Get()
		ui, _ := cfg["ui_settings"].(map[string]any)
		if ui == nil {
			ui = map[string]any{}
		}
		ui["auto_seed_scheduler"] = map[string]any{"tick_interval_minutes": item.minutes}
		cfg["ui_settings"] = ui
		if err := svc.cfg.Save(cfg); err != nil {
			t.Fatal(err)
		}
		if got := svc.nextTickInterval(); got != item.want {
			t.Fatalf("配置 %d 分钟期望 %s，实际 %s", item.minutes, item.want, got)
		}
	}
}
