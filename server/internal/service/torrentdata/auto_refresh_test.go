package torrentdata

import (
	"testing"
	"time"
)

// buildSettingsWithDownloaders 构造一份只含下载器与全局采集配置的配置快照。
func buildSettingsWithDownloaders(globals map[string]any, downloaders ...map[string]any) map[string]any {
	settings := map[string]any{}
	for key, value := range globals {
		settings[key] = value
	}
	list := make([]any, 0, len(downloaders))
	for _, item := range downloaders {
		list = append(list, item)
	}
	settings["downloaders"] = list
	return settings
}

// baseDownloader 返回一台可用的 qBittorrent 下载器配置。
func baseDownloader(id string) map[string]any {
	return map[string]any{
		"id":       id,
		"name":     id,
		"type":     "qbittorrent",
		"host":     "127.0.0.1:8080",
		"enabled":  true,
		"username": "admin",
		"password": "pwd",
	}
}

// TestResolveTrafficCollectTargetsDefault 校验下载器未单独配置时默认「开启 + 30 分钟」。
func TestResolveTrafficCollectTargetsDefault(t *testing.T) {
	settings := buildSettingsWithDownloaders(
		map[string]any{
			"traffic_collect_enabled":          true,
			"traffic_collect_interval_minutes": 45,
		},
		baseDownloader("dl-1"),
	)

	targets := resolveTrafficCollectTargets(settings)
	if len(targets) != 1 {
		t.Fatalf("targets = %d, want 1", len(targets))
	}
	if targets[0].TrafficCollectIntervalMinutes != autoRefreshDefaultMinutes {
		t.Fatalf("interval = %d, want %d（未配置时用默认值，不继承全局）", targets[0].TrafficCollectIntervalMinutes, autoRefreshDefaultMinutes)
	}
}

// TestResolveTrafficCollectTargetsPerDownloader 校验每台下载器自己的开关与频率优先生效。
func TestResolveTrafficCollectTargetsPerDownloader(t *testing.T) {
	off := baseDownloader("dl-off")
	off["traffic_collect_enabled"] = false

	fast := baseDownloader("dl-fast")
	fast["traffic_collect_interval_minutes"] = 5

	slow := baseDownloader("dl-slow")
	slow["traffic_collect_interval_minutes"] = 99999

	disabledDownloader := baseDownloader("dl-disabled")
	disabledDownloader["enabled"] = false

	settings := buildSettingsWithDownloaders(
		map[string]any{
			"traffic_collect_enabled":          true,
			"traffic_collect_interval_minutes": 30,
		},
		off, fast, slow, disabledDownloader,
	)

	targets := resolveTrafficCollectTargets(settings)
	if len(targets) != 2 {
		t.Fatalf("targets = %d, want 2（关闭采集与停用的下载器都应被排除）", len(targets))
	}
	byID := map[string]int{}
	for _, item := range targets {
		byID[item.ID] = item.TrafficCollectIntervalMinutes
	}
	if byID["dl-fast"] != 5 {
		t.Fatalf("dl-fast interval = %d, want 5", byID["dl-fast"])
	}
	if byID["dl-slow"] != autoRefreshMaxIntervalMinutes {
		t.Fatalf("dl-slow interval = %d, want %d（超上限应钳制）", byID["dl-slow"], autoRefreshMaxIntervalMinutes)
	}
}

// TestResolveTrafficCollectTargetsIgnoreGlobal 校验全局开关不再影响下载器：每台各自独立。
func TestResolveTrafficCollectTargetsIgnoreGlobal(t *testing.T) {
	settings := buildSettingsWithDownloaders(
		map[string]any{"traffic_collect_enabled": false},
		baseDownloader("dl-1"),
	)
	targets := resolveTrafficCollectTargets(settings)
	if len(targets) != 1 {
		t.Fatalf("targets = %d, want 1（全局关闭不影响下载器默认开启）", len(targets))
	}
	if targets[0].TrafficCollectIntervalMinutes != autoRefreshDefaultMinutes {
		t.Fatalf("interval = %d, want %d", targets[0].TrafficCollectIntervalMinutes, autoRefreshDefaultMinutes)
	}

	// 单台显式关闭后才应被排除。
	off := baseDownloader("dl-1")
	off["traffic_collect_enabled"] = false
	settings = buildSettingsWithDownloaders(map[string]any{}, off)
	if targets := resolveTrafficCollectTargets(settings); len(targets) != 0 {
		t.Fatalf("targets = %d, want 0（单台关闭应被排除）", len(targets))
	}
}

// TestRefreshScheduleStateDue 校验「上次执行时间 + 间隔」的到期判断。
func TestRefreshScheduleStateDue(t *testing.T) {
	state := newRefreshScheduleState()

	if _, ran := state.dueSince("dl-1"); ran {
		t.Fatal("从未执行过时应返回 ran=false")
	}

	first := time.Now().Add(-10 * time.Minute)
	state.markRun("dl-1", first)
	lastAt, ran := state.dueSince("dl-1")
	if !ran || !lastAt.Equal(first) {
		t.Fatalf("dueSince = (%v, %v), want (%v, true)", lastAt, ran, first)
	}
	// 间隔 5 分钟、已过 10 分钟 ⇒ 到期。
	if time.Since(lastAt) < 5*time.Minute {
		t.Fatal("10 分钟前执行过的下载器应视为到期")
	}

	state.markRun("dl-2", time.Now())
	recent, _ := state.dueSince("dl-2")
	if time.Since(recent) >= 5*time.Minute {
		t.Fatal("刚执行过的下载器不应视为到期")
	}
}
