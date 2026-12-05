package repository

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"gorm.io/gorm"
)

// siteSeedRow 是 sites_data.json 单条站点记录。
//
// 除站点元数据外，本文件还承担「出厂默认配置」的职责：
// dupe 查重开关/体积容差/按媒介规则、禁转站点名单、多音轨策略都可以写在 JSON 里。
// 这些字段只在「新增站点」时写入 sites 表；已存在站点一律不覆盖，
// 因为库里的值代表用户在站点管理页的显式配置，而空值/默认值无法区分
// 「从未配置」与「用户主动关掉/清空」。
type siteSeedRow struct {
	Site                 string   `json:"site"`
	Nickname             string   `json:"nickname"`
	BaseURL              string   `json:"base_url"`
	SpecialTrackerDomain *string  `json:"special_tracker_domain"`
	Group                *string  `json:"group"`
	Description          *string  `json:"description"`
	Passkey              *string  `json:"passkey"`
	Migration            *int     `json:"migration"`
	SpeedLimit           *int     `json:"speed_limit"`
	RatioThreshold       *float64 `json:"ratio_threshold"`
	SeedSpeedLimit       *int     `json:"seed_speed_limit"`
	AudioTrackPolicy     *int     `json:"audio_track_policy"`

	// ForbiddenTransferSites 为禁转站点名单（站点 nickname 或 site 标识均可，
	// 匹配时会展开成 nickname/site 别名集合）。nil 表示未配置，写 NULL；
	// 空数组表示「明确配置为空」。
	ForbiddenTransferSites *[]string `json:"forbidden_transfer_sites"`
	// DupeCheckEnabled 为 dupe 查重开关。nil 表示未配置，按默认（关闭）初始化。
	DupeCheckEnabled *bool `json:"dupe_check_enabled"`
	// DupeSizeToleranceBytes 为 dupe 体积容差（字节）。0 是合法值（要求体积完全一致）。
	DupeSizeToleranceBytes *int64 `json:"dupe_size_tolerance_bytes"`
	// DupeRules 为「媒介键 → 判定维度」规则表，对象或已序列化的 JSON 字符串均可。
	DupeRules json.RawMessage `json:"dupe_rules"`
}

type existingSiteRow struct {
	ID               int64   `gorm:"column:id"`
	Site             string  `gorm:"column:site"`
	Nickname         string  `gorm:"column:nickname"`
	BaseURL          string  `gorm:"column:base_url"`
	Description      string  `gorm:"column:description"`
	SpeedLimit       int     `gorm:"column:speed_limit"`
	Passkey          string  `gorm:"column:passkey"`
	RatioThreshold   float64 `gorm:"column:ratio_threshold"`
	SeedSpeedLimit   int     `gorm:"column:seed_speed_limit"`
	AudioTrackPolicy int     `gorm:"column:audio_track_policy"`
}

// 站点种子数据的出厂默认值。
//
// 口径来源：以站点管理页实际长期使用的配置为准 —— 多音轨策略默认「第一条音轨」(1)，
// dupe 默认关闭、体积容差 1 GiB，禁转名单默认空。
// 0 在多音轨策略里表示「未设置」（行为等价取第一条），新站点统一初始化为 1，
// 让界面上显示的就是真实生效的策略。
const (
	defaultSeedAudioTrackPolicy       = 1
	defaultSeedDupeSizeToleranceBytes = DefaultDupeSizeToleranceBytes
)

// SyncSitesFromJSON 将 sites_data.json 的站点元数据同步到 sites 表。
// 参数/返回：jsonPath 为站点 JSON 文件路径；成功返回 nil。
// 失败场景：文件不可读、JSON 格式错误、数据库读写失败。
// 副作用：会对 sites 表执行 INSERT/UPDATE，但会保护用户手动配置（如 cookie/passkey、description）。
func (m *SchemaManager) SyncSitesFromJSON(jsonPath string) error {
	if m.store == nil || m.store.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}

	path := strings.TrimSpace(jsonPath)
	if path == "" {
		return fmt.Errorf("sites_data.json 路径为空")
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取站点数据文件失败 path=%s err=%w", path, err)
	}

	items := make([]siteSeedRow, 0)
	if err := json.Unmarshal(content, &items); err != nil {
		return fmt.Errorf("解析站点数据失败（JSON 不支持 // 或 /* */ 注释，请先删除文件中的注释块）path=%s err=%w", path, err)
	}
	if len(items) == 0 {
		logx.Warnf(schemaLogModule, "站点数据为空，跳过同步 path=%s", path)
		return nil
	}

	return m.store.DB.Transaction(func(tx *gorm.DB) error {
		existing := make([]existingSiteRow, 0)
		if err := tx.Raw("SELECT id, site, nickname, base_url, description, speed_limit, passkey, ratio_threshold, seed_speed_limit, audio_track_policy FROM sites").Scan(&existing).Error; err != nil {
			return fmt.Errorf("读取现有站点失败: %w", err)
		}

		index := map[string]existingSiteRow{}
		for _, row := range existing {
			registerSiteIndex(index, row)
		}

		updated := 0
		added := 0

		for _, item := range items {
			site := strings.TrimSpace(item.Site)
			nickname := strings.TrimSpace(item.Nickname)
			baseURL := strings.TrimSpace(item.BaseURL)
			if site == "" || nickname == "" || baseURL == "" {
				continue
			}

			matched, exists := index[site]
			if !exists {
				if row, ok := index[nickname]; ok {
					matched = row
					exists = true
				} else if row, ok := index[baseURL]; ok {
					matched = row
					exists = true
				}
			}

			// 取 JSON 值（允许为 nil 的字段保持空串）
			jsonGroup := strings.TrimSpace(derefString(item.Group))
			jsonDesc := strings.TrimSpace(derefString(item.Description))
			jsonSpecial := strings.TrimSpace(derefString(item.SpecialTrackerDomain))
			jsonPasskey := strings.TrimSpace(derefString(item.Passkey))
			jsonMigration := derefInt(item.Migration, 0)
			jsonSpeedLimit := derefInt(item.SpeedLimit, 0)
			jsonRatioThreshold := derefFloat(item.RatioThreshold, 0)
			jsonSeedSpeed := derefInt(item.SeedSpeedLimit, -1)
			jsonAudioTrackPolicy := derefInt(item.AudioTrackPolicy, 0)

			if exists {
				dbPasskey := strings.TrimSpace(matched.Passkey)
				finalPasskey := dbPasskey
				if finalPasskey == "" && jsonPasskey != "" {
					finalPasskey = jsonPasskey
				}

				finalSpeedLimit := matched.SpeedLimit
				if finalSpeedLimit == 0 && jsonSpeedLimit != 0 {
					finalSpeedLimit = jsonSpeedLimit
				}

				finalRatio := matched.RatioThreshold
				if finalRatio <= 0 {
					if jsonRatioThreshold > 0 {
						finalRatio = jsonRatioThreshold
					} else {
						finalRatio = 3.0
					}
				}

				finalSeedSpeed := matched.SeedSpeedLimit
				if finalSeedSpeed < 0 {
					if jsonSeedSpeed >= 0 {
						finalSeedSpeed = jsonSeedSpeed
					} else {
						finalSeedSpeed = 5
					}
				}

				// description 防覆盖：仅当 JSON 提供值才覆盖，否则保留库里现有值。
				// 避免 JSON 未配置 description 的站点在重同步时把手动维护的值清成 NULL。
				finalDescription := matched.Description
				if jsonDesc != "" {
					finalDescription = jsonDesc
				}

				// 多音轨策略：JSON 提供的是「初始化默认值」。库内已是合法值（1/2/3）时保留用户设置，
				// 仅当库内缺省（0/空）时兜底 —— 优先用 JSON 里该站的特殊策略，否则用出厂默认「第一条音轨」。
				finalAudioTrackPolicy := matched.AudioTrackPolicy
				if finalAudioTrackPolicy < 1 || finalAudioTrackPolicy > 3 {
					if jsonAudioTrackPolicy >= 1 && jsonAudioTrackPolicy <= 3 {
						finalAudioTrackPolicy = jsonAudioTrackPolicy
					} else {
						finalAudioTrackPolicy = defaultSeedAudioTrackPolicy
					}
				}

				groupColumn := m.store.GroupColumn()
				updateSQL := fmt.Sprintf(`
					UPDATE sites
					SET site = ?,
						nickname = ?,
						base_url = ?,
						special_tracker_domain = ?,
						%s = ?,
						description = ?,
						passkey = ?,
						migration = ?,
						speed_limit = ?,
						ratio_threshold = ?,
						seed_speed_limit = ?,
						audio_track_policy = ?
					WHERE id = ?
				`, groupColumn)

				if err := tx.Exec(
					updateSQL,
					site,
					nickname,
					baseURL,
					nullIfEmpty(jsonSpecial),
					nullIfEmpty(jsonGroup),
					nullIfEmpty(finalDescription),
					nullIfEmpty(finalPasskey),
					jsonMigration,
					finalSpeedLimit,
					finalRatio,
					finalSeedSpeed,
					finalAudioTrackPolicy,
					matched.ID,
				).Error; err != nil {
					return fmt.Errorf("更新站点失败 site=%s err=%w", site, err)
				}
				matched.Site = site
				matched.Nickname = nickname
				matched.BaseURL = baseURL
				matched.Description = finalDescription
				matched.SpeedLimit = finalSpeedLimit
				matched.Passkey = finalPasskey
				matched.RatioThreshold = finalRatio
				matched.SeedSpeedLimit = finalSeedSpeed
				matched.AudioTrackPolicy = finalAudioTrackPolicy
				registerSiteIndex(index, matched)
				updated++
				continue
			}

			groupColumn := m.store.GroupColumn()
			insertSQL := fmt.Sprintf(`
				INSERT INTO sites (
					site, nickname, base_url, special_tracker_domain, %s,
					description, passkey, migration, speed_limit, ratio_threshold, seed_speed_limit, audio_track_policy,
					forbidden_transfer_sites, dupe_check_enabled, dupe_size_tolerance_bytes, dupe_rules
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, groupColumn)

			ratio := jsonRatioThreshold
			if ratio <= 0 {
				ratio = 3.0
			}
			seedSpeed := jsonSeedSpeed
			if seedSpeed < 0 {
				seedSpeed = 5
			}
			audioTrackPolicy := jsonAudioTrackPolicy
			if audioTrackPolicy < 1 || audioTrackPolicy > 3 {
				audioTrackPolicy = defaultSeedAudioTrackPolicy
			}

			// 禁转名单：JSON 未写该键 → NULL（未配置）；写了空数组 → "[]"（明确为空）。
			var forbiddenTransferCell any
			if item.ForbiddenTransferSites != nil {
				forbiddenTransferCell = encodeSiteStringList(*item.ForbiddenTransferSites)
			}

			dupeCheckEnabled := 0
			if item.DupeCheckEnabled != nil && *item.DupeCheckEnabled {
				dupeCheckEnabled = 1
			}

			dupeTolerance := defaultSeedDupeSizeToleranceBytes
			if item.DupeSizeToleranceBytes != nil && *item.DupeSizeToleranceBytes >= 0 {
				dupeTolerance = *item.DupeSizeToleranceBytes
			}

			dupeRules := seedDupeRulesText(item.DupeRules)

			if err := tx.Exec(
				insertSQL,
				site,
				nickname,
				baseURL,
				nullIfEmpty(jsonSpecial),
				nullIfEmpty(jsonGroup),
				nullIfEmpty(jsonDesc),
				nullIfEmpty(jsonPasskey),
				jsonMigration,
				jsonSpeedLimit,
				ratio,
				seedSpeed,
				audioTrackPolicy,
				forbiddenTransferCell,
				dupeCheckEnabled,
				dupeTolerance,
				nullIfEmpty(dupeRules),
			).Error; err != nil {
				return fmt.Errorf("新增站点失败 site=%s err=%w", site, err)
			}
			inserted := existingSiteRow{}
			if err := tx.Raw(
				"SELECT id, site, nickname, base_url, speed_limit, passkey, ratio_threshold, seed_speed_limit, audio_track_policy FROM sites WHERE site = ? ORDER BY id DESC LIMIT 1",
				site,
			).Scan(&inserted).Error; err == nil && inserted.ID > 0 {
				registerSiteIndex(index, inserted)
			}
			added++
		}

		logx.Infof(schemaLogModule, "站点同步完成 updated=%d added=%d path=%s", updated, added, path)
		return nil
	})
}

// seedDupeRulesText 把 sites_data.json 里的 dupe_rules 归一成写库用的紧凑 JSON 文本。
// 参数/返回：value 为 JSON 原始片段（可能是对象、JSON 字符串或缺失）；返回规则表文本，无效时返回空串。
// 说明：先在 JSON 层面解出任意形状，再交给 encodeSiteDupeRules 走同一套归一逻辑，
// 避免种子文件与前端提交两条链路出现不同的键/维度清洗口径。
// 副作用：无。
func seedDupeRulesText(value json.RawMessage) string {
	if len(bytes.TrimSpace(value)) == 0 {
		return ""
	}
	var parsed any
	if err := json.Unmarshal(value, &parsed); err != nil {
		return ""
	}
	return encodeSiteDupeRules(parsed)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefInt(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}

func derefFloat(value *float64, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return *value
}

func nullIfEmpty(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.TrimSpace(value)
}

func registerSiteIndex(index map[string]existingSiteRow, row existingSiteRow) {
	if site := strings.TrimSpace(row.Site); site != "" {
		index[site] = row
	}
	if nickname := strings.TrimSpace(row.Nickname); nickname != "" {
		index[nickname] = row
	}
	if baseURL := strings.TrimSpace(row.BaseURL); baseURL != "" {
		index[baseURL] = row
	}
}
