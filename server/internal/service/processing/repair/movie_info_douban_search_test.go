package repair

import "testing"

// TestSplitContentNameForSearch 校验从种子标题切出「片名/年份/剧集」的口径。
func TestSplitContentNameForSearch(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		want   string
		year   string
		wantTV bool
	}{
		{
			name:   "剧集点分隔带季集",
			input:  "Neko.to.Ryuu.S01.2026.1080p.CR.WEB-DL.x264.AAC-ADWeb",
			want:   "Neko to Ryuu",
			year:   "2026",
			wantTV: true,
		},
		{
			name:   "剧集空格分隔带季集",
			input:  "Monster S01 2004 1080p NF WEB-DL H.265 DD 2.0-Mo7tas",
			want:   "Monster",
			year:   "2004",
			wantTV: true,
		},
		{
			name:   "电影无季集",
			input:  "Inception.2010.2160p.UHD.BluRay.x265.10bit.HDR.DTS-HD.MA.5.1-GRP",
			want:   "Inception",
			year:   "2010",
			wantTV: false,
		},
		{
			name:   "中文片名",
			input:  "盗梦空间.2010.1080p.BluRay.x264",
			want:   "盗梦空间",
			year:   "2010",
			wantTV: false,
		},
		{
			name:   "带扩展名与方括号",
			input:  "[Group] Show Name [S02E03][2024][1080p].mkv",
			want:   "Group Show Name",
			year:   "2024",
			wantTV: true,
		},
		{
			name:   "大片名跨多个点分词",
			input:  "The.Shawshank.Redemption.1994.REMASTERED.1080p.BluRay.x264-GRP",
			want:   "The Shawshank Redemption",
			year:   "1994",
			wantTV: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, year, isTV := splitContentNameForSearch(tc.input)
			if base != tc.want {
				t.Fatalf("片名 mismatch: got %q want %q", base, tc.want)
			}
			if year != tc.year {
				t.Fatalf("年份 mismatch: got %q want %q", year, tc.year)
			}
			if isTV != tc.wantTV {
				t.Fatalf("剧集标记 mismatch: got %v want %v", isTV, tc.wantTV)
			}
		})
	}
}

// TestPickDoubanSuggestStrict 校验豆瓣候选的严格匹配：年份/片名/影视类型必须同时对上且唯一。
// 注意：豆瓣 suggest 的 type 字段恒为 movie，剧集靠 episode 或「第N季」判定，测试数据按同样口径构造。
func TestPickDoubanSuggestStrict(t *testing.T) {
	items := []doubanSuggestItem{
		{Title: "怪物", SubTitle: "Monster", Year: "2004", Type: "movie", Episode: "74", ID: "1001"},
		{Title: "怪物", SubTitle: "Monster", Year: "2021", Type: "movie", ID: "1002"},
		{Title: "怪兽屋", SubTitle: "Monster House", Year: "2006", Type: "movie", ID: "1003"},
	}

	link, ok := pickDoubanSuggest(items, "Monster", "", "2004", "tv")
	if !ok || link != "https://movie.douban.com/subject/1001/" {
		t.Fatalf("年份+剧集+原名应唯一命中 1001，实际 ok=%v link=%s", ok, link)
	}

	// 电影请求：2004 那条是剧集（episode=74），不能当成电影
	if _, ok := pickDoubanSuggest(items, "Monster", "", "2004", "movie"); ok {
		t.Fatal("剧集候选不应被当成电影")
	}

	// 电影请求：2021 那条没有集数，可以命中
	link, ok = pickDoubanSuggest(items, "Monster", "", "2021", "movie")
	if !ok || link != "https://movie.douban.com/subject/1002/" {
		t.Fatalf("2021 电影应命中 1002，实际 ok=%v link=%s", ok, link)
	}

	// 年份对不上：不填
	if _, ok := pickDoubanSuggest(items, "Monster", "", "2019", ""); ok {
		t.Fatal("年份不符时不应命中")
	}

	// 片名只有部分包含：不填（Monster != Monster House）
	if _, ok := pickDoubanSuggest(items, "Monster", "", "2006", "movie"); ok {
		t.Fatal("片名非全等时不应命中")
	}

	// 副标题命中同样算（种子名切出的片名与豆瓣原名写法不同）
	link, ok = pickDoubanSuggest(items, "Monster House", "怪兽屋", "2006", "movie")
	if !ok || link != "https://movie.douban.com/subject/1003/" {
		t.Fatalf("副标题/片名命中 1003，实际 ok=%v link=%s", ok, link)
	}

	// 多条同时命中：视为歧义，不填
	dup := append(items, doubanSuggestItem{Title: "怪物", SubTitle: "Monster", Year: "2004", Type: "movie", Episode: "25", ID: "1004"})
	if _, ok := pickDoubanSuggest(dup, "Monster", "", "2004", "tv"); ok {
		t.Fatal("命中多条时不应擅自选择")
	}

	// 空候选
	if _, ok := pickDoubanSuggest(nil, "Monster", "", "2004", "tv"); ok {
		t.Fatal("无候选时不应命中")
	}
}

// TestSplitContentNameForSearchYearOnly 校验只有年份、没有季集标记时 isTV 保持 false（交给 TMDb 链接定性）。
func TestSplitContentNameForSearchYearOnly(t *testing.T) {
	// 只有年份、没季集标记时，isTV 为 false，交由 TMDb 链接定性。
	base, year, isTV := splitContentNameForSearch("Some.Show.2019.1080p.WEB-DL.AAC2.0-GRP")
	if base != "Some Show" || year != "2019" || isTV {
		t.Fatalf("期望 base=Some Show year=2019 isTV=false，实际 %q %q %v", base, year, isTV)
	}
}

// TestDoubanSuggestLooksTV 校验剧集判定：接口 type 不可信，只看集数与「第N季」。
func TestDoubanSuggestLooksTV(t *testing.T) {
	cases := []struct {
		item doubanSuggestItem
		want bool
	}{
		{doubanSuggestItem{Title: "权力的游戏 第一季", SubTitle: "Game of Thrones", Year: "2011", Type: "movie", Episode: "10"}, true},
		{doubanSuggestItem{Title: "怪物", SubTitle: "MONSTER", Year: "2004", Type: "movie", Episode: "74"}, true},
		{doubanSuggestItem{Title: "盗梦空间", SubTitle: "Inception", Year: "2010", Type: "movie"}, false},
		{doubanSuggestItem{Title: "肖申克的救赎", SubTitle: "The Shawshank Redemption", Year: "1994", Type: "movie", Episode: ""}, false},
	}
	for _, tc := range cases {
		if got := doubanSuggestLooksTV(tc.item); got != tc.want {
			t.Fatalf("%s 判定错误: got %v want %v", tc.item.Title, got, tc.want)
		}
	}
}
