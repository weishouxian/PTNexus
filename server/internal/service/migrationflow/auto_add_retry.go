package migrationflow

import (
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

const (
	autoAddRetryLogModule = "发布-加种补偿"
	// autoAddRetryInterval 是补偿线程的轮询周期：每轮最多领 autoAddRetryBatchSize 条到期记录。
	autoAddRetryInterval = 5 * time.Minute
	// autoAddRetryBatchSize 是单轮补偿上限：加种要走详情页下种 + 下载器写入，
	// 一次领太多会把线程卡在几十分钟的串行循环里，进度也不好看。
	autoAddRetryBatchSize = 10
	// autoAddRetryStartupDelay 是启动后的首轮延迟：避开启动阶段的站点同步/种子同步抢带宽。
	autoAddRetryStartupDelay = 45 * time.Second
)

// StartAutoAddRetryWorker 启动「加种补偿」后台线程。
// 参数/返回：无入参；无返回。
// 失败场景：仓储未初始化时只打日志，不启动（不影响主流程）。
// 副作用：启动一个常驻 goroutine，按 autoAddRetryInterval 扫描并补偿 failed/retrying 记录。
//
// 背景：发布链路里「站点发布成功」和「种子进下载器」是两件事。加种失败时老版本会把
// 「补标签成功」当成「任务已存在」，于是站点上有种子、下载器里没有，一直 0 做种且页面上显示成功。
// 这个线程负责把这类记录（auto_add_status=failed）按退避阶梯自动重新加进下载器。
func (s *MigrateService) StartAutoAddRetryWorker() {
	if s == nil || s.publishLogRepo == nil {
		logx.Warnf(autoAddRetryLogModule, "加种补偿未启动：发种日志仓储未初始化")
		return
	}
	s.autoAddStartOnce.Do(func() {
		s.autoAddStopCh = make(chan struct{})
		go s.runAutoAddRetryWorker()
	})
}

// StopAutoAddRetryWorker 停止补偿线程（服务退出时调用）。
// 参数/返回：无入参；无返回。
// 失败场景：未启动时直接返回。
// 副作用：关闭 stop 通道，goroutine 在下一轮 select 处退出。
func (s *MigrateService) StopAutoAddRetryWorker() {
	if s == nil || s.autoAddStopCh == nil {
		return
	}
	select {
	case <-s.autoAddStopCh:
		// 已关闭，避免重复 close panic
	default:
		close(s.autoAddStopCh)
	}
}

// runAutoAddRetryWorker 是补偿线程主体。
// 参数/返回：无入参；无返回。
// 失败场景：单轮出错只打日志，不退出循环。
// 副作用：周期性地向下载器添加任务并回写 publish_logs。
func (s *MigrateService) runAutoAddRetryWorker() {
	logx.Infof(autoAddRetryLogModule, "加种补偿线程已启动 interval=%s batch=%d max_attempts=%d backoff_minutes=%v",
		autoAddRetryInterval, autoAddRetryBatchSize, autoAddRetryMaxAttempts(), autoAddRetryBackoffMinutes)

	select {
	case <-s.autoAddStopCh:
		return
	case <-time.After(autoAddRetryStartupDelay):
	}

	s.runAutoAddRetryRound()

	ticker := time.NewTicker(autoAddRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.autoAddStopCh:
			logx.Infof(autoAddRetryLogModule, "加种补偿线程已停止")
			return
		case <-ticker.C:
			s.runAutoAddRetryRound()
		}
	}
}

// runAutoAddRetryRound 领取一批到期的待补偿记录并逐条重试。
// 参数/返回：无入参；无返回。
// 失败场景：查询失败只打日志（下一轮再试）。
// 副作用：向下载器添加任务并更新 publish_logs 的补偿状态。
func (s *MigrateService) runAutoAddRetryRound() {
	nowText := formatPublishLogTime(time.Now())
	rows, err := s.publishLogRepo.ListAutoAddPending(autoAddRetryBatchSize, nowText)
	if err != nil {
		logx.Warnf(autoAddRetryLogModule, "查询待补偿记录失败 err=%v", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	logx.Infof(autoAddRetryLogModule, "本轮待补偿 %d 条", len(rows))

	for _, entry := range rows {
		select {
		case <-s.autoAddStopCh:
			return
		default:
		}
		s.retryAutoAddOne(entry)
	}
}

// retryAutoAddOne 对一条记录执行一次补偿。
// 参数/返回：entry 为待补偿的发布记录；无返回。
// 失败场景：状态回写失败或加种失败时只打日志，并把失败原因写到 auto_add_error。
// 副作用：向下载器添加任务；更新 publish_logs 的 auto_add_status/attempts/error/next_at。
func (s *MigrateService) retryAutoAddOne(entry repository.PublishLogEntry) {
	if entry.ID == 0 {
		return
	}

	// 先消耗一次次数并置为 retrying：进程重启或下一轮扫描都不会重复领取同一条。
	attempts := entry.AutoAddAttempts + 1
	if err := s.publishLogRepo.UpdateAutoAddStateByID(entry.ID, repository.AutoAddStatusRetrying, entry.AutoAddError, nil, attempts, true); err != nil {
		logx.Warnf(autoAddRetryLogModule, "标记补偿中失败 log_id=%d err=%v", entry.ID, err)
		return
	}

	result, status := s.ReAddPublishLogToDownloader(map[string]any{
		"id":            entry.ID,
		"downloader_id": strings.TrimSpace(entry.DownloaderID),
	})
	succeeded := status == 200 && result != nil && processingshared.ToBool(result["success"])
	if succeeded {
		logx.Infof(autoAddRetryLogModule, "补偿成功 log_id=%d site=%s attempts=%d name=%s", entry.ID, entry.TargetSite, attempts, entry.Name)
		return
	}

	reason := "重新添加到下载器失败"
	if result != nil {
		if message := strings.TrimSpace(processingshared.ToString(result["message"], "")); message != "" {
			reason = message
		}
	}

	if attempts >= int64(autoAddRetryMaxAttempts()) {
		if err := s.publishLogRepo.UpdateAutoAddStateByID(entry.ID, repository.AutoAddStatusAbandoned, reason, nil, attempts, true); err != nil {
			logx.Warnf(autoAddRetryLogModule, "标记补偿放弃失败 log_id=%d err=%v", entry.ID, err)
		}
		logx.Warnf(autoAddRetryLogModule, "补偿次数用尽，转为人工处理 log_id=%d site=%s attempts=%d reason=%s", entry.ID, entry.TargetSite, attempts, reason)
		return
	}

	nextAt := formatPublishLogTime(time.Now().Add(autoAddRetryDelay(int(attempts) + 1)))
	if err := s.publishLogRepo.UpdateAutoAddStateByID(entry.ID, repository.AutoAddStatusFailed, reason, &nextAt, attempts, true); err != nil {
		logx.Warnf(autoAddRetryLogModule, "回写下一次补偿时间失败 log_id=%d err=%v", entry.ID, err)
	}
	logx.Warnf(autoAddRetryLogModule, "补偿失败 log_id=%d site=%s attempts=%d next_at=%s reason=%s", entry.ID, entry.TargetSite, attempts, nextAt, reason)
}
