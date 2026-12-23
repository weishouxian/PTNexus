package repository

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

type SiteConfig struct {
	Nickname               string
	Migration              int
	Cookie                 string
	ForbiddenTransferSites string
}

type SiteLinkRuleRow struct {
	Nickname string `gorm:"column:nickname"`
	BaseURL  string `gorm:"column:base_url"`
}

type TorrentRecord struct {
	Hash         string
	Name         string
	SavePath     string
	Size         int64
	Progress     float64
	State        string
	Sites        string
	TorrentGroup string
	Details      *string
	Downloader   string
	LastSeen     string
	// FirstSeen 是种子首次被同步进库的时间（列表「添加时间」列）。
	FirstSeen    string
	IYUULast     string
	Seeders      int64
	OfficialSite string
	// 剧集坐标（同步时写入）：用于「分集 ⇄ 合集」关系判定与按资源筛选。
	SeriesKey      string
	SeriesSeason   int
	SeriesEpisodes string
	SeriesPack     int
}

type TorrentUploadTotal struct {
	Hash          string
	TotalUploaded int64
}

type TorrentDataRepository struct {
	store *Store
}

type SeedParameterSourceStatus struct {
	HasRecord            bool
	HasFetchedSourceData bool
	IsReviewed           bool
}

func NewTorrentDataRepository(store *Store) *TorrentDataRepository {
	return &TorrentDataRepository{store: store}
}

func (r *TorrentDataRepository) ListSiteConfigs() ([]SiteConfig, error) {
	rows := make([]SiteConfig, 0)
	err := r.store.DB.Raw("SELECT nickname, migration, cookie, forbidden_transfer_sites FROM sites").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// GetSiteConnectionByName 按昵称或站点代码读取站点连接信息（cookie/passkey/base_url）。
// 参数/返回：name 为站点昵称或站点代码；返回站点配置行（map 形式）。
// 失败场景：站点不存在或数据库查询失败时返回错误。
// 副作用：无副作用，仅读取 sites 表。
func (r *TorrentDataRepository) GetSiteConnectionByName(name string) (map[string]any, error) {
	row := map[string]any{}
	err := r.store.DB.Table("sites").
		Select("nickname, site, base_url, special_tracker_domain, cookie, passkey").
		Where("nickname = ? OR site = ?", name, name).
		Limit(1).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if len(row) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return row, nil
}

func (r *TorrentDataRepository) SiteLinkRules() (map[string]any, error) {
	rows := make([]SiteLinkRuleRow, 0)
	if err := r.store.DB.Raw("SELECT nickname, base_url FROM sites").Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := map[string]any{}
	for _, row := range rows {
		nickname := strings.TrimSpace(row.Nickname)
		baseURL := strings.TrimSpace(row.BaseURL)
		if nickname == "" || baseURL == "" {
			continue
		}
		result[nickname] = map[string]any{"base_url": baseURL}
	}
	return result, nil
}

func (r *TorrentDataRepository) ListAllDiscoveredSites() ([]string, error) {
	sitesSet := map[string]struct{}{}

	var torrentSites []string
	if err := r.store.DB.Raw("SELECT DISTINCT sites FROM torrents WHERE sites IS NOT NULL AND sites != '' AND state = '做种中' AND (is_hidden = 0 OR is_hidden IS NULL)").Pluck("sites", &torrentSites).Error; err != nil {
		return nil, err
	}
	for _, site := range torrentSites {
		site = strings.TrimSpace(site)
		if site != "" {
			sitesSet[site] = struct{}{}
		}
	}

	// 从 sites 表读取排序序号
	type siteOrder struct {
		Nickname  string
		SortOrder int
	}
	var siteOrders []siteOrder
	if err := r.store.DB.Raw("SELECT nickname, sort_order FROM sites").Scan(&siteOrders).Error; err != nil {
		return nil, err
	}
	orderMap := map[string]int{}
	for _, so := range siteOrders {
		name := strings.TrimSpace(so.Nickname)
		if name != "" {
			orderMap[name] = so.SortOrder
		}
	}

	result := make([]string, 0, len(sitesSet))
	for site := range sitesSet {
		result = append(result, site)
	}
	sort.Slice(result, func(i, j int) bool {
		oi, oj := orderMap[result[i]], orderMap[result[j]]
		// sort_order 0 的站点排在最后
		if (oi == 0) != (oj == 0) {
			return oi != 0
		}
		if oi != oj {
			return oi < oj
		}
		return result[i] < result[j]
	})
	return result, nil
}

// ListDistinctTorrentSites 读取 torrents 表中出现过的站点昵称列表（支持逗号分隔的历史格式）。
// 参数/返回：无输入；返回去重后的站点昵称列表。
// 失败场景：数据库查询失败。
// 副作用：读取数据库。
func (r *TorrentDataRepository) ListDistinctTorrentSites() ([]string, error) {
	sitesSet := map[string]struct{}{}
	rawSites := make([]string, 0)
	if err := r.store.DB.Raw("SELECT DISTINCT sites FROM torrents WHERE sites IS NOT NULL AND sites != '' AND (is_hidden = 0 OR is_hidden IS NULL)").Pluck("sites", &rawSites).Error; err != nil {
		return nil, err
	}
	for _, raw := range rawSites {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.Contains(raw, ",") {
			for _, part := range strings.Split(raw, ",") {
				part = strings.TrimSpace(part)
				if part != "" {
					sitesSet[part] = struct{}{}
				}
			}
			continue
		}
		sitesSet[raw] = struct{}{}
	}
	result := make([]string, 0, len(sitesSet))
	for site := range sitesSet {
		result = append(result, site)
	}
	sort.Strings(result)
	return result, nil
}

// SiteFieldToNicknameMap 返回 sites 表中 IYUU site 字段到本地 nickname 的映射。
// 参数/返回：无输入；返回 map[sites.site]sites.nickname。
// 失败场景：数据库查询失败。
// 副作用：读取数据库。
func (r *TorrentDataRepository) SiteFieldToNicknameMap() (map[string]string, error) {
	rows := make([]struct {
		Site     string `gorm:"column:site"`
		Nickname string `gorm:"column:nickname"`
	}, 0)
	if err := r.store.DB.Raw("SELECT site, nickname FROM sites WHERE site IS NOT NULL AND site != '' AND nickname IS NOT NULL AND nickname != ''").Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := map[string]string{}
	for _, row := range rows {
		site := strings.TrimSpace(row.Site)
		nick := strings.TrimSpace(row.Nickname)
		if site == "" || nick == "" {
			continue
		}
		result[site] = nick
	}
	return result, nil
}

// IYUUTorrentRow 表示 IYUU 查询所需的 torrents 行字段（只读）。
type IYUUTorrentRow struct {
	Hash       string  `gorm:"column:hash"`
	Name       string  `gorm:"column:name"`
	SavePath   *string `gorm:"column:save_path"`
	Size       int64   `gorm:"column:size"`
	State      *string `gorm:"column:state"`
	Sites      *string `gorm:"column:sites"`
	Details    *string `gorm:"column:details"`
	Downloader string  `gorm:"column:downloader_id"`
}

// ListTorrentsByNameAndSizeForIYUU 按 name+size 查询可用于 IYUU 的 torrents 行。
// 参数/返回：pathFilters 为空则不加路径限制；返回匹配的行列表。
// 失败场景：数据库查询失败。
// 副作用：读取数据库。
func (r *TorrentDataRepository) ListTorrentsByNameAndSizeForIYUU(name string, size int64, pathFilters []string) ([]IYUUTorrentRow, error) {
	name = strings.TrimSpace(name)
	if name == "" || size <= 0 {
		return []IYUUTorrentRow{}, nil
	}
	args := []any{name, size, "不存在", int64(207374182)}
	query := "SELECT hash, name, save_path, size, state, sites, details, downloader_id FROM torrents WHERE name = ? AND size = ? AND state != ? AND size > ? AND (is_hidden = 0 OR is_hidden IS NULL)"
	if len(pathFilters) > 0 {
		placeholders := make([]string, 0, len(pathFilters))
		for _, p := range pathFilters {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, p)
		}
		if len(placeholders) > 0 {
			query += " AND save_path IN (" + strings.Join(placeholders, ",") + ")"
		}
	}

	rows := make([]IYUUTorrentRow, 0)
	if err := r.store.DB.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// InsertMissingIYUUSiteTorrents 为缺失站点插入“未做种”的 torrents 记录。
// 参数/返回：matchedSites 为 db站点昵称->详情链接；返回新增记录数。
// 失败场景：数据库写入失败。
// 副作用：写入数据库（INSERT torrents）。
func (r *TorrentDataRepository) InsertMissingIYUUSiteTorrents(name string, size int64, baseSavePath string, baseDownloaderID string, selectedHash string, matchedSites map[string]string, now string) (int, error) {
	if strings.TrimSpace(name) == "" || size <= 0 || strings.TrimSpace(baseDownloaderID) == "" {
		return 0, nil
	}
	if len(matchedSites) == 0 {
		return 0, nil
	}

	// 获取已存在站点集合（支持逗号分隔历史格式）
	existingRaw := make([]string, 0)
	if err := r.store.DB.Raw("SELECT DISTINCT sites FROM torrents WHERE name = ? AND size = ? AND (is_hidden = 0 OR is_hidden IS NULL)", name, size).Pluck("sites", &existingRaw).Error; err != nil {
		return 0, err
	}
	existing := map[string]struct{}{}
	for _, raw := range existingRaw {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.Contains(raw, ",") {
			for _, part := range strings.Split(raw, ",") {
				part = strings.TrimSpace(part)
				if part != "" {
					existing[part] = struct{}{}
				}
			}
			continue
		}
		existing[raw] = struct{}{}
	}

	inserted := 0
	err := r.store.DB.Transaction(func(db *gorm.DB) error {
		for site, detailsURL := range matchedSites {
			site = strings.TrimSpace(site)
			if site == "" {
				continue
			}
			if _, ok := existing[site]; ok {
				continue
			}

			unique := selectedHash + "_" + site + "_" + now
			sum := sha1.Sum([]byte(unique))
			newHash := hex.EncodeToString(sum[:])

			if err := db.Exec(
				"INSERT INTO torrents (hash, name, save_path, size, progress, state, sites, details, downloader_id, last_seen, iyuu_last_check, seeders, is_hidden) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				newHash,
				name,
				baseSavePath,
				size,
				0.0,
				"未做种",
				site,
				strings.TrimSpace(detailsURL),
				baseDownloaderID,
				now,
				now,
				0,
				0,
			).Error; err != nil {
				return err
			}
			inserted++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// UpdateIYUUCheckAndFillDetails 更新 torrents.iyuu_last_check，并为缺少 details 的记录回填详情链接。
// 参数/返回：matchedSites 为 db站点昵称->详情链接；返回 filledDetails 为回填的 details 条数。
// 失败场景：数据库写入失败。
// 副作用：写入数据库（UPDATE torrents）。
func (r *TorrentDataRepository) UpdateIYUUCheckAndFillDetails(name string, size int64, matchedSites map[string]string, now string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" || size <= 0 {
		return 0, nil
	}
	if now == "" {
		now = time.Now().Format("2006-01-02 15:04:05")
	}

	if err := r.store.DB.Exec("UPDATE torrents SET iyuu_last_check = ? WHERE name = ? AND size = ? AND (is_hidden = 0 OR is_hidden IS NULL)", now, name, size).Error; err != nil {
		return 0, err
	}

	filled := 0
	for site, detailsURL := range matchedSites {
		site = strings.TrimSpace(site)
		if site == "" || strings.TrimSpace(detailsURL) == "" {
			continue
		}
		result := r.store.DB.Exec(
			"UPDATE torrents SET details = ? WHERE name = ? AND size = ? AND sites = ? AND (COALESCE(details, '') = '') AND (is_hidden = 0 OR is_hidden IS NULL)",
			strings.TrimSpace(detailsURL),
			name,
			size,
			site,
		)
		if result.Error != nil {
			return filled, result.Error
		}
		filled += int(result.RowsAffected)
	}
	return filled, nil
}

func (r *TorrentDataRepository) ListTorrents(onlyCompleted bool) ([]TorrentRecord, error) {
	groupColumn := r.store.GroupColumn()
	query := "SELECT hash, name, save_path, size, progress, state, sites, " + groupColumn + " AS torrent_group, official_site, details, downloader_id AS downloader, last_seen, first_seen, iyuu_last_check AS iyuu_last, seeders, series_key, series_season, series_episodes, series_pack FROM torrents WHERE state != ? AND (is_hidden = 0 OR is_hidden IS NULL)"
	args := []any{"不存在"}
	if onlyCompleted {
		query += " AND progress >= 100"
	}

	rows := make([]TorrentRecord, 0)
	if err := r.store.DB.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// FindTorrentByHash 按 hash 读取一种多站列表对应的当前种子记录。
// 参数/返回：hash 为下载器种子 hash；返回首条未隐藏 torrents 记录、是否命中以及查询错误。
// 失败场景：数据库查询失败时返回 error；hash 为空或记录不存在时返回 found=false。
// 副作用：只读取数据库，不修改下载器或文件。
func (r *TorrentDataRepository) FindTorrentByHash(hash string) (TorrentRecord, bool, error) {
	rows, err := r.ListTorrentsByHashes([]string{hash})
	if err != nil {
		return TorrentRecord{}, false, err
	}
	if len(rows) == 0 {
		return TorrentRecord{}, false, nil
	}
	return rows[0], true, nil
}

// ListTorrentsByHashes 按 hash 列表读取一种多站列表对应的当前种子记录。
// 参数/返回：hashes 为下载器种子 hash 列表；返回所有未隐藏 torrents 记录及查询错误。
// 失败场景：数据库查询失败时返回 error；hashes 为空时返回空列表。
// 副作用：只读取数据库，不修改下载器或文件。
func (r *TorrentDataRepository) ListTorrentsByHashes(hashes []string) ([]TorrentRecord, error) {
	cleaned := compactLowerStrings(hashes)
	if len(cleaned) == 0 {
		return []TorrentRecord{}, nil
	}
	rows := make([]TorrentRecord, 0, 1)
	query := "SELECT hash, name, save_path, size, progress, state, sites, official_site, details, downloader_id AS downloader, last_seen, iyuu_last_check AS iyuu_last, seeders FROM torrents WHERE LOWER(TRIM(hash)) IN ? AND (is_hidden = 0 OR is_hidden IS NULL) ORDER BY last_seen DESC"
	if err := r.store.DB.Raw(query, cleaned).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// TorrentContentKey 描述「一种多站」聚合行的内容标识。
// 参数/返回：Name 为下载器种子名，Size 为种子字节数，二者组合即列表页一行的聚合口径。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅承载数据。
type TorrentContentKey struct {
	Name string
	Size int64
}

// ListTorrentHashesByContent 按内容标识读取全部种子 hash，包含已隐藏记录。
// 参数/返回：keys 为「名称+大小」组合列表；返回去重后的 hash 列表与查询错误。
// 失败场景：keys 为空或全部非法时返回空列表；数据库查询失败时返回 error。
// 副作用：只读取数据库，不修改下载器或文件。
func (r *TorrentDataRepository) ListTorrentHashesByContent(keys []TorrentContentKey) ([]string, error) {
	conditions := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)*2)
	for _, key := range keys {
		name := strings.TrimSpace(key.Name)
		if name == "" || key.Size <= 0 {
			continue
		}
		conditions = append(conditions, "(name = ? AND size = ?)")
		args = append(args, name, key.Size)
	}
	if len(conditions) == 0 {
		return []string{}, nil
	}

	rows := make([]string, 0)
	query := "SELECT DISTINCT hash FROM torrents WHERE " + strings.Join(conditions, " OR ")
	if err := r.store.DB.Raw(query, args...).Pluck("hash", &rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// DeleteTorrentByHash 删除 hash 对应的一种多站当前记录和上传统计。
// 参数/返回：hash 为 torrents.hash；返回删除的 torrents 记录数与错误。
// 失败场景：数据库删除失败时返回 error。
// 副作用：从 torrents 和 torrent_upload_stats 表中物理删除指定 hash 的数据。
func (r *TorrentDataRepository) DeleteTorrentByHash(hash string) (int64, error) {
	return r.DeleteTorrentsByHashes([]string{hash})
}

// DeleteTorrentsByHashes 删除 hash 列表对应的一种多站当前记录和上传统计。
// 参数/返回：hashes 为 torrents.hash 列表；返回删除的 torrents 记录数与错误。
// 失败场景：数据库删除失败时返回 error。
// 副作用：从 torrents 和 torrent_upload_stats 表中物理删除指定 hash 列表的数据。
func (r *TorrentDataRepository) DeleteTorrentsByHashes(hashes []string) (int64, error) {
	cleaned := compactLowerStrings(hashes)
	if len(cleaned) == 0 {
		return 0, nil
	}
	var deleted int64
	err := r.store.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM torrent_upload_stats WHERE LOWER(TRIM(hash)) IN ?", cleaned).Error; err != nil {
			return err
		}
		result := tx.Exec("DELETE FROM torrents WHERE LOWER(TRIM(hash)) IN ?", cleaned)
		if result.Error != nil {
			return result.Error
		}
		deleted = result.RowsAffected
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// ClearSiteLinkByNameAndSize 清空「一种多站」某站点在这颗种子下的详情链接（torrents.details）。
// 参数/返回：name+size 与列表同一口径定位聚合行，site 为站点昵称；返回被清空的记录数与错误。
// 失败场景：数据库更新失败时返回 error；入参无有效值时返回 0 且不执行 SQL。
// 副作用：只把匹配行的 details 置空，做种记录、发种日志与下载器任务都保留。
func (r *TorrentDataRepository) ClearSiteLinkByNameAndSize(name string, size int64, site string) (int64, error) {
	trimmedName := strings.TrimSpace(name)
	trimmedSite := strings.TrimSpace(site)
	if trimmedName == "" || size <= 0 || trimmedSite == "" {
		return 0, nil
	}
	result := r.store.DB.Exec(
		"UPDATE torrents SET details = '' WHERE name = ? AND size = ? AND LOWER(TRIM(sites)) = ? AND details IS NOT NULL AND TRIM(details) != ''",
		trimmedName, size, strings.ToLower(trimmedSite),
	)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// UpdateSavePathByHashes 更新 hash 列表对应记录的 save_path。
// 参数/返回：hashes 为 torrents.hash（大小写与首尾空格不敏感、自动去重）；newPath 为新保存路径；返回受影响的记录数与错误。
// 失败场景：数据库更新失败时返回 error；入参无有效值或 newPath 为空时返回 0 且不执行 SQL。
// 副作用：将匹配 hash 的 torrents.save_path 更新为 newPath。
func (r *TorrentDataRepository) UpdateSavePathByHashes(hashes []string, newPath string) (int64, error) {
	cleaned := compactLowerStrings(hashes)
	if len(cleaned) == 0 || strings.TrimSpace(newPath) == "" {
		return 0, nil
	}
	result := r.store.DB.Exec("UPDATE torrents SET save_path = ? WHERE LOWER(TRIM(hash)) IN ?", strings.TrimSpace(newPath), cleaned)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

// ListSeedTorrentIDsByHashes 按种子 infohash 查询 seed_parameters 中的站点侧种子标识（torrent_id）。
// 参数/返回：hashes 为 torrents.hash（大小写与首尾空格不敏感、自动去重）；返回命中的 torrent_id 列表（已去重）与 error。
// 失败场景：DB 未初始化或查询失败时返回 error；入参无有效值时返回空列表，不执行 SQL。
// 副作用：无（只读）。
//
// 用途：publish_logs.torrent_id 记录的是站点侧种子标识（部分站点为数字 ID，并不等于 infohash），
// 「一种多站」删除种子时只有先经 seed_parameters.hash → torrent_id 映射，才能准确作废对应的发种日志。
func (r *TorrentDataRepository) ListSeedTorrentIDsByHashes(hashes []string) ([]string, error) {
	cleaned := compactLowerStrings(hashes)
	if len(cleaned) == 0 {
		return []string{}, nil
	}

	rows := make([]string, 0)
	if err := r.store.DB.Table("seed_parameters").
		Distinct().
		Where("LOWER(TRIM(hash)) IN ?", cleaned).
		Pluck("torrent_id", &rows).Error; err != nil {
		return nil, err
	}
	return compactStringsPreserveCase(rows), nil
}

// compactStringsPreserveCase 去空格去重但保留原始大小写，用于站点侧标识这类大小写敏感的值。
func compactStringsPreserveCase(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

func compactLowerStrings(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.ToLower(strings.TrimSpace(value))
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

// SizeByHashes 按 hash 批量读取种子体积（字节），用于发布进度 / 发种日志等列表展示种子大小。
// 参数/返回：hashes 为种子 infohash（大小写与首尾空格不敏感、自动去重）；返回 hash(小写)→字节数 与 error。
// 失败场景：数据库查询失败返回 error；hashes 为空时返回空映射且不执行 SQL。
// 副作用：只读 torrents；刻意不过滤 is_hidden，因为已从下载器删除的种子同样需要显示体积。
func (r *TorrentDataRepository) SizeByHashes(hashes []string) (map[string]int64, error) {
	result := map[string]int64{}
	if r == nil || r.store == nil || r.store.DB == nil {
		return result, errors.New("torrent data repo is nil")
	}
	cleaned := compactLowerStrings(hashes)
	if len(cleaned) == 0 {
		return result, nil
	}

	type sizeRow struct {
		Hash string `gorm:"column:hash"`
		Size int64  `gorm:"column:size"`
	}
	rows := make([]sizeRow, 0, len(cleaned))
	if err := r.store.DB.Raw("SELECT hash, size FROM torrents WHERE LOWER(TRIM(hash)) IN ?", cleaned).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		key := strings.ToLower(strings.TrimSpace(row.Hash))
		if key == "" {
			continue
		}
		// 同一 hash 可能同时存在正常记录与隐藏残留记录，取较大值兜底（体积一致时无差别）。
		if row.Size > result[key] {
			result[key] = row.Size
		}
	}
	return result, nil
}

// OfficialSitesByHashes 按 hash 批量读取官种站（official_site），供发种日志导出「是否是官种」列使用。
// 参数/返回：hashes 为种子 infohash（大小写与首尾空格不敏感、自动去重）；返回 hash(小写) → 官种站昵称 与 error。
// 失败场景：数据库查询失败返回 error；hashes 为空时返回空映射且不执行 SQL。
// 副作用：只读 torrents / seed_parameters；不过滤 is_hidden（历史种子同样需要判定）。
//
// 口径：先查 torrents.official_site，未命中的再回退 seed_parameters.official_site（历史记录只回填了后者时兜底）。
// 只保留非空官种站：空值表示制作组未登记为任何站点的官组，即非官种。
func (r *TorrentDataRepository) OfficialSitesByHashes(hashes []string) (map[string]string, error) {
	result := map[string]string{}
	if r == nil || r.store == nil || r.store.DB == nil {
		return result, errors.New("torrent data repo is nil")
	}
	cleaned := compactLowerStrings(hashes)
	if len(cleaned) == 0 {
		return result, nil
	}

	type officialRow struct {
		Hash         string `gorm:"column:hash"`
		OfficialSite string `gorm:"column:official_site"`
	}
	collect := func(table string) error {
		rows := make([]officialRow, 0, len(cleaned))
		sql := "SELECT LOWER(TRIM(hash)) AS hash, official_site FROM " + table + " WHERE LOWER(TRIM(hash)) IN ? AND official_site IS NOT NULL AND TRIM(official_site) != ''"
		if err := r.store.DB.Raw(sql, cleaned).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			key := strings.ToLower(strings.TrimSpace(row.Hash))
			if key == "" {
				continue
			}
			if strings.TrimSpace(result[key]) != "" {
				continue
			}
			result[key] = strings.TrimSpace(row.OfficialSite)
		}
		return nil
	}
	if err := collect("torrents"); err != nil {
		return nil, err
	}
	// seed_parameters 兜底：只补 torrents 里没命中的 hash。
	missing := make([]string, 0, len(cleaned))
	for _, hash := range cleaned {
		if strings.TrimSpace(result[hash]) == "" {
			missing = append(missing, hash)
		}
	}
	if len(missing) > 0 {
		if err := collect("seed_parameters"); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// UploadTotalsByHash 按 hash 汇总上传量（字节），用于「一种多站」等页面展示种子总上传量。
func (r *TorrentDataRepository) UploadTotalsByHash() (map[string]int64, error) {
	rows := make([]TorrentUploadTotal, 0)
	if err := r.store.DB.Raw("SELECT hash, SUM(uploaded) AS total_uploaded FROM torrent_upload_stats WHERE (is_hidden = 0 OR is_hidden IS NULL) GROUP BY hash").Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := map[string]int64{}
	for _, row := range rows {
		result[row.Hash] = row.TotalUploaded
	}
	return result, nil
}

func (r *TorrentDataRepository) DistinctSeedParameterNames() ([]string, error) {
	result := make([]string, 0)
	if err := r.store.DB.Table("seed_parameters").Distinct("name").Pluck("name", &result).Error; err != nil {
		return nil, err
	}
	return result, nil
}

func (r *TorrentDataRepository) CachedSitesByNameAndSize(name string, size int64) ([]string, []string, error) {
	seedHashes := make([]string, 0)
	if err := r.store.DB.Table("seed_parameters").Distinct("hash").Where("name = ?", name).Pluck("hash", &seedHashes).Error; err != nil {
		return nil, nil, err
	}
	if len(seedHashes) == 0 {
		return []string{}, []string{}, nil
	}

	matchedHashes := make([]string, 0)
	if err := r.store.DB.Table("torrents").Distinct("hash").Where("hash IN ? AND size = ? AND (is_hidden = 0 OR is_hidden IS NULL)", seedHashes, size).Pluck("hash", &matchedHashes).Error; err != nil {
		return nil, nil, err
	}
	if len(matchedHashes) == 0 {
		return []string{}, []string{}, nil
	}

	cachedSites := make([]string, 0)
	if err := r.store.DB.Table("seed_parameters").Distinct("nickname").Where("hash IN ?", matchedHashes).Pluck("nickname", &cachedSites).Error; err != nil {
		return nil, nil, err
	}
	sort.Strings(cachedSites)
	sort.Strings(matchedHashes)
	return cachedSites, matchedHashes, nil
}

// DeleteCachedSitesByHashesAndSite 删除指定 hash 集合下某个站点的种子参数缓存。
// 参数/返回：hashes 为「种子名 + 大小」命中的 hash 集合；site 为站点昵称或站名；返回被删除的记录数。
// 失败场景：hashes 为空或 site 为空时不执行删除、直接返回 0；数据库执行失败返回 error。
// 副作用：物理删除 seed_parameters 中该站点在这些 hash 下的记录，同一 hash 的其它站点缓存不受影响。
func (r *TorrentDataRepository) DeleteCachedSitesByHashesAndSite(hashes []string, site string) (int64, error) {
	trimmedSite := strings.TrimSpace(site)
	if len(hashes) == 0 || trimmedSite == "" {
		return 0, nil
	}
	result := r.store.DB.Table("seed_parameters").
		Where("hash IN ? AND (nickname = ? OR site_name = ?)", hashes, trimmedSite, trimmedSite).
		Delete(nil)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

type namePublishAt struct {
	Name      string  `gorm:"column:name"`
	PublishAt *string `gorm:"column:publish_at"`
}

type nameLastPublishAt struct {
	Name          string  `gorm:"column:name"`
	LastPublishAt *string `gorm:"column:last_publish_at"`
}

type nameSeedParameterSourceStatus struct {
	Name     string `gorm:"column:name"`
	Fetched  int    `gorm:"column:fetched"`
	Reviewed int    `gorm:"column:reviewed"`
}

func (r *TorrentDataRepository) PublishAtByNames() (map[string]string, error) {
	rows := make([]namePublishAt, 0)
	if err := r.store.DB.Raw("SELECT name, MIN(publish_at) AS publish_at FROM seed_parameters WHERE name IS NOT NULL AND name != '' AND publish_at IS NOT NULL GROUP BY name").Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := map[string]string{}
	for _, row := range rows {
		if row.PublishAt != nil && *row.PublishAt != "" {
			result[row.Name] = *row.PublishAt
		}
	}
	return result, nil
}

// LastPublishAtByNames 查询每个种子名称最近一次成功发布时间。
// 参数/返回：无输入参数；返回种子名称到最近发布时间的映射。
// 失败场景：数据库查询失败时返回 error。
// 副作用：仅读取 seed_parameters.last_publish_at，不修改数据。
func (r *TorrentDataRepository) LastPublishAtByNames() (map[string]string, error) {
	rows := make([]nameLastPublishAt, 0)
	// MySQL/PostgreSQL 中 last_publish_at 为日期类型，与空串比较会触发 1525 错误，仅 SQLite(TEXT) 需要判空串。
	nonEmpty := ""
	if r.store.DBType == "sqlite" {
		nonEmpty = "\n\t\t  AND last_publish_at != ''"
	}
	query := `
		SELECT name, MAX(last_publish_at) AS last_publish_at
		FROM seed_parameters
		WHERE name IS NOT NULL
		  AND name != ''
		  AND last_publish_at IS NOT NULL` + nonEmpty + `
		GROUP BY name
	`
	if err := r.store.DB.Raw(query).Scan(&rows).Error; err != nil {
		return nil, err
	}

	result := map[string]string{}
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" || row.LastPublishAt == nil {
			continue
		}
		if value := strings.TrimSpace(*row.LastPublishAt); value != "" {
			result[name] = value
		}
	}
	return result, nil
}

func (r *TorrentDataRepository) SeedParameterSourceStatusByNames() (map[string]SeedParameterSourceStatus, error) {
	rows := make([]nameSeedParameterSourceStatus, 0)
	query := `
		SELECT name,
		       MAX(CASE WHEN (
		         COALESCE(title, '') != '' OR COALESCE(subtitle, '') != '' OR
		         COALESCE(type, '') != '' OR COALESCE(medium, '') != '' OR
		         COALESCE(video_codec, '') != '' OR COALESCE(audio_codec, '') != '' OR
		         COALESCE(resolution, '') != '' OR COALESCE(team, '') != '' OR
		         COALESCE(source, '') != '' OR COALESCE(tags, '') NOT IN ('', '[]', 'null') OR
		         COALESCE(title_components, '') NOT IN ('', '[]', 'null') OR
		         COALESCE(poster, '') != '' OR COALESCE(screenshots, '') != '' OR
		         COALESCE(statement, '') != '' OR COALESCE(body, '') != '' OR
		         COALESCE(mediainfo, '') != '' OR COALESCE(imdb_link, '') != '' OR
		         COALESCE(douban_link, '') != '' OR COALESCE(tmdb_link, '') != ''
		       ) THEN 1 ELSE 0 END) AS fetched,
		       MAX(CASE WHEN is_reviewed THEN 1 ELSE 0 END) AS reviewed
		FROM seed_parameters
		WHERE name IS NOT NULL AND name != ''
		GROUP BY name
	`
	if err := r.store.DB.Raw(query).Scan(&rows).Error; err != nil {
		return nil, err
	}

	result := map[string]SeedParameterSourceStatus{}
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		result[name] = SeedParameterSourceStatus{
			HasRecord:            true,
			HasFetchedSourceData: row.Fetched > 0 || row.Reviewed > 0,
			IsReviewed:           row.Reviewed > 0,
		}
	}
	return result, nil
}

// SeedParameterWarning 是发布前提醒的一条告警（与前端 buildCrossSeedWarnings 及 seed_parameters.warnings_json 同构）。
type SeedParameterWarning struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Message string `json:"message"`
}

// SeedParameterBasics 描述某个种子名对应的类型/媒介/地区标准值与标签。
type SeedParameterBasics struct {
	HasRecord bool
	Type      string
	Medium    string
	Source    string
	// Tags 是该种子名下所有站点发布参数里出现过的标签并集（去重保序），用于「一种多站」按标签筛选。
	// 与类型/媒介/地区「择优取一行」不同：同一种子在不同站点可能带不同标签，取并集才不会漏筛。
	Tags []string
	// Warnings 是该种子名下所有站点发布参数告警的去重并集（扫描/编辑保存时已落库在 seed_parameters）。
	Warnings []SeedParameterWarning
}

type nameSeedParameterBasics struct {
	Name         string  `gorm:"column:name"`
	Type         *string `gorm:"column:type"`
	Medium       *string `gorm:"column:medium"`
	Source       *string `gorm:"column:source"`
	Tags         *string `gorm:"column:tags"`
	WarningCount *int    `gorm:"column:warning_count"`
	WarningsJSON *string `gorm:"column:warnings_json"`
	IsReviewed   int     `gorm:"column:is_reviewed"`
	UpdatedAt    *string `gorm:"column:updated_at"`
}

// SeedParameterBasicsByNames 汇总每个种子名的类型/媒介/地区标准值与标签，供「一种多站」列表展示与筛选。
// 参数/返回：返回 name -> SeedParameterBasics；类型/媒介/地区在同一名称存在多行时按 preferSeedParameterBasics 择优。
// 失败场景：读取 seed_parameters 失败时返回错误，调用方可降级为空 map。
// 副作用：只读查询，不修改数据。
func (r *TorrentDataRepository) SeedParameterBasicsByNames() (map[string]SeedParameterBasics, error) {
	rows := make([]nameSeedParameterBasics, 0)
	query := `
		SELECT name, type, medium, source, tags,
		       COALESCE(warning_count, 0) AS warning_count,
		       COALESCE(warnings_json, '') AS warnings_json,
		       CASE WHEN is_reviewed THEN 1 ELSE 0 END AS is_reviewed,
		       updated_at
		FROM seed_parameters
		WHERE name IS NOT NULL AND name != ''
	`
	if err := r.store.DB.Raw(query).Scan(&rows).Error; err != nil {
		return nil, err
	}

	result := map[string]SeedParameterBasics{}
	picked := map[string]nameSeedParameterBasics{}
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		merged := result[name]
		merged.HasRecord = true
		merged.Tags = appendUniqueTags(merged.Tags, parseSeedParameterTags(row.Tags)...)
		merged.Warnings = appendUniqueWarnings(merged.Warnings, parseSeedParameterWarnings(row.WarningsJSON)...)
		if previous, exists := picked[name]; exists && !preferSeedParameterBasics(row, previous) {
			result[name] = merged
			continue
		}
		picked[name] = row
		merged.Type = strings.TrimSpace(derefString(row.Type))
		merged.Medium = strings.TrimSpace(derefString(row.Medium))
		merged.Source = strings.TrimSpace(derefString(row.Source))
		result[name] = merged
	}
	return result, nil
}

// parseSeedParameterTags 解析 seed_parameters.tags（JSON 数组字符串，如 ["1080p","国语"]）。
// 参数/返回：raw 为数据库列值；空值或非法 JSON 返回 nil，元素逐个 Trim 后丢弃空串。
// 失败场景：JSON 解析失败时返回 nil（按无标签处理，不影响其它字段）。
// 副作用：无。
func parseSeedParameterTags(raw *string) []string {
	text := strings.TrimSpace(derefString(raw))
	if text == "" {
		return nil
	}
	var tags []string
	if err := json.Unmarshal([]byte(text), &tags); err != nil {
		return nil
	}
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// parseSeedParameterWarnings 解析 seed_parameters.warnings_json（JSON 数组字符串，如 [{"key":"...","label":"...","message":"..."}]）。
// 参数/返回：raw 为数据库列值；空值或非法 JSON 返回 nil，元素保留 key/label/message（去空白）。
// 失败场景：JSON 解析失败时返回 nil（按无告警处理，不影响列表其它字段）。
// 副作用：无。
func parseSeedParameterWarnings(raw *string) []SeedParameterWarning {
	text := strings.TrimSpace(derefString(raw))
	if text == "" {
		return nil
	}
	var warnings []SeedParameterWarning
	if err := json.Unmarshal([]byte(text), &warnings); err != nil {
		return nil
	}
	result := make([]SeedParameterWarning, 0, len(warnings))
	for _, warning := range warnings {
		warning.Key = strings.TrimSpace(warning.Key)
		warning.Label = strings.TrimSpace(warning.Label)
		warning.Message = strings.TrimSpace(warning.Message)
		if warning.Key == "" && warning.Message == "" {
			continue
		}
		result = append(result, warning)
	}
	return result
}

// appendUniqueWarnings 合并告警并按 key+message 去重，保留首次出现顺序。
func appendUniqueWarnings(existing []SeedParameterWarning, incoming ...SeedParameterWarning) []SeedParameterWarning {
	if len(incoming) == 0 {
		return existing
	}
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, warning := range existing {
		seen[warning.Key+"\x00"+warning.Message] = struct{}{}
	}
	for _, warning := range incoming {
		identity := warning.Key + "\x00" + warning.Message
		if _, ok := seen[identity]; ok {
			continue
		}
		seen[identity] = struct{}{}
		existing = append(existing, warning)
	}
	return existing
}

// appendUniqueTags 追加标签并去重，保留首次出现顺序。
func appendUniqueTags(existing []string, incoming ...string) []string {
	if len(incoming) == 0 {
		return existing
	}
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, tag := range existing {
		seen[tag] = struct{}{}
	}
	for _, tag := range incoming {
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		existing = append(existing, tag)
	}
	return existing
}

// preferSeedParameterBasics 判定候选行是否更适合代表该种子名的类型/媒介/地区。
// 优先级：已整理(is_reviewed) > 非空字段更多 > updated_at 更晚。
func preferSeedParameterBasics(candidate nameSeedParameterBasics, current nameSeedParameterBasics) bool {
	if candidate.IsReviewed != current.IsReviewed {
		return candidate.IsReviewed > current.IsReviewed
	}
	candidateFilled := countFilledBasics(candidate)
	currentFilled := countFilledBasics(current)
	if candidateFilled != currentFilled {
		return candidateFilled > currentFilled
	}
	return strings.TrimSpace(derefString(candidate.UpdatedAt)) > strings.TrimSpace(derefString(current.UpdatedAt))
}

func countFilledBasics(row nameSeedParameterBasics) int {
	filled := 0
	for _, value := range []*string{row.Type, row.Medium, row.Source} {
		if strings.TrimSpace(derefString(value)) != "" {
			filled++
		}
	}
	return filled
}

func (r *TorrentDataRepository) UpdatePublishAtByName(name string, publishAt any) (int64, error) {
	result := r.store.DB.Exec("UPDATE seed_parameters SET publish_at = ? WHERE name = ?", publishAt, name)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
