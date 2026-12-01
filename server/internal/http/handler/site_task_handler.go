package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/sitetask"
)

// SiteTaskHandler 提供「自动领取任务」页的接口：
//   - 站点维度：任务快照列表、立即抓取并领取；
//   - 任务维度：计划列表、保存计划、立即执行单任务；
//   - 执行日志：分页查询。
type SiteTaskHandler struct {
	service *sitetask.Service
}

// NewSiteTaskHandler 创建自动领取任务接口处理器。
func NewSiteTaskHandler(service *sitetask.Service) *SiteTaskHandler {
	return &SiteTaskHandler{service: service}
}

// List 返回全部站点的任务快照（供「站点任务」列表）。
// 参数/返回：无请求参数；返回 {"success":true,"data":[...]}。
// 失败场景：查询失败返回 500。
// 副作用：无（只读）。
func (h *SiteTaskHandler) List(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": []any{}})
		return
	}
	rows, err := h.service.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "获取站点任务失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// Run 立即抓取指定站点的任务页并领取所有可领取任务（异步）。
// 参数/返回：body {"site":"hdsky"} 或 {"sites":["hdsky","hhanclub"]}；返回
// {"success":true,"data":{"started":N}}，前端随后轮询 List 看 running 与结果。
// 失败场景：没有指定站点（不默认跑全站，避免把全部站点同时领一遍）返回 400。
// 副作用：后台访问站点并写库。
func (h *SiteTaskHandler) Run(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "自动领取任务服务未初始化"})
		return
	}
	var payload struct {
		Site      string   `json:"site"`
		SiteCode  string   `json:"site_code"`
		Sites     []string `json:"sites"`
		SiteCodes []string `json:"site_codes"`
	}
	_ = c.ShouldBindJSON(&payload)
	codes := make([]string, 0, len(payload.Sites)+2)
	if single := strings.TrimSpace(firstNonEmptyString(payload.SiteCode, payload.Site)); single != "" {
		codes = append(codes, single)
	}
	codes = append(codes, payload.Sites...)
	codes = append(codes, payload.SiteCodes...)

	// ⚠️ body 解析失败或没写 site/sites 时不能回落成「全部站点」：
	// 那等于一次误请求就把所有站点同时领一遍，前端「全部抓取」是显式传列表的。
	if len(codes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "请指定要执行的站点（site 或 sites）",
		})
		return
	}

	started := h.service.RunNow(codes)
	if started == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "没有可执行的站点（未配置 Cookie 或已在执行中）",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "已开始执行", "data": gin.H{"started": started}})
}

// ListPlans 返回全部任务级自动领取计划（供「已设置任务」Tab）。
func (h *SiteTaskHandler) ListPlans(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": []any{}})
		return
	}
	rows, err := h.service.ListTaskPlans()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "获取任务计划失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// SavePlan 保存单个任务（站点 + 任务）的自动领取计划。
// 参数/返回：body {"site":"xingyunge","task_id":"5","task_name":"发种发种","enabled":true,
// "first_run_at":"2026-11-28 10:10:10","interval_value":1,"interval_unit":"day","delay_minutes":10,
// "run_now":false}；run_now=true 或 first_run_at 已到点（含 10 秒内）时保存后立即执行第 1 次。
// 失败场景：参数非法/站点无凭据返回 400，写库失败返回 500。
// 副作用：写入 site_task_configs 并重置执行轮次。
func (h *SiteTaskHandler) SavePlan(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "自动领取任务服务未初始化"})
		return
	}
	var payload sitetask.TaskPlanInput
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	row, err := h.service.SaveTaskPlan(payload)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "任务计划已保存", "data": row})
}

// DeletePlan 删除单个任务的自动领取计划。
// 参数/返回：query site / task_id；返回 {"success":true,"message":"已删除任务计划"}。
// 失败场景：缺少参数/计划不存在/站点正在执行返回 400。
// 副作用：删除 site_task_configs 一行（站点、任务与执行日志不受影响）。
func (h *SiteTaskHandler) DeletePlan(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "自动领取任务服务未初始化"})
		return
	}
	site := strings.TrimSpace(firstNonEmptyString(c.Query("site_code"), c.Query("site")))
	taskID := strings.TrimSpace(c.Query("task_id"))
	if site == "" || taskID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请指定站点与任务（site / task_id）"})
		return
	}
	if err := h.service.DeleteTaskPlan(site, taskID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "已删除任务计划"})
}

// RunPlan 立即执行单个任务（异步，不等结果）。
// 参数/返回：body {"site":"xingyunge","task_id":"5"}；返回 success。
// 失败场景：计划不存在/站点正在执行返回 400。
// 副作用：后台抓取任务页、领取并写日志。
func (h *SiteTaskHandler) RunPlan(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "自动领取任务服务未初始化"})
		return
	}
	var payload struct {
		Site     string `json:"site"`
		SiteCode string `json:"site_code"`
		TaskID   string `json:"task_id"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	site := strings.TrimSpace(firstNonEmptyString(payload.SiteCode, payload.Site))
	if site == "" || strings.TrimSpace(payload.TaskID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请指定站点与任务（site / task_id）"})
		return
	}
	if err := h.service.RunTaskNow(site, payload.TaskID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "已开始执行"})
}

// Logs 分页查询执行日志。
// 参数/返回：query site / task_id / status / keyword / from / to / page / page_size；
// 返回 {"success":true,"data":{"items":[...],"total":N,"page":1,"page_size":20}}。
// 失败场景：查询失败返回 500。
// 副作用：无（只读）。
func (h *SiteTaskHandler) Logs(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": repository.SiteTaskLogPage{Items: []repository.SiteTaskLog{}}})
		return
	}
	page, _ := strconv.Atoi(strings.TrimSpace(c.Query("page")))
	pageSize, _ := strconv.Atoi(strings.TrimSpace(c.Query("page_size")))
	result, err := h.service.ListLogs(repository.SiteTaskLogQuery{
		SiteCode: strings.TrimSpace(c.Query("site")),
		TaskID:   strings.TrimSpace(c.Query("task_id")),
		Status:   strings.TrimSpace(c.Query("status")),
		Keyword:  strings.TrimSpace(c.Query("keyword")),
		From:     normalizeQueryTime(c.Query("from")),
		To:       normalizeQueryTime(c.Query("to")),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "查询执行日志失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// ClearLogs 清空执行日志（按筛选条件；条件全空时清空整表）。
// 参数/返回：body site / task_id / status / keyword / from / to；
// 返回 {"success":true,"data":{"removed":N}}。
// 失败场景：删除失败返回 500。
// 副作用：删除 site_task_logs 行（不可恢复）。
func (h *SiteTaskHandler) ClearLogs(c *gin.Context) {
	var payload struct {
		SiteCode string `json:"site"`
		TaskID   string `json:"task_id"`
		Status   string `json:"status"`
		Keyword  string `json:"keyword"`
		From     string `json:"from"`
		To       string `json:"to"`
	}
	// 允许空 body（等价于「清空全部」）。
	_ = c.ShouldBindJSON(&payload)
	if h == nil || h.service == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"removed": 0}})
		return
	}
	removed, err := h.service.ClearLogs(repository.SiteTaskLogQuery{
		SiteCode: strings.TrimSpace(payload.SiteCode),
		TaskID:   strings.TrimSpace(payload.TaskID),
		Status:   strings.TrimSpace(payload.Status),
		Keyword:  strings.TrimSpace(payload.Keyword),
		From:     normalizeQueryTime(payload.From),
		To:       normalizeQueryTime(payload.To),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "清空执行日志失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"removed": removed}})
}

// normalizeQueryTime 把前端传来的时间（可能是 ISO 串或只到分钟）补齐成库里的定长格式。
// 参数/返回：原始字符串；返回 "YYYY-MM-DD HH:mm:ss"（无法识别时原样返回）。
// 失败场景：无。
// 副作用：无。
func normalizeQueryTime(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	value = strings.Replace(value, "T", " ", 1)
	if len(value) == 16 {
		value += ":00"
	}
	return value
}
