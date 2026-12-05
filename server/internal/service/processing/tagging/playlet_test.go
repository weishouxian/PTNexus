package tagging

import "testing"

const (
	// playletMediaInfoShort 单集 3 分 12 秒的媒体文本（短剧典型时长）。
	playletMediaInfoShort = `General
Complete name : short.mkv
Duration : 3 min 12 s
Overall bit rate : 1 800 kb/s
`
	// playletMediaInfoLong 单集 45 分钟的媒体文本（常规剧集）。
	playletMediaInfoLong = `General
Complete name : normal.mkv
Duration : 45 min 0 s
Overall bit rate : 8 000 kb/s
`
	// playletMediaInfoClock 使用 HH:MM:SS 写法的媒体文本。
	playletMediaInfoClock = `General
Duration : 00:04:59.500
`
)

// TestNormalizePlayletCategoryValue 校验短剧类型一律归到电视剧。
func TestNormalizePlayletCategoryValue(t *testing.T) {
	cases := map[string]string{
		"category.playlet":     "category.tv_series",
		"category.micro_drama": "category.tv_series",
		"短剧":                   "category.tv_series",
		"category.tv_series":   "category.tv_series",
		"category.movie":       "category.movie",
		"":                     "",
	}
	for input, want := range cases {
		if got := NormalizePlayletCategoryValue(input); got != want {
			t.Errorf("NormalizePlayletCategoryValue(%q) = %q, 期望 %q", input, got, want)
		}
	}
}

// TestHasPlayletTag 校验短剧标签识别的写法兼容性。
func TestHasPlayletTag(t *testing.T) {
	if !HasPlayletTag([]string{"tag.短剧"}) {
		t.Error("tag.短剧 应识别为短剧标签")
	}
	if !HasPlayletTag([]string{"短剧"}) {
		t.Error("裸标签「短剧」应识别为短剧标签")
	}
	if !HasPlayletTag([]string{"tag.微短剧"}) {
		t.Error("tag.微短剧 应识别为短剧标签")
	}
	if !HasPlayletTag([]string{"tag.ShortDrama"}) {
		t.Error("tag.ShortDrama 应识别为短剧标签")
	}
	if HasPlayletTag([]string{"tag.国语", "tag.中字"}) {
		t.Error("普通标签不应识别为短剧")
	}
	if HasPlayletTag(nil) {
		t.Error("空标签不应识别为短剧")
	}
}

// TestDetectPlayletRawTagByType 校验「类型是短剧」直接命中。
func TestDetectPlayletRawTagByType(t *testing.T) {
	for _, typeValue := range []string{"category.playlet", "category.micro_drama", "短剧", "Playlet（短剧）"} {
		matched, reason := DetectPlayletRawTag(typeValue, "", false)
		if !matched {
			t.Errorf("类型 %q 应判定为短剧，reason=%q", typeValue, reason)
		}
	}
}

// TestDetectPlayletRawTagByEpisodeDuration 校验「电视剧单集不足 5 分钟」自动判定。
func TestDetectPlayletRawTagByEpisodeDuration(t *testing.T) {
	matched, reason := DetectPlayletRawTag("category.tv_series", playletMediaInfoShort, false)
	if !matched {
		t.Fatalf("单集 3 分 12 秒的电视剧应判定为短剧，reason=%q", reason)
	}
	if matched, _ := DetectPlayletRawTag("category.tv_series", playletMediaInfoClock, false); !matched {
		t.Error("单集 4 分 59 秒（HH:MM:SS 写法）应判定为短剧")
	}
	if matched, _ := DetectPlayletRawTag("category.tv_series", playletMediaInfoLong, false); matched {
		t.Error("单集 45 分钟不应判定为短剧")
	}
	// 电影即使很短也不按短剧处理。
	if matched, _ := DetectPlayletRawTag("category.movie", playletMediaInfoShort, false); matched {
		t.Error("电影不应判定为短剧")
	}
	// 没有媒体文本时无从判断，不能凭空打标。
	if matched, _ := DetectPlayletRawTag("category.tv_series", "", false); matched {
		t.Error("无媒体文本时不应判定为短剧")
	}
}

// TestExtractMediaDurationSeconds 校验时长解析的常见写法。
func TestExtractMediaDurationSeconds(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		isBDIn  bool
		wantSec float64
	}{
		{"分秒单位", playletMediaInfoShort, false, 192},
		{"时针写法", playletMediaInfoClock, false, 299},
		{"小时加分钟", "General\nDuration : 1 h 23 min\n", false, 4980},
		{"BDInfo Length", "DISC INFO:\nLength: 0:03:12.345\n", true, 192},
		{"无时长字段", "General\nFormat : Matroska\n", false, 0},
	}
	for _, tc := range cases {
		if got := ExtractMediaDurationSeconds(tc.text, tc.isBDIn); got != tc.wantSec {
			t.Errorf("%s：时长=%.2f，期望 %.2f", tc.name, got, tc.wantSec)
		}
	}
}

// TestApplyPlayletTag 校验补标签与去重。
func TestApplyPlayletTag(t *testing.T) {
	tags := ApplyPlayletTag([]string{"tag.国语"}, "category.tv_series", playletMediaInfoShort, false)
	if !HasPlayletTag(tags) {
		t.Fatalf("应补出短剧标签，实际 %v", tags)
	}
	if len(tags) != 2 {
		t.Fatalf("标签数量=%d，期望 2：%v", len(tags), tags)
	}

	exists := []string{"tag.短剧"}
	got := ApplyPlayletTag(exists, "category.playlet", "", false)
	if len(got) != 1 {
		t.Fatalf("已有短剧标签时不应重复追加：%v", got)
	}

	if got := ApplyPlayletTag([]string{"tag.国语"}, "category.movie", playletMediaInfoLong, false); HasPlayletTag(got) {
		t.Fatalf("常规电影不应补短剧标签：%v", got)
	}
}
