package torrentdata

import (
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
	"github.com/pt-nexus/server/internal/service/torrentcache"
)

const (
	healLogModule = "空壳种子自愈"
	// healBatchLimit 限制单轮修复数量：缓存里可能一次坏掉几十上百个，
	// 一次性全加会把下载器的加种队列打满，反而拖慢正常同步。
	healBatchLimit = 10
	// healMinFreeBytes 是允许修复所需的最低剩余空间（10GB）。
	// 磁盘还满着的时候重加种子必然失败，只会白折腾一遍并刷日志。
	healMinFreeBytes = int64(10) << 30
	// healRetryCooldown 是同一 hash 修复失败后的冷却时间，避免每轮同步都重试同一个坏种。
	healRetryCooldown = 6 * time.Hour
	// healMissingCacheCooldown 是缓存缺失时的冷却时间（更长）：这类只能回站重下，重试没意义。
	healMissingCacheCooldown = 24 * time.Hour
	// healCooldownRetention 是冷却表的清理阈值。
	healCooldownRetention = 48 * time.Hour
)

var (
	healCooldownMu sync.Mutex
	healCooldown   = map[string]time.Time{}
)

// shellCandidate 表示一条待修复的空壳任务及其所属下载器。
type shellCandidate struct {
	downloader downloaderclient.Downloader
	snapshot   downloaderclient.TorrentSnapshot
}

// isBrokenShell 判定快照是否为「元数据已丢失的空壳任务」。
//
// 判据必须组合三个字段，不能只看 State：formatTorrentState 会把 qB 的 metaDL
// 归一化成「下载中」，从 State 上完全看不出异常。
//   - Size<=0：元数据丢失，算不出任务大小；
//   - Progress==0：进度归零；
//   - Uploaded>0：历史上真的下载并上传过，排除「刚用磁力添加、还在取元数据」的正常任务
//     （这类任务 uploaded 必然为 0）。
func isBrokenShell(snapshot downloaderclient.TorrentSnapshot) bool {
	if snapshot.Size > 0 || snapshot.Progress > 0 || snapshot.Uploaded <= 0 {
		return false
	}
	// 到这里说明：算不出大小、进度为 0、但历史上传过数据。
	// qB 的 metaDL 空壳与「刚用磁力添加、还在取元数据」的正常任务在 size/progress 上完全一样，
	// 只有 uploaded 能区分：后者从没跑过，上传量必然为 0。
	return true
}

// collectShellCandidates 从本轮快照里筛出空壳任务。
// 参数/返回：downloader 为快照所属下载器；snapshots 为本轮全量快照；返回候选列表。
// 失败场景：无。
// 副作用：无。
func collectShellCandidates(downloader downloaderclient.Downloader, snapshots []downloaderclient.TorrentSnapshot) []shellCandidate {
	candidates := make([]shellCandidate, 0, 4)
	for _, snapshot := range snapshots {
		if !isBrokenShell(snapshot) {
			continue
		}
		candidates = append(candidates, shellCandidate{downloader: downloader, snapshot: snapshot})
	}
	return candidates
}

// healBrokenShells 用本地缓存把空壳任务重新加回下载器。
// 参数/返回：candidates 为本轮筛出的空壳；knownFreeSpace 为本轮拉种子时顺带取到的磁盘余量（按下载器 ID）。
// 返回成功修复条数。
// 失败场景：缓存缺失、空间不足、下载器接口异常时跳过该条并记录日志，不返回错误。
// 副作用：会删除空壳任务（不删文件）并按原保存路径重新加种，同时清理种子快照缓存。
func (s *TorrentDataService) healBrokenShells(candidates []shellCandidate, knownFreeSpace map[string]int64) int {
	if len(candidates) == 0 {
		return 0
	}
	pruneHealCooldown()

	freeSpaceChecked := map[string]bool{}
	freeSpaceOK := map[string]bool{}
	healed := 0

	for _, candidate := range candidates {
		if healed >= healBatchLimit {
			logx.Infof(healLogModule, "本轮已达修复上限 limit=%d 剩余=%d 顺延到下一轮", healBatchLimit, len(candidates)-healed)
			break
		}
		snapshot := candidate.snapshot
		downloader := candidate.downloader

		if healInCooldown(snapshot.Hash) {
			continue
		}

		// 同一轮内每个下载器只判断一次剩余空间：优先用同步时顺手取到的值，
		// 缺失（例如代理未返回）才回落到单独查询，避免为自愈再登录一次下载器。
		if !freeSpaceChecked[downloader.ID] {
			freeSpaceChecked[downloader.ID] = true
			freeBytes, known := knownFreeSpace[downloader.ID]
			if !known || freeBytes <= 0 {
				var err error
				freeBytes, err = downloader.FetchFreeSpaceBytes()
				if err != nil {
					logx.Warnf(healLogModule, "查询下载器剩余空间失败，跳过修复 downloader=%s err=%v", downloader.Name, err)
					freeSpaceOK[downloader.ID] = false
				} else if freeBytes < healMinFreeBytes {
					logx.Warnf(healLogModule, "下载器剩余空间不足，暂停修复 downloader=%s free_bytes=%d threshold=%d", downloader.Name, freeBytes, healMinFreeBytes)
					freeSpaceOK[downloader.ID] = false
				} else {
					freeSpaceOK[downloader.ID] = true
				}
			} else if freeBytes < healMinFreeBytes {
				logx.Warnf(healLogModule, "下载器剩余空间不足，暂停修复 downloader=%s free_bytes=%d threshold=%d", downloader.Name, freeBytes, healMinFreeBytes)
				freeSpaceOK[downloader.ID] = false
			} else {
				freeSpaceOK[downloader.ID] = true
			}
		}
		if !freeSpaceOK[downloader.ID] {
			continue
		}

		content, err := torrentcache.Read(snapshot.Hash)
		if err != nil {
			markHealCooldown(snapshot.Hash, healMissingCacheCooldown)
			logx.Warnf(healLogModule, "空壳任务缺少本地缓存，需回站重下 hash=%s name=%s downloader=%s", snapshot.Hash, snapshot.Name, downloader.Name)
			continue
		}

		// 先删空壳（保留文件），再加回同一个 infohash：文件本来就在，校验通过后即可继续做种。
		if err := downloader.DeleteTorrents([]string{snapshot.Hash}, false); err != nil {
			markHealCooldown(snapshot.Hash, healRetryCooldown)
			logx.Warnf(healLogModule, "删除空壳任务失败 hash=%s downloader=%s err=%v", snapshot.Hash, downloader.Name, err)
			continue
		}
		options := downloaderclient.AddTorrentOptions{Paused: false, Tags: snapshot.Tags}
		if err := downloader.AddTorrentDataWithOptions(content, snapshot.Name+".torrent", snapshot.SavePath, options); err != nil {
			markHealCooldown(snapshot.Hash, healRetryCooldown)
			logx.Warnf(healLogModule, "重新加种失败 hash=%s name=%s downloader=%s err=%v", snapshot.Hash, snapshot.Name, downloader.Name, err)
			continue
		}

		clearHealCooldown(snapshot.Hash)
		healed++
		logx.Infof(healLogModule, "空壳任务已恢复 hash=%s name=%s downloader=%s size=%d uploaded=%d", snapshot.Hash, snapshot.Name, downloader.Name, snapshot.Size, snapshot.Uploaded)
	}

	if healed > 0 {
		downloaderclient.InvalidateTorrentSnapshotCache()
	}
	return healed
}

// healEnabled 从配置读取自愈开关，缺省开启。
func (s *TorrentDataService) healEnabled() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	settings := s.cfg.Get()
	return toBool(settings["torrent_heal_enabled"], true)
}

func healInCooldown(hash string) bool {
	healCooldownMu.Lock()
	defer healCooldownMu.Unlock()
	until, ok := healCooldown[hash]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(healCooldown, hash)
		return false
	}
	return true
}

func markHealCooldown(hash string, duration time.Duration) {
	healCooldownMu.Lock()
	defer healCooldownMu.Unlock()
	healCooldown[hash] = time.Now().Add(duration)
}

func clearHealCooldown(hash string) {
	healCooldownMu.Lock()
	defer healCooldownMu.Unlock()
	delete(healCooldown, hash)
}

// pruneHealCooldown 清理过期的冷却记录，避免表无限增长。
func pruneHealCooldown() {
	healCooldownMu.Lock()
	defer healCooldownMu.Unlock()
	now := time.Now()
	for hash, until := range healCooldown {
		if now.After(until.Add(healCooldownRetention)) {
			delete(healCooldown, hash)
		}
	}
}
