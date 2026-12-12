package repository

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	AutoSeedRuleStatusEnabled   = "enabled"
	AutoSeedRuleStatusPaused    = "paused"
	AutoSeedItemStatusPending   = "pending"
	AutoSeedItemStatusNotPushed = "not_pushed"
	AutoSeedItemStatusPushed    = "pushed"
	AutoSeedItemStatusOrganized = "organized"
	AutoSeedItemStatusPublished = "published"
	AutoSeedItemStatusRejected  = "rejected"
	// AutoSeedItemStatusRetained 表示保种到期、种子与文件已从下载器删除，但记录保留下来继续参与 RSS 去重。
	// 若这里直接删记录，UpsertItem 的 rule_id + guid 去重会失效，RSS 窗口内的同一条目会被重新下载一遍。
	AutoSeedItemStatusRetained = "retained"
)

// AutoSeedRule 表示一条 RSS 自动发种规则，包含过滤条件、下载器和发布目标。
// 参数/返回：字段直接映射 auto_seed_rules 表，供仓储和接口复用。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅承载数据。
type AutoSeedRule struct {
	ID int64 `json:"id" gorm:"column:id;primaryKey"`

	Name         string `json:"name" gorm:"column:name"`
	Enabled      bool   `json:"enabled" gorm:"column:enabled"`
	PausedReason string `json:"paused_reason" gorm:"column:paused_reason"`

	SourceSite string `json:"source_site" gorm:"column:source_site"`
	RSSURL     string `json:"rss_url" gorm:"column:rss_url"`

	DownloaderID string `json:"downloader_id" gorm:"column:downloader_id"`
	SavePath     string `json:"save_path" gorm:"column:save_path"`
	DownloadURL  string `json:"download_url" gorm:"column:download_url"`
	AutoPause    bool   `json:"auto_pause" gorm:"column:auto_pause"`
	AutoOrganize bool   `json:"auto_organize" gorm:"column:auto_organize"`

	MinSizeGB float64 `json:"min_size_gb" gorm:"column:min_size_gb"`
	MaxSizeGB float64 `json:"max_size_gb" gorm:"column:max_size_gb"`
	// OnlyFree 为「仅下载免费种」开关：开启后，详情页未识别出免费的条目一律跳过。
	// 默认 false，保证既有规则升级后行为不变。
	OnlyFree bool `json:"only_free" gorm:"column:only_free"`
	// AllowEpisode 为「允许分集种子加入下载器」开关：开启后，电视剧分集资源照常推送下载器。
	// 默认 false（分集不进下载器）。该判定只认本开关，不再看目标站是否开启分集发布。
	AllowEpisode bool `json:"allow_episode" gorm:"column:allow_episode"`
	// ForceMediaRefresh 为「发布前强制刷新素材」开关：开启后入队前无视 seed_parameters 里已有的
	// 截图/媒体信息，重新截帧并从下载器文件提取 MediaInfo。
	// 默认 false：只在缺失或截图待人工确认时才补，避免覆盖人工确认过的内容。
	ForceMediaRefresh bool   `json:"force_media_refresh" gorm:"column:force_media_refresh"`
	TypesJSON         string `json:"types_json" gorm:"column:types_json"`
	MediaJSON         string `json:"media_json" gorm:"column:media_json"`
	TagsJSON          string `json:"tags_json" gorm:"column:tags_json"`
	TargetSitesJSON   string `json:"target_sites_json" gorm:"column:target_sites_json"`

	PullIntervalMinutes    int     `json:"pull_interval_minutes" gorm:"column:pull_interval_minutes"`
	PublishIntervalMinutes int     `json:"publish_interval_minutes" gorm:"column:publish_interval_minutes"`
	PublishConcurrency     int     `json:"publish_concurrency" gorm:"column:publish_concurrency"`
	SeedRetentionMinutes   int     `json:"seed_retention_minutes" gorm:"column:seed_retention_minutes"`
	LastRunAt              *string `json:"last_run_at,omitempty" gorm:"column:last_run_at"`
	NextRunAt              string  `json:"next_run_at" gorm:"column:next_run_at"`

	CreatedAt string `json:"created_at" gorm:"column:created_at"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at"`
}

func (AutoSeedRule) TableName() string { return "auto_seed_rules" }

// AutoSeedItem 表示从 RSS 或手工 URL 进入自动发种列表的一条种子记录。
// 参数/返回：字段直接映射 auto_seed_items 表，供列表、整理、发布、删除流程复用。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅承载数据。
type AutoSeedItem struct {
	ID int64 `json:"id" gorm:"column:id;primaryKey"`

	RuleID       int64  `json:"rule_id" gorm:"column:rule_id"`
	SourceSite   string `json:"source_site" gorm:"column:source_site"`
	GUID         string `json:"guid" gorm:"column:guid"`
	TorrentURL   string `json:"torrent_url" gorm:"column:torrent_url"`
	DetailURL    string `json:"detail_url" gorm:"column:detail_url"`
	Name         string `json:"name" gorm:"column:name"`
	Subtitle     string `json:"subtitle" gorm:"column:subtitle"`
	SavePath     string `json:"save_path" gorm:"-"`
	SizeBytes    int64  `json:"size_bytes" gorm:"column:size_bytes"`
	ResourceType string `json:"resource_type" gorm:"column:resource_type"`
	Medium       string `json:"medium" gorm:"column:medium"`
	TagsJSON     string `json:"tags_json" gorm:"column:tags_json"`

	Status             string `json:"status" gorm:"column:status"`
	RejectReason       string `json:"reject_reason" gorm:"column:reject_reason"`
	PublishResultsJSON string `json:"publish_results_json" gorm:"column:publish_results_json"`

	DownloaderID   string  `json:"downloader_id" gorm:"column:downloader_id"`
	DownloaderHash string  `json:"downloader_hash" gorm:"column:downloader_hash"`
	Progress       float64 `json:"progress" gorm:"column:progress"`
	Downloaded     bool    `json:"downloaded" gorm:"column:downloaded"`

	// DeletedFromDownloader 运行时标记：种子已从下载器删除（不在 torrents 表也不在下载器任务列表）。
	// 不持久化，仅由列表查询时 enrichItemSavePaths 回填，供前端显示"已删除"状态。
	DeletedFromDownloader bool `json:"deleted_from_downloader,omitempty" gorm:"-"`

	// 优惠判定结果，运行时字段不落库。
	// PromotionChecked 区分「还没抓详情」与「抓过但没识别出来」——
	// 前者不应触发「仅下载免费种」的拦截（此时尚无判据），后者才按「无法确认」跳过。
	PromotionChecked bool   `json:"promotion_checked,omitempty" gorm:"-"`
	PromotionKnown   bool   `json:"promotion_known,omitempty" gorm:"-"`
	PromotionFree    bool   `json:"free,omitempty" gorm:"-"`
	PromotionLabel   string `json:"promotion,omitempty" gorm:"-"`

	TorrentID string `json:"torrent_id" gorm:"column:torrent_id"`
	SiteName  string `json:"site_name" gorm:"column:site_name"`

	PushedAt    *string `json:"pushed_at,omitempty" gorm:"column:pushed_at"`
	OrganizedAt *string `json:"organized_at,omitempty" gorm:"column:organized_at"`
	PublishedAt *string `json:"published_at,omitempty" gorm:"column:published_at"`
	// RetainedAt 记录保种到期清理时间；非空表示这条记录已被保种清理，仅保留用于 RSS 去重。
	RetainedAt *string `json:"retained_at,omitempty" gorm:"column:retained_at"`

	// PublishAttempts 连续发布入队失败次数，用于退避重试。
	PublishAttempts int `json:"publish_attempts" gorm:"column:publish_attempts"`
	// NextRetryAt 下次允许自动重试发布的时间；未到时间前 SyncProgressAndAutoPublish 不再重试。
	NextRetryAt *string `json:"next_retry_at,omitempty" gorm:"column:next_retry_at"`
	// ScreenshotsRefreshed 本次发种流程是否已刷新过正式截图，避免失败重试时重复生成上传。
	ScreenshotsRefreshed bool `json:"screenshots_refreshed" gorm:"column:screenshots_refreshed"`
	// RetentionMinutes 发布时快照的规则保种时间（分钟），规则删除后仍能据此清理。
	RetentionMinutes int `json:"retention_minutes" gorm:"column:retention_minutes"`

	CreatedAt string `json:"created_at" gorm:"column:created_at"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at"`
}

func (AutoSeedItem) TableName() string { return "auto_seed_items" }

// AutoSeedTorrentRecord 表示自动发种记录按 downloader_hash 匹配到的当前种子路径信息。
type AutoSeedTorrentRecord struct {
	Hash         string  `gorm:"column:hash"`
	Name         string  `gorm:"column:name"`
	SavePath     string  `gorm:"column:save_path"`
	Progress     float64 `gorm:"column:progress"`
	DownloaderID string  `gorm:"column:downloader_id"`
}

// AutoSeedRetentionCandidate 表示需要检查保种到期清理的自动发种记录。
type AutoSeedRetentionCandidate struct {
	AutoSeedItem
	SeedRetentionMinutes int    `gorm:"column:seed_retention_minutes"`
	LastPublishAt        string `gorm:"column:last_publish_at"`
}

// AutoSeedListQuery 定义自动发种列表的分页、筛选与搜索条件。
type AutoSeedListQuery struct {
	Page         int
	PageSize     int
	SourceSite   string
	Status       string
	ResourceType string
	DownloaderID string
	Search       string
	// RuleID 为「按规则筛选」条件，0 表示不筛选（前端「全部规则」）。
	RuleID int64
}

// AutoSeedRepository 负责自动发种规则和 RSS 种子记录的数据库读写。
// 参数/返回：依赖 Store 访问数据库，方法返回 error 表示失败原因。
// 失败场景：数据库未初始化、查询或写入失败时返回 error。
// 副作用：会写入 auto_seed_rules、auto_seed_items 表。
type AutoSeedRepository struct {
	store *Store
}

// NewAutoSeedRepository 创建自动发种仓储实例。
// 参数/返回：store 为数据库连接容器，返回可复用的仓储对象。
// 失败场景：无直接失败场景。
// 副作用：无副作用。
func NewAutoSeedRepository(store *Store) *AutoSeedRepository {
	return &AutoSeedRepository{store: store}
}

// ResourceInfoStore 返回复用同一数据库连接的资源信息库仓储。
//
// 用途：自动发种在请求 PTGen 之前先用资源信息库兜底（命中就不再抓），
// 抓到结果后也写回该表，避免同一部作品被多个种子反复请求豆瓣/财神节点。
// 参数/返回：仓储未初始化时返回 nil，调用方按「无缓存能力」继续走纯 PTGen。
// 失败场景：无。
// 副作用：无（仅包装已有的数据库连接）。
func (r *AutoSeedRepository) ResourceInfoStore() *MigrateRepository {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return NewMigrateRepository(r.store)
}

// CreateRule 新增一条自动发种规则并补齐默认时间字段。
func (r *AutoSeedRepository) CreateRule(rule *AutoSeedRule) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	now := time.Now().Format(PublishQueueTimeLayout)
	rule.CreatedAt = now
	rule.UpdatedAt = now
	if rule.PullIntervalMinutes <= 0 {
		rule.PullIntervalMinutes = 30
	}
	if rule.PublishIntervalMinutes < 0 {
		rule.PublishIntervalMinutes = 0
	}
	if rule.PublishConcurrency <= 0 {
		rule.PublishConcurrency = 1
	}
	if rule.SeedRetentionMinutes < 0 {
		rule.SeedRetentionMinutes = 0
	}
	if strings.TrimSpace(rule.NextRunAt) == "" {
		rule.NextRunAt = now
	}
	return r.store.DB.Table("auto_seed_rules").Create(rule).Error
}

// UpdateRule 更新一条自动发种规则的可编辑字段。
func (r *AutoSeedRepository) UpdateRule(rule *AutoSeedRule) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	rule.UpdatedAt = time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("auto_seed_rules").Where("id = ?", rule.ID).Updates(map[string]any{
		"name":                     rule.Name,
		"enabled":                  rule.Enabled,
		"paused_reason":            rule.PausedReason,
		"source_site":              rule.SourceSite,
		"rss_url":                  rule.RSSURL,
		"downloader_id":            rule.DownloaderID,
		"save_path":                rule.SavePath,
		"download_url":             rule.DownloadURL,
		"auto_pause":               rule.AutoPause,
		"auto_organize":            rule.AutoOrganize,
		"min_size_gb":              rule.MinSizeGB,
		"max_size_gb":              rule.MaxSizeGB,
		"only_free":                rule.OnlyFree,
		"allow_episode":            rule.AllowEpisode,
		"force_media_refresh":      rule.ForceMediaRefresh,
		"types_json":               rule.TypesJSON,
		"media_json":               rule.MediaJSON,
		"tags_json":                rule.TagsJSON,
		"target_sites_json":        rule.TargetSitesJSON,
		"pull_interval_minutes":    rule.PullIntervalMinutes,
		"publish_interval_minutes": rule.PublishIntervalMinutes,
		"publish_concurrency":      rule.PublishConcurrency,
		"seed_retention_minutes":   rule.SeedRetentionMinutes,
		"next_run_at":              rule.NextRunAt,
		"updated_at":               rule.UpdatedAt,
	}).Error
}

// DeleteRule 删除规则以及该规则下尚未发布的 RSS 记录。
// 已发布（published）与保种到期已清理（retained）的记录保留：前者是历史，后者还需要继续参与 RSS 去重。
// 删除前会把规则的保种时间快照到已发布记录上，规则没了之后保种清理仍能按快照执行。
func (r *AutoSeedRepository) DeleteRule(id int64) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	return r.store.DB.Transaction(func(tx *gorm.DB) error {
		rule := AutoSeedRule{}
		if err := tx.Table("auto_seed_rules").Where("id = ?", id).First(&rule).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("规则不存在")
			}
			return err
		}
		if rule.SeedRetentionMinutes > 0 {
			if err := tx.Table("auto_seed_items").
				Where("rule_id = ? AND status = ? AND retention_minutes = 0", id, AutoSeedItemStatusPublished).
				Update("retention_minutes", rule.SeedRetentionMinutes).Error; err != nil {
				return err
			}
		}
		if err := tx.Table("auto_seed_items").
			Where("rule_id = ? AND status NOT IN ?", id, []string{AutoSeedItemStatusPublished, AutoSeedItemStatusRetained}).
			Delete(&AutoSeedItem{}).Error; err != nil {
			return err
		}
		return tx.Table("auto_seed_rules").Where("id = ?", id).Delete(&AutoSeedRule{}).Error
	})
}

// GetRule 按 ID 查询自动发种规则。
func (r *AutoSeedRepository) GetRule(id int64) (*AutoSeedRule, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	row := AutoSeedRule{}
	if err := r.store.DB.Table("auto_seed_rules").Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// ListRules 返回全部自动发种规则，按最近创建倒序。
func (r *AutoSeedRepository) ListRules() ([]AutoSeedRule, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	rows := make([]AutoSeedRule, 0)
	if err := r.store.DB.Table("auto_seed_rules").Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// FindDueRules 查询到期且启用的 RSS 拉取规则。
func (r *AutoSeedRepository) FindDueRules(now time.Time) ([]AutoSeedRule, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	rows := make([]AutoSeedRule, 0)
	nowText := now.Format(PublishQueueTimeLayout)
	if err := r.store.DB.Table("auto_seed_rules").
		Where("enabled = ? AND next_run_at <= ?", true, nowText).
		Order("next_run_at ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// MarkRulePulled 更新规则的最近拉取时间、下次拉取时间和暂停原因。
func (r *AutoSeedRepository) MarkRulePulled(id int64, nextRunAt time.Time, pausedReason string, enabled bool) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("auto_seed_rules").Where("id = ?", id).Updates(map[string]any{
		"enabled":       enabled,
		"paused_reason": strings.TrimSpace(pausedReason),
		"last_run_at":   nowText,
		"next_run_at":   nextRunAt.Format(PublishQueueTimeLayout),
		"updated_at":    nowText,
	}).Error
}

// UpsertItem 按 rule_id + guid 幂等写入 RSS 种子记录。
func (r *AutoSeedRepository) UpsertItem(item *AutoSeedItem) (*AutoSeedItem, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, false, errors.New("auto seed repo is nil")
	}
	if item == nil {
		return nil, false, errors.New("item is nil")
	}
	existing := AutoSeedItem{}
	err := r.store.DB.Table("auto_seed_items").
		Where("rule_id = ? AND guid = ?", item.RuleID, item.GUID).
		Limit(1).
		Find(&existing).Error
	if err != nil {
		return nil, false, err
	}
	if existing.ID > 0 {
		return &existing, false, nil
	}
	now := time.Now().Format(PublishQueueTimeLayout)
	item.CreatedAt = now
	item.UpdatedAt = now
	if strings.TrimSpace(item.Status) == "" {
		item.Status = AutoSeedItemStatusPending
	}
	if err := r.store.DB.Table("auto_seed_items").Create(item).Error; err != nil {
		return nil, false, err
	}
	return item, true, nil
}

// RequeueEpisodeRejectedItems 把某规则下「因分集被拒」的记录恢复为待推送状态。
// 参数/返回：ruleID 为规则 ID；返回被恢复的行数。
// 失败场景：仓储未初始化或数据库更新失败时返回 error。
// 副作用：只改 status/reject_reason/next_retry_at/updated_at —— 保留已抓取的详情字段，
// 下一轮 RSS 会直接复用这些字段重新裁决（含重新推送下载器）。
//
// 为什么需要它：分集拦截现在只认规则开关，用户把 allow_episode 从关改开时，
// 之前被拦下的分集条目应当自动补进下载器，而不是让用户逐条手动推送。
func (r *AutoSeedRepository) RequeueEpisodeRejectedItems(ruleID int64) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("auto seed repo is nil")
	}
	if ruleID <= 0 {
		return 0, nil
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("auto_seed_items").
		Where("rule_id = ? AND status = ? AND reject_reason LIKE ?", ruleID, AutoSeedItemStatusRejected, "%分集不允许加入下载器%").
		Updates(map[string]any{
			"status":        AutoSeedItemStatusPending,
			"reject_reason": "",
			"next_retry_at": nil,
			"updated_at":    nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// ResetItemForRetry 将已存在的 RSS 记录恢复为待推送状态，并刷新本次 RSS 提供的基础字段。
// 参数/返回：item 必须带有已有记录 ID 和最新 RSS 字段；返回数据库更新错误。
// 失败场景：仓储未初始化、item 为空或数据库更新失败时返回 error。
// 副作用：会清空上次失败原因、下载器 hash 和推送时间，使后续流程重新抓详情并推送下载器。
func (r *AutoSeedRepository) ResetItemForRetry(item *AutoSeedItem) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	if item == nil || item.ID <= 0 {
		return errors.New("item is nil")
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", item.ID).Updates(map[string]any{
		"source_site":           item.SourceSite,
		"torrent_url":           item.TorrentURL,
		"detail_url":            item.DetailURL,
		"name":                  item.Name,
		"size_bytes":            item.SizeBytes,
		"resource_type":         item.ResourceType,
		"medium":                item.Medium,
		"tags_json":             item.TagsJSON,
		"status":                AutoSeedItemStatusPending,
		"reject_reason":         "",
		"publish_results_json":  "",
		"downloader_id":         item.DownloaderID,
		"downloader_hash":       "",
		"progress":              0,
		"downloaded":            false,
		"retained_at":           nil,
		"torrent_id":            item.TorrentID,
		"site_name":             item.SiteName,
		"pushed_at":             nil,
		"publish_attempts":      0,
		"next_retry_at":         nil,
		"screenshots_refreshed": false,
		"updated_at":            time.Now().Format(PublishQueueTimeLayout),
	}).Error
}

// CreateManualItem 写入用户手动添加的种子 URL。
func (r *AutoSeedRepository) CreateManualItem(item *AutoSeedItem) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	now := time.Now().Format(PublishQueueTimeLayout)
	item.CreatedAt = now
	item.UpdatedAt = now
	if strings.TrimSpace(item.Status) == "" {
		item.Status = AutoSeedItemStatusPending
	}
	return r.store.DB.Table("auto_seed_items").Create(item).Error
}

// ListItems 分页查询自动发种种子列表。
func (r *AutoSeedRepository) ListItems(query AutoSeedListQuery) ([]AutoSeedItem, int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, 0, errors.New("auto seed repo is nil")
	}
	if query.Page < 1 {
		query.Page = 1
	}
	if query.PageSize < 1 || query.PageSize > 200 {
		query.PageSize = 20
	}
	db := r.store.DB.Table("auto_seed_items")
	if value := strings.TrimSpace(query.SourceSite); value != "" {
		db = db.Where("source_site = ?", value)
	}
	if values := autoSeedStatusFilterValues(query.Status); len(values) > 1 {
		db = db.Where("status IN ?", values)
	} else if len(values) == 1 {
		db = db.Where("status = ?", values[0])
	}
	if value := strings.TrimSpace(query.ResourceType); value != "" {
		db = db.Where("resource_type = ?", value)
	}
	if value := strings.TrimSpace(query.DownloaderID); value != "" {
		db = db.Where("downloader_id = ?", value)
	}
	// 规则筛选：手动添加的条目 rule_id=0，只有明确指定规则时才过滤。
	if query.RuleID > 0 {
		db = db.Where("rule_id = ?", query.RuleID)
	}
	if value := strings.TrimSpace(query.Search); value != "" {
		like := "%" + value + "%"
		db = db.Where("(name LIKE ? OR torrent_url LIKE ? OR detail_url LIKE ?)", like, like, like)
	}
	total := int64(0)
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]AutoSeedItem, 0)
	offset := (query.Page - 1) * query.PageSize
	if err := db.Order("id DESC").Offset(offset).Limit(query.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func autoSeedStatusFilterValues(status string) []string {
	value := strings.TrimSpace(status)
	if value == "" {
		return nil
	}
	if value == AutoSeedItemStatusNotPushed {
		return []string{AutoSeedItemStatusPending, AutoSeedItemStatusRejected}
	}
	return []string{value}
}

// GetItem 按 ID 查询自动发种种子记录。
func (r *AutoSeedRepository) GetItem(id int64) (*AutoSeedItem, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	row := AutoSeedItem{}
	if err := r.store.DB.Table("auto_seed_items").Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// UpdateItemBasics 更新种子的人工整理字段。
func (r *AutoSeedRepository) UpdateItemBasics(item *AutoSeedItem) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	updates := map[string]any{
		"name":          item.Name,
		"subtitle":      item.Subtitle,
		"resource_type": item.ResourceType,
		"medium":        item.Medium,
		"tags_json":     item.TagsJSON,
		"torrent_id":    item.TorrentID,
		"site_name":     item.SiteName,
		"status":        item.Status,
		"organized_at":  item.OrganizedAt,
		"updated_at":    nowText,
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", item.ID).Updates(updates).Error
}

// UpdateItemFetchedDetails 回填自动抓取到的种子基础信息，不改变当前流程状态。
func (r *AutoSeedRepository) UpdateItemFetchedDetails(item *AutoSeedItem) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	if item == nil || item.ID <= 0 {
		return errors.New("item is nil")
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", item.ID).Updates(map[string]any{
		"name":          item.Name,
		"subtitle":      item.Subtitle,
		"detail_url":    item.DetailURL,
		"size_bytes":    item.SizeBytes,
		"resource_type": item.ResourceType,
		"medium":        item.Medium,
		"tags_json":     item.TagsJSON,
		"torrent_id":    item.TorrentID,
		"site_name":     item.SiteName,
		"updated_at":    time.Now().Format(PublishQueueTimeLayout),
	}).Error
}

// MarkItemPushed 更新种子推送下载器后的状态。
// 同时清空 retained_at：保种到期清理过的记录被手动重新推送后，应回到正常的推送生命周期。
// 重新进入流程时一并重置发布失败计数、重试时间与截图刷新标记，让新一轮发种可以重新刷图并立即尝试发布。
func (r *AutoSeedRepository) MarkItemPushed(id int64, downloaderID, downloaderHash, rejectReason string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	updates := map[string]any{
		"status":                AutoSeedItemStatusPushed,
		"downloader_hash":       strings.TrimSpace(downloaderHash),
		"reject_reason":         strings.TrimSpace(rejectReason),
		"pushed_at":             nowText,
		"retained_at":           nil,
		"publish_attempts":      0,
		"next_retry_at":         nil,
		"screenshots_refreshed": false,
		"updated_at":            nowText,
	}
	if value := strings.TrimSpace(downloaderID); value != "" {
		updates["downloader_id"] = value
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(updates).Error
}

// MarkItemRejected 标记种子未通过规则或推送失败。
func (r *AutoSeedRepository) MarkItemRejected(id int64, reason string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(map[string]any{
		"status":        AutoSeedItemStatusRejected,
		"reject_reason": strings.TrimSpace(reason),
		"updated_at":    time.Now().Format(PublishQueueTimeLayout),
	}).Error
}

// MarkItemRetained 把保种到期清理的记录标记为 retained，保留记录本身用于后续 RSS 去重。
// 参数/返回：id 为自动发种记录 ID；返回受影响行数与数据库错误。
// 失败场景：仓储未初始化、id 非法或更新失败时返回 error。
// 副作用：更新 auto_seed_items 的 status/retained_at/updated_at，不删除记录；downloader_hash 保留以便前端展示与手动重新推送。
func (r *AutoSeedRepository) MarkItemRetained(id int64) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("auto seed repo is nil")
	}
	if id <= 0 {
		return 0, errors.New("item id is invalid")
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(map[string]any{
		"status":      AutoSeedItemStatusRetained,
		"retained_at": nowText,
		"updated_at":  nowText,
	})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// MarkItemsRetainedByHashes 按下载器种子 hash 批量把自动发种记录标记为 retained。
// 参数/返回：hashes 为已从下载器删除的种子 hash（大小写不敏感）；返回被标记的记录数与数据库错误。
// 失败场景：仓储未初始化或更新失败时返回 error；hashes 为空时直接返回 0，不执行 SQL。
// 副作用：更新匹配到的 auto_seed_items 记录 status/retained_at/updated_at，不删除记录，downloader_hash 保留。
//
// 只标记「种子确实进过下载器」的记录（pushed/organized/published）：
// pending/rejected 表示尚未推送成功或等待重试，若一并标记会阻断后续重试，因此跳过。
func (r *AutoSeedRepository) MarkItemsRetainedByHashes(hashes []string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("auto seed repo is nil")
	}
	lowered := make([]string, 0, len(hashes))
	seen := map[string]struct{}{}
	for _, hash := range hashes {
		trimmed := strings.ToLower(strings.TrimSpace(hash))
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		lowered = append(lowered, trimmed)
	}
	if len(lowered) == 0 {
		return 0, nil
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("auto_seed_items").
		Where("LOWER(downloader_hash) IN ?", lowered).
		Where("status IN ?", []string{
			AutoSeedItemStatusPushed,
			AutoSeedItemStatusOrganized,
			AutoSeedItemStatusPublished,
		}).
		Updates(map[string]any{
			"status":      AutoSeedItemStatusRetained,
			"retained_at": nowText,
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// UpdateItemProgress 更新自动发种记录的下载进度。
func (r *AutoSeedRepository) UpdateItemProgress(id int64, progress float64, downloaded bool, hash string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	updates := map[string]any{
		"progress":   progress,
		"downloaded": downloaded,
		"updated_at": time.Now().Format(PublishQueueTimeLayout),
	}
	if strings.TrimSpace(hash) != "" {
		updates["downloader_hash"] = strings.TrimSpace(hash)
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(updates).Error
}

// UpdateItemDownloaderHash 回填下载器任务 hash，用于推送时未拿到 hash 的记录在发布前补全。
func (r *AutoSeedRepository) UpdateItemDownloaderHash(id int64, downloaderID, downloaderHash string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	updates := map[string]any{
		"updated_at": time.Now().Format(PublishQueueTimeLayout),
	}
	if value := strings.TrimSpace(downloaderID); value != "" {
		updates["downloader_id"] = value
	}
	if value := strings.TrimSpace(downloaderHash); value != "" {
		updates["downloader_hash"] = value
	}
	if len(updates) <= 1 {
		return nil
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(updates).Error
}

// MarkSeedParameterReviewed 将指定 (torrent_id, site_name) 的 seed_parameters 标记为已整理。
// 自动发种发布成功后调用，让种子列表里"源站数据状态"显示为绿色（已整理）。
func (r *AutoSeedRepository) MarkSeedParameterReviewed(torrentID, siteName string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("auto seed repo is nil")
	}
	torrentID = strings.TrimSpace(torrentID)
	siteName = strings.TrimSpace(siteName)
	if torrentID == "" || siteName == "" {
		return 0, nil
	}
	result := r.store.DB.Exec(
		"UPDATE seed_parameters SET is_reviewed = 1, updated_at = ? WHERE torrent_id = ? AND site_name = ?",
		time.Now().Format(PublishQueueTimeLayout), torrentID, siteName,
	)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// FindTorrentByDownloaderHash 按自动发种记录中的下载器 ID 和 hash 匹配 torrents 表路径。
func (r *AutoSeedRepository) FindTorrentByDownloaderHash(downloaderID, hash string) (AutoSeedTorrentRecord, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return AutoSeedTorrentRecord{}, errors.New("auto seed repo is nil")
	}
	downloaderID = strings.TrimSpace(downloaderID)
	hash = strings.TrimSpace(hash)
	if downloaderID == "" || hash == "" {
		return AutoSeedTorrentRecord{}, gorm.ErrRecordNotFound
	}
	row := AutoSeedTorrentRecord{}
	err := r.store.DB.Table("torrents").
		Select("hash, name, save_path, progress, downloader_id").
		Where("downloader_id = ? AND LOWER(hash) = ? AND (is_hidden = 0 OR is_hidden IS NULL)", downloaderID, strings.ToLower(hash)).
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return AutoSeedTorrentRecord{}, err
	}
	if strings.TrimSpace(row.Hash) == "" {
		return AutoSeedTorrentRecord{}, gorm.ErrRecordNotFound
	}
	return row, nil
}

// LatestTorrentSyncAt 返回某下载器最近一次种子同步的时间水位（torrents.last_seen 的最大值）。
// 参数/返回：downloaderID 不能为空；返回水位时间与是否存在，查询失败返回 error。
// 失败场景：仓储未初始化或查询失败时返回 error。
// 说明：同步是「全量快照」语义 —— 同一次同步给该下载器的所有行写同一个 last_seen，快照里缺失的
// hash 另外标 is_hidden。因此 max(last_seen) 就是「最近一次同步覆盖到的时刻」。自动发种判断
// 「种子是否已从下载器删除」必须先看这个水位：水位早于推送时间时，本地表里查不到只说明
// 「还没同步到」，不能当成删除（下载器同步间隔默认 30 分钟，远大于 10 分钟的宽限期）。
func (r *AutoSeedRepository) LatestTorrentSyncAt(downloaderID string) (time.Time, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return time.Time{}, false, errors.New("auto seed repo is nil")
	}
	downloaderID = strings.TrimSpace(downloaderID)
	if downloaderID == "" {
		return time.Time{}, false, nil
	}
	row := r.store.DB.Table("torrents").
		Select("MAX(last_seen) AS last_seen").
		Where("downloader_id = ?", downloaderID).
		Row()
	var raw any
	if err := row.Scan(&raw); err != nil {
		return time.Time{}, false, err
	}
	at, ok := torrentSyncWatermarkValue(raw)
	if !ok {
		return time.Time{}, false, nil
	}
	return at, true, nil
}

// torrentSyncWatermarkValue 把 MAX(last_seen) 的驱动返回值转成时间。
// 参数/返回：raw 为 database/sql 读出的任意值；返回时间与是否解析成功。
// 失败场景：nil、空串、无法解析的格式都返回 false。
// 说明：MySQL 的 DATETIME 直接给 time.Time，SQLite 的 TEXT 列给 string/[]byte，
// 所以两种来源都要认，不能只扫 *time.Time（那会在 SQLite 下报 unsupported Scan）。
func torrentSyncWatermarkValue(raw any) (time.Time, bool) {
	switch typed := raw.(type) {
	case time.Time:
		if typed.IsZero() {
			return time.Time{}, false
		}
		return typed, true
	case []byte:
		return parseTorrentSyncWatermarkText(string(typed))
	case string:
		return parseTorrentSyncWatermarkText(typed)
	default:
		return time.Time{}, false
	}
}

// parseTorrentSyncWatermarkText 解析 last_seen 的文本形式（SQLite 与部分驱动的字符串返回）。
func parseTorrentSyncWatermarkText(text string) (time.Time, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.EqualFold(trimmed, "NULL") {
		return time.Time{}, false
	}
	layouts := []string{
		PublishQueueTimeLayout,
		"2006-01-02 15:04:05.999999",
		time.RFC3339,
		time.RFC3339Nano,
	}
	for _, layout := range layouts {
		if at, err := time.ParseInLocation(layout, trimmed, time.Local); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// ListTorrentsByHashes 批量查询某下载器下指定 hash 的本地 torrents 记录，结果按小写 hash 索引。
// 参数/返回：downloaderID 不能为空；hashes 为空时返回空 map；返回 map[小写hash]记录。
// 失败场景：仓储未初始化或查询失败时返回 error。
// 说明：不再对 hash 列套 LOWER()，让 (downloader_id, hash) 主键可用；hash 列的排序规则是
// 大小写不敏感的，因此传小写 hash 也能命中大写存储值。
func (r *AutoSeedRepository) ListTorrentsByHashes(downloaderID string, hashes []string) (map[string]AutoSeedTorrentRecord, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	downloaderID = strings.TrimSpace(downloaderID)
	result := make(map[string]AutoSeedTorrentRecord, len(hashes))
	if downloaderID == "" || len(hashes) == 0 {
		return result, nil
	}
	keys := make([]string, 0, len(hashes))
	seen := make(map[string]struct{}, len(hashes))
	for _, raw := range hashes {
		hash := strings.ToLower(strings.TrimSpace(raw))
		if hash == "" {
			continue
		}
		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}
		keys = append(keys, hash)
	}
	if len(keys) == 0 {
		return result, nil
	}
	rows := make([]AutoSeedTorrentRecord, 0, len(keys))
	if err := r.store.DB.Table("torrents").
		Select("hash, name, save_path, progress, downloader_id").
		Where("downloader_id = ? AND hash IN ? AND (is_hidden = 0 OR is_hidden IS NULL)", downloaderID, keys).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		hash := strings.ToLower(strings.TrimSpace(row.Hash))
		if hash == "" {
			continue
		}
		result[hash] = row
	}
	// 兜底：MySQL 的 hash 列是大小写不敏感排序规则，上面一次就能命中；SQLite 是 BINARY 排序，
	// 遇到大小写不同的存储值要再按 LOWER 查一次（只查没命中的那几个，正常情况走不到）。
	missing := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, ok := result[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) == 0 {
		return result, nil
	}
	fallback := make([]AutoSeedTorrentRecord, 0, len(missing))
	if err := r.store.DB.Table("torrents").
		Select("hash, name, save_path, progress, downloader_id").
		Where("downloader_id = ? AND LOWER(hash) IN ? AND (is_hidden = 0 OR is_hidden IS NULL)", downloaderID, missing).
		Scan(&fallback).Error; err != nil {
		return nil, err
	}
	for _, row := range fallback {
		hash := strings.ToLower(strings.TrimSpace(row.Hash))
		if hash == "" {
			continue
		}
		result[hash] = row
	}
	return result, nil
}

// AutoSeedSeedParameterSummary 是自动发种列表回填所需的最小种子参数字段集。
// 说明：seed_parameters 的 statement/screenshots/mediainfo/douban 等大字段单行可达几十 KB，
// 列表页只需要标题/副标题/类型/媒介/标签，逐条 SELECT * 会把大字段整体拉一遍。
type AutoSeedSeedParameterSummary struct {
	TorrentID string `gorm:"column:torrent_id"`
	SiteName  string `gorm:"column:site_name"`
	Nickname  string `gorm:"column:nickname"`
	Title     string `gorm:"column:title"`
	Name      string `gorm:"column:name"`
	Subtitle  string `gorm:"column:subtitle"`
	Type      string `gorm:"column:type"`
	Medium    string `gorm:"column:medium"`
	Tags      string `gorm:"column:tags"`
}

// ListSeedParameterSummaries 批量查询种子参数精简字段，按 updated_at 倒序返回（最新的在前）。
// 参数/返回：torrentIDs 为种子 ID 列表，为空时返回空切片；返回按 torrent_id 可继续分组的行。
// 失败场景：仓储未初始化或查询失败时返回 error。
func (r *AutoSeedRepository) ListSeedParameterSummaries(torrentIDs []string) ([]AutoSeedSeedParameterSummary, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	result := make([]AutoSeedSeedParameterSummary, 0, len(torrentIDs))
	if len(torrentIDs) == 0 {
		return result, nil
	}
	keys := make([]string, 0, len(torrentIDs))
	seen := make(map[string]struct{}, len(torrentIDs))
	for _, raw := range torrentIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		keys = append(keys, id)
	}
	if len(keys) == 0 {
		return result, nil
	}
	if err := r.store.DB.Table("seed_parameters").
		Select("torrent_id, site_name, nickname, title, name, subtitle, type, medium, tags").
		Where("torrent_id IN ?", keys).
		Order("updated_at DESC").
		Scan(&result).Error; err != nil {
		return nil, err
	}
	return result, nil
}

// UpdateSeedParameterScreenshotsByTorrentIDAndSiteName 更新自动发种对应种子参数中的截图内容与审查状态。
// 参数/返回：reviewStatus 取 none/pending/confirmed，与「一种多站」抓取时的截图审查口径保持一致；
// 传空时按 none 处理。
// 失败场景：参数缺失或数据库更新失败时返回错误。
// 副作用：更新 seed_parameters 的 screenshots / screenshot_review_status / updated_at。
func (r *AutoSeedRepository) UpdateSeedParameterScreenshotsByTorrentIDAndSiteName(torrentID, siteName, screenshots, reviewStatus string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	torrentID = strings.TrimSpace(torrentID)
	siteName = strings.TrimSpace(siteName)
	screenshots = strings.TrimSpace(screenshots)
	if torrentID == "" || siteName == "" {
		return errors.New("torrentID or siteName is empty")
	}
	if strings.TrimSpace(reviewStatus) == "" {
		reviewStatus = "none"
	}
	lowered := strings.ToLower(siteName)
	return r.store.DB.Table("seed_parameters").
		Where("torrent_id = ? AND (LOWER(site_name) = ? OR LOWER(nickname) = ?)", torrentID, lowered, lowered).
		Updates(map[string]any{
			"screenshots":              screenshots,
			"screenshot_review_status": strings.TrimSpace(reviewStatus),
			"updated_at":               time.Now().Format(PublishQueueTimeLayout),
		}).Error
}

// UpdateSeedParameterFieldsByTorrentIDAndSiteName 按 (torrent_id, site_name) 回写种子参数的指定字段。
// 参数/返回：updates 为待写入的列值（调用方保证列名合法）；空 updates 直接返回 nil。
// 失败场景：torrentID/siteName 为空或数据库更新失败时返回错误。
// 副作用：更新 seed_parameters 指定列，并统一刷新 updated_at。
//
// 自动发种在「下载完成 → 发布」之间会重算标题、补 MediaInfo、补 PTGen 数据，
// 这些回写都只针对当前源站那一行，避免影响同一种子的其他站点记录。
func (r *AutoSeedRepository) UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName string, updates map[string]any) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	torrentID = strings.TrimSpace(torrentID)
	siteName = strings.TrimSpace(siteName)
	if torrentID == "" || siteName == "" {
		return errors.New("torrentID or siteName is empty")
	}
	if len(updates) == 0 {
		return nil
	}
	payload := make(map[string]any, len(updates)+1)
	for key, value := range updates {
		payload[key] = value
	}
	payload["updated_at"] = time.Now().Format(PublishQueueTimeLayout)
	lowered := strings.ToLower(siteName)
	return r.store.DB.Table("seed_parameters").
		Where("torrent_id = ? AND (LOWER(site_name) = ? OR LOWER(nickname) = ?)", torrentID, lowered, lowered).
		Updates(payload).Error
}

// MarkItemPublished 写入发布结果并标记为已发布。
// retentionMinutes 为发布时快照的规则保种时间（分钟），规则被删除后清理逻辑仍可据此执行。
// 发布成功会清空失败计数与重试时间，避免残留状态影响后续手动重发。
func (r *AutoSeedRepository) MarkItemPublished(id int64, resultsJSON string, retentionMinutes int) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	if retentionMinutes < 0 {
		retentionMinutes = 0
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(map[string]any{
		"status":               AutoSeedItemStatusPublished,
		"publish_results_json": strings.TrimSpace(resultsJSON),
		"reject_reason":        "",
		"published_at":         nowText,
		"retention_minutes":    retentionMinutes,
		"publish_attempts":     0,
		"next_retry_at":        nil,
		"updated_at":           nowText,
	}).Error
}

// MarkItemPublishRetry 记录一次发布入队失败，并设置下次允许自动重试的时间。
// 参数/返回：attempts 为累计失败次数，nextRetryAt 为下次可重试时间，reason 为展示给用户的原因。
// 失败场景：仓储未初始化或数据库更新失败。
// 副作用：更新发布结果、原因、失败计数、重试时间与更新时间，不改动 status。
func (r *AutoSeedRepository) MarkItemPublishRetry(id int64, attempts int, nextRetryAt time.Time, resultsJSON, reason string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	if attempts < 0 {
		attempts = 0
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	updates := map[string]any{
		"publish_results_json": strings.TrimSpace(resultsJSON),
		"reject_reason":        strings.TrimSpace(reason),
		"publish_attempts":     attempts,
		"updated_at":           nowText,
	}
	if nextRetryAt.IsZero() {
		updates["next_retry_at"] = nil
	} else {
		updates["next_retry_at"] = nextRetryAt.Format(PublishQueueTimeLayout)
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(updates).Error
}

// MarkItemScreenshotsRefreshed 标记本次发种流程已完成截图刷新。
// 用于避免发布失败重试时重复生成并上传截图（NovaHD/DStudio 源站每次都会强制重刷）。
func (r *AutoSeedRepository) MarkItemScreenshotsRefreshed(id int64) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(map[string]any{
		"screenshots_refreshed": true,
		"updated_at":            time.Now().Format(PublishQueueTimeLayout),
	}).Error
}

// UpdateItemPublishFeedback 回写发布队列反馈，不改变自动发种记录的流程状态。
// 参数/返回：id 为自动发种记录主键，resultsJSON 为各目标站点的结果，reason 为未成功入队原因。
// 失败场景：仓储未初始化或数据库更新失败时返回错误。
// 副作用：更新 auto_seed_items 的发布结果、原因与更新时间。
func (r *AutoSeedRepository) UpdateItemPublishFeedback(id int64, resultsJSON, reason string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("auto seed repo is nil")
	}
	return r.store.DB.Table("auto_seed_items").Where("id = ?", id).Updates(map[string]any{
		"publish_results_json": strings.TrimSpace(resultsJSON),
		"reject_reason":        strings.TrimSpace(reason),
		"updated_at":           time.Now().Format(PublishQueueTimeLayout),
	}).Error
}

// GetSeedParameter 查询自动抓取后写入的种子参数记录。
func (r *AutoSeedRepository) GetSeedParameter(torrentID, siteName string) (map[string]any, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	row := map[string]any{}
	err := r.store.DB.Table("seed_parameters").
		Where("torrent_id = ? AND (site_name = ? OR nickname = ?)", strings.TrimSpace(torrentID), strings.TrimSpace(siteName), strings.TrimSpace(siteName)).
		Order("updated_at DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if len(row) == 0 {
		lowered := strings.ToLower(strings.TrimSpace(siteName))
		if lowered != "" {
			err = r.store.DB.Table("seed_parameters").
				Where("torrent_id = ? AND (LOWER(site_name) = ? OR LOWER(nickname) = ?)", strings.TrimSpace(torrentID), lowered, lowered).
				Order("updated_at DESC").
				Limit(1).
				Scan(&row).Error
			if err != nil {
				return nil, err
			}
		}
	}
	if len(row) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return row, nil
}

// DeleteItems 删除自动发种种子记录。
func (r *AutoSeedRepository) DeleteItems(ids []int64) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("auto seed repo is nil")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := r.store.DB.Table("auto_seed_items").Where("id IN ?", ids).Delete(&AutoSeedItem{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// ListRetentionCandidates 查询已发布且配置了保种时间的自动发种记录，用于后台到期清理。
func (r *AutoSeedRepository) ListRetentionCandidates(limit int) ([]AutoSeedRetentionCandidate, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	// MySQL/PostgreSQL 中 last_publish_at 为日期类型，与空串比较/作为默认值会触发 1525 错误，仅 SQLite(TEXT) 保留空串写法。
	lastPublishAtSelect := "sp.last_publish_at AS last_publish_at"
	lastPublishAtNonEmpty := ""
	if r.store.DBType == "sqlite" {
		lastPublishAtSelect = "COALESCE(sp.last_publish_at, '') AS last_publish_at"
		lastPublishAtNonEmpty = "\n\t\t\t  AND last_publish_at <> ''"
	}
	rows := make([]AutoSeedRetentionCandidate, 0)
	// 保种时间优先用发布时快照到 auto_seed_items.retention_minutes，其次回退到规则当前值。
	// 用 LEFT JOIN：规则被删除后，已发布记录仍要能按快照继续清理，否则文件会永久留在下载器里。
	retentionExpr := "COALESCE(NULLIF(i.retention_minutes, 0), r.seed_retention_minutes, 0)"
	err := r.store.DB.Table("auto_seed_items AS i").
		Select("i.*, "+retentionExpr+" AS seed_retention_minutes, "+lastPublishAtSelect).
		Joins("LEFT JOIN auto_seed_rules AS r ON r.id = i.rule_id").
		Joins(`LEFT JOIN (
			SELECT hash, MAX(last_publish_at) AS last_publish_at
			FROM seed_parameters
			WHERE hash IS NOT NULL
			  AND hash <> ''
			  AND last_publish_at IS NOT NULL`+lastPublishAtNonEmpty+`
			GROUP BY hash
		) AS sp ON LOWER(TRIM(sp.hash)) = LOWER(TRIM(i.downloader_hash))`).
		Where("i.status = ?", AutoSeedItemStatusPublished).
		Where(retentionExpr + " > 0").
		Where("i.downloader_id <> ''").
		Order("COALESCE(sp.last_publish_at, i.published_at) ASC, i.id ASC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// ListProgressItems 查询下载器进度页所需的全部自动发种记录。
func (r *AutoSeedRepository) ListProgressItems(downloaderID string) ([]AutoSeedItem, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	db := r.store.DB.Table("auto_seed_items")
	if strings.TrimSpace(downloaderID) != "" {
		db = db.Where("downloader_id = ?", strings.TrimSpace(downloaderID))
	}
	rows := make([]AutoSeedItem, 0)
	if err := db.Order("updated_at DESC, id DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListProgressSyncItems 查询需要同步下载进度的记录。
// 参数/返回：downloaderID 为空表示不限下载器；返回仍在流程中的记录。
// 失败场景：数据库未初始化或查询失败时返回 error。
// 副作用：无，仅查询。
//
// 只取 pending/pushed/organized：published（已发完）、retained（保种已清理）、rejected（已拒绝）
// 都不会再推进，同步它们的进度只会白白调用下载器并回写数据库。
// 没有配置任何规则时这张表通常只剩 published/retained，于是整轮同步不产生任何下载器请求。
func (r *AutoSeedRepository) ListProgressSyncItems(downloaderID string) ([]AutoSeedItem, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	db := r.store.DB.Table("auto_seed_items").
		Where("status IN ?", []string{
			AutoSeedItemStatusPending,
			AutoSeedItemStatusPushed,
			AutoSeedItemStatusOrganized,
		})
	if strings.TrimSpace(downloaderID) != "" {
		db = db.Where("downloader_id = ?", strings.TrimSpace(downloaderID))
	}
	rows := make([]AutoSeedItem, 0)
	if err := db.Order("updated_at DESC, id DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// GetSiteSpeedLimit 按站点昵称查询 sites 表中的 speed_limit（MB/s），未找到返回 0。
func (r *AutoSeedRepository) GetSiteSpeedLimit(nickname string) int {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0
	}
	nickname = strings.TrimSpace(nickname)
	if nickname == "" {
		return 0
	}
	var limit int
	err := r.store.DB.Table("sites").
		Select("speed_limit").
		Where("nickname = ? OR site = ?", nickname, nickname).
		Order("id DESC").
		Limit(1).
		Scan(&limit).Error
	if err != nil {
		return 0
	}
	return limit
}

// FindPublishLogsForItems 查询指定种子集合的最新发布日志，用于聚合发布结果。
func (r *AutoSeedRepository) FindPublishLogsForItems(items []AutoSeedItem) ([]PublishLogEntry, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("auto seed repo is nil")
	}
	keys := make([]string, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.TorrentID) != "" {
			keys = append(keys, strings.TrimSpace(item.TorrentID))
		}
	}
	if len(keys) == 0 {
		return []PublishLogEntry{}, nil
	}
	rows := make([]PublishLogEntry, 0)
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Where("scene = ? AND torrent_id IN ?", "auto_seed", keys).
		Order("id DESC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询自动发种发布日志失败: %w", err)
	}
	return rows, nil
}
