package autoseed

import (
	"strings"
	"testing"
)

// 发布标题要按 MediaInfo 重新生成：HDR 格式与音频编码即使原标题没写，也要从媒体文本补上，
// 主标题里的中文换成 PTGen 原名，年份取「年代」行。
func TestRebuildTitleFromMediaAddsHDRAndAudio(t *testing.T) {
	mediainfo := `General
Complete name : /downloads/The.Wandering.Earth.2019.mkv
Format : Matroska
File size : 20.0 GiB
Duration : 2h 05min

Video
ID : 1
Format : HEVC
Format/Info : High Efficiency Video Coding
HDR format : SMPTE ST 2086, HDR10 compatible
Color primaries : BT.2020
Transfer characteristics : PQ
Width : 3 840 pixels
Height : 2 160 pixels

Audio
ID : 2
Format : DTS XLL
Commercial name : DTS-HD Master Audio
Channel(s) : 8 channels
Channel layout : L R C LFE Ls Rs Lb Rb
Sampling rate : 48.0 kHz
`
	body := `◎译　　名　流浪地球 / The Wandering Earth
◎片　　名　The Wandering Earth
◎年　　代　2019
◎产　　地　中国大陆`

	row := map[string]any{
		"title":     "流浪地球 2018 2160p UHD Blu-ray x265 AAC-ABC",
		"mediainfo": mediainfo,
		"body":      body,
	}
	newTitle, componentsJSON, changed, reason := rebuildTitleFromMedia(nil, row)
	if reason != "" {
		t.Fatalf("不应跳过标题重建，reason=%s", reason)
	}
	if !changed {
		t.Fatal("标题应发生变化（中文主标题换英文 + 补 HDR/音频 + 年份纠正）")
	}
	if strings.ContainsAny(newTitle, "流浪地球") {
		t.Fatalf("标题不应残留中文，实际 %q", newTitle)
	}
	if !strings.Contains(newTitle, "The Wandering Earth") {
		t.Fatalf("主标题应换成 PTGen 英文原名，实际 %q", newTitle)
	}
	if !strings.Contains(newTitle, "2019") {
		t.Fatalf("年份应以 PTGen「年代」行为准，实际 %q", newTitle)
	}
	if !strings.Contains(newTitle, "HDR10") {
		t.Fatalf("应从 MediaInfo 补上 HDR10，实际 %q", newTitle)
	}
	if !strings.Contains(newTitle, "DTS-HD MA") {
		t.Fatalf("应从 MediaInfo 补上音频编码，实际 %q", newTitle)
	}
	if strings.Contains(componentsJSON, "流浪地球") {
		t.Fatalf("title_components 不应残留中文主标题: %s", componentsJSON)
	}
}

// 标题重建的核心诉求：中文主标题要能换成 PTGen 原名（英文），否则发到站点上还是中文标题。
func TestResolveEnglishMainTitle(t *testing.T) {
	body := `◎译　　名　流浪地球 / The Wandering Earth
◎片　　名　The Wandering Earth
◎年　　代　2019
◎产　　地　中国大陆`

	row := map[string]any{
		"body":     body,
		"subtitle": "流浪地球 / The Wandering Earth",
	}
	if got := resolveEnglishMainTitle(row, body, "流浪地球"); got != "The Wandering Earth" {
		t.Fatalf("应取 ◎片名 的英文原名，实际 %q", got)
	}

	// 主标题已经是英文时不替换（返回空串表示「不需要换」）。
	if got := resolveEnglishMainTitle(row, body, "The Wandering Earth"); got != "" {
		t.Fatalf("英文主标题不应再替换，实际 %q", got)
	}

	// 没有 ◎片名 时回退到 ◎译名 里的纯英文别名。
	bodyNoOriginal := `◎译　　名　流浪地球 / The Wandering Earth
◎年　　代　2019`
	if got := resolveEnglishMainTitle(map[string]any{"body": bodyNoOriginal}, bodyNoOriginal, "流浪地球"); got != "The Wandering Earth" {
		t.Fatalf("应回退到译名里的英文别名，实际 %q", got)
	}

	// 全中文、没有任何英文候选时返回空串，调用方保留原标题。
	onlyChinese := `◎译　　名　流浪地球
◎年　　代　2019`
	if got := resolveEnglishMainTitle(map[string]any{"body": onlyChinese}, onlyChinese, "流浪地球"); got != "" {
		t.Fatalf("无英文候选时应返回空串，实际 %q", got)
	}
}

// 标题里中文段在英文技术区之前时，用英文名替换中文段，保留后面的技术参数。
func TestSanitizeAutoSeedTitle(t *testing.T) {
	cases := []struct {
		title   string
		english string
		want    string
		changed bool
	}{
		{"流浪地球 2019 2160p UHD Blu-ray HEVC DTS-HD MA 5.1-ABC", "The Wandering Earth",
			"The Wandering Earth 2019 2160p UHD Blu-ray HEVC DTS-HD MA 5.1-ABC", true},
		{"The Wandering Earth 2019 2160p", "The Wandering Earth", "The Wandering Earth 2019 2160p", false},
		// 纯中文标题：没有可保留的英文技术区，直接用英文名替换。
		{"流浪地球", "The Wandering Earth", "The Wandering Earth", true},
		// 没有英文名时不做无依据的删除。
		{"流浪地球 2019", "", "流浪地球 2019", false},
	}
	for _, item := range cases {
		got, changed := sanitizeAutoSeedTitle(item.title, item.english)
		if got != item.want || changed != item.changed {
			t.Fatalf("sanitize(%q, %q) = (%q, %v)，期望 (%q, %v)", item.title, item.english, got, changed, item.want, item.changed)
		}
	}
}

// 分辨率同义写法不能被当成「不同值」反复覆盖标题。
func TestCurrentResolutionKey(t *testing.T) {
	cases := map[string]string{
		"2160p":    "resolution.r2160p",
		"4K":       "resolution.r2160p",
		"4k/2160p": "resolution.r2160p",
		"1080p":    "resolution.r1080p",
		"720P":     "resolution.r720p",
		"":         "",
		"未知":       "",
	}
	for value, want := range cases {
		if got := currentResolutionKey(value); got != want {
			t.Fatalf("currentResolutionKey(%q) = %q，期望 %q", value, got, want)
		}
	}
}

// 视频编码同义（H.265 与 x265）时保留原标题写法，只有真的不同才覆盖。
func TestOverrideComponentByStandardKeyKeepsEquivalentCodec(t *testing.T) {
	components := []map[string]any{
		{"key": "主标题", "value": "Some Movie"},
		{"key": "视频编码", "value": "x265"},
		{"key": "分辨率", "value": "2160p"},
	}

	same := overrideComponentByStandardKey(components, "视频编码", "video.h265", autoSeedVideoCodecLabels)
	if got := componentValue(same, "视频编码"); got != "x265" {
		t.Fatalf("同义编码不应被改写，实际 %q", got)
	}

	diff := overrideComponentByStandardKey(components, "视频编码", "video.av1", autoSeedVideoCodecLabels)
	if got := componentValue(diff, "视频编码"); got != "AV1" {
		t.Fatalf("编码冲突时应以 mediainfo 为准，实际 %q", got)
	}

	sameRes := overrideComponentByStandardKey(components, "分辨率", "resolution.r2160p", autoSeedResolutionLabels)
	if got := componentValue(sameRes, "分辨率"); got != "2160p" {
		t.Fatalf("同义分辨率不应被改写，实际 %q", got)
	}
}
