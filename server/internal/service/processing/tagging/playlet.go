package tagging

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
)

// 短剧判定（2026-12 口径调整）：
//  1. 短剧不再作为独立类型存在，一律按「电视剧（category.tv_series）+ tag.短剧」表达；
//  2. 命中短剧的依据有三种：源站类型写着短剧、源站标签带短剧、电视剧单集不足 5 分钟；
//  3. 目标站自带短剧分类时，由标签决定是否落到该分类（见 publish/mapping 的
//     resolvePublishCategoryType），类型字段本身不再携带短剧语义。
const (
	// PlayletTag 为短剧的标准标签名（不含 tag. 前缀）。
	PlayletTag = "短剧"
	// playletMaxEpisodeSeconds 为「一集不足 5 分钟」的阈值（严格小于 300 秒）。
	playletMaxEpisodeSeconds = 5 * 60
)

var (
	// reMediaInfoDurationLine 匹配 MediaInfo 的 `Duration : 1 h 23 min` / `Duration : 00:45:12.345`。
	// 取第一处命中：MediaInfo 的 General 段在最前面，即整段视频的时长。
	reMediaInfoDurationLine = regexp.MustCompile(`(?im)^\s*Duration\s*[:：]\s*(.+?)\s*$`)
	// reBDInfoLengthLine 匹配 BDInfo 的 `Length: 0:45:12.345`（DISC INFO / PLAYLIST 段）。
	reBDInfoLengthLine = regexp.MustCompile(`(?im)^\s*Length\s*[:：]\s*(.+?)\s*$`)
	// reClockDuration 匹配 `HH:MM:SS(.mmm)` 与 `MM:SS`。
	reClockDuration = regexp.MustCompile(`^(\d{1,3}):(\d{1,2})(?::(\d{1,2}))?(?:[.,]\d+)?$`)
	// reUnitDuration 匹配 `1 h 23 min`、`45 min 12 s` 这类带单位的写法。
	reUnitDuration = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(hours?|hrs?|h|minutes?|mins?|min|seconds?|secs?|sec|s)\b`)
)

// IsPlayletCategoryValue 判断类型值或标签文本是否表示「短剧」。
// 参数/返回：value 可为标准类型键（category.playlet / category.micro_drama）、源站类型原文
// （「短剧」「Playlet（短剧）」）或标签文本；命中返回 true。
// 失败场景：空串返回 false。
// 副作用：无。
func IsPlayletCategoryValue(value string) bool {
	// 判定正则统一收在 extract 包（IsPlayletTypeText），避免抓取链路与标签链路各写一份。
	return parser.IsPlayletTypeText(value)
}

// NormalizePlayletCategoryValue 把短剧类型统一归入电视剧（category.tv_series）。
// 参数/返回：value 为标准化类型值；短剧类返回 category.tv_series，其余原样返回。
// 失败场景：空串返回空串。
// 副作用：无。
func NormalizePlayletCategoryValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if IsPlayletCategoryValue(trimmed) {
		return "category.tv_series"
	}
	return trimmed
}

// HasPlayletTag 判断标签集合里是否含短剧标签（带/不带 tag. 前缀、大小写与写法差异都兼容）。
// 参数/返回：tags 为标签列表；命中「短剧 / 微短剧 / ShortDrama / Playlet」等写法返回 true。
// 失败场景：标签为空返回 false。
// 副作用：无。
func HasPlayletTag(tags []string) bool {
	for _, tag := range tags {
		bare := strings.TrimSpace(tag)
		if len(bare) >= 4 && strings.EqualFold(bare[:4], "tag.") {
			bare = strings.TrimSpace(bare[4:])
		}
		if bare == "" {
			continue
		}
		if IsPlayletCategoryValue(bare) {
			return true
		}
	}
	return false
}

// DetectPlayletRawTag 判断当前种子是否应打「短剧」标签，并返回判定依据。
// 规则（命中任一即可）：
//  1. 类型是短剧（含 category.playlet / category.micro_drama / 源站原文「短剧」）；
//  2. 类型是电视剧，且媒体文本里的单集时长不足 5 分钟。
//
// 参数/返回：typeValue 为标准化类型（或源站类型原文）；mediaText 为 MediaInfo/BDInfo 原文；
// isBDInfo 决定时长解析路径；命中返回 true 与依据说明。
// 失败场景：类型非短剧且不是电视剧、媒体文本缺失、时长解析不出来或不小于 5 分钟时返回 false。
// 副作用：无。
func DetectPlayletRawTag(typeValue string, mediaText string, isBDInfo bool) (bool, string) {
	if IsPlayletCategoryValue(typeValue) {
		return true, "类型为短剧（" + strings.TrimSpace(typeValue) + "）"
	}
	if !isTVSeriesTypeValue(typeValue) {
		return false, ""
	}
	duration := ExtractMediaDurationSeconds(mediaText, isBDInfo)
	if duration <= 0 || duration >= playletMaxEpisodeSeconds {
		return false, ""
	}
	return true, fmt.Sprintf("电视剧单集时长 %.0f 秒，不足 %d 秒", duration, playletMaxEpisodeSeconds)
}

// ApplyPlayletTag 命中短剧特征时给原始标签追加「短剧」（裸标签，交由 MapTagsToStandard 映射）。
// 参数/返回：rawTags 为候选原始标签；typeValue 为标准类型；mediaText/isBDInfo 为媒体文本；
// 返回追加后的标签列表（已含短剧标签时原样返回）。
// 失败场景：无短剧特征时原样返回。
// 副作用：命中时记录信息日志，便于追踪标签来源。
func ApplyPlayletTag(rawTags []string, typeValue string, mediaText string, isBDInfo bool) []string {
	if HasPlayletTag(rawTags) {
		return rawTags
	}
	matched, reason := DetectPlayletRawTag(typeValue, mediaText, isBDInfo)
	if !matched {
		return rawTags
	}
	logx.Infof(tagCompletionLogModule, "补短剧标签 依据=%s", reason)
	return append(rawTags, PlayletTag)
}

// ExtractMediaDurationSeconds 从 MediaInfo/BDInfo 文本解析视频时长（秒）。
// 参数/返回：mediaText 为媒体文本；isBDInfo 为 true 时优先取 BDInfo 的 `Length:` 行，
// 否则取 MediaInfo 的 `Duration:` 行；解析失败返回 0。
// 说明：多集种子的 MediaInfo 是「单集文件」的（PickMediaTarget 取第一集），
// 因此这里的时长本身就是单集时长，不需要再除以集数。
// 失败场景：文本为空、无对应字段、字段值不是可识别的时长格式时返回 0。
// 副作用：无。
func ExtractMediaDurationSeconds(mediaText string, isBDInfo bool) float64 {
	text := parser.SanitizeMediaTextForAnalysis(mediaText)
	if strings.TrimSpace(text) == "" {
		return 0
	}

	candidates := []string{}
	if isBDInfo {
		candidates = append(candidates, findFirstMatch(reBDInfoLengthLine, text))
	}
	candidates = append(candidates, findFirstMatch(reMediaInfoDurationLine, text))
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if seconds := parseDurationText(candidate); seconds > 0 {
			return seconds
		}
	}
	return 0
}

// findFirstMatch 返回正则在文本中第一处匹配的分组 1（无分组时返回整段匹配）。
// 参数/返回：re 为待匹配正则；text 为待检索文本；返回去空白后的匹配值，未命中返回空串。
// 失败场景：正则无分组或未命中时返回空串。
// 副作用：无。
func findFirstMatch(re *regexp.Regexp, text string) string {
	match := re.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// parseDurationText 把 `1 h 23 min`、`00:45:12.345`、`45 min 12 s` 等写法解析为秒。
// 参数/返回：raw 为时长文本；返回秒数，无法识别时返回 0。
// 失败场景：空串或格式不认识返回 0。
// 副作用：无。
func parseDurationText(raw string) float64 {
	value := strings.TrimSpace(strings.ReplaceAll(raw, "\u00a0", " "))
	if value == "" {
		return 0
	}

	if match := reClockDuration.FindStringSubmatch(value); len(match) >= 3 {
		first, err1 := strconv.Atoi(match[1])
		second, err2 := strconv.Atoi(match[2])
		if err1 != nil || err2 != nil {
			return 0
		}
		if match[3] == "" {
			// MM:SS
			return float64(first*60 + second)
		}
		third, err3 := strconv.Atoi(match[3])
		if err3 != nil {
			return 0
		}
		return float64(first*3600 + second*60 + third)
	}

	matches := reUnitDuration.FindAllStringSubmatch(value, -1)
	if len(matches) == 0 {
		return 0
	}
	total := 0.0
	for _, match := range matches {
		number, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", "."), 64)
		if err != nil {
			continue
		}
		unit := strings.ToLower(strings.TrimSpace(match[2]))
		switch {
		case strings.HasPrefix(unit, "h"):
			total += number * 3600
		case strings.HasPrefix(unit, "min"):
			total += number * 60
		default:
			total += number
		}
	}
	return total
}

// isTVSeriesTypeValue 判断标准化类型是否属于电视剧（短剧自动判定的前置条件）。
// 参数/返回：value 为标准化类型键；命中电视剧返回 true。
// 失败场景：空串或其它类型返回 false（电影/综艺/纪录片等不做单集时长判定）。
// 副作用：无。
func isTVSeriesTypeValue(value string) bool {
	// 只认电视剧：动画（泡面番）、综艺、体育等短时长资源不按短剧处理。
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "category.tv_series", "category.tv", "category.tv_pack",
		"电视剧", "剧集", "连续剧":
		return true
	default:
		return false
	}
}
