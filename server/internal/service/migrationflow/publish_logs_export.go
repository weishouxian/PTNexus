package migrationflow

import (
	"bytes"
	"encoding/csv"
	"net/url"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	acquirefetch "github.com/pt-nexus/server/internal/service/acquire/fetch"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

const (
	publishLogExportModule      = "发布-日志导出"
	publishLogExportMaxRows     = 50000
	publishLogExportFileLayout  = "20060102-150405"
	publishLogExportDefaultFile = "publish-logs"
)

// PublishLogExportFile 表示一次发种日志导出的文件内容。
// 参数/返回：FileName 为下载文件名；Content 为带 UTF-8 BOM 的 CSV 字节；Count 为导出行数。
// 失败场景：不适用（仅承载数据）。
// 副作用：无。
type PublishLogExportFile struct {
	FileName string
	Content  []byte
	Count    int
}

// publishLogExportRow 描述导出 CSV 的列定义与展示文案。
// 列顺序按需求固定：时间、源站、是否是官种、源站种子地址、标题、目标站地址、目标站、状态。
var publishLogExportHeader = []string{"时间", "源站", "是否是官种", "源站种子地址", "标题", "目标站地址", "目标站", "状态"}

// ExportPublishLogs 按筛选条件导出发种日志为 CSV。
// 参数/返回：query 为与列表页一致的筛选条件（忽略分页）；返回导出文件、失败消息与 HTTP 状态码。
// 失败场景：日志仓储未初始化或查询失败返回 500 与错误消息。
// 副作用：只读 publish_logs / torrents / seed_parameters / sites；不修改数据。
//
// 字段口径：
//   - 时间：记录加入时间（created_at，输出统一为 yyyy-MM-dd HH:mm:ss）；
//   - 标题：日志标题 title，缺失时依次退回 subtitle / 种子名 name；
//   - 是否是官种：按 hash 关联 torrents/seed_parameters 的 official_site，非空即「是」；
//   - 源站种子地址：按源站 base_url + torrent_id 拼站点详情页地址（兼容 TTG/可乐/M-Team 等非 NexusPHP 路径）；
//   - 目标站地址：发布结果地址 result_url（去掉 &uploaded=1 之类的 uploaded 查询参数）。
func (s *MigrateService) ExportPublishLogs(query repository.PublishLogQuery) (*PublishLogExportFile, string, int) {
	if s == nil || s.publishLogRepo == nil {
		return nil, "发种日志未初始化", 500
	}

	rows, err := s.publishLogRepo.ListAllForExport(query, publishLogExportMaxRows)
	if err != nil {
		return nil, "查询发种日志失败: " + err.Error(), 500
	}

	officialSites := s.resolvePublishLogOfficialSites(rows)
	siteCache := map[string]publishLogSiteInfo{}

	var buf bytes.Buffer
	// UTF-8 BOM：Excel 直接双击打开中文不乱码。
	buf.WriteString("\xEF\xBB\xBF")
	writer := csv.NewWriter(&buf)
	if err := writer.Write(publishLogExportHeader); err != nil {
		return nil, "生成导出文件失败: " + err.Error(), 500
	}

	for i := range rows {
		entry := rows[i]
		hashKey := strings.ToLower(strings.TrimSpace(entry.Hash))
		officialText := "否"
		if officialSites[hashKey] != "" {
			officialText = "是"
		}
		sourceURL := s.buildPublishLogSourceURL(entry.SourceSite, entry.TorrentID, siteCache)
		record := []string{
			formatPublishLogExportTime(entry.CreatedAt),
			strings.TrimSpace(entry.SourceSite),
			officialText,
			sourceURL,
			formatPublishLogTitle(entry),
			normalizePublishLogResultURL(entry.ResultURL),
			strings.TrimSpace(entry.TargetSite),
			formatPublishLogStatusLabel(entry.Status),
		}
		if err := writer.Write(record); err != nil {
			return nil, "生成导出文件失败: " + err.Error(), 500
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, "生成导出文件失败: " + err.Error(), 500
	}

	fileName := publishLogExportDefaultFile + "-" + time.Now().Format(publishLogExportFileLayout) + ".csv"
	logx.Infof(publishLogExportModule, "导出发种日志 rows=%d", len(rows))
	return &PublishLogExportFile{
		FileName: fileName,
		Content:  buf.Bytes(),
		Count:    len(rows),
	}, "", 200
}

// resolvePublishLogOfficialSites 批量解析导出记录对应的官种站（hash → 官种站昵称）。
// 参数/返回：rows 为导出记录；返回小写 hash → official_site 映射（未命中不在映射中）。
// 失败场景：仓储未注入或查询失败时仅记录日志并返回已解析部分（导出继续，官种列按「否」兜底）。
// 副作用：只读 torrents / seed_parameters。
func (s *MigrateService) resolvePublishLogOfficialSites(rows []repository.PublishLogEntry) map[string]string {
	result := map[string]string{}
	if s == nil || s.torrentDataRepo == nil || len(rows) == 0 {
		return result
	}
	hashes := make([]string, 0, len(rows))
	for i := range rows {
		if hash := strings.TrimSpace(rows[i].Hash); hash != "" {
			hashes = append(hashes, hash)
		}
	}
	if len(hashes) == 0 {
		return result
	}
	officialSites, err := s.torrentDataRepo.OfficialSitesByHashes(hashes)
	if err != nil {
		logx.Warnf(publishLogExportModule, "查询官种站失败 err=%v", err)
		return result
	}
	for hash, site := range officialSites {
		if strings.TrimSpace(site) != "" {
			result[strings.ToLower(strings.TrimSpace(hash))] = strings.TrimSpace(site)
		}
	}
	return result
}

// publishLogSiteInfo 缓存站点代码与根地址，避免导出时对同一站点重复查库。
type publishLogSiteInfo struct {
	SiteCode string
	BaseURL  string
}

// buildPublishLogSourceURL 构造源站种子详情页地址。
// 参数/返回：sourceSite 为源站昵称/代码；torrentID 为源种子 ID 或已有详情链接；cache 为站点信息缓存；返回详情页地址，无法构造时返回空串。
// 失败场景：源站为空、种子 ID 为空或站点缺少 base_url 时返回空串。
// 副作用：只读 sites（结果写入 cache）。
func (s *MigrateService) buildPublishLogSourceURL(sourceSite string, torrentID string, cache map[string]publishLogSiteInfo) string {
	sourceSite = strings.TrimSpace(sourceSite)
	torrentID = strings.TrimSpace(torrentID)
	if sourceSite == "" || torrentID == "" {
		return ""
	}
	if cache == nil {
		cache = map[string]publishLogSiteInfo{}
	}
	info, ok := cache[sourceSite]
	if !ok {
		info = publishLogSiteInfo{}
		if s != nil && s.repo != nil {
			if siteInfo, err := s.repo.GetSiteByName(sourceSite); err == nil && siteInfo != nil {
				info.SiteCode = strings.TrimSpace(processingshared.ToString(siteInfo["site"], ""))
				info.BaseURL = acquirefetch.NormalizeSiteBaseURL(processingshared.ToString(siteInfo["base_url"], ""))
			}
		}
		cache[sourceSite] = info
	}
	if info.BaseURL == "" {
		return ""
	}
	return strings.TrimSpace(acquirefetch.BuildDetailURL(info.BaseURL, info.SiteCode, torrentID))
}

// formatPublishLogExportTime 把日志时间统一成 yyyy-MM-dd HH:mm:ss。
// 参数/返回：raw 为 created_at 原值（MySQL 经 GORM 扫进 string 可能是 RFC3339）；返回格式化后的时间，无法解析时原样返回。
// 失败场景：空值或无法解析时返回去空白后的原值。
// 副作用：无。
func formatPublishLogExportTime(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05 -0700 MST",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.Format("2006-01-02 15:04:05")
		}
	}
	return trimmed
}

// normalizePublishLogResultURL 清理目标站地址：去掉查询串里的 uploaded 参数（如 &uploaded=1）。
// 参数/返回：raw 为发布结果地址；返回去掉 uploaded 参数后的地址，解析失败时原样返回去空白值。
// 失败场景：空值或非法 URL 按原样返回。
// 副作用：无。
func normalizePublishLogResultURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.RawQuery == "" {
		return trimmed
	}
	parts := strings.Split(parsed.RawQuery, "&")
	kept := make([]string, 0, len(parts))
	changed := false
	for _, part := range parts {
		if part == "" {
			continue
		}
		key := part
		if idx := strings.Index(part, "="); idx >= 0 {
			key = part[:idx]
		}
		if unescapedKey, unescapeErr := url.QueryUnescape(key); unescapeErr == nil {
			key = unescapedKey
		}
		if strings.EqualFold(strings.TrimSpace(key), "uploaded") {
			changed = true
			continue
		}
		kept = append(kept, part)
	}
	if !changed {
		return trimmed
	}
	parsed.RawQuery = strings.Join(kept, "&")
	parsed.ForceQuery = false
	return parsed.String()
}

// formatPublishLogTitle 取导出用的种子标题：优先 title，缺失时退回 subtitle 与 name。
// 参数/返回：entry 为发种日志记录；返回去空白后的标题，三者均为空时返回空串。
// 失败场景：不适用。
// 副作用：无。
func formatPublishLogTitle(entry repository.PublishLogEntry) string {
	for _, value := range []string{entry.Title, entry.Subtitle, entry.Name} {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// formatPublishLogStatusLabel 把 publish_logs.status 转成与前端列表一致的中文文案。
// 参数/返回：status 为状态值；返回中文展示文案（未知值原样返回）。
// 失败场景：不适用。
// 副作用：无。
func formatPublishLogStatusLabel(status string) string {
	switch strings.TrimSpace(status) {
	case "queued":
		return "待发布"
	case "success":
		return "发布成功"
	case "failed":
		return "发布失败"
	case "filtered":
		return "已过滤"
	case "exists":
		return "已存在"
	case "edited":
		return "已编辑"
	case "pre_check_limit":
		return "预检查限制"
	case "cancelled":
		return "已取消"
	case "invalidated":
		return "已作废"
	case "":
		return "未知"
	default:
		return strings.TrimSpace(status)
	}
}
