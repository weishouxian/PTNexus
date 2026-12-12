package seriespack

import (
	"reflect"
	"testing"
)

func TestFromNameParsesSeasonEpisode(t *testing.T) {
	cases := []struct {
		name     string
		wantEp   []int
		wantSear int
		wantPack bool
	}{
		{name: "Show.S01E05.1080p.BluRay.x264-GROUP", wantEp: []int{5}, wantSear: 1},
		{name: "Show.S01E01-E12.1080p.WEB-DL.x264-GROUP", wantEp: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, wantSear: 1},
		{name: "Show.S02E01E02E03.2160p-GROUP", wantEp: []int{1, 2, 3}, wantSear: 2},
		{name: "某剧 第05集 1080p 简繁字幕", wantEp: []int{5}},
		{name: "某剧 第1-12集 1080p", wantEp: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		{name: "某剧.S01.全12集.1080p", wantSear: 1, wantPack: true},
		{name: "Show S01 COMPLETE 1080p BluRay", wantSear: 1, wantPack: true},
	}
	for _, c := range cases {
		key := FromName(c.name)
		if !reflect.DeepEqual(key.Episodes, c.wantEp) {
			t.Fatalf("%s 集号=%v，期望 %v（系列=%q 季=%d）", c.name, key.Episodes, c.wantEp, key.Series, key.Season)
		}
		if c.wantSear > 0 && key.Season != c.wantSear {
			t.Fatalf("%s 季号=%d，期望 %d", c.name, key.Season, c.wantSear)
		}
		if key.Pack != c.wantPack {
			t.Fatalf("%s Pack=%v，期望 %v", c.name, key.Pack, c.wantPack)
		}
		if key.Series == "" {
			t.Fatalf("%s 未解析出系列键", c.name)
		}
	}
}

func TestRelateEpisodeAndPack(t *testing.T) {
	// 同一部剧、同一季：分集被合集包含。
	episode := Key{Series: "show", Season: 1, Episodes: []int{5}}
	pack := Key{Series: "show", Season: 1, Episodes: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}
	if got := Relate(episode, pack); got != RelSubset {
		t.Fatalf("分集对合集应为 RelSubset，实际 %v", got)
	}
	if got := Relate(pack, episode); got != RelSuperset {
		t.Fatalf("合集对分集应为 RelSuperset，实际 %v", got)
	}

	// 只有季号没有集号的合集标记同样覆盖分集。
	packMarked := Key{Series: "show", Season: 1, Pack: true}
	if got := Relate(episode, packMarked); got != RelSubset {
		t.Fatalf("分集对整季包标记应为 RelSubset，实际 %v", got)
	}

	// 不同季互不影响。
	otherSeason := Key{Series: "show", Season: 2, Episodes: []int{5}}
	if got := Relate(episode, otherSeason); got != RelDisjoint {
		t.Fatalf("不同季应为 RelDisjoint，实际 %v", got)
	}

	// 不同剧不参与判定。
	otherShow := Key{Series: "another", Season: 1, Episodes: []int{1, 2, 3, 4, 5}}
	if got := Relate(episode, otherShow); got != RelDisjoint {
		t.Fatalf("不同剧应为 RelDisjoint，实际 %v", got)
	}

	// 部分重叠要单独识别，不能当成覆盖。
	if got := Relate(Key{Series: "show", Season: 1, Episodes: []int{5, 6}}, Key{Series: "show", Season: 1, Episodes: []int{6, 7}}); got != RelOverlap {
		t.Fatalf("部分重叠应为 RelOverlap，实际 %v", got)
	}

	// 同一粒度（同集号集合）才是真重复。
	same := Key{Series: "show", Season: 1, Episodes: []int{5}}
	if got := Relate(episode, same); got != RelEqual {
		t.Fatalf("同集号集合应为 RelEqual，实际 %v", got)
	}
}

func TestEncodeDecodeEpisodes(t *testing.T) {
	cases := []struct {
		episodes []int
		encoded  string
	}{
		{episodes: []int{1, 2, 3, 4, 5}, encoded: "1-5"},
		{episodes: []int{3}, encoded: "3"},
		{episodes: []int{1, 2, 5, 6, 7, 9}, encoded: "1-2,5-7,9"},
	}
	for _, c := range cases {
		encoded := EncodeEpisodes(c.episodes)
		if encoded != c.encoded {
			t.Fatalf("编码 %v=%q，期望 %q", c.episodes, encoded, c.encoded)
		}
		if decoded := DecodeEpisodes(encoded); !reflect.DeepEqual(decoded, c.episodes) {
			t.Fatalf("解码 %q=%v，期望 %v", encoded, decoded, c.episodes)
		}
	}
}

func TestCoversAll(t *testing.T) {
	pack := Key{Series: "show", Season: 1, Episodes: []int{1, 2, 3, 4}}
	if !pack.CoversAll(Key{Series: "show", Season: 1, Episodes: []int{2, 3}}) {
		t.Fatal("合集应覆盖其子集")
	}
	if pack.CoversAll(Key{Series: "show", Season: 1, Episodes: []int{2, 9}}) {
		t.Fatal("合集不应覆盖缺集的集合")
	}
	marked := Key{Series: "show", Season: 1, Pack: true}
	if !marked.CoversAll(Key{Series: "show", Season: 1, Episodes: []int{9}}) {
		t.Fatal("整季包标记应无条件覆盖")
	}
}
