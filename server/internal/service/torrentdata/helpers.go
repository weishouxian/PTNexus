package torrentdata

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// torrentTimeLayout 是「添加时间」等时间列对外的统一格式（与页面其它时间一致）。
const torrentTimeLayout = "2006-01-02 15:04:05"

// torrentLocation 返回展示用的时区：容器内 /etc/localtime 常是 UTC，
// 不显式指定会把北京时间的 10:00 显示成 02:00。
func torrentLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// torrentTimeValue 把库里的时间字符串解析成 unix 秒，解析失败返回 0。
// 参数/返回：raw 为数据库读出的时间；返回秒级时间戳。
// 失败场景：空串或无法识别的格式返回 0。
// 副作用：无。
//
// 为什么不能直接比字符串：MySQL 在 parseTime=True 下 DATETIME 读出来是
// RFC3339（"2026-11-29T10:00:00+08:00"），SQLite 是空格格式（"2026-11-29 10:00:00"），
// 两种格式混在一起按字典序比较会把同一天的时间排乱（'T' > ' '）。
func torrentTimeValue(raw string) int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, trimmed, torrentLocation()); err == nil {
			return parsed.Unix()
		}
	}
	return 0
}

// normalizeTorrentTime 把库里的时间统一成 "2006-01-02 15:04:05"，解析不了时原样返回。
// 参数/返回：raw 为数据库读出的时间；返回格式化后的时间串。
// 失败场景：无（解析失败原样返回，交给前端显示）。
// 副作用：无。
func normalizeTorrentTime(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	value := torrentTimeValue(trimmed)
	if value == 0 {
		return trimmed
	}
	return time.Unix(value, 0).In(torrentLocation()).Format(torrentTimeLayout)
}

func collectUniqueStrings(records []repository.TorrentRecord, selector func(repository.TorrentRecord) string) []string {
	set := map[string]struct{}{}
	for _, row := range records {
		value := strings.TrimSpace(selector(row))
		if value == "" {
			continue
		}
		set[value] = struct{}{}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func filterData(items []map[string]any, predicate func(map[string]any) bool) []map[string]any {
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if predicate(item) {
			result = append(result, item)
		}
	}
	return result
}

func toStringSet(values []string) map[string]struct{} {
	result := map[string]struct{}{}
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		result[trimmed] = struct{}{}
	}
	return result
}

func stringValue(value any, fallback string) string {
	switch typed := value.(type) {
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%f", typed)
	default:
		return fallback
	}
}

func intValue(value any, fallback int) int {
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
		var parsed int
		if _, err := fmt.Sscanf(trimmed, "%d", &parsed); err == nil {
			return parsed
		}
		return fallback
	default:
		return fallback
	}
}

func int64Value(value any, fallback int64) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return fallback
		}
		var parsed int64
		if _, err := fmt.Sscanf(trimmed, "%d", &parsed); err == nil {
			return parsed
		}
		return fallback
	default:
		return fallback
	}
}

func numberValue(value any) float64 {
	switch typed := value.(type) {
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case float64:
		return typed
	case float32:
		return float64(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0
		}
		var parsed float64
		if _, err := fmt.Sscanf(trimmed, "%f", &parsed); err == nil {
			return parsed
		}
		return 0
	default:
		return 0
	}
}

func toStringSlice(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		result := make([]string, 0, len(typed))
		for _, item := range typed {
			parsed := stringValue(item, "")
			if parsed != "" {
				result = append(result, parsed)
			}
		}
		return result
	default:
		return []string{}
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// customNameLess matches Python utils.formatters.custom_sort_compare():
// letters (a-z) sort before digits (0-9), and both sort before other symbols.
func customNameLess(left, right string) bool {
	na := []rune(strings.ToLower(left))
	nb := []rune(strings.ToLower(right))
	minLen := len(na)
	if len(nb) < minLen {
		minLen = len(nb)
	}
	for i := 0; i < minLen; i++ {
		ta := charType(na[i])
		tb := charType(nb[i])
		if ta != tb {
			return ta < tb
		}
		if na[i] != nb[i] {
			return na[i] < nb[i]
		}
	}
	return len(na) < len(nb)
}

func charType(c rune) int {
	if c >= 'a' && c <= 'z' {
		return 1
	}
	if c >= '0' && c <= '9' {
		return 2
	}
	return 3
}
