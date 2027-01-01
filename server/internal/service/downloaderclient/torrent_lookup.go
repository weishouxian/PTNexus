package downloaderclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
)

const torrentLookupLogModule = "下载器-任务存在性"

// TorrentExists 判断指定 infohash 的任务当前是否真的在下载器里。
// 参数/返回：hash 为 infohash（大小写与首尾空格不敏感）；返回是否命中与错误；error 表示「无法判定」。
// 失败场景：下载器不可达、认证失败、接口返回异常时返回 error。
// 副作用：qb 直连与 transmission 发起一次轻量查询；qb 代理模式先读快照缓存，未命中才拉一次全量。
//
// 为什么需要单独一个方法：qBittorrent 的 torrents/addTags 对**不存在**的 hash 也返回 HTTP 200，
// 「补标签成功」证明不了任务存在。2026-12-05 发往人人站的 Finding Emily x264 就是这样被判成
// 「下载器里已有该任务」而实际从未做种（见 publish/downloader/add.go 的 recoverExistingTask）。
//
// 调用方约定：返回 error 时按「不存在」处理 —— 宁可报失败进补偿队列，也不能谎报成功。
func (d Downloader) TorrentExists(hash string) (bool, error) {
	trimmed := strings.ToLower(strings.TrimSpace(hash))
	if trimmed == "" {
		return false, errors.New("infohash 为空")
	}

	switch d.Type {
	case "qbittorrent":
		if d.UseProxy {
			return d.qbTorrentExistsByProxy(trimmed)
		}
		return d.qbTorrentExistsDirect(trimmed)
	case "transmission":
		return d.transmissionTorrentExists(trimmed)
	default:
		return false, fmt.Errorf("不支持的下载器类型: %s", d.Type)
	}
}

// qbTorrentExistsDirect 直连 qBittorrent 按 hash 精确查询任务。
// 参数/返回：hash 为小写 infohash；返回是否命中与 error。
// 失败场景：登录失败或接口异常返回 error。
// 副作用：向 qB 发起一次 torrents/info 查询。
func (d Downloader) qbTorrentExistsDirect(hash string) (bool, error) {
	client, err := newQBClient(d)
	if err != nil {
		return false, err
	}
	if err := client.Login(); err != nil {
		return false, err
	}

	params := url.Values{}
	params.Set("hashes", hash)
	body, err := client.Get("torrents/info", params)
	if err != nil {
		return false, err
	}

	rows := make([]map[string]any, 0)
	if err := json.Unmarshal(body, &rows); err != nil {
		return false, fmt.Errorf("解析 qB 任务查询响应失败: %w", err)
	}
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(toString(row["hash"], "")), hash) {
			return true, nil
		}
	}
	return false, nil
}

// qbTorrentExistsByProxy 在盒子代理模式下判断任务是否存在。
// 参数/返回：hash 为小写 infohash；返回是否命中与 error。
// 失败场景：快照未命中且全量拉取失败/超时时返回 error。
// 副作用：优先只读缓存（不发请求）；缓存未命中会拉一次全量种子快照。
//
// 说明：代理目前只有 /api/torrents/all（全量），没有按 hash 查询的接口，
// 所以这里复用同步链路已经在维护的种子快照缓存，避免为了判一条任务再开一个新接口。
func (d Downloader) qbTorrentExistsByProxy(hash string) (bool, error) {
	if items, ok := PeekTorrentSnapshots(d); ok {
		return snapshotsContainHash(items, hash), nil
	}
	items, err := d.FetchTorrentsCached()
	if err != nil {
		return false, fmt.Errorf("拉取下载器种子快照失败: %w", err)
	}
	return snapshotsContainHash(items, hash), nil
}

// transmissionTorrentExists 查询 Transmission 是否存在指定 hash 的任务。
// 参数/返回：hash 为小写 infohash；返回是否命中与 error。
// 失败场景：RPC 调用失败时返回 error。
// 副作用：向 Transmission 发起一次 torrent-get。
func (d Downloader) transmissionTorrentExists(hash string) (bool, error) {
	client := newTransmissionClient(d)
	response, err := client.Call("torrent-get", map[string]any{
		"ids":    []string{hash},
		"fields": []string{"hashString"},
	})
	if err != nil {
		return false, err
	}
	rows := toSlice(toMap(response["arguments"])["torrents"])
	return len(rows) > 0, nil
}

// LookupTorrentSnapshot 在下载器种子快照中按 infohash（优先）或名称定位任务。
// 参数/返回：hash 为 infohash，name 为种子名（两者可只给一个，但不能同时为空）；返回匹配到的快照与是否命中。
// 失败场景：拉取快照失败或未命中时返回 false（失败已记日志，调用方按「未命中」降级）。
// 副作用：可能触发一次全量种子拉取（走 FetchTorrentsCached 的短期缓存，代理模式下首次可能耗时较久）。
//
// 为什么要查快照：下载器上的真实路径以 content_path 为准。种子名经过 TrimSpace 入库后可能和磁盘目录名不一致
// （真实案例：qB 目录名「…-LuckWeb 」末尾带空格），拿库里的 name 去拼路径会拼错。
func (d Downloader) LookupTorrentSnapshot(hash, name string) (TorrentSnapshot, bool) {
	trimmedHash := strings.ToLower(strings.TrimSpace(hash))
	trimmedName := strings.TrimSpace(name)
	if trimmedHash == "" && trimmedName == "" {
		return TorrentSnapshot{}, false
	}
	items, err := d.FetchTorrentsCached()
	if err != nil {
		logx.Warnf(torrentLookupLogModule, "查询种子快照失败 hash=%s name=%s err=%v", trimmedHash, trimmedName, err)
		return TorrentSnapshot{}, false
	}
	if trimmedHash != "" {
		for _, item := range items {
			if strings.EqualFold(strings.TrimSpace(item.Hash), trimmedHash) {
				return item, true
			}
		}
	}
	if trimmedName != "" {
		// 快照 Name 可能已 TrimSpace，先按原样匹配，再按去空白比较；content_path 保持原始大小写与首尾空格。
		for _, item := range items {
			if item.Name == name {
				return item, true
			}
		}
		for _, item := range items {
			if strings.TrimSpace(item.Name) == trimmedName {
				return item, true
			}
		}
	}
	return TorrentSnapshot{}, false
}

// snapshotsContainHash 在种子快照列表里按 infohash 查找任务。
// 参数/返回：items 为快照列表；hash 为小写 infohash；返回是否命中。
// 失败场景：无。
// 副作用：无。
func snapshotsContainHash(items []TorrentSnapshot, hash string) bool {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Hash), hash) {
			logx.Infof(torrentLookupLogModule, "快照命中任务 hash=%s state=%s", hash, item.State)
			return true
		}
	}
	return false
}
