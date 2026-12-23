package bootstrap

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/http/handler"
	migratehandler "github.com/pt-nexus/server/internal/http/handler/migrate"
	"github.com/pt-nexus/server/internal/http/middleware"
	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/platform/netproxy"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service"
	"github.com/pt-nexus/server/internal/service/autoseed"
	"github.com/pt-nexus/server/internal/service/bangumi"
	migrationflow "github.com/pt-nexus/server/internal/service/migrationflow"
	"github.com/pt-nexus/server/internal/service/reseed"
	"github.com/pt-nexus/server/internal/service/scheduledseed"
	"github.com/pt-nexus/server/internal/service/sitehealth"
	"github.com/pt-nexus/server/internal/service/siteprofile"
	"github.com/pt-nexus/server/internal/service/sitetask"
	"github.com/pt-nexus/server/internal/service/trafficdaily"
)

// App 封装 Gin 引擎实例，供主程序启动 HTTP 服务。
type App struct {
	Engine        *gin.Engine
	trackerWorker *service.TrackerService
	dailyWorker   *trafficdaily.Service
}

// NewApp 初始化配置、数据库、服务与路由，并返回可运行的应用实例。
func NewApp() (*App, error) {
	paths := config.ResolveRuntimePaths()
	cfgManager, err := config.NewManager(paths)
	if err != nil {
		return nil, fmt.Errorf("初始化配置管理器失败: %w", err)
	}
	store, err := repository.NewStore(paths)
	if err != nil {
		return nil, fmt.Errorf("初始化数据库失败: %w", err)
	}
	schemaManager := repository.NewSchemaManager(store)
	if err := schemaManager.EnsureSchema(); err != nil {
		return nil, fmt.Errorf("初始化数据库表结构失败: %w", err)
	}
	if err := schemaManager.SyncSitesFromJSON(paths.SitesData); err != nil {
		// 这里必须用 Error 级别：sites_data.json 非法时整个文件的站点元数据（含 migration 角色）
		// 都不会写入 sites 表，站点会保持旧角色，仅 Warn 容易被忽略而误判为「配置没生效」。
		logx.Errorf("启动", "同步站点配置失败；该文件非法会导致所有站点字段（含 migration 角色）不生效 path=%s err=%v", paths.SitesData, err)
	}
	if err := repository.NewMigrateRepository(store).BackfillOfficialSites(); err != nil {
		logx.Warnf("启动", "回填官种站失败 err=%v", err)
	}
	// 剧集坐标（series_key 等）随种子同步写入，升级前的存量行为空；
	// 删种前的「是否已有合集」判定与按资源筛选都依赖它，这里异步补一次，不阻塞启动。
	go repository.BackfillTorrentSeriesKeys(store)

	if err := cfgManager.UseStore(repository.NewAppSettingsRepository(store)); err != nil {
		return nil, fmt.Errorf("init database settings failed: %w", err)
	}
	if err := netproxy.Install(cfgManager.NetworkProxyConfig()); err != nil {
		return nil, fmt.Errorf("init network proxy failed: %w", err)
	}

	authService := service.NewAuthService(cfgManager)
	settingsService := service.NewSettingsService(cfgManager)
	statsRepo := repository.NewStatsRepository(store)
	// 站点发布数汇总表：报表页直接读它，数据由查询时从 publish_logs 结算写入。
	if err := statsRepo.MigratePublishStatsDaily(); err != nil {
		return nil, fmt.Errorf("初始化站点发布数统计表失败: %w", err)
	}
	statsService := service.NewStatsService(statsRepo, cfgManager)
	trackerService := service.NewTrackerService(statsRepo, cfgManager)
	trackerService.Start()
	// 日结算：把每天的上传/下载增量固化到 traffic_stats_daily，供「本月」直接累加。
	trafficDailyService := trafficdaily.New(statsRepo)
	trafficDailyService.Start()
	torrentDataRepo := repository.NewTorrentDataRepository(store)
	torrentDataService := service.NewTorrentDataService(torrentDataRepo, cfgManager)
	// 流量采集并入种子同步节拍：每轮同步结束后顺手采一次，不再单独跑一条下载器轮询线程。
	torrentDataService.SetTrafficCollector(trackerService)
	// 每轮同步的时间与各下载器磁盘余量落库，供「一种多站」头部展示（重启后仍可见）。
	torrentDataService.SetAppSettingsRepository(repository.NewAppSettingsRepository(store))
	torrentDataService.SetIYUULogger(func(level string, message string) {
		settingsService.AppendIYUULog(level, message)
	})
	torrentDataService.StartAutoRefresh()
	localQueryService := service.NewLocalQueryService(repository.NewLocalQueryRepository(store), cfgManager, paths.DataDir)
	crossSeedService := service.NewCrossSeedService(repository.NewCrossSeedRepository(store), cfgManager)

	siteRepo := repository.NewSiteRepository(store)
	alertRepo := repository.NewSiteAlertRepository(store)
	siteHealthService := sitehealth.NewService(siteRepo, alertRepo, cfgManager)
	siteHealthService.Start()
	torrentRepo := repository.NewTorrentRepository(store)
	migrateRepo := repository.NewMigrateRepository(store)
	queueRepo := repository.NewPublishQueueRepository(store)
	publishLogRepo := repository.NewPublishLogRepository(store)
	// 「一种多站」删除种子（含文件）时，需要把命中的发种日志标记为已作废，避免定时发种又发一遍。
	torrentDataService.SetPublishLogRepository(publishLogRepo)
	// 同时取消该种子在发布队列里尚未执行的任务，避免删除后队列继续跑到必然失败。
	torrentDataService.SetPublishQueueRepository(queueRepo)

	migrateService := migrationflow.NewMigrateService(migrateRepo, cfgManager)
	migrateService.InitPublishQueue(queueRepo, statsRepo)
	migrateService.InitPublishLogs(publishLogRepo)
	// 发布进度 / 发种日志列表的「大小」列：按种子 hash 关联 torrents.size。
	migrateService.InitPublishSizeSource(torrentDataRepo)
	torrentTransferService := service.NewTorrentTransferService(migrateRepo, cfgManager)

	scheduledSeedRepo := repository.NewScheduledSeedRepository(store)
	scheduledSeedScheduler := scheduledseed.NewScheduler(scheduledSeedRepo)
	scheduledSeedScheduler.SetEnqueueFn(migrateService.EnqueuePublishQueueBatch)
	scheduledSeedScheduler.SetPublishLogRepo(publishLogRepo)
	migrateService.SetPublishQueueScheduledSeedContinueHook(func(trigger string, countAsSkipped bool) {
		trimmed := strings.TrimSpace(trigger)
		if !strings.HasPrefix(trimmed, "sched:") {
			return
		}
		taskID, parseErr := strconv.ParseInt(strings.TrimPrefix(trimmed, "sched:"), 10, 64)
		if parseErr != nil || taskID <= 0 {
			logx.Warnf("启动", "定时发种继续触发失败 trigger=%s err=%v", trimmed, parseErr)
			return
		}
		// 目标站点已存在属确定性跳过：先把本次入队计入的「已发布」改判为「跳过」，再触发下一个种子。
		if countAsSkipped {
			scheduledSeedScheduler.MarkResultAsSkipped(taskID)
		}
		scheduledSeedScheduler.TriggerTask(taskID)
	})
	migrateService.StartPublishQueueWorker()
	// 加种补偿：发布成功但种子没进下载器的记录，按 30m/1h/3h/6h 退避自动重新加种。
	migrateService.StartAutoAddRetryWorker()
	scheduledSeedScheduler.Start()
	scheduledSeedHandler := handler.NewScheduledSeedHandler(scheduledSeedRepo, scheduledSeedScheduler)

	autoSeedRepo := repository.NewAutoSeedRepository(store)
	// 「一种多站」删除种子时，需要把命中的自动发种记录一并标记为 retained。
	torrentDataService.SetAutoSeedRepository(autoSeedRepo)
	autoSeedService := autoseed.NewService(autoSeedRepo, cfgManager)
	setEnqueueFn := migrateService.EnqueuePublishQueueBatch
	autoSeedService.SetEnqueueFn(setEnqueueFn)
	autoSeedService.SetFetchSeedFn(migrateService.FetchAndStore)
	// 保种到期删种前先问「一种多站」：该分集是否已被某个合集资源覆盖。
	// 覆盖时保种清理跳过（宁可多保、不误删仍在做种的资源），并在日志里说明原因。
	autoSeedService.SetSeriesPackGuard(func(hashes []string) (bool, string) {
		guard, ok := torrentDataService.CheckSeriesPackCoverageWithTimeout(hashes)
		if !ok || !guard.Blocked {
			return false, ""
		}
		return true, guard.Reason
	})
	// 自动发种日志：进度/截图/mediainfo/ptgen/发种事件统一落 auto_seed_logs，供页面「自动发种日志」页签查询。
	autoSeedService.SetLogRepository(repository.NewAutoSeedLogRepository(store))
	// 设置页改「轮询间隔」后立刻唤醒调度器重算，避免要等满上一轮才生效。
	settingsService.SetAutoSeedSchedulerHook(autoSeedService.Wake)
	autoSeedService.Start()
	autoSeedHandler := handler.NewAutoSeedHandler(autoSeedService)
	resourceInfoHandler := handler.NewResourceInfoHandler(migrateRepo)

	// 番组数据（bangumi-data）：启动后台调度，每 24 小时同步一次，支持页面手动触发。
	bangumiService := bangumi.NewService(repository.NewBangumiRepository(store))
	bangumiService.Start()
	bangumiHandler := handler.NewBangumiHandler(bangumiService)

	settingsService.SetIYUUTrigger(func() map[string]any {
		settings := cfgManager.Get()
		iyuuSettings, _ := settings["iyuu_settings"].(map[string]any)
		pathsRaw, _ := iyuuSettings["selected_paths"].([]any)
		paths := make([]string, 0, len(pathsRaw))
		for _, raw := range pathsRaw {
			if value, ok := raw.(string); ok && strings.TrimSpace(value) != "" {
				paths = append(paths, strings.TrimSpace(value))
			}
		}
		if len(paths) == 0 {
			return map[string]any{"success": false, "message": "IYUU 未配置任何路径，无法触发查询"}
		}

		results := make([]map[string]any, 0, len(paths))
		totalProcessed := 0
		successCount := 0
		for _, path := range paths {
			result, status := torrentDataService.QueryIYUU(map[string]any{"save_path": path, "limit": 200})
			entry := map[string]any{"path": path, "status": status, "result": result}
			results = append(results, entry)

			okSuccess := false
			if successValue, ok := result["success"].(bool); ok {
				okSuccess = successValue
			}
			if status == 200 && okSuccess {
				successCount++
				if stats, ok := result["stats"].(map[string]any); ok {
					switch typed := stats["processed_groups"].(type) {
					case int:
						totalProcessed += typed
					case int64:
						totalProcessed += int(typed)
					case float64:
						totalProcessed += int(typed)
					}
				}
			}
		}

		success := successCount > 0
		message := fmt.Sprintf("IYUU 查询完成：成功 %d/%d 个路径", successCount, len(paths))
		return map[string]any{
			"success": success,
			"message": message,
			"data": map[string]any{
				"paths":            paths,
				"processed_groups": totalProcessed,
				"results":          results,
			},
		}
	})

	authHandler := handler.NewAuthHandler(authService)
	settingsHandler := handler.NewSettingsHandler(settingsService, torrentRepo, torrentDataRepo, siteRepo)
	configHandler := handler.NewConfigHandler(settingsService)
	sitesHandler := handler.NewSitesHandler(siteRepo)
	sitesHandler.SetSiteHealth(alertRepo, siteHealthService)
	sitesHandler.SetNovaHDApplyRepo(repository.NewNovaHDApplyRepository(store))
	// 站点账号数据（上传量/下载量/等级/做种数）：从站点侧抓取，和下载器流量统计是两回事。
	// 第三个仓库是「按天快照」，用来算当天增量（上传/下载/做种积分/魔力值）。
	siteDataService := siteprofile.NewService(
		siteRepo,
		repository.NewSiteProfileRepository(store),
		repository.NewSiteProfileDailyRepository(store),
	)
	siteDataHandler := handler.NewSiteDataHandler(siteDataService)
	// 站点数据定时刷新：默认关闭，用户在页面顶部设置每天的执行时刻后由后台调度器触发全量抓取。
	siteDataScheduler := siteprofile.NewScheduler(siteDataService, settingsService)
	siteDataScheduler.Start()
	// 自动领取任务：按站点读取 /task.php 任务列表并领取可领取的任务，计划由用户逐站设置。
	siteTaskRepo := repository.NewSiteTaskRepository(store)
	siteTaskConfigRepo := repository.NewSiteTaskConfigRepository(store)
	// 签到执行历史单独一张表：任务快照会被抓取重写/清空，签到结果要能留得住。
	siteSigninCapRepo := repository.NewSiteSigninCapRepository(store)
	siteTaskService := sitetask.NewService(siteRepo, siteTaskRepo, siteTaskConfigRepo, siteSigninCapRepo)
	siteTaskHandler := handler.NewSiteTaskHandler(siteTaskService)
	siteTaskScheduler := sitetask.NewScheduler(siteTaskService)
	siteTaskScheduler.Start()
	torrentsHandler := handler.NewTorrentsHandler(torrentRepo)
	torrentDataHandler := handler.NewTorrentDataHandler(torrentDataService)
	// IYUU 指定站点辅种：以目标站为维度，把本地已做种资源在目标站重新做种。
	reseedService := reseed.NewService(repository.NewReseedRepository(store), torrentDataRepo, migrateRepo, store, cfgManager)
	reseedHandler := handler.NewReseedHandler(reseedService)
	statsHandler := handler.NewStatsHandler(statsService)
	localQueryHandler := handler.NewLocalQueryHandler(localQueryService)
	crossSeedHandler := handler.NewCrossSeedHandler(crossSeedService)
	migrateHandler := migratehandler.New(migrateService)
	torrentTransferHandler := handler.NewTorrentTransferHandler(torrentTransferService)
	logsHandler := handler.NewLogsHandler(service.NewLogExportService())

	gin.SetMode(resolveGinMode())
	engine := gin.New()
	gin.DefaultWriter = logx.Writer()
	gin.DefaultErrorWriter = logx.Writer()
	if err := engine.SetTrustedProxies(buildTrustedProxies()); err != nil {
		return nil, fmt.Errorf("设置可信代理失败: %w", err)
	}
	engine.Use(
		middleware.RequestContextMiddleware(),
		gin.Logger(),
		gin.Recovery(),
		cors.New(cors.Config{
			AllowAllOrigins:  true,
			AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
			AllowHeaders:     []string{"Content-Type", "Authorization", "X-Requested-With", "X-Internal-API-Key", middleware.RequestIDHeader},
			AllowCredentials: false,
		}),
	)
	engine.Use(middleware.JWTGuard(authService))

	registerRoutes(
		engine,
		paths.StaticDir,
		authHandler,
		settingsHandler,
		configHandler,
		sitesHandler,
		torrentsHandler,
		torrentDataHandler,
		statsHandler,
		localQueryHandler,
		crossSeedHandler,
		migrateHandler,
		torrentTransferHandler,
		logsHandler,
		scheduledSeedHandler,
		autoSeedHandler,
		resourceInfoHandler,
		bangumiHandler,
		reseedHandler,
		siteDataHandler,
		siteTaskHandler,
	)

	return &App{Engine: engine, trackerWorker: trackerService, dailyWorker: trafficDailyService}, nil
}

// registerRoutes 统一注册所有 API 路由与静态资源回退逻辑。
func registerRoutes(
	engine *gin.Engine,
	staticDir string,
	authHandler *handler.AuthHandler,
	settingsHandler *handler.SettingsHandler,
	configHandler *handler.ConfigHandler,
	sitesHandler *handler.SitesHandler,
	torrentsHandler *handler.TorrentsHandler,
	torrentDataHandler *handler.TorrentDataHandler,
	statsHandler *handler.StatsHandler,
	localQueryHandler *handler.LocalQueryHandler,
	crossSeedHandler *handler.CrossSeedHandler,
	migrateHandler *migratehandler.Handler,
	torrentTransferHandler *handler.TorrentTransferHandler,
	logsHandler *handler.LogsHandler,
	scheduledSeedHandler *handler.ScheduledSeedHandler,
	autoSeedHandler *handler.AutoSeedHandler,
	resourceInfoHandler *handler.ResourceInfoHandler,
	bangumiHandler *handler.BangumiHandler,
	reseedHandler *handler.ReseedHandler,
	siteDataHandler *handler.SiteDataHandler,
	siteTaskHandler *handler.SiteTaskHandler,
) {
	engine.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "服务正常", "service": "pt-nexus-go"})
	})

	authAPI := engine.Group("/api/auth")
	{
		authAPI.POST("/login", authHandler.Login)
		authAPI.GET("/status", authHandler.Status)
		authAPI.POST("/change_password", authHandler.ChangePassword)
	}

	api := engine.Group("/api")
	{
		api.GET("/resource_info", resourceInfoHandler.List)
		api.PUT("/resource_info/:id", resourceInfoHandler.Update)
		// 番组数据（bangumi-data）：列表查询、同步状态与手动同步。
		api.GET("/bangumi/items", bangumiHandler.List)
		api.GET("/bangumi/status", bangumiHandler.Status)
		api.POST("/bangumi/sync", bangumiHandler.Sync)
		api.GET("/sites_list", sitesHandler.SitesList)
		api.GET("/sites", sitesHandler.Sites)
		api.POST("/sites/update", sitesHandler.UpdateSite)
		api.POST("/sites/update_dupe", sitesHandler.UpdateSiteDupe)
		api.GET("/sites/detail", sitesHandler.SiteDetail)
		api.POST("/sites/patch", sitesHandler.PatchSite)
		api.POST("/sites/delete", sitesHandler.DeleteSite)
		api.POST("/sites/update_cookie", sitesHandler.UpdateSiteCookie)
		api.POST("/sites/check_cookie", sitesHandler.CheckSiteCookie)
		api.POST("/sites/check_cookie_all", sitesHandler.CheckAllSitesCookie)
		api.GET("/sites/alerts", sitesHandler.SiteAlerts)
		api.POST("/sites/alerts/read", sitesHandler.MarkSiteAlertsRead)
		api.POST("/sites/alerts/clear", sitesHandler.ClearSiteAlerts)
		api.POST("/sites/update_order", sitesHandler.UpdateSitesOrder)
		// 站点标签批量操作（列表页勾选多个站点后统一打标签）。
		api.POST("/sites/batch_tags", sitesHandler.BatchUpdateSiteTags)
		// 站点配置导出（含 Cookie/Passkey）与导入（仅补空、不新增站点）。
		api.GET("/sites/export", sitesHandler.ExportSites)
		api.POST("/sites/import", sitesHandler.ImportSites)
		api.GET("/sites/cookie_sync_targets", sitesHandler.CookieSyncTargets)
		api.GET("/sites/dupe_options", sitesHandler.DupeOptions)
		api.GET("/sites/dupe_search_url", sitesHandler.DupeSearchURL)
		api.POST("/sites/cookie_sync_batch", sitesHandler.BatchUpdateSiteCookies)
		api.GET("/sites/novahd/import_template", sitesHandler.NovaHDImportTemplate)
		api.POST("/sites/novahd/import_links", sitesHandler.NovaHDImportLinks)
		api.POST("/cookiecloud/sync", settingsHandler.CookieCloudSync)
		api.POST("/test_connection", settingsHandler.TestConnection)
		api.POST("/upload_image", settingsHandler.UploadImage)
		api.GET("/settings", settingsHandler.GetSettings)
		api.POST("/settings", settingsHandler.UpdateSettings)
		// 单个下载器独立保存/删除：避免为了改一台下载器而全量覆盖整份设置。
		api.POST("/settings/downloader", settingsHandler.UpsertDownloader)
		api.POST("/settings/downloader/delete", settingsHandler.DeleteDownloader)
		api.GET("/downloader_info", settingsHandler.DownloaderInfo)
		api.GET("/downloaders_list", settingsHandler.DownloadersList)
		api.GET("/all_downloaders", settingsHandler.AllDownloaders)
		api.GET("/ui_settings", settingsHandler.GetUISettings)
		api.POST("/ui_settings", settingsHandler.SaveUISettings)
		api.GET("/ui_settings/global_downloader", settingsHandler.GetGlobalDownloaderUISettings)
		api.POST("/ui_settings/global_downloader", settingsHandler.SaveGlobalDownloaderUISettings)
		api.GET("/ui_settings/cross_seed", settingsHandler.GetCrossSeedUISettings)
		api.POST("/ui_settings/cross_seed", settingsHandler.SaveCrossSeedUISettings)
		api.GET("/ui_settings/publish_logs", settingsHandler.GetPublishLogsUISettings)
		api.POST("/ui_settings/publish_logs", settingsHandler.SavePublishLogsUISettings)
		api.GET("/upload_settings", settingsHandler.GetUploadSettings)
		api.POST("/upload_settings", settingsHandler.SaveUploadSettings)
		api.GET("/iyuu/settings", settingsHandler.GetIYUUSettings)
		api.POST("/iyuu/settings", settingsHandler.SaveIYUUSettings)
		api.POST("/iyuu/trigger_query", settingsHandler.TriggerIYUUQuery)
		api.GET("/iyuu/logs", settingsHandler.IYUUlogs)
		api.GET("/migration/check", settingsHandler.CheckMigrationNeeded)
		api.POST("/migration/execute", settingsHandler.ExecuteMigration)
		api.GET("/migration/history", settingsHandler.MigrationHistory)
		api.GET("/paths", torrentsHandler.Paths)
		api.GET("/settings/cross_seed", settingsHandler.GetCrossSeedSettings)
		api.POST("/settings/cross_seed", settingsHandler.SaveCrossSeedSettings)
		api.GET("/settings/cross_seed/publish_concurrency_info", settingsHandler.PublishConcurrencyInfo)
		api.POST("/settings/cross_seed/ptgen_test", settingsHandler.PostPTGenTest)

		api.GET("/data", torrentDataHandler.Data)
		api.POST("/refresh_data", torrentDataHandler.RefreshData)
		api.GET("/downloader_sync_meta", torrentDataHandler.SyncMeta)
		api.GET("/cached_sites", torrentDataHandler.CachedSites)
		api.POST("/data/delete_cached_site", torrentDataHandler.DeleteCachedSite)
		api.POST("/data/delete_site_link", torrentDataHandler.DeleteSiteLink)
		api.POST("/data/update_publish_at", torrentDataHandler.UpdatePublishAt)
		api.POST("/data/delete", torrentDataHandler.DeleteData)
		api.POST("/iyuu_query", torrentDataHandler.IYUUQuery)
		api.POST("/data/resolve_torrent_url", torrentDataHandler.ResolveTorrentURL)
		api.POST("/iyuu_query_batch", torrentDataHandler.IYUUQueryBatch)
		api.GET("/iyuu_query_batch_progress", torrentDataHandler.IYUUQueryBatchProgress)
		// IYUU 指定站点辅种：状态/启动/进度/停止/记录。
		api.GET("/reseed/status", reseedHandler.Status)
		api.POST("/reseed/run", reseedHandler.Run)
		api.POST("/reseed/default_tags", reseedHandler.SetDefaultTags)
		api.GET("/reseed/progress", reseedHandler.Progress)
		api.POST("/reseed/stop", reseedHandler.Stop)
		api.GET("/reseed/records", reseedHandler.Records)
		api.DELETE("/reseed/records", reseedHandler.ClearRecords)

		api.GET("/chart_data", statsHandler.ChartData)
		api.GET("/speed_data", statsHandler.SpeedData)
		api.GET("/recent_speed_data", statsHandler.RecentSpeedData)
		api.GET("/speed_chart_data", statsHandler.SpeedChartData)
		api.GET("/traffic_collect_status", statsHandler.CollectStatus)
		api.GET("/site_stats", statsHandler.SiteStats)
		api.GET("/group_stats", statsHandler.GroupStats)
		// 报表展示页「站点发布数」：按站点汇总区间内的成功/已存在/失败数，数据源 publish_stats_daily。
		api.GET("/publish_stats", statsHandler.PublishStats)

		api.GET("/cross-seed-data/unique-paths", crossSeedHandler.UniquePaths)
		api.GET("/cross-seed-data", crossSeedHandler.Data)
		api.GET("/cross-seed-data/seed-sites", crossSeedHandler.SeedSites)
		api.POST("/cross-seed-data/test-no-auth", crossSeedHandler.TestNoAuth)
		api.GET("/cross-seed-data/test-no-auth", crossSeedHandler.TestNoAuth)
		api.POST("/cross-seed-data/delete", crossSeedHandler.DeleteData)
		api.POST("/cross-seed-data/scan_warnings", crossSeedHandler.ScanWarnings)
		api.DELETE("/cross-seed-data/delete", crossSeedHandler.DeleteData)
		api.POST("/cross-seed-data/update_publish_at", crossSeedHandler.UpdatePublishAt)

		api.POST("/utils/parse_title", migrateHandler.ParseTitle)
		api.POST("/media/validate", migrateHandler.MediaValidate)
		api.POST("/migrate_torrent", migrateHandler.MigrateTorrent)

		api.GET("/publish_logs", migrateHandler.PublishLogs)
		api.GET("/publish_logs/export", migrateHandler.PublishLogExport)
		api.POST("/publish_logs/delete", migrateHandler.BatchDeletePublishLogs)
		api.POST("/publish_logs/clear", migrateHandler.ClearPublishLogs)
		api.POST("/publish_logs/re_add_downloader", migrateHandler.ReAddPublishLogToDownloader)
		// 加种补偿：统计卡片 / 批量忽略。批量重加种复用上面的 re_add_downloader（请求体带 ids）。
		api.GET("/publish_logs/auto_add_stats", migrateHandler.PublishLogAutoAddStats)
		api.POST("/publish_logs/auto_add_ignore", migrateHandler.IgnorePublishLogAutoAdd)
		api.GET("/publish_logs/by_queue_task/:id", migrateHandler.GetPublishLogByQueueTask)
	}

	migrateAPI := engine.Group("/api/migrate")
	{
		migrateAPI.GET("/get_db_seed_info", migrateHandler.GetDBSeedInfo)
		migrateAPI.POST("/download_torrent_only", migrateHandler.DownloadTorrentOnly)
		migrateAPI.POST("/fetch_and_store", migrateHandler.FetchAndStore)
		migrateAPI.POST("/update_db_seed_info", migrateHandler.UpdateDBSeedInfo)
		migrateAPI.POST("/update_screenshot_review_status", migrateHandler.UpdateScreenshotReviewStatus)
		migrateAPI.POST("/publish", migrateHandler.Publish)
		migrateAPI.POST("/publish_batch/start", migrateHandler.PublishBatchStart)
		migrateAPI.GET("/publish_batch/status/:batch_id", migrateHandler.PublishBatchStatus)
		migrateAPI.POST("/publish_batch/cancel/:batch_id", migrateHandler.PublishBatchCancel)
		migrateAPI.GET("/publish_batch/stream/:batch_id", migrateHandler.PublishBatchStream)
		migrateAPI.POST("/publish_queue/enqueue", migrateHandler.PublishQueueEnqueue)
		migrateAPI.POST("/publish_queue/enqueue_batch", migrateHandler.PublishQueueEnqueueBatch)
		migrateAPI.POST("/publish_queue/enqueue_batch_by_names", migrateHandler.PublishQueueEnqueueBatchByNames)
		migrateAPI.GET("/publish_queue/tasks", migrateHandler.PublishQueueTasks)
		migrateAPI.POST("/publish_queue/next_wave", migrateHandler.PublishQueuePublishNextWave)
		migrateAPI.POST("/publish_queue/tasks/:queue_task_id/publish_now", migrateHandler.PublishQueuePublishNow)
		migrateAPI.DELETE("/publish_queue/tasks/:queue_task_id", migrateHandler.PublishQueueDeleteTask)
		migrateAPI.DELETE("/publish_queue/finished", migrateHandler.PublishQueueClearFinished)
		migrateAPI.POST("/publish_queue/cancel_all", migrateHandler.PublishQueueCancelAll)

		migrateAPI.POST("/batch_fetch_seed_data", migrateHandler.BatchFetchSeedData)
		migrateAPI.POST("/update_preview_data", migrateHandler.UpdatePreviewData)
		migrateAPI.POST("/get_aggregated_torrents", migrateHandler.GetAggregatedTorrents)
		migrateAPI.GET("/batch_fetch_progress", migrateHandler.BatchFetchProgress)
		migrateAPI.GET("/logs/stream/:task_id", migrateHandler.LogsStream)

		migrateAPI.POST("/get_downloader_info", migrateHandler.GetDownloaderInfo)
		migrateAPI.POST("/add_to_downloader", migrateHandler.AddToDownloader)
		migrateAPI.POST("/set_torrent_location", migrateHandler.SetTorrentLocation)
		migrateAPI.POST("/refresh_mediainfo_async", migrateHandler.RefreshMediainfoAsync)

		migrateAPI.GET("/bdinfo_records", migrateHandler.BDInfoRecords)
		migrateAPI.GET("/bdinfo_tasks", migrateHandler.BDInfoTasks)
		migrateAPI.GET("/bdinfo_status/:seed_id", migrateHandler.BDInfoStatus)
		migrateAPI.POST("/refresh_bdinfo/:seed_id", migrateHandler.RefreshBDInfo)
		migrateAPI.POST("/cleanup_bdinfo_process", migrateHandler.CleanupBDInfoProcess)
		migrateAPI.POST("/restart_bdinfo", migrateHandler.RestartBDInfo)
		migrateAPI.GET("/bdinfo_sse/:seed_id", migrateHandler.BDInfoSSE)
		migrateAPI.POST("/bdinfo/progress", migrateHandler.BDInfoProgress)
		migrateAPI.POST("/bdinfo/complete", migrateHandler.BDInfoComplete)
	}

	torrentTransferAPI := engine.Group("/api/torrent/transfer")
	{
		torrentTransferAPI.POST("/prepare", torrentTransferHandler.Prepare)
		torrentTransferAPI.POST("/similar", torrentTransferHandler.Similar)
		torrentTransferAPI.POST("/execute", torrentTransferHandler.Execute)
		torrentTransferAPI.POST("/pause", torrentTransferHandler.Pause)
		torrentTransferAPI.POST("/export", torrentTransferHandler.Export)
		torrentTransferAPI.POST("/add", torrentTransferHandler.Add)
	}

	localQueryAPI := engine.Group("/api/local_query")
	{
		localQueryAPI.GET("/scan/cache", localQueryHandler.ScanCache)
		localQueryAPI.GET("/paths", localQueryHandler.Paths)
		localQueryAPI.GET("/downloaders_with_paths", localQueryHandler.DownloadersWithPaths)
		localQueryAPI.POST("/scan", localQueryHandler.Scan)
		localQueryAPI.GET("/analyze_duplicates", localQueryHandler.AnalyzeDuplicates)
	}

	sitesAPI := engine.Group("/api/sites")
	{
		sitesAPI.POST("/set_not_exist", sitesHandler.SetNotExist)
		sitesAPI.POST("/update_comment", sitesHandler.UpdateComment)
		sitesAPI.GET("/status", sitesHandler.SitesStatus)
		// 站点账号数据：GET 读库（含未抓取的占位行），POST 触发抓取后返回最新结果。
		sitesAPI.GET("/profiles", siteDataHandler.List)
		sitesAPI.POST("/profiles/refresh", siteDataHandler.Refresh)
		// 手动指定保号等级：只改 site_profiles.keep_alive_level 一列，不触发抓取。
		sitesAPI.POST("/profiles/keep-alive", siteDataHandler.SetKeepAlive)
		// 当日增量：按天聚合各站点的上传/下载/做种积分/魔力值增量。
		sitesAPI.GET("/profiles/daily", siteDataHandler.Daily)
		// 上传增量趋势：按天/按月聚合，供趋势折线图使用。
		sitesAPI.GET("/profiles/trend", siteDataHandler.Trend)
		// 单站按天历史：站点数据弹框的折线图 + 明细表（site 必填，from 空为近 7 天）。
		sitesAPI.GET("/profiles/history", siteDataHandler.SiteHistory)
		// 自动领取任务：GET 读计划与任务快照，POST /config 保存计划，POST /run 立即执行（异步）。
		sitesAPI.GET("/tasks", siteTaskHandler.List)
		sitesAPI.POST("/tasks/run", siteTaskHandler.Run)
		// 任务级计划：GET 列表，POST /items/config 保存，DELETE /items/config 删除，
		// POST /items/run 立即执行单任务，GET /logs 查日志。
		sitesAPI.GET("/tasks/items", siteTaskHandler.ListPlans)
		sitesAPI.POST("/tasks/items/config", siteTaskHandler.SavePlan)
		sitesAPI.DELETE("/tasks/items/config", siteTaskHandler.DeletePlan)
		sitesAPI.POST("/tasks/items/run", siteTaskHandler.RunPlan)
		sitesAPI.GET("/tasks/logs", siteTaskHandler.Logs)
		// 今日任务执行情况：需执行/成功/失败/待执行 + 下一个执行时间（query date=YYYY-MM-DD）。
		sitesAPI.GET("/tasks/summary", siteTaskHandler.TaskSummary)
		// 清空执行日志：POST /tasks/logs/clear（body 带筛选条件，全空则清空整表）。
		sitesAPI.POST("/tasks/logs/clear", siteTaskHandler.ClearLogs)
		// 每日签到：签到入口由 signin_targets.go 的静态清单决定，不做能力探测。
		// 直接执行（/tasks/signin/run）或建计划（/tasks/signin/plans），都是异步，
		// 前端轮询 GET /tasks 看 signin 字段。
		sitesAPI.POST("/tasks/signin/run", siteTaskHandler.SigninNow)
		// 一键给「已配置签到页」的站点建每日签到计划（默认 08:00 + 随机延后 10 分钟）。
		sitesAPI.POST("/tasks/signin/plans", siteTaskHandler.CreateSigninPlans)
		// 当日签到汇总：成功/失败/待签各多少站，失败站点带原因（query date=YYYY-MM-DD）。
		sitesAPI.GET("/tasks/signin/summary", siteTaskHandler.SigninSummary)
		// 浏览器代签（Cloudflare Turnstile 这类服务端过不去的人机验证）：
		// GET 拿待代签清单给对方扩展，POST 回报「浏览器已访问过签到页」，
		// 由服务端重新抓页面确认结果 —— 结论只认服务端，扩展改不了。
		sitesAPI.GET("/tasks/signin/browser_targets", siteTaskHandler.BrowserSigninTargets)
		sitesAPI.POST("/tasks/signin/browser_report", siteTaskHandler.ReportBrowserSignin)
	}

	configAPI := engine.Group("/api/config")
	{
		configAPI.GET("/source_priority", configHandler.GetSourcePriority)
		configAPI.POST("/source_priority", configHandler.SaveSourcePriority)
		configAPI.GET("/batch_fetch_filters", configHandler.GetBatchFetchFilters)
		configAPI.POST("/batch_fetch_filters", configHandler.SaveBatchFetchFilters)
		configAPI.GET("/cross_seed_review_filter", configHandler.GetCrossSeedReviewFilter)
		configAPI.POST("/cross_seed_review_filter", configHandler.SaveCrossSeedReviewFilter)
		configAPI.GET("/tags", configHandler.GetTags)
		configAPI.POST("/tags", configHandler.SaveTags)
		// 菜单显隐：GET 供前端启动时读取，POST 供设置页保存后即时生效。
		configAPI.GET("/menu_visibility", configHandler.GetMenuVisibility)
		configAPI.POST("/menu_visibility", configHandler.SaveMenuVisibility)
		// 站点数据定时刷新：页面顶部「定时刷新」读写每天执行时刻。
		configAPI.GET("/site_data_refresh", configHandler.GetSiteDataRefresh)
		configAPI.POST("/site_data_refresh", configHandler.SaveSiteDataRefresh)
		configAPI.GET("/auto_seed_scheduler", configHandler.GetAutoSeedScheduler)
		configAPI.POST("/auto_seed_scheduler", configHandler.SaveAutoSeedScheduler)
	}

	scheduledSeedAPI := engine.Group("/api/scheduled-seed")
	{
		scheduledSeedAPI.GET("/tasks", scheduledSeedHandler.ListTasks)
		scheduledSeedAPI.POST("/tasks", scheduledSeedHandler.CreateTask)
		// 批量操作路由需注册在 :id 参数路由之前，避免静态路径被参数捕获
		scheduledSeedAPI.POST("/tasks/batch/delete", scheduledSeedHandler.BatchDelete)
		scheduledSeedAPI.POST("/tasks/batch/status", scheduledSeedHandler.BatchSetStatus)
		scheduledSeedAPI.POST("/tasks/batch/trigger", scheduledSeedHandler.BatchTrigger)
		scheduledSeedAPI.GET("/tasks/:id", scheduledSeedHandler.GetTask)
		scheduledSeedAPI.PUT("/tasks/:id", scheduledSeedHandler.UpdateTask)
		scheduledSeedAPI.DELETE("/tasks/:id", scheduledSeedHandler.DeleteTask)
		scheduledSeedAPI.POST("/tasks/:id/toggle", scheduledSeedHandler.ToggleTask)
		scheduledSeedAPI.POST("/tasks/:id/trigger", scheduledSeedHandler.TriggerTask)
		scheduledSeedAPI.GET("/seeds", scheduledSeedHandler.ListAvailableSeeds)
		scheduledSeedAPI.GET("/seed-sites", scheduledSeedHandler.GetSeedSites)
	}

	autoSeedAPI := engine.Group("/api/auto-seed")
	{
		autoSeedAPI.GET("/rules", autoSeedHandler.ListRules)
		autoSeedAPI.POST("/rules", autoSeedHandler.SaveRule)
		autoSeedAPI.PUT("/rules/:id", autoSeedHandler.SaveRule)
		autoSeedAPI.DELETE("/rules/:id", autoSeedHandler.DeleteRule)
		autoSeedAPI.POST("/rules/:id/trigger", autoSeedHandler.TriggerRule)
		autoSeedAPI.GET("/items", autoSeedHandler.ListItems)
		autoSeedAPI.POST("/items/manual", autoSeedHandler.AddManualURL)
		autoSeedAPI.PUT("/items/:id/organize", autoSeedHandler.OrganizeItem)
		autoSeedAPI.POST("/items/push", autoSeedHandler.PushItems)
		autoSeedAPI.POST("/items/publish", autoSeedHandler.PublishItems)
		autoSeedAPI.POST("/items/delete", autoSeedHandler.DeleteItems)
		autoSeedAPI.GET("/progress", autoSeedHandler.Progress)
		autoSeedAPI.POST("/progress/sync", autoSeedHandler.SyncProgress)
		autoSeedAPI.GET("/logs", autoSeedHandler.ListLogs)
		autoSeedAPI.POST("/logs/clear", autoSeedHandler.ClearLogs)
	}

	logsAPI := engine.Group("/api/logs")
	{
		logsAPI.GET("/export", logsHandler.Export)
	}

	engine.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "接口不存在"})
			return
		}

		requestPath := c.Request.URL.Path
		cleaned := path.Clean("/" + strings.TrimPrefix(requestPath, "/"))
		if strings.HasPrefix(cleaned, "/..") {
			c.String(http.StatusBadRequest, "非法路径")
			return
		}
		if cleaned != "/" && !strings.HasSuffix(cleaned, "/") {
			rel := strings.TrimPrefix(cleaned, "/")
			candidate := filepath.Join(staticDir, rel)
			if stat, err := os.Stat(candidate); err == nil && stat.Mode().IsRegular() {
				setStaticFileCacheHeaders(c, cleaned)
				c.File(candidate)
				return
			}
			if isStaticAssetRequest(cleaned) {
				setNoCacheHeaders(c)
				c.String(http.StatusNotFound, "static asset not found")
				return
			}
		}

		indexPath := filepath.Join(staticDir, "index.html")
		if _, err := os.Stat(indexPath); err == nil {
			setNoCacheHeaders(c)
			c.File(indexPath)
			return
		}
		c.String(http.StatusNotFound, "PT Nexus Go 接口服务")
	})
}

// setStaticFileCacheHeaders 根据前端构建产物类型设置缓存头，避免入口页缓存旧 chunk 清单。
func setStaticFileCacheHeaders(c *gin.Context, requestPath string) {
	if strings.EqualFold(path.Base(requestPath), "index.html") || strings.EqualFold(filepath.Ext(requestPath), ".html") {
		setNoCacheHeaders(c)
		return
	}
	if strings.HasPrefix(requestPath, "/assets/") {
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	c.Header("Cache-Control", "no-cache")
}

// setNoCacheHeaders 禁止浏览器缓存 SPA 入口，确保版本更新后重新获取最新资源引用。
func setNoCacheHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
}

// isStaticAssetRequest 判断请求是否指向构建产物文件，缺失时应返回 404 而不是回退到 SPA 入口。
func isStaticAssetRequest(requestPath string) bool {
	if strings.HasPrefix(requestPath, "/assets/") {
		return true
	}
	return filepath.Ext(requestPath) != ""
}

// resolveGinMode 读取 GIN_MODE，默认使用 release 降低无关调试输出。
func resolveGinMode() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("GIN_MODE")))
	switch mode {
	case gin.DebugMode, gin.TestMode:
		return mode
	default:
		return gin.ReleaseMode
	}
}

// buildTrustedProxies 汇总可信代理配置，避免信任所有代理带来的安全风险。
func buildTrustedProxies() []string {
	trusted := []string{"127.0.0.1", "::1"}
	extra := strings.Split(os.Getenv("TRUSTED_PROXIES"), ",")
	for _, proxy := range extra {
		trimmed := strings.TrimSpace(proxy)
		if trimmed == "" {
			continue
		}
		if net.ParseIP(trimmed) == nil && !strings.Contains(trimmed, "/") {
			continue
		}
		already := false
		for _, existing := range trusted {
			if existing == trimmed {
				already = true
				break
			}
		}
		if !already {
			trusted = append(trusted, trimmed)
		}
	}
	return trusted
}

// buildAllowedOrigins 汇总允许跨域来源，支持默认值与环境变量扩展。
func buildAllowedOrigins() []string {
	allowed := []string{
		"http://localhost:35275",
		"http://127.0.0.1:5173",
		"http://localhost:5173",
		"http://127.0.0.1:5174",
		"http://localhost:5174",
		"http://127.0.0.1:5274",
		"http://localhost:5274",
		"http://127.0.0.1:5275",
		"http://localhost:5275",
	}
	extra := strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",")
	for _, origin := range extra {
		trimmed := strings.TrimSpace(origin)
		if trimmed == "" {
			continue
		}
		already := false
		for _, existing := range allowed {
			if existing == trimmed {
				already = true
				break
			}
		}
		if !already {
			allowed = append(allowed, trimmed)
		}
	}
	return allowed
}
