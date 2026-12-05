package mapping

import "testing"

// TestPlayletCategoryByTag 校验短剧的分类路由：
// 目标站有独立短剧分类时按「短剧」标签走短剧，没有短剧分类时一律按电视剧发。
func TestPlayletCategoryByTag(t *testing.T) {
	cases := []struct {
		name string
		site string
		typ  string
		tags []any
		want string
	}{
		// agsv：419=短剧、402=剧集，属「有独立短剧分类」的站点。
		{"站有短剧分类且带标签", "agsv", "category.tv_series", []any{"tag.短剧"}, "419"},
		{"站有短剧分类但不带标签", "agsv", "category.tv_series", nil, "402"},
		{"存量短剧类型自动补标签走短剧", "agsv", "category.playlet", nil, "419"},
		{"存量短剧类型带标签走短剧", "agsv", "category.playlet", []any{"短剧"}, "419"},
		// tangpt：412=微短剧，键名与常见写法不同，同样要命中。
		{"微短剧分类键", "tangpt", "category.tv_series", []any{"tag.短剧"}, "412"},
		{"微短剧站不带标签归剧集", "tangpt", "category.tv_series", nil, "402"},
		// chdbits：playlet 与剧集同为 402，等价分类不算独立短剧分类。
		{"短剧与剧集同码的站点", "chdbits", "category.tv_series", []any{"tag.短剧"}, "402"},
		// 1ptba：只有剧集分类，带短剧标签也只能发剧集。
		{"站无短剧分类", "1ptba", "category.tv_series", []any{"tag.短剧"}, "402"},
	}
	for _, tc := range cases {
		uploadData := map[string]any{
			"standardized_params": map[string]any{"type": tc.typ, "tags": tc.tags},
		}
		if got := ResolveBasicPublishMappings(tc.site, uploadData)["type"]; got != tc.want {
			t.Errorf("%s：分类=%q，期望 %q", tc.name, got, tc.want)
		}
	}
}

// TestSitePlayletCategoryKey 校验站点短剧分类键的识别口径。
func TestSitePlayletCategoryKey(t *testing.T) {
	cases := []struct {
		name    string
		mapping map[string]string
		want    string
	}{
		{"独立短剧分类", map[string]string{"category.tv_series": "402", "category.playlet": "419"}, "category.playlet"},
		{"微短剧分类", map[string]string{"category.tv_series": "402", "category.micro_drama": "412"}, "category.micro_drama"},
		{"短剧与剧集同码", map[string]string{"category.tv_series": "402", "category.playlet": "402"}, ""},
		{"无短剧分类", map[string]string{"category.tv_series": "402"}, ""},
		{"空映射", nil, ""},
	}
	for _, tc := range cases {
		if got := sitePlayletCategoryKey(tc.mapping); got != tc.want {
			t.Errorf("%s：键=%q，期望 %q", tc.name, got, tc.want)
		}
	}
}

// TestCollectUploadTagsAddsPlaylet 校验发种侧兜底补 tag.短剧：
// 存量种子标签里没有短剧、但类型是短剧或单集不足 5 分钟时，发种也要带上短剧标签。
func TestCollectUploadTagsAddsPlaylet(t *testing.T) {
	shortDramaByType := map[string]any{
		"standardized_params": map[string]any{
			"type": "category.playlet",
			"tags": []any{"tag.国语"},
		},
	}
	if !containsTag(CollectUploadTags(shortDramaByType), "tag.短剧") {
		t.Errorf("类型为短剧时应补 tag.短剧，实际 %v", CollectUploadTags(shortDramaByType))
	}

	shortEpisode := map[string]any{
		"standardized_params": map[string]any{
			"type": "category.tv_series",
			"tags": []any{"tag.国语"},
		},
		"mediainfo": "General\nDuration : 3 min 12 s\n",
	}
	if !containsTag(CollectUploadTags(shortEpisode), "tag.短剧") {
		t.Errorf("单集 3 分的电视剧应补 tag.短剧，实际 %v", CollectUploadTags(shortEpisode))
	}

	normalEpisode := map[string]any{
		"standardized_params": map[string]any{
			"type": "category.tv_series",
			"tags": []any{"tag.国语"},
		},
		"mediainfo": "General\nDuration : 45 min 0 s\n",
	}
	if containsTag(CollectUploadTags(normalEpisode), "tag.短剧") {
		t.Errorf("单集 45 分钟的剧集不应补 tag.短剧，实际 %v", CollectUploadTags(normalEpisode))
	}
}

// containsTag 判断标签列表是否含指定标签（忽略大小写）。
func containsTag(tags []string, target string) bool {
	for _, tag := range tags {
		if tag == target {
			return true
		}
	}
	return false
}
