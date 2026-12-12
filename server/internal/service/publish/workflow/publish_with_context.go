package workflow

import (
	"fmt"
	"strings"
)

// PublishWithContextInput 定义基于迁移上下文的发布执行输入。
type PublishWithContextInput struct {
	TargetSite          string
	TaskID              string
	Payload             map[string]any
	UploadData          map[string]any
	Context             Context
	TorrentPath         string
	DefaultDownloaderID string
	RootConfig          map[string]any
}

// PublishWithContextDeps 定义基于迁移上下文发布所需依赖。
type PublishWithContextDeps struct {
	GetSiteByName                     func(name string) (map[string]any, error)
	ResolveTorrentPath                func(ctx Context) string
	AddToDownloader                   func(payload map[string]any) (map[string]any, int)
	FindSiteNicknameByGroup           func(releaseGroup string) (string, error)
	IsTransferForbiddenByOfficialSite func(officialSite, targetSite string) (bool, string, error)
	UpdateTorrentDetails              func(input PublishTorrentDetailsUpdateInput) (int64, error)
}

// ExecutePublishWithContext 按上下文执行单站点发布（含目标站校验与种子路径回退）。
// 参数/返回：input 包含目标站点、上下文与上传参数；deps 注入站点查询和路径解析；返回发布结果与状态码。
// 失败场景：目标站未配置、未开启迁移、种子路径不可用时返回错误。
// 副作用：会调用发布执行流程并可能向下载器添加任务。
func ExecutePublishWithContext(input PublishWithContextInput, deps PublishWithContextDeps) (map[string]any, int) {
	targetSite := strings.TrimSpace(input.TargetSite)
	if targetSite == "" {
		return map[string]any{"success": false, "logs": "错误：必须提供目标站点名称。", "url": nil}, 400
	}
	if strings.TrimSpace(input.TaskID) == "" {
		return map[string]any{"success": false, "logs": "错误：无效或已过期的任务ID。", "url": nil}, 400
	}
	if deps.GetSiteByName == nil {
		return map[string]any{"success": false, "logs": "错误：目标站点服务不可用。", "url": nil}, 500
	}

	targetInfo, err := deps.GetSiteByName(targetSite)
	if err != nil {
		return map[string]any{"success": false, "logs": "错误: 目标站点 '" + targetSite + "' 配置不完整。", "url": nil}, 404
	}
	migration := parseIntAny(targetInfo["migration"])
	if migration != 2 && migration != 3 {
		return map[string]any{"success": false, "logs": "错误: 站点 '" + targetSite + "' 未启用目标站迁移。", "url": nil}, 403
	}
	// 站点管理里的「可发种站」开关：关闭后一律拒绝发种。
	// 这道校验必须放在执行期而不是只靠前端选择站点时过滤 —— 发布队列里的任务常常是开关
	// 打开时入队、几小时甚至隔天才轮到执行，期间用户关掉了该站，任务照样会把种子发出去。
	if !sitePublishSwitchOn(targetInfo["can_publish"], true) {
		logs := "错误: 站点 '" + targetSite + "' 已关闭「可发种站」，本次发种已取消（如需恢复请在站点管理里打开该开关）。"
		return map[string]any{"success": false, "logs": logs, "url": nil}, 403
	}

	torrentPath := strings.TrimSpace(input.TorrentPath)
	if torrentPath == "" && deps.ResolveTorrentPath != nil {
		torrentPath = strings.TrimSpace(deps.ResolveTorrentPath(input.Context))
	}
	if torrentPath == "" {
		return map[string]any{"success": false, "logs": "错误：未找到可发布的种子文件，请先重新抓取源站信息。", "url": nil}, 400
	}

	uploadData := input.UploadData
	if uploadData == nil {
		uploadData = map[string]any{}
	}

	return ExecutePublish(
		PublishExecutionInput{
			TargetSite:           targetSite,
			TargetInfo:           targetInfo,
			UploadData:           uploadData,
			SourceSiteNickname:   input.Context.SourceNickname,
			SourceTorrentHash:    input.Context.Hash,
			SourceTorrentName:    input.Context.Name,
			TorrentPath:          torrentPath,
			Payload:              input.Payload,
			FallbackSavePath:     input.Context.SavePath,
			FallbackDownloaderID: input.Context.DownloaderID,
			DefaultDownloaderID:  input.DefaultDownloaderID,
			RootConfig:           input.RootConfig,
		},
		PublishExecutionDeps{
			AddToDownloader:                   deps.AddToDownloader,
			FindSiteNicknameByGroup:           deps.FindSiteNicknameByGroup,
			IsTransferForbiddenByOfficialSite: deps.IsTransferForbiddenByOfficialSite,
			UpdateTorrentDetails:              deps.UpdateTorrentDetails,
		},
	)
}

func parseIntAny(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int8:
		return int(typed)
	case int16:
		return int(typed)
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case uint:
		return int(typed)
	case uint8:
		return int(typed)
	case uint16:
		return int(typed)
	case uint32:
		return int(typed)
	case uint64:
		return int(typed)
	case float32:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

// sitePublishSwitchOn 解析 sites.can_publish 开关值。
// 参数/返回：value 为站点行里的原始值（不同库/driver 可能是 bool / int64 / []byte / string）；
// fallback 为字段缺失或无法识别时的默认值。返回 true 表示允许发种。
// 说明：站点行由 GORM Scan 成 map，MySQL 的 tinyint 会落在 int64 上，偶发落到 []byte；
// 缺列（老版本库）时按 fallback 处理，避免把历史配置行误判成「已关闭」整站灰掉。
func sitePublishSwitchOn(value any, fallback bool) bool {
	switch typed := value.(type) {
	case nil:
		return fallback
	case bool:
		return typed
	case []byte:
		return parsePublishSwitchText(string(typed), fallback)
	case string:
		return parsePublishSwitchText(typed, fallback)
	default:
		if number := parseIntAny(value); number != 0 {
			return true
		}
		return parsePublishSwitchText(fmt.Sprintf("%v", value), fallback)
	}
}

// siteEpisodePublishAllowed 解析 sites.allow_episode_publish 开关值（该站是否允许发布分集）。
// 参数/返回：value 为站点行里的原始值；返回 true 表示允许分集发布。
// 说明：与 sitePublishSwitchOn 只差默认值 —— 分集默认关闭，字段缺失（老库没这一列）或取值无法识别
// 一律按「不允许」处理（fail-closed），避免把未配置的站点误放行成分集。
func siteEpisodePublishAllowed(value any) bool {
	return sitePublishSwitchOn(value, false)
}

// parsePublishSwitchText 把 "0"/"1"/"true"/"false" 之类文本开关值转成布尔，无法识别时返回 fallback。
func parsePublishSwitchText(text string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "":
		return fallback
	case "0", "false", "no", "off":
		return false
	case "1", "true", "yes", "on":
		return true
	default:
		return fallback
	}
}
