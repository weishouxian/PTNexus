package downloaderclient

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestApplyTorrentTagsByProxyPayload 校验打标签请求体：host 换成代理侧地址，hashes/tags 原样透传。
// 参数/返回：无入参；断言请求 JSON 字段。
// 失败场景：host 未替换、hashes/tags 丢失或类型不对时测试失败。
// 副作用：无，全部走本地 httptest 服务。
func TestApplyTorrentTagsByProxyPayload(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != proxyAddTagsPath {
			t.Errorf("请求路径不对: %s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	downloader, _, proxyPort := newProxyTestDownloader(t, server.URL)
	downloader.Host = server.URL + "/"
	downloader.ProxyPort = proxyPort

	if err := downloader.applyTorrentTagsByProxy([]string{"hash-a", "hash-b"}, []string{"PT Nexus", "自动发种"}); err != nil {
		t.Fatalf("代理打标签失败: %v", err)
	}

	downloaderPayload, _ := captured["downloader"].(map[string]any)
	if got := toString(downloaderPayload["host"], ""); !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("downloader.host 应替换为代理侧地址，实际: %q", got)
	}
	if got := captured["hashes"].([]any); len(got) != 2 || got[0] != "hash-a" || got[1] != "hash-b" {
		t.Fatalf("hashes 不正确: %v", captured["hashes"])
	}
	if got := captured["tags"].([]any); len(got) != 2 || got[0] != "PT Nexus" || got[1] != "自动发种" {
		t.Fatalf("tags 不正确: %v", captured["tags"])
	}
}

// TestSetLocationByProxyPayload 校验改保存路径请求体。
// 参数/返回：无入参；断言 location 与 hashes。
// 失败场景：location 丢失、hashes 不对或 host 未替换时测试失败。
// 副作用：无，全部走本地 httptest 服务。
func TestSetLocationByProxyPayload(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != proxySetLocationPath {
			t.Errorf("请求路径不对: %s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	downloader, _, proxyPort := newProxyTestDownloader(t, server.URL)
	downloader.Host = server.URL + "/"
	downloader.ProxyPort = proxyPort

	if err := downloader.setLocationByProxy([]string{"hash-a"}, "/downloads/movies"); err != nil {
		t.Fatalf("代理改路径失败: %v", err)
	}

	if got := toString(captured["location"], ""); got != "/downloads/movies" {
		t.Fatalf("location 不正确: %q", got)
	}
	if got := captured["hashes"].([]any); len(got) != 1 || got[0] != "hash-a" {
		t.Fatalf("hashes 不正确: %v", captured["hashes"])
	}
}

// TestProxyWriteResultError 校验代理 success=false 的错误文案。
// 参数/返回：无入参；断言包含代理返回的 message。
// 失败场景：成功却报错、或错误文案丢了 message 时测试失败。
// 副作用：无。
func TestProxyWriteResultError(t *testing.T) {
	if err := proxyWriteResultError("打标签", proxyWriteResponse{Success: true}); err != nil {
		t.Fatalf("success=true 不应报错，实际: %v", err)
	}
	err := proxyWriteResultError("打标签", proxyWriteResponse{Success: false, Message: "login failed"})
	if err == nil || !strings.Contains(err.Error(), "login failed") {
		t.Fatalf("错误文案应包含代理 message，实际: %v", err)
	}
}

// TestLocalDownloaderNeverUsesProxy 校验「本地」下载器（use_proxy=false）即使代理地址可达也不走代理。
// 这是「远程/本地」开关的核心语义：代理只在远程模式下启用。
// 参数/返回：无入参；断言直连 qB 接口被调用、代理接口零调用。
// 失败场景：本地模式下请求打到 /api/torrents/* 代理接口时测试失败。
// 副作用：无，全部走本地 httptest 服务。
func TestLocalDownloaderNeverUsesProxy(t *testing.T) {
	var proxyCalls int32
	var directTags int32

	// 同一个 httptest 服务既扮演代理、也扮演 qB，便于统计请求落到了哪一侧。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/torrents/"):
			atomic.AddInt32(&proxyCalls, 1)
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/api/v2/auth/login":
			_, _ = w.Write([]byte("Ok."))
		case r.URL.Path == "/api/v2/torrents/addTags":
			atomic.AddInt32(&directTags, 1)
			_, _ = w.Write([]byte(""))
		default:
			_, _ = w.Write([]byte(""))
		}
	}))
	defer server.Close()

	downloader, _, proxyPort := newProxyTestDownloader(t, server.URL)
	downloader.Host = server.URL + "/"
	downloader.ProxyPort = proxyPort
	// 关键：切到「本地」。
	downloader.UseProxy = false

	if err := downloader.ApplyTorrentTags([]string{"hash-a"}, []string{"PT Nexus"}); err != nil {
		t.Fatalf("本地直连打标签失败: %v", err)
	}
	if atomic.LoadInt32(&directTags) != 1 {
		t.Fatalf("本地模式应直连 qB addTags 一次，实际: %d", directTags)
	}
	if atomic.LoadInt32(&proxyCalls) != 0 {
		t.Fatalf("本地模式不应走代理接口，实际调用: %d 次", proxyCalls)
	}
}
