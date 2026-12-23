package repository

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

const publishLogTimeLayout = "2006-01-02 15:04:05"

// PublishLogStatusInvalidated 表示该发种记录已作废：
// 对应种子已被「一种多站」删除（含下载器任务与文件），原「发布成功」不再代表当前有效状态。
const PublishLogStatusInvalidated = "invalidated"

// publishedPublishLogStatuses 定义「已发布」家族状态：
// success（发布成功）、edited（发布后经编辑）、exists（站点已存在该种子，等效已发布）。
var publishedPublishLogStatuses = []string{"success", "edited", "exists"}

// terminalPublishLogStatuses 定义「已经有最终结果」的状态：
// 进入这些状态时写 finished_at，之后不再变化（重新入队重试时才会再刷新）。
// queued / running / dispatched 属于执行中，不算终态。
var terminalPublishLogStatuses = []string{"success", "edited", "exists", "failed", "pre_check_limit", "invalidated", "cancelled"}

// IsTerminalPublishLogStatus 判断发种日志状态是否已经出结果（终态）。
// 参数/返回：status 为 publish_logs.status；返回 true 表示这条记录不会再变（除非重新入队）。
// 失败场景：无（仅字符串比较）。
// 副作用：无。
func IsTerminalPublishLogStatus(status string) bool {
	trimmed := strings.TrimSpace(status)
	for _, item := range terminalPublishLogStatuses {
		if trimmed == item {
			return true
		}
	}
	return false
}

// IsPublishedPublishLogStatus 判断发种日志状态是否属于「已发布」家族。
// 参数/返回：status 为 publish_logs.status；返回 true 表示该种子已成功落在目标站点。
// 失败场景：无（仅字符串比较）。
// 副作用：无。
func IsPublishedPublishLogStatus(status string) bool {
	trimmed := strings.TrimSpace(status)
	for _, item := range publishedPublishLogStatuses {
		if trimmed == item {
			return true
		}
	}
	return false
}

// PublishedPublishLogStatuses 返回「已发布」家族状态的副本，供外部拼装查询条件。
// 参数/返回：返回状态字符串切片副本；调用方可安全修改。
// 失败场景：无。
// 副作用：无。
func PublishedPublishLogStatuses() []string {
	result := make([]string, len(publishedPublishLogStatuses))
	copy(result, publishedPublishLogStatuses)
	return result
}

// PublishLogEntry 表示一条发种（发布）记录，通常按“单站点发布一次”为一条。
type PublishLogEntry struct {
	ID uint64 `json:"id" gorm:"column:id;primaryKey"`

	Trigger      string `json:"trigger" gorm:"column:publish_trigger"`
	Scene        string `json:"scene" gorm:"column:scene"`
	QueueTaskID  *int64 `json:"queue_task_id" gorm:"column:queue_task_id"`
	QueueGroupID string `json:"queue_group_id" gorm:"column:queue_group_id"`

	TaskID    string `json:"task_id" gorm:"column:task_id"`
	TorrentID string `json:"torrent_id" gorm:"column:torrent_id"`
	// Hash/Name 为「一种多站」列表关联键：Hash 对应 torrents.hash，Name 对应列表行的种子名。
	// 历史记录这两列可能为空（补列之前写入的），聚合查询会按 hash 过滤，缺失的历史记录不参与列表着色。
	Hash       string `json:"hash" gorm:"column:hash"`
	Name       string `json:"name" gorm:"column:name"`
	SourceSite string `json:"source_site" gorm:"column:source_site"`
	TargetSite string `json:"target_site" gorm:"column:target_site"`

	DownloaderID string `json:"downloader_id" gorm:"column:downloader_id"`
	Title        string `json:"title" gorm:"column:title"`
	Subtitle     string `json:"subtitle" gorm:"column:subtitle"`

	Status    string `json:"status" gorm:"column:status"`
	ResultURL string `json:"result_url" gorm:"column:result_url"`
	Logs      string `json:"logs" gorm:"column:logs"`

	AutoAddResult string `json:"auto_add_result" gorm:"column:auto_add_result"`
	CostMS        int64  `json:"cost_ms" gorm:"column:cost_ms"`

	// 加种补偿状态：把「发布成功但没进下载器」落成可查询的列，供列表筛选、计数和后台补偿线程使用。
	// 取值见 AutoAddStatus* 常量；空字符串表示这条记录没有自动加种这一步（例如候选申请、自动加种未开启）。
	AutoAddStatus   string  `json:"auto_add_status" gorm:"column:auto_add_status"`
	AutoAddAttempts int64   `json:"auto_add_attempts" gorm:"column:auto_add_attempts"`
	AutoAddError    string  `json:"auto_add_error" gorm:"column:auto_add_error"`
	AutoAddNextAt   *string `json:"auto_add_next_at,omitempty" gorm:"column:auto_add_next_at"`

	CreatedAt string `json:"created_at" gorm:"column:created_at"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at"`
	// FinishedAt 是这条记录「出结果」的时刻（成功/已存在/失败/预检未通过/已作废/已取消），
	// 为 nil 表示还在队列里、尚未有结果。
	//
	// 为什么必须单独记一列：created_at 是**入队**时间。定时发种/批量转种会一次性把几十上百条任务
	// 塞进队列，再按间隔一条条发，一条任务可能在入队的第二天才真正发出去。
	// 「站点发布数」如果按 created_at 归日，今天的发布会被算到昨天（入队那天），
	// 而当天的报表就是空的（2026-12-08 实测：当天 17 条成功全部落在 12-07）。
	FinishedAt *string `json:"finished_at,omitempty" gorm:"column:finished_at"`

	// Size / SizeFormatted 为展示用派生字段（不落库）：该条日志对应种子的体积。
	// 由服务层按 torrent_id 关联 seed_parameters.hash → torrents.size 回填，原始单位为字节；关联不到时为 0。
	Size          int64  `json:"size" gorm:"-"`
	SizeFormatted string `json:"size_formatted" gorm:"-"`
}

func (PublishLogEntry) TableName() string { return "publish_logs" }

// 加种补偿状态取值。
// 语义：
//   - ""          未涉及自动加种（候选申请、用户关掉自动加种、历史记录没有这一步）
//   - ok          已加入下载器
//   - shared      下载器里本来就有同 infohash 的任务（真辅种场景），已按需补标签
//   - failed      加种确实失败，等待自动补偿
//   - retrying    自动补偿正在执行
//   - abandoned   自动补偿次数用尽，需要人工处理
//   - ignored     用户手动忽略，不再自动补偿
const (
	AutoAddStatusNone      = ""
	AutoAddStatusOK        = "ok"
	AutoAddStatusShared    = "shared"
	AutoAddStatusFailed    = "failed"
	AutoAddStatusRetrying  = "retrying"
	AutoAddStatusAbandoned = "abandoned"
	AutoAddStatusIgnored   = "ignored"
)

// pendingAutoAddStatuses 是「还需要补偿」的状态集合（列表页的「待补偿」筛选也用这一组）。
var pendingAutoAddStatuses = []string{AutoAddStatusFailed, AutoAddStatusRetrying}

// PendingAutoAddStatuses 返回待补偿状态集合的副本，供外部拼装查询条件。
// 参数/返回：返回状态字符串切片副本；调用方可安全修改。
// 失败场景：无。
// 副作用：无。
func PendingAutoAddStatuses() []string {
	result := make([]string, len(pendingAutoAddStatuses))
	copy(result, pendingAutoAddStatuses)
	return result
}

// PublishLogQuery 定义发种日志列表查询条件（分页 + 搜索 + 筛选）。
type PublishLogQuery struct {
	Page     int
	PageSize int

	Search string

	Status       string
	Trigger      string
	Scene        string
	QueueGroupID string
	TargetSite   string
	SourceSite   string
	TorrentID    string
	// AutoAddStatuses 按加种补偿状态筛选（多值 OR）。
	// 空切片不筛选；传 AutoAddStatusFailed + AutoAddStatusRetrying 即为「待补偿」。
	AutoAddStatuses []string

	// StartTime / EndTime 按「加入时间」（created_at）做时间范围筛选，格式 YYYY-MM-DD HH:MM:SS。
	// 空字符串表示该侧不限；闭区间（>= start 且 <= end）。
	StartTime string
	EndTime   string
}

// PublishLogRepository 负责发种日志的写入与分页查询。
// 参数/返回：依赖 Store 访问数据库；方法返回 error 表示失败原因。
// 失败场景：DB 未初始化、写库/读库失败等。
// 副作用：写入/读取 publish_logs 表。
type PublishLogRepository struct {
	store *Store
}

// FindLatestByQueueTaskID 按 queue_task_id 查询最新的一条日志记录。
// 参数/返回：queueTaskID 为队列任务自增 ID；返回日志记录、是否命中与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：读取 publish_logs。
func (r *PublishLogRepository) FindLatestByQueueTaskID(queueTaskID int64) (*PublishLogEntry, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, false, errors.New("publish log repo is nil")
	}
	if queueTaskID <= 0 {
		return nil, false, nil
	}

	row := PublishLogEntry{}
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Where("queue_task_id = ?", queueTaskID).
		Order("id DESC").
		Limit(1).
		Find(&row).Error; err != nil {
		return nil, false, err
	}
	if row.ID == 0 {
		return nil, false, nil
	}
	return &row, true, nil
}

// FindLatestByTaskAndSite 按 task_id + target_site 查询最新的一条日志记录。
// 参数/返回：taskID 为转种上下文任务标识；targetSite 为目标站点；返回日志记录、是否命中与 error。
// 失败场景：DB 未初始化或查询失败返回 error；taskID/targetSite 为空时直接返回未命中。
// 副作用：读取 publish_logs。
//
// 说明：用于兜底匹配「早期批次发布（batch_live）」写入的日志——那批记录没有回填 queue_task_id/queue_group_id，
// 只能靠 task_id + 目标站点定位；同一上下文重复发布到同一站点时取最新一条（id DESC）。
func (r *PublishLogRepository) FindLatestByTaskAndSite(taskID string, targetSite string) (*PublishLogEntry, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, false, errors.New("publish log repo is nil")
	}
	trimmedTaskID := strings.TrimSpace(taskID)
	trimmedSite := strings.TrimSpace(targetSite)
	if trimmedTaskID == "" || trimmedSite == "" {
		return nil, false, nil
	}

	row := PublishLogEntry{}
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Where("task_id = ?", trimmedTaskID).
		Where("target_site = ?", trimmedSite).
		Order("id DESC").
		Limit(1).
		Find(&row).Error; err != nil {
		return nil, false, err
	}
	if row.ID == 0 {
		return nil, false, nil
	}
	return &row, true, nil
}

// GetByID 按主键查询一条发种日志。
// 参数/返回：id 为 publish_logs 主键；返回日志记录、是否命中与 error。
// 失败场景：DB 未初始化或查询失败返回 error；id 非法时返回未命中。
// 副作用：读取 publish_logs。
func (r *PublishLogRepository) GetByID(id uint64) (*PublishLogEntry, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, false, errors.New("publish log repo is nil")
	}
	if id == 0 {
		return nil, false, nil
	}

	row := PublishLogEntry{}
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Where("id = ?", id).
		Limit(1).
		Find(&row).Error; err != nil {
		return nil, false, err
	}
	if row.ID == 0 {
		return nil, false, nil
	}
	return &row, true, nil
}

// UpdateDownloaderResultByID 回写某条日志的「添加到下载器」结果。
// 参数/返回：id 为 publish_logs 主键；downloaderID 为本次实际生效的下载器（为空则不覆盖原值）；
// autoAddResult 为新的结果 JSON 文本；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error；id 非法时返回 nil（无操作）。
// 副作用：更新 publish_logs 的 downloader_id / auto_add_result / updated_at。
// 说明：供「重新添加到下载器」重试后刷新页面展示，否则刷新后仍显示旧的失败结果。
func (r *PublishLogRepository) UpdateDownloaderResultByID(id uint64, downloaderID string, autoAddResult string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish log repo is nil")
	}
	if id == 0 {
		return nil
	}

	updates := map[string]any{
		"auto_add_result": strings.TrimSpace(autoAddResult),
		"updated_at":      time.Now().Format(publishLogTimeLayout),
	}
	if trimmedDownloaderID := strings.TrimSpace(downloaderID); trimmedDownloaderID != "" {
		updates["downloader_id"] = trimmedDownloaderID
	}
	return r.store.DB.Model(&PublishLogEntry{}).Where("id = ?", id).Updates(updates).Error
}

// UpdateAutoAddStateByID 更新某条日志的加种补偿状态。
// 参数/返回：id 为 publish_logs 主键；status 见 AutoAddStatus* 常量；errText 为最近失败原因（成功时传空）；
// nextAt 为下次自动补偿时间（nil 表示不再自动补偿）；attempts 与 updateAttempts 控制是否改写已补偿次数。
// 失败场景：DB 未初始化或更新失败返回 error；id 非法时返回 nil（无操作）。
// 副作用：更新 publish_logs 的 auto_add_status / auto_add_error / auto_add_next_at / auto_add_attempts。
func (r *PublishLogRepository) UpdateAutoAddStateByID(id uint64, status string, errText string, nextAt *string, attempts int64, updateAttempts bool) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish log repo is nil")
	}
	if id == 0 {
		return nil
	}

	now := time.Now().Format(publishLogTimeLayout)
	updates := map[string]any{
		"auto_add_status":  strings.TrimSpace(status),
		"auto_add_error":   strings.TrimSpace(errText),
		"updated_at":       now,
		"auto_add_next_at": nil,
	}
	if nextAt != nil && strings.TrimSpace(*nextAt) != "" {
		updates["auto_add_next_at"] = strings.TrimSpace(*nextAt)
	}
	if updateAttempts {
		updates["auto_add_attempts"] = attempts
	}
	return r.store.DB.Model(&PublishLogEntry{}).Where("id = ?", id).Updates(updates).Error
}

// ListAutoAddPending 取出待补偿的发布记录（后台补偿线程按此领取）。
// 参数/返回：limit 为单批条数；nowRFC 为当前时间（publishLogTimeLayout 格式）；返回记录列表与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：只读 publish_logs。
//
// 只取「站点侧已发布」的记录：failed 的发布记录（站点上传就没成功）不该补种。
func (r *PublishLogRepository) ListAutoAddPending(limit int, nowRFC string) ([]PublishLogEntry, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish log repo is nil")
	}
	if limit <= 0 {
		limit = 10
	}
	rows := make([]PublishLogEntry, 0)
	query := r.store.DB.Model(&PublishLogEntry{}).
		Where("status IN ?", publishedPublishLogStatuses).
		Where("auto_add_status IN ?", pendingAutoAddStatuses)
	if trimmed := strings.TrimSpace(nowRFC); trimmed != "" {
		// MySQL 的 DATETIME 不能和空字符串比较（直接报 value 非法），只判 IS NULL + 时间比较。
		query = query.Where("(auto_add_next_at IS NULL OR auto_add_next_at <= ?)", trimmed)
	}
	if err := query.Order("auto_add_next_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// CountAutoAddStatus 统计各加种补偿状态的记录数（列表页顶部统计卡片）。
// 参数/返回：返回 status → 条数 的映射；error 表示查询失败。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：只读 publish_logs。
func (r *PublishLogRepository) CountAutoAddStatus() (map[string]int64, error) {
	result := map[string]int64{}
	if r == nil || r.store == nil || r.store.DB == nil {
		return result, errors.New("publish log repo is nil")
	}

	type row struct {
		Status string `gorm:"column:auto_add_status"`
		Count  int64  `gorm:"column:cnt"`
	}
	rows := make([]row, 0)
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Select("auto_add_status, COUNT(*) AS cnt").
		Where("status IN ?", publishedPublishLogStatuses).
		Where("auto_add_status != '' AND auto_add_status IS NOT NULL").
		Group("auto_add_status").
		Scan(&rows).Error; err != nil {
		return result, err
	}
	for _, item := range rows {
		result[strings.TrimSpace(item.Status)] = item.Count
	}
	return result, nil
}

// NewPublishLogRepository 创建发种日志仓储实例。
// 参数/返回：store 为数据库连接容器；返回可复用的仓储对象。
// 失败场景：无直接失败场景（store 为 nil 时由调用方处理）。
// 副作用：无。
func NewPublishLogRepository(store *Store) *PublishLogRepository {
	return &PublishLogRepository{store: store}
}

// Insert 写入一条发种日志并返回自增 ID。
// 参数/返回：entry 为日志内容；返回 id 与 error。
// 失败场景：仓储/DB 未初始化、写库失败时返回 error。
// 副作用：INSERT publish_logs。
func (r *PublishLogRepository) Insert(entry *PublishLogEntry) (uint64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish log repo is nil")
	}
	if entry == nil {
		return 0, errors.New("entry is nil")
	}
	if strings.TrimSpace(entry.Trigger) == "" {
		entry.Trigger = "manual"
	}
	if strings.TrimSpace(entry.Status) == "" {
		entry.Status = "unknown"
	}

	now := time.Now().Format(publishLogTimeLayout)
	if strings.TrimSpace(entry.CreatedAt) == "" {
		entry.CreatedAt = now
	}
	entry.UpdatedAt = now
	// 直接以终态插入（手动发布、补写历史）时，完成时间就是当前时刻。
	if entry.FinishedAt == nil && IsTerminalPublishLogStatus(entry.Status) {
		finished := now
		entry.FinishedAt = &finished
	}

	if err := r.store.DB.Create(entry).Error; err != nil {
		return 0, err
	}
	return entry.ID, nil
}

// UpsertByQueueTaskID 按 queue_task_id 更新日志（若不存在则插入）。
// 参数/返回：entry 必须包含 QueueTaskID；返回 error 表示失败原因。
// 失败场景：DB 未初始化、查询/更新/插入失败时返回 error。
// 副作用：写入/更新 publish_logs。
func (r *PublishLogRepository) UpsertByQueueTaskID(entry *PublishLogEntry) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish log repo is nil")
	}
	if entry == nil {
		return errors.New("entry is nil")
	}
	if entry.QueueTaskID == nil || *entry.QueueTaskID <= 0 {
		return errors.New("queue_task_id is required")
	}
	if strings.TrimSpace(entry.Trigger) == "" {
		entry.Trigger = "manual"
	}
	if strings.TrimSpace(entry.Status) == "" {
		entry.Status = "unknown"
	}

	now := time.Now().Format(publishLogTimeLayout)
	entry.UpdatedAt = now
	if strings.TrimSpace(entry.CreatedAt) == "" {
		entry.CreatedAt = now
	}

	existing, ok, err := r.FindLatestByQueueTaskID(*entry.QueueTaskID)
	if err != nil {
		return err
	}
	if !ok || existing == nil || existing.ID == 0 {
		_, err := r.Insert(entry)
		return err
	}

	// 完成时间只在「这次写的是终态」时刷新；执行中（queued/running）保留上一次的结果时间，
	// 否则一条失败重试的任务会把上次的完成时间抹成 NULL，报表里就少了那一条。
	if IsTerminalPublishLogStatus(entry.Status) {
		finished := now
		entry.FinishedAt = &finished
	} else {
		entry.FinishedAt = existing.FinishedAt
	}

	updates := map[string]any{
		"publish_trigger": entry.Trigger,
		"scene":           entry.Scene,
		"queue_group_id":  entry.QueueGroupID,
		"task_id":         entry.TaskID,
		// 身份字段（hash/name/torrent_id/站点等）不允许被空值覆盖：
		// 队列执行阶段偶尔拿不到这些值（payload 里没有 hash），直接覆盖会把入队时写入的
		// hash 抹成空串；而「一种多站」发布记录是按 hash 聚合的，抹掉后这条失败记录就查不到了。
		"torrent_id":      keepWhenBlank(entry.TorrentID, existing.TorrentID),
		"hash":            keepWhenBlank(strings.TrimSpace(entry.Hash), existing.Hash),
		"name":            keepWhenBlank(strings.TrimSpace(entry.Name), existing.Name),
		"source_site":     keepWhenBlank(entry.SourceSite, existing.SourceSite),
		"target_site":     keepWhenBlank(entry.TargetSite, existing.TargetSite),
		"downloader_id":   keepWhenBlank(entry.DownloaderID, existing.DownloaderID),
		"title":           keepWhenBlank(entry.Title, existing.Title),
		"subtitle":        keepWhenBlank(entry.Subtitle, existing.Subtitle),
		"status":          entry.Status,
		"result_url":      entry.ResultURL,
		"logs":            entry.Logs,
		"auto_add_result": entry.AutoAddResult,
		// 加种补偿状态跟着本次发布结果走：重新发布成功后旧的 failed/abandoned 必须被清掉，
		// 否则页面上会一直挂着一条「待补偿」记录。
		"auto_add_status":   strings.TrimSpace(entry.AutoAddStatus),
		"auto_add_attempts": entry.AutoAddAttempts,
		"auto_add_error":    strings.TrimSpace(entry.AutoAddError),
		"auto_add_next_at":  entry.AutoAddNextAt,
		"cost_ms":           entry.CostMS,
		"updated_at":        entry.UpdatedAt,
		"finished_at":       entry.FinishedAt,
	}

	return r.store.DB.Model(&PublishLogEntry{}).Where("id = ?", existing.ID).Updates(updates).Error
}

// keepWhenBlank 在有新值时用新值，否则保留旧值。
// 参数/返回：next 为本次要写入的值；previous 为库里已有的值；返回应写入的值。
// 失败场景：无。
// 副作用：无。
func keepWhenBlank(next string, previous string) string {
	if strings.TrimSpace(next) != "" {
		return next
	}
	return previous
}

// UpdateStatusAndLogsByQueueTaskID 更新队列日志的状态与文本（若不存在则插入最小记录）。
// 参数/返回：queueTaskID 为队列任务 ID；status/logs 为新状态与日志文本；返回 error。
// 失败场景：DB 未初始化、查询/更新/插入失败返回 error。
// 副作用：写入/更新 publish_logs。
func (r *PublishLogRepository) UpdateStatusAndLogsByQueueTaskID(queueTaskID int64, status string, logs string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish log repo is nil")
	}
	if queueTaskID <= 0 {
		return nil
	}

	trimmedStatus := strings.TrimSpace(status)
	if trimmedStatus == "" {
		trimmedStatus = "unknown"
	}

	now := time.Now().Format(publishLogTimeLayout)
	existing, ok, err := r.FindLatestByQueueTaskID(queueTaskID)
	if err != nil {
		return err
	}
	if !ok || existing == nil || existing.ID == 0 {
		entry := PublishLogEntry{
			Trigger:     "queue",
			QueueTaskID: &queueTaskID,
			Status:      trimmedStatus,
			Logs:        strings.TrimSpace(logs),
			CostMS:      0,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		_, err := r.Insert(&entry)
		return err
	}

	updates := map[string]any{
		"status":     trimmedStatus,
		"logs":       strings.TrimSpace(logs),
		"updated_at": now,
	}
	// 只有终态才写完成时间：队列执行中间态（running/dispatched）不能算「已发布」。
	if IsTerminalPublishLogStatus(trimmedStatus) {
		updates["finished_at"] = now
	}
	return r.store.DB.Model(&PublishLogEntry{}).Where("id = ?", existing.ID).Updates(updates).Error
}

// UpdateStatusByQueueTaskIDs 批量更新一组队列任务日志的状态与文本（一次 SQL 完成，避免逐条更新）。
// 参数/返回：queueTaskIDs 为队列任务主键集合；status/logs 为新状态与日志文本；返回受影响的日志条数。
// 失败场景：仓储未初始化或更新失败时返回 error；入参为空时直接返回 0。
// 副作用：更新 publish_logs 中 queue_task_id 命中的行。
//
// 只更新已存在的日志行，不插入新行：批量取消是"终止"语义，缺日志的任务不必补一条。
func (r *PublishLogRepository) UpdateStatusByQueueTaskIDs(queueTaskIDs []int64, status string, logs string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish log repo is nil")
	}
	ids := make([]int64, 0, len(queueTaskIDs))
	seen := map[int64]struct{}{}
	for _, id := range queueTaskIDs {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return 0, nil
	}

	trimmedStatus := strings.TrimSpace(status)
	if trimmedStatus == "" {
		trimmedStatus = "unknown"
	}
	now := time.Now().Format(publishLogTimeLayout)
	updates := map[string]any{
		"status":     trimmedStatus,
		"logs":       strings.TrimSpace(logs),
		"updated_at": now,
	}
	if IsTerminalPublishLogStatus(trimmedStatus) {
		// 批量更新只能逐行判断：已经写过完成时间的行保持原值，避免重试后把首次结果时间冲掉。
		updates["finished_at"] = gorm.Expr("COALESCE(finished_at, ?)", now)
	}
	result := r.store.DB.Model(&PublishLogEntry{}).
		Where("queue_task_id IN ?", ids).
		Updates(updates)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// List 分页查询发种日志。
// 参数/返回：query 为筛选与分页条件；返回 rows、total 与 error。
// 失败场景：查询失败时返回 error。
// 副作用：无（只读）。
func (r *PublishLogRepository) List(query PublishLogQuery) ([]PublishLogEntry, int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, 0, errors.New("publish log repo is nil")
	}

	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	offset := (page - 1) * pageSize

	db := r.applyPublishLogFilters(r.store.DB.Model(&PublishLogEntry{}), query)

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	rows := make([]PublishLogEntry, 0)
	if err := db.Order("id DESC").Offset(offset).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListAllForExport 按筛选条件取出全部匹配的发种日志（不分页），供导出 CSV 使用。
// 参数/返回：query 同 List 的筛选条件（忽略 Page/PageSize）；limit 为最多返回条数（<=0 时取默认 50000）；返回按 id 倒序的记录与 error。
// 失败场景：仓储/DB 未初始化或查询失败返回 error。
// 副作用：只读 publish_logs。
func (r *PublishLogRepository) ListAllForExport(query PublishLogQuery, limit int) ([]PublishLogEntry, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish log repo is nil")
	}
	if limit <= 0 {
		limit = 50000
	}

	db := r.applyPublishLogFilters(r.store.DB.Model(&PublishLogEntry{}), query)
	rows := make([]PublishLogEntry, 0)
	if err := db.Order("id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// applyPublishLogFilters 把查询条件拼到 GORM 查询上（列表与导出共用，保证两处筛选口径一致）。
// 参数/返回：db 为基础查询；query 为筛选条件；返回追加条件后的查询。
// 失败场景：无（SQL 错误在调用方执行时返回）。
// 副作用：无（只构造查询）。
func (r *PublishLogRepository) applyPublishLogFilters(db *gorm.DB, query PublishLogQuery) *gorm.DB {
	if value := strings.TrimSpace(query.Status); value != "" {
		db = db.Where("status = ?", value)
	}
	if value := strings.TrimSpace(query.Trigger); value != "" {
		db = db.Where("publish_trigger = ?", value)
	}
	if value := strings.TrimSpace(query.Scene); value != "" {
		db = db.Where("scene = ?", value)
	}
	if value := strings.TrimSpace(query.QueueGroupID); value != "" {
		db = db.Where("queue_group_id = ?", value)
	}
	if value := strings.TrimSpace(query.TargetSite); value != "" {
		db = db.Where("target_site = ?", value)
	}
	if value := strings.TrimSpace(query.SourceSite); value != "" {
		db = db.Where("source_site = ?", value)
	}
	if value := strings.TrimSpace(query.TorrentID); value != "" {
		db = db.Where("torrent_id = ?", value)
	}
	if value := strings.TrimSpace(query.StartTime); value != "" {
		db = db.Where("created_at >= ?", value)
	}
	if value := strings.TrimSpace(query.EndTime); value != "" {
		db = db.Where("created_at <= ?", value)
	}
	if len(query.AutoAddStatuses) > 0 {
		statuses := make([]string, 0, len(query.AutoAddStatuses))
		seen := map[string]struct{}{}
		for _, item := range query.AutoAddStatuses {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if _, exists := seen[trimmed]; exists {
				continue
			}
			seen[trimmed] = struct{}{}
			statuses = append(statuses, trimmed)
		}
		if len(statuses) > 0 {
			db = db.Where("auto_add_status IN ?", statuses)
		}
	}
	if value := strings.TrimSpace(query.Search); value != "" {
		like := "%" + value + "%"
		if r.store.DBType == "postgresql" {
			db = db.Where(
				"(title ILIKE ? OR subtitle ILIKE ? OR torrent_id ILIKE ? OR target_site ILIKE ? OR source_site ILIKE ? OR task_id ILIKE ? OR publish_trigger ILIKE ? OR scene ILIKE ? OR queue_group_id ILIKE ?)",
				like, like, like, like, like, like, like, like, like,
			)
		} else {
			db = db.Where(
				"(title LIKE ? OR subtitle LIKE ? OR torrent_id LIKE ? OR target_site LIKE ? OR source_site LIKE ? OR task_id LIKE ? OR publish_trigger LIKE ? OR scene LIKE ? OR queue_group_id LIKE ?)",
				like, like, like, like, like, like, like, like, like,
			)
		}
	}
	return db
}

// DeleteByIDs 按主键列表批量删除发种日志记录。
// 参数/返回：ids 为日志主键列表；返回实际删除行数与 error。
// 失败场景：DB 未初始化或批量删除失败返回 error。
// 副作用：DELETE publish_logs。
func (r *PublishLogRepository) DeleteByIDs(ids []uint64) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish log repo is nil")
	}
	if len(ids) == 0 {
		return 0, nil
	}

	result := r.store.DB.Where("id IN ?", ids).Delete(&PublishLogEntry{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// ClearExceptPending 清空发种日志，仅保留「待发布」（status=queued）与「待补偿」（auto_add_status=failed/retrying）的记录。
// 参数/返回：无参数；返回实际删除行数与 error。
// 失败场景：DB 未初始化或删除失败返回 error。
// 副作用：DELETE publish_logs（不动 publish_queue_tasks，保留的待发布日志对应队列任务继续有效）。
func (r *PublishLogRepository) ClearExceptPending() (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish log repo is nil")
	}

	// COALESCE 兼容 NULL 列：避免 `NOT (status='queued' OR auto_add_status IN ...)` 因三值逻辑漏删。
	result := r.store.DB.
		Where("COALESCE(status, '') <> ?", "queued").
		Where("COALESCE(auto_add_status, '') NOT IN ?", pendingAutoAddStatuses).
		Delete(&PublishLogEntry{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// InvalidatePublishedByTorrentIDs 把指定种子在 publish_logs 中的「已发布」记录批量标记为已作废。
// 参数/返回：torrentIDs 为种子标识（seed_parameters.torrent_id，大小写与首尾空格不敏感、自动去重）；
// reason 为作废原因，会追加到 logs 末尾便于追溯；返回被作废的记录条数与 error。
// 失败场景：仓储/DB 未初始化或读写失败时返回 error；入参无有效值时直接返回 0，不执行 SQL。
// 副作用：更新 publish_logs 的 status（invalidated）与 logs/updated_at；不删除记录，保留追溯信息。
//
// 语义说明：作废只表示「这条历史发布记录不再有效」，并不解除去重：
// 定时发种查重把 invalidated 也视为已处理，避免删种后反而被重新发一遍。
func (r *PublishLogRepository) InvalidatePublishedByTorrentIDs(torrentIDs []string, reason string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish log repo is nil")
	}

	lowered := compactLowerStrings(torrentIDs)
	if len(lowered) == 0 {
		return 0, nil
	}

	// 先取出待作废记录的 id 与 logs：避免依赖各数据库方言的字符串拼接函数。
	rows := make([]PublishLogEntry, 0)
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Select("id, logs").
		Where("LOWER(TRIM(torrent_id)) IN ?", lowered).
		Where("status IN ?", publishedPublishLogStatuses).
		Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}

	now := time.Now().Format(publishLogTimeLayout)
	suffix := "\n[" + now + "] 种子已删除，该发布记录作废"
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		suffix = "\n[" + now + "] 种子已删除（" + trimmed + "），该发布记录作废"
	}

	affected := int64(0)
	for _, row := range rows {
		updates := map[string]any{
			"status":     PublishLogStatusInvalidated,
			"logs":       strings.TrimSpace(row.Logs) + suffix,
			"updated_at": now,
		}
		result := r.store.DB.Model(&PublishLogEntry{}).Where("id = ?", row.ID).Updates(updates)
		if result.Error != nil {
			return affected, result.Error
		}
		affected += result.RowsAffected
	}
	return affected, nil
}

// PublishSiteStatus 描述某颗种子在某个目标站点的发布状态聚合结果。
// 用途：「一种多站」列表按站点着色（成功/失败/已存在）、显示发布次数角标、展开行内嵌明细表。
type PublishSiteStatus struct {
	TargetSite string `json:"target_site"`
	// Status 为最新一条发布记录的 publish_logs.status（success/edited/exists/failed/pre_check_limit/invalidated/unknown）。
	Status string `json:"status"`
	// Count 为该种子发往该站点的历史记录条数（含失败重试），用于角标展示。
	Count int64 `json:"count"`
	// LastAt 为最新一条记录的完成时间（updated_at，回退 created_at）。
	LastAt string `json:"last_at"`
	// Logs 为最新一条记录的日志**尾部**片段（已按 limit 截断），供内嵌明细表提取失败原因。
	Logs      string `json:"logs"`
	ResultURL string `json:"result_url"`
	CostMS    int64  `json:"cost_ms"`
	LogID     uint64 `json:"log_id"`
}

// publishLogTailExpr 返回按数据库方言截取文本列**尾部** limit 个字符的 SQL 表达式。
// 参数/返回：dbType 为 Store.DBType（mysql/postgres/sqlite/空）；column 为列名；limit 为保留字符数；返回可直接内联的 SQL 片段。
// 失败场景：无（未知方言按 MySQL/PostgreSQL 语法兜底）。
// 副作用：无。
//
// 为什么取尾部：发布流程把「发布结果：…」追加在日志最后一行，失败原因靠它提取；
// 早先按头部截断，长日志（例如把站点返回的整页 HTML 写进日志）会把这一行切掉，
// 前端「发布记录」里就退化成展示「站点响应摘要: 返回 HTML 页面…」这类过程行。
func publishLogTailExpr(dbType string, column string, limit int) string {
	if strings.EqualFold(strings.TrimSpace(dbType), "sqlite") {
		// SQLite 的 SUBSTR 支持负数起点（从尾部开始计数），且没有 RIGHT()。
		return fmt.Sprintf("SUBSTR(COALESCE(%s, ''), -%d)", column, limit)
	}
	// MySQL 的 RIGHT() 与 PostgreSQL 的 right() 都按字符计数。
	return fmt.Sprintf("RIGHT(COALESCE(%s, ''), %d)", column, limit)
}

// PublishSiteStatusByHashes 按种子 hash 批量聚合各目标站点的最新发布状态。
// 参数/返回：hashes 为种子 hash 列表（大小写与首尾空格不敏感、自动去重）；logsLimit 为日志片段保留的尾部字符数（<=0 时取默认 800）。
// 返回 hash（小写）→ 该种子各目标站点状态列表的映射；无匹配时返回空映射。
// 失败场景：仓储/DB 未初始化或查询失败返回 error。
// 副作用：只读 publish_logs。
//
// 实现说明：分两步（而非窗口函数），以兼容 MySQL 8 / PostgreSQL / SQLite 三方言：
// ① GROUP BY (hash, target_site) 取 COUNT(*) 与 MAX(id)；
// ② 按 MAX(id) 批量取回最新记录详情，日志在 SQL 侧截断，避免把 LONGTEXT 整列拉回内存。
//
// 截断取**尾部**而非头部：「发布结果：…」这一行始终写在日志末尾，失败原因提取依赖它；
// 取头部会把关键行切掉，导致详情表格里只剩下「站点响应摘要: 返回 HTML 页面…」这类过程行。
func (r *PublishLogRepository) PublishSiteStatusByHashes(hashes []string, logsLimit int) (map[string][]PublishSiteStatus, error) {
	result := map[string][]PublishSiteStatus{}
	if r == nil || r.store == nil || r.store.DB == nil {
		return result, errors.New("publish log repo is nil")
	}

	lowered := compactLowerStrings(hashes)
	if len(lowered) == 0 {
		return result, nil
	}
	if logsLimit <= 0 {
		logsLimit = 800
	}

	type aggregateRow struct {
		Hash       string `gorm:"column:hash"`
		TargetSite string `gorm:"column:target_site"`
		Count      int64  `gorm:"column:cnt"`
		LatestID   uint64 `gorm:"column:latest_id"`
	}
	aggregates := make([]aggregateRow, 0)
	aggregateSQL := `
		SELECT LOWER(TRIM(hash)) AS hash, target_site, COUNT(*) AS cnt, MAX(id) AS latest_id
		FROM publish_logs
		WHERE hash IS NOT NULL AND TRIM(hash) != '' AND LOWER(TRIM(hash)) IN ?
		GROUP BY LOWER(TRIM(hash)), target_site
	`
	if err := r.store.DB.Raw(aggregateSQL, lowered).Scan(&aggregates).Error; err != nil {
		return result, err
	}
	if len(aggregates) == 0 {
		return result, nil
	}

	latestIDs := make([]uint64, 0, len(aggregates))
	for _, row := range aggregates {
		if row.LatestID > 0 {
			latestIDs = append(latestIDs, row.LatestID)
		}
	}
	if len(latestIDs) == 0 {
		return result, nil
	}

	type latestRow struct {
		ID         uint64 `gorm:"column:id"`
		TargetSite string `gorm:"column:target_site"`
		Status     string `gorm:"column:status"`
		CreatedAt  string `gorm:"column:created_at"`
		UpdatedAt  string `gorm:"column:updated_at"`
		ResultURL  string `gorm:"column:result_url"`
		CostMS     int64  `gorm:"column:cost_ms"`
		Logs       string `gorm:"column:logs"`
	}
	latestByID := map[uint64]latestRow{}
	latestRows := make([]latestRow, 0, len(latestIDs))
	// 取日志尾部：MySQL / PostgreSQL 用 RIGHT(str, len)，SQLite 用负起点 SUBSTR（三者都按字符计数）。
	// 截断长度用整数字面量内联而非占位符：三方言对函数参数位的类型推断不一致，占位符可能被当作字符串绑定而报错。
	// logsLimit 为服务端常量（非用户输入），内联无注入风险。
	detailSQL := fmt.Sprintf(`
		SELECT id, target_site, status, created_at, updated_at, cost_ms, result_url,
		       %s AS logs
		FROM publish_logs
		WHERE id IN ?
	`, publishLogTailExpr(r.store.DBType, "logs", logsLimit))
	if err := r.store.DB.Raw(detailSQL, latestIDs).Scan(&latestRows).Error; err != nil {
		return result, err
	}
	for _, row := range latestRows {
		latestByID[row.ID] = row
	}

	for _, agg := range aggregates {
		detail, ok := latestByID[agg.LatestID]
		if !ok {
			continue
		}
		lastAt := strings.TrimSpace(detail.UpdatedAt)
		if lastAt == "" {
			lastAt = strings.TrimSpace(detail.CreatedAt)
		}
		result[agg.Hash] = append(result[agg.Hash], PublishSiteStatus{
			TargetSite: strings.TrimSpace(agg.TargetSite),
			Status:     strings.TrimSpace(detail.Status),
			Count:      agg.Count,
			LastAt:     lastAt,
			Logs:       strings.TrimSpace(detail.Logs),
			ResultURL:  strings.TrimSpace(detail.ResultURL),
			CostMS:     detail.CostMS,
			LogID:      detail.ID,
		})
	}
	return result, nil
}

// FindByIDs 按主键列表批量查询发种日志记录（仅返回 ID/Status/QueueTaskID）。
// 参数/返回：ids 为日志主键列表；返回匹配的日志列表与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：无（只读）。
func (r *PublishLogRepository) FindByIDs(ids []uint64) ([]PublishLogEntry, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish log repo is nil")
	}
	if len(ids) == 0 {
		return nil, nil
	}

	rows := make([]PublishLogEntry, 0)
	if err := r.store.DB.
		Select("id, status, queue_task_id").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// MaxNumericTriggerSuffix 计算 publish_trigger 以指定前缀开头的最大数字后缀。
// 参数/返回：prefix 为触发前缀（例如：批量转种-）；返回最大数字（不存在则为 0）与 error。
// 失败场景：DB 未初始化或查询失败返回 error；解析失败的触发会被忽略。
// 副作用：读取 publish_logs。
func (r *PublishLogRepository) MaxNumericTriggerSuffix(prefix string) (int, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish log repo is nil")
	}

	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return 0, nil
	}

	triggers := make([]string, 0)
	if err := r.store.DB.Model(&PublishLogEntry{}).
		Distinct("publish_trigger").
		Where("publish_trigger LIKE ?", prefix+"%").
		Pluck("publish_trigger", &triggers).Error; err != nil {
		return 0, err
	}

	maxNumber := 0
	for _, trigger := range triggers {
		value := strings.TrimSpace(trigger)
		if !strings.HasPrefix(value, prefix) {
			continue
		}
		suffix := strings.TrimSpace(strings.TrimPrefix(value, prefix))
		if suffix == "" {
			continue
		}
		number, err := strconv.Atoi(suffix)
		if err != nil || number <= 0 {
			continue
		}
		if number > maxNumber {
			maxNumber = number
		}
	}

	return maxNumber, nil
}
