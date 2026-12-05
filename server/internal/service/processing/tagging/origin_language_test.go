package tagging

import "testing"

// testMediaInfoChineseOriginNoLanguage 常见的华语片 MediaInfo：有音轨与字幕轨，但都没写语种。
const testMediaInfoChineseOriginNoLanguage = `General
Complete name : test.mkv
Format : Matroska

Video
ID : 1
Format : AVC
Width : 1 920 pixels

Audio #1
ID : 2
Format : AC-3
Channels : 2

Text #1
ID : 3
Format : UTF-8
Codec ID : S_TEXT/UTF8
`

// testMediaInfoChineseOriginAudioOnly 只有音轨、没有字幕段。
const testMediaInfoChineseOriginAudioOnly = `General
Complete name : test.mkv

Video
ID : 1
Format : HEVC

Audio #1
ID : 2
Format : AAC
Channels : 2
`

// testMediaInfoChineseOriginForeignTracks 音轨标英语、字幕标英语：明确说明了其他国家。
const testMediaInfoChineseOriginForeignTracks = `General
Complete name : test.mkv

Video
ID : 1
Format : HEVC

Audio #1
ID : 2
Format : E-AC-3
Language : en-US

Text #1
ID : 3
Format : UTF-8
Language : English
`

func TestDetectOriginLanguageTagsChineseOriginUnlabeled(t *testing.T) {
	tags := DetectOriginLanguageTags(testMediaInfoChineseOriginNoLanguage, false, "source.china")

	if !containsString(tags, "国语") {
		t.Fatalf("音频未标注语种的华语片应补国语，实际：%v", tags)
	}
	if !containsString(tags, "中字") {
		t.Fatalf("字幕未标注语种的华语片应补中字，实际：%v", tags)
	}
}

func TestDetectOriginLanguageTagsChineseOriginWithoutSubtitleSection(t *testing.T) {
	tags := DetectOriginLanguageTags(testMediaInfoChineseOriginAudioOnly, false, "source.china")

	if !containsString(tags, "国语") {
		t.Fatalf("华语片无字幕段时仍应补国语，实际：%v", tags)
	}
	// 华语片没有字幕轨也按「站点标签=有中字承诺」处理，补中字。
	if !containsString(tags, "中字") {
		t.Fatalf("华语片无字幕段也应补中字，实际：%v", tags)
	}
}

func TestDetectOriginLanguageTagsForeignLanguageMarked(t *testing.T) {
	tags := DetectOriginLanguageTags(testMediaInfoChineseOriginForeignTracks, false, "source.china")

	if len(tags) != 0 {
		t.Fatalf("已明确标注英语音轨/字幕时不补华语标签，实际：%v", tags)
	}
}

func TestDetectOriginLanguageTagsNonChineseOrigin(t *testing.T) {
	for _, source := range []string{"source.japan", "source.western", "", "source.korea"} {
		if tags := DetectOriginLanguageTags(testMediaInfoChineseOriginNoLanguage, false, source); len(tags) != 0 {
			t.Fatalf("产地=%q 非华语区不应补标签，实际：%v", source, tags)
		}
	}
}

func TestIsChineseOriginSource(t *testing.T) {
	positive := []string{"source.china", "source.hongkong", "source.taiwan", "source.hongkong_taiwan", "china", "SOURCE.CHINA"}
	for _, source := range positive {
		if !IsChineseOriginSource(source) {
			t.Fatalf("%q 应判定为华语区产地", source)
		}
	}
	negative := []string{"", "source.japan", "source.western", "source.korea"}
	for _, source := range negative {
		if IsChineseOriginSource(source) {
			t.Fatalf("%q 不应判定为华语区产地", source)
		}
	}
}

func TestApplyOriginLanguageTagsDedup(t *testing.T) {
	existing := []string{"tag.国语"}
	result := ApplyOriginLanguageTags(existing, testMediaInfoChineseOriginNoLanguage, false, "source.china")

	count := 0
	for _, tag := range result {
		if tag == "国语" || tag == "tag.国语" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("已有 tag.国语 时不应重复追加，实际：%v", result)
	}
	if !containsString(result, "中字") {
		t.Fatalf("应仍补中文字幕标签，实际：%v", result)
	}
}

func TestDetectLanguageFromValueISO(t *testing.T) {
	cases := map[string]string{
		"en":      "英语",
		"en-US":   "英语",
		"ja_JP":   "日语",
		"zh-Hans": "国语",
		"Chinese": "国语",
	}
	for input, want := range cases {
		if got := detectLanguageFromValue(input); got != want {
			t.Fatalf("detectLanguageFromValue(%q) = %q, want %q", input, got, want)
		}
	}
}
