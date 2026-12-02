package persist

import (
	"strings"

	processingrepair "github.com/pt-nexus/server/internal/service/processing/repair"
)

// SeedDataRefreshPlan 描述缓存行里缺失或过时的字段，用于决定转种命中缓存后要补跑哪些步骤。
// 口径：按字段完整性重跑（用户确认），is_reviewed=true 的行整行跳过，绝不覆盖人工确认过的内容。
type SeedDataRefreshPlan struct {
	// Content 表示海报或正文为空，需要重跑第 2 步（PTGen 海报+正文）。
	Content bool
	// Mediainfo 表示媒体信息缺失或上次未跑完，需要重跑第 3 步（MediaInfo/BDInfo）。
	Mediainfo bool
	// Screenshots 表示截图数量少于当前设置，需要重跑第 4 步。
	Screenshots bool
}

// Empty 判断计划是否无需执行任何刷新。
// 参数/返回：返回 true 表示三个步骤都齐全，可直接使用缓存。
// 副作用：无。
func (p SeedDataRefreshPlan) Empty() bool {
	return !p.Content && !p.Mediainfo && !p.Screenshots
}

// Describe 返回便于日志展示的缺失项描述。
// 参数/返回：返回形如「正文/海报、媒体信息、截图」的文案；计划为空时返回「数据完整」。
// 副作用：无。
func (p SeedDataRefreshPlan) Describe() string {
	items := make([]string, 0, 3)
	if p.Content {
		items = append(items, "海报/正文")
	}
	if p.Mediainfo {
		items = append(items, "媒体信息")
	}
	if p.Screenshots {
		items = append(items, "截图")
	}
	if len(items) == 0 {
		return "数据完整"
	}
	return strings.Join(items, "、")
}

// BuildSeedDataRefreshPlan 依据缓存行与当前「获取图片数量」配置，判定需要补跑哪些步骤。
// 参数/返回：row 为 seed_parameters 原始行；screenshotCount 为设置里的截图数量（<=0 时不校验截图）。
// 失败场景：row 为空时返回空计划（不做任何刷新）。
// 副作用：无。
//
// 判定细则：
//   - is_reviewed=true → 整行跳过。
//   - 海报或正文为空 → 重跑 PTGen（只补空，不覆盖已有内容）。
//   - mediainfo_status 为 queued/failed 或 mediainfo 为空，且当前不是 processing（BDInfo 正在跑）
//     → 重跑媒体信息；processing 时不重复触发，避免每次转种都重启一遍 BDInfo。
//   - 有效截图数少于配置数量 → 重跑截图。
func BuildSeedDataRefreshPlan(row map[string]any, screenshotCount int) SeedDataRefreshPlan {
	if len(row) == 0 {
		return SeedDataRefreshPlan{}
	}
	if BoolFromAny(row["is_reviewed"]) {
		return SeedDataRefreshPlan{}
	}

	plan := SeedDataRefreshPlan{}
	if strings.TrimSpace(toStringAny(row["poster"], "")) == "" || strings.TrimSpace(toStringAny(row["body"], "")) == "" {
		plan.Content = true
	}

	mediainfoStatus := strings.TrimSpace(strings.ToLower(toStringAny(row["mediainfo_status"], "")))
	mediainfoText := strings.TrimSpace(toStringAny(row["mediainfo"], ""))
	switch mediainfoStatus {
	case "processing":
		// BDInfo 正在后台跑，本轮不重复触发。
	case "completed":
		plan.Mediainfo = mediainfoText == ""
	default:
		plan.Mediainfo = true
	}

	if screenshotCount > 0 {
		images := processingrepair.ExtractImageURLsFromText(toStringAny(row["screenshots"], ""))
		if len(images) < screenshotCount {
			plan.Screenshots = true
		}
	}
	return plan
}
