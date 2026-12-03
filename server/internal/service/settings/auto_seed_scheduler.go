package settings

import "fmt"

// 自动发种调度设置：控制调度器多久醒一次，一轮里跑规则拉取、进度同步与保种清理。
// 配置落 ui_settings.auto_seed_scheduler；界面最低允许 1 分钟，避免过密轮询把 RSS 与下载器打爆。
// 规则本身的「拉取频率」是另一层门控（按 next_run_at 判断是否到期），两者互不干扰：
// 调度间隔决定「多久检查一次有没有规则到期」，规则频率决定「这条规则多久真正拉一次」。
const (
	autoSeedSchedulerKey       = "auto_seed_scheduler"
	autoSeedTickIntervalKey    = "tick_interval_minutes"
	defaultAutoSeedTickMinutes = 1
	minAutoSeedTickMinutes     = 1
	maxAutoSeedTickMinutes     = 1440
)

// AutoSeedSchedulerConfig 描述自动发种调度器的轮询配置。
type AutoSeedSchedulerConfig struct {
	TickIntervalMinutes int `json:"tick_interval_minutes"`
}

// GetAutoSeedScheduler 读取自动发种调度配置。
// 参数/返回：无参数；未配置时返回默认 1 分钟，越界值按上下限夹取。
// 失败场景：配置缺失或结构异常按默认值返回，不报错。
// 副作用：无，仅读取内存配置。
func (s *SettingsService) GetAutoSeedScheduler() AutoSeedSchedulerConfig {
	result := AutoSeedSchedulerConfig{TickIntervalMinutes: defaultAutoSeedTickMinutes}
	cfg := s.cfg.Get()
	ui, ok := cfg["ui_settings"].(map[string]any)
	if !ok {
		return result
	}
	saved, ok := ui[autoSeedSchedulerKey].(map[string]any)
	if !ok {
		return result
	}
	minutes := toIntWithDefault(saved[autoSeedTickIntervalKey], defaultAutoSeedTickMinutes)
	result.TickIntervalMinutes = clampAutoSeedTickMinutes(minutes)
	return result
}

// SaveAutoSeedScheduler 保存自动发种调度配置。
// 参数/返回：input 为前端提交的轮询间隔（分钟）；返回错误表示参数非法或写入失败。
// 失败场景：小于 1 分钟或大于 1440 分钟返回错误；配置保存失败返回错误。
// 副作用：写入配置文件并持久化，随后通知调度器立即按新间隔重算，无需等满上一轮。
func (s *SettingsService) SaveAutoSeedScheduler(input AutoSeedSchedulerConfig) error {
	minutes := input.TickIntervalMinutes
	if minutes < minAutoSeedTickMinutes {
		return fmt.Errorf("轮询间隔不能小于 %d 分钟", minAutoSeedTickMinutes)
	}
	if minutes > maxAutoSeedTickMinutes {
		return fmt.Errorf("轮询间隔不能大于 %d 分钟", maxAutoSeedTickMinutes)
	}
	cfg := s.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	ui[autoSeedSchedulerKey] = map[string]any{autoSeedTickIntervalKey: minutes}
	cfg["ui_settings"] = ui
	if err := s.cfg.Save(cfg); err != nil {
		return err
	}
	s.notifyAutoSeedSchedulerChanged()
	return nil
}

// SetAutoSeedSchedulerHook 注册调度配置变更回调（由 bootstrap 注入自动发种服务的唤醒方法）。
// 参数/返回：fn 为无参无返回的回调；传 nil 表示取消回调。
// 失败场景：无。
// 副作用：写入服务字段，加锁保护。
func (s *SettingsService) SetAutoSeedSchedulerHook(fn func()) {
	s.logMu.Lock()
	s.autoSeedSchedulerHook = fn
	s.logMu.Unlock()
}

// notifyAutoSeedSchedulerChanged 触发调度配置变更回调，让调度器立刻重算间隔。
// 参数/返回：无参数、无返回值。
// 失败场景：未注册回调时静默返回。
// 副作用：调用外部回调（应保持非阻塞）。
func (s *SettingsService) notifyAutoSeedSchedulerChanged() {
	s.logMu.RLock()
	hook := s.autoSeedSchedulerHook
	s.logMu.RUnlock()
	if hook != nil {
		hook()
	}
}

// clampAutoSeedTickMinutes 把轮询间隔夹取到 [1, 1440] 分钟。
func clampAutoSeedTickMinutes(minutes int) int {
	if minutes < minAutoSeedTickMinutes {
		return minAutoSeedTickMinutes
	}
	if minutes > maxAutoSeedTickMinutes {
		return maxAutoSeedTickMinutes
	}
	return minutes
}
