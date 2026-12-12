package autoseed

import (
	"strings"

	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/processing/tagging"
)

// autoSeedTVResourceTypes 是自动发种「电视剧」的类型口径。
//
// 抓取链路的 type 已被 tagging.NormalizePlayletCategoryValue 归一（短剧并入 category.tv_series），
// 所以正常情况只会收到标准键；这里额外兼容 RSS 预分类给出的中文「电视剧」（classifyEntry）
// 与站点别名，避免类型字符串不同导致漏拦。
var autoSeedTVResourceTypes = []string{
	"category.tv_series",
	"category.tv_shows",
	"tv_series",
	"tv_shows",
	"电视剧",
	"剧集",
	"短剧",
}

// autoSeedIsTVResource 判断自动发种记录的资源类型是否为电视剧。
// 参数/返回：resourceType 为 auto_seed_items.resource_type（标准键或中文别名）；是电视剧返回 true。
// 失败场景：空值与未知类型一律返回 false（不拦非电视剧资源）。
// 副作用：无。
func autoSeedIsTVResource(resourceType string) bool {
	value := strings.ToLower(strings.TrimSpace(resourceType))
	if value == "" {
		return false
	}
	for _, candidate := range autoSeedTVResourceTypes {
		if value == candidate {
			return true
		}
	}
	return false
}

// autoSeedHasEpisodeTag 判断自动发种记录的标签里是否带「分集」。
// 参数/返回：tagsJSON 为 auto_seed_items.tags_json；命中分集返回 true。
// 失败场景：JSON 解析失败按「无分集标签」处理，不误拦。
//
// 为什么只认标签：分集标签由抓取链路的 tagging.DetectEpisodeTag 产出，该判定已经结合了
// 种子内文件名（集号数量）与简介总集数，能区分「单集/小范围连载」和「整季包」。
// 在自动发种这一层只按标题里的 SxxExx 正则复判的话，S01E01-E12 这类整季合集会误判成分集。
// 副作用：无。
func autoSeedHasEpisodeTag(tagsJSON string) bool {
	tags := tagging.DetectRestrictedTags(parseJSONStrings(tagsJSON))
	for _, tag := range tags {
		if tagging.IsEpisodeRestrictedTag(tag) {
			return true
		}
	}
	return false
}

// autoSeedEpisodeRejectReason 判断自动发种条目是否为「电视剧 + 分集」，是则返回不加入下载器的原因。
// 参数/返回：rule 为条目所属规则（可为 nil）；item 为待推送记录。
// 命中「电视剧 + 分集且规则未允许分集」时返回可直接展示的拒绝原因，否则返回空串。
//
// 口径：
//  1. 只拦电视剧 —— 电影的资源类型不是电视剧，即便标题带集号也照常下载；
//  2. 分集证据只认抓取阶段打上的「分集」标签（见 autoSeedHasEpisodeTag）；
//  3. 放行与否只认规则自身的 allow_episode 开关，不再参考目标站是否开启分集发布 ——
//     站点管理里的「允许发布分集」（sites.allow_episode_publish）只决定「能不能发布到该站」，
//     与「要不要下载」解耦：
//     下载器里存着分集、稍后换站发布或先做种，都是合法用法；
//  4. rule 为 nil 按「不允许」处理（fail-closed）。
//
// 该原因故意不写进 isRetryableAutoSeedRejectReason 的可重试标记里：RSS 每轮重试都会重新抓一次
// 详情页，对整批分集资源是纯浪费；需要放行时由用户改规则开关或在列表里手动推送（手动推送不走本判定）。
// 副作用：无。
func autoSeedEpisodeRejectReason(rule *repository.AutoSeedRule, item *repository.AutoSeedItem) string {
	if item == nil || !autoSeedIsTVResource(item.ResourceType) {
		return ""
	}
	if !autoSeedHasEpisodeTag(item.TagsJSON) {
		return ""
	}
	if rule != nil && rule.AllowEpisode {
		return ""
	}
	return "因剧集分集不允许加入下载器（规则未开启「允许分集」）"
}
