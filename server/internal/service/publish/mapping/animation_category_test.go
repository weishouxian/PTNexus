package mapping

import "testing"

// TestAnimationTagForcesAnimationCategory 校验「带动画标签 → 分类强制归入动画」的站点规则。
// 说明：这些站点用标签表达动画属性，源站类型字段常是剧集/电影，命中标签后必须覆盖分类。
func TestAnimationTagForcesAnimationCategory(t *testing.T) {
	cases := []struct {
		site string
		want string
	}{
		{"march", "405"},
		{"hddolby", "405"},
		{"1ptba", "405"},
		{"longpt", "405"},
		{"hdvideo", "405"},
		{"novahd", "412"},
		{"zmpt", "417"},
	}
	for _, tc := range cases {
		uploadData := map[string]any{
			"standardized_params": map[string]any{
				"type": "category.tv_series",
				"tags": []any{"tag.动画"},
			},
		}
		got := ResolveBasicPublishMappings(tc.site, uploadData)["type"]
		if got != tc.want {
			t.Errorf("%s 带动画标签的分类=%q，期望 %q", tc.site, got, tc.want)
		}

		// 不带标签时保持按源站类型映射，确认规则不外溢。
		plain := map[string]any{
			"standardized_params": map[string]any{"type": "category.tv_series"},
		}
		if got := ResolveBasicPublishMappings(tc.site, plain)["type"]; got != "402" {
			t.Errorf("%s 无动画标签的分类=%q，期望 402", tc.site, got)
		}
	}
}

// TestWintersakuraAnimationTypeSplit 校验冬樱「动画 + 形态」三档细分。
func TestWintersakuraAnimationTypeSplit(t *testing.T) {
	cases := []struct {
		name string
		typ  string
		tags []any
		want string
	}{
		{"动画电影", "category.movie", []any{"tag.动画"}, "422"},
		{"动画剧集分集", "category.tv_series", []any{"tag.动画", "tag.分集"}, "413"},
		{"动画剧集合集", "category.tv_series", []any{"tag.动画"}, "423"},
		{"动画标签来自纯文本", "category.tv_series", []any{"动漫"}, "423"},
		{"非动画剧集分集不细分", "category.tv_series", []any{"tag.分集"}, "414"},
		{"非动画电影不受影响", "category.movie", nil, "401"},
	}
	for _, tc := range cases {
		uploadData := map[string]any{
			"standardized_params": map[string]any{"type": tc.typ, "tags": tc.tags},
		}
		if got := ResolveBasicPublishMappings("wintersakura", uploadData)["type"]; got != tc.want {
			t.Errorf("%s：分类=%q，期望 %q", tc.name, got, tc.want)
		}
	}
}
