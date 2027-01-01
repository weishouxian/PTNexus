package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type DownloaderConfig struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type NormalizedTorrent struct {
	Hash     string
	Name     string
	Size     int64
	Progress float64
	State    string
	SavePath string
	// ContentPath 是下载器上的真实内容路径（单文件=文件绝对路径，多文件=目录绝对路径）。
	// 原样保留首尾空格：qB 上目录名可能以空格结尾（如「…-LuckWeb 」），裁掉后控制端拼出的路径 stat 不到。
	ContentPath  string
	Comment      string
	Trackers     []map[string]string
	Uploaded     int64
	Downloaded   int64
	Ratio        float64
	DownloaderID string
}

type NormalizedInfo struct {
	Hash         string              `json:"hash"`
	Name         string              `json:"name"`
	Size         int64               `json:"size"`
	Progress     float64             `json:"progress"`
	State        string              `json:"state"`
	SavePath     string              `json:"save_path"`
	ContentPath  string              `json:"content_path,omitempty"`
	Comment      string              `json:"comment,omitempty"`
	Trackers     []map[string]string `json:"trackers"`
	Uploaded     int64               `json:"uploaded"`
	Downloaded   int64               `json:"downloaded"`
	Ratio        float64             `json:"ratio"`
	DownloaderID string              `json:"downloader_id"`
}

type TorrentsRequest struct {
	Downloaders     []DownloaderConfig `json:"downloaders"`
	IncludeComment  bool               `json:"include_comment,omitempty"`
	IncludeTrackers bool               `json:"include_trackers,omitempty"`
}

type DeleteTorrentsRequest struct {
	Downloader  DownloaderConfig `json:"downloader"`
	Hashes      []string         `json:"hashes"`
	DeleteFiles bool             `json:"delete_files"`
}

type ServerStats struct {
	DownloaderID  string `json:"downloader_id"`
	DownloadSpeed int64  `json:"download_speed"`
	UploadSpeed   int64  `json:"upload_speed"`
	TotalDownload int64  `json:"total_download"`
	TotalUpload   int64  `json:"total_upload"`
	Version       string `json:"version,omitempty"`
	// FreeSpace 是 qBittorrent 默认下载目录所在磁盘的剩余字节数，供主程序展示与磁盘保护判断。
	FreeSpace int64 `json:"free_space,omitempty"`
}

type FlexibleTracker struct {
	URL        string      `json:"url"`
	Status     int         `json:"status"`
	Tier       interface{} `json:"tier"`
	NumPeers   int         `json:"num_peers"`
	NumSeeds   int         `json:"num_seeds"`
	NumLeeches int         `json:"num_leeches"`
	Msg        string      `json:"msg"`
}

type qbHTTPClient struct {
	Client     *http.Client
	BaseURL    string
	IsLoggedIn bool
	// sessionKey 为会话池中的键（规范化 BaseURL + 用户名），会话失效时据此清理缓存。
	sessionKey string
	// username/password 仅保存在内存中，用于会话过期后自动重登；不会写日志或返回给调用方。
	username string
	password string
}

type ScreenshotRequest struct {
	RemotePath          string    `json:"remote_path"`
	ContentName         string    `json:"content_name,omitempty"`
	Mode                string    `json:"mode,omitempty"`
	PreviewCount        int       `json:"preview_count,omitempty"`
	SelectedTimes       []float64 `json:"selected_times,omitempty"`
	SelectedSubtitleSID *int      `json:"selected_subtitle_sid,omitempty"`
	PixhostDomain       string    `json:"pixhost_domain,omitempty"`
}

type ScreenshotPreviewCandidate struct {
	ID          string  `json:"id"`
	TimeSeconds float64 `json:"time_seconds"`
	TimeLabel   string  `json:"time_label"`
	PreviewData string  `json:"preview_data"`
	Recommended bool    `json:"recommended"`
}

type ScreenshotSubtitleState string

const (
	ScreenshotSubtitleStateConfirmedChinese     ScreenshotSubtitleState = "confirmed_chinese"
	ScreenshotSubtitleStateUsableButUnconfirmed ScreenshotSubtitleState = "usable_but_unconfirmed"
	ScreenshotSubtitleStateNoUsableSubtitle     ScreenshotSubtitleState = "no_usable_subtitle"
)

type ScreenshotSubtitleStream struct {
	SubtitleSID        int    `json:"subtitle_sid"`
	StreamIndex        int    `json:"stream_index"`
	CodecName          string `json:"codec_name"`
	Language           string `json:"language,omitempty"`
	Title              string `json:"title,omitempty"`
	DisplayName        string `json:"display_name"`
	IsConfidentChinese bool   `json:"is_confident_chinese"`
	IsDefault          bool   `json:"is_default"`
}

type ScreenshotResponse struct {
	Success            bool                         `json:"success"`
	Message            string                       `json:"message"`
	BBCode             string                       `json:"bbcode,omitempty"`
	SubtitleState      string                       `json:"subtitle_state,omitempty"`
	SubtitleStreams    []ScreenshotSubtitleStream   `json:"subtitle_streams,omitempty"`
	CurrentSubtitleSID int                          `json:"current_subtitle_sid,omitempty"`
	PreviewCandidates  []ScreenshotPreviewCandidate `json:"preview_candidates,omitempty"`
}

type MediaInfoRequest struct {
	RemotePath  string `json:"remote_path"`
	ContentName string `json:"content_name,omitempty"`
}

type MediaInfoResponse struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	MediaInfo string `json:"mediainfo,omitempty"`
	IsBDMV    bool   `json:"is_bdmv,omitempty"`
}

type FileCheckRequest struct {
	RemotePath string `json:"remote_path"`
}

type FileCheckResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Exists  bool   `json:"exists"`
	IsFile  bool   `json:"is_file,omitempty"`
	Size    int64  `json:"size,omitempty"`
}

type BatchFileCheckRequest struct {
	RemotePaths []string `json:"remote_paths"`
}

type FileCheckResult struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	IsFile bool   `json:"is_file"`
	Size   int64  `json:"size"`
}

type BatchFileCheckResponse struct {
	Success bool              `json:"success"`
	Message string            `json:"message"`
	Results []FileCheckResult `json:"results"`
}

type EpisodeCountRequest struct {
	RemotePath string `json:"remote_path"`
}

type EpisodeCountResponse struct {
	Success      bool   `json:"success"`
	Message      string `json:"message"`
	EpisodeCount int    `json:"episode_count,omitempty"`
	SeasonNumber int    `json:"season_number,omitempty"`
}

type UploadLimitGroup struct {
	LimitMBps  int      `json:"limit_mbps"`
	TorrentIDs []string `json:"torrent_ids"`
}

type UploadLimitDownloader struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Host     string             `json:"host"`
	Username string             `json:"username"`
	Password string             `json:"password"`
	Actions  []UploadLimitGroup `json:"actions"`
}

type UploadLimitBatchRequest struct {
	Downloaders []UploadLimitDownloader `json:"downloaders"`
}

type UploadLimitResult struct {
	DownloaderID    string   `json:"downloader_id"`
	AppliedGroups   int      `json:"applied_groups"`
	AppliedTorrents int      `json:"applied_torrents"`
	Errors          []string `json:"errors"`
}

type UploadLimitBatchResponse struct {
	Success bool                `json:"success"`
	Results []UploadLimitResult `json:"results"`
}

type subtitleStreamCandidate struct {
	SubtitleSID        int
	StreamIndex        int
	StreamOrdinal      int
	CodecName          string
	Language           string
	Title              string
	DisplayName        string
	ConfidenceScore    int
	IsConfidentChinese bool
	IsDefault          bool
	IsSupported        bool
}

type subtitleInspectionResult struct {
	State              ScreenshotSubtitleState
	Streams            []ScreenshotSubtitleStream
	Candidates         []subtitleStreamCandidate
	CurrentSubtitleSID int
}

type QBTorrentInfo struct {
	Hash        string  `json:"hash"`
	Name        string  `json:"name"`
	Size        int64   `json:"size"`
	Progress    float64 `json:"progress"`
	State       string  `json:"state"`
	SavePath    string  `json:"save_path"`
	ContentPath string  `json:"content_path"`
	Uploaded    int64   `json:"uploaded"`
	Downloaded  int64   `json:"downloaded"`
	Ratio       float64 `json:"ratio"`
}

// gzipMinSize 以下的小响应不值得压缩（头部开销比压缩收益大）。
const gzipMinSize = 1024

// writeJSONResponse 输出 JSON；客户端声明支持 gzip 且体积足够时启用压缩。
// 说明：盒子在境外，主程序回国家宽下行实测只有 12~17 KB/s，全量种子列表 1.68MB 要 139s；
// gzip 后约 209KB，同一链路降到十几秒。Go 的 http.Client 默认自带 gzip 协商与透明解压，
// 调用方无需改动。
func writeJSONResponse(w http.ResponseWriter, r *http.Request, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	body, err := json.Marshal(payload)
	if err != nil {
		statusCode = http.StatusInternalServerError
		body = []byte(`{"success":false,"message":"failed to encode response"}`)
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if len(body) >= gzipMinSize && r != nil && acceptsGzipEncoding(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(statusCode)
		writer := gzip.NewWriter(w)
		_, _ = writer.Write(body)
		_ = writer.Close()
		return
	}
	w.WriteHeader(statusCode)
	_, _ = w.Write(body)
}

// acceptsGzipEncoding 判断 Accept-Encoding 是否包含 gzip（忽略 q=0 之外的参数）。
func acceptsGzipEncoding(header string) bool {
	for _, part := range strings.Split(header, ",") {
		token := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(token, "gzip") {
			return true
		}
	}
	return false
}

func toStringAny(value any, fallback string) string {
	switch typed := value.(type) {
	case nil:
		return fallback
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprint(typed)
	}
}

func toInt64Any(value any) int64 {
	switch typed := value.(type) {
	case nil:
		return 0
	case int:
		return int64(typed)
	case int8:
		return int64(typed)
	case int16:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case uint:
		return int64(typed)
	case uint8:
		return int64(typed)
	case uint16:
		return int64(typed)
	case uint32:
		return int64(typed)
	case uint64:
		if typed > uint64(^uint64(0)>>1) {
			return 0
		}
		return int64(typed)
	case float32:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		if v, err := typed.Int64(); err == nil {
			return v
		}
		if v, err := typed.Float64(); err == nil {
			return int64(v)
		}
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return 0
		}
		if v, err := strconv.ParseInt(text, 10, 64); err == nil {
			return v
		}
		if v, err := strconv.ParseFloat(text, 64); err == nil {
			return int64(v)
		}
	}
	return 0
}

func toFloat64Any(value any) float64 {
	switch typed := value.(type) {
	case nil:
		return 0
	case float32:
		return float64(typed)
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		if v, err := typed.Float64(); err == nil {
			return v
		}
	case string:
		if v, err := strconv.ParseFloat(strings.TrimSpace(typed), 64); err == nil {
			return v
		}
	}
	return 0
}

func toBoolAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case string:
		text := strings.ToLower(strings.TrimSpace(typed))
		return text == "1" || text == "true" || text == "yes"
	default:
		return false
	}
}
