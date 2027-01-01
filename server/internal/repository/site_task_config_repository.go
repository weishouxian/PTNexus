package repository

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// 任务计划的重试默认值：新计划与历史数据都按这一套口径补默认。
const (
	// DefaultTaskRetryIntervalMinutes 是领取失败后的默认重试间隔（分钟）。
	DefaultTaskRetryIntervalMinutes = 5
	// DefaultTaskRetryMax 是领取失败后的默认重试次数（0 表示不重试）。
	DefaultTaskRetryMax = 3
)

// SiteTaskConfig 表示「单个站点 + 单个任务」的自动领取计划。
// 参数/返回：字段一一映射 site_task_configs 表，(site_code, task_id) 唯一。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅承载数据。
//
// 设计要点（与站点级配置的区别）：
//   - 计划挂在任务上而不是站点上：同一站点里不同任务的节奏可以完全不同，
//     站点一行存不下多套基准时间；
//   - 仍然存「基准时间 + 已跑轮次」而不是只存 next_run_at，
//     因为用户口径是第 k 次 = 基准 + k × (间隔 + 延后)，延后逐轮累计（见 sitetask/schedule.go）。
type SiteTaskConfig struct {
	ID       int64  `json:"id" gorm:"column:id;primaryKey"`
	SiteCode string `json:"site_code" gorm:"column:site_code;size:64;uniqueIndex:idx_site_task"`
	Nickname string `json:"nickname" gorm:"column:nickname;size:128"`
	BaseURL  string `json:"base_url" gorm:"column:base_url;size:255"`
	// TaskID 是站点侧的任务标识（表单声明的 id / data-id），同一站内唯一。
	TaskID   string `json:"task_id" gorm:"column:task_id;size:64;uniqueIndex:idx_site_task"`
	TaskName string `json:"task_name" gorm:"column:task_name;size:255"`

	Enabled bool `json:"enabled" gorm:"column:enabled"`
	// FirstRunAt 是用户设置的基准时间（"2006-01-02 15:04:05"，按 Asia/Shanghai 解释）。
	FirstRunAt    string `json:"first_run_at" gorm:"column:first_run_at;size:32"`
	IntervalValue int    `json:"interval_value" gorm:"column:interval_value"`
	// IntervalUnit 只允许 day / hour。
	IntervalUnit string `json:"interval_unit" gorm:"column:interval_unit;size:8"`
	DelayMinutes int    `json:"delay_minutes" gorm:"column:delay_minutes"`
	// RunsDone 是已经跑过的轮次（k），下次执行 = FirstRunAt + (RunsDone+1) × (间隔 + 延后)。
	RunsDone  int    `json:"runs_done" gorm:"column:runs_done"`
	NextRunAt string `json:"next_run_at" gorm:"column:next_run_at;size:32"`

	// RetryIntervalMinutes / RetryMax 是「领取失败」后的重试策略：
	// 失败不再等一整个间隔，而是隔 RetryIntervalMinutes 分钟再试，最多连续 RetryMax 次。
	// RetryMax = 0 表示不重试（失败直接回到正常间隔）。
	RetryIntervalMinutes int `json:"retry_interval_minutes" gorm:"column:retry_interval_minutes"`
	RetryMax             int `json:"retry_max" gorm:"column:retry_max"`
	// RetryCount 是当前这一轮已经重试的次数，成功/跳过/重试用尽后清零。
	RetryCount int `json:"retry_count" gorm:"column:retry_count"`

	// LastRunAt / LastStatus / LastMessage 记录最近一次执行结论（ok / fail / skip）。
	LastRunAt   string `json:"last_run_at" gorm:"column:last_run_at;size:32"`
	LastStatus  string `json:"last_status" gorm:"column:last_status;size:16"`
	LastMessage string `json:"last_message" gorm:"column:last_message;size:512"`
	LastClaimed int    `json:"last_claimed" gorm:"column:last_claimed"`

	CreatedAt string `json:"created_at" gorm:"column:created_at;size:32"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at;size:32"`
}

func (SiteTaskConfig) TableName() string { return "site_task_configs" }

// SiteTaskLog 是一次任务执行的结果记录（每次执行一行）。
type SiteTaskLog struct {
	ID       int64  `json:"id" gorm:"column:id;primaryKey"`
	SiteCode string `json:"site_code" gorm:"column:site_code;size:64;index"`
	Nickname string `json:"nickname" gorm:"column:nickname;size:128"`
	TaskID   string `json:"task_id" gorm:"column:task_id;size:64;index"`
	TaskName string `json:"task_name" gorm:"column:task_name;size:255"`
	// TriggerType 记录触发方式：schedule 定时 / manual 手动。
	TriggerType string `json:"trigger_type" gorm:"column:trigger_type;size:16"`
	// Status 为 success / fail / skip。
	Status string `json:"status" gorm:"column:status;size:16;index"`
	// Message 是给用户看的一句话结论（失败原因、跳过原因、领取结果）。
	Message string `json:"message" gorm:"column:message;size:1024"`
	Claimed int    `json:"claimed" gorm:"column:claimed"`

	CreatedAt string `json:"created_at" gorm:"column:created_at;size:32;index"`
}

func (SiteTaskLog) TableName() string { return "site_task_logs" }

// SiteTaskLogQuery 是执行日志的查询条件（全部字段可选）。
type SiteTaskLogQuery struct {
	SiteCode string
	TaskID   string
	// ExcludeTaskID 非空时排除该任务类型的日志（执行日志页不展示签到记录）。
	ExcludeTaskID string
	// ExcludeTaskKeepStatus 与 ExcludeTaskID 配合：排除该任务时保留这个状态的记录，
	// 其余状态仍隐藏（执行日志页只展示签到失败，成功/跳过不展示）。
	ExcludeTaskKeepStatus string
	Status                string
	Keyword               string
	From                  string
	To                    string
	Page                  int
	PageSize              int
}

// SiteTaskLogPage 是日志分页结果。
type SiteTaskLogPage struct {
	Items    []SiteTaskLog `json:"items"`
	Total    int64         `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"page_size"`
}

// SiteTaskConfigRepository 封装任务级自动领取计划与执行日志的读写。
type SiteTaskConfigRepository struct {
	store *Store
}

// NewSiteTaskConfigRepository 创建任务级计划仓库。
func NewSiteTaskConfigRepository(store *Store) *SiteTaskConfigRepository {
	return &SiteTaskConfigRepository{store: store}
}

// Migrate 确保 site_task_configs / site_task_logs 两张表存在。
func (r *SiteTaskConfigRepository) Migrate() error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	if err := r.store.DB.AutoMigrate(&SiteTaskConfig{}); err != nil {
		return err
	}
	// 历史计划没有重试配置：AutoMigrate 新加的列在 MySQL 上是 NULL（不是 0），
	// 而 Go 侧这三个字段是 int，扫到 NULL 会直接报错，所以必须先补值再让业务读。
	// 判定条件同时覆盖 NULL 与 0：老版本没有这两列，0 只可能来自旧数据 /
	// 从未保存过的行（新版保存一定会写 retry_interval_minutes）。
	if err := r.store.DB.Model(&SiteTaskConfig{}).
		Where("(retry_interval_minutes IS NULL OR retry_interval_minutes = ?) AND (retry_max IS NULL OR retry_max = ?)", 0, 0).
		Updates(map[string]any{
			"retry_interval_minutes": DefaultTaskRetryIntervalMinutes,
			"retry_max":              DefaultTaskRetryMax,
			"retry_count":            0,
		}).Error; err != nil {
		return err
	}
	// 只补 retry_count：两列本身已正确、计数却为 NULL 的行（中途升级的库）。
	if err := r.store.DB.Model(&SiteTaskConfig{}).
		Where("retry_count IS NULL").
		Update("retry_count", 0).Error; err != nil {
		return err
	}
	return r.store.DB.AutoMigrate(&SiteTaskLog{})
}

func (r *SiteTaskConfigRepository) ready() bool {
	return r != nil && r.store != nil && r.store.DB != nil
}

// List 返回全部任务计划（按站点昵称、任务名排序）。
func (r *SiteTaskConfigRepository) List() ([]SiteTaskConfig, error) {
	if !r.ready() {
		return nil, nil
	}
	var items []SiteTaskConfig
	err := r.store.DB.Order("nickname ASC").Order("task_name ASC").Find(&items).Error
	return items, err
}

// ListEnabled 返回已启用的任务计划（调度器用）。
func (r *SiteTaskConfigRepository) ListEnabled() ([]SiteTaskConfig, error) {
	if !r.ready() {
		return nil, nil
	}
	var items []SiteTaskConfig
	err := r.store.DB.Where("enabled = ?", true).Order("next_run_at ASC").Find(&items).Error
	return items, err
}

// Get 按站点代码 + 任务 id 取单条计划，不存在时返回空结构且 err 为 nil。
func (r *SiteTaskConfigRepository) Get(siteCode, taskID string) (SiteTaskConfig, error) {
	if !r.ready() {
		return SiteTaskConfig{}, nil
	}
	var item SiteTaskConfig
	err := r.store.DB.
		Where("site_code = ? AND task_id = ?", strings.TrimSpace(siteCode), strings.TrimSpace(taskID)).
		First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SiteTaskConfig{}, nil
		}
		return SiteTaskConfig{}, err
	}
	return item, nil
}

// Save 按 (site_code, task_id) 覆盖写入整条计划（不存在则新建）。
// 参数/返回：item 的 SiteCode 与 TaskID 必须非空；返回 error 表示写库失败。
// 失败场景：数据库未初始化、关键字段为空、写入失败。
// 副作用：新增或更新 site_task_configs 一行。
//
// 说明：调用方负责先读出旧值再改需要的字段，这里不做「空值不覆盖」的合并。
func (r *SiteTaskConfigRepository) Save(item SiteTaskConfig) error {
	if !r.ready() {
		return nil
	}
	code := strings.TrimSpace(item.SiteCode)
	taskID := strings.TrimSpace(item.TaskID)
	if code == "" || taskID == "" {
		return errors.New("站点代码与任务标识不能为空")
	}
	item.SiteCode = code
	item.TaskID = taskID
	now := time.Now().In(DatabaseTimeZone).Format("2006-01-02 15:04:05")
	item.UpdatedAt = now

	existing, err := r.Get(code, taskID)
	if err != nil {
		return err
	}
	if existing.ID > 0 {
		item.ID = existing.ID
		if item.CreatedAt == "" {
			item.CreatedAt = existing.CreatedAt
		}
		return r.store.DB.Save(&item).Error
	}
	if item.CreatedAt == "" {
		item.CreatedAt = now
	}
	return r.store.DB.Create(&item).Error
}

// Delete 删除单条任务计划（站点被删或任务已下架时清理）。
func (r *SiteTaskConfigRepository) Delete(siteCode, taskID string) error {
	if !r.ready() {
		return nil
	}
	return r.store.DB.
		Where("site_code = ? AND task_id = ?", strings.TrimSpace(siteCode), strings.TrimSpace(taskID)).
		Delete(&SiteTaskConfig{}).Error
}

// DeleteBySite 删除某站点的全部任务计划。
func (r *SiteTaskConfigRepository) DeleteBySite(siteCode string) error {
	if !r.ready() {
		return nil
	}
	return r.store.DB.Where("site_code = ?", strings.TrimSpace(siteCode)).Delete(&SiteTaskConfig{}).Error
}

// InsertLog 追加一条执行日志。
func (r *SiteTaskConfigRepository) InsertLog(log SiteTaskLog) error {
	if !r.ready() {
		return nil
	}
	if strings.TrimSpace(log.CreatedAt) == "" {
		log.CreatedAt = time.Now().In(DatabaseTimeZone).Format("2006-01-02 15:04:05")
	}
	return r.store.DB.Create(&log).Error
}

// QueryLogs 按条件分页查询执行日志（时间倒序）。
func (r *SiteTaskConfigRepository) QueryLogs(query SiteTaskLogQuery) (SiteTaskLogPage, error) {
	page := SiteTaskLogPage{Page: query.Page, PageSize: query.PageSize, Items: []SiteTaskLog{}}
	if !r.ready() {
		return page, nil
	}
	if page.Page < 1 {
		page.Page = 1
	}
	if page.PageSize < 1 {
		page.PageSize = 20
	}
	if page.PageSize > 200 {
		page.PageSize = 200
	}

	build := func() *gorm.DB {
		return r.applyLogFilter(r.store.DB.Model(&SiteTaskLog{}), query)
	}

	if err := build().Count(&page.Total).Error; err != nil {
		return page, err
	}
	err := build().
		Order("created_at DESC").
		Order("id DESC").
		Limit(page.PageSize).
		Offset((page.Page - 1) * page.PageSize).
		Find(&page.Items).Error
	if page.Items == nil {
		page.Items = []SiteTaskLog{}
	}
	return page, err
}

// ListLogsBetween 返回指定任务在时间区间内的全部执行日志（按时间升序，不分页）。
// 参数/返回：taskID 为空表示不按任务过滤；from/to 为 "YYYY-MM-DD HH:mm:ss"。
// 失败场景：数据库未初始化返回空列表。
// 副作用：无（只读）。
//
// 为什么要单独一个方法：签到日汇总要「当天全部站点的记录」，
// 而 QueryLogs 有分页上限（200），站点多、失败重试多时会被截断，汇总就不准了。
func (r *SiteTaskConfigRepository) ListLogsBetween(taskID, from, to string) ([]SiteTaskLog, error) {
	if !r.ready() {
		return nil, nil
	}
	tx := r.store.DB.Where("created_at >= ? AND created_at <= ?", from, to)
	if trimmed := strings.TrimSpace(taskID); trimmed != "" {
		tx = tx.Where("task_id = ?", trimmed)
	}
	var items []SiteTaskLog
	err := tx.Order("created_at ASC").Order("id ASC").Find(&items).Error
	return items, err
}

// applyLogFilter 把查询条件套到日志表上（分页查询与清空共用同一套条件）。
// 参数/返回：tx 为起始查询，query 为条件；返回套好条件的查询。
// 失败场景：无。
// 副作用：无。
func (r *SiteTaskConfigRepository) applyLogFilter(tx *gorm.DB, query SiteTaskLogQuery) *gorm.DB {
	if code := strings.TrimSpace(query.SiteCode); code != "" {
		tx = tx.Where("site_code = ?", code)
	}
	if taskID := strings.TrimSpace(query.TaskID); taskID != "" {
		tx = tx.Where("task_id = ?", taskID)
	}
	if excluded := strings.TrimSpace(query.ExcludeTaskID); excluded != "" {
		if keep := strings.TrimSpace(query.ExcludeTaskKeepStatus); keep != "" {
			// 只隐藏该任务的其它状态，保留 keep（用 COALESCE 兜住 status 为 NULL 的行）。
			tx = tx.Where("NOT (task_id = ? AND COALESCE(status, '') <> ?)", excluded, keep)
		} else {
			tx = tx.Where("task_id <> ?", excluded)
		}
	}
	if status := strings.TrimSpace(query.Status); status != "" {
		tx = tx.Where("status = ?", status)
	}
	if keyword := strings.TrimSpace(query.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(task_name LIKE ? OR nickname LIKE ? OR message LIKE ?)", like, like, like)
	}
	// 时间是 "YYYY-MM-DD HH:mm:ss" 定长字符串，字典序即时间序，可以直接比较。
	if from := strings.TrimSpace(query.From); from != "" {
		tx = tx.Where("created_at >= ?", from)
	}
	if to := strings.TrimSpace(query.To); to != "" {
		tx = tx.Where("created_at <= ?", to)
	}
	return tx
}

// ClearLogs 按条件删除执行日志，返回删除行数。
// 参数/返回：query 的条件全部为空时删除整表（前端「清空日志」的默认行为）。
// 失败场景：数据库未初始化返回 0；删除失败返回错误。
// 副作用：删除 site_task_logs 行（不可恢复）。
func (r *SiteTaskConfigRepository) ClearLogs(query SiteTaskLogQuery) (int64, error) {
	if !r.ready() {
		return 0, nil
	}
	// 先把条件套在 Model 上再 Delete：GORM 的全局删除保护要求带条件，
	// 无筛选条件时这里补一个恒真条件，明确表示「就是要清空」。
	tx := r.applyLogFilter(r.store.DB.Model(&SiteTaskLog{}), query)
	if !logQueryHasFilter(query) {
		tx = tx.Where("1 = 1")
	}
	result := tx.Delete(&SiteTaskLog{})
	return result.RowsAffected, result.Error
}

// logQueryHasFilter 判断查询里是否带了任何筛选条件。
func logQueryHasFilter(query SiteTaskLogQuery) bool {
	for _, value := range []string{query.SiteCode, query.TaskID, query.Status, query.Keyword, query.From, query.To} {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// PruneLogs 只保留最近 keep 天内的日志，返回删除的行数。
// 参数/返回：keep<=0 时按 30 天处理。
// 失败场景：数据库未初始化返回 0。
// 副作用：删除旧日志（避免日志表无限增长）。
func (r *SiteTaskConfigRepository) PruneLogs(keep int) (int64, error) {
	if !r.ready() {
		return 0, nil
	}
	if keep <= 0 {
		keep = 30
	}
	cutoff := time.Now().In(DatabaseTimeZone).AddDate(0, 0, -keep).Format("2006-01-02 15:04:05")
	result := r.store.DB.Where("created_at < ?", cutoff).Delete(&SiteTaskLog{})
	return result.RowsAffected, result.Error
}
