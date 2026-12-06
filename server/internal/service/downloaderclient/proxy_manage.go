package downloaderclient

import (
	"encoding/json"
	"fmt"
	"strings"
)

// proxyAddTagsRequest 是发给代理 /api/torrents/add-tags 的请求体。
type proxyAddTagsRequest struct {
	Downloader proxyDownloaderConfig `json:"downloader"`
	Hashes     []string              `json:"hashes"`
	Tags       []string              `json:"tags"`
}

// proxySetLocationRequest 是发给代理 /api/torrents/set-location 的请求体。
type proxySetLocationRequest struct {
	Downloader proxyDownloaderConfig `json:"downloader"`
	Hashes     []string              `json:"hashes"`
	Location   string                `json:"location"`
}

// applyTorrentTagsByProxy 经盒子代理给远程 qB 的已有任务补标签。
// 参数/返回：hashes 为任务 hash，tags 为要追加的标签；成功返回 nil。
// 失败场景：代理地址解析失败、代理不可达/版本过旧、qB 登录失败或接口返回失败时返回 error。
// 副作用：远程 qBittorrent 上任务的标签会被追加。
func (d Downloader) applyTorrentTagsByProxy(hashes, tags []string) error {
	proxyIP, proxyPort, originPort, err := d.proxyEndpoint()
	if err != nil {
		return err
	}
	payload := proxyAddTagsRequest{
		Downloader: d.proxyDownloaderConfigFor(originPort),
		Hashes:     compactStrings(hashes),
		Tags:       compactStrings(tags),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("构造代理打标签请求失败: %w", err)
	}
	result, err := d.doProxyWrite("打标签", proxyAddTagsPath, proxyIP, proxyPort, body, "application/json")
	if err != nil {
		return err
	}
	return proxyWriteResultError("打标签", result)
}

// setLocationByProxy 经盒子代理更改远程 qB 任务的保存路径。
// 参数/返回：hashes 为任务 hash，newPath 为目标目录；成功返回 nil。
// 失败场景：代理地址解析失败、代理不可达/版本过旧、qB 登录失败或接口返回失败时返回 error。
// 副作用：远程 qBittorrent 会把任务文件移动到新目录。
func (d Downloader) setLocationByProxy(hashes []string, newPath string) error {
	proxyIP, proxyPort, originPort, err := d.proxyEndpoint()
	if err != nil {
		return err
	}
	payload := proxySetLocationRequest{
		Downloader: d.proxyDownloaderConfigFor(originPort),
		Hashes:     compactStrings(hashes),
		Location:   strings.TrimSpace(newPath),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("构造代理改路径请求失败: %w", err)
	}
	result, err := d.doProxyWrite("更改保存路径", proxySetLocationPath, proxyIP, proxyPort, body, "application/json")
	if err != nil {
		return err
	}
	return proxyWriteResultError("更改保存路径", result)
}
