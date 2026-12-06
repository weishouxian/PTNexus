package downloaderclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"path/filepath"
	"strings"
	"time"
)

// proxyAddTorrentRequest 是发给盒子代理 /api/torrents/add 的请求字段。
// 代理侧会把它原样翻成 qB 的 torrents/add 参数，所以字段名与直连时保持一致。
type proxyAddTorrentRequest struct {
	Downloader   proxyDownloaderConfig `json:"downloader"`
	URLs         string                `json:"urls,omitempty"`
	SavePath     string                `json:"savepath,omitempty"`
	Paused       bool                  `json:"paused"`
	SkipChecking bool                  `json:"skip_checking"`
	Tags         string                `json:"tags,omitempty"`
	Category     string                `json:"category,omitempty"`
	UpLimit      int64                 `json:"up_limit,omitempty"`
}

// newProxyAddTorrentRequest 组装代理加种请求：host 固定为代理侧的 127.0.0.1:<originPort>，
// 与其它代理接口（stats / delete / tags）保持同一口径。
func (d Downloader) newProxyAddTorrentRequest(originPort, savePath string, options AddTorrentOptions) proxyAddTorrentRequest {
	return proxyAddTorrentRequest{
		Downloader:   d.proxyDownloaderConfigFor(originPort),
		SavePath:     strings.TrimSpace(savePath),
		Paused:       options.Paused,
		SkipChecking: resolveSkipChecking(options),
		Tags:         strings.Join(compactStrings(options.Tags), ","),
		Category:     strings.TrimSpace(options.Category),
		UpLimit:      int64(normalizeUploadLimitBytes(options.UploadLimitMBps)),
	}
}

// addTorrentURLByProxy 经盒子代理让远程 qB 下载种子 URL。
// 参数/返回：torrentURL 为种子地址；成功返回 nil。
// 失败场景：代理地址解析失败、代理不可达、代理版本过旧（无加种接口）、qB 登录失败或 qB 拒绝加种时返回 error。
// 副作用：远程 qBittorrent 会新增任务。
func (d Downloader) addTorrentURLByProxy(torrentURL, savePath string, options AddTorrentOptions) error {
	proxyIP, proxyPort, originPort, err := d.proxyEndpoint()
	if err != nil {
		return err
	}
	payload := d.newProxyAddTorrentRequest(originPort, savePath, options)
	payload.URLs = strings.TrimSpace(torrentURL)

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("构造代理加种请求失败: %w", err)
	}
	return d.postProxyAddTorrent(proxyIP, proxyPort, body, "application/json")
}

// addTorrentDataByProxy 经盒子代理把种子文件上传给远程 qB。
// 参数/返回：content 为种子内容，fileName 为文件名（为空时用默认名）；成功返回 nil。
// 失败场景：代理地址解析失败、代理不可达、代理版本过旧、qB 登录失败或 qB 拒绝加种时返回 error。
// 副作用：远程 qBittorrent 会新增任务。
func (d Downloader) addTorrentDataByProxy(content []byte, fileName, savePath string, options AddTorrentOptions) error {
	if len(content) == 0 {
		return errors.New("torrent 内容为空")
	}
	proxyIP, proxyPort, originPort, err := d.proxyEndpoint()
	if err != nil {
		return err
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = fmt.Sprintf("pt-nexus-%d.torrent", time.Now().UnixNano())
	}
	// 与直连一致：只取基名，避免路径分隔符或引号破坏 multipart 的 Content-Disposition。
	fileName = filepath.Base(fileName)
	payload := d.newProxyAddTorrentRequest(originPort, savePath, options)
	downloaderJSON, err := json.Marshal(payload.Downloader)
	if err != nil {
		return fmt.Errorf("构造代理加种请求失败: %w", err)
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if err := writer.WriteField("downloader", string(downloaderJSON)); err != nil {
		return fmt.Errorf("构造代理加种请求失败: %w", err)
	}
	if payload.SavePath != "" {
		_ = writer.WriteField("savepath", payload.SavePath)
	}
	_ = writer.WriteField("paused", fmt.Sprintf("%t", payload.Paused))
	_ = writer.WriteField("skip_checking", fmt.Sprintf("%t", payload.SkipChecking))
	if payload.Tags != "" {
		_ = writer.WriteField("tags", payload.Tags)
	}
	if payload.Category != "" {
		_ = writer.WriteField("category", payload.Category)
	}
	if payload.UpLimit > 0 {
		_ = writer.WriteField("up_limit", fmt.Sprintf("%d", payload.UpLimit))
	}
	part, err := writer.CreateFormFile("torrent", fileName)
	if err != nil {
		return fmt.Errorf("构造代理加种请求失败: %w", err)
	}
	if _, err := part.Write(content); err != nil {
		return fmt.Errorf("构造代理加种请求失败: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("构造代理加种请求失败: %w", err)
	}
	return d.postProxyAddTorrent(proxyIP, proxyPort, body.Bytes(), writer.FormDataContentType())
}

// postProxyAddTorrent 发送加种请求并解析代理返回。
// 参数/返回：proxyIP/proxyPort 为代理地址，body 为请求体，contentType 为请求头；成功返回 nil。
// 失败场景：网络错误、代理返回非 2xx、响应格式非法、qB 拒绝加种时返回 error。
// 副作用：会向代理发起一次 /api/torrents/add 请求。
func (d Downloader) postProxyAddTorrent(proxyIP string, proxyPort int, body []byte, contentType string) error {
	result, err := d.doProxyWrite("加种", proxyAddTorrentPath, proxyIP, proxyPort, body, contentType)
	if err != nil {
		return err
	}
	if result.Rejected {
		return errors.New("下载器拒绝了该种子（qBittorrent 返回 Fails.）：通常是已存在相同 infohash 的任务（例如源站种子），也可能是种子内容或保存路径无效")
	}
	return proxyWriteResultError("加种", result)
}
