package torrentdata

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// syncMetaSettingKey 是「最近一次获取下载器数据」快照在 app_settings 里的键。
// 存库而不是只放内存，是为了进程重启后首页/列表页仍能显示上一次同步时间与磁盘余量。
const syncMetaSettingKey = "downloader_sync_meta"

// DownloaderSpaceInfo 描述某台下载器在最近一次同步时的磁盘剩余空间与同步时间。
type DownloaderSpaceInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	FreeBytes int64  `json:"free_bytes"`
	// SyncedAt 是该下载器自己最近一次同步成功的时间；各台频率不同，时间也可能不同。
	SyncedAt string `json:"synced_at,omitempty"`
	// Error 只在「这次没取到空间」时非空，用于页面区分「未知」与「真的 0」。
	Error string `json:"error,omitempty"`
}

// DownloaderSyncMeta 是最近一次获取下载器数据的汇总信息。
type DownloaderSyncMeta struct {
	// SyncedAt 是「任意下载器最近一次同步成功」的时间，按下载器独立频率轮询后它只作概览。
	SyncedAt    string                `json:"synced_at"`
	Downloaders []DownloaderSpaceInfo `json:"downloaders"`
}

// saveSyncMeta 把本轮同步时间与各下载器剩余空间合并写入 app_settings。
// 参数/返回：meta 为本轮汇总；无返回。
// 失败场景：未注入 app_settings 仓库或写库失败时只记日志，不影响同步结果。
// 副作用：覆盖 app_settings 中的 downloader_sync_meta。
//
// 之所以按 ID 合并而不是整表覆盖：定时任务现在按每台下载器各自的频率逐台同步，
// 每轮只涉及一台，整表覆盖会把其它下载器的时间和余量清空。
func (s *TorrentDataService) saveSyncMeta(meta DownloaderSyncMeta) {
	if s == nil || s.appSettingsRepo == nil {
		return
	}
	merged := s.GetSyncMeta()
	indexByID := make(map[string]int, len(merged.Downloaders))
	for index, item := range merged.Downloaders {
		indexByID[item.ID] = index
	}
	for _, item := range meta.Downloaders {
		index, exists := indexByID[item.ID]
		if !exists {
			merged.Downloaders = append(merged.Downloaders, item)
			continue
		}
		if strings.TrimSpace(item.SyncedAt) == "" {
			// 本轮没同步成功：只刷新错误信息，保留上次成功的时间与余量，
			// 避免一次网络抖动就把页面上已有的可用空间抹成「未知」。
			previous := merged.Downloaders[index]
			previous.Error = item.Error
			merged.Downloaders[index] = previous
			continue
		}
		merged.Downloaders[index] = item
	}
	if meta.SyncedAt > merged.SyncedAt {
		merged.SyncedAt = meta.SyncedAt
	}

	content, err := json.Marshal(merged)
	if err != nil {
		logx.Warnf(refreshLogModule, "序列化下载器同步快照失败 err=%v", err)
		return
	}
	if err := s.appSettingsRepo.SaveValue(syncMetaSettingKey, string(content)); err != nil {
		logx.Warnf(refreshLogModule, "写入下载器同步快照失败 err=%v", err)
	}
}

// GetSyncMeta 读取最近一次获取下载器数据的时间与各下载器剩余空间。
// 参数/返回：返回汇总结构；从未同步过或读取失败时返回空结构（SyncedAt 为空）。
// 失败场景：未注入仓库或解析失败时返回空结构，不返回错误。
// 副作用：无，只读数据库。
func (s *TorrentDataService) GetSyncMeta() DownloaderSyncMeta {
	empty := DownloaderSyncMeta{Downloaders: []DownloaderSpaceInfo{}}
	if s == nil || s.appSettingsRepo == nil {
		return empty
	}
	raw, exists, err := s.appSettingsRepo.LoadValue(syncMetaSettingKey)
	if err != nil {
		logx.Warnf(refreshLogModule, "读取下载器同步快照失败 err=%v", err)
		return empty
	}
	if !exists || strings.TrimSpace(raw) == "" {
		return empty
	}
	meta := DownloaderSyncMeta{}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		logx.Warnf(refreshLogModule, "解析下载器同步快照失败 err=%v", err)
		return empty
	}
	if meta.Downloaders == nil {
		meta.Downloaders = []DownloaderSpaceInfo{}
	}
	return meta
}

// nowSyncTime 返回统一格式的同步时间文本。
func nowSyncTime() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
