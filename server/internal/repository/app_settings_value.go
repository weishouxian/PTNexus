package repository

import (
	"fmt"
	"strings"
	"time"
)

// LoadValue 读取 app_settings 中任意 key 的 JSON 文本。
// 参数/返回：key 为设置键；返回文本、是否存在与错误。
// 失败场景：数据库不可用或查询失败时返回错误。
// 副作用：无，只读。
func (r *AppSettingsRepository) LoadValue(key string) (string, bool, error) {
	if r == nil || r.store == nil || r.store.DB == nil {
		return "", false, fmt.Errorf("database store is not initialized")
	}
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" {
		return "", false, fmt.Errorf("setting key is empty")
	}

	rows := make([]struct {
		ValueJSON string `gorm:"column:value_json"`
	}, 0, 1)
	if err := r.store.DB.Raw(
		"SELECT value_json FROM app_settings WHERE setting_key = ? LIMIT 1",
		trimmedKey,
	).Scan(&rows).Error; err != nil {
		return "", false, err
	}
	if len(rows) == 0 || strings.TrimSpace(rows[0].ValueJSON) == "" {
		return "", false, nil
	}
	return rows[0].ValueJSON, true, nil
}

// SaveValue 写入 app_settings 中任意 key 的 JSON 文本（存在则覆盖）。
// 参数/返回：key 为设置键，value 为 JSON 文本；返回写入错误。
// 失败场景：数据库不可用、key 为空或写入失败时返回错误。
// 副作用：写入/覆盖 app_settings 一行。
func (r *AppSettingsRepository) SaveValue(key string, value string) error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return fmt.Errorf("database store is not initialized")
	}
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" {
		return fmt.Errorf("setting key is empty")
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	switch strings.ToLower(strings.TrimSpace(r.store.DBType)) {
	case "mysql":
		return r.store.DB.Exec(
			`INSERT INTO app_settings (setting_key, value_json, created_at, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON DUPLICATE KEY UPDATE value_json = VALUES(value_json), updated_at = VALUES(updated_at)`,
			trimmedKey,
			value,
			now,
			now,
		).Error
	case "postgresql":
		return r.store.DB.Exec(
			`INSERT INTO app_settings (setting_key, value_json, created_at, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT (setting_key) DO UPDATE
			 SET value_json = EXCLUDED.value_json, updated_at = EXCLUDED.updated_at`,
			trimmedKey,
			value,
			now,
			now,
		).Error
	default:
		return r.store.DB.Exec(
			`INSERT INTO app_settings (setting_key, value_json, created_at, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT(setting_key) DO UPDATE
			 SET value_json = excluded.value_json, updated_at = excluded.updated_at`,
			trimmedKey,
			value,
			now,
			now,
		).Error
	}
}
