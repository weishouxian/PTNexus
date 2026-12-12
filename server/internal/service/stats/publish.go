package stats

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// ErrInvalidPublishRange 表示发布数查询的日期范围不合法，接口层据此返回 400。
var ErrInvalidPublishRange = errors.New("发布数查询参数不合法")

// 本文件实现「站点发布数」：以 publish_stats_daily 为数据源，按站点汇总某段时间的
// 发布成功 / 已存在 / 失败条数。
//
// 数据链条：
//  1. 结算：把 publish_logs 按「完成日期 + 目标站点 + 状态」聚合，写进 publish_stats_daily（每个站点每天一行）；
//  2. 查询：报表页只读这张表，按区间求和后按站点输出，不再每次扫日志表。
//
// 归日口径：用 publish_logs.finished_at（出结果的时刻），不是 created_at（入队时刻）。
// 定时发种会一次性入队几十上百条任务再按间隔慢慢发，按入队时间归日会让「今天的发布」全算到昨天。
//
// 结算策略：补「表里还没有的日期」+「今天」+「最近 publishResettleWindowDays 天」。
// 这样首次查「全部时间」会把历史补齐，之后每次查询只重算最近一周，成本很低；
// 重算窗口是为了兜住「队列里迟到的完成记录」——它们落地那天可能已经结算过了。

const (
	// PublishRangeAll 是 from 的特殊值：从 publish_logs 最早一条统计记录开始。
	PublishRangeAll = "all"

	// publishMaxRangeDays 是查询的最大跨度（10 年）：「全部时间」要能覆盖上线以来全部历史。
	publishMaxRangeDays = 3660
	// publishDefaultRangeDays 是未传 from/to 时的默认跨度（近 30 天，含今天）。
	publishDefaultRangeDays = 30
	// publishResettleWindowDays 是「每次查询都重算」的最近天数。
	//
	// 发布记录按「完成时间」归日，而队列任务是提前入队的：一条昨天入队的任务可能在今天才发完，
	// 于是它会被记到今天。如果某个日期结算过就永不重算，这些「迟到完成」的记录会永久丢失
	// （2026-12-08 实测：当天 17 条成功、94 条仍在排队，全部挂在 12-07 的入队时间上）。
	// 重算窗口保证它们落地后至少在一周内被补算进去。
	publishResettleWindowDays = 7

	publishDateLayout = "2006-01-02"
	// publishDayStart/publishDayEnd 把自然日扩成闭区间时间点，用于和「完成时间」比较。
	publishDayStart = " 00:00:00"
	publishDayEnd   = " 23:59:59"

	publishLogModule = "站点发布数"
)

// PublishSiteMonthStat 是某站点在某一个自然月内的发布数，供「按月」视图逐月展示。
type PublishSiteMonthStat struct {
	// Month 为 YYYY-MM。
	Month   string `json:"month"`
	Success int64  `json:"success"`
	Exists  int64  `json:"exists"`
	Failed  int64  `json:"failed"`
	Total   int64  `json:"total"`
}

// PublishSiteStat 是某个站点在查询区间内的发布数汇总。
type PublishSiteStat struct {
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	// Tags 是站点标签，前端据此按标签筛选站点（没有标签时为空数组）。
	Tags []string `json:"tags"`
	// Success 含 success / edited；Exists 为站点已存在；Failed 含 failed / pre_check_limit。
	Success int64 `json:"success"`
	Exists  int64 `json:"exists"`
	Failed  int64 `json:"failed"`
	Total   int64 `json:"total"`
	// Months 是按 MonthAxis 顺序铺满的逐月明细（缺月补 0），Total 即这些月份的合计。
	Months []PublishSiteMonthStat `json:"months"`
}

// PublishStats 是「站点发布数」接口的完整返回。
type PublishStats struct {
	From string `json:"from"`
	To   string `json:"to"`
	Days int    `json:"days"`
	// MonthAxis 是区间覆盖的自然月（YYYY-MM，升序），前端「按月」视图据此逐月画柱。
	MonthAxis []string `json:"month_axis"`
	// Sites 是区间内有发布记录的站点（按合计降序），前端据此画柱状图并提供筛选。
	Sites        []PublishSiteStat `json:"sites"`
	TotalSuccess int64             `json:"total_success"`
	TotalExists  int64             `json:"total_exists"`
	TotalFailed  int64             `json:"total_failed"`
	Total        int64             `json:"total"`
}

// GetPublishStats 返回区间内各站点的发布数（含逐月明细）。
// 参数/返回：from/to 为 YYYY-MM-DD（空则默认近 30 天，from 传 "all" 表示「全部时间」）。
// 失败场景：日期格式非法、跨度超限（10 年）、数据库查询失败。
// 副作用：会把 publish_logs 的聚合结果写进 publish_stats_daily（结算）。
func (s *Service) GetPublishStats(from, to string) (PublishStats, error) {
	from = s.resolvePublishFrom(from)
	start, end, err := resolvePublishRange(from, to)
	if err != nil {
		return PublishStats{}, err
	}

	result := PublishStats{
		From:      start.Format(publishDateLayout),
		To:        end.Format(publishDateLayout),
		Days:      int(end.Sub(start).Hours()/24) + 1,
		MonthAxis: publishMonthAxis(start, end),
		Sites:     []PublishSiteStat{},
	}
	if s == nil || s.repo == nil {
		return result, nil
	}

	// 结算失败不阻断查询：读到的可能是略旧的数据，但页面还能用。
	if err := s.settlePublishStats(start, end); err != nil {
		logx.Warnf(publishLogModule, "结算站点发布数失败，改为直接读表 from=%s to=%s err=%v", result.From, result.To, err)
	}

	rows, err := s.repo.ListPublishStatsDaily(result.From, result.To)
	if err != nil {
		return result, err
	}

	nicknames := map[string]string{}
	siteTags := map[string][]string{}
	if sites, err := s.repo.ListSiteNicknames(); err == nil {
		for _, site := range sites {
			code := strings.TrimSpace(site.SiteCode)
			if code == "" {
				continue
			}
			nicknames[code] = strings.TrimSpace(site.Nickname)
			siteTags[code] = repository.ParseSiteTags(site.Tags)
		}
	}

	// 月份索引：stat_date 是 YYYY-MM-DD，取前 7 位定位到 MonthAxis 的下标。
	monthIndex := make(map[string]int, len(result.MonthAxis))
	for i, key := range result.MonthAxis {
		monthIndex[key] = i
	}

	// 按站点汇总区间内的发布数：前端据此画柱状图，并作为站点筛选的候选列表。
	aggregated := map[string]*PublishSiteStat{}
	for _, row := range rows {
		code := strings.TrimSpace(row.SiteCode)
		if code == "" {
			continue
		}
		item, ok := aggregated[code]
		if !ok {
			item = &PublishSiteStat{
				SiteCode: code,
				Nickname: firstNonEmptyString(nicknames[code], row.SiteName, code),
				Tags:     siteTags[code],
				Months:   newPublishMonthStats(result.MonthAxis),
			}
			aggregated[code] = item
		}
		item.Success += row.SuccessCount
		item.Exists += row.ExistsCount
		item.Failed += row.FailedCount

		// 逐月明细：落在区间外的日期直接跳过，不硬塞进首尾月份。
		if len(row.StatDate) >= 7 {
			if idx, found := monthIndex[row.StatDate[:7]]; found {
				month := &item.Months[idx]
				month.Success += row.SuccessCount
				month.Exists += row.ExistsCount
				month.Failed += row.FailedCount
			}
		}
	}

	for _, item := range aggregated {
		item.Total = item.Success + item.Exists + item.Failed
		if item.Total <= 0 {
			continue
		}
		for i := range item.Months {
			item.Months[i].Total = item.Months[i].Success + item.Months[i].Exists + item.Months[i].Failed
		}
		result.Sites = append(result.Sites, *item)
	}
	// 发布量大的站点排前面，柱状图一眼能看出主力站。
	sort.Slice(result.Sites, func(i, j int) bool {
		if result.Sites[i].Total != result.Sites[j].Total {
			return result.Sites[i].Total > result.Sites[j].Total
		}
		return result.Sites[i].Nickname < result.Sites[j].Nickname
	})

	for _, item := range result.Sites {
		result.TotalSuccess += item.Success
		result.TotalExists += item.Exists
		result.TotalFailed += item.Failed
		result.Total += item.Total
	}
	return result, nil
}

// publishMonthAxis 返回 [start, end] 覆盖的自然月（YYYY-MM，升序）。
// 区间末尾通常是今天，所以最后一个月是残月；这里只负责给出月份轴，不补齐到月末。
func publishMonthAxis(start, end time.Time) []string {
	cursor := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, start.Location())
	axis := make([]string, 0, 12)
	for !cursor.After(end) {
		axis = append(axis, cursor.Format("2006-01"))
		cursor = cursor.AddDate(0, 1, 0)
	}
	return axis
}

// newPublishMonthStats 按月份轴初始化逐月明细：月份填好、计数为 0，缺失的月份天然补 0。
func newPublishMonthStats(axis []string) []PublishSiteMonthStat {
	stats := make([]PublishSiteMonthStat, len(axis))
	for i, month := range axis {
		stats[i].Month = month
	}
	return stats
}

// settlePublishStats 把 [start, end] 内缺失的日期（以及今天、最近 publishResettleWindowDays 天）
// 从 publish_logs 重新聚合进 publish_stats_daily。
// 参数/返回：start/end 为自然日；返回结算错误。
// 失败场景：读写数据库失败。
// 副作用：删除并重写这些日期的 publish_stats_daily 行。
func (s *Service) settlePublishStats(start, end time.Time) error {
	if s == nil || s.repo == nil {
		return nil
	}
	startKey := start.Format(publishDateLayout)
	endKey := end.Format(publishDateLayout)
	settled, err := s.repo.SettledPublishStatDates(startKey, endKey)
	if err != nil {
		return err
	}

	now := time.Now().In(repository.DatabaseTimeZone)
	todayKey := now.Format(publishDateLayout)
	// 重算窗口起点：窗口内的日期即使已经结算过也要按最新日志重算一次。
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	windowStart := today.AddDate(0, 0, -(publishResettleWindowDays - 1))

	needed := make([]string, 0, 32)
	neededSet := make(map[string]struct{}, 32)
	for cursor := start; !cursor.After(end); cursor = cursor.AddDate(0, 0, 1) {
		key := cursor.Format(publishDateLayout)
		_, alreadySettled := settled[key]
		// 已结算的日期里，只有「今天」和「窗口内」需要重算。
		if alreadySettled && key != todayKey && cursor.Before(windowStart) {
			continue
		}
		needed = append(needed, key)
		neededSet[key] = struct{}{}
	}
	if len(needed) == 0 {
		return nil
	}

	// 只扫需要结算的最小区间，避免「全部时间」每次都全表聚合。
	scanFrom := needed[0]
	scanTo := needed[len(needed)-1]
	rows, err := s.repo.QueryPublishLogDailyStatus(scanFrom+publishDayStart, scanTo+publishDayEnd)
	if err != nil {
		return err
	}

	sites, err := s.repo.ListSiteNicknames()
	if err != nil {
		return err
	}
	// publish_logs.target_site 存的是「站点昵称」而不是站点代码（发布流程一直按昵称写日志），
	// 结算时必须映射回代码，否则同一站点会被拆成两行（代码一行、昵称一行）。
	nicknames := make(map[string]string, len(sites))
	nicknameToCode := make(map[string]string, len(sites))
	codeSet := make(map[string]struct{}, len(sites))
	for _, site := range sites {
		code := strings.TrimSpace(site.SiteCode)
		if code == "" {
			continue
		}
		codeSet[code] = struct{}{}
		nickname := strings.TrimSpace(site.Nickname)
		nicknames[code] = nickname
		if nickname != "" {
			nicknameToCode[nickname] = code
		}
	}

	byDateSite := make(map[string]*repository.PublishStatsDaily, len(rows))
	for _, row := range rows {
		statDate := strings.TrimSpace(row.StatDate)
		if _, ok := neededSet[statDate]; !ok {
			continue
		}
		kind := categorizePublishStatus(row.Status)
		if kind == "" {
			continue
		}
		raw := strings.TrimSpace(row.TargetSite)
		if raw == "" {
			continue
		}
		code := raw
		if _, isCode := codeSet[raw]; !isCode {
			if mapped, found := nicknameToCode[raw]; found {
				code = mapped
			}
		}
		key := statDate + "\x00" + code
		item, ok := byDateSite[key]
		if !ok {
			item = &repository.PublishStatsDaily{
				StatDate: statDate,
				SiteCode: code,
				SiteName: firstNonEmptyString(nicknames[code], raw, code),
			}
			byDateSite[key] = item
		}
		switch kind {
		case "success":
			item.SuccessCount += row.Total
		case "exists":
			item.ExistsCount += row.Total
		case "failed":
			item.FailedCount += row.Total
		}
	}

	updatedAt := now.Format("2006-01-02 15:04:05")
	list := make([]repository.PublishStatsDaily, 0, len(byDateSite))
	for _, item := range byDateSite {
		item.UpdatedAt = updatedAt
		list = append(list, *item)
	}
	return s.repo.ReplacePublishStatDates(needed, list)
}

// categorizePublishStatus 把 publish_logs.status 归入发布数的三类口径。
// 返回空串表示该状态不计入（排队中 / 已作废等）。
func categorizePublishStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "success", "edited":
		return "success"
	case "exists":
		return "exists"
	case "failed", "pre_check_limit":
		return "failed"
	default:
		return ""
	}
}

// resolvePublishFrom 处理「全部时间」：把 from=all 换成 publish_logs 里最早的统计日期。
// 表里还没有记录时返回空串（走默认跨度，结果自然是空的）。
func (s *Service) resolvePublishFrom(from string) string {
	if !strings.EqualFold(strings.TrimSpace(from), PublishRangeAll) {
		return from
	}
	if s == nil || s.repo == nil {
		return ""
	}
	earliest, err := s.repo.EarliestPublishDate()
	if err != nil || earliest == "" {
		return ""
	}
	return earliest
}

// resolvePublishRange 规范化发布数查询的时间范围。
// 空 from 时默认近 30 天（含今天）；跨度为负或超过 10 年时报错。
func resolvePublishRange(from, to string) (time.Time, time.Time, error) {
	location := repository.DatabaseTimeZone
	now := time.Now().In(location)
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	if strings.TrimSpace(to) != "" {
		parsed, err := time.ParseInLocation(publishDateLayout, strings.TrimSpace(to), location)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: to=%s（应为 YYYY-MM-DD）", ErrInvalidPublishRange, to)
		}
		end = parsed
	}

	start := end.AddDate(0, 0, -(publishDefaultRangeDays - 1))
	if strings.TrimSpace(from) != "" {
		parsed, err := time.ParseInLocation(publishDateLayout, strings.TrimSpace(from), location)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: from=%s（应为 YYYY-MM-DD）", ErrInvalidPublishRange, from)
		}
		start = parsed
	}

	if start.After(end) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: 开始日期不能晚于结束日期", ErrInvalidPublishRange)
	}
	if days := int(end.Sub(start).Hours()/24) + 1; days > publishMaxRangeDays {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: 最多查询 %d 天", ErrInvalidPublishRange, publishMaxRangeDays)
	}
	return start, end, nil
}

// firstNonEmptyString 返回第一个非空字符串。
func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
