package migrationflow

import (
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

// resolveDownloaderQueueConfig 按下载器覆盖发布队列的调度参数。
// 参数/返回：base 为全局队列配置；downloaderID 为任务所属下载器；返回该下载器队列实际生效的配置。
// 覆盖规则：publish_concurrency 决定该下载器队列每轮最多领取几条（默认沿用全局 MaxWorkers）；
// 触发条件阈值仍是全局配置，但判断用的是该下载器自身的统计数据，各下载器互不影响。
// 失败场景：服务或配置不可用、未匹配到下载器时原样返回 base。
// 副作用：只读配置。
func (s *MigrateService) resolveDownloaderQueueConfig(base publishQueueConfig, downloaderID string) publishQueueConfig {
	out := base
	id := strings.TrimSpace(downloaderID)
	if id == "" || s == nil || s.cfg == nil {
		return out
	}
	root := s.cfg.Get()
	if root == nil {
		return out
	}

	for _, item := range downloaderConfigList(root["downloaders"]) {
		if strings.TrimSpace(processingshared.ToString(item["id"], "")) != id {
			continue
		}
		if value, exists := item["publish_concurrency"]; exists {
			if parsed := int(processingshared.ToFloat(value)); parsed > 0 {
				out.MaxWorkers = clampInt(parsed, 1, publishPacingMaxConcurrency)
			}
		}
		break
	}
	return out
}

// queueAppendBaseTime 返回本批次入队在该下载器队列时间轴上的基准时间（新任务不插队）。
// 参数/返回：downloaderID 为下载器 ID；now 为当前时间；interval 为该下载器的发种间隔（<=0 表示未启用节奏）。
// 返回规则：
//   - 队列里已有更晚的计划时间（scheduled_at）时：未启用节奏 → 直接用队尾时间（紧跟在已排队任务之后）；
//     启用节奏 → 队尾再顺延一个间隔（本批次整体排在上一批的最后一波之后）。
//   - 队列里没有更晚的计划时间，或查询失败 → 返回 now（可立即参与发布）。
//
// 队尾只认 scheduled_at（发布节奏位置），不认 next_run_at（门控/重试的临时等待）。
// 「立即发布」不走本函数：它从当前时间起按同一套下载器节奏分波，不参与队列排队。
// 失败场景：查询队列尾部失败时记录日志并退回 now（不影响入队）。
// 副作用：读取 publish_queue_tasks。
func (s *MigrateService) queueAppendBaseTime(downloaderID string, now time.Time, interval time.Duration) time.Time {
	if s == nil || s.queueRepo == nil {
		return now
	}
	latest, err := s.queueRepo.LatestQueuedScheduledAt(downloaderID)
	if err != nil {
		logx.Warnf(publishQueueLogModule, "读取下载器队列尾部时间失败 downloader_id=%s err=%v", strings.TrimSpace(downloaderID), err)
		return now
	}
	if latest == nil || !latest.After(now) {
		return now
	}
	if interval <= 0 {
		return *latest
	}
	return latest.Add(interval)
}

// publishQueueWaveBase 返回本批次在该下载器队列时间轴上的起始基准时间。
// 参数/返回：strict=true 表示「只入队、不立即执行」（自动发种等后台场景）——
// 队列空着也先顺延一个间隔，避免整理完就被队列立刻领走；其余情况沿用 queueAppendBaseTime。
// concurrency 为本轮生效的「每波个数」，>1 且队尾那一波还没排满时复用同一计划时间，
// 让逐条入队的自动发种也能凑成一批；否则每条都会往后推一个间隔，并发名额永远空着。
// 第二个返回值是该波已占用的名额，调用方据此继续分波（填满当前波后再开新波）。
// 失败场景：无（队列查询失败时 queueAppendBaseTime 内部退回 now）。副作用：只读队列。
func (s *MigrateService) publishQueueWaveBase(downloaderID string, now time.Time, interval time.Duration, strict bool, concurrency int) (time.Time, int) {
	if strict && interval > 0 && concurrency > 1 && s != nil && s.queueRepo != nil {
		latest, count, err := s.queueRepo.LatestQueuedWave(downloaderID)
		if err != nil {
			logx.Warnf(publishQueueLogModule, "读取下载器队尾波次失败 downloader_id=%s err=%v", strings.TrimSpace(downloaderID), err)
		} else if latest != nil && latest.After(now) && count < concurrency {
			// 队尾那一波还有空位：直接并入，不新开一波。
			return *latest, count
		}
	}
	base := s.queueAppendBaseTime(downloaderID, now, interval)
	if strict && interval > 0 && !base.After(now) {
		return now.Add(interval), 0
	}
	return base, 0
}
