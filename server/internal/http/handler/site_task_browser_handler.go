package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/service/sitetask"
)

// 本文件提供「浏览器代签」的两个接口，专供 PT Nexus Cookie 同步扩展调用。
//
// 背景：Cloudflare Turnstile 这类人机验证的 token 只能由真实浏览器换出来，
// 服务端签到到这一步就过不去了（见 service/sitetask/signin_browser.go）。
// 所以流程拆成两段：
//  1. 扩展拉取代签清单（GET browser_targets）；
//  2. 扩展在后台标签打开签到页、等页面自己过验证并提交后，回报一次（POST browser_report），
//     由服务端重新抓页面确认「到底签成没有」—— 扩展无法伪造结论。

// BrowserSigninTargets 返回当前需要浏览器代签的站点清单。
// 参数/返回：无请求参数；返回 {"success":true,"total":N,"data":[{site,nickname,url,message}]}。
// 失败场景：服务未初始化返回 503，读取失败返回 500。
// 副作用：无（只读）。
func (h *SiteTaskHandler) BrowserSigninTargets(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "签到服务未初始化"})
		return
	}
	targets, err := h.service.BrowserSigninTargets()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "获取待代签站点失败: " + err.Error()})
		return
	}
	if targets == nil {
		targets = []sitetask.BrowserSigninTarget{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "total": len(targets), "data": targets})
}

// ReportBrowserSignin 接收「浏览器已访问签到页」的回报，并逐站复查真实签到结果。
//
// 参数/返回：body {"site":"ourbits"} 或 {"sites":["ourbits","xxx"]}；
// 返回 {"success":true,"data":{"results":[{"site":"ourbits","status":"success","message":"签到成功"}]}}。
// 失败场景：body 里没有任何站点返回 400（不默认跑全站，避免一次误请求打开所有标签页）。
// 副作用：逐个站点发起 1 次 GET 复查，并写签到状态（签成时补一条手动执行日志）。
func (h *SiteTaskHandler) ReportBrowserSignin(c *gin.Context) {
	if h == nil || h.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "签到服务未初始化"})
		return
	}
	codes := bindSiteCodes(c)
	if len(codes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请指定站点（site 或 sites）"})
		return
	}
	unique := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, trimmed)
	}

	results := make([]gin.H, 0, len(unique))
	for _, code := range unique {
		// 每站单独给超时：某一站卡住不该把整批回报拖死。
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		status, message := h.service.VerifyBrowserSignin(ctx, code)
		cancel()
		results = append(results, gin.H{"site": code, "status": status, "message": message})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"results": results}})
}
