package downloaderclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// 盒子代理的写操作接口路径。只有「下载器设置里切到远程（use_proxy=true）」才会走这些接口，
// 本地下载器始终直连，见各调用点的 d.UseProxy 判定。
const (
	proxyAddTorrentPath  = "/api/torrents/add"
	proxyAddTagsPath     = "/api/torrents/add-tags"
	proxySetLocationPath = "/api/torrents/set-location"
)

// proxyWriteTimeout 是代理写操作的超时：跨机房 + qB 取种/落盘比只读请求慢，给足。
const proxyWriteTimeout = 120 * time.Second

// proxyWriteResponse 是代理写操作接口（加种 / 打标签 / 改保存路径）的统一返回。
// Rejected 只有加种会用到：qB 用 HTTP 200 + 正文 "Fails." 表示业务拒绝。
type proxyWriteResponse struct {
	Success  bool   `json:"success"`
	Message  string `json:"message"`
	Rejected bool   `json:"rejected"`
}

// proxyDownloaderConfigFor 构造代理侧要用的 downloader 配置。
// host 固定指向代理本机的 qB 端口（盒子上的 127.0.0.1:<originPort>），与其它代理接口同一口径。
func (d Downloader) proxyDownloaderConfigFor(originPort string) proxyDownloaderConfig {
	return proxyDownloaderConfig{
		ID:       d.ID,
		Type:     d.Type,
		Host:     "http://127.0.0.1:" + originPort,
		Username: d.Username,
		Password: d.Password,
	}
}

// doProxyWrite 向代理的 path 发一次 POST，并按统一格式解析返回。
// 参数/返回：action 只用于错误文案（如「加种」）；body/contentType 为请求体。
// 失败场景：网络错误、代理返回非 2xx、响应格式非法时返回 error。
// 副作用：会向盒子代理发起一次写请求。
func (d Downloader) doProxyWrite(action, path, proxyIP string, proxyPort int, body []byte, contentType string) (proxyWriteResponse, error) {
	proxyURL := fmt.Sprintf("http://%s:%d%s", proxyIP, proxyPort, path)
	request, err := http.NewRequest(http.MethodPost, proxyURL, bytes.NewReader(body))
	if err != nil {
		return proxyWriteResponse{}, fmt.Errorf("创建代理%s请求失败: %w", action, err)
	}
	request.Header.Set("Content-Type", contentType)

	client := &http.Client{Timeout: proxyWriteTimeout}
	response, err := client.Do(request)
	if err != nil {
		return proxyWriteResponse{}, fmt.Errorf("代理%s请求失败: %w", action, err)
	}
	defer response.Body.Close()

	responseBody, _ := io.ReadAll(response.Body)
	bodyText := strings.TrimSpace(string(responseBody))
	if response.StatusCode == http.StatusNotFound {
		// 老版本代理没有该接口：直接给可执行的提示，而不是一串 404。
		return proxyWriteResponse{}, fmt.Errorf("盒子代理版本过旧，缺少接口（%s），请更新并重启盒子代理后重试", path)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		message := compactProxyBody(bodyText)
		if message == "" {
			message = response.Status
		}
		return proxyWriteResponse{}, fmt.Errorf("代理%s失败: HTTP %d %s", action, response.StatusCode, message)
	}

	result := proxyWriteResponse{}
	if err := json.Unmarshal(responseBody, &result); err != nil {
		return proxyWriteResponse{}, fmt.Errorf("代理%s响应格式异常，请更新并重启盒子代理: %s", action, compactProxyBody(bodyText))
	}
	return result, nil
}

// proxyWriteResultError 把代理返回的 success=false 翻成 error，统一错误文案。
// 参数/返回：action 用于文案；成功返回 nil。
// 失败场景：success=false 时返回带代理 message 的 error。
// 副作用：无。
func proxyWriteResultError(action string, result proxyWriteResponse) error {
	if result.Success {
		return nil
	}
	message := strings.TrimSpace(result.Message)
	if message == "" {
		message = "代理返回 success=false"
	}
	return fmt.Errorf("代理%s失败: %s", action, message)
}
