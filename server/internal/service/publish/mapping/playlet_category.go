package mapping

import (
	"strings"

	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
	"github.com/pt-nexus/server/internal/service/processing/tagging"
)

// 短剧相关发布规则（2026-12 口径调整）：
//  1. 标准化类型里不再有短剧，短剧一律按「电视剧 + tag.短剧」；
//  2. 目标站自带短剧分类（mappings.type 里 playlet / micro_drama 有独立取值）时，
//     由「种子是否带短剧标签」决定是否落到该分类；
//  3. 目标站没有短剧分类时，短剧按普通电视剧发。
//
// 这样同一个种子发到不同站点时：天猫（419=短剧）走短剧分类，只有电影/剧集两档的站点走剧集，
// 不再依赖源站类型字段是否写着「短剧」。

// playletCategoryKeys 是站点 type 映射里表达「短剧」的标准键（不同站点写法不同）。
var playletCategoryKeys = []string{"category.playlet", "category.micro_drama"}

// resolvePublishCategoryType 解析提交给目标站的分类标准值。
// 参数/返回：siteCfg 为站点发布配置；typeValue 为标准化类型；tags 为种子标签集合；返回最终类型值。
// 说明：站点有独立短剧分类且种子带短剧标签时返回该站点的短剧键（交给 mappings.type 换算），
// 否则把短剧类型统一归到 category.tv_series，避免发到只有剧集分类的站点时命中不到映射。
// 失败场景：siteCfg 为空、标签为空时按类型归一处理，不报错。
// 副作用：无。
func resolvePublishCategoryType(siteCfg *SitePublishConfig, typeValue string, tags []string) string {
	normalized := strings.TrimSpace(typeValue)
	if siteCfg != nil && tagging.HasPlayletTag(tags) {
		if key := sitePlayletCategoryKey(siteCfg.Mappings["type"]); key != "" {
			return key
		}
	}
	return tagging.NormalizePlayletCategoryValue(normalized)
}

// sitePlayletCategoryKey 返回站点 type 映射中表达短剧的标准键，站点没有独立短剧分类时返回空串。
// 参数/返回：typeMapping 为站点 mappings.type；返回 category.playlet 或 category.micro_drama。
// 说明：只有「短剧取值与电视剧不同」才算独立分类 —— 有些站点把 playlet 也映射到剧集编号
// （如 chdbits 的 playlet → 402 与 tv_series 相同），这类站点按剧集发即等价，无需特殊处理。
// 失败场景：映射为空或短剧取值缺失/与剧集相同返回空串。
// 副作用：无。
func sitePlayletCategoryKey(typeMapping map[string]string) string {
	if len(typeMapping) == 0 {
		return ""
	}
	tvSeries := strings.TrimSpace(typeMapping["category.tv_series"])
	for _, key := range playletCategoryKeys {
		value := strings.TrimSpace(typeMapping[key])
		if value == "" {
			continue
		}
		if tvSeries != "" && value == tvSeries {
			continue
		}
		return key
	}
	return ""
}

// applyPlayletTag 按短剧规则补 tag.短剧。
// 参数/返回：tags 为汇总后的标签列表；uploadData 提供 mediainfo；standardized 提供标准化类型；返回补充后的标签列表。
// 说明：发种链路自己兜一次 —— 存量的旧种子入库时还没有短剧标签，
// 但类型是短剧或单集不足 5 分钟的种子，发种时仍应带上短剧标签并参与目标站分类判断。
// 失败场景：uploadData/standardized 缺失、已有短剧标签或判定不命中时原样返回。
// 副作用：无。
func applyPlayletTag(tags []string, uploadData map[string]any, standardized map[string]any) []string {
	if uploadData == nil || standardized == nil {
		return tags
	}
	if tagging.HasPlayletTag(tags) {
		return tags
	}
	typeValue := strings.TrimSpace(toStringAnyBasic(standardized["type"], ""))
	mediainfo := strings.TrimSpace(toStringAnyBasic(uploadData["mediainfo"], ""))
	_, isBDInfo, _ := processingmedia.ValidateMediaInfoFormat(mediainfo)
	matched, _ := tagging.DetectPlayletRawTag(typeValue, mediainfo, isBDInfo)
	if !matched {
		return tags
	}
	return append(tags, "tag."+tagging.PlayletTag)
}

// CollectUploadTags 汇总发布数据中的全部标签（标准化标签 + 源站标签 + 自动补全的短剧标签）。
// 参数/返回：uploadData 为标准化发布数据；返回去重后的标签列表。
// 失败场景：uploadData 为空时返回空列表。
// 副作用：无。
func CollectUploadTags(uploadData map[string]any) []string {
	standardized, _ := uploadData["standardized_params"].(map[string]any)
	if standardized == nil {
		standardized = map[string]any{}
	}
	return collectAllTags(uploadData, standardized)
}
