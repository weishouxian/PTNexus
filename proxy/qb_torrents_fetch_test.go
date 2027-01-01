package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sync/maindata 是拉全量种子的主路径：字段要能映射齐全（hash/name/size/progress/save_path/流传量），
// 并且必须带 rid=0（rid 非 0 时 qB 只回增量，同步会漏种子）。
func TestFetchQBTorrentsByMainData(t *testing.T) {
	var gotRid string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/sync/maindata" {
			http.NotFound(w, r)
			return
		}
		gotRid = r.URL.Query().Get("rid")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"rid": 42,
			"torrents": {
				"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {
					"name": "Some.Show.S01E01.2160p",
					"size": 4294967296,
					"progress": 0.5,
					"state": "downloading",
					"save_path": "/downloads",
					"tracker": "https://pt.example.org/announce",
					"uploaded": 1024,
					"downloaded": 2048,
					"ratio": 0.5,
					"infohash_v1": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
				},
				"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": {
					"name": "Another.Movie",
					"size": 1000,
					"progress": 1,
					"state": "stalledUP",
					"save_path": "/downloads/movie"
				}
			}
		}`))
	}))
	defer server.Close()

	client, err := newQBHTTPClient(server.URL)
	if err != nil {
		t.Fatalf("newQBHTTPClient: %v", err)
	}
	items, err := fetchQBTorrentsByMainData(client, "dl-1")
	if err != nil {
		t.Fatalf("fetchQBTorrentsByMainData: %v", err)
	}
	if gotRid != "0" {
		t.Fatalf("rid = %q, want 0（非 0 只回增量）", gotRid)
	}
	if len(items) != 2 {
		t.Fatalf("len = %d, want 2", len(items))
	}

	byName := map[string]NormalizedTorrent{}
	for _, item := range items {
		byName[item.Name] = item
	}
	first, ok := byName["Some.Show.S01E01.2160p"]
	if !ok {
		t.Fatalf("缺失第一个种子: %+v", items)
	}
	if first.Size != 4294967296 || first.Progress != 0.5 || first.SavePath != "/downloads" {
		t.Fatalf("字段映射不对: %+v", first)
	}
	if len(first.Trackers) != 1 || first.Trackers[0]["url"] != "https://pt.example.org/announce" {
		t.Fatalf("tracker 映射不对: %+v", first.Trackers)
	}
	if first.DownloaderID != "dl-1" {
		t.Fatalf("DownloaderID = %q", first.DownloaderID)
	}

	// 没有 infohash_v1 时退回 map key，否则种子会因为缺 hash 被丢掉。
	second, ok := byName["Another.Movie"]
	if !ok || second.Hash != strings.Repeat("b", 40) {
		t.Fatalf("hash 退路不对: %+v", second)
	}
}

// sync/maindata 挂了要能退回 torrents/info，避免整轮同步失败。
func TestFetchQBAllTorrentsFallsBackToInfo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/sync/maindata":
			http.Error(w, "boom", http.StatusInternalServerError)
		case "/api/v2/torrents/info":
			_, _ = w.Write([]byte(`[{"hash":"cccc","name":"From.Info","size":10,"progress":1,"state":"stalledUP","save_path":"/d"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := newQBHTTPClient(server.URL)
	if err != nil {
		t.Fatalf("newQBHTTPClient: %v", err)
	}
	items, err := fetchQBAllTorrents(client, "dl-2")
	if err != nil {
		t.Fatalf("fetchQBAllTorrents: %v", err)
	}
	if len(items) != 1 || items[0].Name != "From.Info" {
		t.Fatalf("回退结果不对: %+v", items)
	}
}

// comment 按 hash 永久缓存、tracker 带 TTL：第二次同步不应再为已缓存的种子发请求，
// 否则每 30 分钟一轮的同步在大种子量下载器上依旧会堆积几万次往返。
func TestEnrichQBAllTorrentsCachesByHash(t *testing.T) {
	var propsHits, trackersHits int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/torrents/properties":
			atomic.AddInt64(&propsHits, 1)
			_, _ = w.Write([]byte(`{"comment":"https://pt.example.org/details.php?id=9"}`))
		case "/api/v2/torrents/trackers":
			atomic.AddInt64(&trackersHits, 1)
			_, _ = w.Write([]byte(`[{"url":"https://pt.example.org/announce","status":2,"tier":0,"num_peers":3}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := newQBHTTPClient(server.URL)
	if err != nil {
		t.Fatalf("newQBHTTPClient: %v", err)
	}

	items := []NormalizedTorrent{{Hash: "dddd", Name: "X"}}
	enrichQBAllTorrents(client, items, true, true)
	if items[0].Comment == "" || len(items[0].Trackers) == 0 {
		t.Fatalf("首次补全失败: %+v", items[0])
	}
	if getCount(&propsHits) != 1 || getCount(&trackersHits) != 1 {
		t.Fatalf("首次请求次数 properties=%d trackers=%d", getCount(&propsHits), getCount(&trackersHits))
	}

	// tracker 缓存命中后应直接复用，不再发请求。
	second := []NormalizedTorrent{{Hash: "dddd", Name: "X"}}
	enrichQBAllTorrents(client, second, true, true)
	if getCount(&propsHits) != 1 || getCount(&trackersHits) != 1 {
		t.Fatalf("缓存未生效 properties=%d trackers=%d", getCount(&propsHits), getCount(&trackersHits))
	}
	if second[0].Comment != items[0].Comment || len(second[0].Trackers) != 1 {
		t.Fatalf("缓存回填不完整: %+v", second[0])
	}
}

// enrich 结果要能正常序列化成 /api/torrents/all 的响应（trackers 是 []map[string]string）。
func TestNormalizedInfoJSONShape(t *testing.T) {
	item := NormalizedTorrent{
		Hash:     "eeee",
		Name:     "X",
		Comment:  "https://pt.example.org/details.php?id=1",
		Trackers: []map[string]string{{"url": "https://pt.example.org/announce"}},
	}
	payload := NormalizedInfo{
		Hash: item.Hash, Name: item.Name, Comment: item.Comment, Trackers: item.Trackers,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(body), `"trackers":[{"url":"https://pt.example.org/announce"}]`) {
		t.Fatalf("JSON 结构不对: %s", body)
	}
}

func getCount(v *int64) int64 {
	return atomic.LoadInt64(v)
}

// tracker 缓存 TTL 必须远大于同步周期，并且带确定性抖动（同 key 结果稳定、落在 ±jitter 内）。
// 之前固定 30 分钟 = 同步周期，导致每轮同步的全量 tracker 缓存都判过期，又退化为逐条请求。
func TestTrackerCacheTTLIsJittered(t *testing.T) {
	if qbTrackerCacheTTL <= time.Hour {
		t.Fatalf("tracker TTL 应远大于同步周期，实际 %s", qbTrackerCacheTTL)
	}
	lo, hi := qbTrackerCacheTTL-qbTrackerCacheJitter, qbTrackerCacheTTL+qbTrackerCacheJitter
	distinct := map[time.Duration]struct{}{}
	for _, key := range []string{"a", "b", "http://127.0.0.1:8081|0123456789abcdef", "http://127.0.0.1:8080|abcdef0123456789"} {
		got := qbTrackerCacheTTLFor(key)
		if got < lo || got > hi {
			t.Fatalf("%s => %s 超出 [%s,%s]", key, got, lo, hi)
		}
		if again := qbTrackerCacheTTLFor(key); again != got {
			t.Fatalf("%s 抖动不稳定：%s vs %s", key, got, again)
		}
		distinct[got] = struct{}{}
	}
	if len(distinct) < 2 {
		t.Fatalf("抖动没有产生差异，所有 key 都是同一个 TTL")
	}
}

// content_path 必须从 maindata / torrents/info 一路透传到 /api/torrents/all，
// 且保留目录名尾随空格：控制端拿它当 BDInfo/MediaInfo 的真实路径，缺字段就会退化成 save_path+name 拼错路径。
func TestFetchQBTorrentsKeepsContentPath(t *testing.T) {
	contentPath := "/downloads/Ghosts -LuckWeb /Ghosts -LuckWeb.mkv"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/sync/maindata":
			_, _ = w.Write([]byte(`{"rid":1,"torrents":{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa":{"name":"Ghosts -LuckWeb","save_path":"/downloads","content_path":"` + contentPath + `","progress":1,"state":"stalledUP","size":100}}}`))
		case "/api/v2/torrents/info":
			_, _ = w.Write([]byte(`[{"hash":"bbbb","name":"Ghosts -LuckWeb","save_path":"/downloads","content_path":"` + contentPath + `","progress":1,"state":"stalledUP","size":100}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := newQBHTTPClient(server.URL)
	if err != nil {
		t.Fatalf("newQBHTTPClient: %v", err)
	}
	maindataItems, err := fetchQBTorrentsByMainData(client, "dl-1")
	if err != nil {
		t.Fatalf("fetchQBTorrentsByMainData: %v", err)
	}
	if len(maindataItems) != 1 || maindataItems[0].ContentPath != contentPath {
		t.Fatalf("maindata ContentPath = %+v, want %q", maindataItems, contentPath)
	}
	infoItems, err := fetchQBTorrentsByInfo(client, "dl-1")
	if err != nil {
		t.Fatalf("fetchQBTorrentsByInfo: %v", err)
	}
	if len(infoItems) != 1 || infoItems[0].ContentPath != contentPath {
		t.Fatalf("torrents/info ContentPath = %+v, want %q", infoItems, contentPath)
	}

	// 响应 JSON 里字段名必须是 content_path，控制端按这个 key 读。
	body, err := json.Marshal(NormalizedInfo{Hash: "h", Name: "n", SavePath: "/downloads", ContentPath: contentPath})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(body), `"content_path":"`+contentPath+`"`) {
		t.Fatalf("响应缺少 content_path: %s", body)
	}
}
