package repair

import (
	"strings"
	"testing"
)

// TestPTGenResourceLinkPriority 校验请求 PTGen 时的外链优先级：豆瓣 > IMDb > TMDb。
// IMDb 必须排在 TMDb 之前，否则删掉豆瓣链接后（只剩 IMDb+TMDb）会一直拿不回豆瓣链接。
func TestPTGenResourceLinkPriority(t *testing.T) {
	const (
		douban = "https://movie.douban.com/subject/1427980/"
		imdb   = "https://www.imdb.com/title/tt0434706/"
		tmdb   = "https://www.themoviedb.org/tv/30981"
	)

	cases := []struct {
		name string
		in   MovieInfoResult
		want string
	}{
		{"三者齐全取豆瓣", MovieInfoResult{Douban: douban, IMDb: imdb, TMDb: tmdb}, douban},
		{"缺豆瓣取IMDb而非TMDb", MovieInfoResult{IMDb: imdb, TMDb: tmdb}, imdb},
		{"只有TMDb", MovieInfoResult{TMDb: tmdb}, tmdb},
		{"全空", MovieInfoResult{}, ""},
	}
	for _, tc := range cases {
		if got := ptgenResourceLink(tc.in); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

// TestDoubanInfoNodeURLCarriesDoubanFlag 校验豆影节点地址必须带 douban=1（否则 IMDb 反查不到豆瓣）。
func TestDoubanInfoNodeURLCarriesDoubanFlag(t *testing.T) {
	candidates := BuildPTGenCandidates(
		"https://www.imdb.com/title/tt0434706/",
		"",
		map[string]string{"doubaninfo_appkey": "unit-test-key"},
		[]PTGenNodeSetting{{ID: "doubaninfo", Enabled: true}},
	)
	if len(candidates) != 1 {
		t.Fatalf("期望只生成豆影一个候选，实际 %d", len(candidates))
	}
	got := candidates[0].URL
	if !strings.Contains(got, "douban=1") {
		t.Fatalf("豆影节点地址缺少 douban=1 反查开关: %s", got)
	}
	if !strings.Contains(got, "v1_douban.php") || !strings.Contains(got, "key=unit-test-key") {
		t.Fatalf("豆影节点地址异常: %s", got)
	}
	// 资源链接必须是编码后的 IMDb 地址，不能原样带进 query。
	if strings.Contains(got, "https://www.imdb.com/title/tt0434706/&format") {
		t.Fatalf("资源链接未编码: %s", got)
	}
}

// TestLookupDoubanByIMDbGates 校验反查前置条件：无 IMDb、无 Key、节点停用都必须直接放弃（不发请求）。
func TestLookupDoubanByIMDbGates(t *testing.T) {
	tokens := map[string]string{"doubaninfo_appkey": "unit-test-key"}
	enabled := []PTGenNodeSetting{{ID: "doubaninfo", Enabled: true}}
	disabled := []PTGenNodeSetting{{ID: "doubaninfo", Enabled: false}}

	if _, ok := lookupDoubanByIMDb("", tokens, enabled); ok {
		t.Fatal("IMDb 为空时不应反查")
	}
	if _, ok := lookupDoubanByIMDb("https://movie.douban.com/subject/1/", tokens, enabled); ok {
		t.Fatal("非 IMDb 链接不应反查")
	}
	if _, ok := lookupDoubanByIMDb("tt0434706", map[string]string{}, enabled); ok {
		t.Fatal("未配置豆影 Key 时不应反查")
	}
	if _, ok := lookupDoubanByIMDb("tt0434706", tokens, disabled); ok {
		t.Fatal("豆影节点停用时不应反查")
	}
	if _, ok := lookupDoubanByIMDb("tt0434706", tokens, nil); ok {
		t.Fatal("未传节点配置时不应反查（避免默认开启又擅自耗额度）")
	}
}
