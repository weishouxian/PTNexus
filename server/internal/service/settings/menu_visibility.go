package settings

// 导航菜单项：键名与前端 App.vue 的菜单一一对应，顺序即设置页里的展示顺序。
// 未出现在用户配置里的键按 menuVisibilityDefaultHidden 的默认值处理（默认隐藏的见该表，其余显示）。
var menuVisibilityKeys = []string{
	"home",
	"info",
	"torrents",
	"reseed",
	"scheduled_seeding",
	"auto_seed",
	"publish_progress",
	"publish_logs",
	"sites",
	"site_data",
	"resource_info",
	"bangumi",
	"settings",
}

// menuVisibilityDefaultHidden 为默认隐藏的菜单项。
// 这些入口面向特定的排查/维护场景（自动发种、发种日志、做种检索、资源信息、番组数据），
// 日常使用频率低，首次部署时收进「菜单显示」里按需打开，避免主菜单过长；
// 用户在设置页保存过则以保存值为准。
var menuVisibilityDefaultHidden = map[string]bool{
	"auto_seed":     true,
	"publish_logs":  true,
	"sites":         true,
	"resource_info": true,
	"bangumi":       true,
}

// MenuVisibilityKeys 返回导航菜单项的键名（供前端渲染设置项时对齐顺序）。
func MenuVisibilityKeys() []string {
	keys := make([]string, len(menuVisibilityKeys))
	copy(keys, menuVisibilityKeys)
	return keys
}

// GetMenuVisibility 返回导航菜单的显隐配置。
// 参数/返回：返回 key -> 是否显示；未配置的菜单项按 menuVisibilityDefaultHidden 取默认值。
// 失败场景：配置缺失或结构异常时按默认值返回，不报错。
// 副作用：无，仅读取内存配置。
//
// 优先级：用户在设置页保存的值 > 默认值（见 menuVisibilityDefaultHidden）。
// 「自动发种」同样只由这里控制（默认隐藏），不再受任何环境变量门禁影响。
func (s *SettingsService) GetMenuVisibility() map[string]bool {
	result := make(map[string]bool, len(menuVisibilityKeys))
	for _, key := range menuVisibilityKeys {
		result[key] = !menuVisibilityDefaultHidden[key]
	}

	cfg := s.cfg.Get()
	ui, ok := cfg["ui_settings"].(map[string]any)
	if !ok {
		return result
	}
	saved, ok := ui["menu_visibility"].(map[string]any)
	if !ok {
		return result
	}
	for key, value := range saved {
		if _, known := result[key]; !known {
			continue
		}
		result[key] = toBool(value, true)
	}
	return result
}

// SaveMenuVisibility 保存导航菜单的显隐配置。
// 参数/返回：items 为 key -> 是否显示；返回错误表示写入失败。
// 失败场景：配置保存失败时返回错误。
// 副作用：写入配置文件并持久化；未提交的菜单项保持原值。
func (s *SettingsService) SaveMenuVisibility(items map[string]bool) error {
	cfg := s.cfg.Get()
	ui := ensureMap(cfg, "ui_settings")
	saved := ensureMap(ui, "menu_visibility")
	for key, visible := range items {
		if !isMenuVisibilityKey(key) {
			continue
		}
		saved[key] = visible
	}
	ui["menu_visibility"] = saved
	cfg["ui_settings"] = ui
	return s.cfg.Save(cfg)
}

func isMenuVisibilityKey(key string) bool {
	for _, known := range menuVisibilityKeys {
		if known == key {
			return true
		}
	}
	return false
}
