package persist

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/pt-nexus/server/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newManualUpdateWarningRepo(t *testing.T) (*repository.MigrateRepository, *gorm.DB) {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	store := &repository.Store{DB: db, DBType: "sqlite"}
	if err := repository.NewSchemaManager(store).EnsureSchema(); err != nil {
		t.Fatalf("初始化表结构失败: %v", err)
	}
	return repository.NewMigrateRepository(store), db
}

func seedRecordWithWarning() map[string]any {
	return map[string]any{
		"hash":                     "h-warn",
		"torrent_id":               "1002",
		"site_name":                "zmpt",
		"nickname":                 "zmpt",
		"name":                     "Warn Movie 2018 1080P",
		"title":                    "Warn Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb",
		"type":                     "category.movie",
		"medium":                   "medium.webdl",
		"video_codec":              "video.h265",
		"audio_codec":              "audio.aac",
		"resolution":               "resolution.r1080p",
		"source":                   "source.thailand",
		"tags":                     `["tag.中字"]`,
		"title_components":         `[{"key":"年份","value":"2018"},{"key":"分辨率","value":"1080P"}]`,
		"is_reviewed":              true,
		"warning_count":            3,
		"warnings_json":            `[{"key":"douban-link-empty","label":"豆瓣链接为空","message":"x"}]`,
		"screenshot_review_status": "none",
		"created_at":               "2026-12-17 10:00:00",
		"updated_at":               "2026-12-17 10:00:00",
	}
}

func TestManualUpdateRecomputesAndClearsWarnings(t *testing.T) {
	repo, db := newManualUpdateWarningRepo(t)
	if err := db.Table("seed_parameters").Create(seedRecordWithWarning()).Error; err != nil {
		t.Fatalf("插入初始记录失败: %v", err)
	}

	// 编辑后仍存在问题（分辨率写成 1080P、缺豆瓣/海报）：告警应重算保留，不能简单清零。
	problemPayload := map[string]any{
		"torrent_id":   "1002",
		"site_name":    "zmpt",
		"torrent_name": "Warn Movie 2018 1080P",
		"updated_parameters": map[string]any{
			"title":       "Warn Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb",
			"poster":      "",
			"screenshots": "",
			"statement":   "",
			"body":        "",
			"mediainfo":   "",
			"title_components": []any{
				map[string]any{"key": "年份", "value": "2018"},
				map[string]any{"key": "分辨率", "value": "1080P"},
				map[string]any{"key": "媒介", "value": "WEB-DL"},
				map[string]any{"key": "视频编码", "value": "H.265"},
				map[string]any{"key": "音频编码", "value": "AAC"},
			},
			"standardized_params": map[string]any{
				"type":         "category.movie",
				"medium":       "medium.webdl",
				"video_codec":  "video.h265",
				"audio_codec":  "audio.aac",
				"resolution":   "resolution.r1080p",
				"team":         "ZmWeb",
				"source":       "source.thailand",
				"tags":         []any{"tag.中字"},
				"douban_link":  "",
				"imdb_link":    "",
				"tmdb_link":    "",
				"bangumi_link": "",
			},
		},
	}
	result, status := ApplyManualUpdateFromPayload(repo, problemPayload, nil, nil)
	if status != 200 || result["success"] != true {
		t.Fatalf("有问题数据保存失败: status=%d result=%+v", status, result)
	}
	var count int
	var warningsJSON string
	if err := db.Raw("SELECT warning_count, warnings_json FROM seed_parameters WHERE torrent_id = '1002'").Row().Scan(&count, &warningsJSON); err != nil {
		t.Fatalf("读取告警列失败: %v", err)
	}
	if count == 0 || !strings.Contains(warningsJSON, "resolution-case-invalid") {
		t.Fatalf("仍有问题时应保留新告警: count=%d json=%s", count, warningsJSON)
	}

	// 编辑修完所有问题后保存：告警自动清空（取消警告）。
	fixedPayload := map[string]any{
		"torrent_id":   "1002",
		"site_name":    "zmpt",
		"torrent_name": "Warn Movie 2018 1080p",
		"updated_parameters": map[string]any{
			"title":        "Warn Movie 2018 1080p WEB-DL H.265 AAC-ZmWeb",
			"douban_link":  "https://movie.douban.com/subject/2/",
			"imdb_link":    "",
			"tmdb_link":    "",
			"bangumi_link": "",
			"poster":       "[img]https://img.example/p.jpg[/img]",
			"screenshots":  "https://img.example/1.jpg\nhttps://img.example/2.jpg\nhttps://img.example/3.jpg",
			"statement":    "",
			"body":         "◎片名 Warn Movie\n◎产地 泰国\n◎简介 test",
			"mediainfo":    "General\nComplete name : /media/movie.mkv\nVideo\nDuration : 1 h 30 min\nWidth : 1920\nHeight : 1080\nAudio",
			"title_components": []any{
				map[string]any{"key": "年份", "value": "2018"},
				map[string]any{"key": "分辨率", "value": "1080p"},
				map[string]any{"key": "媒介", "value": "WEB-DL"},
				map[string]any{"key": "视频编码", "value": "H.265"},
				map[string]any{"key": "音频编码", "value": "AAC"},
			},
			"standardized_params": map[string]any{
				"type":         "category.movie",
				"medium":       "medium.webdl",
				"video_codec":  "video.h265",
				"audio_codec":  "audio.aac",
				"resolution":   "resolution.r1080p",
				"team":         "ZmWeb",
				"source":       "source.thailand",
				"tags":         []any{"tag.中字"},
				"douban_link":  "https://movie.douban.com/subject/2/",
				"imdb_link":    "",
				"tmdb_link":    "",
				"bangumi_link": "",
			},
		},
	}
	result, status = ApplyManualUpdateFromPayload(repo, fixedPayload, nil, nil)
	if status != 200 || result["success"] != true {
		t.Fatalf("修复后保存失败: status=%d result=%+v", status, result)
	}
	if err := db.Raw("SELECT warning_count, warnings_json FROM seed_parameters WHERE torrent_id = '1002'").Row().Scan(&count, &warningsJSON); err != nil {
		t.Fatalf("读取告警列失败: %v", err)
	}
	if count != 0 || warningsJSON != "" {
		t.Fatalf("修复后告警应清空: count=%d json=%s", count, warningsJSON)
	}
}
