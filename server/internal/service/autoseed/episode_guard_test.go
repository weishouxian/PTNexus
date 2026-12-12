package autoseed

import (
	"strings"
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// TestAutoSeedIsTVResource 校验电视剧类型口径：标准键、中文别名与短剧都要命中，电影/未知类型不命中。
func TestAutoSeedIsTVResource(t *testing.T) {
	cases := []struct {
		resourceType string
		want         bool
	}{
		{"category.tv_series", true},
		{"category.tv_shows", true},
		{"CATEGORY.TV_SERIES", true},
		{" 电视剧 ", true},
		{"剧集", true},
		{"短剧", true},
		{"category.movie", false},
		{"电影", false},
		{"", false},
		{"category.anime", false},
	}
	for _, tc := range cases {
		if got := autoSeedIsTVResource(tc.resourceType); got != tc.want {
			t.Fatalf("autoSeedIsTVResource(%q)=%v, want %v", tc.resourceType, got, tc.want)
		}
	}
}

// TestAutoSeedHasEpisodeTag 校验分集标签识别：标准键与裸标签都算命中，其余受限标签不命中。
func TestAutoSeedHasEpisodeTag(t *testing.T) {
	cases := []struct {
		tagsJSON string
		want     bool
	}{
		{"[\"tag.分集\"]", true},
		{"[\"分集\"]", true},
		{"[\"tag.禁转\",\"tag.分集\"]", true},
		{"[\"tag.禁转\"]", false},
		{"[\"tag.限转\"]", false},
		{"[]", false},
		{"", false},
		{"not-json", false},
	}
	for _, tc := range cases {
		if got := autoSeedHasEpisodeTag(tc.tagsJSON); got != tc.want {
			t.Fatalf("autoSeedHasEpisodeTag(%q)=%v, want %v", tc.tagsJSON, got, tc.want)
		}
	}
}

// TestAutoSeedEpisodeRejectReason 校验「电视剧 + 分集」拦截口径。
// 放行与否只看规则自身的 allow_episode 开关（不再读站点 sites_data.json，测试无需外部文件）。
func TestAutoSeedEpisodeRejectReason(t *testing.T) {
	cases := []struct {
		name     string
		rule     *repository.AutoSeedRule
		item     *repository.AutoSeedItem
		wantHit  bool
		contains string
	}{
		{
			name:     "电视剧分集且规则未开启允许分集",
			rule:     &repository.AutoSeedRule{AllowEpisode: false},
			item:     &repository.AutoSeedItem{ResourceType: "category.tv_series", TagsJSON: "[\"tag.分集\"]"},
			wantHit:  true,
			contains: "因剧集分集不允许加入下载器",
		},
		{
			name:    "电视剧分集且规则已开启允许分集",
			rule:    &repository.AutoSeedRule{AllowEpisode: true},
			item:    &repository.AutoSeedItem{ResourceType: "category.tv_series", TagsJSON: "[\"tag.分集\"]"},
			wantHit: false,
		},
		{
			name:     "规则为空按不允许处理",
			rule:     nil,
			item:     &repository.AutoSeedItem{ResourceType: "category.tv_series", TagsJSON: "[\"tag.分集\"]"},
			wantHit:  true,
			contains: "因剧集分集不允许加入下载器",
		},
		{
			name:    "规则已开启但资源不是分集",
			rule:    &repository.AutoSeedRule{AllowEpisode: true},
			item:    &repository.AutoSeedItem{ResourceType: "category.tv_series", TagsJSON: "[\"tag.国配\"]"},
			wantHit: false,
		},
		{
			name:    "电视剧整季合集",
			rule:    &repository.AutoSeedRule{},
			item:    &repository.AutoSeedItem{ResourceType: "category.tv_series", TagsJSON: "[\"tag.国配\"]"},
			wantHit: false,
		},
		{
			name:    "电影即便带分集标签也不拦",
			rule:    &repository.AutoSeedRule{},
			item:    &repository.AutoSeedItem{ResourceType: "category.movie", TagsJSON: "[\"tag.分集\"]"},
			wantHit: false,
		},
		{
			name:    "空记录",
			rule:    &repository.AutoSeedRule{},
			item:    nil,
			wantHit: false,
		},
	}
	for _, tc := range cases {
		reason := autoSeedEpisodeRejectReason(tc.rule, tc.item)
		if tc.wantHit {
			if !strings.Contains(reason, tc.contains) {
				t.Fatalf("%s: reason=%q, want contains %q", tc.name, reason, tc.contains)
			}
			continue
		}
		if reason != "" {
			t.Fatalf("%s: reason=%q, want empty", tc.name, reason)
		}
	}
}
