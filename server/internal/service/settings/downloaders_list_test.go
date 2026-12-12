package settings

import (
	"path/filepath"
	"testing"

	"github.com/pt-nexus/server/internal/config"
)

// TestDownloadersListIncludesPublishPacing 校验下载器列表带出发布节奏字段：
// 已配置的按配置值返回，未配置的回落默认（间隔 0、并发 1），避免前端规则弹框带出空值。
func TestDownloadersListIncludesPublishPacing(t *testing.T) {
	manager, err := config.NewManager(config.RuntimePaths{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := manager.Get()
	cfg["downloaders"] = []map[string]any{
		{
			"id":                       "dl-a",
			"name":                     "盒子",
			"enabled":                  true,
			// JSON 解码后数字是 float64，必须能读出来
			"publish_interval_minutes": float64(30),
			"publish_concurrency":      float64(3),
		},
		{
			"id":      "dl-b",
			"name":    "NAS",
			"enabled": true,
		},
	}
	if err := manager.Save(cfg); err != nil {
		t.Fatal(err)
	}
	svc := NewSettingsService(manager)

	list := svc.DownloadersList(false)
	if len(list) != 2 {
		t.Fatalf("应返回 2 台下载器，实际 %d：%+v", len(list), list)
	}

	byID := make(map[string]map[string]any, len(list))
	for _, item := range list {
		byID[toString(item["id"], "")] = item
	}

	configured := byID["dl-a"]
	if configured == nil {
		t.Fatalf("缺少 dl-a：%+v", list)
	}
	if got := toIntWithDefault(configured["publish_interval_minutes"], -1); got != 30 {
		t.Errorf("dl-a 发种间隔应为 30，实际 %v", configured["publish_interval_minutes"])
	}
	if got := toIntWithDefault(configured["publish_concurrency"], -1); got != 3 {
		t.Errorf("dl-a 每波并发应为 3，实际 %v", configured["publish_concurrency"])
	}

	fallback := byID["dl-b"]
	if fallback == nil {
		t.Fatalf("缺少 dl-b：%+v", list)
	}
	if got := toIntWithDefault(fallback["publish_interval_minutes"], -1); got != 0 {
		t.Errorf("未配置时发种间隔默认应为 0，实际 %v", fallback["publish_interval_minutes"])
	}
	if got := toIntWithDefault(fallback["publish_concurrency"], -1); got != 1 {
		t.Errorf("未配置时每波并发默认应为 1，实际 %v", fallback["publish_concurrency"])
	}
}
