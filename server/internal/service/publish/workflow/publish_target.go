package workflow

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	parserextract "github.com/pt-nexus/server/internal/service/acquire/extract"
	acquirefetch "github.com/pt-nexus/server/internal/service/acquire/fetch"
	"github.com/pt-nexus/server/internal/service/descclean"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
	processingtitle "github.com/pt-nexus/server/internal/service/processing/title"
	publishpublisher "github.com/pt-nexus/server/internal/service/publish/publisher"
	publishengine "github.com/pt-nexus/server/internal/service/publish/publisher/engine"
	publishuploader "github.com/pt-nexus/server/internal/service/publish/uploader"
)

// 青蛙站（qingwapt）发布主标题时需要剔除的技术标记。
// 色深/剧集状态/帧率属于站点侧不希望在主标题中体现的参数，组件重建与文本兜底两条路径都要剔除。
var (
	publishTitleExcludedComponentKeys = []string{"色深", "剧集状态", "帧率"}

	publishTitleBitDepthPattern  = regexp.MustCompile(`(?i)\b(?:8|10|12|16|24)\s*bits?\b`)
	publishTitleStatusPattern    = regexp.MustCompile(`(?i)\bComplete\b`)
	publishTitleFrameRatePattern = regexp.MustCompile(`(?i)\b\d{2,3}(?:\.\d+)?\s*FPS\b`)

	// 移除标记后可能留下孤立的点号（如 "1080p. . . .WEB-DL"），折叠回单个分隔点。
	publishTitleDanglingDotPattern = regexp.MustCompile(`(?:\.\s*){2,}`)

	// 青蛙站标题规范里 HDR 统一写作「HDR」（站点不区分 HDR10 写法）。
	// 尾部边界用「非 +/非单词字符」而非 \b：HDR10+ 是站点独立标签（映射 13），必须保持原样，
	// 而 \b 会在 "HDR10+" 的 0 与 + 之间成立导致误伤。
	publishTitleHDR10Pattern = regexp.MustCompile(`(?i)\bHDR10([^+\w]|$)`)
)

// PublishTorrentToTarget 将种子文件发布到目标站点，并返回发布 URL 与日志文案。
// 参数/返回：targetInfo 为目标站配置，uploadData 为发布字段，torrentPath 为本地种子路径。
// 失败场景：配置缺失、读取种子失败、上传接口全部失败时返回 error。
// 副作用：读取本地种子文件并向目标站点发起上传请求。
func PublishTorrentToTarget(
	targetInfo map[string]any,
	uploadData map[string]any,
	torrentPath string,
	sourceSiteNickname string,
	findSiteNicknameByGroup func(releaseGroup string) (string, error),
	rootConfig map[string]any,
	skipDupeCheck bool,
) (string, string, string, bool, map[string]string, error) {
	targetName := strings.TrimSpace(toStringAny(targetInfo["nickname"], toStringAny(targetInfo["site"], "目标站点")))
	logLines := []string{
		fmt.Sprintf("--- [步骤2] 开始发布种子到 %s ---", targetName),
	}
	appendLog := func(text string) {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return
		}
		logLines = append(logLines, trimmed)
	}

	// 声明统一补 [quote] 包裹：源站/库里可能只存了纯文本（如 TTG 的「XX官组作品，感谢原制作者发布。」），
	// 而各目标站的声明区块都按 [quote] 渲染，缺包裹会掉格式；函数幂等，已包裹的原样保留。
	uploadData = ensureUploadDataStatementQuote(uploadData)

	siteCode := strings.TrimSpace(toStringAny(targetInfo["site"], ""))
	baseURL := acquirefetch.NormalizeSiteBaseURL(toStringAny(targetInfo["base_url"], ""))
	cookie := strings.TrimSpace(toStringAny(targetInfo["cookie"], ""))

	title := resolvePublishMainTitle(siteCode, uploadData, torrentPath)
	subtitle := strings.TrimSpace(toStringAny(uploadData["subtitle"], ""))
	description := publishuploader.BuildUploadDescription(siteCode, uploadData)
	imdbLink, doubanLink := resolvePublishExternalLinks(uploadData)
	mediainfo := strings.TrimSpace(toStringAny(uploadData["mediainfo"], ""))

	// 多音轨策略：按目标站点的 audio_track_policy 重选音轨，并同步改发种标题与 audio_codec。
	// 仅在存在多条音轨、且重选结果与当前标准键不一致时介入；仅改本次提交的标题，不动库内 title/组件。
	title, mediainfo = applySiteAudioTrackPolicy(targetInfo, uploadData, siteCode, title, mediainfo, appendLog)

	pubInput := publishpublisher.PublishInput{
		TargetName: targetName,
		SiteCode:   siteCode,
		BaseURL:    baseURL,
		Cookie:     cookie,
		TargetInfo: targetInfo,

		UploadData:  uploadData,
		TorrentPath: strings.TrimSpace(torrentPath),

		Title:       title,
		Subtitle:    subtitle,
		Description: description,
		IMDbLink:    imdbLink,
		DoubanLink:  doubanLink,
		MediaInfo:   mediainfo,

		SourceSiteNickname:      strings.TrimSpace(sourceSiteNickname),
		FindSiteNicknameByGroup: findSiteNicknameByGroup,
		RootConfig:              rootConfig,

		SkipDupeCheck: skipDupeCheck,
	}

	result, publishErr := publishengine.Publish(pubInput)

	if strings.TrimSpace(result.AttemptDetailLog) != "" {
		appendLog(result.AttemptDetailLog)
	}

	if publishErr != nil {
		// 部分站点（如 M-Team）把「种子已存在」以接口错误的形式返回（code=1 種子已存在）。
		// 这属于可接受结果：按「已存在」上报并返回成功，让上层发种日志标记为 exists 而不是 failed。
		if result.IsExistingTorrent {
			appendLog(fmt.Sprintf("发布结果：种子已存在于 %s（站点提示：%v）", targetName, publishErr))
			if strings.TrimSpace(result.PublishURL) != "" {
				appendLog(fmt.Sprintf("详情页链接: %s", strings.TrimSpace(result.PublishURL)))
			}
			appendLog("--- [步骤2] 任务执行完毕 ---")
			return result.PublishURL, result.DirectDownloadURL, strings.Join(logLines, "\n"), true, result.UploadFormFields, nil
		}
		appendLog(fmt.Sprintf("发布结果：发布到 %s 失败: %v", targetName, publishErr))
		appendLog("--- [步骤2] 任务执行完毕 ---")
		return "", "", strings.Join(logLines, "\n"), result.IsExistingTorrent, result.UploadFormFields, publishErr
	}

	if os.Getenv("UPLOAD_TEST_MODE") == "true" {
		appendLog(fmt.Sprintf("发布结果：发布到 %s 成功 (测试模式)", targetName))
	} else if result.IsExistingTorrent {
		appendLog(fmt.Sprintf("发布结果：种子已存在于 %s，已自动更新信息", targetName))
	} else if publishpublisher.IsOfferPublishMode(targetInfo) {
		// 候选模式没有种子落地，日志不能说「成功发布」——否则用户会以为种子已经在站点上了。
		appendLog(fmt.Sprintf("发布结果：候选申请已提交到 %s（等待站点审核，审核通过后再正式发种）", targetName))
	} else {
		appendLog(fmt.Sprintf("发布结果：成功发布到 %s", targetName))
	}
	appendLog("--- [步骤2] 任务执行完毕 ---")
	return result.PublishURL, result.DirectDownloadURL, strings.Join(logLines, "\n"), result.IsExistingTorrent, result.UploadFormFields, nil
}

// applySiteAudioTrackPolicy 按目标站点的多音轨策略重选音轨，并同步改发种标题与 audio_codec。
// 参数/返回：targetInfo 为站点整行配置（含 audio_track_policy）；uploadData 为发布字段（会被原地更新 standardized_params.audio_codec）；
// siteCode 为目标站点 code；title/mediainfo 为当前主标题与媒体文本；appendLog 为日志回调；
// 返回（可能已修改的）title 与 mediainfo。
// 失败场景：无音轨、策略默认、或重选结果与当前一致时不介入；mediainfo 缺失时静默跳过。
// 副作用：可能原地修改 uploadData["standardized_params"]["audio_codec"]，并改标题里的音频 token。
//
// 背景：不同站点对多音轨的处理规则不同——有的取第一条、有的取码率最高、有的取规格最高。
// 抓取时落库的 audio_codec 是全局单一口径，发布到具体站点时需按该站策略重选，并让发种标题与之匹配。
func applySiteAudioTrackPolicy(targetInfo map[string]any, uploadData map[string]any, siteCode, title, mediainfo string, appendLog func(string)) (string, string) {
	policy := parserextract.AudioTrackPolicy(toIntAny(targetInfo["audio_track_policy"], 0))
	trimmedMediaInfo := strings.TrimSpace(mediainfo)
	if trimmedMediaInfo == "" {
		return title, mediainfo
	}

	tracks := parserextract.ParseAudioTracksFromMediainfo(trimmedMediaInfo)
	if len(tracks) < 2 {
		// 单音轨无需选择；多音轨才谈得上策略。
		return title, mediainfo
	}

	selected := parserextract.SelectAudioTrack(tracks, policy)
	if selected.CodecKey == "" {
		return title, mediainfo
	}

	standardized, _ := uploadData["standardized_params"].(map[string]any)
	current := ""
	if standardized != nil {
		current = strings.TrimSpace(toStringAny(standardized["audio_codec"], ""))
	}
	if current == selected.CodecKey {
		// 重选结果与当前一致，无需改标题或字段。
		return title, mediainfo
	}

	// 更新标准化音频编码，供后续字段映射提交到站点。
	if standardized != nil {
		standardized["audio_codec"] = selected.CodecKey
	} else {
		uploadData["standardized_params"] = map[string]any{"audio_codec": selected.CodecKey}
	}

	// 同步改标题里的整段音频规格（编码 + 声道 + Atmos）与标题组件/各标题缓存字段，
	// 保证发布到站点的标题与重选后的 audio_codec 保持一致（不动库内 seed_parameters）。
	audioDisplay := processingtitle.AudioTrackDisplay(selected)
	newTitle := processingmedia.ReplaceTitleAudioDisplayToken(title, audioDisplay)
	if strings.TrimSpace(newTitle) == "" {
		newTitle = title
	}
	syncPublishTitleAfterAudioPolicy(uploadData, newTitle, audioDisplay, selected.CodecKey)

	appendLog(fmt.Sprintf("多音轨策略(%s)：%s → %s（音轨 %d/%d，%d kbps）",
		audioTrackPolicyLabel(policy),
		current,
		selected.CodecKey,
		selected.Index,
		len(tracks),
		int(selected.BitRateKbps),
	))
	if newTitle != title {
		appendLog(fmt.Sprintf("发布标题已同步音频规格：%s", newTitle))
	}
	return newTitle, mediainfo
}

// syncPublishTitleAfterAudioPolicy 把多音轨策略重选后的标题与音频规格同步到发布数据的各个标题入口。
// 参数/返回：uploadData 为发布字段（原地更新）；newTitle 为已替换音频规格的标题；audioDisplay 为选中音轨展示串；
// audioCodec 为选中音轨的标准编码键。无返回值。
// 失败场景：uploadData 为空或字段缺失时跳过对应项。
// 副作用：更新 uploadData 的 title/title_components/raw_params_for_preview/complete_publish_params/final_publish_parameters 中对应字段。
//
// 背景：不同站点发布器读取标题的位置不同（公共发布器用 input.Title，部分站点从 uploadData["title"] 或
// title_components 重建，发种日志则从 final_publish_parameters/raw_params_for_preview 取标题），
// 只改入参 title 会出现站点标题已换、日志或组件仍是旧音频编码的不一致。
func syncPublishTitleAfterAudioPolicy(uploadData map[string]any, newTitle, audioDisplay, audioCodec string) {
	if uploadData == nil {
		return
	}
	if trimmed := strings.TrimSpace(newTitle); trimmed != "" {
		uploadData["title"] = trimmed
		setMapStringField(uploadData["raw_params_for_preview"], "final_main_title", trimmed)
		setMapStringField(uploadData["complete_publish_params"], "final_main_title", trimmed)
		setMapStringField(uploadData["final_publish_parameters"], "主标题 (预览)", trimmed)
		setMapStringField(uploadData["final_publish_parameters"], "final_main_title", trimmed)
	}
	if strings.TrimSpace(audioCodec) != "" {
		setMapStringField(uploadData["raw_params_for_preview"], "audio_codec", audioCodec)
		if complete, ok := uploadData["complete_publish_params"].(map[string]any); ok && complete != nil {
			setMapStringField(complete["standardized_params"], "audio_codec", audioCodec)
		}
	}

	rawComponents, exists := uploadData["title_components"]
	if !exists || rawComponents == nil {
		return
	}
	components := parsePublishTitleComponents(rawComponents)
	if len(components) == 0 {
		return
	}
	updated, changed := replaceTitleAudioComponentValue(components, audioDisplay)
	if !changed {
		return
	}
	if _, wasString := rawComponents.(string); wasString {
		if encoded, err := json.Marshal(updated); err == nil {
			uploadData["title_components"] = string(encoded)
		}
		return
	}
	uploadData["title_components"] = updated
}

// replaceTitleAudioComponentValue 复制标题组件并把「音频编码」组件值替换为指定音轨展示串。
// 参数/返回：components 为标题组件列表；audioDisplay 为新展示串；返回新组件列表与是否命中「音频编码」组件。
// 失败场景：未命中组件或入参为空时原样返回、changed=false；不修改入参组件。
// 副作用：无。
func replaceTitleAudioComponentValue(components []any, audioDisplay string) ([]any, bool) {
	display := strings.TrimSpace(audioDisplay)
	if len(components) == 0 || display == "" {
		return components, false
	}
	updated := make([]any, len(components))
	found := false
	for idx, item := range components {
		component, ok := item.(map[string]any)
		if !ok || component == nil {
			updated[idx] = item
			continue
		}
		cloned := make(map[string]any, len(component)+1)
		for key, value := range component {
			cloned[key] = value
		}
		if strings.TrimSpace(toStringAny(cloned["key"], "")) == "音频编码" {
			found = true
			if strings.TrimSpace(toStringAny(cloned["value"], "")) != display {
				cloned["value"] = display
			}
		}
		updated[idx] = cloned
	}
	return updated, found
}

// setMapStringField 在 map 字段已存在时原地更新其字符串值；map 不存在或键缺失时不做新增。
func setMapStringField(raw any, key, value string) {
	target, ok := raw.(map[string]any)
	if !ok || target == nil {
		return
	}
	if _, exists := target[key]; !exists {
		return
	}
	target[key] = value
}

// audioTrackPolicyLabel 返回策略的中文标签（用于日志）。
func audioTrackPolicyLabel(policy parserextract.AudioTrackPolicy) string {
	switch policy {
	case parserextract.AudioTrackPolicyUnset:
		return "未设置（取第一条）"
	case parserextract.AudioTrackPolicyFirst:
		return "第一条音轨"
	case parserextract.AudioTrackPolicyHighestBitRate:
		return "码率最高"
	case parserextract.AudioTrackPolicyHighestSpec:
		return "规格最高"
	default:
		return "未设置（取第一条）"
	}
}

// resolvePublishMainTitle 生成目标站点实际发布时使用的主标题。
// 失败场景：标题组件缺失或重建失败时回退到当前通用标题取值，不返回错误。
// 副作用：无。
// 站点差异：qingwapt 会用 title_components 重建主标题，剔除色深、剧集状态、帧率标记，并把 HDR10 归一为 HDR；其他站点直接沿用通用标题取值。
func resolvePublishMainTitle(siteCode string, uploadData map[string]any, torrentPath string) string {
	baseTitle := firstNonEmpty(
		extractPublishFinalMainTitle(uploadData),
		toStringAny(uploadData["original_main_title"], ""),
		toStringAny(uploadData["title"], ""),
	)
	if baseTitle == "" {
		baseTitle = strings.TrimSpace(toStringAny(uploadData["name"], filepath.Base(torrentPath)))
	}
	// 站点侧统一规范化色深写法：10bits / 10 bits -> 10bit。
	baseTitle = processingmedia.NormalizeBitDepthToken(baseTitle)
	if !strings.EqualFold(strings.TrimSpace(siteCode), "qingwapt") {
		return baseTitle
	}

	titleComponents := parsePublishTitleComponents(uploadData["title_components"])
	if len(titleComponents) == 0 {
		return normalizeQingwaPublishTitle(stripPublishTitleExcludedTokens(baseTitle))
	}

	completed := processingtitle.CompleteTitleComponents(titleComponents, baseTitle)
	filtered := filterPublishTitleComponents(completed, publishTitleExcludedComponentKeys...)
	rebuilt := strings.TrimSpace(processingtitle.BuildPreviewTitleFromTitleComponents(filtered, baseTitle))
	if rebuilt == "" || rebuilt == "-NOGROUP" {
		return normalizeQingwaPublishTitle(stripPublishTitleExcludedTokens(baseTitle))
	}
	return normalizeQingwaPublishTitle(rebuilt)
}

// normalizeQingwaPublishTitle 应用青蛙站（qingwapt）的标题标记规范。
// 参数/返回：title 为待发布的主标题；返回 HDR 标记归一后的标题。
// 失败场景：空标题原样返回。
// 副作用：无。
// 规则：HDR10 → HDR（HDR10+ 是站点独立标签，保持原样）。
func normalizeQingwaPublishTitle(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return trimmed
	}
	return publishTitleHDR10Pattern.ReplaceAllStringFunc(trimmed, func(match string) string {
		// 正则末组吞掉了紧随其后的分隔符（空格/点号/结尾），替换时原样补回。
		if len(match) <= len("HDR10") {
			return "HDR"
		}
		return "HDR" + match[len("HDR10"):]
	})
}

func extractPublishFinalMainTitle(uploadData map[string]any) string {
	if uploadData == nil {
		return ""
	}
	if rawPreview, ok := uploadData["raw_params_for_preview"]; ok {
		if finalTitle := toStringAny(mapStringAny(rawPreview)["final_main_title"], ""); finalTitle != "" {
			return finalTitle
		}
	}
	if completeParams, ok := uploadData["complete_publish_params"]; ok {
		if finalTitle := toStringAny(mapStringAny(completeParams)["final_main_title"], ""); finalTitle != "" {
			return finalTitle
		}
	}
	return ""
}

// parsePublishTitleComponents 将发布 payload 中的 title_components 统一转换为 []any。
func parsePublishTitleComponents(raw any) []any {
	switch typed := raw.(type) {
	case []any:
		return typed
	case []map[string]any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, item)
		}
		return items
	case []map[string]string:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			converted := map[string]any{}
			for key, value := range item {
				converted[key] = value
			}
			items = append(items, converted)
		}
		return items
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return []any{}
		}
		decoded := []any{}
		if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
			return decoded
		}
		return []any{}
	default:
		return []any{}
	}
}

// filterPublishTitleComponents 过滤标题组件中的指定键，避免站点不需要的参数进入最终标题。
func filterPublishTitleComponents(items []any, excludedKeys ...string) []any {
	if len(items) == 0 {
		return []any{}
	}

	excluded := make(map[string]struct{}, len(excludedKeys))
	for _, key := range excludedKeys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		excluded[trimmed] = struct{}{}
	}
	if len(excluded) == 0 {
		return items
	}

	filtered := make([]any, 0, len(items))
	for _, item := range items {
		component, ok := item.(map[string]any)
		if !ok {
			filtered = append(filtered, item)
			continue
		}
		key := strings.TrimSpace(toStringAny(component["key"], ""))
		if _, skip := excluded[key]; skip {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

// stripPublishTitleExcludedTokens 从标题文本中移除青蛙站不接受的技术标记（色深、剧集状态、帧率），供缺少标题组件时兜底使用。
// 参数/返回：title 为待处理标题；返回清理标记并压缩空白后的标题。
// 失败场景：空标题返回空字符串。
// 副作用：无。
func stripPublishTitleExcludedTokens(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	stripped := publishTitleBitDepthPattern.ReplaceAllString(trimmed, " ")
	stripped = publishTitleStatusPattern.ReplaceAllString(stripped, " ")
	stripped = publishTitleFrameRatePattern.ReplaceAllString(stripped, " ")
	stripped = strings.Join(strings.Fields(stripped), " ")
	stripped = publishTitleDanglingDotPattern.ReplaceAllString(stripped, ".")
	return strings.Trim(stripped, " .")
}

// ensureUploadDataStatementQuote 给发布参数里的声明补 [quote] 包裹。
// 参数/返回：uploadData 为发布字段；声明可能挂在顶层 key，也可能挂在 intro 子 map，两处都处理；返回同一个 map。
// 失败场景：nil 入参时返回空 map。
// 副作用：原地修改 uploadData / intro 里的 statement 值。
func ensureUploadDataStatementQuote(uploadData map[string]any) map[string]any {
	if uploadData == nil {
		return map[string]any{}
	}
	if raw, ok := uploadData["statement"].(string); ok {
		uploadData["statement"] = descclean.EnsureStatementQuote(raw)
	}
	if intro, ok := uploadData["intro"].(map[string]any); ok && intro != nil {
		if raw, ok := intro["statement"].(string); ok {
			intro["statement"] = descclean.EnsureStatementQuote(raw)
		}
	}
	return uploadData
}

func mapStringAny(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case map[string]string:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[key] = item
		}
		return result
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return map[string]any{}
		}
		decoded := map[string]any{}
		if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
			return decoded
		}
	}
	return map[string]any{}
}

func toStringAny(value any, fallback string) string {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed != "" {
			return trimmed
		}
	case []byte:
		trimmed := strings.TrimSpace(string(typed))
		if trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

// toIntAny 把任意标量转成 int，覆盖 MySQL TINYINT（int8）/ int32 / int64 / float64 / string / []byte 等全部类型。
func toIntAny(value any, fallback int) int {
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
	case float64:
		return int(typed)
	case float32:
		return int(typed)
	case bool:
		if typed {
			return 1
		}
		return 0
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return fallback
		}
		var v int
		if _, err := fmt.Sscanf(trimmed, "%d", &v); err == nil {
			return v
		}
		return fallback
	case []byte:
		return toIntAny(string(typed), fallback)
	default:
		return fallback
	}
}

func resolvePublishExternalLinks(uploadData map[string]any) (string, string) {
	if uploadData == nil {
		return "", ""
	}

	standardized, _ := uploadData["standardized_params"].(map[string]any)

	imdbLink := firstNonEmpty(
		toStringAny(uploadData["imdb_link"], ""),
		toStringAny(uploadData["imdbLink"], ""),
		toStringAny(uploadData["imdb"], ""),
	)
	doubanLink := firstNonEmpty(
		toStringAny(uploadData["douban_link"], ""),
		toStringAny(uploadData["doubanLink"], ""),
		toStringAny(uploadData["douban"], ""),
		toStringAny(uploadData["pt_gen"], ""),
		toStringAny(uploadData["ptgen"], ""),
	)

	if standardized != nil {
		imdbLink = firstNonEmpty(
			imdbLink,
			toStringAny(standardized["imdb_link"], ""),
			toStringAny(standardized["imdbLink"], ""),
			toStringAny(standardized["imdb"], ""),
		)
		doubanLink = firstNonEmpty(
			doubanLink,
			toStringAny(standardized["douban_link"], ""),
			toStringAny(standardized["doubanLink"], ""),
			toStringAny(standardized["douban"], ""),
		)
	}

	return strings.TrimSpace(imdbLink), strings.TrimSpace(doubanLink)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
