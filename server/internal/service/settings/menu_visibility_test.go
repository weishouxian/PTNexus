package settings

import (
	"path/filepath"
	"testing"

	"github.com/pt-nexus/server/internal/config"
)

func TestMenuVisibilityDefaultsAndSave(t *testing.T) {
	manager, err := config.NewManager(config.RuntimePaths{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewSettingsService(manager)

	got := svc.GetMenuVisibility()
	if len(got) != len(menuVisibilityKeys) {
		t.Fatalf("应返回全部 %d 个菜单键，实际 %d", len(menuVisibilityKeys), len(got))
	}
	for _, key := range menuVisibilityKeys {
		// 默认值来自 menuVisibilityDefaultHidden：自动发种、发种日志、做种检索、资源信息、番组数据默认隐藏。
		want := !menuVisibilityDefaultHidden[key]
		if got[key] != want {
			t.Errorf("默认 %q 应为 %v，实际 %v", key, want, got[key])
		}
	}

	if err := svc.SaveMenuVisibility(map[string]bool{
		"home":        false,
		"auto_seed":   true,
		"unknown_key": false,
	}); err != nil {
		t.Fatal(err)
	}

	got = svc.GetMenuVisibility()
	if got["home"] {
		t.Error("保存后首页菜单应隐藏")
	}
	// 自动发种默认隐藏，但不再受环境变量门禁：用户保存 true 后应正常显示。
	if !got["auto_seed"] {
		t.Error("保存 true 后自动发种菜单应显示")
	}
	if !got["info"] {
		t.Error("未提交的菜单项应保持默认显示")
	}
	// 默认隐藏的项在用户显式保存 true 后应显示（不落库时保持隐藏）。
	if got["publish_logs"] {
		t.Error("未保存时发种日志菜单应保持默认隐藏")
	}
	if err := svc.SaveMenuVisibility(map[string]bool{"publish_logs": true}); err != nil {
		t.Fatal(err)
	}
	if !svc.GetMenuVisibility()["publish_logs"] {
		t.Error("显式保存 true 后发种日志菜单应显示")
	}
	if _, exists := got["unknown_key"]; exists {
		t.Error("未知菜单键不应写入配置")
	}
}
