package torrentdata

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/repository"
)

type TorrentsDataParams struct {
	Page                    int
	PageSize                int
	PathFilters             []string
	StateFilters            []string
	SourceDataStatusFilters []string
	DownloaderFilters       []string
	// TypeFilters/MediumFilters/SourceFilters 按源站抽取的类型/媒介/地区标准值筛选（如 category.movie、medium.remux、source.china）。
	// TagFilters 按种子发布参数里的标签筛选（seed_parameters.tags，多选之间 OR）。
	TypeFilters               []string
	MediumFilters             []string
	SourceFilters             []string
	TagFilters                []string
	SourceAvailabilityFilters []string
	ExistSiteNames            []string
	NotExistSiteNames         []string
	// MinSiteCount/MaxSiteCount 按聚合行的「做种数」（已做种站点数）筛选，负数表示该端不限。
	MinSiteCount int
	MaxSiteCount int
	// LastPublishFrom/LastPublishTo 按「最后发种时间」筛选（闭区间，空串表示该端不限）。
	// LastPublishNever 为 true 时只看从未发种的种子，并忽略上面的时间区间。
	LastPublishFrom  string
	LastPublishTo    string
	LastPublishNever bool
	NameSearch       string
	SortProp         string
	SortOrder        string
	ExcludeExisting  bool
	OnlyCompleted    bool
	// SeriesKey 按剧集坐标筛选（「一种多站」里查看同一部剧/同一季的全部种子）。
	// 取值来自删种保护的跳转参数，语义等价于 torrents.series_key。
	SeriesKey string
	// SeriesSeason 与 SeriesKey 一起使用：大于 0 时只保留该季（季号为 0 的整季包同样命中）。
	SeriesSeason int
	// HasWarning 为 true 时只保留「发布前提醒」有告警的种子（seed_parameters 告警并集非空）。
	HasWarning bool
}

type siteSummary struct {
	Uploaded  int64
	Comment   *string
	Migration int
	State     string
	Seeders   int64
}

type torrentSummary struct {
	Hash          string
	Hashes        []string
	Name          string
	SavePath      string
	Size          int64
	Progress      float64
	StateSet      map[string]struct{}
	Sites         map[string]*siteSummary
	TotalUploaded int64
	Seeders       int64
	DownloaderIDs []string
	OfficialSite  string
	// FirstSeen 是聚合行里最早的一条「首次收录时间」（同内容多个下载器/hash 时取最早）。
	FirstSeen string
	// 剧集坐标：同内容同名的多行坐标一致，取首条即可。
	SeriesKey      string
	SeriesSeason   int
	SeriesEpisodes string
	SeriesPack     int
}

type TorrentDataService struct {
	repo      *repository.TorrentDataRepository
	cfg       *config.Manager
	iyuuTasks *IYUUTaskService
	// autoSeedRepo 用于「一种多站」删除种子后把对应的自动发种记录标记为 retained，可缺省（为 nil 时跳过标记）。
	autoSeedRepo *repository.AutoSeedRepository
	// publishLogRepo 用于「一种多站」删除种子后把对应的发种日志标记为作废，可缺省（为 nil 时跳过作废）。
	publishLogRepo *repository.PublishLogRepository
	// queueRepo 用于「一种多站」删除种子后取消该种子在发布队列中的待发布任务，可缺省（为 nil 时跳过取消）。
	queueRepo *repository.PublishQueueRepository
	// trafficCollector 用于定时刷新每台下载器同步结束后顺带采集该台流量，可缺省（为 nil 时跳过采集）。
	trafficCollector TrafficCollector
	// appSettingsRepo 用于持久化「最近一次获取下载器数据」的时间与各下载器剩余空间，可缺省。
	appSettingsRepo *repository.AppSettingsRepository

	refreshMu      sync.Mutex
	refreshRunning bool
	// 运行态快照：刷新进行中时供 refresh_data 返回「谁在跑、跑了多久」，
	// 避免前端只能拿到一句笼统的「正在进行中」而不知道原因。
	refreshTrigger   string
	refreshStartedAt time.Time
	refreshTargets   []string

	refreshStopCh chan struct{}
	refreshDoneCh chan struct{}
	refreshOnce   sync.Once

	iyuuMu      sync.Mutex
	iyuuRunning atomic.Bool

	iyuuLog func(level string, message string)
}

func NewTorrentDataService(repo *repository.TorrentDataRepository, cfg *config.Manager) *TorrentDataService {
	return &TorrentDataService{
		repo:          repo,
		cfg:           cfg,
		iyuuTasks:     NewIYUUTaskService(),
		refreshStopCh: make(chan struct{}),
		refreshDoneCh: make(chan struct{}),
	}
}

// SetAutoSeedRepository 注入自动发种仓储，用于删除种子时同步标记 auto_seed_items 记录。
// 参数/返回：repo 为自动发种仓储实例；无返回值。
// 失败场景：无。
// 副作用：后续「一种多站」删除操作会把命中的自动发种记录标记为 retained。
func (s *TorrentDataService) SetAutoSeedRepository(repo *repository.AutoSeedRepository) {
	if s == nil {
		return
	}
	s.autoSeedRepo = repo
}

// SetPublishLogRepository 注入发种日志仓储，用于删除种子时同步作废对应的发种日志。
// 参数/返回：repo 为发种日志仓储实例；无返回值。
// 失败场景：无。
// 副作用：后续「一种多站」删除操作会把命中种子的「已发布」日志标记为已作废。
func (s *TorrentDataService) SetPublishLogRepository(repo *repository.PublishLogRepository) {
	if s == nil {
		return
	}
	s.publishLogRepo = repo
}

// SetPublishQueueRepository 注入发布队列仓储，用于删除种子时取消该种子的待发布任务。
// 参数/返回：repo 为发布队列仓储实例；无返回值。
// 失败场景：无。
// 副作用：后续「一种多站」删除操作会把命中种子在队列中排队的任务标记为已取消。
func (s *TorrentDataService) SetPublishQueueRepository(repo *repository.PublishQueueRepository) {
	if s == nil {
		return
	}
	s.queueRepo = repo
}

// SetTrafficCollector 注入流量采集器，使定时刷新每台下载器同步结束后顺带采集该台流量。
// 参数/返回：collector 需实现 CollectOnceFor(downloaderID string) int；传 nil 表示关闭该联动。
// 失败场景：无。
// 副作用：无，仅保存引用。
func (s *TorrentDataService) SetTrafficCollector(collector TrafficCollector) {
	if s == nil {
		return
	}
	s.trafficCollector = collector
}

// SetAppSettingsRepository 注入 app_settings 仓储，用于持久化下载器同步快照（同步时间 + 磁盘余量）。
// 参数/返回：repo 为 app_settings 仓储实例；无返回值。
// 失败场景：无。
// 副作用：后续每轮同步结束都会覆盖 downloader_sync_meta。
func (s *TorrentDataService) SetAppSettingsRepository(repo *repository.AppSettingsRepository) {
	if s == nil {
		return
	}
	s.appSettingsRepo = repo
}

// SetIYUULogger 设置 IYUU 查询过程的日志回调，便于在设置页展示进度信息。
// 参数/返回：level 为 INFO/WARN/ERROR 等等级，message 为完整日志文本；无返回值。
// 失败场景：无。
// 副作用：将日志写入回调实现方（通常为 SettingsService 的内存日志队列）。
func (s *TorrentDataService) SetIYUULogger(logger func(level string, message string)) {
	s.iyuuMu.Lock()
	s.iyuuLog = logger
	s.iyuuMu.Unlock()
}
