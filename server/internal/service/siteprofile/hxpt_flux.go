package siteprofile

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现好学（hxpt）在 FluxTorrent 引擎下的账号数据适配。
//
// 2026-11 起好学由 NexusPHP 整体迁到 FluxTorrent（Rust + Next.js），旧口径全部作废：
//   - 网页侧只剩 SPA 壳，userdetails.php / faq.php 都不再是 HTML 表格；
//   - `/api/v1/me` 仍是网页会话鉴权（Cookie 里的 flux_token 是 JWT，有有效期），
//     过期后整站数据抓不到，且该端点不认开放 API Token；
//   - 账号数据改由兼容层 `/api/v1/compat/nexusphp/user.json` 按 NP userdetails 口径下发，
//     用开放 API Token（不过期）鉴权 —— 资料抓取走这条路，不受网页登录态过期影响；
//   - 等级门槛由 `/api/v1/open/me/classes` 动态下发（上传量 / 做种小时 / 账龄 / 完成下载数四维）。
//
// 兼容层的字段语义有两处与通用别名相反/缺失，必须单独修正（见 hxptApplyProfile）：
//   - `seedbonus` 是**魔力值**，`seedingPoints` / `seed_points` 才是**做种积分**；
//   - `join_at` 是 RFC3339，别名表里没有该拼写，注册周数会算不出来。

// hxptAPIToken 归一化好学开放 API Token。
// 用户常把站点「开放API」页整行（含 `Token ` 前缀）粘进来，这里统一剥掉。
func hxptAPIToken(target SiteTarget) string {
	token := strings.TrimSpace(firstNonEmpty(target.Passkey, target.Cookie))
	for _, prefix := range []string{"Token ", "token ", "Bearer ", "bearer "} {
		token = strings.TrimSpace(strings.TrimPrefix(token, prefix))
	}
	return token
}

// hxptApplyProfile 修正通用别名在好学兼容层上的三处偏差。
// 参数/返回：profile 为已填充的解析结果；root 为 user.json 的响应根（{code,message,data}）。
// 失败场景：无（字段缺失时原样返回，不编造值）。
// 副作用：修改 profile。
func hxptApplyProfile(profile *Profile, root any) {
	data := jsonObjectAt(root, "data")
	if data == nil {
		return
	}
	// 魔力值取 seedbonus，做种积分取 seedingPoints（老版本兼容层写作 seed_points）。
	if value, ok := sunnyNumber(data["seedbonus"]); ok {
		profile.Bonus = value
	}
	seedPoints := data["seedingPoints"]
	if seedPoints == nil {
		seedPoints = data["seed_points"]
	}
	if value, ok := sunnyNumber(seedPoints); ok {
		profile.SeedBonus = value
	}
	// 发种数：兼容层 2026-11-17 起下发 uploads（本人名下种子数）。
	if value, ok := sunnyNumber(data["uploads"]); ok {
		profile.Uploads = int64(value)
	}
	// 注册时间是 RFC3339（2025-08-05T00:46:24+00:00），统一成库里的日期格式。
	if text, ok := data["join_at"].(string); ok {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(text)); err == nil {
			profile.JoinDate = parsed.In(repository.DatabaseTimeZone).Format("2006-01-02 15:04:05")
		}
	}
}

// hxptClassRule 是 `/api/v1/open/me/classes` 里 classes[] 的一项。
//
// 字段与站点后台 class_rules 一一对应：四个门槛维度 + has_rule（是否靠做种量升级）+
// demotable（是否可被降级）。贵宾 / 养老组这类 has_rule=false 的组不能靠做种量升上去，
// 归入 Special 由前端默认隐藏。
type hxptClassRule struct {
	ID                  int     `json:"id"`
	Name                string  `json:"name"`
	HasRule             bool    `json:"has_rule"`
	Demotable           bool    `json:"demotable"`
	MinUploaded         float64 `json:"min_uploaded"`
	MinDownloadCount    float64 `json:"min_download_count"`
	MinSeedHours        float64 `json:"min_seed_hours"`
	MinAccountAgeDays   float64 `json:"min_account_age_days"`
	MinAccountAgeMonths float64 `json:"min_account_age_months"`
}

// hxptStaffClass 是 staff_classes[] 的一项（发布员 / 版主 / 站长等管理组）。
type hxptStaffClass struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// fetchHxptLevels 拉取好学动态等级表。
//
// 返回的等级名与 user.json 的 class_name 同源（站点 user_classes 表），前端据此算「下一等级」；
// 门槛文本按前端 levelRequirements.ts 能解析的写法拼（上传量 / 做种时间 / 注册 N 天 / 完成下载数）。
// 失败场景：网络错误、接口非 2xx、响应结构变化 —— 返回 nil，由调用方退回单条当前等级。
// 副作用：发起一次 GET 请求。
func fetchHxptLevels(ctx context.Context, base string, headers map[string]string) []UserLevel {
	root, err := requestJSON(ctx, http.MethodGet, base+"/api/v1/open/me/classes", headers)
	if err != nil {
		return nil
	}
	data := jsonObjectAt(root, "data")
	if data == nil {
		return nil
	}
	rules := decodeHxptClassRules(data["classes"])
	if len(rules) == 0 {
		return nil
	}

	levels := make([]UserLevel, 0, len(rules)+8)
	for _, rule := range rules {
		levels = append(levels, UserLevel{
			Name:         rule.Name,
			Order:        len(levels),
			Requirements: hxptRequirementsText(rule),
			// 贵宾 / 养老组没有升级规则，不属于做种量阶梯，前端默认隐藏。
			Special: !rule.HasRule,
		})
	}
	// 管理组（发布员 / 版主 / 站长…）不参与做种量升级，排在末尾并标 Special，
	// 当前账号正好是这些组时前端只展示它自己那一行。
	staff := decodeHxptStaffClasses(data["staff_classes"])
	sort.SliceStable(staff, func(i, j int) bool { return staff[i].ID < staff[j].ID })
	for _, item := range staff {
		if strings.TrimSpace(item.Name) == "" {
			continue
		}
		levels = append(levels, UserLevel{
			Name:       item.Name,
			Order:      len(levels),
			Privileges: "站点管理组（不参与做种量升级）",
			Special:    true,
		})
	}
	if len(levels) == 0 {
		return nil
	}
	return levels
}

// decodeHxptClassRules 把接口里的 classes 数组转成结构体（字段类型不匹配的整项丢弃）。
//
// 不能直接用 json.Unmarshal 到 []hxptClassRule：站点把数值下发成数字或字符串两种形态都出现过，
// 这里按 map 逐项取，缺字段按 0 处理，避免一处类型变化把整张等级表判失败。
func decodeHxptClassRules(raw any) []hxptClassRule {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	rules := make([]hxptClassRule, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		rule := hxptClassRule{
			ID:                  int(jsonNumberValue(object["id"])),
			Name:                jsonStringValue(object["name"]),
			HasRule:             jsonBoolValue(object["has_rule"]),
			Demotable:           jsonBoolValue(object["demotable"]),
			MinUploaded:         jsonNumberValue(object["min_uploaded"]),
			MinDownloadCount:    jsonNumberValue(object["min_download_count"]),
			MinSeedHours:        jsonNumberValue(object["min_seed_hours"]),
			MinAccountAgeDays:   jsonNumberValue(object["min_account_age_days"]),
			MinAccountAgeMonths: jsonNumberValue(object["min_account_age_months"]),
		}
		if strings.TrimSpace(rule.Name) == "" {
			continue
		}
		rules = append(rules, rule)
	}
	return rules
}

// decodeHxptStaffClasses 把 staff_classes 数组转成结构体。
func decodeHxptStaffClasses(raw any) []hxptStaffClass {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]hxptStaffClass, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, hxptStaffClass{
			ID:   int(jsonNumberValue(object["id"])),
			Name: jsonStringValue(object["name"]),
		})
	}
	return out
}

// hxptRequirementsText 把 class_rules 的四维门槛拼成前端可解析的文本。
//
// 写法与前端 levelRequirements.ts 的指标正则对齐：
//   - 「上传量 50 GiB」→ uploaded；
//   - 「做种时间 240 小时」→ 不命中做种数（做种数正则要求「做种」后直接跟数字）；
//   - 「注册 28 天」→ join_days；
//   - 「完成下载数 241 个」→ 不命中下载量（下载量正则要求「下载」后跟量/数字）。
//
// 全为 0 的等级（Peasant / User）返回空串，前端按「无门槛」处理。
func hxptRequirementsText(rule hxptClassRule) string {
	parts := make([]string, 0, 4)
	if rule.MinUploaded > 0 {
		parts = append(parts, "上传量 "+formatGiB(rule.MinUploaded))
	}
	if rule.MinSeedHours > 0 {
		parts = append(parts, fmt.Sprintf("做种时间 %s 小时", trimFloat(rule.MinSeedHours)))
	}
	if rule.MinDownloadCount > 0 {
		parts = append(parts, fmt.Sprintf("完成下载数 %s 个", trimFloat(rule.MinDownloadCount)))
	}
	ageDays := rule.MinAccountAgeDays
	if ageDays <= 0 && rule.MinAccountAgeMonths > 0 {
		ageDays = rule.MinAccountAgeMonths * 30
	}
	if ageDays > 0 {
		parts = append(parts, fmt.Sprintf("注册 %s 天", trimFloat(ageDays)))
	}
	return strings.Join(parts, "；")
}

// formatGiB 把字节数写成 GiB/TiB（前端 parseRequirementNumber 认 i 后缀）。
func formatGiB(bytes float64) string {
	if bytes <= 0 {
		return ""
	}
	const gib = 1024 * 1024 * 1024
	const tib = gib * 1024
	if bytes >= tib {
		return trimFloat(roundTo(bytes/tib, 2)) + " TiB"
	}
	return trimFloat(roundTo(bytes/gib, 2)) + " GiB"
}

// roundTo 保留固定小数位（避免浮点尾差里出现 49.999999999）。
func roundTo(value float64, digits int) float64 {
	scale := 1.0
	for index := 0; index < digits; index++ {
		scale *= 10
	}
	return float64(int64(value*scale+0.5)) / scale
}

// trimFloat 去掉浮点数的无意义尾零（240 而不是 240.00）。
func trimFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// jsonStringValue 取 JSON 字符串值；非字符串返回空串。
func jsonStringValue(value any) string {
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}

// jsonNumberValue 取 JSON 数值（兼容数字与数字字符串）；取不到返回 0。
func jsonNumberValue(value any) float64 {
	if number, ok := sunnyNumber(value); ok {
		return number
	}
	return 0
}

// jsonBoolValue 取 JSON 布尔值（兼容 "true"/"1" 这类字符串写法）。
func jsonBoolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		trimmed := strings.TrimSpace(strings.ToLower(typed))
		return trimmed == "true" || trimmed == "1"
	case float64:
		return typed != 0
	default:
		return false
	}
}
