package siteprofile

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现肉丝（rousi.pro）在 PeerGo 平台下的账号数据适配。
//
// 肉丝 2026-08 起由 NexusPHP 升级为 PeerGo：网页是 React SPA，没有 userdetails.php / faq.php，
// 旧 NexusPHP 口径（PT-depiler 的 rousi 定义里还标着 isDead）全部作废，只能走 JSON API。
//
// 鉴权：会话 Cookie `__Host-peergo_session`（发种侧也是如此；站点另有 `/api/v1/me/api-key` 个人
// API Key 管理页，但未验证只读接口认不认该 Key）。只读接口只要 Cookie，写接口才额外要 X-CSRF-Token。
// 未登录时 `/api/v1/session` 回 204 空响应，其余接口回 401 problem+json。
//
// 账号数据分散在四个接口（都在 /api/v1 之下，字段名取自站点前端 bundle）：
//   - GET /api/v1/session            → user{id, username, display_name}，只给身份
//   - GET /api/v1/users/{username}   → 公开资料：credited_uploaded_bytes（有效上传）、
//     charged_downloaded_bytes（有效下载）、published_torrent_count（发种数）、joined_at、numeric_id
//   - GET /api/v1/me/economy         → magic_balance（魔力值）、online_seeding_count（在线做种数）、
//     progress{level, experience}、rules.levels[]（等级表：等级 / 所需经验 / 魔力加成 / 计数上限）
//   - GET /api/v1/me/tracker-activity → items[]，每项带 seeding_connections / leeching_connections /
//     total_size_bytes，用于补「下载中」与「保种体积」
//
// 注意两处口径：
//   - 站点对外展示的流量是**有效**口径（优惠结算后），即 credited_uploaded_bytes / charged_downloaded_bytes，
//     而不是 raw_* 原始量；分享率也按这两个值算。
//   - 会员资料接口对非本人只公开部分字段，流量 / 发种数属于「本人或管理员可见」，
//     用自己账号的 Cookie 抓自己的资料时字段齐全。

// rousiMemberPathPrefix / rousiEconomyPath / rousiTrackerActivityPath 是肉丝账号数据的接口路径。
const (
	rousiMemberPathPrefix      = "/api/v1/users/"
	rousiEconomyPath           = "/api/v1/me/economy"
	rousiTrackerActivityPath   = "/api/v1/me/tracker-activity"
	rousiLevelExperienceFormat = "经验值 %s"
)

// rousiApplyPeerGo 在通用别名解析之后，用肉丝的四个接口补全 Profile。
//
// 参数/返回：root 为 `/api/v1/session` 的响应根；profile 为已按通用别名填过的结果。
// 失败场景：会话里没有用户名时直接返回（保持通用解析结果）；单个补充接口失败不影响其余字段。
// 副作用：向站点发起最多 3 次 GET 请求；修改 profile。
func rousiApplyPeerGo(ctx context.Context, base string, headers map[string]string, root any, profile *Profile) {
	username := rousiUsername(root)
	if username == "" {
		return
	}

	// 会员资料：流量、发种数、注册时间、数字 ID。
	if memberRoot, err := requestJSON(ctx, http.MethodGet, base+rousiMemberPathPrefix+url.PathEscape(username), headers); err == nil {
		rousiApplyMember(profile, memberRoot)
	}
	// 经济面板：魔力值、在线做种数、当前等级与等级表。
	if economyRoot, err := requestJSON(ctx, http.MethodGet, base+rousiEconomyPath, headers); err == nil {
		rousiApplyEconomy(profile, economyRoot)
	}
	// 客户端活动：补「下载中」与保种体积（做种数优先用经济面板的 online_seeding_count）。
	if activityRoot, err := requestJSON(ctx, http.MethodGet, base+rousiTrackerActivityPath, headers); err == nil {
		rousiApplyTrackerActivity(profile, activityRoot)
	}
}

// rousiUsername 从 `/api/v1/session` 响应里取用户名。
func rousiUsername(root any) string {
	user := jsonObjectAt(root, "user")
	if user == nil {
		return ""
	}
	return strings.TrimSpace(jsonStringValue(user["username"]))
}

// rousiApplyMember 把 `/api/v1/users/{username}` 的公开资料写进 Profile。
// 字段：有效上传 / 有效下载 / 发种数 / 注册时间 / 数字 ID / 显示名。
func rousiApplyMember(profile *Profile, root any) {
	user := jsonObjectAt(root, "user")
	if user == nil {
		// 部分版本把资料直接放在根对象上，这里兜底。
		user, _ = root.(map[string]any)
	}
	if user == nil {
		return
	}
	if value, ok := sunnyNumber(user["credited_uploaded_bytes"]); ok && value > 0 {
		profile.Uploaded = int64(value)
	}
	if value, ok := sunnyNumber(user["charged_downloaded_bytes"]); ok && value > 0 {
		profile.Downloaded = int64(value)
	}
	if value, ok := sunnyNumber(user["published_torrent_count"]); ok {
		profile.Uploads = int64(value)
	}
	if value, ok := sunnyNumber(user["numeric_id"]); ok && value > 0 {
		profile.UserID = fmt.Sprintf("%d", int64(value))
	}
	if joinedAt := strings.TrimSpace(jsonStringValue(user["joined_at"])); joinedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, joinedAt); err == nil {
			profile.JoinDate = parsed.In(repository.DatabaseTimeZone).Format("2006-01-02 15:04:05")
		}
	}
}

// rousiApplyEconomy 把 `/api/v1/me/economy` 的概览写进 Profile：魔力值、在线做种数、等级表。
func rousiApplyEconomy(profile *Profile, root any) {
	data := jsonObjectAt(root, "data")
	if data == nil {
		data, _ = root.(map[string]any)
	}
	if data == nil {
		return
	}
	if value, ok := sunnyNumber(data["magic_balance"]); ok {
		profile.Bonus = value
	}
	if value, ok := sunnyNumber(data["online_seeding_count"]); ok {
		profile.Seeding = int64(value)
	}

	progress := jsonObjectAt(data, "progress")
	if progress != nil {
		if level := jsonNumberValue(progress["level"]); level > 0 {
			profile.UserClass = fmt.Sprintf("Lv.%d", int(level))
		}
	}
	rules := jsonObjectAt(data, "rules")
	if rules == nil {
		return
	}
	if levels := decodeRousiLevels(rules["levels"], rousiBaseTorrentLimit(rules)); len(levels) > 0 {
		profile.Levels = levels
	}
}

// rousiBaseTorrentLimit 读取做种奖励策略里的 base_linear_torrent_limit。
// 等级表只给每级的 seeding_count_bonus（增量），展示「做种计数上限」需要这个基数；取不到按 0 处理。
func rousiBaseTorrentLimit(rules map[string]any) float64 {
	seedingReward := jsonObjectAt(rules, "seeding_reward")
	if seedingReward == nil {
		return 0
	}
	return jsonNumberValue(seedingReward["base_linear_torrent_limit"])
}

// rousiLevelSpec 是 `/api/v1/me/economy` 里 rules.levels[] 的一项（PeerGo 经验等级）。
type rousiLevelSpec struct {
	Level             int
	MinimumExperience float64
	KarmaBonusBps     float64
	SeedingCountBonus float64
}

// decodeRousiLevels 把 rules.levels[] 解成等级表，并按等级升序返回。
// baseTorrentLimit 为做种计数上限的基数（等级只给增量）。
func decodeRousiLevels(raw any, baseTorrentLimit float64) []UserLevel {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	specs := make([]rousiLevelSpec, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		level := int(jsonNumberValue(object["level"]))
		if level <= 0 {
			continue
		}
		specs = append(specs, rousiLevelSpec{
			Level:             level,
			MinimumExperience: jsonNumberValue(object["minimum_experience"]),
			KarmaBonusBps:     jsonNumberValue(object["karma_bonus_bps"]),
			SeedingCountBonus: jsonNumberValue(object["seeding_count_bonus"]),
		})
	}
	if len(specs) == 0 {
		return nil
	}
	sort.SliceStable(specs, func(i, j int) bool { return specs[i].Level < specs[j].Level })

	levels := make([]UserLevel, 0, len(specs))
	for index, spec := range specs {
		level := UserLevel{
			Name:  fmt.Sprintf("Lv.%d", spec.Level),
			Order: index,
		}
		// 经验门槛：PeerGo 的等级只由经验决定（经验来自上传贡献 / 发布种子 / 签到 / 账号存续）。
		// 前端认不出「经验值」这个指标，会原样展示，正好当说明用。
		if spec.MinimumExperience > 0 {
			level.Requirements = fmt.Sprintf(rousiLevelExperienceFormat, trimFloat(roundTo(spec.MinimumExperience, 2)))
		}
		privileges := make([]string, 0, 2)
		if spec.KarmaBonusBps > 0 {
			privileges = append(privileges, fmt.Sprintf("魔力值 +%s%%", trimFloat(roundTo(spec.KarmaBonusBps/100, 2))))
		}
		if spec.SeedingCountBonus > 0 || baseTorrentLimit > 0 {
			privileges = append(privileges, fmt.Sprintf("做种计数上限 %s 个", trimFloat(roundTo(baseTorrentLimit+spec.SeedingCountBonus, 0))))
		}
		level.Privileges = strings.Join(privileges, "；")
		levels = append(levels, level)
	}
	return levels
}

// rousiApplyTrackerActivity 用 `/api/v1/me/tracker-activity` 补「下载中」与保种体积。
//
// 站点前端口径：items[] 里 seeding_connections > 0 的算做种，leeching_connections > 0 的算下载中，
// 保种体积是这些做种种子的 total_size_bytes 之和。列表被截断（truncated）时只取下载中，
// 体积与做种数不写，避免把部分和当成总量。
func rousiApplyTrackerActivity(profile *Profile, root any) {
	data := jsonObjectAt(root, "data")
	if data == nil {
		data, _ = root.(map[string]any)
	}
	if data == nil {
		return
	}
	items, ok := data["items"].([]any)
	if !ok || len(items) == 0 {
		return
	}
	seedingCount := int64(0)
	leechingCount := int64(0)
	seedingSize := int64(0)
	sized := 0
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if jsonNumberValue(object["seeding_connections"]) > 0 {
			seedingCount++
			if size, ok := sunnyNumber(object["total_size_bytes"]); ok {
				seedingSize += int64(size)
				sized++
			}
		}
		if jsonNumberValue(object["leeching_connections"]) > 0 {
			leechingCount++
		}
	}
	truncated := jsonBoolValue(data["truncated"])
	// 下载中只出现在活动列表里，截断也不影响「有没有在下载」这个判断（截断只会少不会多），
	// 但为避免把部分数量当总数，截断时只在原本为 0 的情况下填。
	if profile.Leeching == 0 && !truncated {
		profile.Leeching = leechingCount
	}
	// 做种数优先用经济面板的 online_seeding_count（站点统计口径），活动列表只兜底。
	if profile.Seeding == 0 && !truncated {
		profile.Seeding = seedingCount
	}
	if profile.SeedingSize == 0 && !truncated && sized > 0 {
		profile.SeedingSize = seedingSize
	}
}
