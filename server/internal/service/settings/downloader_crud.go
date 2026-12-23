package settings

import (
	"fmt"
	"strings"
)

// UpsertDownloader 只保存单个下载器配置（按 id 新增或覆盖）。
//
// 参数/返回：payload 为单个下载器对象的完整字段；返回保存后的配置副本（password 已打码）。
// 失败场景：id 为空返回 *InvalidSettingsError；写配置文件失败返回底层错误。
// 副作用：写入 config.json，仅替换 downloaders 数组中该 id 的条目，其它下载器与设置项保持不动。
func (s *SettingsService) UpsertDownloader(payload map[string]any) (map[string]any, error) {
	if payload == nil {
		return nil, &InvalidSettingsError{Message: "下载器配置不能为空"}
	}

	saved := make(map[string]any, len(payload))
	for key, value := range payload {
		saved[key] = value
	}

	id := strings.TrimSpace(toString(saved["id"], ""))
	if id == "" {
		return nil, &InvalidSettingsError{Message: "下载器 ID 不能为空"}
	}
	saved["id"] = id

	current := s.cfg.Get()
	downloaders := toSlice(current["downloaders"])
	next := make([]any, 0, len(downloaders)+1)
	replaced := false

	for _, raw := range downloaders {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(toString(item["id"], "")) != id {
			next = append(next, item)
			continue
		}
		// 密码留空表示沿用已保存的密码：设置页读到的密码恒为空串，
		// 用户未重新输入时不能把已保存的密码覆盖成空。
		if strings.TrimSpace(toString(saved["password"], "")) == "" {
			saved["password"] = item["password"]
		}
		next = append(next, saved)
		replaced = true
	}

	if !replaced {
		next = append(next, saved)
	}

	current["downloaders"] = next
	if err := s.cfg.Save(current); err != nil {
		return nil, fmt.Errorf("保存下载器配置失败: %w", err)
	}

	result := make(map[string]any, len(saved))
	for key, value := range saved {
		result[key] = value
	}
	result["password"] = ""
	return result, nil
}

// DeleteDownloader 按 id 删除单个下载器配置。
//
// 参数/返回：id 为下载器唯一标识；返回是否真的删除了条目（不存在则 false）。
// 失败场景：id 为空返回 *InvalidSettingsError；写配置文件失败返回底层错误。
// 副作用：写入 config.json，仅从 downloaders 数组移除该 id 的条目。
func (s *SettingsService) DeleteDownloader(id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, &InvalidSettingsError{Message: "下载器 ID 不能为空"}
	}

	current := s.cfg.Get()
	downloaders := toSlice(current["downloaders"])
	next := make([]any, 0, len(downloaders))
	removed := false

	for _, raw := range downloaders {
		item, ok := raw.(map[string]any)
		if ok && strings.TrimSpace(toString(item["id"], "")) == id {
			removed = true
			continue
		}
		next = append(next, raw)
	}

	if !removed {
		return false, nil
	}

	current["downloaders"] = next
	if err := s.cfg.Save(current); err != nil {
		return false, fmt.Errorf("删除下载器配置失败: %w", err)
	}
	return true, nil
}
