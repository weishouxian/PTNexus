package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"gorm.io/gorm"
)

// PublishQueueTimeLayout 为队列任务存储时间字段的统一格式（保证跨 DB 的可读性与可排序性）。
const PublishQueueTimeLayout = "2006-01-02 15:04:05"

const (
	PublishQueueStatusQueued    = "queued"
	PublishQueueStatusRunning   = "running"
	PublishQueueStatusSuccess   = "success"
	PublishQueueStatusFailed    = "failed"
	PublishQueueStatusCancelled = "cancelled"
	// PublishQueueStatusDispatched 表示「已派发」：由「立即发布」的内存 runner 执行，
	// 仅用于进度登记展示。队列调度器只领取 queued，因此不会重复发布这些任务。
	PublishQueueStatusDispatched = "dispatched"
	// PublishQueueStatusExists 表示「已存在」：发布成功但目标站点早已存在该种子，
	// 属确定性终态（站点未新增种子）。与 success 并列但单独归类，便于进度页区分统计。
	PublishQueueStatusExists = "exists"
	// PublishQueueStatusAwaitingAdd 表示「待加种」：站点侧发布已成功，但自动加入下载器失败。
	// 待加种不是发布失败（不需要重申），由加种补偿线程 / 手动「重新添加到下载器」继续处理；
	// 补偿成功后回到 success。队列调度器只领取 queued，不会重复领取该状态。
	PublishQueueStatusAwaitingAdd = "awaiting_add"
)

var (
	// ErrPublishQueueTaskNotFound 表示队列任务不存在。
	ErrPublishQueueTaskNotFound = errors.New("publish queue task not found")
	// ErrPublishQueueTaskNotQueued 表示队列任务当前不是 queued 状态。
	ErrPublishQueueTaskNotQueued = errors.New("publish queue task is not queued")
)

// PublishQueueTask 表示一条待执行的发布队列任务记录（单目标站点粒度）。
type PublishQueueTask struct {
	ID int64 `json:"id" gorm:"column:id;primaryKey"`

	GroupID string `json:"group_id" gorm:"column:group_id"`
	Status  string `json:"status" gorm:"column:status"`

	TaskID     string `json:"task_id" gorm:"column:task_id"`
	Trigger    string `json:"trigger" gorm:"column:publish_trigger"`
	Scene      string `json:"scene" gorm:"column:scene"`
	TorrentID  string `json:"torrent_id" gorm:"column:torrent_id"`
	SourceSite string `json:"source_site" gorm:"column:source_site"`
	TargetSite string `json:"target_site" gorm:"column:target_site"`

	DownloaderID string `json:"downloader_id" gorm:"column:downloader_id"`
	Title        string `json:"title" gorm:"column:title"`
	Subtitle     string `json:"subtitle" gorm:"column:subtitle"`

	PayloadJSON    string `json:"payload_json" gorm:"column:payload_json"`
	UploadDataJSON string `json:"upload_data_json" gorm:"column:upload_data_json"`
	ContextJSON    string `json:"context_json" gorm:"column:context_json"`

	AttemptCount int `json:"attempt_count" gorm:"column:attempt_count"`

	ScheduledAt *string `json:"scheduled_at,omitempty" gorm:"column:scheduled_at"`
	NextRunAt   *string `json:"next_run_at,omitempty" gorm:"column:next_run_at"`
	StartedAt   *string `json:"started_at,omitempty" gorm:"column:started_at"`
	FinishedAt  *string `json:"finished_at,omitempty" gorm:"column:finished_at"`

	LastError  string `json:"last_error" gorm:"column:last_error"`
	LastResult string `json:"last_result" gorm:"column:last_result"`

	CreatedAt string `json:"created_at" gorm:"column:created_at"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at"`

	// EffectiveScheduledAt 为展示用派生字段（不落库）：任务真正可执行的时间，
	// 取 scheduled_at 与 next_run_at 中较晚者，都为空时退回 created_at（立即执行）。
	EffectiveScheduledAt string `json:"effective_scheduled_at" gorm:"-"`

	// Size / SizeFormatted 为展示用派生字段（不落库）：该任务对应种子的体积。
	// 由服务层按 context_json 里的 Hash 关联 torrents.size 回填，原始单位为字节。
	Size          int64  `json:"size" gorm:"-"`
	SizeFormatted string `json:"size_formatted" gorm:"-"`

	// FailureReason 为展示用派生字段（不落库）：失败/被站点拒绝的可读原因。
	// 由 last_error 抽出站点给出的提示（如「你没有发布种子的权限……」），供进度页「失败原因」列
	// 直接展示；last_error 本身可能含整段发布日志甚至 HTML，不能直接塞进表格。
	FailureReason string `json:"failure_reason" gorm:"-"`
}

func (PublishQueueTask) TableName() string { return "publish_queue_tasks" }

// AfterFind 在 GORM 读取记录后统一归一时间字段的格式。
// 参数/返回：tx 为 GORM 事务上下文（GORM 钩子约定必须收 *gorm.DB 指针，值类型会被静默跳过）；
// 返回 error（实际永不返回错误）。
// 失败场景：无。
// 副作用：把 *string 时间字段从 database/sql 产生的 RFC3339Nano（如 2026-09-27T01:33:02+08:00）
// 或 time.Time.String()（如 2026-09-27 01:33:02 +0800 CST）归一到 PublishQueueTimeLayout。
// 原因：MySQL DATETIME 列经 go-sql-driver parseTime=True 扫入 *string 时，
// database/sql 用 RFC3339Nano 格式化，前端按空格切分会失败。
// 钉死格式后前端直接展示文本，不依赖浏览器时区。
func (t *PublishQueueTask) AfterFind(tx *gorm.DB) error {
	normalizeQueueTimeString(t.ScheduledAt)
	normalizeQueueTimeString(t.NextRunAt)
	normalizeQueueTimeString(t.StartedAt)
	normalizeQueueTimeString(t.FinishedAt)
	// CreatedAt/UpdatedAt 是 string（非指针），database/sql 扫入 sql.NullString 再取 .String，
	// time.Time.String() 出 "2006-01-02 15:04:05 +0800 CST"（带时区后缀）也需归一。
	t.CreatedAt = normalizeQueueTimeStringValue(t.CreatedAt)
	t.UpdatedAt = normalizeQueueTimeStringValue(t.UpdatedAt)
	t.FailureReason = deriveQueueFailureReason(t.LastError)
	return nil
}

// normalizeQueueTimeString 把 *string 从 RFC3339/time.Time.String() 归一到 PublishQueueTimeLayout。
// 只改指针指向的值（原地修改），空指针跳过。
func normalizeQueueTimeString(s *string) {
	if s == nil {
		return
	}
	*s = normalizeQueueTimeStringValue(*s)
}

// normalizeQueueTimeStringValue 把单值从 RFC3339/time.Time.String() 归一到 PublishQueueTimeLayout。
// 已是 "2006-01-02 15:04:05" 格式的直接返回（取前 19 位截断尾部时区后缀）。
func normalizeQueueTimeStringValue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}

	// 原始格式 "2006-01-02 15:04:05"（Go 写入路径）或其截断形态
	if len(trimmed) >= 19 &&
		trimmed[4] == '-' && trimmed[7] == '-' && trimmed[10] == ' ' &&
		trimmed[13] == ':' && trimmed[16] == ':' {
		return trimmed[:19]
	}

	// RFC3339 "2006-01-02T15:04:05Z07:00" → 解析后按东八区格式化
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.In(DatabaseTimeZone).Format(PublishQueueTimeLayout)
	}

	// time.Time.String() "2006-01-02 15:04:05.999999999 -0700 MST" → 按本地解析
	if t, err := time.ParseInLocation("2006-01-02 15:04:05 -0700 MST", trimmed, DatabaseTimeZone); err == nil {
		return t.In(DatabaseTimeZone).Format(PublishQueueTimeLayout)
	}

	return trimmed
}

// PublishQueueRepository 负责发布队列任务的入库、领取与状态更新。
// 参数/返回：依赖 Store 访问数据库；方法返回 error 表示失败原因。
// 失败场景：DB 未初始化、事务/更新失败等。
// 副作用：会写入/更新/删除 publish_queue_tasks 表。
type PublishQueueRepository struct {
	store *Store
}

// NewPublishQueueRepository 创建发布队列仓储实例。
// 参数/返回：store 为数据库连接容器；返回仓储对象。
// 失败场景：无直接失败场景。
// 副作用：无。
func NewPublishQueueRepository(store *Store) *PublishQueueRepository {
	return &PublishQueueRepository{store: store}
}

// DB 返回底层 gorm.DB，供 Service 复用事务与查询。
// 参数/返回：无入参；返回 DB 指针（仓储未就绪时返回 nil）。
// 失败场景：无。
// 副作用：无。
func (r *PublishQueueRepository) DB() *gorm.DB {
	if r == nil || r.store == nil {
		return nil
	}
	return r.store.DB
}

// EnqueueTasks 批量写入发布队列任务。
// 参数/返回：tasks 为待写入任务；返回写入后的任务切片（包含自增 ID）与 error。
// 失败场景：数据库不可用或写入失败返回 error。
// 副作用：写入 publish_queue_tasks。
func (r *PublishQueueRepository) EnqueueTasks(tasks []PublishQueueTask) ([]PublishQueueTask, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish queue repo is nil")
	}
	if len(tasks) == 0 {
		return nil, nil
	}

	now := time.Now().Format(PublishQueueTimeLayout)
	for idx := range tasks {
		if strings.TrimSpace(tasks[idx].Status) == "" {
			tasks[idx].Status = PublishQueueStatusQueued
		}
		if strings.TrimSpace(tasks[idx].Trigger) == "" {
			tasks[idx].Trigger = "queue"
		}
		if strings.TrimSpace(tasks[idx].CreatedAt) == "" {
			tasks[idx].CreatedAt = now
		}
		tasks[idx].UpdatedAt = now
	}

	if err := r.store.DB.Table("publish_queue_tasks").Create(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

// CountActiveTasks 统计当前队列中“排队中/运行中”的任务数。
// 参数/返回：无入参；返回数量与 error。
// 失败场景：数据库查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
func (r *PublishQueueRepository) CountActiveTasks() (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}
	var count int64
	if err := r.store.DB.Table("publish_queue_tasks").
		Where("status IN ?", []string{PublishQueueStatusQueued, PublishQueueStatusRunning}).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// ListQueuedDownloaderIDs 列出当前有待执行任务的下载器 ID（去重、排序）。
// 参数/返回：无入参；返回下载器 ID 列表（无 downloader_id 的旧数据归入空字符串桶）。
// 失败场景：数据库查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
// 说明：按下载器拆分队列后，调度器据此逐桶领取，某个下载器阻塞不会饿死其它下载器。
func (r *PublishQueueRepository) ListQueuedDownloaderIDs() ([]string, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish queue repo is nil")
	}
	rows := make([]struct {
		DownloaderID string `gorm:"column:downloader_id"`
	}, 0)
	err := r.store.DB.Table("publish_queue_tasks").
		Select("DISTINCT COALESCE(downloader_id, '') AS downloader_id").
		Where("status = ?", PublishQueueStatusQueued).
		Order("downloader_id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, strings.TrimSpace(row.DownloaderID))
	}
	return ids, nil
}

// LatestQueuedScheduledAt 返回指定下载器队列在「发布节奏时间轴」上的队尾计划时间。
// 参数/返回：downloaderID 为下载器 ID（空字符串表示无归属的旧数据）；返回最晚的 scheduled_at，无值或格式异常时返回 nil。
// 规则：只看 scheduled_at —— 它是入队时按该下载器发布节奏排定的计划发布时间，代表队列的节奏位置，
// 新批次据此顺延即可实现"加到队列后面"。
// 状态范围与进度页「待发布」一致：queued / running / dispatched。
// 必须含 dispatched（「立即发布」登记的待执行记录）：它同样占用该下载器接下来的发布时刻，
// 漏掉会出现"进度页明明还有待发布，新入队批次却从当前时间立刻开跑"的情况（2026-11-10 实测）。
// 刻意不看 next_run_at：它是门控/失败重试产生的临时等待（例如上传速度过高被推迟 30 分钟、
// 或等可发种时间），不代表节奏位置；混入后会把新加入的整批任务一路推到很久以后。
// 失败场景：数据库查询失败返回 error；时间格式异常返回 nil 而不是整体失败。
// 副作用：读取 publish_queue_tasks。
func (r *PublishQueueRepository) LatestQueuedScheduledAt(downloaderID string) (*time.Time, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish queue repo is nil")
	}
	row := struct {
		ScheduledAt sql.NullString `gorm:"column:scheduled_at"`
	}{}
	err := r.store.DB.Table("publish_queue_tasks").
		Select("scheduled_at").
		Where("status IN ?", []string{PublishQueueStatusQueued, PublishQueueStatusRunning, PublishQueueStatusDispatched}).
		Where("COALESCE(downloader_id, '') = ?", strings.TrimSpace(downloaderID)).
		// 注意：scheduled_at 在 MySQL/PostgreSQL 是 DATETIME 类型，不能与空串比较
		// （会抛 Error 1525 Incorrect DATETIME value: ''），只能判 IS NOT NULL。
		Where("scheduled_at IS NOT NULL").
		Order("scheduled_at DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if !row.ScheduledAt.Valid || strings.TrimSpace(row.ScheduledAt.String) == "" {
		return nil, nil
	}
	parsed, ok := parsePublishQueueTime(row.ScheduledAt.String)
	if !ok {
		logx.Warnf("发布-队列", "队列尾部时间格式无法识别，按无计划时间处理 raw=%q", row.ScheduledAt.String)
		return nil, nil
	}
	return &parsed, nil
}

// LatestQueuedWave 返回指定下载器队列「队尾计划时间」以及该时间点上仍未结束的任务数。
// 参数/返回：latest 为空表示队列没有带计划时间的待执行任务；count 为该波已占用名额。
// 失败场景：查询失败返回 error。
// 副作用：只读。
// 用途：自动发种逐条入队时判断队尾那一波是否还有空位——未排满就复用同一计划时间，
// 让「每波 N 个」真正凑成一批；否则每条都往后推一个间隔，并发名额永远不会被填满。
func (r *PublishQueueRepository) LatestQueuedWave(downloaderID string) (*time.Time, int, error) {
	latest, err := r.LatestQueuedScheduledAt(downloaderID)
	if err != nil || latest == nil {
		return latest, 0, err
	}
	if r == nil || r.store == nil || r.store.DB == nil {
		return latest, 0, nil
	}
	row := struct {
		Total int64 `gorm:"column:total"`
	}{}
	err = r.store.DB.Table("publish_queue_tasks").
		Select("COUNT(*) AS total").
		Where("status IN ?", []string{PublishQueueStatusQueued, PublishQueueStatusRunning, PublishQueueStatusDispatched}).
		Where("COALESCE(downloader_id, '') = ?", strings.TrimSpace(downloaderID)).
		Where("scheduled_at = ?", latest.Format(PublishQueueTimeLayout)).
		Scan(&row).Error
	if err != nil {
		return latest, 0, err
	}
	return latest, int(row.Total), nil
}

// parsePublishQueueTime 解析队列时间列的文本值，兼容各驱动/各写入路径产生的形态。// 参数/返回：raw 为数据库读到的原始文本；返回解析结果与是否成功。
// 兼容形态：
//   - Go 写入路径的 "2006-01-02 15:04:05"（含毫秒变体）；
//   - MySQL 在 parseTime=True 时读出的 RFC3339 "2006-01-02T15:04:05+08:00"；
//   - time.Time.String() 的 "2006-01-02 15:04:05 +0800 CST"；
//   - 前端写入的 ISO 无时区 "2006-01-02T15:04:05"。
//
// 失败场景：空值或无法识别的格式返回 false（调用方按"无计划时间"处理）。
// 副作用：无。
// 说明：只按 PublishQueueTimeLayout 单一格式解析会静默失败——MySQL 下 sql.NullString
// 拿到的是 RFC3339，解析失败后队尾被当成"空队列"，新入队批次因此从当前时间立刻发车
// （2026-11-10 22:17 实测：队里有 22:20 的待发布任务，新批次第一波仍是 22:17 立即发）。
func parsePublishQueueTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	layouts := []string{
		PublishQueueTimeLayout,
		"2006-01-02 15:04:05.999999999",
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05 -0700 MST",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, trimmed, DatabaseTimeZone); err == nil {
			return t, true
		}
	}
	normalized := normalizeQueueTimeStringValue(trimmed)
	if normalized != "" && normalized != trimmed {
		if t, err := time.ParseInLocation(PublishQueueTimeLayout, normalized, DatabaseTimeZone); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ClaimNextRunnableTask 原子领取全局下一条可执行的 queued 任务，并标记为 running。
// 参数/返回：now 为当前时间；返回任务、是否命中与 error。
// 失败场景：事务/更新/查询失败返回 error。
// 副作用：更新 publish_queue_tasks.status/started_at/updated_at。
// 说明：按下载器拆队列后调度器改用 ClaimNextRunnableTaskForDownloader，本方法保留给其它调用方。
func (r *PublishQueueRepository) ClaimNextRunnableTask(now time.Time) (*PublishQueueTask, bool, error) {
	return r.claimNextRunnableTask(now, "", false)
}

// ClaimNextRunnableTaskForDownloader 原子领取指定下载器队列下一条可执行的 queued 任务。
// 参数/返回：now 为当前时间；downloaderID 为空时领取无归属的旧数据；返回任务、是否命中与 error。
// 失败场景：事务/更新/查询失败返回 error。
// 副作用：更新 publish_queue_tasks.status/started_at/updated_at。
func (r *PublishQueueRepository) ClaimNextRunnableTaskForDownloader(now time.Time, downloaderID string) (*PublishQueueTask, bool, error) {
	return r.claimNextRunnableTask(now, strings.TrimSpace(downloaderID), true)
}

// claimNextRunnableTask 为上面两个入口的共用实现；scoped=true 时限制 downloader_id。
// 参数/返回：now 为当前时间；返回任务、是否命中与 error。
// 失败场景：事务/更新/查询失败返回 error。
// 副作用：更新 publish_queue_tasks.status/started_at/updated_at。
func (r *PublishQueueRepository) claimNextRunnableTask(now time.Time, downloaderID string, scoped bool) (*PublishQueueTask, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, false, errors.New("publish queue repo is nil")
	}

	nowText := now.Format(PublishQueueTimeLayout)
	claimed := (*PublishQueueTask)(nil)

	err := r.store.DB.Transaction(func(tx *gorm.DB) error {
		row := struct {
			ID int64 `gorm:"column:id"`
		}{}
		query := `SELECT id
			 FROM publish_queue_tasks
			 WHERE status = ?
			   AND (scheduled_at IS NULL OR scheduled_at <= ?)
			   AND (next_run_at IS NULL OR next_run_at <= ?)`
		args := []any{PublishQueueStatusQueued, nowText, nowText}
		if scoped {
			query += ` AND COALESCE(downloader_id, '') = ?`
			args = append(args, downloaderID)
		}
		query += ` ORDER BY ` + publishQueuePendingOrderClause + ` LIMIT 1`
		if err := tx.Raw(query, args...).Scan(&row).Error; err != nil {
			return err
		}
		if row.ID == 0 {
			return nil
		}

		result := tx.Exec(
			`UPDATE publish_queue_tasks
			 SET status = ?, started_at = ?, updated_at = ?
			 WHERE id = ? AND status = ?`,
			PublishQueueStatusRunning,
			nowText,
			nowText,
			row.ID,
			PublishQueueStatusQueued,
		)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}

		task := PublishQueueTask{}
		if err := tx.Raw(`SELECT * FROM publish_queue_tasks WHERE id = ?`, row.ID).Scan(&task).Error; err != nil {
			return err
		}
		claimed = &task
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if claimed == nil || claimed.ID == 0 {
		return nil, false, nil
	}
	return claimed, true, nil
}

// UpdateTaskAfterRequeue 将 running 任务重置为 queued，并写入下次运行时间与原因（不增加 attempt_count）。
// 参数/返回：id 为任务主键；nextRunAt 为下次可运行时间；reason/result 为调试信息；返回 error。
// 失败场景：更新失败返回 error。
// 副作用：更新 publish_queue_tasks 状态与字段。
func (r *PublishQueueRepository) UpdateTaskAfterRequeue(id int64, nextRunAt time.Time, reason string, result string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	nextText := nextRunAt.Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      PublishQueueStatusQueued,
			"next_run_at": nextText,
			"started_at":  nil,
			"finished_at": nil,
			"last_error":  strings.TrimSpace(reason),
			"last_result": strings.TrimSpace(result),
			"updated_at":  nowText,
		}).Error
}

// UpdateTaskAfterFailure 记录失败并按需重试（写入 attempt_count 与 next_run_at）。
// 参数/返回：id 为任务主键；attemptCount 为最新次数；nextRunAt 为空表示不再重试；reason/result 为调试信息；返回 error。
// 失败场景：更新失败返回 error。
// 副作用：更新 publish_queue_tasks 状态与字段。
func (r *PublishQueueRepository) UpdateTaskAfterFailure(id int64, attemptCount int, nextRunAt *time.Time, reason string, result string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	status := PublishQueueStatusFailed
	nextText := (*string)(nil)
	if nextRunAt != nil {
		status = PublishQueueStatusQueued
		value := nextRunAt.Format(PublishQueueTimeLayout)
		nextText = &value
	}

	updates := map[string]any{
		"status":        status,
		"attempt_count": attemptCount,
		"next_run_at":   nextText,
		"last_error":    strings.TrimSpace(reason),
		"last_result":   strings.TrimSpace(result),
		"updated_at":    nowText,
	}
	if nextRunAt != nil {
		updates["started_at"] = nil
		updates["finished_at"] = nil
	} else {
		updates["finished_at"] = nowText
	}

	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(updates).Error
}

// UpdateTaskAfterSuccess 将任务标记为成功并写入结果。
// 参数/返回：id 为任务主键；result 为调试信息；返回 error。
// 失败场景：更新失败返回 error。
// 副作用：更新 publish_queue_tasks 状态与字段。
func (r *PublishQueueRepository) UpdateTaskAfterSuccess(id int64, result string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      PublishQueueStatusSuccess,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_error":  "",
			"last_result": strings.TrimSpace(result),
			"updated_at":  nowText,
		}).Error
}

// UpdateTaskAfterExists 写入「已存在」终态：发布成功但目标站点早已存在该种子。
// 参数/返回：id 为任务主键；result 为结果摘要 JSON；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（status=exists，并清空 last_error、写入完成时间）。
func (r *PublishQueueRepository) UpdateTaskAfterExists(id int64, result string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      PublishQueueStatusExists,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_error":  "",
			"last_result": strings.TrimSpace(result),
			"updated_at":  nowText,
		}).Error
}

// PromoteNextQueuedTaskInGroup 把同一发布批次（group_id）里排队最靠前的站点任务提前到当前时间。
//
// 背景：一次「选择站点发布」会把多个目标站按发布节奏拆成多波（scheduled_at 逐波顺延）。
// 若其中某个站点返回「种子已存在」，这次发布并没有向站点新增种子、也没有产生上传流量，
// 不应该占用一整个节奏间隔；把下一个站点直接提到当前时间，让这一批继续往下发。
//
// 参数/返回：groupID 为批次标识；downloaderID 用于锁定同一队列桶（按下载器分桶）；
// excludeTaskID 为刚完成的任务（不参与）；now 为当前时间。返回被提前的站点名，无同类任务时返回空串。
// 失败场景：groupID 为空、查询或更新失败（返回 error）。
// 副作用：更新 publish_queue_tasks 的 scheduled_at / next_run_at。
func (r *PublishQueueRepository) PromoteNextQueuedTaskInGroup(groupID, downloaderID string, excludeTaskID int64, now time.Time) (string, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return "", errors.New("publish queue repo is nil")
	}
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return "", nil
	}

	row := struct {
		ID         int64          `gorm:"column:id"`
		TargetSite string         `gorm:"column:target_site"`
		Scheduled  sql.NullString `gorm:"column:scheduled_at"`
	}{}
	query := `SELECT id, target_site, scheduled_at
		 FROM publish_queue_tasks
		 WHERE status = ?
		   AND group_id = ?
		   AND COALESCE(downloader_id, '') = ?
		   AND id <> ?
		 ORDER BY ` + publishQueuePendingOrderClause + ` LIMIT 1`
	if err := r.store.DB.Raw(query, PublishQueueStatusQueued, groupID, strings.TrimSpace(downloaderID), excludeTaskID).Scan(&row).Error; err != nil {
		return "", err
	}
	if row.ID == 0 {
		return "", nil
	}

	nowText := now.Format(PublishQueueTimeLayout)
	// 已经到点（或没有计划时间）的任务本来就会被领取，不需要再改时间。
	if !row.Scheduled.Valid || strings.TrimSpace(row.Scheduled.String) == "" || strings.TrimSpace(row.Scheduled.String) <= nowText {
		return strings.TrimSpace(row.TargetSite), nil
	}

	if err := r.store.DB.Exec(
		`UPDATE publish_queue_tasks
		 SET scheduled_at = ?, next_run_at = ?, updated_at = ?
		 WHERE id = ? AND status = ?`,
		nowText, nowText, nowText, row.ID, PublishQueueStatusQueued,
	).Error; err != nil {
		return "", err
	}
	return strings.TrimSpace(row.TargetSite), nil
}

// FindTaskByID 按主键读取队列任务。
// 参数/返回：id 为任务主键；返回任务、是否命中与 error。
// 失败场景：数据库查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
func (r *PublishQueueRepository) FindTaskByID(id int64) (*PublishQueueTask, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, false, errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil, false, nil
	}

	task := PublishQueueTask{}
	if err := r.store.DB.Table("publish_queue_tasks").Where("id = ?", id).Limit(1).Find(&task).Error; err != nil {
		return nil, false, err
	}
	if task.ID <= 0 {
		return nil, false, nil
	}
	return &task, true, nil
}

// CancelQueuedTask 将 queued 状态任务取消为 cancelled，供 UI 删除待发布项使用。
// 参数/返回：id 为任务主键；reason 为取消原因；返回 error。
// 失败场景：任务不存在或非 queued 状态会返回对应错误；更新失败返回 error。
// 副作用：更新 publish_queue_tasks 状态与时间字段。
func (r *PublishQueueRepository) CancelQueuedTask(id int64, reason string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return ErrPublishQueueTaskNotFound
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where("id = ? AND status = ?", id, PublishQueueStatusQueued).
		Updates(map[string]any{
			"status":      PublishQueueStatusCancelled,
			"next_run_at": nil,
			"started_at":  nil,
			"finished_at": nowText,
			"last_error":  strings.TrimSpace(reason),
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}

	exists := int64(0)
	if err := r.store.DB.Table("publish_queue_tasks").Where("id = ?", id).Count(&exists).Error; err != nil {
		return err
	}
	if exists == 0 {
		return ErrPublishQueueTaskNotFound
	}
	return ErrPublishQueueTaskNotQueued
}

// CancelQueuedTasksByTorrentIDs 按种子标识批量取消待发布任务（仅 queued 状态）。
// 参数/返回：torrentIDs 为 publish_queue_tasks.torrent_id 候选值（站点侧种子标识或 infohash）；
// reason 为取消原因；返回被取消的任务数。
// 失败场景：仓储未初始化或更新失败时返回 error；入参为空时直接返回 0。
// 副作用：把 queued 任务改为 cancelled，并清空 next_run_at/started_at、写入 finished_at 与 last_error。
// 说明：running/dispatched 任务已在执行，这里不中断，避免与执行器状态竞争。
func (r *PublishQueueRepository) CancelQueuedTasksByTorrentIDs(torrentIDs []string, reason string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}
	ids := make([]string, 0, len(torrentIDs))
	seen := map[string]struct{}{}
	for _, raw := range torrentIDs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		ids = append(ids, trimmed)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where("torrent_id IN ?", ids).
		Where("status = ?", PublishQueueStatusQueued).
		Updates(map[string]any{
			"status":      PublishQueueStatusCancelled,
			"next_run_at": nil,
			"started_at":  nil,
			"finished_at": nowText,
			"last_error":  strings.TrimSpace(reason),
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// CancelAllQueuedTasks 批量取消待发布任务（仅 queued 状态），供进度页「取消所有待发布」使用。
// 参数/返回：downloaderIDs 为空表示不限下载器；reason 为取消原因；返回被取消的任务 ID 列表。
// 失败场景：仓储未初始化、ID 查询或批量更新失败时返回 error。
// 副作用：把 queued 任务改为 cancelled，并清空 next_run_at/started_at、写入 finished_at 与 last_error。
//
// running/dispatched 表示已在执行或已派发给执行器，这里不中断，避免与发布线程状态竞争；
// 单条 dispatched 的取消仍走 CancelDispatchedTask 的联动路径。
func (r *PublishQueueRepository) CancelAllQueuedTasks(downloaderIDs []string, reason string) ([]int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish queue repo is nil")
	}

	ids := make([]int64, 0)
	query := r.store.DB.Table("publish_queue_tasks").
		Where("status = ?", PublishQueueStatusQueued)
	if scoped := normalizeQueueQueryValues(downloaderIDs); len(scoped) > 0 {
		query = query.Where("downloader_id IN ?", scoped)
	}
	if err := query.Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return ids, nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where("id IN ? AND status = ?", ids, PublishQueueStatusQueued).
		Updates(map[string]any{
			"status":      PublishQueueStatusCancelled,
			"next_run_at": nil,
			"started_at":  nil,
			"finished_at": nowText,
			"last_error":  strings.TrimSpace(reason),
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return nil, result.Error
	}
	return ids, nil
}

// PromoteQueuedTaskToNow 把 queued 任务的可执行时间提前到当前时刻，使队列下一轮扫描立即领取执行。
// 参数/返回：id 为任务主键；now 为当前时间；返回 error。
// 失败场景：任务不存在返回 ErrPublishQueueTaskNotFound；任务非 queued 返回 ErrPublishQueueTaskNotQueued；更新失败返回 error。
// 副作用：更新 publish_queue_tasks 的 scheduled_at/next_run_at/last_error/updated_at（状态仍保持 queued）。
// 说明：仅改时间不改状态，任务依旧由队列调度器按正常流程领取执行，
// 因此不会绕过预检查、可发种时间等限制（不满足时会被重新排队）。
func (r *PublishQueueRepository) PromoteQueuedTaskToNow(id int64, now time.Time) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return ErrPublishQueueTaskNotFound
	}

	nowText := now.Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where("id = ? AND status = ?", id, PublishQueueStatusQueued).
		Updates(map[string]any{
			"scheduled_at": nowText,
			"next_run_at":  nowText,
			"last_error":   "",
			"updated_at":   nowText,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}

	exists := int64(0)
	if err := r.store.DB.Table("publish_queue_tasks").Where("id = ?", id).Count(&exists).Error; err != nil {
		return err
	}
	if exists == 0 {
		return ErrPublishQueueTaskNotFound
	}
	return ErrPublishQueueTaskNotQueued
}

// PromoteWaveToNow 把同一批次的某一波（同 group_id + 同计划发布时间）待发布任务整体提前到当前时刻。
// 参数/返回：groupID 为队列分组；scheduledAt 为该波原计划发布时间（PublishQueueTimeLayout 文本）；
// now 为当前时间；返回实际提前的任务数与 error。
// 失败场景：DB 未初始化、参数为空或更新失败返回 error。
// 副作用：更新 publish_queue_tasks 的 scheduled_at/next_run_at/last_error/updated_at（状态仍保持 queued）。
func (r *PublishQueueRepository) PromoteWaveToNow(groupID string, scheduledAt string, now time.Time) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}
	groupID = strings.TrimSpace(groupID)
	scheduledAt = strings.TrimSpace(scheduledAt)
	if groupID == "" || scheduledAt == "" {
		return 0, nil
	}

	nowText := now.Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where("group_id = ? AND scheduled_at = ? AND status = ?", groupID, scheduledAt, PublishQueueStatusQueued).
		Updates(map[string]any{
			"scheduled_at": nowText,
			"next_run_at":  nowText,
			"last_error":   "",
			"updated_at":   nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// BatchCancelByTaskIDs 批量取消 queued 状态的队列任务（仅取消仍处于 queued 的任务，跳过其他状态）。
// 参数/返回：ids 为队列任务主键列表；reason 为取消原因；返回实际取消行数与 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：UPDATE publish_queue_tasks 状态为 cancelled。
func (r *PublishQueueRepository) BatchCancelByTaskIDs(ids []int64, reason string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}
	if len(ids) == 0 {
		return 0, nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where("id IN ? AND status = ?", ids, PublishQueueStatusQueued).
		Updates(map[string]any{
			"status":      PublishQueueStatusCancelled,
			"next_run_at": nil,
			"started_at":  nil,
			"finished_at": nowText,
			"last_error":  strings.TrimSpace(reason),
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// CleanupFinishedTasks 清理已完成任务，避免队列表无限增长。
// 参数/返回：olderThan 为截止时间；返回删除条数与 error。
// 失败场景：数据库删除失败返回 error。
// 副作用：删除 publish_queue_tasks 表中 success/failed 的旧记录。
func (r *PublishQueueRepository) CleanupFinishedTasks(olderThan time.Time) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}

	cutoffText := olderThan.Format(PublishQueueTimeLayout)
	result := r.store.DB.Table("publish_queue_tasks").
		Where(
			"status IN ? AND finished_at IS NOT NULL AND finished_at < ?",
			[]string{PublishQueueStatusSuccess, PublishQueueStatusFailed, PublishQueueStatusCancelled, PublishQueueStatusExists},
			cutoffText,
		).
		Delete(&PublishQueueTask{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// ClearFinishedTasks 清空所有已结束的队列任务（不影响待发布）。
// 参数/返回：无参数；返回删除条数与 error。
// 失败场景：DB 未初始化或删除失败返回 error。
// 副作用：删除 publish_queue_tasks 中 success/failed/cancelled/exists 的行。
//
// 「已结束」用白名单判定，而不是「不属于 queued/running/dispatched 就删」：
// 以后新增中间状态时，宁可留着也不能被误删。
// queued（待发布）、dispatched（已派发待执行）、running（正在发布）都保留 ——
// 删掉在途行会让发布线程回写失败。
func (r *PublishQueueRepository) ClearFinishedTasks() (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}

	result := r.store.DB.Table("publish_queue_tasks").
		Where("status IN ?", []string{
			PublishQueueStatusSuccess,
			PublishQueueStatusFailed,
			PublishQueueStatusCancelled,
			PublishQueueStatusExists,
		}).
		Delete(&PublishQueueTask{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// PublishQueueTaskQuery 定义发布队列任务的分页查询条件。
// 参数/返回：数值字段为 0 表示使用默认值；字符串字段为空表示不过滤；切片字段为空表示不限定。
// 失败场景：无。
// 副作用：无。
type PublishQueueTaskQuery struct {
	Page     int
	PageSize int

	Search string

	Statuses      []string
	Trigger       string
	Scene         string
	QueueGroupID  string
	TargetSite    string
	SourceSite    string
	TorrentID     string
	DownloaderIDs []string
}

// PublishQueueTaskStatusCounts 汇总队列任务在筛选范围内的状态分布（供页面顶部概览使用）。
type PublishQueueTaskStatusCounts struct {
	Total      int64 `json:"total"`
	Queued     int64 `json:"queued"`
	Dispatched int64 `json:"dispatched"`
	Running    int64 `json:"running"`
	Success    int64 `json:"success"`
	Failed     int64 `json:"failed"`
	Cancelled  int64 `json:"cancelled"`
	Exists     int64 `json:"exists"`
	// AwaitingAdd 是「站点已发布、但加种失败」的条数（与 success 互斥，单独统计）。
	AwaitingAdd int64 `json:"awaiting_add"`
}

// publishQueuePendingOrderClause 待发布任务的统一排序口径（进度页列表与队列线程领取共用同一条）。
// 语义：计划时间早的先发；同一计划时间按 id 升序，即先入队的先发（严格 FIFO，列表所见即实际发布顺序）。
// 排序语句为跨 DB 兼容写法（MySQL / PostgreSQL / SQLite 均支持），不含任何外部输入。
const publishQueuePendingOrderClause = "COALESCE(scheduled_at, next_run_at, created_at) ASC, id ASC"

// publishQueueTaskOrderClause 让「发布中/待发布（含已派发）」按计划时间升序排到最前，历史记录按完成时间倒序跟随。
// 待发布段与 claimNextRunnableTask 使用同一口径（见 publishQueuePendingOrderClause），保证列表顺序就是发布顺序。
const publishQueueTaskOrderClause = "CASE WHEN status IN ('running','queued','dispatched') THEN 0 ELSE 1 END ASC, " +
	"CASE WHEN status IN ('running','queued','dispatched') THEN COALESCE(scheduled_at, next_run_at, created_at) END ASC, " +
	"CASE WHEN status IN ('running','queued','dispatched') THEN id END ASC, " +
	"CASE WHEN status IN ('running','queued','dispatched') THEN NULL ELSE COALESCE(finished_at, updated_at, created_at) END DESC, " +
	"id DESC"

// ListTasks 按条件分页查询发布队列任务。
// 参数/返回：query 为查询条件；返回任务列表、总数与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
func (r *PublishQueueRepository) ListTasks(query PublishQueueTaskQuery) ([]PublishQueueTask, int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, 0, errors.New("publish queue repo is nil")
	}

	_, pageSize, offset := normalizePublishQueuePaging(query.Page, query.PageSize)

	var total int64
	if err := r.applyTaskFilters(r.store.DB.Model(&PublishQueueTask{}), query).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	rows := make([]PublishQueueTask, 0)
	if err := r.applyTaskFilters(r.store.DB.Model(&PublishQueueTask{}), query).
		Order(publishQueueTaskOrderClause).
		Offset(offset).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// CountTaskStatuses 统计筛选范围内的队列任务状态分布。
// 参数/返回：query 为查询条件（其中 Statuses 会被忽略）；返回状态计数与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
// 说明：刻意忽略状态筛选——页头概览需要展示整体分布，而列表可能正按某一状态过滤。
func (r *PublishQueueRepository) CountTaskStatuses(query PublishQueueTaskQuery) (PublishQueueTaskStatusCounts, error) {
	counts := PublishQueueTaskStatusCounts{}
	if r == nil || r.store == nil || r.store.DB == nil {
		return counts, errors.New("publish queue repo is nil")
	}

	query.Statuses = nil

	type statusRow struct {
		Status string `gorm:"column:status"`
		Total  int64  `gorm:"column:total"`
	}
	rows := make([]statusRow, 0)
	if err := r.applyTaskFilters(r.store.DB.Model(&PublishQueueTask{}), query).
		Select("status, COUNT(*) AS total").
		Group("status").
		Scan(&rows).Error; err != nil {
		return counts, err
	}

	for _, item := range rows {
		counts.Total += item.Total
		switch strings.TrimSpace(item.Status) {
		case PublishQueueStatusQueued:
			counts.Queued = item.Total
		case PublishQueueStatusDispatched:
			counts.Dispatched = item.Total
		case PublishQueueStatusRunning:
			counts.Running = item.Total
		case PublishQueueStatusSuccess:
			counts.Success = item.Total
		case PublishQueueStatusFailed:
			counts.Failed = item.Total
		case PublishQueueStatusCancelled:
			counts.Cancelled = item.Total
		case PublishQueueStatusExists:
			counts.Exists = item.Total
		case PublishQueueStatusAwaitingAdd:
			counts.AwaitingAdd = item.Total
		}
	}
	return counts, nil
}

// PublishQueueWave 描述一个尚未到点的发布波次：同批次内计划发布时间相同的待发布任务视为一波。
type PublishQueueWave struct {
	GroupID     string `json:"group_id" gorm:"column:group_id"`
	ScheduledAt string `json:"scheduled_at" gorm:"column:scheduled_at"`
	TaskCount   int64  `json:"task_count" gorm:"column:task_count"`
}

// ListPendingWaves 列出筛选范围内计划发布时间仍在未来的待发布波次（按计划时间升序）。
// 参数/返回：query 为查询条件（Statuses 会被忽略，固定只看 queued）；now 为当前时间；limit 为最大波次数；
// 返回波次列表与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
// 说明：scheduled_at 为该表统一的定长本地时间字符串，字符串序即时间序，可直接比较。
// 只看 scheduled_at 而忽略 next_run_at，是为了把「发布节奏分波」与「预检查/可发种时间重排队」区分开：
// 前者写 scheduled_at，后者只写 next_run_at（此时 scheduled_at 已过期），因此等待限制解除的任务不会被当成下一波。
func (r *PublishQueueRepository) ListPendingWaves(query PublishQueueTaskQuery, now time.Time, limit int) ([]PublishQueueWave, error) {
	waves := make([]PublishQueueWave, 0)
	if r == nil || r.store == nil || r.store.DB == nil {
		return waves, errors.New("publish queue repo is nil")
	}
	if limit <= 0 {
		limit = 20
	}

	query.Statuses = nil
	nowText := now.Format(PublishQueueTimeLayout)

	if err := r.applyTaskFilters(r.store.DB.Model(&PublishQueueTask{}), query).
		Where("status = ?", PublishQueueStatusQueued).
		// scheduled_at 是 DATETIME，不能判 <> ''（MySQL 报 1525），只判 IS NOT NULL。
		Where("scheduled_at IS NOT NULL AND scheduled_at > ?", nowText).
		Select("group_id, scheduled_at, COUNT(*) AS task_count").
		Group("group_id, scheduled_at").
		Order("scheduled_at ASC, group_id ASC").
		Limit(limit).
		Scan(&waves).Error; err != nil {
		return nil, err
	}
	return waves, nil
}

// ListWaveTasks 列出某一波（同 group_id + 同计划发布时间）中仍处于 queued 的任务。
// 参数/返回：groupID 为队列分组；scheduledAt 为该波计划发布时间文本；返回任务列表与 error。
// 失败场景：DB 未初始化或查询失败返回 error。
// 副作用：读取 publish_queue_tasks。
func (r *PublishQueueRepository) ListWaveTasks(groupID string, scheduledAt string) ([]PublishQueueTask, error) {
	rows := make([]PublishQueueTask, 0)
	if r == nil || r.store == nil || r.store.DB == nil {
		return rows, errors.New("publish queue repo is nil")
	}
	groupID = strings.TrimSpace(groupID)
	scheduledAt = strings.TrimSpace(scheduledAt)
	if groupID == "" || scheduledAt == "" {
		return rows, nil
	}

	if err := r.store.DB.Model(&PublishQueueTask{}).
		Where("group_id = ? AND scheduled_at = ? AND status = ?", groupID, scheduledAt, PublishQueueStatusQueued).
		Order("id ASC").
		Limit(200).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// applyTaskFilters 将查询条件拼接到 GORM 语句上（列表与状态统计共用，保证过滤口径一致）。
// 参数/返回：db 为基础语句；query 为查询条件；返回拼接后的语句。
// 失败场景：无。
// 副作用：无。
func (r *PublishQueueRepository) applyTaskFilters(db *gorm.DB, query PublishQueueTaskQuery) *gorm.DB {
	if statuses := normalizeQueueQueryValues(query.Statuses); len(statuses) > 0 {
		db = db.Where("status IN ?", statuses)
	}
	if value := strings.TrimSpace(query.Trigger); value != "" {
		db = db.Where("publish_trigger = ?", value)
	}
	if value := strings.TrimSpace(query.Scene); value != "" {
		db = db.Where("scene = ?", value)
	}
	if value := strings.TrimSpace(query.QueueGroupID); value != "" {
		db = db.Where("group_id = ?", value)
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
	if downloaderIDs := normalizeQueueQueryValues(query.DownloaderIDs); len(downloaderIDs) > 0 {
		db = db.Where("downloader_id IN ?", downloaderIDs)
	}
	if value := strings.TrimSpace(query.Search); value != "" {
		like := "%" + value + "%"
		if r.store.DBType == "postgresql" {
			db = db.Where(
				"(title ILIKE ? OR subtitle ILIKE ? OR torrent_id ILIKE ? OR target_site ILIKE ? OR source_site ILIKE ? OR task_id ILIKE ? OR group_id ILIKE ?)",
				like, like, like, like, like, like, like,
			)
		} else {
			db = db.Where(
				"(title LIKE ? OR subtitle LIKE ? OR torrent_id LIKE ? OR target_site LIKE ? OR source_site LIKE ? OR task_id LIKE ? OR group_id LIKE ?)",
				like, like, like, like, like, like, like,
			)
		}
	}
	return db
}

// normalizePublishQueuePaging 归一化分页参数（每页上限 200，避免一次拉全表）。
// 参数/返回：page/pageSize 为原始入参；返回归一化后的页码、每页条数与偏移量。
// 失败场景：无。
// 副作用：无。
func normalizePublishQueuePaging(page int, pageSize int) (int, int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	return page, pageSize, (page - 1) * pageSize
}

// normalizeQueueQueryValues 清理切片查询值（去空白、去空串，保持原顺序）。
// 参数/返回：values 为原始切片；返回清理后的切片（可能为空）。
// 失败场景：无。
// 副作用：无。
func normalizeQueueQueryValues(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, item := range values {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned
}

// InsertDispatchedTasks 批量写入「已派发」进度记录（供「立即发布」登记进度）。
// 参数/返回：tasks 为待写入记录；返回带自增 ID 的记录与 error。
// 失败场景：DB 未初始化或写入失败返回 error。
// 副作用：写入 publish_queue_tasks（status=dispatched）。
// 说明：dispatched 不会被队列调度器领取（ClaimNextRunnableTask 只领 queued），
// 这些记录只做进度展示，实际执行由调用方的实时 runner 完成并回写状态。
func (r *PublishQueueRepository) InsertDispatchedTasks(tasks []PublishQueueTask) ([]PublishQueueTask, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, errors.New("publish queue repo is nil")
	}
	if len(tasks) == 0 {
		return nil, nil
	}

	now := time.Now().Format(PublishQueueTimeLayout)
	for idx := range tasks {
		tasks[idx].Status = PublishQueueStatusDispatched
		if strings.TrimSpace(tasks[idx].Trigger) == "" {
			tasks[idx].Trigger = "batch_live"
		}
		if strings.TrimSpace(tasks[idx].CreatedAt) == "" {
			tasks[idx].CreatedAt = now
		}
		tasks[idx].UpdatedAt = now
	}

	if err := r.store.DB.Table("publish_queue_tasks").Create(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

// MarkDispatchedRunning 把已派发记录标记为「发布中」并写入实际开始时间。
// 参数/返回：id 为任务主键；startedAt 为实际开始发布时间；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（status=dispatched → running）。
func (r *PublishQueueRepository) MarkDispatchedRunning(id int64, startedAt time.Time) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ? AND status = ?", id, PublishQueueStatusDispatched).
		Updates(map[string]any{
			"status":     PublishQueueStatusRunning,
			"started_at": startedAt.Format(PublishQueueTimeLayout),
			"updated_at": nowText,
		}).Error
}

// UpdateTaskAfterAwaitingAdd 写入「待加种」：站点发布成功、但自动加入下载器失败。
// 参数/返回：id 为任务主键；result 为结果摘要 JSON；errText 为加种失败原因（写入 last_error 供列表展示）；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（status=awaiting_add，写入完成时间与失败原因）。
//
// 语义：站点上种子已经发出来了，不能算发布失败（重发只会在站点留下重复）；
// 这里单独归类，交给加种补偿线程 / 手动「重新添加到下载器」继续处理。
func (r *PublishQueueRepository) UpdateTaskAfterAwaitingAdd(id int64, result string, errText string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      PublishQueueStatusAwaitingAdd,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_error":  strings.TrimSpace(errText),
			"last_result": strings.TrimSpace(result),
			"updated_at":  nowText,
		}).Error
}

// UpdateAwaitingAddToSuccess 把「待加种」改判为「已发布」（加种补偿/手动重试成功后调用）。
// 参数/返回：id 为任务主键；result 为结果摘要；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（awaiting_add → success，清空 last_error）。只改仍处于 awaiting_add 的行。
func (r *PublishQueueRepository) UpdateAwaitingAddToSuccess(id int64, result string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ? AND status = ?", id, PublishQueueStatusAwaitingAdd).
		Updates(map[string]any{
			"status":      PublishQueueStatusSuccess,
			"finished_at": nowText,
			"last_error":  "",
			"last_result": strings.TrimSpace(result),
			"updated_at":  nowText,
		}).Error
}

// MarkDispatchedFinished 写入已派发记录的最终结果。
// 参数/返回：id 为任务主键；success 决定 success/failed；result/errText 为结果与错误摘要；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks。
func (r *PublishQueueRepository) MarkDispatchedFinished(id int64, success bool, result string, errText string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	status := PublishQueueStatusFailed
	if success {
		status = PublishQueueStatusSuccess
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      status,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_result": strings.TrimSpace(result),
			"last_error":  strings.TrimSpace(errText),
			"updated_at":  nowText,
		}).Error
}

// MarkDispatchedExists 把已派发记录标记为「已存在」（发布成功但目标站点早已存在该种子）。
// 参数/返回：id 为任务主键；result 为结果摘要；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（dispatched/running → exists）。
func (r *PublishQueueRepository) MarkDispatchedExists(id int64, result string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      PublishQueueStatusExists,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_result": strings.TrimSpace(result),
			"last_error":  "",
			"updated_at":  nowText,
		}).Error
}

// MarkDispatchedAwaitingAdd 把已派发记录标记为「待加种」（站点发布成功但自动加种失败）。
// 参数/返回：id 为任务主键；result 为结果摘要；errText 为加种失败原因；返回 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（dispatched/running → awaiting_add）。
func (r *PublishQueueRepository) MarkDispatchedAwaitingAdd(id int64, result string, errText string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return errors.New("publish queue repo is nil")
	}
	if id <= 0 {
		return nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	return r.store.DB.Table("publish_queue_tasks").
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      PublishQueueStatusAwaitingAdd,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_result": strings.TrimSpace(result),
			"last_error":  strings.TrimSpace(errText),
			"updated_at":  nowText,
		}).Error
}

// MarkDispatchedCancelled 把仍处于「已派发」状态的记录标记为已取消（批次被用户取消时使用）。
// 参数/返回：ids 为任务主键列表；reason 为取消原因；返回受影响条数与 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（dispatched → cancelled）。
func (r *PublishQueueRepository) MarkDispatchedCancelled(ids []int64, reason string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}

	cleaned := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			cleaned = append(cleaned, id)
		}
	}
	if len(cleaned) == 0 {
		return 0, nil
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	text := strings.TrimSpace(reason)
	if text == "" {
		text = "批次已取消"
	}

	result := r.store.DB.Table("publish_queue_tasks").
		Where("id IN ? AND status = ?", cleaned, PublishQueueStatusDispatched).
		Updates(map[string]any{
			"status":      PublishQueueStatusCancelled,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_result": text,
			"last_error":  "",
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// publishQueueStaleRunningMaxAge 是「发布中」任务允许被重启回收的时限。
// 超过该时限说明中断已久（进程早已不在），重跑会把过期内容重新发到站点，
// 因此直接判失败，交由人工在进度页决定是否重试。
const publishQueueStaleRunningMaxAge = 24 * time.Hour

// RequeueStaleRunningTasks 启动时处理残留的「发布中」任务。
// 参数/返回：now 为当前时间；返回（放回队列条数, 判失败条数, error）。
// 规则：中断时间在 publishQueueStaleRunningMaxAge 内 → running 回退为 queued 重新排队；
// 更早的（或 started_at/created_at 都缺失的）→ 直接置为 failed 并写明原因，不自动重跑。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks 的 status/started_at/finished_at/last_error/updated_at。
// 说明：任务的实际执行者只存在于进程内，进程重启后不可能还有任务在跑，因此必须回收，
// 否则进度页会长期挂着「发布中」僵尸行、破坏「列表顺序 = 实际发布顺序」。
// 但历史上不限时限的回收把 2026-08-01 的一条僵尸任务重新发到了目标站（站点判为 exists
// 并更新了种子信息），故加时限保护。前提：按单实例部署（生产为单容器），每实例启动只跑一次。
func (r *PublishQueueRepository) RequeueStaleRunningTasks(now time.Time) (int64, int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, 0, errors.New("publish queue repo is nil")
	}

	nowText := now.Format(PublishQueueTimeLayout)
	cutoffText := now.Add(-publishQueueStaleRunningMaxAge).Format(PublishQueueTimeLayout)

	discarded := r.store.DB.Table("publish_queue_tasks").
		Where("status = ?", PublishQueueStatusRunning).
		Where("COALESCE(started_at, created_at) < ?", cutoffText).
		Updates(map[string]any{
			"status":      PublishQueueStatusFailed,
			"finished_at": nowText,
			"last_error":  fmt.Sprintf("任务中断已超过 %d 小时，重启时未自动重跑", int(publishQueueStaleRunningMaxAge/time.Hour)),
			"updated_at":  nowText,
		})
	if discarded.Error != nil {
		return 0, 0, discarded.Error
	}

	requeued := r.store.DB.Table("publish_queue_tasks").
		Where("status = ?", PublishQueueStatusRunning).
		Updates(map[string]any{
			"status":     PublishQueueStatusQueued,
			"started_at": nil,
			"last_error": "服务重启，任务已放回队列重新排队",
			"updated_at": nowText,
		})
	if requeued.Error != nil {
		return requeued.RowsAffected, discarded.RowsAffected, requeued.Error
	}
	return requeued.RowsAffected, discarded.RowsAffected, nil
}

// FailStaleDispatchedTasks 把残留的「已派发」记录标记为失败。
// 参数/返回：reason 为失败原因；返回受影响条数与 error。
// 失败场景：DB 未初始化或更新失败返回 error。
// 副作用：更新 publish_queue_tasks（dispatched → failed）。
// 说明：dispatched 记录依赖进程内的实时 runner 推进，服务重启后没有任何线程会再执行它们，
// 因此启动时统一标记为失败，避免进度页出现永远「待发布」的僵尸记录。
func (r *PublishQueueRepository) FailStaleDispatchedTasks(reason string) (int64, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return 0, errors.New("publish queue repo is nil")
	}

	nowText := time.Now().Format(PublishQueueTimeLayout)
	text := strings.TrimSpace(reason)
	if text == "" {
		text = "服务重启，任务未执行"
	}

	result := r.store.DB.Table("publish_queue_tasks").
		Where("status = ?", PublishQueueStatusDispatched).
		Updates(map[string]any{
			"status":      PublishQueueStatusFailed,
			"next_run_at": nil,
			"finished_at": nowText,
			"last_result": text,
			"last_error":  text,
			"updated_at":  nowText,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
