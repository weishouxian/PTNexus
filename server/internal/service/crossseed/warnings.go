package crossseed

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/pt-nexus/server/internal/service/reversemapping"
)

// Warning 表示「发布前提醒」的一条告警。
// 与前端 utils/crossSeedWarnings.ts 的 CrossSeedWarning 结构、口径保持一致（key 用于前后端对齐）。
type Warning struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Message string `json:"message"`
}

// WarningTitleComponent 是标题组件（key/value）的告警计算输入形态。
type WarningTitleComponent struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// WarningInput 是计算发布前提醒所需的最小字段集。
type WarningInput struct {
	OriginalTitle   string
	DoubanLink      string
	Poster          string
	Screenshots     string
	IntroBody       string
	Mediainfo       string
	TitleComponents []WarningTitleComponent
	Type            string
	Medium          string
	VideoCodec      string
	AudioCodec      string
	Resolution      string
	Source          string
	Tags            []string
}

const minWarningScreenshotCount = 3

// BuildWarningsFromSeedRecord 从 seed_parameters 记录（map/json）计算发布前提醒。
// 参数：record 需包含 title/douban_link/poster/screenshots/body/type/medium/video_codec/audio_codec/
// resolution/source/tags/title_components；缺省字段按空值处理。
// 返回：告警列表（永不为 nil，无告警返回空切片）。
func BuildWarningsFromSeedRecord(record map[string]any) []Warning {
	if record == nil {
		return []Warning{}
	}
	return BuildWarnings(WarningInput{
		OriginalTitle:   warningString(record["title"]),
		DoubanLink:      warningString(record["douban_link"]),
		Poster:          warningString(record["poster"]),
		Screenshots:     warningString(record["screenshots"]),
		IntroBody:       warningString(record["body"]),
		Mediainfo:       warningString(record["mediainfo"]),
		TitleComponents: parseWarningTitleComponents(record["title_components"]),
		Type:            warningString(record["type"]),
		Medium:          warningString(record["medium"]),
		VideoCodec:      warningString(record["video_codec"]),
		AudioCodec:      warningString(record["audio_codec"]),
		Resolution:      warningString(record["resolution"]),
		Source:          warningString(record["source"]),
		Tags:            parseWarningTags(record["tags"]),
	})
}

// EncodeWarnings 将告警列表序列化为入库 JSON；无告警返回空串（不占空间、列表按无警告处理）。
func EncodeWarnings(warnings []Warning) string {
	if len(warnings) == 0 {
		return ""
	}
	encoded, err := json.Marshal(warnings)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// ParseWarningsJSON 解析入库的 warnings_json；空串/非法 JSON 返回空切片。
func ParseWarningsJSON(raw string) []Warning {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return []Warning{}
	}
	result := []Warning{}
	if err := json.Unmarshal([]byte(trimmed), &result); err != nil {
		return []Warning{}
	}
	if result == nil {
		return []Warning{}
	}
	return result
}

// BuildWarnings 计算一条资源的发布前提醒（只提示不拦截），口径与前端 buildCrossSeedWarnings 一致：
//  1. 季集有值但类型是电影；
//  2. 原始/待解析标题含中文字符；
//  3. 类型是剧集但缺完结标记（带「分集」标签不提醒）；
//  4. 标题组件与标准参数中的 视频编码/音频编码/分辨率/媒介 不一致；
//  5. 来源、年份为空；
//  6. 豆瓣链接为空；
//  7. 海报里没有任何图片地址；
//  8. 视频截图不足 3 张；
//  9. 简介正文不是标准资料块（◎片名 / ◎产地 / ◎简介）；
//  10. MediaInfo / BDInfo 为空或格式不对（与发布门禁共用 mediaTextValidation 判定）；
//  11. 分辨率里的 p/i 写成大写（1080P、2160P 等）。
func BuildWarnings(input WarningInput) []Warning {
	warnings := make([]Warning, 0)
	components := input.TitleComponents
	componentValue := func(key string) string {
		for _, item := range components {
			if item.Key == key {
				return strings.TrimSpace(item.Value)
			}
		}
		return ""
	}
	display := func(category, value string) string {
		if label := warningDisplayLabel(category, value); label != "" {
			return label
		}
		return value
	}

	typeValue := strings.TrimSpace(input.Type)
	typeName := ""
	if typeValue != "" {
		typeName = display("type", typeValue)
	}
	seasonEpisode := componentValue("季集")
	year := componentValue("年份")
	completion := componentValue("剧集状态")

	// 1. 季集有值但类型是电影
	if seasonEpisode != "" && typeValue == "category.movie" {
		warnings = append(warnings, Warning{
			Key:     "season-episode-with-movie",
			Label:   "季集与类型冲突",
			Message: fmt.Sprintf("标题里有季集「%s」，但类型选的是「%s」。电影不带季集，请确认类型是否选错。", seasonEpisode, typeName),
		})
	}

	// 2. 原始/待解析标题含中文字符
	titleChinese := warningChineseChars(input.OriginalTitle)
	if len(titleChinese) > 0 {
		limit := len(titleChinese)
		if limit > 8 {
			limit = 8
		}
		shown := strings.Join(titleChinese[:limit], " ")
		suffix := ""
		if len(titleChinese) > 8 {
			suffix = " …"
		}
		warnings = append(warnings, Warning{
			Key:     "original-title-chinese",
			Label:   "原始标题含中文",
			Message: fmt.Sprintf("原始/待解析标题含中文字符「%s%s」，解析出的发布标题可能带中文，请核对后再发。", shown, suffix),
		})
	}

	// 3. 电视剧缺完结标记（标签 tag.完结 或标题里的 Complete 都算）；带「分集」标签跳过
	if typeValue == "category.tv_series" &&
		!warningIsCompletedStatus(completion) &&
		!warningHasCompletionTag(input.Tags) &&
		!warningHasEpisodeTag(input.Tags) {
		warnings = append(warnings, Warning{
			Key:     "tv-series-not-completed",
			Label:   "缺少完结标记",
			Message: fmt.Sprintf("类型是「%s」，但标签里没有「完结」、标题里也没有 Complete。若该剧已完结请补上完结标签，连载中请确认副标题说明是否足够。", typeName),
		})
	}

	// 4. 标题组件（上方）与标准参数（下方）不一致
	videoTitle := componentValue("视频编码")
	if videoTitle != "" && input.VideoCodec != "" &&
		canonicalWarningVideoCodec(videoTitle) != canonicalWarningVideoCodec(input.VideoCodec) {
		warnings = append(warnings, Warning{
			Key:     "video-codec-mismatch",
			Label:   "视频编码不一致",
			Message: fmt.Sprintf("标题组件是「%s」，标准参数选的是「%s」，请统一后再发。", videoTitle, display("video_codec", input.VideoCodec)),
		})
	}

	audioTitle := componentValue("音频编码")
	if audioTitle != "" && input.AudioCodec != "" &&
		canonicalWarningAudioCodec(audioTitle) != canonicalWarningAudioCodec(input.AudioCodec) {
		warnings = append(warnings, Warning{
			Key:     "audio-codec-mismatch",
			Label:   "音频编码不一致",
			Message: fmt.Sprintf("标题组件是「%s」，标准参数选的是「%s」，请统一后再发。", audioTitle, display("audio_codec", input.AudioCodec)),
		})
	}

	resolutionTitle := componentValue("分辨率")
	if resolutionTitle != "" && input.Resolution != "" &&
		canonicalWarningResolution(resolutionTitle) != canonicalWarningResolution(input.Resolution) {
		warnings = append(warnings, Warning{
			Key:     "resolution-mismatch",
			Label:   "分辨率不一致",
			Message: fmt.Sprintf("标题组件是「%s」，标准参数选的是「%s」，请统一后再发。", resolutionTitle, display("resolution", input.Resolution)),
		})
	}

	mediumTitle := componentValue("媒介")
	if mediumTitle != "" && input.Medium != "" && !isWarningMediumCompatible(mediumTitle, input.Medium) {
		warnings = append(warnings, Warning{
			Key:     "medium-mismatch",
			Label:   "媒介不一致",
			Message: fmt.Sprintf("标题组件是「%s」，标准参数选的是「%s」，请统一后再发。", mediumTitle, display("medium", input.Medium)),
		})
	}

	// 5. 来源 / 年份为空
	if strings.TrimSpace(input.Source) == "" {
		warnings = append(warnings, Warning{
			Key:     "source-empty",
			Label:   "来源为空",
			Message: "来源 (source) 没有选值，请补充产地。",
		})
	}
	if year == "" {
		warnings = append(warnings, Warning{
			Key:     "year-empty",
			Label:   "年份为空",
			Message: "标题组件「年份」为空，请补充影片年份。",
		})
	}

	// 6. 豆瓣链接为空（结构化字段为空但简介正文里带豆瓣链接时视为已填：
	// 编辑页会自动从正文提取填充，扫描落库口径必须与编辑页一致，避免误报。）
	doubanLink := strings.TrimSpace(input.DoubanLink)
	if doubanLink == "" {
		doubanLink = extractWarningDoubanLink(input.IntroBody)
	}
	if doubanLink == "" {
		warnings = append(warnings, Warning{
			Key:     "douban-link-empty",
			Label:   "豆瓣链接为空",
			Message: "豆瓣链接没有填，海报/简介/评分都依赖它，请补充。",
		})
	}

	// 7. 海报为空（海报与声明 Tab 里没有任何图片地址）
	if countWarningImageURLs(input.Poster) == 0 {
		message := "海报链接为空，站点简介会没有海报，请点「重新获取海报」或手动补充。"
		if strings.TrimSpace(input.Poster) != "" {
			message = "海报字段里没有可识别的图片链接（需要 http/https 开头或 [img]…[/img]），请检查格式或重新获取海报。"
		}
		warnings = append(warnings, Warning{
			Key:     "poster-empty",
			Label:   "海报为空",
			Message: message,
		})
	}

	// 8. 视频截图不足
	screenshotCount := countWarningImageURLs(input.Screenshots)
	if screenshotCount < minWarningScreenshotCount {
		warnings = append(warnings, Warning{
			Key:   "screenshots-not-enough",
			Label: "截图数量不足",
			Message: fmt.Sprintf("当前只有 %d 张视频截图，少于建议的 %d 张，请补足后再发。",
				screenshotCount, minWarningScreenshotCount),
		})
	}

	// 9. 简介正文格式校验（标准资料块缺失）
	missingFields := warningIntroMissingFields(input.IntroBody)
	if len(missingFields) > 0 {
		message := "简介正文为空，请点「重新获取」或手动补充标准资料块（◎片名 / ◎产地 / ◎简介）。"
		if strings.TrimSpace(input.IntroBody) != "" {
			message = fmt.Sprintf(
				"简介正文不是标准格式，缺少「%s」字段（正常应为 ◎片名 / ◎产地 / ◎简介 的资料块，源站原始正文可能是【简介】之类的非标准格式）。请点「重新获取」或手动改写后再发。",
				strings.Join(missingFields, "、"),
			)
		}
		warnings = append(warnings, Warning{
			Key:     "intro-body-format-invalid",
			Label:   "简介格式异常",
			Message: message,
		})
	}

	// 10. MediaInfo / BDInfo 为空或格式异常（与发布门禁共用判定，格式不对必须提醒）
	if !isValidMediaText(input.Mediainfo) {
		message := "MediaInfo 信息为空，请点「刷新媒体信息」或手动补充后再发。"
		if strings.TrimSpace(input.Mediainfo) != "" {
			message = "MediaInfo 信息不是标准格式（应为含 General / Video / Audio 等字段的 MediaInfo 文本，或含 DISC INFO / PLAYLIST REPORT 的 BDInfo 文本），请点「刷新媒体信息」重新获取或修正后再发。"
		}
		warnings = append(warnings, Warning{
			Key:     "mediainfo-format-invalid",
			Label:   "MediaInfo 格式异常",
			Message: message,
		})
	}

	// 11. 分辨率里的 p 大小写（1080P -> 应为 1080p；标题组件缺失时退回检查原始标题）
	resolutionComponent := componentValue("分辨率")
	resolutionCaseSource := resolutionComponent
	caseField := "标题组件「分辨率」"
	if resolutionCaseSource == "" {
		resolutionCaseSource = input.OriginalTitle
		caseField = "原始/待解析标题"
	}
	if token := findUppercaseWarningResolutionToken(resolutionCaseSource); token != "" {
		lowercase := token[:len(token)-1] + strings.ToLower(token[len(token)-1:])
		warnings = append(warnings, Warning{
			Key:     "resolution-case-invalid",
			Label:   "分辨率大小写有误",
			Message: fmt.Sprintf("%s写成了「%s」，分辨率里的 p 应为小写（%s），请修改后再发。", caseField, token, lowercase),
		})
	}

	return warnings
}

var (
	warningChineseCharPattern = regexp.MustCompile(`[\x{3400}-\x{4DBF}\x{4E00}-\x{9FFF}\x{F900}-\x{FAFF}\x{3001}\x{3002}\x{3008}-\x{3011}\x{3014}\x{3015}\x{301D}-\x{301F}\x{30FB}\x{FF01}\x{FF08}\x{FF09}\x{FF0C}\x{FF1A}\x{FF1B}\x{FF1F}\x{2014}\x{2026}\x{00B7}]`)
	warningImageBBCodePattern = regexp.MustCompile(`(?i)\[img\](https?://[^\s\p{Zs}\[\]]+)\[/img\]`)
	warningCommaNewline       = regexp.MustCompile(`[\n,]+`)
	warningUppercaseResToken  = regexp.MustCompile(`\b(?:4320|2160|1440|1080|720|576|480)[PI]\b`)
	warningAudioCountPattern  = regexp.MustCompile(`(?i)[0-9]+[\s\p{Zs}]*audios?\b`)
	warningEmptyBrackets      = regexp.MustCompile(`[（(][\s\p{Zs}]*[)）]`)
	// 豆瓣链接常见三种写法：movie.douban.com（标准）、douban.com / www.douban.com / m.douban.com（PTGen 等生成的简写）。
	// 与前端自动填充口径一致，任意子域都识别，并规范化成发种要求的标准链接。
	warningDoubanLinkPattern = regexp.MustCompile(`(?i)https?://(?:[a-z0-9-]+\.)?douban\.com/subject/(\d+)`)
)

// extractWarningDoubanLink 从简介正文里提取豆瓣电影条目链接（与编辑页自动填充的规则一致），
// 统一返回 movie.douban.com 的标准链接，避免把 douban.com/... 这种简写带进发种参数。
func extractWarningDoubanLink(body string) string {
	m := warningDoubanLinkPattern.FindStringSubmatch(body)
	if len(m) > 1 && m[1] != "" {
		return "https://movie.douban.com/subject/" + m[1]
	}
	return ""
}

func warningChineseChars(text string) []string {
	if text == "" {
		return nil
	}
	hits := make([]string, 0, 4)
	seen := map[rune]struct{}{}
	for _, r := range text {
		if _, ok := seen[r]; ok {
			continue
		}
		if warningChineseCharPattern.MatchString(string(r)) {
			seen[r] = struct{}{}
			hits = append(hits, string(r))
		}
	}
	return hits
}

func warningIsCompletedStatus(value string) bool {
	text := strings.ToLower(strings.TrimSpace(value))
	if text == "" {
		return false
	}
	return strings.Contains(text, "complete") || strings.Contains(text, "完结") || strings.Contains(text, "全")
}

func warningHasCompletionTag(tags []string) bool {
	for _, tag := range tags {
		text := strings.ToLower(strings.TrimSpace(tag))
		if text == "" {
			continue
		}
		if strings.Contains(text, "未完结") || strings.Contains(text, "not complete") {
			continue
		}
		if strings.Contains(text, "完结") || strings.Contains(text, "complete") {
			return true
		}
	}
	return false
}

func warningHasEpisodeTag(tags []string) bool {
	for _, tag := range tags {
		text := strings.ToLower(strings.TrimSpace(tag))
		if text == "" {
			continue
		}
		if strings.Contains(text, "非分集") || strings.Contains(text, "不分集") {
			continue
		}
		if strings.Contains(text, "分集") || strings.Contains(text, "episode") {
			return true
		}
	}
	return false
}

func countWarningImageURLs(value string) int {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0
	}
	if matches := warningImageBBCodePattern.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		return len(matches)
	}
	count := 0
	for _, item := range warningCommaNewline.Split(text, -1) {
		trimmed := strings.TrimSpace(item)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			count++
		}
	}
	return count
}

func findUppercaseWarningResolutionToken(text string) string {
	return warningUppercaseResToken.FindString(text)
}

// warningIntroMissingFields 返回简介正文缺失的标准资料块字段名；空正文返回 ["所有字段"]。
func warningIntroMissingFields(bodyText string) []string {
	if strings.TrimSpace(bodyText) == "" {
		return []string{"所有字段"}
	}
	required := []struct {
		name     string
		patterns []*regexp.Regexp
	}{
		{
			name: "片名",
			patterns: []*regexp.Regexp{
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*片[\s\p{Zs}]*名`),
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*译[\s\p{Zs}]*名`),
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*标[\s\p{Zs}]*题`),
				regexp.MustCompile(`(?i)片名[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)译名[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)Title[\s\p{Zs}]*[:：]`),
			},
		},
		{
			name: "产地",
			patterns: []*regexp.Regexp{
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*产[\s\p{Zs}]*地`),
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*国[\s\p{Zs}]*家`),
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*地[\s\p{Zs}]*区`),
				regexp.MustCompile(`(?i)制片国家/地区[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)制片国家[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)国家[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)产地[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)Country[\s\p{Zs}]*[:：]`),
			},
		},
		{
			name: "简介",
			patterns: []*regexp.Regexp{
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*简[\s\p{Zs}]*介`),
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*剧[\s\p{Zs}]*情`),
				regexp.MustCompile(`(?i)[◎❁][\s\p{Zs}]*内[\s\p{Zs}]*容`),
				regexp.MustCompile(`(?i)简介[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)剧情[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)内容简介[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)Plot[\s\p{Zs}]*[:：]`),
				regexp.MustCompile(`(?i)Synopsis[\s\p{Zs}]*[:：]`),
			},
		},
	}
	missing := make([]string, 0, 3)
	for _, field := range required {
		found := false
		for _, pattern := range field.patterns {
			if pattern.MatchString(bodyText) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, field.name)
		}
	}
	return missing
}

const warningStandardPrefixes = "category,video,audio,medium,resolution,source,team,tag"

func warningStripStandardPrefix(value string) string {
	trimmed := strings.TrimSpace(value)
	dot := strings.Index(trimmed, ".")
	if dot <= 0 {
		return trimmed
	}
	prefix := strings.ToLower(trimmed[:dot])
	for _, allowed := range strings.Split(warningStandardPrefixes, ",") {
		if prefix == allowed {
			return trimmed[dot+1:]
		}
	}
	return trimmed
}

func warningCompact(value string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(value) {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '.', '_', '-', '/', '\\', '(', ')', '（', '）', ':', '：':
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

var warningVideoCodecAliases = map[string]string{
	"h265":  "h265",
	"hevc":  "h265",
	"x265":  "h265",
	"h264":  "h264",
	"avc":   "h264",
	"x264":  "h264",
	"vc1":   "vc1",
	"mpeg2": "mpeg2",
	"mpeg4": "mpeg4",
	"av1":   "av1",
	"vp9":   "vp9",
}

func canonicalWarningVideoCodec(value string) string {
	key := warningCompact(warningStripStandardPrefix(value))
	if alias, ok := warningVideoCodecAliases[key]; ok {
		return alias
	}
	return key
}

var warningResolutionAliases = map[string]string{
	"8k":     "4320p",
	"4320p":  "4320p",
	"r8k":    "4320p",
	"4k":     "2160p",
	"uhd":    "2160p",
	"2160p":  "2160p",
	"r4k":    "2160p",
	"r2160p": "2160p",
	"2k":     "1440p",
	"1440p":  "1440p",
	"r2k":    "1440p",
	"r1440p": "1440p",
	"1080p":  "1080p",
	"r1080p": "1080p",
	"1080i":  "1080i",
	"r1080i": "1080i",
	"720p":   "720p",
	"r720p":  "720p",
	"480p":   "480p",
	"r480p":  "480p",
}

func canonicalWarningResolution(value string) string {
	key := warningCompact(warningStripStandardPrefix(value))
	if alias, ok := warningResolutionAliases[key]; ok {
		return alias
	}
	return key
}

var warningAudioCodecAliases = map[string]string{
	"dtshdma":          "dtshdma",
	"dtshdmasteraudio": "dtshdma",
	"dtshd":            "dtshd",
	"dtsx":             "dtsx",
	"dts":              "dts",
	"truehdatmos":      "truehdatmos",
	"truehd":           "truehd",
	"eac3":             "eac3",
	"ddp":              "eac3",
	"dd+":              "eac3",
	"ddplus":           "eac3",
	"ac3":              "ac3",
	"dd":               "ac3",
	"aac":              "aac",
	"flac":             "flac",
	"mp3":              "mp3",
	"lpcm":             "lpcm",
	"pcm":              "lpcm",
	"opus":             "opus",
}

func canonicalWarningAudioCodec(value string) string {
	key := warningCompact(stripWarningAudioDecorations(warningStripStandardPrefix(value)))
	if alias, ok := warningAudioCodecAliases[key]; ok {
		return alias
	}
	return key
}

// stripWarningAudioDecorations 剥掉音频编码里追加的声道数与音轨数（对齐前端 stripAudioDecorations）：
// `TrueHD 7.1 Atmos 4Audios` -> `TrueHD Atmos`。RE2 不支持环视，声道号手写扫描模拟 (?<![\d.])...(?![\d.])。
func stripWarningAudioDecorations(value string) string {
	if value == "" {
		return ""
	}
	text := warningAudioCountPattern.ReplaceAllString(value, " ")
	text = stripWarningChannels(text)
	text = warningEmptyBrackets.ReplaceAllString(text, " ")
	text = strings.Join(strings.Fields(text), " ")
	return strings.TrimSpace(text)
}

func stripWarningChannels(input string) string {
	isDigit := func(b byte) bool { return b >= '0' && b <= '9' }
	var out strings.Builder
	out.Grow(len(input))
	i := 0
	for i < len(input) {
		if isDigit(input[i]) && (i == 0 || (!isDigit(input[i-1]) && input[i-1] != '.')) {
			j := i + 1
			groups := 0
			for groups < 2 && j+1 < len(input) && input[j] == '.' && isDigit(input[j+1]) {
				groups++
				j += 2
			}
			if groups >= 1 && (j >= len(input) || (!isDigit(input[j]) && input[j] != '.')) {
				out.WriteByte(' ')
				i = j
				continue
			}
		}
		out.WriteByte(input[i])
		i++
	}
	return out.String()
}

var warningMediumAliases = map[string]string{
	"bluray":     "bluray",
	"bd":         "bluray",
	"bdmv":       "bluray",
	"bluraydisc": "bluray",
	"uhdbluray":  "uhdbluray",
	"uhd":        "uhdbluray",
	"4kbluray":   "uhdbluray",
	"4k":         "uhdbluray",
	"remux":      "remux",
	"encode":     "encode",
	"webdl":      "webdl",
	"web":        "webdl",
	"webrip":     "webrip",
	"hdtv":       "hdtv",
	"dvd":        "dvd",
	"dvdrip":     "dvd",
}

var warningMediumCompatible = map[string][]string{
	"bluray":    {"bluray"},
	"uhdbluray": {"uhdbluray", "bluray", "remux"},
	"remux":     {"remux", "bluray", "uhdbluray"},
	"encode":    {"encode", "bluray", "uhdbluray"},
	"webdl":     {"webdl"},
	"webrip":    {"webrip", "webdl"},
	"hdtv":      {"hdtv"},
	"dvd":       {"dvd"},
}

var warningMediumRequiredTokens = map[string]string{
	"remux": "remux",
}

var warningMediumAliasKeys = func() []string {
	keys := make([]string, 0, len(warningMediumAliases))
	for key := range warningMediumAliases {
		keys = append(keys, key)
	}
	// 最长优先，保证 blurayremux 这类复合写法能拆回单个词元。
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}()

func splitWarningMediumTokens(text string) []string {
	tokens := make([]string, 0, 2)
	rest := text
	for rest != "" {
		hit := ""
		for _, alias := range warningMediumAliasKeys {
			if strings.HasPrefix(rest, alias) {
				hit = alias
				break
			}
		}
		if hit == "" {
			return nil
		}
		tokens = append(tokens, warningMediumAliases[hit])
		rest = rest[len(hit):]
	}
	return tokens
}

func isWarningMediumCompatible(titleMedium, standardMedium string) bool {
	rawTitle := warningCompact(titleMedium)
	if rawTitle == "" {
		return true
	}
	standardKey := warningCompact(warningStripStandardPrefix(standardMedium))
	allowed, ok := warningMediumCompatible[standardKey]
	if !ok {
		return true
	}
	titleKey := rawTitle
	if alias, exists := warningMediumAliases[rawTitle]; exists {
		titleKey = alias
	}
	tokens := splitWarningMediumTokens(rawTitle)
	if len(tokens) == 0 {
		tokens = []string{titleKey}
	}
	if required := warningMediumRequiredTokens[standardKey]; required != "" {
		found := false
		for _, token := range tokens {
			if token == required {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	for _, token := range tokens {
		inAllowed := false
		for _, candidate := range allowed {
			if token == candidate {
				inAllowed = true
				break
			}
		}
		if !inAllowed {
			return false
		}
	}
	return true
}

func warningString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case []byte:
		return string(typed)
	case fmt.Stringer:
		return typed.String()
	default:
		return fmt.Sprintf("%v", value)
	}
}

func warningInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int8:
		return int(typed)
	case int16:
		return int(typed)
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case uint:
		return int(typed)
	case uint8:
		return int(typed)
	case uint16:
		return int(typed)
	case uint32:
		return int(typed)
	case uint64:
		return int(typed)
	case float64:
		return int(typed)
	case []byte:
		return warningInt(string(typed))
	case string:
		text := strings.TrimSpace(typed)
		var parsed int
		if _, err := fmt.Sscanf(text, "%d", &parsed); err == nil {
			return parsed
		}
		return 0
	default:
		return 0
	}
}

func parseWarningTitleComponents(value any) []WarningTitleComponent {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []WarningTitleComponent:
		return typed
	case []map[string]any:
		return convertWarningComponentMaps(typed)
	case []any:
		result := make([]WarningTitleComponent, 0, len(typed))
		for _, item := range typed {
			if m, ok := item.(map[string]any); ok {
				result = append(result, WarningTitleComponent{
					Key:   warningString(m["key"]),
					Value: warningString(m["value"]),
				})
			}
		}
		return result
	}
	text := strings.TrimSpace(warningString(value))
	if text == "" || text == "null" {
		return nil
	}
	var maps []map[string]any
	if err := json.Unmarshal([]byte(text), &maps); err == nil {
		return convertWarningComponentMaps(maps)
	}
	var components []WarningTitleComponent
	if err := json.Unmarshal([]byte(text), &components); err == nil {
		return components
	}
	return nil
}

func convertWarningComponentMaps(items []map[string]any) []WarningTitleComponent {
	result := make([]WarningTitleComponent, 0, len(items))
	for _, item := range items {
		result = append(result, WarningTitleComponent{
			Key:   warningString(item["key"]),
			Value: warningString(item["value"]),
		})
	}
	return result
}

func parseWarningTags(value any) []string {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		result := make([]string, 0, len(typed))
		for _, item := range typed {
			entry := strings.TrimSpace(warningString(item))
			if entry != "" {
				result = append(result, entry)
			}
		}
		return result
	}
	text := strings.TrimSpace(warningString(value))
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "[") {
		var parsed []string
		if err := json.Unmarshal([]byte(text), &parsed); err == nil {
			return parsed
		}
		var anyParsed []any
		if err := json.Unmarshal([]byte(text), &anyParsed); err == nil {
			result := make([]string, 0, len(anyParsed))
			for _, item := range anyParsed {
				entry := strings.TrimSpace(warningString(item))
				if entry != "" {
					result = append(result, entry)
				}
			}
			return result
		}
	}
	parts := strings.Split(text, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

var (
	warningReverseOnce   sync.Once
	warningReverseLabels map[string]map[string]string
)

// warningDisplayLabel 取标准值对应的展示名（复用反向映射表，取不到回退标准值本身）。
func warningDisplayLabel(category, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	warningReverseOnce.Do(func() {
		warningReverseLabels = map[string]map[string]string{}
		raw := reversemapping.Build(nil)
		for categoryKey, categoryValue := range raw {
			switch typed := categoryValue.(type) {
			case map[string]string:
				warningReverseLabels[categoryKey] = typed
			case map[string]any:
				converted := make(map[string]string, len(typed))
				for key, item := range typed {
					converted[key] = warningString(item)
				}
				warningReverseLabels[categoryKey] = converted
			}
		}
	})
	if labels, ok := warningReverseLabels[category]; ok {
		if label := labels[value]; label != "" {
			return label
		}
	}
	return ""
}
