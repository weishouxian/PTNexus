package tagging

import (
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
)

// RecomputeStandardTags 根据当前种子文本信息重新计算标准化 tags。
// 参数/返回：siteCode 用于读取站点 tag 映射；title/subtitle/statement/body/mediainfo/titleComponents 为种子信息；medium 为当前标准媒介（用于校正媒介类标签）；
// typeValue 为当前标准化类型（category.tv_series 等），用于短剧标签与类型归一；
// source 为标准化产地（source.china 等），用于华语片「国语/中字」兜底；
// savePath/torrentNameForPath/downloaderID/rootConfig 用于完结检测；
// existingTags 会被当作候选来源之一（避免丢失已存在的有效标准标签）。
// 失败场景：映射配置缺失或媒体文本为空时，会输出更少的标签，但不会返回错误。
func RecomputeStandardTags(
	siteCode string,
	title string,
	subtitle string,
	statement string,
	body string,
	mediainfo string,
	medium string,
	typeValue string,
	source string,
	titleComponents []any,
	savePath string,
	torrentNameForPath string,
	downloaderID string,
	rootConfig map[string]any,
	existingTags []string,
) ([]string, string, []string) {
	description := strings.TrimSpace(strings.Join([]string{strings.TrimSpace(statement), strings.TrimSpace(body)}, "\n"))

	rawTagCandidates := make([]string, 0, len(existingTags)+24)
	rawTagCandidates = append(rawTagCandidates, existingTags...)
	rawTagCandidates = append(rawTagCandidates, ExtractRawTagsFromTitleComponents(AnyTitleComponentsToMaps(titleComponents))...)
	rawTagCandidates = append(rawTagCandidates, ExtractRawTagsFromSubtitle(subtitle)...)
	// 正文「语言」行与副标题同等：源站写 `[b]语言[/b]汉语普通话` 时就应产出「国语」。
	rawTagCandidates = append(rawTagCandidates, ExtractRawTagsFromDescriptionLanguage(description)...)
	rawTagCandidates = append(rawTagCandidates, ExtractTagsFromDescriptionCategory(description)...)
	rawTagCandidates = append(rawTagCandidates, ExtractTagsFromDescriptionScore(description)...)

	// HDR / HDR10 / HDR10+ / 杜比 只认 MediaInfo（BDInfo）识别结果：先剔除非媒体线索带来的同类标签，再追加媒体文本产出。
	rawTagCandidates = StripMediaDerivedHDRRawTags(rawTagCandidates, siteCode)

	_, isBDInfo, _ := processingmedia.ValidateMediaInfoFormat(strings.TrimSpace(mediainfo))
	rawTagCandidates = append(rawTagCandidates, ExtractRawTagsFromMediaText(mediainfo, isBDInfo)...)
	// 音频编码标签（Atmos）与标准值同源补齐：标题漏写 Atmos 时靠 MediaInfo/BDInfo 兜底。
	rawTagCandidates = append(rawTagCandidates, ExtractRawTagsFromAudioCodec(title, mediainfo)...)

	// 本体已落到原盘档且 BDInfo 碟指纹提示 DIY 时补 DIY 原始标签，
	// 交由 MapTagsToStandard 按站点过滤（站点没配 tag.DIY 映射时自然被丢弃）。
	if shouldAddDIY, reason := ShouldAddDiscDIYRawTag(medium, mediainfo, torrentNameForPath); shouldAddDIY {
		rawTagCandidates = append(rawTagCandidates, "DIY")
		logx.Infof(tagCompletionLogModule, "按碟指纹补 DIY 标签 torrent_name=%s 依据=%s", strings.TrimSpace(torrentNameForPath), reason)
	}

	// 以 MediaInfo/BDInfo 的实际音轨语种为准，剔除源站误标的中文语种标签。
	// 典型场景：源站详情页「标签」字段挂了「国语」，但文件只有一条 English 音轨
	//（屌丝站 Until We Meet Again 2026 S01 实例）。媒体文本无音轨语种线索时不改动。
	rawTagCandidates = ReconcileAudioLanguageTagsWithMediaText(rawTagCandidates, mediainfo, isBDInfo)

	// 以 MediaInfo/BDInfo 的实际 HDR 标准为准，剔除源站误标的 HDR10/HDR10+（当本体实为菁彩HDR 时）。
	rawTagCandidates = ReconcileHDRTagsWithMediaText(rawTagCandidates, mediainfo, isBDInfo)

	// 华语片兜底：产地为中国（大陆/港台）且媒体文本没标注其他语种时，补「国语 / 中字」。
	// 必须放在 reconcile 之后：reconcile 负责剔除与音轨矛盾的源站标签，这里负责补缺失。
	rawTagCandidates = ApplyOriginLanguageTags(rawTagCandidates, mediainfo, isBDInfo, source)

	// 短剧兜底：类型是短剧、或电视剧单集不足 5 分钟时补「短剧」标签。
	// 放在语种/HDR 校正之后：短剧判定与媒体文本的语种无关，不参与相互覆盖。
	rawTagCandidates = ApplyPlayletTag(rawTagCandidates, typeValue, mediainfo, isBDInfo)

	contentName := strings.TrimSpace(title)
	if contentName == "" {
		contentName = strings.TrimSpace(torrentNameForPath)
	}
	completion := CheckCompletionStatusWithDownloaderContext(
		title,
		subtitle,
		description,
		CompletionCheckContext{
			SavePath:     savePath,
			TorrentName:  torrentNameForPath,
			ContentName:  contentName,
			DownloaderID: downloaderID,
			RootConfig:   rootConfig,
		},
	)
	if ShouldAddCompletionTag(rawTagCandidates, completion) {
		rawTagCandidates = append(rawTagCandidates, "完结")
	}

	mappedTags, unmappedTags := MapTagsToStandard(rawTagCandidates, siteCode)
	mappedTags = ReconcileMediumTagsWithStandardMedium(mappedTags, medium)
	// 简介「类别」行写“纪录/纪录片”时同步纠正类型，保证重算链路与抓取链路口径一致
	// （未审核种子重算时会回写 seed_parameters.type）。
	typeOverride := parser.InferTypeFromDescriptionCategory(description)
	// 短剧不再作为独立类型：存量 category.playlet / category.micro_drama 在这里一并归到电视剧。
	if normalized := NormalizePlayletCategoryValue(typeValue); normalized != "" && normalized != strings.TrimSpace(typeValue) {
		typeOverride = normalized
	}
	return mappedTags, typeOverride, unmappedTags
}

// ShouldAddDiscDIYRawTag 判断是否应补 DIY 原始标签，并返回命中的碟指纹证据（供日志追溯）。
// 参数/返回：medium 为当前标准媒介；mediaText 为种子本体媒体文本；releaseName 为发布名；返回是否补标签与证据说明。
// 失败场景：媒介不在原盘档、文本非 BDInfo 或无指纹命中时返回 false 与空说明。
// 副作用：无。
//
// 前置门禁是「媒介属蓝光原盘档」：媒介落到原盘档意味着碟结构已被物理证据确认过
// （抓取期文件列表含 .iso/BDMV，或刷新期确认本体跑出了 BDInfo）。没有这道门禁，
// 「源站详情页贴源盘 BDInfo」的 Remux 种子（媒介仍是 medium.remux）会被整批误标 DIY。
func ShouldAddDiscDIYRawTag(medium, mediaText, releaseName string) (bool, string) {
	if !processingmedia.IsBlurayDiscMedium(medium) {
		return false, ""
	}
	return processingmedia.IsDIYDiscByBDInfo(mediaText, releaseName)
}

// ReconcileMediumTagsWithStandardMedium 以最终标准媒介为准校正媒介类标签：
// 剔除已失效的 Remux 标签；WEB-DL / HDTV 等非原盘媒介剔除源站误标的 DIY 标签。
// 参数/返回：tags 为已映射的标准标签（tag.*）；medium 为当前标准媒介；返回校正后的标签列表。
// 失败场景：没有需要剔除的标签时原样返回，不做删减。
// 副作用：无。
//
// 背景：
//  1. 标题写 “…BluRay.Remux…” 但本体是 ISO/BDMV 原盘的转种很常见，媒介已被碟结构纠偏
//     收敛为 medium.bluray，而标签是从标题组件推的，仍留着 tag.Remux，发到站点会同时勾上原盘与 Remux。
//  2. DIY 语义只属于蓝光原盘（自制/精简原盘）。HDSky 等源站 uploader 会给 WEB-DL/HDTV
//     种子手动勾上 DIY optiontag，抓取后原样映射成 tag.DIY；非原盘媒介不可能 DIY，按媒介剔除。
func ReconcileMediumTagsWithStandardMedium(tags []string, medium string) []string {
	if len(tags) == 0 {
		return tags
	}
	dropRemux := processingmedia.ShouldDropRemuxTag(medium)
	dropDIY := processingmedia.ShouldDropDIYTag(medium)
	if !dropRemux && !dropDIY {
		return tags
	}
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if dropRemux && strings.EqualFold(trimmed, "tag.Remux") {
			continue
		}
		if dropDIY && strings.EqualFold(trimmed, "tag.DIY") {
			continue
		}
		result = append(result, tag)
	}
	return result
}

// AnyTitleComponentsToMaps 将任意数组过滤为有效 title_components 结构切片。
func AnyTitleComponentsToMaps(items []any) []map[string]any {
	if len(items) == 0 {
		return []map[string]any{}
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		component, ok := item.(map[string]any)
		if !ok {
			continue
		}
		key := strings.TrimSpace(toStringAny(component["key"], ""))
		if key == "" {
			continue
		}
		result = append(result, component)
	}
	return result
}

// TagSample 返回标签采样切片，避免日志过长。
func TagSample(tags []string, limit int) []string {
	if limit <= 0 {
		limit = 8
	}
	if len(tags) <= limit {
		return tags
	}
	return tags[:limit]
}
