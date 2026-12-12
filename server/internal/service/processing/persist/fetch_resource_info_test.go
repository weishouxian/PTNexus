package persist

import (
	"strings"
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// TestApplyResourceInfoToDraftKeepsFetchedContent 验证资源库只补空值：
// 本次抓取（PTGen）已拿到海报/正文时，库内旧记录不得覆盖。
func TestApplyResourceInfoToDraftKeepsFetchedContent(t *testing.T) {
	draft := &SeedDraft{
		Poster:     "[img]https://img3.pixhost.to/images/1/ptnexus-poster-new.jpg[/img]",
		Body:       "◎片　　名　庶女\n◎译　　名　千面庶女",
		DoubanLink: "https://movie.douban.com/subject/38481395/",
	}
	info := &repository.ResourceInfo{
		DoubanID:  "38481395",
		PosterURL: "https://img3.pixhost.to/images/9/ptnexus-poster-old.jpg",
		Summary:   "◎首　　播　2026(中国大陆)\n[b]片名[/b]庶女\n[b]译名[/b]千面庶女",
	}

	ApplyResourceInfoToDraft(draft, info)

	if !strings.Contains(draft.Body, "◎片　　名") {
		t.Fatalf("正文被库内旧记录覆盖：%q", draft.Body)
	}
	if strings.Contains(draft.Body, "[b]片名[/b]") {
		t.Fatalf("正文被源站模板式旧记录覆盖：%q", draft.Body)
	}
	if !strings.Contains(draft.Poster, "ptnexus-poster-new.jpg") {
		t.Fatalf("海报被库内旧记录覆盖：%q", draft.Poster)
	}
}

// TestApplyResourceInfoToDraftFillsMissing 验证草稿缺失时仍由资源库兜底。
func TestApplyResourceInfoToDraftFillsMissing(t *testing.T) {
	draft := &SeedDraft{Type: "category.tv_series"}
	info := &repository.ResourceInfo{
		DoubanID:  "38481395",
		ImdbID:    "tt1234567",
		TmdbID:    "999",
		PosterURL: "https://img3.pixhost.to/images/9/ptnexus-poster-old.jpg",
		Summary:   "◎片　　名　庶女",
	}

	ApplyResourceInfoToDraft(draft, info)

	if draft.Poster != "[img]https://img3.pixhost.to/images/9/ptnexus-poster-old.jpg[/img]" {
		t.Fatalf("海报未被补齐：%q", draft.Poster)
	}
	if draft.Body != "◎片　　名　庶女" {
		t.Fatalf("正文未被补齐：%q", draft.Body)
	}
	if draft.DoubanLink == "" || draft.IMDbLink == "" || draft.TMDbLink == "" {
		t.Fatalf("外链未被补齐：douban=%q imdb=%q tmdb=%q", draft.DoubanLink, draft.IMDbLink, draft.TMDbLink)
	}
	if !strings.Contains(draft.TMDbLink, "/tv/") {
		t.Fatalf("剧集 TMDb 链接应走 /tv/：%q", draft.TMDbLink)
	}
}

// TestApplyResourceInfoToDraftKeepsFetchedLinks 验证本次抓到的外链不被库内值替换（只补空值）。
func TestApplyResourceInfoToDraftKeepsFetchedLinks(t *testing.T) {
	draft := &SeedDraft{
		DoubanLink: "https://movie.douban.com/subject/1111111/",
		IMDbLink:   "https://www.imdb.com/title/tt1111111/",
	}
	info := &repository.ResourceInfo{
		DoubanID: "2222222",
		ImdbID:   "tt2222222",
	}

	ApplyResourceInfoToDraft(draft, info)

	if !strings.Contains(draft.DoubanLink, "1111111") {
		t.Fatalf("本次抓到的豆瓣链接被覆盖：%q", draft.DoubanLink)
	}
	if !strings.Contains(draft.IMDbLink, "tt1111111") {
		t.Fatalf("本次抓到的 IMDb 链接被覆盖：%q", draft.IMDbLink)
	}
	if draft.TMDbLink != "" {
		t.Fatalf("库内没有 tmdb_id 时不应凭空补链接：%q", draft.TMDbLink)
	}
}

// TestSummaryLooksLikePTGen 验证正文格式判定：PTGen 首行接受，源站模板正文拒绝。
func TestSummaryLooksLikePTGen(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		want    bool
	}{
		{"PTGen 全角空格", "◎片　　名　庶女\n◎译　　名　千面庶女", true},
		{"PTGen 半角空格", "◎片 名 庶女", true},
		{"PTGen 带前导空行", "\n\n◎片　　名　庶女", true},
		{"源站模板首播开头", "◎首　　播　2026(中国大陆)\n[b]片名[/b]庶女", false},
		{"纯文本", "这是一段没有格式的简介", false},
		{"空串", "", false},
	}
	for _, c := range cases {
		if got := summaryLooksLikePTGen(c.summary); got != c.want {
			t.Fatalf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// TestTrimMediaInfoTailCutsQuoteBlock 验证简介尾部的 MediaInfo 技术参数块被截掉。
// 源站把 MediaInfo 贴在简介后面时，PTGen 正文会突然接上 `Quote:General`。
func TestTrimMediaInfoTailCutsQuoteBlock(t *testing.T) {
	body := "◎片　　名　猫与龙\n◎译　　名　猫龙\n◎简　　介\n森林里的猫咪们亲昵地称呼它为「翅膀大叔」。\n" +
		"Quote:General\nUnique ID                 : 162102809188706683076297921474850756656\n" +
		"Format                    : Matroska\n"
	got := trimMediaInfoTail(body)
	if strings.Contains(got, "Quote:") || strings.Contains(got, "Format") {
		t.Fatalf("未截掉 MediaInfo：%q", got)
	}
	if !strings.HasSuffix(got, "「翅膀大叔」。") {
		t.Fatalf("正文被误伤：%q", got)
	}
}

// TestTrimMediaInfoTailKeepsCleanBody 验证没有 MediaInfo 尾巴时正文原样返回。
func TestTrimMediaInfoTailKeepsCleanBody(t *testing.T) {
	body := "◎片　　名　庶女\n◎简　　介\n这是一段正常简介，里面提到 Format 这个词也不该被截。"
	if got := trimMediaInfoTail(body); got != body {
		t.Fatalf("正常正文被改写：%q", got)
	}
	if got := trimMediaInfoTail(""); got != "" {
		t.Fatalf("空串应返回空串，实际 %q", got)
	}
}

// TestResolveResourceTitlePicksSingleChineseName 验证标题只取单一中文主标题，
// 不再把整行别名或日文原名写进 title。
func TestResolveResourceTitlePicksSingleChineseName(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		want    string
	}{
		{
			name:    "片名外文时取译名首段并剥地区后缀",
			summary: "◎片　　名　Léon\n◎译　　名　这个杀手不太冷 / 终极追杀令(台) / 杀手莱昂",
			want:    "这个杀手不太冷",
		},
		{
			name:    "片名是中文时取译名首段",
			summary: "◎片　　名　阮玲玉\n◎译　　名　Center Stage / 阮玲玉",
			want:    "阮玲玉",
		},
		{
			name:    "续集编号是片名的一部分",
			summary: "◎片　　名　The Devil Wears Prada 2\n◎译　　名　穿普拉达的女王2 / 时尚女魔头2",
			want:    "穿普拉达的女王2",
		},
		{
			name:    "译名优先，片名日文汉字不污染标题",
			summary: "◎译　　名　妄想学生会 剧场版\n◎片　　名　劇場版 生徒会役員共",
			want:    "妄想学生会 剧场版",
		},
		{
			name:    "数字之间的斜杠不拆",
			summary: "◎片　　名　1/2次同床\n◎译　　名　1/2次同床 / Something",
			want:    "1/2次同床",
		},
		{
			name:    "假名段跳过取中文译名",
			summary: "◎片　　名　ケロロ軍曹☆\n◎译　　名　青蛙军曹 / ケロロ軍曹",
			want:    "青蛙军曹",
		},
		{
			name:    "剥掉中文名后面的英文尾巴",
			summary: "◎片　　名　法警小队 第一季 Marshals Season 1",
			want:    "法警小队 第一季",
		},
		{
			name:    "逗号是片名的一部分",
			summary: "◎片　　名　德国，苍白的母亲",
			want:    "德国，苍白的母亲",
		},
		{
			name:    "正文没有标题行时返回空",
			summary: "◎简　　介　没有标题行的正文",
			want:    "",
		},
	}
	for _, c := range cases {
		if got := pickResourceTitle(c.summary); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// TestResolveResourceTitleRejectsReleaseName 验证来源标题是种子发布名时不入库。
func TestResolveResourceTitleRejectsReleaseName(t *testing.T) {
	release := "Neko.to.Ryuu.S01E01.2026.1080p.CR.WEB-DL.x264.AAC-ADWeb"
	if got := resolveResourceTitle("", release); got != "" {
		t.Fatalf("发布名不应入库，实际 %q", got)
	}
	if got := resolveResourceTitle("", "庶女"); got != "庶女" {
		t.Fatalf("普通标题应保留，实际 %q", got)
	}
	if got := resolveResourceTitle("◎片　　名　庶女", release); got != "庶女" {
		t.Fatalf("正文有片名时以正文为准，实际 %q", got)
	}
}

// TestResolveResourceCountryMapsSourceKey 验证产地字段不会把 source.* 内部枚举写进库。
func TestResolveResourceCountryMapsSourceKey(t *testing.T) {
	cases := []struct {
		name     string
		summary  string
		fallback string
		want     string
	}{
		{"正文产地优先", "◎产　　地　日本", "source.western", "日本"},
		{"内部枚举翻中文", "", "source.western", "美国"},
		{"未知枚举留空", "", "source.mars_colony", ""},
		{"可读值原样保留", "", "日本", "日本"},
		{"占位值丢弃", "◎产　　地　暂无", "", ""},
		{"空白兜底", "◎片　　名　某片", "", ""},
		{"多国统一分隔符", "◎产　　地　美国/意大利", "", "美国 / 意大利"},
		{"英文产地翻中文", "◎产　　地　United States of America", "", "美国"},
		{"中国口径统一", "◎产　　地　中国", "", "中国大陆"},
		{"重复产地去重", "◎产　　地　美国/美国", "", "美国"},
	}
	for _, c := range cases {
		if got := resolveResourceCountry(c.summary, c.fallback); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
