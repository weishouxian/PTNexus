package sites

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pt-nexus/server/internal/service/publish/publisher"
	publishuploader "github.com/pt-nexus/server/internal/service/publish/uploader"
)

const yzyyTestMediaInfo = `General
Complete name : Test.Movie.2001.1080p.WEB-DL.H.264.DDP.5.1-GROUP.mkv
Format : Matroska
File size : 12.3 GiB

Video
ID : 1
Format : AVC
Format/Info : Advanced Video Codec
Writing library : x264 core 164
Width : 1 920 pixels
Height : 1 080 pixels
Bit depth : 8 bits
Scan type : Progressive

Audio
ID : 2
Format : E-AC-3
Format/Info : Enhanced AC-3
Channel(s) : 6 channels
Channel layout : L R C LFE Ls Rs
Language : Chinese (Mandarin)

Text
ID : 3
Format : UTF-8
Codec ID : S_TEXT/UTF8
Language : Chinese (Simplified)
Title : 简体中文
`

func yzyyTestUploadData(standardized map[string]any) map[string]any {
	if standardized == nil {
		standardized = map[string]any{}
	}
	return map[string]any{
		"standardized_params": standardized,
		"title_components": []map[string]any{
			{"key": "年份", "value": "2001"},
			{"key": "主标题", "value": "Test Movie"},
		},
		"intro": map[string]any{
			"statement":   "[quote]声明[/quote]",
			"body":        "◎产　　地　中国大陆\n◎类　　别　剧情 / 犯罪\n◎中文名　测试电影\n◎英文名　Test Movie\n◎年　　代　2001\n◎简　　介\n剧情介绍正文",
			"poster":      "[img]https://img.example/poster.jpg[/img]",
			"screenshots": "[img]https://img.example/s1.jpg[/img]\n[img]https://img.example/s2.jpg[/img]",
		},
		"mediainfo": yzyyTestMediaInfo,
	}
}

// yzyyTestPostForm 构造带 postform 的发帖页；names 为分类信息字段名列表。
func yzyyTestPostForm(fid string, names []string) string {
	fields := []string{
		`<input type="hidden" name="formhash" value="abcdef12" />`,
		`<input type="hidden" name="posttime" value="1797867896" />`,
		`<input type="hidden" name="sortid" value="5" />`,
		`<input type="hidden" name="selectsortid" value="5" />`,
		`<select name="typeid"><option value="0">选择主题分类</option></select>`,
		`<input type="text" name="subject" value="" />`,
		`<textarea name="message"></textarea>`,
		`<input type="hidden" name="dz_seed_torrent_b64" value="" />`,
	}
	for _, name := range names {
		fields = append(fields, fmt.Sprintf(`<input type="checkbox" name="%s" value="1" />`, name))
	}
	return `<html><body><form id="postform" action="forum.php?mod=post&action=newthread&fid=` + fid + `&amp;extra=&amp;topicsubmit=yes" method="post">` +
		strings.Join(fields, "\n") + `</form></body></html>`
}

var yzyyMovieCNFieldNames = []string{
	"typeoption[zhongwen]", "typeoption[en_name]", "typeoption[play_time]", "typeoption[subtitle]",
	"typeoption[tulian]", "typeoption[zhuanzai]", "typeoption[zhipian_diqu][]", "typeoption[fenbianlv]",
	"typeoption[shipin_bianma]", "typeoption[yinpin_bianma][]", "typeoption[shipin_jiezhi]",
	"typeoption[v_zhiliang]", "typeoption[shipin_bit][]", "typeoption[yuyan][]", "typeoption[zimu][]",
	"typeoption[zimu_qianru]", "typeoption[dovi][]", "typeoption[mode_3d]", "typeoption[doa][]",
	"typeoption[channel]", "typeoption[yinguishu]", "typeoption[houzui]", "typeoption[tiji]",
	"typeoption[nr_tye][]", "typeoption[fenji][]", "typeoption[bonus][]", "typeoption[wanpan][]",
	"typeoption[server][]",
}

var yzyyVarietyFieldNames = []string{
	"typeoption[zhongwen]", "typeoption[en_name]", "typeoption[play_time]", "typeoption[subtitle]",
	"typeoption[tulian]", "typeoption[zhuanzai]", "typeoption[diqu][]", "typeoption[fenbianlv]",
	"typeoption[shipin_bianma]", "typeoption[yinpin_bianma][]", "typeoption[shipin_jiezhi]",
	"typeoption[v_zhiliang]", "typeoption[yinpin_bianma][]", "typeoption[yingui_yuyan][]",
	"typeoption[zimu][]", "typeoption[zimu_qianru]", "typeoption[houzui]", "typeoption[tiji]",
	"typeoption[variety][]", "typeoption[season][]",
}

type yzyyTestCapture struct {
	noticeAgreed   bool
	noticeFields   map[string][]string
	submitFields   map[string][]string
	checkDuplicate map[string][]string
	submitQuery    string
}

func newYzYYTestServer(t *testing.T, fid string, formNames []string, duplicate bool, submitResponse string) (*httptest.Server, *yzyyTestCapture) {
	t.Helper()
	cap := &yzyyTestCapture{submitFields: map[string][]string{}}
	noticeHTML := `<html><body><div class="alert_error">请先阅读发帖须知</div>` +
		`<form action="plugin.php?id=liangzai_postingnotice:remind" method="post">` +
		`<input type="hidden" name="formhash" value="noticehash" />` +
		`<input type="hidden" name="action" value="newthread" />` +
		`<input type="hidden" name="fid" value="` + fid + `" /></form></body></html>`
	postForm := yzyyTestPostForm(fid, formNames)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/forum.php" && r.URL.Query().Get("action") == "newthread":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if !cap.noticeAgreed {
				_, _ = w.Write([]byte(noticeHTML))
				return
			}
			_, _ = w.Write([]byte(postForm))
		case r.Method == http.MethodPost && r.URL.Path == "/plugin.php" && r.URL.Query().Get("id") == "liangzai_postingnotice:remind":
			_ = r.ParseForm()
			cap.noticeFields = map[string][]string{}
			for k, v := range r.PostForm {
				cap.noticeFields[k] = append([]string(nil), v...)
			}
			cap.noticeAgreed = true
			w.Header().Set("Location", "/forum.php?mod=post&action=newthread&fid="+fid)
			w.WriteHeader(http.StatusFound)
		case r.Method == http.MethodPost && r.URL.Path == "/plugin.php" && r.URL.Query().Get("action") == "check_duplicate":
			_ = r.ParseForm()
			cap.checkDuplicate = map[string][]string{}
			for k, v := range r.PostForm {
				cap.checkDuplicate[k] = append([]string(nil), v...)
			}
			w.Header().Set("Content-Type", "application/json")
			if duplicate {
				_, _ = w.Write([]byte(`{"dup":1,"tid":999,"subject":"已有帖子"}`))
				return
			}
			_, _ = w.Write([]byte(`{"dup":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/forum.php":
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			cap.submitQuery = r.URL.RawQuery
			for k, v := range r.MultipartForm.Value {
				cap.submitFields[k] = append([]string(nil), v...)
			}
			if submitResponse != "" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(submitResponse))
				return
			}
			w.Header().Set("Location", "/forum.php?mod=viewthread&tid=12345&extra=page%3D1")
			w.WriteHeader(http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func writeYzYYTestTorrent(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Test.Movie.2001.torrent")
	if err := os.WriteFile(path, []byte("d4:infod4:name4:testee"), 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}
	return path
}

func TestPublishYzYYMovieEndToEnd(t *testing.T) {
	srv, cap := newYzYYTestServer(t, "13", yzyyMovieCNFieldNames, false, "")
	torrentPath := writeYzYYTestTorrent(t)

	uploadData := yzyyTestUploadData(map[string]any{
		"type":        "category.movie",
		"source":      "source.china",
		"medium":      "medium.webdl",
		"video_codec": "video.x264",
		"audio_codec": "audio.ddp",
		"resolution":  "resolution.r1080p",
		"tags":        []string{"tag.中字", "tag.国语"},
	})
	result, err := PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=test; Chn7_2132_saltkey=test",
		TorrentPath: torrentPath,
		Title:       "Test Movie 2001 1080p WEB-DL H.264 DDP 5.1-GROUP",
		DoubanLink:  "https://movie.douban.com/subject/1305420/",
		IMDbLink:    "https://www.imdb.com/title/tt0098155/",
		MediaInfo:   yzyyTestMediaInfo,
		UploadData:  uploadData,
	})
	if err != nil {
		t.Fatalf("PublishYzYY 失败: %v", err)
	}
	if result.PublishURL != srv.URL+"/forum.php?mod=viewthread&tid=12345" {
		t.Fatalf("发布链接 = %q", result.PublishURL)
	}
	if result.IsExistingTorrent {
		t.Fatal("新种子不应标记为已存在")
	}

	// 发帖须知同意流程
	if !cap.noticeAgreed {
		t.Fatal("未走发帖须知同意流程")
	}
	if got := firstTestValue(cap.noticeFields, "formhash"); got != "noticehash" {
		t.Errorf("须知 formhash = %q", got)
	}
	if got := firstTestValue(cap.noticeFields, "action"); got != "newthread" {
		t.Errorf("须知 action = %q", got)
	}
	if got := firstTestValue(cap.noticeFields, "fid"); got != "13" {
		t.Errorf("须知 fid = %q", got)
	}
	if got := firstTestValue(cap.checkDuplicate, "tid"); got != "0" {
		t.Errorf("查重 tid = %q", got)
	}
	if got := firstTestValue(cap.checkDuplicate, "dz_seed_torrent_b64"); got == "" {
		t.Error("查重未携带 dz_seed_torrent_b64")
	}

	f := cap.submitFields
	wantSingle := map[string]string{
		"formhash":                    "abcdef12",
		"posttime":                    "1797867896",
		"sortid":                      "5",
		"selectsortid":                "5",
		"typeid":                      "0",
		"subject":                     "Test Movie 2001 1080p WEB-DL H.264 DDP 5.1-GROUP",
		"typeoption[zhongwen]":        "测试电影",
		"typeoption[en_name]":         "Test Movie",
		"typeoption[play_time]":       "2001",
		"typeoption[tulian]":          "https://img.example/poster.jpg",
		"typeoption[zhuanzai]":        "-GROUP",
		"typeoption[fenbianlv]":       "2",
		"typeoption[shipin_bianma]":   "6",
		"typeoption[yinpin_bianma][]": "5",
		"typeoption[shipin_jiezhi]":   "4",
		"typeoption[v_zhiliang]":      "3",
		"typeoption[yuyan][]":         "1",
		"typeoption[zimu][]":          "1",
		"typeoption[zimu_qianru]":     "2",
		"typeoption[channel]":         "2",
		"typeoption[yinguishu]":       "5",
		"typeoption[houzui]":          "1",
		"typeoption[tiji]":            "12.3 GiB",
		"dz_seed_promotion":           "1",
		"dz_seed_tid":                 "0",
		"dz_seed_torrent_origname":    "Test.Movie.2001.torrent",
		"dz_seed_douban_id":           "1305420",
		"dz_seed_imdb_id":             "tt0098155",
	}
	for key, want := range wantSingle {
		if got := firstTestValue(f, key); got != want {
			t.Errorf("字段 %s = %q，期望 %q", key, got, want)
		}
	}
	if b64 := firstTestValue(f, "dz_seed_torrent_b64"); b64 == "" {
		t.Error("缺少 dz_seed_torrent_b64")
	}
	if msg := firstTestValue(f, "message"); !strings.Contains(msg, "[collapse=0,截图欣赏]") || !strings.Contains(msg, "https://img.example/s1.jpg") || !strings.Contains(msg, "MediaInfo 参数") {
		t.Errorf("正文内容异常: %q", msg)
	}
	// 华语电影：zhipian_diqu[]=1（中国大陆），剧情/犯罪 → nr_tye[] 0/15
	if got := f["typeoption[zhipian_diqu][]"]; len(got) != 1 || got[0] != "1" {
		t.Errorf("typeoption[zhipian_diqu][] = %v，期望 [1]", got)
	}
	genreValues := map[string]bool{}
	for _, v := range f["typeoption[nr_tye][]"] {
		genreValues[v] = true
	}
	for _, want := range []string{"0", "15"} {
		if !genreValues[want] {
			t.Errorf("nr_tye[] 缺少 %s，实际=%v", want, f["typeoption[nr_tye][]"])
		}
	}
	if _, exists := f["typeoption[shipin_bit][]"]; exists {
		t.Errorf("8bit 资源不应提交 shipin_bit: %v", f["typeoption[shipin_bit][]"])
	}
	if !strings.Contains(cap.submitQuery, "topicsubmit=yes") {
		t.Errorf("提交地址缺少 topicsubmit=yes: %q", cap.submitQuery)
	}
}

func TestPublishYzYYDuplicateReturnsExisting(t *testing.T) {
	srv, _ := newYzYYTestServer(t, "13", yzyyMovieCNFieldNames, true, "")
	torrentPath := writeYzYYTestTorrent(t)
	result, err := PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=test",
		TorrentPath: torrentPath,
		Title:       "Test Movie 2001 1080p WEB-DL H.264 DDP 5.1-GROUP",
		MediaInfo:   yzyyTestMediaInfo,
		UploadData:  yzyyTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"}),
	})
	if err == nil {
		t.Fatal("重复种子应返回错误提示")
	}
	if !result.IsExistingTorrent {
		t.Fatal("重复种子应标记 IsExistingTorrent=true")
	}
	if result.PublishURL != srv.URL+"/forum.php?mod=viewthread&tid=999" {
		t.Errorf("已存在帖子链接 = %q", result.PublishURL)
	}
	if !strings.Contains(err.Error(), "已发布") || !strings.Contains(err.Error(), "已有帖子") {
		t.Errorf("错误信息异常: %v", err)
	}
}

func TestPublishYzYYSubmitRejectedNotRetryable(t *testing.T) {
	srv, _ := newYzYYTestServer(t, "13", yzyyMovieCNFieldNames, false, `<html><body><div class="alert_error">抱歉，您填写的内容包含敏感词，无法提交</div></body></html>`)
	torrentPath := writeYzYYTestTorrent(t)
	_, err := PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=test",
		TorrentPath: torrentPath,
		Title:       "Test Movie 2001 1080p WEB-DL H.264 DDP 5.1-GROUP",
		MediaInfo:   yzyyTestMediaInfo,
		UploadData:  yzyyTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"}),
	})
	if err == nil {
		t.Fatal("站点拒绝时应返回错误")
	}
	reason, ok := publishuploader.AsRejectedError(err)
	if !ok {
		t.Fatalf("应返回 *uploader.RejectedError，实际 %T %v", err, err)
	}
	if !strings.Contains(reason, "敏感词") {
		t.Errorf("拒绝原因 = %q", reason)
	}
}

func TestPublishYzYYLoginRequiredRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body>请先登录 <a href="member.php?mod=logging">立即登录</a></body></html>`))
	}))
	defer srv.Close()
	torrentPath := writeYzYYTestTorrent(t)
	_, err := PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=expired",
		TorrentPath: torrentPath,
		Title:       "Test Movie 2001 1080p WEB-DL H.264 DDP 5.1-GROUP",
		MediaInfo:   yzyyTestMediaInfo,
		UploadData:  yzyyTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"}),
	})
	if err == nil {
		t.Fatal("未登录应返回错误")
	}
	if _, ok := publishuploader.AsRejectedError(err); !ok {
		t.Fatalf("未登录应返回 *uploader.RejectedError，实际 %T %v", err, err)
	}
}

func TestPublishYzYYVarietyBoardFallback(t *testing.T) {
	srv, cap := newYzYYTestServer(t, "42", yzyyVarietyFieldNames, false, "")
	torrentPath := writeYzYYTestTorrent(t)
	uploadData := yzyyTestUploadData(map[string]any{
		"type":    "category.tv_shows",
		"source":  "source.china",
		"medium":  "medium.webdl",
		"tags":    []string{"tag.国语"},
		"variety": []string{},
	})
	result, err := PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=test",
		TorrentPath: torrentPath,
		Title:       "快乐大本营 2024 1080p WEB-DL H.264 AAC",
		MediaInfo:   yzyyTestMediaInfo,
		UploadData:  uploadData,
	})
	if err != nil {
		t.Fatalf("PublishYzYY 失败: %v", err)
	}
	if result.PublishURL == "" {
		t.Fatal("缺少发布链接")
	}
	f := cap.submitFields
	if got := firstTestValue(f, "typeoption[subtitle]"); got != "快乐大本营 2024 1080p WEB-DL H.264 AAC" {
		t.Errorf("综艺副标题兜底 = %q", got)
	}
	if got := firstTestValue(f, "typeoption[diqu][]"); got != "1" {
		t.Errorf("外语模板 diqu[] = %q，期望 1（中国）", got)
	}
	if got := firstTestValue(f, "typeoption[yingui_yuyan][]"); got != "1" {
		t.Errorf("yingui_yuyan[] = %q，期望 1（普通话）", got)
	}
	if got := firstTestValue(f, "typeoption[variety][]"); got != "4" {
		t.Errorf("综艺类型兜底 = %q，期望 4（访谈谈话）", got)
	}
	if _, exists := f["typeoption[season][]"]; exists {
		t.Errorf("综艺版块不应提交 season: %v", f["typeoption[season][]"])
	}
}

func TestPublishYzYYPreCheckMissingMediaInfo(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		http.NotFound(w, r)
	}))
	defer srv.Close()
	uploadData := yzyyTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"})
	delete(uploadData, "mediainfo")
	_, err := PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=test",
		TorrentPath: writeYzYYTestTorrent(t),
		Title:       "Test Movie 2001 1080p WEB-DL H.264 DDP 5.1-GROUP",
		UploadData:  uploadData,
	})
	if err == nil {
		t.Fatal("缺 MediaInfo 应报错")
	}
	if _, ok := publisher.AsPreCheckError(err); !ok {
		t.Fatalf("应返回 *PreCheckError，实际 %T %v", err, err)
	}
	if called {
		t.Fatal("预检查拒绝时不应发起网络请求")
	}

	// 资产不支持的类型（音乐）同样走 PreCheckError
	_, err = PublishYzYY(publisher.PublishInput{
		SiteCode:    "yzyy",
		BaseURL:     srv.URL,
		Cookie:      "Chn7_2132_auth=test",
		TorrentPath: writeYzYYTestTorrent(t),
		Title:       "Some Album 2024 FLAC",
		MediaInfo:   yzyyTestMediaInfo,
		UploadData:  yzyyTestUploadData(map[string]any{"type": "category.music", "source": "source.china"}),
	})
	if _, ok := publisher.AsPreCheckError(err); !ok {
		t.Fatalf("音乐类型应返回 *PreCheckError，实际 %T %v", err, err)
	}
}

func TestYzYYResolveCategoryAndYear(t *testing.T) {
	cfg := yzyyDefaultConfig
	cases := []struct {
		name    string
		upload  map[string]any
		title   string
		wantFid string
		wantErr bool
	}{
		{
			name:    "华语电影",
			upload:  yzyyTestUploadData(map[string]any{"type": "category.movie", "source": "source.china"}),
			title:   "Test Movie 2001 1080p",
			wantFid: "13",
		},
		{
			name:    "外语电影",
			upload:  yzyyTestUploadData(map[string]any{"type": "category.movie", "source": "source.japan"}),
			title:   "Test Movie 2001 1080p",
			wantFid: "14",
		},
		{
			name:    "华语剧集",
			upload:  yzyyTestUploadData(map[string]any{"type": "category.tv_series", "source": "source.china"}),
			title:   "Test Show S01 2024 1080p",
			wantFid: "9",
		},
		{
			name:    "外语剧集",
			upload:  yzyyTestUploadData(map[string]any{"type": "category.tv_series", "source": "source.korea"}),
			title:   "Test Show S01 2024 1080p",
			wantFid: "8",
		},
		{
			name:    "综艺",
			upload:  yzyyTestUploadData(map[string]any{"type": "category.tv_shows", "source": "source.china"}),
			title:   "Test Variety 2024 1080p",
			wantFid: "42",
		},
		{
			name:    "音乐不支持",
			upload:  yzyyTestUploadData(map[string]any{"type": "category.music", "source": "source.china"}),
			title:   "Album 2024 FLAC",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fid, _, err := yzyyResolveCategory(publisher.PublishInput{
				UploadData: tc.upload,
				Title:      tc.title,
			}, cfg)
			if tc.wantErr {
				if err == nil {
					t.Fatal("应返回错误")
				}
				if _, ok := publisher.AsPreCheckError(err); !ok {
					t.Fatalf("应返回 *PreCheckError，实际 %T %v", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if fid != tc.wantFid {
				t.Errorf("fid = %q，期望 %q", fid, tc.wantFid)
			}
		})
	}

	_, src, ok := yzyyResolveYear(publisher.PublishInput{
		UploadData: yzyyTestUploadData(nil),
		Title:      "Test Movie 2001 1080p",
	})
	if !ok || src != "标题组件年份" {
		t.Errorf("年份解析异常: src=%q ok=%v", src, ok)
	}
}

func TestYzYYParseMediaInfo(t *testing.T) {
	media := yzyyParseMediaInfo(yzyyTestMediaInfo)
	if media.width != 1920 || media.height != 1080 {
		t.Errorf("分辨率解析异常: %dx%d", media.width, media.height)
	}
	if media.bitDepth != 8 {
		t.Errorf("bitDepth = %d", media.bitDepth)
	}
	if media.channels != "5.1" {
		t.Errorf("channels = %q，期望 5.1", media.channels)
	}
	if media.audioTracks != 1 {
		t.Errorf("audioTracks = %d", media.audioTracks)
	}
	if len(media.audioLanguages) == 0 || media.audioLanguages[0] != "普通话" {
		t.Errorf("audioLanguages = %v", media.audioLanguages)
	}
	if !media.hasTextTracks {
		t.Error("应识别到 Text 字幕轨")
	}
	if len(media.subLanguages) != 1 || media.subLanguages[0] != "简体中文" {
		t.Errorf("subLanguages = %v", media.subLanguages)
	}
	if media.fileSize != "12.3 GiB" {
		t.Errorf("fileSize = %q", media.fileSize)
	}
	if media.completeName != "Test.Movie.2001.1080p.WEB-DL.H.264.DDP.5.1-GROUP.mkv" {
		t.Errorf("completeName = %q", media.completeName)
	}
}

func TestYzYYOptionValueMaps(t *testing.T) {
	if got := yzyyLanguageOptionValue("普通话", true); got != "1" {
		t.Errorf("华语模板普通话 = %q", got)
	}
	if got := yzyyLanguageOptionValue("粤语", true); got != "2" {
		t.Errorf("华语模板粤语 = %q", got)
	}
	if got := yzyyLanguageOptionValue("台湾国语", true); got != "4" {
		t.Errorf("华语模板台湾国语 = %q", got)
	}
	if got := yzyyLanguageOptionValue("英语", false); got != "6" {
		t.Errorf("外语模板英语 = %q", got)
	}
	if got := yzyyLanguageOptionValue("日语", false); got != "12" {
		t.Errorf("外语模板日语 = %q", got)
	}
	if got := yzyyLanguageOptionValue("无对白", false); got != "25" {
		t.Errorf("外语模板无对白 = %q", got)
	}
	if got := yzyyLanguageOptionValue("其他语言", true); got != "9" {
		t.Errorf("华语模板其他外语 = %q", got)
	}
	subCases := map[string]string{
		"简体中文": "1", "繁体中文": "2", "英文": "3", "简英": "4", "繁英": "5",
		"日文": "6", "韩文": "7", "多国字幕": "9", "评论字幕": "10",
	}
	for sub, want := range subCases {
		if got := yzyySubtitleOptionValue(sub); got != want {
			t.Errorf("字幕 %s = %q，期望 %q", sub, got, want)
		}
	}
	if got := yzyySubtitleOptionValue("未知"); got != "" {
		t.Errorf("未知字幕应返回空，实际 %q", got)
	}
}

func TestYzYYResolveSeasons(t *testing.T) {
	base := yzyyPublishContext{kind: "tv"}
	cases := []struct {
		title string
		want  []string
	}{
		{title: "Test Show S02 2024 1080p", want: []string{"2"}},
		{title: "Test Show S01-S03 2024 1080p", want: []string{"22", "1", "3"}},
		{title: "测试剧 第2季 1080p", want: []string{"2"}},
		{title: "Test Show 2024 1080p", want: []string{"1"}},
	}
	for _, tc := range cases {
		ctx := base
		ctx.title = tc.title
		ctx.input = publisher.PublishInput{Title: tc.title}
		ctx.media = yzyyParsedMedia{completeName: tc.title}
		got := yzyyResolveSeasons(ctx)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("标题 %q 季别 = %v，期望 %v", tc.title, got, tc.want)
		}
	}
}

func TestYzYYParseSubmitResponse(t *testing.T) {
	// 302 带 tid
	tid, url, err := yzyyParseSubmitResponse("https://www.yzyy.org", "13", http.StatusFound, http.Header{"Location": []string{"/forum.php?mod=viewthread&tid=555&extra=page%3D1"}}, nil, nil, "https://www.yzyy.org/forum.php?mod=post&action=newthread&fid=13&topicsubmit=yes")
	if err != nil || tid != 555 || !strings.HasSuffix(url, "tid=555") {
		t.Errorf("302 解析异常: tid=%d url=%q err=%v", tid, url, err)
	}
	// 200 + alert_right 成功页（不能当拒绝）
	body := []byte(`<html><body><div class="alert_right">发表于 2026-12-21 12:00</div><script>window.location.href="forum.php?mod=viewthread&tid=666";</script></body></html>`)
	tid, url, err = yzyyParseSubmitResponse("https://www.yzyy.org", "13", http.StatusOK, http.Header{}, body, nil, "")
	if err != nil || tid != 666 || !strings.HasSuffix(url, "tid=666") {
		t.Errorf("成功页解析异常: tid=%d url=%q err=%v", tid, url, err)
	}
	// 200 + alert_error 拒绝
	body = []byte(`<html><body><div class="alert_error">抱歉，您没有权限发表</div></body></html>`)
	_, _, err = yzyyParseSubmitResponse("https://www.yzyy.org", "13", http.StatusOK, http.Header{}, body, nil, "")
	if _, ok := publishuploader.AsRejectedError(err); !ok {
		t.Errorf("拒绝页应返回 RejectedError，实际 %T %v", err, err)
	}
	// 审核文案且无 tid -> 成功兜底版块页
	body = []byte(`<html><body><div class="alert_right">发帖成功，您的帖子需要审核后才能显示</div></body></html>`)
	tid, url, err = yzyyParseSubmitResponse("https://www.yzyy.org", "13", http.StatusOK, http.Header{}, body, nil, "")
	if err != nil || !strings.Contains(url, "mod=forumdisplay&fid=13") {
		t.Errorf("审核页应成功兜底: tid=%d url=%q err=%v", tid, url, err)
	}
}

func TestYzYYRequiredFieldValidation(t *testing.T) {
	ctx := yzyyPublishContext{
		kind: "variety",
		present: map[string]bool{
			"typeoption[houzui]":    true,
			"typeoption[variety][]": true,
			"typeoption[subtitle]":  true,
		},
	}
	fields := []yzyyFormField{
		{Name: "typeoption[zhongwen]", Value: "测试"},
		{Name: "typeoption[en_name]", Value: "Test"},
		{Name: "typeoption[play_time]", Value: "2024"},
		{Name: "typeoption[tiji]", Value: "1.00 GB"},
		{Name: "typeoption[fenbianlv]", Value: "2"},
		{Name: "typeoption[shipin_bianma]", Value: "6"},
		{Name: "typeoption[yinpin_bianma][]", Value: "6"},
		{Name: "typeoption[shipin_jiezhi]", Value: "4"},
		{Name: "typeoption[zimu_qianru]", Value: "3"},
	}
	missing := yzyyMissingRequiredTypeOptions(ctx, fields)
	for _, want := range []string{"视频后缀", "综艺类型", "副标题"} {
		found := false
		for _, m := range missing {
			if m == want {
				found = true
			}
		}
		if !found {
			t.Errorf("应报缺少 %s，实际 %v", want, missing)
		}
	}
}

// firstTestValue 返回 multipart 字段的首个值。
func firstTestValue(fields map[string][]string, key string) string {
	if values, ok := fields[key]; ok && len(values) > 0 {
		return values[0]
	}
	return ""
}

func TestYzYYLooksLikeLoginPageUsesDiscuzUID(t *testing.T) {
	// 真实已登录的「发帖须知」页：没有 postform，页头带退出登录（含 mod=logging），
	// dz_seed 配置里还有 loginUrl=...action=login，但 discuz_uid 非 0。
	loggedInNotice := `<html><script>var STYLEID='1', discuz_uid = '1199', cookiepre = 'Chn7_2132_';</script>` +
		`<a href="member.php?mod=logging&amp;action=logout&amp;formhash=x">退出登录</a>` +
		`<script>var cfg={"loginUrl":"member.php?mod=logging\u0026action=login"};</script>` +
		`<form method="post" id="main" action="plugin.php?id=liangzai_postingnotice:remind"></form></html>`
	if yzyyLooksLikeLoginPage(loggedInNotice) {
		t.Fatal("已登录的须知页不应判为登录页")
	}
	loginPage := `<html><script>var STYLEID='1', discuz_uid = '0', cookiepre = 'Chn7_2132_';</script>` +
		`<form method="post" name="login" id="loginform_Ld2ZT"></form></html>`
	if !yzyyLooksLikeLoginPage(loginPage) {
		t.Fatal("discuz_uid='0' 应判为登录页")
	}
	bareLogin := `<html><body>请先登录 <a href="member.php?mod=logging">立即登录</a></body></html>`
	if !yzyyLooksLikeLoginPage(bareLogin) {
		t.Fatal("没有 discuz_uid 时应回退到登录文案判断")
	}
}

func TestYzYYParseSubmitResponseCaptchaErrorNotFalseSuccess(t *testing.T) {
	// 真实失败页：200 + alert_error「抱歉，验证码填写错误」；页头「站长推荐」里带全局公告
	// thread-6956-1-1.html。旧逻辑整页扫 tid 会把它误判成发布成功（tid=6956）。
	errPage := `<html><body>` +
		`<div class="focus"><a href="thread-6956-1-1.html">人才招募启事</a></div>` +
		`<div class="nfl"><div class="f_c altw"><div id="messagetext" class="alert_error">` +
		`<p>抱歉，验证码填写错误</p><script>document.write('<a href="./">首页</a>');</script></div></div></div>` +
		`</body></html>`
	tid, url, err := yzyyParseSubmitResponse("https://www.yzyy.org", "14", http.StatusOK, http.Header{}, []byte(errPage), nil, "")
	if tid != 0 || url != "" {
		t.Fatalf("验证码错误页不应解析出 tid/url: tid=%d url=%q", tid, url)
	}
	reason, ok := publishuploader.AsRejectedError(err)
	if !ok {
		t.Fatalf("验证码错误页应返回 RejectedError，实际 %T %v", err, err)
	}
	if !strings.Contains(reason, "验证码") || !strings.Contains(reason, "图形验证码") {
		t.Errorf("拒绝原因应点明验证码及人工处理建议: %q", reason)
	}
}

func TestYzYYParseSubmitResponseSuccessIgnoresGlobalAnnouncement(t *testing.T) {
	successPage := `<html><body>` +
		`<div class="focus"><a href="thread-6956-1-1.html">人才招募启事</a></div>` +
		`<div class="nfl"><div class="f_c altw"><div id="messagetext" class="alert_right">` +
		`<p>新主题已发表，现在将转入主题页。</p>` +
		`<script type="text/javascript">setTimeout("window.location.href='forum.php?mod=viewthread&tid=8123&extra=page%3D1'", 2000);</script>` +
		`</div></div></div></body></html>`
	tid, url, err := yzyyParseSubmitResponse("https://www.yzyy.org", "14", http.StatusOK, http.Header{}, []byte(successPage), nil, "")
	if err != nil || tid != 8123 || !strings.HasSuffix(url, "tid=8123") {
		t.Fatalf("成功页应取提示区跳转里的 tid=8123，而非公告 6956: tid=%d url=%q err=%v", tid, url, err)
	}
}
