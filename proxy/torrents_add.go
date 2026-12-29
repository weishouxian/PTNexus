package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// AddTorrentRequest 是主程序经盒子代理加种时的 JSON 请求体（按 URL 加种）。
// 按文件加种走 multipart/form-data：downloader 字段放本结构里除 urls 以外的同名字段，
// 种子文件放在 torrent 文件域里。
type AddTorrentRequest struct {
	Downloader   DownloaderConfig `json:"downloader"`
	URLs         string           `json:"urls"`
	SavePath     string           `json:"savepath"`
	Paused       bool             `json:"paused"`
	SkipChecking bool             `json:"skip_checking"`
	Tags         string           `json:"tags"`
	Category     string           `json:"category"`
	UpLimit      int64            `json:"up_limit"`
}

// AddTorrentResponse 是加种结果。qB 用 HTTP 200 + 正文 "Fails." 表示业务拒绝
// （同 infohash 任务已存在、种子内容非法、保存路径无效等），这里用 Rejected 单独标出来，
// 让主程序能给出与直连一致的提示，而不是笼统的「代理返回异常」。
type AddTorrentResponse struct {
	Success  bool   `json:"success"`
	Message  string `json:"message"`
	Rejected bool   `json:"rejected,omitempty"`
}

// addTorrentMaxMemory 是 multipart 表单在内存里的上限：种子文件通常 < 10MB，留足余量。
const addTorrentMaxMemory = 64 << 20

// addTorrentHandler 让主程序经盒子代理把种子加进 qBittorrent。
// 参数/返回：POST /api/torrents/add，支持 JSON（urls）与 multipart（torrent 文件域）；返回 AddTorrentResponse。
// 失败场景：方法不对、请求体非法、下载器类型不支持返回 4xx；代理侧登录或 qB 请求失败返回 502。
// 副作用：会在远程 qBittorrent 上新增任务。
func addTorrentHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONResponse(w, r, http.StatusMethodNotAllowed, AddTorrentResponse{Success: false, Message: "only POST is supported"})
		return
	}

	req, fileBytes, fileName, err := parseAddTorrentRequest(r)
	if err != nil {
		writeJSONResponse(w, r, http.StatusBadRequest, AddTorrentResponse{Success: false, Message: err.Error()})
		return
	}
	if strings.ToLower(strings.TrimSpace(req.Downloader.Type)) != "qbittorrent" {
		writeJSONResponse(w, r, http.StatusBadRequest, AddTorrentResponse{Success: false, Message: "only qbittorrent is supported"})
		return
	}
	if len(fileBytes) == 0 && strings.TrimSpace(req.URLs) == "" {
		writeJSONResponse(w, r, http.StatusBadRequest, AddTorrentResponse{Success: false, Message: "urls or torrent file is required"})
		return
	}

	client, err := getLoggedInQBClient(req.Downloader.Host, req.Downloader.Username, req.Downloader.Password)
	if err != nil {
		writeJSONResponse(w, r, http.StatusBadGateway, AddTorrentResponse{Success: false, Message: err.Error()})
		return
	}

	var body []byte
	if len(fileBytes) > 0 {
		body, err = addTorrentFileToQB(client, fileBytes, fileName, req)
	} else {
		body, err = addTorrentURLToQB(client, req)
	}
	if err != nil {
		writeJSONResponse(w, r, http.StatusBadGateway, AddTorrentResponse{Success: false, Message: err.Error()})
		return
	}

	if isQBAddRejected(body) {
		writeJSONResponse(w, r, http.StatusOK, AddTorrentResponse{Success: false, Message: strings.TrimSpace(string(body)), Rejected: true})
		return
	}
	writeJSONResponse(w, r, http.StatusOK, AddTorrentResponse{Success: true, Message: "torrent added"})
}

// parseAddTorrentRequest 兼容 JSON 与 multipart 两种请求体。
// 参数/返回：返回解析出的请求、种子文件内容与文件名（JSON 请求时后两者为空）。
// 失败场景：JSON 解析失败、multipart 解析失败或 downloader 字段非法时返回错误。
// 副作用：会读取并解析请求体。
func parseAddTorrentRequest(r *http.Request) (AddTorrentRequest, []byte, string, error) {
	req := AddTorrentRequest{}
	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))

	if !strings.HasPrefix(contentType, "multipart/form-data") {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return req, nil, "", fmt.Errorf("invalid JSON: %v", err)
		}
		return req, nil, "", nil
	}

	if err := r.ParseMultipartForm(addTorrentMaxMemory); err != nil {
		return req, nil, "", fmt.Errorf("invalid multipart form: %v", err)
	}
	if raw := strings.TrimSpace(r.FormValue("downloader")); raw != "" {
		if err := json.Unmarshal([]byte(raw), &req.Downloader); err != nil {
			return req, nil, "", fmt.Errorf("invalid downloader field: %v", err)
		}
	}
	req.URLs = strings.TrimSpace(r.FormValue("urls"))
	req.SavePath = r.FormValue("savepath")
	req.Paused = toBoolAny(r.FormValue("paused"))
	req.SkipChecking = toBoolAny(r.FormValue("skip_checking"))
	req.Tags = r.FormValue("tags")
	req.Category = r.FormValue("category")
	req.UpLimit = toInt64Any(r.FormValue("up_limit"))

	file, header, err := r.FormFile("torrent")
	if err != nil {
		// 没有文件域时按 URL 加种处理，不视为错误。
		return req, nil, "", nil
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	if err != nil {
		return req, nil, "", fmt.Errorf("read torrent file failed: %v", err)
	}
	name := ""
	if header != nil {
		name = strings.TrimSpace(header.Filename)
	}
	return req, content, name, nil
}

// addTorrentURLToQB 让 qB 自己去下载种子 URL（与主程序直连时同一套参数）。
func addTorrentURLToQB(client *qbHTTPClient, req AddTorrentRequest) ([]byte, error) {
	form := url.Values{}
	form.Set("urls", strings.TrimSpace(req.URLs))
	applyAddTorrentForm(form, req)
	return client.PostForm("torrents/add", form)
}

// addTorrentFileToQB 把种子内容以 multipart 上传给 qB。
func addTorrentFileToQB(client *qbHTTPClient, content []byte, fileName string, req AddTorrentRequest) ([]byte, error) {
	if fileName == "" {
		fileName = "pt-nexus.torrent"
	}
	return client.PostMultipart("torrents/add", func() (*bytes.Buffer, string, error) {
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)
		part, err := writer.CreateFormFile("torrents", fileName)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(content); err != nil {
			return nil, "", err
		}
		if savePath := strings.TrimSpace(req.SavePath); savePath != "" {
			_ = writer.WriteField("savepath", savePath)
		}
		_ = writer.WriteField("paused", strconv.FormatBool(req.Paused))
		_ = writer.WriteField("skip_checking", strconv.FormatBool(req.SkipChecking))
		_ = writer.WriteField("seedMode", strconv.FormatBool(req.SkipChecking))
		if tags := strings.TrimSpace(req.Tags); tags != "" {
			_ = writer.WriteField("tags", tags)
		}
		if category := strings.TrimSpace(req.Category); category != "" {
			_ = writer.WriteField("category", category)
		}
		if req.UpLimit > 0 {
			_ = writer.WriteField("upLimit", strconv.FormatInt(req.UpLimit, 10))
		}
		if err := writer.Close(); err != nil {
			return nil, "", err
		}
		return body, writer.FormDataContentType(), nil
	})
}

// applyAddTorrentForm 把可选参数写进 URL 加种的表单（空值不传，避免覆盖 qB 默认行为）。
func applyAddTorrentForm(form url.Values, req AddTorrentRequest) {
	if savePath := strings.TrimSpace(req.SavePath); savePath != "" {
		form.Set("savepath", savePath)
	}
	form.Set("paused", strconv.FormatBool(req.Paused))
	form.Set("skip_checking", strconv.FormatBool(req.SkipChecking))
	form.Set("seedMode", strconv.FormatBool(req.SkipChecking))
	if tags := strings.TrimSpace(req.Tags); tags != "" {
		form.Set("tags", tags)
	}
	if category := strings.TrimSpace(req.Category); category != "" {
		form.Set("category", category)
	}
	if req.UpLimit > 0 {
		form.Set("upLimit", strconv.FormatInt(req.UpLimit, 10))
	}
}

// isQBAddRejected 判断 qB 是否用正文 "Fails." 拒绝了这次加种。
func isQBAddRejected(body []byte) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(body))), "fails")
}
