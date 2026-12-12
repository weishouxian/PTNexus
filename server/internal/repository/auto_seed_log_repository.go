package repository

import (
	"strings"
	"time"

	"gorm.io/gorm"
)

// 自动发种日志的阶段取值（前端按此做筛选与着色）。
const (
	// AutoSeedLogStageProgress 进度同步：资源下载进度达到 100%。
	AutoSeedLogStageProgress = "progress"
	// AutoSeedLogStageScreenshot 资源截图生成与上传。
	AutoSeedLogStageScreenshot = "screenshot"
	// AutoSeedLogStageMediainfo 资源 MediaInfo 获取。
	AutoSeedLogStageMediainfo = "mediainfo"
	// AutoSeedLogStagePTGen 资源 PTGen（海报/简介/年份）获取。
	AutoSeedLogStagePTGen = "ptgen"
	// AutoSeedLogStagePublish 向目标站点发种（入队）。
	AutoSeedLogStagePublish = "publish"
	// AutoSeedLogStageDone 资源在所有目标站点发布完毕。
	AutoSeedLogStageDone = "done"
	// AutoSeedLogStagePull 规则 RSS 拉取：拉取结果、跳过原因、加入下载器。
	AutoSeedLogStagePull = "pull"
	// AutoSeedLogStageRetention 保种到期清理（自动删种）：删除了什么、跳过了什么、为什么跳过。
	AutoSeedLogStageRetention = "retention"
)

// 自动发种日志的结果取值。
const (
	AutoSeedLogStatusSuccess = "success"
	AutoSeedLogStatusFailed  = "failed"
	AutoSeedLogStatusInfo    = "info"
)

// AutoSeedLog 表示自动发种流程中的一条事件日志。
// 参数/返回：字段直接映射 auto_seed_logs 表；ItemID 关联 auto_seed_items.id（手工记录可能为 0）。
// 失败场景：无。
// 副作用：无。
type AutoSeedLog struct {
	ID         int64  `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	ItemID     int64  `json:"item_id" gorm:"column:item_id;index:idx_auto_seed_logs_item"`
	TorrentID  string `json:"torrent_id" gorm:"column:torrent_id;size:255"`
	Name       string `json:"name" gorm:"column:name;type:text"`
	SourceSite string `json:"source_site" gorm:"column:source_site;size:255"`
	// DownloaderID 为事件所属下载器：前端「自动发种日志」按全局下载器筛选时依赖它。
	// RSS 拉取事件取自规则，其余事件取自对应自动发种记录；历史上的旧日志该列为空。
	DownloaderID string `json:"downloader_id" gorm:"column:downloader_id;size:64;index:idx_auto_seed_logs_downloader"`
	// Stage 为流程阶段（pull/progress/screenshot/mediainfo/ptgen/publish/done）。
	Stage string `json:"stage" gorm:"column:stage;size:32;index:idx_auto_seed_logs_stage"`
	// Status 为结果（success/failed/info）。
	Status    string `json:"status" gorm:"column:status;size:32;index:idx_auto_seed_logs_status"`
	Message   string `json:"message" gorm:"column:message;type:text"`
	CreatedAt string `json:"created_at" gorm:"column:created_at;size:32;index:idx_auto_seed_logs_created"`
}

// TableName 固定自动发种日志表名。
func (AutoSeedLog) TableName() string { return "auto_seed_logs" }

// AutoSeedLogQuery 定义自动发种日志列表的筛选条件。
type AutoSeedLogQuery struct {
	Page     int
	PageSize int
	Stage    string
	Status   string
	Search   string
	// ItemID > 0 时只返回该自动发种记录（种子）的日志，供列表页「日志」按钮跳转过滤使用。
	ItemID int64
	// DownloaderID 非空时只返回该下载器的日志（前端跟随顶部全局下载器选择）。
	DownloaderID string
}

// AutoSeedLogRepository 封装自动发种日志的写入与查询。
// 参数/返回：依赖 Store 访问数据库，方法返回 error 表示失败原因。
// 失败场景：数据库未初始化或执行失败时返回 error。
// 副作用：会写入/读取 auto_seed_logs 表。
type AutoSeedLogRepository struct {
	store *Store
}

// NewAutoSeedLogRepository 创建自动发种日志仓储实例。
func NewAutoSeedLogRepository(store *Store) *AutoSeedLogRepository {
	return &AutoSeedLogRepository{store: store}
}

// Migrate 确保 auto_seed_logs 表存在（列结构由 GORM 推导，sqlite/mysql/postgres 通用）。
func (r *AutoSeedLogRepository) Migrate() error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.AutoMigrate(&AutoSeedLog{})
}

// Add 写入一条自动发种日志。
// 参数/返回：record 为待写入日志；CreatedAt 为空时自动补当前时间；返回写入错误。
// 失败场景：仓储未初始化、消息为空或数据库写入失败。
// 副作用：向 auto_seed_logs 追加一行。
func (r *AutoSeedLogRepository) Add(record AutoSeedLog) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	record.Message = strings.TrimSpace(record.Message)
	if record.Message == "" {
		return nil
	}
	record.Stage = strings.TrimSpace(record.Stage)
	record.Status = strings.TrimSpace(record.Status)
	if record.Status == "" {
		record.Status = AutoSeedLogStatusInfo
	}
	if strings.TrimSpace(record.CreatedAt) == "" {
		record.CreatedAt = time.Now().In(DatabaseTimeZone).Format(PublishQueueTimeLayout)
	}
	return r.store.DB.Create(&record).Error
}

// List 按筛选条件分页返回自动发种日志（时间倒序）与总数。
// 参数/返回：query 为筛选条件；返回日志列表与总数。
// 失败场景：数据库查询失败。
// 副作用：只读数据库。
func (r *AutoSeedLogRepository) List(query AutoSeedLogQuery) ([]AutoSeedLog, int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return []AutoSeedLog{}, 0, nil
	}
	page := query.Page
	if page <= 0 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}

	db := r.store.DB.Model(&AutoSeedLog{})
	if query.ItemID > 0 {
		db = db.Where("item_id = ?", query.ItemID)
	}
	if stage := strings.TrimSpace(query.Stage); stage != "" {
		db = db.Where("stage = ?", stage)
	}
	if status := strings.TrimSpace(query.Status); status != "" {
		db = db.Where("status = ?", status)
	}
	if downloaderID := strings.TrimSpace(query.DownloaderID); downloaderID != "" {
		db = db.Where("downloader_id = ?", downloaderID)
	}
	if keyword := strings.TrimSpace(query.Search); keyword != "" {
		like := "%" + keyword + "%"
		db = db.Where("message LIKE ? OR name LIKE ? OR torrent_id LIKE ?", like, like, like)
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]AutoSeedLog, 0, pageSize)
	err := db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error
	return rows, total, err
}

// Trim 只保留最近 keep 条日志，避免日志表无限增长。
// 参数/返回：keep 为保留条数（<=0 或超过 100000 时按 20000 处理）；返回删除行数。
// 失败场景：数据库执行失败时返回错误，调用方忽略即可（不影响主流程）。
// 副作用：删除 auto_seed_logs 中的旧记录。
func (r *AutoSeedLogRepository) Trim(keep int) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, nil
	}
	if keep <= 0 || keep > 100000 {
		keep = 20000
	}
	// 先定位保留边界 id：日志只追加不修改，按 id 倒序截断即可。
	var boundaryID int64
	err := r.store.DB.Model(&AutoSeedLog{}).
		Select("id").
		Order("id DESC").
		Offset(keep - 1).
		Limit(1).
		Scan(&boundaryID).Error
	if err != nil || boundaryID <= 0 {
		return 0, err
	}
	result := r.store.DB.Where("id < ?", boundaryID).Delete(&AutoSeedLog{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// Clear 清空全部自动发种日志，返回删除行数。
// 参数/返回：无参数；返回受影响行数。
// 失败场景：数据库执行失败。
// 副作用：清空 auto_seed_logs 表。
func (r *AutoSeedLogRepository) Clear() (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, nil
	}
	// GORM 默认拒绝无条件的全表删除，这里显式放开。
	result := r.store.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&AutoSeedLog{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
