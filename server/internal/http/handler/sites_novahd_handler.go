package handler

import (
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/novahdapply"
)

const (
	novahdImportMaxFileBytes = 10 * 1024 * 1024
	novahdImportMaxRows      = 500
	novahdLogModule          = "NovaHD外转导入"
)

// NovaHDImportTemplate 下载 NovaHD 外转链接导入模板（xlsx）。
// 参数/返回：无入参；成功返回 xlsx 附件（表头：种子地址、种子名称、目标站地址）。
// 失败场景：模板生成失败返回 500。
// 副作用：无。
func (h *SitesHandler) NovaHDImportTemplate(c *gin.Context) {
	data, err := novahdapply.BuildTemplateXLSX()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "生成模板失败: " + err.Error()})
		return
	}
	c.Header("Content-Disposition", `attachment; filename="novahd-import-template.xlsx"`)
	c.Data(http.StatusOK, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data)
}

// NovaHDImportLinks 解析上传的 xlsx 并逐条调用 NovaHD 外转链接登记接口。
// 参数/返回：multipart 表单字段 file 为 .xlsx 文件；返回 total/ok/failed 与逐行明细 items。
// 失败场景：未上传文件、文件过大、解析失败、未配置站点 Cookie 返回 4xx。
// 副作用：向 NovaHD 发起 POST 请求写入外转登记记录。
func (h *SitesHandler) NovaHDImportLinks(c *gin.Context) {
	fileHeader, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请上传 Excel 文件"})
		return
	}
	if fileHeader.Size > novahdImportMaxFileBytes {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "文件过大，最大支持 10MB"})
		return
	}
	file, err := fileHeader.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "读取上传文件失败: " + err.Error()})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, novahdImportMaxFileBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "读取上传文件失败: " + err.Error()})
		return
	}
	if len(data) > novahdImportMaxFileBytes {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "文件过大，最大支持 10MB"})
		return
	}

	rows, err := novahdapply.ParseLinksXLSX(data)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	if len(rows) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "文件中没有可导入的数据"})
		return
	}
	if len(rows) > novahdImportMaxRows {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "单次最多导入 500 条，请拆分文件后再试"})
		return
	}

	site, err := h.repo.GetSiteDetail("novahd")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "读取 NovaHD 站点配置失败: " + err.Error()})
		return
	}
	if site == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "站点管理中未找到 NovaHD"})
		return
	}
	cookie := strings.TrimSpace(toString(site["cookie"], ""))
	if cookie == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "NovaHD 未配置 Cookie，请先在站点管理中填写"})
		return
	}
	baseURL := strings.TrimSpace(toString(site["base_url"], ""))

	// 读取历史成功记录，导入时跳过重复推送；查库失败不影响本次导入（降级为不去重）。
	var existing map[string]string
	if h.novahdApplyRepo != nil {
		keys := make([]string, 0, len(rows))
		for _, row := range rows {
			id := novahdapply.ExtractTorrentID(strings.TrimSpace(row.TorrentURL))
			if key := novahdapply.DedupeKey(id, strings.TrimSpace(row.TargetURL)); key != "" {
				keys = append(keys, key)
			}
		}
		found, queryErr := h.novahdApplyRepo.FindExisting(keys)
		if queryErr != nil {
			logx.Warnf(novahdLogModule, "读取历史导入记录失败，本次不去重 err=%v", queryErr)
		} else {
			existing = found
		}
	}

	report := novahdapply.ApplyLinks(c.Request.Context(), baseURL, cookie, rows, existing)

	// 仅记录调用成功的明细，供下次导入跳过重复数据。
	if h.novahdApplyRepo != nil {
		records := make([]repository.NovaHDApplyRecord, 0, report.Success)
		for _, item := range report.Items {
			if !item.Success {
				continue
			}
			key := novahdapply.DedupeKey(item.TorrentID, item.TargetURL)
			if key == "" {
				continue
			}
			records = append(records, repository.NovaHDApplyRecord{
				DedupeKey:            key,
				TorrentID:            item.TorrentID,
				TorrentURL:           item.TorrentURL,
				TorrentName:          item.TorrentName,
				TargetLink:           item.TargetURL,
				NormalizedTargetLink: novahdapply.NormalizeTargetLink(item.TargetURL),
			})
		}
		if saveErr := h.novahdApplyRepo.RecordSuccess(records); saveErr != nil {
			logx.Warnf(novahdLogModule, "保存成功导入记录失败 rows=%d err=%v", len(records), saveErr)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": report.Failed == 0,
		"total":   report.Total,
		"ok":      report.Success,
		"skipped": report.Skipped,
		"failed":  report.Failed,
		"items":   report.Items,
	})
}
