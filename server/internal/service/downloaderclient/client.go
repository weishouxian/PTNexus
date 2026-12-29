package downloaderclient

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/service/torrentcache"
)

type Downloader struct {
	ID            string
	Name          string
	Type          string
	Host          string
	Username      string
	Password      string
	Enabled       bool
	UseProxy      bool
	ProxyPort     int
	PixhostDomain string
	// MinFreeSpaceGB 是该下载器允许拉取新种子的最低剩余空间（GB）。
	// 0 表示不限制；未配置时默认 10GB，与历史硬编码阈值保持一致。
	MinFreeSpaceGB int
	// TrafficCollectEnabled 表示该下载器是否参与定时同步（种子 + 流量采集）。
	TrafficCollectEnabled bool
	// TrafficCollectIntervalMinutes 是该下载器自己的拉取间隔（分钟）。
	TrafficCollectIntervalMinutes int
}

// defaultMinFreeSpaceGB 是下载器未配置最低剩余空间时使用的默认值（GB）。
const defaultMinFreeSpaceGB = 10

// defaultTrafficCollectMinutes 是下载器与全局都未配置拉取频率时使用的默认值（分钟）。
const defaultTrafficCollectMinutes = 30

// MinFreeSpaceBytes 返回最低剩余空间的字节数，<=0 表示不限制。
// 参数/返回：无入参，返回阈值字节数。
// 失败场景：无。
// 副作用：无，纯计算。
func (d Downloader) MinFreeSpaceBytes() int64 {
	if d.MinFreeSpaceGB <= 0 {
		return 0
	}
	return int64(d.MinFreeSpaceGB) * 1024 * 1024 * 1024
}

// TrafficStats 统一描述下载器实时速度与累计流量统计。
type TrafficStats struct {
	DownloadSpeed int64
	UploadSpeed   int64
	TotalDownload int64
	TotalUpload   int64
	Version       string
}

// AddTorrentOptions 定义添加种子时的附加选项。
type AddTorrentOptions struct {
	Paused          bool
	Tags            []string
	Category        string
	UploadLimitMBps int
	SkipChecking    *bool
}

// FetchFreeSpaceBytes 查询下载器默认下载目录的剩余空间。
// 参数/返回：无入参，返回字节数；无法获取时返回错误。
// 失败场景：下载器连接失败、认证失败、接口不支持或响应缺少空间字段时返回 error。
// 副作用：会向下载器发起只读请求。
func (d Downloader) FetchFreeSpaceBytes() (int64, error) {
	switch d.Type {
	case "qbittorrent":
		// 代理模式下本地直连不到远程 qB，磁盘余量只能由盒子代理代查。
		if d.UseProxy {
			proxyIP, proxyPort, originPort, err := d.proxyEndpoint()
			if err != nil {
				return 0, err
			}
			free := d.fetchProxyFreeSpace(proxyIP, proxyPort, originPort)
			if free <= 0 {
				return 0, errors.New("代理未返回可用空间（盒子代理可能需更新）")
			}
			return free, nil
		}
		client, err := newQBClient(d)
		if err != nil {
			return 0, err
		}
		if err := client.Login(); err != nil {
			return 0, err
		}
		body, err := client.Get("sync/maindata", nil)
		if err != nil {
			return 0, err
		}
		data := map[string]any{}
		if err := json.Unmarshal(body, &data); err != nil {
			return 0, fmt.Errorf("qB 主数据解析失败: %w", err)
		}
		serverState := toMap(data["server_state"])
		free := toInt64Any(serverState["free_space_on_disk"])
		if free <= 0 {
			return 0, errors.New("qB 未返回可用空间")
		}
		return free, nil
	case "transmission":
		client := newTransmissionClient(d)
		response, err := client.Call("session-get", map[string]any{"fields": []string{"download-dir-free-space"}})
		if err != nil {
			return 0, err
		}
		arguments := toMap(response["arguments"])
		free := toInt64Any(arguments["download-dir-free-space"])
		if free <= 0 {
			free = toInt64Any(arguments["downloadDirFreeSpace"])
		}
		if free <= 0 {
			return 0, errors.New("Transmission 未返回可用空间")
		}
		return free, nil
	default:
		return 0, fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

// DeleteTorrents 删除下载器中的种子任务，可选同步删除文件。
// 参数/返回：hashes 为下载器任务 hash；deleteFiles 控制是否删除本地文件；返回接口错误。
// 失败场景：hash 为空、下载器连接失败、认证失败或接口返回异常时返回 error。
// 副作用：会向下载器发起删除请求，deleteFiles=true 时下载器会删除任务文件。
func (d Downloader) DeleteTorrents(hashes []string, deleteFiles bool) error {
	hashes = compactStrings(hashes)
	if len(hashes) == 0 {
		return errors.New("hash 列表为空")
	}
	switch d.Type {
	case "qbittorrent":
		if d.UseProxy {
			return d.deleteQBTorrentsByProxy(hashes, deleteFiles)
		}
		client, err := newQBClient(d)
		if err != nil {
			return err
		}
		if err := client.Login(); err != nil {
			return err
		}
		values := url.Values{}
		values.Set("hashes", strings.Join(hashes, "|"))
		values.Set("deleteFiles", strconv.FormatBool(deleteFiles))
		_, err = client.PostForm("torrents/delete", values)
		return err
	case "transmission":
		client := newTransmissionClient(d)
		_, err := client.Call("torrent-remove", map[string]any{
			"ids":               hashes,
			"delete-local-data": deleteFiles,
		})
		return err
	default:
		return fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

// ApplyTorrentTags 将标签补写到已存在的下载器任务。
// 参数/返回：hashes 为下载器任务 hash；tags 为要追加的标签；返回下载器接口错误。
// 失败场景：下载器连接失败、认证失败、任务不存在或接口返回异常时返回错误。
// 副作用：会向 qBittorrent 或 Transmission 发起写入请求，修改任务标签。
func (d Downloader) ApplyTorrentTags(hashes, tags []string) error {
	hashes = compactStrings(hashes)
	tags = compactStrings(tags)
	if len(hashes) == 0 || len(tags) == 0 {
		return nil
	}

	switch d.Type {
	case "qbittorrent":
		// 代理模式（下载器设为「远程」）：本机直连不到远程 qB 的公网端口，
		// 打标签交给盒子代理在盒子本机完成，与加种/删除/种子同步同一条链路。
		if d.UseProxy {
			return d.applyTorrentTagsByProxy(hashes, tags)
		}
		client, err := newQBClient(d)
		if err != nil {
			return err
		}
		if err := client.Login(); err != nil {
			return err
		}
		values := url.Values{}
		values.Set("hashes", strings.Join(hashes, "|"))
		values.Set("tags", strings.Join(tags, ","))
		_, err = client.PostForm("torrents/addTags", values)
		return err
	case "transmission":
		client := newTransmissionClient(d)
		return mergeTransmissionLabels(client, hashes, tags)
	default:
		return fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

// mergeTransmissionLabels 把 tags 并入任务现有 labels 后再写回。
// Transmission 的 torrent-set:labels 是「整体替换」语义：转种发布后目标站种子与源站种子共享同一个
// info hash，下载器里只会有一个任务，直接写入会把源站标签抹掉（表现为「源站种子的标签变成目标站」）。
// 因此先 torrent-get 读现有 labels，去重合并后再 set（在替换/追加两种语义下都安全）；
// 任务尚未入库时直接跳过，torrent-add 已经带过 labels。
// 参数/返回：client 为已建好的 Transmission 客户端，hashes 为任务 hash，tags 为本次要追加的标签。
// 失败场景：torrent-get 失败、或任一 torrent-set 失败时返回最后一个错误。
// 副作用：会向 Transmission 发起 1 次读 + N 次写请求。
func mergeTransmissionLabels(client *transmissionClient, hashes, tags []string) error {
	response, err := client.Call("torrent-get", map[string]any{
		"ids":    hashes,
		"fields": []string{"hashString", "labels"},
	})
	if err != nil {
		return err
	}
	rows := toSlice(toMap(response["arguments"])["torrents"])
	if len(rows) == 0 {
		return nil
	}
	var lastErr error
	for _, raw := range rows {
		row := toMap(raw)
		hash := strings.TrimSpace(toString(row["hashString"], ""))
		if hash == "" {
			continue
		}
		if _, err := client.Call("torrent-set", map[string]any{
			"ids":    []string{hash},
			"labels": mergeLabelLists(torrentLabels(row["labels"]), tags),
		}); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// torrentLabels 把 torrent-get 返回的 labels 字段统一转成去重后的字符串列表。
// 参数/返回：raw 为 labels 原始值（[]string / []any / string）；返回清洗后的标签列表。
// 失败场景：不适用（类型不识别时返回空列表）。
// 副作用：无。
func torrentLabels(raw any) []string {
	result := make([]string, 0, 4)
	switch typed := raw.(type) {
	case []string:
		result = append(result, typed...)
	case []any:
		for _, item := range typed {
			result = append(result, toString(item, ""))
		}
	case string:
		result = append(result, typed)
	}
	return compactStrings(result)
}

// mergeLabelLists 返回 existing 与 extra 合并去重后的标签列表，existing 顺序在前。
// 参数/返回：existing 为任务已有标签，extra 为本次要追加的标签；返回合并后的列表。
// 失败场景：不适用。
// 副作用：无。
func mergeLabelLists(existing, extra []string) []string {
	merged := make([]string, 0, len(existing)+len(extra))
	merged = append(merged, existing...)
	merged = append(merged, extra...)
	return compactStrings(merged)
}

func FromConfig(root map[string]any, downloaderID string) (Downloader, error) {
	downloadersRaw, ok := root["downloaders"]
	if !ok {
		return Downloader{}, fmt.Errorf("配置中不存在 downloaders")
	}

	list := toSlice(downloadersRaw)
	crossSeed := toMap(root["cross_seed"])
	for _, item := range list {
		downloader := toMap(item)
		if strings.TrimSpace(toString(downloader["id"], "")) != downloaderID {
			continue
		}
		result := Downloader{
			ID:            toString(downloader["id"], ""),
			Name:          toString(downloader["name"], ""),
			Type:          strings.ToLower(strings.TrimSpace(toString(downloader["type"], ""))),
			Host:          normalizeHost(toString(downloader["host"], "")),
			Username:      toString(downloader["username"], ""),
			Password:      toString(downloader["password"], ""),
			Enabled:       toBool(downloader["enabled"], true),
			UseProxy:      toBool(downloader["use_proxy"], false),
			ProxyPort:     toInt(downloader["proxy_port"], 9090),
			PixhostDomain: strings.TrimSpace(toString(crossSeed["pixhost_domain"], "")),
		}
		// 最低剩余空间：未配置回落到默认 10GB，负数按 0（不限制）处理。
		result.MinFreeSpaceGB = toInt(downloader["min_free_space_gb"], defaultMinFreeSpaceGB)
		if result.MinFreeSpaceGB < 0 {
			result.MinFreeSpaceGB = 0
		}
		// 采集开关与频率：每台下载器独立配置，未配置时默认「开启 + 30 分钟」。
		// 不再回落到全局 traffic_collect_*：那两项只作为旧版遗留值保留，避免一台改全局把全部下载器带跑。
		result.TrafficCollectEnabled = toBool(downloader["traffic_collect_enabled"], true)
		result.TrafficCollectIntervalMinutes = toInt(downloader["traffic_collect_interval_minutes"], defaultTrafficCollectMinutes)
		if result.TrafficCollectIntervalMinutes <= 0 {
			result.TrafficCollectIntervalMinutes = defaultTrafficCollectMinutes
		}
		if result.ID == "" || result.Type == "" || result.Host == "" {
			return Downloader{}, fmt.Errorf("下载器配置不完整: id=%s", downloaderID)
		}
		if !result.Enabled {
			return Downloader{}, fmt.Errorf("下载器未启用: %s", result.Name)
		}
		if result.Type != "qbittorrent" && result.Type != "transmission" {
			return Downloader{}, fmt.Errorf("不支持的下载器类型: %s", result.Type)
		}
		return result, nil
	}
	return Downloader{}, fmt.Errorf("未找到下载器配置: %s", downloaderID)
}

// FetchTrafficStats 连接下载器并返回当前速度与累计流量。
// 参数/返回：根据 Downloader.Type 自动选择 qBittorrent 或 Transmission 协议，返回统一结构体。
// 失败场景：连接失败、认证失败、响应格式异常时返回错误。
// 副作用：会向下载器发起网络请求获取实时统计。
func (d Downloader) FetchTrafficStats() (TrafficStats, error) {
	switch d.Type {
	case "qbittorrent":
		client, err := newQBClient(d)
		if err != nil {
			return TrafficStats{}, err
		}
		if err := client.Login(); err != nil {
			return TrafficStats{}, err
		}

		mainDataBody, err := client.Get("sync/maindata", nil)
		if err != nil {
			return TrafficStats{}, err
		}
		mainData := map[string]any{}
		if err := json.Unmarshal(mainDataBody, &mainData); err != nil {
			return TrafficStats{}, fmt.Errorf("qB 主数据解析失败: %w", err)
		}
		serverState := toMap(mainData["server_state"])

		version := ""
		versionBody, err := client.Get("app/version", nil)
		if err == nil {
			version = strings.TrimSpace(string(versionBody))
		}

		return TrafficStats{
			DownloadSpeed: toInt64Any(serverState["dl_info_speed"]),
			UploadSpeed:   toInt64Any(serverState["up_info_speed"]),
			TotalDownload: toInt64Any(serverState["alltime_dl"]),
			TotalUpload:   toInt64Any(serverState["alltime_ul"]),
			Version:       version,
		}, nil
	case "transmission":
		client := newTransmissionClient(d)
		response, err := client.Call("session-stats", map[string]any{})
		if err != nil {
			return TrafficStats{}, err
		}
		arguments := toMap(response["arguments"])
		cumulativeStats := toMap(arguments["cumulative-stats"])
		if len(cumulativeStats) == 0 {
			cumulativeStats = toMap(arguments["cumulative_stats"])
		}

		version := ""
		sessionResponse, sessionErr := client.Call("session-get", map[string]any{})
		if sessionErr == nil {
			sessionArguments := toMap(sessionResponse["arguments"])
			version = strings.TrimSpace(toString(sessionArguments["version"], ""))
		}

		return TrafficStats{
			DownloadSpeed: toInt64Any(arguments["downloadSpeed"]),
			UploadSpeed:   toInt64Any(arguments["uploadSpeed"]),
			TotalDownload: toInt64Any(cumulativeStats["downloadedBytes"]),
			TotalUpload:   toInt64Any(cumulativeStats["uploadedBytes"]),
			Version:       version,
		}, nil
	default:
		return TrafficStats{}, fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

// FetchProxyTrafficStats 通过盒子代理获取 qBittorrent 的速度与累计流量。
// 参数/返回：proxyPort 为空时使用 9090，成功返回代理汇总结构。
// 失败场景：代理地址解析失败、代理请求失败、返回为空或格式非法时返回错误。
// 副作用：会向 proxy 服务发起 HTTP 请求。
func (d Downloader) FetchProxyTrafficStats(proxyPort int) (TrafficStats, error) {
	if d.Type != "qbittorrent" {
		return TrafficStats{}, fmt.Errorf("代理统计仅支持 qBittorrent: %s", d.Type)
	}
	if proxyPort <= 0 {
		proxyPort = 9090
	}

	parsedURL, err := parseHostURL(d.Host)
	if err != nil {
		return TrafficStats{}, fmt.Errorf("解析 host 失败: %w", err)
	}
	proxyIP := strings.TrimSpace(parsedURL.Hostname())
	if proxyIP == "" {
		proxyIP = extractHostFallback(d.Host)
	}
	if proxyIP == "" {
		return TrafficStats{}, errors.New("无法解析代理地址")
	}

	originPort := parsedURL.Port()
	if strings.TrimSpace(originPort) == "" {
		originPort = "8080"
	}
	proxyDownloaderConfig := map[string]any{
		"id":       d.ID,
		"type":     d.Type,
		"host":     "http://127.0.0.1:" + originPort,
		"username": d.Username,
		"password": d.Password,
	}
	payload, err := json.Marshal([]map[string]any{proxyDownloaderConfig})
	if err != nil {
		return TrafficStats{}, fmt.Errorf("构造代理请求失败: %w", err)
	}

	proxyURL := fmt.Sprintf("http://%s:%d/api/stats/server", proxyIP, proxyPort)
	req, err := http.NewRequest(http.MethodPost, proxyURL, bytes.NewReader(payload))
	if err != nil {
		return TrafficStats{}, fmt.Errorf("创建代理请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return TrafficStats{}, fmt.Errorf("代理请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return TrafficStats{}, fmt.Errorf("代理返回异常: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	statsData := make([]map[string]any, 0)
	if err := json.Unmarshal(body, &statsData); err != nil {
		return TrafficStats{}, fmt.Errorf("解析代理响应失败: %w", err)
	}
	if len(statsData) == 0 {
		return TrafficStats{}, errors.New("代理返回空统计信息")
	}

	row := statsData[0]
	return TrafficStats{
		DownloadSpeed: toInt64Any(row["download_speed"]),
		UploadSpeed:   toInt64Any(row["upload_speed"]),
		TotalDownload: toInt64Any(row["total_download"]),
		TotalUpload:   toInt64Any(row["total_upload"]),
		Version:       strings.TrimSpace(toString(row["version"], "")),
	}, nil
}

// FetchVersion 连接下载器并返回版本号字符串。
// 参数/返回：根据 Downloader.Type 自动走 qBittorrent 或 Transmission 协议，成功返回版本号。
// 失败场景：连接失败、认证失败、RPC 返回异常或类型不支持时返回错误。
// 副作用：会向下载器发起网络请求用于登录与查询版本信息。
func (d Downloader) FetchVersion() (string, error) {
	switch d.Type {
	case "qbittorrent":
		client, err := newQBClient(d)
		if err != nil {
			return "", err
		}
		if err := client.Login(); err != nil {
			return "", err
		}
		body, err := client.Get("app/version", nil)
		if err != nil {
			return "", err
		}
		version := strings.TrimSpace(string(body))
		if version == "" {
			version = "未知"
		}
		return version, nil
	case "transmission":
		client := newTransmissionClient(d)
		response, err := client.Call("session-get", map[string]any{})
		if err != nil {
			return "", err
		}
		arguments := toMap(response["arguments"])
		version := strings.TrimSpace(toString(arguments["version"], ""))
		if version == "" {
			version = "未知"
		}
		return version, nil
	default:
		return "", fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

// SetLocation 更改已添加任务的保存位置（文件移动）。
// 参数/返回：hashes 为下载器任务 hash；newPath 为目标保存目录；返回下载器接口错误。
// 失败场景：hash 列表为空、newPath 为空、下载器连接/认证失败或接口异常时返回错误。
// 副作用：会向下载器发起移动文件请求，任务文件将被转移到 newPath 目录。
func (d Downloader) SetLocation(hashes []string, newPath string) error {
	hashes = compactStrings(hashes)
	newPath = strings.TrimSpace(newPath)
	if len(hashes) == 0 {
		return errors.New("hash 列表为空")
	}
	if newPath == "" {
		return errors.New("目标保存路径不能为空")
	}
	switch d.Type {
	case "qbittorrent":
		// 代理模式（下载器设为「远程」）：移动文件交给盒子代理执行。
		if d.UseProxy {
			return d.setLocationByProxy(hashes, newPath)
		}
		client, err := newQBClient(d)
		if err != nil {
			return err
		}
		if err := client.Login(); err != nil {
			return err
		}
		values := url.Values{}
		values.Set("hashes", strings.Join(hashes, "|"))
		values.Set("location", newPath)
		_, err = client.PostForm("torrents/setLocation", values)
		return err
	case "transmission":
		client := newTransmissionClient(d)
		_, err := client.Call("torrent-set-location", map[string]any{
			"ids":      hashes,
			"location": newPath,
			"move":     true,
		})
		return err
	default:
		return fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

func (d Downloader) AddTorrentURL(torrentURL, savePath string, paused bool, tags []string) error {
	return d.AddTorrentURLWithOptions(torrentURL, savePath, AddTorrentOptions{
		Paused: paused,
		Tags:   tags,
	})
}

// AddTorrentURLWithOptions 按 URL 添加种子，并支持附加参数（标签/暂停/上传限速）。
func (d Downloader) AddTorrentURLWithOptions(torrentURL, savePath string, options AddTorrentOptions) error {
	torrentURL = strings.TrimSpace(torrentURL)
	if torrentURL == "" {
		return errors.New("torrent URL 不能为空")
	}
	switch d.Type {
	case "qbittorrent":
		// 代理模式：本地直连不到远程 qB 的公网端口（或端口映射到的不是同一台 qB），
		// 加种交给盒子代理在盒子本机完成，与种子同步/剩余空间/截图走同一条链路。
		if d.UseProxy {
			return d.addTorrentURLByProxy(torrentURL, savePath, options)
		}
		client, err := newQBClient(d)
		if err != nil {
			return err
		}
		if err := client.Login(); err != nil {
			return err
		}
		values := url.Values{}
		values.Set("urls", torrentURL)
		if strings.TrimSpace(savePath) != "" {
			values.Set("savepath", savePath)
		}
		values.Set("paused", strconv.FormatBool(options.Paused))
		skipChecking := resolveSkipChecking(options)
		values.Set("skip_checking", strconv.FormatBool(skipChecking))
		// qBittorrent 5.3+（Web API v2.16.0）移除了 skip_checking，改用 seedMode
		values.Set("seedMode", strconv.FormatBool(skipChecking))
		if len(options.Tags) > 0 {
			values.Set("tags", strings.Join(compactStrings(options.Tags), ","))
		}
		if category := strings.TrimSpace(options.Category); category != "" {
			values.Set("category", category)
		}
		if limitBytes := normalizeUploadLimitBytes(options.UploadLimitMBps); limitBytes > 0 {
			values.Set("upLimit", strconv.Itoa(limitBytes))
		}
		respBody, err := client.PostForm("torrents/add", values)
		if err != nil {
			return err
		}
		return qbAddResultError(respBody)
	case "transmission":
		client := newTransmissionClient(d)
		args := map[string]any{"filename": torrentURL}
		if strings.TrimSpace(savePath) != "" {
			args["download-dir"] = savePath
		}
		args["paused"] = options.Paused
		if len(options.Tags) > 0 {
			args["labels"] = compactStrings(options.Tags)
		}
		response, err := client.Call("torrent-add", args)
		if err != nil {
			return err
		}
		if options.UploadLimitMBps > 0 {
			applyTransmissionUploadLimit(client, response, options.UploadLimitMBps)
		}
		return nil
	default:
		return fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

func (d Downloader) AddTorrentData(content []byte, fileName, savePath string, paused bool, tags []string) error {
	return d.AddTorrentDataWithOptions(content, fileName, savePath, AddTorrentOptions{
		Paused: paused,
		Tags:   tags,
	})
}

// AddTorrentDataWithOptions 按种子字节添加任务，并支持附加参数（标签/暂停/上传限速）。
// 加种成功后会把种子内容写入本地缓存（torrentcache），供元数据丢失后的自动恢复使用。
func (d Downloader) AddTorrentDataWithOptions(content []byte, fileName, savePath string, options AddTorrentOptions) error {
	if err := d.addTorrentData(content, fileName, savePath, options); err != nil {
		return err
	}
	// 下载器只把元数据存在自己的 BT_backup 里，磁盘写满时该文件会静默丢失，
	// 重启后任务退化成 metaDL 空壳。这里留一份副本，同步阶段即可自行修复。
	torrentcache.Remember(content)
	return nil
}

func (d Downloader) addTorrentData(content []byte, fileName, savePath string, options AddTorrentOptions) error {
	if len(content) == 0 {
		return errors.New("torrent 内容为空")
	}
	if fileName == "" {
		fileName = fmt.Sprintf("pt-nexus-%d.torrent", time.Now().UnixNano())
	}
	switch d.Type {
	case "qbittorrent":
		// 代理模式：种子文件经盒子代理上传，由代理在盒子本机登录 qB 完成加种。
		if d.UseProxy {
			return d.addTorrentDataByProxy(content, fileName, savePath, options)
		}
		client, err := newQBClient(d)
		if err != nil {
			return err
		}
		if err := client.Login(); err != nil {
			return err
		}
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)
		part, err := writer.CreateFormFile("torrents", filepath.Base(fileName))
		if err != nil {
			return err
		}
		if _, err := part.Write(content); err != nil {
			return err
		}
		if strings.TrimSpace(savePath) != "" {
			_ = writer.WriteField("savepath", savePath)
		}
		_ = writer.WriteField("paused", strconv.FormatBool(options.Paused))
		skipChecking2 := resolveSkipChecking(options)
		_ = writer.WriteField("skip_checking", strconv.FormatBool(skipChecking2))
		_ = writer.WriteField("seedMode", strconv.FormatBool(skipChecking2))
		if len(options.Tags) > 0 {
			_ = writer.WriteField("tags", strings.Join(compactStrings(options.Tags), ","))
		}
		if category := strings.TrimSpace(options.Category); category != "" {
			_ = writer.WriteField("category", category)
		}
		if limitBytes := normalizeUploadLimitBytes(options.UploadLimitMBps); limitBytes > 0 {
			_ = writer.WriteField("upLimit", strconv.Itoa(limitBytes))
		}
		if err := writer.Close(); err != nil {
			return err
		}
		respBody, err := client.PostMultipart("torrents/add", body, writer.FormDataContentType())
		if err != nil {
			return err
		}
		// qB 对「同 infohash 任务已存在」「种子非法」「保存路径无效」都回 HTTP 200 + 正文 "Fails."，
		// 不看正文就会被当成添加成功（页面上看不到新任务，实际什么都没加）。
		// 最常见的是源站种子已在下载器里：站点只替换 announce、不改 info，infohash 与源站完全相同。
		return qbAddResultError(respBody)
	case "transmission":
		client := newTransmissionClient(d)
		args := map[string]any{
			"metainfo": base64.StdEncoding.EncodeToString(content),
			"paused":   options.Paused,
		}
		if strings.TrimSpace(savePath) != "" {
			args["download-dir"] = savePath
		}
		if len(options.Tags) > 0 {
			args["labels"] = compactStrings(options.Tags)
		}
		response, err := client.Call("torrent-add", args)
		if err != nil {
			return err
		}
		if options.UploadLimitMBps > 0 {
			applyTransmissionUploadLimit(client, response, options.UploadLimitMBps)
		}
		return nil
	default:
		return fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

func (d Downloader) AddTorrentFile(filePath, savePath string, paused bool, tags []string) error {
	return d.AddTorrentFileWithOptions(filePath, savePath, AddTorrentOptions{
		Paused: paused,
		Tags:   tags,
	})
}

// AddTorrentFileWithOptions 按本地种子文件添加任务，并支持附加参数（标签/暂停/上传限速）。
func (d Downloader) AddTorrentFileWithOptions(filePath, savePath string, options AddTorrentOptions) error {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return errors.New("torrent 文件路径为空")
	}
	content, err := os.ReadFile(trimmed)
	if err != nil {
		return err
	}
	return d.AddTorrentDataWithOptions(content, filepath.Base(trimmed), savePath, options)
}

// qbAddResultError 判定 qB「torrents/add」的返回正文。
// qB 在 HTTP 200 下用正文表达业务结果："Ok." 表示已入队，"Fails." 表示拒绝
// （同 infohash 任务已存在、种子非法、保存路径无效等）。不看正文就会把失败当成功。
func qbAddResultError(body []byte) error {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(body))), "fails") {
		return errors.New("下载器拒绝了该种子（qBittorrent 返回 Fails.）：通常是已存在相同 infohash 的任务（例如源站种子），也可能是种子内容或保存路径无效")
	}
	return nil
}

func normalizeUploadLimitBytes(uploadLimitMBps int) int {
	if uploadLimitMBps <= 0 {
		return 0
	}
	return uploadLimitMBps * 1024 * 1024
}

func resolveSkipChecking(options AddTorrentOptions) bool {
	if options.SkipChecking == nil {
		return true
	}
	return *options.SkipChecking
}

func normalizeUploadLimitKBps(uploadLimitMBps int) int {
	if uploadLimitMBps <= 0 {
		return 0
	}
	return uploadLimitMBps * 1024
}

func applyTransmissionUploadLimit(client *transmissionClient, addResponse map[string]any, uploadLimitMBps int) {
	if client == nil || uploadLimitMBps <= 0 {
		return
	}
	ids := extractTransmissionAddedIDs(addResponse)
	if len(ids) == 0 {
		return
	}
	limitKBps := normalizeUploadLimitKBps(uploadLimitMBps)
	if limitKBps <= 0 {
		return
	}
	_, _ = client.Call("torrent-set", map[string]any{
		"ids":           ids,
		"uploadLimited": true,
		"uploadLimit":   limitKBps,
	})
}

func extractTransmissionAddedIDs(addResponse map[string]any) []int {
	if len(addResponse) == 0 {
		return nil
	}
	arguments := toMap(addResponse["arguments"])
	if len(arguments) == 0 {
		return nil
	}
	ids := make([]int, 0, 2)
	for _, key := range []string{"torrent-added", "torrent-duplicate"} {
		record := toMap(arguments[key])
		if len(record) == 0 {
			continue
		}
		id := toInt(record["id"], -1)
		if id >= 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

func (d Downloader) Pause(hashes []string) error {
	hashes = compactStrings(hashes)
	if len(hashes) == 0 {
		return errors.New("hash 列表为空")
	}
	switch d.Type {
	case "qbittorrent":
		client, err := newQBClient(d)
		if err != nil {
			return err
		}
		if err := client.Login(); err != nil {
			return err
		}
		values := url.Values{}
		values.Set("hashes", strings.Join(hashes, "|"))
		_, err = client.PostForm("torrents/pause", values)
		return err
	case "transmission":
		client := newTransmissionClient(d)
		_, err := client.Call("torrent-stop", map[string]any{"ids": hashes})
		return err
	default:
		return fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

func (d Downloader) ExportTorrent(hash string) ([]byte, error) {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return nil, errors.New("hash 不能为空")
	}
	switch d.Type {
	case "qbittorrent":
		client, err := newQBClient(d)
		if err != nil {
			return nil, err
		}
		if err := client.Login(); err != nil {
			return nil, err
		}
		params := url.Values{}
		params.Set("hash", hash)
		return client.Get("torrents/export", params)
	case "transmission":
		client := newTransmissionClient(d)
		response, err := client.Call("torrent-get", map[string]any{
			"ids":    []string{hash},
			"fields": []string{"hashString", "name", "torrentFile"},
		})
		if err != nil {
			return nil, err
		}
		args := toMap(response["arguments"])
		torrents := toSlice(args["torrents"])
		if len(torrents) == 0 {
			return nil, fmt.Errorf("Transmission 未找到 hash=%s", hash)
		}
		row := toMap(torrents[0])
		torrentFile := strings.TrimSpace(toString(row["torrentFile"], ""))
		if torrentFile == "" {
			return nil, fmt.Errorf("Transmission 未返回 torrentFile 路径")
		}
		content, readErr := os.ReadFile(torrentFile)
		if readErr != nil {
			return nil, fmt.Errorf("读取 Transmission torrentFile 失败: %w", readErr)
		}
		if len(content) == 0 {
			return nil, fmt.Errorf("Transmission torrentFile 内容为空")
		}
		return content, nil
	default:
		return nil, fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

type qbClient struct {
	host       string
	username   string
	password   string
	client     *http.Client
	isLoggedIn bool
}

func newQBClient(d Downloader) (*qbClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &qbClient{
		host:     strings.TrimSuffix(normalizeHost(d.Host), "/"),
		username: d.Username,
		password: d.Password,
		client: &http.Client{
			Jar:     jar,
			Timeout: 90 * time.Second,
		},
	}, nil
}

func (c *qbClient) Login() error {
	if c.isLoggedIn {
		return nil
	}
	form := url.Values{}
	form.Set("username", c.username)
	form.Set("password", c.password)
	req, err := http.NewRequest(http.MethodPost, c.host+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", c.host)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("qB 登录失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	// Python 版本使用 qbittorrentapi，部分 Windows/代理环境下 auth/login 会返回 204。
	// 这里兼容 200/204 + SID cookie 判定，避免把可用连接误判为失败。
	loginResp := strings.TrimSpace(string(body))
	hasSIDCookie := qbHasSIDCookie(resp, c.host, c.client.Jar)
	if loginResp == "Ok." || loginResp == "Ok" || hasSIDCookie || (resp.StatusCode == http.StatusNoContent && loginResp == "") {
		c.isLoggedIn = true
		return nil
	}
	// 兜底：部分网关会返回非标准登录响应，但会话实际上已建立。
	if _, err := c.Get("app/version", nil); err == nil {
		c.isLoggedIn = true
		return nil
	}
	if loginResp == "" {
		return fmt.Errorf("qB 登录失败: 响应内容为空")
	}
	if strings.EqualFold(loginResp, "fails.") {
		// qB 只在「这组 WebUI 账号密码不被接受」时回 Fails.（密码错/用户名错/未填账号，
		// 或该 IP 的连续失败已被 qB 计入封禁前的最后一次尝试）。带上 host 与账号，
		// 多台下载器时才看得出是哪一台、用的哪个账号，不用再翻配置。
		account := strings.TrimSpace(c.username)
		if account == "" {
			account = "未配置用户名"
		}
		return fmt.Errorf("qB 登录失败: 认证失败（host=%s 账号=%s）：请核对「设置 → 下载器」里该机器的 WebUI 用户名与密码", c.host, account)
	}
	if !hasSIDCookie {
		return fmt.Errorf("qB 登录失败: %s", loginResp)
	}
	c.isLoggedIn = true
	return nil
}

func qbHasSIDCookie(resp *http.Response, host string, jar http.CookieJar) bool {
	if resp != nil {
		for _, cookie := range resp.Cookies() {
			if qbIsSessionCookie(cookie) {
				return true
			}
		}
	}
	if jar == nil {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(host))
	if err != nil || parsed == nil {
		return false
	}
	for _, cookie := range jar.Cookies(parsed) {
		if qbIsSessionCookie(cookie) {
			return true
		}
	}
	return false
}

func qbIsSessionCookie(cookie *http.Cookie) bool {
	if cookie == nil {
		return false
	}
	if strings.TrimSpace(cookie.Value) == "" {
		return false
	}
	name := strings.ToUpper(strings.TrimSpace(cookie.Name))
	return name == "SID" || strings.HasPrefix(name, "QBT_SID_")
}

func (c *qbClient) PostForm(endpoint string, values url.Values) ([]byte, error) {
	req, err := http.NewRequest(http.MethodPost, c.host+"/api/v2/"+endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", c.host)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("qB 请求失败 %s: HTTP %d %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func (c *qbClient) PostMultipart(endpoint string, body io.Reader, contentType string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodPost, c.host+"/api/v2/"+endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Referer", c.host)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("qB 请求失败 %s: HTTP %d %s", endpoint, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return respBody, nil
}

func (c *qbClient) Get(endpoint string, params url.Values) ([]byte, error) {
	fullURL := c.host + "/api/v2/" + endpoint
	if params != nil {
		fullURL += "?" + params.Encode()
	}
	req, err := http.NewRequest(http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Referer", c.host)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("qB 请求失败 %s: HTTP %d %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

type transmissionClient struct {
	host      string
	username  string
	password  string
	sessionID string
	client    *http.Client
}

func newTransmissionClient(d Downloader) *transmissionClient {
	normalized := normalizeHost(d.Host)
	parsed, err := url.Parse(normalized)
	host := normalized
	if err == nil && parsed.Host != "" {
		host = parsed.Scheme + "://" + parsed.Host
	}
	return &transmissionClient{
		host:     strings.TrimSuffix(host, "/"),
		username: d.Username,
		password: d.Password,
		client: &http.Client{
			Timeout: 90 * time.Second,
		},
	}
}

func (c *transmissionClient) rpcURL() string {
	return c.host + "/transmission/rpc"
}

func (c *transmissionClient) Call(method string, args map[string]any) (map[string]any, error) {
	payload := map[string]any{"method": method, "arguments": args}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequest(http.MethodPost, c.rpcURL(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if c.sessionID != "" {
			req.Header.Set("X-Transmission-Session-Id", c.sessionID)
		}
		if c.username != "" {
			req.SetBasicAuth(c.username, c.password)
		}

		resp, err := c.client.Do(req)
		if err != nil {
			return nil, err
		}
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode == http.StatusConflict {
			c.sessionID = strings.TrimSpace(resp.Header.Get("X-Transmission-Session-Id"))
			if c.sessionID == "" {
				return nil, errors.New("Transmission 返回 409 但未提供 Session ID")
			}
			continue
		}

		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Transmission RPC HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}

		parsed := map[string]any{}
		if err := json.Unmarshal(respBody, &parsed); err != nil {
			return nil, fmt.Errorf("Transmission 响应解析失败: %w", err)
		}
		if result := toString(parsed["result"], ""); result != "success" {
			return nil, fmt.Errorf("Transmission RPC 失败: %s", result)
		}
		return parsed, nil
	}

	return nil, errors.New("Transmission 会话协商失败")
}

func normalizeHost(host string) string {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "http://") && !strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		trimmed = "http://" + trimmed
	}
	return strings.TrimRight(trimmed, "/")
}

func compactStrings(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	result := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

func toMap(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	if typed, ok := value.(map[string]interface{}); ok {
		result := map[string]any{}
		for key, item := range typed {
			result[key] = item
		}
		return result
	}
	return map[string]any{}
}

func toSlice(value any) []any {
	if value == nil {
		return []any{}
	}
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			result = append(result, item)
		}
		return result
	default:
		return []any{}
	}
}

func toString(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return fallback
		}
		return typed
	case []byte:
		text := strings.TrimSpace(string(typed))
		if text == "" {
			return fallback
		}
		return text
	default:
		text := strings.TrimSpace(fmt.Sprintf("%v", value))
		if text == "" || text == "<nil>" {
			return fallback
		}
		return text
	}
}

func toBool(value any, fallback bool) bool {
	if value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		s := strings.ToLower(strings.TrimSpace(typed))
		if s == "" {
			return fallback
		}
		return s == "1" || s == "true" || s == "yes" || s == "on"
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		return fallback
	}
}

func toInt64Any(value any) int64 {
	switch typed := value.(type) {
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
			return int64(^uint64(0) >> 1)
		}
		return int64(typed)
	case float32:
		return int64(typed)
	case float64:
		return int64(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0
		}
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err == nil {
			return parsed
		}
		floatParsed, floatErr := strconv.ParseFloat(trimmed, 64)
		if floatErr == nil {
			return int64(floatParsed)
		}
		return 0
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil {
			return parsed
		}
		floatParsed, floatErr := typed.Float64()
		if floatErr == nil {
			return int64(floatParsed)
		}
		return 0
	default:
		return 0
	}
}

func toInt(value any, fallback int) int {
	if value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case int:
		return typed
	case int8:
		return int(typed)
	case int16:
		return int(typed)
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case uint:
		return int(typed)
	case uint8:
		return int(typed)
	case uint16:
		return int(typed)
	case uint32:
		return int(typed)
	case uint64:
		if typed > uint64(^uint(0)) {
			return fallback
		}
		return int(typed)
	case float32:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return fallback
		}
		return int(parsed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return fallback
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return fallback
		}
		return parsed
	default:
		return fallback
	}
}

func parseHostURL(hostValue string) (*url.URL, error) {
	normalized := strings.TrimSpace(hostValue)
	if normalized == "" {
		return nil, errors.New("host 为空")
	}
	if !strings.HasPrefix(normalized, "http://") && !strings.HasPrefix(normalized, "https://") {
		normalized = "http://" + normalized
	}
	return url.Parse(normalized)
}

func extractHostFallback(hostValue string) string {
	value := strings.TrimSpace(hostValue)
	if value == "" {
		return ""
	}
	if index := strings.Index(value, "://"); index >= 0 {
		value = value[index+3:]
	}
	if index := strings.Index(value, "/"); index >= 0 {
		value = value[:index]
	}
	if index := strings.Index(value, ":"); index >= 0 {
		value = value[:index]
	}
	return strings.TrimSpace(value)
}
