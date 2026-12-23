package migrate

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/repository"
)

// PublishLogs 分页查询发种日志（供前端"发种日志"页面使用）。
// 参数/返回：通过 querystring 提供 page/page_size/search/status/trigger/scene/queue_group_id/target_site/start_time/end_time 等；返回列表数据与分页信息。
// 失败场景：日志仓储未初始化或查询失败时返回 5xx。
// 副作用：无（只读）。
func (h *Handler) PublishLogs(c *gin.Context) {
	page := parsePositiveInt(c.Query("page"), 1)
	pageSize := parsePositiveInt(c.Query("page_size"), 20)
	if pageSize > 200 {
		pageSize = 200
	}

	query := parsePublishLogQuery(c)
	query.Page = page
	query.PageSize = pageSize

	result, status := h.service.ListPublishLogs(query)
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// PublishLogExport 按当前筛选条件导出发种日志为 CSV 文件。
// 参数/返回：querystring 与列表接口一致（忽略 page/page_size）；成功时返回 CSV 附件，失败时返回 JSON 错误。
// 失败场景：服务层错误返回对应状态码与错误消息。
// 副作用：无（只读）。
func (h *Handler) PublishLogExport(c *gin.Context) {
	query := parsePublishLogQuery(c)

	file, message, status := h.service.ExportPublishLogs(query)
	if status != http.StatusOK || file == nil {
		if status == 0 {
			status = http.StatusInternalServerError
		}
		c.JSON(status, gin.H{"success": false, "message": message})
		return
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="`+file.FileName+`"; filename*=UTF-8''`+url.QueryEscape(file.FileName))
	c.Header("X-Export-Count", strconv.Itoa(file.Count))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", file.Content)
}

// parsePublishLogQuery 从 querystring 解析发种日志筛选条件（列表与导出共用，保证两处口径一致）。
// 参数/返回：返回 PublishLogQuery（不含分页字段）；start_time/end_time 会按 2006-01-02 15:04:05 规范化。
// 失败场景：无（非法时间按未传处理，由服务层忽略该侧条件）。
// 副作用：无。
func parsePublishLogQuery(c *gin.Context) repository.PublishLogQuery {
	return repository.PublishLogQuery{
		Search:       strings.TrimSpace(c.Query("search")),
		Status:       strings.TrimSpace(c.Query("status")),
		Trigger:      strings.TrimSpace(c.Query("trigger")),
		Scene:        strings.TrimSpace(c.Query("scene")),
		QueueGroupID: strings.TrimSpace(c.Query("queue_group_id")),
		TargetSite:   strings.TrimSpace(c.Query("target_site")),
		SourceSite:   strings.TrimSpace(c.Query("source_site")),
		TorrentID:    strings.TrimSpace(c.Query("torrent_id")),
		StartTime:    normalizePublishLogTimeFilter(c.Query("start_time"), false),
		EndTime:      normalizePublishLogTimeFilter(c.Query("end_time"), true),

		AutoAddStatuses: parseAutoAddStatusFilter(c.Query("auto_add_status")),
	}
}

// normalizePublishLogTimeFilter 把时间筛选参数规范化为 YYYY-MM-DD HH:MM:SS。
// 参数/返回：raw 为前端传入的时间字符串；isEnd 为 true 表示结束时间；返回规范化的时间串，无法解析时返回空串（不筛选）。
// 失败场景：无（解析失败按空串处理）。
// 副作用：无。
//
// 支持三种输入：YYYY-MM-DD（按天补齐 00:00:00 / 23:59:59）、YYYY-MM-DD HH:MM:SS、RFC3339。
func normalizePublishLogTimeFilter(raw string, isEnd bool) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	layouts := []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"}
	for _, layout := range layouts {
		parsed, err := time.ParseInLocation(layout, trimmed, time.Local)
		if err != nil {
			continue
		}
		if layout == "2006-01-02" {
			if isEnd {
				parsed = parsed.Add(24*time.Hour - time.Second)
			}
		}
		return parsed.Format("2006-01-02 15:04:05")
	}
	return ""
}

// GetPublishLogByQueueTask 按队列任务 ID 查询其实际发种日志（供下载器发布进度页内联展示，不再跳转发种日志菜单）。
// 参数/返回：path 参数 id 为队列任务 ID；query 可选 queue_group_id / target_site 作为兜底匹配；返回日志数据或 4xx/5xx。
// 失败场景：id 非法返回 400；服务层错误返回 5xx。
// 副作用：无（只读）。
func (h *Handler) GetPublishLogByQueueTask(c *gin.Context) {
	id, parseErr := strconv.ParseInt(c.Param("id"), 10, 64)
	if parseErr != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的队列任务 ID"})
		return
	}
	groupID := strings.TrimSpace(c.Query("queue_group_id"))
	targetSite := strings.TrimSpace(c.Query("target_site"))
	result, status := h.service.GetPublishLogByQueueTask(id, groupID, targetSite)
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// BatchDeletePublishLogs 批量删除发种日志（含关联队列任务取消）。
// 参数/返回：请求体为 {"ids": [1, 2, 3]}；返回删除结果与状态码。
// 失败场景：请求体解析失败或 ids 为空返回 400；服务层错误返回 5xx。
// 副作用：取消关联 queued 队列任务；删除 publish_logs 记录。
func (h *Handler) BatchDeletePublishLogs(c *gin.Context) {
	var body struct {
		IDs []uint64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || len(body.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请提供要删除的日志 ID"})
		return
	}

	result, status := h.service.BatchDeletePublishLogs(body.IDs)
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// ClearPublishLogs 清空发种日志：删除除「待发布」「待补偿」之外的全部日志记录。
// 参数/返回：无请求体；返回删除结果与状态码。
// 失败场景：服务层错误返回 5xx。
// 副作用：删除终态日志记录；待发布的队列任务不受影响。
func (h *Handler) ClearPublishLogs(c *gin.Context) {
	result, status := h.service.ClearPublishLogs()
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// ReAddPublishLogToDownloader 对「已发布成功但添加到下载器失败」的记录重试添加。
// 参数/返回：请求体支持两种定位方式——{"id":1} 或 {"task_id":"...","target_site":"..."}，
// 另可带 downloader_id / save_path / url / publishURL；返回最新添加结果与状态码。
// 失败场景：请求体解析失败或定位参数缺失返回 400；服务层错误返回 4xx/5xx。
// 副作用：向下载器添加任务，命中日志行时回写其 auto_add_result。
func (h *Handler) ReAddPublishLogToDownloader(c *gin.Context) {
	var body struct {
		ID           uint64   `json:"id"`
		IDs          []uint64 `json:"ids"`
		TaskID       string   `json:"task_id"`
		TargetSite   string   `json:"target_site"`
		DownloaderID string   `json:"downloader_id"`
		SavePath     string   `json:"save_path"`
		URL          string   `json:"url"`
		PublishURL   string   `json:"publishURL"`
	}
	if err := c.ShouldBindJSON(&body); err != nil ||
		(body.ID == 0 && len(body.IDs) == 0 && (strings.TrimSpace(body.TaskID) == "" || strings.TrimSpace(body.TargetSite) == "")) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请提供日志 ID（或 ids 列表）或 task_id + target_site"})
		return
	}

	// 批量：发种日志页「批量补偿」用。逐条走同一条重试链路，单条失败不影响其它条。
	if len(body.IDs) > 0 {
		results := make([]map[string]any, 0, len(body.IDs))
		succeeded := 0
		downloaderID := strings.TrimSpace(body.DownloaderID)
		for _, id := range body.IDs {
			payload := map[string]any{
				"id":            id,
				"downloader_id": downloaderID,
			}
			if strings.TrimSpace(body.SavePath) != "" {
				payload["save_path"] = strings.TrimSpace(body.SavePath)
			}
			result, status := h.service.ReAddPublishLogToDownloader(payload)
			ok := status >= 200 && status < 300 && result != nil && result["success"] == true
			if ok {
				succeeded++
			}
			item := map[string]any{"id": id, "status": status}
			if result != nil {
				item["success"] = result["success"]
				item["message"] = result["message"]
			}
			results = append(results, item)
		}
		c.JSON(http.StatusOK, gin.H{
			"success":   succeeded > 0,
			"succeeded": succeeded,
			"failed":    len(body.IDs) - succeeded,
			"total":     len(body.IDs),
			"results":   results,
			"message":   "批量补偿完成：成功 " + strconv.Itoa(succeeded) + " / " + strconv.Itoa(len(body.IDs)),
		})
		return
	}

	payload := map[string]any{
		"id":            body.ID,
		"task_id":       strings.TrimSpace(body.TaskID),
		"target_site":   strings.TrimSpace(body.TargetSite),
		"downloader_id": strings.TrimSpace(body.DownloaderID),
		"save_path":     strings.TrimSpace(body.SavePath),
		"url":           strings.TrimSpace(body.URL),
		"publishURL":    strings.TrimSpace(body.PublishURL),
	}
	result, status := h.service.ReAddPublishLogToDownloader(payload)
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// PublishLogAutoAddStats 返回加种补偿状态计数（发种日志页顶部统计卡片）。
// 参数/返回：无入参；返回 pending/ok/shared/abandoned/ignored 各计数。
// 失败场景：服务层错误返回 5xx。
// 副作用：无（只读）。
func (h *Handler) PublishLogAutoAddStats(c *gin.Context) {
	result, status := h.service.PublishLogAutoAddStats()
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// IgnorePublishLogAutoAdd 把指定发种记录标记为「忽略」，不再自动补偿。
// 参数/返回：请求体为 {"ids":[1,2]}；返回处理条数与失败明细。
// 失败场景：请求体解析失败或 ids 为空返回 400；服务层错误返回 5xx。
// 副作用：更新 publish_logs 的 auto_add_status=ignored。
func (h *Handler) IgnorePublishLogAutoAdd(c *gin.Context) {
	var body struct {
		IDs []uint64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || len(body.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请提供要忽略的日志 ID"})
		return
	}

	result, status := h.service.IgnorePublishLogAutoAdd(body.IDs)
	if status == 0 {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// parseAutoAddStatusFilter 解析 auto_add_status 查询参数。
// 参数/返回：raw 为逗号分隔的状态（pending 表示 failed+retrying）；返回状态切片，空表示不筛选。
// 失败场景：无（未知值原样保留，查不到就是空列表）。
// 副作用：无。
func parseAutoAddStatusFilter(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	result := make([]string, 0, 4)
	for _, item := range strings.Split(trimmed, ",") {
		value := strings.TrimSpace(item)
		if value == "" {
			continue
		}
		if value == "pending" {
			result = append(result, repository.AutoAddStatusFailed, repository.AutoAddStatusRetrying)
			continue
		}
		result = append(result, value)
	}
	return result
}

func parsePositiveInt(raw string, fallback int) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
