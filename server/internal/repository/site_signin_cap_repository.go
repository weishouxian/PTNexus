package repository

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// SiteSigninCap 记录单个站点的「签到执行历史」：签到入口在哪、最近一次执行结果、
// 累计签到成功次数。
//
// 为什么单独一张表，而不是塞进 site_task_states：
//   - 生命周期不同。签到是站点级资产，任务快照（tasks_json / tasks_fetched_at）
//     会随抓取失败、站点改版、用户清空任务而重写，两者混在一起已经出过一次事故
//     （saveSiteSnapshot 全量 Save 把刚写好的签到列覆盖回去）。
//   - 需要独立的审计信息。执行次数、首次记录时间、累计签到成功次数没有地方放。
//   - 需要独立查询。「哪些站点签过、签了几次」应当是直接可查的一行行记录，而不是从快照表里筛列。
//
// ⚠️ 签到能力本身不在这里判断：入口由 sitetask/signin_targets.go 的静态清单决定，
// 本表只提供历史状态（status / last_sign_at / sign_count / last_result）。
//
// 一行一个站点，site_code 唯一；站点被删除时由调用方清理这一行。
type SiteSigninCap struct {
	ID       int64  `json:"id" gorm:"column:id;primaryKey"`
	SiteCode string `json:"site_code" gorm:"column:site_code;size:64;uniqueIndex"`
	Nickname string `json:"nickname" gorm:"column:nickname;size:128"`

	// Support: attendance（已配置签到页）/ none（未配置）；老库可能残留 task / unknown 历史值。
	Support string `json:"support" gorm:"column:support;size:16"`
	// Path 是签到页路径（/attendance.php 等，由静态清单给出）。
	Path string `json:"path" gorm:"column:path;size:64"`
	// Method 是签到动作方法（POST / GET），空表示走页面解析。
	Method string `json:"method" gorm:"column:method;size:8"`
	// Status: signed（今日已签）/ unsigned（可签）/ unknown
	Status string `json:"status" gorm:"column:status;size:16"`
	// Message 是最近一次的说明（失败原因或执行结论），前端 tooltip 直接展示。
	Message string `json:"message" gorm:"column:message;size:512"`

	// ProbedAt 是首次记录该站签到的时间；CheckedAt 是最近一次执行的时间。
	ProbedAt  string `json:"probed_at" gorm:"column:probed_at;size:32"`
	CheckedAt string `json:"checked_at" gorm:"column:checked_at;size:32"`
	// ProbeCount 是累计执行次数（打开签到页或调用接口都算一次）。
	ProbeCount int `json:"probe_count" gorm:"column:probe_count"`

	// LastResult 是最近一次签到执行结果（success / skip / fail / browser），空表示还没执行过。
	// browser 表示「站点要求 Cloudflare Turnstile 之类的人机验证，服务端签不了，
	// 已交给浏览器扩展代签」——它不是失败，但也不算签成。
	LastResult string `json:"last_result" gorm:"column:last_result;size:16"`
	LastSignAt string `json:"last_sign_at" gorm:"column:last_sign_at;size:32"`
	// SignCount 是累计签到成功次数（只有真正签成才加，跳过不算）。
	SignCount int `json:"sign_count" gorm:"column:sign_count"`

	// BrowserRequired 标记该站最近一次签到必须由浏览器完成（Turnstile / hCaptcha 这类
	// 需要真实浏览器执行 JS 的验证）。浏览器扩展据此拉取代签清单；
	// 签成或确认今日已签后由签到链路自动清零，不会一直挂着。
	BrowserRequired bool `json:"browser_required" gorm:"column:browser_required"`

	CreatedAt string `json:"created_at" gorm:"column:created_at;size:32"`
	UpdatedAt string `json:"updated_at" gorm:"column:updated_at;size:32"`
}

// TableName 指定签到能力表名。
func (SiteSigninCap) TableName() string { return "site_signin_caps" }

// SiteSigninCapRepository 封装签到能力记录的读写。
type SiteSigninCapRepository struct {
	store *Store
}

// NewSiteSigninCapRepository 创建签到能力仓库。
func NewSiteSigninCapRepository(store *Store) *SiteSigninCapRepository {
	return &SiteSigninCapRepository{store: store}
}

// Migrate 确保 site_signin_caps 表存在（列结构由 GORM 推导，三方言通用）。
func (r *SiteSigninCapRepository) Migrate() error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.AutoMigrate(&SiteSigninCap{})
}

// List 返回全部签到能力记录，按昵称排序（前端/脚本直接遍历）。
func (r *SiteSigninCapRepository) List() ([]SiteSigninCap, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, nil
	}
	var items []SiteSigninCap
	err := r.store.DB.Order("nickname ASC").Find(&items).Error
	return items, err
}

// GetBySiteCode 按站点代码取单条记录，不存在时返回空结构且 err 为 nil。
func (r *SiteSigninCapRepository) GetBySiteCode(siteCode string) (SiteSigninCap, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return SiteSigninCap{}, nil
	}
	var cap SiteSigninCap
	err := r.store.DB.Where("site_code = ?", strings.TrimSpace(siteCode)).First(&cap).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SiteSigninCap{}, nil
		}
		return SiteSigninCap{}, err
	}
	return cap, nil
}

// Save 按 site_code 覆盖写入一条能力记录（不存在则新建）。
//
// 参数/返回：cap.SiteCode 必须非空；返回 error 表示写库失败。
// 失败场景：数据库未初始化、站点代码为空、写入失败。
// 副作用：新增或更新 site_signin_caps 一行。
//
// 说明：不做「Update 影响行数」判断 —— MySQL 未开 clientFoundRows 时更新同值会返回 0 行，
// 走 Get + Save 才能稳定区分「不存在」与「没变化」。
func (r *SiteSigninCapRepository) Save(cap SiteSigninCap) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	code := strings.TrimSpace(cap.SiteCode)
	if code == "" {
		return errors.New("站点代码不能为空")
	}
	cap.SiteCode = code
	now := time.Now().In(DatabaseTimeZone).Format("2006-01-02 15:04:05")
	cap.UpdatedAt = now

	existing, err := r.GetBySiteCode(code)
	if err != nil {
		return err
	}
	if existing.ID > 0 {
		cap.ID = existing.ID
		if cap.CreatedAt == "" {
			cap.CreatedAt = existing.CreatedAt
		}
		// ProbedAt 只记首次：站点改版后能力变了也算「同一个站点的连续观测」。
		if cap.ProbedAt == "" {
			cap.ProbedAt = existing.ProbedAt
		}
	} else if cap.CreatedAt == "" {
		cap.CreatedAt = now
	}
	if cap.ProbedAt == "" {
		cap.ProbedAt = now
	}
	return r.store.DB.Save(&cap).Error
}

// Delete 删除某个站点的能力记录（站点被删除时调用，避免残留脏行）。
func (r *SiteSigninCapRepository) Delete(siteCode string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.Where("site_code = ?", strings.TrimSpace(siteCode)).Delete(&SiteSigninCap{}).Error
}
