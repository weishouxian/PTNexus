package repository

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// SiteTaskState 表示单个站点的「自动领取任务」配置与最近一次执行结果。
// 参数/返回：字段一一映射 site_task_states 表，每个站点一行。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅承载数据。
//
// 设计要点：
//   - 计划不是存「下次执行时间」而是存「基准时间 + 第几次」，因为用户的口径是
//     第 k 次执行 = 基准时间 + k × (间隔 + 延后)，延后是累计的（见 schedule.go）；
//     只存 next_run_at 的话，漏跑一轮之后延迟就对不上了。
//   - tasks_json 存最近一次抓到的任务快照，前端刷新页面时不必再去站点抓一遍。
type SiteTaskState struct {
	ID       int64  `json:"id" gorm:"column:id;primaryKey"`
	SiteCode string `json:"site_code" gorm:"column:site_code;size:64;uniqueIndex"`
	Nickname string `json:"nickname" gorm:"column:nickname;size:128"`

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

	LastRunAt   string `json:"last_run_at" gorm:"column:last_run_at;size:32"`
	LastStatus  string `json:"last_status" gorm:"column:last_status;size:16"` // ok / fail
	LastMessage string `json:"last_message" gorm:"column:last_message;size:512"`
	LastClaimed int    `json:"last_claimed" gorm:"column:last_claimed"`

	// TaskPath 记录该站实际可用的任务页路径（/task.php 或 /tasks.php），下次直接用，少一次 404 试探。
	TaskPath       string `json:"task_path" gorm:"column:task_path;size:64"`
	TasksJSON      string `json:"-" gorm:"column:tasks_json;type:text"`
	TasksFetchedAt string `json:"tasks_fetched_at" gorm:"column:tasks_fetched_at;size:32"`

	// 签到能力：签到入口由 sitetask/signin_targets.go 的静态清单决定（口径见 sitetask/signin.go）。
	//   SigninSupport: attendance（已配置签到页）/ none（未配置）
	//   SigninStatus:  signed（今日已签）/ unsigned（可签）/ unknown
	// 老库升级后可能残留历史值（task / unknown），读取时一律归一到上面两档。
	// 这两列与任务快照同表：签到是站点级能力，一行一个站，不需要再开一张表。
	SigninSupport   string `json:"signin_support" gorm:"column:signin_support;size:16"`
	SigninPath      string `json:"signin_path" gorm:"column:signin_path;size:64"`
	SigninStatus    string `json:"signin_status" gorm:"column:signin_status;size:16"`
	SigninMessage   string `json:"signin_message" gorm:"column:signin_message;size:512"`
	SigninCheckedAt string `json:"signin_checked_at" gorm:"column:signin_checked_at;size:32"`
	SigninLastAt    string `json:"signin_last_at" gorm:"column:signin_last_at;size:32"`

	CreatedAt string `json:"created_at" gorm:"column:created_at;size:32"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at;size:32"`
}

func (SiteTaskState) TableName() string { return "site_task_states" }

// SiteTaskRepository 封装站点自动领取任务配置的读写。
type SiteTaskRepository struct {
	store *Store
}

// NewSiteTaskRepository 创建自动领取任务仓库。
func NewSiteTaskRepository(store *Store) *SiteTaskRepository {
	return &SiteTaskRepository{store: store}
}

// Migrate 确保 site_task_states 表存在（列结构由 GORM 推导，三方言通用）。
func (r *SiteTaskRepository) Migrate() error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.AutoMigrate(&SiteTaskState{})
}

// List 返回全部站点的自动领取配置，按昵称排序。
func (r *SiteTaskRepository) List() ([]SiteTaskState, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, nil
	}
	var states []SiteTaskState
	err := r.store.DB.Order("nickname ASC").Find(&states).Error
	return states, err
}

// GetBySiteCode 按站点代码取单条配置，不存在时返回空结构且 err 为 nil。
func (r *SiteTaskRepository) GetBySiteCode(siteCode string) (SiteTaskState, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return SiteTaskState{}, nil
	}
	var state SiteTaskState
	err := r.store.DB.Where("site_code = ?", strings.TrimSpace(siteCode)).First(&state).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SiteTaskState{}, nil
		}
		return SiteTaskState{}, err
	}
	return state, nil
}

// Save 按 site_code 覆盖写入整条配置（不存在则新建）。
// 参数/返回：state.SiteCode 必须非空；返回 error 表示写库失败。
// 失败场景：数据库未初始化、站点代码为空、写入失败。
// 副作用：新增或更新 site_task_states 一行。
//
// 说明：配置与执行结果同表，调用方负责先把旧值读出来再改需要的字段，
// 这里不做「空值不覆盖」的合并（否则无法把 last_message 清空）。
func (r *SiteTaskRepository) Save(state SiteTaskState) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	code := strings.TrimSpace(state.SiteCode)
	if code == "" {
		return errors.New("站点代码不能为空")
	}
	state.SiteCode = code
	now := time.Now().In(DatabaseTimeZone).Format("2006-01-02 15:04:05")
	state.UpdatedAt = now

	existing, err := r.GetBySiteCode(code)
	if err != nil {
		return err
	}
	if existing.ID > 0 {
		state.ID = existing.ID
		if state.CreatedAt == "" {
			state.CreatedAt = existing.CreatedAt
		}
		return r.store.DB.Save(&state).Error
	}
	if state.CreatedAt == "" {
		state.CreatedAt = now
	}
	return r.store.DB.Create(&state).Error
}

// Delete 删除指定站点的配置（站点被删/重置时用）。
func (r *SiteTaskRepository) Delete(siteCode string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.Where("site_code = ?", strings.TrimSpace(siteCode)).Delete(&SiteTaskState{}).Error
}
