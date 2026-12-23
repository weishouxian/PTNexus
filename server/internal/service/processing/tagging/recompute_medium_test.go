package tagging

import "testing"

func TestReconcileMediumTagsWithStandardMediumDropsDIYForWebDLAndHDTV(t *testing.T) {
	cases := []struct {
		name   string
		medium string
		tags   []string
		want   []string
	}{
		{
			name:   "WEB-DL 剔除源站误标 DIY",
			medium: "medium.webdl",
			tags:   []string{"tag.DIY", "tag.WEB-DL", "tag.中字"},
			want:   []string{"tag.WEB-DL", "tag.中字"},
		},
		{
			name:   "HDTV 剔除源站误标 DIY",
			medium: "medium.hdtv",
			tags:   []string{"tag.DIY", "tag.HDTV"},
			want:   []string{"tag.HDTV"},
		},
		{
			name:   "蓝光原盘保留 DIY",
			medium: "medium.bluray",
			tags:   []string{"tag.DIY", "tag.中字"},
			want:   []string{"tag.DIY", "tag.中字"},
		},
		{
			name:   "UHD 原盘保留 DIY",
			medium: "medium.uhd_bluray",
			tags:   []string{"tag.DIY", "tag.HDR10"},
			want:   []string{"tag.DIY", "tag.HDR10"},
		},
		{
			name:   "非原盘同时剔除 Remux 与 DIY",
			medium: "medium.webdl",
			tags:   []string{"tag.Remux", "tag.DIY", "tag.杜比"},
			want:   []string{"tag.杜比"},
		},
	}
	for _, tc := range cases {
		got := ReconcileMediumTagsWithStandardMedium(tc.tags, tc.medium)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	}
}
