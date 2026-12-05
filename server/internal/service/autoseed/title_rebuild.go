package autoseed

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"github.com/pt-nexus/server/internal/repository"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
	processingtitle "github.com/pt-nexus/server/internal/service/processing/title"
)

// 自动发种标题重建用到的简介行正则（PTGen/豆瓣格式：◎片　　名　xxx）。
// 用 \s* 兼容全角空格（U+3000）与不同数量的空格写法。
var (
	reAutoSeedOriginalNameLine = regexp.MustCompile(`(?im)^[◎❁]\s*(?:片|原)\s*名\s*[:：]?\s*(.+?)(?:\r?\n|$)`)
	reAutoSeedTranslatedLine   = regexp.MustCompile(`(?im)^[◎❁]\s*译\s*名\s*[:：]?\s*(.+?)(?:\r?\n|$)`)
	reAutoSeedLeadingHanTitle  = regexp.MustCompile(`(?s)^([\p{Han}·・]+)[\s\x{3000}]*([0-9A-Za-z].*)$`)
)

// 标准键 → 标题展示文本。仅覆盖标题重建会用到的几类，未命中的标准键原样返回空串（表示不覆盖）。
// 说明：不能直接拿标准键当标题文本（如 video.h265），标题里要写 H.265 / 2160p / Blu-ray。
var (
	autoSeedVideoCodecLabels = map[string]string{
		"video.h264":  "H.264",
		"video.h265":  "H.265",
		"video.x264":  "x264",
		"video.x265":  "x265",
		"video.av1":   "AV1",
		"video.vp9":   "VP9",
		"video.vc1":   "VC-1",
		"video.mpeg2": "MPEG-2",
		"video.avs2":  "AVS2",
		"video.avs3":  "AVS3",
	}
	autoSeedResolutionLabels = map[string]string{
		"resolution.r4320p": "4320p",
		"resolution.4320p":  "4320p",
		"resolution.r2160p": "2160p",
		"resolution.2160p":  "2160p",
		"resolution.r1440p": "1440p",
		"resolution.1440p":  "1440p",
		"resolution.r1080p": "1080p",
		"resolution.1080p":  "1080p",
		"resolution.r1080i": "1080i",
		"resolution.1080i":  "1080i",
		"resolution.r720p":  "720p",
		"resolution.720p":   "720p",
		"resolution.r576p":  "576p",
		"resolution.r480p":  "480p",
		"resolution.480p":   "480p",
	}
	autoSeedMediumLabels = map[string]string{
		"medium.bluray":     "Blu-ray",
		"medium.uhd_bluray": "UHD Blu-ray",
		"medium.remux":      "Remux",
		"medium.encode":     "Encode",
		"medium.webdl":      "WEB-DL",
		"medium.webrip":     "WEBRip",
		"medium.hdtv":       "HDTV",
		"medium.uhdtv":      "UHDTV",
		"medium.tvrip":      "TVRip",
		"medium.dvd":        "DVD",
		"medium.dvdr":       "DVDRip",
		"medium.bdrip":      "BDRip",
		"medium.hdrip":      "HDRip",
	}
)

// rebuildTitleFromMedia 用 MediaInfo 解释出的技术参数 + PTGen 年份重建发布标题。
//
// 参数/返回：item 为自动发种记录（用于兜底标题与日志），row 为 seed_parameters 当前行。
// 返回新标题、新的 title_components JSON、是否发生变化、以及说明（用于日志）。
//
// 失败场景：缺少 MediaInfo、媒体文本无法识别、重建结果为空时返回 changed=false 并给出原因，调用方保留原标题。
// 副作用：无（不写库，由调用方决定是否落库）。
//
// 口径：
//   - 视频编码 / 分辨率 / HDR / 音频编码以 MediaInfo 为准（编码与分辨率冲突时才覆盖，写法相同则保留原标题写法）；
//   - 媒介 MediaInfo 判不出来，仅在组件为空时用标准化值补；
//   - 年份取 PTGen 简介里的「年代」行；
//   - 主标题含中文时改用 PTGen 的原名（英文），实现标题中文自动转英文。
func rebuildTitleFromMedia(item *repository.AutoSeedItem, row map[string]any) (string, string, bool, string) {
	if row == nil {
		return "", "", false, "缺少种子参数，跳过标题重建"
	}
	baseTitle := firstNonEmpty(
		strings.TrimSpace(toString(row["title"], "")),
		strings.TrimSpace(toString(row["name"], "")),
	)
	if baseTitle == "" && item != nil {
		baseTitle = strings.TrimSpace(item.Name)
	}
	mediainfo := strings.TrimSpace(toString(row["mediainfo"], ""))
	if strings.TrimSpace(baseTitle) == "" {
		return "", "", false, "标题为空，跳过标题重建"
	}
	if mediainfo == "" {
		return "", "", false, "缺少 mediainfo，跳过标题重建"
	}

	description := strings.TrimSpace(strings.Join([]string{
		toString(row["statement"], ""),
		toString(row["body"], ""),
	}, "\n"))

	result := processingtitle.BuildTitleComponentsForStorage(baseTitle, mediainfo, processingtitle.BuildSimpleTitleComponentsWithMediaInfo)
	if !result.IsMediainfo && !result.IsBDInfo {
		return "", "", false, "mediainfo 未识别为有效媒体文本（" + result.Reason + "），跳过标题重建"
	}
	if len(result.Components) == 0 {
		return "", "", false, "标题解析结果为空，跳过标题重建"
	}
	components := result.Components

	// 技术参数以 MediaInfo 为准：编码/分辨率冲突时覆盖，写法相同则保留原标题写法（x265 不被改写成 H.265）。
	standardized := parser.InferStandardizedValues(baseTitle, mediainfo, description)
	components = overrideComponentByStandardKey(components, "视频编码", standardized["video_codec"], autoSeedVideoCodecLabels)
	components = overrideComponentByStandardKey(components, "分辨率", standardized["resolution"], autoSeedResolutionLabels)
	// HDR 格式与音频编码直接取媒体文本（MediaInfo/BDInfo）解析结果：
	// BuildTitleComponentsForStorage 只替换「已存在」的组件，标题里没写 HDR/音轨时不会补建，这里显式补。
	isBDInfo := result.IsBDInfo
	if hdr := processingmedia.ExtractHDRInfoFromMediaText(mediainfo, isBDInfo); strings.TrimSpace(hdr.StandardTag) != "" {
		if current := componentValue(components, "HDR格式"); !strings.EqualFold(strings.TrimSpace(current), strings.TrimSpace(hdr.StandardTag)) {
			components = processingtitle.OverrideTitleComponentValue(components, "HDR格式", strings.TrimSpace(hdr.StandardTag))
		}
	}
	if audioValue := processingmedia.BuildAudioComponentValue(processingmedia.ExtractAudioInfoFromMediaText(mediainfo, isBDInfo)); audioValue != "" {
		if current := componentValue(components, "音频编码"); !strings.EqualFold(strings.TrimSpace(current), audioValue) {
			components = processingtitle.OverrideTitleComponentValue(components, "音频编码", audioValue)
		}
	}
	// 媒介无法从 MediaInfo 直接判定（Blu-ray / WEB-DL 属于发布来源信息），仅在组件为空时补。
	if componentValue(components, "媒介") == "" {
		components = overrideComponentByStandardKey(components, "媒介", standardized["medium"], autoSeedMediumLabels)
	}

	// 年份以 PTGen 简介「年代」行为准（标题里的年份经常缺失或写成剧集首播年）。
	if year := strings.TrimSpace(parser.InferYearFromDescription(description)); year != "" {
		if current := componentValue(components, "年份"); !strings.Contains(current, year) {
			components = processingtitle.OverrideTitleComponentValue(components, "年份", year)
		}
	}

	// 主标题含中文 → 换成 PTGen 原名（英文），实现「标题中文自动转英文」。
	englishName := resolveEnglishMainTitle(row, description, componentValue(components, "主标题"))
	if englishName != "" {
		if current := componentValue(components, "主标题"); current != englishName {
			components = processingtitle.OverrideTitleComponentValue(components, "主标题", englishName)
		}
	}

	newTitle := strings.TrimSpace(processingtitle.BuildPreviewTitleFromTitleComponents(componentsToAny(components), baseTitle))
	if newTitle == "" || newTitle == "-NOGROUP" {
		return "", "", false, "标题拼接结果为空，保留原标题"
	}
	// 兜底：拼接后仍残留中文（如「无法识别」组件带中文）时，用英文名替换前导中文段。
	if sanitized, sanitizedChanged := sanitizeAutoSeedTitle(newTitle, englishName); sanitizedChanged {
		newTitle = sanitized
	}
	if newTitle == baseTitle {
		return newTitle, "", false, ""
	}

	encoded, err := json.Marshal(components)
	if err != nil {
		return "", "", false, "标题组件序列化失败: " + err.Error()
	}
	return newTitle, string(encoded), true, ""
}

// overrideComponentByStandardKey 按标准化键覆盖标题组件：组件缺失直接补，键相同保留原写法，键不同用标准展示值覆盖。
// 参数/返回：components 为标题组件；key 为组件键；standardKey 为标准键（如 video.h265）；labels 为标准键 → 展示文本。
// 失败场景：standardKey 为空或不在 labels 中时原样返回（无法判定就不动标题）。
// 副作用：无。
func overrideComponentByStandardKey(components []map[string]any, key, standardKey string, labels map[string]string) []map[string]any {
	standardKey = strings.TrimSpace(standardKey)
	if standardKey == "" || strings.HasSuffix(standardKey, ".other") {
		return components
	}
	label := strings.TrimSpace(labels[standardKey])
	if label == "" {
		return components
	}
	current := componentValue(components, key)
	if current == "" {
		return processingtitle.OverrideTitleComponentValue(components, key, label)
	}
	// 当前值与标准键同义时保留原标题写法，避免把 x265 改写成 H.265 这类无意义 diff。
	if strings.EqualFold(strings.TrimSpace(current), label) {
		return components
	}
	switch strings.TrimSpace(key) {
	case "视频编码":
		if normalizeVideoCodecKey(processingtitle.StandardizedVideoCodecFromTitleComponents(components)) == normalizeVideoCodecKey(standardKey) {
			return components
		}
	case "分辨率":
		if currentResolutionKey(current) == standardKey {
			return components
		}
	}
	return processingtitle.OverrideTitleComponentValue(components, key, label)
}

// normalizeVideoCodecKey 把 x264/x265 与 h264/h265 归一，避免「同一编码不同写法」被当成冲突反复改写标题。
func normalizeVideoCodecKey(key string) string {
	switch strings.TrimSpace(key) {
	case "video.x264":
		return "video.h264"
	case "video.x265":
		return "video.h265"
	default:
		return strings.TrimSpace(key)
	}
}

// currentResolutionKey 把标题里的分辨率写法归一成标准键，用于判断「是否同义」。
func currentResolutionKey(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	normalized = strings.ReplaceAll(normalized, " ", "")
	switch normalized {
	case "4320p", "8k", "4320p/8k", "8k/4320p":
		return "resolution.r4320p"
	case "2160p", "4k", "2160p/4k", "4k/2160p":
		return "resolution.r2160p"
	case "1440p", "2k":
		return "resolution.r1440p"
	case "1080p", "1080p/1080i":
		return "resolution.r1080p"
	case "1080i":
		return "resolution.r1080i"
	case "720p":
		return "resolution.r720p"
	case "576p":
		return "resolution.r576p"
	case "480p":
		return "resolution.r480p"
	}
	return ""
}

// componentValue 取标题组件里指定键的文本值。
func componentValue(components []map[string]any, key string) string {
	for _, component := range components {
		if strings.TrimSpace(toString(component["key"], "")) != strings.TrimSpace(key) {
			continue
		}
		return strings.TrimSpace(toString(component["value"], ""))
	}
	return ""
}

// componentsToAny 把 []map[string]any 转成 []any，供标题拼接函数使用。
func componentsToAny(components []map[string]any) []any {
	result := make([]any, 0, len(components))
	for _, component := range components {
		result = append(result, component)
	}
	return result
}

// resolveEnglishMainTitle 从 PTGen 简介/副标题/原标题里取一个纯英文（不含中文）的片名。
//
// 参数/返回：row 为 seed_parameters 行；description 为声明+正文；currentMain 为当前主标题。
// 返回可用于替换中文主标题的英文名；取不到时返回空串（调用方保留原中文标题）。
//
// 取值顺序：◎片名/◎原名 > ◎译名里第一个纯英文别名 > 副标题里的纯英文别名 > 当前标题剥离中文前缀后的英文部分。
// 失败场景：所有候选都含中文或为空时返回空串。
// 副作用：无。
func resolveEnglishMainTitle(row map[string]any, description, currentMain string) string {
	if row == nil {
		return ""
	}
	if !containsHan(currentMain) {
		// 主标题已经是英文，不需要替换。
		return ""
	}
	// Go 正则的 \s 只匹配 ASCII 空白，而豆瓣/PTGen 简介用的是全角空格（◎片　　名），先归一化再匹配。
	description = strings.ReplaceAll(description, "\u3000", " ")
	candidates := make([]string, 0, 8)
	if match := reAutoSeedOriginalNameLine.FindStringSubmatch(description); len(match) > 1 {
		candidates = append(candidates, splitTitleAliases(match[1])...)
	}
	if match := reAutoSeedTranslatedLine.FindStringSubmatch(description); len(match) > 1 {
		candidates = append(candidates, splitTitleAliases(match[1])...)
	}
	candidates = append(candidates, splitTitleAliases(toString(row["subtitle"], ""))...)
	candidates = append(candidates, splitTitleAliases(currentMain)...)

	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || containsHan(candidate) {
			continue
		}
		if !hasASCIILetter(candidate) {
			continue
		}
		return candidate
	}
	// 兜底：当前主标题是「中文 + 英文」混排时，剥离中文前缀后的英文部分。
	if match := reAutoSeedLeadingHanTitle.FindStringSubmatch(strings.TrimSpace(currentMain)); len(match) > 2 {
		rest := strings.TrimSpace(match[2])
		if rest != "" && hasASCIILetter(rest) && !containsHan(rest) {
			return rest
		}
	}
	return ""
}

// splitTitleAliases 按 " / " 拆分片名别名，并去掉方括号与首尾空白。
func splitTitleAliases(value string) []string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	replacer := strings.NewReplacer("[", "", "]", "", "【", "", "】", "")
	parts := strings.Split(replacer.Replace(trimmed), "/")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if text := strings.TrimSpace(part); text != "" {
			result = append(result, text)
		}
	}
	return result
}

// containsHan 判断文本是否含中日韩统一表意文字。
func containsHan(value string) bool {
	for _, char := range value {
		if unicode.Is(unicode.Han, char) {
			return true
		}
	}
	return false
}

// hasASCIILetter 判断文本是否含 ASCII 字母（纯数字/符号不算有效英文名）。
func hasASCIILetter(value string) bool {
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') {
			return true
		}
	}
	return false
}

// sanitizeAutoSeedTitle 兜底清洗：标题仍含中文时把中文段替换成 PTGen 英文名。
// 参数/返回：title 为待清洗标题；englishName 为可用的英文名（可为空）。
// 返回清洗后的标题与是否发生变化；englishName 为空时原样返回（不做无依据的删除）。
// 失败场景：无。
// 副作用：无。
func sanitizeAutoSeedTitle(title, englishName string) (string, bool) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" || !containsHan(trimmed) {
		return trimmed, false
	}
	englishName = strings.TrimSpace(englishName)
	if englishName == "" || containsHan(englishName) {
		return trimmed, false
	}
	if match := reAutoSeedLeadingHanTitle.FindStringSubmatch(trimmed); len(match) > 2 {
		replaced := englishName + " " + strings.TrimSpace(match[2])
		if replaced != trimmed {
			return replaced, true
		}
		return trimmed, false
	}
	// 整个标题都是中文（没有可保留的英文技术区）：直接用英文名替换。
	if !hasASCIILetter(trimmed) {
		return englishName, englishName != trimmed
	}
	return trimmed, false
}
