package config

import (
	"encoding/json"
	"os"
	"strings"
)

// SitesDataRow 是 sites_data.json 里单个站点的元数据（只声明本包需要的字段）。
//
// ⚠️ 该文件是「站点注册表」：站点身份、migration 角色、限速等都从这里同步进 sites 表。
// 这里额外读取 allow_episode_publish（分集发布的站点级开关），因为发布链路
// （service/publish/workflow）不能反向依赖 repository 包，而该开关需要在发布时实时查询。
//
// JSON 不支持注释，字段缺失一律按零值处理（allow_episode_publish 即 false）。
type SitesDataRow struct {
	Site      string `json:"site"`
	Nick      string `json:"nickname"`
	BaseURL   string `json:"base_url"`
	Allow     bool   `json:"allow_episode_publish"`
	Migration int    `json:"migration"`
	// AllowBackflow 允许「官组资源回传到本站」的白名单开关（sites_data.json:allow_official_backflow）。
	// 默认 false：官种站不接受自己官组的种子再发回本站（见 repository.IsTransferForbiddenByOfficialSite）。
	AllowBackflow bool `json:"allow_official_backflow"`
}

// SiteAllowsEpisodePublish 读取站点在 sites_data.json 中声明的分集发布开关。
// 参数/返回：siteCode 为站点标识（大小写不敏感，可传 site 或 nickname）；返回是否允许分集发布。
//
// 说明：
//  1. 分集发布只由站点级开关裁决，没有全局环境变量兜底；
//  2. 默认 false —— JSON 没写该字段即为「不允许分集发布」（fail-closed）；
//  3. 匹配顺序与 SyncSitesFromJSON 一致：先按 site（统一小写）匹配，再按 nickname（原样）匹配；
//  4. 读文件失败同样按 false 处理 —— 配置不可读时不得放行。
//
// 副作用：每次调用都会读一次 sites_data.json。该文件仅在发布时查询，
// 读取开销可忽略；这样修改 JSON 后无需重启服务即可生效。
func SiteAllowsEpisodePublish(siteCode string) bool {
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return false
	}
	rows, err := loadSitesDataRows()
	if err != nil {
		return false
	}
	for _, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.Site)) == strings.ToLower(code) {
			return row.Allow
		}
	}
	for _, row := range rows {
		if strings.TrimSpace(row.Nick) == code {
			return row.Allow
		}
	}
	return false
}

// SiteBaseURL 读取站点在 sites_data.json 中声明的域名（base_url，仅域名不含协议）。
// 参数/返回：siteCode 为站点标识（大小写不敏感，可传 site 或 nickname）；返回域名，未声明或读文件失败返回空串。
//
// 说明：base_url 是「源站域名」的唯一随包发布的来源——发布链路据此拼源站页面地址
// （例如图床防盗链时的 Referer 候选）。匹配顺序与 SiteAllowsEpisodePublish 一致。
// 副作用：每次调用读一次 sites_data.json（发布时才查，开销可忽略）。
func SiteBaseURL(siteCode string) string {
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return ""
	}
	rows, err := loadSitesDataRows()
	if err != nil {
		return ""
	}
	match := func(row SitesDataRow, key string) bool {
		return strings.EqualFold(strings.TrimSpace(key), code) && strings.TrimSpace(row.BaseURL) != ""
	}
	for _, row := range rows {
		if match(row, row.Site) {
			return strings.TrimSpace(row.BaseURL)
		}
	}
	for _, row := range rows {
		if match(row, row.Nick) {
			return strings.TrimSpace(row.BaseURL)
		}
	}
	return ""
}

// SiteAllowsOfficialBackflow 读取站点在 sites_data.json 中声明的「允许官种回传」开关。
// 参数/返回：siteCode 为站点标识（大小写不敏感，可传 site 或 nickname）；返回是否允许官组资源回传到本站。
//
// 说明：
//  1. 官种回传（把 LongWeb 这类官组资源发回 longpt）默认禁止，这是发布前的硬性规则，
//     不依赖站点自己的「禁转站点」黑名单；个别站点确实接受官组回传（补档/官组自转）时，
//     在该站点的 JSON 条目里写 "allow_official_backflow": true 才放行（fail-closed）；
//  2. 匹配顺序与 SiteAllowsEpisodePublish 一致：先按 site（统一小写），再按 nickname（原样）；
//  3. 读文件失败一律按 false 处理 —— 配置不可读时不得放行。
//
// 副作用：每次调用读一次 sites_data.json（仅发布/站点状态查询时用，修改 JSON 后无需重启）。
func SiteAllowsOfficialBackflow(siteCode string) bool {
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return false
	}
	rows, err := loadSitesDataRows()
	if err != nil {
		return false
	}
	lowered := strings.ToLower(code)
	for _, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.Site)) == lowered {
			return row.AllowBackflow
		}
	}
	for _, row := range rows {
		if strings.TrimSpace(row.Nick) == code {
			return row.AllowBackflow
		}
	}
	return false
}

// OfficialBackflowSiteSet 返回允许官种回传的站点标识集合（site 小写 + nickname 原文均入集合）。
// 参数/返回：无；返回集合，读文件失败时返回空集合（等价于全部禁止回传）。
//
// 说明：供站点列表这类批量场景一次读文件使用，避免逐站点重复解析 JSON；
// 单站判断请直接用 SiteAllowsOfficialBackflow。
// 副作用：读一次 sites_data.json。
func OfficialBackflowSiteSet() map[string]struct{} {
	result := map[string]struct{}{}
	rows, err := loadSitesDataRows()
	if err != nil {
		return result
	}
	for _, row := range rows {
		if !row.AllowBackflow {
			continue
		}
		if site := strings.ToLower(strings.TrimSpace(row.Site)); site != "" {
			result[site] = struct{}{}
		}
		if nick := strings.ToLower(strings.TrimSpace(row.Nick)); nick != "" {
			result[nick] = struct{}{}
		}
	}
	return result
}

// loadSitesDataRows 读取 sites_data.json 的全部站点条目。
// 参数/返回：无；返回站点条目列表与错误。
// 副作用：无（每次调用重新读文件，见上方说明）。
func loadSitesDataRows() ([]SitesDataRow, error) {
	paths := ResolveRuntimePaths()
	content, err := os.ReadFile(paths.SitesData)
	if err != nil {
		return nil, err
	}
	rows := make([]SitesDataRow, 0)
	if err := json.Unmarshal(content, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// IsSupportedSite 判断站点标识是否在站点注册表（sites_data.json）中声明。
// 参数/返回：siteCode 为站点标识（大小写不敏感）；返回是否受支持。
//
// 说明：
//  1. 这是「站点是否受本项目支持」的唯一判据——sites_data.json 是站点身份、
//     migration 角色、限速等元数据的唯一真源（启动时 SyncSitesFromJSON 据此同步进 sites 表）；
//  2. 匹配与 SyncSitesFromJSON / SiteAllowsEpisodePublish 一致：先按 site（统一小写）匹配，
//     再按 nickname 匹配（兼容传昵称）；
//  3. 读文件失败一律返回 false（fail-closed），不误判为受支持。
//
// 副作用：每次调用读一次 sites_data.json（同 SiteAllowsEpisodePublish）。
func IsSupportedSite(siteCode string) bool {
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return false
	}
	rows, err := loadSitesDataRows()
	if err != nil {
		return false
	}
	for _, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.Site)) == strings.ToLower(code) {
			return true
		}
	}
	for _, row := range rows {
		if strings.TrimSpace(row.Nick) == code {
			return true
		}
	}
	return false
}

// SiteIsActive 判断站点是否「参与发种/转种」——即 sites_data.json 中 migration ∈ {1,2,3}。
// 参数/返回：siteCode 为站点标识（大小写不敏感，可传 site 或 nickname）；返回是否参与。
//
// 说明：
//  1. 与前端「已有支持站点」筛选口径一致：migration=0 表示仅登记在册、不参与发种/转种，
//     这类站点不应纳入 Cookie 健康检测（用户不会给冷门站配凭据并期望被检测）；
//  2. 匹配顺序与 IsSupportedSite 一致：先按 site（统一小写），再按 nickname（原样）；
//  3. 读文件失败一律返回 false（fail-closed）。
//
// 副作用：每次调用读一次 sites_data.json。
func SiteIsActive(siteCode string) bool {
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return false
	}
	rows, err := loadSitesDataRows()
	if err != nil {
		return false
	}
	for _, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.Site)) == strings.ToLower(code) {
			return row.Migration == 1 || row.Migration == 2 || row.Migration == 3
		}
	}
	for _, row := range rows {
		if strings.TrimSpace(row.Nick) == code {
			return row.Migration == 1 || row.Migration == 2 || row.Migration == 3
		}
	}
	return false
}
