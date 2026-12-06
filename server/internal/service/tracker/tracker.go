package tracker

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
)

const (
	trackerModule                 = "流量采集"
	defaultAggregationIntervalSec = 21600
	defaultRetentionHours         = 48
)

type downloaderConfig struct {
	ID        string
	Name      string
	Type      string
	Host      string
	Username  string
	Password  string
	Enabled   bool
	UseProxy  bool
	ProxyPort int
}

// Service 负责采集下载器速度与累计流量，并批量写入 traffic_stats。
// 参数/返回：由配置管理器提供下载器列表，由仓储层落库并执行小时聚合。
// 失败场景：下载器连接失败、代理不可达或数据库写入异常时仅记录日志。
// 副作用：每次 CollectOnce 向下载器/代理发起网络请求并写入 traffic_stats、traffic_stats_hourly。
// 说明：采集节拍由「种子数据同步」循环驱动（间隔取自报表展示页的流量采集设置），
// 本服务不再自建定时器，避免同一次全量数据被两条线程重复拉取。
type Service struct {
	repo *repository.StatsRepository
	cfg  *config.Manager

	startOnce sync.Once
	stopOnce  sync.Once

	stateMu        sync.Mutex
	started        bool
	trafficBuffer  []repository.TrafficStatRecord
	lastCumulative map[string]repository.CumulativeSnapshot
	// lastAggregateAt 记录上次小时聚合时间：采集节拍由种子同步驱动，聚合仍按固定 6 小时窗口判断。
	lastAggregateAt time.Time
}

// New 创建流量采集服务实例。
// 参数/返回：repo 用于写库与聚合，cfg 用于读取运行时下载器配置。
// 失败场景：无直接失败场景，初始化失败在 Start 中记录日志。
// 副作用：无副作用，仅构造内存对象。
func New(repo *repository.StatsRepository, cfg *config.Manager) *Service {
	return &Service{
		repo:           repo,
		cfg:            cfg,
		trafficBuffer:  make([]repository.TrafficStatRecord, 0),
		lastCumulative: map[string]repository.CumulativeSnapshot{},
	}
}

// Start 初始化流量表并加载累计流量基线，重复调用只会生效一次。
// 参数/返回：无参数无返回。
// 失败场景：建表或初始快照加载失败时仅记录日志。
// 副作用：写库建表；不启动 goroutine（采集节拍已并入种子数据同步循环）。
func (s *Service) Start() {
	s.startOnce.Do(func() {
		s.stateMu.Lock()
		s.started = true
		s.stateMu.Unlock()
		s.ensureReady()
	})
}

// Stop 停止采集并在退出前刷新缓冲区。
// 参数/返回：无参数无返回。
// 失败场景：未启动时直接返回。
// 副作用：把内存中未落库的采集记录写入数据库。
func (s *Service) Stop() {
	s.stateMu.Lock()
	started := s.started
	s.stateMu.Unlock()
	if !started {
		return
	}

	s.stopOnce.Do(func() {
		s.flushBuffer("停止前刷新")
	})
}

// ensureReady 建表并加载累计流量基线。
// 参数/返回：无参数无返回。
// 失败场景：建表失败时记录日志并放弃后续采集（基线缺失会导致增量计算错误）。
// 副作用：写库建表、读取数据库。
func (s *Service) ensureReady() {
	if err := s.repo.EnsureTrafficStatsTables(); err != nil {
		logx.Errorf(trackerModule, "初始化流量表失败 err=%v", err)
		return
	}

	initialSnapshots, err := s.repo.QueryLatestCumulativeByDownloader()
	if err != nil {
		logx.Warnf(trackerModule, "加载累计流量快照失败 err=%v", err)
		return
	}
	s.stateMu.Lock()
	s.lastCumulative = initialSnapshots
	s.stateMu.Unlock()
}

// CollectOnce 采集一轮全部下载器流量并写库，保留给「一次性采全部」的场景使用。
// 参数/返回：返回本轮写入的记录数。
// 失败场景：单个下载器不可达时跳过该台并记录日志，不影响其它下载器。
// 副作用：向下载器发起网络请求并写入 traffic_stats；到点顺带执行小时聚合。
func (s *Service) CollectOnce() int {
	return s.collectFor("")
}

// CollectOnceFor 只采集指定下载器的流量，供按下载器独立频率的定时任务调用。
// 参数/返回：downloaderID 为目标下载器 ID，为空时等同 CollectOnce；返回本轮写入的记录数。
// 失败场景：下载器不可达时跳过并记录日志。
// 副作用：向该下载器发起网络请求并写入 traffic_stats；到点顺带执行小时聚合。
func (s *Service) CollectOnceFor(downloaderID string) int {
	return s.collectFor(strings.TrimSpace(downloaderID))
}

// collectFor 执行一轮采集，downloaderID 非空时只采该台。
func (s *Service) collectFor(downloaderID string) int {
	if s == nil || s.repo == nil {
		return 0
	}

	records := s.collectTrafficRecords(downloaderID)
	if len(records) > 0 {
		s.appendRecords(records)
		s.flushBuffer("采集完成")
	}
	s.maybeAggregate()
	return len(records)
}

// maybeAggregate 到点执行小时聚合与过期清理（固定 6 小时窗口）。
// 参数/返回：无参数无返回。
// 失败场景：聚合失败只记录日志。
// 副作用：写库聚合 traffic_stats_hourly 并删除超出保留期的原始记录。
func (s *Service) maybeAggregate() {
	now := time.Now()
	s.stateMu.Lock()
	last := s.lastAggregateAt
	if last.IsZero() {
		// 首次采集不聚合：基线刚加载，先攒够一个窗口再说。
		s.lastAggregateAt = now
		s.stateMu.Unlock()
		return
	}
	if now.Sub(last) < time.Duration(defaultAggregationIntervalSec)*time.Second {
		s.stateMu.Unlock()
		return
	}
	s.lastAggregateAt = now
	s.stateMu.Unlock()

	aggregated, deleted, err := s.repo.AggregateHourlyTraffic(defaultRetentionHours)
	if err != nil {
		logx.Warnf(trackerModule, "小时聚合失败 err=%v", err)
		return
	}
	if aggregated > 0 || deleted > 0 {
		logx.Infof(trackerModule, "小时聚合完成 aggregated=%d deleted=%d", aggregated, deleted)
	}
}

// collectTrafficRecords 采集一轮流量记录；downloaderID 非空时只采该台下载器。
// 参数/返回：返回本轮可写入的流量记录。
// 失败场景：单台不可达或累计值回退时跳过该台。
// 副作用：会向下载器发起网络请求。
func (s *Service) collectTrafficRecords(downloaderID string) []repository.TrafficStatRecord {
	settings := s.cfg.Get()
	downloaders := parseEnabledDownloaders(settings)
	if len(downloaders) == 0 {
		return []repository.TrafficStatRecord{}
	}
	if downloaderID != "" {
		filtered := make([]downloaderConfig, 0, 1)
		for _, item := range downloaders {
			if item.ID == downloaderID {
				filtered = append(filtered, item)
			}
		}
		downloaders = filtered
		if len(downloaders) == 0 {
			return []repository.TrafficStatRecord{}
		}
	}

	currentTime := time.Now()
	records := make([]repository.TrafficStatRecord, 0, len(downloaders))
	for _, downloader := range downloaders {
		stats, err := s.fetchDownloaderStats(downloader)
		if err != nil {
			logx.Warnf(
				trackerModule,
				"采集失败 id=%s name=%s type=%s err=%v",
				downloader.ID,
				downloader.Name,
				downloader.Type,
				err,
			)
			continue
		}

		totalUpload := nonNegative(stats.TotalUpload)
		totalDownload := nonNegative(stats.TotalDownload)
		if totalUpload == 0 && totalDownload == 0 {
			continue
		}
		if !s.shouldAcceptCumulative(downloader.ID, totalUpload, totalDownload) {
			logx.Warnf(
				trackerModule,
				"检测到累计流量回退，已跳过 id=%s name=%s ul=%d dl=%d",
				downloader.ID,
				downloader.Name,
				totalUpload,
				totalDownload,
			)
			continue
		}

		records = append(records, repository.TrafficStatRecord{
			StatDatetime:         currentTime,
			DownloaderID:         downloader.ID,
			Uploaded:             0,
			Downloaded:           0,
			UploadSpeed:          nonNegative(stats.UploadSpeed),
			DownloadSpeed:        nonNegative(stats.DownloadSpeed),
			CumulativeUploaded:   totalUpload,
			CumulativeDownloaded: totalDownload,
		})
	}
	return records
}

func (s *Service) fetchDownloaderStats(d downloaderConfig) (downloaderclient.TrafficStats, error) {
	client := downloaderclient.Downloader{
		ID:       d.ID,
		Name:     d.Name,
		Type:     d.Type,
		Host:     d.Host,
		Username: d.Username,
		Password: d.Password,
		Enabled:  d.Enabled,
	}
	if d.UseProxy && d.Type == "qbittorrent" {
		return client.FetchProxyTrafficStats(d.ProxyPort)
	}
	return client.FetchTrafficStats()
}

func (s *Service) shouldAcceptCumulative(downloaderID string, currentUL, currentDL int64) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	last, exists := s.lastCumulative[downloaderID]
	if exists {
		if (currentUL > 0 && currentUL < last.CumulativeUploaded) ||
			(currentDL > 0 && currentDL < last.CumulativeDownloaded) ||
			(currentUL == 0 && last.CumulativeUploaded > 0) ||
			(currentDL == 0 && last.CumulativeDownloaded > 0) {
			return false
		}
	}

	s.lastCumulative[downloaderID] = repository.CumulativeSnapshot{
		CumulativeUploaded:   currentUL,
		CumulativeDownloaded: currentDL,
	}
	return true
}

func (s *Service) appendRecords(records []repository.TrafficStatRecord) {
	if len(records) == 0 {
		return
	}
	s.stateMu.Lock()
	s.trafficBuffer = append(s.trafficBuffer, records...)
	s.stateMu.Unlock()
}

func (s *Service) flushBuffer(reason string) {
	_ = reason

	s.stateMu.Lock()
	if len(s.trafficBuffer) == 0 {
		s.stateMu.Unlock()
		return
	}
	pending := make([]repository.TrafficStatRecord, len(s.trafficBuffer))
	copy(pending, s.trafficBuffer)
	s.trafficBuffer = s.trafficBuffer[:0]
	s.stateMu.Unlock()

	_, err := s.repo.UpsertTrafficStats(pending)
	if err != nil {
		// logx.Errorf(trackerModule, "写入流量数据失败 reason=%s err=%v", reason, err)
		return
	}
	// logx.Infof(trackerModule, "写入流量数据完成 reason=%s count=%d", reason, inserted)
}

func parseEnabledDownloaders(settings map[string]any) []downloaderConfig {
	rawDownloaders := toSlice(settings["downloaders"])
	result := make([]downloaderConfig, 0, len(rawDownloaders))
	for _, raw := range rawDownloaders {
		item := toMap(raw)
		enabled := toBool(item["enabled"], true)
		if !enabled {
			continue
		}

		downloaderID := strings.TrimSpace(toString(item["id"], ""))
		downloaderType := strings.ToLower(strings.TrimSpace(toString(item["type"], "")))
		host := strings.TrimSpace(toString(item["host"], ""))
		if downloaderID == "" || host == "" {
			continue
		}
		if downloaderType != "qbittorrent" && downloaderType != "transmission" {
			continue
		}

		result = append(result, downloaderConfig{
			ID:        downloaderID,
			Name:      toString(item["name"], downloaderID),
			Type:      downloaderType,
			Host:      host,
			Username:  toString(item["username"], ""),
			Password:  toString(item["password"], ""),
			Enabled:   true,
			UseProxy:  toBool(item["use_proxy"], false),
			ProxyPort: toInt(item["proxy_port"], 9090),
		})
	}
	return result
}

func toSlice(value any) []any {
	if value == nil {
		return []any{}
	}
	if typed, ok := value.([]any); ok {
		return typed
	}
	return []any{}
}

func toMap(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{}
}

func toString(value any, fallback string) string {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return fallback
		}
		return trimmed
	case nil:
		return fallback
	default:
		trimmed := strings.TrimSpace(fmt.Sprintf("%v", typed))
		if trimmed == "" || trimmed == "<nil>" {
			return fallback
		}
		return trimmed
	}
}

func toBool(value any, fallback bool) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		if lower == "true" || lower == "1" || lower == "yes" {
			return true
		}
		if lower == "false" || lower == "0" || lower == "no" {
			return false
		}
		return fallback
	default:
		return fallback
	}
}

func toInt(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return fallback
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return fallback
		}
		return parsed
	default:
		return fallback
	}
}

func nonNegative(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}
