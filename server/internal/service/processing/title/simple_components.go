package title

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
)

var defaultTitleComponentKeys = []string{
	"主标题",
	"季集",
	"年份",
	"剧集状态",
	"发布版本",
	"分辨率",
	"帧率",
	"片源平台",
	"媒介",
	"HDR格式",
	"视频编码",
	"视频格式",
	"色深",
	"音频编码",
	"制作组",
	"无法识别",
}

var (
	reSeasonEpisode = regexp.MustCompile(`(?i)\bS\d{1,2}(?:E\d{1,3}(?:[-~]E?\d{1,3})?)?\b`)
	reYearToken     = regexp.MustCompile(`[\s\.\(]((?:19|20)\d{2})([\s\.\)]|$)`)
	reTechSplit     = regexp.MustCompile(`[\s\.]+`)
	reResolutionTok = regexp.MustCompile(`(?i)\b(4320p|8k|2160p|4k|1080p|1080i|720p|480p)\b`)
	reVCBVariant    = regexp.MustCompile(`(?i)^(.+?)-([\w\s]+&VCB-Studio)$`)
	reBDRipToken    = regexp.MustCompile(`(?i)\bBD[-\s]?RIP\b`)
	reTVRipToken    = regexp.MustCompile(`(?i)\bTV[-\s]?RIP\b`)
	reDVDRipToken   = regexp.MustCompile(`(?i)\bDVD[-\s]?RIP\b`)
	reDVDDiscToken  = regexp.MustCompile(`(?i)\bDVD(?:5|9)\b`)
)

var specialReleaseGroupSuffixes = []string{"mUHD-FRDS", "MNHD-FRDS", "￡cXcY-FRDS", "DMG&VCB-Studio", "VCB-Studio"}

const sourcePlatformAlternatives = `Open[\s\.]?Matte(?:\s+(?:USA|EUR|JPN|CEE|FRA|GBR|GER|CAN|CHN|HKG|ITA|ESP|TWN))?|MA|Apple\s?TV\+|ViuTV|MyTVSuper|MyTVS|DNSP|iT|NowE|MyVideo|TWN|LiTV|TVBAnywhere|DMM|iPad|TX|iQIYI|YK|MUBI|TVB|YOUKU|NowPlay|AMZN|Amazon|Netflix|NF|DSNP|MAX|HMAX|HULU|ATVP|iTunes|friDay|USA|EUR|JPN|CEE|FRA|LINETV|PCOK|Hami|GBR|NowPlayer|CR|Crunchyroll|SEEZN|GER|CAN|CHN|Viu|WeTV|meWATCH|CATCHPLAY|AMC\+|TVING|Baha|KKTV|IQ|HKG|ITA|ESP|YouTube|Mgtv|Disney\+|Disney`

var (
	reSourcePlatformBoundary = regexp.MustCompile("(?i)(?:^|[^\\p{L}\\p{N}_])(" + sourcePlatformAlternatives + ")(?:$|[^\\p{L}\\p{N}_])")
	reAudioDTSHDMA           = regexp.MustCompile(`(?i)\bDTS[:\-\s.]*HD[:\-\s.]*MA`)
	reAudioCodecDD           = regexp.MustCompile(`(?i)\bDD\b`)
	reReleaseGroupSplit      = regexp.MustCompile(`[@\-\s]+`)
	reHDRTitleToken          = regexp.MustCompile(`(?i)Dolby Vision|DoVi|HDR10\+|HDRVivid|HDR10|HLG|HDR|SDR|DV|Vivid`)
	reHFRTitleToken          = regexp.MustCompile(`(?i)\bHFR\b`)
)

// BuildSimpleTitleComponents 构建标题组件（不使用媒体文本纠偏）。
// 参数/返回：title 为原始标题，releaseGroup 为外部制作组；返回有序组件数组。
// 失败场景：标题为空时返回空切片。
// 副作用：无。
func BuildSimpleTitleComponents(title string, releaseGroup string) []map[string]any {
	return BuildSimpleTitleComponentsWithMediaInfo(title, releaseGroup, "")
}

// BuildSimpleTitleComponentsWithMediaInfo 构建标题组件并按媒介类型纠偏视频编码。
// 参数/返回：mediaInfo 可为空；返回统一结构的标题组件数组。
// 失败场景：标题为空时返回空切片。
// 副作用：无。
func BuildSimpleTitleComponentsWithMediaInfo(title string, releaseGroup string, mediaInfo string) []map[string]any {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return []map[string]any{}
	}
	// 解析前统一标题写法：点分隔转空格（保留 H.264/5.1 这类编码与声道点），
	// 并在「中文片名 + 英文片名」并存时丢弃中文前缀。
	// 2026-11-22：`都市古仙医.The.Immortal.Doctor.S01E231.2024.2160p.WEB-DL.H265.AAC-ADWeb`
	// 这类标题原来会把 `DL.H265.AAC-ADWeb` 整段当成制作组，媒介/视频编码/音频编码全部为空。
	trimmed = normalizeTitleForParsing(trimmed)
	if trimmed == "" {
		return []map[string]any{}
	}
	sanitizedMediaInfo := parser.SanitizeMediaTextForAnalysis(mediaInfo)

	// 与 Python 的 upload_data_title 行为对齐：优先按 title 中的 "-" / "@" 做制作组切分，
	// 这会导致诸如 WEB-DL / DTS-HD 等标题把后半段误识别为制作组，但可以确保 Go 侧输出与 Python 一致。
	titlePart, team := splitTitleAndTeamPythonish(trimmed, releaseGroup)

	values := map[string]string{}
	if team != "" {
		values["制作组"] = team
	}

	// 季集提取与移除。
	if seasonEpisode, updated := extractSeasonEpisodeAndRemove(titlePart); seasonEpisode != "" {
		values["季集"] = seasonEpisode
		titlePart = updated
	}

	// 片源平台提取需要保留年份信息，以对齐 Python 的“存在年份时只在技术标签区域提取”逻辑。
	titlePartWithYear := titlePart

	// 年份提取与移除（Python 规则：要求年份前后有分隔符）。
	if year, updated := extractYearAndRemove(titlePart); year != "" {
		values["年份"] = year
		titlePart = updated
	}

	// 剪辑版本提取：归入「发布版本」，年份只保留纯数字（2026-12-21 老卫明确：年份应该都是数字）。
	if cut, updated := extractCutVersionAndRemove(titlePart); cut != "" {
		values["发布版本"] = appendReleaseVersionToken(values["发布版本"], cut)
		titlePart = updated
	}

	// 对齐 Python：在提取技术标签前，对视频编码 token 做容错修正（H264 -> H.264 等缺点号情况）。
	titlePart = normalizeTitleVideoCodecTokens(titlePart)
	titlePartWithYear = normalizeTitleVideoCodecTokens(titlePartWithYear)

	// 对齐 Python：在提取技术标签前，对音频相关 token 做容错修正（缺空格/缺小数点/单复数）。
	titlePart = normalizeTitleAudioTokens(titlePart)
	titlePartWithYear = normalizeTitleAudioTokens(titlePartWithYear)

	// 其余技术参数提取以“去掉制作组/年份/季集后的 titlePart”为准。
	if completion := extractCompletionStatusFromTitle(titlePart); completion != "" {
		values["剧集状态"] = completion
	}
	if releaseVersion := extractReleaseVersionFromTitle(titlePart); releaseVersion != "" {
		values["发布版本"] = appendReleaseVersionToken(values["发布版本"], releaseVersion)
	}
	if resolution := extractResolutionFromTitle(titlePart); resolution != "" {
		values["分辨率"] = resolution
	}
	if platform := extractSourcePlatformFromTitle(titlePartWithYear, team); platform != "" {
		values["片源平台"] = platform
	}
	if medium := extractMediumPythonish(titlePart); medium != "" {
		modifier := extractQualityModifierFromTitle(titlePart)
		if modifier != "" && !containsTokenFold(medium, modifier) {
			values["媒介"] = strings.TrimSpace(medium + " " + modifier)
		} else {
			values["媒介"] = medium
		}
	}
	if videoCodec := extractVideoCodecFromTitle(titlePart); videoCodec != "" {
		values["视频编码"] = videoCodec
	}
	normalizeVideoCodecByMedium(values, sanitizedMediaInfo)
	if videoFormat := extractVideoFormatFromTitle(titlePart); videoFormat != "" {
		values["视频格式"] = videoFormat
	}
	if hdr := extractHDRFormatFromTitle(titlePart); hdr != "" {
		values["HDR格式"] = hdr
	}
	if bitDepth := extractBitDepthFromTitle(titlePart); bitDepth != "" {
		values["色深"] = bitDepth
	}
	if frameRate := extractFrameRateFromTitle(titlePart); frameRate != "" {
		values["帧率"] = frameRate
	} else if reHFRTitleToken.MatchString(titlePart) {
		// 标题只写了 HFR（高帧率）而没有具体帧率数字时，归到「帧率」而不是「无法识别」，
		// 也不要拼进媒介（见 extractQualityModifierFromTitle）。
		values["帧率"] = "HFR"
	}
	if audio := extractAudioFromTitle(titlePart); audio != "" {
		values["音频编码"] = audio
	}

	// 主标题与无法识别字段对齐 Python：从第一个技术标签开始切分 titleZone / techZone，
	// techZone 去掉已识别标签后剩余内容作为“无法识别”。
	mainTitle, unrecognized := extractMainTitleAndUnrecognized(titlePart, values)
	if strings.TrimSpace(mainTitle) == "" {
		mainTitle = strings.TrimSpace(titlePart)
	}
	values["主标题"] = mainTitle
	if strings.TrimSpace(unrecognized) != "" {
		values["无法识别"] = unrecognized
	}

	return buildOrderedTitleComponents(values)
}

var reLeadingEpisodeToken = regexp.MustCompile(`(?i)^E\d{1,3}$`)

// normalizeTitleForParsing 在标题解析前统一写法，减少点分隔与中英混排带来的误判。
// 参数/返回：title 为原始标题；返回规整后的标题（点分隔转空格、中文片名前缀被剥离）。
// 失败场景：标题为空时返回空串。
// 副作用：无。
func normalizeTitleForParsing(title string) string {
	// 点转空格，但保留 `H.264` 这类编码点与 `5.1` 这类声道点，
	// 避免 `H.265` 变成 `H 265`、`DDP5.1` 变成 `DDP5 1`（虽然现有纠偏能救回，但没必要多绕一层）。
	normalized := normalizeDotsForParsing(title)
	if normalized == "" {
		return ""
	}
	// 色深复数/空格写法统一成 10bit，避免 10bits 无法命中色深提取而残留进「无法识别」。
	normalized = processingmedia.NormalizeBitDepthToken(normalized)
	return stripLeadingCJKTitle(normalized)
}

// normalizeDotsForParsing 把标题里的点分隔转成空格，仅保留编码点（H.264）与声道点（5.1 / 7.1.4）。
// 参数/返回：title 为原始标题；返回点归一后的标题。
// 失败场景：标题为空时返回空串。
// 副作用：无。
// 说明：不同于展示用的 normalizeTitleForDisplayLocal，这里不保留 `2020.1080p` 这种多位数字之间的点，
// 因为解析阶段按分隔符处理更贴近空格分隔标题的行为。
func normalizeDotsForParsing(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	for idx, r := range runes {
		if r != '.' {
			continue
		}
		if isVideoCodecDot(runes, idx) || isChannelNumberDot(runes, idx) {
			continue
		}
		runes[idx] = ' '
	}
	return strings.Join(strings.Fields(string(runes)), " ")
}

// isChannelNumberDot 判断点是否属于声道号（5.1 / 2.0 / 7.1.4），即点两侧都是 1~2 位数字。
func isChannelNumberDot(runes []rune, dotIndex int) bool {
	leftStart := dotIndex
	for leftStart > 0 && unicode.IsDigit(runes[leftStart-1]) {
		leftStart--
	}
	rightEnd := dotIndex + 1
	for rightEnd < len(runes) && unicode.IsDigit(runes[rightEnd]) {
		rightEnd++
	}
	leftLen := dotIndex - leftStart
	rightLen := rightEnd - dotIndex - 1
	return leftLen >= 1 && leftLen <= 2 && rightLen >= 1 && rightLen <= 2
}

// stripLeadingCJKTitle 去掉「中文片名 + 英文片名」里的中文前缀，只保留英文片名段。
// 参数/返回：title 为已做点归一后的标题；返回可能被剥掉中文前缀的标题。
// 失败场景：无可剥离的英文片名时原样返回。
// 副作用：无。
// 说明：
//   - 按「词」而不是「字符」定位英文片名起点（`三体 2023 2160p` 里的 `p` 是数字尾巴，不能当片名开头）；
//   - 仅当前缀含中日韩字符、且首个拉丁字母词不是技术标签时才剥离；
//   - 技术标签包括季集/年份/分辨率/编码/音频/媒介/HDR/平台/剧集状态等，
//     避免「三体.S01.2023.2160p...」这类纯中文剧名被清空。
func stripLeadingCJKTitle(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	words := strings.Fields(trimmed)
	if len(words) < 2 {
		return trimmed
	}
	latinStart := -1
	for idx, word := range words {
		if word == "" {
			continue
		}
		r := []rune(word)[0]
		if r < utf8.RuneSelf && unicode.IsLetter(r) {
			latinStart = idx
			break
		}
	}
	if latinStart <= 0 {
		return trimmed
	}
	prefix := strings.Join(words[:latinStart], " ")
	if !containsCJK(prefix) {
		return trimmed
	}
	if isTechnicalLeadingWord(words[latinStart]) {
		return trimmed
	}
	return strings.Join(words[latinStart:], " ")
}

// containsCJK 判断字符串是否包含中日韩字符。
func containsCJK(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

// isTechnicalLeadingWord 判断单词是否属于技术标签（季集/年份/分辨率/编码/音频/媒介/HDR/平台/状态）。
// 参数/返回：word 为标题中的一个词；属于技术标签返回 true。
// 失败场景：空字符串视为技术标签（不应作为片名开头）。
// 副作用：无。
func isTechnicalLeadingWord(word string) bool {
	trimmed := strings.TrimSpace(word)
	if trimmed == "" {
		return true
	}
	if reSeasonEpisode.MatchString(trimmed) || reLeadingEpisodeToken.MatchString(trimmed) {
		return true
	}
	if reYearToken.MatchString(" " + trimmed + " ") {
		return true
	}
	if extractResolutionFromTitle(trimmed) != "" ||
		extractVideoCodecFromTitle(trimmed) != "" ||
		extractAudioFromTitle(trimmed) != "" ||
		extractMediumPythonish(trimmed) != "" ||
		extractHDRFormatFromTitle(trimmed) != "" ||
		extractSourcePlatformFromTitle(trimmed, "") != "" ||
		extractCompletionStatusFromTitle(trimmed) != "" ||
		extractReleaseVersionFromTitle(trimmed) != "" {
		return true
	}
	return false
}

func splitTitleAndTeamPythonish(title string, releaseGroup string) (string, string) {
	trimmed := strings.TrimSpace(title)
	team := strings.TrimSpace(releaseGroup)
	if team != "" {
		// 外部已给出制作组时同样要剥掉标题尾部的 `-GROUP` / ` GROUP`，
		// 否则分隔符与制作组残留进 techZone，被归进「无法识别」（如 `-NHDWEB`）。
		return stripReleaseGroupSuffix(trimmed, team), team
	}
	if trimmed == "" {
		return "", ""
	}

	for _, group := range specialReleaseGroupSuffixes {
		if strings.HasSuffix(trimmed, " "+group) {
			return strings.TrimSpace(trimmed[:len(trimmed)-len(group)-1]), group
		}
		if strings.HasSuffix(trimmed, "-"+group) {
			return strings.TrimSpace(trimmed[:len(trimmed)-len(group)-1]), group
		}
		if strings.HasPrefix(group, "￡") && strings.HasSuffix(trimmed, group) {
			return strings.TrimSpace(trimmed[:len(trimmed)-len(group)]), group
		}
	}

	// VCB-Studio 变体制作组
	if m := reVCBVariant.FindStringSubmatch(trimmed); len(m) == 3 {
		return strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	}

	// 通用模式：选择最早出现且后半段无空白字符的 "-" / "@"，以对齐 Python 的非贪婪匹配行为。
	for idx := 0; idx < len(trimmed); idx++ {
		ch := trimmed[idx]
		if ch != '-' && ch != '@' {
			continue
		}
		// 例外：`DTS-HD` 家族里的 "-" 属于音频编码 token，不是制作组分隔符。
		// 若不跳过，标题会被截断成 `...Blu-ray DTS`：音频编码退化成裸 `DTS`（再被补全成 `DTS 5.1`），
		// 制作组变成 `HDMA5.1-52pt` 这类垃圾值（2026-10-10 实测，标题 `... Blu-ray DTS-HDMA5.1-52pt`）。
		if ch == '-' && isAudioDTSHDSplit(trimmed, idx) {
			continue
		}
		before := strings.TrimSpace(trimmed[:idx])
		after := strings.TrimSpace(trimmed[idx+1:])
		if before == "" || after == "" {
			continue
		}
		if strings.ContainsAny(after, " \t\r\n") {
			continue
		}
		return before, after
	}

	return trimmed, ""
}

// stripReleaseGroupSuffix 剥掉标题末尾的 `-GROUP` / ` GROUP` / `@GROUP` 后缀（大小写不敏感）。
// 参数/返回：title 为原始标题；group 为已确认的制作组；返回去掉尾部制作组后的标题。
// 失败场景：group 为空、标题不以该制作组结尾、或剥完会变空时原样返回。
// 副作用：无。
func stripReleaseGroupSuffix(title string, group string) string {
	trimmed := strings.TrimSpace(title)
	group = strings.TrimSpace(group)
	if trimmed == "" || group == "" {
		return trimmed
	}
	lowerTitle := strings.ToLower(trimmed)
	lowerGroup := strings.ToLower(group)
	for _, sep := range []string{"-", " ", "@"} {
		suffix := sep + lowerGroup
		if !strings.HasSuffix(lowerTitle, suffix) {
			continue
		}
		before := strings.TrimSpace(trimmed[:len(trimmed)-len(suffix)])
		if before != "" {
			return before
		}
	}
	return trimmed
}

// isAudioDTSHDSplit 判断 text[idx] 处的 "-" 是否属于 `DTS-HD` 音频 token（"-" 左端为 DTS、右端为 HD）。
// 参数/返回：text 为标题，idx 为待判定的 "-" 下标；属于音频 token 返回 true。
// 失败场景：下标越界或两端不符合 `DTS` / `HD` 形态时返回 false。
// 副作用：无。
func isAudioDTSHDSplit(text string, idx int) bool {
	if idx <= 0 || idx+1 >= len(text) {
		return false
	}
	before := strings.ToUpper(strings.TrimSpace(text[:idx]))
	after := strings.ToUpper(text[idx+1:])
	return strings.HasSuffix(before, "DTS") && strings.HasPrefix(after, "HD")
}

func extractSeasonEpisodeAndRemove(title string) (string, string) {
	if title == "" {
		return "", title
	}
	loc := reSeasonEpisode.FindStringIndex(title)
	if loc == nil {
		return "", title
	}
	raw := title[loc[0]:loc[1]]
	season := strings.ToUpper(strings.ReplaceAll(raw, " ", ""))
	updated := strings.TrimSpace(title[:loc[0]] + " " + title[loc[1]:])
	updated = strings.Join(strings.Fields(updated), " ")
	return season, updated
}

func extractYearAndRemove(title string) (string, string) {
	if title == "" {
		return "", title
	}
	m := reYearToken.FindStringSubmatch(title)
	if len(m) < 2 {
		return "", title
	}
	year := strings.TrimSpace(m[1])
	if year == "" {
		return "", title
	}
	reRemove := regexp.MustCompile(`[\s\.\(]` + regexp.QuoteMeta(year) + `([\s\.\)]|$)`)
	updated := reRemove.ReplaceAllString(title, " ")
	updated = strings.Join(strings.Fields(updated), " ")
	return year, strings.TrimSpace(updated)
}

func extractMediumPythonish(title string) string {
	upper := strings.ToUpper(title)
	parts := make([]string, 0, 6)

	if regexp.MustCompile(`(?i)\bUHDTV\b`).FindStringIndex(title) != nil {
		parts = append(parts, "UHDTV")
	}

	if regexp.MustCompile(`(?i)\bHDTV\b`).FindStringIndex(title) != nil {
		parts = append(parts, "HDTV")
	}

	if strings.Contains(upper, "UHD") {
		parts = append(parts, "UHD")
	}

	blurayToken := PreferredBlurayTokenFromTitle(title)
	if blurayToken != "" {
		if regexp.MustCompile(`(?i)\bDIY\b`).FindStringIndex(title) != nil {
			parts = append(parts, blurayToken+" DIY")
		} else {
			parts = append(parts, blurayToken)
		}
	}

	if strings.Contains(upper, "REMUX") {
		parts = append(parts, "Remux")
	}

	if reBDRipToken.MatchString(title) {
		parts = append(parts, "BDRip")
	}

	if raw := strings.TrimSpace(reTVRipToken.FindString(title)); raw != "" {
		parts = append(parts, normalizeMediumToken(raw))
	}

	if raw := strings.TrimSpace(reDVDRipToken.FindString(title)); raw != "" {
		parts = append(parts, normalizeMediumToken(raw))
	}

	if raw := strings.TrimSpace(reDVDDiscToken.FindString(title)); raw != "" {
		parts = append(parts, strings.ToUpper(raw))
	}

	// WEB 类媒介保持原始语义（仅当标题中明确出现 WEB-DL/WEBRIP 等）。
	if strings.Contains(upper, "WEB-DL") || strings.Contains(upper, "WEBDL") {
		parts = append(parts, "WEB-DL")
	} else if strings.Contains(upper, "WEBRIP") {
		parts = append(parts, "WEBRip")
	}

	return strings.Join(parts, " ")
}

func normalizeMediumToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch {
	case reTVRipToken.MatchString(trimmed):
		return "TVRip"
	case reDVDRipToken.MatchString(trimmed):
		return "DVDRip"
	default:
		return regexp.MustCompile(`[\s\.]+`).ReplaceAllString(trimmed, " ")
	}
}

func containsTokenFold(text string, token string) bool {
	trimmedText := strings.TrimSpace(text)
	trimmedToken := strings.TrimSpace(token)
	if trimmedText == "" || trimmedToken == "" {
		return false
	}
	for _, item := range strings.Fields(trimmedText) {
		if strings.EqualFold(strings.TrimSpace(item), trimmedToken) {
			return true
		}
	}
	return false
}

// findStandaloneTokenIndexFold 在已转大写的文本中查找同样已转大写的 token 的首个独立出现位置。
// 独立 = 前后都不是字母/数字/下划线（与片源平台的边界口径一致），
// 避免 `GER` 命中 `Daggers` 之类单词内部子串。
func findStandaloneTokenIndexFold(upperText string, upperToken string) int {
	if upperToken == "" {
		return -1
	}
	offset := 0
	for offset <= len(upperText) {
		rel := strings.Index(upperText[offset:], upperToken)
		if rel < 0 {
			return -1
		}
		start := offset + rel
		end := start + len(upperToken)
		if isStandaloneTokenBoundary(upperText, start, end) {
			return start
		}
		offset = start + 1
	}
	return -1
}

func isStandaloneTokenBoundary(text string, start int, end int) bool {
	isWordRune := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
	}
	if start > 0 {
		if r, _ := utf8.DecodeLastRuneInString(text[:start]); isWordRune(r) {
			return false
		}
	}
	if end < len(text) {
		if r, _ := utf8.DecodeRuneInString(text[end:]); isWordRune(r) {
			return false
		}
	}
	return true
}

// tagHasNonWordEdge 判断标签首/尾字符是否为非单词字符（如 HDR10+ 的 `+`、Apple TV+ 的 `+`）。
// 此类标签无法用 `\b...\b` 匹配：RE2 的 `\b` 只认 ASCII 单词字符与其它字符之间的跳变，
// 标签尾部的非单词字符紧邻空格时不存在边界，正则会静默匹配失败。
func tagHasNonWordEdge(tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return false
	}
	isWordRune := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
	}
	first, _ := utf8.DecodeRuneInString(tag)
	last, _ := utf8.DecodeLastRuneInString(tag)
	return !isWordRune(first) || !isWordRune(last)
}

func extractMainTitleAndUnrecognized(titlePart string, values map[string]string) (string, string) {
	trimmed := strings.TrimSpace(titlePart)
	if trimmed == "" {
		return "", ""
	}

	upper := strings.ToUpper(trimmed)

	// 切分保护：片源平台提取在没有年份时会搜索整条标题，剧名里的普通单词
	// （如剧名 `IT` 撞上平台 token `iT`）会被误认成片源平台。若平台 token 出现在
	// 强技术锚点（分辨率）之前且标题没有年份约束，则它属于剧名区域：
	// 既不能作为 techStart 切分点，也不能保留为「片源平台」。
	platform := strings.TrimSpace(values["片源平台"])
	platformInTitleZone := false
	if platform != "" && strings.TrimSpace(values["年份"]) == "" {
		if platformIdx := findStandaloneTokenIndexFold(upper, strings.ToUpper(platform)); platformIdx >= 0 {
			if resLoc := reResolutionTok.FindStringIndex(trimmed); resLoc != nil && platformIdx < resLoc[0] {
				platformInTitleZone = true
			}
		}
	}

	techStart := len(trimmed)

	// 对齐 Python：从第一个技术标签开始切分 titleZone / techZone。
	// 这里基于已识别到的字段值尽量估算最早技术标签位置（避免仅靠分辨率导致切分偏后）。
	candidates := []string{
		values["剧集状态"],
		values["发布版本"],
		values["分辨率"],
		values["帧率"],
		values["片源平台"],
		values["媒介"],
		values["HDR格式"],
		values["视频编码"],
		values["视频格式"],
		values["色深"],
		values["音频编码"],
	}
	if platformInTitleZone {
		candidates[4] = ""
	}
	for _, cand := range candidates {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			continue
		}
		// 必须按独立 token 匹配：朴素子串查找会让短 token 命中剧名单词内部，
		// 如 `片源平台=GER` 命中 `Daggers` 的后缀，techStart 被提前到 `Dag` 之后。
		if idx := findStandaloneTokenIndexFold(upper, strings.ToUpper(cand)); idx >= 0 {
			techStart = minInt(techStart, idx)
		}
	}
	// 兜底：如果找到分辨率，仍然取其位置作为潜在切分点
	if idx := reResolutionTok.FindStringIndex(trimmed); idx != nil {
		techStart = minInt(techStart, idx[0])
	}
	if techStart < 0 || techStart > len(trimmed) {
		techStart = len(trimmed)
	}
	if platformInTitleZone {
		values["片源平台"] = ""
	}

	titleZone := strings.TrimSpace(trimmed[:techStart])
	techZone := strings.TrimSpace(trimmed[techStart:])

	mainTitle := strings.TrimSpace(reTechSplit.ReplaceAllString(titleZone, " "))

	// 识别到的标签集合，用于从 techZone 中移除后得到“无法识别”。
	found := make([]string, 0, 12)
	if v := strings.TrimSpace(values["分辨率"]); v != "" {
		found = append(found, v)
	}
	if strings.Contains(strings.ToUpper(titlePart), "UHD") {
		found = append(found, "UHD")
	}
	if tok := PreferredBlurayTokenFromTitle(titlePart); tok != "" {
		found = append(found, tok)
	}
	if strings.Contains(strings.ToUpper(titlePart), "REMUX") {
		found = append(found, "REMUX")
	}
	if strings.Contains(strings.ToUpper(titlePart), "WEB-DL") || strings.Contains(strings.ToUpper(titlePart), "WEBDL") {
		found = append(found, "WEB-DL")
	} else if strings.Contains(strings.ToUpper(titlePart), "WEBRIP") {
		found = append(found, "WEBRip")
	}
	if match := strings.TrimSpace(reBDRipToken.FindString(titlePart)); match != "" {
		// BDRip 兼容变体（BDrip/BD-Rip/BD Rip）统一从“无法识别”清理集合中移除。
		found = append(found, match, "BDRip", "BD-Rip", "BD Rip", "BDrip")
	}
	if v := strings.TrimSpace(values["媒介"]); v != "" {
		found = append(found, mediumCleanupTags(v)...)
	}
	if v := strings.TrimSpace(values["剧集状态"]); v != "" {
		found = append(found, v)
	}
	if v := strings.TrimSpace(values["发布版本"]); v != "" {
		found = append(found, v)
	}
	if v := strings.TrimSpace(values["片源平台"]); v != "" {
		found = append(found, v)
	}
	if v := strings.TrimSpace(values["HDR格式"]); v != "" {
		found = append(found, hdrCleanupTags(v)...)
	}
	if v := strings.TrimSpace(values["视频格式"]); v != "" {
		found = append(found, v)
	}
	if v := strings.TrimSpace(values["色深"]); v != "" {
		found = append(found, v)
	}
	if v := strings.TrimSpace(values["帧率"]); v != "" {
		found = append(found, v)
	}
	if v := strings.TrimSpace(values["视频编码"]); v != "" {
		found = append(found, videoCodecCleanupTags(v)...)
	}
	if v := strings.TrimSpace(values["音频编码"]); v != "" {
		// 对齐 Python：清理“无法识别”时优先移除完整音频标签，并补充声道/Atmos/音轨数 token。
		found = append(found, audioCleanupTags(v)...)
	}

	// 先移除长标签，避免短标签破坏长标签的结构（对齐 Python sorted(..., key=len, reverse=True)）。
	sort.Slice(found, func(i, j int) bool { return len(found[i]) > len(found[j]) })

	cleaned := techZone
	for _, tag := range found {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		// 片源平台 token 可能包含非单词字符（例如 Apple TV+ / AMC+），这里用更稳健的边界规则移除。
		// 同理任何首/尾为非单词字符的标签（如 HDR10+ 的 `+`）都不能用 `\b`：
		// `\b` 只识别 ASCII 单词字符边界，`+` 与紧随的空格之间没有边界，
		// 导致 `\bHDR10\+\b` 永远匹配不到，已识别成 HDR 格式的 HDR10+ 仍残留进「无法识别」。
		var compiled *regexp.Regexp
		if strings.EqualFold(tag, strings.TrimSpace(values["片源平台"])) || tagHasNonWordEdge(tag) {
			compiled = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(tag) + `(?:$|[^\p{L}\p{N}_])`)
		} else {
			// Go regexp (RE2) 不支持 lookahead，这里用 \b...\b 近似 Python 的 \b...(?!\w) 行为。
			compiled = regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(tag) + `\b`)
		}
		cleaned = compiled.ReplaceAllString(cleaned, " ")
	}

	remains := reTechSplit.Split(cleaned, -1)
	uniq := make(map[string]struct{}, 8)
	out := make([]string, 0, 8)
	for _, item := range remains {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := uniq[item]; ok {
			continue
		}
		uniq[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	return mainTitle, strings.TrimSpace(strings.Join(out, " "))
}

func audioCleanupTags(audio string) []string {
	trimmed := strings.TrimSpace(audio)
	if trimmed == "" {
		return nil
	}

	seen := make(map[string]struct{}, 8)
	out := make([]string, 0, 8)
	appendTag := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return
		}
		if _, ok := seen[tag]; ok {
			return
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}

	appendTag(trimmed)

	codecPatterns := []string{
		"DTS-HD MA",
		"DTS-HD HR",
		"DTS:X",
		"TrueHD",
		"DTS",
		"DDP",
		"DD",
		"AC3",
		"FLAC",
		"AAC",
		"LPCM",
		"AV3A",
		"ALAC",
		"APE",
		"WAV",
		"OGG",
		"DSD",
		"Opus",
		"MP3",
		"Dual",
	}
	upper := strings.ToUpper(trimmed)
	matchedCodec := ""
	for _, codec := range codecPatterns {
		if strings.Contains(upper, strings.ToUpper(codec)) {
			appendTag(codec)
			matchedCodec = codec
			break
		}
	}

	channelRe := regexp.MustCompile(`(?i)\b(\d{1,2}\.\d(?:\.\d+)?)\b`)
	channelMatches := channelRe.FindAllStringSubmatch(trimmed, -1)
	for _, match := range channelMatches {
		if len(match) >= 2 {
			appendTag(match[1])
		}
	}

	// 标题里同一编码常用无空格 / 点号写法（`DTS-HDMA` / `DTS-HD.MA`），与组件值（`DTS-HD MA`）字面量不等，
	// 仅按字面量移除会残留进「无法识别」（2026-10-10 实测，标题 `... Blu-ray DTS-HDMA5.1-52pt`）。
	for _, variant := range audioCodecSeparatorVariants(matchedCodec) {
		appendTag(variant)
	}
	// 编码与声道完全粘连（`DTS-HDMA5.1`）时，编码、声道各自的标签都缺 `\b` 边界，需整体移除。
	if matchedCodec != "" && len(channelMatches) > 0 && len(channelMatches[0]) >= 2 {
		channel := channelMatches[0][1]
		appendTag(strings.ReplaceAll(matchedCodec, " ", "") + channel)                            // DTS-HDMA5.1
		appendTag(strings.NewReplacer("-", "", " ", "", ".", "").Replace(matchedCodec) + channel) // DTSHDMA5.1
	}

	if strings.Contains(upper, "ATMOS") {
		appendTag("Atmos")
	}

	audioCountRe := regexp.MustCompile(`(?i)\b(\d+\s*Audios?)\b`)
	audioCountMatches := audioCountRe.FindAllStringSubmatch(trimmed, -1)
	for _, match := range audioCountMatches {
		if len(match) < 2 {
			continue
		}
		appendTag(match[1])
		appendTag(strings.ReplaceAll(match[1], " ", ""))
	}

	return out
}

// audioCodecSeparatorVariants 返回音频编码在标题里的分隔符变体（无空格 / 点号写法）。
// 参数/返回：codec 为组件里的标准展示名（如 `DTS-HD MA`）；无已知变体时返回 nil。
// 失败场景：codec 不在已知列表时返回 nil。
// 副作用：无。
func audioCodecSeparatorVariants(codec string) []string {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "DTS-HD MA":
		// `XLL` 是 MediaInfo/部分标题对 DTS-HD MA 的写法（DTS:X 才是 `DTS XLL X`）。
		return []string{"DTS-HDMA", "DTSHDMA", "DTS-HD.MA", "DTS.HD.MA", "DTS XLL", "DTSXLL", "DTS.XLL", "DTS-XLL"}
	case "DTS-HD HR":
		return []string{"DTS-HDHR", "DTSHDHR", "DTS-HD.HR", "DTS.HD.HR"}
	}
	return nil
}

func mediumCleanupTags(medium string) []string {
	trimmed := strings.TrimSpace(medium)
	if trimmed == "" {
		return nil
	}

	seen := make(map[string]struct{}, 10)
	out := make([]string, 0, 10)
	appendTag := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return
		}
		key := strings.ToUpper(tag)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, tag)
	}

	appendTag(trimmed)
	for _, token := range strings.Fields(trimmed) {
		appendTag(token)
	}

	switch {
	case regexp.MustCompile(`(?i)\bUHDTV\b`).FindStringIndex(trimmed) != nil:
		appendTag("UHDTV")
	case regexp.MustCompile(`(?i)\bHDTV\b`).FindStringIndex(trimmed) != nil:
		appendTag("HDTV")
	}

	if regexp.MustCompile(`(?i)\bBlu[-\s]?ray\b`).FindStringIndex(trimmed) != nil {
		appendTag("Blu-ray")
		appendTag("BluRay")
		appendTag("BLURAY")
	}
	if regexp.MustCompile(`(?i)\bTV[-\s]?Rip\b`).FindStringIndex(trimmed) != nil {
		appendTag("TVRip")
		appendTag("TV-Rip")
		appendTag("TV Rip")
	}
	if regexp.MustCompile(`(?i)\bDVD[-\s]?Rip\b`).FindStringIndex(trimmed) != nil {
		appendTag("DVDRip")
		appendTag("DVD-Rip")
		appendTag("DVD Rip")
	}
	if regexp.MustCompile(`(?i)\bDVD(?:5|9)\b`).FindStringIndex(trimmed) != nil {
		appendTag("DVD5")
		appendTag("DVD9")
	}
	if regexp.MustCompile(`(?i)\bWEB[-\s]?DL\b`).FindStringIndex(trimmed) != nil {
		appendTag("WEB-DL")
		appendTag("WEBDL")
	}
	if regexp.MustCompile(`(?i)\bWEBRIP\b`).FindStringIndex(trimmed) != nil {
		appendTag("WEBRip")
		appendTag("WEBRIP")
	}
	if regexp.MustCompile(`(?i)\bBD[-\s]?Rip\b`).FindStringIndex(trimmed) != nil {
		appendTag("BDRip")
		appendTag("BD-Rip")
		appendTag("BD Rip")
	}

	return out
}

func videoCodecCleanupTags(codec string) []string {
	trimmed := strings.TrimSpace(codec)
	if trimmed == "" {
		return nil
	}

	seen := make(map[string]struct{}, 5)
	out := make([]string, 0, 5)
	appendTag := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return
		}
		key := strings.ToUpper(tag)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, tag)
	}

	switch detectVideoCodecFamily(trimmed) {
	case "h265":
		for _, tag := range []string{trimmed, "HEVC", "H.265", "H265", "x265"} {
			appendTag(tag)
		}
	case "h264":
		for _, tag := range []string{trimmed, "AVC", "H.264", "H264", "x264"} {
			appendTag(tag)
		}
	default:
		appendTag(trimmed)
		switch {
		case strings.EqualFold(trimmed, "VP9"):
			appendTag("VP9")
		case strings.EqualFold(trimmed, "AVS2"):
			appendTag("AVS2")
		}
	}

	return out
}

func splitTitleAndTeam(title string, releaseGroup string) (string, string) {
	mainTitle, team := splitTitleAndTeamPythonish(title, releaseGroup)
	return strings.TrimSpace(mainTitle), strings.TrimSpace(parser.NormalizeTeamLabel(team))
}

func isSpaceSeparatedReleaseGroup(group string) bool {
	switch strings.TrimSpace(group) {
	case "MNHD-FRDS", "mUHD-FRDS", "￡cXcY-FRDS":
		return true
	default:
		return false
	}
}

// appendReleaseVersionToken 把新的版本/剪辑 token 合并进「发布版本」，按大小写不敏感去重。
func appendReleaseVersionToken(existing string, token string) string {
	existing = strings.TrimSpace(existing)
	token = strings.TrimSpace(token)
	if token == "" {
		return existing
	}
	if existing == "" {
		return token
	}
	parts := strings.Fields(existing)
	for _, part := range parts {
		if strings.EqualFold(part, token) {
			return existing
		}
	}
	return strings.TrimSpace(existing + " " + token)
}

func extractCompletionStatusFromTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return ""
	}
	// 对齐 Python：仅提取 Complete/COMPLETE，并返回命中的原始文本，不做本地化翻译。
	re := regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(Complete)(?:$|[^\p{L}\p{N}_])`)
	match := re.FindStringSubmatch(title)
	if len(match) >= 2 {
		return match[1]
	}
	return ""
}

func extractReleaseVersionFromTitle(title string) string {
	pairs := []struct {
		pattern *regexp.Regexp
		label   string
	}{
		{regexp.MustCompile(`(?i)\bREPACK\b`), "REPACK"},
		{regexp.MustCompile(`(?i)\bRERIP\b`), "RERIP"},
		{regexp.MustCompile(`(?i)\bPROPER\b`), "PROPER"},
		{regexp.MustCompile(`(?i)\bREPOST\b`), "REPOST"},
		{regexp.MustCompile(`(?i)\bEXTENDED\b`), "Extended"},
		{regexp.MustCompile(`(?i)\bUNCUT\b`), "Uncut"},
		{regexp.MustCompile(`(?i)\bHYBRID\b`), "Hybrid"},
		{regexp.MustCompile(`(?i)\bIMAX\b`), "IMAX"},
		{regexp.MustCompile(`(?i)\bREMASTER(?:ED)?\b`), "Remastered"},
		{regexp.MustCompile(`(?i)DIRECTOR['’]?S?\s*CUT`), "Director's Cut"},
		{regexp.MustCompile(`(?i)\bV\d+\b`), strings.ToUpper(strings.TrimSpace(regexp.MustCompile(`(?i)\bV\d+\b`).FindString(title)))},
	}
	parts := make([]string, 0, 2)
	for _, pair := range pairs {
		if pair.pattern.MatchString(title) && strings.TrimSpace(pair.label) != "" {
			parts = append(parts, pair.label)
		}
	}
	return strings.Join(parts, " ")
}

func extractCutVersionAndRemove(title string) (string, string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "", title
	}

	// 对齐 Python 的 cut_version_pattern（不求每个别名都完全一致，但覆盖主要变体）。
	re := regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(Theatrical[\s\.]?Cut|Directors?[\s\.]?Cut|DC|Extended(?:[\s\.]?(?:Cut|Edition))?|Final[\s\.]?Cut|Anniversary[\s\.]?Edition|Restored|Remastered|Criterion[\s\.]?(?:Edition|Collection)|Ultimate[\s\.]?Cut|IMAX[\s\.]?Edition|Unrated(?:[\s\.]?Cut)?)(?:$|[^\p{L}\p{N}_])`)
	m := re.FindStringSubmatchIndex(trimmed)
	if m == nil || len(m) < 4 {
		return "", title
	}

	raw := strings.TrimSpace(trimmed[m[2]:m[3]])
	if raw == "" {
		return "", title
	}

	normalized := regexp.MustCompile(`[\s\.]+`).ReplaceAllString(raw, " ")
	updated := strings.TrimSpace(trimmed[:m[0]] + " " + trimmed[m[1]:])
	updated = strings.Join(strings.Fields(updated), " ")
	return strings.TrimSpace(normalized), updated
}

// extractQualityModifierFromTitle 提取会与媒介连写成复合媒介的质量修饰符。
//
// 只收录真正构成「媒介形态」的修饰：MAXPLUS / MiniBD / Remux（如 BluRay Remux、UHD MiniBD）。
// ⚠️ 高帧率（HFR）、HQ 属于画质属性而不是媒介来源，**不能拼进媒介**——
// 否则 "…WEB-DL…HFR…" 会被拼成「WEB-DL HFR」，媒介组件显示错误。
// HFR 由标签承载（见 tagging：MediaInfo 帧率判定补「高帧率」）。
func extractQualityModifierFromTitle(title string) string {
	upper := strings.ToUpper(title)
	switch {
	case strings.Contains(upper, "MAXPLUS"):
		return "MAXPLUS"
	case strings.Contains(upper, "MINIBD"):
		return "MiniBD"
	case strings.Contains(upper, "REMUX"):
		return "Remux"
	default:
		return ""
	}
}

func extractResolutionFromTitle(title string) string {
	re := regexp.MustCompile(`(?i)\b(4320p|8k|2160p|4k|1080p|1080i|720p|480p)\b`)
	match := strings.TrimSpace(re.FindString(title))
	if match == "" {
		return ""
	}
	// 对齐 Python：保持标题中匹配到的原始分辨率 token（如 4K 保持 4K，不转换为 2160P）。
	return match
}

func normalizeVideoCodecByMedium(values map[string]string, mediaInfo string) {
	if values == nil {
		return
	}

	medium := strings.TrimSpace(values["媒介"])
	if medium == "" {
		return
	}
	sourceType := classifySourceFromMedium(medium)
	if sourceType == "" {
		return
	}

	current := strings.TrimSpace(values["视频编码"])
	family := detectVideoCodecFamily(current, mediaInfo)
	if family == "" {
		return
	}

	targetMap := map[string]map[string]string{
		"disc":  {"h264": "AVC", "h265": "HEVC"},
		"webdl": {"h264": "H.264", "h265": "H.265"},
		"rip":   {"h264": "x264", "h265": "x265"},
	}

	if target, ok := targetMap[sourceType]; ok {
		if codec, ok := target[family]; ok && strings.TrimSpace(codec) != "" {
			values["视频编码"] = codec
		}
	}
}

// PreferExplicitTitleMedium 在当前媒介为空、其他或压制时，优先采用标题中明确识别出的媒介。
// 参数/返回：currentMedium 为已有标准媒介键；title 与 mediaInfo 用于提取标题中的明确媒介；返回修正后的媒介键。
// 失败场景：标题无法识别出明确媒介时保留 currentMedium。
// 副作用：无。
func PreferExplicitTitleMedium(currentMedium, title, mediaInfo string) string {
	current := strings.TrimSpace(currentMedium)

	// 标题显式声明 WEB-DL/WEBDL 时，媒介强制为 WEB-DL。
	// 即便来源站点把媒介判成 Encode（例如 WEB-DL 源被 x264 重新编码，mediainfo 出现 x264 编码参数），
	// 也以标题声明的源为准，避免媒介被误判为压制。此规则优先级高于 weak 判断，可覆盖 medium.encode / medium.encode_1080p 等非空媒介。
	if titleDeclaresWebDL(title) {
		return "medium.webdl"
	}

	if !isWeakMediumValue(current) {
		return current
	}

	inferred := parser.InferStandardizedValues(strings.TrimSpace(title), strings.TrimSpace(mediaInfo), "")
	if medium := strings.TrimSpace(inferred["medium"]); medium != "" {
		return medium
	}
	return current
}

// titleDeclaresWebDL 判断标题是否显式声明了 WEB-DL 源（兼容 WEB-DL / WEBDL 写法，与 extractMediumPythonish 保持一致）。
func titleDeclaresWebDL(title string) bool {
	upper := strings.ToUpper(strings.TrimSpace(title))
	return strings.Contains(upper, "WEB-DL") || strings.Contains(upper, "WEBDL")
}

func isWeakMediumValue(medium string) bool {
	switch strings.ToLower(strings.TrimSpace(medium)) {
	case "", "medium.other", "medium.encode", "encode", "other":
		return true
	default:
		return false
	}
}

func detectVideoCodecFamily(candidates ...string) string {
	combined := strings.Join(candidates, " ")
	combined = strings.TrimSpace(combined)
	if combined == "" {
		return ""
	}

	reH265 := regexp.MustCompile(`(?i)\b(HEVC|x265|H\s*\.?\s*265)\b`)
	reH264 := regexp.MustCompile(`(?i)\b(AVC|x264|H\s*\.?\s*264)\b`)

	hasH265 := reH265.FindStringIndex(combined) != nil
	hasH264 := reH264.FindStringIndex(combined) != nil

	if hasH265 && !hasH264 {
		return "h265"
	}
	if hasH264 && !hasH265 {
		return "h264"
	}
	return ""
}

func classifySourceFromMedium(medium string) string {
	if strings.TrimSpace(medium) == "" {
		return ""
	}
	m := medium

	if regexp.MustCompile(`(?i)\bWEB[-\s]?DL\b`).FindStringIndex(m) != nil {
		return "webdl"
	}
	if regexp.MustCompile(`(?i)\b(?:UHDTV|HDTV)\b`).FindStringIndex(m) != nil {
		return "webdl"
	}
	if regexp.MustCompile(`(?i)\bTV[-\s]?RIP\b`).FindStringIndex(m) != nil {
		return "rip"
	}
	if regexp.MustCompile(`(?i)\bDVD[-\s]?RIP\b`).FindStringIndex(m) != nil {
		return "rip"
	}
	if regexp.MustCompile(`(?i)\bRemux\b`).FindStringIndex(m) != nil {
		return "disc"
	}
	// Python 约定：BluRay 视为压制
	if regexp.MustCompile(`(?i)\bBluRay\b`).FindStringIndex(m) != nil {
		return "rip"
	}
	if regexp.MustCompile(`(?i)rip`).FindStringIndex(m) != nil {
		return "rip"
	}
	// 盘源（Blu-ray / UHD Blu-ray 等）
	if regexp.MustCompile(`(?i)\b(UHD\s*Blu[-\s]ray|Blu[-\s]ray)\b`).FindStringIndex(m) != nil {
		return "disc"
	}

	return ""
}

func extractSourcePlatformFromTitle(title string, releaseGroup string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}

	searchText := trimmed

	// Python 对 source_platform 做了位置限制：当标题存在年份时，仅在年份/分辨率之后的技术标签区域提取。
	if loc := reYearToken.FindStringSubmatchIndex(trimmed); loc != nil {
		techStart := loc[1]
		if resLoc := reResolutionTok.FindStringIndex(trimmed); resLoc != nil && resLoc[1] < techStart {
			techStart = resLoc[1]
		}
		if techStart >= 0 && techStart <= len(trimmed) {
			searchText = trimmed[techStart:]
		}
	}

	searchText = maskAudioMAForSourcePlatform(searchText)

	releaseGroupKeywords := splitReleaseGroupKeywords(releaseGroup)

	matches := reSourcePlatformBoundary.FindAllStringSubmatchIndex(searchText, -1)
	for _, m := range matches {
		if len(m) < 4 {
			continue
		}
		value := strings.TrimSpace(searchText[m[2]:m[3]])
		if value == "" {
			continue
		}
		if isReleaseGroupKeyword(value, releaseGroupKeywords) {
			continue
		}
		return value
	}

	return ""
}

func maskAudioMAForSourcePlatform(text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	// 避免把音频的 “DTS-HD MA” 中的 MA 误识别为片源平台 token（MA）。
	return reAudioDTSHDMA.ReplaceAllString(text, "DTS-HD")
}

func splitReleaseGroupKeywords(releaseGroup string) []string {
	releaseGroup = strings.TrimSpace(releaseGroup)
	if releaseGroup == "" {
		return nil
	}
	parts := reReleaseGroupSplit.Split(releaseGroup, -1)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func isReleaseGroupKeyword(value string, keywords []string) bool {
	if value == "" || len(keywords) == 0 {
		return false
	}
	for _, kw := range keywords {
		if strings.EqualFold(value, kw) {
			return true
		}
	}
	return false
}

func extractVideoCodecFromTitle(title string) string {
	upper := strings.ToUpper(title)
	switch {
	case strings.Contains(upper, "AV1"):
		return "AV1"
	case strings.Contains(upper, "VP9"), strings.Contains(upper, "VP8"):
		return "VP9"
	case strings.Contains(upper, "AVS2"):
		return "AVS2"
	case strings.Contains(upper, "X265"):
		return "x265"
	case strings.Contains(upper, "H.265"), strings.Contains(upper, "H265"), strings.Contains(upper, "HEVC"):
		return "HEVC"
	case strings.Contains(upper, "X264"):
		return "x264"
	case strings.Contains(upper, "H.264"), strings.Contains(upper, "H264"), strings.Contains(upper, "AVC"):
		return "AVC"
	case strings.Contains(upper, "VC-1"), strings.Contains(upper, "VC1"):
		return "VC-1"
	case strings.Contains(upper, "MPEG-2"):
		return "MPEG-2"
	default:
		return ""
	}
}

func extractVideoFormatFromTitle(title string) string {
	upper := strings.ToUpper(title)
	switch {
	case strings.Contains(upper, "3D"):
		return "3D"
	case strings.Contains(upper, "HSBS"):
		return "HSBS"
	default:
		return ""
	}
}

func extractHDRFormatFromTitle(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}

	matches := findHDRTitleTokens(trimmed)
	if len(matches) == 0 {
		return ""
	}

	hasDoVi := false
	hasHDR10Plus := false
	hasHDR := false
	hasHLG := false
	hasVivid := false
	hasSDR := false
	for _, item := range matches {
		switch strings.ToUpper(strings.TrimSpace(item)) {
		case "DOLBY VISION", "DOVI", "DV":
			hasDoVi = true
		case "HDR10+":
			hasHDR10Plus = true
		case "HDR10", "HDR":
			hasHDR = true
		case "HLG":
			hasHLG = true
		case "HDRVIVID", "VIVID":
			hasVivid = true
		case "SDR":
			hasSDR = true
		}
	}

	switch {
	case hasDoVi && hasHDR10Plus:
		return "DoVi HDR10+"
	case hasDoVi && hasHDR:
		return "DoVi HDR"
	case hasDoVi:
		return "DoVi"
	case hasHDR10Plus:
		return "HDR10+"
	case hasVivid:
		return "HDR Vivid"
	case hasHDR:
		return "HDR"
	case hasHLG:
		return "HLG"
	case hasSDR:
		return "SDR"
	default:
		return ""
	}
}

func hdrCleanupTags(hdr string) []string {
	trimmed := strings.TrimSpace(hdr)
	if trimmed == "" {
		return nil
	}

	seen := make(map[string]struct{}, 8)
	out := make([]string, 0, 8)
	appendTag := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return
		}
		key := strings.ToUpper(tag)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, tag)
	}

	appendTag(trimmed)
	for _, alias := range hdrCleanupAliases(trimmed) {
		appendTag(alias)
	}
	matches := findHDRTitleTokens(trimmed)
	for _, item := range matches {
		appendTag(item)
	}

	return out
}

func hdrCleanupAliases(hdr string) []string {
	upper := strings.ToUpper(strings.TrimSpace(hdr))
	if upper == "" {
		return nil
	}

	aliases := make([]string, 0, 6)
	switch {
	case strings.Contains(upper, "DOVI") && strings.Contains(upper, "HDR10+"):
		aliases = append(aliases, "DoVi", "DV", "Dolby Vision", "HDR10+", "HDR")
	case strings.Contains(upper, "DOVI") && strings.Contains(upper, "HDR"):
		aliases = append(aliases, "DoVi", "DV", "Dolby Vision", "HDR10", "HDR")
	case strings.Contains(upper, "DOVI"):
		aliases = append(aliases, "DoVi", "DV", "Dolby Vision")
	case strings.Contains(upper, "HDR10+"):
		aliases = append(aliases, "HDR10+", "HDR")
	case strings.Contains(upper, "VIVID"):
		aliases = append(aliases, "HDRVivid", "Vivid")
	case strings.Contains(upper, "HDR"):
		aliases = append(aliases, "HDR10", "HDR")
	case strings.Contains(upper, "HLG"):
		aliases = append(aliases, "HLG")
	case strings.Contains(upper, "SDR"):
		aliases = append(aliases, "SDR")
	}
	return aliases
}

func findHDRTitleTokens(text string) []string {
	indexes := reHDRTitleToken.FindAllStringIndex(text, -1)
	if len(indexes) == 0 {
		return nil
	}

	matches := make([]string, 0, len(indexes))
	for _, loc := range indexes {
		if len(loc) < 2 {
			continue
		}
		start, end := loc[0], loc[1]
		if !isHDRTitleTokenBoundary(text, start, end) {
			continue
		}
		value := strings.TrimSpace(text[start:end])
		if value == "" {
			continue
		}
		matches = append(matches, value)
	}
	return matches
}

func isHDRTitleTokenBoundary(text string, start int, end int) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(text[:start])
		if isHDRTitleWordRune(prev) {
			return false
		}
	}
	if end < len(text) {
		next, _ := utf8.DecodeRuneInString(text[end:])
		if isHDRTitleWordRune(next) {
			return false
		}
	}
	return true
}

func isHDRTitleWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func extractBitDepthFromTitle(title string) string {
	re := regexp.MustCompile(`(?i)\b(8|10|12|16|24)\s*bits?\b`)
	match := re.FindStringSubmatch(title)
	if len(match) >= 2 {
		return match[1] + "bit"
	}
	return ""
}

func extractFrameRateFromTitle(title string) string {
	re := regexp.MustCompile(`(?i)\b(\d{2,3}(?:\.\d+)?)\s*FPS\b`)
	match := re.FindStringSubmatch(title)
	if len(match) >= 2 {
		return strings.TrimSpace(match[1]) + "fps"
	}
	return ""
}

// normalizeTitleVideoCodecTokens 对齐 Python：修复视频编码 token 中缺少点号的情况。
// 典型场景：H264 -> H.264、H 264 -> H.264、H265 -> H.265、H 265 -> H.265。
var (
	reVideoCodecH265 = regexp.MustCompile(`(?i)\bH\s*[\s.]?\s*265\b`)
	reVideoCodecH264 = regexp.MustCompile(`(?i)\bH\s*[\s.]?\s*264\b`)
)

func normalizeTitleVideoCodecTokens(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return title
	}
	out := reVideoCodecH265.ReplaceAllString(trimmed, "H.265")
	out = reVideoCodecH264.ReplaceAllString(out, "H.264")
	return out
}

func normalizeTitleAudioTokens(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return title
	}

	out := trimmed
	out = strings.ReplaceAll(out, "。", ".")
	out = strings.ReplaceAll(out, "．", ".")

	// 对齐 Python：先做 codec token 的文本标准化，再修复声道/Atmos/音轨数的缺空格问题。
	// 典型场景：DTS-HDMA 2.0（缺少 DTS-HD 与 MA 之间空格）会导致音频编码被误判为 DTS 2.0，剩余 -HDMA 无法识别。
	codecStandardizationRules := []struct {
		pattern     *regexp.Regexp
		replacement string
	}{
		{regexp.MustCompile(`(?i)\bDTS[-\s\.]*HD[-\s\.]*MA\b`), "DTS-HD MA"},
		{regexp.MustCompile(`(?i)\bDTS[-\s\.]*HD[-\s\.]*HR\b`), "DTS-HD HR"},
		{regexp.MustCompile(`(?i)\bTrue[-\s\.]*HD\b`), "TrueHD"},
		{regexp.MustCompile(`(?i)\bDTS[-\s\.]*X\b`), "DTS:X"},
		{regexp.MustCompile(`(?i)\bDTS\s*X\b`), "DTS:X"},
		{regexp.MustCompile(`(?i)\bE[-\s\.]*AC[-\s\.]*3\b`), "DDP"},
		// 对齐 Python：DD+ 等价于 DDP（E-AC-3），这里统一输出 DDP，且兼容全角加号等变体。
		{regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])DD\s*[\+＋﹢]([^\p{L}\p{N}_]|$)`), "${1}DDP${2}"},
		{regexp.MustCompile(`(?i)\bAC[-\s\.]*3\b`), "DD"},
		{regexp.MustCompile(`(?i)\bLPCM\s*/\s*PCM\b`), "LPCM"},
	}
	for _, rule := range codecStandardizationRules {
		out = rule.pattern.ReplaceAllString(out, rule.replacement)
	}

	// 对齐 Python：修复音频标签中常见的缺空格/缺小数点/单复数问题（避免影响其他字段提取）。
	audioKeywords := `DTS[-\s\.]*HD[-\s\.]*MA|DTS[-\s\.]*HD[-\s\.]*HR|DTS[-\s\.]*HD|DTS[:\-\s\.]*X|DTS|TRUEHD|DDP|DD\+|DD|E[-\s]?AC[-\s]?3|AC[-\s]?3|AC3|FLAC|AAC|LPCM|PCM|OPUS|MP3`

	// 修复 "DDP 5 1" -> "DDP 5.1" 这类空格分隔声道格式。
	reSpaceDecimal := regexp.MustCompile(`(?i)\b(` + audioKeywords + `)\b\s*(\d)\s*(\d)\b`)
	out = reSpaceDecimal.ReplaceAllString(out, `$1 $2.$3`)

	// 修复 "FLAC5.1" / "TrueHD7.1.4" -> "FLAC 5.1" / "TrueHD 7.1.4" 这类缺空格粘连。
	reGlueChannel := regexp.MustCompile(`(?i)\b(` + audioKeywords + `)(\d{1,2}(?:\.\d)+)\b`)
	out = reGlueChannel.ReplaceAllString(out, `$1 $2`)

	// 修复 "Atmos7.1" / "X7.1.4" -> "Atmos 7.1" / "X 7.1.4"。
	reAtmosGlue := regexp.MustCompile(`(?i)\b(Atmos|X)(\d{1,2}(?:\.\d)+)\b`)
	out = reAtmosGlue.ReplaceAllString(out, `$1 $2`)

	// 修复 "3Audio" -> "3Audios"。
	reAudioCountSingular := regexp.MustCompile(`(?i)\b(\d+)Audio\b`)
	out = reAudioCountSingular.ReplaceAllString(out, `$1Audios`)

	out = strings.Join(strings.Fields(out), " ")
	return strings.TrimSpace(out)
}

func extractAudioFromTitle(title string) string {
	upper := strings.ToUpper(title)
	audioCodec := ""
	audioCodecPos := -1
	// audioTokenEnd 为命中音频编码 token 的结束位置；DTS 家族由 extract.DTSAudioCodecKeySpan 给出，
	// 用于修正「token 长度与标题实际写法不一致」导致的声道搜索起点偏移（如 `DTS-HDMA5.1`）。
	audioTokenEnd := -1
	switch {
	case strings.Contains(upper, "TRUEHD"):
		audioCodec = "TrueHD"
		audioCodecPos = strings.Index(upper, "TRUEHD")
	case strings.Contains(upper, "DTS"):
		// DTS 家族统一走 extract.DTSAudioCodecKeySpan（与标准值/抓取链路同源），避免第二套口径：
		// 兼容 `DTS-HDMA` / `DTSHDMA` / `DTS-HD.MA` 等无空格写法，并防止把 `DTS XLL`
		//（MediaInfo 对 DTS-HD MA 的 Format 写法）误判成 DTS:X。
		key, start, end := parser.DTSAudioCodecKeySpan(title)
		switch key {
		case "audio.dtsx":
			audioCodec = "DTS:X"
		case "audio.dts_hd_hr":
			audioCodec = "DTS-HD HR"
		case "audio.dts_hd_ma":
			audioCodec = "DTS-HD MA"
		default:
			audioCodec = "DTS"
		}
		audioCodecPos = start
		audioTokenEnd = end
	case strings.Contains(upper, "E-AC-3"), strings.Contains(upper, "DDP"), strings.Contains(upper, "DD+"), strings.Contains(upper, "DD＋"), strings.Contains(upper, "DD﹢"):
		audioCodec = "DDP"
		// 查找 DDP 或 DD+ 的位置
		if idx := strings.Index(upper, "DDP"); idx >= 0 {
			audioCodecPos = idx
		} else if idx := strings.Index(upper, "DD+"); idx >= 0 {
			audioCodecPos = idx
		} else if idx := strings.Index(upper, "DD＋"); idx >= 0 {
			audioCodecPos = idx
		} else if idx := strings.Index(upper, "DD﹢"); idx >= 0 {
			audioCodecPos = idx
		} else if idx := strings.Index(upper, "E-AC-3"); idx >= 0 {
			audioCodecPos = idx
		}
	case reAudioCodecDD.MatchString(title), strings.Contains(upper, "AC-3"), strings.Contains(upper, "AC3"):
		audioCodec = "DD"
		if idx := reAudioCodecDD.FindStringIndex(title); idx != nil {
			audioCodecPos = idx[0]
		} else if idx := strings.Index(upper, "AC-3"); idx >= 0 {
			audioCodecPos = idx
		} else {
			audioCodecPos = strings.Index(upper, "AC3")
		}
	case strings.Contains(upper, "FLAC"):
		audioCodec = "FLAC"
		audioCodecPos = strings.Index(upper, "FLAC")
	case strings.Contains(upper, "AAC"):
		audioCodec = "AAC"
		audioCodecPos = strings.Index(upper, "AAC")
	case strings.Contains(upper, "AV3A"):
		audioCodec = "AV3A"
		audioCodecPos = strings.Index(upper, "AV3A")
	case strings.Contains(upper, "ALAC"):
		audioCodec = "ALAC"
		audioCodecPos = strings.Index(upper, "ALAC")
	case strings.Contains(upper, "APE"):
		audioCodec = "APE"
		audioCodecPos = strings.Index(upper, "APE")
	case strings.Contains(upper, "WAV"):
		audioCodec = "WAV"
		audioCodecPos = strings.Index(upper, "WAV")
	case strings.Contains(upper, "OGG"):
		audioCodec = "OGG"
		audioCodecPos = strings.Index(upper, "OGG")
	case strings.Contains(upper, "DSD"):
		audioCodec = "DSD"
		audioCodecPos = strings.Index(upper, "DSD")
	case strings.Contains(upper, "LPCM"), strings.Contains(upper, "PCM"):
		audioCodec = "LPCM"
		if idx := strings.Index(upper, "LPCM"); idx >= 0 {
			audioCodecPos = idx
		} else {
			audioCodecPos = strings.Index(upper, "PCM")
		}
	case strings.Contains(upper, "OPUS"):
		audioCodec = "Opus"
		audioCodecPos = strings.Index(upper, "OPUS")
	case strings.Contains(upper, "MP3"):
		audioCodec = "MP3"
		audioCodecPos = strings.Index(upper, "MP3")
	case strings.Contains(upper, "MP2"):
		audioCodec = "MP3"
		audioCodecPos = strings.Index(upper, "MP2")
	case strings.Contains(upper, "DUAL"):
		audioCodec = "Dual"
		audioCodecPos = strings.Index(upper, "DUAL")
	}
	if audioCodec == "" {
		return ""
	}

	parts := []string{audioCodec}
	channelRe := regexp.MustCompile(`(?i)\b(\d{1,2}\.\d(?:\.\d+)?)\b`)
	// 在音频编码之后搜索声道信息，避免误匹配标题中的版本号（如 "M3GAN 2.0"）
	searchStart := 0
	if audioTokenEnd >= 0 {
		// DTS 家族：用精确命中区间，兼容 `DTS-HDMA5.1` 这类 token 长度与实际写法不一致的情况。
		searchStart = audioTokenEnd
	} else if audioCodecPos >= 0 {
		searchStart = audioCodecPos + len(audioCodec)
	}
	if searchStart < len(title) {
		channelMatch := channelRe.FindStringSubmatch(title[searchStart:])
		if len(channelMatch) >= 2 {
			parts = append(parts, channelMatch[1])
		}
	}
	if strings.Contains(upper, "ATMOS") {
		parts = append(parts, "Atmos")
	}
	audioCountRe := regexp.MustCompile(`(?i)\b(\d+\s*Audios?)\b`)
	if audioCountMatch := audioCountRe.FindStringSubmatch(title); len(audioCountMatch) >= 2 {
		parts = append(parts, strings.ReplaceAll(audioCountMatch[1], " ", ""))
	}
	return strings.Join(parts, " ")
}

func buildOrderedTitleComponents(values map[string]string) []map[string]any {
	result := make([]map[string]any, 0, len(defaultTitleComponentKeys)+4)
	used := map[string]struct{}{}
	for _, key := range defaultTitleComponentKeys {
		result = append(result, map[string]any{
			"key":   key,
			"value": strings.TrimSpace(values[key]),
		})
		used[key] = struct{}{}
	}

	extras := make([]string, 0)
	for key := range values {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := used[key]; exists {
			continue
		}
		extras = append(extras, key)
	}
	sort.Strings(extras)
	for _, key := range extras {
		result = append(result, map[string]any{
			"key":   key,
			"value": strings.TrimSpace(values[key]),
		})
	}
	return result
}

// CompleteTitleComponents 补齐标题组件缺失值（主标题/制作组），并保证输出顺序稳定。
// 参数/返回：raw 为任意来源的 title_components；fallbackTitle 用于兜底拆解。
// 失败场景：raw 不合法时自动跳过坏数据并返回可用组件。
// 副作用：无。
func CompleteTitleComponents(raw []any, fallbackTitle string) []any {
	values := map[string]string{}
	for _, item := range raw {
		component, ok := item.(map[string]any)
		if !ok {
			continue
		}
		key := strings.TrimSpace(toStringSimple(component["key"], ""))
		if key == "" {
			continue
		}
		values[key] = strings.TrimSpace(toStringSimple(component["value"], ""))
	}

	mainTitle, team := splitTitleAndTeam(strings.TrimSpace(fallbackTitle), "")
	if strings.TrimSpace(values["主标题"]) == "" && mainTitle != "" {
		values["主标题"] = mainTitle
	}
	if strings.TrimSpace(values["制作组"]) == "" && team != "" {
		values["制作组"] = team
	}

	return MapTitleComponentsToAny(buildOrderedTitleComponents(values))
}

// MapTitleComponentsToAny 将 map 结构组件切片转成 []any，便于写入统一参数结构。
// 参数/返回：items 为结构化组件；返回同顺序的 []any。
// 失败场景：空输入返回空切片。
// 副作用：无。
func MapTitleComponentsToAny(items []map[string]any) []any {
	if len(items) == 0 {
		return []any{}
	}
	result := make([]any, 0, len(items))
	for _, item := range items {
		result = append(result, item)
	}
	return result
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func toStringSimple(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return fallback
		}
		return typed
	case fmt.Stringer:
		text := strings.TrimSpace(typed.String())
		if text == "" {
			return fallback
		}
		return text
	case []byte:
		text := strings.TrimSpace(string(typed))
		if text == "" {
			return fallback
		}
		return text
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%v", typed)
	default:
		text := strings.TrimSpace(fmt.Sprintf("%v", value))
		if text == "" || text == "<nil>" {
			return fallback
		}
		return text
	}
}
