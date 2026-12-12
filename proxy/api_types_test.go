package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func largeJSONPayload() map[string]any {
	items := make([]map[string]any, 0, 200)
	for i := 0; i < 200; i++ {
		items = append(items, map[string]any{
			"hash":   strings.Repeat("a", 40),
			"name":   strings.Repeat("Some.Torrent.Name.2160p.WEB-DL.", 3),
			"upload": i,
		})
	}
	return map[string]any{"torrents": items}
}

func TestWriteJSONResponseGzip(t *testing.T) {
	payload := largeJSONPayload()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/torrents/all", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	writeJSONResponse(rec, req, http.StatusOK, payload)

	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("应返回 gzip，实际 Content-Encoding=%q", got)
	}
	if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("应声明 Vary: Accept-Encoding，实际 %q", got)
	}
	reader, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("响应不是合法 gzip: %v", err)
	}
	plain, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("解压失败: %v", err)
	}
	if rec.Body.Len() >= len(plain) {
		t.Fatalf("压缩后反而没有变小: plain=%d gzip=%d", len(plain), rec.Body.Len())
	}
	if !bytes.Contains(plain, []byte(`"torrents"`)) {
		t.Fatalf("解压内容不是原 JSON: %s", string(plain[:80]))
	}
}

func TestWriteJSONResponsePlainWithoutGzipClient(t *testing.T) {
	payload := largeJSONPayload()

	for name, encoding := range map[string]string{"no header": "", "identity": "identity"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/torrents/all", nil)
		if encoding != "" {
			req.Header.Set("Accept-Encoding", encoding)
		}
		writeJSONResponse(rec, req, http.StatusOK, payload)

		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("%s: 不应压缩，实际 Content-Encoding=%q", name, got)
		}
		if !bytes.Contains(rec.Body.Bytes(), []byte(`"torrents"`)) {
			t.Fatalf("%s: 响应不是明文 JSON", name)
		}
	}
}

// 小响应（如 /api/health）压缩后反而更大，保持明文。
func TestWriteJSONResponseSkipsSmallPayload(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	writeJSONResponse(rec, req, http.StatusOK, map[string]string{"status": "ok"})

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("小响应不应压缩，实际 %q", got)
	}
	if !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("响应体异常: %s", rec.Body.String())
	}
}
