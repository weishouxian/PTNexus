package title

import (
	"regexp"
	"strings"
	"testing"
)

// titleComponentValue 从组件数组里取指定 key 的值，缺失返回空串。
func titleComponentValue(components []map[string]any, key string) string {
	for _, item := range components {
		if toStringAny(item["key"], "") == key {
			return toStringAny(item["value"], "")
		}
	}
	return ""
}

// TestBuildSimpleTitleComponentsDotSeparatedWithCJKPrefix 覆盖「中文片名.英文片名.技术参数」形态：
// 解析前应先剥掉中文前缀、把点分隔归一成空格，否则 `WEB-DL.H265.AAC-ADWeb` 会被整段当成制作组，
// 媒介/视频编码/音频编码全部为空（2026-11-22 实测问题）。
func TestBuildSimpleTitleComponentsDotSeparatedWithCJKPrefix(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		expect  map[string]string
		require []string
	}{
		{
			name:  "都市古仙医 S01E231",
			input: "都市古仙医.The.Immortal.Doctor.S01E231.2024.2160p.WEB-DL.H265.AAC-ADWeb",
			expect: map[string]string{
				"主标题": "The Immortal Doctor",
				"季集":  "S01E231",
				"年份":  "2024",
				"分辨率": "2160p",
				"媒介":  "WEB-DL",
				"视频编码": "H.265",
				"音频编码": "AAC",
				"制作组": "ADWeb",
				"无法识别": "",
			},
			require: []string{"主标题", "季集", "年份", "分辨率", "媒介", "视频编码", "音频编码", "制作组", "无法识别"},
		},
		{
			name:  "纯中文剧名 + 点分隔技术参数（不得剥空）",
			input: "三体.2023.S01.2160p.WEB-DL.H265.DDP5.1-ADWeb",
			expect: map[string]string{
				"主标题": "三体",
				"季集":  "S01",
				"年份":  "2023",
				"分辨率": "2160p",
				"媒介":  "WEB-DL",
				"视频编码": "H.265",
				"音频编码": "DDP 5.1",
				"制作组": "ADWeb",
			},
			require: []string{"主标题", "季集", "年份", "分辨率", "媒介", "视频编码", "音频编码", "制作组"},
		},
		{
			name:  "中文片名含数字 + 英文片名",
			input: "流浪地球2.The.Wandering.Earth.II.2023.2160p.WEB-DL.H265.AAC-ADWeb",
			expect: map[string]string{
				"主标题": "The Wandering Earth II",
				"年份":  "2023",
				"媒介":  "WEB-DL",
				"视频编码": "H.265",
				"音频编码": "AAC",
				"制作组": "ADWeb",
			},
			require: []string{"主标题", "年份", "媒介", "视频编码", "音频编码", "制作组"},
		},
		{
			name:  "空格分隔纯中文剧名",
			input: "三体 S01 2023 2160p WEB-DL H265-ADWeb",
			expect: map[string]string{
				"主标题": "三体",
				"季集":  "S01",
				"媒介":  "WEB-DL",
				"视频编码": "H.265",
				"制作组": "ADWeb",
			},
			require: []string{"主标题", "季集", "媒介", "视频编码", "制作组"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			components := BuildSimpleTitleComponents(tc.input, "")
			for _, key := range tc.require {
				want, ok := tc.expect[key]
				if !ok {
					continue
				}
				if got := titleComponentValue(components, key); got != want {
					t.Errorf("%s: got %q, want %q", key, got, want)
				}
			}
		})
	}
}

// TestStripLeadingCJKTitle 覆盖中文前缀剥离的边界：技术词开头不剥、无中文不剥。
func TestStripLeadingCJKTitle(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"都市古仙医 The Immortal Doctor", "The Immortal Doctor"},
		{"名侦探柯南 Detective Conan", "Detective Conan"},
		{"长安十二时辰 The Longest Day In Chang'an", "The Longest Day In Chang'an"},
		// 剩余部分以季集/年份/技术标签开头时不剥离
		{"三体 S01 2023 2160p", "三体 S01 2023 2160p"},
		{"三体 2023 2160p WEB-DL", "三体 2023 2160p WEB-DL"},
		{"三体 2160p WEB-DL", "三体 2160p WEB-DL"},
		{"三体 WEB-DL H265", "三体 WEB-DL H265"},
		{"三体 E05 2023", "三体 E05 2023"},
		// 无中文前缀，原样返回
		{"Some Movie 2020", "Some Movie 2020"},
		{"", ""},
		{"三体", "三体"},
	}
	for _, tc := range cases {
		if got := stripLeadingCJKTitle(tc.input); got != tc.want {
			t.Errorf("stripLeadingCJKTitle(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// TestNormalizeTitleForParsingKeepsCodecAndChannelDots 确认点归一不会破坏 H.265 与 5.1。
func TestNormalizeTitleForParsingKeepsCodecAndChannelDots(t *testing.T) {
	cases := []struct{ input, want string }{
		{"Movie.2020.1080p.WEB-DL.H.265.DDP5.1-GROUP", "Movie 2020 1080p WEB-DL H.265 DDP5.1-GROUP"},
		{"Mr. Robot S01E01 2015 1080p", "Mr Robot S01E01 2015 1080p"},
	}
	for _, tc := range cases {
		if got := normalizeTitleForParsing(tc.input); got != tc.want {
			t.Errorf("normalizeTitleForParsing(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// TestBuildSimpleTitleComponentsHFRNotGluedToMedium 确认高帧率/HQ 不会被拼进媒介。
// 背景：`…2160p.YK.WEB-DL.DV.H.265.10bit.HFR.DDP.5.1-LongWeb` 曾被解析成「WEB-DL HFR」，
// 但 HFR 是画质属性（由「高帧率」标签承载），不是媒介来源；同一标题里的 YK（优酷）也必须归入片源平台。
func TestBuildSimpleTitleComponentsHFRNotGluedToMedium(t *testing.T) {
	components := BuildSimpleTitleComponents("八仙！.All.Wishes.Come.True!.2026.2160p.YK.WEB-DL.DV.H.265.10bit.HFR.DDP.5.1-LongWeb", "")

	if got := titleComponentValue(components, "媒介"); got != "WEB-DL" {
		t.Errorf("媒介 got %q, want %q", got, "WEB-DL")
	}
	if got := titleComponentValue(components, "片源平台"); got != "YK" {
		t.Errorf("片源平台 got %q, want %q", got, "YK")
	}
	if got := titleComponentValue(components, "帧率"); got != "HFR" {
		t.Errorf("帧率 got %q, want %q（HFR 应归帧率而不是无法识别）", got, "HFR")
	}
	if got := titleComponentValue(components, "无法识别"); got != "" {
		t.Errorf("无法识别 got %q, want 空（HFR/YK 都应被识别）", got)
	}
}

// TestBuildSimpleTitleComponentsYouTubePlatform 确认 YouTube 归入片源平台而不是「无法识别」。
func TestBuildSimpleTitleComponentsYouTubePlatform(t *testing.T) {
	components := BuildSimpleTitleComponents("Jiu Ying Ji 2018 1080p YouTube WEB-DL x264 AAC2.0-ZmWeb", "")
	if got := titleComponentValue(components, "片源平台"); got != "YouTube" {
		t.Errorf("片源平台 got %q, want %q", got, "YouTube")
	}
	if got := titleComponentValue(components, "媒介"); got != "WEB-DL" {
		t.Errorf("媒介 got %q, want %q", got, "WEB-DL")
	}
	if got := titleComponentValue(components, "无法识别"); got != "" {
		t.Errorf("无法识别 got %q, want 空", got)
	}
}

// TestBuildSimpleTitleComponentsMgtvPlatform 确认 Mgtv（芒果TV）归入片源平台而不是「无法识别」。
func TestBuildSimpleTitleComponentsMgtvPlatform(t *testing.T) {
	components := BuildSimpleTitleComponents("All Suspects 2024 1080p Mgtv WEB-DL HEVC AAC-ZmWeb", "")
	if got := titleComponentValue(components, "片源平台"); got != "Mgtv" {
		t.Errorf("片源平台 got %q, want %q", got, "Mgtv")
	}
	if got := titleComponentValue(components, "媒介"); got != "WEB-DL" {
		t.Errorf("媒介 got %q, want %q", got, "WEB-DL")
	}
	if got := titleComponentValue(components, "视频编码"); got != "H.265" {
		t.Errorf("视频编码 got %q, want %q", got, "H.265")
	}
	if got := titleComponentValue(components, "无法识别"); got != "" {
		t.Errorf("无法识别 got %q, want 空", got)
	}
}

// TestBuildSimpleTitleComponentsPluralBitDepthNormalized 确认 10bits 这类复色深写法
// 被识别为「色深」并统一成 10bit，不再残留进「无法识别」或被重建标题丢掉。
func TestBuildSimpleTitleComponentsPluralBitDepthNormalized(t *testing.T) {
	cases := []string{
		"Out of Order 2024 1080p WEB-DL 10bits HEVC AAC5.1-ZmWeb",
		"Out of Order 2024 1080p WEB-DL 10 bits HEVC AAC5.1-ZmWeb",
		"Out of Order 2024 1080p WEB-DL 10BITS HEVC AAC5.1-ZmWeb",
	}
	for _, input := range cases {
		components := BuildSimpleTitleComponents(input, "")
		if got := titleComponentValue(components, "色深"); got != "10bit" {
			t.Errorf("%q: 色深 got %q, want %q", input, got, "10bit")
		}
		if got := titleComponentValue(components, "无法识别"); got != "" {
			t.Errorf("%q: 无法识别 got %q, want 空", input, got)
		}
		preview := BuildPreviewTitleFromTitleComponents(MapTitleComponentsToAny(components), input)
		if !strings.Contains(preview, " 10bit ") {
			t.Errorf("%q: 预览标题 %q 缺少 10bit", input, preview)
		}
	}
}

// TestBuildSimpleTitleComponentsKeepsRealCompoundMedium 确认真正的复合媒介不受影响。
func TestBuildSimpleTitleComponentsKeepsRealCompoundMedium(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"Some Movie 2021 1080p BluRay Remux AVC DTS-HD MA 5.1-GROUP", "BluRay Remux"},
		{"Some Movie 2021 1080p UHD MiniBD HEVC-GROUP", "UHD MiniBD"},
	}
	for _, tc := range cases {
		if got := titleComponentValue(BuildSimpleTitleComponents(tc.input, ""), "媒介"); got != tc.want {
			t.Errorf("%q: 媒介 got %q, want %q", tc.input, got, tc.want)
		}
	}
}

// TestBuildSimpleTitleComponentsPlatformTokenInsideTitle 确认剧名里的单词撞上片源平台 token 时
// 不会被当成切分点：`IT Welcome to Derry ...` 曾被 `IT`（iT=iTunes）截断，导致
// 主标题变成整条标题、`Welcome to Derry` 排序后落入「无法识别」。
func TestBuildSimpleTitleComponentsPlatformTokenInsideTitle(t *testing.T) {
	t.Run("IT Welcome to Derry 无年份", func(t *testing.T) {
		input := "IT Welcome to Derry S01 2160p UHD BluRay DV x265 10bit TrueHD 7.1 Atmos-HDS"
		components := BuildSimpleTitleComponents(input, "")
		expect := map[string]string{
			"主标题":  "IT Welcome to Derry",
			"季集":   "S01",
			"片源平台": "",
			"媒介":   "UHD BluRay",
			"HDR格式": "DoVi",
			"视频编码": "x265",
			"色深":   "10bit",
			"音频编码": "TrueHD 7.1 Atmos",
			"制作组":  "HDS",
			"无法识别": "",
		}
		for key, want := range expect {
			if got := titleComponentValue(components, key); got != want {
				t.Errorf("%s: got %q, want %q", key, got, want)
			}
		}
	})

	t.Run("It 剧名 + 季集无年份", func(t *testing.T) {
		components := BuildSimpleTitleComponents("It S01E01 2160p WEB-DL DDP5.1 H.265-GROUP", "")
		if got := titleComponentValue(components, "主标题"); got != "It" {
			t.Errorf("主标题 got %q, want %q", got, "It")
		}
		if got := titleComponentValue(components, "片源平台"); got != "" {
			t.Errorf("片源平台 got %q, want 空", got)
		}
		if got := titleComponentValue(components, "无法识别"); got != "" {
			t.Errorf("无法识别 got %q, want 空", got)
		}
	})

	t.Run("年份后平台位于分辨率之前仍识别", func(t *testing.T) {
		components := BuildSimpleTitleComponents("Some Show 2023 AMZN 1080p WEB-DL H.265-GROUP", "")
		if got := titleComponentValue(components, "主标题"); got != "Some Show" {
			t.Errorf("主标题 got %q, want %q", got, "Some Show")
		}
		if got := titleComponentValue(components, "片源平台"); got != "AMZN" {
			t.Errorf("片源平台 got %q, want %q", got, "AMZN")
		}
	})

	t.Run("无年份但平台位于分辨率之后仍识别", func(t *testing.T) {
		components := BuildSimpleTitleComponents("Some Show S01 1080p AMZN WEB-DL H.265-GROUP", "")
		if got := titleComponentValue(components, "主标题"); got != "Some Show" {
			t.Errorf("主标题 got %q, want %q", got, "Some Show")
		}
		if got := titleComponentValue(components, "片源平台"); got != "AMZN" {
			t.Errorf("片源平台 got %q, want %q", got, "AMZN")
		}
		if got := titleComponentValue(components, "无法识别"); got != "" {
			t.Errorf("无法识别 got %q, want 空", got)
		}
	})
}

// TestBuildSimpleTitleComponentsTokenBoundaryForTechSplit 确认切分点查找按独立 token 匹配：
// `House of Flying Daggers ... GER ...` 曾因 `片源平台=GER` 子串命中 `Daggers` 后缀，
// 把主标题截成 `House of Flying Dag`、`gers` 落入「无法识别」。
func TestBuildSimpleTitleComponentsTokenBoundaryForTechSplit(t *testing.T) {
	input := "House of Flying Daggers 2004 1080p Open Matte GER Blu-ray AVC TrueHD 7 1 Atmos-DIY@HDSky"
	components := BuildSimpleTitleComponents(input, "")
	expect := map[string]string{
		"主标题":  "House of Flying Daggers",
		"年份":   "2004",
		"片源平台": "Open Matte GER",
		"分辨率":  "1080p",
		"媒介":   "Blu-ray",
		"视频编码": "AVC",
		"音频编码": "TrueHD 7.1 Atmos",
		"制作组":  "DIY@HDSky",
		"无法识别": "",
	}
	for key, want := range expect {
		if got := titleComponentValue(components, key); got != want {
			t.Errorf("%s: got %q, want %q", key, got, want)
		}
	}
	if got := titleComponentValue(components, "年份"); !regexp.MustCompile(`^\d{4}$`).MatchString(got) {
		t.Errorf("年份必须纯数字: got %q", got)
	}
}

// TestBuildSimpleTitleComponentsOpenMatteBelongsToSourcePlatform 确认 Open Matte（含可选地区码）
// 归属「片源平台」而不是剪辑版本/发布版本。
func TestBuildSimpleTitleComponentsOpenMatteBelongsToSourcePlatform(t *testing.T) {
	cases := []struct {
		input    string
		want     string
		notField string
	}{
		{"Some Movie 2004 1080p Open Matte Blu-ray AVC TrueHD 5.1-GROUP", "Open Matte", "发布版本"},
		{"Some Movie 2004 1080p Open Matte GER Blu-ray AVC TrueHD 5.1-GROUP", "Open Matte GER", "发布版本"},
	}
	for _, tc := range cases {
		components := BuildSimpleTitleComponents(tc.input, "")
		if got := titleComponentValue(components, "片源平台"); got != tc.want {
			t.Errorf("%q: 片源平台 got %q, want %q", tc.input, got, tc.want)
		}
		if got := titleComponentValue(components, "年份"); got != "2004" {
			t.Errorf("%q: 年份 got %q, want %q", tc.input, got, "2004")
		}
		if got := titleComponentValue(components, tc.notField); got != "" {
			t.Errorf("%q: %s got %q, want 空", tc.input, tc.notField, got)
		}
		if got := titleComponentValue(components, "无法识别"); got != "" {
			t.Errorf("%q: 无法识别 got %q, want 空", tc.input, got)
		}
	}
}

// TestBuildSimpleTitleComponentsYearNumericCutToReleaseVersion 确认剪辑版本不再拼进年份：
// 年份只保留 4 位数字，剪辑版本归入「发布版本」并与 REPACK/PROPER 等合并且不重复。
func TestBuildSimpleTitleComponentsYearNumericCutToReleaseVersion(t *testing.T) {
	cases := []struct {
		input       string
		wantYear    string
		wantRelease string
	}{
		{"Some Movie 2020 Extended Cut 1080p BluRay x264-GROUP", "2020", "Extended Cut"},
		{"Some Movie 2020 DIRECTORS CUT REPACK 1080p BluRay x264-GROUP", "2020", "DIRECTORS CUT REPACK"},
		{"Some Movie 2020 DC PROPER 1080p BluRay x264-GROUP", "2020", "DC PROPER"},
		{"Some Movie 2020 IMAX Edition 1080p BluRay x264-GROUP", "2020", "IMAX Edition"},
	}
	for _, tc := range cases {
		components := BuildSimpleTitleComponents(tc.input, "")
		if got := titleComponentValue(components, "年份"); got != tc.wantYear {
			t.Errorf("%q: 年份 got %q, want %q", tc.input, got, tc.wantYear)
		}
		if tc.wantRelease != "" {
			if got := titleComponentValue(components, "发布版本"); got != tc.wantRelease {
				t.Errorf("%q: 发布版本 got %q, want %q", tc.input, got, tc.wantRelease)
			}
		}
		if got := titleComponentValue(components, "年份"); !regexp.MustCompile(`^\d{4}$`).MatchString(got) {
			t.Errorf("%q: 年份必须纯数字, got %q", tc.input, got)
		}
	}
}

// TestBuildSimpleTitleComponentsHDR10PlusNotUnrecognized 确认末尾带非单词字符的标签
// （典型：HDR10+ 的 `+`）在识别成「HDR格式」后能从 techZone 正常剔除，不再残留进「无法识别」。
// 原实现用 `\bHDR10\+\b` 移除，`+` 与紧随的空格之间没有单词边界，正则静默不匹配。
func TestBuildSimpleTitleComponentsHDR10PlusNotUnrecognized(t *testing.T) {
	cases := []struct {
		input   string
		team    string
		wantHDR string
		wantTag string
	}{
		{"Tyler Perry s Finding Joy 2025 2160p Amzn WEB-DL HEVC 10bit HDR10+ DDP 5.1-NHDWEB", "", "HDR10+", "NHDWEB"},
		{"Tyler Perry s Finding Joy 2025 2160p Amzn WEB-DL HEVC 10bit HDR10+ DDP 5.1-NHDWEB", "NHDWEB", "HDR10+", "NHDWEB"},
		{"Some Movie 2025 2160p WEB-DL HEVC 10bit HDR10+ DDP 5.1-GROUP", "", "HDR10+", "GROUP"},
		{"Some Movie 2025 2160p WEB-DL HEVC 10bit HDR10+ GROUP", "GROUP", "HDR10+", "GROUP"},
		{"Some Movie 2025 2160p BluRay x265 10bit DoVi HDR10+ DTS-HD MA 5.1-GROUP", "", "DoVi HDR10+", "GROUP"},
	}
	for _, tc := range cases {
		components := BuildSimpleTitleComponents(tc.input, tc.team)
		if got := titleComponentValue(components, "HDR格式"); got != tc.wantHDR {
			t.Errorf("%q(team=%q): HDR格式 got %q, want %q", tc.input, tc.team, got, tc.wantHDR)
		}
		if got := titleComponentValue(components, "制作组"); got != tc.wantTag {
			t.Errorf("%q(team=%q): 制作组 got %q, want %q", tc.input, tc.team, got, tc.wantTag)
		}
		if got := titleComponentValue(components, "无法识别"); got != "" {
			t.Errorf("%q(team=%q): 无法识别 got %q, want 空", tc.input, tc.team, got)
		}
	}
}
