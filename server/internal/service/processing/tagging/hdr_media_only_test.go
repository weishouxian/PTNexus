package tagging

import (
	"os"
	"path/filepath"
	"testing"
)

// setupTagMappingBaseDir 让标签映射读到仓库内真实的 global_mappings.yaml。
func setupTagMappingBaseDir(t *testing.T) {
	t.Helper()
	baseDir, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatalf("解析仓库 server 目录失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(baseDir, "configs", "global_mappings.yaml")); err != nil {
		t.Fatalf("未找到 global_mappings.yaml: %v", err)
	}
	t.Setenv("PTNEXUS_BASE_DIR", baseDir)
	t.Setenv("PTNEXUS_GLOBAL_MAPPINGS", filepath.Join(baseDir, "configs", "global_mappings.yaml"))
}

const doviProfile5MediaInfo = `General
Format                                   : MPEG-4
Video
Format                                   : HEVC
HDR format                               : Dolby Vision, Version 1.0, Profile 5, dvhe.05.06, BL+RPU, no metadata compression
Color primaries                          : BT.2020
Transfer characteristics                 : PQ
Matrix coefficients                      : IPT-PQ-C2
`

const hdr10MediaInfo = `General
Format                                   : Matroska
Video
Format                                   : HEVC
HDR format                               : SMPTE ST 2086, HDR10 compatible
Color primaries                          : BT.2020
Transfer characteristics                 : PQ
`

const sdrMediaInfo = `General
Format                                   : MPEG-4
Video
Format                                   : AVC
Color primaries                          : BT.709
Transfer characteristics                 : BT.709
`

// TestStripMediaDerivedHDRRawTags 验证非媒体来源的 HDR 类原始标签全部被剔除。
func TestStripMediaDerivedHDRRawTags(t *testing.T) {
	setupTagMappingBaseDir(t)

	raw := []string{
		"HDR", "HDR10", "HDR10+", "DoVi", "Dolby Vision", "杜比", "DoVi+HDR",
		"tag.HDR", "tag.HDR10", "tag.HDR10+", "tag.杜比",
		"中字", "国语", "WEB-DL",
	}
	got := StripMediaDerivedHDRRawTags(raw, "novahd")
	want := []string{"中字", "国语", "WEB-DL"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// TestApplyMediaDerivedHDRTags 验证标准标签里的 HDR 类标签只按 MediaInfo 重建。
func TestApplyMediaDerivedHDRTags(t *testing.T) {
	setupTagMappingBaseDir(t)

	cases := []struct {
		name      string
		tags      []string
		mediaText string
		want      []string
	}{
		{
			name:      "DoVi P5 源站 HDR 徽章被移除，只留杜比",
			tags:      []string{"tag.HDR", "tag.杜比", "tag.中字"},
			mediaText: doviProfile5MediaInfo,
			want:      []string{"tag.中字", "tag.杜比"},
		},
		{
			name:      "无 MediaInfo 时不产出任何 HDR 类标签",
			tags:      []string{"tag.HDR", "tag.HDR10", "tag.HDR10+", "tag.杜比", "tag.国语"},
			mediaText: sdrMediaInfo,
			want:      []string{"tag.国语"},
		},
		{
			name:      "HDR10 媒体只产出 HDR10",
			tags:      []string{"tag.HDR", "tag.杜比"},
			mediaText: hdr10MediaInfo,
			want:      []string{"tag.HDR10"},
		},
	}
	for _, tc := range cases {
		got := ApplyMediaDerivedHDRTags(tc.tags, tc.mediaText, "novahd")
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
