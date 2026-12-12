package workflow

import "testing"

// TestSiteEpisodePublishAllowed 覆盖「站点是否允许发布分集」的开关解析口径。
//
// 关键点：该开关默认关闭（fail-closed）。站点行里没有这一列（老库）或值无法识别时，
// 必须判为不允许，否则未配置的站点会被误放行成分集发布。
func TestSiteEpisodePublishAllowed(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  bool
	}{
		{"缺列/空值按不允许", nil, false},
		{"布尔 false", false, false},
		{"布尔 true", true, true},
		{"MySQL tinyint 1", int64(1), true},
		{"MySQL tinyint 0", int64(0), false},
		{"[]byte 1", []byte("1"), true},
		{"[]byte 0", []byte("0"), false},
		{"字符串 true", "true", true},
		{"字符串 false", "false", false},
		{"无法识别的文本按不允许", "maybe", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := siteEpisodePublishAllowed(tc.value); got != tc.want {
				t.Errorf("siteEpisodePublishAllowed(%v) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}
