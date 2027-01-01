package persist

import (
	"fmt"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	crossseed "github.com/pt-nexus/server/internal/service/crossseed"
	processingack "github.com/pt-nexus/server/internal/service/processing/acknowledgment"
	processingtitle "github.com/pt-nexus/server/internal/service/processing/title"
)

// ManualUpdateRepo 定义手工参数回写所需仓储接口。
type ManualUpdateRepo interface {
	GetSeedParameter(torrentID, siteName string) (map[string]any, error)
	UpsertSeedParameter(record map[string]any) error
	ListSitesGroupAndDescription() ([]map[string]any, error)
	FindOfficialSiteByGroup(releaseGroup string) (string, error)
}

type manualUpdateExclusiveRepo interface {
	UpsertSeedParameterKeepingOnlyCurrent(record map[string]any) error
}

// ApplyManualUpdateFromPayload 执行转种面板手工参数回写，并返回发布预览所需结构。
// 参数/返回：payload 为前端提交参数；newID 用于生成兜底 hash；reverseMappings 为前端映射配置。
// 失败场景：缺少 torrent_id/site_name 或写库失败时返回对应状态码。
// 副作用：覆盖写入 seed_parameters（Delete + Create）。
func ApplyManualUpdateFromPayload(
	repo ManualUpdateRepo,
	payload map[string]any,
	newID func(prefix string) string,
	reverseMappings map[string]any,
) (map[string]any, int) {
	torrentID := strings.TrimSpace(toStringAny(payload["torrent_id"], ""))
	siteName := strings.TrimSpace(toStringAny(payload["site_name"], ""))
	torrentName := strings.TrimSpace(toStringAny(payload["torrent_name"], ""))
	updated, _ := payload["updated_parameters"].(map[string]any)
	if updated == nil {
		updated = map[string]any{}
	}
	if torrentID == "" || siteName == "" {
		return map[string]any{"success": false, "message": "错误：torrent_id 和 site_name 不能为空"}, 400
	}

	existing, _ := repo.GetSeedParameter(torrentID, siteName)
	generatedHash := strings.TrimSpace(toStringAny(existing["hash"], ""))
	if generatedHash == "" {
		if newID != nil {
			generatedHash = strings.TrimSpace(newID("hash"))
		}
		if generatedHash == "" {
			generatedHash = fmt.Sprintf("hash-%d", time.Now().UnixNano())
		}
	}

	buildResult := BuildManualUpdatedSeedRecord(BuildManualUpdateInput{
		GeneratedHash: generatedHash,
		TorrentID:     torrentID,
		SiteName:      siteName,
		TorrentName:   torrentName,
		Existing:      existing,
		Updated:       updated,
	})
	standardized := buildResult.Standardized
	record := buildResult.Record

	// 官种站只认标题解析出的真实制作组；record["team"] 是 team.* 枚举键，不能拿来匹配官组。
	rawReleaseGroup := resolveStatementReleaseGroup(record)
	if officialSite, err := repo.FindOfficialSiteByGroup(rawReleaseGroup); err != nil {
		logx.Warnf("迁移-官种站", "手工回写解析官种站失败 torrent_id=%s team=%s err=%v", torrentID, rawReleaseGroup, err)
	} else {
		record["official_site"] = officialSite
		standardized["official_site"] = officialSite
	}
	applyManualUpdateTeamAcknowledgment(repo, record)
	// 编辑保存时同步重算「发布前提醒」：还有问题就把新告警落库，修完没问题则自动清空（取消警告）。
	warnings := crossseed.BuildWarningsFromSeedRecord(record)
	record["warning_count"] = len(warnings)
	record["warnings_json"] = crossseed.EncodeWarnings(warnings)
	if err := upsertManualSeedParameter(repo, record); err != nil {
		return map[string]any{"success": false, "message": "更新失败: " + err.Error()}, 500
	}

	normalized := NormalizeSeedRow(record)
	normalized["standardized_params"] = standardized
	return map[string]any{
		"success":                  true,
		"standardized_params":      standardized,
		"final_publish_parameters": BuildFinalPublishParameters(normalized),
		"complete_publish_params":  BuildCompletePublishParams(normalized),
		"raw_params_for_preview":   BuildRawPreviewParams(normalized),
		"reverse_mappings":         reverseMappings,
		"message":                  "参数更新并标准化成功",
	}, 200
}

func upsertManualSeedParameter(repo ManualUpdateRepo, record map[string]any) error {
	if exclusiveRepo, ok := repo.(manualUpdateExclusiveRepo); ok {
		return exclusiveRepo.UpsertSeedParameterKeepingOnlyCurrent(record)
	}
	return repo.UpsertSeedParameter(record)
}

func applyManualUpdateTeamAcknowledgment(repo ManualUpdateRepo, record map[string]any) {
	if repo == nil || record == nil {
		return
	}
	rawSites, err := repo.ListSitesGroupAndDescription()
	if err != nil {
		logx.Warnf(teamAckLogModule, "官组致谢读取sites失败(手工回写) torrent_id=%s site=%s err=%v",
			strings.TrimSpace(toStringAny(record["torrent_id"], "")),
			strings.TrimSpace(toStringAny(record["site_name"], "")),
			err,
		)
		return
	}
	sites := make([]processingack.SiteRow, 0, len(rawSites))
	for _, row := range rawSites {
		sites = append(sites, processingack.SiteRow{
			Group:       strings.TrimSpace(toStringAny(row["group"], "")),
			Description: strings.TrimSpace(toStringAny(row["description"], "")),
		})
	}
	teamKey := strings.TrimSpace(toStringAny(record["team"], ""))
	statement := strings.TrimSpace(toStringAny(record["statement"], ""))
	statementGroup := resolveStatementReleaseGroup(record)
	logx.Infof(teamAckLogModule, "官组致谢检查(手工回写) torrent_id=%s site=%s team_key=%s statement_group=%s statement_len=%d",
		strings.TrimSpace(toStringAny(record["torrent_id"], "")),
		strings.TrimSpace(toStringAny(record["site_name"], "")),
		teamKey,
		statementGroup,
		len([]rune(statement)),
	)
	updated, applied, _ := processingack.ApplyTeamAcknowledgmentIfNeeded(statement, teamKey, statementGroup, sites)
	if applied {
		record["statement"] = updated
	}
}

// resolveStatementReleaseGroup 取用于声明的原始制作组名：
// 优先 title_components 里的「制作组」组件；缺失时按标题重新拆一次组件。
// 未匹配到标准组的种子靠它兜底生成「XX作品，感谢原制作者发布。」声明。
func resolveStatementReleaseGroup(record map[string]any) string {
	for _, component := range ParseAnyArray(record["title_components"]) {
		item, ok := component.(map[string]any)
		if !ok || item == nil {
			continue
		}
		if strings.TrimSpace(toStringAny(item["key"], "")) != "制作组" {
			continue
		}
		if value := strings.TrimSpace(toStringAny(item["value"], "")); value != "" {
			return value
		}
	}
	title := strings.TrimSpace(toStringAny(record["title"], ""))
	if title == "" {
		return ""
	}
	return extractRawReleaseGroupFromTitleComponents(processingtitle.BuildSimpleTitleComponents(title, ""))
}
