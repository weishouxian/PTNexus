package repository

import (
	"database/sql"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// publishStatCountedStatuses 是「站点发布数」统计计入的状态。
//
// 口径与发种日志页的发布状态分组保持一致：
//   - success / edited → 成功（edited 是发布成功后又被编辑，仍算成功）
//   - exists           → 已存在（站点上本来就有该种子）
//   - failed / pre_check_limit → 失败
//
// queued / running / dispatched（排队或执行中）与 invalidated（种子被删导致作废）不计入。
var publishStatCountedStatuses = []string{"success", "edited", "exists", "failed", "pre_check_limit"}

// publishStatTimeColumn 是「站点发布数」用来归日的时间列。
//
// 必须用 finished_at（出结果的时刻）而不是 created_at（入队时刻）：定时发种/批量转种会一次性
// 把整批任务入队，再按间隔一条条发出去，一条任务常常在入队的第二天才真正发完。
// 按 created_at 归日时，今天的发布会全部算到入队那天，当天的报表就是空的。
// finished_at 为空说明这条记录还没出结果（排队中），此时回退 created_at 只为兼容历史数据。
const publishStatTimeColumn = "COALESCE(finished_at, created_at)"

// PublishStatsDaily 是「站点发布数」的按天汇总表：每个站点每天一行。
//
// 为什么单独建表：publish_logs 是逐条日志，长期会很大；报表页只需要「某站某天发布成功/已存在/失败各多少」，
// 把聚合结果固化下来后，按区间查询就是一次窄表扫描，不用每次对日志表做 GROUP BY。
// 数据由 service/stats 的结算逻辑从 publish_logs 生成（先删后插，幂等）。
type PublishStatsDaily struct {
	ID int64 `json:"id" gorm:"column:id;primaryKey"`
	// ⚠️ 复合唯一索引里的 string 必须给 size：MySQL 会把未指定长度的 string 建成 longtext，
	// longtext 上建索引会直接报 Error 1170。
	StatDate string `json:"stat_date" gorm:"column:stat_date;size:10;uniqueIndex:uk_publish_stats_daily,priority:1"`
	SiteCode string `json:"site_code" gorm:"column:site_code;size:64;uniqueIndex:uk_publish_stats_daily,priority:2"`
	// SiteName 是结算当时的站点昵称快照（站点改名后展示仍以 sites 表为准）。
	SiteName     string `json:"site_name" gorm:"column:site_name;size:128"`
	SuccessCount int64  `json:"success_count" gorm:"column:success_count"`
	ExistsCount  int64  `json:"exists_count" gorm:"column:exists_count"`
	FailedCount  int64  `json:"failed_count" gorm:"column:failed_count"`
	UpdatedAt    string `json:"updated_at" gorm:"column:updated_at;size:32"`
}

func (PublishStatsDaily) TableName() string { return "publish_stats_daily" }

// PublishLogDailyStatusRow 是 publish_logs 按「日期 + 目标站点 + 状态」聚合的一行。
type PublishLogDailyStatusRow struct {
	StatDate   string `gorm:"column:stat_date"`
	TargetSite string `gorm:"column:target_site"`
	Status     string `gorm:"column:status"`
	Total      int64  `gorm:"column:total"`
}

// SiteNicknameOption 是「站点代码 + 昵称」的展示项，供前端下拉/图例使用。
type SiteNicknameOption struct {
	SiteCode string `json:"site_code" gorm:"column:site"`
	Nickname string `json:"nickname" gorm:"column:nickname"`
	// Tags 是 sites.tags 的原始 JSON 串（如 ["电影","剧集"]），由 ParseSiteTags 解码。
	Tags string `json:"tags" gorm:"column:tags"`
}

// ParseSiteTags 把 sites.tags 的原始值解码成标签数组。
// 参数/返回：raw 为库里的字符串（JSON 数组或逗号分隔，空串/非法值都安全）；返回去重后的标签。
// 说明：复用站点标签的通用解析，避免报表页和其它页面出现两套标签口径。
func ParseSiteTags(raw string) []string {
	return siteStringListFromAny(raw)
}

// MigratePublishStatsDaily 确保 publish_stats_daily 表存在（列结构由 GORM 推导，三方言通用）。
func (r *StatsRepository) MigratePublishStatsDaily() error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.AutoMigrate(&PublishStatsDaily{})
}

// QueryPublishLogDailyStatus 统计 [start, end] 内 publish_logs 按天 + 目标站点 + 状态的条数。
//
// 参数/返回：start/end 为 "YYYY-MM-DD HH:MM:SS"（数据库时区，闭区间）；返回按日期升序的聚合行。
// 失败场景：数据库未初始化返回空列表；查询失败返回错误。
// 副作用：无（只读）。
//
// 说明：① target_site 存的是站点昵称，调用方负责映射回站点代码；
// ② 日期按 publishStatTimeColumn（完成时间）归日，不是入队时间，见该常量说明。
func (r *StatsRepository) QueryPublishLogDailyStatus(start, end string) ([]PublishLogDailyStatusRow, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, nil
	}
	placeholders := make([]string, 0, len(publishStatCountedStatuses))
	args := make([]any, 0, len(publishStatCountedStatuses)+2)
	// 时间列在三种方言下都能和 "YYYY-MM-DD HH:MM:SS" 字符串比较：
	// sqlite 是 TEXT 字典序，mysql / postgresql 走隐式类型转换。
	args = append(args, strings.TrimSpace(start), strings.TrimSpace(end))
	for _, status := range publishStatCountedStatuses {
		placeholders = append(placeholders, "?")
		args = append(args, status)
	}

	query := fmt.Sprintf(`
		SELECT %s AS stat_date,
		       target_site,
		       status,
		       COUNT(*) AS total
		FROM publish_logs
		WHERE %s >= ? AND %s <= ? AND status IN (%s)
		GROUP BY stat_date, target_site, status
		ORDER BY stat_date
	`, r.publishTimeGroupExpr("day"), publishStatTimeColumn, publishStatTimeColumn, strings.Join(placeholders, ","))

	rows := make([]PublishLogDailyStatusRow, 0)
	if err := r.store.DB.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// SettledPublishStatDates 返回 [start, end] 内已经在 publish_stats_daily 里结算过的日期集合。
// 参数/返回：start/end 为 YYYY-MM-DD；返回「日期 → struct{}{}」集合。
// 失败场景：数据库未初始化返回空集合；查询失败返回错误。
// 副作用：无（只读）。
func (r *StatsRepository) SettledPublishStatDates(start, end string) (map[string]struct{}, error) {
	result := map[string]struct{}{}
	if r == nil || r.store == nil || r.store.DB == nil {
		return result, nil
	}
	dates := make([]string, 0)
	if err := r.store.DB.Model(&PublishStatsDaily{}).
		Where("stat_date >= ? AND stat_date <= ?", strings.TrimSpace(start), strings.TrimSpace(end)).
		Distinct("stat_date").
		Pluck("stat_date", &dates).Error; err != nil {
		return result, err
	}
	for _, date := range dates {
		if trimmed := strings.TrimSpace(date); trimmed != "" {
			result[trimmed] = struct{}{}
		}
	}
	return result, nil
}

// ReplacePublishStatDates 用新聚合结果覆盖若干天的站点发布统计（同一事务内先删后插）。
//
// 参数/返回：dates 为要覆盖的 YYYY-MM-DD 列表；rows 为这些天的新数据（可为空，表示这些天没有发布）。
// 失败场景：数据库未初始化（直接返回）、事务失败。
// 副作用：删除并重写 publish_stats_daily 中这些日期的行。
//
// 为什么按「日期」整体覆盖而不是逐行 upsert：某天某个站点可能从「有记录」变成「没有记录」
// （日志被清理 / 状态改判），只 upsert 会留下脏行；整天覆盖才能保证结果与日志表一致。
func (r *StatsRepository) ReplacePublishStatDates(dates []string, rows []PublishStatsDaily) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	cleaned := make([]string, 0, len(dates))
	for _, date := range dates {
		if trimmed := strings.TrimSpace(date); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	return r.store.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("stat_date IN ?", cleaned).Delete(&PublishStatsDaily{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.CreateInBatches(rows, 200).Error
	})
}

// ListPublishStatsDaily 返回 [start, end] 内的站点发布统计（按日期升序）。
// 参数/返回：start/end 为 YYYY-MM-DD；区间非法时返回空列表。
// 失败场景：数据库未初始化返回空列表；查询失败返回错误。
// 副作用：无（只读）。
func (r *StatsRepository) ListPublishStatsDaily(start, end string) ([]PublishStatsDaily, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, nil
	}
	from := strings.TrimSpace(start)
	to := strings.TrimSpace(end)
	if from == "" || to == "" || from > to {
		return nil, nil
	}
	rows := make([]PublishStatsDaily, 0)
	if err := r.store.DB.
		Where("stat_date >= ? AND stat_date <= ?", from, to).
		Order("stat_date ASC, site_code ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListSiteNicknames 返回全部站点的「代码 → 昵称」映射（按发布顺序排序）。
// 参数/返回：无入参；返回站点代码与昵称列表。
// 失败场景：数据库未初始化返回空列表；查询失败返回错误。
// 副作用：无（只读）。
//
// 用途：publish_logs.target_site 存的是昵称，结算时需要映射回站点代码；
// 前端下拉也用它展示昵称。
func (r *StatsRepository) ListSiteNicknames() ([]SiteNicknameOption, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil, nil
	}
	rows := make([]SiteNicknameOption, 0)
	if err := r.store.DB.Raw(`
		SELECT TRIM(site) AS site, nickname, COALESCE(tags, '') AS tags
		FROM sites
		WHERE site IS NOT NULL AND TRIM(site) != ''
		ORDER BY sort_order, nickname
	`).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// EarliestPublishDate 返回 publish_logs 里最早一条「会计入统计」的记录的日期（YYYY-MM-DD）。
// 参数/返回：无入参；表空或未初始化时返回空串。
// 失败场景：查询失败返回错误。
// 副作用：无（只读）。
//
// 用途：「全部时间」的区间起点。
func (r *StatsRepository) EarliestPublishDate() (string, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return "", nil
	}
	placeholders := make([]string, 0, len(publishStatCountedStatuses))
	args := make([]any, 0, len(publishStatCountedStatuses))
	for _, status := range publishStatCountedStatuses {
		placeholders = append(placeholders, "?")
		args = append(args, status)
	}
	var earliest sql.NullString
	if err := r.store.DB.Raw(fmt.Sprintf(`
		SELECT MIN(%s)
		FROM publish_logs
		WHERE status IN (%s)
	`, publishStatTimeColumn, strings.Join(placeholders, ",")), args...).Scan(&earliest).Error; err != nil {
		return "", err
	}
	if !earliest.Valid {
		return "", nil
	}
	// sqlite/mysql 返回 "2026-11-28 10:00:00"，postgresql 经 database/sql 转成 RFC3339，
	// 两者前 10 位都是日期，统一截断即可。
	trimmed := strings.TrimSpace(earliest.String)
	if len(trimmed) < 10 {
		return "", nil
	}
	return trimmed[:10], nil
}

// publishTimeGroupExpr 返回 publish_logs 按时间桶分组的表达式。
// 参数/返回：granularity 为 day（YYYY-MM-DD）或 month（YYYY-MM）。
// 失败场景：无。
// 副作用：无，仅拼接 SQL 片段。
//
// 时间列固定用 publishStatTimeColumn（完成时间优先），保证分桶与 WHERE 区间筛选同一口径。
func (r *StatsRepository) publishTimeGroupExpr(granularity string) string {
	format := "%Y-%m-%d"
	if strings.EqualFold(strings.TrimSpace(granularity), "month") {
		format = "%Y-%m"
	}
	switch r.store.DBType {
	case "mysql":
		return "DATE_FORMAT(" + publishStatTimeColumn + ", '" + format + "')"
	case "postgresql":
		pgFormat := strings.ReplaceAll(format, "%Y", "YYYY")
		pgFormat = strings.ReplaceAll(pgFormat, "%m", "MM")
		pgFormat = strings.ReplaceAll(pgFormat, "%d", "DD")
		return "TO_CHAR(" + publishStatTimeColumn + ", '" + pgFormat + "')"
	default:
		return "STRFTIME('" + format + "', " + publishStatTimeColumn + ")"
	}
}
