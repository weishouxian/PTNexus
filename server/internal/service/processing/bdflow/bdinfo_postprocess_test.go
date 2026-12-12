package bdflow

import "testing"

// TestNormalizeBDInfoTextSplitsMergedSubtitleRows 覆盖 BDInfoDataSubstractor 的排版缺陷：
// 字幕轨没有 Description 时漏写换行，把下一条字幕拼到同一行。
func TestNormalizeBDInfoTextSplitsMergedSubtitleRows(t *testing.T) {
	// 真实样本（hdsky/644385 Above the Law 1988 UHD-DIY@HDSky），首条英文字幕无 Description。
	input := `SUBTITLES:

Codec                           Language        Bitrate         Description
-----                           --------        -------         -----------
Presentation Graphics           English         43.213 kbps         Presentation Graphics           Chinese         25.572 kbps 简体中文
Presentation Graphics           Chinese         26.172 kbps 繁体中文
Presentation Graphics           Chinese         44.433 kbps 简英双语
Presentation Graphics           Chinese         45.032 kbps 繁英双语
FILES:
`
	want := `SUBTITLES:
Codec                           Language        Bitrate         Description
-----                           --------        -------         -----------
Presentation Graphics           English         43.213 kbps
Presentation Graphics           Chinese         25.572 kbps 简体中文
Presentation Graphics           Chinese         26.172 kbps 繁体中文
Presentation Graphics           Chinese         44.433 kbps 简英双语
Presentation Graphics           Chinese         45.032 kbps 繁英双语
FILES:`

	if got := normalizeBDInfoText(input); got != want {
		t.Fatalf("字幕行未正确拆分\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// TestNormalizeBDInfoTextKeepsAudioRows 音轨行的码率后面跟的是声道描述，不能被当成拼接点拆开。
func TestNormalizeBDInfoTextKeepsAudioRows(t *testing.T) {
	input := `AUDIO:

Codec                           Language        Bitrate         Description
-----                           --------        -------         -----------
DTS-HD Master Audio             English         3933 kbps       5.1 / 48 kHz /  3933 kbps / 24-bit (DTS Core: 5.1 / 48 kHz /  1509 kbps / 24-bit)
Dolby Digital Audio             English         192 kbps        2.0 / 48 kHz /   192 kbps / DN -27dB
`
	got := normalizeBDInfoText(input)
	want := `AUDIO:
Codec                           Language        Bitrate         Description
-----                           --------        -------         -----------
DTS-HD Master Audio             English         3933 kbps       5.1 / 48 kHz /  3933 kbps / 24-bit (DTS Core: 5.1 / 48 kHz /  1509 kbps / 24-bit)
Dolby Digital Audio             English         192 kbps        2.0 / 48 kHz /   192 kbps / DN -27dB`

	if got != want {
		t.Fatalf("音轨行被误改\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// TestNormalizeBDInfoTextTrimsTrailingPadding 行尾补齐到固定列宽的空白要清掉，但不能连换行一起吃掉。
func TestNormalizeBDInfoTextTrimsTrailingPadding(t *testing.T) {
	input := "SUBTITLES:\n" +
		"Presentation Graphics           Chinese         23.248 kbps                     \n" +
		"Presentation Graphics           Chinese         27.220 kbps                    \n" +
		"FILES:\n"
	want := "SUBTITLES:\n" +
		"Presentation Graphics           Chinese         23.248 kbps\n" +
		"Presentation Graphics           Chinese         27.220 kbps\n" +
		"FILES:"

	if got := normalizeBDInfoText(input); got != want {
		t.Fatalf("行尾空白处理有误\n--- got ---\n%q\n--- want ---\n%q", got, want)
	}
}

// TestNormalizeBDInfoTextIdempotent 已经正常的文本再归一化不应有任何变化。
func TestNormalizeBDInfoTextIdempotent(t *testing.T) {
	text := `SUBTITLES:

Codec                           Language        Bitrate         Description
-----                           --------        -------         -----------
Presentation Graphics           Chinese         25.572 kbps 简体中文
Presentation Graphics           Chinese         26.172 kbps 繁体中文

FILES:
`
	once := normalizeBDInfoText(text)
	if twice := normalizeBDInfoText(once); twice != once {
		t.Fatalf("重复归一化结果不一致\n--- once ---\n%s\n--- twice ---\n%s", once, twice)
	}
}
