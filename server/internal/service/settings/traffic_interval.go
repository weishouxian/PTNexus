package settings

import "strings"

const (
	// TrafficCollectMinIntervalMinutes / TrafficCollectMaxIntervalMinutes 与
	// torrentdata 定时同步、stats 采集状态保持同一钳制区间。
	TrafficCollectMinIntervalMinutes     = 5
	TrafficCollectMaxIntervalMinutes     = 1440
	TrafficCollectDefaultIntervalMinutes = 30
)

// TrafficCollectIntervalMinutes 返回「报表展示 → 流量采集」的拉取间隔（分钟）。
// 采集开关与频率已下沉到每台下载器，这里取「所有启用且开启采集的下载器中最小间隔」，
// 用于首页下载器连接探测的缓存时长，保证「页面多久刷新一次数据」与「多久真的去访问下载器」同节奏。
// 参数/返回：无入参；返回已钳制到 5~1440 分钟的整数。
// 失败场景：没有可用下载器或配置非法时回落默认 30 分钟。
// 副作用：无，只读内存配置。
func (s *SettingsService) TrafficCollectIntervalMinutes() int {
	if s == nil || s.cfg == nil {
		return TrafficCollectDefaultIntervalMinutes
	}
	config := s.cfg.Get()

	minMinutes := 0
	for _, raw := range toSlice(config["downloaders"]) {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(toString(item["id"], "")) == "" || !toBool(item["enabled"], true) {
			continue
		}
		// 下载器未单独配置时默认开启（与 downloaderclient.FromConfig 口径一致）。
		if !toBool(item["traffic_collect_enabled"], true) {
			continue
		}
		minutes := clampCollectMinutes(toIntWithDefault(item["traffic_collect_interval_minutes"], TrafficCollectDefaultIntervalMinutes))
		if minMinutes == 0 || minutes < minMinutes {
			minMinutes = minutes
		}
	}
	if minMinutes == 0 {
		return TrafficCollectDefaultIntervalMinutes
	}
	return minMinutes
}

// clampCollectMinutes 把间隔收敛到合法区间。
func clampCollectMinutes(minutes int) int {
	if minutes < TrafficCollectMinIntervalMinutes {
		return TrafficCollectMinIntervalMinutes
	}
	if minutes > TrafficCollectMaxIntervalMinutes {
		return TrafficCollectMaxIntervalMinutes
	}
	return minutes
}
