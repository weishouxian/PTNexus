package tagging

import (
	"testing"
)

const testMediaInfoChineseTracks = `General
Complete name : test.mkv
Format : Matroska

Video
ID : 1
Format : AVC
Width : 1 920 pixels
Height : 1 080 pixels
Frame rate : 23.976 FPS

Audio #1
ID : 2
Format : AC-3
Language : English

Audio #2
ID : 3
Format : DTS
Title : 国语
Language : zh

Text #1
ID : 4
Language : 中文
Title : 简体中文

Text #2
ID : 5
Language : zh-CN
`

const testMediaInfoNoChinese = `General
Complete name : test.mkv

Video
Format : HEVC
Frame rate : 23.976 FPS

Audio
ID : 2
Format : E-AC-3
Language : English

Text
ID : 3
Language : English
`

func TestExtractRawTagsFromMediaTextChineseAudioAndSubtitle(t *testing.T) {
	tags := extractRawTagsFromMediaText(testMediaInfoChineseTracks, false)

	if !containsString(tags, "国语") {
		t.Fatalf("应识别出国语音轨，实际标签：%v", tags)
	}
	if !containsString(tags, "中字") {
		t.Fatalf("应识别出中文字幕，实际标签：%v", tags)
	}
}

func TestExtractRawTagsFromMediaTextWithoutChinese(t *testing.T) {
	tags := extractRawTagsFromMediaText(testMediaInfoNoChinese, false)

	if containsString(tags, "国语") {
		t.Fatalf("英文音轨不应打国语标签，实际标签：%v", tags)
	}
	if containsString(tags, "中字") {
		t.Fatalf("英文字幕不应打中字标签，实际标签：%v", tags)
	}
}

func TestDetectLanguageByKeywordISOChinese(t *testing.T) {
	cases := map[string]string{
		"zh":      "国语",
		"zh-CN":   "国语",
		"zh_Hans": "国语",
		"zho":     "国语",
		"chi":     "国语",
		"chinese": "国语",
		"english": "英语",
	}
	for input, want := range cases {
		if got := detectLanguageByKeyword(input); got != want {
			t.Fatalf("detectLanguageByKeyword(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestIsChineseSubtitleLanguageValue(t *testing.T) {
	positive := []string{"chinese", "zh", "zh-CN", "zh-Hant", "zho", "chi", "简体", "繁體", "中文", "中字"}
	for _, value := range positive {
		if !isChineseSubtitleLanguageValue(value) {
			t.Fatalf("%q 应判定为中文字幕", value)
		}
	}
	negative := []string{"", "english", "japanese", "english / chinese?"}
	// english / chinese? 同时含英文与中文，按「含中文即中字」处理，这里只校验纯外语值。
	for _, value := range negative[:3] {
		if isChineseSubtitleLanguageValue(value) {
			t.Fatalf("%q 不应判定为中文字幕", value)
		}
	}
}

func TestExtractRawTagsFromBDInfoChinese(t *testing.T) {
	bdinfo := `DISC INFO:
Disc Title: TEST

AUDIO:
Codec            Language        Bitrate     Description
-----            --------        -------     -----------
DTS-HD Master    Chinese         1234 kbps   5.1 / 48 kHz

SUBTITLES:
Codec            Language        Description
-----            --------        -----------
PG               Chinese
`
	tags := extractRawTagsFromMediaText(bdinfo, true)

	if !containsString(tags, "国语") {
		t.Fatalf("BDInfo 中文音轨应打国语标签，实际标签：%v", tags)
	}
	if !containsString(tags, "中字") {
		t.Fatalf("BDInfo 中文字幕应打中字标签，实际标签：%v", tags)
	}
}

// TestExtractRawTagsFromBDInfoGluedChineseAudio 回归：源站 BDInfo 丢换行把中文音轨
// 粘在上一行末尾（Maharaja 2024 hdsky 实测），中文音轨仍必须被识别，且 reconcile
// 不能把副标题「DIY国语配音」带来的国语音轨标签误删。
func TestExtractRawTagsFromBDInfoGluedChineseAudio(t *testing.T) {
	bdinfo := `DISC INFO:
Disc Label:     Maharaja 2024 2160p FRA UHD Blu-ray HDR10 HEVC DTS-HD MA 7.1-Thor@HDSky

AUDIO:

Codec                           Language        Bitrate         Description
---------------                 -------------   -------------   -----------
DTS-HD Master Audio             French           5427 kbps      7.1 / 48 kHz /  5427 kbps / 24-bit (DTS Core: 5.1 / 48 kHz /  1509 kbps / 24-bit)
DTS-HD Master Audio             Tamil            5309 kbps      7.1 / 48 kHz /  5309 kbps / 24-bit (DTS Core: 5.1 / 48 kHz /  1509 kbps / 24-bit)DTS Audio                       Chinese           768 kbps      5.1 / 48 kHz /   768 kbps / 16-bit 中影国配

SUBTITLES:

Codec                           Language        Bitrate         Description
---------------                 -------------   -------------   -----------
Presentation Graphics           French           0.66 kbps      1920x1080 / 36 Captions
Presentation Graphics           French          31.99 kbps      1920x1080 / 1981 Captions
Presentation Graphics           English         33.54 kbps      1920x1080 / 2015 CaptionsPresentation Graphics           Chinese         29.64 kbps      1920x1080 / 2168 Captions 简体中文
`

	tags := extractRawTagsFromMediaText(bdinfo, true)
	if !containsString(tags, "国语") {
		t.Fatalf("粘连的 Chinese 音轨应识别并打国语标签，实际标签：%v", tags)
	}
	if !containsString(tags, "中字") {
		t.Fatalf("中文字幕应打中字标签，实际标签：%v", tags)
	}

	audioLangs := DetectAudioLanguagesFromMediaText(bdinfo, true)
	if !containsString(audioLangs, "国语") {
		t.Fatalf("DetectAudioLanguagesFromMediaText 应包含国语，实际：%v", audioLangs)
	}
	if !containsString(audioLangs, "法语") {
		t.Fatalf("DetectAudioLanguagesFromMediaText 应包含法语，实际：%v", audioLangs)
	}

	kept := ReconcileAudioLanguageTagsWithMediaText([]string{"国语", "法语", "中字"}, bdinfo, true)
	if !containsString(kept, "国语") {
		t.Fatalf("reconcile 不应误删国语标签，实际：%v", kept)
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
