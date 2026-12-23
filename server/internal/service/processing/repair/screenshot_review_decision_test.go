package repair

import "testing"

// TestScreenshotReviewNeededForSubtitleState 确认「无字幕轨」不再进入待人工确认流程。
func TestScreenshotReviewNeededForSubtitleState(t *testing.T) {
	cases := []struct {
		name  string
		state ScreenshotSubtitleState
		want  bool
	}{
		{name: "已确认中文字幕直接出图", state: ScreenshotSubtitleStateConfirmedChinese, want: false},
		{name: "完全没有字幕轨直接出图", state: ScreenshotSubtitleStateNoUsableSubtitle, want: false},
		{name: "可用但未确认字幕仍需人工确认", state: ScreenshotSubtitleStateUsableButUnconfirmed, want: true},
		{name: "未知状态保持严格判定", state: ScreenshotSubtitleState(""), want: true},
	}
	for _, tc := range cases {
		if got := screenshotReviewNeededForSubtitleState(tc.state); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
