package repository

import (
	"fmt"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
)

const schemaLogModule = "数据库初始化"

type schemaColumnSpec struct {
	name       string
	definition map[string]string
}

type schemaIndexSpec struct {
	table   string
	name    string
	columns []string
}

// SchemaManager 负责初始化数据库核心表结构并补齐缺失列。
// 参数/返回：依赖 Store 访问数据库，初始化方法返回 error 表示失败原因。
// 失败场景：数据库连接异常、DDL 执行失败、信息模式查询失败。
// 副作用：会创建表、添加缺失列、创建索引并写入初始化日志。
type SchemaManager struct {
	store *Store
}

// NewSchemaManager 创建数据库结构管理器实例。
// 参数/返回：store 为数据库连接容器，返回可复用的结构管理器。
// 失败场景：无直接失败场景。
// 副作用：无副作用，仅构造对象。
func NewSchemaManager(store *Store) *SchemaManager {
	return &SchemaManager{store: store}
}

// EnsureSchema 确保核心业务表与关键字段存在，避免接口因缺表缺列返回 500。
// 参数/返回：无参数，成功返回 nil，失败返回详细错误。
// 失败场景：建表 SQL 执行失败、补列失败、索引创建失败。
// 副作用：会执行 CREATE TABLE、ALTER TABLE、CREATE INDEX。
func (m *SchemaManager) EnsureSchema() error {
	if m.store == nil || m.store.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}

	logx.Infof(schemaLogModule, "开始校验数据库结构 db_type=%s", m.store.DBType)

	for _, sqlText := range m.createTableSQLs() {
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("创建核心表失败: %w", err)
		}
	}

	if m.store.DBType == "mysql" {
		if err := m.createAutoSeedMySQLTables(); err != nil {
			return err
		}
		if err := m.ensureTableColumns("auto_seed_rules", m.columnSpecs()["auto_seed_rules"]); err != nil {
			return err
		}
		if err := m.ensureTableColumns("auto_seed_items", m.columnSpecs()["auto_seed_items"]); err != nil {
			return err
		}
		if err := m.fixAutoSeedMySQLColumnTypes(); err != nil {
			return err
		}
	} else {
		if err := m.store.DB.AutoMigrate(&AutoSeedRule{}, &AutoSeedItem{}); err != nil {
			return fmt.Errorf("创建自动发种表失败: %w", err)
		}
	}

	// 自动发种日志表（三方言通用，GORM 推导列结构）。
	if err := NewAutoSeedLogRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建自动发种日志表失败: %w", err)
	}

	// 站点健康检测提醒表（sqlite/mysql 通用，GORM 推导列结构）。
	if err := NewSiteAlertRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建站点提醒表失败: %w", err)
	}

	// IYUU 辅种记录表（三方言通用，GORM 推导列结构）。
	if err := NewReseedRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建辅种记录表失败: %w", err)
	}

	// NovaHD 外转链接导入成功记录表（用于下次导入跳过重复数据，三方言通用）。
	if err := NewNovaHDApplyRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建 NovaHD 外转导入记录表失败: %w", err)
	}

	// 站点账号数据表（上传量/下载量/等级/做种数等，三方言通用）。
	if err := NewSiteProfileRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建站点账号数据表失败: %w", err)
	}

	// 站点账号日快照表（按天记一份累计值，用于算当天增量：上传/下载/做种积分/魔力值）。
	if err := NewSiteProfileDailyRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建站点账号日快照表失败: %w", err)
	}

	// 任务级自动领取计划与执行日志（site_task_configs / site_task_logs）。
	if err := NewSiteTaskConfigRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建任务级自动领取表失败: %w", err)
	}
	if err := NewSiteTaskRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建自动领取任务表失败: %w", err)
	}

	// 站点签到能力表（独立于任务快照：能力是站点级资产，不该跟 tasks_json 同生共死）。
	if err := NewSiteSigninCapRepository(m.store).Migrate(); err != nil {
		return fmt.Errorf("创建站点签到能力表失败: %w", err)
	}

	for tableName, columns := range m.columnSpecs() {
		if err := m.ensureTableColumns(tableName, columns); err != nil {
			return err
		}
	}

	if err := m.migratePublishTriggerColumns(); err != nil {
		return err
	}

	for _, index := range m.indexSpecs() {
		if err := m.ensureIndex(index); err != nil {
			return err
		}
	}

	// 迁移阶段：修复 seed_parameters 表中 removed_ardtudeclarations 列的类型
	// 旧版本该列可能为 VARCHAR(255)，导致长数据写入失败
	if err := m.fixSeedParametersColumnTypes(); err != nil {
		return err
	}
	if err := m.backfillSeedParameterLastPublishAtFromPublishLogs(); err != nil {
		logx.Warnf(schemaLogModule, "回填 seed_parameters.last_publish_at 失败 err=%v", err)
	}
	if err := m.backfillPublishLogHashes(); err != nil {
		logx.Warnf(schemaLogModule, "回填 publish_logs.hash 失败 err=%v", err)
	}
	if err := m.backfillPublishLogFinishedAt(); err != nil {
		logx.Warnf(schemaLogModule, "回填 publish_logs.finished_at 失败 err=%v", err)
	}
	if err := m.backfillTorrentFirstSeen(); err != nil {
		logx.Warnf(schemaLogModule, "回填 torrents.first_seen 失败 err=%v", err)
	}

	logx.Infof(schemaLogModule, "数据库结构校验完成 db_type=%s", m.store.DBType)
	return nil
}

// publishLogHashBackfillBatch 为回填 publish_logs.hash 的单批更新条数。
// 按主键 IN 批量更新，单批过大在部分驱动上会触发占位符数量上限。
const publishLogHashBackfillBatch = 500

// backfillTorrentFirstSeen 为升级前的存量种子补「首次收录时间」。
// 参数/返回：无入参；返回更新错误。
// 失败场景：数据库更新失败时返回 error。
// 副作用：把 first_seen 为空的行写成 last_seen。
//
// 为什么用 last_seen 兜底：升级前根本没有记首次入库时间，唯一能确定的是
// 「最近一次同步时它已经在库里」。补成 last_seen 至少保证「添加时间」列有值、
// 可排序；新种子从这次升级起是精确值（首次插入时写入，之后不再覆盖）。
func (m *SchemaManager) backfillTorrentFirstSeen() error {
	if m == nil || m.store == nil || m.store.DB == nil {
		return nil
	}
	// 先判是否有待补行：补完之后每次启动都只是这一条 COUNT，不会反复全表 UPDATE。
	type countRow struct {
		Total int64 `gorm:"column:total"`
	}
	pending := countRow{}
	if err := m.store.DB.Raw(`
		SELECT COUNT(*) AS total FROM torrents
		WHERE first_seen IS NULL AND last_seen IS NOT NULL
	`).Scan(&pending).Error; err != nil {
		return err
	}
	if pending.Total == 0 {
		return nil
	}
	return m.store.DB.Exec(`
		UPDATE torrents SET first_seen = last_seen
		WHERE first_seen IS NULL AND last_seen IS NOT NULL
	`).Error
}

// backfillPublishLogFinishedAt 为历史发布日志补「出结果的时间」。
// 参数/返回：无入参；返回查询或更新错误。
// 失败场景：查询待回填行、更新 publish_logs 或清空汇总表失败时返回 error。
// 副作用：把终态记录的 finished_at 写成 updated_at，并清空 publish_stats_daily 让报表按新口径重建。
//
// 为什么用 updated_at 兜底：升级前没有单独记完成时间，唯一能确定「这条是什么时候出的结果」的
// 就是最后一次更新时刻。终态记录写完 status 后一般不再被改（除了「重新添加到下载器」这类人工操作），
// 所以 updated_at 与真实完成时间基本一致；排队中的记录（finished_at 仍为 NULL）不参与回填。
//
// 为什么要清空 publish_stats_daily：汇总表是按旧口径（入队时间）算出来的，口径换成完成时间后
// 历史行全部失真。它是纯派生数据，清空后报表查询时会按新口径重建。
// 用「是否还有待补行」做闸门，保证这套动作只在升级后第一次启动执行。
func (m *SchemaManager) backfillPublishLogFinishedAt() error {
	if m == nil || m.store == nil || m.store.DB == nil {
		return nil
	}
	if !m.store.DB.Migrator().HasTable(&PublishLogEntry{}) {
		return nil
	}
	placeholders := make([]string, 0, len(terminalPublishLogStatuses))
	args := make([]any, 0, len(terminalPublishLogStatuses))
	for _, status := range terminalPublishLogStatuses {
		placeholders = append(placeholders, "?")
		args = append(args, status)
	}
	inClause := strings.Join(placeholders, ",")

	type countRow struct {
		Total int64 `gorm:"column:total"`
	}
	pending := countRow{}
	if err := m.store.DB.Raw(`
		SELECT COUNT(*) AS total FROM publish_logs
		WHERE finished_at IS NULL AND status IN (`+inClause+`)
	`, args...).Scan(&pending).Error; err != nil {
		return err
	}
	if pending.Total == 0 {
		return nil
	}

	if err := m.store.DB.Exec(`
		UPDATE publish_logs SET finished_at = updated_at
		WHERE finished_at IS NULL AND status IN (`+inClause+`)
	`, args...).Error; err != nil {
		return err
	}
	logx.Infof(schemaLogModule, "回填 publish_logs.finished_at 完成 rows=%d", pending.Total)

	if !m.store.DB.Migrator().HasTable(&PublishStatsDaily{}) {
		return nil
	}
	if err := m.store.DB.Exec(`DELETE FROM publish_stats_daily`).Error; err != nil {
		return err
	}
	logx.Infof(schemaLogModule, "发布数汇总表已清空，下次查询报表时按完成时间重新结算")
	return nil
}

// backfillPublishLogHashes 为历史发布日志回填 hash，供「一种多站」列表关联发布状态。
// 参数/返回：无入参；返回查询或更新错误。
// 失败场景：查询待回填记录、读取 seed_parameters 映射或批量更新失败时返回 error。
// 副作用：更新 publish_logs.hash（仅原本为空的行）。
//
// 关联口径：publish_logs 只有 torrent_id（源站种子 id）与 title（发布标题），
// 列表却按「种子名 + 体积」聚合并以 hash 着色，因此需要反查 seed_parameters 补 hash。
// 仅回填「该 torrent_id 在 seed_parameters 中只对应唯一一个 hash」的记录：
// 不同站点的种子 id 会互相撞车（生产库实测存在同一 torrent_id 对应多个 hash 的组），
// 这类记录宁可不回填，也不能把别的种子的发布结果错标到当前种子上。
//
// 性能：先判是否有待回填行，为 0 直接返回，避免每次启动都做全量关联。
func (m *SchemaManager) backfillPublishLogHashes() error {
	if m == nil || m.store == nil || m.store.DB == nil {
		return nil
	}

	type countRow struct {
		Total int64 `gorm:"column:total"`
	}
	pending := countRow{}
	if err := m.store.DB.Raw(`
		SELECT COUNT(*) AS total FROM publish_logs
		WHERE (hash IS NULL OR hash = '') AND torrent_id IS NOT NULL AND TRIM(torrent_id) != ''
	`).Scan(&pending).Error; err != nil {
		return err
	}
	if pending.Total == 0 {
		return nil
	}

	type uniqueHashRow struct {
		Tid  string `gorm:"column:tid"`
		Hash string `gorm:"column:h"`
	}
	// 子查询包一层再用 hc 过滤：HAVING 引用 SELECT 别名在 PostgreSQL 下不合法，各方言统一走外层 WHERE。
	uniqueRows := make([]uniqueHashRow, 0)
	if err := m.store.DB.Raw(`
		SELECT t.tid, t.h FROM (
			SELECT TRIM(torrent_id) AS tid, MIN(hash) AS h, COUNT(DISTINCT LOWER(TRIM(hash))) AS hc
			FROM seed_parameters
			WHERE torrent_id IS NOT NULL AND TRIM(torrent_id) != ''
			GROUP BY TRIM(torrent_id)
		) t
		WHERE t.hc = 1 AND t.h IS NOT NULL AND TRIM(t.h) != ''
	`).Scan(&uniqueRows).Error; err != nil {
		return err
	}
	if len(uniqueRows) == 0 {
		return nil
	}

	hashByTorrentID := make(map[string]string, len(uniqueRows))
	for _, row := range uniqueRows {
		tid := strings.TrimSpace(row.Tid)
		hash := strings.ToLower(strings.TrimSpace(row.Hash))
		if tid == "" || hash == "" {
			continue
		}
		hashByTorrentID[tid] = hash
	}

	type pendingRow struct {
		ID  uint64 `gorm:"column:id"`
		Tid string `gorm:"column:tid"`
	}
	pendingRows := make([]pendingRow, 0)
	if err := m.store.DB.Raw(`
		SELECT id, TRIM(torrent_id) AS tid FROM publish_logs
		WHERE (hash IS NULL OR hash = '') AND torrent_id IS NOT NULL AND TRIM(torrent_id) != ''
	`).Scan(&pendingRows).Error; err != nil {
		return err
	}

	idsByHash := map[string][]uint64{}
	for _, row := range pendingRows {
		hash, ok := hashByTorrentID[strings.TrimSpace(row.Tid)]
		if !ok || row.ID == 0 {
			continue
		}
		idsByHash[hash] = append(idsByHash[hash], row.ID)
	}
	if len(idsByHash) == 0 {
		return nil
	}

	updated := 0
	for hash, ids := range idsByHash {
		for start := 0; start < len(ids); start += publishLogHashBackfillBatch {
			end := start + publishLogHashBackfillBatch
			if end > len(ids) {
				end = len(ids)
			}
			result := m.store.DB.Exec(
				`UPDATE publish_logs SET hash = ? WHERE id IN ?`,
				hash, ids[start:end],
			)
			if result.Error != nil {
				return result.Error
			}
			updated += int(result.RowsAffected)
		}
	}

	logx.Infof(schemaLogModule, "回填 publish_logs.hash 完成 pending=%d matched=%d unique_torrent_ids=%d",
		pending.Total, updated, len(idsByHash))
	return nil
}

// lastPublishAtEmptyCondition 返回判断 last_publish_at 为空的 WHERE 片段。
// MySQL/PostgreSQL 中该列为日期类型，与空串比较会触发 1525 错误，仅 SQLite(TEXT) 需要判空串。
func (m *SchemaManager) lastPublishAtEmptyCondition() string {
	if m.store.DBType == "sqlite" {
		return "(last_publish_at IS NULL OR last_publish_at = '')"
	}
	return "last_publish_at IS NULL"
}

// backfillSeedParameterLastPublishAtFromPublishLogs 使用成功发布日志补齐空的最后发布时间。
// 参数/返回：无入参，返回数据库查询或更新错误。
// 失败场景：publish_logs 查询失败或 seed_parameters 更新失败时返回错误。
// 副作用：仅更新 last_publish_at 为空的 seed_parameters 记录。
func (m *SchemaManager) backfillSeedParameterLastPublishAtFromPublishLogs() error {
	if m == nil || m.store == nil || m.store.DB == nil {
		return nil
	}

	// 只有「last_publish_at 仍为空」的 seed_parameters 行才可能被下面的 UPDATE 命中。
	// 先取出这些行的匹配键：没有待回填行就直接返回；有的话也能据此把候选裁成超集。
	// 否则每次启动都要按「成功发布日志条数」逐条执行 UPDATE（生产库实测 5117 条、单条 7~9ms，
	// 且 100% 影响 0 行），仅这一步就占掉启动 43 秒中的 40 秒以上。
	pendingKeys, err := m.listPendingLastPublishAtKeys()
	if err != nil {
		return err
	}
	if pendingKeys.count == 0 {
		return nil
	}

	rows := make([]PublishLogEntry, 0)
	if err := m.store.DB.Model(&PublishLogEntry{}).
		Select("torrent_id, source_site, title, created_at, updated_at").
		Where("status IN ?", []string{"success", "edited", "exists"}).
		Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	type latestRow struct {
		torrentID string
		source    string
		title     string
		publishAt string
	}
	latestByKey := make(map[string]latestRow)
	latestByTitle := make(map[string]latestRow)
	for _, row := range rows {
		torrentID := strings.TrimSpace(row.TorrentID)
		source := strings.TrimSpace(row.SourceSite)
		title := strings.TrimSpace(row.Title)
		publishAt := strings.TrimSpace(row.UpdatedAt)
		if publishAt == "" {
			publishAt = strings.TrimSpace(row.CreatedAt)
		}
		if publishAt == "" {
			continue
		}
		if torrentID != "" && source != "" {
			key := strings.ToLower(torrentID) + "\x00" + strings.ToLower(source)
			if current, ok := latestByKey[key]; !ok || publishAt > current.publishAt {
				latestByKey[key] = latestRow{torrentID: torrentID, source: source, title: title, publishAt: publishAt}
			}
		}
		if title != "" {
			key := strings.ToLower(title)
			if current, ok := latestByTitle[key]; !ok || publishAt > current.publishAt {
				latestByTitle[key] = latestRow{torrentID: torrentID, source: source, title: title, publishAt: publishAt}
			}
		}
	}

	// 命中与否依旧由下面原样的 SQL 条件决定；这里先按超集裁剪候选数量，
	// 避免对「待回填行里根本不存在」的日志键发注定 0 行的 UPDATE。
	for _, row := range latestByKey {
		if !pendingKeys.matchKey(row.torrentID, row.source) {
			continue
		}
		loweredSource := strings.ToLower(row.source)
		result := m.store.DB.Table("seed_parameters").
			Where("torrent_id = ? AND (site_name = ? OR nickname = ? OR LOWER(TRIM(site_name)) = ? OR LOWER(TRIM(nickname)) = ?)", row.torrentID, row.source, row.source, loweredSource, loweredSource).
			Where(m.lastPublishAtEmptyCondition()).
			Updates(map[string]any{"last_publish_at": row.publishAt})
		if result.Error != nil {
			return result.Error
		}
	}
	for _, row := range latestByTitle {
		if !pendingKeys.matchTitle(row.title) {
			continue
		}
		result := m.store.DB.Table("seed_parameters").
			Where("LOWER(TRIM(name)) = LOWER(TRIM(?))", row.title).
			Where(m.lastPublishAtEmptyCondition()).
			Updates(map[string]any{"last_publish_at": row.publishAt})
		if result.Error != nil {
			return result.Error
		}
	}
	return nil
}

// pendingLastPublishAtKeys 汇总「仍缺少 last_publish_at」的 seed_parameters 行的匹配键。
// 键统一按 TrimSpace + ToLower 归一，因此它是原 SQL 匹配结果的超集：
// 落在这里面的候选只是「值得试一次」，真正命中与否仍由原 SQL 条件决定，回填结果不变。
type pendingLastPublishAtKeys struct {
	count      int
	torrentIDs map[string]struct{}
	siteNames  map[string]struct{}
	names      map[string]struct{}
}

// listPendingLastPublishAtKeys 读取仍缺少 last_publish_at 的行并汇总其匹配键。
// 参数/返回：无入参；返回匹配键集合与查询错误。
// 失败场景：seed_parameters 查询失败。
// 副作用：只读，不写库。
func (m *SchemaManager) listPendingLastPublishAtKeys() (*pendingLastPublishAtKeys, error) {
	rows := make([]struct {
		TorrentID string `gorm:"column:torrent_id"`
		SiteName  string `gorm:"column:site_name"`
		Nickname  string `gorm:"column:nickname"`
		Name      string `gorm:"column:name"`
	}, 0)
	if err := m.store.DB.Table("seed_parameters").
		Select("torrent_id, site_name, nickname, name").
		Where(m.lastPublishAtEmptyCondition()).
		Find(&rows).Error; err != nil {
		return nil, err
	}

	keys := &pendingLastPublishAtKeys{
		count:      len(rows),
		torrentIDs: make(map[string]struct{}, len(rows)),
		siteNames:  make(map[string]struct{}, len(rows)*2),
		names:      make(map[string]struct{}, len(rows)),
	}
	for _, row := range rows {
		addPendingLastPublishAtKey(keys.torrentIDs, row.TorrentID)
		addPendingLastPublishAtKey(keys.siteNames, row.SiteName)
		addPendingLastPublishAtKey(keys.siteNames, row.Nickname)
		addPendingLastPublishAtKey(keys.names, row.Name)
	}
	return keys, nil
}

func addPendingLastPublishAtKey(set map[string]struct{}, value string) {
	key := strings.ToLower(strings.TrimSpace(value))
	if key == "" {
		return
	}
	set[key] = struct{}{}
}

// matchKey 判断「torrent_id + 站点名」这条候选是否可能命中某个待回填行。
// torrent_id 与 site_name/nickname 都按归一后的值比对，覆盖原 SQL 里 = 与 LOWER(TRIM()) 两支。
func (k *pendingLastPublishAtKeys) matchKey(torrentID, source string) bool {
	if k == nil {
		return true
	}
	if _, ok := k.torrentIDs[strings.ToLower(strings.TrimSpace(torrentID))]; !ok {
		return false
	}
	_, ok := k.siteNames[strings.ToLower(strings.TrimSpace(source))]
	return ok
}

// matchTitle 判断这条标题候选是否可能命中某个待回填行。
func (k *pendingLastPublishAtKeys) matchTitle(title string) bool {
	if k == nil {
		return true
	}
	_, ok := k.names[strings.ToLower(strings.TrimSpace(title))]
	return ok
}

func (m *SchemaManager) migratePublishTriggerColumns() error {
	if m == nil || m.store == nil || m.store.DB == nil {
		return nil
	}

	type migrationSpec struct {
		table string
	}
	specs := []migrationSpec{
		{table: "publish_queue_tasks"},
		{table: "publish_logs"},
	}

	oldColumn := "trigger"
	newColumn := "publish_trigger"

	quotedOld := oldColumn
	switch strings.ToLower(strings.TrimSpace(m.store.DBType)) {
	case "mysql":
		quotedOld = "`" + oldColumn + "`"
	case "postgresql":
		quotedOld = `"` + oldColumn + `"`
	default:
		quotedOld = oldColumn
	}

	for _, spec := range specs {
		columnSet, err := m.listColumnSet(spec.table)
		if err != nil {
			return err
		}
		_, hasOld := columnSet[oldColumn]
		_, hasNew := columnSet[newColumn]
		if !hasOld || !hasNew {
			continue
		}

		sqlText := fmt.Sprintf(
			"UPDATE %s SET %s = %s WHERE (%s IS NULL OR %s = '') AND %s IS NOT NULL AND %s <> ''",
			spec.table,
			newColumn,
			quotedOld,
			newColumn,
			newColumn,
			quotedOld,
			quotedOld,
		)
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("迁移触发字段失败 table=%s err=%w", spec.table, err)
		}
	}
	return nil
}

func (m *SchemaManager) createTableSQLs() []string {
	switch m.store.DBType {
	case "mysql":
		return []string{
			`CREATE TABLE IF NOT EXISTS traffic_stats (
				stat_datetime DATETIME NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT DEFAULT 0,
				downloaded BIGINT DEFAULT 0,
				upload_speed BIGINT DEFAULT 0,
				download_speed BIGINT DEFAULT 0,
				cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				PRIMARY KEY (stat_datetime, downloader_id)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS traffic_stats_hourly (
				stat_datetime DATETIME NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT DEFAULT 0,
				downloaded BIGINT DEFAULT 0,
				avg_upload_speed BIGINT DEFAULT 0,
				avg_download_speed BIGINT DEFAULT 0,
				samples INTEGER DEFAULT 0,
				cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				PRIMARY KEY (stat_datetime, downloader_id)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS traffic_stats_daily (
				stat_date VARCHAR(10) NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT NOT NULL DEFAULT 0,
				downloaded BIGINT NOT NULL DEFAULT 0,
				start_cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				start_cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				end_cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				end_cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				settled_at DATETIME NOT NULL,
				PRIMARY KEY (stat_date, downloader_id)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS torrents (
				hash VARCHAR(64) NOT NULL,
				name TEXT NOT NULL,
				save_path TEXT,
				size BIGINT,
				progress DOUBLE,
				state VARCHAR(50),
				sites VARCHAR(255),
				` + "`group`" + ` VARCHAR(255),
				official_site VARCHAR(255),
				details TEXT,
				downloader_id VARCHAR(64) NOT NULL,
				last_seen DATETIME NOT NULL,
				first_seen DATETIME NULL,
				iyuu_last_check DATETIME NULL,
				seeders INT DEFAULT 0,
				is_hidden TINYINT(1) NOT NULL DEFAULT 0,
				hidden_reason VARCHAR(64) NULL,
				hidden_at DATETIME NULL,
				PRIMARY KEY (hash, downloader_id)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS torrent_upload_stats (
				hash VARCHAR(64) NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT DEFAULT 0,
				is_hidden TINYINT(1) NOT NULL DEFAULT 0,
				hidden_reason VARCHAR(64) NULL,
				hidden_at DATETIME NULL,
				PRIMARY KEY (hash, downloader_id)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS sites (
				id BIGINT NOT NULL AUTO_INCREMENT,
				site VARCHAR(255) UNIQUE DEFAULT NULL,
				nickname VARCHAR(255) DEFAULT NULL,
				base_url VARCHAR(255) DEFAULT NULL,
				special_tracker_domain VARCHAR(255) DEFAULT NULL,
				` + "`group`" + ` VARCHAR(255) DEFAULT NULL,
				description VARCHAR(255) DEFAULT NULL,
				cookie TEXT DEFAULT NULL,
				passkey TEXT DEFAULT NULL,
				migration INT NOT NULL DEFAULT 1,
				speed_limit INT NOT NULL DEFAULT 0,
				ratio_threshold DOUBLE NOT NULL DEFAULT 3.0,
				seed_speed_limit INT NOT NULL DEFAULT 5,
				can_publish TINYINT(1) NOT NULL DEFAULT 1,
				allow_episode_publish TINYINT(1) NOT NULL DEFAULT 0,
				forbidden_transfer_sites LONGTEXT,
				dupe_check_enabled TINYINT(1) NOT NULL DEFAULT 0,
				dupe_size_tolerance_bytes BIGINT NOT NULL DEFAULT 1073741824,
				dupe_rules LONGTEXT,
				sort_order INT NOT NULL DEFAULT 0,
				PRIMARY KEY (id)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS app_settings (
				setting_key VARCHAR(64) NOT NULL,
				value_json LONGTEXT NOT NULL,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL,
				PRIMARY KEY (setting_key)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS seed_parameters (
				hash VARCHAR(64) NOT NULL,
				torrent_id VARCHAR(255) NOT NULL,
				site_name VARCHAR(255) NOT NULL,
				nickname VARCHAR(255),
				name TEXT,
				title TEXT,
				subtitle TEXT,
				imdb_link TEXT,
				douban_link TEXT,
				tmdb_link TEXT,
				bangumi_link TEXT,
				type VARCHAR(100),
				medium VARCHAR(100),
				video_codec VARCHAR(100),
				audio_codec VARCHAR(100),
				resolution VARCHAR(100),
				team VARCHAR(100),
				official_site VARCHAR(255),
				source VARCHAR(100),
				tags TEXT,
				poster TEXT,
				screenshots TEXT,
				screenshot_review_status VARCHAR(20) NOT NULL DEFAULT 'none',
				statement TEXT,
				body TEXT,
				mediainfo TEXT,
				title_components TEXT,
				removed_ardtudeclarations TEXT,
				is_reviewed TINYINT(1) NOT NULL DEFAULT 0,
				warning_count INT NOT NULL DEFAULT 0,
				warnings_json TEXT,
				mediainfo_status VARCHAR(20) DEFAULT 'pending',
				bdinfo_task_id VARCHAR(36),
				bdinfo_started_at DATETIME,
				bdinfo_completed_at DATETIME,
				bdinfo_error TEXT,
				publish_at DATETIME NULL,
				last_publish_at DATETIME NULL,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL,
				PRIMARY KEY (hash, torrent_id, site_name)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS publish_queue_tasks (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				group_id VARCHAR(64) NOT NULL,
				status VARCHAR(32) NOT NULL,
				task_id VARCHAR(64),
				publish_trigger VARCHAR(32) NOT NULL DEFAULT 'queue',
				scene VARCHAR(32),
				source_site VARCHAR(255),
				torrent_id VARCHAR(255),
				target_site VARCHAR(255),
				downloader_id VARCHAR(64),
				title TEXT,
				subtitle TEXT,
				payload_json LONGTEXT NOT NULL,
				upload_data_json LONGTEXT NOT NULL,
				context_json LONGTEXT NOT NULL,
				attempt_count INT NOT NULL DEFAULT 0,
				scheduled_at DATETIME NULL,
				next_run_at DATETIME NULL,
				started_at DATETIME NULL,
				finished_at DATETIME NULL,
				last_error LONGTEXT,
				last_result LONGTEXT,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS publish_logs (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				publish_trigger VARCHAR(32) NOT NULL,
				scene VARCHAR(32),
				queue_task_id BIGINT NULL,
				queue_group_id VARCHAR(64),
				task_id VARCHAR(64),
				torrent_id VARCHAR(255),
				hash VARCHAR(64),
				name TEXT,
				source_site VARCHAR(255),
				target_site VARCHAR(255),
				downloader_id VARCHAR(64),
				title TEXT,
				subtitle TEXT,
				status VARCHAR(32) NOT NULL,
				result_url LONGTEXT,
				logs LONGTEXT,
				auto_add_result LONGTEXT,
				auto_add_status VARCHAR(24),
				auto_add_attempts BIGINT NOT NULL DEFAULT 0,
				auto_add_error TEXT,
				auto_add_next_at DATETIME NULL,
				cost_ms BIGINT NOT NULL DEFAULT 0,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL,
				finished_at DATETIME NULL
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS resource_info (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				title TEXT,
				year VARCHAR(16),
				country VARCHAR(255),
				douban_id VARCHAR(64),
				imdb_id VARCHAR(64),
				tmdb_id VARCHAR(64),
			poster_url LONGTEXT,
			summary LONGTEXT,
			screenshots LONGTEXT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS scheduled_seed_tasks (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				name VARCHAR(128) NOT NULL,
				status VARCHAR(16) NOT NULL DEFAULT 'active',
				seeds_json LONGTEXT NOT NULL,
				target_sites_json LONGTEXT NOT NULL,
				interval_minutes INT NOT NULL,
				current_seed_index INT NOT NULL DEFAULT 0,
				current_site_index INT NOT NULL DEFAULT 0,
				total_published INT NOT NULL DEFAULT 0,
				total_skipped INT NOT NULL DEFAULT 0,
				loop_enabled TINYINT(1) NOT NULL DEFAULT 0,
				trigger_tag VARCHAR(64) NOT NULL,
				last_run_at DATETIME NULL,
				next_run_at DATETIME NOT NULL,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS bangumi_items (
				id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
				bangumi_id VARCHAR(32),
				title TEXT,
				title_zh TEXT,
				title_translate_json LONGTEXT,
				sites_json LONGTEXT,
				item_type VARCHAR(32),
				lang VARCHAR(16),
				official_site TEXT,
				begin_at VARCHAR(64),
				end_at VARCHAR(64),
				begin_ts BIGINT NOT NULL DEFAULT 0,
				` + "`comment`" + ` TEXT,
				broadcast TEXT,
				tmdb_id VARCHAR(64),
				mal_id VARCHAR(64),
				anidb_id VARCHAR(64),
				anilist_id VARCHAR(64),
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
			`CREATE TABLE IF NOT EXISTS bangumi_sync_meta (
				meta_key VARCHAR(64) NOT NULL,
				value_json LONGTEXT NOT NULL,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL,
				PRIMARY KEY (meta_key)
			) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
		}
	case "postgresql":
		return []string{
			`CREATE TABLE IF NOT EXISTS traffic_stats (
				stat_datetime TIMESTAMP NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT DEFAULT 0,
				downloaded BIGINT DEFAULT 0,
				upload_speed BIGINT DEFAULT 0,
				download_speed BIGINT DEFAULT 0,
				cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				PRIMARY KEY (stat_datetime, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS traffic_stats_hourly (
				stat_datetime TIMESTAMP NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT DEFAULT 0,
				downloaded BIGINT DEFAULT 0,
				avg_upload_speed BIGINT DEFAULT 0,
				avg_download_speed BIGINT DEFAULT 0,
				samples INTEGER DEFAULT 0,
				cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				PRIMARY KEY (stat_datetime, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS traffic_stats_daily (
				stat_date VARCHAR(10) NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT NOT NULL DEFAULT 0,
				downloaded BIGINT NOT NULL DEFAULT 0,
				start_cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				start_cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				end_cumulative_uploaded BIGINT NOT NULL DEFAULT 0,
				end_cumulative_downloaded BIGINT NOT NULL DEFAULT 0,
				settled_at TIMESTAMP NOT NULL,
				PRIMARY KEY (stat_date, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS torrents (
				hash VARCHAR(64) NOT NULL,
				name TEXT NOT NULL,
				save_path TEXT,
				size BIGINT,
				progress DOUBLE PRECISION,
				state VARCHAR(50),
				sites VARCHAR(255),
				"group" VARCHAR(255),
				official_site VARCHAR(255),
				details TEXT,
				downloader_id VARCHAR(64) NOT NULL,
				last_seen TIMESTAMP NOT NULL,
				first_seen TIMESTAMP NULL,
				iyuu_last_check TIMESTAMP NULL,
				seeders INTEGER DEFAULT 0,
				is_hidden INTEGER NOT NULL DEFAULT 0,
				hidden_reason VARCHAR(64),
				hidden_at TIMESTAMP NULL,
				PRIMARY KEY (hash, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS torrent_upload_stats (
				hash VARCHAR(64) NOT NULL,
				downloader_id VARCHAR(64) NOT NULL,
				uploaded BIGINT DEFAULT 0,
				is_hidden INTEGER NOT NULL DEFAULT 0,
				hidden_reason VARCHAR(64),
				hidden_at TIMESTAMP NULL,
				PRIMARY KEY (hash, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS sites (
				id BIGSERIAL PRIMARY KEY,
				site VARCHAR(255) UNIQUE,
				nickname VARCHAR(255),
				base_url VARCHAR(255),
				special_tracker_domain VARCHAR(255),
				"group" VARCHAR(255),
				description VARCHAR(255),
				cookie TEXT,
				passkey TEXT,
				migration INTEGER NOT NULL DEFAULT 1,
				speed_limit INTEGER NOT NULL DEFAULT 0,
				ratio_threshold DOUBLE PRECISION NOT NULL DEFAULT 3.0,
				seed_speed_limit INTEGER NOT NULL DEFAULT 5,
				can_publish INTEGER NOT NULL DEFAULT 1,
				allow_episode_publish INTEGER NOT NULL DEFAULT 0,
				forbidden_transfer_sites TEXT,
				dupe_check_enabled INTEGER NOT NULL DEFAULT 0,
				dupe_size_tolerance_bytes BIGINT NOT NULL DEFAULT 1073741824,
				dupe_rules TEXT,
				sort_order INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE TABLE IF NOT EXISTS app_settings (
				setting_key VARCHAR(64) PRIMARY KEY,
				value_json TEXT NOT NULL,
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS seed_parameters (
				hash VARCHAR(64) NOT NULL,
				torrent_id VARCHAR(255) NOT NULL,
				site_name VARCHAR(255) NOT NULL,
				nickname VARCHAR(255),
				name TEXT,
				title TEXT,
				subtitle TEXT,
				imdb_link TEXT,
				douban_link TEXT,
				tmdb_link TEXT,
				bangumi_link TEXT,
				type VARCHAR(100),
				medium VARCHAR(100),
				video_codec VARCHAR(100),
				audio_codec VARCHAR(100),
				resolution VARCHAR(100),
				team VARCHAR(100),
				official_site VARCHAR(255),
				source VARCHAR(100),
				tags TEXT,
				poster TEXT,
				screenshots TEXT,
				screenshot_review_status VARCHAR(20) NOT NULL DEFAULT 'none',
				statement TEXT,
				body TEXT,
				mediainfo TEXT,
				title_components TEXT,
				removed_ardtudeclarations TEXT,
				is_reviewed BOOLEAN NOT NULL DEFAULT FALSE,
				warning_count INTEGER NOT NULL DEFAULT 0,
				warnings_json TEXT,
				mediainfo_status VARCHAR(20) DEFAULT 'pending',
				bdinfo_task_id VARCHAR(36),
				bdinfo_started_at TIMESTAMP,
				bdinfo_completed_at TIMESTAMP,
				bdinfo_error TEXT,
				publish_at TIMESTAMP NULL,
				last_publish_at TIMESTAMP NULL,
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL,
				PRIMARY KEY (hash, torrent_id, site_name)
			)`,
			`CREATE TABLE IF NOT EXISTS publish_queue_tasks (
				id BIGSERIAL PRIMARY KEY,
				group_id VARCHAR(64) NOT NULL,
				status VARCHAR(32) NOT NULL,
				task_id VARCHAR(64),
				publish_trigger VARCHAR(32) NOT NULL DEFAULT 'queue',
				scene VARCHAR(32),
				source_site VARCHAR(255),
				torrent_id VARCHAR(255),
				target_site VARCHAR(255),
				downloader_id VARCHAR(64),
				title TEXT,
				subtitle TEXT,
				payload_json TEXT NOT NULL,
				upload_data_json TEXT NOT NULL,
				context_json TEXT NOT NULL,
				attempt_count INTEGER NOT NULL DEFAULT 0,
				scheduled_at TIMESTAMP NULL,
				next_run_at TIMESTAMP NULL,
				started_at TIMESTAMP NULL,
				finished_at TIMESTAMP NULL,
				last_error TEXT,
				last_result TEXT,
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS publish_logs (
				id BIGSERIAL PRIMARY KEY,
				publish_trigger VARCHAR(32) NOT NULL,
				scene VARCHAR(32),
				queue_task_id BIGINT NULL,
				queue_group_id VARCHAR(64),
				task_id VARCHAR(64),
				torrent_id VARCHAR(255),
				hash VARCHAR(64),
				name TEXT,
				source_site VARCHAR(255),
				target_site VARCHAR(255),
				downloader_id VARCHAR(64),
				title TEXT,
				subtitle TEXT,
				status VARCHAR(32) NOT NULL,
				result_url TEXT,
				logs TEXT,
				auto_add_result TEXT,
				auto_add_status VARCHAR(24),
				auto_add_attempts BIGINT NOT NULL DEFAULT 0,
				auto_add_error TEXT,
				auto_add_next_at TIMESTAMP NULL,
				cost_ms BIGINT NOT NULL DEFAULT 0,
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL,
				finished_at TIMESTAMP NULL
			)`,
			`CREATE TABLE IF NOT EXISTS resource_info (
				id BIGSERIAL PRIMARY KEY,
				title TEXT,
				year VARCHAR(16),
				country VARCHAR(255),
				douban_id VARCHAR(64),
				imdb_id VARCHAR(64),
				tmdb_id VARCHAR(64),
			poster_url TEXT,
			summary TEXT,
			screenshots TEXT,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		)`,
			`CREATE TABLE IF NOT EXISTS scheduled_seed_tasks (
				id BIGSERIAL PRIMARY KEY,
				name VARCHAR(128) NOT NULL,
				status VARCHAR(16) NOT NULL DEFAULT 'active',
				seeds_json TEXT NOT NULL,
				target_sites_json TEXT NOT NULL,
				interval_minutes INTEGER NOT NULL,
				current_seed_index INTEGER NOT NULL DEFAULT 0,
				current_site_index INTEGER NOT NULL DEFAULT 0,
				total_published INTEGER NOT NULL DEFAULT 0,
				total_skipped INTEGER NOT NULL DEFAULT 0,
				loop_enabled BOOLEAN NOT NULL DEFAULT FALSE,
				trigger_tag VARCHAR(64) NOT NULL,
				last_run_at TIMESTAMP NULL,
				next_run_at TIMESTAMP NOT NULL,
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS bangumi_items (
				id BIGSERIAL PRIMARY KEY,
				bangumi_id VARCHAR(32),
				title TEXT,
				title_zh TEXT,
				title_translate_json TEXT,
				sites_json TEXT,
				item_type VARCHAR(32),
				lang VARCHAR(16),
				official_site TEXT,
				begin_at VARCHAR(64),
				end_at VARCHAR(64),
				begin_ts BIGINT NOT NULL DEFAULT 0,
				"comment" TEXT,
				broadcast TEXT,
				tmdb_id VARCHAR(64),
				mal_id VARCHAR(64),
				anidb_id VARCHAR(64),
				anilist_id VARCHAR(64),
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS bangumi_sync_meta (
				meta_key VARCHAR(64) PRIMARY KEY,
				value_json TEXT NOT NULL,
				created_at TIMESTAMP NOT NULL,
				updated_at TIMESTAMP NOT NULL
			)`,
		}
	default:
		return []string{
			`CREATE TABLE IF NOT EXISTS traffic_stats (
				stat_datetime TEXT NOT NULL,
				downloader_id TEXT NOT NULL,
				uploaded INTEGER DEFAULT 0,
				downloaded INTEGER DEFAULT 0,
				upload_speed INTEGER DEFAULT 0,
				download_speed INTEGER DEFAULT 0,
				cumulative_uploaded INTEGER NOT NULL DEFAULT 0,
				cumulative_downloaded INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (stat_datetime, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS traffic_stats_hourly (
				stat_datetime TEXT NOT NULL,
				downloader_id TEXT NOT NULL,
				uploaded INTEGER DEFAULT 0,
				downloaded INTEGER DEFAULT 0,
				avg_upload_speed INTEGER DEFAULT 0,
				avg_download_speed INTEGER DEFAULT 0,
				samples INTEGER DEFAULT 0,
				cumulative_uploaded INTEGER NOT NULL DEFAULT 0,
				cumulative_downloaded INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (stat_datetime, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS traffic_stats_daily (
				stat_date TEXT NOT NULL,
				downloader_id TEXT NOT NULL,
				uploaded INTEGER NOT NULL DEFAULT 0,
				downloaded INTEGER NOT NULL DEFAULT 0,
				start_cumulative_uploaded INTEGER NOT NULL DEFAULT 0,
				start_cumulative_downloaded INTEGER NOT NULL DEFAULT 0,
				end_cumulative_uploaded INTEGER NOT NULL DEFAULT 0,
				end_cumulative_downloaded INTEGER NOT NULL DEFAULT 0,
				settled_at TEXT NOT NULL,
				PRIMARY KEY (stat_date, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS torrents (
				hash TEXT NOT NULL,
				name TEXT NOT NULL,
				save_path TEXT,
				size INTEGER,
				progress REAL,
				state TEXT,
				sites TEXT,
				` + "`group`" + ` TEXT,
				official_site TEXT,
				details TEXT,
				downloader_id TEXT NOT NULL,
				last_seen TEXT NOT NULL,
				first_seen TEXT NULL,
				iyuu_last_check TEXT NULL,
				seeders INTEGER DEFAULT 0,
				is_hidden INTEGER NOT NULL DEFAULT 0,
				hidden_reason TEXT,
				hidden_at TEXT NULL,
				PRIMARY KEY (hash, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS torrent_upload_stats (
				hash TEXT NOT NULL,
				downloader_id TEXT NOT NULL,
				uploaded INTEGER DEFAULT 0,
				is_hidden INTEGER NOT NULL DEFAULT 0,
				hidden_reason TEXT,
				hidden_at TEXT NULL,
				PRIMARY KEY (hash, downloader_id)
			)`,
			`CREATE TABLE IF NOT EXISTS sites (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				site TEXT UNIQUE,
				nickname TEXT,
				base_url TEXT,
				special_tracker_domain TEXT,
				` + "`group`" + ` TEXT,
				description TEXT,
				cookie TEXT,
				passkey TEXT,
				migration INTEGER NOT NULL DEFAULT 1,
				speed_limit INTEGER NOT NULL DEFAULT 0,
				ratio_threshold REAL NOT NULL DEFAULT 3.0,
				seed_speed_limit INTEGER NOT NULL DEFAULT 5,
				can_publish INTEGER NOT NULL DEFAULT 1,
				allow_episode_publish INTEGER NOT NULL DEFAULT 0,
				forbidden_transfer_sites TEXT,
				dupe_check_enabled INTEGER NOT NULL DEFAULT 0,
				dupe_size_tolerance_bytes BIGINT NOT NULL DEFAULT 1073741824,
				dupe_rules TEXT,
				sort_order INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE TABLE IF NOT EXISTS app_settings (
				setting_key TEXT PRIMARY KEY,
				value_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS seed_parameters (
				hash TEXT NOT NULL,
				torrent_id TEXT NOT NULL,
				site_name TEXT NOT NULL,
				nickname TEXT,
				name TEXT,
				title TEXT,
				subtitle TEXT,
				imdb_link TEXT,
				douban_link TEXT,
				tmdb_link TEXT,
				bangumi_link TEXT,
				type TEXT,
				medium TEXT,
				video_codec TEXT,
				audio_codec TEXT,
				resolution TEXT,
				team TEXT,
				official_site TEXT,
				source TEXT,
				tags TEXT,
				poster TEXT,
				screenshots TEXT,
				screenshot_review_status TEXT NOT NULL DEFAULT 'none',
				statement TEXT,
				body TEXT,
				mediainfo TEXT,
				title_components TEXT,
				removed_ardtudeclarations TEXT,
				is_reviewed INTEGER NOT NULL DEFAULT 0,
				warning_count INTEGER NOT NULL DEFAULT 0,
				warnings_json TEXT,
				mediainfo_status TEXT DEFAULT 'pending',
				bdinfo_task_id TEXT,
				bdinfo_started_at TEXT,
				bdinfo_completed_at TEXT,
				bdinfo_error TEXT,
				publish_at TEXT NULL,
				last_publish_at TEXT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				PRIMARY KEY (hash, torrent_id, site_name)
			)`,
			`CREATE TABLE IF NOT EXISTS publish_queue_tasks (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				group_id TEXT NOT NULL,
				status TEXT NOT NULL,
				task_id TEXT,
				publish_trigger TEXT NOT NULL DEFAULT 'queue',
				scene TEXT,
				source_site TEXT,
				torrent_id TEXT,
				target_site TEXT,
				downloader_id TEXT,
				title TEXT,
				subtitle TEXT,
				payload_json TEXT NOT NULL,
				upload_data_json TEXT NOT NULL,
				context_json TEXT NOT NULL,
				attempt_count INTEGER NOT NULL DEFAULT 0,
				scheduled_at TEXT NULL,
				next_run_at TEXT NULL,
				started_at TEXT NULL,
				finished_at TEXT NULL,
				last_error TEXT,
				last_result TEXT,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS publish_logs (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				publish_trigger TEXT NOT NULL,
				scene TEXT,
				queue_task_id INTEGER NULL,
				queue_group_id TEXT,
				task_id TEXT,
				torrent_id TEXT,
				hash TEXT,
				name TEXT,
				source_site TEXT,
				target_site TEXT,
				downloader_id TEXT,
				title TEXT,
				subtitle TEXT,
				status TEXT NOT NULL,
				result_url TEXT,
				logs TEXT,
				auto_add_result TEXT,
				auto_add_status TEXT,
				auto_add_attempts INTEGER NOT NULL DEFAULT 0,
				auto_add_error TEXT,
				auto_add_next_at TEXT,
				cost_ms INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				finished_at TEXT
			)`,
			`CREATE TABLE IF NOT EXISTS resource_info (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				title TEXT,
				year TEXT,
				country TEXT,
				douban_id TEXT,
				imdb_id TEXT,
				tmdb_id TEXT,
			poster_url TEXT,
			summary TEXT,
			screenshots TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
			`CREATE TABLE IF NOT EXISTS scheduled_seed_tasks (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				name TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'active',
				seeds_json TEXT NOT NULL,
				target_sites_json TEXT NOT NULL,
				interval_minutes INTEGER NOT NULL,
				current_seed_index INTEGER NOT NULL DEFAULT 0,
				current_site_index INTEGER NOT NULL DEFAULT 0,
				total_published INTEGER NOT NULL DEFAULT 0,
				total_skipped INTEGER NOT NULL DEFAULT 0,
				loop_enabled INTEGER NOT NULL DEFAULT 0,
				trigger_tag TEXT NOT NULL,
				last_run_at TEXT NULL,
				next_run_at TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS bangumi_items (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				bangumi_id TEXT,
				title TEXT,
				title_zh TEXT,
				title_translate_json TEXT,
				sites_json TEXT,
				item_type TEXT,
				lang TEXT,
				official_site TEXT,
				begin_at TEXT,
				end_at TEXT,
				begin_ts INTEGER NOT NULL DEFAULT 0,
				` + "`comment`" + ` TEXT,
				broadcast TEXT,
				tmdb_id TEXT,
				mal_id TEXT,
				anidb_id TEXT,
				anilist_id TEXT,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS bangumi_sync_meta (
				meta_key TEXT PRIMARY KEY,
				value_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
		}
	}
}

func (m *SchemaManager) columnSpecs() map[string][]schemaColumnSpec {
	return map[string][]schemaColumnSpec{
		"traffic_stats": {
			{name: "stat_datetime", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "uploaded", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "downloaded", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "upload_speed", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "download_speed", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "cumulative_uploaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "cumulative_downloaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
		},
		"traffic_stats_hourly": {
			{name: "stat_datetime", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "uploaded", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "downloaded", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "avg_upload_speed", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "avg_download_speed", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "samples", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "INTEGER DEFAULT 0", "postgresql": "INTEGER DEFAULT 0"}},
			{name: "cumulative_uploaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "cumulative_downloaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
		},
		"traffic_stats_daily": {
			{name: "stat_date", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(10) NOT NULL", "postgresql": "VARCHAR(10) NOT NULL"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "uploaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "downloaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "start_cumulative_uploaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "start_cumulative_downloaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "end_cumulative_uploaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "end_cumulative_downloaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "settled_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"auto_seed_rules": {
			{name: "seed_retention_minutes", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "download_url", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			// only_free：仅下载免费种。默认 0（关闭）—— 保持既有规则行为不变。
			// 开启后，详情页未识别出「免费」的条目一律跳过下载（含无法判定的情况）。
			{name: "only_free", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			// allow_episode：允许分集种子加入下载器。默认 0（分集不进下载器）——
			// 该判定只认规则开关，不再看目标站是否开启分集发布。
			{name: "allow_episode", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			// force_media_refresh：发布前强制刷新素材。默认 0（只补缺失）——
			// 开启后入队前无视已有截图/媒体信息，重新截帧并从下载器文件提取 MediaInfo。
			{name: "force_media_refresh", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
		},
		"auto_seed_items": {
			{name: "rule_id", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "source_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "guid", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "torrent_url", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "detail_url", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "name", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "subtitle", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "size_bytes", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "resource_type", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(32)", "postgresql": "VARCHAR(32)"}},
			{name: "medium", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "tags_json", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "status", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(32)", "postgresql": "VARCHAR(32)"}},
			{name: "reject_reason", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "publish_results_json", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "downloader_hash", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "progress", definition: map[string]string{"sqlite": "REAL NOT NULL DEFAULT 0", "mysql": "DOUBLE NOT NULL DEFAULT 0", "postgresql": "DOUBLE PRECISION NOT NULL DEFAULT 0"}},
			{name: "downloaded", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "BOOLEAN NOT NULL DEFAULT FALSE"}},
			{name: "torrent_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "site_name", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "pushed_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "organized_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "published_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "retained_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			// publish_attempts / next_retry_at：发布入队失败后的退避重试控制。
			// 之前失败只写 reject_reason、不改 status，导致每 30 秒重试一次；
			// 对 NovaHD/DStudio 这类每次发种都重刷截图的源站会无限生成并上传截图。
			{name: "publish_attempts", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "next_retry_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			// screenshots_refreshed：本次发种流程是否已刷过正式截图，避免失败重试时重复生成上传。
			{name: "screenshots_refreshed", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "BOOLEAN NOT NULL DEFAULT FALSE"}},
			// retention_minutes：发布时快照规则保种时间，规则被删除后仍能按快照执行保种清理。
			{name: "retention_minutes", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"torrents": {
			{name: "hash", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "name", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "TEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "save_path", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "size", definition: map[string]string{"sqlite": "INTEGER", "mysql": "BIGINT", "postgresql": "BIGINT"}},
			{name: "progress", definition: map[string]string{"sqlite": "REAL", "mysql": "DOUBLE", "postgresql": "DOUBLE PRECISION"}},
			{name: "state", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(50)", "postgresql": "VARCHAR(50)"}},
			{name: "sites", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "group", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "official_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "details", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "last_seen", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			// first_seen 是种子第一次被同步进库的时间（「添加时间」列，可按它排序）。
			// 只在首次插入时写入，之后同步不再覆盖；允许为空是为了兼容升级前的存量行。
			{name: "first_seen", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "iyuu_last_check", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "seeders", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "INT DEFAULT 0", "postgresql": "INTEGER DEFAULT 0"}},
			{name: "is_hidden", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "hidden_reason", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "hidden_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			// 剧集坐标：series_key 为「归一化主标题|年份」，series_season 为季号（0=未知），
			// series_episodes 为集号集合的紧凑编码（如 "1-12,15"），series_pack 标记整季包/合集。
			// 同步时由种子名解析写入，供「分集 ⇄ 合集」覆盖判定与按资源筛选复用。
			{name: "series_key", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "series_season", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "INT DEFAULT 0", "postgresql": "INTEGER DEFAULT 0"}},
			{name: "series_episodes", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(512)", "postgresql": "VARCHAR(512)"}},
			{name: "series_pack", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
		},
		"torrent_upload_stats": {
			{name: "hash", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "uploaded", definition: map[string]string{"sqlite": "INTEGER DEFAULT 0", "mysql": "BIGINT DEFAULT 0", "postgresql": "BIGINT DEFAULT 0"}},
			{name: "is_hidden", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "hidden_reason", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "hidden_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
		},
		"sites": {
			{name: "site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "nickname", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "base_url", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "special_tracker_domain", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "group", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "description", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "cookie", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "passkey", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "migration", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 1", "mysql": "INT NOT NULL DEFAULT 1", "postgresql": "INTEGER NOT NULL DEFAULT 1"}},
			{name: "speed_limit", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "ratio_threshold", definition: map[string]string{"sqlite": "REAL NOT NULL DEFAULT 3.0", "mysql": "DOUBLE NOT NULL DEFAULT 3.0", "postgresql": "DOUBLE PRECISION NOT NULL DEFAULT 3.0"}},
			{name: "seed_speed_limit", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 5", "mysql": "INT NOT NULL DEFAULT 5", "postgresql": "INTEGER NOT NULL DEFAULT 5"}},
			{name: "can_publish", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 1", "mysql": "TINYINT(1) NOT NULL DEFAULT 1", "postgresql": "INTEGER NOT NULL DEFAULT 1"}},
			// allow_episode_publish 是否允许发布「分集」资源：0=不允许（默认）/ 1=允许。
			// 真源在「站点设置」页，不再从 sites_data.json 读取（该字段已从 JSON 移除）。
			{name: "allow_episode_publish", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "forbidden_transfer_sites", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "dupe_check_enabled", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "dupe_size_tolerance_bytes", definition: map[string]string{"sqlite": "BIGINT NOT NULL DEFAULT 1073741824", "mysql": "BIGINT NOT NULL DEFAULT 1073741824", "postgresql": "BIGINT NOT NULL DEFAULT 1073741824"}},
			// dupe_rules 为「标准媒介键 → 判定维度集合」的 JSON 对象，站点设置里按媒介配置。
			{name: "dupe_rules", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			// audio_track_policy 多音轨选择策略：0=未设置（取第一条音轨）/ 1=第一条 / 2=码率最高 / 3=规格最高。
			{name: "audio_track_policy", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			// tags 站点自定义标签（JSON 字符串数组，如 ["电影","通用"]），发布时按标签一键勾选站点。
			{name: "tags", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "sort_order", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			// check_cookie_enabled 站点健康检测开关：1=参与定时 Cookie 检测，0=跳过该站点。
			{name: "check_cookie_enabled", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 1", "mysql": "TINYINT(1) NOT NULL DEFAULT 1", "postgresql": "INTEGER NOT NULL DEFAULT 1"}},
			// publish_mode 发种方式：0=正式发种（提交种子文件到站点），1=候选申请（无种子文件，站点审核通过后才获得直发权限）。
			// 真源在「站点设置」页（sites.publish_mode），不是站点 YAML —— 同一个站点 code 可能挂多个账号，
			// 权限是按账号的，只能按站点记录配置。
			{name: "publish_mode", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
		},
		"app_settings": {
			{name: "setting_key", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "value_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"seed_parameters": {
			{name: "hash", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "torrent_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(255) NOT NULL", "postgresql": "VARCHAR(255) NOT NULL"}},
			{name: "site_name", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(255) NOT NULL", "postgresql": "VARCHAR(255) NOT NULL"}},
			{name: "nickname", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "name", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "title", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "subtitle", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "imdb_link", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "douban_link", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "tmdb_link", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "bangumi_link", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "type", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "medium", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "video_codec", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "audio_codec", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "resolution", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "team", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "official_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "source", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(100)", "postgresql": "VARCHAR(100)"}},
			{name: "tags", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "poster", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "screenshots", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "screenshot_review_status", definition: map[string]string{"sqlite": "TEXT NOT NULL DEFAULT 'none'", "mysql": "VARCHAR(20) NOT NULL DEFAULT 'none'", "postgresql": "VARCHAR(20) NOT NULL DEFAULT 'none'"}},
			{name: "statement", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "body", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "mediainfo", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "audio_tracks", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "title_components", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "removed_ardtudeclarations", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "is_reviewed", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "BOOLEAN NOT NULL DEFAULT FALSE"}},
			{name: "warning_count", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "warnings_json", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "mediainfo_status", definition: map[string]string{"sqlite": "TEXT DEFAULT 'pending'", "mysql": "VARCHAR(20) DEFAULT 'pending'", "postgresql": "VARCHAR(20) DEFAULT 'pending'"}},
			{name: "bdinfo_task_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(36)", "postgresql": "VARCHAR(36)"}},
			{name: "bdinfo_started_at", definition: map[string]string{"sqlite": "TEXT", "mysql": "DATETIME", "postgresql": "TIMESTAMP"}},
			{name: "bdinfo_completed_at", definition: map[string]string{"sqlite": "TEXT", "mysql": "DATETIME", "postgresql": "TIMESTAMP"}},
			{name: "bdinfo_error", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "publish_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "last_publish_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"publish_queue_tasks": {
			{name: "group_id", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "status", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(32) NOT NULL", "postgresql": "VARCHAR(32) NOT NULL"}},
			{name: "task_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "publish_trigger", definition: map[string]string{"sqlite": "TEXT NOT NULL DEFAULT 'queue'", "mysql": "VARCHAR(32) NOT NULL DEFAULT 'queue'", "postgresql": "VARCHAR(32) NOT NULL DEFAULT 'queue'"}},
			{name: "scene", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(32)", "postgresql": "VARCHAR(32)"}},
			{name: "source_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "torrent_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "target_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "title", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "subtitle", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "payload_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "upload_data_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "context_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "attempt_count", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "scheduled_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "next_run_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "started_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "finished_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "last_error", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "last_result", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"scheduled_seed_tasks": {
			{name: "name", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(128) NOT NULL", "postgresql": "VARCHAR(128) NOT NULL"}},
			{name: "status", definition: map[string]string{"sqlite": "TEXT NOT NULL DEFAULT 'active'", "mysql": "VARCHAR(16) NOT NULL DEFAULT 'active'", "postgresql": "VARCHAR(16) NOT NULL DEFAULT 'active'"}},
			{name: "seeds_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "target_sites_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "interval_minutes", definition: map[string]string{"sqlite": "INTEGER NOT NULL", "mysql": "INT NOT NULL", "postgresql": "INTEGER NOT NULL"}},
			{name: "current_seed_index", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "current_site_index", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "total_published", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "total_skipped", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "INT NOT NULL DEFAULT 0", "postgresql": "INTEGER NOT NULL DEFAULT 0"}},
			{name: "loop_enabled", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "TINYINT(1) NOT NULL DEFAULT 0", "postgresql": "BOOLEAN NOT NULL DEFAULT FALSE"}},
			{name: "trigger_tag", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "last_run_at", definition: map[string]string{"sqlite": "TEXT NULL", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "next_run_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"resource_info": {
			{name: "title", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "year", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(16)", "postgresql": "VARCHAR(16)"}},
			{name: "country", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "douban_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "imdb_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "tmdb_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "poster_url", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "summary", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "screenshots", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"bangumi_items": {
			{name: "bangumi_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(32)", "postgresql": "VARCHAR(32)"}},
			{name: "title", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "title_zh", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "title_translate_json", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "sites_json", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "item_type", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(32)", "postgresql": "VARCHAR(32)"}},
			{name: "lang", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(16)", "postgresql": "VARCHAR(16)"}},
			{name: "official_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "begin_at", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "end_at", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "begin_ts", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "comment", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "broadcast", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "tmdb_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "mal_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "anidb_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "anilist_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"bangumi_sync_meta": {
			{name: "meta_key", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(64) NOT NULL", "postgresql": "VARCHAR(64) NOT NULL"}},
			{name: "value_json", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "LONGTEXT NOT NULL", "postgresql": "TEXT NOT NULL"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
		"publish_logs": {
			{name: "publish_trigger", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(32) NOT NULL", "postgresql": "VARCHAR(32) NOT NULL"}},
			{name: "scene", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(32)", "postgresql": "VARCHAR(32)"}},
			{name: "queue_task_id", definition: map[string]string{"sqlite": "INTEGER NULL", "mysql": "BIGINT NULL", "postgresql": "BIGINT NULL"}},
			{name: "queue_group_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "task_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "torrent_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			// hash/name 为「一种多站」列表关联键：publish_logs 原本只有 torrent_id（源站种子 id）与 title（发布标题），
			// 无法可靠映射回列表行（列表按「种子名 + 体积」聚合）。补这两列后可按 hash 批量聚合发布状态。
			{name: "hash", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "name", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			// finished_at：这条发布记录「出结果」的时刻。「站点发布数」按它归日——
			// created_at 是入队时间，定时发种批量入队后按间隔慢慢发，按入队时间归日会让当天的报表变空。
			{name: "finished_at", definition: map[string]string{"sqlite": "TEXT", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "source_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "target_site", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(255)", "postgresql": "VARCHAR(255)"}},
			{name: "downloader_id", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(64)", "postgresql": "VARCHAR(64)"}},
			{name: "title", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "subtitle", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "status", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "VARCHAR(32) NOT NULL", "postgresql": "VARCHAR(32) NOT NULL"}},
			{name: "result_url", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "logs", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			{name: "auto_add_result", definition: map[string]string{"sqlite": "TEXT", "mysql": "LONGTEXT", "postgresql": "TEXT"}},
			// 加种补偿状态列：把「发布成功但没进下载器」变成可查询、可统计、可自动补偿的状态，
			// 而不是每次去解 auto_add_result 这段 JSON（三方言都没有统一的 JSON 函数）。
			// 背景：qBittorrent 的 addTags 对不存在的 hash 也回 200，历史上把「加种失败」误判成
			// 「下载器里已有该任务」，一条条记录显示成功、实际 0 做种（2026-12-05 人人站实测）。
			{name: "auto_add_status", definition: map[string]string{"sqlite": "TEXT", "mysql": "VARCHAR(24)", "postgresql": "VARCHAR(24)"}},
			{name: "auto_add_attempts", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "auto_add_error", definition: map[string]string{"sqlite": "TEXT", "mysql": "TEXT", "postgresql": "TEXT"}},
			{name: "auto_add_next_at", definition: map[string]string{"sqlite": "TEXT", "mysql": "DATETIME NULL", "postgresql": "TIMESTAMP NULL"}},
			{name: "cost_ms", definition: map[string]string{"sqlite": "INTEGER NOT NULL DEFAULT 0", "mysql": "BIGINT NOT NULL DEFAULT 0", "postgresql": "BIGINT NOT NULL DEFAULT 0"}},
			{name: "created_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
			{name: "updated_at", definition: map[string]string{"sqlite": "TEXT NOT NULL", "mysql": "DATETIME NOT NULL", "postgresql": "TIMESTAMP NOT NULL"}},
		},
	}
}

func (m *SchemaManager) indexSpecs() []schemaIndexSpec {
	return []schemaIndexSpec{
		// 剧集坐标索引：删种前「找覆盖这些集的合集」与列表页「按资源筛选」都靠它。
		{table: "torrents", name: "idx_torrents_series_key", columns: []string{"series_key"}},
		{table: "publish_queue_tasks", name: "idx_publish_queue_status_next", columns: []string{"status", "next_run_at"}},
		{table: "publish_queue_tasks", name: "idx_publish_queue_group_id", columns: []string{"group_id"}},
		{table: "publish_queue_tasks", name: "idx_publish_queue_created_at", columns: []string{"created_at"}},
		{table: "publish_queue_tasks", name: "idx_publish_queue_torrent_id", columns: []string{"torrent_id"}},
		{table: "publish_queue_tasks", name: "idx_publish_queue_target_site", columns: []string{"target_site"}},
		{table: "publish_queue_tasks", name: "idx_publish_queue_downloader_id", columns: []string{"downloader_id"}},

		{table: "publish_logs", name: "idx_publish_logs_created_at", columns: []string{"created_at"}},
		{table: "publish_logs", name: "idx_publish_logs_status", columns: []string{"status"}},
		{table: "publish_logs", name: "idx_publish_logs_target_site", columns: []string{"target_site"}},
		{table: "publish_logs", name: "idx_publish_logs_torrent_id", columns: []string{"torrent_id"}},
		{table: "publish_logs", name: "idx_publish_logs_publish_trigger", columns: []string{"publish_trigger"}},
		{table: "publish_logs", name: "idx_publish_logs_scene", columns: []string{"scene"}},
		{table: "publish_logs", name: "idx_publish_logs_queue_task_id", columns: []string{"queue_task_id"}},
		{table: "publish_logs", name: "idx_publish_logs_queue_group_id", columns: []string{"queue_group_id"}},
		// 兜底匹配用：早期批次发布日志没有 queue_task_id，只能按 task_id + 目标站点反查。
		{table: "publish_logs", name: "idx_publish_logs_task_site", columns: []string{"task_id", "target_site"}},
		// 「一种多站」列表按 hash 批量聚合各目标站的发布状态。
		{table: "publish_logs", name: "idx_publish_logs_hash_site", columns: []string{"hash", "target_site"}},
		// 加种补偿：后台线程按「状态 + 下次补偿时间」领待补偿记录，列表页也按状态筛选。
		{table: "publish_logs", name: "idx_publish_logs_auto_add", columns: []string{"auto_add_status", "auto_add_next_at"}},

		{table: "scheduled_seed_tasks", name: "idx_sched_seed_status_next_run", columns: []string{"status", "next_run_at"}},
		{table: "scheduled_seed_tasks", name: "idx_sched_seed_trigger_tag", columns: []string{"trigger_tag"}},

		{table: "auto_seed_rules", name: "idx_auto_seed_rules_enabled_next", columns: []string{"enabled", "next_run_at"}},
		{table: "auto_seed_items", name: "idx_auto_seed_items_rule_guid", columns: []string{"rule_id", "guid"}},
		{table: "auto_seed_items", name: "idx_auto_seed_items_status", columns: []string{"status"}},
		{table: "auto_seed_items", name: "idx_auto_seed_items_downloader", columns: []string{"downloader_id"}},
		{table: "auto_seed_items", name: "idx_auto_seed_items_torrent_id", columns: []string{"torrent_id"}},

		{table: "resource_info", name: "idx_resource_info_douban_id", columns: []string{"douban_id"}},
		{table: "resource_info", name: "idx_resource_info_imdb_id", columns: []string{"imdb_id"}},
		{table: "resource_info", name: "idx_resource_info_tmdb_id", columns: []string{"tmdb_id"}},
		{table: "resource_info", name: "idx_resource_info_updated_at", columns: []string{"updated_at"}},

		{table: "bangumi_items", name: "idx_bangumi_items_bangumi_id", columns: []string{"bangumi_id"}},
		{table: "bangumi_items", name: "idx_bangumi_items_item_type", columns: []string{"item_type"}},
		{table: "bangumi_items", name: "idx_bangumi_items_begin_ts", columns: []string{"begin_ts"}},
	}
}

func (m *SchemaManager) ensureTableColumns(tableName string, specs []schemaColumnSpec) error {
	columnSet, err := m.listColumnSet(tableName)
	if err != nil {
		return fmt.Errorf("读取表字段失败 table=%s err=%w", tableName, err)
	}

	for _, spec := range specs {
		if _, exists := columnSet[strings.ToLower(spec.name)]; exists {
			continue
		}
		definition, ok := spec.definition[m.store.DBType]
		if !ok || strings.TrimSpace(definition) == "" {
			definition = spec.definition["sqlite"]
		}
		if strings.TrimSpace(definition) == "" {
			return fmt.Errorf("字段定义缺失 table=%s column=%s db=%s", tableName, spec.name, m.store.DBType)
		}

		sqlText := fmt.Sprintf(
			"ALTER TABLE %s ADD COLUMN %s %s",
			quoteIdentifierByDB(m.store.DBType, tableName),
			quoteIdentifierByDB(m.store.DBType, spec.name),
			definition,
		)
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("补齐字段失败 table=%s column=%s err=%w", tableName, spec.name, err)
		}
		logx.Infof(schemaLogModule, "补齐缺失字段 table=%s column=%s", tableName, spec.name)
	}
	return nil
}

func (m *SchemaManager) listColumnSet(tableName string) (map[string]struct{}, error) {
	result := map[string]struct{}{}

	switch m.store.DBType {
	case "mysql":
		// NOTE: MySQL driver returns metadata column names as "COLUMN_NAME" (upper-case).
		// Use an explicit alias + named struct so GORM scans into the field instead of
		// attempting to scan into the struct itself.
		type columnNameRow struct {
			ColumnName string `gorm:"column:column_name"`
		}
		rows := make([]columnNameRow, 0)
		if err := m.store.DB.Raw(
			`SELECT COLUMN_NAME AS column_name
			 FROM information_schema.columns
			 WHERE table_schema = DATABASE()
			   AND table_name = ?`,
			tableName,
		).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[strings.ToLower(strings.TrimSpace(row.ColumnName))] = struct{}{}
		}
	case "postgresql":
		type columnNameRow struct {
			ColumnName string `gorm:"column:column_name"`
		}
		rows := make([]columnNameRow, 0)
		if err := m.store.DB.Raw(
			`SELECT column_name
			 FROM information_schema.columns
			 WHERE table_schema = CURRENT_SCHEMA()
			   AND table_name = ?`,
			tableName,
		).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[strings.ToLower(strings.TrimSpace(row.ColumnName))] = struct{}{}
		}
	default:
		if !isSafeIdentifier(tableName) {
			return nil, fmt.Errorf("非法表名: %s", tableName)
		}
		rows := make([]struct {
			Name string `gorm:"column:name"`
		}, 0)
		pragmaSQL := fmt.Sprintf("PRAGMA table_info(%s)", quoteIdentifierByDB("sqlite", tableName))
		if err := m.store.DB.Raw(pragmaSQL).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[strings.ToLower(strings.TrimSpace(row.Name))] = struct{}{}
		}
	}
	return result, nil
}

func (m *SchemaManager) ensureIndex(spec schemaIndexSpec) error {
	if len(spec.columns) == 0 {
		return nil
	}

	columnList := make([]string, 0, len(spec.columns))
	for _, column := range spec.columns {
		columnList = append(columnList, quoteIdentifierByDB(m.store.DBType, column))
	}

	switch m.store.DBType {
	case "mysql":
		exists, err := m.mysqlIndexExists(spec.table, spec.name)
		if err != nil {
			return fmt.Errorf("检查索引失败 table=%s index=%s err=%w", spec.table, spec.name, err)
		}
		if exists {
			return nil
		}
		sqlText := fmt.Sprintf(
			"CREATE INDEX %s ON %s(%s)",
			quoteIdentifierByDB(m.store.DBType, spec.name),
			quoteIdentifierByDB(m.store.DBType, spec.table),
			strings.Join(columnList, ", "),
		)
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("创建索引失败 table=%s index=%s err=%w", spec.table, spec.name, err)
		}
	default:
		sqlText := fmt.Sprintf(
			"CREATE INDEX IF NOT EXISTS %s ON %s(%s)",
			quoteIdentifierByDB(m.store.DBType, spec.name),
			quoteIdentifierByDB(m.store.DBType, spec.table),
			strings.Join(columnList, ", "),
		)
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("创建索引失败 table=%s index=%s err=%w", spec.table, spec.name, err)
		}
	}
	return nil
}

// createAutoSeedMySQLTables 使用明确字段类型创建 MySQL 自动发种表。
// 参数/返回：无入参；成功返回 nil，DDL 失败时返回具体错误。
// 失败场景：数据库连接异常或 CREATE TABLE 失败。
// 副作用：会创建 auto_seed_rules 与 auto_seed_items 表。
func (m *SchemaManager) createAutoSeedMySQLTables() error {
	sqls := []string{
		`CREATE TABLE IF NOT EXISTS auto_seed_rules (
			id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
			name VARCHAR(255),
			enabled TINYINT(1) NOT NULL DEFAULT 1,
			paused_reason VARCHAR(255),
			source_site VARCHAR(255),
			rss_url LONGTEXT,
			downloader_id VARCHAR(64),
			save_path VARCHAR(1024),
			download_url LONGTEXT,
			auto_pause TINYINT(1) NOT NULL DEFAULT 0,
			auto_organize TINYINT(1) NOT NULL DEFAULT 1,
			min_size_gb DOUBLE DEFAULT 0,
			max_size_gb DOUBLE DEFAULT 0,
			types_json LONGTEXT,
			media_json LONGTEXT,
			tags_json LONGTEXT,
			target_sites_json LONGTEXT,
			pull_interval_minutes INT NOT NULL DEFAULT 30,
			publish_interval_minutes INT NOT NULL DEFAULT 0,
			publish_concurrency INT NOT NULL DEFAULT 1,
			seed_retention_minutes INT NOT NULL DEFAULT 0,
			last_run_at DATETIME NULL,
			next_run_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
		`CREATE TABLE IF NOT EXISTS auto_seed_items (
			id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
			rule_id BIGINT NOT NULL DEFAULT 0,
			source_site VARCHAR(255),
			guid VARCHAR(255),
			torrent_url LONGTEXT,
			detail_url LONGTEXT,
			name LONGTEXT,
			subtitle TEXT,
			size_bytes BIGINT NOT NULL DEFAULT 0,
			resource_type VARCHAR(32),
			medium VARCHAR(64),
			tags_json LONGTEXT,
			status VARCHAR(32),
			reject_reason VARCHAR(255),
			publish_results_json LONGTEXT,
			downloader_id VARCHAR(64),
			downloader_hash VARCHAR(64),
			progress DOUBLE NOT NULL DEFAULT 0,
			downloaded TINYINT(1) NOT NULL DEFAULT 0,
			torrent_id VARCHAR(255),
			site_name VARCHAR(255),
			pushed_at DATETIME NULL,
			organized_at DATETIME NULL,
			published_at DATETIME NULL,
			retained_at DATETIME NULL,
			publish_attempts INT NOT NULL DEFAULT 0,
			next_retry_at DATETIME NULL,
			screenshots_refreshed TINYINT(1) NOT NULL DEFAULT 0,
			retention_minutes INT NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		) ENGINE=InnoDB ROW_FORMAT=Dynamic`,
	}
	for _, sqlText := range sqls {
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("创建自动发种表失败: %w", err)
		}
	}
	return nil
}

// fixAutoSeedMySQLColumnTypes 修正 GORM 自动迁移在 MySQL 下生成的自动发种字段类型。
// 参数/返回：无入参；成功返回 nil，DDL 失败时返回具体错误。
// 失败场景：数据库连接异常、ALTER TABLE 执行失败。
// 副作用：会把自动发种表中需索引或排序的 TEXT/LONGTEXT 字段调整为 VARCHAR/DATETIME。
func (m *SchemaManager) fixAutoSeedMySQLColumnTypes() error {
	if m.store.DBType != "mysql" {
		return nil
	}

	sqls := []string{
		"UPDATE `auto_seed_rules` SET `last_run_at` = NULL WHERE CAST(`last_run_at` AS CHAR) = ''",
		"UPDATE `auto_seed_rules` SET `next_run_at` = NOW() WHERE `next_run_at` IS NULL OR CAST(`next_run_at` AS CHAR) = ''",
		"UPDATE `auto_seed_rules` SET `created_at` = NOW() WHERE `created_at` IS NULL OR CAST(`created_at` AS CHAR) = ''",
		"UPDATE `auto_seed_rules` SET `updated_at` = NOW() WHERE `updated_at` IS NULL OR CAST(`updated_at` AS CHAR) = ''",
		"UPDATE `auto_seed_items` SET `pushed_at` = NULL WHERE CAST(`pushed_at` AS CHAR) = ''",
		"UPDATE `auto_seed_items` SET `organized_at` = NULL WHERE CAST(`organized_at` AS CHAR) = ''",
		"UPDATE `auto_seed_items` SET `published_at` = NULL WHERE CAST(`published_at` AS CHAR) = ''",
		"UPDATE `auto_seed_items` SET `retained_at` = NULL WHERE CAST(`retained_at` AS CHAR) = ''",
		"UPDATE `auto_seed_items` SET `created_at` = NOW() WHERE `created_at` IS NULL OR CAST(`created_at` AS CHAR) = ''",
		"UPDATE `auto_seed_items` SET `updated_at` = NOW() WHERE `updated_at` IS NULL OR CAST(`updated_at` AS CHAR) = ''",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `name` VARCHAR(255)",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `paused_reason` VARCHAR(255)",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `source_site` VARCHAR(255)",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `downloader_id` VARCHAR(64)",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `save_path` VARCHAR(1024)",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `seed_retention_minutes` INT NOT NULL DEFAULT 0",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `last_run_at` DATETIME NULL",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `next_run_at` DATETIME NOT NULL",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `created_at` DATETIME NOT NULL",
		"ALTER TABLE `auto_seed_rules` MODIFY COLUMN `updated_at` DATETIME NOT NULL",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `source_site` VARCHAR(255)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `guid` VARCHAR(255)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `resource_type` VARCHAR(32)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `medium` VARCHAR(64)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `subtitle` TEXT",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `status` VARCHAR(32)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `reject_reason` VARCHAR(255)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `downloader_id` VARCHAR(64)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `downloader_hash` VARCHAR(64)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `torrent_id` VARCHAR(255)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `site_name` VARCHAR(255)",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `pushed_at` DATETIME NULL",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `organized_at` DATETIME NULL",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `published_at` DATETIME NULL",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `retained_at` DATETIME NULL",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `created_at` DATETIME NOT NULL",
		"ALTER TABLE `auto_seed_items` MODIFY COLUMN `updated_at` DATETIME NOT NULL",
	}

	for _, sqlText := range sqls {
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("修正自动发种字段类型失败 sql=%s err=%w", sqlText, err)
		}
	}
	return nil
}

func (m *SchemaManager) mysqlIndexExists(tableName, indexName string) (bool, error) {
	rows := make([]struct {
		Count int64 `gorm:"column:cnt"`
	}, 0)
	if err := m.store.DB.Raw(
		`SELECT COUNT(1) AS cnt
		 FROM information_schema.statistics
		 WHERE table_schema = DATABASE()
		   AND table_name = ?
		   AND index_name = ?`,
		tableName,
		indexName,
	).Scan(&rows).Error; err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}
	return rows[0].Count > 0, nil
}

func quoteIdentifierByDB(dbType string, name string) string {
	switch dbType {
	case "postgresql":
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	default:
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
}

func isSafeIdentifier(identifier string) bool {
	trimmed := strings.TrimSpace(identifier)
	if trimmed == "" {
		return false
	}
	for _, ch := range trimmed {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			continue
		}
		return false
	}
	return true
}

// fixSeedParametersColumnTypes 修复 seed_parameters 表中某些列的类型。
// 旧版本 removed_ardtudeclarations 列可能是 VARCHAR(255)，导致长 JSON 数据写入失败。
// 参数/返回：无参数，成功返回 nil，失败返回详细错误。
// 失败场景：数据库连接异常、DDL 执行失败。
// 副作用：会执行 ALTER TABLE MODIFY COLUMN。
func (m *SchemaManager) fixSeedParametersColumnTypes() error {
	if m.store.DBType != "mysql" {
		// PostgreSQL 和 SQLite 的 TEXT 类型无长度限制，无需修复
		return nil
	}

	// 检查 removed_ardtudeclarations 列的类型
	type columnTypeRow struct {
		DataType   string `gorm:"column:data_type"`
		ColumnType string `gorm:"column:column_type"`
	}
	rows := make([]columnTypeRow, 0)
	if err := m.store.DB.Raw(
		`SELECT DATA_TYPE AS data_type, COLUMN_TYPE AS column_type
		 FROM information_schema.columns
		 WHERE table_schema = DATABASE()
		   AND table_name = 'seed_parameters'
		   AND column_name = 'removed_ardtudeclarations'`,
	).Scan(&rows).Error; err != nil {
		return fmt.Errorf("检查 seed_parameters.removed_ardtudeclarations 列类型失败: %w", err)
	}

	if len(rows) == 0 {
		// 列不存在，由 ensureTableColumns 处理
		return nil
	}

	// 如果是 varchar 类型，需要修改为 text
	if rows[0].DataType == "varchar" {
		logx.Infof(schemaLogModule, "检测到 removed_ardtudeclarations 列为 VARCHAR，正在修改为 TEXT")
		sqlText := "ALTER TABLE `seed_parameters` MODIFY COLUMN `removed_ardtudeclarations` TEXT"
		if err := m.store.DB.Exec(sqlText).Error; err != nil {
			return fmt.Errorf("修改 removed_ardtudeclarations 列类型失败: %w", err)
		}
		logx.Infof(schemaLogModule, "✓ 成功修改 removed_ardtudeclarations 列类型为 TEXT")
	}

	return nil
}
