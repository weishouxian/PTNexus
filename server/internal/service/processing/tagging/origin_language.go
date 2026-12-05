package tagging

import (
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
)

// ChineseOriginSourceKeys 是「产地属于华语区」的标准化 source.* 值集合。
// 口径与 SSD 发布器的「国配剔除」一致：大陆 / 香港 / 台湾 / 港台复合都算华语原声区，
// 澳门在少数站点映射里出现过，一并纳入。
var ChineseOriginSourceKeys = map[string]struct{}{
	"source.china":           {},
	"source.hongkong":        {},
	"source.taiwan":          {},
	"source.hongkong_taiwan": {},
	"source.macau":           {},
}

// IsChineseOriginSource 判断标准化产地是否属于华语区（大陆/香港/台湾/澳门）。
// 参数/返回：source 为标准化产地（source.china 等，允许不带 source. 前缀）；命中返回 true。
// 失败场景：空值、非华语区产地返回 false。
// 副作用：无。
func IsChineseOriginSource(source string) bool {
	key := strings.ToLower(strings.TrimSpace(source))
	if key == "" {
		return false
	}
	if !strings.HasPrefix(key, "source.") {
		key = "source." + key
	}
	_, ok := ChineseOriginSourceKeys[key]
	return ok
}

// MediaTextLanguageProfile 描述媒体文本里音频/字幕两段的语种线索。
// 用途：判断「有没有明确标注其他国家语言」，为华语片的国语/中字兜底提供依据。
type MediaTextLanguageProfile struct {
	HasAudioSection    bool
	AudioLanguages     []string
	HasSubtitleSection bool
	SubtitleHasChinese bool
	SubtitleHasOther   bool
}

// DetectMediaTextLanguageProfile 解析 MediaInfo/BDInfo 的音频与字幕段语种线索。
// 参数/返回：mediaText 为媒体文本原文；isBDInfo 决定解析路径；返回语种画像。
// 失败场景：文本为空或没有可识别段时返回零值画像（调用方据此不补标签）。
// 副作用：无。
func DetectMediaTextLanguageProfile(mediaText string, isBDInfo bool) MediaTextLanguageProfile {
	profile := MediaTextLanguageProfile{}
	text := strings.TrimSpace(parser.SanitizeMediaTextForAnalysis(mediaText))
	if text == "" {
		return profile
	}

	for _, sec := range splitMediaInfoOrBDInfoSections(text, isBDInfo) {
		switch {
		case isAudioSectionName(sec.Name, isBDInfo):
			profile.HasAudioSection = true
			if isBDInfo {
				for _, lang := range detectLanguagesInBDInfoAudioSection(sec.Lines) {
					profile.AudioLanguages = appendUniqueStringLocal(profile.AudioLanguages, lang)
				}
				continue
			}
			for _, lang := range detectLanguagesInMediaInfoAudioSection(sec.Lines) {
				profile.AudioLanguages = appendUniqueStringLocal(profile.AudioLanguages, lang)
			}
		case isSubtitleSectionName(sec.Name, isBDInfo):
			profile.HasSubtitleSection = true
			hasChinese, hasOther := scanSubtitleSectionLanguages(sec.Lines, isBDInfo)
			profile.SubtitleHasChinese = profile.SubtitleHasChinese || hasChinese
			profile.SubtitleHasOther = profile.SubtitleHasOther || hasOther
		}
	}
	return profile
}

func isAudioSectionName(name string, isBDInfo bool) bool {
	if isBDInfo {
		return strings.EqualFold(strings.TrimSpace(name), "AUDIO")
	}
	return strings.EqualFold(strings.TrimSpace(name), "Audio")
}

func isSubtitleSectionName(name string, isBDInfo bool) bool {
	if isBDInfo {
		return strings.EqualFold(strings.TrimSpace(name), "SUBTITLES")
	}
	return strings.EqualFold(strings.TrimSpace(name), "Text")
}

// scanSubtitleSectionLanguages 扫描字幕段，判断是否出现中文线索与其他语种线索。
// MediaInfo 只看 Text 段的 Language/Title 行；BDInfo 只看 SUBTITLES 段的第 2 列（语言列）。
// 参数/返回：lines 为该段所有非空行；isBDInfo 决定取值方式；返回 (是否含中文, 是否含其他语种)。
// 失败场景：段内没有语言线索时返回 (false, false)，调用方据此按「未标注」处理。
// 副作用：无。
func scanSubtitleSectionLanguages(lines []string, isBDInfo bool) (bool, bool) {
	hasChinese := false
	hasOther := false
	for _, line := range lines {
		values := make([]string, 0, 1)
		if isBDInfo {
			if column := bdinfoSecondColumn(line); column != "" {
				values = append(values, column)
			}
		} else {
			if !strings.Contains(line, ":") {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(strings.SplitN(line, ":", 2)[0]))
			if !strings.HasPrefix(key, "language") && !strings.HasPrefix(key, "title") {
				continue
			}
			values = append(values, strings.TrimSpace(strings.SplitN(line, ":", 2)[1]))
		}

		for _, value := range values {
			if isChineseSubtitleLanguageValue(value) {
				hasChinese = true
				continue
			}
			if lang := detectLanguageFromValue(value); lang != "" && lang != "国语" {
				hasOther = true
			}
		}
	}
	return hasChinese, hasOther
}

// detectLanguageFromValue 从单个字段值识别语种：先走关键词表，再兜底 ISO 639 代码。
// 参数/返回：value 为 Language/Title 行或 BDInfo 语言列的取值；识别不到返回空字符串。
// 失败场景：空值、无法识别的文本返回空字符串。
// 副作用：无。
func detectLanguageFromValue(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return ""
	}
	if lang := detectLanguageByKeyword(normalized); lang != "" {
		return lang
	}
	return detectLanguageByISOCode(normalized)
}

// isoLanguageAliases 是媒体文本里常见的 ISO 639 两/三字母语种代码。
// 只做「整值/整 token 精确匹配」，避免 en/it/de 这类短码在普通正文里误命中。
var isoLanguageAliases = map[string]string{
	"zh": "国语", "zho": "国语", "chi": "国语", "cmn": "国语",
	"en": "英语", "eng": "英语",
	"ja": "日语", "jpn": "日语",
	"ko": "韩语", "kor": "韩语",
	"fr": "法语", "fra": "法语", "fre": "法语",
	"de": "德语", "deu": "德语", "ger": "德语",
	"ru": "俄语", "rus": "俄语",
	"es": "西班牙语", "spa": "西班牙语",
	"pt": "葡萄牙语", "por": "葡萄牙语",
	"it": "意大利语", "ita": "意大利语",
	"th": "泰语", "tha": "泰语",
	"ar": "阿拉伯语", "ara": "阿拉伯语",
	"hi": "印地语", "hin": "印地语",
	"vi": "越南语", "vie": "越南语",
	"id": "印尼语", "ind": "印尼语",
}

// detectLanguageByISOCode 把 `en`、`en-US`、`ja_JP`、`eng` 这类值识别为具体语种。
// 参数/返回：value 为小写、已 trim 的字段值；命中返回语种名，否则返回空字符串。
// 失败场景：多语并列（`en / ja`）时不在此处理——拆 token 由调用方按需做。
// 副作用：无。
func detectLanguageByISOCode(value string) string {
	token := strings.TrimSpace(value)
	if token == "" {
		return ""
	}
	// `en-US` / `ja_JP`：只取主语言子标签。
	if idx := strings.IndexAny(token, "-_"); idx > 0 {
		token = token[:idx]
	}
	if len(token) < 2 || len(token) > 3 {
		return ""
	}
	if lang, ok := isoLanguageAliases[token]; ok {
		return lang
	}
	return ""
}

// DetectOriginLanguageTags 按产地推断应补充的华语标签（裸标签，不带 tag. 前缀）。
//
// 规则（仅产地属华语区时生效）：
//  1. 音频：音频段存在但没有任何语种线索（等于「没说是其他国家的语言」）→ 补「国语」；
//     只要音频标了任何非中文语种就不补（那属于明确标注了其他国家）。
//  2. 字幕：只要没有标注其他语种 → 补「中字」。没有字幕段也补（华语片默认带中字，
//     站点标签表达的是「有中字」的承诺）；已标注外语字幕时不补。
//
// 参数/返回：mediaText 为 MediaInfo/BDInfo 原文；isBDInfo 决定解析路径；source 为标准化产地；返回待补的裸标签。
// 失败场景：非华语区产地、媒体文本为空、无音轨段或已有明确语种标注时返回空切片。
// 副作用：命中时记录信息日志，便于追踪兜底来源。
func DetectOriginLanguageTags(mediaText string, isBDInfo bool, source string) []string {
	if !IsChineseOriginSource(source) {
		return []string{}
	}
	text := strings.TrimSpace(parser.SanitizeMediaTextForAnalysis(mediaText))
	if text == "" {
		return []string{}
	}

	profile := DetectMediaTextLanguageProfile(text, isBDInfo)
	tags := make([]string, 0, 2)

	if profile.HasAudioSection && len(profile.AudioLanguages) == 0 {
		tags = appendUniqueStringLocal(tags, "国语")
	}
	if !profile.SubtitleHasChinese && !profile.SubtitleHasOther {
		tags = appendUniqueStringLocal(tags, "中字")
	}

	if len(tags) > 0 {
		logx.Infof(tagCompletionLogModule, "产地=%s 媒体文本未标注其他语种，补兜底标签 tags=%v", strings.TrimSpace(source), tags)
	}
	return tags
}

// ApplyOriginLanguageTags 把产地兜底标签追加进标签列表（已有同义标签则跳过）。
// 参数/返回：tags 为现有标签（允许带 tag. 前缀）；其余同 DetectOriginLanguageTags；返回追加后的标签列表。
// 失败场景：无兜底标签时原样返回同一个切片。
// 副作用：无。
func ApplyOriginLanguageTags(tags []string, mediaText string, isBDInfo bool, source string) []string {
	detected := DetectOriginLanguageTags(mediaText, isBDInfo, source)
	if len(detected) == 0 {
		return tags
	}
	result := tags
	for _, tag := range detected {
		if hasTagIgnorePrefix(result, tag) {
			continue
		}
		result = append(result, tag)
	}
	return result
}

// hasTagIgnorePrefix 判断标签集合里是否已有同名标签（忽略 tag. 前缀与大小写）。
// 参数/返回：tags 为标签集合；bare 为裸标签名；存在返回 true。
// 失败场景：空集合返回 false。
// 副作用：无。
func hasTagIgnorePrefix(tags []string, bare string) bool {
	target := strings.TrimSpace(bare)
	if target == "" {
		return false
	}
	for _, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if len(trimmed) >= 4 && strings.EqualFold(trimmed[:4], "tag.") {
			trimmed = strings.TrimSpace(trimmed[4:])
		}
		if strings.EqualFold(trimmed, target) {
			return true
		}
	}
	return false
}
