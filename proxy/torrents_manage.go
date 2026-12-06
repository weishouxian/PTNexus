package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// addTagsRequest 是主程序经盒子代理给已有任务补标签的请求体。
// 与删除/加种一样，downloader.host 由主程序换成代理本机的 127.0.0.1:<qB 端口>。
type addTagsRequest struct {
	Downloader DownloaderConfig `json:"downloader"`
	Hashes     []string         `json:"hashes"`
	Tags       []string         `json:"tags"`
}

// setLocationRequest 是主程序经盒子代理更改任务保存路径的请求体。
type setLocationRequest struct {
	Downloader DownloaderConfig `json:"downloader"`
	Hashes     []string         `json:"hashes"`
	Location   string           `json:"location"`
}

// addTagsHandler 让主程序经盒子代理给远程 qB 的已有任务补标签。
// 参数/返回：POST /api/torrents/add-tags，返回 {success, message}。
// 失败场景：方法不对 / 请求体非法 / hashes 或 tags 为空返回 4xx；代理登录或 qB 请求失败返回 502。
// 副作用：会修改远程 qBittorrent 上任务的标签。
func addTagsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, map[string]any{"success": false, "message": "only POST is supported"})
		return
	}

	var req addTagsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
		return
	}

	hashes := compactNonEmpty(req.Hashes)
	if len(hashes) == 0 {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "hashes cannot be empty"})
		return
	}
	tags := compactNonEmpty(req.Tags)
	if len(tags) == 0 {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "tags cannot be empty"})
		return
	}

	client, ok := requireQBClient(w, r, req.Downloader)
	if !ok {
		return
	}

	form := url.Values{}
	form.Set("hashes", strings.Join(hashes, "|"))
	form.Set("tags", strings.Join(tags, ","))
	if _, err := client.PostForm("torrents/addTags", form); err != nil {
		writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
		return
	}
	writeJSONResponse(w, r, http.StatusOK, map[string]any{"success": true, "message": "tags applied"})
}

// setLocationHandler 让主程序经盒子代理更改远程 qB 任务的保存路径。
// 参数/返回：POST /api/torrents/set-location，返回 {success, message}。
// 失败场景：方法不对 / 请求体非法 / hashes 或 location 为空返回 4xx；代理登录或 qB 请求失败返回 502。
// 副作用：远程 qBittorrent 会移动任务文件到新目录。
func setLocationHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, map[string]any{"success": false, "message": "only POST is supported"})
		return
	}

	var req setLocationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid JSON: " + err.Error()})
		return
	}

	hashes := compactNonEmpty(req.Hashes)
	if len(hashes) == 0 {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "hashes cannot be empty"})
		return
	}
	location := strings.TrimSpace(req.Location)
	if location == "" {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "location cannot be empty"})
		return
	}

	client, ok := requireQBClient(w, r, req.Downloader)
	if !ok {
		return
	}

	form := url.Values{}
	form.Set("hashes", strings.Join(hashes, "|"))
	form.Set("location", location)
	if _, err := client.PostForm("torrents/setLocation", form); err != nil {
		writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
		return
	}
	writeJSONResponse(w, r, http.StatusOK, map[string]any{"success": true, "message": "location updated"})
}

// requireQBClient 校验下载器类型并返回已登录的 qB 客户端。
// 参数/返回：校验/登录失败时已经写好响应并返回 ok=false，调用方直接 return 即可。
// 失败场景：类型不是 qbittorrent、登录失败。
// 副作用：可能向 qB 发起一次登录请求。
func requireQBClient(w http.ResponseWriter, r *http.Request, cfg DownloaderConfig) (*qbHTTPClient, bool) {
	if strings.ToLower(strings.TrimSpace(cfg.Type)) != "qbittorrent" {
		writeJSONResponse(w, r, http.StatusBadRequest, map[string]any{"success": false, "message": "only qbittorrent is supported"})
		return nil, false
	}
	client, err := getLoggedInQBClient(cfg.Host, cfg.Username, cfg.Password)
	if err != nil {
		writeJSONResponse(w, r, http.StatusBadGateway, map[string]any{"success": false, "message": err.Error()})
		return nil, false
	}
	return client, true
}

// compactNonEmpty 去掉空白项并保持原顺序（hash / tag 列表都适用）。
func compactNonEmpty(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
