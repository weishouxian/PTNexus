package media

import "testing"

// TestReplaceTitleAudioDisplayToken 验证发布时整段音频规格（编码 + 声道 + Atmos）能被替换，
// 而不是只换编码 token 留下旧的声道/Atmos。
func TestReplaceTitleAudioDisplayToken(t *testing.T) {
	cases := []struct {
		name    string
		title   string
		display string
		want    string
	}{
		{
			name:    "TrueHD 7.1 Atmos 替换为 DTS-HD MA 5.1",
			title:   "I Want Your Sex 2026 2160p UHD Blu-ray DoVi HDR10 HEVC TrueHD 7.1 Atmos-DIY@HDSky",
			display: "DTS-HD MA 5.1",
			want:    "I Want Your Sex 2026 2160p UHD Blu-ray DoVi HDR10 HEVC DTS-HD MA 5.1-DIY@HDSky",
		},
		{
			name:    "DTS-HD MA 5.1 替换为 TrueHD 7.1 Atmos",
			title:   "Movie 2020 1080p Blu-ray AVC DTS-HD MA 5.1-TEAM",
			display: "TrueHD 7.1 Atmos",
			want:    "Movie 2020 1080p Blu-ray AVC TrueHD 7.1 Atmos-TEAM",
		},
		{
			name:    "粘连声道 DDP5.1 Atmos 整段替换",
			title:   "Movie 2020 2160p WEB-DL DDP5.1 Atmos-TEAM",
			display: "DTS-HD MA 5.1",
			want:    "Movie 2020 2160p WEB-DL DTS-HD MA 5.1-TEAM",
		},
		{
			name:    "粘连声道 AAC2.0 整段替换",
			title:   "Movie 2020 1080p WEB-DL AAC2.0-TEAM",
			display: "DDP 5.1",
			want:    "Movie 2020 1080p WEB-DL DDP 5.1-TEAM",
		},
		{
			name:    "标题不含音频 token 时原样返回",
			title:   "Movie 2020 1080p Blu-ray AVC-TEAM",
			display: "DTS-HD MA 5.1",
			want:    "Movie 2020 1080p Blu-ray AVC-TEAM",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ReplaceTitleAudioDisplayToken(tc.title, tc.display)
			if got != tc.want {
				t.Fatalf("ReplaceTitleAudioDisplayToken() = %q, want %q", got, tc.want)
			}
		})
	}
}
