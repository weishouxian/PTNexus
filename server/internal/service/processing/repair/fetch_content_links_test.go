package repair

import (
	"strings"
	"testing"

	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
)

func TestApplyPTGenExternalLinksOverwritesSource(t *testing.T) {
	reviewData := &parser.ReviewExtractedData{
		Body: "◎豆瓣链接 https://movie.douban.com/subject/111/\n◎IMDb链接 https://www.imdb.com/title/tt1111111/",
	}
	imdb := "https://www.imdb.com/title/tt1111111/"
	douban := "https://movie.douban.com/subject/111/"
	tmdb := "https://www.themoviedb.org/tv/111"

	changes := applyPTGenExternalLinks(reviewData, &imdb, &douban, &tmdb, MovieInfoResult{
		IMDb:   "https://www.imdb.com/title/tt2222222/",
		Douban: "https://movie.douban.com/subject/222/",
		TMDb:   "https://www.themoviedb.org/tv/222",
	})

	if len(changes) != 3 {
		t.Fatalf("应产生 3 条外链变更，实际 %d：%+v", len(changes), changes)
	}
	if douban != "https://movie.douban.com/subject/222/" {
		t.Fatalf("豆瓣链接未覆盖：%s", douban)
	}
	if imdb != "https://www.imdb.com/title/tt2222222/" {
		t.Fatalf("IMDb 链接未覆盖：%s", imdb)
	}
	if tmdb != "https://www.themoviedb.org/tv/222" {
		t.Fatalf("TMDb 链接未覆盖：%s", tmdb)
	}
	// 正文里的旧链接文本必须同步替换，否则发种后详情页正文与字段不一致。
	if strings.Contains(reviewData.Body, "/subject/111/") || strings.Contains(reviewData.Body, "tt1111111") {
		t.Fatalf("正文旧链接未同步替换：%s", reviewData.Body)
	}
	if !strings.Contains(reviewData.Body, "/subject/222/") {
		t.Fatalf("正文缺少新豆瓣链接：%s", reviewData.Body)
	}
}

func TestApplyPTGenExternalLinksKeepsSourceWhenPTGenEmpty(t *testing.T) {
	reviewData := &parser.ReviewExtractedData{Body: "正文"}
	imdb := "https://www.imdb.com/title/tt1111111/"
	douban := "https://movie.douban.com/subject/111/"

	changes := applyPTGenExternalLinks(reviewData, &imdb, &douban, nil, MovieInfoResult{})

	if len(changes) != 0 {
		t.Fatalf("PTGen 无链接时不应产生变更：%+v", changes)
	}
	if douban != "https://movie.douban.com/subject/111/" || imdb != "https://www.imdb.com/title/tt1111111/" {
		t.Fatalf("源站链接被意外修改：imdb=%s douban=%s", imdb, douban)
	}
}

func TestApplyPTGenExternalLinksSkipsIdentical(t *testing.T) {
	douban := "https://movie.douban.com/subject/111/"
	changes := applyPTGenExternalLinks(nil, nil, &douban, nil, MovieInfoResult{
		Douban: "https://movie.douban.com/subject/111/",
	})
	if len(changes) != 0 {
		t.Fatalf("链接一致时不应产生变更：%+v", changes)
	}
}

func TestNormalizeTMDbLinkKind(t *testing.T) {
	tests := []struct {
		name     string
		previous string
		next     string
		want     string
	}{
		{
			name:     "保留剧集类型",
			previous: "https://www.themoviedb.org/tv/100",
			next:     "https://www.themoviedb.org/movie/200",
			want:     "https://www.themoviedb.org/tv/200",
		},
		{
			name:     "类型一致时原样返回",
			previous: "https://www.themoviedb.org/movie/100",
			next:     "https://www.themoviedb.org/movie/200",
			want:     "https://www.themoviedb.org/movie/200",
		},
		{
			name:     "源站无链接时接受 PTGen 结果",
			previous: "",
			next:     "https://www.themoviedb.org/movie/200",
			want:     "https://www.themoviedb.org/movie/200",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeTMDbLinkKind(tt.previous, tt.next); got != tt.want {
				t.Fatalf("normalizeTMDbLinkKind(%q, %q) = %q, want %q", tt.previous, tt.next, got, tt.want)
			}
		})
	}
}
