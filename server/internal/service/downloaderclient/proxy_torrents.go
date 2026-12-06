package downloaderclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

type proxyDeleteTorrentsRequest struct {
	Downloader  proxyDownloaderConfig `json:"downloader"`
	Hashes      []string              `json:"hashes"`
	DeleteFiles bool                  `json:"delete_files"`
}

type proxyDownloaderConfig struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type proxyDeleteTorrentsResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// proxyServerStats 只解析代理 stats 接口里主程序关心的字段。
type proxyServerStats struct {
	FreeSpace int64 `json:"free_space"`
}

// proxyEndpoint 解析代理地址与代理侧访问 qB 的端口。
// 参数/返回：proxyIP 为代理主机，proxyPort 为代理端口，originPort 为代理内访问 qB 的端口。
// 失败场景：host 无法解析或代理 IP 为空时返回错误。
// 副作用：无，仅解析配置。
func (d Downloader) proxyEndpoint() (string, int, string, error) {
	proxyPort := d.ProxyPort
	if proxyPort <= 0 {
		proxyPort = 9090
	}
	parsedURL, err := parseHostURL(d.Host)
	if err != nil {
		return "", 0, "", fmt.Errorf("解析 host 失败: %w", err)
	}
	proxyIP := strings.TrimSpace(parsedURL.Hostname())
	if proxyIP == "" {
		proxyIP = extractHostFallback(d.Host)
	}
	if proxyIP == "" {
		return "", 0, "", fmt.Errorf("无法解析代理地址: host=%s", strings.TrimSpace(d.Host))
	}
	originPort := strings.TrimSpace(parsedURL.Port())
	if originPort == "" {
		originPort = "8080"
	}
	return proxyIP, proxyPort, originPort, nil
}

// fetchProxyFreeSpace 通过盒子代理读取远程 qBittorrent 的磁盘剩余空间。
// 参数/返回：proxyIP/proxyPort 为代理地址，originPort 为代理侧访问 qB 的端口；取不到返回 0。
// 失败场景：代理不可达、接口返回异常或旧版代理不返回 free_space 时返回 0（不视为同步失败）。
// 副作用：会向代理发起一次 /api/stats/server 请求。
func (d Downloader) fetchProxyFreeSpace(proxyIP string, proxyPort int, originPort string) int64 {
	payload, err := json.Marshal([]map[string]any{
		{
			"id":       d.ID,
			"type":     d.Type,
			"host":     "http://127.0.0.1:" + originPort,
			"username": d.Username,
			"password": d.Password,
		},
	})
	if err != nil {
		return 0
	}

	proxyURL := fmt.Sprintf("http://%s:%d/api/stats/server", proxyIP, proxyPort)
	request, err := http.NewRequest(http.MethodPost, proxyURL, bytes.NewReader(payload))
	if err != nil {
		return 0
	}
	request.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		logx.Warnf("下载器-代理", "读取代理磁盘剩余空间失败 host=%s err=%v", proxyURL, err)
		return 0
	}
	defer response.Body.Close()

	body, _ := io.ReadAll(response.Body)
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		logx.Warnf("下载器-代理", "代理磁盘剩余空间返回异常 host=%s status=%d", proxyURL, response.StatusCode)
		return 0
	}
	stats := make([]proxyServerStats, 0, 1)
	if err := json.Unmarshal(body, &stats); err != nil || len(stats) == 0 {
		return 0
	}
	return stats[0].FreeSpace
}

// deleteQBTorrentsByProxy 通过盒子代理删除远程 qBittorrent 任务。
// 参数/返回：hashes 为 qBittorrent hash，deleteFiles 控制是否同步删除本地文件；成功返回 nil。
// 失败场景：代理地址解析失败、代理不可达、下载器认证失败或 qBittorrent 删除接口失败时返回 error。
// 副作用：代理会在远程下载器中删除任务，并按 deleteFiles 决定是否删除任务文件。
func (d Downloader) deleteQBTorrentsByProxy(hashes []string, deleteFiles bool) error {
	proxyPort := d.ProxyPort
	if proxyPort <= 0 {
		proxyPort = 9090
	}

	parsedURL, err := parseHostURL(d.Host)
	if err != nil {
		return fmt.Errorf("解析 host 失败: %w", err)
	}
	proxyIP := strings.TrimSpace(parsedURL.Hostname())
	if proxyIP == "" {
		proxyIP = extractHostFallback(d.Host)
	}
	if proxyIP == "" {
		return fmt.Errorf("无法解析代理地址: host=%s", strings.TrimSpace(d.Host))
	}
	originPort := strings.TrimSpace(parsedURL.Port())
	if originPort == "" {
		originPort = "8080"
	}

	payload := proxyDeleteTorrentsRequest{
		Downloader: proxyDownloaderConfig{
			ID:       d.ID,
			Type:     d.Type,
			Host:     "http://127.0.0.1:" + originPort,
			Username: d.Username,
			Password: d.Password,
		},
		Hashes:      hashes,
		DeleteFiles: deleteFiles,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("构造代理删除请求失败: %w", err)
	}

	proxyURL := fmt.Sprintf("http://%s:%d/api/torrents/delete", proxyIP, proxyPort)
	request, err := http.NewRequest(http.MethodPost, proxyURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("创建代理删除请求失败: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 90 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("代理删除请求失败: %w", err)
	}
	defer response.Body.Close()

	bodyBytes, _ := io.ReadAll(response.Body)
	bodyText := strings.TrimSpace(string(bodyBytes))
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		message := compactProxyBody(bodyText)
		if message == "" {
			message = response.Status
		}
		return fmt.Errorf("代理删除失败: HTTP %d %s", response.StatusCode, message)
	}
	if bodyText == "" || bodyText == "0" || strings.EqualFold(bodyText, "ok") || strings.EqualFold(bodyText, "true") {
		return nil
	}
	responseBody := proxyDeleteTorrentsResponse{}
	if err := json.Unmarshal(bodyBytes, &responseBody); err != nil {
		return fmt.Errorf("代理删除响应格式异常，请更新并重启盒子代理: %s", compactProxyBody(bodyText))
	}
	if !responseBody.Success {
		message := strings.TrimSpace(responseBody.Message)
		if message == "" {
			message = "代理返回 success=false"
		}
		return fmt.Errorf("代理删除失败: %s", message)
	}
	return nil
}
