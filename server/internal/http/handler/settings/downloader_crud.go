package settings

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/service"
)

// UpsertDownloader 保存单个下载器配置（按 id 新增或覆盖）。
//
// 参数/返回：请求体为单个下载器对象；返回 message / downloader（password 已打码）/ cleanup。
// 失败场景：请求体非法或 id 为空返回 400；写配置失败返回 500。
// 副作用：写入配置文件，并按最新启用状态隐藏失效下载器的历史种子记录。
func (h *Handler) UpsertDownloader(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体格式错误"})
		return
	}

	saved, err := h.settings.UpsertDownloader(payload)
	if err != nil {
		if service.IsInvalidSettingsError(err) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存下载器配置。"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":    "下载器已保存。",
		"downloader": saved,
		"cleanup":    h.applyDownloaderRecordCleanup(),
	})
}

// DeleteDownloader 删除单个下载器配置。
//
// 参数/返回：请求体 {"id": "xxx"}；返回 message / removed（是否存在该下载器）/ cleanup。
// 失败场景：请求体非法或 id 为空返回 400；写配置失败返回 500。
// 副作用：写入配置文件，并按最新启用状态隐藏失效下载器的历史种子记录。
func (h *Handler) DeleteDownloader(c *gin.Context) {
	payload := map[string]any{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体格式错误"})
		return
	}

	id := strings.TrimSpace(handlerToString(payload["id"], ""))
	removed, err := h.settings.DeleteDownloader(id)
	if err != nil {
		if service.IsInvalidSettingsError(err) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法删除下载器配置。"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "下载器已删除。",
		"removed": removed,
		"cleanup": h.applyDownloaderRecordCleanup(),
	})
}

// applyDownloaderRecordCleanup 在下载器配置变更后隐藏失效下载器的历史种子记录。
//
// 参数/返回：返回本次隐藏的停用/已删除下载器记录数（无变更时为 0）。
// 失败场景：查询或更新失败只记日志，不阻断保存流程。
// 副作用：会更新种子记录的隐藏标记。
func (h *Handler) applyDownloaderRecordCleanup() map[string]any {
	cleanup := map[string]any{
		"hidden_disabled_records": int64(0),
		"hidden_removed_records":  int64(0),
	}
	if h.torrentData == nil {
		return cleanup
	}

	configuredIDs := make([]string, 0)
	enabledIDs := make([]string, 0)
	for _, cfg := range h.settings.DownloaderConfigs() {
		id := strings.TrimSpace(handlerToString(cfg["id"], ""))
		if id == "" {
			continue
		}
		configuredIDs = append(configuredIDs, id)
		if handlerToBool(cfg["enabled"], true) {
			enabledIDs = append(enabledIDs, id)
		}
	}

	hiddenDisabled, err := h.torrentData.HideDisabledDownloaderData(enabledIDs, configuredIDs)
	if err != nil {
		logx.Warnf(settingsUpdateModule, "隐藏停用下载器数据失败 err=%v", err)
	} else if hiddenDisabled > 0 {
		logx.Infof(settingsUpdateModule, "已隐藏停用下载器种子 hidden=%d", hiddenDisabled)
		cleanup["hidden_disabled_records"] = hiddenDisabled
	}

	hiddenRemoved, err := h.torrentData.HideRemovedDownloaderData(configuredIDs)
	if err != nil {
		logx.Warnf(settingsUpdateModule, "隐藏已删除下载器数据失败 err=%v", err)
	} else if hiddenRemoved > 0 {
		logx.Infof(settingsUpdateModule, "已隐藏无效下载器种子 hidden=%d", hiddenRemoved)
		cleanup["hidden_removed_records"] = hiddenRemoved
	}

	return cleanup
}
