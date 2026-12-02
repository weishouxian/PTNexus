package repair

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 海报下载只保留原图一个候选：历史遗留的代理包装地址要被还原，且不再追加 pt-nexus-proxy.* 兜底。
func TestBuildPosterDownloadCandidatesOnlyOriginal(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"普通地址原样返回", "https://image.tmdb.org/t/p/original/a.jpg", "https://image.tmdb.org/t/p/original/a.jpg"},
		{"dpdns 包装还原", "http://pt-nexus-proxy.sqing33.dpdns.org/https://image.tmdb.org/t/p/original/a.jpg", "https://image.tmdb.org/t/p/original/a.jpg"},
		{"workers 包装还原", "http://pt-nexus-proxy.1395251710.workers.dev/https://img1.doubanio.com/view/photo/a.jpg", "https://img1.doubanio.com/view/photo/a.jpg"},
	}
	for _, tc := range cases {
		got := buildPosterDownloadCandidates(tc.in)
		if len(got) != 1 {
			t.Fatalf("%s: 候选数量应为 1，实际 %d（%v）", tc.name, len(got), got)
		}
		if got[0] != tc.want {
			t.Fatalf("%s: 候选应为 %s，实际 %s", tc.name, tc.want, got[0])
		}
	}

	if got := buildPosterDownloadCandidates("   "); len(got) != 0 {
		t.Fatalf("空地址应返回空候选，实际 %v", got)
	}
}

// 原图下载失败时，错误文案必须以「原图下载失败」开头并带状态码，前端直接展示在海报链接下方。
func TestTransferRemoteImageToPixhostDownloadFailureReason(t *testing.T) {
	cases := []struct {
		status   int
		contains []string
	}{
		{http.StatusTeapot, []string{"原图下载失败", "HTTP 418", "图床防盗链拒绝"}},
		{http.StatusForbidden, []string{"原图下载失败", "HTTP 403"}},
		{http.StatusNotFound, []string{"原图下载失败", "HTTP 404", "图片已失效"}},
	}
	for _, tc := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte("not an image"))
		}))

		_, err := TransferRemoteImageToPixhost(server.URL + "/poster.jpg")
		server.Close()

		if err == nil {
			t.Fatalf("状态码 %d 应返回错误", tc.status)
		}
		for _, want := range tc.contains {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("状态码 %d 的错误文案 %q 应包含 %q", tc.status, err.Error(), want)
			}
		}
		if strings.Contains(err.Error(), "candidate=") {
			t.Fatalf("错误文案不应把候选/重试细节放在前面：%q", err.Error())
		}
	}
}

// 海报转存失败后，回退文案要保留原始链接并带上失败原因。
func TestNormalizePosterURLForPixhostKeepsReasonOnDownloadFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer server.Close()

	source := server.URL + "/poster.jpg"
	normalized, warning := normalizePosterURLForPixhost(source, DefaultPixhostUploadConfig())
	if normalized != source {
		t.Fatalf("转存失败应保留原始链接，实际 %s", normalized)
	}
	for _, want := range []string{"海报转存 Pixhost 失败", "原图下载失败", "HTTP 418"} {
		if !strings.Contains(warning, want) {
			t.Fatalf("回退提示 %q 应包含 %q", warning, want)
		}
	}
}
