package settings

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/pt-nexus/server/internal/config"
)

// newDownloaderCRUDService 构造一个临时配置文件上的设置服务，供下载器单台增删改测试复用。
func newDownloaderCRUDService(t *testing.T) (*SettingsService, *config.Manager) {
	t.Helper()
	manager, err := config.NewManager(config.RuntimePaths{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := manager.Get()
	cfg["downloaders"] = []map[string]any{
		{"id": "dl-a", "name": "盒子", "host": "10.0.0.1:8080", "password": "old-secret", "enabled": true},
		{"id": "dl-b", "name": "NAS", "host": "10.0.0.2:8080", "password": "nas-secret", "enabled": true},
	}
	if err := manager.Save(cfg); err != nil {
		t.Fatal(err)
	}
	return NewSettingsService(manager), manager
}

// TestUpsertDownloaderOnlyTouchesTarget 校验单台保存只替换目标下载器，且密码留空时沿用旧值。
func TestUpsertDownloaderOnlyTouchesTarget(t *testing.T) {
	svc, manager := newDownloaderCRUDService(t)

	saved, err := svc.UpsertDownloader(map[string]any{
		"id":         "dl-a",
		"name":       "盒子-改",
		"host":       "10.0.0.9:8080",
		"password":   "",
		"enabled":    false,
		"proxy_port": float64(9090),
	})
	if err != nil {
		t.Fatal(err)
	}
	if toString(saved["password"], "x") != "" {
		t.Errorf("返回的配置应打码密码，实际 %v", saved["password"])
	}

	cfg := manager.Get()
	downloaders := toSlice(cfg["downloaders"])
	if len(downloaders) != 2 {
		t.Fatalf("单台保存不应增删条目，实际 %d 条：%+v", len(downloaders), downloaders)
	}

	byID := map[string]map[string]any{}
	for _, raw := range downloaders {
		item, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("下载器配置结构异常：%+v", raw)
		}
		byID[toString(item["id"], "")] = item
	}

	target := byID["dl-a"]
	if target == nil {
		t.Fatal("dl-a 丢失")
	}
	if toString(target["name"], "") != "盒子-改" {
		t.Errorf("dl-a 名称未更新：%v", target["name"])
	}
	if toString(target["password"], "") != "old-secret" {
		t.Errorf("密码留空时应沿用旧密码，实际 %v", target["password"])
	}
	if toBool(target["enabled"], true) {
		t.Error("dl-a 应已停用")
	}

	other := byID["dl-b"]
	if other == nil {
		t.Fatal("dl-b 被误删")
	}
	if toString(other["name"], "") != "NAS" || toString(other["password"], "") != "nas-secret" {
		t.Errorf("dl-b 不应被本次保存影响：%+v", other)
	}
}

// TestUpsertDownloaderAppendsNew 校验新增 id 时追加到列表末尾。
func TestUpsertDownloaderAppendsNew(t *testing.T) {
	svc, manager := newDownloaderCRUDService(t)

	if _, err := svc.UpsertDownloader(map[string]any{
		"id":       "dl-new",
		"name":     "新机器",
		"password": "fresh",
		"enabled":  true,
	}); err != nil {
		t.Fatal(err)
	}

	downloaders := toSlice(manager.Get()["downloaders"])
	if len(downloaders) != 3 {
		t.Fatalf("应追加到 3 条，实际 %d", len(downloaders))
	}
	last, ok := downloaders[2].(map[string]any)
	if !ok || toString(last["id"], "") != "dl-new" {
		t.Fatalf("新下载器应追加在末尾：%+v", downloaders)
	}
	if toString(last["password"], "") != "fresh" {
		t.Errorf("新下载器密码应原样落库，实际 %v", last["password"])
	}
}

// TestDeleteDownloaderRemovesOnlyTarget 校验删除只移除目标下载器。
func TestDeleteDownloaderRemovesOnlyTarget(t *testing.T) {
	svc, manager := newDownloaderCRUDService(t)

	removed, err := svc.DeleteDownloader(" dl-a ")
	if err != nil {
		t.Fatal(err)
	}
	if !removed {
		t.Fatal("dl-a 应被删除")
	}

	downloaders := toSlice(manager.Get()["downloaders"])
	if len(downloaders) != 1 {
		t.Fatalf("删除后应剩 1 条，实际 %d", len(downloaders))
	}
	left, ok := downloaders[0].(map[string]any)
	if !ok || toString(left["id"], "") != "dl-b" {
		t.Fatalf("应只剩 dl-b：%+v", downloaders)
	}

	removed, err = svc.DeleteDownloader("dl-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	if removed {
		t.Error("不存在的下载器应返回 false")
	}
}

// TestDownloaderCRUDRejectsEmptyID 校验空 id 按参数错误处理。
func TestDownloaderCRUDRejectsEmptyID(t *testing.T) {
	svc, _ := newDownloaderCRUDService(t)

	if _, err := svc.UpsertDownloader(map[string]any{"name": "无 ID"}); err == nil {
		t.Error("空 id 保存应报错")
	} else {
		var invalid *InvalidSettingsError
		if !errors.As(err, &invalid) {
			t.Errorf("空 id 应返回 InvalidSettingsError，实际 %v", err)
		}
	}

	if _, err := svc.DeleteDownloader("  "); err == nil {
		t.Error("空 id 删除应报错")
	}
}
