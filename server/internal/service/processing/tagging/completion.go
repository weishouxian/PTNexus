package tagging

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
)

// extractRawTagsFromTitleComponents 从标题拆解组件中提取可用于映射的原始标签（不带 tag. 前缀）。
// 失败场景：组件为空或字段缺失时返回空数组，不影响主流程。
func extractRawTagsFromTitleComponents(components []map[string]any) []string {
	if len(components) == 0 {
		return []string{}
	}

	values := map[string]string{}
	for _, item := range components {
		key := strings.TrimSpace(toStringAny(item["key"], ""))
		if key == "" {
			continue
		}
		value := strings.TrimSpace(toStringAny(item["value"], ""))
		if value == "" {
			continue
		}
		values[key] = value
	}

	tags := make([]string, 0, 8)

	medium := strings.ToUpper(values["媒介"])
	if strings.Contains(medium, "DIY") {
		tags = appendUniqueStringLocal(tags, "DIY")
	}
	if strings.Contains(medium, "REMUX") {
		tags = appendUniqueStringLocal(tags, "Remux")
	}
	if strings.Contains(medium, "WEB-DL") || strings.Contains(medium, "WEBDL") {
		tags = appendUniqueStringLocal(tags, "WEB-DL")
	}

	team := values["制作组"]
	teamUpper := strings.ToUpper(team)
	if strings.Contains(teamUpper, "DIY") {
		tags = appendUniqueStringLocal(tags, "DIY")
	}
	if strings.Contains(team, "VCB-Studio") || strings.Contains(teamUpper, "&VCB-STUDIO") || strings.Contains(teamUpper, "VCB-STUDIO") || strings.Contains(teamUpper, "VCB") {
		tags = appendUniqueStringLocal(tags, "VCB-Studio")
	}

	hdr := strings.TrimSpace(values["HDR格式"])
	if hdr != "" {
		hdrUpper := strings.ToUpper(hdr)
		if strings.Contains(hdrUpper, "DOVI") || strings.Contains(hdrUpper, "DOLBY VISION") || regexp.MustCompile(`(?i)\bDV\b`).MatchString(hdr) {
			tags = appendUniqueStringLocal(tags, "Dolby Vision")
		}
		if strings.Contains(hdrUpper, "HDR10+") {
			tags = appendUniqueStringLocal(tags, "HDR10+")
		}
		if !strings.Contains(hdrUpper, "HDR10+") && strings.Contains(hdrUpper, "HDR10") {
			tags = appendUniqueStringLocal(tags, "HDR10")
		}
		if strings.Contains(hdrUpper, "HLG") {
			tags = appendUniqueStringLocal(tags, "HLG")
		}
		if strings.Contains(hdrUpper, "VIVID") || strings.Contains(hdr, "菁彩HDR") {
			tags = appendUniqueStringLocal(tags, "菁彩HDR")
		}
		// HDR：当更具体的 HDR10/HDR10+ 不存在时，再补普通 HDR。
		if !strings.Contains(hdrUpper, "HDR10+") && !strings.Contains(hdrUpper, "HDR10") && strings.Contains(hdrUpper, "HDR") {
			tags = appendUniqueStringLocal(tags, "HDR")
		}
	}

	// 音频编码：提取 Atmos 标签（对齐 Python：Atmos 可能无空格，如 Atmos7.1）。
	// 这里只覆盖标题组件自带的「音频编码」字段（宽松匹配，可命中裸 Atmos）；
	// 标题漏写时的兜底由 ExtractRawTagsFromAudioCodec 从 MediaInfo/BDInfo 同源补齐。
	audio := strings.TrimSpace(values["音频编码"])
	if audio != "" && reAtmosFromAudio.MatchString(audio) {
		tags = appendUniqueStringLocal(tags, "Atmos")
	}

	return tags
}

const tagDescriptionLogModule = "迁移-标签补全"

var (
	reSubtitleDelimiter      = regexp.MustCompile(`[\[\]【】\|\*\/]`)
	reDescriptionDoubanScore = regexp.MustCompile(`(?i)(?:豆瓣(?:评分|評分|分)?|douban\s*(?:rating|score)?)\s*[:：]?\s*(\d+(?:\.\d+)?)\s*(?:/ ?10|分)?`)
	reAtmosFromAudio         = regexp.MustCompile(`(?i)(\bAtmos\b|Atmos\d)`)
	// reDescriptionLanguageLine 匹配正文里的「语言」字段：标准行式（`◎语　　言　汉语普通话`）
	// 与标记式（`[b]语言[/b]汉语普通话`、`【语言】汉语普通话`）都覆盖。
	// 取值止于下一个 BBCode 标记或行尾，避免把 `[b]豆瓣链接[/b]` 之类吞进来。
	reDescriptionLanguageLine = regexp.MustCompile(`(?im)(?:^[◎❁]\s*|\[b\]|【)\s*语\s*言\s*(?:\[/b\]|】)?\s*[:：]?\s*([^\[\r\n【】]+)`)
)

// extractRawTagsFromDescriptionLanguage 从简介正文的「语言」行提取音轨语种原始标签（不带 tag. 前缀）。
//
// 背景：正文写着 `[b]语言[/b]汉语普通话` 时，源站已经明确给出国语线索，
// 但此前只有「副标题 / MediaInfo 音轨 Language 字段 / 产地兜底」三条来源，
// 正文这一条被整条忽略——媒体文本不带 Language、产地又推断失败时就会漏打「国语」
// （2026-12-07 实测 230072 庶女 S01E22）。
//
// 参数/返回：description 为声明与正文拼接文本；返回「国语 / 粤语 / 台配」等裸标签（可能为空）。
// 失败场景：无语言行、或语言值无法识别时返回空切片。
// 副作用：无。
func extractRawTagsFromDescriptionLanguage(description string) []string {
	text := strings.TrimSpace(description)
	if text == "" {
		return []string{}
	}
	normalized := strings.ReplaceAll(text, "\u3000", " ")
	match := reDescriptionLanguageLine.FindStringSubmatch(normalized)
	if len(match) < 2 {
		return []string{}
	}
	value := strings.ToLower(strings.TrimSpace(match[1]))
	if value == "" {
		return []string{}
	}

	tags := make([]string, 0, 2)
	if lang := detectLanguageFromValue(value); lang != "" && isAudioLanguageTagCandidate(lang) {
		tags = appendUniqueStringLocal(tags, lang)
	}
	// 多语并列（`英语 / 汉语普通话`）时 detectLanguageFromValue 只返回首个命中语种，
	// 这里再按分隔符逐段扫一遍，避免漏掉中文音轨。
	for _, part := range splitByCommonDelimiters(value) {
		if lang := detectLanguageFromValue(part); lang != "" && isAudioLanguageTagCandidate(lang) {
			tags = appendUniqueStringLocal(tags, lang)
		}
	}
	return tags
}

// extractRawTagsFromSubtitle 从副标题中提取语言/字幕/特效相关的原始标签（不带 tag. 前缀）。
// 支持：中字、粤语、国语、台配、特效。
func extractRawTagsFromSubtitle(subtitle string) []string {
	text := strings.TrimSpace(subtitle)
	if text == "" {
		return []string{}
	}

	tags := make([]string, 0, 5)
	if strings.Contains(text, "特效") {
		tags = appendUniqueStringLocal(tags, "特效")
	}

	// DIY：从副标题中提取 DIY 标签（对齐标题组件中的提取逻辑）
	if strings.Contains(strings.ToUpper(text), "DIY") {
		tags = appendUniqueStringLocal(tags, "DIY")
	}

	parts := reSubtitleDelimiter.Split(text, -1)
	if strings.Contains(text, "|") {
		for _, part := range strings.Split(text, "|") {
			part = strings.TrimSpace(part)
			if part != "" {
				parts = append(parts, part)
			}
		}
	}

	seenPart := map[string]struct{}{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, ok := seenPart[part]; ok {
			continue
		}
		seenPart[part] = struct{}{}

		partLower := strings.ToLower(part)
		if containsAnySubstring(partLower, []string{"中字", "中文字幕", "chinese", "chs", "cht", "简体", "繁体", "简繁", "中英", "简英", "繁英", "官译", "双语字幕", "多国", "软字幕"}) {
			tags = appendUniqueStringLocal(tags, "中字")
		}

		// 处理 “陆/日/台/粤/闽” 这种单字语言标记。
		for _, token := range splitByCommonDelimiters(part) {
			switch token {
			case "粤":
				tags = appendUniqueStringLocal(tags, "粤语")
			case "台":
				tags = appendUniqueStringLocal(tags, "台配")
			case "陆", "国":
				tags = appendUniqueStringLocal(tags, "国语")
			}
		}

		if containsAnySubstring(partLower, []string{"粤语", "cantonese", "粤音", "港版", "港配", "广东话"}) {
			tags = appendUniqueStringLocal(tags, "粤语")
		}
		if containsAnySubstring(partLower, []string{"国语", "mandarin", "普通话", "汉语", "国配", "华语", "中文配音"}) {
			tags = appendUniqueStringLocal(tags, "国语")
		}
		if containsAnySubstring(partLower, []string{"台配", "taiwan", "taiwanese", "闽南语", "东森", "纬来"}) {
			tags = appendUniqueStringLocal(tags, "台配")
		}
	}

	return tags
}

// extractTagsFromDescriptionCategory 从简介的“类别”字段提取标准化标签（返回 tag.*）。
// 参数/返回：description 为声明与正文拼接文本，返回类别关键词映射后的标签列表。
// 失败场景：未找到类别行或类别内容为空时返回空切片，不影响后续流程。
// 副作用：记录类别命中与标签提取结果信息日志，便于定位标签补全过程。
func extractTagsFromDescriptionCategory(description string) []string {
	categoryText, ok := extractDescriptionCategoryText(description)
	if !ok {
		return []string{}
	}

	type rule struct {
		keyword string
		tag     string
	}
	rules := []rule{
		{"喜剧", "tag.喜剧"}, {"comedy", "tag.喜剧"},
		{"儿童", "tag.儿童"}, {"children", "tag.儿童"},
		{"动画", "tag.动画"}, {"animation", "tag.动画"},
		{"动作", "tag.动作"}, {"action", "tag.动作"},
		{"爱情", "tag.爱情"}, {"romance", "tag.爱情"},
		{"科幻", "tag.科幻"}, {"sci-fi", "tag.科幻"}, {"sci fi", "tag.科幻"},
		{"恐怖", "tag.恐怖"}, {"horror", "tag.恐怖"},
		{"惊悚", "tag.惊悚"}, {"thriller", "tag.惊悚"},
		{"悬疑", "tag.悬疑"}, {"mystery", "tag.悬疑"},
		{"犯罪", "tag.犯罪"}, {"crime", "tag.犯罪"},
		{"战争", "tag.战争"}, {"war", "tag.战争"},
		{"冒险", "tag.冒险"}, {"adventure", "tag.冒险"},
		{"奇幻", "tag.奇幻"}, {"fantasy", "tag.奇幻"},
		{"家庭", "tag.家庭"}, {"family", "tag.家庭"},
		{"剧情", "tag.剧情"}, {"drama", "tag.剧情"},
	}

	normalized := strings.ToLower(categoryText)
	tags := make([]string, 0, 5)
	for _, rule := range rules {
		if strings.Contains(normalized, strings.ToLower(rule.keyword)) {
			tags = appendUniqueStringLocal(tags, rule.tag)
		}
	}

	if len(tags) > 0 {
		logx.Infof(tagDescriptionLogModule, "简介类别提取到标签 category=%s tags=%v", categoryText, tags)
	} else {
		logx.Infof(tagDescriptionLogModule, "简介类别未提取到可映射标签 category=%s", categoryText)
	}
	return tags
}

// extractTagsFromDescriptionScore 从简介文本中的豆瓣评分提取高分标签。
// 参数/返回：description 为声明与正文拼接文本；豆瓣评分大于等于 8.0 时返回 tag.高分。
// 失败场景：简介为空、未命中豆瓣评分或评分超出 0-10 范围时返回空切片。
// 副作用：命中高分时记录信息日志，便于追踪标签补全来源。
func extractTagsFromDescriptionScore(description string) []string {
	text := strings.TrimSpace(description)
	if text == "" {
		return []string{}
	}
	text = strings.ReplaceAll(text, "\u3000", " ")

	matches := reDescriptionDoubanScore.FindAllStringSubmatch(text, -1)
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		score, err := strconv.ParseFloat(strings.TrimSpace(match[1]), 64)
		if err != nil || score < 0 || score > 10 {
			continue
		}
		if score >= 8 {
			logx.Infof(tagDescriptionLogModule, "简介豆瓣评分命中高分标签 score=%.1f", score)
			return []string{"tag.高分"}
		}
	}
	return []string{}
}

// extractDescriptionCategoryText 从简介文本中提取“类别”字段原文。
// 参数/返回：description 为声明与正文拼接文本；返回类别文本与是否命中。
// 失败场景：简介为空、类别行不存在或类别值为空时返回 false。
// 副作用：无。
func extractDescriptionCategoryText(description string) (string, bool) {
	// 解析口径统一收在 extract 包的 category_infer.go，避免两处正则漂移。
	return parser.ExtractDescriptionCategoryText(description)
}

// extractRawTagsFromMediaText 从 MediaInfo/BDInfo 文本中提取语言/字幕/HDR/高帧率/高码率等原始标签（不带 tag. 前缀）。
func extractRawTagsFromMediaText(mediaText string, isBDInfo bool) []string {
	text := strings.TrimSpace(parser.SanitizeMediaTextForAnalysis(mediaText))
	if text == "" {
		return []string{}
	}

	tags := make([]string, 0, 10)

	// HDR：优先使用既有的解析器（对齐标题组件的覆盖逻辑）。
	hdr := processingExtractHDRInfoFromMediaText(text, isBDInfo)
	if strings.TrimSpace(hdr.StandardTag) != "" {
		upper := strings.ToUpper(hdr.StandardTag)
		if strings.Contains(upper, "DOVI") {
			tags = appendUniqueStringLocal(tags, "Dolby Vision")
		}
		if strings.Contains(upper, "HDR10+") {
			tags = appendUniqueStringLocal(tags, "HDR10+")
		}
		if !strings.Contains(upper, "HDR10+") && strings.Contains(upper, "HDR10") {
			tags = appendUniqueStringLocal(tags, "HDR10")
		}
		if strings.Contains(upper, "HLG") {
			tags = appendUniqueStringLocal(tags, "HLG")
		}
		if strings.Contains(upper, "VIVID") {
			tags = appendUniqueStringLocal(tags, "菁彩HDR")
		}
		if !strings.Contains(upper, "HDR10+") && !strings.Contains(upper, "HDR10") && strings.Contains(upper, "HDR") {
			tags = appendUniqueStringLocal(tags, "HDR")
		}
	}

	if isBDInfo {
		// BDInfo 改为按段解析：语种只认 AUDIO 段的语言列，字幕只认 SUBTITLES 段。
		// 早先的「全文关键词扫描」会把字幕段的 Chinese 当成音轨语言，
		// 导致只有德语/英语音轨的原盘也被打上「国语」标签（2026-09-26 实测）。
		for _, sec := range splitBDInfoSections(text) {
			switch sec.Name {
			case "AUDIO":
				for _, lang := range detectLanguagesInBDInfoAudioSection(sec.Lines) {
					applyLanguageTag(&tags, lang)
				}
			case "SUBTITLES":
				applyBDInfoSubtitleTags(&tags, sec.Lines)
			}
		}
	} else {
		// MediaInfo：分块处理 Audio/Text
		sections := splitMediaInfoSections(text)
		for _, sec := range sections {
			switch sec.Name {
			case "Audio":
				// 收集该段全部语种：一条 Audio 段里可能同时出现 `Title: 国语` 与 `Language: zh`，
				// 只取首个命中会漏掉后续语种线索（多音轨种子尤其明显）。
				for _, lang := range detectLanguagesInMediaInfoAudioSection(sec.Lines) {
					applyLanguageTag(&tags, lang)
				}
			case "Text":
				applySubtitleTagsFromTextSection(&tags, sec.Lines)
			}
		}
	}

	// 高帧率/高码率：全局提取
	if fr := extractFrameRateFPS(text); fr > 50 {
		tags = appendUniqueStringLocal(tags, "高帧率")
	}
	if bitrate := extractOverallBitrateMbps(text); bitrate > 10 {
		tags = appendUniqueStringLocal(tags, "高码率")
	}

	return tags
}

type mediaInfoSection struct {
	Name  string
	Lines []string
}

func splitMediaInfoSections(text string) []mediaInfoSection {
	lines := strings.Split(text, "\n")
	reHeader := regexp.MustCompile(`(?i)^(General|Video|Audio|Text|Menu|Chapters)(\s*#\d+)?$`)

	sections := make([]mediaInfoSection, 0, 12)
	current := mediaInfoSection{Name: "", Lines: []string{}}
	flush := func() {
		if strings.TrimSpace(current.Name) == "" || len(current.Lines) == 0 {
			current = mediaInfoSection{Name: "", Lines: []string{}}
			return
		}
		sections = append(sections, current)
		current = mediaInfoSection{Name: "", Lines: []string{}}
	}

	for _, line := range lines {
		stripped := strings.TrimSpace(line)
		if reHeader.MatchString(stripped) {
			flush()
			current.Name = strings.Fields(stripped)[0]
			current.Lines = []string{}
			continue
		}
		if strings.TrimSpace(current.Name) == "" {
			continue
		}
		if stripped == "" {
			continue
		}
		current.Lines = append(current.Lines, stripped)
	}
	flush()
	return sections
}

// splitBDInfoSections 按 BDInfo 的大写段头（`AUDIO:` / `SUBTITLES:` / `DISC INFO:` 等）切分文本。
// 参数/返回：text 为 BDInfo 文本；返回按段头切分后的段落（段名不含冒号）。
// 失败场景：无段头时返回空切片——调用方不得回退全文扫描，否则会重新引入字幕污染。
// 副作用：无。
func splitBDInfoSections(text string) []mediaInfoSection {
	// 先修复丢失换行导致的粘连表格行（如 `...24-bit)DTS Audio  Chinese...`），
	// 否则按行取第二列语言时会整行漏掉被粘连的音轨/字幕行。
	text = parser.NormalizeBDInfoGluedRows(text)
	reHeader := regexp.MustCompile(`^([A-Z][A-Z0-9 _\-]{2,}):\s*$`)

	sections := make([]mediaInfoSection, 0, 8)
	current := mediaInfoSection{Name: "", Lines: []string{}}
	flush := func() {
		if strings.TrimSpace(current.Name) == "" || len(current.Lines) == 0 {
			current = mediaInfoSection{Name: "", Lines: []string{}}
			return
		}
		sections = append(sections, current)
		current = mediaInfoSection{Name: "", Lines: []string{}}
	}

	for _, line := range strings.Split(text, "\n") {
		stripped := strings.TrimSpace(line)
		if match := reHeader.FindStringSubmatch(stripped); match != nil {
			flush()
			current.Name = strings.TrimSpace(match[1])
			current.Lines = []string{}
			continue
		}
		if strings.TrimSpace(current.Name) == "" {
			continue
		}
		if stripped == "" {
			continue
		}
		current.Lines = append(current.Lines, stripped)
	}
	flush()
	return sections
}

var reBDInfoColumnGap = regexp.MustCompile(`\s{2,}`)

// bdinfoSecondColumn 取 BDInfo 表格行的第 2 列（AUDIO/SUBTITLES 段里即语言列）。
// 参数/返回：line 为一行文本；返回该行第 2 列内容，取不到时返回空字符串。
// 失败场景：空行、单列行、无列分隔（2 个以上空格）的行均返回空字符串。
// 副作用：无。
func bdinfoSecondColumn(line string) string {
	fields := reBDInfoColumnGap.Split(strings.TrimSpace(line), -1)
	if len(fields) < 2 {
		return ""
	}
	return strings.TrimSpace(fields[1])
}

// detectLanguagesInBDInfoAudioSection 从 BDInfo 的 AUDIO 段提取音轨语种。
// BDInfo 的 AUDIO 段是「Codec / Language / Bitrate / Description」四列，
// 语言固定在第 2 列，且该段没有 MediaInfo 那样的 Title 字段。
// 表头（Codec Language Bitrate Description）与分隔线行不会命中语种关键词，天然被跳过。
func detectLanguagesInBDInfoAudioSection(lines []string) []string {
	languages := make([]string, 0, 4)
	for _, line := range lines {
		column := bdinfoSecondColumn(line)
		if column == "" {
			continue
		}
		if lang := detectLanguageByKeyword(strings.ToLower(column)); lang != "" {
			languages = appendUniqueStringLocal(languages, lang)
		}
	}
	return languages
}

// applyBDInfoSubtitleTags 从 BDInfo 的 SUBTITLES 段提取「中字 / 英字」。
// 与 MediaInfo 路径口径一致：只在该段出现中文/英文线索时才打标。
func applyBDInfoSubtitleTags(tags *[]string, lines []string) {
	if tags == nil || len(lines) == 0 {
		return
	}
	for _, line := range lines {
		lower := strings.ToLower(line)
		if isChineseSubtitleLanguageValue(lower) {
			*tags = appendUniqueStringLocal(*tags, "中字")
		}
		if strings.Contains(lower, "english") {
			*tags = appendUniqueStringLocal(*tags, "英字")
		}
	}
}

func detectLanguageByKeyword(lowerText string) string {
	// ISO 639 的 zh / zho / chi 都代表中文：MediaInfo 里极常见 `Language: zh-CN`、`Language: zho`，
	// 而下面的关键词表只有 chinese / mandarin / 中文，会把这些音轨漏判成「无中文音轨」。
	// 先做前缀判定，避免 `zh` 作为子串误伤其它语种名称。
	normalized := strings.TrimSpace(lowerText)
	switch {
	case normalized == "zh", normalized == "zho", normalized == "chi",
		strings.HasPrefix(normalized, "zh-"), strings.HasPrefix(normalized, "zh_"):
		return "国语"
	}
	// 两/三字母 ISO 639 代码（`Language : en-US`、`Language : jpn`）：关键词表里只有全称，
	// 不兜底会把这些音轨当成「没有语种线索」。只做整值精确匹配，不会误伤正文。
	if lang := detectLanguageByISOCode(normalized); lang != "" {
		return lang
	}

	type rule struct {
		lang     string
		keywords []string
	}
	// ⚠️ 规则顺序即优先级：粤语/台配必须排在国语之前，否则 `Chinese (Cantonese)`、
	// `Chinese (Taiwan)`、`Taiwan Mandarin`、`台配国语` 都会先被国语规则里的
	// chinese / mandarin 子串命中而误判成国语（2026-09-26 实测）。
	// 单独出现的 `chinese` 仍归国语（华语片中文音轨的默认口径）。
	rules := []rule{
		{"粤语", []string{"cantonese", "粤语", "广东话", "hongkong"}},
		{"台配", []string{"taiwan mandarin", "taiwanese", "taiwan", "台配", "台湾", "台语", "闽南语"}},
		{"国语", []string{"mandarin", "cmn", "chinese", "中文", "国语", "普通话", "mainland", "mandrin"}},
		{"英语", []string{"english", "英语"}},
		{"日语", []string{"japanese", "日语"}},
		{"韩语", []string{"korean", "韩语"}},
		{"法语", []string{"french", "法语"}},
		{"德语", []string{"german", "德语"}},
		{"俄语", []string{"russian", "俄语"}},
		{"印地语", []string{"hindi", "印地语"}},
		{"西班牙语", []string{"spanish", "西班牙语", "latin america"}},
		{"葡萄牙语", []string{"portuguese", "葡萄牙语", "br"}},
		{"意大利语", []string{"italian", "意大利语"}},
		{"泰语", []string{"thai", "泰语"}},
		{"阿拉伯语", []string{"arabic", "阿拉伯语", "sa"}},
	}
	for _, rule := range rules {
		for _, keyword := range rule.keywords {
			if keyword == "" {
				continue
			}
			if strings.Contains(lowerText, strings.ToLower(keyword)) {
				return rule.lang
			}
		}
	}
	return ""
}

func applyLanguageTag(tags *[]string, language string) {
	if tags == nil || strings.TrimSpace(language) == "" {
		return
	}
	switch language {
	case "国语", "粤语", "台配":
		*tags = appendUniqueStringLocal(*tags, language)
	default:
		*tags = appendUniqueStringLocal(*tags, language)
		*tags = appendUniqueStringLocal(*tags, "外语")
	}
}

// 语种标签候选：仅这三类参与「以 MediaInfo 为准」的校正。
// 其余语种（英语/日语/…）不参与，避免源站标签与音轨大小写/别名差异造成误删。
var audioLanguageTagCandidates = []string{"国语", "粤语", "台配"}

// DetectAudioLanguagesFromMediaText 收集媒体文本中**全部**音轨语种（不带 tag. 前缀）。
// 与 extractRawTagsFromMediaText 不同：后者每个 Audio 段只取首个命中语种，
// 本函数按段逐条收集，用于「以 MediaInfo 为准」校正源站语种标签。
// 参数/返回：mediaText 为 MediaInfo/BDInfo 原文；isBDInfo 决定解析路径；返回去重后的语种列表。
// 失败场景：文本为空、无 Audio 段或无任何语种线索时返回空切片。
// 副作用：无。
func DetectAudioLanguagesFromMediaText(mediaText string, isBDInfo bool) []string {
	text := strings.TrimSpace(parser.SanitizeMediaTextForAnalysis(mediaText))
	if text == "" {
		return []string{}
	}

	languages := make([]string, 0, 4)
	for _, sec := range splitMediaInfoOrBDInfoSections(text, isBDInfo) {
		isAudioSection := false
		if isBDInfo {
			isAudioSection = strings.EqualFold(sec.Name, "AUDIO")
		} else {
			isAudioSection = strings.EqualFold(sec.Name, "Audio")
		}
		if !isAudioSection {
			continue
		}
		if isBDInfo {
			for _, lang := range detectLanguagesInBDInfoAudioSection(sec.Lines) {
				languages = appendUniqueStringLocal(languages, lang)
			}
			continue
		}
		for _, lang := range detectLanguagesInMediaInfoAudioSection(sec.Lines) {
			languages = appendUniqueStringLocal(languages, lang)
		}
	}
	return languages
}

func splitMediaInfoOrBDInfoSections(text string, isBDInfo bool) []mediaInfoSection {
	if isBDInfo {
		return splitBDInfoSections(text)
	}
	return splitMediaInfoSections(text)
}

// detectLanguagesInMediaInfoAudioSection 收集 MediaInfo 单个 Audio 段中出现的全部语种。
// 与「取首个命中即返回」的老做法不同：一段里可能同时有 `Title: 国语` 与 `Language: zh`，
// 只取第一个会漏掉其余语种线索。
func detectLanguagesInMediaInfoAudioSection(lines []string) []string {
	languages := make([]string, 0, 2)
	for _, line := range lines {
		lower := strings.ToLower(line)
		isTitle := strings.Contains(lower, "title") && strings.Contains(lower, ":")
		isLanguage := strings.HasPrefix(lower, "language") && strings.Contains(lower, ":")
		if !isTitle && !isLanguage {
			continue
		}
		value := strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
		if lang := detectLanguageByKeyword(strings.ToLower(value)); lang != "" {
			languages = appendUniqueStringLocal(languages, lang)
		}
	}
	return languages
}

// ReconcileAudioLanguageTagsWithMediaText 以 MediaInfo/BDInfo 的实际音轨语种为准，剔除矛盾的中文语种标签。
// 规则：仅当媒体文本能解析出**至少一个音轨语种**时才执行校正；
// 源站标签里的「国语/粤语/台配」若未出现在音轨语种集合中，视为源站误标并丢弃
// （典型场景：源站详情页标签挂了「国语」，但文件只有一条 English 音轨）。
// 参数/返回：tags 为原始标签列表（可能带 tag. 前缀）；mediaText/isBDInfo 为媒体文本；返回校正后的标签列表。
// 失败场景：媒体文本为空、无 Audio 段或无任何语种线索时**原样返回**，不做任何删减。
// 副作用：无。
func ReconcileAudioLanguageTagsWithMediaText(tags []string, mediaText string, isBDInfo bool) []string {
	if len(tags) == 0 {
		return tags
	}
	audioLanguages := DetectAudioLanguagesFromMediaText(mediaText, isBDInfo)
	if len(audioLanguages) == 0 {
		return tags
	}
	available := map[string]struct{}{}
	for _, lang := range audioLanguages {
		available[lang] = struct{}{}
	}

	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		bare := strings.TrimSpace(tag)
		if len(bare) >= 4 && strings.EqualFold(bare[:4], "tag.") {
			bare = strings.TrimSpace(bare[4:])
		}
		if isAudioLanguageTagCandidate(bare) {
			if _, ok := available[bare]; !ok {
				continue
			}
		}
		result = append(result, tag)
	}
	return result
}

func isAudioLanguageTagCandidate(bare string) bool {
	for _, candidate := range audioLanguageTagCandidates {
		if bare == candidate {
			return true
		}
	}
	return false
}

// ReconcileHDRTagsWithMediaText 以 MediaInfo/BDInfo 的实际 HDR 标准为准，剔除与之矛盾的 HDR 标签。
// 规则：仅当媒体文本能解析出「HDR Vivid（菁彩HDR）」时才执行校正——菁彩HDR 与 HDR10/HDR10+
// 是互斥的（一个片源要么是 Vivid、要么是 HDR10 家族，不会同时），源站常把 Vivid 片源误标成
// HDR10/HDR10+，照搬会污染目标站的技术标签。
// 与语种校正的差异：这里只做「菁彩HDR 优先」这一种互斥，不处理 DoVi 与 HDR10 的共存
// （Dolby Vision 通常带 HDR10 基础层，二者可同时成立，不能误删）。
// 参数/返回：tags 为原始标签列表（可能带 tag. 前缀）；mediaText/isBDInfo 为媒体文本；返回校正后的标签列表。
// 失败场景：媒体文本为空、解析不出菁彩HDR 时原样返回，不做任何删减。
// 副作用：无。
func ReconcileHDRTagsWithMediaText(tags []string, mediaText string, isBDInfo bool) []string {
	if len(tags) == 0 {
		return tags
	}
	hdr := processingmedia.ExtractHDRInfoFromMediaText(mediaText, isBDInfo)
	upper := strings.ToUpper(strings.TrimSpace(hdr.StandardTag))
	if !strings.Contains(upper, "VIVID") {
		return tags
	}

	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		bare := strings.TrimSpace(tag)
		if len(bare) >= 4 && strings.EqualFold(bare[:4], "tag.") {
			bare = strings.TrimSpace(bare[4:])
		}
		bareUpper := strings.ToUpper(bare)
		// 菁彩HDR 优先：丢弃与之互斥的 HDR10 / HDR10+ 标签。
		if strings.Contains(bareUpper, "HDR10") {
			continue
		}
		result = append(result, tag)
	}
	return result
}

// isMediaDerivedHDRStandardTag 判断标准标签是否属于「只认 MediaInfo/BDInfo」的 HDR 类标签。
// 口径（2026-12-28 老卫确认）：HDR / HDR10 / HDR10+ / 杜比 四类标签完全由媒体文本识别，
// 源站徽章、标题组件、副标题、已存标签等非媒体线索一律不得产出这些标签。
func isMediaDerivedHDRStandardTag(tag string) bool {
	trimmed := strings.TrimSpace(tag)
	switch {
	case strings.EqualFold(trimmed, "tag.HDR"),
		strings.EqualFold(trimmed, "tag.HDR10"),
		strings.EqualFold(trimmed, "tag.HDR10+"):
		return true
	case trimmed == "tag.杜比":
		return true
	}
	return false
}

// StripMediaDerivedHDRRawTags 从非媒体来源的原始标签候选中剔除 HDR 类标签。
// 参数/返回：rawTags 为源站标签/标题组件/副标题/简介/已存标签等候选；siteCode 用于站点标签映射；
// 返回剔除后的候选列表（媒体文本产出的标签由调用方在之后单独追加）。
// 失败场景：无（映射表缺失时仅按标准键精确匹配剔除）。
// 副作用：无。
func StripMediaDerivedHDRRawTags(rawTags []string, siteCode string) []string {
	if len(rawTags) == 0 {
		return rawTags
	}
	siteTable := loadSiteTagMappingTable(siteCode)
	globalTable := loadGlobalTagMappingTable()
	result := make([]string, 0, len(rawTags))
	for _, raw := range rawTags {
		if standard := normalizeStandardTagKey(raw); standard != "" {
			if isMediaDerivedHDRStandardTag(standard) {
				continue
			}
			result = append(result, raw)
			continue
		}
		tag := normalizeRawTagForMapping(raw)
		if tag != "" {
			if mapped, ok := resolveTagMapping(tag, siteTable, globalTable); ok && isMediaDerivedHDRStandardTag(mapped) {
				continue
			}
		}
		result = append(result, raw)
	}
	return result
}

// ApplyMediaDerivedHDRTags 以 MediaInfo/BDInfo 为唯一来源重建标准标签里的 HDR 类标签。
// 用途：手工回写等「直接拿着标准标签列表」的链路，先移除其中的 HDR 类标签，再按媒体文本补回。
// 参数/返回：standardTags 为已标准化的标签；mediaText 为媒体文本（为空时不补任何 HDR 标签）；
// siteCode 用于站点标签映射；返回重建后的标签列表。
// 失败场景：无。
// 副作用：无。
func ApplyMediaDerivedHDRTags(standardTags []string, mediaText string, siteCode string) []string {
	result := make([]string, 0, len(standardTags)+2)
	for _, tag := range standardTags {
		if isMediaDerivedHDRStandardTag(tag) {
			continue
		}
		result = append(result, tag)
	}
	trimmedMedia := strings.TrimSpace(mediaText)
	if trimmedMedia == "" {
		return result
	}
	_, isBDInfo, _ := processingmedia.ValidateMediaInfoFormat(trimmedMedia)
	mapped, _ := MapTagsToStandard(ExtractRawTagsFromMediaText(trimmedMedia, isBDInfo), siteCode)
	for _, tag := range mapped {
		if !isMediaDerivedHDRStandardTag(tag) {
			continue
		}
		result = appendUniqueStringLocal(result, tag)
	}
	return result
}

// isChineseSubtitleLanguageValue 判断字幕轨的语种值是否属于中文（含简繁与 ISO 639 代码）。
// 参数/返回：value 为 `Language:` / `Title:` 行冒号后的原始值；返回 true 表示中文轨。
// 失败场景：空值返回 false。
// 副作用：无。
//
// 覆盖 MediaInfo/BDInfo 的常见写法：`Chinese`、`zh`、`zh-CN`、`zh-Hans`、`zho`、`chi`、`简体`、`繁体`、`中文`。
// 早先只认 chinese/简体/繁体/chs/cht，导致 `Language: zh` 与 `Language: 中文` 的种子漏打「中字」。
func isChineseSubtitleLanguageValue(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return false
	}
	if containsAnySubstring(normalized, []string{"chinese", "简体", "繁体", "簡體", "繁體", "chs", "cht", "中文", "中字"}) {
		return true
	}
	switch {
	case normalized == "zh", normalized == "zho", normalized == "chi",
		strings.HasPrefix(normalized, "zh-"), strings.HasPrefix(normalized, "zh_"):
		return true
	}
	return false
}

func applySubtitleTagsFromTextSection(tags *[]string, lines []string) {
	if tags == nil || len(lines) == 0 {
		return
	}
	for _, line := range lines {
		lower := strings.ToLower(line)
		if !strings.Contains(lower, "language") && !strings.Contains(lower, "title") {
			continue
		}
		if !strings.Contains(lower, ":") {
			continue
		}
		value := strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
		valueLower := strings.ToLower(value)
		if isChineseSubtitleLanguageValue(valueLower) {
			*tags = appendUniqueStringLocal(*tags, "中字")
		}
		if containsAnySubstring(valueLower, []string{"english"}) {
			*tags = appendUniqueStringLocal(*tags, "英字")
		}
	}
}

func extractFrameRateFPS(text string) float64 {
	text = normalizeMediaInfoWhitespace(text)
	re := regexp.MustCompile(`(?i)Frame\s*rate\s*:\s*([\d.]+)\s*(?:\([\d/]+\))?\s*FPS`)
	match := re.FindStringSubmatch(text)
	if len(match) < 2 {
		return 0
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(match[1]), 64)
	if err != nil {
		return 0
	}
	return value
}

func extractOverallBitrateMbps(text string) float64 {
	text = normalizeMediaInfoWhitespace(text)
	re := regexp.MustCompile(`(?i)Overall\s*bit\s*rate\s*:\s*([\d\s.]+)\s*(Mb/s|kb/s|Kbps|Mbps)`)
	match := re.FindStringSubmatch(text)
	if len(match) < 3 {
		return 0
	}
	number := strings.NewReplacer(" ", "", "\u00a0", "", "\u2007", "", "\u202f", "").Replace(strings.TrimSpace(match[1]))
	value, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0
	}
	unit := strings.ToLower(strings.TrimSpace(match[2]))
	switch unit {
	case "kb/s", "kbps":
		return value / 1000
	default:
		return value
	}
}

var mediaInfoWhitespaceReplacer = strings.NewReplacer(
	"\u00a0", " ", // &nbsp;
	"\u2007", " ", // &numsp;
	"\u202f", " ", // narrow no-break space
)

func normalizeMediaInfoWhitespace(text string) string {
	if strings.IndexAny(text, "\u00a0\u2007\u202f") == -1 {
		return text
	}
	return mediaInfoWhitespaceReplacer.Replace(text)
}

func containsAnySubstring(text string, keywords []string) bool {
	for _, keyword := range keywords {
		if keyword == "" {
			continue
		}
		if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}

func splitByCommonDelimiters(text string) []string {
	parts := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '/', '／', '|', '、', ',', '，', ';', '；', ' ':
			return true
		default:
			return false
		}
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// ExtractRawTagsFromTitleComponents 从标题组件提取原始标签。
func ExtractRawTagsFromTitleComponents(components []map[string]any) []string {
	return extractRawTagsFromTitleComponents(components)
}

// ExtractRawTagsFromSubtitle 从副标题提取原始标签。
func ExtractRawTagsFromSubtitle(subtitle string) []string {
	return extractRawTagsFromSubtitle(subtitle)
}

// ExtractRawTagsFromDescriptionLanguage 从简介正文的「语言」行提取原始语种标签。
func ExtractRawTagsFromDescriptionLanguage(description string) []string {
	return extractRawTagsFromDescriptionLanguage(description)
}

// ExtractTagsFromDescriptionCategory 从简介类别提取标准 tag.* 标签。
func ExtractTagsFromDescriptionCategory(description string) []string {
	return extractTagsFromDescriptionCategory(description)
}

// ExtractTagsFromDescriptionScore 从简介豆瓣评分提取标准 tag.* 标签。
func ExtractTagsFromDescriptionScore(description string) []string {
	return extractTagsFromDescriptionScore(description)
}

// ExtractRawTagsFromMediaText 从媒体文本提取原始标签。
func ExtractRawTagsFromMediaText(mediaText string, isBDInfo bool) []string {
	return extractRawTagsFromMediaText(mediaText, isBDInfo)
}

// ExtractRawTagsFromAudioCodec 按与标准值同源的口径从标题+媒体文本推断音频编码原始标签。
// 目前仅产出 Atmos：判定复用 extract.InferAudioCodecKey（MediaInfo Format 优先 → 标题 token → 合并文本 token，
// 并在同族编码内按 Atmos 线索升级），与站点「音频编码」字段（audio.truehd_atmos / audio.ddp_atmos）完全同源，避免两处口径漂移。
// 背景：extractRawTagsFromTitleComponents 只认标题组件的「音频编码」字段，
// 标题漏写 Atmos（如只有 TrueHD7.1）时标签会丢 Atmos，而标准值仍能判出（2026-10-09 实测）。
// 参数/返回：title 为种子标题；mediaText 为 MediaInfo/BDInfo 原文；命中全景声时返回 ["Atmos"]。
// 失败场景：标题与媒体文本都无线索时返回空切片。
// 副作用：无。
func ExtractRawTagsFromAudioCodec(title, mediaText string) []string {
	if parser.AudioCodecKeyIndicatesAtmos(parser.InferAudioCodecKey(title, mediaText)) {
		return []string{"Atmos"}
	}
	return []string{}
}

func processingExtractHDRInfoFromMediaText(text string, isBDInfo bool) processingmedia.HDRInfo {
	return processingmedia.ExtractHDRInfoFromMediaText(text, isBDInfo)
}

func appendUniqueStringLocal(items []string, value string) []string {
	for _, item := range items {
		if strings.EqualFold(item, value) {
			return items
		}
	}
	return append(items, value)
}

func toStringAny(value any, fallback string) string {
	switch typed := value.(type) {
	case nil:
		return fallback
	case string:
		return typed
	case []byte:
		return string(typed)
	case int:
		return fmt.Sprintf("%d", typed)
	case int8:
		return fmt.Sprintf("%d", typed)
	case int16:
		return fmt.Sprintf("%d", typed)
	case int32:
		return fmt.Sprintf("%d", typed)
	case int64:
		return fmt.Sprintf("%d", typed)
	case uint:
		return fmt.Sprintf("%d", typed)
	case uint8:
		return fmt.Sprintf("%d", typed)
	case uint16:
		return fmt.Sprintf("%d", typed)
	case uint32:
		return fmt.Sprintf("%d", typed)
	case uint64:
		return fmt.Sprintf("%d", typed)
	case float32:
		return fmt.Sprintf("%v", typed)
	case float64:
		return fmt.Sprintf("%v", typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return fallback
	}
}
