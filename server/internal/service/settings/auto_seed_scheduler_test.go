package settings

import (
	"path/filepath"
	"testing"

	"github.com/pt-nexus/server/internal/config"
)

func newTestSettingsService(t *testing.T) *SettingsService {
	t.Helper()
	manager, err := config.NewManager(config.RuntimePaths{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewSettingsService(manager)
}

func TestAutoSeedSchedulerDefaultsToOneMinute(t *testing.T) {
	svc := newTestSettingsService(t)
	got := svc.GetAutoSeedScheduler()
	if got.TickIntervalMinutes != 1 {
		t.Fatalf("未配置时轮询间隔应为 1 分钟，实际 %d", got.TickIntervalMinutes)
	}
}

func TestAutoSeedSchedulerSaveAndClamp(t *testing.T) {
	svc := newTestSettingsService(t)

	if err := svc.SaveAutoSeedScheduler(AutoSeedSchedulerConfig{TickIntervalMinutes: 15}); err != nil {
		t.Fatal(err)
	}
	if got := svc.GetAutoSeedScheduler().TickIntervalMinutes; got != 15 {
		t.Fatalf("保存后应读回 15 分钟，实际 %d", got)
	}

	// 低于下限：保存直接报错，不写入非法值。
	if err := svc.SaveAutoSeedScheduler(AutoSeedSchedulerConfig{TickIntervalMinutes: 0}); err == nil {
		t.Error("0 分钟应被拒绝")
	}
	if err := svc.SaveAutoSeedScheduler(AutoSeedSchedulerConfig{TickIntervalMinutes: -5}); err == nil {
		t.Error("负数应被拒绝")
	}
	if err := svc.SaveAutoSeedScheduler(AutoSeedSchedulerConfig{TickIntervalMinutes: maxAutoSeedTickMinutes + 1}); err == nil {
		t.Error("超过上限应被拒绝")
	}
	if got := svc.GetAutoSeedScheduler().TickIntervalMinutes; got != 15 {
		t.Fatalf("非法保存不应覆盖旧值，实际 %d", got)
	}

	// 配置被外部写坏（比如手工改成 0）时，读取要夹到下限 1 分钟，避免调度器空转。
	cfg := svc.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	ui[autoSeedSchedulerKey] = map[string]any{autoSeedTickIntervalKey: 0}
	cfg["ui_settings"] = ui
	if err := svc.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if got := svc.GetAutoSeedScheduler().TickIntervalMinutes; got != 1 {
		t.Fatalf("越界配置读取应夹到 1 分钟，实际 %d", got)
	}
}

func TestAutoSeedSchedulerSaveTriggersHook(t *testing.T) {
	svc := newTestSettingsService(t)
	called := 0
	svc.SetAutoSeedSchedulerHook(func() { called++ })

	if err := svc.SaveAutoSeedScheduler(AutoSeedSchedulerConfig{TickIntervalMinutes: 5}); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("保存后应触发一次唤醒回调，实际 %d", called)
	}
}
