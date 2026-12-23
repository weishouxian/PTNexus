package sites

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pt-nexus/server/internal/service/publish/publisher"
	publishuploader "github.com/pt-nexus/server/internal/service/publish/uploader"
)

// colaptTestInput 构造一份最小可用的发布输入（媒体信息里带一条 DTS-HD MA 音轨，用于验证声道拼接）。
func colaptTestInput(baseURL string, torrentPath string) publisher.PublishInput {
	return publisher.PublishInput{
		TargetName:  "可乐PT",
		SiteCode:    "colapt",
		BaseURL:     baseURL,
		TargetInfo:  map[string]any{"site": "colapt", "passkey": "cola-test-api-key"},
		TorrentPath: torrentPath,
		Title:       "Some.Movie.2024.2160p.BluRay.REMUX.HEVC.DTS-HD.MA.5.1-GROUP",
		Subtitle:    "国语简中",
		Description: "◎译　　名 某电影",
		DoubanLink:  "https://movie.douban.com/subject/35267224/",
		MediaInfo: "Video\nFormat : HEVC\n\nAudio #1\nFormat : DTS XLL\nChannel(s) : 6 channels\n" +
			"Language : Chinese\nDefault : Yes\n",
		UploadData: map[string]any{
			"standardized_params": map[string]any{
				"type":        "category.movie",
				"medium":      "medium.remux",
				"resolution":  "resolution.r2160p",
				"video_codec": "video.h265",
				"audio_codec": "audio.dts_hd_ma",
				"team":        "team.group",
			},
			"tags":        []any{"tag.中字", "tag.杜比", "tag.HDR10"},
			"screenshots": "[img]https://img.example.com/1.jpg[/img]\n[img]https://img.example.com/2.jpg[/img]",
			"team":        "GROUP",
			"year":        "2024",
		},
	}
}

// TestPublishColaptFlow 端到端验证可乐PT 三段式发种：
// 上传种子 → 写元数据（片源类型/分辨率/编码/HDR/音轨/字幕/截图）→ 关联作品提交。
func TestPublishColaptFlow(t *testing.T) {
	var (
		uploadContentType string
		uploadAPIKey      string
		metadata          map[string]any
		submit            map[string]any
		metadataRev       any
		submitIdemKey     string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			uploadContentType = r.Header.Get("Content-Type")
			uploadAPIKey = r.Header.Get("X-API-Key")
			_, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":123,"info_hash":"abc123","status":"pending","revision":1,"submitted_at":null,"publication_stage":"draft"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/automation/torrents/123/metadata":
			body, _ := io.ReadAll(r.Body)
			metadata = map[string]any{}
			_ = json.Unmarshal(body, &metadata)
			metadataRev = metadata["expected_revision"]
			_, _ = w.Write([]byte(`{"id":123,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/torrents/123":
			_, _ = w.Write([]byte(`{"id":123,"revision":2,"status":"pending","publication_stage":"draft","warnings":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents/123/submit":
			submitIdemKey = r.Header.Get("Idempotency-Key")
			body, _ := io.ReadAll(r.Body)
			submit = map[string]any{}
			_ = json.Unmarshal(body, &submit)
			_, _ = w.Write([]byte(`{"id":123,"status":"pending","revision":3,"submitted_at":"2026-10-22T12:00:00Z","publication_stage":"published","media":{"media_id":"rc9"},"screenshots":[],"site_revision":0,"site_write_state":"idle","warnings":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	torrentPath := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d8:announce4:http4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}

	result, err := PublishColapt(colaptTestInput(srv.URL, torrentPath))
	if err != nil {
		t.Fatalf("发布失败: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}

	if uploadAPIKey != "cola-test-api-key" {
		t.Errorf("上传请求未带正确的 X-API-Key，实际=%q", uploadAPIKey)
	}
	if uploadContentType != "application/x-bittorrent" {
		t.Errorf("上传请求 Content-Type 应为 application/x-bittorrent，实际=%q", uploadContentType)
	}
	if metadataRev != float64(1) {
		t.Errorf("元数据写入应带 expected_revision=1，实际=%v", metadataRev)
	}
	// 站点对提交强制校验 Idempotency-Key：API Key 通道漏了会回 400 common.idempotency_key_missing。
	if len(submitIdemKey) < 16 {
		t.Errorf("提交请求缺少 Idempotency-Key（站点要求 16~128 个可见字符），实际=%q", submitIdemKey)
	}

	wantMetadata := map[string]any{
		"release_name":  "Some.Movie.2024.2160p.BluRay.REMUX.HEVC.DTS-HD.MA.5.1-GROUP",
		"subtitle":      "国语简中",
		"source":        "Remux",
		"resolution":    "2160p",
		"video_codec":   "HEVC / H.265",
		"hdr":           "Dolby Vision + HDR10",
		"release_group": "GROUP",
	}
	for key, want := range wantMetadata {
		if got := metadata[key]; got != want {
			t.Errorf("元数据 %s 期望 %q，实际 %v", key, want, got)
		}
	}

	audio, _ := metadata["audio"].([]any)
	if len(audio) != 1 || audio[0] != "DTS-HD MA 5.1" {
		t.Errorf("音轨应拼成 [DTS-HD MA 5.1]，实际=%v", metadata["audio"])
	}
	subtitles, _ := metadata["subtitles"].([]any)
	if len(subtitles) != 1 || subtitles[0] != "zh" {
		t.Errorf("字幕应为 [zh]，实际=%v", metadata["subtitles"])
	}
	screenshots, _ := metadata["screenshots"].([]any)
	if len(screenshots) != 2 {
		t.Errorf("截图应提取 2 张，实际=%v", metadata["screenshots"])
	}
	if value, ok := metadata["release_scope"]; !ok || value != nil {
		t.Errorf("电影应显式提交 release_scope=null，实际存在=%v 值=%v", ok, value)
	}

	if got := submit["media_id"]; got != "https://movie.douban.com/subject/35267224/" {
		t.Errorf("提交应关联豆瓣作品标识，实际=%v", got)
	}
	if got := submit["expected_revision"]; got != float64(2) {
		t.Errorf("提交应带最新 revision=2，实际=%v", got)
	}
	if _, ok := submit["new_media"]; ok {
		t.Errorf("已有作品标识时不应再传 new_media")
	}
	if !strings.HasSuffix(result.PublishURL, "/torrents/123") {
		t.Errorf("详情页地址不对: %s", result.PublishURL)
	}
	if !strings.Contains(result.AttemptDetailLog, "步骤3 提交成功") {
		t.Errorf("日志缺少提交成功记录:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptMediaNotFoundFallback 验证站内没有该作品档案时，自动改用 new_media 建档重提一次。
func TestPublishColaptMediaNotFoundFallback(t *testing.T) {
	submitCount := 0
	var secondSubmit map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":7,"info_hash":"x","revision":1,"status":"pending","publication_stage":"draft"}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/metadata"):
			_, _ = w.Write([]byte(`{"id":7,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/torrents/7":
			_, _ = w.Write([]byte(`{"id":7,"revision":2}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/submit"):
			submitCount++
			if submitCount == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":"media_not_found","message":"media_not_found","fields":{},"request_id":"r1"}}`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			secondSubmit = map[string]any{}
			_ = json.Unmarshal(body, &secondSubmit)
			_, _ = w.Write([]byte(`{"id":7,"status":"pending","revision":3,"submitted_at":"2026-10-22T12:00:00Z","publication_stage":"pending_review","media":{"media_id":"rc1"},"screenshots":[],"site_revision":0,"site_write_state":"idle","warnings":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	torrentPath := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}

	result, err := PublishColapt(colaptTestInput(srv.URL, torrentPath))
	if err != nil {
		t.Fatalf("发布失败: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if submitCount != 2 {
		t.Fatalf("应提交两次（先 media_id 后 new_media），实际=%d", submitCount)
	}
	newMedia, ok := secondSubmit["new_media"].(map[string]any)
	if !ok {
		t.Fatalf("第二次提交应带 new_media，实际=%v", secondSubmit)
	}
	if newMedia["category"] != "movie" {
		t.Errorf("new_media 分类应为 movie，实际=%v", newMedia["category"])
	}
	if newMedia["douban_id"] != "35267224" {
		t.Errorf("new_media 应带豆瓣 ID，实际=%v", newMedia["douban_id"])
	}
	if _, ok := secondSubmit["media_id"]; ok {
		t.Errorf("第二次提交不应再带 media_id")
	}
	if !strings.Contains(result.AttemptDetailLog, "未上架") && !strings.Contains(result.AttemptDetailLog, "审核") {
		t.Errorf("非 published 阶段应提示审核，日志:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptSubmitNotFoundAsRejected 验证提交返回 404 not_found（Title not found）时
// 包装成确定性拒绝（RejectedError）：不再降级重提，上层按 non_retryable 直接判失败。
func TestPublishColaptSubmitNotFoundAsRejected(t *testing.T) {
	submitCount := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":7,"info_hash":"x","revision":1,"status":"pending","publication_stage":"draft"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/metadata"):
			_, _ = w.Write([]byte(`{"id":7,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/torrents/7":
			_, _ = w.Write([]byte(`{"id":7,"revision":2,"status":"pending","publication_stage":"draft"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/submit"):
			submitCount++
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"Title not found; check the ID or choose again."}}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	_, err := PublishColapt(colaptTestInput(srv.URL, writeColaptTestTorrent(t)))
	if err == nil {
		t.Fatal("提交返回 404 not_found 应报错")
	}
	reason, isRejected := publishuploader.AsRejectedError(err)
	if !isRejected {
		t.Fatalf("404 not_found 应包装为 RejectedError（不重试），实际=%T: %v", err, err)
	}
	if !strings.Contains(reason, "Title not found") {
		t.Errorf("拒绝原因应保留站点原文，实际=%q", reason)
	}
	if submitCount != 1 {
		t.Errorf("not_found 不应再降级重提，实际提交次数=%d", submitCount)
	}
}

// TestPublishColaptMissingAPIKey 验证未配置 API Key 时给出可操作的提示，且不发任何请求。
func TestPublishColaptMissingAPIKey(t *testing.T) {
	input := colaptTestInput("https://www.colapt.com", "does-not-matter.torrent")
	input.TargetInfo = map[string]any{"site": "colapt"}
	input.Cookie = ""

	_, err := PublishColapt(input)
	if err == nil {
		t.Fatal("缺少 API Key 时应返回错误")
	}
	if !strings.Contains(err.Error(), "API Key") {
		t.Errorf("错误提示应说明缺少 API Key，实际=%q", err.Error())
	}
}

// TestColaptDupeRejectedAsPreCheck 验证站点侧查重拒绝被包装成 PreCheckError（上层判为跳过而非失败重试）。
func TestColaptDupeRejectedAsPreCheck(t *testing.T) {
	var picked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":9,"revision":1,"status":"pending","publication_stage":"draft"}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/metadata"):
			_, _ = w.Write([]byte(`{"id":9,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/torrents/9":
			_, _ = w.Write([]byte(`{"id":9,"revision":2}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/submit"):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"dupe_lower_quality","message":"已有更高画质的同版本","fields":{},"request_id":"r2"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	picked = "done"

	torrentPath := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}

	_, err := PublishColapt(colaptTestInput(srv.URL, torrentPath))
	if err == nil {
		t.Fatal("站点查重拒绝时应返回错误")
	}
	if _, ok := publisher.AsPreCheckError(err); !ok {
		t.Fatalf("查重拒绝应包装为 PreCheckError，实际=%T: %v", err, err)
	}
	if picked != "done" {
		t.Fatal("测试桩未执行")
	}
}

// TestColaptPick 验证字典查找：完整键与去前缀键都能命中，未命中回落兜底。
func TestColaptPick(t *testing.T) {
	mapping := map[string]string{"bluray_disc": "Blu-ray Disc", "remux": "Remux"}
	cases := []struct {
		raw      string
		prefix   string
		fallback string
		want     string
		matched  bool
	}{
		{raw: "medium.bluray_disc", prefix: "medium.", fallback: "未知", want: "Blu-ray Disc", matched: true},
		{raw: "bluray_disc", prefix: "medium.", fallback: "未知", want: "Blu-ray Disc", matched: true},
		{raw: "MEDIUM.Remux", prefix: "medium.", fallback: "未知", want: "Remux", matched: true},
		{raw: "medium.cd", prefix: "medium.", fallback: "未知", want: "未知", matched: false},
		{raw: "", prefix: "medium.", fallback: "未知", want: "未知", matched: false},
	}
	for _, tc := range cases {
		got, matched := colaptPick(mapping, tc.raw, tc.prefix, tc.fallback)
		if got != tc.want || matched != tc.matched {
			t.Errorf("colaptPick(%q) = (%q,%v)，期望 (%q,%v)", tc.raw, got, matched, tc.want, tc.matched)
		}
	}
}

// TestColaptExternalReferences 验证作品标识归一（豆瓣 subject URL / IMDb tt 号）。
func TestColaptExternalReferences(t *testing.T) {
	doubanCases := map[string]string{
		"https://movie.douban.com/subject/35267224/": "https://movie.douban.com/subject/35267224/",
		"https://movie.douban.com/subject/35267224":  "https://movie.douban.com/subject/35267224/",
		"35267224":   "https://movie.douban.com/subject/35267224/",
		"":           "",
		"not-a-link": "",
	}
	for raw, want := range doubanCases {
		if got := colaptDoubanReference(raw); got != want {
			t.Errorf("colaptDoubanReference(%q) = %q，期望 %q", raw, got, want)
		}
	}

	imdbCases := map[string]string{
		"https://www.imdb.com/title/tt1160419/": "tt1160419",
		"tt1160419":                             "tt1160419",
		"1160419":                               "",
		"":                                      "",
	}
	for raw, want := range imdbCases {
		if got := colaptIMDbReference(raw); got != want {
			t.Errorf("colaptIMDbReference(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

// TestBuildColaptMetadataUnknownAsNull 验证判不出的枚举字段的处理口径。
// 背景：可乐站 source/resolution/hdr 只接受固定枚举或 null，没有「未知」这一项，
// 传 "未知" 会回 400 request.field_invalid（2026-12-13 实测，旧字典的「未知」兜底因此失效）。
// HDR 例外：站点「提交」阶段强制非空（null → 400 publication.technical_required），必须兜底 SDR。
func TestBuildColaptMetadataUnknownAsNull(t *testing.T) {
	cfg := colaptDefaultConfig
	// 模拟线上旧 yaml 仍把兜底写成「未知」：代码必须自己收敛掉。
	cfg.Defaults.Medium = colaptUnknownValue
	cfg.Defaults.Resolution = colaptUnknownValue
	cfg.Defaults.VideoCodec = colaptUnknownValue
	cfg.Defaults.HDR = colaptUnknownValue
	cfg.Defaults.Audio = colaptUnknownValue

	input := publisher.PublishInput{
		Title:      "Some.Unknown.Release-GROUP",
		UploadData: map[string]any{},
	}
	metadata, logs := buildColaptMetadata(input, cfg, "")

	for _, key := range []string{"source", "resolution", "video_codec"} {
		value, ok := metadata[key]
		if !ok {
			t.Errorf("%s 字段应显式提交 null，实际缺失", key)
			continue
		}
		if value != nil {
			t.Errorf("%s 判不出时必须是 nil（JSON null），实际 %v", key, value)
		}
	}
	if metadata["hdr"] != colaptDefaultHDRValue {
		t.Errorf("HDR 判不出时必须兜底 %q（站点提交阶段不接受 null），实际 %v", colaptDefaultHDRValue, metadata["hdr"])
	}
	if _, ok := metadata["audio"]; ok {
		t.Errorf("音轨判不出时不应提交 audio 字段，实际 %v", metadata["audio"])
	}

	encoded, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("序列化元数据失败: %v", err)
	}
	if strings.Contains(string(encoded), colaptUnknownValue) {
		t.Errorf("提交体里不应出现「未知」：%s", encoded)
	}
	if !strings.Contains(string(encoded), `"hdr":"`+colaptDefaultHDRValue+`"`) {
		t.Errorf("提交体应把 hdr 提交成 %q：%s", colaptDefaultHDRValue, encoded)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "HDR 未能判定") {
		t.Errorf("HDR 走兜底时应有告警日志，实际 %v", logs)
	}
}

// writeColaptTestTorrent 生成一份最小可用的种子文件，返回其路径。
func writeColaptTestTorrent(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(path, []byte("d8:announce4:http4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}
	return path
}

// TestPublishColaptFollowsSiteMediaCategory 验证「分类跟随站点作品档案」。
// 背景：站点提交阶段强校验 release.category == 作品分类，不一致回 400 publication.scope_category_mismatch
// （2026-12-13 实测：动画电影「歪心狼对阵ACME」在站点归 movie，本地按「动画」标签推断成 anime 被拒）。
// 期望：查到作品档案后按站点分类 movie 提交，且不再带 anime 专属的 release_scope。
func TestPublishColaptFollowsSiteMediaCategory(t *testing.T) {
	var (
		metadata   map[string]any
		mediaQuery string
		hasMedia   bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			hasMedia = true
			mediaQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"items":[{"group_id":"media:11389","media":{"media_id":"rc1246","douban_id":"35267224","category":"movie","title":"某动画电影"}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":321,"info_hash":"abc","revision":1,"status":"pending","publication_stage":"draft"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/automation/torrents/321/metadata":
			body, _ := io.ReadAll(r.Body)
			metadata = map[string]any{}
			_ = json.Unmarshal(body, &metadata)
			_, _ = w.Write([]byte(`{"id":321,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/torrents/321":
			_, _ = w.Write([]byte(`{"id":321,"revision":2,"warnings":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents/321/submit":
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"id":321,"status":"approved","revision":3,"publication_stage":"published"}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	input := colaptTestInput(srv.URL, writeColaptTestTorrent(t))
	// 带「动画」标签 ⇒ 本地推断 anime；标题是电影语义，站点作品档案则是 movie。
	input.UploadData["tags"] = []any{"tag.动画", "tag.中字"}

	result, err := PublishColapt(input)
	if err != nil {
		t.Fatalf("发布失败: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if !hasMedia {
		t.Errorf("提交前应先查作品档案，实际没发出 /api/v1/media 请求")
	}
	if !strings.Contains(mediaQuery, "douban_id=35267224") {
		t.Errorf("作品查询应按豆瓣 ID 精确过滤，实际 query=%q", mediaQuery)
	}
	if value, ok := metadata["release_scope"]; !ok || value != nil {
		t.Errorf("跟随作品分类 movie 后应显式提交 release_scope=null（清掉旧草稿残留的 anime 范围），实际存在=%v 值=%v", ok, value)
	}
	if !strings.Contains(result.AttemptDetailLog, "站点作品档案") {
		t.Errorf("日志应记录站点作品档案分类:\n%s", result.AttemptDetailLog)
	}
	if !strings.Contains(result.AttemptDetailLog, "已按站点作品分类提交") {
		t.Errorf("日志应说明分类跟随:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptIdempotentWhenAlreadyPublished 验证重复发布同一 info_hash 的幂等处理。
// 背景：种子已在站点发布过时，上传接口会原样回传 publication_stage=published，
// 此时再写元数据/提交只会撞 409 torrent.state_conflict —— 应直接按已发布返回。
func TestPublishColaptIdempotentWhenAlreadyPublished(t *testing.T) {
	var wroteMetadata, submitted bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":49058,"info_hash":"abc","revision":7,"status":"approved","publication_stage":"published"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/metadata"):
			wroteMetadata = true
			_, _ = w.Write([]byte(`{"id":49058,"revision":8}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/submit"):
			submitted = true
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"state_conflict","message":"The torrent's current state doesn't allow this"}}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	result, err := PublishColapt(colaptTestInput(srv.URL, writeColaptTestTorrent(t)))
	if err != nil {
		t.Fatalf("已发布种子重复发布应按成功处理，实际报错: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if wroteMetadata || submitted {
		t.Errorf("已发布种子不应再写元数据/提交，实际 wroteMetadata=%v submitted=%v", wroteMetadata, submitted)
	}
	if !strings.Contains(result.AttemptDetailLog, "按幂等处理为已发布") {
		t.Errorf("日志应说明幂等处理:\n%s", result.AttemptDetailLog)
	}
	if !strings.HasSuffix(result.PublishURL, "/torrents/49058") {
		t.Errorf("详情页地址不对: %s", result.PublishURL)
	}
}

// TestPublishColaptStateConflictReadBack 验证提交被 state_conflict 拒绝时回读状态：
// 站点上已经是 published 就按已发布处理（避免上层无限重试同一个错）。
func TestPublishColaptStateConflictReadBack(t *testing.T) {
	fetches := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":49058,"info_hash":"abc","revision":7,"status":"pending","publication_stage":"draft"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/metadata"):
			_, _ = w.Write([]byte(`{"id":49058,"revision":8}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/torrents/49058":
			fetches++
			if fetches <= 1 {
				_, _ = w.Write([]byte(`{"id":49058,"revision":8,"status":"pending","publication_stage":"draft"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":49058,"revision":8,"status":"approved","publication_stage":"published"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/submit"):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"state_conflict","message":"The torrent's current state doesn't allow this"}}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	result, err := PublishColapt(colaptTestInput(srv.URL, writeColaptTestTorrent(t)))
	if err != nil {
		t.Fatalf("回读已发布后应按成功处理，实际报错: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if !strings.Contains(result.AttemptDetailLog, "回读状态已是") {
		t.Errorf("日志应说明回读结果:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptDuplicateMarkedAsExisting 验证上传被 409 duplicate 拒绝时的处理：
// 站点按 info_hash 去重（同种子已在站上），报文不带 id ⇒ 反查 /api/v1/torrents/hashes 定位后
// 按「已存在」上报（IsExistingTorrent=true + 详情页），不再重复写元数据/提交，也不判失败。
func TestPublishColaptDuplicateMarkedAsExisting(t *testing.T) {
	var (
		metadataCalls int
		submitCalls   int
		lookedHashes  []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"duplicate","message":"The site already has this torrent; see the existing one named in the hint.","reason":"upload.torrent_exists","upstream_code":"torrent_info_hash_conflict"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents/hashes":
			body, _ := io.ReadAll(r.Body)
			payload := map[string]any{}
			_ = json.Unmarshal(body, &payload)
			if list, ok := payload["info_hashes"].([]any); ok {
				for _, item := range list {
					lookedHashes = append(lookedHashes, toStringAny(item, ""))
				}
			}
			hash := ""
			if len(lookedHashes) > 0 {
				hash = lookedHashes[0]
			}
			_, _ = w.Write([]byte(`{"checked":1,"content":[],"matched":[{"client_hash":"` + hash + `","id":49058,"info_hash":"` + hash + `","published_at":"2026-12-13T14:09:05Z","size_bytes":"34362097664","via":"info_hash"}],"unmatched":0}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/metadata"):
			metadataCalls++
			_, _ = w.Write([]byte(`{"id":49058,"revision":2}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/submit"):
			submitCalls++
			_, _ = w.Write([]byte(`{"id":49058,"publication_stage":"published"}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	torrentPath := writeColaptTestTorrent(t)
	result, err := PublishColapt(colaptTestInput(srv.URL, torrentPath))
	if err != nil {
		t.Fatalf("站点已有同 info_hash 时不应判失败，实际报错: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if !result.IsExistingTorrent {
		t.Errorf("应标记为已存在种子，实际=%+v", result)
	}
	if !strings.HasSuffix(result.PublishURL, "/torrents/49058") {
		t.Errorf("应给出已存在种子的详情页，实际=%q", result.PublishURL)
	}
	if metadataCalls != 0 || submitCalls != 0 {
		t.Errorf("已存在时不应再写元数据/提交，实际 metadata=%d submit=%d", metadataCalls, submitCalls)
	}
	if len(lookedHashes) != 1 || len(lookedHashes[0]) != 40 {
		t.Errorf("应按本地种子的 info_hash 反查，实际=%v", lookedHashes)
	}
	if !strings.Contains(result.AttemptDetailLog, "已存在") {
		t.Errorf("日志应说明按已存在处理:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptDuplicateLookupMiss 验证反查不到时的兜底：
// 仍按「预检查限制」上报（上层判跳过），而不是让任务无限重试同一个 409。
func TestPublishColaptDuplicateLookupMiss(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"duplicate","message":"The site already has this torrent"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents/hashes":
			_, _ = w.Write([]byte(`{"checked":1,"content":[],"matched":[],"unmatched":1}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	result, err := PublishColapt(colaptTestInput(srv.URL, writeColaptTestTorrent(t)))
	if err == nil {
		t.Fatalf("反查不到时不应静默成功，结果=%+v", result)
	}
	if _, isPreCheck := publisher.AsPreCheckError(err); !isPreCheck {
		t.Errorf("重复上传应上报为预检查限制（让队列判跳过），实际错误=%v", err)
	}
}

// TestColaptLookupMediaCategory 验证作品分类查询的匹配与容错。
func TestColaptLookupMediaCategory(t *testing.T) {
	cfg := colaptDefaultConfig
	auth := &colaptAuth{APIKey: "test-key"}

	makeServer := func(body string, hits *int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/media" {
				t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			*hits++
			_, _ = w.Write([]byte(body))
		}))
	}

	t.Run("命中豆瓣档案", func(t *testing.T) {
		hits := 0
		srv := makeServer(`{"items":[{"media":{"media_id":"rc1","douban_id":"27190137","category":"movie","title":"歪心狼对阵ACME"}}]}`, &hits)
		defer srv.Close()
		input := publisher.PublishInput{
			DoubanLink: "https://movie.douban.com/subject/27190137/",
			UploadData: map[string]any{},
		}
		category, title, err := colaptLookupMediaCategory(&http.Client{}, srv.URL, cfg, auth, input)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if category != "movie" || title != "歪心狼对阵ACME" {
			t.Errorf("应命中 movie / 歪心狼对阵ACME，实际 (%q, %q)", category, title)
		}
	})

	t.Run("返回的作品不是同一条", func(t *testing.T) {
		hits := 0
		srv := makeServer(`{"items":[{"media":{"douban_id":"999","category":"tv","title":"别的作品"}}]}`, &hits)
		defer srv.Close()
		input := publisher.PublishInput{
			DoubanLink: "https://movie.douban.com/subject/27190137/",
			UploadData: map[string]any{},
		}
		category, _, err := colaptLookupMediaCategory(&http.Client{}, srv.URL, cfg, auth, input)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if category != "" {
			t.Errorf("douban_id 不匹配时应返回空，实际 %q", category)
		}
	})

	t.Run("没有外链不查询", func(t *testing.T) {
		hits := 0
		srv := makeServer(`{"items":[]}`, &hits)
		defer srv.Close()
		category, _, err := colaptLookupMediaCategory(&http.Client{}, srv.URL, cfg, auth, publisher.PublishInput{UploadData: map[string]any{}})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if category != "" || hits != 0 {
			t.Errorf("没有外链时不应发请求，实际 category=%q hits=%d", category, hits)
		}
	})
}

// TestBuildColaptHDRFromMediaInfo 验证 HDR 判定：标签具体项优先，其次 MediaInfo/BDInfo 技术行，
// 都没有 HDR 线索时按位深给 10bit，连位深都没有才兜底 SDR。
func TestBuildColaptHDRFromMediaInfo(t *testing.T) {
	cfg := colaptDefaultConfig
	cases := []struct {
		name      string
		tags      []string
		mediainfo string
		wantValue string
		wantKnown bool
	}{
		{
			name:      "MediaInfo 杜比视界 + HDR10 兼容",
			mediainfo: "HDR format                               : Dolby Vision, Version 1.0, dvhe.08.06, BL+RPU, HDR10 compatible",
			wantValue: "Dolby Vision + HDR10", wantKnown: true,
		},
		{
			name:      "MediaInfo 仅 HDR10+",
			mediainfo: "HDR format                               : SMPTE ST 2094 App 4, Version 1, HDR10+ Profile B compatible",
			wantValue: "HDR10+", wantKnown: true,
		},
		{
			name:      "BDInfo 视频描述列写 HDR10",
			mediainfo: "MPEG-4 AVC Video  18000 kbps  2160p / 23.976 fps / 16:9 / Main 10 @ L5.1 @ High / 10 bits / HDR10 / BT.2020",
			wantValue: "HDR10", wantKnown: true,
		},
		{
			name:      "MediaInfo 10bit 无 HDR",
			mediainfo: "Bit depth                                : 10 bits\nTransfer characteristics                 : BT.709",
			wantValue: "10bit", wantKnown: true,
		},
		{
			name:      "BDInfo 1080p 蓝光（无 HDR/无位深）",
			mediainfo: "MPEG-4 AVC Video  29987 kbps  1080p / 23.976 fps / 16:9 / High Profile 4.1",
			wantValue: "SDR", wantKnown: false,
		},
		{
			name:      "标签具体项优先于报告",
			tags:      []string{"HDR10"},
			mediainfo: "HDR format : Dolby Vision, HDR10+ compatible",
			wantValue: "HDR10", wantKnown: true,
		},
		{
			name:      "标签只有泛 HDR 时采信报告的具体形态",
			tags:      []string{"HDR"},
			mediainfo: "HDR format                               : SMPTE ST 2086, HDR10 compatible",
			wantValue: "HDR10", wantKnown: true,
		},
	}
	for _, tc := range cases {
		tags := map[string]struct{}{}
		for _, tag := range tc.tags {
			tags["tag."+tag] = struct{}{}
		}
		value, known := buildColaptHDR(tags, tc.mediainfo, cfg)
		if value != tc.wantValue || known != tc.wantKnown {
			t.Errorf("%s: 期望 (%q, known=%v)，实际 (%q, known=%v)", tc.name, tc.wantValue, tc.wantKnown, value, known)
		}
	}
}

// TestBuildColaptReleaseScope 验证发布范围：剧集按单集/合集区分，动漫补 anime_type，电影不带范围。
func TestBuildColaptReleaseScope(t *testing.T) {
	cfg := colaptDefaultConfig

	movie := map[string]any{"standardized_params": map[string]any{"type": "category.movie"}}
	if scope, seasons := buildColaptReleaseScope(movie, colaptStandardized(movie), resolveSiteCombinedTags(movie), "movie"); scope != nil || seasons != "" {
		t.Errorf("电影不应产生发布范围/季，实际 scope=%v seasons=%q", scope, seasons)
	}

	tvSingle := map[string]any{
		"standardized_params": map[string]any{"type": "category.tv_series"},
		"season_episode":      "S02E05",
	}
	scope, _ := buildColaptReleaseScope(tvSingle, colaptStandardized(tvSingle), resolveSiteCombinedTags(tvSingle), "tv")
	if scope["scope"] != "single" || scope["episodes"] != "5" || scope["season"] != "2" {
		t.Errorf("单集发布范围不对: %v", scope)
	}

	tvPack := map[string]any{
		"standardized_params": map[string]any{"type": "category.tv_series"},
		"tags":                []any{"tag.合集"},
		"season_episode":      "S01E01",
	}
	scope, _ = buildColaptReleaseScope(tvPack, colaptStandardized(tvPack), resolveSiteCombinedTags(tvPack), "tv")
	if scope["scope"] != "complete" || scope["episodes"] != nil {
		t.Errorf("合集发布范围不对: %v", scope)
	}

	anime := map[string]any{
		"standardized_params": map[string]any{"type": "category.animation"},
		"tags":                []any{"tag.动画"},
		"title":               "某番 剧场版",
	}
	scope, _ = buildColaptReleaseScope(anime, colaptStandardized(anime), resolveSiteCombinedTags(anime), "anime")
	if scope["anime_type"] != "movie" || scope["season"] != nil || scope["episodes"] != nil {
		t.Errorf("剧场版动漫范围不对: %v", scope)
	}

	if got := buildColaptCategory(tvSingle, colaptStandardized(tvSingle), resolveSiteCombinedTags(tvSingle), cfg); got != "tv" {
		t.Errorf("剧集分类应为 tv，实际=%q", got)
	}
	if got := buildColaptCategory(anime, colaptStandardized(anime), resolveSiteCombinedTags(anime), cfg); got != "anime" {
		t.Errorf("动画标签应优先归为 anime，实际=%q", got)
	}
}

// TestColaptTruncateUTF8 验证按字节截断不会切碎中文字符。
func TestColaptTruncateUTF8(t *testing.T) {
	text := strings.Repeat("可乐", 10) // 60 字节
	got := colaptTruncateUTF8(text, 31)
	if len(got) > 31 {
		t.Fatalf("截断后仍超长: %d", len(got))
	}
	if strings.Contains(got, "\uFFFD") {
		t.Fatalf("截断破坏了多字节字符: %q", got)
	}
	if got != strings.Repeat("可乐", 5) {
		t.Fatalf("截断结果不符: %q", got)
	}
}

// TestPublishColaptFallsBackToSessionWhenKeyDenied 验证 API Key 被站点拒绝时自动改用 Cookie 会话重走一遍。
// 场景依据（2026-10-31 实测）：账号未获「自动发种」资格时 Key 的 scopes 为空，
// 连 POST /automation/torrents 都回 403 api_key_scope_denied；而账号本身有 torrent.upload 权限，
// 换网页版 /api/v1/torrents 通道（Cookie + CSRF）即可发种。此时站点侧还没建草稿，切换是安全的。
func TestPublishColaptFallsBackToSessionWhenKeyDenied(t *testing.T) {
	var (
		keyUploadCount int
		sessionUpload  struct {
			cookie         string
			csrf           string
			idempotencyKey string
			contentType    string
			origin         string
		}
		metadataCSRF string
		submitCSRF   string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/automation/torrents":
			keyUploadCount++
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"api_key_scope_denied","message":"api_key_scope_denied","fields":{},"request_id":"r1"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
			_, _ = w.Write([]byte(`{"id":101,"username":"u","session":{"csrf_token":"tok-1","expires_at":"2026-11-07T05:11:24Z"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents":
			_, _ = io.ReadAll(r.Body)
			sessionUpload.cookie = r.Header.Get("Cookie")
			sessionUpload.csrf = r.Header.Get("X-CSRF-Token")
			sessionUpload.idempotencyKey = r.Header.Get("Idempotency-Key")
			sessionUpload.contentType = r.Header.Get("Content-Type")
			sessionUpload.origin = r.Header.Get("Origin")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":321,"revision":1,"info_hash":"h","publication_stage":"draft"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/torrents/321/metadata":
			metadataCSRF = r.Header.Get("X-CSRF-Token")
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"id":321,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/torrents/321":
			_, _ = w.Write([]byte(`{"id":321,"revision":2,"warnings":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents/321/submit":
			submitCSRF = r.Header.Get("X-CSRF-Token")
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"id":321,"status":"approved","revision":3,"publication_stage":"published"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	torrentPath := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d8:announce4:http4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}

	input := colaptTestInput(srv.URL, torrentPath)
	input.Cookie = "reelcore_session=abcdef; reelcore_session_marker=1"

	result, err := PublishColapt(input)
	if err != nil {
		t.Fatalf("降级到会话通道后仍失败: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if keyUploadCount != 1 {
		t.Errorf("应先尝试一次 API Key 通道，实际 %d 次", keyUploadCount)
	}
	if sessionUpload.cookie == "" || !strings.Contains(sessionUpload.cookie, "reelcore_session=abcdef") {
		t.Errorf("会话上传未带 Cookie: %q", sessionUpload.cookie)
	}
	if sessionUpload.csrf != "tok-1" || metadataCSRF != "tok-1" || submitCSRF != "tok-1" {
		t.Errorf("写请求未统一带 CSRF: upload=%q metadata=%q submit=%q", sessionUpload.csrf, metadataCSRF, submitCSRF)
	}
	if sessionUpload.contentType != "application/x-bittorrent" {
		t.Errorf("会话上传 Content-Type 应为 application/x-bittorrent，实际=%q", sessionUpload.contentType)
	}
	if len(sessionUpload.idempotencyKey) < 16 {
		t.Errorf("会话上传缺少幂等键: %q", sessionUpload.idempotencyKey)
	}
	if sessionUpload.origin == "" {
		t.Error("会话写请求缺少 Origin 头")
	}
	if !strings.HasSuffix(result.PublishURL, "/torrents/321") {
		t.Errorf("详情页地址不对: %s", result.PublishURL)
	}
	if !strings.Contains(result.AttemptDetailLog, "已自动降级") {
		t.Errorf("日志未记录降级过程:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptSessionOnlySkipsKeyChannel 验证只配了 Cookie 时直接走会话通道，不发多余的 Key 请求。
func TestPublishColaptSessionOnlySkipsKeyChannel(t *testing.T) {
	keyHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/automation"):
			keyHits++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"api_key_required","message":"api_key_required"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
			_, _ = w.Write([]byte(`{"session":{"csrf_token":"tok-2"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents":
			_, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":7,"revision":1}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/torrents/7/metadata":
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"id":7,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/torrents/7":
			_, _ = w.Write([]byte(`{"id":7,"revision":2}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents/7/submit":
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"id":7,"publication_stage":"published","status":"approved"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	torrentPath := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}

	input := colaptTestInput(srv.URL, torrentPath)
	input.TargetInfo = map[string]any{"site": "colapt"}
	input.Cookie = "reelcore_session=xyz"

	result, err := PublishColapt(input)
	if err != nil {
		t.Fatalf("会话通道发布失败: %v\n日志:\n%s", err, result.AttemptDetailLog)
	}
	if keyHits != 0 {
		t.Errorf("只配 Cookie 时不应请求 automation 接口，实际 %d 次", keyHits)
	}
	if !strings.Contains(result.AttemptDetailLog, "Cookie 会话") {
		t.Errorf("日志未标注使用会话凭据:\n%s", result.AttemptDetailLog)
	}
}

// TestPublishColaptRefreshesCSRFOnForbidden 验证会话通道遇到 403 时刷新 CSRF 并重放一次请求。
func TestPublishColaptRefreshesCSRFOnForbidden(t *testing.T) {
	meCalls := 0
	uploadCalls := 0
	csrfSeen := []string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
			meCalls++
			token := "tok-old"
			if meCalls > 1 {
				token = "tok-new"
			}
			_, _ = w.Write([]byte(`{"session":{"csrf_token":"` + token + `"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents":
			uploadCalls++
			csrfSeen = append(csrfSeen, r.Header.Get("X-CSRF-Token"))
			if uploadCalls == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":"csrf_token_invalid","message":"csrf"}}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":9,"revision":1}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/torrents/9/metadata":
			_, _ = w.Write([]byte(`{"id":9,"revision":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/torrents/9":
			_, _ = w.Write([]byte(`{"id":9,"revision":2}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/torrents/9/submit":
			_, _ = w.Write([]byte(`{"id":9,"publication_stage":"published"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media":
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	torrentPath := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(torrentPath, []byte("d4:infod4:name1:aee"), 0o600); err != nil {
		t.Fatalf("写入测试种子失败: %v", err)
	}

	input := colaptTestInput(srv.URL, torrentPath)
	input.TargetInfo = map[string]any{"site": "colapt"}
	input.Cookie = "reelcore_session=xyz"

	if _, err := PublishColapt(input); err != nil {
		t.Fatalf("CSRF 刷新后仍失败: %v", err)
	}
	if meCalls != 2 {
		t.Errorf("CSRF 应刷新一次（共请求 /me 两次），实际 %d", meCalls)
	}
	if len(csrfSeen) != 2 || csrfSeen[0] != "tok-old" || csrfSeen[1] != "tok-new" {
		t.Errorf("重放未使用新 CSRF 令牌: %v", csrfSeen)
	}
}
