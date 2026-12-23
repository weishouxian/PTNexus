package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/repository"
	publishdupe "github.com/pt-nexus/server/internal/service/publish/dupe"
	"github.com/pt-nexus/server/internal/service/sitehealth"
)

type SitesHandler struct {
	repo            *repository.SiteRepository
	alertRepo       *repository.SiteAlertRepository
	novahdApplyRepo *repository.NovaHDApplyRepository
	health          *sitehealth.Service
}

var specialPublisherSiteCodes = map[string]struct{}{
	"zhuque": {},
	"rousi":  {},
	"ptlgs":  {},
}

func NewSitesHandler(repo *repository.SiteRepository) *SitesHandler {
	return &SitesHandler{repo: repo}
}

// SetSiteHealth 注入站点健康检测依赖（提醒仓库 + 检测服务），供定时检测与提醒接口使用。
func (h *SitesHandler) SetSiteHealth(alertRepo *repository.SiteAlertRepository, health *sitehealth.Service) {
	h.alertRepo = alertRepo
	h.health = health
}

// SetNovaHDApplyRepo 注入 NovaHD 外转导入成功记录仓库，用于导入时跳过重复数据。
func (h *SitesHandler) SetNovaHDApplyRepo(repo *repository.NovaHDApplyRepository) {
	h.novahdApplyRepo = repo
}

func (h *SitesHandler) SitesList(c *gin.Context) {
	sourceSites, targetSites, err := h.repo.ListSourceAndTargetSites()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取站点列表失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"source_sites": sourceSites, "target_sites": targetSites})
}

func (h *SitesHandler) Sites(c *gin.Context) {
	filterBy := c.DefaultQuery("filter_by_torrents", "all")
	sites, err := h.repo.ListSites(filterBy)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取站点列表失败"})
		return
	}
	// 逐站点标注是否实现了 dupe 查重能力（同 SitesStatus 标注 uses_public_publisher 的做法）。
	// 判据是站点 YAML 的 dupe_check.enabled —— 前端据此决定「Dupe 设置」入口与 Dupe 列，
	// 不必再维护一份硬编码站点清单，避免新增站点时漏改前端。
	for _, site := range sites {
		site["dupe_supported"] = publishdupe.SiteSupportsDupe(toString(site["site"], ""))
	}
	c.JSON(http.StatusOK, sites)
}

// DupeOptions 返回站点 dupe 规则的可选项：可配置的媒介清单与可用判定维度。
// 参数/返回：query 参数 site 为站点标识；返回 {"success":true,"options":{...}}。
// 说明：媒介清单来自站点 YAML 的 mappings.medium（与发布时写进 standardized_params.medium 的键同源），
// 维度支持情况取自 dupe_check.param_templates —— 前端据此把站点不支持的维度置灰。
// 副作用：加载站点配置与反向映射表。
func (h *SitesHandler) DupeOptions(c *gin.Context) {
	siteCode := strings.TrimSpace(c.Query("site"))
	if siteCode == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点标识。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "options": publishdupe.BuildSiteDupeOptions(siteCode)})
}

// DupeSearchURL 构造「查重跳转」用的站内搜索地址。
// 参数/返回：query 参数 site / base_url / title / douban_id / imdb_id；
// 返回 {"success":true,"urls":[{"label","url"},...]}。
// 说明：与 dupe 校验共用同一套检索计划（豆瓣优先、IMDb 次之、标题兜底），
// 前端点击「查重」标记后跳转到这些 URL 之一，让用户去站内核对是否重复。
// 副作用：只读（加载站点配置，有缓存）。
func (h *SitesHandler) DupeSearchURL(c *gin.Context) {
	siteCode := strings.TrimSpace(c.Query("site"))
	if siteCode == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点标识。"})
		return
	}
	query := publishdupe.Query{
		BaseURL:  strings.TrimSpace(c.Query("base_url")),
		DoubanID: strings.TrimSpace(c.Query("douban_id")),
		IMDbID:   strings.TrimSpace(c.Query("imdb_id")),
		Title:    strings.TrimSpace(c.Query("title")),
	}
	urls := publishdupe.BuildDupeSearchURLs(siteCode, query)
	if len(urls) == 0 {
		c.JSON(http.StatusOK, gin.H{"success": true, "urls": []publishdupe.DupeSearchURLEntry{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "urls": urls})
}

func (h *SitesHandler) UpdateSite(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	rawID, exists := payload["id"]
	if !exists || rawID == nil || isFalsyID(rawID) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	updated, err := h.repo.UpdateSiteDetails(payload)
	if err != nil {
		// 数据库/参数错误要如实回报，不能与「站点不存在」混成同一条提示，
		// 否则真实原因（如列缺失、SQL 语法错误）会被这条 404 文案掩盖。
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("更新站点信息失败: %v", err)})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("未找到站点ID '%v'。", rawID)})
		return
	}
	nickname := pythonLikeString(payload["nickname"])
	c.JSON(http.StatusOK, gin.H{"success": true, "message": fmt.Sprintf("站点 '%s' 的信息已成功更新。", nickname)})
}

// SiteDetail 返回单个站点的完整配置，供「站点数据」页的就地编辑弹窗回填。
// 参数/返回：query 参数 site 为站点标识（代码优先，兼容昵称）；返回 {"success":true,"site":{...}}。
// 失败场景：缺少标识 → 400；站点不存在 → 404。
// 副作用：无。
func (h *SitesHandler) SiteDetail(c *gin.Context) {
	code := strings.TrimSpace(c.Query("site"))
	if code == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点标识。"})
		return
	}
	site, err := h.repo.GetSiteDetail(code)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("读取站点配置失败: %v", err)})
		return
	}
	if site == nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("未找到站点 '%s'。", code)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "site": site})
}

// PatchSite 只更新请求里出现的字段（站点数据页「编辑站点」弹窗调用）。
// 参数/返回：请求体需含 site 与至少一个可编辑字段；返回 {"success":true}。
// 与 UpdateSite 的区别：不做全量覆盖 —— 弹窗没提交的 Dupe 规则、标签、禁转名单等原样保留。
// 失败场景：请求体非法 / 缺少站点标识 / 无可更新字段 → 400；站点不存在 → 404。
// 副作用：更新 sites 表对应行的白名单列。
func (h *SitesHandler) PatchSite(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求体必须是 JSON 对象。"})
		return
	}
	code := strings.TrimSpace(toString(payload["site"], ""))
	if code == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点标识。"})
		return
	}
	updated, err := h.repo.PatchSiteDetails(code, payload)
	if errors.Is(err, repository.ErrNoPatchField) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "没有可更新的字段。"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("更新站点配置失败: %v", err)})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("未找到站点 '%s'。", code)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "站点配置已更新。"})
}

// UpdateSiteDupe 只更新站点的 dupe 查重配置（开关 / 体积容差 / 按媒介规则）。
// 参数/返回：请求体需含 id 与 dupe 相关字段；返回 {"success":true}。
// 说明：与全量更新分开，避免 dupe 弹窗把站点的其它字段覆盖成空值。
// 副作用：更新 sites 表的 dupe 相关列。
func (h *SitesHandler) UpdateSiteDupe(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	rawID, exists := payload["id"]
	if !exists || rawID == nil || isFalsyID(rawID) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	updated, err := h.repo.UpdateSiteDupeSettings(payload)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("保存 dupe 设置失败: %v", err)})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("未找到站点ID '%v'。", rawID)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Dupe 查重设置已保存。"})
}

func (h *SitesHandler) DeleteSite(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	rawID, exists := payload["id"]
	if !exists || rawID == nil || isFalsyID(rawID) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	siteID, err := parseInt64(rawID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("删除站点ID '%v' 失败。", rawID)})
		return
	}
	if siteID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点ID。"})
		return
	}
	deleted, err := h.repo.DeleteSite(siteID)
	if err == nil && deleted {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "站点已成功删除。"})
		return
	}
	c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("删除站点ID '%v' 失败。", rawID)})
}

func (h *SitesHandler) UpdateSiteCookie(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点昵称和 Cookie。"})
		return
	}
	nickname := strings.TrimSpace(toString(payload["nickname"], ""))
	rawCookie, exists := payload["cookie"]
	if !exists || rawCookie == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点昵称和 Cookie。"})
		return
	}
	cookie, ok := rawCookie.(string)
	if !ok {
		// Baseline expects a string; keep behavior simple here.
		cookie = fmt.Sprintf("%v", rawCookie)
	}
	cookie = strings.TrimSpace(cookie)
	if nickname == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须提供站点昵称和 Cookie。"})
		return
	}
	updated, err := h.repo.UpdateSiteCookie(nickname, cookie)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "服务器内部错误。"})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": fmt.Sprintf("未找到站点 '%s' 或更新失败。", nickname)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": fmt.Sprintf("站点 '%s' 的 Cookie 已成功更新。", nickname)})
}

// CheckSiteCookie 校验站点 Cookie（或 M-Team API 令牌）是否有效。
// 参数/返回：请求体可含 base_url、cookie 与 site（站点代码，用于识别非 NexusPHP 站点）；
// 缺省时按 id 从库读取。返回 {"success":true,"valid":bool,"reason":"...","user_id":"...","username":"..."}。
// 说明：M-Team 走 x-api-key 令牌通道（/member/profile），其余站点带 Cookie 访问首页判断登录态。
// 副作用：向目标站点发起一次 GET 请求，只读。
func (h *SitesHandler) CheckSiteCookie(c *gin.Context) {
	payload := map[string]any{}
	_ = c.ShouldBindJSON(&payload)

	baseURL := strings.TrimSpace(toString(payload["base_url"], ""))
	cookie := strings.TrimSpace(toString(payload["cookie"], ""))
	passkey := strings.TrimSpace(toString(payload["passkey"], ""))
	siteCode := strings.TrimSpace(toString(payload["site"], ""))

	// 未直接给 base_url/cookie 时，按站点 id 回读库里的配置，方便「列表页一键校验」。
	if (baseURL == "" || cookie == "") && !isFalsyID(payload["id"]) {
		site, lookupErr := h.repo.GetSiteForCookieCheck(payload["id"])
		if lookupErr == nil && site != nil {
			if baseURL == "" {
				baseURL = strings.TrimSpace(toString(site["base_url"], ""))
			}
			if cookie == "" {
				cookie = strings.TrimSpace(toString(site["cookie"], ""))
			}
			if passkey == "" {
				passkey = strings.TrimSpace(toString(site["passkey"], ""))
			}
			if siteCode == "" {
				siteCode = strings.TrimSpace(toString(site["site"], ""))
			}
		}
	}

	valid, reason, user, err := publishdupe.CheckCookie(baseURL, siteCode, cookie, passkey)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"valid":   false,
			"reason":  err.Error(),
			"message": fmt.Sprintf("Cookie 校验失败：%v", err),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"valid":    valid,
		"reason":   reason,
		"message":  reason,
		"user_id":  user.UserID,
		"username": user.Username,
	})
}

// CheckAllSitesCookie 一键检测所有站点 Cookie/Passkey 的有效性。
// 参数/返回：无入参；返回 {"success":true,"message":"..."}，检测结果异步写入站内提醒。
// 说明：触发 sitehealth 服务立即跑一次全量检测，不阻塞等待完成。
// 副作用：触发后台检测任务（对每个站点发起请求）。
func (h *SitesHandler) CheckAllSitesCookie(c *gin.Context) {
	if h.health == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "站点健康检测服务未初始化"})
		return
	}
	h.health.TriggerCheck()
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "已触发全量检测，结果稍后写入站内提醒"})
}

// SiteAlerts 返回站内站点提醒列表（含未读数量）。
// 参数/返回：query 参数 limit 限制条数（默认 100）；返回 {"success":true,"alerts":[...],"unread":N}。
// 副作用：只读。
func (h *SitesHandler) SiteAlerts(c *gin.Context) {
	if h.alertRepo == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "alerts": []any{}, "unread": 0})
		return
	}
	limit := 100
	if v, err := strconv.Atoi(c.DefaultQuery("limit", "100")); err == nil && v > 0 {
		limit = v
	}
	alerts, err := h.alertRepo.ListRecent(limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "获取提醒列表失败"})
		return
	}
	unread, _ := h.alertRepo.UnreadCount()
	c.JSON(http.StatusOK, gin.H{"success": true, "alerts": alerts, "unread": unread})
}

// MarkSiteAlertsRead 将全部站点提醒标记为已读。
// 参数/返回：无入参；返回 {"success":true}。
// 副作用：更新 site_alerts 表的 read 标记。
func (h *SitesHandler) MarkSiteAlertsRead(c *gin.Context) {
	if h.alertRepo == nil {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	if err := h.alertRepo.MarkAllRead(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "标记已读失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ClearSiteAlerts 清空全部站点提醒（物理删除）。
// 参数/返回：无入参；返回 {"success":true}。
// 副作用：删除 site_alerts 表全部记录。
func (h *SitesHandler) ClearSiteAlerts(c *gin.Context) {
	if h.alertRepo == nil {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	if err := h.alertRepo.ClearAll(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "清空提醒失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *SitesHandler) SitesStatus(c *gin.Context) {
	status, err := h.repo.SitesStatus()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取站点状态失败"})
		return
	}
	for _, siteStatus := range status {
		siteCode := strings.TrimSpace(toString(siteStatus["site"], ""))
		siteStatus["uses_public_publisher"] = h.usesPublicPublisher(siteCode)
	}
	c.JSON(http.StatusOK, status)
}

// ExportSites 导出全部站点配置，供备份或换机迁移使用。
// 参数/返回：无入参；返回 {"type":"ptnexus.sites","version":1,... ,"sites":[...]}。
// 说明：导出内容包含 Cookie / Passkey 等凭据，前端会先提示用户妥善保管再下载。
// 副作用：只读。
func (h *SitesHandler) ExportSites(c *gin.Context) {
	sites, err := h.repo.ExportSites()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("导出站点失败: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"type":        "ptnexus.sites",
		"version":     1,
		"exported_at": time.Now().Format(time.RFC3339),
		"count":       len(sites),
		"sites":       sites,
	})
}

// ImportSites 导入站点配置，按站点标识匹配已存在站点，且只填充「未配置」的字段（不新增站点）。
// 说明：Cookie 与 Passkey 作为一组凭据，库里任意一个有值就整组保留，不做单个字段补空。
// 参数/返回：请求体 {"sites":[...]}；兼容直接传数组。返回导入统计。
// 失败场景：请求体解析失败、数据库读写失败返回错误；单条写入失败计入结果里的 failed。
// 副作用：按需 UPDATE sites 表。
func (h *SitesHandler) ImportSites(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "导入文件内容无法解析。"})
		return
	}
	rawItems, ok := payload["sites"].([]any)
	if !ok || len(rawItems) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "导入文件里没有站点数据（缺少 sites 数组）。"})
		return
	}
	items := make([]map[string]any, 0, len(rawItems))
	for _, raw := range rawItems {
		if item, ok := raw.(map[string]any); ok {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "导入文件里没有可用的站点数据。"})
		return
	}
	result, err := h.repo.ImportSites(items)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("导入站点失败: %v", err)})
		return
	}
	result["success"] = true
	result["message"] = fmt.Sprintf("导入完成：更新 %v 个站点，%v 个无需变更。", result["updated"], result["unchanged"])
	c.JSON(http.StatusOK, result)
}

// BatchUpdateSiteTags 批量给勾选的站点打标签。
// 参数/返回：请求体 {"ids":[1,2],"tags":["电影"],"mode":"add|remove|replace"}；
// mode=add 追加、remove 移除、replace 整组覆盖（tags 传空数组即清空该批站点的标签）。
// 返回 {"success":true,"matched":N,"changed":M,...}。
// 说明：只改 sites.tags，不触碰 Cookie / Passkey / dupe 规则等其它字段，避免批量操作误伤已配好的配置。
// 失败场景：缺 ids、模式非法、缺标签回 400；数据库读写失败回 500。
// 副作用：按模式改写 sites.tags。
func (h *SitesHandler) BatchUpdateSiteTags(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "缺少必要参数。"})
		return
	}
	rawIDs, ok := payload["ids"].([]any)
	if !ok || len(rawIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请先勾选要操作的站点。"})
		return
	}
	siteIDs := make([]int64, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := parseInt64(raw)
		if err != nil || id <= 0 {
			continue
		}
		siteIDs = append(siteIDs, id)
	}
	if len(siteIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "未找到有效的站点ID。"})
		return
	}
	mode := strings.TrimSpace(toString(payload["mode"], repository.SiteTagModeAdd))
	matched, changed, err := h.repo.BatchUpdateSiteTags(siteIDs, payload["tags"], mode)
	if err != nil {
		var invalid *repository.SiteTagBatchError
		if errors.As(err, &invalid) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": invalid.Message})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": fmt.Sprintf("批量修改站点标签失败: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"matched": matched,
		"changed": changed,
		"message": fmt.Sprintf("已处理 %d 个站点，其中 %d 个站点的标签有变化。", matched, changed),
	})
}

func (h *SitesHandler) usesPublicPublisher(siteCode string) bool {
	normalizedCode := strings.ToLower(strings.TrimSpace(siteCode))
	if normalizedCode == "" {
		return false
	}
	_, isSpecialPublisher := specialPublisherSiteCodes[normalizedCode]
	return !isSpecialPublisher
}

func (h *SitesHandler) UpdateSitesOrder(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}
	rawIDs, ok := payload["ids"].([]any)
	if !ok || len(rawIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须提供站点ID列表"})
		return
	}
	siteIDs := make([]int64, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := parseInt64(raw)
		if err != nil || id <= 0 {
			continue
		}
		siteIDs = append(siteIDs, id)
	}
	if len(siteIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未找到有效的站点ID"})
		return
	}
	updated, err := h.repo.UpdateSitesSortOrder(siteIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新排序失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": fmt.Sprintf("已更新 %d 个站点的排序", updated)})
}

func (h *SitesHandler) SetNotExist(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}
	torrentName := strings.TrimSpace(toString(payload["torrent_name"], ""))
	siteName := strings.TrimSpace(toString(payload["site_name"], ""))
	if torrentName == "" || siteName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}
	updated, err := h.repo.SetTorrentSiteNotExist(torrentName, siteName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "设置站点状态失败"})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"error": "未找到匹配的记录"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "站点状态已成功设置为不存在"})
}

func (h *SitesHandler) UpdateComment(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}
	torrentName := strings.TrimSpace(toString(payload["torrent_name"], ""))
	siteName := strings.TrimSpace(toString(payload["site_name"], ""))
	comment := strings.TrimSpace(toString(payload["comment"], ""))
	if torrentName == "" || siteName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}
	if comment == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "详情页链接或ID不能为空"})
		return
	}
	updated, err := h.repo.UpdateTorrentComment(torrentName, siteName, comment)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新详情页链接失败"})
		return
	}
	if !updated {
		c.JSON(http.StatusNotFound, gin.H{"error": "未找到匹配的记录"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "详情页链接已成功更新", "success": true})
}

func parseInt64(value any) (int64, error) {
	switch typed := value.(type) {
	case float64:
		return int64(typed), nil
	case float32:
		return int64(typed), nil
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	default:
		return 0, strconv.ErrSyntax
	}
}

func isFalsyID(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case float64:
		return typed == 0
	case float32:
		return typed == 0
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case string:
		return strings.TrimSpace(typed) == ""
	default:
		return false
	}
}

func pythonLikeString(value any) string {
	if value == nil {
		return "None"
	}
	if typed, ok := value.(string); ok {
		return typed
	}
	return fmt.Sprintf("%v", value)
}

func toString(value any, fallback string) string {
	if typed, ok := value.(string); ok {
		return typed
	}
	return fallback
}
