package settings

import (
	"strings"
	"sync"

	"github.com/pt-nexus/server/internal/config"
)

const (
	BatchPublishMaxConcurrency     = 200
	BatchPublishDefaultConcurrency = 5
)

// IYUUQueryLogEntry 是设置页「IYUU 查询日志」的一条记录。
// 参数/返回：字段与前端渲染一一对应（时间 / 等级 / 内容），必须以结构化对象返回。
// 失败场景：无。
// 副作用：无。
type IYUUQueryLogEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Message   string `json:"message"`
}

type SettingsService struct {
	cfg      *config.Manager
	logMu    sync.RWMutex
	iyuuLogs []IYUUQueryLogEntry

	iyuuTrigger func() map[string]any
	// autoSeedSchedulerHook 在自动发种调度配置变更后触发，用于唤醒调度器立即重算轮询间隔。
	autoSeedSchedulerHook func()
}

func NewSettingsService(cfg *config.Manager) *SettingsService {
	return &SettingsService{cfg: cfg, iyuuLogs: make([]IYUUQueryLogEntry, 0)}
}

func (s *SettingsService) SetIYUUTrigger(trigger func() map[string]any) {
	s.logMu.Lock()
	s.iyuuTrigger = trigger
	s.logMu.Unlock()
}

// AppendIYUULog 追加一条 IYUU 日志到内存队列，供前端设置页查看。
// 参数/返回：level 为 INFO/WARN/ERROR 等等级；message 为日志内容；无返回值。
// 失败场景：无。
// 副作用：写入内存日志队列（最多保留 500 条）。
func (s *SettingsService) AppendIYUULog(level string, message string) {
	message = strings.TrimSpace(message)
	if message == "" {
		return
	}
	entry := IYUUQueryLogEntry{
		Timestamp: nowString(),
		Level:     normalizeIYUUQueryLogLevel(level),
		Message:   message,
	}

	s.logMu.Lock()
	s.iyuuLogs = append(s.iyuuLogs, entry)
	if len(s.iyuuLogs) > 500 {
		s.iyuuLogs = s.iyuuLogs[len(s.iyuuLogs)-500:]
	}
	s.logMu.Unlock()
}

// normalizeIYUUQueryLogLevel 把各调用方传入的等级统一成前端认识的 4 个值。
// 参数/返回：level 为 INFO/WARN/ERR/成功 等写法；返回 INFO/WARNING/ERROR/SUCCESS。
// 失败场景：无（未知等级按原样大写返回，前端退化为默认色）。
// 副作用：无。
func normalizeIYUUQueryLogLevel(level string) string {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "", "INFO", "信息":
		return "INFO"
	case "WARN", "WARNING", "警告":
		return "WARNING"
	case "ERR", "ERROR", "错误":
		return "ERROR"
	case "SUCCESS", "成功":
		return "SUCCESS"
	default:
		return strings.ToUpper(strings.TrimSpace(level))
	}
}

func (s *SettingsService) GetSettingsMasked() map[string]any {
	current := s.cfg.Get()
	for _, raw := range toSlice(current["downloaders"]) {
		downloader, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		downloader["password"] = ""
	}

	if cookieCloud, ok := current["cookiecloud"].(map[string]any); ok {
		cookieCloud["e2e_password"] = ""
		current["cookiecloud"] = cookieCloud
	}
	current["network_proxy"] = config.ParseNetworkProxyConfig(current["network_proxy"]).ToMap()

	// Align with Python behavior: do not leak Go-side default merges into UI settings output.
	if ui, ok := current["ui_settings"].(map[string]any); ok {
		if view, ok := ui["torrents_view"].(map[string]any); ok {
			normalizeTorrentsViewFilters(view)
			ui["torrents_view"] = view
			current["ui_settings"] = ui
		}
	}
	return current
}

func (s *SettingsService) UpdateSettings(newConfig map[string]any) error {
	current := s.cfg.Get()

	if rawProxy, exists := newConfig["network_proxy"]; exists {
		normalizedProxy, err := normalizeNetworkProxyValue(rawProxy)
		if err != nil {
			return err
		}
		newConfig["network_proxy"] = normalizedProxy.ToMap()
	}

	if rawDownloaders, exists := newConfig["downloaders"]; exists {
		updated := toSlice(rawDownloaders)
		currentPasswords := map[string]string{}
		for _, raw := range toSlice(current["downloaders"]) {
			downloader, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id := toString(downloader["id"], "")
			if id == "" {
				continue
			}
			currentPasswords[id] = toString(downloader["password"], "")
		}

		for index, raw := range updated {
			downloader, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id := toString(downloader["id"], "")
			if id == "" {
				continue
			}
			password := strings.TrimSpace(toString(downloader["password"], ""))
			if password == "" {
				downloader["password"] = currentPasswords[id]
			}
			updated[index] = downloader
		}
		newConfig["downloaders"] = updated
	}

	for key, value := range newConfig {
		current[key] = value
	}

	if err := s.cfg.Save(current); err != nil {
		return err
	}

	if err := applyNetworkProxyRuntime(config.ParseNetworkProxyConfig(current["network_proxy"])); err != nil {
		return err
	}
	return nil
}

func (s *SettingsService) DownloadersList(enabledOnly bool) []map[string]any {
	cfg := s.cfg.Get()
	downloaders := toSlice(cfg["downloaders"])
	result := make([]map[string]any, 0, len(downloaders))
	for _, raw := range downloaders {
		downloader, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		enabled := toBool(downloader["enabled"], true)
		if enabledOnly && !enabled {
			continue
		}
		item := map[string]any{
			"id":      toString(downloader["id"], ""),
			"name":    toString(downloader["name"], ""),
			"enabled": enabled,
			"color":   toString(downloader["color"], ""),
			// 发布节奏随列表一起返回：自动发种「新增/修改规则」选下载器时直接带出，
			// 不必再为下拉单独请求完整设置。默认值与下载器设置页保持一致（间隔 0、并发 1）。
			"publish_interval_minutes": toIntWithDefault(downloader["publish_interval_minutes"], 0),
			"publish_concurrency":      toIntWithDefault(downloader["publish_concurrency"], 1),
		}
		if paths := downloaderCommonPaths(downloader); len(paths) > 0 {
			item["common_paths"] = paths
		}
		if enabledOnly {
			delete(item, "enabled")
		}
		result = append(result, item)
	}
	return result
}

// DownloaderPassword 按下载器 ID 返回已保存的密码。
// 参数/返回：id 为下载器唯一标识，未命中时返回空串。
// 失败场景：id 为空或配置中不存在该下载器时返回空串。
// 副作用：无副作用，仅从内存配置读取。
func (s *SettingsService) DownloaderPassword(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	for _, raw := range toSlice(s.cfg.Get()["downloaders"]) {
		downloader, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(toString(downloader["id"], "")) == id {
			return toString(downloader["password"], "")
		}
	}
	return ""
}

// DownloaderConfigs 返回下载器完整配置快照，供后端内部连接检测等流程使用。
// 参数/返回：返回值按配置文件中的顺序排列，字段包含连接探测所需的 id/type/host/认证/代理开关等。
// 失败场景：配置结构异常时会跳过异常项，不返回错误。
// 副作用：无副作用，仅从内存配置读取并构造副本。
func (s *SettingsService) DownloaderConfigs() []map[string]any {
	cfg := s.cfg.Get()
	rawDownloaders := toSlice(cfg["downloaders"])
	result := make([]map[string]any, 0, len(rawDownloaders))
	for _, raw := range rawDownloaders {
		downloader, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		result = append(result, map[string]any{
			"id":         toString(downloader["id"], ""),
			"name":       toString(downloader["name"], ""),
			"type":       toString(downloader["type"], ""),
			"host":       toString(downloader["host"], ""),
			"username":   toString(downloader["username"], ""),
			"password":   toString(downloader["password"], ""),
			"enabled":    toBool(downloader["enabled"], true),
			"use_proxy":  toBool(downloader["use_proxy"], false),
			"proxy_port": toIntWithDefault(downloader["proxy_port"], 9090),
		})
	}
	return result
}

// downloaderCommonPaths 提取单个下载器的「常用保存路径」列表（去空去重）。
func downloaderCommonPaths(downloader map[string]any) []string {
	raw := downloader["common_paths"]
	seen := map[string]struct{}{}
	result := make([]string, 0)
	for _, item := range toSlice(raw) {
		path := strings.TrimSpace(toString(item, ""))
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		result = append(result, path)
	}
	return result
}

func (s *SettingsService) BuildDownloaderInfo(trafficTotals, trafficToday, trafficThisMonth map[string]map[string]int64) []map[string]any {
	downloaders := s.DownloadersList(false)
	cfg := s.cfg.Get()
	rawDownloaders := toSlice(cfg["downloaders"])
	configByID := map[string]map[string]any{}
	for _, raw := range rawDownloaders {
		if item, ok := raw.(map[string]any); ok {
			configByID[toString(item["id"], "")] = item
		}
	}

	result := make([]map[string]any, 0, len(downloaders))
	for _, downloader := range downloaders {
		dID := toString(downloader["id"], "")
		name := toString(downloader["name"], "")
		enabled := toBool(downloader["enabled"], false)
		typed := ""
		if raw, ok := configByID[dID]; ok {
			typed = toString(raw["type"], "")
		}

		details := map[string]any{}
		today := trafficToday[dID]
		totals := trafficTotals[dID]
		month := trafficThisMonth[dID]
		details["今日下载量"] = formatBytes(today["today_dl"])
		details["今日上传量"] = formatBytes(today["today_ul"])
		details["本月下载量"] = formatBytes(month["month_dl"])
		details["本月上传量"] = formatBytes(month["month_ul"])
		details["累计下载量"] = formatBytes(totals["total_dl"])
		details["累计上传量"] = formatBytes(totals["total_ul"])

		status := "未配置"
		if enabled {
			status = "已配置"
		}

		result = append(result, map[string]any{
			"id":      dID,
			"name":    name,
			"type":    typed,
			"enabled": enabled,
			"status":  status,
			"details": details,
		})
	}
	return result
}
