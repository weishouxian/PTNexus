package extract

import "testing"

// TestNormalizeBDInfoGluedRows 回归：源站 BDInfo 丢失换行时，被粘到上一行末尾的
// 音轨/字幕行要拆回独立行，否则整行中文音轨会被漏解析。
func TestNormalizeBDInfoGluedRows(t *testing.T) {
	raw := "AUDIO:\n" +
		"DTS-HD Master Audio             French           5427 kbps      7.1\n" +
		"DTS-HD Master Audio             Tamil            5309 kbps      7.1 / 48 kHz / 24-bit (DTS Core: 5.1 / 48 kHz / 1509 kbps)DTS Audio                       Chinese           768 kbps      5.1 / 48 kHz / 16-bit 中影国配\n" +
		"\nSUBTITLES:\n" +
		"Presentation Graphics           English         33.54 kbps      1920x1080 / 2015 CaptionsPresentation Graphics           Chinese         29.64 kbps      1920x1080 / 2168 Captions 简体中文\n"

	got := NormalizeBDInfoGluedRows(raw)
	wantLines := []string{
		"DTS-HD Master Audio             French           5427 kbps      7.1",
		"DTS-HD Master Audio             Tamil            5309 kbps      7.1 / 48 kHz / 24-bit (DTS Core: 5.1 / 48 kHz / 1509 kbps)",
		"DTS Audio                       Chinese           768 kbps      5.1 / 48 kHz / 16-bit 中影国配",
		"Presentation Graphics           English         33.54 kbps      1920x1080 / 2015 Captions",
		"Presentation Graphics           Chinese         29.64 kbps      1920x1080 / 2168 Captions 简体中文",
	}
	for _, line := range wantLines {
		if !containsLine(got, line) {
			t.Fatalf("拆行后缺少独立行 %q，实际：\n%s", line, got)
		}
	}
}

func containsLine(text, line string) bool {
	start := 0
	for start <= len(text) {
		end := start
		for end < len(text) && text[end] != '\n' {
			end++
		}
		if text[start:end] == line {
			return true
		}
		if end == len(text) {
			break
		}
		start = end + 1
	}
	return false
}

// TestParseBDInfoAudioTracksGluedChineseTrack 回归：粘连行拆开后，第三轨 DTS Audio Chinese 必须被解析出来。
func TestParseBDInfoAudioTracksGluedChineseTrack(t *testing.T) {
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
`

	tracks := parseAudioTracksFromMediainfo(bdinfo)
	if len(tracks) != 3 {
		t.Fatalf("音轨数 got=%d want=3", len(tracks))
	}
	if tracks[0].BitRateKbps != 5427 || tracks[0].Channels != 8 {
		t.Errorf("首轨解析异常 got=%+v", tracks[0])
	}
	if tracks[1].BitRateKbps != 5309 || tracks[1].Channels != 8 {
		t.Errorf("次轨解析异常 got=%+v", tracks[1])
	}
	chinese := tracks[2]
	if chinese.CodecKey == "" {
		t.Errorf("第三轨 CodecKey 不应为空：%+v", chinese)
	}
	if chinese.BitRateKbps != 768 || chinese.Channels != 6 {
		t.Errorf("第三轨（DTS Audio Chinese）解析异常 got=%+v", chinese)
	}
	if chinese.Format != "DTS Audio" {
		t.Errorf("第三轨 Format got=%q want=DTS Audio", chinese.Format)
	}
}
