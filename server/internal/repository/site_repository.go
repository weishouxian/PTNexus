package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/platform/logx"
	"gorm.io/gorm"
)

// siteLogModule 是站点相关仓储日志的模块名（与页面/功能名对齐，便于按模块筛日志）。
const siteLogModule = "站点管理"

type SiteRepository struct {
	store *Store
}

func NewSiteRepository(store *Store) *SiteRepository {
	return &SiteRepository{store: store}
}

// siteManagedOrderBy 返回与「站点管理」页一致的站点排序子句。
// 规则：sort_order 升序；sort_order=0 / NULL 视为未排序，排在所有已排序站点之后；同序号按昵称。
// 参数：prefix 为表别名（如 "s"），无别名时传空串。
// 返回：可直接拼进 ORDER BY 的片段。
// 注意：凡是给前端渲染站点列表 / 站点选项的查询都必须走这里，否则用户看到的顺序会和站点管理页对不上。
func siteManagedOrderBy(prefix string) string {
	p := ""
	if prefix != "" {
		p = prefix + "."
	}
	return fmt.Sprintf(
		"CASE WHEN %[1]ssort_order = 0 OR %[1]ssort_order IS NULL THEN 1 ELSE 0 END, %[1]ssort_order, %[1]snickname",
		p,
	)
}

func (r *SiteRepository) ListSourceAndTargetSites() ([]string, []string, error) {
	sqlDB, err := r.store.DB.DB()
	if err != nil {
		return nil, nil, err
	}

	// 源站凭据可以是 cookie 也可以是 passkey：
	// PrepareSourceSite 接受两者之一，且仅配 passkey 的站点同样能走 download.php 直链下载
	// （馒头这类用 API 令牌的站点就只填 passkey）。因此这里不能只按 cookie 过滤，
	// 否则站点会出现在目标站列表里、却不在源站列表里。
	sourceRows, err := sqlDB.Query(`
		SELECT nickname FROM sites
		WHERE (migration = 1 OR migration = 3)
		AND (
			(cookie IS NOT NULL AND cookie != '')
			OR (passkey IS NOT NULL AND passkey != '')
		)
		ORDER BY ` + siteManagedOrderBy(""))
	if err != nil {
		return nil, nil, err
	}
	defer sourceRows.Close()

	sourceSites := make([]string, 0)
	for sourceRows.Next() {
		var nickname string
		if err := sourceRows.Scan(&nickname); err != nil {
			return nil, nil, err
		}
		sourceSites = append(sourceSites, nickname)
	}

	targetRows, err := sqlDB.Query(`
		SELECT nickname FROM sites
		WHERE (migration = 2 OR migration = 3)
		ORDER BY ` + siteManagedOrderBy(""))
	if err != nil {
		return nil, nil, err
	}
	defer targetRows.Close()

	targetSites := make([]string, 0)
	for targetRows.Next() {
		var nickname string
		if err := targetRows.Scan(&nickname); err != nil {
			return nil, nil, err
		}
		targetSites = append(targetSites, nickname)
	}

	return sourceSites, targetSites, nil
}

func (r *SiteRepository) ListSites(filterByTorrents string) ([]map[string]any, error) {
	groupColumn := r.store.GroupColumn()
	selectFields := fmt.Sprintf(`
		s.id, s.nickname, s.site, s.base_url, s.special_tracker_domain, s.%s, s.speed_limit,
		s.ratio_threshold, s.seed_speed_limit, s.can_publish, s.allow_episode_publish, s.forbidden_transfer_sites,
		s.dupe_check_enabled, s.dupe_size_tolerance_bytes, s.dupe_rules, s.audio_track_policy, s.tags, s.sort_order,
		s.check_cookie_enabled, s.publish_mode,
		CASE WHEN s.cookie IS NOT NULL AND s.cookie != '' THEN 1 ELSE 0 END as has_cookie,
		CASE WHEN s.passkey IS NOT NULL AND s.passkey != '' THEN 1 ELSE 0 END as has_passkey,
		s.cookie, s.passkey
	`, groupColumn)

	query := ""
	if filterByTorrents == "active" {
		if r.store.DBType == "mysql" {
			query = fmt.Sprintf(`
					SELECT DISTINCT %s
					FROM sites s
					WHERE EXISTS (
						SELECT 1 FROM torrents t
						WHERE LOWER(s.nickname) COLLATE utf8mb4_unicode_ci = LOWER(t.sites) COLLATE utf8mb4_unicode_ci
						  AND (t.is_hidden = 0 OR t.is_hidden IS NULL)
					)
					OR (s.cookie IS NOT NULL AND s.cookie != '')
					ORDER BY s.sort_order, s.nickname COLLATE utf8mb4_unicode_ci
			`, selectFields)
		} else {
			query = fmt.Sprintf(`
					SELECT DISTINCT %s
					FROM sites s
					WHERE EXISTS (
						SELECT 1 FROM torrents t WHERE LOWER(s.nickname) = LOWER(t.sites) AND (t.is_hidden = 0 OR t.is_hidden IS NULL)
					)
					OR (s.cookie IS NOT NULL AND s.cookie != '')
					ORDER BY s.sort_order, s.nickname
			`, selectFields)
		}
	} else {
		// 与「站点管理」页一致：sort_order=0/空视为未排序，排在已排序站点之后。
		if r.store.DBType == "mysql" {
			query = fmt.Sprintf("SELECT %s FROM sites s ORDER BY CASE WHEN s.sort_order = 0 OR s.sort_order IS NULL THEN 1 ELSE 0 END, s.sort_order, s.nickname COLLATE utf8mb4_unicode_ci", selectFields)
		} else {
			query = fmt.Sprintf("SELECT %s FROM sites s ORDER BY %s", selectFields, siteManagedOrderBy("s"))
		}
	}

	sqlDB, err := r.store.DB.DB()
	if err != nil {
		return nil, err
	}
	rows, err := sqlDB.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sites, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	for _, s := range sites {
		s["can_publish"] = toIntWithDefault(s["can_publish"], 1) != 0
		// 分集发布开关：默认关闭（未配置 / 老库缺列都按不允许处理）。
		s["allow_episode_publish"] = toIntWithDefault(s["allow_episode_publish"], 0) != 0
		s["check_cookie_enabled"] = toIntWithDefault(s["check_cookie_enabled"], 1) != 0
		// 发种方式：0=正式发种 / 1=候选申请；非法值一律按正式发种处理。
		s["publish_mode"] = normalizeSitePublishMode(s["publish_mode"])
		s["forbidden_transfer_sites"] = siteStringListFromAny(s["forbidden_transfer_sites"])
		s["dupe_check_enabled"] = toIntWithDefault(s["dupe_check_enabled"], 0) != 0
		s["dupe_size_tolerance_bytes"] = toInt64WithDefault(s["dupe_size_tolerance_bytes"], DefaultDupeSizeToleranceBytes)
		// 前端直接把规则表当对象用，这里统一解析成「媒介 → 判定维度」结构。
		s["dupe_rules"] = siteDupeRulesFromAny(s["dupe_rules"])
		// 多音轨策略默认「码率最高」（2）；旧数据无该列时回填默认值。
		s["audio_track_policy"] = toIntWithDefault(s["audio_track_policy"], 0)
		// 站点自定义标签：统一解析成字符串数组，前端直接当数组用。
		s["tags"] = siteStringListFromAny(s["tags"])
	}
	return sites, nil
}

func (r *SiteRepository) UpdateSiteDetails(data map[string]any) (bool, error) {
	siteID, err := toInt64(data["id"])
	if err != nil || siteID <= 0 {
		return false, errors.New("invalid site id")
	}

	cookie := strings.TrimSpace(toString(data["cookie"], ""))
	ratioThreshold := toFloat64WithDefault(data["ratio_threshold"], 3.0)
	if ratioThreshold <= 0 {
		ratioThreshold = 3.0
	}
	seedSpeedLimit := toIntWithDefault(data["seed_speed_limit"], 5)
	canPublish := toIntWithDefault(data["can_publish"], 1)
	// 分集发布开关默认不允许（0）：站点没传该字段时不得放行分集发布。
	allowEpisodePublish := 0
	if toIntWithDefault(data["allow_episode_publish"], 0) != 0 {
		allowEpisodePublish = 1
	}
	forbiddenTransferSites := encodeSiteStringList(data["forbidden_transfer_sites"])
	dupeCheckEnabled := 0
	if toIntWithDefault(data["dupe_check_enabled"], 0) != 0 {
		dupeCheckEnabled = 1
	}
	dupeSizeTolerance := toInt64WithDefault(data["dupe_size_tolerance_bytes"], DefaultDupeSizeToleranceBytes)
	if dupeSizeTolerance < 0 {
		dupeSizeTolerance = DefaultDupeSizeToleranceBytes
	}
	// 规则表按 JSON 文本入库；未配置时写空串（读回解析为空表，等价于「该站点没有媒介规则」）。
	dupeRules := encodeSiteDupeRules(data["dupe_rules"])
	// 多音轨策略：0=未设置（取第一条）/ 1=第一条 / 2=码率最高 / 3=规格最高；非法值回退未设置。
	audioTrackPolicy := toIntWithDefault(data["audio_track_policy"], 0)
	if audioTrackPolicy < 0 || audioTrackPolicy > 3 {
		audioTrackPolicy = 0
	}
	sortOrder := toIntWithDefault(data["sort_order"], 0)
	// 站点健康检测开关：默认开启（1）；传 0/空 均视为关闭。
	checkCookieEnabled := 1
	if toIntWithDefault(data["check_cookie_enabled"], 1) == 0 {
		checkCookieEnabled = 0
	}
	// 发种方式：0=正式发种（默认）/ 1=候选申请；只认 1，其余一律落回 0。
	publishMode := normalizeSitePublishMode(data["publish_mode"])
	// 站点自定义标签：统一编码成 JSON 数组入库；未配置时写 "[]"。
	siteTags := encodeSiteStringList(data["tags"])

	groupColumn := r.store.GroupColumn()
	sql := fmt.Sprintf(`
		UPDATE sites
		SET nickname = ?,
			base_url = ?,
			special_tracker_domain = ?,
			%s = ?,
			description = ?,
			cookie = ?,
			passkey = ?,
			speed_limit = ?,
			ratio_threshold = ?,
			seed_speed_limit = ?,
			can_publish = ?,
			allow_episode_publish = ?,
			forbidden_transfer_sites = ?,
			dupe_check_enabled = ?,
			dupe_size_tolerance_bytes = ?,
			dupe_rules = ?,
			audio_track_policy = ?,
			tags = ?,
			sort_order = ?,
			check_cookie_enabled = ?,
			publish_mode = ?
		WHERE id = ?
	`, groupColumn)

	result := r.store.DB.Exec(
		sql,
		toString(data["nickname"], ""),
		toString(data["base_url"], ""),
		toString(data["special_tracker_domain"], ""),
		toString(data["group"], ""),
		toString(data["description"], ""),
		cookie,
		toString(data["passkey"], ""),
		toIntWithDefault(data["speed_limit"], 0),
		ratioThreshold,
		seedSpeedLimit,
		canPublish,
		allowEpisodePublish,
		forbiddenTransferSites,
		dupeCheckEnabled,
		dupeSizeTolerance,
		dupeRules,
		audioTrackPolicy,
		siteTags,
		sortOrder,
		checkCookieEnabled,
		publishMode,
		siteID,
	)
	if result.Error != nil {
		return false, result.Error
	}
	// 不能用 RowsAffected 判断站点是否存在：MySQL 在「提交值与库内完全相同」时返回 0 行
	// （默认只统计真正改变的行，CLIENT_FOUND_ROWS 未开），
	// 于是「打开弹窗不改任何配置直接保存」会被误判成站点不存在并报 404。
	// 但也不能一律当成功——那样真的传错 id 也会被吞掉。
	// 因此显式回查一次主键，让「站点不存在」仍然能被上层如实报出。
	return r.siteExists(siteID)
}

// sitePatchField 描述「站点数据页就地编辑」允许更新的单个列及其取值转换。
type sitePatchField struct {
	Column string
	Value  func(any) any
}

// sitePatchFields 是站点数据页编辑弹窗的列白名单（顺序即 SET 子句顺序）。
//
// ⚠️ 必须走白名单：sites 表上的 dupe_rules / tags / forbidden_transfer_sites / dupe_size_tolerance_bytes
// 等只有「站点管理」页才该编辑，如果按全量 UPDATE 提交（UpdateSiteDetails 的行为），
// 弹窗里没展示的配置会被一并写成默认值 —— 那等于「改个 Cookie 把查重规则和标签全清了」。
var sitePatchFields = []sitePatchField{
	{Column: "nickname", Value: func(value any) any { return strings.TrimSpace(toString(value, "")) }},
	{Column: "base_url", Value: func(value any) any { return strings.TrimSpace(toString(value, "")) }},
	{Column: "special_tracker_domain", Value: func(value any) any { return strings.TrimSpace(toString(value, "")) }},
	{Column: "cookie", Value: func(value any) any { return strings.TrimSpace(toString(value, "")) }},
	{Column: "passkey", Value: func(value any) any { return strings.TrimSpace(toString(value, "")) }},
	{Column: "can_publish", Value: func(value any) any { return boolInt(value, 1) }},
	{Column: "check_cookie_enabled", Value: func(value any) any { return boolInt(value, 1) }},
	{Column: "publish_mode", Value: func(value any) any { return normalizeSitePublishMode(value) }},
	{Column: "sort_order", Value: func(value any) any { return toIntWithDefault(value, 0) }},
	{Column: "speed_limit", Value: func(value any) any { return toIntWithDefault(value, 0) }},
	{Column: "seed_speed_limit", Value: func(value any) any { return toIntWithDefault(value, 5) }},
	{Column: "ratio_threshold", Value: func(value any) any {
		parsed := toFloat64WithDefault(value, 3.0)
		if parsed <= 0 {
			return 3.0
		}
		return parsed
	}},
}

// ErrNoPatchField 表示局部更新请求里没有携带任何可更新字段（属于请求错误，不是服务端故障）。
var ErrNoPatchField = errors.New("no updatable field")

// boolInt 把开关值归一成 0/1；缺省（null / 无法解析）按 fallback。
func boolInt(value any, fallback int) int {
	if toIntWithDefault(value, fallback) == 0 {
		return 0
	}
	return 1
}

// GetSiteDetail 按站点标识（site 代码，兼容昵称）返回该站点的完整配置行。
// 参数/返回：code 为 sites.site 或 sites.nickname；返回该行全部列（含 Cookie / Passkey），找不到返回 nil。
// 失败场景：标识为空、SQL 执行失败。
// 副作用：无。
func (r *SiteRepository) GetSiteDetail(code string) (map[string]any, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return nil, errors.New("empty site code")
	}
	sqlDB, err := r.store.DB.DB()
	if err != nil {
		return nil, err
	}
	// site 代码是主键式标识；昵称只作兼容（历史接口有按昵称定位的调用）。
	rows, err := sqlDB.Query(
		"SELECT * FROM sites WHERE site = ? OR nickname = ? ORDER BY CASE WHEN site = ? THEN 0 ELSE 1 END LIMIT 1",
		trimmed, trimmed, trimmed,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	return items[0], nil
}

// PatchSiteDetails 只更新 payload 里出现的白名单字段（站点数据页「编辑站点」弹窗用）。
// 参数/返回：code 为站点标识；data 为请求体；返回是否命中站点。
// 失败场景：标识为空、没有任何可更新字段、SQL 执行失败。
// 副作用：更新 sites 表对应行；未提交的列保持原值。
func (r *SiteRepository) PatchSiteDetails(code string, data map[string]any) (bool, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return false, errors.New("empty site code")
	}
	sets := make([]string, 0, len(sitePatchFields))
	args := make([]any, 0, len(sitePatchFields)+1)
	for _, field := range sitePatchFields {
		raw, exists := data[field.Column]
		if !exists {
			continue
		}
		sets = append(sets, field.Column+" = ?")
		args = append(args, field.Value(raw))
	}
	if len(sets) == 0 {
		return false, ErrNoPatchField
	}
	args = append(args, trimmed)
	sql := fmt.Sprintf("UPDATE sites SET %s WHERE site = ?", strings.Join(sets, ", "))
	if err := r.store.DB.Exec(sql, args...).Error; err != nil {
		return false, err
	}
	return r.siteExistsByCode(trimmed)
}

// siteExistsByCode 判断站点标识是否存在。
// 说明：RowsAffected 在「提交值与库内完全相同」时为 0（MySQL 默认不开 CLIENT_FOUND_ROWS），
// 不能拿它判断存在性，否则「打开弹窗不改直接保存」会被误报成站点不存在。
func (r *SiteRepository) siteExistsByCode(code string) (bool, error) {
	var count int64
	if err := r.store.DB.Table("sites").Where("site = ?", code).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// siteExists 判断站点主键是否存在。
// 参数/返回：siteID 为 sites.id；返回是否存在与错误。
// 副作用：无。
func (r *SiteRepository) siteExists(siteID int64) (bool, error) {
	var count int64
	if err := r.store.DB.Table("sites").Where("id = ?", siteID).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// DeleteSite 按主键删除站点，并联动清理以「站点代码」为唯一键的关联数据。
//
// 参数/返回：siteID 为 sites.id；返回是否真的删掉了一行。
// 失败场景：读取站点代码失败或删除失败时返回 error。
// 副作用：删除 sites 一行；同时删除 site_signin_caps 中同代码的签到能力行。
//
// 为什么要联动：site_signin_caps 以站点代码（不是 id）为唯一键，站点删掉后那一行就成了孤儿 ——
// 接口虽然会按站点表过滤，但库里会一直留着「已删除的站还能签到」的记录，重新加同名站点时
// 还会带着旧的签到结论和累计统计，容易误导。清理失败只记日志、不影响删除结果，
// 因为站点本身已经删掉了，报错返回会让前端以为删除没成功。
func (r *SiteRepository) DeleteSite(siteID int64) (bool, error) {
	var code string
	if err := r.store.DB.Table("sites").Where("id = ?", siteID).Limit(1).Pluck("site", &code).Error; err != nil {
		return false, err
	}
	result := r.store.DB.Exec("DELETE FROM sites WHERE id = ?", siteID)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	if trimmed := strings.TrimSpace(code); trimmed != "" {
		if err := r.store.DB.Exec("DELETE FROM site_signin_caps WHERE site_code = ?", trimmed).Error; err != nil {
			logx.Warnf(siteLogModule, "清理站点签到能力记录失败 site=%s err=%v", trimmed, err)
		}
	}
	return true, nil
}

func (r *SiteRepository) UpdateSiteCookie(nickname, cookie string) (bool, error) {
	result := r.store.DB.Exec("UPDATE sites SET cookie = ? WHERE nickname = ?", strings.TrimSpace(cookie), nickname)
	if result.Error != nil {
		return false, result.Error
	}
	// 同 UpdateSiteDetails：Cookie 与库内相同时 RowsAffected 为 0，不能据此判定站点不存在
	//（否则重复同步同一份 Cookie 会被误报为「未找到站点」）；但仍需回查以保留存在性校验。
	var count int64
	if err := r.store.DB.Table("sites").Where("nickname = ?", nickname).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// UpdateSiteCookieBySite 根据站点标识更新 Cookie。
// 参数/返回：siteCode 为 sites.site 字段，cookie 为标准 "k=v; k2=v2" 字符串；返回是否命中并更新。
// 失败场景：数据库执行失败时返回错误。
// 副作用：写入 sites 表的 cookie 字段。
func (r *SiteRepository) UpdateSiteCookieBySite(siteCode, cookie string) (bool, error) {
	trimmedSite := strings.TrimSpace(siteCode)
	result := r.store.DB.Exec("UPDATE sites SET cookie = ? WHERE site = ?", strings.TrimSpace(cookie), trimmedSite)
	if result.Error != nil {
		return false, result.Error
	}
	// 同 UpdateSiteDetails：值未变化时 RowsAffected 为 0，改用回查判断存在性。
	var count int64
	if err := r.store.DB.Table("sites").Where("site = ?", trimmedSite).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetSiteForCookieCheck 按站点 id 读取 Cookie 校验所需的 base_url、cookie、passkey 与站点代码。
// 参数/返回：siteID 为 sites.id；返回 map（含 base_url/cookie/passkey/site）；未命中返回 nil。
// 失败场景：数据库执行失败时返回错误。
// 副作用：只读。
func (r *SiteRepository) GetSiteForCookieCheck(siteID any) (map[string]any, error) {
	var baseURL, cookie, passkey, site sql.NullString
	err := r.store.DB.Raw(
		"SELECT base_url, cookie, passkey, site FROM sites WHERE id = ? LIMIT 1",
		siteID,
	).Row().Scan(&baseURL, &cookie, &passkey, &site)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return map[string]any{
		"base_url": baseURL.String,
		"cookie":   cookie.String,
		"passkey":  passkey.String,
		"site":     site.String,
	}, nil
}

// UpdateSiteDupeSettings 只更新站点的 dupe 查重配置（开关 / 体积容差 / 按媒介规则）。
// 参数/返回：data 需含 id，其余键为 dupe_check_enabled、dupe_size_tolerance_bytes、dupe_rules。
// 返回是否命中该站点；参数非法或执行失败时返回错误。
//
// 说明：单独开一个只更新这三列的方法，是因为 UpdateSiteDetails 是全字段覆盖 ——
// 站点设置里的 dupe 弹窗只知道自己那几项，若走全量更新会把昵称 / cookie 等一并清空。
// 副作用：更新 sites 表的 dupe 相关列。
func (r *SiteRepository) UpdateSiteDupeSettings(data map[string]any) (bool, error) {
	siteID, err := toInt64(data["id"])
	if err != nil || siteID <= 0 {
		return false, errors.New("invalid site id")
	}

	dupeCheckEnabled := 0
	if toIntWithDefault(data["dupe_check_enabled"], 0) != 0 {
		dupeCheckEnabled = 1
	}
	// 与 UpdateSiteDetails 同口径：0 是合法值（体积须完全一致），只有负数回退默认。
	dupeSizeTolerance := toInt64WithDefault(data["dupe_size_tolerance_bytes"], DefaultDupeSizeToleranceBytes)
	if dupeSizeTolerance < 0 {
		dupeSizeTolerance = DefaultDupeSizeToleranceBytes
	}
	dupeRules := encodeSiteDupeRules(data["dupe_rules"])

	result := r.store.DB.Exec(
		"UPDATE sites SET dupe_check_enabled = ?, dupe_size_tolerance_bytes = ?, dupe_rules = ? WHERE id = ?",
		dupeCheckEnabled,
		dupeSizeTolerance,
		dupeRules,
		siteID,
	)
	if result.Error != nil {
		return false, result.Error
	}
	// 同 UpdateSiteDetails：MySQL 在「提交值与库内完全相同」时 RowsAffected 为 0，
	// 因此显式回查主键来判断站点是否存在，避免「没改任何值直接保存」被误报成站点不存在。
	var count int64
	if err := r.store.DB.Table("sites").Where("id = ?", siteID).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *SiteRepository) SitesStatus() ([]map[string]any, error) {
	sqlDB, err := r.store.DB.DB()
	if err != nil {
		return nil, err
	}
	// 排序与「站点管理」页保持一致：sort_order=0 视为未排序，排在所有已排序站点之后。
	// 站点选择按钮的渲染顺序取自这里，必须和批量发布的目标站顺序（SortSiteNicknamesByPublishOrder）同源，
	// 否则用户看到的按钮顺序与真实发布顺序对不上。
	rows, err := sqlDB.Query("SELECT nickname, site, base_url, cookie, passkey, migration, can_publish, publish_mode, forbidden_transfer_sites, dupe_check_enabled, dupe_size_tolerance_bytes, tags, sort_order FROM sites ORDER BY " + siteManagedOrderBy(""))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	raw, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}

	result := make([]map[string]any, 0, len(raw))
	// 官种回传白名单来自 sites_data.json（不在 sites 表里），批量场景一次读取后按站点匹配。
	backflowAllowlist := config.OfficialBackflowSiteSet()
	for _, row := range raw {
		migration := toIntWithDefault(row["migration"], 0)
		_, allowBackflowBySite := backflowAllowlist[strings.ToLower(strings.TrimSpace(toString(row["site"], "")))]
		_, allowBackflowByNick := backflowAllowlist[strings.ToLower(strings.TrimSpace(toString(row["nickname"], "")))]
		result = append(result, map[string]any{
			"name":                     toString(row["nickname"], ""),
			"site":                     toString(row["site"], ""),
			"base_url":                 toString(row["base_url"], ""),
			"has_cookie":               toString(row["cookie"], "") != "",
			"has_passkey":              toString(row["passkey"], "") != "",
			"is_source":                migration == 1 || migration == 3,
			"is_target":                migration == 2 || migration == 3,
			"can_publish":              toIntWithDefault(row["can_publish"], 1) != 0,
			"publish_mode":             normalizeSitePublishMode(row["publish_mode"]),
			"forbidden_transfer_sites": siteStringListFromAny(row["forbidden_transfer_sites"]),
			// 允许官组资源回传到本站（sites_data.json:allow_official_backflow），默认 false。
			"allow_official_backflow": allowBackflowBySite || allowBackflowByNick,
			"dupe_check_enabled":       toIntWithDefault(row["dupe_check_enabled"], 0) != 0,
			"tags":                     siteStringListFromAny(row["tags"]),
			"dupe_size_tolerance_bytes": toInt64WithDefault(
				row["dupe_size_tolerance_bytes"],
				DefaultDupeSizeToleranceBytes,
			),
		})
	}
	return result, nil
}

// sitePublishOrderEntry 记录单个站点在「站点管理」里的排序信息。
type sitePublishOrderEntry struct {
	nickname string
	order    int
}

// SortSiteNicknamesByPublishOrder 按「站点管理」的排序顺序重排站点昵称列表。
// 参数/返回：db 为数据库句柄；names 为待排序的站点昵称（如批量发布的目标站）；返回重排后的新切片，不修改入参。
// 排序规则（与站点管理页一致）：sort_order 升序；sort_order=0 视为未排序，排在所有已排序站点之后；
// 同序号按昵称；库里查不到的昵称保持原有相对顺序，排在最后。
// 失败场景：db 为空或查询失败时原样返回入参 —— 顺序只影响体验，不应该阻断发布。
// 副作用：只读查询 sites 表。
func SortSiteNicknamesByPublishOrder(db *gorm.DB, names []string) []string {
	if db == nil || len(names) <= 1 {
		return names
	}

	type siteOrderRow struct {
		Nickname  string
		Site      string
		SortOrder sql.NullInt64
	}
	rows := make([]siteOrderRow, 0, len(names)*2)
	if err := db.Table("sites").Select("nickname, site, sort_order").Scan(&rows).Error; err != nil {
		return names
	}

	// 昵称与站点代码都建索引：入参既可能来自 UI 的昵称（馒头），也可能来自 API 的站点代码（m-team）。
	lookup := make(map[string]sitePublishOrderEntry, len(rows)*2)
	for _, row := range rows {
		entry := sitePublishOrderEntry{nickname: strings.TrimSpace(row.Nickname)}
		if row.SortOrder.Valid {
			entry.order = int(row.SortOrder.Int64)
		}
		if key := strings.ToLower(strings.TrimSpace(row.Nickname)); key != "" {
			lookup[key] = entry
		}
		key := strings.ToLower(strings.TrimSpace(row.Site))
		if key == "" {
			continue
		}
		if _, exists := lookup[key]; !exists {
			lookup[key] = entry
		}
	}

	// 分组：0=已排序站点，1=未排序（sort_order=0），2=库里查不到。
	keyOf := func(name string) (group int, order int, label string) {
		trimmed := strings.TrimSpace(name)
		entry, ok := lookup[strings.ToLower(trimmed)]
		if !ok {
			return 2, 0, trimmed
		}
		if entry.order <= 0 {
			return 1, 0, entry.nickname
		}
		return 0, entry.order, entry.nickname
	}

	result := append([]string(nil), names...)
	sort.SliceStable(result, func(i, j int) bool {
		groupI, orderI, labelI := keyOf(result[i])
		groupJ, orderJ, labelJ := keyOf(result[j])
		if groupI != groupJ {
			return groupI < groupJ
		}
		if groupI == 2 {
			// 库里查不到的站点：保持调用方给的相对顺序，避免无意义的字母重排。
			return false
		}
		if orderI != orderJ {
			return orderI < orderJ
		}
		return strings.ToLower(labelI) < strings.ToLower(labelJ)
	})
	return result
}

func (r *SiteRepository) SetTorrentSiteNotExist(torrentName, siteName string) (bool, error) {
	result := r.store.DB.Exec("UPDATE torrents SET state = ? WHERE name = ? AND sites = ?", "不存在", torrentName, siteName)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func (r *SiteRepository) UpdateTorrentComment(torrentName, siteName, comment string) (bool, error) {
	result := r.store.DB.Exec("UPDATE torrents SET details = ? WHERE name = ? AND sites = ?", comment, torrentName, siteName)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// 站点标签批量操作模式。
const (
	SiteTagModeAdd     = "add"     // 在原有标签上追加
	SiteTagModeRemove  = "remove"  // 从原有标签里剔除
	SiteTagModeReplace = "replace" // 整组覆盖（传空 = 清空标签）
)

// SiteTagBatchError 表示批量打标签的入参不合法（模式非法 / 缺标签）。
// 上层据此区分「参数问题」与「数据库故障」，前者回 400、后者回 500。
type SiteTagBatchError struct {
	Message string
}

func (e *SiteTagBatchError) Error() string {
	return e.Message
}

// BatchUpdateSiteTags 批量修改勾选站点的标签。
// 参数/返回：ids 为 sites.id 列表；rawTags 为本次操作的标签（数组或逗号串，统一走 siteStringListFromAny 归一）；
// mode 取 add（追加）/ remove（移除）/ replace（整组覆盖，传空数组即清空标签）。
// 返回 matched（命中的站点数）与 changed（标签确有变化的站点数）与错误。
// 失败场景：模式非法或缺标签返回 *SiteTagBatchError；查询/事务失败返回原始错误。
// 副作用：事务内逐条写入 sites.tags。
// 说明：changed 在 Go 侧按「标签集合（忽略大小写与顺序）」比对得出，且集合不变就不下发 UPDATE，
// 因此不依赖各数据库 RowsAffected 的差异（MySQL 值未变回 0、SQLite 照样计 1），统计口径一致。
func (r *SiteRepository) BatchUpdateSiteTags(ids []int64, rawTags any, mode string) (int, int, error) {
	normalizedMode := strings.ToLower(strings.TrimSpace(mode))
	if normalizedMode != SiteTagModeAdd && normalizedMode != SiteTagModeRemove && normalizedMode != SiteTagModeReplace {
		return 0, 0, &SiteTagBatchError{Message: fmt.Sprintf("不支持的标签操作模式：%s", mode)}
	}
	operand := siteStringListFromAny(rawTags)
	if len(operand) == 0 && normalizedMode != SiteTagModeReplace {
		return 0, 0, &SiteTagBatchError{Message: "请选择要操作的标签。"}
	}

	validIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			validIDs = append(validIDs, id)
		}
	}
	if len(validIDs) == 0 {
		return 0, 0, &SiteTagBatchError{Message: "未找到有效的站点ID。"}
	}

	// 一次性读出这批站点的现有标签，再按模式在内存里算出每组新值。
	// tags 列可能为 NULL，用 sql.NullString 承接；注意必须取 .String 再交给解析器——
	// 直接把指针传进 siteStringListFromAny 会落到它的 default 分支，被 toString 按 %v 打成
	// "0xc000..." 之类的地址串，标签会被静默写坏。
	type siteTagRow struct {
		ID   int64
		Tags sql.NullString
	}
	rows := make([]siteTagRow, 0, len(validIDs))
	if err := r.store.DB.Table("sites").Select("id, tags").Where("id IN ?", validIDs).Find(&rows).Error; err != nil {
		return 0, 0, err
	}
	if len(rows) == 0 {
		return 0, 0, nil
	}

	encodedByID := make(map[int64]string, len(rows))
	for _, row := range rows {
		current := siteStringListFromAny(row.Tags.String)
		var next []string
		switch normalizedMode {
		case SiteTagModeAdd:
			next = dedupeSiteStringList(append(append([]string{}, current...), operand...))
		case SiteTagModeRemove:
			next = removeSiteTags(current, operand)
		default:
			next = operand
		}
		if sameSiteTagSet(current, next) {
			continue
		}
		encodedByID[row.ID] = encodeSiteStringList(next)
	}

	err := r.store.DB.Transaction(func(tx *gorm.DB) error {
		for id, encoded := range encodedByID {
			if result := tx.Exec("UPDATE sites SET tags = ? WHERE id = ?", encoded, id); result.Error != nil {
				return result.Error
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return len(rows), len(encodedByID), nil
}

// sameSiteTagSet 判断两组标签在「忽略大小写与顺序」的意义下是否等价。
// 参数/返回：a、b 为已去重的标签列表；返回是否等价。
// 副作用：无。
func sameSiteTagSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, item := range a {
		counts[strings.ToLower(strings.TrimSpace(item))]++
	}
	for _, item := range b {
		key := strings.ToLower(strings.TrimSpace(item))
		if counts[key] == 0 {
			return false
		}
		counts[key]--
	}
	return true
}

// removeSiteTags 从当前标签里剔除指定标签（忽略大小写）。
// 参数/返回：current 为站内现有标签，removing 为待移除标签；返回剩余标签（保留原顺序）。
// 副作用：无。
func removeSiteTags(current, removing []string) []string {
	if len(current) == 0 || len(removing) == 0 {
		return current
	}
	drop := make(map[string]struct{}, len(removing))
	for _, item := range removing {
		drop[strings.ToLower(strings.TrimSpace(item))] = struct{}{}
	}
	result := make([]string, 0, len(current))
	for _, item := range current {
		if _, found := drop[strings.ToLower(strings.TrimSpace(item))]; found {
			continue
		}
		result = append(result, item)
	}
	return result
}

// UpdateSitesSortOrder 批量更新站点排序序号。
// 参数/返回：siteIDs 为按目标顺序排列的站点 ID 列表；返回更新条数与错误。
// 失败场景：事务或 SQL 执行失败时返回错误。
// 副作用：写入 sites 表的 sort_order 字段。
func (r *SiteRepository) UpdateSitesSortOrder(siteIDs []int64) (int, error) {
	if len(siteIDs) == 0 {
		return 0, nil
	}
	updated := 0
	err := r.store.DB.Transaction(func(tx *gorm.DB) error {
		for idx, id := range siteIDs {
			if id <= 0 {
				continue
			}
			result := tx.Exec("UPDATE sites SET sort_order = ? WHERE id = ?", idx+1, id)
			if result.Error != nil {
				return result.Error
			}
			updated += int(result.RowsAffected)
		}
		return nil
	})
	return updated, err
}
