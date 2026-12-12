package mapping

import (
	"strings"
	"testing"
)

// collectSubmittedTagIDs 汇总映射结果里所有 tags 字段的提交值，忽略 tags[4][0] / tags[4][] 这类命名差异。
func collectSubmittedTagIDs(mapped map[string]string) []string {
	values := make([]string, 0, len(mapped))
	for key, value := range mapped {
		if !strings.Contains(key, "tags") {
			continue
		}
		values = append(values, strings.TrimSpace(value))
	}
	return values
}

func containsSubmittedTag(mapped map[string]string, want string) bool {
	for _, value := range collectSubmittedTagIDs(mapped) {
		if value == want {
			return true
		}
	}
	return false
}

// TestEpisodeTagFallsBackToSerialTag 校验站点没有「分集」标签时，分集资源改用「连载」标签提交。
// 覆盖 0ff.cc 自由农场等 6 个只配 tag.连载 的站点（漏打连载的线上问题：230072 发到自由农场 tags=1）。
func TestEpisodeTagFallsBackToSerialTag(t *testing.T) {
	cases := []struct {
		site string
		want string
	}{
		{"pt0ffcc", "12"},
		{"luckpt", "9"},
		{"hddolby", "lz"},
		{"hdhome", "lz"},
		{"hdvideo", "28"},
		{"ubits", "23"},
	}
	for _, tc := range cases {
		uploadData := map[string]any{
			"standardized_params": map[string]any{
				"type": "category.tv_series",
				"tags": []any{"tag.分集"},
			},
		}
		mapped := ResolveBasicPublishMappings(tc.site, uploadData)
		if !containsSubmittedTag(mapped, tc.want) {
			t.Errorf("%s 分集资源未提交连载标签 %q，实际 tags=%v", tc.site, tc.want, collectSubmittedTagIDs(mapped))
		}
	}
}

// TestEpisodeTagKeepsOwnTagWhenSiteHasIt 校验站点自身配了「分集」标签时优先用它，不会被「连载」替代。
func TestEpisodeTagKeepsOwnTagWhenSiteHasIt(t *testing.T) {
	uploadData := map[string]any{
		"standardized_params": map[string]any{
			"type": "category.tv_series",
			"tags": []any{"tag.分集"},
		},
	}
	mapped := ResolveBasicPublishMappings("novahd", uploadData)
	if !containsSubmittedTag(mapped, "9") {
		t.Errorf("novahd 分集标签应提交 9，实际 tags=%v", collectSubmittedTagIDs(mapped))
	}
	if containsSubmittedTag(mapped, "18") {
		t.Errorf("novahd 已有分集标签，不应改投连载 18，实际 tags=%v", collectSubmittedTagIDs(mapped))
	}
}

// TestSerialTagNotAddedWithoutEpisodeTag 校验非分集资源不会被兜底规则误打连载。
func TestSerialTagNotAddedWithoutEpisodeTag(t *testing.T) {
	cases := []struct {
		site     string
		wantDiff string
	}{
		{"pt0ffcc", "12"},
		{"luckpt", "9"},
	}
	for _, tc := range cases {
		uploadData := map[string]any{
			"standardized_params": map[string]any{
				"type": "category.movie",
				"tags": []any{"tag.国语"},
			},
		}
		mapped := ResolveBasicPublishMappings(tc.site, uploadData)
		if containsSubmittedTag(mapped, tc.wantDiff) {
			t.Errorf("%s 无分集标签却提交了连载 %q，实际 tags=%v", tc.site, tc.wantDiff, collectSubmittedTagIDs(mapped))
		}
	}
}

// TestEpisodeTagFallbackCombinesWithOtherTags 校验兜底与其它标签共存（自由农场真实场景：分集 + HDR）。
func TestEpisodeTagFallbackCombinesWithOtherTags(t *testing.T) {
	uploadData := map[string]any{
		"standardized_params": map[string]any{
			"type": "category.tv_series",
			"tags": []any{"tag.分集", "tag.HDR", "tag.中字"},
		},
	}
	mapped := ResolveBasicPublishMappings("pt0ffcc", uploadData)
	for _, want := range []string{"12", "7", "6"} {
		if !containsSubmittedTag(mapped, want) {
			t.Errorf("自由农场应同时提交标签 %q，实际 tags=%v", want, collectSubmittedTagIDs(mapped))
		}
	}
}
