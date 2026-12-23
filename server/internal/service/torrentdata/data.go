package torrentdata

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/reversemapping"
)

func (s *TorrentDataService) GetData(params TorrentsDataParams) (map[string]any, error) {
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize <= 0 {
		params.PageSize = 50
	}
	if params.PageSize > 200 {
		params.PageSize = 200
	}

	siteConfigs, err := s.repo.ListSiteConfigs()
	if err != nil {
		return nil, fmt.Errorf("load site configs failed: %w", err)
	}
	siteConfigMap := map[string]repository.SiteConfig{}
	targetSites := map[string]struct{}{}
	for _, item := range siteConfigs {
		siteConfigMap[item.Nickname] = item
		if item.Migration == 2 || item.Migration == 3 {
			targetSites[item.Nickname] = struct{}{}
		}
	}

	allDiscoveredSites, err := s.repo.ListAllDiscoveredSites()
	if err != nil {
		return nil, fmt.Errorf("load discovered sites failed: %w", err)
	}

	torrentRows, err := s.repo.ListTorrents(params.OnlyCompleted)
	if err != nil {
		return nil, fmt.Errorf("load torrents failed: %w", err)
	}
	uploadTotals, err := s.repo.UploadTotalsByHash()
	if err != nil {
		uploadTotals = map[string]int64{}
	}
	publishAtMap, err := s.repo.PublishAtByNames()
	if err != nil {
		publishAtMap = map[string]string{}
	}
	lastPublishAtMap, err := s.repo.LastPublishAtByNames()
	if err != nil {
		// 不能静默降级为空：此处记录日志便于定位（如 MySQL 日期列与空串比较导致的 SQL 错误）。
		logx.Warnf(torrentDataLogModule, "加载最后发布时间映射失败 err=%v", err)
		lastPublishAtMap = map[string]string{}
	}
	sourceStatusMap, err := s.repo.SeedParameterSourceStatusByNames()
	if err != nil {
		sourceStatusMap = map[string]repository.SeedParameterSourceStatus{}
	}
	// 类型/媒介/地区来自 seed_parameters（按种子名关联），缺失时降级为空值，不影响列表其余字段。
	basicsMap, err := s.repo.SeedParameterBasicsByNames()
	if err != nil {
		logx.Warnf(torrentDataLogModule, "加载种子类型/媒介/地区失败 err=%v", err)
		basicsMap = map[string]repository.SeedParameterBasics{}
	}

	// 下载器在元数据未就绪时会把大小报成 0（qBittorrent metaDL 的 size=0、Transmission 无 totalSize），
	// 这类记录若按「名称+大小」单独成键，会和同名正常记录在列表里拆成两行（同一内容两条数据）。
	// 因此先记下每个名称已知的有效大小，大小为 0 的记录一律归并到同名有效大小的分组。
	sizeByName := map[string]int64{}
	for _, row := range torrentRows {
		if row.Size > 0 && sizeByName[row.Name] < row.Size {
			sizeByName[row.Name] = row.Size
		}
	}

	aggregated := map[string]*torrentSummary{}
	for _, row := range torrentRows {
		size := row.Size
		if size <= 0 {
			if known, ok := sizeByName[row.Name]; ok {
				size = known
			}
		}
		key := fmt.Sprintf("%s\x00%d", row.Name, size)
		item, exists := aggregated[key]
		if !exists {
			item = &torrentSummary{
				Hash:           row.Hash,
				Hashes:         []string{},
				Name:           row.Name,
				SavePath:       row.SavePath,
				Size:           size,
				Progress:       row.Progress,
				StateSet:       map[string]struct{}{},
				Sites:          map[string]*siteSummary{},
				TotalUploaded:  0,
				Seeders:        row.Seeders,
				DownloaderIDs:  []string{},
				OfficialSite:   strings.TrimSpace(row.OfficialSite),
				SeriesKey:      row.SeriesKey,
				SeriesSeason:   row.SeriesSeason,
				SeriesEpisodes: row.SeriesEpisodes,
				SeriesPack:     row.SeriesPack,
			}
			aggregated[key] = item
		}
		if item.OfficialSite == "" && strings.TrimSpace(row.OfficialSite) != "" {
			item.OfficialSite = strings.TrimSpace(row.OfficialSite)
		}
		// 同一内容可能挂在多个下载器 / 多个 hash 上，取最早的那次首次收录时间：
		// 「这个种子什么时候进的系统」按最早的算才符合直觉。
		if seen := strings.TrimSpace(row.FirstSeen); seen != "" {
			if item.FirstSeen == "" || torrentTimeValue(seen) < torrentTimeValue(item.FirstSeen) {
				item.FirstSeen = seen
			}
		}
		if row.Hash != "" && !containsString(item.Hashes, row.Hash) {
			item.Hashes = append(item.Hashes, row.Hash)
			if item.Hash == "" {
				item.Hash = row.Hash
			}
		}
		if item.SavePath == "" && row.SavePath != "" {
			item.SavePath = row.SavePath
		}
		if row.Progress > item.Progress {
			item.Progress = row.Progress
		}
		if row.State != "" {
			item.StateSet[row.State] = struct{}{}
		}
		if row.Seeders > item.Seeders {
			item.Seeders = row.Seeders
		}
		if row.Downloader != "" && !containsString(item.DownloaderIDs, row.Downloader) {
			item.DownloaderIDs = append(item.DownloaderIDs, row.Downloader)
		}

		uploaded := uploadTotals[row.Hash]
		item.TotalUploaded += uploaded

		siteName := strings.TrimSpace(row.Sites)
		if siteName == "" {
			continue
		}
		siteItem, exists := item.Sites[siteName]
		if !exists {
			migration := 0
			if config, ok := siteConfigMap[siteName]; ok {
				migration = config.Migration
			}
			siteItem = &siteSummary{Migration: migration}
			item.Sites[siteName] = siteItem
		}
		siteItem.Uploaded += uploaded
		siteItem.Comment = row.Details
		siteItem.State = row.State
		if row.Seeders > siteItem.Seeders {
			siteItem.Seeders = row.Seeders
		}
	}

	allItems := make([]map[string]any, 0, len(aggregated))
	for _, value := range aggregated {
		states := make([]string, 0, len(value.StateSet))
		for state := range value.StateSet {
			states = append(states, state)
		}
		sort.Strings(states)

		// Python baseline keeps the first-seen downloader order; don't sort.
		downloaderIDs := append([]string{}, value.DownloaderIDs...)

		sites := map[string]any{}
		existingSites := map[string]struct{}{}
		for siteName, details := range value.Sites {
			existingSites[siteName] = struct{}{}
			sites[siteName] = map[string]any{
				"uploaded":  details.Uploaded,
				"comment":   details.Comment,
				"migration": details.Migration,
				"state":     details.State,
				"seeders":   details.Seeders,
			}
		}
		targetSiteCount := 0
		for target := range targetSites {
			if _, exists := existingSites[target]; !exists {
				targetSiteCount++
			}
		}

		sourceStatus := sourceStatusMap[value.Name]
		sourceDataStatus := "missing"
		if sourceStatus.IsReviewed {
			sourceDataStatus = "reviewed"
		} else if sourceStatus.HasFetchedSourceData {
			sourceDataStatus = "unreviewed"
		}
		if !sourceStatus.HasRecord {
			sourceDataStatus = "missing"
		}

		basics := basicsMap[value.Name]
		warnings := basics.Warnings
		if warnings == nil {
			warnings = []repository.SeedParameterWarning{}
		}

		item := map[string]any{
			"hash":                     value.Hash,
			"hashes":                   append([]string{}, value.Hashes...),
			"name":                     value.Name,
			"save_path":                value.SavePath,
			"size":                     value.Size,
			"progress":                 value.Progress,
			"state":                    strings.Join(states, ", "),
			"sites":                    sites,
			"total_uploaded":           value.TotalUploaded,
			"size_formatted":           formatBytes(value.Size),
			"total_uploaded_formatted": formatBytes(value.TotalUploaded),
			"site_count":               len(value.Sites),
			"total_site_count":         len(allDiscoveredSites),
			"target_sites_count":       targetSiteCount,
			"seeders":                  value.Seeders,
			"downloaderIds":            downloaderIDs,
			"downloader_ids":           downloaderIDs,
			"downloaderId":             s.selectBestDownloader(downloaderIDs),
			"unique_id":                fmt.Sprintf("%s_%d", value.Name, value.Size),
			"publish_at":               publishAtMap[value.Name],
			"last_publish_at":          lastPublishAtMap[value.Name],
			"source_data_status":       sourceDataStatus,
			"source_data_fetched":      sourceStatus.HasFetchedSourceData,
			"source_data_reviewed":     sourceStatus.IsReviewed,
			"official_site":            value.OfficialSite,
			"first_seen":               normalizeTorrentTime(value.FirstSeen),
			"type":                     basics.Type,
			"medium":                   basics.Medium,
			"source":                   basics.Source,
			"tags":                     append([]string{}, basics.Tags...),
			// 发布前提醒告警：来自 seed_parameters 同名站点行的聚合，供列表「警告」列与「只看有警告」筛选。
			"warning_count":   len(warnings),
			"warnings":        warnings,
			"series_key":      value.SeriesKey,
			"series_season":   value.SeriesSeason,
			"series_episodes": value.SeriesEpisodes,
			"series_pack":     value.SeriesPack == 1,
		}
		allItems = append(allItems, item)
	}

	// 筛选候选项始终基于全量聚合结果，避免用户勾选后被自身筛选条件挤掉。
	typeOptions := collectStandardValues(allItems, "type")
	mediumOptions := collectStandardValues(allItems, "medium")
	sourceOptions := collectStandardValues(allItems, "source")
	tagOptions := collectTagValues(allItems)

	filtered := s.applyFilters(allItems, params, siteConfigMap)
	s.sortData(filtered, params.SortProp, params.SortOrder)

	total := len(filtered)
	start := (params.Page - 1) * params.PageSize
	if start > total {
		start = total
	}
	end := start + params.PageSize
	if end > total {
		end = total
	}
	paginated := filtered[start:end]

	// 只为当前页回填发布状态：聚合查询按 hash 批量进行，页外数据无需加载。
	// 放在分页之后而非筛选之前，是为了避免全量（可能上万行）都去查一次 publish_logs。
	s.attachPublishStatus(paginated)

	uniquePaths := collectUniqueStrings(torrentRows, func(row repository.TorrentRecord) string {
		return row.SavePath
	})
	uniqueStates := collectUniqueStrings(torrentRows, func(row repository.TorrentRecord) string {
		return row.State
	})

	siteLinkRules, err := s.repo.SiteLinkRules()
	if err != nil {
		siteLinkRules = map[string]any{}
	}

	return map[string]any{
		"data":                 paginated,
		"total":                total,
		"page":                 params.Page,
		"pageSize":             params.PageSize,
		"unique_paths":         uniquePaths,
		"unique_states":        uniqueStates,
		"unique_types":         typeOptions,
		"unique_mediums":       mediumOptions,
		"unique_sources":       sourceOptions,
		"unique_tags":          tagOptions,
		"reverse_mappings":     standardReverseMappings(),
		"all_discovered_sites": allDiscoveredSites,
		"site_link_rules":      siteLinkRules,
		"active_path_filters":  params.PathFilters,
	}, nil
}

// collectStandardValues 汇总指定字段出现过的标准值（去重并按字典序排列），用于前端渲染筛选下拉。
func collectStandardValues(items []map[string]any, field string) []string {
	seen := map[string]struct{}{}
	for _, item := range items {
		value := strings.TrimSpace(stringValue(item[field], ""))
		if value == "" {
			continue
		}
		seen[value] = struct{}{}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// collectTagValues 汇总所有种子出现过的标签（跨站点并集、去重并按字典序排列），用于筛选弹窗的标签候选项。
func collectTagValues(items []map[string]any) []string {
	seen := map[string]struct{}{}
	for _, item := range items {
		tags, _ := item["tags"].([]string)
		for _, tag := range tags {
			if trimmed := strings.TrimSpace(tag); trimmed != "" {
				seen[trimmed] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// standardReverseMappings 只返回「一种多站」列表用得到的中文映射（类型/媒介/地区），避免整份映射表随列表接口下发。
func standardReverseMappings() map[string]any {
	all := reversemapping.Build(nil)
	result := map[string]any{}
	for _, key := range []string{"type", "medium", "source"} {
		if value, ok := all[key]; ok {
			result[key] = value
		}
	}
	return result
}

func (s *TorrentDataService) UpdatePublishAt(payload map[string]any) (map[string]any, int) {
	name, _ := payload["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return map[string]any{"success": false, "error": "缺少 name 参数"}, 400
	}

	publishAtRaw, exists := payload["publish_at"]
	if !exists {
		return map[string]any{"success": false, "error": "缺少 publish_at 参数"}, 400
	}

	var publishAt any
	if publishAtRaw == nil || publishAtRaw == "" {
		publishAt = nil
	} else {
		publishAtStr, ok := publishAtRaw.(string)
		if !ok {
			return map[string]any{"success": false, "error": "publish_at 格式错误"}, 400
		}
		publishAt = strings.TrimSpace(publishAtStr)
	}

	affected, err := s.repo.UpdatePublishAtByName(name, publishAt)
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}, 500
	}
	if affected == 0 {
		return map[string]any{"success": false, "error": "未找到匹配的种子数据"}, 404
	}
	return map[string]any{"success": true, "message": "可发种时间已更新"}, 200
}
