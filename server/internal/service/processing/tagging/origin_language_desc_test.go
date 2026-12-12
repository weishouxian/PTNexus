package tagging

import "testing"

// novaHDMediaInfoNoLanguage 是 NovaHD 源站 MediaInfo 的真实形态（种子 230072 / 庶女 S01E22）：
// 两条 AAC 音轨都不带 Language 字段，文件没有字幕轨。
const novaHDMediaInfoNoLanguage = `General
Complete name : 第22集.1440p.hevc.13mb.60fps.hdrvivid.aac320k.mp4
Format : MPEG-4
Overall bit rate : 14.7 Mb/s
Frame rate : 60.000 FPS

Video
ID : 1
Format : HEVC
Bit depth : 10 bits
HDR format : HDR Vivid, Version 1

Audio #1
ID : 2
Format : AAC LC
Bit rate : 125 kb/s
Channel(s) : 2 channels

Audio #2
ID : 3
Format : AAC LC
Bit rate : 317 kb/s
Channel(s) : 2 channels
Title : 第22集_327059_aac320k
Default : Yes
`

// TestDetectOriginLanguageTagsNovaHDNoLanguage 验证「华语片 + 音轨无语言标记 + 无字幕轨」的组合会补国语与中字。
// 该组合此前因产地推断失败（正文用 `[b]产地[/b]中国大陆` 写法）被整条跳过。
func TestDetectOriginLanguageTagsNovaHDNoLanguage(t *testing.T) {
	tags := DetectOriginLanguageTags(novaHDMediaInfoNoLanguage, false, "source.china")

	if !containsString(tags, "国语") {
		t.Fatalf("音轨无语种线索时应按产地补国语，实际：%v", tags)
	}
	if !containsString(tags, "中字") {
		t.Fatalf("无字幕轨时应按产地补中字，实际：%v", tags)
	}
}

// TestExtractRawTagsFromDescriptionLanguage 验证正文「语言」行的语种提取（标记式/标准行式/多语并列）。
func TestExtractRawTagsFromDescriptionLanguage(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		want     string
		notWants string
	}{
		{"NovaHD 标记式", "◎首 播 2026(中国大陆) [b]片名[/b]庶女 [b]产地[/b]中国大陆 [b]语言[/b]汉语普通话 [b]集数[/b]24", "国语", ""},
		{"标准行式", "◎片　　名　东游令\n◎语　　言　汉语普通话", "国语", ""},
		{"多语并列仍取国语", "◎语　言　英语 / 汉语普通话", "国语", ""},
		{"粤语与国语并存", "[b]语言[/b]粤语 / 汉语普通话", "粤语", ""},
		{"无语言行不产出", "◎片　　名　庶女\n◎类　　别　爱情", "", "国语"},
		{"正文提词不误判", "这部片讲述了语言不通的两个人如何相处", "", "国语"},
	}
	for _, c := range cases {
		tags := ExtractRawTagsFromDescriptionLanguage(c.body)
		if c.want != "" && !containsString(tags, c.want) {
			t.Fatalf("%s: 应含 %s，实际 %v", c.name, c.want, tags)
		}
		if c.notWants != "" && containsString(tags, c.notWants) {
			t.Fatalf("%s: 不应含 %s，实际 %v", c.name, c.notWants, tags)
		}
	}
}
