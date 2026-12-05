package mapping

import "testing"

// unlabeledChineseMediaInfo 华语片常见的 MediaInfo：有音轨与字幕轨，但都没有语种标注。
const unlabeledChineseMediaInfo = `General
Complete name : test.mkv

Video
ID : 1
Format : AVC

Audio #1
ID : 2
Format : AC-3
Channels : 2

Text #1
ID : 3
Format : UTF-8
`

// englishMediaInfo 音轨与字幕都明确标注英语。
const englishMediaInfo = `General
Complete name : test.mkv

Video
ID : 1
Format : HEVC

Audio #1
ID : 2
Format : E-AC-3
Language : English

Text #1
ID : 3
Format : UTF-8
Language : English
`

func TestCollectAllTagsOriginLanguageFallback(t *testing.T) {
	uploadData := map[string]any{"mediainfo": unlabeledChineseMediaInfo}
	standardized := map[string]any{"source": "source.china"}

	tags := collectAllTags(uploadData, standardized)
	if !containsTagFold(tags, "tag.国语") {
		t.Fatalf("华语产地未标音轨语种时应补 tag.国语，实际：%v", tags)
	}
	if !containsTagFold(tags, "tag.中字") {
		t.Fatalf("华语产地未标字幕语种时应补 tag.中字，实际：%v", tags)
	}
}

func TestCollectAllTagsOriginLanguageSkippedForForeignTracks(t *testing.T) {
	uploadData := map[string]any{"mediainfo": englishMediaInfo}
	standardized := map[string]any{"source": "source.china"}

	tags := collectAllTags(uploadData, standardized)
	if containsTagFold(tags, "tag.国语") || containsTagFold(tags, "tag.中字") {
		t.Fatalf("已标注英语音轨/字幕时不应补华语标签，实际：%v", tags)
	}
}

func TestCollectAllTagsOriginLanguageSkippedForNonChineseSource(t *testing.T) {
	uploadData := map[string]any{"mediainfo": unlabeledChineseMediaInfo}
	for _, source := range []string{"source.japan", "source.western", ""} {
		tags := collectAllTags(uploadData, map[string]any{"source": source})
		if containsTagFold(tags, "tag.国语") || containsTagFold(tags, "tag.中字") {
			t.Fatalf("产地=%q 非华语区不应补标签，实际：%v", source, tags)
		}
	}
}
