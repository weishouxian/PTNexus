package sites

import (
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pt-nexus/server/internal/service/publish/publisher"
)

type pthiveCapturedUpload struct {
	cookie   string
	fields   map[string][]string
	fileName string
	fileData []byte
	gets     []string
}

func newPTHiveTestServer(t *testing.T, uploadStatus int, uploadBody string, location string) (*httptest.Server, *pthiveCapturedUpload) {
	t.Helper()
	captured := &pthiveCapturedUpload{fields: map[string][]string{}}

	mux := http.NewServeMux()
	mux.HandleFunc("/upload.php", func(w http.ResponseWriter, r *http.Request) {
		captured.gets = append(captured.gets, r.URL.RequestURI())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<html><body><form id="compose" enctype="multipart/form-data" action="takeupload.php" method="post" name="upload">`+
			`<input type="hidden" name="tc_csrf" value="csrf-token-123"><input type="hidden" name="album_source" value="">`+
			`<input type="file" name="file"></form></body></html>`)
	})
	mux.HandleFunc("/takeupload.php", func(w http.ResponseWriter, r *http.Request) {
		captured.cookie = r.Header.Get("Cookie")
		if _, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil {
			reader := multipart.NewReader(r.Body, params["boundary"])
			for {
				part, err := reader.NextPart()
				if err != nil {
					break
				}
				if part.FormName() == "file" {
					captured.fileName = part.FileName()
					captured.fileData, _ = io.ReadAll(part)
					continue
				}
				value, _ := io.ReadAll(part)
				captured.fields[part.FormName()] = append(captured.fields[part.FormName()], string(value))
			}
		}
		if location != "" {
			w.Header().Set("Location", location)
		}
		if uploadStatus != 0 {
			w.WriteHeader(uploadStatus)
		}
		io.WriteString(w, uploadBody)
	})
	mux.HandleFunc("/details.php", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<html><title>PT Hive :: 详情</title></html>")
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, captured
}

func newPTHiveTestInput(t *testing.T, baseURL string) publisher.PublishInput {
	t.Helper()
	torrentPath := filepath.Join(t.TempDir(), "pthive-test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d4:infod4:name4:testee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}
	mediaInfo := strings.Join([]string{
		"General",
		"Complete name                            : taylor-swift-eras-tour.mkv",
		"Duration                                 : 2 h 10 min",
		"",
		"Video",
		"Format                                   : HEVC",
		"",
		"Audio",
		"Channel(s)                               : 6 channels",
		"Channel layout                           : 5.1",
		"",
		"Text",
		"Format                                   : UTF-8",
	}, "\n")
	return publisher.PublishInput{
		TargetName:  "PT Hive",
		SiteCode:    "pthive",
		BaseURL:     baseURL,
		Cookie:      "c_secure_pass=test-cookie",
		Title:       "Taylor Swift - The Eras Tour (2024) [2160p Blu-ray H.265]",
		Subtitle:    "Eras Tour 演唱会",
		Description: "[quote]声明[/quote]\n影片介绍正文",
		MediaInfo:   mediaInfo,
		TorrentPath: torrentPath,
		UploadData: map[string]any{
			"standardized_params": map[string]any{
				"type":        "category.mv",
				"medium":      "medium.bluray",
				"video_codec": "video.h265",
				"audio_codec": "audio.dts_hd_ma",
				"resolution":  "resolution.r2160p",
				"tags":        []any{"tag.禁转", "tag.国语"},
			},
			"intro": map[string]any{
				"poster":      "[img]https://img.example/poster.jpg[/img]",
				"screenshots": "[img]https://img.example/s1.jpg[/img]\n[img]https://img.example/s2.jpg[/img]",
			},
		},
	}
}

func TestPublishPTHiveSuccess(t *testing.T) {
	server, captured := newPTHiveTestServer(t, http.StatusFound, "", "/details.php?id=4242&uploaded=1")
	input := newPTHiveTestInput(t, server.URL)

	result, err := PublishPTHive(input)
	if err != nil {
		t.Fatalf("PublishPTHive 失败: %v\nlog:\n%s", err, result.AttemptDetailLog)
	}
	if !strings.Contains(result.PublishURL, "/details.php?id=4242") {
		t.Fatalf("详情页链接不符: %q", result.PublishURL)
	}
	if captured.cookie != "c_secure_pass=test-cookie" {
		t.Fatalf("Cookie 未随请求发送: %q", captured.cookie)
	}
	if len(captured.gets) == 0 || captured.gets[0] != "/upload.php" {
		t.Fatalf("应 GET 上传页提取隐藏字段，实际: %v", captured.gets)
	}
	if string(captured.fileData) != "d4:infod4:name4:testee" {
		t.Fatalf("种子文件内容不符: %q", string(captured.fileData))
	}
	if captured.fileName != "pthive-test.torrent" {
		t.Fatalf("种子文件名不符: %q", captured.fileName)
	}

	expectSingle := map[string]string{
		"tc_csrf":           "csrf-token-123",
		"name":              "Taylor Swift - The Eras Tour (2024) [2160p Blu-ray H.265]",
		"small_descr":       "Eras Tour 演唱会",
		"type":              "420",
		"artists[]":         "Taylor Swift",
		"importance[0][]":   "1",
		"video_title":       "The Eras Tour",
		"video_year":        "2024",
		"cover_url":         "https://img.example/poster.jpg",
		"medium_sel[5]":     "11",
		"codec_sel[5]":      "8",
		"standard_sel[5]":   "17",
		"audiocodec_sel[5]": "12",
		"video_channels":    "5.1",
		"video_subs":        "soft",
		"video_duration":    "2:10:00",
		"descr":             "[quote]声明[/quote]\n影片介绍正文",
	}
	for key, want := range expectSingle {
		values := captured.fields[key]
		if len(values) != 1 || values[0] != want {
			t.Errorf("字段 %s 不符: got=%v want=%q", key, values, want)
		}
	}
	if got := captured.fields["technical_info"]; len(got) != 1 || !strings.Contains(got[0], "Duration") {
		t.Errorf("technical_info 应提交 MediaInfo 原文，实际: %v", got)
	}
	if got := strings.Join(captured.fields["tags[5][]"], ","); got != "1,5" {
		t.Errorf("tags[5][] 多值提交不符: %q (captured=%v)", got, captured.fields["tags[5][]"])
	}
	if got := captured.fields["shot_urls"]; len(got) != 1 || !strings.Contains(got[0], "s1.jpg") || !strings.Contains(got[0], "s2.jpg") {
		t.Errorf("shot_urls 应一行一个截图链接: %v", got)
	}
	if _, ok := captured.fields["video_hdr"]; ok {
		t.Errorf("无 HDR 线索时不应提交 video_hdr，实际: %v", captured.fields["video_hdr"])
	}
}

func TestPublishPTHiveRejectedMessage(t *testing.T) {
	body := `<html><body><h1>上传失败！</h1><p>Invalid category</p></body></html>`
	server, _ := newPTHiveTestServer(t, http.StatusOK, body, "")
	input := newPTHiveTestInput(t, server.URL)

	_, err := PublishPTHive(input)
	if err == nil {
		t.Fatal("站点返回失败提示页时应返回 error")
	}
	if !strings.Contains(err.Error(), "Invalid category") {
		t.Fatalf("错误应保留站点给出的原因，实际: %v", err)
	}
}

func TestPublishPTHiveMissingMediaInfoIsPreCheckError(t *testing.T) {
	input := newPTHiveTestInput(t, "https://pthive.site")
	input.MediaInfo = ""
	input.UploadData = map[string]any{}

	_, err := PublishPTHive(input)
	if err == nil {
		t.Fatal("缺少 MediaInfo 应返回错误")
	}
	reason, ok := publisher.AsPreCheckError(err)
	if !ok {
		t.Fatalf("缺少 MediaInfo 应返回 *PreCheckError，实际: %T %v", err, err)
	}
	if !strings.Contains(reason, "MediaInfo") {
		t.Fatalf("预检查原因应说明缺少 MediaInfo，实际: %q", reason)
	}
}

func TestParsePTHiveTitle(t *testing.T) {
	cases := []struct {
		title      string
		wantArtist string
		wantWork   string
		wantYear   string
	}{
		{"Taylor Swift - The Eras Tour (2024) [2160p Blu-ray H.265]", "Taylor Swift", "The Eras Tour", "2024"},
		{"张学友 - 1/2世纪演唱会 (2012) [1080i Blu-ray MPEG-2]", "张学友", "1/2世纪演唱会", "2012"},
		{"Pink Floyd - Pulse (1995) [480p DVD MPEG-2]", "Pink Floyd", "Pulse", "1995"},
		{"Live at Budokan 2024", "", "Live at Budokan 2024", "2024"},
		{"Artist - Work [WEB-DL H.264]", "Artist", "Work", ""},
	}
	for _, tc := range cases {
		artist, work, year := parsePTHiveTitle(tc.title)
		if artist != tc.wantArtist || work != tc.wantWork || year != tc.wantYear {
			t.Errorf("parsePTHiveTitle(%q) = (%q, %q, %q)，期望 (%q, %q, %q)",
				tc.title, artist, work, year, tc.wantArtist, tc.wantWork, tc.wantYear)
		}
	}
}

func TestResolvePTHiveCategoryKeywords(t *testing.T) {
	cfg := loadPTHiveConfig()
	cases := []struct {
		title        string
		standardType string
		want         string
	}{
		{"Artist - Live at Budokan (2024) [1080p Blu-ray H.264]", "category.mv", "421"},
		{"Artist - 2024 世界巡回演唱会 (2024) [1080p Blu-ray H.264]", "category.mv", "427"},
		{"Artist - 夏日音乐节 2024 (2024) [1080p WEB-DL H.264]", "category.mv", "423"},
		{"Artist - Documentary (2024) [1080p WEB-DL H.264]", "category.mv", "424"},
		{"Artist - The Eras Tour (2024) [2160p Blu-ray H.265]", "category.mv", "420"},
		{"Movie.Name.2024.1080p.BluRay.x264", "category.movie", "426"},
		{"Artist - My Life Story (2024)", "category.mv", "420"},
	}
	for _, tc := range cases {
		got, source := resolvePTHiveCategory(cfg, tc.title, tc.standardType)
		if got != tc.want {
			t.Errorf("resolvePTHiveCategory(%q, %q) = %s (%s)，期望 %s", tc.title, tc.standardType, got, source, tc.want)
		}
	}
}

func TestPTHiveKeywordMatchBoundary(t *testing.T) {
	if pthiveKeywordMatch("Artist - My Life Story", "Live") {
		t.Error("Live 不应命中 Life")
	}
	if !pthiveKeywordMatch("Artist - Live at Budokan", "Live") {
		t.Error("Live 应命中独立单词 Live")
	}
	if !pthiveKeywordMatch("Artist - 现场版", "现场") {
		t.Error("中文关键词应支持子串匹配")
	}
}

func TestLoadPTHiveConfigNoGlobalPollution(t *testing.T) {
	original := len(pthiveDefaultConfig.Category)
	cfg := loadPTHiveConfig()
	cfg.Category["custom.test"] = "999"
	cfg.Medium["custom.medium"] = "888"
	_ = loadPTHiveConfig()

	if _, exists := pthiveDefaultConfig.Category["custom.test"]; exists || len(pthiveDefaultConfig.Category) != original {
		t.Fatalf("loadPTHiveConfig 污染了全局兜底 Category: %v", pthiveDefaultConfig.Category)
	}
	if _, exists := pthiveDefaultConfig.Medium["custom.medium"]; exists {
		t.Fatalf("loadPTHiveConfig 污染了全局兜底 Medium: %v", pthiveDefaultConfig.Medium)
	}
}
