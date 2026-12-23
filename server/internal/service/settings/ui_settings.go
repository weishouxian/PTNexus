package settings

import (
	"strings"
)

func normalizeTorrentsViewFilters(view map[string]any) {
	// Python 侧直接返回 config.json 的 torrents_view，不会把默认 active_filters 深度合并进去。
	// Go 的默认配置会注入 siteExistence/siteNames，这会导致合同校验不一致。
	activeFilters, ok := view["active_filters"].(map[string]any)
	if !ok {
		return
	}

	_, hasExist := activeFilters["existSiteNames"]
	_, hasNotExist := activeFilters["notExistSiteNames"]
	if hasExist || hasNotExist {
		delete(activeFilters, "siteExistence")
		delete(activeFilters, "siteNames")
		view["active_filters"] = activeFilters
	}
}

func (s *SettingsService) GetTorrentsUIViewSettings() map[string]any {
	defaults := map[string]any{
		"page_size":      50,
		"sort_prop":      "name",
		"sort_order":     "ascending",
		"name_search":    "",
		"active_filters": map[string]any{"paths": []any{}, "states": []any{}, "siteExistence": "all", "siteNames": []any{}, "downloaderIds": []any{}},
	}
	cfg := s.cfg.Get()
	ui, ok := cfg["ui_settings"].(map[string]any)
	if ok {
		if view, ok := ui["torrents_view"].(map[string]any); ok {
			normalizeTorrentsViewFilters(view)
			return view
		}
	}
	return defaults
}

func (s *SettingsService) SaveTorrentsUIViewSettings(newSettings map[string]any) error {
	cfg := s.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	ui["torrents_view"] = newSettings
	cfg["ui_settings"] = ui
	return s.cfg.Save(cfg)
}

// GetGlobalDownloaderUISettings 返回顶部全局下载器选择的持久化设置。
// 参数/返回：无参数；返回 {"downloader_id": "..."}，空字符串代表“全部下载器”。
// 失败场景：配置缺失或结构异常时返回默认值。
// 副作用：无，仅读取内存中的配置。
func (s *SettingsService) GetGlobalDownloaderUISettings() map[string]any {
	defaults := map[string]any{"downloader_id": ""}
	cfg := s.cfg.Get()
	if ui, ok := cfg["ui_settings"].(map[string]any); ok {
		if view, ok := ui["global_downloader"].(map[string]any); ok {
			return view
		}
	}
	return defaults
}

// SaveGlobalDownloaderUISettings 保存顶部全局下载器选择。
// 参数/返回：newSettings 为前端提交的设置对象（含 downloader_id）；返回错误表示写入失败。
// 失败场景：配置文件保存失败时返回错误。
// 副作用：写入配置并持久化到磁盘。
func (s *SettingsService) SaveGlobalDownloaderUISettings(newSettings map[string]any) error {
	cfg := s.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	ui["global_downloader"] = newSettings
	cfg["ui_settings"] = ui
	return s.cfg.Save(cfg)
}

func (s *SettingsService) GetCrossSeedUIViewSettings() map[string]any {
	defaults := map[string]any{
		"page_size":    20,
		"search_query": "",
		"active_filters": map[string]any{
			"savePath":  "",
			"isDeleted": "",
		},
	}
	cfg := s.cfg.Get()
	ui, ok := cfg["ui_settings"].(map[string]any)
	if ok {
		if view, ok := ui["cross_seed_view"].(map[string]any); ok {
			return view
		}
	}
	return defaults
}

func (s *SettingsService) SaveCrossSeedUIViewSettings(newSettings map[string]any) error {
	cfg := s.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	ui["cross_seed_view"] = newSettings
	cfg["ui_settings"] = ui
	return s.cfg.Save(cfg)
}

// GetPublishLogsUIViewSettings 返回发布日志页面的 UI 设置。
// 参数/返回：无参数；返回包含 page_size、search_query 与 active_filters 的设置对象。
// 失败场景：配置缺失或结构异常时返回默认值。
// 副作用：无副作用，仅从内存配置读取。
func (s *SettingsService) GetPublishLogsUIViewSettings() map[string]any {
	defaults := map[string]any{
		"page_size":    20,
		"search_query": "",
		"active_filters": map[string]any{
			"status":         "",
			"scene":          "",
			"queue_group_id": "",
			"source_site":    "",
			"target_site":    "",
			"start_time":     "",
			"end_time":       "",
		},
	}
	cfg := s.cfg.Get()
	ui, ok := cfg["ui_settings"].(map[string]any)
	if ok {
		if view, ok := ui["publish_logs_view"].(map[string]any); ok {
			return view
		}
	}
	return defaults
}

// SavePublishLogsUIViewSettings 保存发布日志页面的 UI 设置。
// 参数/返回：newSettings 为前端提交的设置对象；返回错误用于表示保存失败。
// 失败场景：配置写入失败时返回错误。
// 副作用：写入配置文件并持久化。
func (s *SettingsService) SavePublishLogsUIViewSettings(newSettings map[string]any) error {
	cfg := s.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	ui["publish_logs_view"] = newSettings
	cfg["ui_settings"] = ui
	return s.cfg.Save(cfg)
}

func (s *SettingsService) GetUploadSettings() map[string]any {
	defaults := map[string]any{"anonymous_upload": true}
	cfg := s.cfg.Get()
	if settings, ok := cfg["upload_settings"].(map[string]any); ok {
		return settings
	}
	return defaults
}

func (s *SettingsService) SaveUploadSettings(newSettings map[string]any) error {
	cfg := s.cfg.Get()
	cfg["upload_settings"] = newSettings
	return s.cfg.Save(cfg)
}

func (s *SettingsService) GetIYUUSettings() map[string]any {
	defaults := map[string]any{"path_filter_enabled": false, "selected_paths": []any{}}
	cfg := s.cfg.Get()
	if settings, ok := cfg["iyuu_settings"].(map[string]any); ok {
		return settings
	}
	return defaults
}

func (s *SettingsService) SaveIYUUSettings(newSettings map[string]any) error {
	cfg := s.cfg.Get()
	cfg["iyuu_settings"] = newSettings
	return s.cfg.Save(cfg)
}

func (s *SettingsService) TriggerIYUUQuery() map[string]any {
	s.logMu.RLock()
	trigger := s.iyuuTrigger
	s.logMu.RUnlock()

	if trigger == nil {
		message := "IYUU 触发器未配置，请重启服务后再试"
		s.AppendIYUULog("ERROR", message)
		return map[string]any{"success": false, "message": message}
	}

	result := trigger()
	success := toBool(result["success"], false)
	message := strings.TrimSpace(toString(result["message"], ""))
	if message == "" {
		if success {
			message = "IYUU 查询任务已触发"
		} else {
			message = "IYUU 查询任务触发失败"
		}
	}
	level := "ERROR"
	if success {
		level = "SUCCESS"
	}
	s.AppendIYUULog(level, message)

	result["message"] = message
	return result
}

// GetIYUULogs 返回 IYUU 查询日志（新→旧由前端决定，这里保持追加顺序）。
func (s *SettingsService) GetIYUULogs() []IYUUQueryLogEntry {
	s.logMu.RLock()
	defer s.logMu.RUnlock()
	copied := make([]IYUUQueryLogEntry, len(s.iyuuLogs))
	copy(copied, s.iyuuLogs)
	return copied
}
