package persist

import "testing"

// 片名自带年份时，必须优先取简介「年代」行，否则会把片名里的数字当发行年。
// 这些用例的正文取自线上 PTGen 真实返回（豆影/TJU），片名与年代行刻意不一致。
func TestResolveResourceYearPrefersYearLine(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		title   string
		want    string
	}{
		{
			name:    "片名含年份：银翼杀手2049",
			summary: "[img]https://img/a.jpg[/img]\n\n◎译　　名　银翼杀手2049 / Blade Runner 2\n◎片　　名　Blade Runner 2049\n◎年　　代　2017\n◎产　　地　美国",
			title:   "银翼杀手2049",
			want:    "2017",
		},
		{
			name:    "片名含年份：2001太空漫游",
			summary: "◎片　　名　　2001: A Space Odyssey\n◎年　　代　　1968\n◎产　　地　　英国",
			title:   "2001太空漫游",
			want:    "1968",
		},
		{
			name:    "译名含年份：刺激1995",
			summary: "◎译　　名　肖申克的救赎 / 刺激1995(台)\n◎片　　名　The Shawshank Redemption\n◎年　　代　1994",
			title:   "肖申克的救赎",
			want:    "1994",
		},
		{
			name:    "全角空格与空格混排",
			summary: "◎年　 　代　　2026\n◎产　　地　中国大陆",
			title:   "寒战1994",
			want:    "2026",
		},
		{
			name:    "没有年代行时退回正文首个年份",
			summary: "某部 2019 年的片子，正文里没有标准年代行",
			title:   "测试",
			want:    "2019",
		},
		{
			name:    "正文没有年份时退回标题",
			summary: "正文没有任何年份",
			title:   "Fantasia 2000",
			want:    "2000",
		},
		{
			name:    "都取不到时返回空",
			summary: "无年份正文",
			title:   "无年份标题",
			want:    "",
		},
	}

	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := ResolveResourceYear(item.summary, item.title); got != item.want {
				t.Fatalf("期望 %q，实际 %q", item.want, got)
			}
		})
	}
}
