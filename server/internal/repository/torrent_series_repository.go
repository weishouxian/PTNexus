package repository

import (
	"sort"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/service/seriespack"
)

const seriesBackfillLogModule = "剧集坐标回填"

// seriesBackfillBatchSize 每次读取/写回的种子条数，控制单次事务体积。
const seriesBackfillBatchSize = 500

// BackfillTorrentSeriesKeys 为存量种子补齐剧集坐标（series_key / series_season / series_episodes / series_pack）。
// 参数/返回：store 为数据库入口；无待回填数据时立即返回。
// 失败场景：查询或写库失败时记录告警并中止（剩余数据等下一轮种子同步自然补齐），不影响启动主流程。
// 副作用：更新 torrents 表的剧集坐标列。**设计为可在启动后异步调用**，不阻塞启动。
//
// 为什么需要回填：剧集坐标是随种子同步写入的，升级前入库的存量行没有这几列；
// 而「删种前判断是否已有合集」与「按资源筛选」都依赖它，不回填就会漏掉老数据。
//
// 终止性：先看是否还有未处理行（series_key IS NULL），再按 (hash, downloader_id) 全表稳定顺序分页。
// ⚠️ 分页 SQL 必须不带筛选条件 —— 带 WHERE 时每处理完一批，剩余集合就少一批，
// 而 offset 照常递增，会直接跳过一半的行（2026-12-11 线上实测：14078 条只回填了 7075 条）。
// 解析不出剧集坐标的行写空串占位（不是 NULL），因此不满足 IS NULL，不会被下一轮重扫；
// 需要按新算法重算存量时，把这几列清空（置 NULL）再重启即可。
func BackfillTorrentSeriesKeys(store *Store) {
	if store == nil || store.DB == nil {
		return
	}
	type countRow struct {
		Total int64 `gorm:"column:total"`
	}
	pending := countRow{}
	if err := store.DB.Raw(`SELECT COUNT(*) AS total FROM torrents WHERE series_key IS NULL`).Scan(&pending).Error; err != nil {
		logx.Warnf(seriesBackfillLogModule, "统计待回填种子失败 err=%v", err)
		return
	}
	if pending.Total == 0 {
		return
	}

	// 分页边界取全表条数：下面的 SELECT 不带 WHERE，游标才不会随写库而漂移。
	all := countRow{}
	if err := store.DB.Raw(`SELECT COUNT(*) AS total FROM torrents`).Scan(&all).Error; err != nil {
		logx.Warnf(seriesBackfillLogModule, "统计种子总数失败 err=%v", err)
		return
	}
	total := int(all.Total)
	logx.Infof(seriesBackfillLogModule, "开始回填存量种子的剧集坐标 pending=%d total=%d", pending.Total, total)

	type nameRow struct {
		Hash         string  `gorm:"column:hash"`
		DownloaderID string  `gorm:"column:downloader_id"`
		Name         string  `gorm:"column:name"`
		SeriesKey    *string `gorm:"column:series_key"`
	}

	updated := 0
	failed := 0
	for offset := 0; offset < total; offset += seriesBackfillBatchSize {
		rows := make([]nameRow, 0, seriesBackfillBatchSize)
		if err := store.DB.Raw(
			`SELECT hash, downloader_id, name, series_key FROM torrents ORDER BY hash, downloader_id LIMIT ? OFFSET ?`,
			seriesBackfillBatchSize, offset,
		).Scan(&rows).Error; err != nil {
			logx.Warnf(seriesBackfillLogModule, "读取待回填种子失败 offset=%d err=%v", offset, err)
			return
		}
		if len(rows) == 0 {
			break
		}

		type updateRow struct {
			hash         string
			downloaderID string
			seriesKey    string
			season       int
			episodes     string
			pack         int
		}
		updates := make([]updateRow, 0, len(rows))
		for _, row := range rows {
			if row.SeriesKey != nil && strings.TrimSpace(*row.SeriesKey) != "" {
				// 已有坐标，跳过解析（重复启动时既不写库也不白算）。
				continue
			}
			key := seriespack.FromName(row.Name)
			packFlag := 0
			if key.Pack || key.SeasonOnly {
				packFlag = 1
			}
			updates = append(updates, updateRow{
				hash:         row.Hash,
				downloaderID: row.DownloaderID,
				seriesKey:    key.SeriesID(),
				season:       key.Season,
				episodes:     seriespack.EncodeEpisodes(key.Episodes),
				pack:         packFlag,
			})
		}

		tx := store.DB.Begin()
		if tx.Error != nil {
			logx.Warnf(seriesBackfillLogModule, "开启事务失败 err=%v", tx.Error)
			return
		}
		for _, update := range updates {
			// 解析不出剧集坐标（电影 / 命名异常）也写空串占位：写 NULL 会被下一轮当成未处理重复回填。
			if err := tx.Exec(
				`UPDATE torrents SET series_key = ?, series_season = ?, series_episodes = ?, series_pack = ? WHERE hash = ? AND downloader_id = ?`,
				update.seriesKey, update.season, update.episodes, update.pack, update.hash, update.downloaderID,
			).Error; err != nil {
				failed++
				continue
			}
			updated++
		}
		if err := tx.Commit().Error; err != nil {
			logx.Warnf(seriesBackfillLogModule, "提交回填事务失败 err=%v", err)
			return
		}
	}

	logx.Infof(seriesBackfillLogModule, "剧集坐标回填完成 updated=%d failed=%d total=%d", updated, failed, total)
}

// ListSeriesCandidates 读取同一系列键下的全部种子（含隐藏记录），供删种前判断是否已有合集。
// 参数/返回：seriesKeys 为系列键集合；返回按系列键分组的种子列表；入参为空时返回空 map。
// 失败场景：查询失败时返回错误，由调用方决定是否降级为「不做保护」。
// 副作用：无（只读）。
//
// 说明：这里刻意不按 series_season 过滤——季号相容性（任一方未知都算相容）
// 在内存里判定更准确，SQL 侧过滤会漏掉季号为 0 的整季包。
func (r *TorrentDataRepository) ListSeriesCandidates(seriesKeys []string) (map[string][]TorrentSeriesRow, error) {
	cleaned := make([]string, 0, len(seriesKeys))
	seen := map[string]struct{}{}
	for _, key := range seriesKeys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		cleaned = append(cleaned, trimmed)
	}
	sort.Strings(cleaned)
	if len(cleaned) == 0 {
		return map[string][]TorrentSeriesRow{}, nil
	}

	rows := make([]TorrentSeriesRow, 0, 32)
	err := r.store.DB.Raw(`
		SELECT hash, name, size, downloader_id, series_key, series_season, series_episodes, series_pack
		FROM torrents
		WHERE series_key IN ?
	`, cleaned).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	grouped := make(map[string][]TorrentSeriesRow, len(cleaned))
	for _, row := range rows {
		grouped[row.SeriesKey] = append(grouped[row.SeriesKey], row)
	}
	return grouped, nil
}

// TorrentSeriesRow 是参与剧集关系判定的最小种子信息。
type TorrentSeriesRow struct {
	Hash           string `gorm:"column:hash"`
	Name           string `gorm:"column:name"`
	Size           int64  `gorm:"column:size"`
	DownloaderID   string `gorm:"column:downloader_id"`
	SeriesKey      string `gorm:"column:series_key"`
	SeriesSeason   int    `gorm:"column:series_season"`
	SeriesEpisodes string `gorm:"column:series_episodes"`
	SeriesPack     int    `gorm:"column:series_pack"`
}

// Key 把库内记录还原成 seriespack.Key。
// 参数/返回：返回剧集坐标；series_key 为空时用 name 现算（兼容未回填的存量行）。
// 副作用：无。
func (r TorrentSeriesRow) Key() seriespack.Key {
	if strings.TrimSpace(r.SeriesKey) == "" {
		return seriespack.FromName(r.Name)
	}
	return seriespack.Key{
		Series:     strings.SplitN(r.SeriesKey, "|", 2)[0],
		Year:       seriesYearPart(r.SeriesKey),
		Season:     r.SeriesSeason,
		Episodes:   seriespack.DecodeEpisodes(r.SeriesEpisodes),
		Pack:       r.SeriesPack == 1,
		SeasonOnly: r.SeriesPack == 1 && strings.TrimSpace(r.SeriesEpisodes) == "",
	}
}

// seriesYearPart 取系列键里 "|" 之后的年份部分。
func seriesYearPart(seriesKey string) string {
	parts := strings.SplitN(seriesKey, "|", 2)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}
