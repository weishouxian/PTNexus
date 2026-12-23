package crossseed

import (
	"fmt"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"gorm.io/gorm"
)

// warningExcludedTorrentState 与「一种多站」列表（TorrentDataRepository.ListTorrents）同口径：
// state 为「不存在」的 torrents 记录不展示，也不计入告警扫描范围。
const warningExcludedTorrentState = "不存在"

// ScanWarnings 扫描「一种多站」当前种子对应的发布参数，按「发布前提醒」口径重新计算告警并落库。
// 范围只限当前 torrents 表中存在的种子（与列表一致），范围外的历史资源不再计入「共 N 条资源」，
// 其残留的旧告警会一并清零，避免列表按「带警告」筛选时残留。
// 参数/返回：无入参；返回扫描统计（success/scanned/warning_resources/total_warnings/updated/message）与 HTTP 状态码。
// 失败场景：查询或更新数据库失败时返回 500。
// 副作用：仅当告警结果（warning_count/warnings_json）发生变化时才写库，结果未变时零写入。
func (s *CrossSeedService) ScanWarnings() (map[string]any, int) {
	if s == nil || s.repo == nil {
		return map[string]any{"success": false, "error": "一种多站服务未初始化"}, 500
	}
	rows, err := s.repo.RawMaps(`
		SELECT hash, torrent_id, site_name, title, douban_link, poster, screenshots, body,
		       COALESCE(mediainfo, '') AS mediainfo,
		       type, medium, video_codec, audio_codec, resolution, source, tags, title_components,
		       COALESCE(warning_count, 0) AS warning_count,
		       COALESCE(warnings_json, '') AS warnings_json
		FROM seed_parameters
		WHERE name IN (
			SELECT DISTINCT name FROM torrents
			WHERE state != ? AND (is_hidden = 0 OR is_hidden IS NULL) AND name IS NOT NULL AND name != ''
		)
	`, warningExcludedTorrentState)
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}, 500
	}

	type warningUpdate struct {
		hash      string
		torrentID string
		siteName  string
		count     int
		encoded   string
	}
	updates := make([]warningUpdate, 0)
	warningResources := 0
	totalWarnings := 0
	for _, row := range rows {
		warnings := BuildWarningsFromSeedRecord(row)
		count := len(warnings)
		if count > 0 {
			warningResources++
			totalWarnings += count
		}
		encoded := EncodeWarnings(warnings)
		if warningString(row["warnings_json"]) == encoded && warningInt(row["warning_count"]) == count {
			continue
		}
		updates = append(updates, warningUpdate{
			hash:      strings.TrimSpace(warningString(row["hash"])),
			torrentID: strings.TrimSpace(warningString(row["torrent_id"])),
			siteName:  strings.TrimSpace(warningString(row["site_name"])),
			count:     count,
			encoded:   encoded,
		})
	}

	// 范围外（不在当前 torrents 里）的历史资源不再计入「一种多站」提醒，
	// 清掉它们残留的旧告警，避免列表按「带警告」筛选时残留。
	cleanupSQL := `
		UPDATE seed_parameters
		SET warning_count = 0, warnings_json = ''
		WHERE COALESCE(warning_count, 0) > 0
		  AND (name IS NULL OR name = '' OR name NOT IN (
			SELECT DISTINCT name FROM torrents
			WHERE state != ? AND (is_hidden = 0 OR is_hidden IS NULL) AND name IS NOT NULL AND name != ''
		  ))
	`
	cleaned := 0
	err = s.repo.DB().Transaction(func(tx *gorm.DB) error {
		for _, item := range updates {
			result := tx.Exec(
				"UPDATE seed_parameters SET warning_count = ?, warnings_json = ? WHERE hash = ? AND torrent_id = ? AND site_name = ?",
				item.count, item.encoded, item.hash, item.torrentID, item.siteName,
			)
			if result.Error != nil {
				return result.Error
			}
		}
		result := tx.Exec(cleanupSQL, warningExcludedTorrentState)
		if result.Error != nil {
			return result.Error
		}
		cleaned = int(result.RowsAffected)
		return nil
	})
	if err != nil {
		return map[string]any{"success": false, "error": err.Error()}, 500
	}

	logx.Infof(crossSeedLogModule, "问题资源扫描完成 scanned=%d warning_resources=%d total_warnings=%d updated=%d cleaned=%d",
		len(rows), warningResources, totalWarnings, len(updates), cleaned)

	message := fmt.Sprintf("扫描完成：共 %d 条资源，发现 %d 条带警告（共 %d 项）", len(rows), warningResources, totalWarnings)
	return map[string]any{
		"success":           true,
		"scanned":           len(rows),
		"warning_resources": warningResources,
		"total_warnings":    totalWarnings,
		"updated":           len(updates),
		"cleaned":           cleaned,
		"message":           message,
	}, 200
}
