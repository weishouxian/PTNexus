package repository

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestNovaHDApplyRecordSuccessDedupes(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:novahd_apply_records?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	repo := NewNovaHDApplyRepository(&Store{DB: db, DBType: "sqlite"})
	if err := repo.Migrate(); err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	record := NovaHDApplyRecord{
		DedupeKey:            "key-1",
		TorrentID:            "89823",
		TorrentURL:           "https://pt.novahd.top/details.php?id=89823",
		TorrentName:          "A",
		TargetLink:           "https://pt.example.org/details.php?id=1&uploaded=1",
		NormalizedTargetLink: "https://pt.example.org/details.php?id=1",
	}
	if err := repo.RecordSuccess([]NovaHDApplyRecord{record}); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	if err := repo.RecordSuccess([]NovaHDApplyRecord{record}); err != nil {
		t.Fatalf("重复写入不应报错: %v", err)
	}

	var total int64
	if err := db.Model(&NovaHDApplyRecord{}).Count(&total).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if total != 1 {
		t.Fatalf("相同去重键应只保留一条记录，实际 %d 条", total)
	}

	found, err := repo.FindExisting([]string{"key-1", "key-2"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(found) != 1 || found["key-1"] == "" {
		t.Fatalf("应命中 key-1 且带导入时间，实际 %+v", found)
	}
	if _, exists := found["key-2"]; exists {
		t.Fatalf("不存在的去重键不应命中")
	}
}
