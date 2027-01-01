package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// normalizeQBBaseURL 统一下载器地址口径：补协议、去尾部斜杠，供缓存键与请求地址共用。
func normalizeQBBaseURL(baseURL string) (string, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return "", fmt.Errorf("downloader host is empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func newQBHTTPClient(baseURL string) (*qbHTTPClient, error) {
	trimmed, err := normalizeQBBaseURL(baseURL)
	if err != nil {
		return nil, err
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}

	return &qbHTTPClient{
		Client:  &http.Client{Jar: jar, Timeout: 180 * time.Second},
		BaseURL: trimmed,
	}, nil
}

// qbSession 缓存已登录的客户端。
// qB 的 WebUI 会话在一次登录后可复用；经盒子代理访问时每次登录要 0.7s 左右（跨机房 RTT），
// 删除、查列表这类高频操作会被重复登录拖慢。
type qbSession struct {
	client    *qbHTTPClient
	expiresAt time.Time
}

const (
	// qbSessionTTL 会话缓存有效期：qB 的 SID 默认一小时有效，这里保守取 5 分钟，
	// 到期后重新登录，避免继续使用已被 qB 重启作废的 cookie。
	qbSessionTTL = 5 * time.Minute
	// qbSessionSweepInterval 清理过期缓存的最小间隔，避免每个请求都全表扫描。
	qbSessionSweepInterval = 30 * time.Second
)

var (
	qbSessionMu      sync.Mutex
	qbSessionPool    = map[string]*qbSession{}
	qbSessionSweptAt time.Time
)

func qbSessionKey(baseURL, username string) string {
	return baseURL + "|" + strings.TrimSpace(username)
}

// sweepQBSessionsLocked 清理过期会话，避免下载器地址或账号变更后旧条目长期占内存。
func sweepQBSessionsLocked(now time.Time) {
	if now.Sub(qbSessionSweptAt) < qbSessionSweepInterval {
		return
	}
	qbSessionSweptAt = now
	for key, session := range qbSessionPool {
		if now.After(session.expiresAt) {
			delete(qbSessionPool, key)
		}
	}
}

// invalidateQBSession 丢弃指定会话，下次调用时重新登录（会话失效或凭证变更时使用）。
func invalidateQBSession(client *qbHTTPClient) {
	if client == nil || client.sessionKey == "" {
		return
	}
	qbSessionMu.Lock()
	defer qbSessionMu.Unlock()
	if current, ok := qbSessionPool[client.sessionKey]; ok && current.client == client {
		delete(qbSessionPool, client.sessionKey)
	}
}

// getLoggedInQBClient 返回已登录客户端：命中未过期会话直接复用，否则新建并登录后入池。
func getLoggedInQBClient(baseURL, username, password string) (*qbHTTPClient, error) {
	normalized, err := normalizeQBBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	key := qbSessionKey(normalized, username)

	now := time.Now()
	qbSessionMu.Lock()
	sweepQBSessionsLocked(now)
	if session, ok := qbSessionPool[key]; ok && now.Before(session.expiresAt) {
		client := session.client
		qbSessionMu.Unlock()
		return client, nil
	}
	qbSessionMu.Unlock()

	// 登录放在锁外：跨机房一次登录可能 0.7s，不应阻塞其它下载器的请求。
	client, err := newQBHTTPClient(normalized)
	if err != nil {
		return nil, err
	}
	if err := client.Login(username, password); err != nil {
		return nil, err
	}
	client.sessionKey = key
	client.username = username
	client.password = password

	qbSessionMu.Lock()
	qbSessionPool[key] = &qbSession{client: client, expiresAt: time.Now().Add(qbSessionTTL)}
	qbSessionMu.Unlock()
	return client, nil
}

// relogin 在 qB 返回 401/403（会话失效或重启）时重建会话，供 Get/PostForm 自动重试。
func (c *qbHTTPClient) relogin() error {
	if strings.TrimSpace(c.username) == "" {
		return fmt.Errorf("qB session expired and no credential cached")
	}
	invalidateQBSession(c)
	if err := c.Login(c.username, c.password); err != nil {
		return err
	}
	if c.sessionKey != "" {
		qbSessionMu.Lock()
		qbSessionPool[c.sessionKey] = &qbSession{client: c, expiresAt: time.Now().Add(qbSessionTTL)}
		qbSessionMu.Unlock()
	}
	return nil
}

// isAuthStatus 判断响应码是否表示会话失效。
func isAuthStatus(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden
}

// qbHTTPError 保留 qB 返回的原始状态码，供调用方按语义处理（例如删除时 404 视为幂等成功）。
type qbHTTPError struct {
	Method   string
	Endpoint string
	Code     int
	Body     string
}

func (e *qbHTTPError) Error() string {
	return fmt.Sprintf("qB %s %s failed: HTTP %d %s", e.Method, e.Endpoint, e.Code, e.Body)
}

// isQBNotFound 判断错误是否为 qB 的 404（目标不存在）。
func isQBNotFound(err error) bool {
	var httpErr *qbHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Code == http.StatusNotFound
	}
	return false
}

// doWithSession 执行一次请求；遇到 401/403 自动重登并重试一次，其余错误原样返回。
func (c *qbHTTPClient) doWithSession(method, endpoint string, params url.Values, form url.Values) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		var bodyReader io.Reader
		if form != nil {
			bodyReader = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequest(method, c.apiURL(endpoint, params), bodyReader)
		if err != nil {
			return nil, err
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}

		resp, err := c.Client.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if !isAuthStatus(resp.StatusCode) {
			if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
				return nil, &qbHTTPError{Method: method, Endpoint: endpoint, Code: resp.StatusCode, Body: strings.TrimSpace(string(body))}
			}
			return body, nil
		}
		// 会话失效：重登一次后重试；第二次仍然 401/403 说明凭证或权限有问题，直接暴露给调用方。
		if attempt > 0 {
			return nil, &qbHTTPError{Method: method, Endpoint: endpoint, Code: resp.StatusCode, Body: strings.TrimSpace(string(body))}
		}
		if err := c.relogin(); err != nil {
			return nil, err
		}
	}
}

func (c *qbHTTPClient) apiURL(endpoint string, params url.Values) string {
	endpoint = strings.TrimLeft(strings.TrimSpace(endpoint), "/")
	fullURL := c.BaseURL + "/api/v2/" + endpoint
	if params != nil && len(params) > 0 {
		fullURL += "?" + params.Encode()
	}
	return fullURL
}

func (c *qbHTTPClient) Login(username, password string) error {
	form := url.Values{}
	form.Set("username", username)
	form.Set("password", password)

	req, err := http.NewRequest(http.MethodPost, c.apiURL("auth/login", nil), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("qB login failed: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	// 与 qBittorrent 5.x 兼容：登录成功返回 204 No Content（空 body）
	if resp.StatusCode != http.StatusNoContent && !strings.Contains(strings.ToLower(string(body)), "ok") {
		return fmt.Errorf("qB login failed: %s", strings.TrimSpace(string(body)))
	}

	c.IsLoggedIn = true
	return nil
}

func (c *qbHTTPClient) Get(endpoint string, params url.Values) ([]byte, error) {
	return c.doWithSession(http.MethodGet, endpoint, params, nil)
}

func (c *qbHTTPClient) PostForm(endpoint string, data url.Values) ([]byte, error) {
	return c.doWithSession(http.MethodPost, endpoint, nil, data)
}

// PostMultipart 以 multipart 上传（加种时传种子文件用）。
// 参数/返回：build 每次调用都要返回一份全新的 body 与 Content-Type——会话失效重试时 body 已被读过。
// 失败场景：构造请求失败、网络错误、qB 返回非 2xx（重登后仍 401/403 也归到这里）。
// 副作用：会向 qB 发起一次 POST 请求，401/403 时先重登再重试一次。
func (c *qbHTTPClient) PostMultipart(endpoint string, build func() (*bytes.Buffer, string, error)) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		body, contentType, err := build()
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequest(http.MethodPost, c.apiURL(endpoint, nil), body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", contentType)

		resp, err := c.Client.Do(req)
		if err != nil {
			return nil, err
		}
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if !isAuthStatus(resp.StatusCode) {
			if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
				return nil, &qbHTTPError{Method: http.MethodPost, Endpoint: endpoint, Code: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
			}
			return respBody, nil
		}
		if attempt > 0 {
			return nil, &qbHTTPError{Method: http.MethodPost, Endpoint: endpoint, Code: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
		}
		if err := c.relogin(); err != nil {
			return nil, err
		}
	}
}

func formatTrackersForRaw(trackers []FlexibleTracker) []map[string]string {
	result := make([]map[string]string, 0, len(trackers))
	for _, tracker := range trackers {
		result = append(result, map[string]string{
			"url":         strings.TrimSpace(tracker.URL),
			"status":      fmt.Sprintf("%d", tracker.Status),
			"tier":        strings.TrimSpace(fmt.Sprint(tracker.Tier)),
			"num_peers":   fmt.Sprintf("%d", tracker.NumPeers),
			"num_seeds":   fmt.Sprintf("%d", tracker.NumSeeds),
			"num_leeches": fmt.Sprintf("%d", tracker.NumLeeches),
			"msg":         strings.TrimSpace(tracker.Msg),
		})
	}
	return result
}

// 逐种子补全 comment / trackers 的并发参数。
//
// 背景：qB 4.6 只有 torrents/properties、torrents/trackers 能拿到 comment 与完整 tracker 列表，
// 每条都要一次 HTTP 往返。串行跑 1714 条种子（含两轮请求）在负载高的盒子上要 300s 以上，
// 必然撞上主程序 5 分钟的同步硬超时——这正是「拉取下载器种子超时」的来源。
const (
	qbEnrichWorkers        = 12
	qbEnrichRequestTimeout = 15 * time.Second
	qbEnrichBudget         = 120 * time.Second
	// qbTrackerCacheTTL 必须明显长于主程序的同步周期（默认 30 分钟），否则每轮同步都恰好
	// 判为「过期」→ 又变成全量逐条请求。tracker 只有在种子里增删 tracker 时才变，取 6 小时。
	qbTrackerCacheTTL = 6 * time.Hour
	// qbTrackerCacheJitter 给 TTL 加 ±30 分钟抖动，避免同一批被同时写入的缓存集中在某一轮
	// 同时过期（否则每 6 小时必然有一次全量冷启动）。
	qbTrackerCacheJitter = 30 * time.Minute
)

type qbTrackerCacheEntry struct {
	items []map[string]string
	at    time.Time
}

var (
	// qbCommentCache 缓存 hash 对应的 comment：同一 hash 的 comment 在建种时就固定了，可以长期复用。
	qbCommentCache sync.Map // key: baseURL|hash -> string
	// qbTrackerCache 缓存 hash 的 tracker 列表，tracker 可能被追加，所以带 TTL。
	qbTrackerCache sync.Map // key: baseURL|hash -> qbTrackerCacheEntry
)

func qbEnrichCacheKey(client *qbHTTPClient, hash string) string {
	if client == nil {
		return hash
	}
	return client.BaseURL + "|" + strings.ToLower(strings.TrimSpace(hash))
}

// qbTrackerCacheTTLFor 返回某个缓存键的实际有效期（基础 TTL ± 抖动）。
// 抖动由键名哈希决定，同一 hash 每次算出的值一致，不会来回抖动。
func qbTrackerCacheTTLFor(key string) time.Duration {
	digest := fnv.New32a()
	_, _ = digest.Write([]byte(key))
	span := int64(2 * qbTrackerCacheJitter)
	return qbTrackerCacheTTL + time.Duration(int64(digest.Sum32())%span) - qbTrackerCacheJitter
}

func fetchTorrentsForDownloader(wg *sync.WaitGroup, config DownloaderConfig, includeComment, includeTrackers bool, resultsChan chan<- []NormalizedTorrent, errChan chan<- error) {
	defer wg.Done()
	if config.Type != "qbittorrent" {
		resultsChan <- []NormalizedTorrent{}
		return
	}

	client, err := getLoggedInQBClient(config.Host, config.Username, config.Password)
	if err != nil {
		errChan <- fmt.Errorf("[%s] login failed: %v", config.Host, err)
		return
	}

	normalizedList, err := fetchQBAllTorrents(client, config.ID)
	if err != nil {
		errChan <- fmt.Errorf("[%s] fetch torrents failed: %v", config.Host, err)
		return
	}

	if includeComment || includeTrackers {
		enrichQBAllTorrents(client, normalizedList, includeComment, includeTrackers)
	}

	var totalUploaded int64
	var totalDownloaded int64
	for i := range normalizedList {
		item := &normalizedList[i]
		if item.Downloaded <= 0 && item.Size > 0 && item.Progress > 0 {
			item.Downloaded = int64(float64(item.Size) * item.Progress)
		}
		if item.Ratio <= 0 && item.Downloaded > 0 {
			item.Ratio = float64(item.Uploaded) / float64(item.Downloaded)
		}
		totalUploaded += item.Uploaded
		totalDownloaded += item.Downloaded
	}

	log.Printf("fetched %d torrents from %s (uploaded=%.2f GB downloaded=%.2f GB)", len(normalizedList), config.Host, float64(totalUploaded)/1024/1024/1024, float64(totalDownloaded)/1024/1024/1024)
	resultsChan <- normalizedList
}

// fetchQBAllTorrents 优先用 sync/maindata 取全量快照，失败再退回 torrents/info。
//
// 为什么不用 torrents/info：qB 4.6 这个接口在大种子量下是重查询，实测 306 条要 29s、
// 1714 条要 150s 以上（每次同步都跑一遍），而 sync/maindata 是会话已维护好的快照，
// 同样 307 条只要 0.07s。两者字段覆盖度基本一致（maindata 还多给 content_path 与 tracker）。
func fetchQBAllTorrents(client *qbHTTPClient, downloaderID string) ([]NormalizedTorrent, error) {
	items, err := fetchQBTorrentsByMainData(client, downloaderID)
	if err == nil {
		return items, nil
	}
	log.Printf("sync/maindata 拉取失败，回退 torrents/info: %v", err)
	return fetchQBTorrentsByInfo(client, downloaderID)
}

// fetchQBTorrentsByMainData 用 sync/maindata?rid=0 一次拿全量种子（rid=0 表示要完整快照）。
func fetchQBTorrentsByMainData(client *qbHTTPClient, downloaderID string) ([]NormalizedTorrent, error) {
	params := url.Values{}
	params.Set("rid", "0")
	body, err := client.Get("sync/maindata", params)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Torrents map[string]map[string]any `json:"torrents"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse sync/maindata failed: %w", err)
	}
	if payload.Torrents == nil {
		return nil, fmt.Errorf("sync/maindata returned no torrents")
	}

	normalizedList := make([]NormalizedTorrent, 0, len(payload.Torrents))
	for hashKey, row := range payload.Torrents {
		hash := strings.TrimSpace(toStringAny(row["infohash_v1"], ""))
		if hash == "" {
			hash = strings.TrimSpace(hashKey)
		}
		name := strings.TrimSpace(toStringAny(row["name"], ""))
		if hash == "" || name == "" {
			continue
		}

		trackers := make([]map[string]string, 0, 1)
		if tracker := strings.TrimSpace(toStringAny(row["tracker"], "")); tracker != "" {
			trackers = append(trackers, map[string]string{"url": tracker})
		}

		normalizedList = append(normalizedList, NormalizedTorrent{
			Hash:     hash,
			Name:     name,
			Size:     toInt64Any(row["size"]),
			Progress: toFloat64Any(row["progress"]),
			State:    toStringAny(row["state"], ""),
			SavePath: strings.TrimSpace(toStringAny(row["save_path"], "")),
			// content_path 不做 TrimSpace：目录名可能以空格结尾，控制端要拿它原样拼真实路径。
			ContentPath:  toStringAny(row["content_path"], ""),
			Trackers:     trackers,
			Uploaded:     toInt64Any(row["uploaded"]),
			Downloaded:   toInt64Any(row["downloaded"]),
			Ratio:        toFloat64Any(row["ratio"]),
			DownloaderID: downloaderID,
		})
	}
	return normalizedList, nil
}

// fetchQBTorrentsByInfo 是 sync/maindata 不可用时的退路（老版本 qB 或接口异常）。
func fetchQBTorrentsByInfo(client *qbHTTPClient, downloaderID string) ([]NormalizedTorrent, error) {
	body, err := client.Get("torrents/info", nil)
	if err != nil {
		return nil, err
	}

	var torrents []QBTorrentInfo
	if err := json.Unmarshal(body, &torrents); err != nil {
		return nil, fmt.Errorf("parse torrents failed: %w", err)
	}

	normalizedList := make([]NormalizedTorrent, 0, len(torrents))
	for _, torrent := range torrents {
		normalizedList = append(normalizedList, NormalizedTorrent{
			Hash:         torrent.Hash,
			Name:         torrent.Name,
			Size:         torrent.Size,
			Progress:     torrent.Progress,
			State:        torrent.State,
			SavePath:     torrent.SavePath,
			ContentPath:  torrent.ContentPath,
			Uploaded:     torrent.Uploaded,
			Downloaded:   torrent.Downloaded,
			Ratio:        torrent.Ratio,
			DownloaderID: downloaderID,
		})
	}
	return normalizedList, nil
}

// enrichQBAllTorrents 并发补全 comment 与 tracker 列表。
//
// 策略：命中缓存的直接填；未命中的用 8 并发去 qB 取，整体受 qbEnrichBudget 约束。
// 预算耗尽时保留已填好的部分（缺 comment 只影响站点识别精度，不该让整轮同步失败）。
func enrichQBAllTorrents(client *qbHTTPClient, items []NormalizedTorrent, wantComment, wantTrackers bool) {
	if client == nil || len(items) == 0 || (!wantComment && !wantTrackers) {
		return
	}

	// 单独一份带短超时的客户端副本：properties/trackers 卡住时不该占用默认 180s 的连接超时。
	fast := *client
	fast.Client = &http.Client{Jar: client.Client.Jar, Timeout: qbEnrichRequestTimeout}

	needComment := make([]bool, len(items))
	needTrackers := make([]bool, len(items))
	startedAt := time.Now()
	deadline := startedAt.Add(qbEnrichBudget)

	pending := 0
	for i := range items {
		key := qbEnrichCacheKey(client, items[i].Hash)
		if wantComment && strings.TrimSpace(items[i].Comment) == "" {
			if cached, ok := qbCommentCache.Load(key); ok {
				items[i].Comment = cached.(string)
			} else {
				needComment[i] = true
			}
		}
		if wantTrackers {
			if cached, ok := qbTrackerCache.Load(key); ok {
				entry := cached.(qbTrackerCacheEntry)
				if time.Since(entry.at) < qbTrackerCacheTTLFor(key) {
					items[i].Trackers = entry.items
				} else {
					needTrackers[i] = true
				}
			} else {
				needTrackers[i] = true
			}
		}
		if needComment[i] || needTrackers[i] {
			pending++
		}
	}
	if pending == 0 {
		return
	}

	workers := qbEnrichWorkers
	if pending < workers {
		workers = pending
	}

	log.Printf("enrich torrents start total=%d pending=%d workers=%d budget=%s", len(items), pending, workers, qbEnrichBudget)

	indexes := make(chan int)
	var wg sync.WaitGroup
	var filledComment, filledTrackers, skipped int64
	var mu sync.Mutex

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range indexes {
				if time.Now().After(deadline) {
					mu.Lock()
					skipped++
					mu.Unlock()
					continue
				}

				item := &items[i]
				key := qbEnrichCacheKey(client, item.Hash)
				params := url.Values{}
				params.Set("hash", item.Hash)

				if needComment[i] {
					if body, err := fast.Get("torrents/properties", params); err == nil {
						var props struct {
							Comment string `json:"comment"`
						}
						if json.Unmarshal(body, &props) == nil {
							comment := strings.TrimSpace(props.Comment)
							if comment != "" {
								item.Comment = comment
								qbCommentCache.Store(key, comment)
								mu.Lock()
								filledComment++
								mu.Unlock()
							}
						}
					}
				}

				if needTrackers[i] {
					if body, err := fast.Get("torrents/trackers", params); err == nil {
						var trackers []FlexibleTracker
						if json.Unmarshal(body, &trackers) == nil {
							formatted := formatTrackersForRaw(trackers)
							item.Trackers = formatted
							qbTrackerCache.Store(key, qbTrackerCacheEntry{items: formatted, at: time.Now()})
							mu.Lock()
							filledTrackers++
							mu.Unlock()
						}
					}
				}
			}
		}()
	}

	for i := range items {
		if needComment[i] || needTrackers[i] {
			indexes <- i
		}
	}
	close(indexes)
	wg.Wait()

	log.Printf("enrich torrents done pending=%d comment=%d trackers=%d skipped=%d elapsed_ms=%d", pending, filledComment, filledTrackers, skipped, time.Since(startedAt).Milliseconds())
}

func fetchServerStatsForDownloader(wg *sync.WaitGroup, config DownloaderConfig, resultsChan chan<- ServerStats, errChan chan<- error) {
	defer wg.Done()
	if config.Type != "qbittorrent" {
		resultsChan <- ServerStats{DownloaderID: config.ID}
		return
	}

	client, err := getLoggedInQBClient(config.Host, config.Username, config.Password)
	if err != nil {
		errChan <- fmt.Errorf("[%s] login failed: %v", config.Host, err)
		return
	}

	body, err := client.Get("sync/maindata", nil)
	if err != nil {
		errChan <- fmt.Errorf("[%s] fetch stats failed: %v", config.Host, err)
		return
	}

	var mainData struct {
		ServerState struct {
			DlInfoSpeed     int64 `json:"dl_info_speed"`
			UpInfoSpeed     int64 `json:"up_info_speed"`
			AlltimeDL       int64 `json:"alltime_dl"`
			AlltimeUL       int64 `json:"alltime_ul"`
			FreeSpaceOnDisk int64 `json:"free_space_on_disk"`
		} `json:"server_state"`
	}
	if err := json.Unmarshal(body, &mainData); err != nil {
		errChan <- fmt.Errorf("[%s] parse stats failed: %v", config.Host, err)
		return
	}

	version := ""
	if versionBody, err := client.Get("app/version", nil); err == nil {
		version = strings.TrimSpace(string(versionBody))
	}

	resultsChan <- ServerStats{
		DownloaderID:  config.ID,
		DownloadSpeed: mainData.ServerState.DlInfoSpeed,
		UploadSpeed:   mainData.ServerState.UpInfoSpeed,
		TotalDownload: mainData.ServerState.AlltimeDL,
		TotalUpload:   mainData.ServerState.AlltimeUL,
		Version:       version,
		FreeSpace:     mainData.ServerState.FreeSpaceOnDisk,
	}
}

func allTorrentsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, map[string]any{"success": false, "message": "only POST is supported"})
		return
	}

	var req TorrentsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
		return
	}

	var wg sync.WaitGroup
	resultsChan := make(chan []NormalizedTorrent, len(req.Downloaders))
	errChan := make(chan error, len(req.Downloaders))

	for _, downloader := range req.Downloaders {
		wg.Add(1)
		go fetchTorrentsForDownloader(&wg, downloader, req.IncludeComment, req.IncludeTrackers, resultsChan, errChan)
	}
	wg.Wait()
	close(resultsChan)
	close(errChan)

	for err := range errChan {
		if err != nil {
			writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
			return
		}
	}

	items := make([]NormalizedInfo, 0)
	for list := range resultsChan {
		for _, item := range list {
			items = append(items, NormalizedInfo{
				Hash:         item.Hash,
				Name:         item.Name,
				Size:         item.Size,
				Progress:     item.Progress,
				State:        item.State,
				SavePath:     item.SavePath,
				ContentPath:  item.ContentPath,
				Comment:      item.Comment,
				Trackers:     item.Trackers,
				Uploaded:     item.Uploaded,
				Downloaded:   item.Downloaded,
				Ratio:        item.Ratio,
				DownloaderID: item.DownloaderID,
			})
		}
	}

	writeJSONResponse(w, r, http.StatusOK, items)
}

func deleteTorrentsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, map[string]any{"success": false, "message": "only POST is supported"})
		return
	}

	var req DeleteTorrentsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
		return
	}
	if strings.ToLower(strings.TrimSpace(req.Downloader.Type)) != "qbittorrent" {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "only qbittorrent is supported"})
		return
	}

	hashes := make([]string, 0, len(req.Hashes))
	for _, hash := range req.Hashes {
		if trimmed := strings.TrimSpace(hash); trimmed != "" {
			hashes = append(hashes, trimmed)
		}
	}
	if len(hashes) == 0 {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "hashes cannot be empty"})
		return
	}

	client, err := getLoggedInQBClient(req.Downloader.Host, req.Downloader.Username, req.Downloader.Password)
	if err != nil {
		writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
		return
	}

	form := url.Values{}
	form.Set("hashes", strings.Join(hashes, "|"))
	form.Set("deleteFiles", strconv.FormatBool(req.DeleteFiles))
	if _, err := client.PostForm("torrents/delete", form); err != nil {
		// qB 在 hashes 全部不存在时返回 404。删除本身是幂等操作，目标已不在就是期望结果，
		// 不能因此判定整批失败——否则库里残留、下载器上已清掉的记录永远删不掉。
		if isQBNotFound(err) {
			writeJSONResponse(w, r, http.StatusOK, map[string]any{"success": true, "message": "torrent already absent"})
			return
		}
		writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
		return
	}
	writeJSONResponse(w, r, http.StatusOK, map[string]any{"success": true, "message": "torrent deleted"})
}

func statsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, map[string]any{"success": false, "message": "only POST is supported"})
		return
	}

	var req struct {
		Downloaders []DownloaderConfig `json:"downloaders"`
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "failed to read request body: " + err.Error()})
		return
	}

	trimmedBody := bytes.TrimSpace(body)
	if len(trimmedBody) == 0 {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: empty request body"})
		return
	}

	if trimmedBody[0] == '[' {
		if err := json.Unmarshal(trimmedBody, &req.Downloaders); err != nil {
			writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
			return
		}
	} else if err := json.Unmarshal(trimmedBody, &req); err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
		return
	}

	var wg sync.WaitGroup
	resultsChan := make(chan ServerStats, len(req.Downloaders))
	errChan := make(chan error, len(req.Downloaders))

	for _, downloader := range req.Downloaders {
		wg.Add(1)
		go fetchServerStatsForDownloader(&wg, downloader, resultsChan, errChan)
	}
	wg.Wait()
	close(resultsChan)
	close(errChan)

	for err := range errChan {
		if err != nil {
			writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
			return
		}
	}

	stats := make([]ServerStats, 0, len(req.Downloaders))
	for item := range resultsChan {
		stats = append(stats, item)
	}
	writeJSONResponse(w, r, http.StatusOK, stats)
}

func uploadLimitBatchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, UploadLimitBatchResponse{Success: false})
		return
	}

	var req UploadLimitBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
		return
	}

	results := make([]UploadLimitResult, 0, len(req.Downloaders))
	for _, downloader := range req.Downloaders {
		result := UploadLimitResult{DownloaderID: downloader.ID}
		if downloader.Type != "qbittorrent" {
			result.Errors = append(result.Errors, fmt.Sprintf("unsupported downloader type: %s", downloader.Type))
			results = append(results, result)
			continue
		}

		client, err := getLoggedInQBClient(downloader.Host, downloader.Username, downloader.Password)
		if err != nil {
			result.Errors = append(result.Errors, err.Error())
			results = append(results, result)
			continue
		}

		for _, action := range downloader.Actions {
			hashes := make([]string, 0, len(action.TorrentIDs))
			for _, hash := range action.TorrentIDs {
				hash = strings.TrimSpace(hash)
				if hash != "" {
					hashes = append(hashes, hash)
				}
			}
			if len(hashes) == 0 {
				continue
			}

			form := url.Values{}
			form.Set("hashes", strings.Join(hashes, "|"))
			form.Set("limit", fmt.Sprintf("%d", action.LimitMBps*1024*1024))
			if _, err := client.PostForm("torrents/setUploadLimit", form); err != nil {
				result.Errors = append(result.Errors, err.Error())
				continue
			}

			result.AppliedGroups++
			result.AppliedTorrents += len(hashes)
		}

		results = append(results, result)
	}

	writeJSONResponse(w, r, http.StatusOK, UploadLimitBatchResponse{
		Success: true,
		Results: results,
	})
}
