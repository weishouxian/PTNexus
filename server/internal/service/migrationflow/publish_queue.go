package migrationflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	acquirefetch "github.com/pt-nexus/server/internal/service/acquire/fetch"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
	processingpersist "github.com/pt-nexus/server/internal/service/processing/persist"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
	publishworkflow "github.com/pt-nexus/server/internal/service/publish/workflow"
	"gorm.io/gorm"
)

const (
	publishQueueLogModule  = "发布-队列"
	queueAutoAddNotRunJSON = `{"success": false, "message": "未执行"}`
	// publishQueueWakeMaxRounds 限制单次手动唤醒最多连续消费的轮数，避免积压时长期占住队列线程。
	publishQueueWakeMaxRounds = 50

	// 发布节奏「最近新增做种数」的统计口径，与原发布前预检查保持一致：
	// 只统计最近 24 小时内新增、连接种子数少于 5、分享率不超过 1.2 且有实际上传速度的做种。
	recentSeedWindowSeconds = int64(86400)
	recentSeedMinLeechers   = int64(5)
	recentSeedRatioIgnore   = 1.2
)

type publishQueueConfig struct {
	Enabled          bool
	MaxQueueSize     int64
	MaxRetries       int
	MaxRetryDelaySec int
	// MaxWorkers 是单个下载器队列每轮最多领取的任务数（全局默认值）；
	// 下载器配置里的 publish_concurrency 会覆盖它，形成各下载器自己的并发数。
	MaxWorkers         int
	MonitorIntervalSec int
	RetryDelayBase     int
	TaskCleanupHours   int

	TriggerRecentCountBelow     int
	TriggerUploadSpeedBelowMBps float64
}

// InitPublishQueue 初始化发布队列依赖。
// 参数/返回：queueRepo 用于持久化队列任务；statsRepo 用于读取下载器速度（可为 nil）；无返回值。
// 失败场景：参数为空时仅记录日志并跳过初始化，避免启动阶段 panic。
// 副作用：写入服务内部依赖引用（不启动线程）。
func (s *MigrateService) InitPublishQueue(queueRepo *repository.PublishQueueRepository, statsRepo *repository.StatsRepository) {
	if s == nil {
		return
	}
	if queueRepo == nil {
		logx.Warnf(publishQueueLogModule, "初始化发布队列失败：queueRepo 为空")
		return
	}
	s.queueRepo = queueRepo
	s.statsRepo = statsRepo
}

// SetPublishQueueScheduledSeedContinueHook 注入发布队列“定时发种可继续下一种子”的外部通知回调。
// 触发时机：定时发种队列任务确定性跳过（目标站点已存在、预检查限制等）时调用。
// 参数/返回：fn 接收队列任务 trigger（格式 sched:<taskID>）与 countAsSkipped
// （true 表示本次结果属确定性跳过，调度侧需把已计入的「已发布」改判为「跳过」）；无返回值。
// 失败场景：服务为空时忽略。
// 副作用：保存回调引用，队列任务完成时可能触发定时发种调度。
func (s *MigrateService) SetPublishQueueScheduledSeedContinueHook(fn func(trigger string, countAsSkipped bool)) {
	if s == nil {
		return
	}
	s.publishQueueScheduledSeedContinueHook = fn
}

// StartPublishQueueWorker 启动发布队列后台监控线程（重复调用仅生效一次）。
// 参数/返回：无参数无返回。
// 失败场景：队列仓储未初始化时会记录日志并直接返回，不会影响主服务启动。
// 副作用：启动 goroutine，周期性领取队列任务并触发发布流程。
func (s *MigrateService) StartPublishQueueWorker() {
	if s == nil {
		return
	}
	s.queueStartOnce.Do(func() {
		if s.queueRepo == nil || s.queueRepo.DB() == nil {
			logx.Warnf(publishQueueLogModule, "发布队列未启动：仓储未初始化")
			return
		}
		s.queueStopCh = make(chan struct{})
		s.queueDoneCh = make(chan struct{})
		s.queueWakeCh = make(chan struct{}, 1)
		go s.runPublishQueueWorker()
	})
}

func (s *MigrateService) runPublishQueueWorker() {
	defer close(s.queueDoneCh)

	cfg := s.resolvePublishQueueConfig()
	intervalSec := clampInt(cfg.MonitorIntervalSec, 5, 3600)
	ticker := time.NewTicker(time.Duration(intervalSec) * time.Second)
	defer ticker.Stop()

	logx.Infof(publishQueueLogModule, "发布队列线程已启动 interval=%ds enabled=%v workers_per_downloader=%d（按下载器分桶）", intervalSec, cfg.Enabled, clampInt(cfg.MaxWorkers, 1, 20))

	// 「立即发布」的进度记录（dispatched）依赖进程内的实时 runner 推进，
	// 服务重启后不会再有线程执行它们，统一标记为失败，避免进度页留下永远「待发布」的僵尸记录。
	if s.queueRepo != nil {
		if count, err := s.queueRepo.FailStaleDispatchedTasks("服务重启，立即发布任务未执行"); err != nil {
			logx.Warnf(publishQueueLogModule, "清理残留的立即发布进度记录失败 err=%v", err)
		} else if count > 0 {
			logx.Infof(publishQueueLogModule, "已把 %d 条残留的立即发布进度记录标记为失败", count)
		}
		// 同理，进程内执行者已随重启消失：残留的「发布中」任务放回队列重新排队，
		// 否则它们会永远挂在进度页最前面（列表顺序就不再等于实际发布顺序）。
		// 中断超过时限的直接判失败：重跑会把过期内容重新发到站点（曾把 8 月的任务重发出去）。
		if requeued, discarded, err := s.queueRepo.RequeueStaleRunningTasks(time.Now()); err != nil {
			logx.Warnf(publishQueueLogModule, "回收残留的发布中任务失败 err=%v", err)
		} else {
			if requeued > 0 {
				logx.Infof(publishQueueLogModule, "已把 %d 条残留的「发布中」任务放回队列", requeued)
			}
			if discarded > 0 {
				logx.Infof(publishQueueLogModule, "已把 %d 条中断超时的「发布中」任务标记为失败（不自动重跑）", discarded)
			}
		}
	}

	lastCleanup := time.Now()
	for {
		select {
		case <-s.queueStopCh:
			logx.Infof(publishQueueLogModule, "发布队列线程已停止")
			return
		case <-s.queueWakeCh:
			// 手动唤醒（立即发布 / 发布下一波）：连续消费到没有可执行任务为止。
			// 单轮只领 MaxWorkers 条，若只跑一轮，手动提前的一波会被轮询周期拆散，达不到"立即发这一波"的效果。
			if !cfg.Enabled {
				continue
			}
			for round := 0; round < publishQueueWakeMaxRounds; round++ {
				select {
				case <-s.queueStopCh:
					logx.Infof(publishQueueLogModule, "发布队列线程已停止")
					return
				default:
				}
				if s.drainPublishQueueOnce(cfg) == 0 {
					break
				}
			}
		case <-ticker.C:
			cfg = s.resolvePublishQueueConfig()
			newInterval := clampInt(cfg.MonitorIntervalSec, 5, 3600)
			if newInterval != intervalSec {
				intervalSec = newInterval
				ticker.Reset(time.Duration(intervalSec) * time.Second)
				logx.Infof(publishQueueLogModule, "队列轮询间隔已更新 interval=%ds", intervalSec)
			}

			if !cfg.Enabled {
				continue
			}

			s.drainPublishQueueOnce(cfg)

			if cfg.TaskCleanupHours > 0 && time.Since(lastCleanup) >= 30*time.Minute {
				lastCleanup = time.Now()
				cutoff := time.Now().Add(-time.Duration(cfg.TaskCleanupHours) * time.Hour)
				if deleted, err := s.queueRepo.CleanupFinishedTasks(cutoff); err != nil {
					logx.Warnf(publishQueueLogModule, "清理旧队列任务失败 err=%v", err)
				} else if deleted > 0 {
					logx.Infof(publishQueueLogModule, "已清理旧队列任务 deleted=%d cutoff=%s", deleted, cutoff.Format(time.RFC3339))
				}
			}
		}
	}
}

// EnqueuePublishQueue 将"选择站点发布"步骤生成的 payload 写入发布队列，等待后台触发。
// 参数/返回：payload 与发布接口一致（支持 targetSites/targetSite），必须包含 task_id 与 upload_data；返回入队结果与 HTTP 状态码。
// 失败场景：参数缺失、上下文过期、队列已满或入库失败时返回对应错误。
// 副作用：写入 publish_queue_tasks 与 publish_logs。
func (s *MigrateService) EnqueuePublishQueue(payload map[string]any) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}
	if payload == nil {
		payload = map[string]any{}
	}

	cfg := s.resolvePublishQueueConfig()
	if !cfg.Enabled {
		return map[string]any{"success": false, "message": "队列功能已关闭"}, 400
	}

	taskID := strings.TrimSpace(processingshared.ToString(payload["task_id"], processingshared.ToString(payload["taskId"], "")))
	if taskID == "" {
		return map[string]any{"success": false, "message": "缺少 task_id 参数"}, 400
	}

	uploadData, ok := payload["upload_data"].(map[string]any)
	if !ok || uploadData == nil {
		return map[string]any{"success": false, "message": "缺少 upload_data 参数"}, 400
	}

	ctx, ok := s.contextState.Get(taskID)
	if !ok {
		return map[string]any{"success": false, "message": "任务上下文已过期，请重新打开编辑面板后再加入下载器发布队列"}, 400
	}

	targetSites := processingshared.ToStringSlice(payload["targetSites"])
	if len(targetSites) == 0 {
		targetSites = processingshared.ToStringSlice(payload["target_sites"])
	}
	if len(targetSites) == 0 {
		if single := strings.TrimSpace(processingshared.ToString(payload["targetSite"], "")); single != "" {
			targetSites = []string{single}
		}
	}
	if len(targetSites) == 0 {
		return map[string]any{"success": false, "message": "缺少 targetSites 参数"}, 400
	}

	// 入队顺序决定同一批目标站的计划发布时间先后（队尾只按 scheduled_at 排队），
	// 因此这里必须按站点管理的排序序号重排，否则队列会按勾选顺序发种。
	targetSites = s.sortPublishTargetsBySiteOrder(targetSites)

	// 站点管理里关掉「可发种站」的站点不再入队：多站一次入队时只跳过这些站点、其余照发。
	// 前端选择站点时已按 can_publish 过滤，这里兜住页面状态过期（关站点前打开的页面）与接口直调。
	targetSites, closedTargetSites := s.splitClosedPublishTargets(targetSites)
	if len(targetSites) == 0 {
		return map[string]any{"success": false, "message": "目标站点均已关闭「可发种站」：" + strings.Join(closedTargetSites, "、")}, 400
	}

	if cfg.MaxQueueSize > 0 {
		active, err := s.queueRepo.CountActiveTasks()
		if err != nil {
			logx.Warnf(publishQueueLogModule, "统计队列任务失败 err=%v", err)
		} else if active+int64(len(targetSites)) > cfg.MaxQueueSize {
			return map[string]any{"success": false, "message": fmt.Sprintf("队列已满（当前 %d / 上限 %d）", active, cfg.MaxQueueSize)}, 400
		}
	}

	groupID := s.newID("queue")
	now := time.Now()
	nowText := now.Format(repository.PublishQueueTimeLayout)

	sourceSite := strings.TrimSpace(processingshared.ToString(payload["sourceSite"], processingshared.ToString(payload["source_site"], "")))
	if sourceSite == "" {
		sourceSite = strings.TrimSpace(ctx.SourceNickname)
	}
	if sourceSite == "" {
		sourceSite = strings.TrimSpace(ctx.SiteName)
	}

	torrentID := strings.TrimSpace(ctx.TorrentID)
	if torrentID == "" {
		torrentID = strings.TrimSpace(processingshared.ToString(uploadData["torrent_id"], processingshared.ToString(payload["torrent_id"], "")))
	}

	title, subtitle := resolvePublishLogTitleFromUploadData(uploadData, firstNonEmptyString(strings.TrimSpace(ctx.Name), torrentID))
	if title == "" {
		title = strings.TrimSpace(firstNonEmptyString(ctx.Name, torrentID))
	}
	uploadData["title"] = title

	downloaderID := strings.TrimSpace(processingshared.ToString(payload["downloaderId"], processingshared.ToString(payload["downloader_id"], "")))
	if downloaderID == "" {
		downloaderID = strings.TrimSpace(ctx.DownloaderID)
	}
	// 按下载器拆队列后每条任务必须有明确归属；缺失时回退到默认下载器，避免落进无归属的默认桶。
	if downloaderID == "" {
		downloaderID = strings.TrimSpace(s.resolveDefaultPublishDownloaderID())
	}

	scene := strings.TrimSpace(processingshared.ToString(payload["publish_scene"], ""))
	trigger := "queue"

	normalizedPayload := map[string]any{}
	for key, value := range payload {
		normalizedPayload[key] = value
	}
	normalizedPayload["publish_trigger"] = trigger
	normalizedPayload["queue_group_id"] = groupID

	uploadBytes, _ := json.Marshal(uploadData)
	ctxBytes, _ := json.Marshal(ctx)

	scheduledAt := (*time.Time)(nil)
	if rawScheduled := strings.TrimSpace(processingshared.ToString(payload["scheduled_at"], "")); rawScheduled != "" {
		if t, err := time.Parse(time.RFC3339, rawScheduled); err == nil {
			scheduledAt = &t
		} else if t, err := time.Parse("2006-01-02 15:04:05", rawScheduled); err == nil {
			scheduledAt = &t
		}
	}

	// 可发种时间检查：未到可发种时间不能发种；仅当计划发布时间不早于可发种时间时允许入队等待。
	if publishAt, notReached := s.resolveSeedPublishAtNotReached(torrentID, now); notReached && (scheduledAt == nil || scheduledAt.Before(publishAt)) {
		return map[string]any{"success": false, "message": publishAtBlockMessage(publishAt)}, 400
	}

	queueTasks := make([]repository.PublishQueueTask, 0, len(targetSites))
	// 发布节奏：多个目标站按「并发数」分波、每波间隔「分钟间隔」，错开计划发布时间。
	// 页面（「选择发布站点」步骤）填了「发种间隔时间」>0 时以页面值为准，并发仍取该下载器配置。
	publishInterval, pacingConcurrency := s.resolvePublishPacing(
		downloaderID,
		resolvePayloadPublishIntervalMinutes(payload),
		resolvePayloadPublishConcurrency(payload),
	)
	// 该下载器自己的队列时间轴：新入队的一律排在已有任务之后（不插队）。
	// 未启用节奏时直接用队尾时间；启用节奏时队尾再顺延一个间隔，按波次错开。
	waveBase := s.queueAppendBaseTime(downloaderID, now, publishInterval)
	waveIndex := 0
	for _, target := range targetSites {
		targetSite := strings.TrimSpace(target)
		if targetSite == "" {
			continue
		}

		// 显式 scheduled_at 优先；否则由该下载器队列的波次推算本站的计划发布时间。
		plannedAt := scheduledAt
		if plannedAt == nil {
			if publishInterval > 0 {
				wave := waveIndex / pacingConcurrency
				if wave > 0 || waveBase.After(now) {
					planned := waveBase.Add(time.Duration(wave) * publishInterval)
					plannedAt = &planned
				}
			} else if waveBase.After(now) {
				// 无节奏但队列里还有排到更晚的任务：本批排在这些任务之后，等它们发完再发。
				planned := waveBase
				plannedAt = &planned
			}
		}
		waveIndex++

		taskPayload := map[string]any{}
		for key, value := range normalizedPayload {
			taskPayload[key] = value
		}
		taskPayload["targetSite"] = targetSite
		delete(taskPayload, "targetSites")
		delete(taskPayload, "target_sites")

		taskPayloadBytes, _ := json.Marshal(taskPayload)

		record := repository.PublishQueueTask{
			GroupID:        groupID,
			Status:         repository.PublishQueueStatusQueued,
			TaskID:         taskID,
			Trigger:        trigger,
			Scene:          scene,
			TorrentID:      torrentID,
			SourceSite:     sourceSite,
			TargetSite:     targetSite,
			DownloaderID:   downloaderID,
			Title:          title,
			Subtitle:       subtitle,
			PayloadJSON:    string(taskPayloadBytes),
			UploadDataJSON: string(uploadBytes),
			ContextJSON:    string(ctxBytes),
			AttemptCount:   0,
			NextRunAt:      nil,
			ScheduledAt:    nil,
			StartedAt:      nil,
			FinishedAt:     nil,
			LastError:      "",
			LastResult:     "",
			CreatedAt:      nowText,
			UpdatedAt:      nowText,
		}

		if plannedAt != nil {
			value := plannedAt.Format(repository.PublishQueueTimeLayout)
			record.ScheduledAt = &value
			record.NextRunAt = &value
		} else {
			value := nowText
			record.NextRunAt = &value
		}

		queueTasks = append(queueTasks, record)
	}

	if len(queueTasks) == 0 {
		return map[string]any{"success": false, "message": "没有可入队的站点"}, 400
	}

	createdTasks, err := s.queueRepo.EnqueueTasks(queueTasks)
	if err != nil {
		return map[string]any{"success": false, "message": "入队失败: " + err.Error()}, 500
	}
	s.insertQueuedPublishLogs(createdTasks)

	logx.Infof(publishQueueLogModule, "已入队 group_id=%s task_id=%s torrent_id=%s sites=%d", groupID, taskID, torrentID, len(queueTasks))
	response := map[string]any{
		"success":  true,
		"message":  fmt.Sprintf("已加入下载器发布队列（%d 个站点，下载器：%s）", len(queueTasks), firstNonEmptyString(downloaderID, "默认")),
		"group_id": groupID,
		"count":    len(queueTasks),
	}
	if len(closedTargetSites) > 0 {
		response["message"] = fmt.Sprintf("%s；已跳过关闭「可发种站」的站点：%s", response["message"], strings.Join(closedTargetSites, "、"))
		response["skipped_sites"] = closedTargetSites
	}
	return response, 200
}

// EnqueuePublishQueueBatch 将"一站多种"批量转种请求批量写入发布队列。
// 参数/返回：payload 需包含 target_site_name 与 seeds；返回批量入队统计（group_id/publish_trigger/requested/queued/skipped）。
// 失败场景：参数缺失、队列未初始化/关闭、队列上限不足、入库失败时返回 4xx/5xx。
// 副作用：写入 publish_queue_tasks 与 publish_logs。
func (s *MigrateService) EnqueuePublishQueueBatch(payload map[string]any) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}
	if payload == nil {
		payload = map[string]any{}
	}

	cfg := s.resolvePublishQueueConfig()
	if !cfg.Enabled {
		return map[string]any{"success": false, "message": "队列功能已关闭"}, 400
	}

	targetSite := strings.TrimSpace(processingshared.ToString(payload["target_site_name"], processingshared.ToString(payload["targetSite"], processingshared.ToString(payload["target_site"], ""))))
	if targetSite == "" {
		return map[string]any{"success": false, "message": "缺少 target_site_name 参数"}, 400
	}
	// 目标站已关闭「可发种站」：整批直接拒绝，不生成注定会被执行期拦下的队列任务。
	if _, closedSites := s.splitClosedPublishTargets([]string{targetSite}); len(closedSites) > 0 {
		return map[string]any{"success": false, "message": fmt.Sprintf("目标站点 '%s' 已关闭「可发种站」，本次未入队", targetSite)}, 400
	}

	rawSeeds, ok := payload["seeds"].([]any)
	if !ok || len(rawSeeds) == 0 {
		return map[string]any{"success": false, "message": "缺少 seeds 参数"}, 400
	}

	if cfg.MaxQueueSize > 0 {
		active, err := s.queueRepo.CountActiveTasks()
		if err != nil {
			logx.Warnf(publishQueueLogModule, "统计队列任务失败 err=%v", err)
		} else if active+int64(len(rawSeeds)) > cfg.MaxQueueSize {
			return map[string]any{"success": false, "message": fmt.Sprintf("队列已满（当前 %d / 上限 %d）", active, cfg.MaxQueueSize)}, 400
		}
	}

	publishTrigger := strings.TrimSpace(processingshared.ToString(payload["publish_trigger"], ""))
	if publishTrigger == "" {
		var triggerErr error
		publishTrigger, _, triggerErr = s.NextBatchCrossSeedTrigger()
		if strings.TrimSpace(publishTrigger) == "" {
			publishTrigger = batchCrossSeedTriggerPrefix + "1"
		}
		if triggerErr != nil {
			logx.Warnf(publishQueueLogModule, "计算批量触发标识失败，已回退 trigger=%s err=%v", publishTrigger, triggerErr)
		}
	}

	scene := strings.TrimSpace(processingshared.ToString(payload["publish_scene"], "multi_torrent"))
	if scene == "" {
		scene = "multi_torrent"
	}
	groupID := s.newID("queue")
	now := time.Now()
	nowText := now.Format(repository.PublishQueueTimeLayout)
	scheduledAt := (*time.Time)(nil)
	if rawScheduled := strings.TrimSpace(processingshared.ToString(payload["scheduled_at"], "")); rawScheduled != "" {
		if t, err := time.Parse(time.RFC3339, rawScheduled); err == nil {
			scheduledAt = &t
		} else if t, err := time.Parse(repository.PublishQueueTimeLayout, rawScheduled); err == nil {
			scheduledAt = &t
		}
	}

	queueTasks := make([]repository.PublishQueueTask, 0, len(rawSeeds))
	skipped := 0
	// 发布节奏：未显式指定 scheduled_at 时，按各下载器已排入的种子序号分波，写入计划发布时间。
	// 页面填了「发种间隔时间」>0 时以页面值为准（本次请求内所有下载器共用该间隔）。
	pacingOverrideMinutes := resolvePayloadPublishIntervalMinutes(payload)
	pacingOverrideConcurrency := resolvePayloadPublishConcurrency(payload)
	// queue_pacing=strict：只入队、不抢占当前节奏（自动发种这类后台场景）。
	// 队列为空时也先顺延一个间隔，保证「整理完只入队、按下载器节奏排队」，而不是入队就被立刻领走。
	strictPacing := strings.EqualFold(strings.TrimSpace(processingshared.ToString(payload["queue_pacing"], "")), "strict")
	pacingSequence := map[string]int{}
	// 每个下载器独立一条队列时间轴：本批次第一波从该下载器现有队尾之后顺延一个间隔。
	waveBases := map[string]time.Time{}

	for idx, raw := range rawSeeds {
		seed, ok := raw.(map[string]any)
		if !ok || seed == nil {
			skipped++
			s.insertBatchQueueSkipLog(ExternalPublishLogInput{
				Trigger:       publishTrigger,
				Scene:         scene,
				QueueGroupID:  groupID,
				TargetSite:    targetSite,
				Status:        "failed",
				Logs:          "批量参数异常：seeds 项不是对象",
				AutoAddResult: queueAutoAddNotRunJSON,
			})
			continue
		}

		torrentID := strings.TrimSpace(processingshared.ToString(seed["torrent_id"], ""))
		siteName := strings.TrimSpace(processingshared.ToString(seed["site_name"], ""))
		sourceSite := strings.TrimSpace(processingshared.ToString(seed["nickname"], siteName))
		downloaderID := strings.TrimSpace(processingshared.ToString(seed["downloader_id"], ""))
		seedSavePath := strings.TrimSpace(processingshared.ToString(seed["save_path"], processingshared.ToString(seed["savePath"], "")))
		seedTorrentURL := strings.TrimSpace(processingshared.ToString(seed["torrent_url"], ""))

		if torrentID == "" || siteName == "" {
			skipped++
			s.insertBatchQueueSkipLog(ExternalPublishLogInput{
				Trigger:       publishTrigger,
				Scene:         scene,
				QueueGroupID:  groupID,
				TorrentID:     torrentID,
				SourceSite:    sourceSite,
				TargetSite:    targetSite,
				DownloaderID:  downloaderID,
				Title:         firstNonEmptyString(strings.TrimSpace(torrentID), fmt.Sprintf("seed-%d", idx+1)),
				Status:        "failed",
				Logs:          "缺少 torrent_id 或 site_name",
				AutoAddResult: queueAutoAddNotRunJSON,
			})
			continue
		}

		// 可发种时间检查：未到可发种时间不能发种；仅当计划发布时间不早于可发种时间时允许入队等待。
		if publishAt, notReached := s.resolveSeedPublishAtNotReached(torrentID, now); notReached && (scheduledAt == nil || scheduledAt.Before(publishAt)) {
			skipped++
			logx.Infof(publishQueueLogModule, "种子未到可发种时间，跳过入队 group_id=%s torrent_id=%s publish_at=%s", groupID, torrentID, formatSeedPublishAt(publishAt))
			s.insertBatchQueueSkipLog(ExternalPublishLogInput{
				Trigger:       publishTrigger,
				Scene:         scene,
				QueueGroupID:  groupID,
				TorrentID:     torrentID,
				SourceSite:    sourceSite,
				TargetSite:    targetSite,
				DownloaderID:  downloaderID,
				Title:         firstNonEmptyString(strings.TrimSpace(torrentID), fmt.Sprintf("seed-%d", idx+1)),
				Status:        "failed",
				Logs:          publishAtBlockMessage(publishAt),
				AutoAddResult: queueAutoAddNotRunJSON,
			})
			continue
		}

		lookup, err := processingpersist.LookupSeedForMigration(
			processingpersist.DBSeedLookupInput{TorrentID: torrentID, SiteName: siteName},
			s.repo,
		)
		if err != nil {
			skipped++
			message := "数据库读取失败: " + err.Error()
			if errors.Is(err, gorm.ErrRecordNotFound) {
				message = "数据库中未找到种子信息"
			}
			s.insertBatchQueueSkipLog(ExternalPublishLogInput{
				Trigger:       publishTrigger,
				Scene:         scene,
				QueueGroupID:  groupID,
				TorrentID:     torrentID,
				SourceSite:    sourceSite,
				TargetSite:    targetSite,
				DownloaderID:  downloaderID,
				Title:         torrentID,
				Status:        "failed",
				Logs:          message,
				AutoAddResult: queueAutoAddNotRunJSON,
			})
			continue
		}

		uploadData := map[string]any{}
		for key, value := range lookup.Normalized {
			uploadData[key] = value
		}
		if strings.TrimSpace(processingshared.ToString(uploadData["save_path"], "")) == "" && seedSavePath != "" {
			uploadData["save_path"] = seedSavePath
		}
		if seedTorrentURL != "" {
			uploadData["torrent_url"] = seedTorrentURL
		}

		if strings.TrimSpace(sourceSite) == "" {
			sourceSite = firstNonEmptyString(strings.TrimSpace(lookup.Nickname), strings.TrimSpace(lookup.SiteName), strings.TrimSpace(siteName))
		}
		if strings.TrimSpace(downloaderID) == "" {
			downloaderID = firstNonEmptyString(
				strings.TrimSpace(processingshared.ToString(uploadData["downloader_id"], "")),
				strings.TrimSpace(lookup.DownloaderID),
			)
		}
		if strings.TrimSpace(downloaderID) != "" {
			uploadData["downloader_id"] = downloaderID
		}

		// 发布节奏：显式 scheduled_at 优先；否则排到该下载器队列尾部之后（不插队），
		// 启用节奏时再按波次错开计划发布时间。
		plannedAt := scheduledAt
		if plannedAt == nil {
			interval, pacingConcurrency := s.resolvePublishPacing(downloaderID, pacingOverrideMinutes, pacingOverrideConcurrency)
			base, exists := waveBases[downloaderID]
			if !exists {
				var occupied int
				base, occupied = s.publishQueueWaveBase(downloaderID, now, interval, strictPacing, pacingConcurrency)
				waveBases[downloaderID] = base
				// 并入了队尾未排满的那一波时，从已占名额继续分波：填满当前波再开新波。
				pacingSequence[downloaderID] = occupied
			}
			if interval > 0 {
				wave := pacingSequence[downloaderID] / pacingConcurrency
				pacingSequence[downloaderID]++
				if wave > 0 || base.After(now) {
					planned := base.Add(time.Duration(wave) * interval)
					plannedAt = &planned
				}
			} else if base.After(now) {
				// 无节奏但队列里还有排到更晚的任务：本批整体排在这些任务之后。
				planned := base
				plannedAt = &planned
			}
		}

		title, subtitle := resolvePublishLogTitleFromUploadData(uploadData, torrentID)
		if title == "" {
			title = strings.TrimSpace(torrentID)
		}
		uploadData["title"] = title

		ctxTaskID := s.newID("ctx")
		ctx := publishworkflow.BuildContextFromDBRow(
			ctxTaskID,
			torrentID,
			strings.TrimSpace(firstNonEmptyString(lookup.SiteName, siteName)),
			strings.TrimSpace(lookup.Hash),
			strings.TrimSpace(firstNonEmptyString(lookup.Name, title)),
			strings.TrimSpace(firstNonEmptyString(processingshared.ToString(uploadData["save_path"], ""), seedSavePath, lookup.SavePath)),
			downloaderID,
			sourceSite,
			torrentID,
		)

		taskPayload := map[string]any{
			"task_id":                ctxTaskID,
			"upload_data":            uploadData,
			"targetSite":             targetSite,
			"sourceSite":             sourceSite,
			"source_site":            sourceSite,
			"torrent_id":             torrentID,
			"hash":                   strings.TrimSpace(lookup.Hash),
			"name":                   strings.TrimSpace(firstNonEmptyString(lookup.Name, title)),
			"downloaderId":           downloaderID,
			"auto_add_to_downloader": true,
			"publish_scene":          scene,
			"publish_trigger":        publishTrigger,
			"queue_group_id":         groupID,
		}
		if value, exists := payload["auto_add_existing_to_downloader"]; exists {
			taskPayload["auto_add_existing_to_downloader"] = value
		}
		if value, exists := payload["auto_update_existing_torrent"]; exists {
			taskPayload["auto_update_existing_torrent"] = value
		}

		taskPayloadBytes, _ := json.Marshal(taskPayload)
		uploadBytes, _ := json.Marshal(uploadData)
		ctxBytes, _ := json.Marshal(ctx)

		nextRunAt := nowText
		scheduledAtText := (*string)(nil)
		if plannedAt != nil {
			nextRunAt = plannedAt.Format(repository.PublishQueueTimeLayout)
			value := nextRunAt
			scheduledAtText = &value
		}
		queueTasks = append(queueTasks, repository.PublishQueueTask{
			GroupID:        groupID,
			Status:         repository.PublishQueueStatusQueued,
			TaskID:         ctxTaskID,
			Trigger:        publishTrigger,
			Scene:          scene,
			TorrentID:      torrentID,
			SourceSite:     sourceSite,
			TargetSite:     targetSite,
			DownloaderID:   downloaderID,
			Title:          title,
			Subtitle:       subtitle,
			PayloadJSON:    string(taskPayloadBytes),
			UploadDataJSON: string(uploadBytes),
			ContextJSON:    string(ctxBytes),
			AttemptCount:   0,
			NextRunAt:      &nextRunAt,
			ScheduledAt:    scheduledAtText,
			StartedAt:      nil,
			FinishedAt:     nil,
			LastError:      "",
			LastResult:     "",
			CreatedAt:      nowText,
			UpdatedAt:      nowText,
		})
	}

	if len(queueTasks) == 0 {
		return map[string]any{
			"success":         false,
			"message":         "没有可入队的种子",
			"group_id":        groupID,
			"publish_trigger": publishTrigger,
			"requested":       len(rawSeeds),
			"queued":          0,
			"skipped":         skipped,
		}, 400
	}

	createdTasks, err := s.queueRepo.EnqueueTasks(queueTasks)
	if err != nil {
		return map[string]any{"success": false, "message": "入队失败: " + err.Error()}, 500
	}
	s.insertQueuedPublishLogs(createdTasks)

	queuedCount := len(createdTasks)
	skipped = len(rawSeeds) - queuedCount
	message := fmt.Sprintf("已加入下载器发布队列（%d/%d）", queuedCount, len(rawSeeds))

	logx.Infof(publishQueueLogModule, "批量入队完成 group_id=%s trigger=%s target_site=%s requested=%d queued=%d skipped=%d", groupID, publishTrigger, targetSite, len(rawSeeds), queuedCount, skipped)
	result := map[string]any{
		"success":         true,
		"message":         message,
		"group_id":        groupID,
		"publish_trigger": publishTrigger,
		"requested":       len(rawSeeds),
		"queued":          queuedCount,
		"skipped":         skipped,
	}
	// 回传本批任务的实际可执行时间，调用方（自动发种）可据此在日志里写清「排到什么时候发」。
	if len(createdTasks) > 0 {
		if planned := firstNonEmptyString(publishQueueTaskPlannedText(createdTasks[0].ScheduledAt), publishQueueTaskPlannedText(createdTasks[0].NextRunAt)); planned != "" {
			result["scheduled_at"] = planned
		}
	}
	return result, 200
}

// publishQueueTaskPlannedText 取队列任务计划时间的文本形式（nil 或空值返回空串）。
// 参数/返回：value 为任务 scheduled_at / next_run_at 指针；返回去空格后的时间文本。
// 失败场景：无。副作用：无。
func publishQueueTaskPlannedText(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// EnqueuePublishQueueBatchByNames 根据种子名称批量查找 seed_parameters 并加入发种队列。
// 参数/返回：payload 需包含 torrent_names([]string) 和 target_site_name；返回批量入队统计与批次标识。
// 失败场景：参数缺失、队列未初始化、seed_parameters 中未找到对应记录会跳过。
// 副作用：写入 publish_queue_tasks 与 publish_logs。
func (s *MigrateService) EnqueuePublishQueueBatchByNames(payload map[string]any) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}
	if payload == nil {
		payload = map[string]any{}
	}

	targetSite := strings.TrimSpace(processingshared.ToString(payload["target_site_name"], ""))
	if targetSite == "" {
		return map[string]any{"success": false, "message": "缺少 target_site_name 参数"}, 400
	}
	// 同上：站点管理里关掉「可发种站」的目标站不再入队。
	if _, closedSites := s.splitClosedPublishTargets([]string{targetSite}); len(closedSites) > 0 {
		return map[string]any{"success": false, "message": fmt.Sprintf("目标站点 '%s' 已关闭「可发种站」，本次未入队", targetSite)}, 400
	}

	rawNames, ok := payload["torrent_names"].([]any)
	if !ok || len(rawNames) == 0 {
		return map[string]any{"success": false, "message": "缺少 torrent_names 参数"}, 400
	}

	// Deduplicate names
	seenNames := map[string]struct{}{}
	uniqueNames := make([]string, 0, len(rawNames))
	for _, raw := range rawNames {
		name := strings.TrimSpace(processingshared.ToString(raw, ""))
		if name == "" {
			continue
		}
		if _, exists := seenNames[name]; exists {
			continue
		}
		seenNames[name] = struct{}{}
		uniqueNames = append(uniqueNames, name)
	}

	if len(uniqueNames) == 0 {
		return map[string]any{"success": false, "message": "没有有效的种子名称"}, 400
	}

	// Resolve each name to seed_parameters entry
	seeds := make([]any, 0, len(uniqueNames))
	unresolvedNames := make([]string, 0)

	for _, name := range uniqueNames {
		entries, err := s.repo.GetSeedParametersByName(name)
		if err != nil || len(entries) == 0 {
			unresolvedNames = append(unresolvedNames, name)
			continue
		}

		// Pick the best entry: prefer one that is not the target site
		var best map[string]any
		for _, entry := range entries {
			entrySite := strings.TrimSpace(processingshared.ToString(entry["site_name"], ""))
			if entrySite == "" || entrySite == targetSite {
				continue
			}
			best = entry
			break
		}
		// If no non-target entry found, try first entry
		if best == nil && len(entries) > 0 {
			best = entries[0]
		}
		if best == nil {
			unresolvedNames = append(unresolvedNames, name)
			continue
		}

		torrentID := strings.TrimSpace(processingshared.ToString(best["torrent_id"], ""))
		siteName := strings.TrimSpace(processingshared.ToString(best["site_name"], ""))
		if torrentID == "" || siteName == "" {
			unresolvedNames = append(unresolvedNames, name)
			continue
		}

		seeds = append(seeds, map[string]any{
			"torrent_id":    torrentID,
			"site_name":     siteName,
			"nickname":      processingshared.ToString(best["nickname"], siteName),
			"hash":          processingshared.ToString(best["hash"], ""),
			"downloader_id": processingshared.ToString(best["downloader_id"], ""),
		})
	}

	if len(seeds) == 0 {
		return map[string]any{
			"success":          false,
			"message":          fmt.Sprintf("所有 %d 个种子均未找到 seed_parameters 记录", len(uniqueNames)),
			"unresolved_names": unresolvedNames,
		}, 400
	}

	// Delegate to existing batch enqueue
	delegatePayload := map[string]any{
		"target_site_name": targetSite,
		"seeds":            seeds,
		"publish_scene":    processingshared.ToString(payload["publish_scene"], "multi_site"),
	}
	if trigger, ok := payload["publish_trigger"]; ok {
		delegatePayload["publish_trigger"] = trigger
	}

	result, status := s.EnqueuePublishQueueBatch(delegatePayload)

	// Enrich response with unresolved info
	if unresolvedNames != nil {
		result["unresolved_names"] = unresolvedNames
	}
	result["requested_names"] = len(uniqueNames)

	return result, status
}

// queuePromoteReason 是队列任务被手动提前时可写入日志的说明文本。
const queuePromoteReason = "已手动提前发布（跳过排队等待）"

// PublishQueuedTaskNow 把一条 queued 队列任务提前到当前时刻并唤醒队列线程立刻执行。
// 参数/返回：queueTaskID 为队列任务主键；返回操作结果与 HTTP 状态码。
// 失败场景：队列未初始化/关闭、任务不存在、任务非 queued（含立即发布登记的 dispatched）时返回对应错误。
// 副作用：更新 publish_queue_tasks 计划时间与 publish_logs 日志，并唤醒后台队列线程。
func (s *MigrateService) PublishQueuedTaskNow(queueTaskID int64) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}
	if queueTaskID <= 0 {
		return map[string]any{"success": false, "message": "缺少有效的 queue_task_id"}, 400
	}

	task, ok, err := s.queueRepo.FindTaskByID(queueTaskID)
	if err != nil {
		return map[string]any{"success": false, "message": "查询队列任务失败: " + err.Error()}, 500
	}
	if !ok || task == nil {
		return map[string]any{"success": false, "message": "队列任务不存在"}, 404
	}
	// dispatched（立即发布登记的进度记录）走站外单站立即发布路径。
	if strings.TrimSpace(task.Status) == repository.PublishQueueStatusDispatched {
		return s.PublishDispatchedTaskNow(queueTaskID)
	}
	if strings.TrimSpace(task.Status) != repository.PublishQueueStatusQueued {
		return map[string]any{"success": false, "message": "仅待发布任务支持立即发布"}, 409
	}

	cfg := s.resolvePublishQueueConfig()
	if !cfg.Enabled {
		return map[string]any{"success": false, "message": "发布队列已关闭，无法立即发布（可先在设置中开启发布队列）"}, 400
	}

	if err := s.queueRepo.PromoteQueuedTaskToNow(queueTaskID, time.Now()); err != nil {
		switch {
		case errors.Is(err, repository.ErrPublishQueueTaskNotFound):
			return map[string]any{"success": false, "message": "队列任务不存在"}, 404
		case errors.Is(err, repository.ErrPublishQueueTaskNotQueued):
			return map[string]any{"success": false, "message": "仅待发布任务支持立即发布"}, 409
		default:
			return map[string]any{"success": false, "message": "立即发布失败: " + err.Error()}, 500
		}
	}

	s.markQueueTasksPromoted([]repository.PublishQueueTask{*task})
	s.wakePublishQueue()

	logx.Infof(publishQueueLogModule, "队列任务已手动立即发布 queue_task_id=%d group_id=%s target_site=%s", queueTaskID, strings.TrimSpace(task.GroupID), strings.TrimSpace(task.TargetSite))
	return map[string]any{
		"success":       true,
		"message":       "已提交立即发布，队列将马上执行（若预检查或可发种时间未通过，任务会重新排队）",
		"queue_task_id": queueTaskID,
		"promoted":      1,
	}, 200
}

// PublishNextQueueWave 把当前范围内「计划时间最早且尚未到点」的一波待发布任务整体提前到当前时刻，实现跳过等待。
// 参数/返回：query 为范围条件（只应带下载器范围，Statuses 会被忽略）；返回操作结果与 HTTP 状态码。
// 失败场景：队列未初始化/关闭、查询失败时返回对应错误；没有等待中的波次时返回 success=true 且 promoted=0。
// 副作用：更新 publish_queue_tasks 计划时间与 publish_logs 日志，并唤醒后台队列线程。
func (s *MigrateService) PublishNextQueueWave(query repository.PublishQueueTaskQuery) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}

	cfg := s.resolvePublishQueueConfig()
	if !cfg.Enabled {
		return map[string]any{"success": false, "message": "发布队列已关闭，无法发布下一波（可先在设置中开启发布队列）"}, 400
	}

	now := time.Now()
	waves, err := s.queueRepo.ListPendingWaves(query, now, 20)
	if err != nil {
		return map[string]any{"success": false, "message": "查询待发布波次失败: " + err.Error()}, 500
	}
	if len(waves) == 0 {
		return map[string]any{
			"success":      true,
			"promoted":     0,
			"pending_wave": 0,
			"message":      "当前没有等待中的下一波（待发布任务都已到计划时间）",
		}, 200
	}

	current := waves[0]
	tasks, err := s.queueRepo.ListWaveTasks(current.GroupID, current.ScheduledAt)
	if err != nil {
		return map[string]any{"success": false, "message": "查询下一波任务失败: " + err.Error()}, 500
	}
	if len(tasks) == 0 {
		// 该波刚好被后台线程领取（或已取消）：让前端刷新即可看到最新状态。
		return map[string]any{
			"success":      true,
			"promoted":     0,
			"pending_wave": len(waves),
			"message":      "下一波任务已被队列领取或已变更，请刷新查看",
		}, 200
	}

	promoted, err := s.queueRepo.PromoteWaveToNow(current.GroupID, current.ScheduledAt, now)
	if err != nil {
		return map[string]any{"success": false, "message": "提前下一波失败: " + err.Error()}, 500
	}

	s.markQueueTasksPromoted(tasks)
	s.wakePublishQueue()

	nextWaveAt := ""
	if len(waves) > 1 {
		nextWaveAt = waves[1].ScheduledAt
	}

	sites := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if site := strings.TrimSpace(task.TargetSite); site != "" {
			sites = append(sites, site)
		}
	}

	message := fmt.Sprintf("已发布下一波（%d 个目标站：%s）", promoted, summarizeQueueSites(sites))
	if nextWaveAt != "" {
		message += fmt.Sprintf("；下一波计划时间 %s，可再次点击跳过", nextWaveAt)
	} else {
		message += "；已无后续等待波次"
	}

	logx.Infof(
		publishQueueLogModule,
		"已手动提前下一波 group_id=%s scheduled_at=%s promoted=%d next_wave_at=%s",
		current.GroupID, current.ScheduledAt, promoted, nextWaveAt,
	)

	return map[string]any{
		"success":           true,
		"promoted":          promoted,
		"pending_wave":      len(waves) - 1,
		"wave_group_id":     current.GroupID,
		"wave_scheduled_at": current.ScheduledAt,
		"target_sites":      sites,
		"next_wave_at":      nextWaveAt,
		"message":           message,
	}, 200
}

// markQueueTasksPromoted 记录被手动提前的任务日志（同步更新 publish_logs，便于发种日志页看到原因）。
// 参数/返回：tasks 为被提前的队列任务；无返回值。
// 失败场景：日志仓储未初始化或写入失败时仅记录告警，不影响主流程。
// 副作用：更新 publish_logs 状态与文本。
func (s *MigrateService) markQueueTasksPromoted(tasks []repository.PublishQueueTask) {
	if s == nil || s.publishLogRepo == nil || len(tasks) == 0 {
		return
	}
	for _, task := range tasks {
		if task.ID <= 0 {
			continue
		}
		if err := s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(task.ID, repository.PublishQueueStatusQueued, queuePromoteReason); err != nil {
			logx.Warnf(publishLogModule, "更新提前发布日志失败 queue_task_id=%d err=%v", task.ID, err)
		}
	}
}

// summarizeQueueSites 把目标站列表压缩成适合放入提示文本的短串（最多展示 5 个）。
// 参数/返回：sites 为站点名列表；返回逗号分隔文本。
// 失败场景：无。
// 副作用：无。
func summarizeQueueSites(sites []string) string {
	if len(sites) == 0 {
		return "-"
	}
	const maxShown = 5
	if len(sites) <= maxShown {
		return strings.Join(sites, "、")
	}
	return strings.Join(sites[:maxShown], "、") + fmt.Sprintf(" 等 %d 个", len(sites))
}

// DeleteQueuedPublishTask 将待发布的 queued 任务标记为 cancelled（供日志页"删除"操作调用）。
// 参数/返回：queueTaskID 为队列任务主键；返回标准响应与状态码。
// 失败场景：任务不存在返回 404；任务非 queued 返回 409；数据库更新失败返回 500。
// 副作用：更新 publish_queue_tasks 与 publish_logs。
func (s *MigrateService) DeleteQueuedPublishTask(queueTaskID int64) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}
	if queueTaskID <= 0 {
		return map[string]any{"success": false, "message": "缺少有效的 queue_task_id"}, 400
	}

	task, ok, err := s.queueRepo.FindTaskByID(queueTaskID)
	if err != nil {
		return map[string]any{"success": false, "message": "查询队列任务失败: " + err.Error()}, 500
	}
	if !ok || task == nil {
		return map[string]any{"success": false, "message": "队列任务不存在"}, 404
	}
	// dispatched（立即发布登记的进度记录）走站外单站取消路径（联动 runner 跳过）。
	if strings.TrimSpace(task.Status) == repository.PublishQueueStatusDispatched {
		return s.CancelDispatchedTask(queueTaskID)
	}
	if strings.TrimSpace(task.Status) != repository.PublishQueueStatusQueued {
		return map[string]any{"success": false, "message": "仅待发布任务支持删除"}, 409
	}

	reason := "已从队列移除"
	if err := s.queueRepo.CancelQueuedTask(queueTaskID, reason); err != nil {
		switch {
		case errors.Is(err, repository.ErrPublishQueueTaskNotFound):
			return map[string]any{"success": false, "message": "队列任务不存在"}, 404
		case errors.Is(err, repository.ErrPublishQueueTaskNotQueued):
			return map[string]any{"success": false, "message": "仅待发布任务支持删除"}, 409
		default:
			return map[string]any{"success": false, "message": "删除队列任务失败: " + err.Error()}, 500
		}
	}

	if s.publishLogRepo != nil {
		if updateErr := s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(queueTaskID, repository.PublishQueueStatusCancelled, reason); updateErr != nil {
			logx.Warnf(publishLogModule, "更新已取消日志失败 queue_task_id=%d err=%v", queueTaskID, updateErr)
		}
	}

	logx.Infof(publishQueueLogModule, "队列任务已删除 queue_task_id=%d group_id=%s target_site=%s", queueTaskID, strings.TrimSpace(task.GroupID), strings.TrimSpace(task.TargetSite))
	return map[string]any{"success": true, "message": "队列任务已移除"}, 200
}

// ClearFinishedPublishTasks 清空已结束的发布队列记录，保留待发布与在途任务。
// 参数/返回：返回标准响应与状态码。
// 失败场景：队列仓储未初始化或删除失败返回 500。
// 副作用：删除 publish_queue_tasks 中 success/failed/cancelled/exists 的行。
//
// 只删队列记录，不动下载器里的种子，也不动 publish_logs 的历史日志。
// 保留口径 = queued（待发布）、dispatched（已派发待执行）、running（正在发布）：
// 前两者是用户说的「待发布」，running 属于在途，删掉会让发布线程回写失败。
func (s *MigrateService) ClearFinishedPublishTasks() (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}

	deleted, err := s.queueRepo.ClearFinishedTasks()
	if err != nil {
		return map[string]any{"success": false, "message": "清空发布记录失败: " + err.Error()}, 500
	}

	logx.Infof(publishQueueLogModule, "已清空发布队列记录 deleted=%d（保留待发布/在途）", deleted)
	message := fmt.Sprintf("已清空 %d 条发布记录（待发布的记录已保留，下载器中的种子未受影响）", deleted)
	if deleted == 0 {
		message = "没有可清空的发布记录"
	}
	return map[string]any{
		"success": true,
		"deleted": deleted,
		"message": message,
	}, 200
}

// CancelAllQueuedPublishTasks 取消当前范围内全部待发布任务，供「下载器发布进度」页的一键取消使用。
// 参数/返回：downloaderIDs 为空表示全部下载器；返回标准响应（含 cancelled 条数）与状态码。
// 失败场景：队列服务未初始化、查询或更新失败时返回 500。
// 副作用：把 publish_queue_tasks 的 queued 行改为 cancelled，并同步 publish_logs 的状态。
//
// 只处理 queued：dispatched（已派发给执行器）与 running（正在发布）属于在途任务，
// 批量中断会与发布线程的回写竞争，单条取消仍走 DeleteQueuedPublishTask 的联动路径。
func (s *MigrateService) CancelAllQueuedPublishTasks(downloaderIDs []string) (map[string]any, int) {
	if s == nil || s.queueRepo == nil || s.queueRepo.DB() == nil {
		return map[string]any{"success": false, "message": "队列服务未初始化"}, 500
	}

	const reason = "已批量取消待发布任务"
	cancelledIDs, err := s.queueRepo.CancelAllQueuedTasks(downloaderIDs, reason)
	if err != nil {
		return map[string]any{"success": false, "message": "取消待发布任务失败: " + err.Error()}, 500
	}

	if len(cancelledIDs) > 0 && s.publishLogRepo != nil {
		if _, logErr := s.publishLogRepo.UpdateStatusByQueueTaskIDs(cancelledIDs, repository.PublishQueueStatusCancelled, reason); logErr != nil {
			logx.Warnf(publishLogModule, "批量取消同步发布日志失败 count=%d err=%v", len(cancelledIDs), logErr)
		}
	}

	logx.Infof(publishQueueLogModule, "已批量取消待发布任务 cancelled=%d downloaders=%v", len(cancelledIDs), downloaderIDs)

	count := len(cancelledIDs)
	message := fmt.Sprintf("已取消 %d 条待发布任务", count)
	if count == 0 {
		message = "当前没有待发布任务"
	}
	return map[string]any{
		"success":   true,
		"cancelled": count,
		"message":   message,
	}, 200
}

func (s *MigrateService) insertQueuedPublishLogs(tasks []repository.PublishQueueTask) {
	if s == nil || s.publishLogRepo == nil || len(tasks) == 0 {
		return
	}
	for _, task := range tasks {
		if task.ID <= 0 {
			continue
		}
		taskID := task.ID
		message := "等待发布"
		if task.ScheduledAt != nil && strings.TrimSpace(*task.ScheduledAt) != "" {
			message = "等待发布（计划时间：" + strings.TrimSpace(*task.ScheduledAt) + "）"
		}

		entry := repository.PublishLogEntry{
			Trigger:      strings.TrimSpace(task.Trigger),
			Scene:        strings.TrimSpace(task.Scene),
			QueueTaskID:  &taskID,
			QueueGroupID: strings.TrimSpace(task.GroupID),
			TaskID:       strings.TrimSpace(task.TaskID),
			TorrentID:    strings.TrimSpace(task.TorrentID),
			// Hash/Name 从 context_json 快照提取（与发布进度页体积回填同一来源），
			// 供「一种多站」列表把「排队中」的站点也着色出来；发布完成后 appendPublishLog 会再覆盖写入。
			Hash:          strings.ToLower(extractPublishContextHash(task.ContextJSON)),
			Name:          extractPublishContextName(task.ContextJSON),
			SourceSite:    s.normalizePublishLogSourceSite(task.SourceSite),
			TargetSite:    strings.TrimSpace(task.TargetSite),
			DownloaderID:  strings.TrimSpace(task.DownloaderID),
			Title:         strings.TrimSpace(task.Title),
			Subtitle:      strings.TrimSpace(task.Subtitle),
			Status:        repository.PublishQueueStatusQueued,
			ResultURL:     "",
			Logs:          message,
			AutoAddResult: "",
			CostMS:        0,
			CreatedAt:     task.CreatedAt,
			UpdatedAt:     task.UpdatedAt,
		}

		if _, err := s.publishLogRepo.Insert(&entry); err != nil {
			logx.Warnf(publishLogModule, "写入队列等待日志失败 queue_task_id=%d target=%s err=%v", taskID, task.TargetSite, err)
		}
	}
}

func (s *MigrateService) insertBatchQueueSkipLog(input ExternalPublishLogInput) {
	if s == nil || s.publishLogRepo == nil {
		return
	}
	if strings.TrimSpace(input.Status) == "" {
		input.Status = "failed"
	}
	if strings.TrimSpace(input.AutoAddResult) == "" {
		input.AutoAddResult = queueAutoAddNotRunJSON
	}
	if strings.TrimSpace(input.Trigger) == "" {
		input.Trigger = "queue"
	}
	if strings.TrimSpace(input.Scene) == "" {
		input.Scene = "multi_torrent"
	}
	if strings.TrimSpace(input.Title) == "" {
		input.Title = strings.TrimSpace(firstNonEmptyString(input.TorrentID, "-"))
	}
	if err := s.InsertExternalPublishLog(input); err != nil {
		logx.Warnf(
			publishQueueLogModule,
			"写入批量入队失败日志失败 trigger=%s group_id=%s torrent_id=%s target=%s err=%v",
			input.Trigger,
			input.QueueGroupID,
			input.TorrentID,
			input.TargetSite,
			err,
		)
	}
}

// splitClosedPublishTargets 把目标站列表拆成「可继续入队」与「已关闭可发种站」两组。
// 参数/返回：names 为站点标识或昵称（保留调用方写法）；返回 kept 与 closed。
// 失败场景：仓储未初始化、站点查询不到时一律按「可发」处理 —— 站点不存在等真实问题留给发布期报错，
// 这里只负责「用户明确关掉了可发种开关」这一种确定性拒绝。
// 副作用：无（只读 sites 表）。
func (s *MigrateService) splitClosedPublishTargets(names []string) ([]string, []string) {
	if len(names) == 0 {
		return nil, nil
	}
	kept := make([]string, 0, len(names))
	closed := make([]string, 0, len(names))
	if s == nil || s.repo == nil {
		return names, nil
	}
	for _, name := range names {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		info, err := s.repo.GetSiteByName(trimmed)
		if err != nil || len(info) == 0 {
			kept = append(kept, trimmed)
			continue
		}
		// 开关列缺失（老库）或为 NULL 时按「可发」处理，与站点列表接口的默认值保持一致。
		if raw, exists := info["can_publish"]; exists && raw != nil && !processingshared.ToBool(raw) {
			closed = append(closed, trimmed)
			continue
		}
		kept = append(kept, trimmed)
	}
	return kept, closed
}

// drainPublishQueueOnce 按下载器逐桶领取并执行可运行的队列任务，返回本轮实际执行的任务数。
// 参数/返回：cfg 为全局队列配置；返回本轮实际执行的任务数。
// 失败场景：列出下载器或领取任务失败时记录日志；单个下载器失败只跳过该桶，不影响其它下载器。
// 副作用：更新 publish_queue_tasks / publish_logs，并可能向目标站点发种。
// 说明：每个下载器是一条独立队列，各自按自己的并发数与触发条件推进；
// 桶间并行执行，某个下载器的任务因门控重排队或被阻塞时，其它下载器的队列照常推进。
func (s *MigrateService) drainPublishQueueOnce(cfg publishQueueConfig) int {
	if s == nil || s.queueRepo == nil {
		return 0
	}

	now := time.Now()
	ids, err := s.queueRepo.ListQueuedDownloaderIDs()
	if err != nil {
		logx.Warnf(publishQueueLogModule, "列出下载器队列失败 err=%v", err)
		return 0
	}
	if len(ids) == 0 {
		return 0
	}

	type downloaderQueueBucket struct {
		downloaderID string
		cfg          publishQueueConfig
	}
	buckets := make([]downloaderQueueBucket, 0, len(ids))
	for _, id := range ids {
		buckets = append(buckets, downloaderQueueBucket{downloaderID: id, cfg: s.resolveDownloaderQueueConfig(cfg, id)})
	}

	latestSpeeds := map[string]float64{}
	if cfg.TriggerUploadSpeedBelowMBps > 0 && s.statsRepo != nil {
		if rows, err := s.statsRepo.QueryLatestSpeeds(); err == nil {
			for _, row := range rows {
				id := strings.TrimSpace(row.DownloaderID)
				if id == "" {
					continue
				}
				latestSpeeds[id] = row.UploadSpeed
			}
		}
	}

	// 桶间并行、桶内串行：某一路下载器的慢任务或门控等待不会拖住其它下载器的队列。
	executed := 0
	var executedMu sync.Mutex
	var wg sync.WaitGroup
	for _, bucket := range buckets {
		wg.Add(1)
		go func(b downloaderQueueBucket) {
			defer wg.Done()
			workers := clampInt(b.cfg.MaxWorkers, 1, 20)
			bucketExecuted := 0
			for i := 0; i < workers; i++ {
				task, ok, err := s.queueRepo.ClaimNextRunnableTaskForDownloader(now, b.downloaderID)
				if err != nil {
					logx.Warnf(publishQueueLogModule, "领取下载器队列任务失败 downloader_id=%s err=%v", b.downloaderID, err)
					break
				}
				if !ok || task == nil {
					break
				}
				s.executePublishQueueTask(b.cfg, *task, latestSpeeds)
				bucketExecuted++
			}
			if bucketExecuted > 0 {
				executedMu.Lock()
				executed += bucketExecuted
				executedMu.Unlock()
				logx.Infof(publishQueueLogModule, "下载器队列已执行 downloader_id=%s workers=%d executed=%d", b.downloaderID, workers, bucketExecuted)
			}
		}(bucket)
	}
	wg.Wait()
	return executed
}

// wakePublishQueue 唤醒队列线程立刻执行一轮扫描（非阻塞）。
// 参数/返回：无参数无返回。
// 失败场景：队列线程未启动时静默跳过；已有待处理的唤醒信号时不重复投递。
// 副作用：向内部唤醒通道投递一次信号（队列线程会在空闲时消费）。
func (s *MigrateService) wakePublishQueue() {
	if s == nil {
		return
	}
	wakeCh := s.queueWakeCh
	if wakeCh == nil {
		return
	}
	select {
	case wakeCh <- struct{}{}:
	default:
	}
}

func (s *MigrateService) executePublishQueueTask(cfg publishQueueConfig, taskRecord repository.PublishQueueTask, latestSpeeds map[string]float64) {
	if s == nil || s.queueRepo == nil {
		return
	}

	taskID := taskRecord.ID
	if taskID <= 0 {
		return
	}

	payload := map[string]any{}
	if err := json.Unmarshal([]byte(taskRecord.PayloadJSON), &payload); err != nil {
		reason := "payload_json 解析失败: " + err.Error()
		_ = s.queueRepo.UpdateTaskAfterFailure(taskID, taskRecord.AttemptCount+1, nil, reason, "")
		if s.publishLogRepo != nil {
			_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "failed", reason)
		}
		return
	}

	uploadData := map[string]any{}
	_ = json.Unmarshal([]byte(taskRecord.UploadDataJSON), &uploadData)
	ctx := publishworkflow.Context{}
	_ = json.Unmarshal([]byte(taskRecord.ContextJSON), &ctx)

	execTaskID := strings.TrimSpace(taskRecord.TaskID)
	if execTaskID == "" {
		execTaskID = fmt.Sprintf("queue-%d", taskID)
	}
	if hydratedTaskID := s.hydrateQueuePublishLogContext(taskRecord, payload, uploadData, ctx, execTaskID); hydratedTaskID != "" {
		execTaskID = hydratedTaskID
	}

	payload["publish_trigger"] = strings.TrimSpace(firstNonEmptyString(taskRecord.Trigger, "queue"))
	payload["queue_task_id"] = taskID
	payload["queue_group_id"] = strings.TrimSpace(taskRecord.GroupID)
	payload["targetSite"] = strings.TrimSpace(processingshared.ToString(payload["targetSite"], taskRecord.TargetSite))
	payload["upload_data"] = uploadData
	payload = s.normalizePublishPayloadWithCrossSeedDefaults(payload)

	downloaderID := s.resolveQueueTaskDownloaderID(taskRecord, payload, ctx)
	if strings.TrimSpace(downloaderID) != "" {
		// 发布节奏触发条件：只读定时同步留下的共享快照，不再为每 30 秒一次的轮询登录下载器。
		recentOK := true
		if cfg.TriggerRecentCountBelow > 0 {
			recentCount, known := s.countRecentActiveSeeds(downloaderID)
			// 快照缺失（同步未覆盖该下载器）时按「不限制」放行，绝不因统计不可得而卡住发布。
			recentOK = !known || recentCount < cfg.TriggerRecentCountBelow
		}

		speedOK := false
		if cfg.TriggerUploadSpeedBelowMBps > 0 {
			thresholdBytes := cfg.TriggerUploadSpeedBelowMBps * 1024 * 1024
			currentSpeed := latestSpeeds[strings.TrimSpace(downloaderID)]
			speedOK = currentSpeed <= thresholdBytes
		}

		if cfg.TriggerRecentCountBelow <= 0 && cfg.TriggerUploadSpeedBelowMBps <= 0 {
			recentOK = true
		}

		if !recentOK && !speedOK {
			nextRunAt := time.Now().Add(time.Duration(clampInt(cfg.MonitorIntervalSec, 5, 3600)) * time.Second)
			reason := "等待触发条件"
			_ = s.queueRepo.UpdateTaskAfterRequeue(taskID, nextRunAt, reason, "")
			if s.publishLogRepo != nil {
				_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "queued", reason)
			}
			return
		}
	}

	targetSite := strings.TrimSpace(processingshared.ToString(payload["targetSite"], taskRecord.TargetSite))
	torrentID := strings.TrimSpace(processingshared.ToString(payload["torrent_id"], taskRecord.TorrentID))
	if torrentID == "" {
		torrentID = strings.TrimSpace(processingshared.ToString(uploadData["torrent_id"], ctx.TorrentID))
	}

	// 可发种时间检查：未到可发种时间不能发种，任务重新排队等待到可发种时间。
	if publishAt, notReached := s.resolveSeedPublishAtNotReached(torrentID, time.Now()); notReached {
		reason := publishAtBlockMessage(publishAt)
		_ = s.queueRepo.UpdateTaskAfterRequeue(taskID, publishAt, reason, "")
		if s.publishLogRepo != nil {
			_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "queued", reason)
		}
		logx.Infof(publishQueueLogModule, "队列任务等待可发种时间 id=%d torrent_id=%s publish_at=%s", taskID, torrentID, formatSeedPublishAt(publishAt))
		return
	}

	logx.Infof(publishQueueLogModule, "开始执行队列任务 id=%d torrent_id=%s target_site=%s attempt=%d", taskID, torrentID, targetSite, taskRecord.AttemptCount)

	startedAt := time.Now()
	rootConfig := map[string]any{}
	if s.cfg != nil {
		rootConfig = s.cfg.Get()
	}
	result, status := publishworkflow.ExecutePublishWithContext(
		publishworkflow.PublishWithContextInput{
			TargetSite:          targetSite,
			TaskID:              execTaskID,
			Payload:             payload,
			UploadData:          uploadData,
			Context:             ctx,
			TorrentPath:         "",
			DefaultDownloaderID: s.resolveDefaultPublishDownloaderID(),
			RootConfig:          rootConfig,
		},
		publishworkflow.PublishWithContextDeps{
			GetSiteByName: s.repo.GetSiteByName,
			ResolveTorrentPath: func(ctx publishworkflow.Context) string {
				return acquirefetch.ResolvePublishTorrentPath(s.repo, acquirefetch.ResolvePublishTorrentPathInput{
					OriginalTorrentPath: ctx.OriginalTorrentPath,
					TorrentDir:          ctx.TorrentDir,
					SiteName:            ctx.SiteName,
					TorrentID:           ctx.TorrentID,
					SourceNickname:      ctx.SourceNickname,
					SourceDetailURL:     ctx.SourceDetailURL,
				})
			},
			AddToDownloader:                   s.AddToDownloader,
			FindSiteNicknameByGroup:           s.repo.FindSiteNicknameByGroup,
			IsTransferForbiddenByOfficialSite: s.repo.IsTransferForbiddenByOfficialSite,
		},
	)
	cost := time.Since(startedAt)
	s.appendPublishLog(payload, execTaskID, torrentID, result, status, cost)

	encodedResult, _ := json.Marshal(result)
	resultText := strings.TrimSpace(string(encodedResult))
	logText := strings.TrimSpace(processingshared.ToString(result["logs"], processingshared.ToString(result["message"], "")))

	success := processingshared.ToBool(result["success"])
	isPreCheck := processingshared.ToBool(result["pre_check"])
	limitReached := processingshared.ToBool(result["limit_reached"])

	if success && status < 400 {
		if err := s.queueRepo.UpdateTaskAfterSuccess(taskID, resultText); err != nil {
			logx.Warnf(publishQueueLogModule, "标记任务成功失败 id=%d err=%v", taskID, err)
		}
		// 目标站点已存在该种子属确定性跳过：队列任务状态单独归为「已存在」（exists），
		// 与「已发布」区分开；并通知调度器立即继续，把入队时计入的「已发布」改判为「跳过」（countAsSkipped=true）。
		// 「已存在」优先于「待加种」：别站早已发过、自己没有上传，不涉及「自己发的种子没进下载器」。
		if processingshared.ToBool(result["is_existing_torrent"]) {
			if err := s.queueRepo.UpdateTaskAfterExists(taskID, resultText); err != nil {
				logx.Warnf(publishQueueLogModule, "标记任务已存在失败 id=%d err=%v", taskID, err)
			}
			// 已存在不产生上传流量，不该占用一个发布节奏间隔：把同一批次的下一站点提前到现在发。
			s.promoteNextQueuedSiteInGroup(taskRecord)
			s.notifyScheduledSeedContinue(taskRecord, "目标站点已存在", true)
			logx.Infof(publishQueueLogModule, "队列任务完成 id=%d success=true status=%d exists=true", taskID, status)
			return
		}

		// 站点已发布成功、但自动加入下载器失败：状态改判「待加种」，由加种补偿线程继续重试，
		// 不能停在「已发布」—— 那会让人以为种子已经进下载器了。
		awaitingAdd, addErr := publishResultAwaitingAdd(result)
		if awaitingAdd {
			if err := s.queueRepo.UpdateTaskAfterAwaitingAdd(taskID, resultText, addErr); err != nil {
				logx.Warnf(publishQueueLogModule, "标记任务待加种失败 id=%d err=%v", taskID, err)
			}
			logx.Warnf(publishQueueLogModule, "队列任务待加种 id=%d site=%s reason=%s", taskID, targetSite, truncateProgressText(addErr, 200))
		}
		logx.Infof(publishQueueLogModule, "队列任务完成 id=%d success=true status=%d", taskID, status)
		return
	}

	if isPreCheck && limitReached {
		_ = s.queueRepo.UpdateTaskAfterFailure(taskID, taskRecord.AttemptCount+1, nil, logText, resultText)
		if s.publishLogRepo != nil {
			_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "pre_check_limit", logText)
		}
		logx.Warnf(publishQueueLogModule, "队列任务失败（预检查限制） id=%d", taskID)
		// 定时发种场景下预检查限制为确定性失败：此时尚未向站点提交上传请求，站点上不会新增种子，
		// 因此同样通知调度器立即继续处理下一个种子，并把已计入的「已发布」改判为「跳过」。
		s.notifyScheduledSeedContinue(taskRecord, "预检查限制: "+strings.TrimSpace(logText), true)
		return
	}

	// 站点明确拒绝（HTTP 200 + 「上传失败」提示页：账号没有发种权限、字段校验不通过、标题格式不符等）
	// 属确定性失败：同样的参数重发必然同样被拒，因此直接判失败并把站点给出的原因落库，
	// 不再白跑 MaxRetries 轮重试（每轮还要占一个发种间隔）。
	if processingshared.ToBool(result["non_retryable"]) {
		reason := strings.TrimSpace(processingshared.ToString(result["failure_reason"], ""))
		if reason == "" {
			reason = "站点拒绝了本次上传"
		}
		reason = "站点拒绝上传: " + reason
		_ = s.queueRepo.UpdateTaskAfterFailure(taskID, taskRecord.AttemptCount+1, nil, reason, resultText)
		if s.publishLogRepo != nil {
			_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "failed", logText)
		}
		logx.Warnf(publishQueueLogModule, "队列任务失败（站点拒绝，不可重试） id=%d reason=%s", taskID, truncateProgressText(reason, 200))
		// 站点没有接收种子，本次入队计入的「已发布」应改判为「跳过」，并让调度器立即处理下一个种子。
		s.notifyScheduledSeedContinue(taskRecord, reason, true)
		return
	}

	if status >= 400 && status < 500 {
		reason := fmt.Sprintf("请求失败 status=%d: %s", status, logText)
		_ = s.queueRepo.UpdateTaskAfterFailure(taskID, taskRecord.AttemptCount+1, nil, reason, resultText)
		if s.publishLogRepo != nil {
			_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "failed", reason)
		}
		logx.Warnf(publishQueueLogModule, "队列任务失败（不可重试） id=%d status=%d", taskID, status)
		// 4xx 为终态失败且不再重试：站点没有收到有效上传，本次入队计入的「已发布」应改判为「跳过」。
		s.notifyScheduledSeedContinue(taskRecord, reason, true)
		return
	}

	attempt := taskRecord.AttemptCount + 1
	if cfg.MaxRetries >= 0 && attempt > cfg.MaxRetries {
		reason := fmt.Sprintf("超过最大重试次数(%d): %s", cfg.MaxRetries, logText)
		_ = s.queueRepo.UpdateTaskAfterFailure(taskID, attempt, nil, reason, resultText)
		if s.publishLogRepo != nil {
			_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "failed", reason)
		}
		logx.Warnf(publishQueueLogModule, "队列任务失败（达到最大重试） id=%d attempts=%d", taskID, attempt)
		// 重试耗尽仍失败即终态失败：该种子本次确实没发出去，同样改判为「跳过」。
		s.notifyScheduledSeedContinue(taskRecord, reason, true)
		return
	}

	// 仍在重试窗口内的失败不做改判：重试成功时本次入队确实对应一次真实发布（保持「已发布」），
	// 若重试最终耗尽会走上面的「超过最大重试次数」分支补记「跳过」，因此统计仍能收敛到正确口径。
	delaySec := computeBackoffSeconds(cfg.RetryDelayBase, attempt, cfg.MaxRetryDelaySec)
	nextRunAt := time.Now().Add(time.Duration(delaySec) * time.Second)
	_ = s.queueRepo.UpdateTaskAfterFailure(taskID, attempt, &nextRunAt, logText, resultText)
	if s.publishLogRepo != nil {
		_ = s.publishLogRepo.UpdateStatusAndLogsByQueueTaskID(taskID, "queued", logText)
	}
	logx.Warnf(publishQueueLogModule, "队列任务失败，已重试入队 id=%d attempt=%d next_run_at=%s", taskID, attempt, nextRunAt.Format(time.RFC3339))
}

func (s *MigrateService) hydrateQueuePublishLogContext(taskRecord repository.PublishQueueTask, payload map[string]any, uploadData map[string]any, ctx publishworkflow.Context, fallbackTaskID string) string {
	if payload == nil {
		return strings.TrimSpace(fallbackTaskID)
	}
	if uploadData == nil {
		uploadData = map[string]any{}
	}

	execTaskID := strings.TrimSpace(firstNonEmptyString(ctx.TaskID, taskRecord.TaskID, fallbackTaskID))
	if execTaskID != "" {
		payload["task_id"] = execTaskID
	}

	torrentID := strings.TrimSpace(firstNonEmptyString(
		taskRecord.TorrentID,
		ctx.TorrentID,
		processingshared.ToString(payload["torrent_id"], ""),
		processingshared.ToString(uploadData["torrent_id"], ""),
	))
	if torrentID != "" {
		payload["torrent_id"] = torrentID
		uploadData["torrent_id"] = torrentID
	}

	sourceSite := strings.TrimSpace(firstNonEmptyString(
		taskRecord.SourceSite,
		processingshared.ToString(payload["sourceSite"], ""),
		processingshared.ToString(payload["source_site"], ""),
		ctx.SourceNickname,
		ctx.SiteName,
	))
	if sourceSite != "" {
		payload["sourceSite"] = sourceSite
		payload["source_site"] = sourceSite
	}

	name := strings.TrimSpace(firstNonEmptyString(
		processingshared.ToString(uploadData["name"], ""),
		processingshared.ToString(payload["name"], ""),
		ctx.Name,
		taskRecord.Title,
	))
	if name != "" {
		payload["name"] = name
		uploadData["name"] = name
	}

	hash := strings.TrimSpace(firstNonEmptyString(
		processingshared.ToString(uploadData["hash"], ""),
		processingshared.ToString(payload["hash"], ""),
		ctx.Hash,
	))
	if hash != "" {
		payload["hash"] = hash
		uploadData["hash"] = hash
	}

	if execTaskID != "" && s != nil && s.contextState != nil {
		if strings.TrimSpace(ctx.TaskID) == "" {
			ctx.TaskID = execTaskID
		}
		if strings.TrimSpace(ctx.TorrentID) == "" {
			ctx.TorrentID = torrentID
		}
		if strings.TrimSpace(ctx.Name) == "" {
			ctx.Name = name
		}
		if strings.TrimSpace(ctx.Hash) == "" {
			ctx.Hash = hash
		}
		if strings.TrimSpace(ctx.SourceNickname) == "" {
			ctx.SourceNickname = sourceSite
		}
		s.contextState.Set(execTaskID, ctx)
	}

	return execTaskID
}

// promoteNextQueuedSiteInGroup 目标站点「已存在」时，把同一发布批次的下一个站点任务提前到当前时间。
// 参数/返回：task 为刚判定已存在的队列任务；无返回值。
// 失败场景：任务无 group_id、仓储未初始化或更新失败时只记日志，不影响当前任务收尾。
// 副作用：更新下一站点任务的 scheduled_at / next_run_at，并唤醒队列线程立即扫描。
//
// 背景：多站点发布按「并发数分波 + 波次间隔」错开 scheduled_at，避免同时向多个站发种。
// 但「已存在」这次并没有真的发种，白等一个间隔没有意义——把下一站点提到现在，
// 节奏只在真正发出去的站点之间生效。
func (s *MigrateService) promoteNextQueuedSiteInGroup(task repository.PublishQueueTask) {
	if s == nil || s.queueRepo == nil {
		return
	}
	groupID := strings.TrimSpace(task.GroupID)
	if groupID == "" {
		return
	}

	nextSite, err := s.queueRepo.PromoteNextQueuedTaskInGroup(groupID, strings.TrimSpace(task.DownloaderID), task.ID, time.Now())
	if err != nil {
		logx.Warnf(publishQueueLogModule, "提前下一站点任务失败 queue_task_id=%d group_id=%s err=%v", task.ID, groupID, err)
		return
	}
	if strings.TrimSpace(nextSite) == "" {
		return
	}
	logx.Infof(
		publishQueueLogModule,
		"目标站点已存在，下一站点任务提前到当前时间 queue_task_id=%d group_id=%s next_target=%s torrent_id=%s",
		task.ID,
		groupID,
		nextSite,
		strings.TrimSpace(task.TorrentID),
	)
	s.wakePublishQueue()
}

// notifyScheduledSeedContinue 通知定时发种调度器当前种子无需继续等待，立即处理下一个种子。
// 触发场景：目标站点已存在、预检查限制等确定性跳过。
// 参数/返回：task 为刚完成的队列任务；reason 为跳过原因（用于日志）；
// countAsSkipped 为 true 时调度侧需把已计入的「已发布」改判为「跳过」；无返回值。
// 失败场景：未注入回调或任务非定时发种场景时直接返回。
// 副作用：调用外部回调，可能触发定时发种调度器立即执行并修正任务统计。
func (s *MigrateService) notifyScheduledSeedContinue(task repository.PublishQueueTask, reason string, countAsSkipped bool) {
	if s == nil || s.publishQueueScheduledSeedContinueHook == nil {
		return
	}
	if strings.TrimSpace(task.Scene) != "scheduled_seeding" {
		return
	}
	trigger := strings.TrimSpace(task.Trigger)
	if trigger == "" {
		return
	}
	logx.Infof(
		publishQueueLogModule,
		"定时发种队列任务跳过发布(%s)，触发继续处理下一种子 queue_task_id=%d trigger=%s torrent_id=%s target_site=%s count_as_skipped=%t",
		strings.TrimSpace(reason),
		task.ID,
		trigger,
		strings.TrimSpace(task.TorrentID),
		strings.TrimSpace(task.TargetSite),
		countAsSkipped,
	)
	s.publishQueueScheduledSeedContinueHook(trigger, countAsSkipped)
}

func (s *MigrateService) resolveQueueTaskDownloaderID(task repository.PublishQueueTask, payload map[string]any, ctx publishworkflow.Context) string {
	downloaderID := strings.TrimSpace(task.DownloaderID)
	if downloaderID == "" {
		downloaderID = strings.TrimSpace(processingshared.ToString(payload["downloaderId"], processingshared.ToString(payload["downloader_id"], "")))
	}
	if downloaderID == "" {
		downloaderID = strings.TrimSpace(ctx.DownloaderID)
	}
	// 任务自身记录的下载器优先：按下载器分桶后，门控与触发条件必须按任务所属下载器判断，
	// 不能被全局默认下载器覆盖（否则 A 下载器的任务会拿 B 下载器的统计数据做门控）。
	if downloaderID != "" {
		return downloaderID
	}

	root := map[string]any{}
	if s != nil && s.cfg != nil {
		root = s.cfg.Get()
	}
	if crossSeed, ok := root["cross_seed"].(map[string]any); ok && crossSeed != nil {
		if defaultID := strings.TrimSpace(processingshared.ToString(crossSeed["default_downloader"], "")); defaultID != "" {
			return defaultID
		}
	}

	return downloaderID
}

func (s *MigrateService) resolvePublishQueueConfig() publishQueueConfig {
	out := publishQueueConfig{
		Enabled:                     true,
		MaxQueueSize:                1000,
		MaxRetries:                  3,
		MaxRetryDelaySec:            60,
		MaxWorkers:                  1,
		MonitorIntervalSec:          30,
		RetryDelayBase:              2,
		TaskCleanupHours:            24,
		TriggerRecentCountBelow:     15,
		TriggerUploadSpeedBelowMBps: 0,
	}

	root := map[string]any{}
	if s != nil && s.cfg != nil {
		root = s.cfg.Get()
	}
	if root == nil {
		return out
	}
	raw, ok := root["downloader_queue"].(map[string]any)
	if !ok || raw == nil {
		return out
	}

	if value, exists := raw["enabled"]; exists {
		out.Enabled = processingshared.ToBool(value)
	}
	if value, exists := raw["max_queue_size"]; exists {
		if parsed := int64(processingshared.ToFloat(value)); parsed > 0 {
			out.MaxQueueSize = parsed
		}
	}
	if value, exists := raw["max_retries"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed >= 0 {
			out.MaxRetries = parsed
		}
	}
	if value, exists := raw["max_retry_delay"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed > 0 {
			out.MaxRetryDelaySec = parsed
		}
	}
	if value, exists := raw["max_workers"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed > 0 {
			out.MaxWorkers = parsed
		}
	}
	if value, exists := raw["queue_monitor_interval"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed > 0 {
			out.MonitorIntervalSec = parsed
		}
	}
	if value, exists := raw["retry_delay_base"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed > 0 {
			out.RetryDelayBase = parsed
		}
	}
	if value, exists := raw["task_cleanup_hours"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed > 0 {
			out.TaskCleanupHours = parsed
		}
	}
	if value, exists := raw["trigger_recent_count_below"]; exists {
		if parsed := int(processingshared.ToFloat(value)); parsed >= 0 {
			out.TriggerRecentCountBelow = parsed
		}
	}
	if value, exists := raw["trigger_upload_speed_below_mbps"]; exists {
		if parsed := processingshared.ToFloat(value); parsed >= 0 {
			out.TriggerUploadSpeedBelowMBps = parsed
		}
	}

	return out
}

func clampInt(value int, min int, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func computeBackoffSeconds(base int, attempt int, maxDelay int) int {
	if attempt <= 0 {
		return clampInt(5, 1, maxDelay)
	}
	if base <= 1 {
		return clampInt(attempt*5, 1, maxDelay)
	}

	delay := 1
	for i := 0; i < attempt; i++ {
		delay *= base
		if maxDelay > 0 && delay >= maxDelay {
			return maxDelay
		}
	}
	if delay < 1 {
		delay = 1
	}
	if maxDelay > 0 && delay > maxDelay {
		delay = maxDelay
	}
	return delay
}

func firstNonEmptyString(items ...string) string {
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// countRecentActiveSeeds 统计指定下载器「最近 24 小时内的活跃做种数」，用于发布节奏触发条件。
// 参数/返回：downloaderID 为下载器 ID；返回统计值与「数据是否可用」。
// 失败场景：下载器配置缺失或快照缓存未命中时返回 known=false。
// 副作用：无，只读内存中的共享快照，不发起任何下载器请求。
// 说明：数据来自定时同步刚拉到的全量快照，因此统计粒度等于同步间隔（默认 30 分钟），
// 而不是过去每 30 秒登录一次下载器重新统计。
func (s *MigrateService) countRecentActiveSeeds(downloaderID string) (int, bool) {
	rootConfig := map[string]any{}
	if s.cfg != nil {
		rootConfig = s.cfg.Get()
	}
	downloader, err := downloaderclient.FromConfig(rootConfig, downloaderID)
	if err != nil {
		return 0, false
	}
	snapshots, ok := downloaderclient.PeekTorrentSnapshots(downloader)
	if !ok {
		return 0, false
	}

	threshold := time.Now().Unix() - recentSeedWindowSeconds
	count := 0
	for _, snapshot := range snapshots {
		if snapshot.NumComplete >= recentSeedMinLeechers {
			continue
		}
		if snapshot.Ratio > recentSeedRatioIgnore {
			continue
		}
		if snapshot.UpSpeed <= 0 {
			continue
		}
		if snapshot.AddedOn <= 0 || snapshot.AddedOn < threshold {
			continue
		}
		count++
	}
	return count, true
}
