package workflow

import (
	"strings"
	"testing"
)

const multiTrackAudioBDInfo = `AUDIO:

Codec                           Language        Bitrate         Description
-----                           --------        -------         -----------
Dolby TrueHD/Atmos Audio        English         3179 kbps       7.1 / 48 kHz /  2731 kbps / 16-bit (AC3 Embedded: 5.1 / 48 kHz /   448 kbps / DN -30dB)
DTS-HD Master Audio             English         3417 kbps       5.1 / 48 kHz /  3417 kbps / 24-bit (DTS Core: 5.1 / 48 kHz /  1509 kbps / 24-bit)
DTS-HD Master Audio             Spanish         3727 kbps       5.1 / 48 kHz /  3727 kbps / 24-bit (DTS Core: 5.1 / 48 kHz /  1509 kbps / 24-bit)
`

// TestApplySiteAudioTrackPolicyReplacesTitle 验证龙PT 这类「码率最高」策略重选音轨后，
// 发布的标题会连同声道/Atmos 一起换成选中音轨的规格，并同步到发布数据里的各个标题入口。
func TestApplySiteAudioTrackPolicyReplacesTitle(t *testing.T) {
	const original = "I Want Your Sex 2026 2160p UHD Blu-ray DoVi HDR10 HEVC TrueHD 7.1 Atmos-DIY@HDSky"
	const want = "I Want Your Sex 2026 2160p UHD Blu-ray DoVi HDR10 HEVC DTS-HD MA 5.1-DIY@HDSky"

	uploadData := map[string]any{
		"title_components": []any{
			map[string]any{"key": "主标题", "value": "I Want Your Sex"},
			map[string]any{"key": "年份", "value": "2026"},
			map[string]any{"key": "分辨率", "value": "2160p"},
			map[string]any{"key": "媒介", "value": "UHD Blu-ray"},
			map[string]any{"key": "HDR格式", "value": "DoVi HDR10"},
			map[string]any{"key": "视频编码", "value": "HEVC"},
			map[string]any{"key": "音频编码", "value": "TrueHD 7.1 Atmos"},
			map[string]any{"key": "制作组", "value": "DIY@HDSky"},
		},
		"standardized_params": map[string]any{"audio_codec": "audio.truehd_atmos"},
		"raw_params_for_preview": map[string]any{
			"final_main_title": original,
			"audio_codec":      "audio.truehd_atmos",
		},
		"complete_publish_params": map[string]any{
			"final_main_title":    original,
			"standardized_params": map[string]any{"audio_codec": "audio.truehd_atmos"},
		},
		"final_publish_parameters": map[string]any{"主标题 (预览)": original},
	}
	targetInfo := map[string]any{"audio_track_policy": 2}
	var logs []string

	gotTitle, _ := applySiteAudioTrackPolicy(targetInfo, uploadData, "longpt", original, multiTrackAudioBDInfo, func(text string) {
		logs = append(logs, text)
	})
	if gotTitle != want {
		t.Fatalf("发布标题未同步选中音轨规格: got=%q want=%q", gotTitle, want)
	}

	standardized := uploadData["standardized_params"].(map[string]any)
	if standardized["audio_codec"] != "audio.dts_hd_ma" {
		t.Fatalf("standardized_params.audio_codec=%v, want audio.dts_hd_ma", standardized["audio_codec"])
	}
	if uploadData["title"] != want {
		t.Fatalf("uploadData.title=%v, want %q", uploadData["title"], want)
	}
	for _, raw := range []any{uploadData["raw_params_for_preview"], uploadData["complete_publish_params"]} {
		if got := raw.(map[string]any)["final_main_title"]; got != want {
			t.Fatalf("final_main_title=%v, want %q", got, want)
		}
	}
	if got := uploadData["final_publish_parameters"].(map[string]any)["主标题 (预览)"]; got != want {
		t.Fatalf("主标题 (预览)=%v, want %q", got, want)
	}

	components := uploadData["title_components"].([]any)
	audioValue := ""
	for _, item := range components {
		component := item.(map[string]any)
		if component["key"] == "音频编码" {
			audioValue, _ = component["value"].(string)
		}
	}
	if audioValue != "DTS-HD MA 5.1" {
		t.Fatalf("标题组件音频编码=%q, want DTS-HD MA 5.1", audioValue)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "发布标题已同步音频规格") {
		t.Fatalf("日志应记录标题同步，实际=%q", strings.Join(logs, "\n"))
	}
}

// TestApplySiteAudioTrackPolicyFirstTrackKeepsTitle 验证「第一条音轨」策略选中 TrueHD Atmos 与当前一致时不改标题。
func TestApplySiteAudioTrackPolicyFirstTrackKeepsTitle(t *testing.T) {
	const original = "I Want Your Sex 2026 2160p UHD Blu-ray DoVi HDR10 HEVC TrueHD 7.1 Atmos-DIY@HDSky"
	uploadData := map[string]any{
		"standardized_params": map[string]any{"audio_codec": "audio.truehd_atmos"},
	}
	gotTitle, _ := applySiteAudioTrackPolicy(map[string]any{"audio_track_policy": 1}, uploadData, "longpt", original, multiTrackAudioBDInfo, func(string) {})
	if gotTitle != original {
		t.Fatalf("第一条音轨策略不应改标题: got=%q want=%q", gotTitle, original)
	}
	if uploadData["standardized_params"].(map[string]any)["audio_codec"] != "audio.truehd_atmos" {
		t.Fatalf("第一条音轨策略不应改 audio_codec")
	}
}
