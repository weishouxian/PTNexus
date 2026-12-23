package sites

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	publishmapping "github.com/pt-nexus/server/internal/service/publish/mapping"
	"github.com/pt-nexus/server/internal/service/publish/publisher"
)

// DiscFan（蝶粉，discfan.net）发种限制。
//
// 站点是定制版 NexusPHP：发种分类直接按电影产地拆分
// （401 电影-中国大陆 / 404 电影-中国香港 / 405 电影-中国台湾，另有泰国/日本/韩国/世界及非电影分类），
// 没有 medium_sel/codec_sel、没有地区下拉；品质只有 source_sel[4]（HDTV/Blu-ray/Web-DL/Remux…）。
//
// 用户要求本站只发布：地区为中国（含港澳台）+ 上映满 5 年的「电影」。
// 限制在入口用 *publisher.PreCheckError 确定性拒绝（不读种子、不发网络请求，上层按预检查跳过而不是失败重试）；
// 允许发布的资源由 AdjustFormFields 按地区覆盖 type，其余字段复用 PublishPublic + configs/discfan.yaml。
const (
	discfanCategoryChinaMainland = "401"
	discfanCategoryHongKong      = "404"
	discfanCategoryTaiwan        = "405"

	// discfanMinMovieAgeYears 是站点的片龄门槛：只接收上映满 5 年的电影。
	discfanMinMovieAgeYears = 5
)

var (
	// 港澳台与大陆的识别模式：顺序敏感（先具体后宽泛，避免「中国香港」被当成「中国」）。
	discfanRegionPatternHKTw   = regexp.MustCompile(`(?i)港澳台|港澳臺|港台`)
	discfanRegionPatternMacau  = regexp.MustCompile(`(?i)澳门|澳門|\bmacau\b|\bmacao\b`)
	discfanRegionPatternHK     = regexp.MustCompile(`(?i)香港|\bhong\s*kong\b|\bhongkong\b|\bhk\b|\bhkg\b`)
	discfanRegionPatternTaiwan = regexp.MustCompile(`(?i)台湾|台灣|臺灣|\btaiwan\b|\btw\b|\btwn\b`)
	discfanRegionPatternChina  = regexp.MustCompile(`(?i)中国大陆|中國大陸|大陆|大陸|内地|內地|中国|中國|\bchina\b|\bmainland\b|\bcn\b|\bchn\b`)

	// 简介正文（PTGen/PTNexus 清洗前后格式）里的地区/年份行；允许「产 地」「產 地」这类标签内夹空格。
	discfanIntroRegionPattern = regexp.MustCompile(`(?m)^[\s◎○]*(?:(?:产|產)\s*地|地\s*区|地\s*區|国\s*家|國\s*家|制\s*片\s*国\s*家(?:\s*/\s*地\s*区)?)\s*[:：]?\s*(.+)$`)
	discfanIntroYearPattern   = regexp.MustCompile(`(?m)^[\s◎○]*(?:年\s*代|年\s*份|上\s*映\s*日\s*期|首\s*映\s*日\s*期|上\s*映\s*年\s*份)\s*[:：]?\s*((?:19|20)\d{2})`)
	discfanYearFourDigits     = regexp.MustCompile(`\b((?:19|20)\d{2})\b`)
)

// discfanRegionInfo 描述识别出的中国地区及对应站点电影分类。
type discfanRegionInfo struct {
	Key      string // china / hongkong / taiwan / macau / hongkong_taiwan
	Label    string // 面向日志的中文地区名
	Category string // 站点 type 分类 ID
}

// discfanPublisher 提供 DiscFan 在公共发布流程上的差异步骤。
type discfanPublisher struct {
	publicSiteDefaults
}

// PublishDiscFan 执行 DiscFan（蝶粉）发种流程。
// 参数/返回：input 提供站点信息、发布数据与通用字段；返回公共发布器结果。
// 失败场景：非电影 / 非中国地区 / 未满 5 年或年份无法判定时返回 *publisher.PreCheckError；
// 其余字段与上传失败由公共发布器返回 error。
// 副作用：校验通过后读取本地种子文件并向 discfan.net 发起 multipart 上传请求。
func PublishDiscFan(input publisher.PublishInput) (publisher.PublishResult, error) {
	if reason := resolveDiscFanRestriction(input); reason != "" {
		return publisher.PublishResult{AttemptDetailLog: "发布前校验失败: " + reason}, publisher.NewPreCheckError(reason)
	}
	return publishWithPublicSite(input, discfanPublisher{})
}

func (discfanPublisher) AttemptPrefix(input publisher.PublishInput) string {
	return "检测到 DiscFan（蝶粉）站点：仅发布中国地区（含港澳台）且上映满 5 年的电影，分类按地区落 401/404/405"
}

// AdjustFormFields 按识别出的地区覆盖分类字段，并清掉公共发布器写入但本站不存在的字段。
func (discfanPublisher) AdjustFormFields(input publisher.PublishInput, formFields map[string]string) {
	if formFields == nil {
		return
	}
	region, ok := resolveDiscFanRegion(input.UploadData)
	if ok && strings.TrimSpace(region.Category) != "" {
		field := "type"
		if siteCfg, err := publishmapping.LoadSitePublishConfig(strings.TrimSpace(input.SiteCode)); err == nil && siteCfg != nil {
			if resolved := strings.TrimSpace(siteCfg.FormFields["category"]); resolved != "" {
				field = resolved
			}
		}
		formFields[field] = region.Category
	}
	// 站点只有 url(IMDb) 与 pt_gen(豆瓣)，没有 dburl；公共发布器默认兜底会写 dburl，这里清掉。
	delete(formFields, "dburl")
}

// resolveDiscFanRestriction 判定当前发布数据是否触发 DiscFan 的站点级限制（仅电影 / 地区中国含港澳台 / 上映满 5 年）。
// 参数/返回：input 为统一发布输入；命中限制时返回面向用户的拒绝原因，允许时返回空串。
// 失败场景：无（仅做内存字段判断）。
// 副作用：无。
func resolveDiscFanRestriction(input publisher.PublishInput) string {
	uploadData := input.UploadData

	typeKey := discfanStandardizedType(uploadData)
	if !discfanIsMovieType(typeKey) {
		actual := strings.TrimSpace(typeKey)
		if actual == "" {
			actual = "（未识别）"
		}
		return fmt.Sprintf("DiscFan 只允许发布电影资源：当前类型为 %s，已跳过发布", actual)
	}

	if _, ok := resolveDiscFanRegion(uploadData); !ok {
		hint := discfanRawRegionHint(uploadData)
		if hint == "" {
			hint = "（未识别）"
		}
		return fmt.Sprintf("DiscFan 只允许发布地区为中国（含港澳台）的电影：当前地区为 %s，已跳过发布", hint)
	}

	year, yearSource, ok := resolveDiscFanYear(input)
	if !ok {
		return "DiscFan 只允许发布上映满 5 年的电影：无法判定该资源的年份，已跳过发布"
	}
	currentYear := time.Now().Year()
	latestAllowed := currentYear - discfanMinMovieAgeYears
	if year > latestAllowed {
		return fmt.Sprintf("DiscFan 只允许发布上映满 5 年的电影：当前年份 %d，要求年份 ≤ %d，该资源年份 %d（%s），已跳过发布",
			currentYear, latestAllowed, year, yearSource)
	}
	return ""
}

// discfanStandardizedType 取标准化类型（standardized_params.type，缺失时回退 uploadData.type）。
func discfanStandardizedType(uploadData map[string]any) string {
	if standardized, ok := uploadData["standardized_params"].(map[string]any); ok && standardized != nil {
		if value := strings.TrimSpace(toStringAny(standardized["type"], "")); value != "" {
			return value
		}
	}
	return strings.TrimSpace(toStringAny(uploadData["type"], ""))
}

// discfanIsMovieType 判断标准化类型是否属于电影。
func discfanIsMovieType(typeKey string) bool {
	switch strings.ToLower(strings.TrimSpace(typeKey)) {
	case "category.movie", "category.movies", "category.movie_3d", "category.movie3d", "movie", "movies", "电影":
		return true
	default:
		return false
	}
}

// resolveDiscFanRegion 解析资源产地并映射为站点电影分类。
// 参数/返回：uploadData 为发布数据；命中中国地区（大陆/香港/台湾/澳门，及港台合并）时返回地区信息，否则返回 false。
// 判定顺序：标准化 source.* → 资源库 country → 源站参数字段 → 简介正文「产地/地区/国家」行。
// 失败场景：所有来源都识别不出中国地区时返回 false。
// 副作用：无。
func resolveDiscFanRegion(uploadData map[string]any) (discfanRegionInfo, bool) {
	if info, ok := discfanRegionFromStandardizedSource(uploadData); ok {
		return info, true
	}
	for _, text := range discfanRegionTextCandidates(uploadData) {
		if info, ok := discfanRegionInfoFromText(text); ok {
			return info, true
		}
	}
	return discfanRegionInfo{}, false
}

// discfanRegionFromStandardizedSource 从 standardized_params.source（如 source.china）解析地区。
// 说明：source.hongkong_taiwan 是港台合并值，站点需二选一，这里默认取香港分类。
func discfanRegionFromStandardizedSource(uploadData map[string]any) (discfanRegionInfo, bool) {
	standardized, ok := uploadData["standardized_params"].(map[string]any)
	if !ok || standardized == nil {
		return discfanRegionInfo{}, false
	}
	raw := strings.ToLower(strings.TrimSpace(toStringAny(standardized["source"], "")))
	raw = strings.TrimPrefix(raw, "source.")
	switch raw {
	case "china":
		return discfanRegionInfoForKey("china")
	case "hongkong":
		return discfanRegionInfoForKey("hongkong")
	case "taiwan":
		return discfanRegionInfoForKey("taiwan")
	case "macau", "macao":
		return discfanRegionInfoForKey("macau")
	case "hongkong_taiwan":
		return discfanRegionInfoForKey("hongkong_taiwan")
	default:
		return discfanRegionInfo{}, false
	}
}

// discfanRegionTextCandidates 汇总所有可读的产地文本来源（资源库 country / 源站参数 / 简介正文地区行）。
func discfanRegionTextCandidates(uploadData map[string]any) []string {
	candidates := make([]string, 0, 4)
	if resourceInfo, ok := uploadData["resource_info"].(map[string]any); ok && resourceInfo != nil {
		candidates = append(candidates, discfanJoinAnyText(resourceInfo["country"]))
	}
	if sourceParams, ok := uploadData["source_params"].(map[string]any); ok && sourceParams != nil {
		for _, key := range []string{"产地", "產地", "地区", "地區", "国家", "國家", "制片国家", "製片國家", "制片国家/地区", "Country", "country"} {
			candidates = append(candidates, discfanJoinAnyText(sourceParams[key]))
		}
	}
	if body := strings.TrimSpace(toStringAny(resolveUploadSection(uploadData, "body"), "")); body != "" {
		normalized := discfanNormalizeIntroText(body)
		for _, match := range discfanIntroRegionPattern.FindAllStringSubmatch(normalized, -1) {
			if len(match) >= 2 {
				candidates = append(candidates, strings.TrimSpace(match[1]))
			}
		}
	}
	return candidates
}

// discfanRawRegionHint 返回用于拒绝日志的地区提示（标准化 source 或首个可读产地文本）。
func discfanRawRegionHint(uploadData map[string]any) string {
	if standardized, ok := uploadData["standardized_params"].(map[string]any); ok && standardized != nil {
		if source := strings.TrimSpace(toStringAny(standardized["source"], "")); source != "" {
			return source
		}
	}
	for _, text := range discfanRegionTextCandidates(uploadData) {
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// discfanJoinAnyText 把字符串或字符串数组拼成一段文本。
func discfanJoinAnyText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case []string:
		return strings.TrimSpace(strings.Join(typed, " / "))
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if part := strings.TrimSpace(toStringAny(item, "")); part != "" {
				parts = append(parts, part)
			}
		}
		return strings.TrimSpace(strings.Join(parts, " / "))
	default:
		return strings.TrimSpace(toStringAny(value, ""))
	}
}

// discfanNormalizeIntroText 归一化简介文本：全角空格转普通空格并压缩连续空白，便于按行匹配。
func discfanNormalizeIntroText(text string) string {
	replaced := strings.ReplaceAll(text, "\u3000", " ")
	replaced = strings.ReplaceAll(replaced, "\r\n", "\n")
	replaced = strings.ReplaceAll(replaced, "\r", "\n")
	lines := strings.Split(replaced, "\n")
	for idx, line := range lines {
		lines[idx] = strings.Join(strings.Fields(line), " ")
	}
	return strings.Join(lines, "\n")
}

// discfanRegionInfoFromText 从任意产地文本识别中国地区。
// 说明：按澳门 → 港澳台/港台 → 香港 → 台湾 → 中国大陆 的顺序匹配，避免「中国香港」被「中国」抢先命中。
func discfanRegionInfoFromText(text string) (discfanRegionInfo, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return discfanRegionInfo{}, false
	}
	switch {
	case discfanRegionPatternMacau.MatchString(trimmed):
		return discfanRegionInfoForKey("macau")
	case discfanRegionPatternHKTw.MatchString(trimmed):
		return discfanRegionInfoForKey("hongkong_taiwan")
	case discfanRegionPatternHK.MatchString(trimmed):
		return discfanRegionInfoForKey("hongkong")
	case discfanRegionPatternTaiwan.MatchString(trimmed):
		return discfanRegionInfoForKey("taiwan")
	case discfanRegionPatternChina.MatchString(trimmed):
		return discfanRegionInfoForKey("china")
	default:
		return discfanRegionInfo{}, false
	}
}

// discfanRegionInfoForKey 把地区 key 映射到站点电影分类与中文标签。
func discfanRegionInfoForKey(key string) (discfanRegionInfo, bool) {
	switch key {
	case "china":
		return discfanRegionInfo{Key: "china", Label: "中国大陆", Category: discfanCategoryChinaMainland}, true
	case "hongkong":
		return discfanRegionInfo{Key: "hongkong", Label: "中国香港", Category: discfanCategoryHongKong}, true
	case "taiwan":
		return discfanRegionInfo{Key: "taiwan", Label: "中国台湾", Category: discfanCategoryTaiwan}, true
	case "macau":
		// 站点没有「中国澳门」分类，按中国地区归入中国大陆分类。
		return discfanRegionInfo{Key: "macau", Label: "中国澳门（站点无独立分类，归入中国大陆）", Category: discfanCategoryChinaMainland}, true
	case "hongkong_taiwan":
		// 站点没有港台合并分类；港台合并值默认落中国香港分类。
		return discfanRegionInfo{Key: "hongkong_taiwan", Label: "中国香港/中国台湾（合并值，取中国香港分类）", Category: discfanCategoryHongKong}, true
	default:
		return discfanRegionInfo{}, false
	}
}

// resolveDiscFanYear 解析资源上映年份。
// 参数/返回：input 为发布输入；返回年份数字、来源说明、是否解析成功。
// 取值顺序：标题组件「年份」→ resource_info.year → 源站参数年份/年代字段 → uploadData.year → 简介正文年代/上映日期行 → 标题中的 4 位年份兜底。
// 失败场景：所有来源都取不到合法 4 位年份时返回 0, "", false。
// 副作用：无。
func resolveDiscFanYear(input publisher.PublishInput) (int, string, bool) {
	uploadData := input.UploadData

	if components := parseTitleComponentsLocal(uploadData["title_components"]); len(components) > 0 {
		if year, ok := discfanParseYearDigits(findTitleComponentValue(components, "年份")); ok {
			return year, "标题组件年份", true
		}
	}
	if resourceInfo, ok := uploadData["resource_info"].(map[string]any); ok && resourceInfo != nil {
		if year, ok := discfanParseYearDigits(discfanJoinAnyText(resourceInfo["year"])); ok {
			return year, "resource_info.year", true
		}
	}
	if sourceParams, ok := uploadData["source_params"].(map[string]any); ok && sourceParams != nil {
		for _, key := range []string{"年份", "年代", "上映年份", "发行年份", "上映日期", "首映日期", "Year", "year"} {
			if year, ok := discfanExtractYearFromText(discfanJoinAnyText(sourceParams[key])); ok {
				return year, "source_params." + key, true
			}
		}
	}
	if year, ok := discfanParseYearDigits(discfanJoinAnyText(uploadData["year"])); ok {
		return year, "uploadData.year", true
	}
	if body := strings.TrimSpace(toStringAny(resolveUploadSection(uploadData, "body"), "")); body != "" {
		normalized := discfanNormalizeIntroText(body)
		if match := discfanIntroYearPattern.FindStringSubmatch(normalized); len(match) >= 2 {
			if year, ok := discfanParseYearDigits(match[1]); ok {
				return year, "简介年代行", true
			}
		}
	}
	if year, ok := discfanExtractYearFromText(input.Title); ok {
		return year, "标题解析", true
	}
	return 0, "", false
}

// discfanExtractYearFromText 从任意文本提取首个 1900-2099 的 4 位年份。
func discfanExtractYearFromText(text string) (int, bool) {
	match := discfanYearFourDigits.FindStringSubmatch(strings.TrimSpace(text))
	if len(match) < 2 {
		return 0, false
	}
	return discfanParseYearDigits(match[1])
}

// discfanParseYearDigits 校验并转换 4 位年份文本。
func discfanParseYearDigits(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) != 4 {
		return 0, false
	}
	year, err := strconv.Atoi(trimmed)
	if err != nil || year < 1900 || year > 2099 {
		return 0, false
	}
	return year, true
}
