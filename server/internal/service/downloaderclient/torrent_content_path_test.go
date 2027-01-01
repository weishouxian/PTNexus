package downloaderclient

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// content_path 必须原样保留末尾空格：qB 上真实存在以空格结尾的种子目录，
// 裁剪后拼出的路径 stat 不到，会被误判成「路径不存在」。
func TestFetchTorrentsPreservesContentPathTrailingSpace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/stats/server" {
			_, _ = w.Write([]byte(`{"free_space":1}`))
			return
		}
		_, _ = w.Write([]byte(`[{"hash":"h1","name":"Movie -LuckWeb ","save_path":"/downloads","content_path":"/downloads/Movie -LuckWeb /Movie -LuckWeb.mkv","size":1,"progress":1,"state":"uploading"}]`))
	}))
	defer server.Close()

	port, err := strconv.Atoi(server.URL[strings.LastIndex(server.URL, ":")+1:])
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	items, err := proxyDownloaderFor(port).FetchTorrentsWithin(5 * time.Second)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items len = %d, want 1", len(items))
	}
	want := "/downloads/Movie -LuckWeb /Movie -LuckWeb.mkv"
	if items[0].ContentPath != want {
		t.Fatalf("ContentPath = %q, want %q", items[0].ContentPath, want)
	}
}

// LookupTorrentSnapshot 按 hash 命中时应返回带原始 content_path 的快照。
func TestLookupTorrentSnapshotByHash(t *testing.T) {
	InvalidateTorrentSnapshotCache()
	t.Cleanup(InvalidateTorrentSnapshotCache)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/stats/server" {
			_, _ = w.Write([]byte(`{"free_space":1}`))
			return
		}
		_, _ = w.Write([]byte(`[{"hash":"abc123","name":"Demo ","save_path":"/downloads","content_path":"/downloads/Demo /Demo.mkv","size":1,"progress":1,"state":"uploading"}]`))
	}))
	defer server.Close()

	port, err := strconv.Atoi(server.URL[strings.LastIndex(server.URL, ":")+1:])
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	snapshot, ok := proxyDownloaderFor(port).LookupTorrentSnapshot("ABC123", "")
	if !ok {
		t.Fatalf("LookupTorrentSnapshot() miss, want hit")
	}
	if snapshot.ContentPath != "/downloads/Demo /Demo.mkv" {
		t.Fatalf("ContentPath = %q", snapshot.ContentPath)
	}
}
