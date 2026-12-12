package autoseed

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/acquire/fetch"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
	processingrepair "github.com/pt-nexus/server/internal/service/processing/repair"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
	"gorm.io/gorm"
)

const (
	moduleAutoSeed = "自动发种"
	bytesPerGB     = int64(1024 * 1024 * 1024)
)

// rewriteTorrentCommentIfNeeded 在本地 .torrent 文件存在时，把详情页地址写入其 comment 字段，
// 以便后续下载器同步时能通过 extractDetailFromComment 解析出 details。保持 infohash 不变。
// torrentPath 为 fetchItemDetails 下载到本地的种子文件路径；detailURL 为站点详情页地址。
// 失败静默（仅记录日志），不影响后续添加下载器流程。
func rewriteTorrentCommentIfNeeded(torrentPath, detailURL string) {
	torrentPath = strings.TrimSpace(torrentPath)
	detailURL = strings.TrimSpace(detailURL)
	if torrentPath == "" || detailURL == "" {
		return
	}
	content, err := os.ReadFile(torrentPath)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "写入种子 comment 前读取文件失败 path=%s err=%v", torrentPath, err)
		return
	}
	if len(content) == 0 {
		return
	}
	rewritten, err := fetch.RewriteTorrentComment(content, detailURL)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "重写种子 comment 失败 path=%s detail=%s err=%v", torrentPath, detailURL, err)
		return
	}
	if len(rewritten) == 0 {
		return
	}
	if err := os.WriteFile(torrentPath, rewritten, 0o644); err != nil {
		logx.Warnf(moduleAutoSeed, "写回种子 comment 失败 path=%s err=%v", torrentPath, err)
	}
}

// EnqueueFn 定义自动发种向现有发布队列投递任务的函数签名。
type EnqueueFn func(payload map[string]any) (map[string]any, int)

// FetchSeedFn 定义自动发种复用详情抓取与种子下载链路的函数签名。
type FetchSeedFn func(payload map[string]any) (map[string]any, int)

// Service 编排自动发种规则、RSS 拉取、下载器推送、进度同步和发布入队。
// 参数/返回：依赖仓储、配置和发布队列函数；接口方法返回结果 map 与错误。
// 失败场景：配置缺失、RSS 请求失败、下载器不可用或数据库写入失败时返回 error。
// 副作用：会发起网络请求、写数据库、向下载器添加/删除任务，并启动后台 goroutine。
type Service struct {
	repo      *repository.AutoSeedRepository
	logRepo   *repository.AutoSeedLogRepository
	cfg       *config.Manager
	enqueueFn EnqueueFn
	fetchFn   FetchSeedFn

	stopCh    chan struct{}
	doneCh    chan struct{}
	triggerCh chan int64
	// wakeCh 用于规则增删改后唤醒调度器立即重算轮询间隔，避免改完频率还要等满上一轮。
	wakeCh chan struct{}
	once   sync.Once

	// retentionLogSeen 记录「保种跳过」日志的最近写入时间，键为 item_id + 原因。
	// 保种清理每轮 tick 都会扫一遍候选，逐条写库会很快把 2 万条的日志表刷满，因此同一条目同一原因按冷却期去重。
	retentionLogMu   sync.Mutex
	retentionLogSeen map[string]time.Time

	// seriesPackGuardFn 判断待删的种子是否已被某个合集资源覆盖。
	// 由 bootstrap 注入「一种多站」的检查能力，避免 autoseed 直接依赖 torrentdata 包。
	// 为 nil 时不做保护（保持旧行为）。
	seriesPackGuardFn SeriesPackGuardFn
}

// SeriesPackGuardFn 判断给定种子是否已被合集资源覆盖。
// 参数/返回：hashes 为待删种子 infohash；返回 (是否被覆盖, 可直接展示的原因)。实现方不应 panic。
// 失败场景：实现方查不到数据时返回 false（不保护）。
type SeriesPackGuardFn func(hashes []string) (bool, string)

// SetSeriesPackGuard 注入合集覆盖检查能力。
// 参数/返回：fn 为检查函数，传 nil 表示关闭保护。
// 失败场景：服务为 nil 时静默返回。
// 副作用：修改服务内部字段，应在启动阶段调用一次。
func (s *Service) SetSeriesPackGuard(fn SeriesPackGuardFn) {
	if s == nil {
		return
	}
	s.seriesPackGuardFn = fn
}

// seriesPackBlockedError 表示保种到期删除被「已有合集资源」拦下。
// 与普通删除失败区分：这是跳过而非失败，不应走入「删除失败下轮重试」分支。
type seriesPackBlockedError struct {
	reason string
}

func (e *seriesPackBlockedError) Error() string {
	if e == nil {
		return ""
	}
	return e.reason
}

// NewService 创建自动发种服务实例。
func NewService(repo *repository.AutoSeedRepository, cfg *config.Manager) *Service {
	return &Service{
		repo:      repo,
		cfg:       cfg,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
		triggerCh: make(chan int64, 32),
		wakeCh:    make(chan struct{}, 1),
	}
}

// wake 唤醒调度器重算轮询间隔（规则增删改、调度设置变更后调用，非阻塞）。
func (s *Service) wake() {
	if s == nil || s.wakeCh == nil {
		return
	}
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// Wake 对外暴露唤醒能力，供设置页保存轮询间隔后立即生效。
// 参数/返回：无参数、无返回值。
// 失败场景：服务未初始化时静默返回。
// 副作用：向内部唤醒通道投递信号（非阻塞，最多堆积 1 个）。
func (s *Service) Wake() {
	s.wake()
}

// SetEnqueueFn 注入发布队列入队函数。
func (s *Service) SetEnqueueFn(fn EnqueueFn) {
	if s == nil {
		return
	}
	s.enqueueFn = fn
}

// SetFetchSeedFn 注入详情抓取与种子下载函数。
func (s *Service) SetFetchSeedFn(fn FetchSeedFn) {
	if s == nil {
		return
	}
	s.fetchFn = fn
}

// Start 启动后台自动发种轮询任务。
func (s *Service) Start() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		go s.run()
		logx.Infof(moduleAutoSeed, "自动发种调度器已启动")
	})
}

// Stop 停止后台自动发种轮询任务。
func (s *Service) Stop() {
	if s == nil {
		return
	}
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
		<-s.doneCh
	}
}

// TriggerRule 手动触发指定规则立即拉取一次 RSS。
func (s *Service) TriggerRule(ruleID int64) {
	if s == nil || ruleID <= 0 {
		return
	}
	select {
	case s.triggerCh <- ruleID:
	default:
		logx.Warnf(moduleAutoSeed, "手动触发队列已满 rule_id=%d", ruleID)
	}
}

// 自动发种调度间隔由设置页控制（ui_settings.auto_seed_scheduler.tick_interval_minutes），
// 最低 1 分钟；配置缺失或读取失败时回退 1 分钟，保证进度同步与保种清理不会停摆。
const (
	defaultAutoSeedTickMinutes = 1
	minAutoSeedTickMinutes     = 1
	maxAutoSeedTickMinutes     = 1440
)

func (s *Service) run() {
	defer close(s.doneCh)
	lastInterval := time.Duration(0)
	for {
		// 每轮读一次设置页的轮询间隔；保存设置会通过 Wake() 立刻回到这里重算。
		interval := s.nextTickInterval()
		if interval != lastInterval {
			logx.Infof(moduleAutoSeed, "自动发种轮询间隔已更新 interval=%s", interval)
			lastInterval = interval
		}
		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
			s.processTick()
		case <-s.wakeCh:
			// 规则增删改 / 调度设置变更：停掉当前等待，回到循环顶部按新间隔重算。
			timer.Stop()
			continue
		case ruleID := <-s.triggerCh:
			timer.Stop()
			s.processRuleByID(ruleID)
		case <-s.stopCh:
			timer.Stop()
			return
		}
	}
}

// nextTickInterval 读取设置页配置的调度轮询间隔。
// 参数/返回：无入参；返回 tick_interval_minutes 对应的时长，未配置时 1 分钟，越界按 [1,1440] 夹取。
// 失败场景：配置不可用时回退默认 1 分钟，不阻塞调度器。
// 副作用：无，仅读取内存配置。
//
// 说明：tick 只决定「多久检查一次有没有规则到期」，规则自身的拉取频率由
// auto_seed_rules.next_run_at 门控（FindDueRules），两者互不影响。
func (s *Service) nextTickInterval() time.Duration {
	minutes := defaultAutoSeedTickMinutes
	if s != nil && s.cfg != nil {
		if cfg := s.cfg.Get(); cfg != nil {
			if ui, ok := cfg["ui_settings"].(map[string]any); ok {
				if scheduler, ok := ui["auto_seed_scheduler"].(map[string]any); ok {
					minutes = clampInt(toInt(scheduler["tick_interval_minutes"], defaultAutoSeedTickMinutes), minAutoSeedTickMinutes, maxAutoSeedTickMinutes)
				}
			}
		}
	}
	return time.Duration(minutes) * time.Minute
}

func (s *Service) processTick() {
	if s == nil || s.repo == nil {
		return
	}
	// 没有配置任何规则时不做任何拉取：FindDueRules 只返回「已启用且到期」的规则，
	// 结果为空就直接跳过，不发 RSS 请求、不抓详情、不碰下载器。
	// 进度同步与保种清理仍要跑，避免已下载完成的记录卡住、到期保种记录清不掉。
	if _, err := s.pullDueRules(time.Now()); err != nil {
		logx.Warnf(moduleAutoSeed, "查询到期规则失败 err=%v", err)
		return
	}
	s.SyncProgressAndAutoPublish("")
	s.cleanupExpiredRetainedSeeds()
	// 日志表只留最近 2 万条：自动发种每轮都会写日志，长期运行必须自我截断。
	s.trimLogs()
}

// pullDueRules 拉取所有「已启用且到期」的规则，返回实际拉取的规则数。
// 参数/返回：now 为当前时间；返回拉取条数与查询错误。
// 失败场景：规则查询失败时返回错误，调用方决定是否继续跑进度同步。
// 副作用：对每条到期规则发起 RSS 请求、抓详情并推送到下载器。
//
// 没有任何规则配置（或全部暂停、全部未到期）时返回 0，不产生任何网络请求。
func (s *Service) pullDueRules(now time.Time) (int, error) {
	if s == nil || s.repo == nil {
		return 0, nil
	}
	rules, err := s.repo.FindDueRules(now)
	if err != nil {
		return 0, err
	}
	if len(rules) == 0 {
		return 0, nil
	}
	for idx := range rules {
		s.processRule(&rules[idx])
	}
	return len(rules), nil
}

func (s *Service) processRuleByID(ruleID int64) {
	rule, err := s.repo.GetRule(ruleID)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "查询手动规则失败 rule_id=%d err=%v", ruleID, err)
		return
	}
	s.processRule(rule)
}

func (s *Service) processRule(rule *repository.AutoSeedRule) {
	if s == nil || s.repo == nil || rule == nil {
		return
	}
	next := time.Now().Add(time.Duration(clampInt(rule.PullIntervalMinutes, 1, 1440)) * time.Minute)

	root := s.rootConfig()
	downloader, downloaderErr := downloaderclient.FromConfig(root, strings.TrimSpace(rule.DownloaderID))
	if downloaderErr != nil {
		_ = s.repo.MarkRulePulled(rule.ID, next, "未获取到下载器: "+downloaderErr.Error(), rule.Enabled)
		logx.Warnf(moduleAutoSeed, "规则缺少下载器 rule_id=%d err=%v", rule.ID, downloaderErr)
		return
	}

	// 最低剩余空间按下载器独立配置（min_free_space_gb，0 表示不限制）。
	// 空间不足时本轮直接跳过：不拉 RSS、不抓详情、不往下载器加种，避免把盘写满。
	spaceThreshold := downloader.MinFreeSpaceBytes()
	freeBytes := int64(-1) // -1 表示未知，未知时不做累减判断
	if spaceThreshold > 0 {
		probed, freeErr := downloader.FetchFreeSpaceBytes()
		switch {
		case freeErr != nil:
			logx.Warnf(moduleAutoSeed, "查询下载器剩余空间失败，本轮跳过空间校验 rule_id=%d downloader_id=%s err=%v", rule.ID, downloader.ID, freeErr)
		case probed <= 0:
			logx.Warnf(moduleAutoSeed, "下载器未返回有效剩余空间，本轮跳过空间校验 rule_id=%d downloader_id=%s", rule.ID, downloader.ID)
		default:
			freeBytes = probed
		}
		if freeBytes >= 0 && freeBytes < spaceThreshold {
			reason := fmt.Sprintf("下载器剩余空间不足（%.1fGB < 最低 %dGB），本轮未拉取", float64(freeBytes)/float64(bytesPerGB), downloader.MinFreeSpaceGB)
			enabled := rule.Enabled
			if rule.AutoPause {
				enabled = false
			}
			_ = s.repo.MarkRulePulled(rule.ID, next, reason, enabled)
			logx.Warnf(moduleAutoSeed, "规则跳过 rule_id=%d reason=%s free_bytes=%d threshold_bytes=%d", rule.ID, reason, freeBytes, spaceThreshold)
			s.appendRuleLog(rule, nil, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusFailed,
				fmt.Sprintf("RSS 拉取跳过（规则「%s」）：%s", rule.Name, reason))
			return
		}
	}

	entries, err := fetchRSS(rule.RSSURL)
	if err != nil {
		_ = s.repo.MarkRulePulled(rule.ID, next, "RSS 拉取失败: "+err.Error(), rule.Enabled)
		logx.Warnf(moduleAutoSeed, "RSS 拉取失败 rule_id=%d err=%v", rule.ID, err)
		s.appendRuleLog(rule, nil, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusFailed,
			fmt.Sprintf("RSS 拉取失败（规则「%s」）：%v", rule.Name, err))
		return
	}

	// 本轮统计：写进一条「RSS 拉取完成」汇总日志，便于在自动发种日志里追踪规则运行情况。
	// 新增/推送/跳过都按条目计数；同一条目被规则反复判为跳过只计一次（本轮出现一次计一次）。
	newCount, pushedCount, skippedCount, failedCount := 0, 0, 0, 0

	// spaceStopReason 非空表示本轮因空间跌破下限提前收工，需要写回规则状态供界面展示。
	spaceStopReason := ""
	for _, entry := range entries {
		item := s.buildItemFromEntry(rule, entry)
		reason := rejectReason(rule, item)
		if reason != "" {
			item.Status = repository.AutoSeedItemStatusRejected
			item.RejectReason = reason
			_, _, _ = s.repo.UpsertItem(item)
			skippedCount++
			continue
		}
		created, isNew, err := s.repo.UpsertItem(item)
		if err != nil {
			logx.Warnf(moduleAutoSeed, "写入 RSS 记录失败 rule_id=%d name=%s err=%v", rule.ID, item.Name, err)
			failedCount++
			s.appendRuleLog(rule, item, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusFailed,
				fmt.Sprintf("写入 RSS 记录失败：%s", err.Error()))
			continue
		}
		if created == nil {
			continue
		}
		if isNew {
			newCount++
		}
		if !isNew {
			if !shouldRetryAutoSeedItem(created) {
				skippedCount++
				continue
			}
			previousReason := created.RejectReason
			item.ID = created.ID
			item.CreatedAt = created.CreatedAt
			if err := s.repo.ResetItemForRetry(item); err != nil {
				logx.Warnf(moduleAutoSeed, "重置自动发种记录失败 rule_id=%d item_id=%d name=%s err=%v", rule.ID, created.ID, item.Name, err)
				continue
			}
			created = item
			logx.Infof(moduleAutoSeed, "自动发种记录重新推送 rule_id=%d item_id=%d name=%s previous_reason=%s", rule.ID, created.ID, created.Name, previousReason)
		}
		fetchResult, fetchReason := s.fetchItemDetails(created)
		if fetchReason != "" {
			_ = s.repo.MarkItemRejected(created.ID, fetchReason)
			failedCount++
			s.appendRuleLog(rule, created, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusFailed,
				fmt.Sprintf("抓取详情失败：%s", fetchReason))
			continue
		}
		if reason := rejectReason(rule, created); reason != "" {
			_ = s.repo.MarkItemRejected(created.ID, reason)
			skippedCount++
			continue
		}
		skipChecking := false
		siteSpeedLimit := s.repo.GetSiteSpeedLimit(rule.SourceSite)
		options := downloaderclient.AddTorrentOptions{
			Paused:          rule.AutoPause,
			Tags:            parseJSONStrings(rule.TagsJSON),
			UploadLimitMBps: siteSpeedLimit,
			SkipChecking:    &skipChecking,
		}
		torrentPath := strings.TrimSpace(toString(fetchResult["torrent_path"], ""))
		var addErr error
		if torrentPath != "" {
			rewriteTorrentCommentIfNeeded(torrentPath, toString(fetchResult["detail_url"], ""))
			addErr = downloader.AddTorrentFileWithOptions(torrentPath, "", options)
		} else {
			addErr = downloader.AddTorrentURLWithOptions(created.TorrentURL, "", options)
		}
		if addErr != nil {
			_ = s.repo.MarkItemRejected(created.ID, "推送下载器失败: "+addErr.Error())
			failedCount++
			s.appendRuleLog(rule, created, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusFailed,
				fmt.Sprintf("推送下载器失败：%s", addErr.Error()))
			continue
		}
		hash := firstNonEmpty(toString(fetchResult["hash"], ""), s.findDownloaderHash(downloader, created.Name))
		_ = s.repo.MarkItemPushed(created.ID, firstNonEmpty(created.DownloaderID, item.DownloaderID), hash, "")
		pushedCount++
		s.appendRuleLog(rule, created, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusSuccess,
			fmt.Sprintf("已加入下载器「%s」", downloader.Name))

		// 一轮可能连续添加多条，按 RSS 给出的体积估算扣减，避免一口气吃到阈值以下。
		// 体积未知（0）时无法估算，只能依赖下一轮开始时重新探测。
		if freeBytes >= 0 && spaceThreshold > 0 && created.SizeBytes > 0 {
			freeBytes -= created.SizeBytes
			if freeBytes < spaceThreshold {
				spaceStopReason = fmt.Sprintf("下载器剩余空间将低于最低 %dGB，本轮已停止继续添加", downloader.MinFreeSpaceGB)
				logx.Warnf(moduleAutoSeed, "剩余空间低于下限，停止本轮添加 rule_id=%d downloader_id=%s est_free_bytes=%d threshold_bytes=%d", rule.ID, downloader.ID, freeBytes, spaceThreshold)
				s.appendRuleLog(rule, nil, repository.AutoSeedLogStagePull, repository.AutoSeedLogStatusFailed,
					fmt.Sprintf("RSS 拉取提前收工（规则「%s」）：%s", rule.Name, spaceStopReason))
				break
			}
		}
	}

	// 汇总日志：每轮拉取都留痕（仅当 RSS 有内容时），便于在日志页签确认规则确实在跑。
	// 没有条目时不写，避免规则每 30 分钟刷一条空记录。
	if len(entries) > 0 {
		status := repository.AutoSeedLogStatusInfo
		if failedCount > 0 {
			status = repository.AutoSeedLogStatusFailed
		} else if pushedCount > 0 {
			status = repository.AutoSeedLogStatusSuccess
		}
		s.appendRuleLog(rule, nil, repository.AutoSeedLogStagePull, status,
			fmt.Sprintf("RSS 拉取完成（规则「%s」·%s）：共 %d 条，新增 %d 条，推送 %d 条，跳过 %d 条，失败 %d 条",
				rule.Name, downloader.Name, len(entries), newCount, pushedCount, skippedCount, failedCount))
	}

	_ = s.repo.MarkRulePulled(rule.ID, next, spaceStopReason, rule.Enabled)
}

// SyncProgressAndAutoPublish 同步下载器进度，并对已完成记录执行自动整理和发布。
func (s *Service) SyncProgressAndAutoPublish(downloaderID string) {
	// 只同步还在流程里的记录（pending/pushed/organized）：已发布、已清理、已拒绝的记录
	// 不会再推进，取它们只会白调下载器并回写一堆没变化的进度。
	items, err := s.repo.ListProgressSyncItems(downloaderID)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "查询进度记录失败 err=%v", err)
		return
	}
	if len(items) == 0 {
		// 没有待同步的记录就不碰下载器，避免空转请求。
		return
	}
	root := s.rootConfig()
	byDownloader := map[string][]repository.AutoSeedItem{}
	for _, item := range items {
		if strings.TrimSpace(item.DownloaderID) == "" {
			continue
		}
		byDownloader[item.DownloaderID] = append(byDownloader[item.DownloaderID], item)
	}
	for id, rows := range byDownloader {
		d, err := downloaderclient.FromConfig(root, id)
		if err != nil {
			continue
		}
		snapshots, err := d.FetchTorrents()
		if err != nil {
			logx.Warnf(moduleAutoSeed, "同步下载器进度失败 downloader_id=%s err=%v", id, err)
			continue
		}
		for _, item := range rows {
			if strings.TrimSpace(item.DownloaderHash) == "" {
				item.DownloaderHash = s.findItemInfoHash(item)
				// 内存补全后立即回写 DB，避免后续保种清理因 downloader_hash 为空查不到记录
				if strings.TrimSpace(item.DownloaderHash) != "" {
					_ = s.repo.UpdateItemDownloaderHash(item.ID, item.DownloaderID, item.DownloaderHash)
				}
			}
			if snapshot, ok := matchSnapshot(item, snapshots); ok {
				downloaded := snapshot.Progress >= 99.9
				wasDownloaded := item.Downloaded
				_ = s.repo.UpdateItemProgress(item.ID, snapshot.Progress, downloaded, snapshot.Hash)
				// 进度首次到达 100% 时记一条日志：这是「可以开始整理+发种」的分界点，
				// 只在状态翻转时记，避免每轮同步都刷一条。
				if downloaded && !wasDownloaded {
					s.appendLog(&item, repository.AutoSeedLogStageProgress, repository.AutoSeedLogStatusSuccess,
						fmt.Sprintf("%s资源的进度已达100%%", autoSeedResourceLabel(&item)))
				}
				if reason := restrictedTagRejectReason(&item); reason != "" {
					_ = s.repo.MarkItemRejected(item.ID, reason)
					continue
				}
				if downloaded && (item.Status == repository.AutoSeedItemStatusPushed || item.Status == repository.AutoSeedItemStatusOrganized) {
					// 发布失败后按退避时间等待，避免每 30 秒重试一次（对强制刷截图的源站会无限生成截图）。
					if !autoSeedRetryDue(item, time.Now()) {
						continue
					}
					s.autoOrganizeAndPublish(item)
				}
			}
		}
	}
}

func (s *Service) findItemInfoHash(item repository.AutoSeedItem) string {
	if s == nil || s.repo == nil || strings.TrimSpace(item.TorrentID) == "" {
		return ""
	}
	siteName := firstNonEmpty(item.SiteName, item.SourceSite)
	if siteName == "" {
		return ""
	}
	row, err := s.repo.GetSeedParameter(item.TorrentID, siteName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(toString(row["hash"], ""))
}

// autoOrganizeAndPublish 在种子下载完成后补全整理状态并投递自动发种任务。
// 参数/返回：item 为已完成下载的自动发种记录；发布结果写入记录和发布队列。
// 失败场景：规则不存在、未配置目标站点、缺少源站种子信息或入队失败时记录原因并保留可重试状态。
// 副作用：更新自动发种记录，并向发布队列写入任务和日志。
func (s *Service) autoOrganizeAndPublish(item repository.AutoSeedItem) {
	if item.RuleID <= 0 {
		return
	}
	rule, err := s.repo.GetRule(item.RuleID)
	if err != nil {
		reason := "自动发种未执行：未找到规则"
		s.markPublishRetry(item, reason)
		logx.Warnf(moduleAutoSeed, "%s item_id=%d rule_id=%d err=%v", reason, item.ID, item.RuleID, err)
		return
	}
	nowText := time.Now().Format(repository.PublishQueueTimeLayout)
	if rule.AutoOrganize && item.Status == repository.AutoSeedItemStatusPushed {
		item.Status = repository.AutoSeedItemStatusOrganized
		item.OrganizedAt = &nowText
		if strings.TrimSpace(item.TorrentID) == "" {
			item.TorrentID = inferTorrentID(item)
		}
		if strings.TrimSpace(item.SiteName) == "" {
			item.SiteName = firstNonEmpty(item.SourceSite, rule.SourceSite)
		}
		_ = s.repo.UpdateItemBasics(&item)
	}
	targetSites := parseJSONStrings(rule.TargetSitesJSON)
	if len(targetSites) == 0 {
		reason := "自动发种未执行：规则未配置发布站点"
		s.markPublishRetry(item, reason)
		logx.Warnf(moduleAutoSeed, "%s item_id=%d rule_id=%d", reason, item.ID, rule.ID)
		return
	}
	if strings.TrimSpace(item.TorrentID) == "" || strings.TrimSpace(firstNonEmpty(item.SiteName, item.SourceSite)) == "" {
		reason := "自动发种未执行：缺少源站种子信息"
		s.markPublishRetry(item, reason)
		logx.Warnf(moduleAutoSeed, "%s item_id=%d", reason, item.ID)
		return
	}
	siteName := firstNonEmpty(item.SiteName, item.SourceSite, rule.SourceSite)
	// 发布前补齐 mediainfo / ptgen 并重算标题（每一步都会写「获取成功/失败」日志）。
	// 放在截图之前：标题重建依赖 mediainfo，ptgen 数据也会被简介正文使用。
	// forceMediaRefresh（规则级）开启时无视库里已有数据，强制重取素材。
	forceMediaRefresh := rule.ForceMediaRefresh
	s.prepareItemForPublish(&item, siteName, forceMediaRefresh)
	if err := s.applyAutoSeedScreenshotsBeforePublish(&item, rule.ID, siteName, forceMediaRefresh, true); err != nil {
		reason := "自动发种未执行：截图自动生成失败: " + err.Error()
		s.markPublishRetry(item, reason)
		logx.Warnf(moduleAutoSeed, "自动发种随机截图刷新失败 item_id=%d rule_id=%d site=%s err=%v", item.ID, rule.ID, siteName, err)
		return
	}
	// recordRetry=false：失败由本函数统一按退避策略记录，避免与 PublishItems 内部重复计数。
	if _, err := s.publishItems([]int64{item.ID}, targetSites, false, false); err != nil {
		reason := "自动发种未执行：发布入队失败: " + err.Error()
		s.markPublishRetry(item, reason)
		logx.Warnf(moduleAutoSeed, "自动发种入队失败 item_id=%d rule_id=%d err=%v", item.ID, rule.ID, err)
	}
}

// autoSeedPublishRetryDelay 返回第 attempts 次发布失败后的退避时长。
// 参数/返回：attempts 为累计失败次数（从 1 开始）；返回下次允许重试的等待时间。
// 失败场景：无。副作用：无。
func autoSeedPublishRetryDelay(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return 2 * time.Minute
	case attempts == 2:
		return 5 * time.Minute
	case attempts == 3:
		return 15 * time.Minute
	case attempts == 4:
		return 30 * time.Minute
	case attempts == 5:
		return 60 * time.Minute
	default:
		return 180 * time.Minute
	}
}

// markPublishRetry 记录一次发布失败并设置退避重试时间。
// 参数/返回：item 为当前记录，reason 为展示给用户的原因；无返回值。
// 失败场景：仓储写入失败仅记录日志，不阻断主轮询。
// 副作用：更新 auto_seed_items 的失败计数、下次重试时间与原因，不改动 status。
func (s *Service) markPublishRetry(item repository.AutoSeedItem, reason string) {
	if s == nil || s.repo == nil || item.ID <= 0 {
		return
	}
	attempts := item.PublishAttempts + 1
	delay := autoSeedPublishRetryDelay(attempts)
	nextRetryAt := time.Now().Add(delay)
	if err := s.repo.MarkItemPublishRetry(item.ID, attempts, nextRetryAt, item.PublishResultsJSON, reason); err != nil {
		logx.Warnf(moduleAutoSeed, "记录发布失败重试状态失败 item_id=%d err=%v", item.ID, err)
		return
	}
	logx.Warnf(moduleAutoSeed, "自动发种发布失败 item_id=%d attempts=%d next_retry_at=%s reason=%s", item.ID, attempts, nextRetryAt.Format(repository.PublishQueueTimeLayout), reason)
}

// autoSeedRetryDue 判断记录是否已到允许重试发布时间。
// 参数/返回：item 为待判断记录，now 为当前时间；返回 true 表示可以尝试发布。
// 失败场景：next_retry_at 为空或解析失败时按「可重试」处理，避免记录永久卡住。
// 副作用：无。
func autoSeedRetryDue(item repository.AutoSeedItem, now time.Time) bool {
	if item.NextRetryAt == nil {
		return true
	}
	value, ok := parseAutoSeedStoredTime(*item.NextRetryAt)
	if !ok {
		return true
	}
	return !now.Before(value)
}

// resolveRuleRetentionMinutes 读取规则配置的保种时间（分钟），用于发布时快照到记录上。
// 参数/返回：ruleID 为规则主键；返回保种分钟数，规则不存在或未配置时返回 0。
// 失败场景：规则查询失败仅返回 0，不影响发布。
// 副作用：无。
func (s *Service) resolveRuleRetentionMinutes(ruleID int64) int {
	if ruleID <= 0 || s == nil || s.repo == nil {
		return 0
	}
	rule, err := s.repo.GetRule(ruleID)
	if err != nil || rule == nil {
		return 0
	}
	if rule.SeedRetentionMinutes < 0 {
		return 0
	}
	return rule.SeedRetentionMinutes
}

// shouldRefreshAutoSeedScreenshots 判断自动发种入队前是否需要强制重建正式截图。
// 参数/返回：item 为自动发种记录，siteName 为源站，force 为规则级「强制刷新素材」开关；
// 返回 true 表示需要随机生成正式截图。
// 失败场景：种子参数读取失败时仅记录日志并跳过强制刷新，由后续发布流程继续处理。
// 副作用：会读取 seed_parameters 中的截图与人工确认状态。
//
// 本次流程已刷过截图（item.ScreenshotsRefreshed）时直接返回 false：
// NovaHD/DStudio 源站恒为 true，若发布入队失败后每 30 秒重试一次，会无限生成并上传截图。
func (s *Service) shouldRefreshAutoSeedScreenshots(
	item repository.AutoSeedItem,
	siteName string,
	force bool,
) bool {
	return s.decideAutoSeedScreenshotRefresh(item, siteName, force) != autoSeedScreenshotSkip
}

// autoSeedScreenshotRefreshMode 描述「发布前是否重新截图」以及失败后的处理方式。
//
// 之所以要区分「必须成功」和「可以回退」，是因为两者的失败后果不同：
//   - 库里根本没有截图（或规则显式要求强制刷新）时，重截失败就意味着没有可用截图，
//     只能中止本次发布并退避重试；
//   - 库里已有源站自带截图（如天空的 img.hdsky.me）时，重截只是「升级成自己的图床」，
//     失败仍可沿用原图发布 —— 不能因为一次截图失败就把种子卡住。
type autoSeedScreenshotRefreshMode int

const (
	// autoSeedScreenshotSkip 复用库里已有且可用的截图，不重新生成。
	autoSeedScreenshotSkip autoSeedScreenshotRefreshMode = iota
	// autoSeedScreenshotUpgrade 库里是外部（源站）图床的截图：重新截图替换，失败可回退继续发布。
	autoSeedScreenshotUpgrade
	// autoSeedScreenshotRequired 无可用截图或规则强制刷新：必须重截成功，否则中止发布并重试。
	autoSeedScreenshotRequired
)

// decideAutoSeedScreenshotRefresh 决定发布前如何处理截图。
// 参数/返回：item 为自动发种记录；siteName 为源站名称；force 为规则级「强制刷新素材」开关；
// 返回三态决策（跳过 / 升级替换 / 必须重截）。
// 失败场景：种子参数读取失败时仅记录日志并按跳过处理，由后续发布流程沿用库内数据。
// 副作用：只读 seed_parameters。
//
// 判定顺序（越靠前越强）：
//  1. 本轮已刷过（item.ScreenshotsRefreshed）→ 跳过，避免发布重试时无限上传截图；
//  2. 规则强制刷新、或源站恒刷（NovaHD / DStudio）→ 必须重截；
//  3. 库里没有截图 → 必须重截；
//  4. 截图为源站外部图床、或截图待人工确认 → 升级重截（失败可回退）。
func (s *Service) decideAutoSeedScreenshotRefresh(
	item repository.AutoSeedItem,
	siteName string,
	force bool,
) autoSeedScreenshotRefreshMode {
	if item.ScreenshotsRefreshed {
		return autoSeedScreenshotSkip
	}
	if force || isAutoSeedAlwaysRefreshScreenshotSource(siteName) {
		return autoSeedScreenshotRequired
	}
	if s == nil || s.repo == nil {
		return autoSeedScreenshotSkip
	}
	torrentID := strings.TrimSpace(item.TorrentID)
	if torrentID == "" {
		torrentID = inferTorrentID(item)
	}
	if torrentID == "" || strings.TrimSpace(siteName) == "" {
		return autoSeedScreenshotSkip
	}
	row, err := s.repo.GetSeedParameter(torrentID, siteName)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "读取自动发种截图状态失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
		return autoSeedScreenshotSkip
	}
	return autoSeedScreenshotRefreshModeFromSeedRow(siteName, row, s.rootConfig())
}

// autoSeedScreenshotRefreshModeFromSeedRow 依据种子参数行判定截图刷新方式。
// 参数/返回：siteName 为源站名称；row 为 seed_parameters 行；rootConfig 提供自有图床域名；
// 返回三态决策。
// 失败场景：无（纯函数）。
// 副作用：无。
func autoSeedScreenshotRefreshModeFromSeedRow(siteName string, row map[string]any, rootConfig map[string]any) autoSeedScreenshotRefreshMode {
	if isAutoSeedAlwaysRefreshScreenshotSource(siteName) {
		return autoSeedScreenshotRequired
	}
	screenshots := strings.TrimSpace(toString(row["screenshots"], ""))
	if screenshots == "" {
		return autoSeedScreenshotRequired
	}
	status := processingshared.NormalizeScreenshotReviewStatus(
		toString(row["screenshot_review_status"], processingshared.ScreenshotReviewStatusNone),
	)
	if processingshared.NeedsScreenshotManualReview(status) {
		return autoSeedScreenshotUpgrade
	}
	// 源站自带的截图落在它自己的图床（如 img.hdsky.me），发到目标站常因防盗链裂图，
	// 且明显不是我们截的 —— 这种情况也重新截图，失败则沿用原图。
	if !processingrepair.ScreenshotsFromOwnImageHost(screenshots, rootConfig) {
		return autoSeedScreenshotUpgrade
	}
	return autoSeedScreenshotSkip
}

// applyAutoSeedScreenshotsBeforePublish 按三态决策处理发布前截图，并写「获取成功/失败」日志。
// 参数/返回：item 为自动发种记录（日志与刷新标记都写这条记录）；ruleID 仅用于日志；siteName 为源站；
// force 为规则级「强制刷新素材」开关；blocking 为 true 时「必须重截」失败会返回错误并阻止发布；
// 手动发布传 false —— 附属素材失败不应该让用户点的「发布」直接失败。
// 返回 error 仅在 blocking=true 且必须重截失败时非空。
// 失败场景：必须重截且生成/上传失败（blocking=true 时）；升级重截失败只记日志。
// 副作用：可能生成并上传截图，写回 seed_parameters 并标记 item.ScreenshotsRefreshed。
func (s *Service) applyAutoSeedScreenshotsBeforePublish(
	item *repository.AutoSeedItem,
	ruleID int64,
	siteName string,
	force bool,
	blocking bool,
) error {
	if item == nil {
		return nil
	}
	label := autoSeedResourceLabel(item)
	mode := s.decideAutoSeedScreenshotRefresh(*item, siteName, force)
	switch mode {
	case autoSeedScreenshotSkip:
		if s.autoSeedScreenshotsPresent(*item, siteName) {
			// 已有可用截图、本次不重建时也记一条，避免日志页里「截图」阶段整段缺失。
			s.appendLog(item, repository.AutoSeedLogStageScreenshot, repository.AutoSeedLogStatusSuccess,
				label+" 资源截图获取成功（已入库）")
		}
		return nil
	case autoSeedScreenshotUpgrade:
		if err := s.refreshAutoSeedScreenshots(*item, siteName); err != nil {
			s.appendLog(item, repository.AutoSeedLogStageScreenshot, repository.AutoSeedLogStatusFailed,
				label+" 资源截图获取失败："+err.Error()+"（沿用源站截图继续发布）")
			logx.Warnf(moduleAutoSeed, "自动发种截图升级失败，沿用源站截图 item_id=%d rule_id=%d site=%s err=%v", item.ID, ruleID, siteName, err)
			return nil
		}
		s.appendLog(item, repository.AutoSeedLogStageScreenshot, repository.AutoSeedLogStatusSuccess,
			label+" 资源截图获取成功（已替换源站截图）")
		return nil
	default:
		if err := s.refreshAutoSeedScreenshots(*item, siteName); err != nil {
			hint := ""
			if !blocking {
				hint = "（沿用库内截图继续发布）"
			}
			s.appendLog(item, repository.AutoSeedLogStageScreenshot, repository.AutoSeedLogStatusFailed,
				label+" 资源截图获取失败："+err.Error()+hint)
			if !blocking {
				logx.Warnf(moduleAutoSeed, "自动发种截图失败但非阻断模式，沿用库内截图 item_id=%d rule_id=%d site=%s err=%v", item.ID, ruleID, siteName, err)
				return nil
			}
			return err
		}
		s.appendLog(item, repository.AutoSeedLogStageScreenshot, repository.AutoSeedLogStatusSuccess,
			label+" 资源截图获取成功")
		return nil
	}
}

// autoSeedScreenshotsPresent 判断种子参数里是否已有截图，用于「截图已入库」日志。
// 参数/返回：item 为自动发种记录；siteName 为源站名称；返回 true 表示已有截图。
// 失败场景：仓储未初始化、torrent_id/站点缺失或读取失败时返回 false（不写误导性日志）。
// 副作用：只读 seed_parameters。
func (s *Service) autoSeedScreenshotsPresent(item repository.AutoSeedItem, siteName string) bool {
	if s == nil || s.repo == nil {
		return false
	}
	torrentID := strings.TrimSpace(item.TorrentID)
	if torrentID == "" {
		torrentID = inferTorrentID(item)
	}
	if torrentID == "" || strings.TrimSpace(siteName) == "" {
		return false
	}
	row, err := s.repo.GetSeedParameter(torrentID, siteName)
	if err != nil {
		return false
	}
	return strings.TrimSpace(toString(row["screenshots"], "")) != ""
}

// refreshAutoSeedScreenshots 为自动发种记录重新生成 3 张随机正式截图，并写回种子参数。
// 参数/返回：item 为已下载完成的自动发种记录；siteName 为实际源站名称；失败时返回错误并阻止继续发种。
// 副作用：会读取当前下载器保存路径、调用截图生成流程、写回 seed_parameters.screenshots。
func (s *Service) refreshAutoSeedScreenshots(item repository.AutoSeedItem, siteName string) error {
	if s == nil || s.repo == nil {
		return errors.New("自动发种仓储未初始化")
	}
	if strings.TrimSpace(siteName) == "" {
		return errors.New("源站名称不能为空")
	}
	record, ok, err := s.resolveItemCurrentTorrentRecord(item)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("下载器中未找到已完成任务，无法生成截图")
	}
	if record.Progress > 0 && record.Progress < 99.9 {
		return fmt.Errorf("下载器任务尚未完成，当前进度 %.1f%%", record.Progress)
	}
	savePath := strings.TrimSpace(record.SavePath)
	if savePath == "" {
		return errors.New("下载器任务缺少可用于截图的路径")
	}
	torrentID := strings.TrimSpace(item.TorrentID)
	if torrentID == "" {
		torrentID = inferTorrentID(item)
	}
	if torrentID == "" {
		return errors.New("未找到种子 ID")
	}
	contentName := firstNonEmpty(record.Name, item.Name, item.Subtitle)
	downloaderHash := firstNonEmpty(item.DownloaderHash, record.Hash)
	if downloaderHash == "" {
		return errors.New("下载器任务缺少可用于截图的 hash")
	}
	// 复用已入库的 MediaInfo/BDInfo 文本：字幕探测命中中文时可直接确认，
	// 省掉一次 ffprobe / 盒子代理探测，与「一种多站」抓取时的截图判定口径一致。
	mediainfo := ""
	if row, rowErr := s.repo.GetSeedParameter(torrentID, siteName); rowErr == nil {
		mediainfo = strings.TrimSpace(toString(row["mediainfo"], ""))
	}
	input := processingrepair.ScreenshotGenerateInput{
		Payload: map[string]any{
			"downloader_id":   item.DownloaderID,
			"downloader_hash": downloaderHash,
			"save_path":       savePath,
			"torrent_name":    contentName,
			"name":            contentName,
		},
		SourceInfo: map[string]any{
			"save_path":  savePath,
			"main_title": contentName,
			"mediainfo":  mediainfo,
		},
		ContentName: contentName,
		RootConfig:  s.rootConfig(),
	}
	// 与「一种多站」抓取种子数据时的截图修复保持一致：先探测字幕是否被明确识别为中文。
	//   - 识别到中文 → 智能选点（HDR/SDR + 中文字幕时间点）；
	//   - 未明确识别 → 按随机时间点生成（默认 3 张）并标记待人工确认，
	//     避免智能选点在没有可靠字幕信息时反而截到无字幕画面。
	needReview := false
	if value, decisionErr := processingrepair.ShouldUseScreenshotPreview(input); decisionErr != nil {
		logx.Warnf(moduleAutoSeed, "自动发种截图字幕探测失败，按智能选点处理 item_id=%d err=%v", item.ID, decisionErr)
	} else {
		needReview = value
	}
	reviewStatus := processingshared.ScreenshotReviewStatusNone
	var urls []string
	if needReview {
		reviewStatus = processingshared.ScreenshotReviewStatusPending
		logx.Warnf(moduleAutoSeed, "自动发种截图字幕未被明确识别，改为随机截图并标记待人工确认 item_id=%d torrent_id=%s site=%s", item.ID, torrentID, siteName)
		urls, err = processingrepair.GenerateAndUploadRandomScreenshots(input, processingrepair.ScreenshotCountFromConfig(input.RootConfig))
	} else {
		urls, err = processingrepair.GenerateAndUploadScreenshots(input)
	}
	if err != nil {
		return err
	}
	screenshots := strings.TrimSpace(processingrepair.ToBBCodeImages(urls))
	if screenshots == "" {
		return errors.New("未生成有效截图")
	}
	if err := s.repo.UpdateSeedParameterScreenshotsByTorrentIDAndSiteName(torrentID, siteName, screenshots, reviewStatus); err != nil {
		return err
	}
	// 落库标记：后续发布失败重试时不再重复生成并上传截图。
	if err := s.repo.MarkItemScreenshotsRefreshed(item.ID); err != nil {
		logx.Warnf(moduleAutoSeed, "标记截图已刷新失败 item_id=%d err=%v", item.ID, err)
	}
	logx.Infof(moduleAutoSeed, "自动发种截图刷新成功 item_id=%d torrent_id=%s site=%s count=%d review=%s", item.ID, torrentID, siteName, len(urls), reviewStatus)
	return nil
}

func isNovaHDSource(siteName string) bool {
	normalized := strings.ToLower(strings.TrimSpace(siteName))
	switch normalized {
	case "novahd", "nova hd", "nova-hd", "nova_hd", "novahd.top":
		return true
	default:
		return strings.Contains(normalized, "novahd")
	}
}

func isDStudioSource(siteName string) bool {
	normalized := strings.ToLower(strings.TrimSpace(siteName))
	switch normalized {
	case "ds", "dstudio", "depth studio", "dstudio.me", "屌丝":
		return true
	default:
		return strings.Contains(normalized, "dstudio") || strings.Contains(normalized, "depth studio") || strings.Contains(normalized, "屌丝")
	}
}

func isAutoSeedAlwaysRefreshScreenshotSource(siteName string) bool {
	return isNovaHDSource(siteName) || isDStudioSource(siteName)
}

// ListRules 返回自动发种规则列表。
func (s *Service) ListRules() ([]repository.AutoSeedRule, error) {
	return s.repo.ListRules()
}

// SaveRule 新增或更新自动发种规则。
func (s *Service) SaveRule(rule *repository.AutoSeedRule) error {
	normalizeRule(rule)
	if rule.ID > 0 {
		// 先取旧值，用于判断「允许分集」是否由关改开。
		var previousAllowEpisode bool
		if old, err := s.repo.GetRule(rule.ID); err == nil && old != nil {
			previousAllowEpisode = old.AllowEpisode
		}
		if err := s.repo.UpdateRule(rule); err != nil {
			return err
		}
		// 允许分集由关改开：把该规则下因分集被拦的记录放回待推送，让它们自动补进下载器。
		if rule.AllowEpisode && !previousAllowEpisode {
			if requeued, err := s.repo.RequeueEpisodeRejectedItems(rule.ID); err == nil && requeued > 0 {
				logx.Infof(moduleAutoSeed, "规则已开启允许分集，重新排队被拦条目 rule_id=%d count=%d", rule.ID, requeued)
			}
		}
		// 拉取频率可能变化，唤醒调度器按新频率重算轮询间隔。
		s.wake()
		return nil
	}
	if err := s.repo.CreateRule(rule); err != nil {
		return err
	}
	s.wake()
	return nil
}

// DeleteRule 删除自动发种规则。
func (s *Service) DeleteRule(id int64) error {
	if err := s.repo.DeleteRule(id); err != nil {
		return err
	}
	s.wake()
	return nil
}

// ListItems 查询自动发种列表，并附加最新发布日志摘要。
func (s *Service) ListItems(query repository.AutoSeedListQuery) ([]repository.AutoSeedItem, int64, error) {
	rows, total, err := s.repo.ListItems(query)
	if err != nil {
		return nil, 0, err
	}
	s.enrichItemSeedParameters(rows)
	s.enrichItemSavePaths(rows)
	s.enrichItemPublishResults(rows)
	return rows, total, nil
}

// AddManualURL 将用户输入的种子地址加入自动发种列表，并自动抓取详情页数据和推送下载器。
func (s *Service) AddManualURL(torrentURL, downloaderID, sourceSite string) error {
	torrentURL = strings.TrimSpace(torrentURL)
	if torrentURL == "" {
		return errors.New("种子地址不能为空")
	}
	sourceSite = strings.TrimSpace(sourceSite)
	if sourceSite == "" {
		return errors.New("请选择源站")
	}
	torrentID := firstNonEmpty(inferTorrentIDFromURL(torrentURL), torrentURL)
	item := &repository.AutoSeedItem{
		RuleID:       0,
		SourceSite:   sourceSite,
		GUID:         stableID(torrentURL),
		TorrentURL:   torrentURL,
		DetailURL:    torrentURL,
		Name:         filepath.Base(strings.Split(torrentURL, "?")[0]),
		Status:       repository.AutoSeedItemStatusPending,
		DownloaderID: strings.TrimSpace(downloaderID),
		SiteName:     sourceSite,
		TorrentID:    torrentID,
	}
	if item.Name == "." || item.Name == "/" || strings.TrimSpace(item.Name) == "" {
		item.Name = torrentURL
	}
	if err := s.repo.CreateManualItem(item); err != nil {
		return err
	}
	fetchResult, fetchReason := s.fetchItemDetails(item)
	if fetchReason != "" {
		_ = s.repo.MarkItemRejected(item.ID, fetchReason)
		return nil
	}
	if reason := restrictedTagRejectReason(item); reason != "" {
		_ = s.repo.MarkItemRejected(item.ID, reason)
		return nil
	}
	if strings.TrimSpace(downloaderID) == "" {
		_ = s.repo.MarkItemRejected(item.ID, "未获取到下载器")
		return nil
	}
	d, err := downloaderclient.FromConfig(s.rootConfig(), downloaderID)
	if err != nil {
		_ = s.repo.MarkItemRejected(item.ID, "未获取到下载器: "+err.Error())
		return nil
	}
	if reason := checkDownloaderFreeSpace(d); reason != "" {
		_ = s.repo.MarkItemRejected(item.ID, reason)
		return errors.New(reason)
	}
	addErr := error(nil)
	manualOptions := newAutoSeedAddTorrentOptions(false, []string{"PT Nexus", "自动发种"}, 0)
	torrentPath := toString(fetchResult["torrent_path"], "")
	if torrentPath != "" {
		rewriteTorrentCommentIfNeeded(torrentPath, toString(fetchResult["detail_url"], ""))
		addErr = d.AddTorrentFileWithOptions(torrentPath, "", manualOptions)
	} else {
		addErr = d.AddTorrentURLWithOptions(torrentURL, "", manualOptions)
	}
	if addErr != nil {
		_ = s.repo.MarkItemRejected(item.ID, "推送下载器失败: "+addErr.Error())
		return nil
	}
	downloaderHash := firstNonEmpty(toString(fetchResult["hash"], ""), s.findDownloaderHash(d, item.Name))
	_ = s.repo.MarkItemPushed(item.ID, item.DownloaderID, downloaderHash, "")
	return nil
}

// OrganizeItem 保存人工整理后的基础种子信息。

// PushItems 将未推送的自动发种记录补抓详情并推送到下载器，进入后续自动整理和发布流程。
// 参数/返回：ids 为待推送记录主键集合；返回每条记录的推送结果与总体成功状态。
// 失败场景：仓储未初始化、未选择记录、下载器配置缺失、详情抓取失败或推送下载器失败。
// 副作用：会写回自动发种记录状态、推送时间与下载器 hash，并可能更新详情页抓取结果。
func (s *Service) PushItems(ids []int64) (map[string]any, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("自动发种仓储未初始化")
	}
	if len(ids) == 0 {
		return nil, errors.New("请选择要推送的种子")
	}

	results := make([]map[string]any, 0, len(ids))
	pushedCount := 0
	for _, id := range ids {
		item, err := s.repo.GetItem(id)
		if err != nil {
			results = append(results, map[string]any{"id": id, "success": false, "message": err.Error()})
			continue
		}
		if item == nil {
			results = append(results, map[string]any{"id": id, "success": false, "message": "种子记录为空"})
			continue
		}
		switch item.Status {
		case repository.AutoSeedItemStatusPushed, repository.AutoSeedItemStatusOrganized, repository.AutoSeedItemStatusPublished:
			results = append(results, map[string]any{"id": id, "success": false, "message": "已推送或已进入后续流程"})
			continue
		}
		// 注意：retained（保种到期已清理）不在拒绝列表内——这是用户手动重新保种/重新发种的唯一入口。

		downloaderID, options, err := s.resolveAutoSeedPushSettings(item)
		if err != nil {
			_ = s.repo.MarkItemRejected(item.ID, "推送下载器失败: "+err.Error())
			results = append(results, map[string]any{"id": id, "success": false, "message": err.Error()})
			continue
		}
		item.DownloaderID = downloaderID

		fetchResult, fetchReason := s.fetchItemDetails(item)
		if fetchReason != "" {
			_ = s.repo.MarkItemRejected(item.ID, fetchReason)
			results = append(results, map[string]any{"id": id, "success": false, "message": fetchReason})
			continue
		}
		if reason := restrictedTagRejectReason(item); reason != "" {
			_ = s.repo.MarkItemRejected(item.ID, reason)
			results = append(results, map[string]any{"id": id, "success": false, "message": reason})
			continue
		}

		downloader, err := downloaderclient.FromConfig(s.rootConfig(), downloaderID)
		if err != nil {
			reason := "推送下载器失败: " + err.Error()
			_ = s.repo.MarkItemRejected(item.ID, reason)
			results = append(results, map[string]any{"id": id, "success": false, "message": reason})
			continue
		}
		if err := s.pushFetchedItemToDownloader(item, fetchResult, downloader, options); err != nil {
			reason := "推送下载器失败: " + err.Error()
			_ = s.repo.MarkItemRejected(item.ID, reason)
			results = append(results, map[string]any{"id": id, "success": false, "message": reason})
			continue
		}

		pushedCount++
		results = append(results, map[string]any{
			"id":      id,
			"success": true,
			"message": "已推送到下载器",
		})
	}

	if pushedCount == 0 {
		return map[string]any{"success": false, "results": results}, errors.New("没有可推送的种子")
	}
	return map[string]any{
		"success":      true,
		"pushed_count": pushedCount,
		"results":      results,
	}, nil
}

// resolveAutoSeedPushSettings 为自动发种推送按钮准备下载器与附加参数。
// 参数/返回：item 为待推送记录；返回下载器 ID 与 AddTorrentOptions。
// 失败场景：记录未配置下载器且无法从规则回填时返回错误。
// 副作用：必要时读取对应自动发种规则，但不会写库。
func (s *Service) resolveAutoSeedPushSettings(item *repository.AutoSeedItem) (string, downloaderclient.AddTorrentOptions, error) {
	options := newAutoSeedAddTorrentOptions(false, []string{"PT Nexus", "自动发种"}, 0)
	if item == nil {
		return "", options, errors.New("种子记录为空")
	}

	downloaderID := strings.TrimSpace(item.DownloaderID)
	paused := false
	tags := []string{"PT Nexus", "自动发种"}

	if item.RuleID > 0 && s != nil && s.repo != nil {
		if rule, err := s.repo.GetRule(item.RuleID); err == nil && rule != nil {
			if downloaderID == "" {
				downloaderID = strings.TrimSpace(rule.DownloaderID)
			}
			paused = rule.AutoPause
			if ruleTags := parseJSONStrings(rule.TagsJSON); len(ruleTags) > 0 {
				tags = ruleTags
			}
		} else if err != nil {
			logx.Warnf(moduleAutoSeed, "读取自动发种规则失败 item_id=%d rule_id=%d err=%v", item.ID, item.RuleID, err)
		}
	}

	if strings.TrimSpace(downloaderID) == "" {
		return "", options, errors.New("未获取到下载器")
	}
	uploadLimit := 0
	if s != nil && s.repo != nil {
		uploadLimit = s.repo.GetSiteSpeedLimit(firstNonEmpty(item.SiteName, item.SourceSite))
	}
	return downloaderID, newAutoSeedAddTorrentOptions(paused, tags, uploadLimit), nil
}

// checkDownloaderFreeSpace 校验下载器剩余空间是否满足该下载器配置的最低要求。
// 参数/返回：d 为目标下载器；返回空字符串表示可以继续添加，否则返回可直接展示的原因。
// 失败场景：空间查询失败或下载器未返回有效数值时返回空字符串（探测失败不阻断发种）。
// 副作用：会向下载器发起一次只读的空间查询。
func checkDownloaderFreeSpace(d downloaderclient.Downloader) string {
	threshold := d.MinFreeSpaceBytes()
	if threshold <= 0 {
		return ""
	}
	freeBytes, err := d.FetchFreeSpaceBytes()
	if err != nil || freeBytes <= 0 {
		logx.Warnf(moduleAutoSeed, "查询下载器剩余空间失败，跳过空间校验 downloader_id=%s name=%s err=%v", d.ID, d.Name, err)
		return ""
	}
	if freeBytes < threshold {
		return fmt.Sprintf("下载器剩余空间不足（%.1fGB < 最低 %dGB），已跳过添加", float64(freeBytes)/float64(bytesPerGB), d.MinFreeSpaceGB)
	}
	return ""
}

// pushFetchedItemToDownloader 将已经抓取到详情页信息的自动发种记录推送到下载器。
// 参数/返回：item 为待推送记录，fetchResult 为详情抓取结果，downloader 为目标下载器。
// 失败场景：种子路径/URL 无法添加、下载器调用失败、写回推送状态失败。
// 副作用：会向下载器添加任务，并将记录标记为已推送。
func (s *Service) pushFetchedItemToDownloader(item *repository.AutoSeedItem, fetchResult map[string]any, downloader downloaderclient.Downloader, options downloaderclient.AddTorrentOptions) error {
	if s == nil || s.repo == nil || item == nil {
		return errors.New("自动发种仓储未初始化")
	}
	// 手动推送同样遵守该下载器的最低剩余空间设置，避免绕开自动拉取的限流把盘写满。
	if reason := checkDownloaderFreeSpace(downloader); reason != "" {
		return errors.New(reason)
	}
	torrentPath := strings.TrimSpace(toString(fetchResult["torrent_path"], ""))
	var addErr error
	if torrentPath != "" {
		rewriteTorrentCommentIfNeeded(torrentPath, toString(fetchResult["detail_url"], ""))
		addErr = downloader.AddTorrentFileWithOptions(torrentPath, "", options)
	} else {
		addErr = downloader.AddTorrentURLWithOptions(item.TorrentURL, "", options)
	}
	if addErr != nil {
		return addErr
	}
	downloaderHash := firstNonEmpty(toString(fetchResult["hash"], ""), s.findDownloaderHash(downloader, item.Name))
	return s.repo.MarkItemPushed(item.ID, item.DownloaderID, downloaderHash, "")
}

// newAutoSeedAddTorrentOptions 构造自动发种推送到下载器时使用的附加参数。
// 参数/返回：paused 控制是否暂停加入，tags 为下载器标签，uploadLimitMBps 为上传限速(MB/s,0=不限)；返回可直接用于 AddTorrent 调用的参数。
// 失败场景：无。
// 副作用：无。
func newAutoSeedAddTorrentOptions(paused bool, tags []string, uploadLimitMBps int) downloaderclient.AddTorrentOptions {
	skipChecking := false
	return downloaderclient.AddTorrentOptions{
		Paused:          paused,
		Tags:            compactStrings(tags),
		UploadLimitMBps: uploadLimitMBps,
		SkipChecking:    &skipChecking,
	}
}
func (s *Service) OrganizeItem(id int64, patch map[string]any) error {
	item, err := s.repo.GetItem(id)
	if err != nil {
		return err
	}
	item.Name = toString(patch["name"], item.Name)
	item.ResourceType = toString(patch["resource_type"], item.ResourceType)
	item.Medium = toString(patch["medium"], item.Medium)
	item.TorrentID = toString(patch["torrent_id"], item.TorrentID)
	item.SiteName = toString(patch["site_name"], item.SiteName)
	if tags, ok := patch["tags"].([]any); ok {
		item.TagsJSON = encodeStrings(anySliceToStrings(tags))
	}
	if strings.TrimSpace(item.TorrentID) != "" {
		row, err := s.repo.GetSeedParameter(item.TorrentID, firstNonEmpty(item.SiteName, item.SourceSite))
		if err != nil {
			logx.Warnf(moduleAutoSeed, "同步整理后的种子参数失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, item.TorrentID, firstNonEmpty(item.SiteName, item.SourceSite), err)
		} else {
			applySeedParameterRow(item, row)
		}
	}
	nowText := time.Now().Format(repository.PublishQueueTimeLayout)
	item.OrganizedAt = &nowText
	item.Status = repository.AutoSeedItemStatusOrganized
	return s.repo.UpdateItemBasics(item)
}

// PublishItems 将自动发种记录投递到已有发布队列（手动触发，失败时立即记录重试状态）。
// 手动发布同样执行一遍素材准备（MediaInfo / PTGen / 截图），否则会把源站自带截图原样带到目标站。
func (s *Service) PublishItems(ids []int64, targetSites []string) (map[string]any, error) {
	return s.publishItems(ids, targetSites, true, true)
}

// publishItems 将自动发种记录投递到已有发布队列。
// 参数/返回：recordRetry 为 true 时由本函数记录失败退避状态；自动流程传 false，改由调用方统一记录，避免重复计数；
// prepare 为 true 时先补齐素材（MediaInfo / PTGen / 截图），手动发布走这条路径，避免直接沿用源站自带截图。
// 失败场景：队列未初始化、未选种子/站点、缺少 torrent_id 或源站、所有目标站入队失败。
// 副作用：向发布队列写入任务，并更新自动发种记录状态。
func (s *Service) publishItems(ids []int64, targetSites []string, recordRetry bool, prepare bool) (map[string]any, error) {
	if s == nil || s.enqueueFn == nil {
		return nil, errors.New("发布队列未初始化")
	}
	targetSites = compactStrings(targetSites)
	if len(ids) == 0 {
		return nil, errors.New("请选择要发布的种子")
	}
	if len(targetSites) == 0 {
		return nil, errors.New("请选择发布站点")
	}
	results := make([]map[string]any, 0, len(ids)*len(targetSites))
	queuedItems := 0
	// 同一批里多条记录可能属于不同规则，按 rule_id 缓存一次，避免重复查库。
	ruleCache := map[int64]*repository.AutoSeedRule{}
	for _, id := range ids {
		item, err := s.repo.GetItem(id)
		if err != nil {
			results = append(results, map[string]any{"id": id, "success": false, "message": err.Error()})
			continue
		}
		var rule *repository.AutoSeedRule
		if item.RuleID > 0 {
			if cached, ok := ruleCache[item.RuleID]; ok {
				rule = cached
			} else if loaded, err := s.repo.GetRule(item.RuleID); err == nil {
				rule = loaded
			}
			ruleCache[item.RuleID] = rule
		}
		torrentID := strings.TrimSpace(item.TorrentID)
		if torrentID == "" {
			torrentID = inferTorrentID(*item)
		}
		siteName := strings.TrimSpace(firstNonEmpty(item.SiteName, item.SourceSite))
		if torrentID == "" || siteName == "" {
			results = append(results, map[string]any{"id": id, "success": false, "message": "缺少 torrent_id 或源站"})
			continue
		}
		// 手动发布：与自动流程一致地补齐素材。
		// 不做的话，库里存的源站自带截图（如天空 img.hdsky.me）会被原样带到目标站。
		// 这里所有失败都不阻断手动发布 —— 用户是主动点「发布」的，不能因为附属素材失败就把操作卡住。
		if prepare {
			forceMediaRefresh := rule != nil && rule.ForceMediaRefresh
			s.prepareItemForPublish(item, siteName, forceMediaRefresh)
			_ = s.applyAutoSeedScreenshotsBeforePublish(item, item.RuleID, siteName, forceMediaRefresh, false)
		}
		currentSavePath := s.resolveItemSavePath(item)
		downloadURL := s.resolveItemDownloadURL(item)
		itemResults := make([]map[string]any, 0, len(targetSites))
		queuedTargets := 0
		failedTargets := make([]string, 0, len(targetSites))
		for _, target := range targetSites {
			seed := map[string]any{
				"torrent_id":    torrentID,
				"site_name":     siteName,
				"nickname":      item.SourceSite,
				"downloader_id": item.DownloaderID,
			}
			if downloadURL != "" {
				seed["torrent_url"] = downloadURL
			}
			if currentSavePath != "" {
				seed["save_path"] = currentSavePath
			}
			payload := newAutoSeedPublishPayload(id, target, seed, rule)
			if prepare {
				// 手动发布的语义是「把这条资源发到这个站」：目标站已存在同 hash 时应更新描述/截图，
				// 而不是只回一句「已存在」。自动流程不设这个标记，保持「已存在就跳过」。
				payload["auto_update_existing_torrent"] = true
			}
			result, code := s.enqueueFn(payload)
			entry := map[string]any{"id": id, "target_site": target, "status": code, "result": result}
			results = append(results, entry)
			itemResults = append(itemResults, entry)
			if code < 400 && boolFromAny(result["success"]) {
				queuedTargets++
				if planned := toString(result["scheduled_at"], ""); planned != "" {
					s.appendLog(item, repository.AutoSeedLogStagePublish, repository.AutoSeedLogStatusSuccess,
						fmt.Sprintf("已加入下载器发布队列，计划 %s 向 %s 站点发种", planned, target))
				} else {
					s.appendLog(item, repository.AutoSeedLogStagePublish, repository.AutoSeedLogStatusSuccess,
						fmt.Sprintf("开始向 %s 站点发种成功（已加入下载器发布队列）", target))
				}
			} else {
				failure := toString(result["message"], fmt.Sprintf("入队失败（HTTP %d）", code))
				failedTargets = append(failedTargets, target+"："+failure)
				s.appendLog(item, repository.AutoSeedLogStagePublish, repository.AutoSeedLogStatusFailed,
					fmt.Sprintf("开始向 %s 站点发种失败：%s", target, failure))
			}
		}
		encoded, _ := json.Marshal(mergeAutoSeedPublishResults(item.PublishResultsJSON, itemResults))
		if queuedTargets > 0 {
			queuedItems++
			// 全部目标站都已入队：记一条收尾日志。此时只是排进了下载器发布队列，
			// 真正发种由队列按发种间隔执行，所以文案不能说「已发布完毕」。
			if queuedTargets == len(targetSites) {
				pacingText := autoSeedPacingLabel(rule)
				if pacingText == "" {
					pacingText = "沿用下载器发种间隔"
				}
				s.appendLog(item, repository.AutoSeedLogStagePublish, repository.AutoSeedLogStatusSuccess,
					fmt.Sprintf("%s 所有站点已加入下载器发布队列（%s），等待队列按发布节奏依次发种（%s）", autoSeedResourceLabel(item), strings.Join(targetSites, "、"), pacingText))
			}
			// 发布成功后确保下载器 hash 已回写 DB，否则保种清理查不到记录
			s.ensureItemDownloaderInfo(item)
			// 标记源站 seed_parameters 为已整理，让种子列表"源站数据状态"显示为绿色
			if rows, err := s.repo.MarkSeedParameterReviewed(torrentID, siteName); err != nil {
				logx.Warnf(moduleAutoSeed, "标记种子已整理失败 item_id=%d torrent_id=%s site=%s err=%v", id, torrentID, siteName, err)
			} else if rows > 0 {
				logx.Infof(moduleAutoSeed, "已标记种子为已整理 item_id=%d torrent_id=%s site=%s", id, torrentID, siteName)
			}
			// 快照规则保种时间：规则之后被删除也能按该值执行保种清理。
			_ = s.repo.MarkItemPublished(id, string(encoded), s.resolveRuleRetentionMinutes(item.RuleID))
			continue
		}
		reason := "自动发种未入队"
		if len(failedTargets) > 0 {
			reason += "：" + strings.Join(failedTargets, "；")
		}
		if recordRetry {
			s.markPublishRetry(*item, reason)
		} else {
			_ = s.repo.UpdateItemPublishFeedback(id, string(encoded), reason)
		}
	}
	if queuedItems == 0 {
		return map[string]any{"success": false, "results": results}, errors.New("所有目标站点均未加入下载器发布队列")
	}
	return map[string]any{"success": true, "results": results}, nil
}

// newAutoSeedPublishPayload 构造自动发种投递到发布队列的 payload。
// 参数/返回：itemID 为自动发种记录 ID；target 为目标站；seed 为种子定位信息；rule 可为空。
// 返回带 queue_pacing=strict 的 payload；规则显式配置了发布节奏时附带间隔与并发覆盖。
// 失败场景：无。
// 副作用：无（纯函数，便于单测）。
func newAutoSeedPublishPayload(itemID int64, target string, seed map[string]any, rule *repository.AutoSeedRule) map[string]any {
	payload := map[string]any{
		"target_site_name": target,
		"publish_scene":    "auto_seed",
		"publish_trigger":  fmt.Sprintf("auto:%d", itemID),
		"seeds":            []any{seed},
		// 自动发种只负责入队：由队列按下载器的「发种间隔」排到该下载器队列时间轴末尾，
		// 不再由这里算 scheduled_at（那样会绕开队尾、整理完就立刻发出去）。
		"queue_pacing": "strict",
	}
	// 规则上显式配置了「发布节奏」时覆盖下载器节奏：间隔控制每波时间，并发控制每波个数；
	// 填 0 的项不带键，表示沿用下载器设置。
	minutes, concurrency := autoSeedRulePacing(rule)
	if minutes > 0 {
		payload["publish_interval_minutes"] = minutes
	}
	if concurrency > 0 {
		payload["publish_concurrency"] = concurrency
	}
	return payload
}

// autoSeedRulePacing 取规则实际可用的发布节奏（分钟间隔 + 每波并发）。
// 参数/返回：rule 可为空；返回归一化后的值，0 表示「沿用下载器」。
// 说明：历史版本保存规则时把节奏硬编码成 0/1，这组值并非用户配置；
// 间隔为 0 且并发为 1 时按「未配置」处理，避免这条僵尸默认值覆盖下载器的并发设置。
// 失败场景：无。副作用：无。
func autoSeedRulePacing(rule *repository.AutoSeedRule) (int, int) {
	if rule == nil {
		return 0, 0
	}
	minutes := rule.PublishIntervalMinutes
	concurrency := rule.PublishConcurrency
	if minutes < 0 {
		minutes = 0
	}
	if concurrency < 0 {
		concurrency = 0
	}
	if minutes == 0 && concurrency == 1 {
		concurrency = 0
	}
	return minutes, concurrency
}

// DeleteItems 删除记录，并尝试同步删除下载器中的任务和文件。
func (s *Service) DeleteItems(ids []int64, deleteFiles bool) (int64, error) {
	root := s.rootConfig()
	for _, id := range ids {
		item, err := s.repo.GetItem(id)
		if err != nil || strings.TrimSpace(item.DownloaderID) == "" || strings.TrimSpace(item.DownloaderHash) == "" {
			continue
		}
		d, err := downloaderclient.FromConfig(root, item.DownloaderID)
		if err != nil {
			continue
		}
		if err := d.DeleteTorrents([]string{item.DownloaderHash}, deleteFiles); err != nil {
			logx.Warnf(moduleAutoSeed, "删除下载器任务失败 item_id=%d err=%v", id, err)
		}
	}
	return s.repo.DeleteItems(ids)
}

// cleanupExpiredRetainedSeeds 清理超过规则保种时间的已发布种子，并同步删除下载器任务和文件。
// 参数/返回：无入参；失败仅记录日志，避免阻断自动发种主轮询。
// 失败场景：数据库查询失败、下载器连接失败或删除接口失败时记录告警并继续处理其他记录。
// 副作用：会请求下载器删除种子和文件，并把对应 auto_seed_items 记录标记为 retained（保留记录用于 RSS 去重）；
// 同时按「保种清理」阶段写日志（跳过原因受冷却期去重），便于在日志页追溯删种与未删原因。
func (s *Service) cleanupExpiredRetainedSeeds() {
	if s == nil || s.repo == nil {
		return
	}
	candidates, err := s.repo.ListRetentionCandidates(500)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "查询保种到期记录失败 err=%v", err)
		return
	}
	if len(candidates) == 0 {
		return
	}

	items := make([]repository.AutoSeedItem, 0, len(candidates))
	for _, candidate := range candidates {
		items = append(items, candidate.AutoSeedItem)
	}
	latestByTorrent := map[string]time.Time{}
	// 保种计时只认本条记录自己的发布历史：取同一 torrent_id 最后一次「发布成功」的完成时刻。
	// - 不用 publish_logs.updated_at：加种补偿、补标签都会刷新它，会把计时往后推；
	// - 不用 seed_parameters.last_publish_at：发布成功时按种子名整表回写，
	//   同剧不同集共用一个种子名时，任一集发布都会把其它集的计时一起重置（历史 bug）。
	logs, err := s.repo.FindPublishLogsForItems(items)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "查询保种发布时间失败 err=%v", err)
	} else {
		for _, entry := range logs {
			torrentID := strings.TrimSpace(entry.TorrentID)
			if torrentID == "" || !repository.IsPublishedPublishLogStatus(entry.Status) {
				continue
			}
			// 优先用 finished_at（真正出结果的时刻）；老记录没有该列时退回 updated_at / created_at。
			stamp := firstNonEmpty(entry.UpdatedAt, entry.CreatedAt)
			if entry.FinishedAt != nil && strings.TrimSpace(*entry.FinishedAt) != "" {
				stamp = strings.TrimSpace(*entry.FinishedAt)
			}
			if value, ok := parseAutoSeedStoredTime(stamp); ok {
				if current, exists := latestByTorrent[torrentID]; !exists || value.After(current) {
					latestByTorrent[torrentID] = value
				}
			}
		}
	}
	// 一轮 tick 里可能有多条记录同时到期，快照按下载器缓存一次，别一条一条重拉。
	snapshots := newRetentionSnapshotCache()

	now := time.Now()
	retired := 0
	skipped := 0
	for idx := range candidates {
		candidate := candidates[idx]
		item := &candidates[idx].AutoSeedItem
		label := autoSeedResourceLabel(item)
		retention := candidate.SeedRetentionMinutes
		if retention <= 0 {
			// 快照与规则都没给出保种时间（规则被删且快照为空）：这条永远不会到期，需要让人看见。
			skipped++
			s.logRetentionEvent(item, "no_retention", repository.AutoSeedLogStatusInfo,
				fmt.Sprintf("保种清理跳过：%s 未配置保种时间，不会自动删种", label))
			continue
		}
		lastPublishedAt, ok := latestAutoSeedPublishTime(*item, latestByTorrent)
		if !ok {
			// 找不到发布时间时回退到 updated_at，避免永久跳过导致种子永不清理
			if value, parsed := parseAutoSeedStoredTime(candidate.UpdatedAt); parsed {
				lastPublishedAt = value
				ok = true
			}
		}
		if !ok {
			skipped++
			s.logRetentionEvent(item, "no_publish_time", repository.AutoSeedLogStatusFailed,
				fmt.Sprintf("保种清理跳过：%s 找不到发布时间且 updated_at 无法解析，算不出是否到期，需人工确认（rule_id=%d）", label, candidate.RuleID))
			continue
		}
		if elapsed := now.Sub(lastPublishedAt); elapsed < time.Duration(retention)*time.Minute {
			skipped++
			remaining := time.Duration(retention)*time.Minute - elapsed
			s.logRetentionEvent(item, "not_due", repository.AutoSeedLogStatusInfo,
				fmt.Sprintf("保种未到期：%s 保种 %d 分钟，已保 %s，还剩 %s，暂不删种", label, retention, formatRetentionSpan(elapsed), formatRetentionSpan(remaining)))
			continue
		}
		// 保种清理：先删下载器任务和文件，成功后再把记录标记为 retained（不删记录）；
		// 保留记录是为了让 RSS 的 rule_id + guid 去重继续生效，否则站点 RSS 窗口内还能拉到同一条目时会被重新下载。
		// 下载器删除失败时不改状态，下一轮重试，避免"记录标记了但文件还在"。
		marked, note, copies, err := s.retireExpiredSeed(candidate.AutoSeedItem, snapshots)
		if err != nil {
			var blocked *seriesPackBlockedError
			if errors.As(err, &blocked) {
				// 被合集覆盖：不是删除失败，不重试；按「跳过」记录，冷却期去重避免每轮刷日志。
				skipped++
				s.logRetentionEvent(item, "series_pack_exists", repository.AutoSeedLogStatusInfo,
					fmt.Sprintf("保种到期但被合集资源拦下未删种：%s 保种 %d 分钟，原因：%s", label, retention, blocked.reason))
				continue
			}
			logx.Warnf(moduleAutoSeed, "保种到期清理失败(下载器未删除,下轮重试) item_id=%d rule_id=%d retention_minutes=%d err=%v", candidate.ID, candidate.RuleID, retention, err)
			s.logRetentionEvent(item, "delete_failed", repository.AutoSeedLogStatusFailed,
				fmt.Sprintf("保种到期清理失败（下载器没删掉，下轮重试）：%s 保种 %d 分钟，最后发布 %s，原因：%v",
					label, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout), err))
			continue
		}
		if marked > 0 {
			retired += int(marked)
			logx.Infof(moduleAutoSeed, "保种到期已删除种子和文件并保留记录 item_id=%d rule_id=%d retention_minutes=%d last_publish_at=%s", candidate.ID, candidate.RuleID, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout))
			s.logRetentionEvent(item, "retired", repository.AutoSeedLogStatusSuccess,
				retentionRetiredMessage(label, note, retention, lastPublishedAt, copies))
		}
	}
	if retired > 0 || skipped > 0 {
		logx.Infof(moduleAutoSeed, "保种到期清理完成 retired=%d skipped=%d", retired, skipped)
	}
}

// retentionSnapshotCache 缓存一轮保种清理内的下载器种子快照。
// 一轮 tick 可能有几十条记录同时到期，逐条 FetchTorrents 会把整个下载器列表重复拉 N 遍。
// 作用域：只在单次 cleanupExpiredRetainedSeeds 调用内使用，不跨 tick 复用。
type retentionSnapshotCache struct {
	lists map[string][]downloaderclient.TorrentSnapshot
	fails map[string]error
}

// newRetentionSnapshotCache 创建单轮保种清理用的快照缓存。
func newRetentionSnapshotCache() *retentionSnapshotCache {
	return &retentionSnapshotCache{
		lists: map[string][]downloaderclient.TorrentSnapshot{},
		fails: map[string]error{},
	}
}

// list 返回指定下载器的种子快照，同一轮内只拉取一次；失败结果同样缓存，避免反复重试拖慢清理。
func (c *retentionSnapshotCache) list(d downloaderclient.Downloader, downloaderID string) ([]downloaderclient.TorrentSnapshot, error) {
	if c == nil {
		return nil, errors.New("快照缓存未初始化")
	}
	key := strings.TrimSpace(downloaderID)
	if snapshots, ok := c.lists[key]; ok {
		return snapshots, nil
	}
	if err, ok := c.fails[key]; ok {
		return nil, err
	}
	snapshots, err := d.FetchTorrents()
	if err != nil {
		c.fails[key] = err
		return nil, err
	}
	c.lists[key] = snapshots
	return snapshots, nil
}

// sameContentHashes 从下载器快照里挑出与目标 hash「同名同大小」的其它任务 hash。
// 为什么要它：转种/辅种会在下载器里留下一份同名同大小、infohash 不同的任务，它们没有
// auto_seed_items 记录，保种清理扫不到；只删自己的 hash 会留下「数据已删、任务还在」的空壳。
// 失败场景：快照读取失败返回 nil，调用方退回只删自身 hash，不阻断清理。
func (c *retentionSnapshotCache) sameContentHashes(d downloaderclient.Downloader, downloaderID, hash string) []string {
	if strings.TrimSpace(hash) == "" {
		return nil
	}
	snapshots, err := c.list(d, downloaderID)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "保种清理读取下载器快照失败，只删自身任务 downloader_id=%s hash=%s err=%v", downloaderID, hash, err)
		return nil
	}
	return matchSameContentSnapshots(snapshots, hash)
}

// matchSameContentSnapshots 从快照里挑出与目标 hash「同名同大小」的其它任务 hash。
// 「同名 + 同大小」口径与种子列表页删除前的副本核对（contentFingerprint）保持一致。
// 失败场景：目标 hash 不在快照里、名字为空或体积异常时返回 nil。
func matchSameContentSnapshots(snapshots []downloaderclient.TorrentSnapshot, hash string) []string {
	target := strings.ToLower(strings.TrimSpace(hash))
	if target == "" {
		return nil
	}
	name := ""
	size := int64(0)
	for _, snapshot := range snapshots {
		if strings.ToLower(strings.TrimSpace(snapshot.Hash)) == target {
			name = strings.TrimSpace(snapshot.Name)
			size = snapshot.Size
			break
		}
	}
	// 自身任务已不在快照里（可能刚被删掉）或体积异常：不做副本匹配，交给 DeleteTorrents 处理。
	if name == "" || size <= 0 {
		return nil
	}
	matched := make([]string, 0, 2)
	for _, snapshot := range snapshots {
		candidateHash := strings.TrimSpace(snapshot.Hash)
		if candidateHash == "" || strings.ToLower(candidateHash) == target {
			continue
		}
		if strings.TrimSpace(snapshot.Name) != name || snapshot.Size != size {
			continue
		}
		matched = append(matched, candidateHash)
	}
	return matched
}

// retireExpiredSeed 处理保种到期的种子：先删下载器任务和文件，成功后再把记录标记为已清理（retained）。
// 记录不删除，使其继续参与 UpsertItem 的 rule_id + guid 去重；用户需要重新发种时可在列表里手动重新推送。
// 下载器删除失败时返回 error 且不改状态，由调用方决定下一轮重试。
// hash 为空时先尝试从下载器按 name 匹配补全，补全失败则直接标记（下载器里可能已无此任务）。
// 第二个返回值说明清理方式：deleted（确实从下载器删了任务和文件）、no_downloader（记录没有下载器信息，只标记）、
// hash_unresolved（hash 缺失且按名称也补不全，只标记，文件可能还留在下载器里）；第三个返回值 copies 是
// 一并删掉的同内容副本数（转种/辅种产生的另一 infohash）。调用方据此写日志，避免文案把「只标记」说成「已删除」。
func (s *Service) retireExpiredSeed(item repository.AutoSeedItem, snapshots *retentionSnapshotCache) (int64, string, int, error) {
	if s == nil || s.repo == nil {
		return 0, "", 0, errors.New("service is nil")
	}
	downloaderID := strings.TrimSpace(item.DownloaderID)
	downloaderHash := strings.TrimSpace(item.DownloaderHash)
	if downloaderID == "" {
		// 无下载器信息，直接标记为已清理
		marked, err := s.repo.MarkItemRetained(item.ID)
		return marked, "no_downloader", 0, err
	}
	// hash 为空时先尝试从下载器按 name 匹配补全
	if downloaderHash == "" {
		root := s.rootConfig()
		if d, err := downloaderclient.FromConfig(root, downloaderID); err == nil {
			downloaderHash = s.findDownloaderHash(d, firstNonEmpty(item.Name, item.Subtitle))
		}
		if downloaderHash != "" {
			_ = s.repo.UpdateItemDownloaderHash(item.ID, downloaderID, downloaderHash)
		} else {
			// 仍无法获取 hash，直接标记（下载器里可能已无此任务）
			logx.Warnf(moduleAutoSeed, "保种清理 hash 为空且无法补全，直接标记为已清理 item_id=%d downloader_id=%s", item.ID, downloaderID)
			marked, err := s.repo.MarkItemRetained(item.ID)
			return marked, "hash_unresolved", 0, err
		}
	}
	root := s.rootConfig()
	d, err := downloaderclient.FromConfig(root, downloaderID)
	if err != nil {
		return 0, "", 0, fmt.Errorf("下载器配置读取失败: %w", err)
	}
	// 同内容副本（转种/辅种的另一 infohash）一起删：文件是同一份，只删自己的 hash 会留空壳任务。
	copies := snapshots.sameContentHashes(d, downloaderID, downloaderHash)
	targets := append([]string{downloaderHash}, copies...)
	// 删种前的合集保护：分集种子的文件可能已完整包含在某个合集里，
	// 保种到期直接删会把这份资源从下载器里抹掉，因此拦下并写「保种跳过」日志。
	if s.seriesPackGuardFn != nil {
		if blocked, reason := s.seriesPackGuardFn(targets); blocked {
			return 0, "", 0, &seriesPackBlockedError{reason: reason}
		}
	}
	if err := d.DeleteTorrents(targets, true); err != nil {
		return 0, "", 0, fmt.Errorf("删除下载器任务失败: %w", err)
	}
	marked, err := s.repo.MarkItemRetained(item.ID)
	if len(copies) > 0 {
		logx.Infof(moduleAutoSeed, "保种清理同时删除同内容副本 item_id=%d hash=%s copies=%d", item.ID, downloaderHash, len(copies))
	}
	return marked, "deleted", len(copies), err
}

// 保种清理日志的去重间隔（同一记录、同一原因）。
const (
	// retentionSkipLogCooldown 用于「保种未到期 / 未配置保种时间」这类提示：清理每轮 tick 都会扫一遍候选，
	// 逐条写库会把 2 万条的日志表刷满，把发种记录挤掉，所以 6 小时内只记一次。
	retentionSkipLogCooldown = 6 * time.Hour
	// retentionFailedLogCooldown 用于「删除失败 / 算不出到期时间」：需要持续可见，但不必每轮都重复写。
	retentionFailedLogCooldown = 30 * time.Minute
	// retentionLogSeenPruneThreshold 超过这个条数时顺手清理过期的去重键，避免长期运行内存只增不减。
	retentionLogSeenPruneThreshold = 4096
)

// retentionRetiredMessage 拼「保种到期已清理」的日志文案，区分「真删了」和「只标记」。
// 参数/返回：label 为资源称呼；note 为 retireExpiredSeed 返回的清理方式；retention 为保种分钟数；
// lastPublishedAt 为最后发布时间；copies 为一起删掉的同内容副本数（转种/辅种产生的另一 infohash）。
// 失败场景：note 未知时按「已标记清理」描述，避免夸大成功。
// 副作用：无（纯函数）。
func retentionRetiredMessage(label, note string, retention int, lastPublishedAt time.Time, copies int) string {
	switch note {
	case "deleted":
		if copies > 0 {
			return fmt.Sprintf("保种到期已删种：%s 保种 %d 分钟，最后发布 %s，已从下载器删除任务与文件（含 %d 个同内容副本），记录标记为「保种到期」",
				label, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout), copies)
		}
		return fmt.Sprintf("保种到期已删种：%s 保种 %d 分钟，最后发布 %s，已从下载器删除任务与文件，记录标记为「保种到期」",
			label, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout))
	case "no_downloader":
		return fmt.Sprintf("保种到期：%s 保种 %d 分钟，最后发布 %s，但记录没有下载器信息，只做标记、未删文件",
			label, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout))
	case "hash_unresolved":
		return fmt.Sprintf("保种到期：%s 保种 %d 分钟，最后发布 %s，下载器 hash 缺失且按名称补不全，只做标记，文件可能仍在下载器",
			label, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout))
	default:
		return fmt.Sprintf("保种到期：%s 保种 %d 分钟，最后发布 %s，已标记为「保种到期」",
			label, retention, lastPublishedAt.Format(repository.PublishQueueTimeLayout))
	}
}

// formatRetentionSpan 把时长格式化成「1 天 2 小时」「3 小时 20 分」「45 分钟」这类中文短文案。
// 参数/返回：d 为时长；返回非空文案，负数按 0 处理。
// 失败场景：无。副作用：无（纯函数）。
func formatRetentionSpan(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	minutes := int(d.Minutes())
	days := minutes / (24 * 60)
	hours := (minutes % (24 * 60)) / 60
	mins := minutes % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d 小时 %d 分", hours, mins)
	default:
		return fmt.Sprintf("%d 分钟", mins)
	}
}

// logRetentionEvent 写一条「保种清理」阶段日志（落 auto_seed_logs + 进程日志），并按原因做去重。
//
// 参数/返回：item 为自动发种记录（决定 item_id/torrent_id/资源名/下载器归属）；reason 为去重键；
// status 取 success/failed/info；message 为已拼好的中文文案。
// 失败场景：logRepo 未注入时退化为只写进程日志；写库失败由 appendLog 内部吞掉，不影响清理流程。
// 副作用：向 auto_seed_logs 追加一行（同记录同原因受冷却期限制，成功事件不去重）。
func (s *Service) logRetentionEvent(item *repository.AutoSeedItem, reason, status, message string) {
	if s == nil || item == nil {
		return
	}
	status = strings.TrimSpace(status)
	cooldown := retentionSkipLogCooldown
	if status == repository.AutoSeedLogStatusSuccess {
		// 成功删种是可追溯的关键事件，每条都要留痕，不受冷却期限制。
		cooldown = 0
	} else if status == repository.AutoSeedLogStatusFailed {
		cooldown = retentionFailedLogCooldown
	}
	if cooldown > 0 {
		key := fmt.Sprintf("%d:%s", item.ID, strings.TrimSpace(reason))
		now := time.Now()
		s.retentionLogMu.Lock()
		if s.retentionLogSeen == nil {
			s.retentionLogSeen = make(map[string]time.Time, 64)
		}
		if last, seen := s.retentionLogSeen[key]; seen && now.Sub(last) < cooldown {
			s.retentionLogMu.Unlock()
			return
		}
		s.retentionLogSeen[key] = now
		if len(s.retentionLogSeen) > retentionLogSeenPruneThreshold {
			for seenKey, seenAt := range s.retentionLogSeen {
				if now.Sub(seenAt) > retentionSkipLogCooldown {
					delete(s.retentionLogSeen, seenKey)
				}
			}
		}
		s.retentionLogMu.Unlock()
	}
	s.appendLog(item, repository.AutoSeedLogStageRetention, status, message)
}

// Progress 返回下载器进度页数据。
func (s *Service) Progress(downloaderID string) ([]repository.AutoSeedItem, error) {
	s.SyncProgressAndAutoPublish(downloaderID)
	rows, err := s.repo.ListProgressItems(downloaderID)
	if err != nil {
		return nil, err
	}
	s.enrichItemSeedParameters(rows)
	s.enrichItemSavePaths(rows)
	s.enrichItemPublishResults(rows)
	return rows, nil
}

// SyncProgress 手动触发一次下载进度同步（页面「获取进度」按钮）。
//
// 参数/返回：downloaderID 为空表示全部下载器；返回同步后的统计摘要（总数/已完成/待发布/已发布）。
// 失败场景：仓储未初始化或查询失败时返回带 message 的结果，不返回 error（按钮场景只需提示）。
// 副作用：会请求下载器、回写进度、写「进度已达100%」日志，并对完成的记录触发自动发种。
func (s *Service) SyncProgress(downloaderID string) map[string]any {
	if s == nil || s.repo == nil {
		return map[string]any{"success": false, "message": "自动发种仓储未初始化"}
	}
	s.SyncProgressAndAutoPublish(downloaderID)
	rows, err := s.repo.ListProgressItems(downloaderID)
	if err != nil {
		return map[string]any{"success": false, "message": err.Error()}
	}
	downloaded := 0
	published := 0
	for _, row := range rows {
		if strings.TrimSpace(row.Status) == repository.AutoSeedItemStatusPublished {
			published++
			continue
		}
		if row.Downloaded || row.Progress >= 99.9 {
			downloaded++
		}
	}
	return map[string]any{
		"success":    true,
		"total":      len(rows),
		"downloaded": downloaded,
		"published":  published,
		"message": fmt.Sprintf("进度已同步：共 %d 条，已完成 %d 条，已发布 %d 条",
			len(rows), downloaded, published),
	}
}

func (s *Service) rootConfig() map[string]any {
	if s == nil || s.cfg == nil {
		return map[string]any{}
	}
	return s.cfg.Get()
}

func (s *Service) buildItemFromEntry(rule *repository.AutoSeedRule, entry feedEntry) *repository.AutoSeedItem {
	resourceType, medium := classifyEntry(entry)
	torrentURL := firstNonEmpty(entry.EnclosureURL, entry.Link)
	return &repository.AutoSeedItem{
		RuleID:       rule.ID,
		SourceSite:   rule.SourceSite,
		GUID:         firstNonEmpty(entry.GUID, stableID(torrentURL+entry.Title)),
		TorrentURL:   torrentURL,
		DetailURL:    firstNonEmpty(entry.Link, torrentURL),
		Name:         entry.Title,
		SizeBytes:    entry.SizeBytes,
		ResourceType: resourceType,
		Medium:       medium,
		TagsJSON:     encodeStrings(entry.Categories),
		Status:       repository.AutoSeedItemStatusPending,
		DownloaderID: rule.DownloaderID,
		SiteName:     rule.SourceSite,
		TorrentID:    inferTorrentIDFromURL(firstNonEmpty(entry.Link, torrentURL)),
	}
}

// fetchItemDetails 抓取源站详情并回填自动发种记录，确保推送下载器前已取得源站标签。
// 参数/返回：item 为已写入数据库的自动发种记录；成功返回抓取结果，失败返回可直接展示的未推送原因。
// 失败场景：详情抓取函数未注入、缺少源站定位信息或抓取接口返回失败。
// 副作用：会发起源站请求，并更新自动发种记录及对应的种子参数。
func (s *Service) fetchItemDetails(item *repository.AutoSeedItem) (map[string]any, string) {
	if s == nil || s.fetchFn == nil {
		return nil, "未获取到源站标签，不允许下载"
	}
	if item == nil {
		return nil, "RSS 数据为空"
	}
	searchTerm := firstNonEmpty(item.TorrentID, item.DetailURL, item.TorrentURL)
	if strings.TrimSpace(item.SourceSite) == "" || strings.TrimSpace(searchTerm) == "" {
		return nil, "未获取到源站详情，不允许下载"
	}
	result, status := s.fetchFn(map[string]any{
		"sourceSite":           item.SourceSite,
		"searchTerm":           searchTerm,
		"torrentName":          item.Name,
		"downloaderId":         item.DownloaderID,
		"savePath":             "",
		"screenshotReviewMode": "background",
		"task_id":              fmt.Sprintf("auto-seed-%d", item.ID),
	})
	if status >= 400 || !boolFromAny(result["success"]) {
		return result, "详情页数据抓取失败: " + toString(result["message"], "未知错误")
	}
	s.applyFetchedDetails(item, result)
	return result, ""
}

func (s *Service) findDownloaderHash(d downloaderclient.Downloader, title string) string {
	snapshots, err := d.FetchTorrents()
	if err != nil {
		return ""
	}
	if snapshot, ok := matchSnapshot(repository.AutoSeedItem{Name: title}, snapshots); ok {
		return snapshot.Hash
	}
	return ""
}

// ensureItemDownloaderInfo 发布成功后确保下载器信息（hash）已回写 DB。
// 推送下载器时可能未拿到 hash（findDownloaderHash 未匹配到），导致 DB 里 downloader_hash 为空，
// 保种清理的 ListRetentionCandidates 查询条件 downloader_hash <> ” 会过滤掉这些记录。
// 此方法在发布成功后补全：先从 seed_parameters 查 hash，再从下载器按 name 匹配查 hash，回写 DB。
func (s *Service) ensureItemDownloaderInfo(item *repository.AutoSeedItem) {
	if s == nil || s.repo == nil || item == nil {
		return
	}
	downloaderID := strings.TrimSpace(item.DownloaderID)
	downloaderHash := strings.TrimSpace(item.DownloaderHash)
	if downloaderID != "" && downloaderHash != "" {
		return
	}
	// 优先从 seed_parameters 查 hash
	if downloaderHash == "" {
		downloaderHash = s.findItemInfoHash(*item)
	}
	// 再从下载器按 name 匹配查 hash
	if downloaderHash == "" && downloaderID != "" {
		root := s.rootConfig()
		if d, err := downloaderclient.FromConfig(root, downloaderID); err == nil {
			downloaderHash = s.findDownloaderHash(d, firstNonEmpty(item.Name, item.Subtitle))
		}
	}
	if downloaderID != "" || downloaderHash != "" {
		if err := s.repo.UpdateItemDownloaderHash(item.ID, downloaderID, downloaderHash); err != nil {
			logx.Warnf(moduleAutoSeed, "回填下载器 hash 失败 item_id=%d err=%v", item.ID, err)
		} else {
			logx.Infof(moduleAutoSeed, "回填下载器 hash 成功 item_id=%d downloader_id=%s hash=%s", item.ID, downloaderID, downloaderHash)
		}
	}
}

func (s *Service) resolveItemCurrentSavePath(item repository.AutoSeedItem) string {
	record, ok, err := s.resolveItemCurrentTorrentRecord(item)
	if err != nil || !ok {
		return ""
	}
	return strings.TrimSpace(record.SavePath)
}

// resolveItemSavePath 解析自动发种记录发布时使用的保存路径。
// 优先使用规则配置的 save_path，留空则回退到下载器中种子的实际保存路径。
func (s *Service) resolveItemSavePath(item *repository.AutoSeedItem) string {
	if item == nil {
		return s.resolveItemCurrentSavePath(repository.AutoSeedItem{})
	}
	if item.RuleID > 0 && s != nil && s.repo != nil {
		if rule, err := s.repo.GetRule(item.RuleID); err == nil && rule != nil {
			if path := strings.TrimSpace(rule.SavePath); path != "" {
				return path
			}
		}
	}
	return s.resolveItemCurrentSavePath(*item)
}

// resolveItemDownloadURL 解析自动发种记录发布时使用的种子下载地址。
// 优先使用规则配置的 download_url，其次使用 RSS 拉取时保存的 torrent_url。
func (s *Service) resolveItemDownloadURL(item *repository.AutoSeedItem) string {
	if item == nil {
		return ""
	}
	if item.RuleID > 0 && s != nil && s.repo != nil {
		if rule, err := s.repo.GetRule(item.RuleID); err == nil && rule != nil {
			if url := strings.TrimSpace(rule.DownloadURL); url != "" {
				return url
			}
		}
	}
	return strings.TrimSpace(item.TorrentURL)
}

func (s *Service) resolveItemCurrentTorrentRecord(item repository.AutoSeedItem) (repository.AutoSeedTorrentRecord, bool, error) {
	downloaderID := strings.TrimSpace(item.DownloaderID)
	downloaderHash := strings.TrimSpace(item.DownloaderHash)
	if s == nil || downloaderID == "" || downloaderHash == "" {
		return repository.AutoSeedTorrentRecord{}, false, nil
	}
	if s.repo != nil {
		record, err := s.repo.FindTorrentByDownloaderHash(downloaderID, downloaderHash)
		if err == nil {
			record.Hash = firstNonEmpty(record.Hash, downloaderHash)
			return record, true, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logx.Warnf(moduleAutoSeed, "发布前按 hash 查询 torrents 路径失败 downloader_id=%s hash=%s err=%v", downloaderID, downloaderHash, err)
			return repository.AutoSeedTorrentRecord{}, false, err
		}
	}
	downloader, err := downloaderclient.FromConfig(s.rootConfig(), downloaderID)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "发布前回填下载器任务失败 downloader_id=%s hash=%s err=%v", downloaderID, downloaderHash, err)
		return repository.AutoSeedTorrentRecord{}, false, err
	}
	snapshots, err := downloader.FetchTorrents()
	if err != nil {
		logx.Warnf(moduleAutoSeed, "发布前拉取下载器任务失败 downloader_id=%s hash=%s err=%v", downloaderID, downloaderHash, err)
		return repository.AutoSeedTorrentRecord{}, false, err
	}
	snapshot, ok := matchSnapshotByHash(downloaderHash, snapshots)
	if !ok {
		return repository.AutoSeedTorrentRecord{}, false, nil
	}
	return repository.AutoSeedTorrentRecord{
		Hash:         strings.TrimSpace(snapshot.Hash),
		Name:         strings.TrimSpace(snapshot.Name),
		SavePath:     bestSnapshotMediaPath(snapshot),
		Progress:     snapshot.Progress,
		DownloaderID: downloaderID,
	}, true, nil
}

func (s *Service) applyFetchedDetails(item *repository.AutoSeedItem, fetchResult map[string]any) {
	if s == nil || s.repo == nil || item == nil {
		return
	}
	torrentID := firstNonEmpty(toString(fetchResult["torrent_id"], ""), item.TorrentID)
	siteName := firstNonEmpty(toString(fetchResult["nickname"], ""), toString(fetchResult["site_name"], ""), item.SiteName, item.SourceSite)
	row, err := s.repo.GetSeedParameter(torrentID, siteName)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "查询抓取种子参数失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
	}

	item.TorrentID = torrentID
	item.SiteName = siteName
	item.DetailURL = firstNonEmpty(toString(fetchResult["detail_url"], ""), item.DetailURL)
	// 优惠判定结果来自抓取阶段（详情页 HTML 解析），用于「仅下载免费种」。
	// 无论是否识别成功都标记 PromotionChecked=true，供 rejectReason 区分
	// 「还没抓详情」与「抓过但页面没有优惠信息」。
	item.PromotionChecked = true
	item.PromotionKnown = boolFromAny(fetchResult["promotion_known"])
	item.PromotionFree = boolFromAny(fetchResult["free"])
	item.PromotionLabel = strings.TrimSpace(toString(fetchResult["promotion"], ""))
	item.Name = firstNonEmpty(toString(row["title"], ""), toString(row["name"], ""), toString(fetchResult["name"], ""), item.Name)
	item.Subtitle = firstNonEmpty(toString(row["subtitle"], ""), item.Subtitle)
	item.ResourceType = firstNonEmpty(toString(row["type"], ""), item.ResourceType)
	item.Medium = firstNonEmpty(toString(row["medium"], ""), item.Medium)
	if size := toInt64(fetchResult["size_bytes"], 0); size > 0 {
		item.SizeBytes = size
	}
	if tags := parseStringArrayAny(row["tags"]); len(tags) > 0 {
		item.TagsJSON = encodeStrings(tags)
	}
	if strings.TrimSpace(item.TagsJSON) == "" {
		item.TagsJSON = encodeStrings([]string{"PT Nexus", "自动发种"})
	}
	if err := s.repo.UpdateItemFetchedDetails(item); err != nil {
		logx.Warnf(moduleAutoSeed, "回填自动发种详情失败 item_id=%d err=%v", item.ID, err)
	}
}

func applySeedParameterRow(item *repository.AutoSeedItem, row map[string]any) {
	if item == nil || len(row) == 0 {
		return
	}
	item.TorrentID = firstNonEmpty(toString(row["torrent_id"], ""), item.TorrentID)
	item.SiteName = firstNonEmpty(toString(row["site_name"], ""), item.SiteName)
	item.Name = firstNonEmpty(toString(row["title"], ""), toString(row["name"], ""), item.Name)
	item.Subtitle = firstNonEmpty(toString(row["subtitle"], ""), item.Subtitle)
	item.ResourceType = firstNonEmpty(toString(row["type"], ""), item.ResourceType)
	item.Medium = firstNonEmpty(toString(row["medium"], ""), item.Medium)
	if tags := parseStringArrayAny(row["tags"]); len(tags) > 0 {
		item.TagsJSON = encodeStrings(tags)
	}
}

type feedEntry struct {
	Title        string
	Link         string
	GUID         string
	EnclosureURL string
	SizeBytes    int64
	Categories   []string
}

type rssDocument struct {
	Channel struct {
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
	Entries []atomEntry `xml:"entry"`
}

type rssItem struct {
	Title     string `xml:"title"`
	Link      string `xml:"link"`
	GUID      string `xml:"guid"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Length string `xml:"length,attr"`
	} `xml:"enclosure"`
	Categories []string `xml:"category"`
}

type atomEntry struct {
	Title string `xml:"title"`
	ID    string `xml:"id"`
	Links []struct {
		Href   string `xml:"href,attr"`
		Rel    string `xml:"rel,attr"`
		Length string `xml:"length,attr"`
	} `xml:"link"`
	Categories []struct {
		Term string `xml:"term,attr"`
	} `xml:"category"`
}

func fetchRSS(rssURL string) ([]feedEntry, error) {
	rssURL = strings.TrimSpace(rssURL)
	if rssURL == "" {
		return nil, errors.New("RSS 地址不能为空")
	}
	client := &http.Client{Timeout: 45 * time.Second}
	req, err := http.NewRequest(http.MethodGet, rssURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PT Nexus AutoSeed")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	doc := rssDocument{}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("RSS 解析失败: %w", err)
	}
	result := make([]feedEntry, 0, len(doc.Channel.Items)+len(doc.Entries))
	for _, item := range doc.Channel.Items {
		result = append(result, feedEntry{
			Title:        strings.TrimSpace(item.Title),
			Link:         strings.TrimSpace(item.Link),
			GUID:         strings.TrimSpace(item.GUID),
			EnclosureURL: strings.TrimSpace(item.Enclosure.URL),
			SizeBytes:    parseInt64(item.Enclosure.Length),
			Categories:   item.Categories,
		})
	}
	for _, entry := range doc.Entries {
		feed := feedEntry{Title: strings.TrimSpace(entry.Title), GUID: strings.TrimSpace(entry.ID)}
		for _, link := range entry.Links {
			if feed.Link == "" || strings.EqualFold(link.Rel, "alternate") {
				feed.Link = strings.TrimSpace(link.Href)
			}
			if strings.EqualFold(link.Rel, "enclosure") {
				feed.EnclosureURL = strings.TrimSpace(link.Href)
				feed.SizeBytes = parseInt64(link.Length)
			}
		}
		for _, category := range entry.Categories {
			feed.Categories = append(feed.Categories, category.Term)
		}
		result = append(result, feed)
	}
	return result, nil
}

func rejectReason(rule *repository.AutoSeedRule, item *repository.AutoSeedItem) string {
	if item == nil {
		return "RSS 数据为空"
	}
	if strings.TrimSpace(item.TorrentURL) == "" {
		return "未获取到种子地址"
	}
	if reason := restrictedTagRejectReason(item); reason != "" {
		return reason
	}
	// 电视剧分集不进下载器。判据是抓取阶段打的「分集」标签，所以抓取前的第一次调用
	// （tags 还只是 RSS 分类）不会误拦，真正的裁决发生在抓详情之后（见 episode_guard.go）。
	// 放行与否只看规则自身的 allow_episode 开关，与目标站是否开启分集发布无关。
	if reason := autoSeedEpisodeRejectReason(rule, item); reason != "" {
		return reason
	}
	if rule == nil {
		return ""
	}
	// 「仅下载免费种」：只在已抓过详情、拿到优惠判据之后才裁决 ——
	// 抓取前的第一次 rejectReason 调用尚无判据，必须放行到抓取阶段。
	if rule.OnlyFree && item.PromotionChecked && !item.PromotionFree {
		if item.PromotionKnown {
			return "因非免费种子跳过（规则仅下载免费种）"
		}
		// 页面里没有可识别的优惠信息：无法确认免费，按跳过处理并说明原因，
		// 避免用户误以为是站点没有免费种，实际是解析没覆盖到该站点。
		return "因未能确认免费（详情页未识别到优惠信息），规则仅下载免费种"
	}
	sizeGB := float64(item.SizeBytes) / 1024 / 1024 / 1024
	if rule.MinSizeGB > 0 && item.SizeBytes > 0 && sizeGB < rule.MinSizeGB {
		return "因大小限制"
	}
	if rule.MaxSizeGB > 0 && item.SizeBytes > 0 && sizeGB > rule.MaxSizeGB {
		return "因大小限制"
	}
	return ""
}

// restrictedTagRejectReason 判断自动发种条目是否因受限标签被拒绝下载。
//
// 「禁转」「限转」一律不允许下载 —— 这是转种合规红线。
// 「分集」不在受限标签里，它由规则自身的 allow_episode 开关单独裁决（见 episode_guard.go），
// 与站点管理里目标站是否开启「允许发布分集」（发布侧口径）解耦。
//
// 这里只做「是否下载」的判断，不涉及发布。
func restrictedTagRejectReason(item *repository.AutoSeedItem) string {
	if item == nil {
		return ""
	}
	for _, rawTag := range parseJSONStrings(item.TagsJSON) {
		tag := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawTag), "tag."))
		for _, restricted := range []string{"禁转", "限转"} {
			if !strings.Contains(tag, restricted) {
				continue
			}
			return fmt.Sprintf("因%s标签不允许下载", restricted)
		}
	}
	return ""
}

// shouldRetryAutoSeedItem 判断已存在的 RSS 记录是否应在下一轮重新尝试推送。
// 参数/返回：item 为数据库中的现有记录；返回 true 表示允许重新抓取详情并添加到下载器。
// 失败场景：空记录或已推送、已整理、已发布、已保种清理记录不会重试。
// 副作用：无，仅根据记录状态和失败原因做判断。
func shouldRetryAutoSeedItem(item *repository.AutoSeedItem) bool {
	if item == nil {
		return false
	}
	switch strings.TrimSpace(item.Status) {
	case repository.AutoSeedItemStatusPending:
		return true
	case repository.AutoSeedItemStatusRejected:
		return isRetryableAutoSeedRejectReason(item.RejectReason)
	case repository.AutoSeedItemStatusRetained:
		// 保种到期已清理：记录只用于 RSS 去重，不自动重新下载；需要重发时由用户在列表里手动重新推送。
		return false
	default:
		return false
	}
}

// isRetryableAutoSeedRejectReason 判断失败原因是否属于可通过修复配置后恢复的错误。
// 参数/返回：reason 为自动发种记录的失败原因；返回 true 表示下一轮 RSS 可以重新处理。
// 失败场景：空原因或明确的规则过滤原因不允许重试。
// 说明：历史上因分集被拒的条目允许重试 —— 分集已改为规则级 allow_episode 开关裁决，
// 站点管理里的「允许发布分集」只影响发布阶段是否能落地。
// 副作用：无。
func isRetryableAutoSeedRejectReason(reason string) bool {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return false
	}
	// 历史分集拒绝记录：现在下载阶段不再拦分集，重试不会被同样理由再拒一次。
	if strings.Contains(reason, "因分集标签不允许下载") {
		return true
	}
	for _, marker := range []string{
		"详情页数据抓取失败",
		"推送下载器失败",
		"未获取到源站标签",
		"未获取到源站详情",
		"未获取到下载器",
	} {
		if strings.Contains(reason, marker) {
			return true
		}
	}
	return false
}

func classifyEntry(entry feedEntry) (string, string) {
	text := strings.ToLower(entry.Title + " " + strings.Join(entry.Categories, " "))
	resourceType := "电影"
	if strings.Contains(text, "season") || strings.Contains(text, "episode") || strings.Contains(text, "s0") || strings.Contains(text, "剧") || strings.Contains(text, "tv") {
		resourceType = "电视剧"
	}
	medium := ""
	for _, candidate := range []string{"Blu-ray", "Remux", "WEB-DL", "WEBRip", "HDTV", "DVD", "UHD"} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(candidate)) {
			medium = candidate
			break
		}
	}
	return resourceType, medium
}

func matchSnapshot(item repository.AutoSeedItem, snapshots []downloaderclient.TorrentSnapshot) (downloaderclient.TorrentSnapshot, bool) {
	hash := strings.ToLower(strings.TrimSpace(item.DownloaderHash))
	for _, snapshot := range snapshots {
		if hash != "" && strings.EqualFold(snapshot.Hash, hash) {
			return snapshot, true
		}
	}
	name := strings.TrimSpace(item.Name)
	for _, snapshot := range snapshots {
		if name != "" && strings.TrimSpace(snapshot.Name) == name {
			return snapshot, true
		}
	}
	normalizedName := normalizeTorrentName(name)
	if normalizedName == "" {
		return downloaderclient.TorrentSnapshot{}, false
	}
	var matched downloaderclient.TorrentSnapshot
	matchedCount := 0
	for _, snapshot := range snapshots {
		if normalizeTorrentName(snapshot.Name) != normalizedName {
			continue
		}
		matched = snapshot
		matchedCount++
	}
	if matchedCount == 1 {
		return matched, true
	}
	return downloaderclient.TorrentSnapshot{}, false
}

func matchSnapshotByHash(hash string, snapshots []downloaderclient.TorrentSnapshot) (downloaderclient.TorrentSnapshot, bool) {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return downloaderclient.TorrentSnapshot{}, false
	}
	for _, snapshot := range snapshots {
		if strings.EqualFold(strings.TrimSpace(snapshot.Hash), hash) {
			return snapshot, true
		}
	}
	return downloaderclient.TorrentSnapshot{}, false
}

func normalizeTorrentName(value string) string {
	value = strings.TrimSuffix(strings.TrimSpace(value), ".torrent")
	for strings.HasPrefix(value, "[") {
		end := strings.Index(value, "]")
		if end <= 0 {
			break
		}
		value = strings.TrimSpace(value[end+1:])
	}
	var builder strings.Builder
	for _, char := range strings.ToLower(value) {
		if unicode.IsLetter(char) || unicode.IsDigit(char) {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

// enrichItemSeedParameters 从整理后的种子参数表回填自动发种列表展示字段。
//
// 性能：原实现按条目逐条 GetSeedParameter（SELECT *），一页 20 条就是 20 次查询，
// 且每次都会把 statement/screenshots/mediainfo 等大字段整体读出来（单行可达几十 KB）。
// 这里改成一次 IN 查询 + 只取需要的字段，再在内存里按站点匹配。
func (s *Service) enrichItemSeedParameters(items []repository.AutoSeedItem) {
	if s == nil || s.repo == nil || len(items) == 0 {
		return
	}
	torrentIDs := make([]string, 0, len(items))
	for idx := range items {
		torrentID := strings.TrimSpace(items[idx].TorrentID)
		if torrentID == "" {
			torrentID = inferTorrentID(items[idx])
		}
		if torrentID == "" || firstNonEmpty(items[idx].SiteName, items[idx].SourceSite) == "" {
			continue
		}
		torrentIDs = append(torrentIDs, torrentID)
	}
	if len(torrentIDs) == 0 {
		return
	}
	rows, err := s.repo.ListSeedParameterSummaries(torrentIDs)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "批量回填种子参数失败 err=%v", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	byTorrent := make(map[string][]repository.AutoSeedSeedParameterSummary, len(torrentIDs))
	for _, row := range rows {
		torrentID := strings.TrimSpace(row.TorrentID)
		if torrentID == "" {
			continue
		}
		byTorrent[torrentID] = append(byTorrent[torrentID], row)
	}
	for idx := range items {
		torrentID := strings.TrimSpace(items[idx].TorrentID)
		if torrentID == "" {
			torrentID = inferTorrentID(items[idx])
		}
		siteName := firstNonEmpty(items[idx].SiteName, items[idx].SourceSite)
		if torrentID == "" || siteName == "" {
			continue
		}
		row, ok := pickSeedParameterSummary(byTorrent[torrentID], siteName)
		if !ok {
			continue
		}
		applySeedParameterSummary(&items[idx], row)
	}
}

// pickSeedParameterSummary 从同一 torrent_id 的多站点行里挑出与目标站匹配的那条。
// 参数/返回：rows 为按 updated_at 倒序的候选行；siteName 为目标站点昵称或标识。
// 说明：与原逐条查询口径一致——先按 site_name/nickname 精确匹配，再退化成大小写不敏感匹配；
// 都没有时视为未命中（不会拿别的站点的参数顶替）。
func pickSeedParameterSummary(rows []repository.AutoSeedSeedParameterSummary, siteName string) (repository.AutoSeedSeedParameterSummary, bool) {
	target := strings.TrimSpace(siteName)
	if target == "" || len(rows) == 0 {
		return repository.AutoSeedSeedParameterSummary{}, false
	}
	for _, row := range rows {
		if strings.TrimSpace(row.SiteName) == target || strings.TrimSpace(row.Nickname) == target {
			return row, true
		}
	}
	lowered := strings.ToLower(target)
	for _, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.SiteName)) == lowered || strings.ToLower(strings.TrimSpace(row.Nickname)) == lowered {
			return row, true
		}
	}
	return repository.AutoSeedSeedParameterSummary{}, false
}

// applySeedParameterSummary 把批量查询得到的精简参数写回列表条目。
func applySeedParameterSummary(item *repository.AutoSeedItem, row repository.AutoSeedSeedParameterSummary) {
	if item == nil {
		return
	}
	item.TorrentID = firstNonEmpty(row.TorrentID, item.TorrentID)
	item.SiteName = firstNonEmpty(row.SiteName, item.SiteName)
	item.Name = firstNonEmpty(row.Title, row.Name, item.Name)
	item.Subtitle = firstNonEmpty(row.Subtitle, item.Subtitle)
	item.ResourceType = firstNonEmpty(row.Type, item.ResourceType)
	item.Medium = firstNonEmpty(row.Medium, item.Medium)
	if tags := parseStringArrayAny(row.Tags); len(tags) > 0 {
		item.TagsJSON = encodeStrings(tags)
	}
}

// enrichItemSavePaths 用本地 torrents 表批量回填保存路径，并判断种子是否还留在下载器里。
//
// 性能红线：这里**不允许**访问下载器。历史实现对 torrents 表缺失的条目会回退到
// downloader.FetchTorrents()，而线上大部分历史条目早已被保种清理，于是一个 50 条的页面
// 会触发多次远程任务列表拉取（每次 2~10s，还要过代理），列表接口因此被拖到 3~30s。
// 现在只查本地表：命中→回填保存路径；未命中→按「已从下载器删除」处理，见 shouldMarkItemDeleted
// （torrents 表由下载器同步线程定期刷新，所以结论最多滞后一个同步周期）。
func (s *Service) enrichItemSavePaths(items []repository.AutoSeedItem) {
	if s == nil || len(items) == 0 {
		return
	}
	if s.repo != nil {
		byDownloader := map[string][]int{}
		for idx := range items {
			downloaderID := strings.TrimSpace(items[idx].DownloaderID)
			downloaderHash := strings.TrimSpace(items[idx].DownloaderHash)
			if downloaderID == "" || downloaderHash == "" {
				continue
			}
			// retained 表示种子已从下载器删除（保种到期清理或「一种多站」手动删除），
			// 直接按已删除处理，省掉一次必然落空的本地查询。
			if strings.TrimSpace(items[idx].Status) == repository.AutoSeedItemStatusRetained {
				items[idx].DeletedFromDownloader = true
				continue
			}
			byDownloader[downloaderID] = append(byDownloader[downloaderID], idx)
		}
		now := time.Now()
		for downloaderID, indexes := range byDownloader {
			// 同步水位：只有下载器同步确实跑过「推送时刻之后」的快照，本地表里查不到才能算已删除。
			// 同步间隔是每台下载器自己的采集频率（默认 30 分钟，最小 5 分钟），远大于下面的宽限期，
			// 只按时间差判断会把「刚推送、同步还没跑到」的种子误标成「已删除」（列表里一闪就变灰）。
			watermark, hasWatermark, watermarkErr := s.repo.LatestTorrentSyncAt(downloaderID)
			if watermarkErr != nil {
				logx.Warnf(moduleAutoSeed, "读取下载器同步水位失败 downloader_id=%s err=%v", downloaderID, watermarkErr)
			}
			hashes := make([]string, 0, len(indexes))
			for _, idx := range indexes {
				hashes = append(hashes, strings.TrimSpace(items[idx].DownloaderHash))
			}
			records, err := s.repo.ListTorrentsByHashes(downloaderID, hashes)
			if err != nil {
				logx.Warnf(moduleAutoSeed, "批量回填保存路径失败 downloader_id=%s err=%v", downloaderID, err)
				continue
			}
			for _, idx := range indexes {
				hash := strings.ToLower(strings.TrimSpace(items[idx].DownloaderHash))
				if record, ok := records[hash]; ok {
					if strings.TrimSpace(record.SavePath) != "" {
						items[idx].SavePath = strings.TrimSpace(record.SavePath)
					}
					continue
				}
				if shouldMarkItemDeleted(items[idx], now, watermark, hasWatermark) {
					items[idx].DeletedFromDownloader = true
				}
			}
		}
		return
	}
	root := s.rootConfig()
	byDownloader := map[string][]int{}
	for idx := range items {
		downloaderID := strings.TrimSpace(items[idx].DownloaderID)
		if downloaderID == "" {
			continue
		}
		byDownloader[downloaderID] = append(byDownloader[downloaderID], idx)
	}
	for downloaderID, indexes := range byDownloader {
		downloader, err := downloaderclient.FromConfig(root, downloaderID)
		if err != nil {
			continue
		}
		snapshots, err := downloader.FetchTorrents()
		if err != nil {
			logx.Warnf(moduleAutoSeed, "回填下载器保存路径失败 downloader_id=%s err=%v", downloaderID, err)
			continue
		}
		for _, idx := range indexes {
			if snapshot, ok := matchSnapshotByHash(items[idx].DownloaderHash, snapshots); ok {
				items[idx].SavePath = bestSnapshotMediaPath(snapshot)
			} else if strings.TrimSpace(items[idx].DownloaderHash) != "" {
				// 下载器任务列表中无此 hash 的种子，标记为已删除。
				items[idx].DeletedFromDownloader = true
			}
		}
	}
}

// autoSeedDeletedGracePeriod 是「本地 torrents 表查不到就判定已从下载器删除」的最小等待时间：
// 下载器同步线程有刷新间隔，刚推送的种子需要一点时间才会落表。
const autoSeedDeletedGracePeriod = 10 * time.Minute

// shouldMarkItemDeleted 判断「torrents 表里查不到」能否直接当作「已从下载器删除」。
//
// 说明：刚推送的种子可能还没被下载器同步线程写进 torrents 表，此时误标「已删除」会让人
// 以为掉种。所以除了要求推送时间早于 gracePeriod，还要求该下载器的同步水位
// （torrents.last_seen 的最大值）晚于「推送时间 + gracePeriod」—— 水位没走到就说明
// 同步还没扫过这颗种子，查不到只代表「没同步到」，不代表「被删了」。
// 没有推送时间的一律不判定删除（保种到期的除外）；没有水位时退回纯时间判断。
func shouldMarkItemDeleted(item repository.AutoSeedItem, now, watermark time.Time, hasWatermark bool) bool {
	if item.PushedAt == nil {
		return strings.TrimSpace(item.Status) == repository.AutoSeedItemStatusRetained
	}
	pushedAt, ok := parseAutoSeedStoredTime(*item.PushedAt)
	if !ok {
		return false
	}
	threshold := pushedAt.Add(autoSeedDeletedGracePeriod)
	if now.Before(threshold) {
		return false
	}
	if hasWatermark {
		return !watermark.Before(threshold)
	}
	return true
}

func (s *Service) enrichItemPublishResults(items []repository.AutoSeedItem) {
	if s == nil || s.repo == nil || len(items) == 0 {
		return
	}
	logs, err := s.repo.FindPublishLogsForItems(items)
	if err != nil {
		logx.Warnf(moduleAutoSeed, "回填发布结果失败 err=%v", err)
		return
	}
	logsByTorrent := map[string][]repository.PublishLogEntry{}
	for _, entry := range logs {
		torrentID := strings.TrimSpace(entry.TorrentID)
		if torrentID == "" {
			continue
		}
		logsByTorrent[torrentID] = append(logsByTorrent[torrentID], entry)
	}
	for idx := range items {
		torrentID := strings.TrimSpace(items[idx].TorrentID)
		if torrentID == "" {
			continue
		}
		latestBySite := make([]map[string]any, 0)
		seen := map[string]struct{}{}
		for _, entry := range logsByTorrent[torrentID] {
			targetSite := strings.TrimSpace(entry.TargetSite)
			targetKey := strings.ToLower(targetSite)
			if targetKey == "" {
				continue
			}
			if _, ok := seen[targetKey]; ok {
				continue
			}
			seen[targetKey] = struct{}{}
			latestBySite = append(latestBySite, autoSeedPublishResultFromLog(entry))
		}
		if len(latestBySite) == 0 {
			continue
		}
		encoded, _ := json.Marshal(mergeAutoSeedPublishResults(items[idx].PublishResultsJSON, latestBySite))
		merged := string(encoded)
		if merged != items[idx].PublishResultsJSON {
			if err := s.repo.UpdateItemPublishFeedback(items[idx].ID, merged, ""); err != nil {
				logx.Warnf(moduleAutoSeed, "更新自动发种发布结果失败 item_id=%d err=%v", items[idx].ID, err)
			}
		}
		items[idx].PublishResultsJSON = merged
	}
}

func bestSnapshotMediaPath(snapshot downloaderclient.TorrentSnapshot) string {
	if path := strings.TrimSpace(snapshot.ContentPath); path != "" {
		return path
	}
	return strings.TrimSpace(snapshot.SavePath)
}

func mergeAutoSeedPublishResults(existingJSON string, next []map[string]any) []map[string]any {
	merged := make([]map[string]any, 0)
	indexBySite := map[string]int{}
	for _, entry := range parseAutoSeedPublishResults(existingJSON) {
		site := autoSeedPublishResultSite(entry)
		if site == "" {
			continue
		}
		key := strings.ToLower(site)
		if _, exists := indexBySite[key]; exists {
			continue
		}
		indexBySite[key] = len(merged)
		merged = append(merged, entry)
	}
	for _, entry := range next {
		normalized := normalizeAutoSeedPublishResult(entry)
		site := autoSeedPublishResultSite(normalized)
		if site == "" {
			continue
		}
		key := strings.ToLower(site)
		if idx, exists := indexBySite[key]; exists {
			merged[idx] = normalized
			continue
		}
		indexBySite[key] = len(merged)
		merged = append(merged, normalized)
	}
	return merged
}

func parseAutoSeedPublishResults(value string) []map[string]any {
	value = strings.TrimSpace(value)
	if value == "" {
		return []map[string]any{}
	}
	raw := []map[string]any{}
	if err := json.Unmarshal([]byte(value), &raw); err == nil {
		return raw
	}
	items := []any{}
	if err := json.Unmarshal([]byte(value), &items); err != nil {
		return []map[string]any{}
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if mapped, ok := item.(map[string]any); ok {
			result = append(result, mapped)
		}
	}
	return result
}

func normalizeAutoSeedPublishResult(entry map[string]any) map[string]any {
	if entry == nil {
		return map[string]any{}
	}
	if strings.TrimSpace(toString(entry["status_text"], "")) != "" || strings.TrimSpace(toString(entry["updated_at"], "")) != "" {
		return entry
	}
	result := toMap(entry["result"])
	statusText := strings.TrimSpace(toString(result["message"], "已入队"))
	success := boolFromAny(result["success"])
	if statusText == "" {
		if success {
			statusText = "已入队"
		} else {
			statusText = "发布失败"
		}
	}
	out := map[string]any{
		"target_site": autoSeedPublishResultSite(entry),
		"status":      toString(entry["status"], ""),
		"status_text": statusText,
		"result_url":  firstNonEmpty(toString(result["result_url"], ""), toString(result["url"], "")),
		"updated_at":  time.Now().Format(repository.PublishQueueTimeLayout),
	}
	return out
}

func autoSeedPublishResultFromLog(entry repository.PublishLogEntry) map[string]any {
	updatedAt := firstNonEmpty(entry.UpdatedAt, entry.CreatedAt)
	return map[string]any{
		"target_site":  strings.TrimSpace(entry.TargetSite),
		"status":       strings.TrimSpace(entry.Status),
		"status_text":  autoSeedPublishStatusText(entry.Status),
		"result_url":   strings.TrimSpace(entry.ResultURL),
		"updated_at":   updatedAt,
		"seeding_time": autoSeedElapsedText(updatedAt),
	}
}

func autoSeedPublishResultSite(entry map[string]any) string {
	result := toMap(entry["result"])
	return firstNonEmpty(
		toString(entry["target_site"], ""),
		toString(entry["targetSite"], ""),
		toString(result["target_site"], ""),
		toString(result["targetSite"], ""),
	)
}

func autoSeedPublishStatusText(status string) string {
	switch strings.TrimSpace(status) {
	case "success":
		return "发布成功"
	case "failed":
		return "发布失败"
	case "exists":
		return "已存在"
	case "edited":
		return "已更新"
	case "pre_check_limit":
		return "预检查限制"
	case "queued":
		return "等待发布"
	case "running":
		return "发布中"
	case "cancelled":
		return "已取消"
	case "invalidated":
		return "已作废"
	default:
		return strings.TrimSpace(status)
	}
}

func autoSeedElapsedText(value string) string {
	start, ok := parseAutoSeedStoredTime(value)
	if !ok || start.IsZero() {
		return ""
	}
	elapsed := time.Since(start)
	if elapsed < 0 {
		elapsed = 0
	}
	days := int(elapsed.Hours()) / 24
	hours := int(elapsed.Hours()) % 24
	minutes := int(elapsed.Minutes()) % 60
	if days > 0 {
		if hours > 0 {
			return fmt.Sprintf("%d天%d小时", days, hours)
		}
		return fmt.Sprintf("%d天", days)
	}
	if hours > 0 {
		if minutes > 0 {
			return fmt.Sprintf("%d小时%d分钟", hours, minutes)
		}
		return fmt.Sprintf("%d小时", hours)
	}
	if minutes > 0 {
		return fmt.Sprintf("%d分钟", minutes)
	}
	return "刚刚"
}

// latestAutoSeedPublishTime 取本条记录自己的最后发布时间，用于计算保种到期。
// 只看与这条记录直接相关的时刻：publish_logs 里同一 torrent_id 的成功完成时刻（由调用方汇总）、
// publish_results 里的结果时间、published_at。
// 为什么不再读 seed_parameters.last_publish_at：该字段发布成功时按「种子名」整表回写，
// 同剧不同集共用一个种子名时，任一集发布都会把其它集的计时一起重置，保种永远不到期。
func latestAutoSeedPublishTime(item repository.AutoSeedItem, latestByTorrent map[string]time.Time) (time.Time, bool) {
	torrentID := strings.TrimSpace(item.TorrentID)
	latest, ok := latestByTorrent[torrentID]
	if value, exists := latestAutoSeedPublishResultTime(item.PublishResultsJSON); exists && (!ok || value.After(latest)) {
		latest = value
		ok = true
	}
	if item.PublishedAt != nil {
		if value, exists := parseAutoSeedStoredTime(*item.PublishedAt); exists && (!ok || value.After(latest)) {
			latest = value
			ok = true
		}
	}
	return latest, ok
}

func latestAutoSeedPublishResultTime(resultsJSON string) (time.Time, bool) {
	var latest time.Time
	found := false
	for _, entry := range parseAutoSeedPublishResults(resultsJSON) {
		for _, key := range []string{"updated_at", "created_at", "published_at"} {
			value, ok := parseAutoSeedStoredTime(toString(entry[key], ""))
			if !ok {
				continue
			}
			if !found || value.After(latest) {
				latest = value
				found = true
			}
		}
	}
	return latest, found
}

func parseAutoSeedStoredTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	// 用显式东八区解析，不用 time.Local：容器内 /etc/localtime 常为 Etc/UTC，
	// time.Local 会解析成 UTC，导致与 time.Now()（北京）比较时差 8 小时。
	if parsed, err := time.ParseInLocation(repository.PublishQueueTimeLayout, value, repository.DatabaseTimeZone); err == nil {
		return parsed, true
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.In(repository.DatabaseTimeZone), true
	}
	return time.Time{}, false
}

// autoSeedPacingLabel 把规则的发布节奏描述成「每 N 分钟一波，每波最多 M 个」。
// 参数/返回：rule 为自动发种规则；未配置间隔（<=0）时返回空字符串，表示沿用下载器节奏。
// 失败场景：无。副作用：无。
func autoSeedPacingLabel(rule *repository.AutoSeedRule) string {
	minutes, concurrency := autoSeedRulePacing(rule)
	if minutes <= 0 {
		return ""
	}
	parts := []string{fmt.Sprintf("每 %d 分钟一波", minutes)}
	if concurrency > 0 {
		parts = append(parts, fmt.Sprintf("每波最多 %d 个", concurrency))
	}
	return strings.Join(parts, "，")
}

func normalizeRule(rule *repository.AutoSeedRule) {
	if rule == nil {
		return
	}
	rule.Name = strings.TrimSpace(rule.Name)
	rule.SourceSite = strings.TrimSpace(rule.SourceSite)
	rule.RSSURL = strings.TrimSpace(rule.RSSURL)
	rule.DownloaderID = strings.TrimSpace(rule.DownloaderID)
	rule.TypesJSON = "[]"
	rule.MediaJSON = "[]"
	if rule.PullIntervalMinutes <= 0 {
		rule.PullIntervalMinutes = 30
	}
	// 发布节奏：0 表示沿用下载器设置（不能强制成 1，否则会覆盖下载器并发）。
	if rule.PublishIntervalMinutes < 0 {
		rule.PublishIntervalMinutes = 0
	}
	if rule.PublishIntervalMinutes > 1440 {
		rule.PublishIntervalMinutes = 1440
	}
	if rule.PublishConcurrency < 0 {
		rule.PublishConcurrency = 0
	}
	if rule.PublishConcurrency > 20 {
		rule.PublishConcurrency = 20
	}
	if rule.SeedRetentionMinutes < 0 {
		rule.SeedRetentionMinutes = 0
	}
	// next_run_at 来自前端时可能是 ISO 8601（如 2026-09-15T14:40:11Z 或带 T 分隔），
	// 直接写入 MySQL DATETIME 会触发 Error 1292，统一归一化为空格分隔格式（去掉 T / Z）。
	rule.NextRunAt = repository.NormalizeNextRunAt(rule.NextRunAt)
}

func inferTorrentID(item repository.AutoSeedItem) string {
	return firstNonEmpty(item.TorrentID, inferTorrentIDFromURL(item.DetailURL), inferTorrentIDFromURL(item.TorrentURL), stableID(item.Name))
}

func inferTorrentIDFromURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if _, err := strconv.ParseInt(value, 10, 64); err == nil {
		return value
	}
	// 注意 "/t/" 专供 TTG：详情页规范地址是 https://totheglory.im/t/{id}/。
	for _, marker := range []string{"id=", "torrentid=", "torrent_id=", "/torrent/", "/dl/", "/t/"} {
		idx := strings.LastIndex(strings.ToLower(value), marker)
		if idx < 0 {
			continue
		}
		raw := value[idx+len(marker):]
		for cut, ch := range raw {
			if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '-' || ch == '_' {
				continue
			}
			return raw[:cut]
		}
		return raw
	}
	return ""
}

func stableID(value string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.TrimSpace(value)))
	return strconv.FormatUint(h.Sum64(), 16)
}

func parseJSONStrings(value string) []string {
	items := []string{}
	_ = json.Unmarshal([]byte(strings.TrimSpace(value)), &items)
	return compactStrings(items)
}

func encodeStrings(items []string) string {
	encoded, _ := json.Marshal(compactStrings(items))
	return string(encoded)
}

func compactStrings(items []string) []string {
	result := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

func anySliceToStrings(items []any) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, toString(item, ""))
	}
	return result
}

func firstNonEmpty(items ...string) string {
	for _, item := range items {
		if strings.TrimSpace(item) != "" {
			return strings.TrimSpace(item)
		}
	}
	return ""
}

func parseInt64(value string) int64 {
	parsed, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	return parsed
}

func clampInt(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func toString(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	if text, ok := value.(string); ok {
		if strings.TrimSpace(text) == "" {
			return fallback
		}
		return strings.TrimSpace(text)
	}
	text := strings.TrimSpace(fmt.Sprintf("%v", value))
	if text == "" || text == "<nil>" {
		return fallback
	}
	return text
}

func toInt(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case float64:
		return int(typed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err == nil {
			return parsed
		}
	}
	return fallback
}

func toInt64(value any, fallback int64) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil {
			return parsed
		}
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err == nil {
			return parsed
		}
	}
	return fallback
}

func toSlice(value any) []any {
	if typed, ok := value.([]any); ok {
		return typed
	}
	return []any{}
}

func toMap(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{}
}

func boolFromAny(value any) bool {
	if typed, ok := value.(bool); ok {
		return typed
	}
	if text, ok := value.(string); ok {
		trimmed := strings.ToLower(strings.TrimSpace(text))
		return trimmed == "1" || trimmed == "true" || trimmed == "yes"
	}
	return false
}

func parseStringArrayAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return compactStrings(typed)
	case []any:
		return compactStrings(anySliceToStrings(typed))
	case []byte:
		return parseStringArrayAny(string(typed))
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return []string{}
		}
		parsed := []string{}
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			return compactStrings(parsed)
		}
		return compactStrings(strings.Split(trimmed, ","))
	default:
		return []string{}
	}
}
