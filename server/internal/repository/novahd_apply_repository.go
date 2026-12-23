package repository

import (
	"strings"
	"time"

	"gorm.io/gorm/clause"
)

// NovaHDApplyRecord 记录 NovaHD 外转链接导入成功的明细，用于下次导入时跳过重复数据。
// 参数/返回：字段直接映射 novahd_apply_records 表。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅承载数据。
type NovaHDApplyRecord struct {
	ID                   uint   `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	DedupeKey            string `json:"dedupe_key" gorm:"column:dedupe_key;size:64;uniqueIndex:uk_novahd_apply_dedupe"`
	TorrentID            string `json:"torrent_id" gorm:"column:torrent_id;size:64"`
	TorrentURL           string `json:"torrent_url" gorm:"column:torrent_url;size:1024"`
	TorrentName          string `json:"torrent_name" gorm:"column:torrent_name;size:512"`
	TargetLink           string `json:"target_link" gorm:"column:target_link;size:1024"`
	NormalizedTargetLink string `json:"normalized_target_link" gorm:"column:normalized_target_link;size:1024"`
	CreatedAt            string `json:"created_at" gorm:"column:created_at;size:32"`
}

// TableName 指定表名。
func (NovaHDApplyRecord) TableName() string { return "novahd_apply_records" }

// NovaHDApplyRepository 封装 NovaHD 外转导入成功记录的读写。
type NovaHDApplyRepository struct {
	store *Store
}

// NewNovaHDApplyRepository 创建 NovaHD 外转导入记录仓库。
// 参数/返回：store 为数据库连接容器，返回可复用的仓库实例。
// 失败场景：无。
// 副作用：无。
func NewNovaHDApplyRepository(store *Store) *NovaHDApplyRepository {
	return &NovaHDApplyRepository{store: store}
}

// Migrate 确保 novahd_apply_records 表存在（列结构由 GORM 推导，sqlite/mysql 通用）。
// 参数/返回：无入参；返回建表错误。
// 失败场景：数据库连接异常或 AutoMigrate 失败。
// 副作用：可能创建表与唯一索引。
func (r *NovaHDApplyRepository) Migrate() error {
	if r == nil || r.store == nil || r.store.DB == nil {
		return nil
	}
	return r.store.DB.AutoMigrate(&NovaHDApplyRecord{})
}

// FindExisting 按去重键批量查询已成功导入过的记录。
// 参数/返回：keys 为去重键列表；返回 去重键 -> 成功导入时间（yyyy-MM-dd HH:mm:ss）。
// 失败场景：数据库查询失败返回 error。
// 副作用：无（只读）。
func (r *NovaHDApplyRepository) FindExisting(keys []string) (map[string]string, error) {
	result := map[string]string{}
	if r == nil || r.store == nil || r.store.DB == nil || len(keys) == 0 {
		return result, nil
	}
	rows := make([]NovaHDApplyRecord, 0, len(keys))
	if err := r.store.DB.
		Select("dedupe_key", "created_at").
		Where("dedupe_key IN ?", keys).
		Find(&rows).Error; err != nil {
		return result, err
	}
	for _, row := range rows {
		if trimmed := strings.TrimSpace(row.DedupeKey); trimmed != "" {
			result[trimmed] = strings.TrimSpace(row.CreatedAt)
		}
	}
	return result, nil
}

// RecordSuccess 写入一批成功导入的记录（去重键冲突时跳过，不会覆盖历史记录）。
// 参数/返回：records 为待写入记录；返回数据库写入错误。
// 失败场景：数据库连接不可用或写入失败。
// 副作用：向 novahd_apply_records 插入新行；CreatedAt 为空时按当前时间补齐。
func (r *NovaHDApplyRepository) RecordSuccess(records []NovaHDApplyRecord) error {
	if r == nil || r.store == nil || r.store.DB == nil || len(records) == 0 {
		return nil
	}
	now := time.Now().In(DatabaseTimeZone).Format("2006-01-02 15:04:05")
	pending := make([]NovaHDApplyRecord, 0, len(records))
	for _, record := range records {
		if strings.TrimSpace(record.DedupeKey) == "" {
			continue
		}
		if strings.TrimSpace(record.CreatedAt) == "" {
			record.CreatedAt = now
		}
		pending = append(pending, record)
	}
	if len(pending) == 0 {
		return nil
	}
	return r.store.DB.
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "dedupe_key"}},
			DoNothing: true,
		}).
		Create(&pending).Error
}
