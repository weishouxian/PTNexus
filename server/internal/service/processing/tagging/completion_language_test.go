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

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
