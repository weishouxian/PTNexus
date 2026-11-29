package stats

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// rawRetentionStart 返回原始采样表（traffic_stats）仍保留数据的起点：3 天前的 0 点。
// 与 repository.AggregateHourlyTraffic 的删除下限（safeCutoff）保持同一口径，
// 图表做「小时表 + 原始表」拼接时必须以它为界，否则会漏掉
// 「3 天前 0 点 ~ 72 小时前」这段：小时表还没聚合、原始表又不在查询窗口里。
func rawRetentionStart(now time.Time) time.Time {
	day := now.AddDate(0, 0, -3)
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, now.Location())
}

func (s *Service) enabledDownloaders() []map[string]any {
	cfg := s.cfg.Get()
	downloaders := toSlice(cfg["downloaders"])
	result := make([]map[string]any, 0, len(downloaders))
	for _, raw := range downloaders {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if !toBool(item["enabled"], true) {
			continue
		}
		result = append(result, map[string]any{
			"id":   toString(item["id"], ""),
			"name": toString(item["name"], ""),
		})
	}
	return result
}

func toSlice(value any) []any {
	if value == nil {
		return []any{}
	}
	if typed, ok := value.([]any); ok {
		return typed
	}
	return []any{}
}

func toString(value any, fallback string) string {
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return fallback
		}
		return typed
	case nil:
		return fallback
	default:
		text := strings.TrimSpace(fmt.Sprintf("%v", value))
		if text == "" {
			return fallback
		}
		return text
	}
}

func toBool(value any, fallback bool) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		if lower == "true" || lower == "1" || lower == "yes" {
			return true
		}
		if lower == "false" || lower == "0" || lower == "no" {
			return false
		}
		return fallback
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		return fallback
	}
}

func toInt(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return fallback
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return fallback
		}
		return parsed
	default:
		return fallback
	}
}
