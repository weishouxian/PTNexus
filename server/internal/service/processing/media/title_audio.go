package media

import (
	"regexp"
	"strings"
)

// audioTitleFamilyRule 描述一个音频编码「家族」在标题/组件文本里的识别与替换规则。
// 检测顺序 = 从具体到一般（TrueHD → DTS:X → DTS-HD MA → … → 裸 DTS），
// 避免裸 DTS 抢先命中 DTS-HD MA、AC-3 抢先命中 E-AC-3。
// Go RE2 不支持前瞻：detect/replace 统一用「前置非字母数字边界捕获组 + 尾部粘连声道捕获组」表达。
type audioTitleFamilyRule struct {
	standard   string         // 家族主标准键
	atmos      string         // Atmos/JOC 细分标准键（可为空）
	replace    *regexp.Regexp // 替换（$1=前置边界，$2=粘连声道数字）
	token      string         // 展示 token
	tokenAtmos string         // Atmos 展示 token（可为空）
}

var audioTitleFamilyRules = []audioTitleFamilyRule{
	{standard: "audio.truehd", atmos: "audio.truehd_atmos",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])True[-\s.]?HD(\d*)`),
		token:   "TrueHD", tokenAtmos: "TrueHD Atmos"},
	{standard: "audio.dtsx",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])DTS[:\-\s.]?X(\d*)`),
		token:   "DTS:X"},
	{standard: "audio.dts_hd_ma",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])DTS[-\s.]?HD[-\s.]?MA(\d*)`),
		token:   "DTS-HD MA"},
	{standard: "audio.dts_hd_hr",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])DTS[-\s.]?HD[-\s.]?HR(\d*)`),
		token:   "DTS-HD HR"},
	{standard: "audio.ddp", atmos: "audio.ddp_atmos",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])(?:E[-\s.]?AC[-\s.]?3|EAC3|DD\s*[\+＋]|DDP)(\d*)`),
		token:   "DDP", tokenAtmos: "DDP Atmos"},
	{standard: "audio.ac3",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])AC[-\s.]?3(\d*)`),
		token:   "DD"},
	{standard: "audio.flac",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])FLAC(\d*)`),
		token:   "FLAC"},
	{standard: "audio.av3a",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])(?:AV3A|Audio[\s.]?Vivid)(\d*)`),
		token:   "AV3A"},
	{standard: "audio.alac",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])ALAC(\d*)`),
		token:   "ALAC"},
	{standard: "audio.ape",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])APE(\d*)`),
		token:   "APE"},
	{standard: "audio.wav",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])WAV(\d*)`),
		token:   "WAV"},
	{standard: "audio.ogg",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])(?:OGG|VORBIS)(\d*)`),
		token:   "OGG"},
	{standard: "audio.dsd",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])DSD(\d*)`),
		token:   "DSD"},
	{standard: "audio.aac",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])AAC(\d*)`),
		token:   "AAC"},
	{standard: "audio.lpcm",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])(?:LPCM|PCM)(\d*)`),
		token:   "LPCM"},
	{standard: "audio.opus",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])OPUS(\d*)`),
		token:   "Opus"},
	{standard: "audio.mp3",
		replace: regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])MP[23](\d*)`),
		token:   "MP3"},
}

// audioStandardDisplayTokens 标准音频键 → 标题组件里的展示写法。
// 取值对齐 title/simple_components.go extractAudioFromTitle 的产出习惯（AC-3 显示 DD、Opus 驼峰）。
var audioStandardDisplayTokens = map[string]string{
	"audio.truehd":       "TrueHD",
	"audio.truehd_atmos": "TrueHD Atmos",
	"audio.dtsx":         "DTS:X",
	"audio.dts_hd_ma":    "DTS-HD MA",
	"audio.dts_hd_hr":    "DTS-HD HR",
	"audio.dts":          "DTS",
	"audio.ddp":          "DDP",
	"audio.ddp_atmos":    "DDP Atmos",
	"audio.ac3":          "DD",
	"audio.flac":         "FLAC",
	"audio.av3a":         "AV3A",
	"audio.alac":         "ALAC",
	"audio.ape":          "APE",
	"audio.wav":          "WAV",
	"audio.ogg":          "OGG",
	"audio.dsd":          "DSD",
	"audio.aac":          "AAC",
	"audio.lpcm":         "LPCM",
	"audio.opus":         "Opus",
	"audio.mp3":          "MP3",
}

// TitleAudioCodecFamily 判断文本中的音频编码 token 属于哪个标准键家族（含 Atmos/JOC 细分）。
// 参数/返回：text 为标题或标题组件值；未命中任何家族时返回空串。
// 副作用：无。
func TitleAudioCodecFamily(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	for _, rule := range audioTitleFamilyRules {
		// 「DTS XLL」是 MediaInfo 对 DTS-HD MA 的 Format 写法，会被 dtsx 规则里的 `DTS X` 误命中；
		// 文本里只有 XLL、没有真正的 DTS:X 写法时跳过 dtsx 规则（2026-10-09 实测）。
		if rule.standard == "audio.dtsx" &&
			reDTSXLLFormatMarker.MatchString(trimmed) &&
			!reDTSXExplicitMarker.MatchString(trimmed) {
			continue
		}
		// 用 replace 正则判断命中（它兼容粘连声道数字如 AAC2.0/DDP2.0；detect 的尾部 \b 会漏判）。
		if !rule.replace.MatchString(trimmed) {
			continue
		}
		if rule.atmos != "" && audioTitleHasAtmosMarker(trimmed) {
			return rule.atmos
		}
		return rule.standard
	}
	return ""
}

var (
	// reDTSXLLFormatMarker 命中 MediaInfo 对 DTS-HD MA 的 `DTS XLL` 写法（不是 DTS:X）。
	reDTSXLLFormatMarker = regexp.MustCompile(`(?i)DTS[:\-\s.]?XLL`)
	// reDTSXExplicitMarker 命中真正的 DTS:X 写法（X 后必须是非字母或字符串结尾），
	// 用于在含 XLL 的文本里确认是否存在真的 DTS:X。Go RE2 无前瞻，故用尾部边界组表达。
	reDTSXExplicitMarker = regexp.MustCompile(`(?i)(?:DTS[:\-\s.]?XLL[:\-\s.]?X|DTS[:\-\s.]?X)(?:[^A-Za-z]|$)`)
)

// ReplaceTitleAudioCodecToken 把文本中旧家族的音频编码 token 替换为标准键对应的展示写法。
// 参数/返回：text 为标题或标题组件值；standardAudioCodec 为标准音频键（audio.*）。
// 文本未命中音频 token、与标准键同家族、或标准键无展示写法时原样返回；粘连声道数字（DDP2.0）会保留。
// 失败场景：不返回错误。
// 副作用：无。
//
// 背景：标题组件「音频编码」由标题文本推导（extractAudioFromTitle），标准 audio_codec 改以
// MediaInfo 第一条音轨为准后，两者可能矛盾（标题 DDP2.0、首音轨 AAC）——与「媒介」格的
// Remux 残留同类，发种标题也会带上与标准键矛盾的编码声明。
func ReplaceTitleAudioCodecToken(text, standardAudioCodec string) string {
	trimmed := strings.TrimSpace(text)
	standard := strings.TrimSpace(standardAudioCodec)
	if trimmed == "" || !strings.HasPrefix(standard, "audio.") {
		return trimmed
	}
	newToken := audioStandardDisplayTokens[standard]
	if newToken == "" {
		return trimmed
	}
	family := TitleAudioCodecFamily(trimmed)
	if family == "" || family == standard {
		return trimmed
	}
	matched := audioTitleFamilyRuleByStandard(family)
	if matched == nil {
		return trimmed
	}
	next := matched.replace.ReplaceAllString(trimmed, "${1}"+newToken+"${2}")
	if strings.TrimSpace(next) == "" {
		return trimmed
	}
	return strings.TrimSpace(next)
}

var (
	// reTitleAudioRemainderLayout 吞掉编码 token 后粘连声道布局的剩余小数段（如 TrueHD7.1 的 ".1"）。
	reTitleAudioRemainderLayout = regexp.MustCompile(`^(?:\.\d){1,2}`)
	// reTitleAudioSpacedLayout 匹配编码 token 后以空格/点分隔的声道布局（如 " 7.1"、" 5.1.2"）。
	reTitleAudioSpacedLayout = regexp.MustCompile(`^[ .]+[1-9]\d?\.\d(?:\.\d)?`)
	// reTitleAudioAtmosSuffix 匹配紧随其后的 Atmos/JOC 标记。
	reTitleAudioAtmosSuffix = regexp.MustCompile(`(?i)^[ .]*(?:Atmos|JOC)\b`)
)

// ReplaceTitleAudioDisplayToken 用完整音频展示串（编码 + 声道 + Atmos，如 "DTS-HD MA 5.1"）
// 替换文本里旧的整段音频规格（旧编码 token 连同其声道布局与 Atmos 标记）。
// 参数/返回：text 为标题或标题组件值；display 为新音轨展示串；未命中旧音频 token 时原样返回。
// 失败场景：空文本、空展示串或不识别旧音频家族时不改动；不返回错误。
// 副作用：无。
//
// 背景：多音轨策略重选音轨后，只替换编码 token（ReplaceTitleAudioCodecToken）会留下旧声道与 Atmos
// （如 TrueHD 7.1 Atmos → DTS-HD MA 7.1 Atmos），与选中的 DTS-HD MA 5.1 音轨矛盾；
// 发布链路需要整段音频规格一起换掉，保证标题与站点的音频编码字段一致。
func ReplaceTitleAudioDisplayToken(text, display string) string {
	trimmed := strings.TrimSpace(text)
	display = strings.TrimSpace(display)
	if trimmed == "" || display == "" {
		return trimmed
	}
	family := TitleAudioCodecFamily(trimmed)
	if family == "" {
		return trimmed
	}
	matched := audioTitleFamilyRuleByStandard(family)
	if matched == nil {
		return trimmed
	}
	loc := matched.replace.FindStringSubmatchIndex(trimmed)
	if loc == nil {
		return trimmed
	}
	tokenStart := loc[0]
	if loc[2] >= 0 && loc[3] > loc[2] {
		tokenStart = loc[3]
	}
	tokenEnd := loc[1]
	// group2 捕获了粘连在编码后的声道首位数字（如 TrueHD7.1 的 7），把 ".1" 这种剩余段一起吃掉。
	if loc[4] >= 0 && loc[5] > loc[4] {
		if tail := reTitleAudioRemainderLayout.FindStringIndex(trimmed[tokenEnd:]); tail != nil {
			tokenEnd += tail[1]
		}
	}
	if layout := reTitleAudioSpacedLayout.FindStringIndex(trimmed[tokenEnd:]); layout != nil {
		tokenEnd += layout[1]
	}
	if atmos := reTitleAudioAtmosSuffix.FindStringIndex(trimmed[tokenEnd:]); atmos != nil {
		tokenEnd += atmos[1]
	}
	if tokenStart < 0 || tokenEnd > len(trimmed) || tokenStart >= tokenEnd {
		return trimmed
	}
	next := trimmed[:tokenStart] + display + trimmed[tokenEnd:]
	if strings.TrimSpace(next) == "" {
		return trimmed
	}
	return strings.TrimSpace(next)
}

// audioTitleFamilyRuleByStandard 按标准键（含 Atmos 细分键）反查所属音频家族的替换规则。
// 说明：TitleAudioCodecFamily 对 TrueHD/DDP 带 Atmos 标记时返回细分键（audio.truehd_atmos/audio.ddp_atmos），
// 而规则表里只有基础键（audio.truehd/audio.ddp）+ atmos 字段，必须同时匹配两者，否则带 Atmos 的标题永远取不到规则。
func audioTitleFamilyRuleByStandard(standard string) *audioTitleFamilyRule {
	trimmed := strings.TrimSpace(standard)
	if trimmed == "" {
		return nil
	}
	for idx := range audioTitleFamilyRules {
		rule := &audioTitleFamilyRules[idx]
		if rule.standard == trimmed || rule.atmos == trimmed {
			return rule
		}
	}
	return nil
}

// audioTitleHasAtmosMarker 判断文本是否带 Atmos/JOC 标记（用于 TrueHD/DDP 的细分标准键）。
func audioTitleHasAtmosMarker(text string) bool {
	upper := strings.ToUpper(text)
	return strings.Contains(upper, "ATMOS") || strings.Contains(upper, "JOC")
}
