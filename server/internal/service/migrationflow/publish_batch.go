package migrationflow

import (
	"runtime"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	acquirefetch "github.com/pt-nexus/server/internal/service/acquire/fetch"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
	publishworkflow "github.com/pt-nexus/server/internal/service/publish/workflow"
	settingspkg "github.com/pt-nexus/server/internal/service/settings"
)

// sortPublishTargetsBySiteOrder 把多站发布的目标站顺序对齐「站点管理」里的排序序号。
// 参数/返回：targets 为原始目标站昵称列表；返回按站点排序序号重排后的列表（查询失败时原样返回）。
// 说明：站点选择面板是按点击顺序累积目标站的，「立即发布」与「加入队列」都走这里，
// 保证实际发种顺序等于用户在站点管理里设定的顺序，而不是勾选顺序。
// 失败场景：仓储/数据库不可用时返回入参顺序，不阻断发布。
// 副作用：只读查询 sites 表；顺序发生变化时写一条日志。
func (s *MigrateService) sortPublishTargetsBySiteOrder(targets []string) []string {
	if s == nil || s.repo == nil || len(targets) <= 1 {
		return targets
	}
	sorted := repository.SortSiteNicknamesByPublishOrder(s.repo.DB(), targets)
	if len(sorted) != len(targets) {
		return targets
	}
	changed := false
	for index := range sorted {
		if sorted[index] != targets[index] {
			changed = true
			break
		}
	}
	if changed {
		logx.Infof(publishQueueLogModule, "目标站按站点管理排序重排: %s -> %s",
			strings.Join(targets, ","), strings.Join(sorted, ","))
	}
	return sorted
}

func (s *MigrateService) Publish(payload map[string]any) (map[string]any, int) {
	startedAt := time.Now()

	// 可发种时间检查：未到可发种时间不能发种。
	ctxTaskID := strings.TrimSpace(processingshared.ToString(payload["task_id"], processingshared.ToString(payload["taskId"], "")))
	if ctxTaskID != "" && s.contextState != nil {
		if ctx, ok := s.contextState.Get(ctxTaskID); ok {
			if publishAt, notReached := s.resolveSeedPublishAtNotReached(ctx.TorrentID, time.Now()); notReached {
				result := map[string]any{"success": false, "logs": "错误: " + publishAtBlockMessage(publishAt) + "。", "url": nil}
				s.appendPublishLog(payload, ctxTaskID, strings.TrimSpace(ctx.TorrentID), result, 400, time.Since(startedAt))
				return result, 400
			}
		}
	}

	normalizedPayload := s.normalizePublishPayloadWithCrossSeedDefaults(payload)
	defaultDownloaderID := s.resolveDefaultPublishDownloaderID()
	rootConfig := map[string]any{}
	if s.cfg != nil {
		rootConfig = s.cfg.Get()
	}

	result, status := publishworkflow.ExecutePublishFromPayload(
		publishworkflow.PublishFromPayloadInput{
			Payload:             normalizedPayload,
			TorrentPath:         "",
			DefaultDownloaderID: defaultDownloaderID,
			RootConfig:          rootConfig,
		},
		publishworkflow.PublishFromPayloadDeps{
			ContextState:                      s.contextState,
			GetSiteByName:                     s.repo.GetSiteByName,
			FindSiteNicknameByGroup:           s.repo.FindSiteNicknameByGroup,
			IsTransferForbiddenByOfficialSite: s.repo.IsTransferForbiddenByOfficialSite,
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
			AddToDownloader: s.AddToDownloader,
			UpdateTorrentDetails: func(input publishworkflow.PublishTorrentDetailsUpdateInput) (int64, error) {
				if s == nil || s.repo == nil {
					return 0, nil
				}
				return s.repo.UpdateTorrentDetailsAfterPublish(
					input.Hashes,
					input.Name,
					input.DownloaderID,
					input.SiteNickname,
					input.DetailsURL,
				)
			},
		},
	)

	ctxTaskID = strings.TrimSpace(processingshared.ToString(normalizedPayload["task_id"], processingshared.ToString(normalizedPayload["taskId"], "")))
	ctxTorrentID := ""
	if ctxTaskID != "" && s.contextState != nil {
		if ctx, ok := s.contextState.Get(ctxTaskID); ok {
			ctxTorrentID = strings.TrimSpace(ctx.TorrentID)
		}
	}
	s.appendPublishLog(normalizedPayload, ctxTaskID, ctxTorrentID, result, status, time.Since(startedAt))
	return result, status
}

func (s *MigrateService) StartPublishBatch(payload map[string]any) (map[string]any, int) {
	targets := processingshared.ToStringSlice(payload["targetSites"])
	if len(targets) == 0 {
		targets = processingshared.ToStringSlice(payload["target_sites"])
	}
	if len(targets) == 0 {
		return map[string]any{"success": false, "message": "缺少 targetSites 参数"}, 400
	}

	// 发种顺序 = 站点管理里的排序序号（不是面板上的勾选顺序）。
	targets = s.sortPublishTargetsBySiteOrder(targets)

	// 计算批量发布并发（对齐 Python 规则：payload.concurrency 优先，否则走 cross_seed 配置）。
	rootConfig := map[string]any{}
	if s != nil && s.cfg != nil {
		rootConfig = s.cfg.Get()
	}
	crossSeed := map[string]any{}
	if rootConfig != nil {
		if item, ok := rootConfig["cross_seed"].(map[string]any); ok && item != nil {
			crossSeed = item
		}
	}

	concurrency := int(processingshared.ToFloat(payload["concurrency"]))
	if concurrency < 1 {
		mode := strings.TrimSpace(processingshared.ToString(payload["concurrency_mode"], processingshared.ToString(crossSeed["publish_batch_concurrency_mode"], "cpu")))
		manualValue := int(processingshared.ToFloat(crossSeed["publish_batch_concurrency_manual"]))
		if manualValue < 1 {
			manualValue = settingspkg.BatchPublishDefaultConcurrency
		}
		cpuThreads := runtime.NumCPU()
		if cpuThreads < 1 {
			cpuThreads = 1
		}

		switch mode {
		case "cpu":
			concurrency = cpuThreads * 2
		case "all":
			concurrency = len(targets)
		case "manual":
			concurrency = manualValue
		default:
			concurrency = settingspkg.BatchPublishDefaultConcurrency
		}
	}
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > settingspkg.BatchPublishMaxConcurrency {
		concurrency = settingspkg.BatchPublishMaxConcurrency
	}
	if concurrency > len(targets) {
		concurrency = len(targets)
	}

	// 下载器发布节奏：该下载器「分钟间隔」>0 时接管并发，按它的并发数分波、波间等待间隔。
	// 存量下载器默认间隔为 0，此时完全不改变上面的并发策略。
	// 页面（「选择发布站点」步骤）填了「发种间隔时间」>0 时，以页面值为准，并发仍取该下载器配置。
	pacingDownloaderID := s.resolvePublishPacingDownloaderID(payload)
	pacingOverrideMinutes := resolvePayloadPublishIntervalMinutes(payload)
	pacingOverrideConcurrency := resolvePayloadPublishConcurrency(payload)
	publishInterval, pacingConcurrency := s.resolvePublishPacing(pacingDownloaderID, pacingOverrideMinutes, pacingOverrideConcurrency)
	if publishInterval > 0 {
		concurrency = pacingConcurrency
		if concurrency > len(targets) {
			concurrency = len(targets)
		}
		if concurrency < 1 {
			concurrency = 1
		}
		logx.Infof(
			publishQueueLogModule,
			"批量发布按发布节奏执行 downloader=%s interval=%s source=%s concurrency=%d targets=%d",
			pacingDownloaderID,
			publishInterval,
			pacingIntervalSourceLabel(pacingOverrideMinutes),
			concurrency,
			len(targets),
		)
	}

	batchID := s.newID("batch")
	s.publishState.Start(batchID, len(targets), concurrency, time.Now())

	// 把本批次登记到发布队列表（status=dispatched），让「下载器发布进度」页面能看到立即发布的任务。
	// 执行仍由下面的实时 runner 负责，登记记录只用于展示与状态回写（队列调度器不会领取 dispatched）。
	progress := s.registerLivePublishProgress(livePublishProgressInput{
		BatchID:      batchID,
		Payload:      payload,
		Targets:      targets,
		Concurrency:  concurrency,
		Interval:     publishInterval,
		DownloaderID: pacingDownloaderID,
	})

	// 登记批次上下文，供进度页对 dispatched 记录做单站取消 / 单站立即发布。
	s.liveBatchesMu.Lock()
	s.liveBatches[batchID] = &liveBatchContext{tracker: progress, payload: payload}
	s.liveBatchesMu.Unlock()

	go func() {
		s.runPublishBatch(batchID, payload, targets, concurrency, publishInterval, progress)
		// 批次结束后移除上下文（状态容器保留历史供查询，站外操作只对运行中批次开放）。
		s.liveBatchesMu.Lock()
		delete(s.liveBatches, batchID)
		s.liveBatchesMu.Unlock()
	}()
	return map[string]any{
		"success":                  true,
		"batch_id":                 batchID,
		"concurrency":              concurrency,
		"publish_interval_minutes": int(publishInterval / time.Minute),
		"message":                  "批量发布任务已启动",
	}, 200
}

func (s *MigrateService) runPublishBatch(batchID string, payload map[string]any, targets []string, concurrency int, interval time.Duration, progress *livePublishProgressTracker) {
	publishworkflow.RunManagedBatchPublishFromPayload(
		publishworkflow.ManagedBatchFromPayloadInput{
			BatchID:     batchID,
			Targets:     targets,
			Concurrency: concurrency,
			Interval:    interval,
			Payload:     payload,
		},
		publishworkflow.ManagedBatchFromPayloadDeps{
			State: s.publishState,
			// 发布前把该站点对应的队列进度记录 ID 注入 payload：发种日志据此按 queue_task_id 归并，
			// 否则「下载器发布进度」页点「日志」会因 publish_logs 无法与队列任务关联而显示为空。
			PublishPayload: func(targetPayload map[string]any) (map[string]any, int) {
				if targetPayload != nil && progress != nil {
					siteName := strings.TrimSpace(processingshared.ToString(targetPayload["targetSite"], ""))
					if queueTaskID := progress.queueTaskID(siteName); queueTaskID > 0 {
						targetPayload["queue_task_id"] = queueTaskID
						targetPayload["queue_group_id"] = batchID
					}
				}
				return s.Publish(targetPayload)
			},
			// 站点开始/结束时回写进度记录，使进度页的状态与实际发布时间保持实时。
			OnSiteProgress: progress.progress,
			// 批次被取消时，把还没轮到的记录落为「已取消」，避免卡在「待发布」。
			OnBatchStopped: progress.markBatchStopped,
		},
	)
}

func (s *MigrateService) PublishBatchStatus(batchID string) (map[string]any, int) {
	task, ok := s.publishState.Status(batchID)
	if !ok {
		return map[string]any{"success": false, "message": "任务不存在"}, 404
	}
	return map[string]any{"success": true, "task": task}, 200
}

func (s *MigrateService) PublishBatchCancel(batchID string) (map[string]any, int) {
	if !s.publishState.Cancel(batchID) {
		return map[string]any{"success": false, "message": "任务不存在"}, 404
	}
	return map[string]any{"success": true, "message": "取消信号已发送"}, 200
}

func (s *MigrateService) SubscribePublishEvents(batchID string) (chan map[string]any, bool) {
	return s.publishState.Subscribe(batchID)
}

func (s *MigrateService) UnsubscribePublishEvents(batchID string, ch chan map[string]any) {
	s.publishState.Unsubscribe(batchID, ch)
}
