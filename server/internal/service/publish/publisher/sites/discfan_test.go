package sites

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/service/publish/publisher"
)

func newDiscFanTestUploadData(standardized map[string]any) map[string]any {
	if standardized == nil {
		standardized = map[string]any{}
	}
	return map[string]any{
		"standardized_params": standardized,
		"intro": map[string]any{
			"statement":   "[quote]官组作品[/quote]",
			"body":        "◎简　　介\n剧情介绍正文",
			"poster":      "",
			"screenshots": "",
		},
		"mediainfo": "General\nComplete name : test.mkv\nDuration : 1 h 57 min",
	}
}

func TestResolveDiscFanRestrictionRegionAndYear(t *testing.T) {
	currentYear := time.Now().Year()
	oldYear := fmt.Sprintf("%d", currentYear-5)
	newYear := fmt.Sprintf("%d", currentYear-4)

	cases := []struct {
		name       string
		uploadData map[string]any
		title      string
		wantAllow  bool
		wantReason string
		wantCat    string
	}{
		{
			name: "中国大陆电影满5年允许",
			uploadData: newDiscFanTestUploadData(map[string]any{
				"type": "category.movie", "source": "source.china",
			}),
			title:     "Test Movie " + oldYear + " 1080p Blu-ray AVC",
			wantAllow: true,
			wantCat:   discfanCategoryChinaMainland,
		},
		{
			name: "中国香港电影按resource_info年份允许",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.hongkong"})
				d["resource_info"] = map[string]any{"year": "1989"}
				return d
			}(),
			title:     "Pedicab Driver 1989 2160p UHD Blu-ray",
			wantAllow: true,
			wantCat:   discfanCategoryHongKong,
		},
		{
			name: "中国台湾电影按source_params年代允许",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.taiwan"})
				d["source_params"] = map[string]any{"年代": "1995"}
				return d
			}(),
			title:     "Taiwan Movie 1080p Blu-ray",
			wantAllow: true,
			wantCat:   discfanCategoryTaiwan,
		},
		{
			name: "中国澳门电影按简介产地行允许并归中国大陆分类",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie"})
				d["intro"] = map[string]any{
					"statement": "[quote]官组作品[/quote]",
					"body":      "◎产　　地　中国澳门\n◎年　　代　2001\n◎简　　介\n剧情",
				}
				return d
			}(),
			title:     "Macau Movie 1080p Blu-ray",
			wantAllow: true,
			wantCat:   discfanCategoryChinaMainland,
		},
		{
			name: "标准化source缺失时从resource_info.country识别中国台湾",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie"})
				d["resource_info"] = map[string]any{"country": "中国台湾", "year": oldYear}
				return d
			}(),
			title:     "Taiwan Movie 1080p",
			wantAllow: true,
			wantCat:   discfanCategoryTaiwan,
		},
		{
			name: "港台合并source默认落中国香港分类",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.hongkong_taiwan"})
				d["title_components"] = []map[string]any{{"key": "年份", "value": "1990"}}
				return d
			}(),
			title:     "HK TW Movie 1080p",
			wantAllow: true,
			wantCat:   discfanCategoryHongKong,
		},
		{
			name: "非中国地区拒绝",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.japan"})
				d["resource_info"] = map[string]any{"country": "日本", "year": "1989"}
				return d
			}(),
			title:      "Japanese Movie 1989 1080p",
			wantAllow:  false,
			wantReason: "地区为中国",
		},
		{
			name: "非电影类型拒绝",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.tv_series", "source": "source.china"})
				d["title_components"] = []map[string]any{{"key": "年份", "value": "1990"}}
				return d
			}(),
			title:      "Chinese TV Series 1990",
			wantAllow:  false,
			wantReason: "只允许发布电影",
		},
		{
			name: "未满5年拒绝",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"})
				d["title_components"] = []map[string]any{{"key": "年份", "value": newYear}}
				return d
			}(),
			title:      "Chinese Movie 2022 1080p",
			wantAllow:  false,
			wantReason: "上映满 5 年",
		},
		{
			name: "无法判定年份拒绝",
			uploadData: func() map[string]any {
				d := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"})
				return d
			}(),
			title:      "Chinese Movie 1080p Blu-ray",
			wantAllow:  false,
			wantReason: "年份",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := publisher.PublishInput{Title: tc.title, UploadData: tc.uploadData}
			reason := resolveDiscFanRestriction(input)
			if tc.wantAllow {
				if reason != "" {
					t.Fatalf("期望允许发布，但被拒绝: %s", reason)
				}
				region, ok := resolveDiscFanRegion(tc.uploadData)
				if !ok {
					t.Fatalf("期望解析出中国地区")
				}
				if tc.wantCat != "" && region.Category != tc.wantCat {
					t.Fatalf("分类 = %s，期望 %s", region.Category, tc.wantCat)
				}
				return
			}
			if reason == "" {
				t.Fatalf("期望被拒绝，但允许发布")
			}
			if tc.wantReason != "" && !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("拒绝原因 = %q，期望包含 %q", reason, tc.wantReason)
			}
		})
	}
}

func TestPublishDiscFanPreCheckSkipsBeforeUpload(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	uploadData := newDiscFanTestUploadData(map[string]any{"type": "category.movie", "source": "source.western"})
	uploadData["resource_info"] = map[string]any{"country": "美国", "year": "1990"}

	_, err := PublishDiscFan(publisher.PublishInput{
		SiteCode:    "discfan",
		BaseURL:     srv.URL,
		Cookie:      "c_secure_pass=test",
		TorrentPath: filepath.Join(t.TempDir(), "x.torrent"),
		Title:       "US Movie 1990 1080p Blu-ray",
		UploadData:  uploadData,
	})
	if err == nil {
		t.Fatal("非中国地区应返回错误")
	}
	reason, ok := publisher.AsPreCheckError(err)
	if !ok {
		t.Fatalf("应返回 *PreCheckError，实际 %T %v", err, err)
	}
	if !strings.Contains(reason, "地区为中国") {
		t.Fatalf("拒绝原因异常: %q", reason)
	}
	if called {
		t.Fatal("预检查拒绝时不应发起任何网络请求")
	}
}

func TestPublishDiscFanEndToEnd(t *testing.T) {
	type capture struct {
		fields    map[string][]string
		fileField string
		fileName  string
	}
	got := capture{fields: map[string][]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/upload.php":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><form action="takeupload.php" method="post" enctype="multipart/form-data"></form></body></html>`))
		case r.Method == http.MethodPost && r.URL.Path == "/takeupload.php":
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for key, values := range r.MultipartForm.Value {
				got.fields[key] = append([]string(nil), values...)
			}
			for key, files := range r.MultipartForm.File {
				got.fileField = key
				if len(files) > 0 {
					got.fileName = files[0].Filename
				}
			}
			w.Header().Set("Location", "/details.php?id=43999")
			w.WriteHeader(http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	currentYear := time.Now().Year()
	year := fmt.Sprintf("%d", currentYear-5)
	torrentPath := filepath.Join(t.TempDir(), "Pedicab.Driver.torrent")
	if err := os.WriteFile(torrentPath, []byte("d4:infod4:name4:testee"), 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}

	uploadData := newDiscFanTestUploadData(map[string]any{
		"type":      "category.movie",
		"source":    "source.hongkong",
		"medium":    "medium.bluray",
		"tags":      []string{"tag.禁转", "tag.粤语", "tag.中字"},
		"imdb_link": "https://www.imdb.com/title/tt0098155/",
	})
	uploadData["title_components"] = []map[string]any{{"key": "年份", "value": year}}
	uploadData["intro"] = map[string]any{
		"statement":   "[quote]官组作品[/quote]",
		"body":        "◎产　　地　中国香港\n◎简　　介\n剧情介绍正文",
		"screenshots": "[img]https://img.example/s1.jpg[/img]",
	}
	mediaInfo := "General\nComplete name : test.mkv\nDuration : 1 h 35 min"

	result, err := PublishDiscFan(publisher.PublishInput{
		SiteCode:    "discfan",
		BaseURL:     srv.URL,
		Cookie:      "c_secure_pass=test",
		TorrentPath: torrentPath,
		Title:       "Pedicab Driver " + year + " 2160p UHD Blu-ray HEVC LPCM 1.0-MTeam",
		Subtitle:    "群龙戏凤 4K原盘",
		Description: "[quote]官组作品[/quote]\n剧情介绍正文",
		IMDbLink:    "https://www.imdb.com/title/tt0098155/",
		DoubanLink:  "https://movie.douban.com/subject/1305420/",
		MediaInfo:   mediaInfo,
		UploadData:  uploadData,
	})
	if err != nil {
		t.Fatalf("PublishDiscFan 失败: %v", err)
	}
	if result.PublishURL != srv.URL+"/details.php?id=43999" {
		t.Fatalf("发布链接 = %q，期望详情页链接", result.PublishURL)
	}
	if got.fileField != "file" || got.fileName != "Pedicab.Driver.torrent" {
		t.Fatalf("文件字段/文件名异常: %q %q", got.fileField, got.fileName)
	}

	wantSingle := map[string]string{
		"name":           "Pedicab Driver " + year + " 2160p UHD Blu-ray HEVC LPCM 1.0-MTeam",
		"small_descr":    "群龙戏凤 4K原盘",
		"descr":          "[quote]官组作品[/quote]\n剧情介绍正文",
		"url":            "https://www.imdb.com/title/tt0098155/",
		"pt_gen":         "https://movie.douban.com/subject/1305420/",
		"technical_info": mediaInfo,
		"type":           discfanCategoryHongKong,
		"source_sel[4]":  "3",
	}
	for key, want := range wantSingle {
		values := got.fields[key]
		if len(values) == 0 || values[0] != want {
			t.Errorf("字段 %s = %v，期望 %q", key, values, want)
		}
	}
	if _, exists := got.fields["dburl"]; exists {
		t.Errorf("不应提交站点不存在的 dburl 字段: %v", got.fields["dburl"])
	}

	tagValues := map[string]bool{}
	for key, values := range got.fields {
		if !strings.HasPrefix(key, "tags[4]") {
			continue
		}
		for _, value := range values {
			tagValues[value] = true
		}
	}
	for _, wantTag := range []string{"1", "8", "6"} {
		if !tagValues[wantTag] {
			t.Errorf("tags[4][] 缺少标签 %s，实际字段: %v", wantTag, got.fields)
		}
	}
}
