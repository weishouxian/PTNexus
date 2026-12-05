package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/service"
	statssvc "github.com/pt-nexus/server/internal/service/stats"
)

type StatsHandler struct {
	service *service.StatsService
}

func NewStatsHandler(svc *service.StatsService) *StatsHandler {
	return &StatsHandler{service: svc}
}

func (h *StatsHandler) ChartData(c *gin.Context) {
	result, err := h.service.GetChartData(c.DefaultQuery("range", "this_week"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取图表数据失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *StatsHandler) SpeedData(c *gin.Context) {
	result, err := h.service.GetSpeedData()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取实时速度失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *StatsHandler) RecentSpeedData(c *gin.Context) {
	seconds := 60
	if raw := c.Query("seconds"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的秒数参数"})
			return
		}
		if parsed > 0 {
			seconds = parsed
		}
	}
	result, err := h.service.GetRecentSpeedData(seconds)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取最近速度数据失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *StatsHandler) SpeedChartData(c *gin.Context) {
	result, err := h.service.GetSpeedChartData(c.DefaultQuery("range", "last_12_hours"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取速度图表数据失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}

// CollectStatus 返回流量采集开关、拉取间隔与最后一次采样时间。
// 参数/返回：无参数；HTTP 200 返回 {enabled, interval_minutes, last_sample_at}。
// 失败场景：无，采样时间查询失败时 last_sample_at 为空字符串。
// 副作用：无，仅读取配置与数据库。
func (h *StatsHandler) CollectStatus(c *gin.Context) {
	c.JSON(http.StatusOK, h.service.GetCollectStatus())
}

func (h *StatsHandler) SiteStats(c *gin.Context) {
	result, err := h.service.GetSiteStats()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取站点统计信息失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *StatsHandler) GroupStats(c *gin.Context) {
	site := c.Query("site")
	result, err := h.service.GetGroupStats(site)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取发布组统计信息失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}

// PublishStats 返回区间内的发布数（成功 / 已存在 / 失败）。
// 参数/返回：query 支持 from/to（YYYY-MM-DD，空则默认近 30 天），from=all 表示全部时间。
// 返回 {"from":…,"sites":[…],"total":…}。
// 失败场景：参数非法返回 400，查询失败返回 500。
// 副作用：会触发 publish_logs → publish_stats_daily 的结算（幂等写入）。
func (h *StatsHandler) PublishStats(c *gin.Context) {
	result, err := h.service.GetPublishStats(c.Query("from"), c.Query("to"))
	if err != nil {
		if errors.Is(err, statssvc.ErrInvalidPublishRange) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取站点发布数失败"})
		return
	}
	c.JSON(http.StatusOK, result)
}
