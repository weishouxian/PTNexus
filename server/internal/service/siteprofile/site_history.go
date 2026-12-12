package siteprofile

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// ErrSiteHistoryMissingSite 表示单站历史查询没有指定站点，接口层据此返回 400。
var ErrSiteHistoryMissingSite = errors.New("单站历史查询缺少站点代码")

// 本文件实现「单站按天历史」：给站点数据页的「操作 → 站点数据」弹框用。
//
// 与 UploadTrend 的区别：
//   - UploadTrend 是跨站点的多序列趋势（每个桶一个增量，只关心折线）；
//   - 本接口只查一个站点，同时返回「每天一行」的完整快照（累计值 + 增量 + 采样次数），
//     前端拿这一份数据就能画折线并渲染下方表格，不用再按天循环请求。
//
// 时间轴同样按天占位：没采样的日子 has_sample=false，增量为 null（折线断开），
// 与「当日增量」「上传趋势」的口径保持一致。

// siteHistoryDefaultDays 是未传 from 时的默认跨度（近 7 天，含今天）。
const siteHistoryDefaultDays = 7

// SiteHistoryPoint 是单站历史里的一天。
type SiteHistoryPoint struct {
	StatDate string `json:"stat_date"`
	Label    string `json:"label"`
	// HasSample 为 false 表示那天没有该站的快照（服务没跑 / 该站没抓成功）。
	HasSample bool `json:"has_sample"`
	// Uploaded / Downloaded 为当天最后一次采样的累计值。
	Uploaded   int64   `json:"uploaded"`
	Downloaded int64   `json:"downloaded"`
	Bonus      float64 `json:"bonus"`
	SeedBonus  float64 `json:"seed_bonus"`
	Seeding    int64   `json:"seeding"`
	// 增量字段为 nil 表示当天没有可比基线（首日启用），前端显示「—」。
	UploadedDelta   *int64   `json:"uploaded_delta"`
	DownloadedDelta *int64   `json:"downloaded_delta"`
	BonusDelta      *float64 `json:"bonus_delta"`
	SeedBonusDelta  *float64 `json:"seed_bonus_delta"`
	Samples         int      `json:"samples"`
	LastAt          string   `json:"last_at"`
	BaseDate        string   `json:"base_date"`
	HasBaseline     bool     `json:"has_baseline"`
}

// SiteHistory 是单站历史接口的完整返回。
type SiteHistory struct {
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	From     string `json:"from"`
	To       string `json:"to"`
	Days     int    `json:"days"`
	// Labels 是折线图用的短标签（MM-DD），与 Points 一一对应。
	Labels []string `json:"labels"`
	// Points 按日期升序，区间内每一天都有一个点（含无采样的日子）。
	Points []SiteHistoryPoint `json:"points"`
	// 合计只累加有基线的日子，避免把「算不出增量」的日子当 0 拉低总量。
	TotalUploadedDelta   int64 `json:"total_uploaded_delta"`
	TotalDownloadedDelta int64 `json:"total_downloaded_delta"`
	// SampledDays 是有采样的天数，前端用来算日均 / 提示数据覆盖率。
	SampledDays int `json:"sampled_days"`
}

// SiteHistory 返回指定站点在 [from, to] 内的按天快照与增量。
// 参数/返回：siteCode 必填；from/to 为 YYYY-MM-DD，from 为空时默认近 7 天（含 to）。
// 失败场景：站点代码为空、日期格式非法、区间倒置、跨度超过 366 天、数据库查询失败。
// 副作用：无（只读）。
func (s *Service) SiteHistory(siteCode, from, to string) (SiteHistory, error) {
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return SiteHistory{}, ErrSiteHistoryMissingSite
	}

	start, end, err := resolveSiteHistoryRange(from, to)
	if err != nil {
		return SiteHistory{}, err
	}
	days := int(end.Sub(start).Hours()/24) + 1
	result := SiteHistory{
		SiteCode: code,
		From:     start.Format(dailyDateFormat),
		To:       end.Format(dailyDateFormat),
		Days:     days,
		Labels:   make([]string, 0, days),
		Points:   make([]SiteHistoryPoint, 0, days),
	}
	nickname := strings.TrimSpace(s.siteNicknames()[code])
	for cursor := start; !cursor.After(end); cursor = cursor.AddDate(0, 0, 1) {
		date := cursor.Format(dailyDateFormat)
		result.Labels = append(result.Labels, cursor.Format("01-02"))
		result.Points = append(result.Points, SiteHistoryPoint{StatDate: date, Label: cursor.Format("01-02")})
	}

	if s == nil || s.dailyRepo == nil {
		result.Nickname = firstNonEmpty(nickname, code)
		return result, nil
	}

	rows, err := s.dailyRepo.ListRange(result.From, result.To)
	if err != nil {
		return result, err
	}
	index := make(map[string]int, len(result.Points))
	for i := range result.Points {
		index[result.Points[i].StatDate] = i
	}
	for _, row := range rows {
		if strings.TrimSpace(row.SiteCode) != code {
			continue
		}
		position, ok := index[strings.TrimSpace(row.StatDate)]
		if !ok {
			continue
		}
		if nickname == "" {
			nickname = strings.TrimSpace(row.Nickname)
		}
		point := result.Points[position]
		point.HasSample = true
		point.Uploaded = row.Uploaded
		point.Downloaded = row.Downloaded
		point.Bonus = row.Bonus
		point.SeedBonus = row.SeedBonus
		point.Seeding = row.Seeding
		point.Samples = row.Samples
		point.LastAt = row.LastAt
		point.BaseDate = row.BaseDate
		point.HasBaseline = row.HasBaseline == 1
		if point.HasBaseline {
			uploadedDelta := row.Uploaded - row.BaseUploaded
			downloadedDelta := row.Downloaded - row.BaseDownloaded
			bonusDelta := row.Bonus - row.BaseBonus
			seedBonusDelta := row.SeedBonus - row.BaseSeedBonus
			point.UploadedDelta = &uploadedDelta
			point.DownloadedDelta = &downloadedDelta
			point.BonusDelta = &bonusDelta
			point.SeedBonusDelta = &seedBonusDelta
			result.TotalUploadedDelta += uploadedDelta
			result.TotalDownloadedDelta += downloadedDelta
		}
		result.SampledDays++
		result.Points[position] = point
	}
	result.Nickname = firstNonEmpty(nickname, code)
	return result, nil
}

// resolveSiteHistoryRange 规范化单站历史的日期范围。
// to 空表示今天；from 空表示「to 往前 6 天」（近 7 天），与用户默认看到的口径一致。
func resolveSiteHistoryRange(from, to string) (time.Time, time.Time, error) {
	location := repository.DatabaseTimeZone
	now := time.Now().In(location)
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	if trimmed := strings.TrimSpace(to); trimmed != "" {
		parsed, err := time.ParseInLocation(dailyDateFormat, trimmed, location)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: to=%s（应为 YYYY-MM-DD）", ErrInvalidTrendRange, to)
		}
		end = parsed
	}

	start := end.AddDate(0, 0, -(siteHistoryDefaultDays - 1))
	if trimmed := strings.TrimSpace(from); trimmed != "" {
		parsed, err := time.ParseInLocation(dailyDateFormat, trimmed, location)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: from=%s（应为 YYYY-MM-DD）", ErrInvalidTrendRange, from)
		}
		start = parsed
	}

	if start.After(end) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: 开始日期不能晚于结束日期", ErrInvalidTrendRange)
	}
	if days := int(end.Sub(start).Hours()/24) + 1; days > trendMaxRangeDays {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: 最多查询 %d 天", ErrInvalidTrendRange, trendMaxRangeDays)
	}
	return start, end, nil
}
