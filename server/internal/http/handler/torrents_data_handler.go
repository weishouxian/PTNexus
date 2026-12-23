package handler

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/service"
)

type TorrentDataHandler struct {
	service *service.TorrentDataService
}

func NewTorrentDataHandler(svc *service.TorrentDataService) *TorrentDataHandler {
	return &TorrentDataHandler{service: svc}
}

func (h *TorrentDataHandler) Data(c *gin.Context) {
	params := service.TorrentsDataParams{
		Page:                      intQuery(c, "page", 1),
		PageSize:                  intQuery(c, "pageSize", 50),
		PathFilters:               stringSliceQuery(c, "path_filters"),
		StateFilters:              stringSliceQuery(c, "state_filters"),
		SourceDataStatusFilters:   stringSliceQuery(c, "source_data_status_filters"),
		DownloaderFilters:         stringSliceQuery(c, "downloader_filters"),
		TypeFilters:               stringSliceQuery(c, "type_filters"),
		MediumFilters:             stringSliceQuery(c, "medium_filters"),
		SourceFilters:             stringSliceQuery(c, "source_filters"),
		TagFilters:                stringSliceQuery(c, "tag_filters"),
		SourceAvailabilityFilters: stringSliceQuery(c, "source_availability_filters"),
		ExistSiteNames:            stringSliceQuery(c, "existSiteNames"),
		NotExistSiteNames:         stringSliceQuery(c, "notExistSiteNames"),
		// 做种数范围：min/max 传 -1（或不传）表示该端不限。
		MinSiteCount: intQuery(c, "min_site_count", -1),
		MaxSiteCount: intQuery(c, "max_site_count", -1),
		// 最后发种时间范围：闭区间，last_publish_never=true 时只看从未发种的种子。
		LastPublishFrom:  strings.TrimSpace(c.Query("last_publish_from")),
		LastPublishTo:    strings.TrimSpace(c.Query("last_publish_to")),
		LastPublishNever: boolQuery(c, "last_publish_never"),
		NameSearch:       c.Query("nameSearch"),
		SortProp:         c.Query("sortProp"),
		SortOrder:        c.Query("sortOrder"),
		ExcludeExisting:  boolQuery(c, "exclude_existing"),
		OnlyCompleted:    boolQuery(c, "only_completed"),
		// 剧集坐标筛选：删种保护的「查看该资源全部种子」跳转参数。
		SeriesKey:    strings.TrimSpace(c.Query("series_key")),
		SeriesSeason: intQuery(c, "series_season", 0),
		// 发布前提醒：只看有告警的种子（seed_parameters 聚合）。
		HasWarning: boolQuery(c, "has_warning"),
	}
	result, err := h.service.GetData(params)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "从数据库检索种子数据失败", "success": false})
		return
	}
	c.JSON(http.StatusOK, result)
}

// RefreshData 触发种子数据刷新（对应 POST /api/refresh_data）。
// 参数/返回：支持 query 或 JSON body 传入 downloader_id，为空表示同步全部启用下载器；HTTP 200 返回刷新统计。
// 失败场景：请求体为空或格式错误时按全量刷新处理，不返回 4xx；同步失败信息通过返回体的 success/message 表达。
// 副作用：触发下载器同步并写入数据库，耗时可能达到分钟级。
func (h *TorrentDataHandler) RefreshData(c *gin.Context) {
	downloaderID := strings.TrimSpace(c.Query("downloader_id"))
	if downloaderID == "" {
		payload := map[string]any{}
		if err := c.ShouldBindJSON(&payload); err == nil {
			if raw, ok := payload["downloader_id"].(string); ok {
				downloaderID = strings.TrimSpace(raw)
			}
		}
	}
	c.JSON(http.StatusOK, h.service.RefreshData(downloaderID))
}

// SyncMeta 返回最近一次获取下载器数据的时间与各下载器剩余空间（GET /api/downloader_sync_meta）。
// 参数/返回：无请求体；返回 {synced_at, downloaders:[{id,name,free_bytes,error}]}。
// 失败场景：从未同步过时返回空 synced_at 与空数组，不返回错误。
// 副作用：无，只读数据库中的同步快照。
func (h *TorrentDataHandler) SyncMeta(c *gin.Context) {
	c.JSON(http.StatusOK, h.service.GetSyncMeta())
}

func (h *TorrentDataHandler) CachedSites(c *gin.Context) {
	name := c.Query("name")
	size := int64Query(c, "size", 0)
	result, status := h.service.GetCachedSites(name, size)
	c.JSON(status, result)
}

// DeleteCachedSite 删除「一种多站」源站点弹窗中某个站点在该种子下的缓存参数。
// 参数/返回：从 JSON 请求体读取 name/size/site，返回删除结果 JSON。
// 失败场景：请求体格式错误、缺少参数或数据库失败时返回对应状态与错误信息。
// 副作用：物理删除 seed_parameters 中该站点在该种子下的缓存记录，其它站点缓存不受影响。
func (h *TorrentDataHandler) DeleteCachedSite(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请求体格式错误"})
		return
	}
	result, status := h.service.DeleteCachedSite(payload)
	c.JSON(status, result)
}

// DeleteSiteLink 删除「一种多站」展开行里某个站点的详情链接地址（只清 details，不动做种记录与下载器任务）。
// 参数/返回：从 JSON 请求体读取 name/size/site，返回删除结果 JSON。
// 失败场景：请求体格式错误、缺少参数或数据库失败时返回对应状态与错误信息。
// 副作用：清空 torrents.details。
func (h *TorrentDataHandler) DeleteSiteLink(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请求体格式错误"})
		return
	}
	result, status := h.service.DeleteSiteLink(payload)
	c.JSON(status, result)
}

func (h *TorrentDataHandler) UpdatePublishAt(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请求体格式错误"})
		return
	}
	result, status := h.service.UpdatePublishAt(payload)
	c.JSON(status, result)
}

// DeleteData 按 hash 删除一种多站中的当前种子记录，并可选同步删除下载器任务和文件。
// 参数/返回：从 JSON 请求体读取 hash/delete_files，返回删除结果 JSON。
// 失败场景：请求体格式错误、缺少 hash、下载器删除失败或数据库删除失败时返回错误状态。
// 副作用：可能请求下载器删除任务文件，并删除数据库中的当前种子记录。
func (h *TorrentDataHandler) DeleteData(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请求体格式错误"})
		return
	}
	result, status := h.service.DeleteTorrentByHash(payload)
	c.JSON(status, result)
}

func (h *TorrentDataHandler) IYUUQuery(c *gin.Context) {
	payload := map[string]any{}
	_ = c.ShouldBindJSON(&payload)
	result, status := h.service.QueryIYUU(payload)
	c.JSON(status, result)
}

// ResolveTorrentURL 根据下载器种子的 info_hash 反查所属站点的种子下载直链。
// 参数/返回：从 JSON 请求体读取 hash/name/sites/trackers/detail/comment；返回反查结果 JSON。
// 失败场景：请求体格式错误、参数非法或候选站点均未命中时返回对应状态。
// 副作用：会向候选站点发起网络请求。
func (h *TorrentDataHandler) ResolveTorrentURL(c *gin.Context) {
	payload := service.TorrentURLResolveRequest{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求体格式错误"})
		return
	}
	result, status := h.service.ResolveTorrentURL(payload)
	c.JSON(status, result)
}

func (h *TorrentDataHandler) IYUUQueryBatch(c *gin.Context) {
	payload := struct {
		Torrents   []map[string]any `json:"torrents"`
		MaxGroups  int              `json:"max_groups"`
		ForceQuery *bool            `json:"force_query"`
	}{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求体格式错误"})
		return
	}
	forceQuery := true
	if payload.ForceQuery != nil {
		forceQuery = *payload.ForceQuery
	}
	taskID, err := h.service.StartIYUUQueryBatch(payload.Torrents, payload.MaxGroups, forceQuery)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "task_id": taskID})
}

func (h *TorrentDataHandler) IYUUQueryBatchProgress(c *gin.Context) {
	taskID := strings.TrimSpace(c.Query("task_id"))
	if taskID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "缺少 task_id 参数"})
		return
	}
	task, ok := h.service.GetIYUUQueryBatchTask(taskID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "任务不存在或已过期"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "task": task})
}

func stringSliceQuery(c *gin.Context, key string) []string {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return []string{}
	}
	values := []string{}
	if err := json.Unmarshal([]byte(raw), &values); err == nil {
		clean := make([]string, 0, len(values))
		for _, value := range values {
			trimmed := strings.TrimSpace(value)
			if trimmed != "" {
				clean = append(clean, trimmed)
			}
		}
		return clean
	}
	if strings.Contains(raw, ",") {
		parts := strings.Split(raw, ",")
		clean := make([]string, 0, len(parts))
		for _, part := range parts {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				clean = append(clean, trimmed)
			}
		}
		return clean
	}
	return []string{raw}
}

func intQuery(c *gin.Context, key string, fallback int) int {
	value := strings.TrimSpace(c.Query(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func int64Query(c *gin.Context, key string, fallback int64) int64 {
	value := strings.TrimSpace(c.Query(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func boolQuery(c *gin.Context, key string) bool {
	value := strings.ToLower(strings.TrimSpace(c.Query(key)))
	return value == "true" || value == "1" || value == "yes"
}
