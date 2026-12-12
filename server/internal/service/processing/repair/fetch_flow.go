package repair

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

const (
	fetchRepairLogModule           = "迁移-抓取修复"
	fetchRepairMediaLogModule      = "迁移-媒体修复"
	fetchRepairContentLogModule    = "迁移-内容获取"
	fetchRepairScreenshotLogModule = "迁移-截图修复"

	fetchScreenshotValidateWorker = 4
)

var fetchForbiddenMediaPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?is)\[b\]`),
	regexp.MustCompile(`(?is)\[color=[^\]]+\]`),
	regexp.MustCompile(`(?is)\[size=[^\]]+\]`),
	regexp.MustCompile(`(?is)\[/[^\]]+\]`),
	regexp.MustCompile(`★{2,}`),
	regexp.MustCompile(`。{3,}`),
	regexp.MustCompile(`…{2,}`),
	regexp.MustCompile(`……{2,}`),
}

// FetchRepairDeps 描述抓取修复流程需要的外部依赖。
type FetchRepairDeps struct {
	EmitLog          func(taskID, step, message, status string)
	RefreshMediainfo func(payload map[string]any) (map[string]any, int)
	PTGenTokens      map[string]string
	RootConfig       map[string]any
	// ResourceInfoLookup / ResourceInfoSave 是资源信息库的查询与回写入口（由 persist 侧注入）。
	// 为 nil 时抓取流程退化为「无条件请求 PTGen」的旧行为。
	ResourceInfoLookup processingshared.ResourceInfoLookupFunc
	ResourceInfoSave   processingshared.ResourceInfoSaveFunc
}

// ParallelFetchRepairInput 表示并发修复输入。
type ParallelFetchRepairInput struct {
	TaskID               string
	SeedID               string
	SourceSite           string
	SavePath             string
	DownloaderID         string
	TorrentNameForPath   string
	TorrentName          string
	ScreenshotReviewMode string
	Subtitle             string
	ReviewData           parser.ReviewExtractedData
	IMDbLink             string
	DoubanLink           string
	TMDbLink             string
}

// ParallelFetchRepairResult 表示并发修复输出。
type ParallelFetchRepairResult struct {
	ReviewData                parser.ReviewExtractedData
	IMDbLink                  string
	DoubanLink                string
	TMDbLink                  string
	ScreenshotReviewStatus    string
	ScreenshotPreviewRequired bool
}

type contentRepairResult struct {
	Poster     string
	Body       string
	IMDbLink   string
	DoubanLink string
	TMDbLink   string
}

type screenshotsRepairResult struct {
	Screens                   string
	ScreenshotReviewStatus    string
	ScreenshotPreviewRequired bool
}

type screenshotValidateJob struct {
	index int
	url   string
}

type screenshotValidateResult struct {
	index int
	ok    bool
}

// TriggerMediainfoRepairInput 表示抓取链路中触发媒体刷新所需参数。
type TriggerMediainfoRepairInput struct {
	TaskID          string
	SeedID          string
	SavePath        string
	ContentName     string
	DownloaderID    string
	TorrentNamePath string
	CurrentMedia    string
}

// ValidateFetchedMediainfoFormat 判断抓取出的 mediainfo 文本是否满足基础规范。
func ValidateFetchedMediainfoFormat(text string) (bool, string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false, "媒体信息为空"
	}
	sanitized := strings.TrimSpace(parser.SanitizeMediaTextForAnalysis(trimmed))
	if sanitized == "" {
		return false, "媒体信息为空"
	}
	if !parser.IsLikelyMediaInfoText(sanitized) && !parser.IsLikelyBDInfoText(sanitized) {
		return false, "关键字不足"
	}
	for _, pattern := range fetchForbiddenMediaPatterns {
		if pattern.MatchString(sanitized) {
			return false, "命中禁止模式"
		}
	}
	return true, ""
}

// RunParallelFetchRepairs 执行抓取后的数据补全：PTGen 海报/正文、MediaInfo 就绪、截图重建。
// 参数/返回：输入为抓取上下文与源站解析结果；返回合并后的海报/正文/外链/截图/媒体文本。
// 执行顺序：步骤 2（PTGen）与步骤 3（MediaInfo 就绪）并行；步骤 4（截图）依赖步骤 3 的媒体文本。
// 副作用：会发起外部网络请求、执行本地/代理截帧、上传图床，并可能触发媒体信息刷新。
func RunParallelFetchRepairs(input ParallelFetchRepairInput, deps FetchRepairDeps) ParallelFetchRepairResult {
	startedAt := time.Now()
	logx.Infof(fetchRepairLogModule, "并发修复启动 task_id=%s torrent_name=%s", input.TaskID, CompactLogText(input.TorrentName, 200))

	contentResultCh := make(chan contentRepairResult, 1)
	mediaResultCh := make(chan string, 1)

	// 步骤 2（PTGen 海报+正文）与步骤 3（MediaInfo 就绪）互不依赖，并行执行；
	// 步骤 4（截图）需要步骤 3 的媒体文本判定中文字幕/HDR，因此等媒体文本就绪后再跑。
	go func() {
		taskStartedAt := time.Now()
		result := contentRepairResult{}
		defer func() {
			if recovered := recover(); recovered != nil {
				logx.Errorf(fetchRepairContentLogModule, "并发任务异常 task_id=%s err=%v", input.TaskID, recovered)
			}
			logx.Infof(fetchRepairContentLogModule, "并发任务结束 task_id=%s elapsed_ms=%d", input.TaskID, time.Since(taskStartedAt).Milliseconds())
			contentResultCh <- result
		}()

		logx.Infof(fetchRepairContentLogModule, "并发任务开始 task_id=%s", input.TaskID)
		result = runContentRepairTask(input, deps)
	}()

	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				logx.Errorf(fetchRepairMediaLogModule, "媒体就绪任务异常 task_id=%s err=%v", input.TaskID, recovered)
				mediaResultCh <- strings.TrimSpace(input.ReviewData.Mediainfo)
			}
		}()
		mediaResultCh <- resolveFetchMediaText(input, deps)
	}()

	resolvedMedia := <-mediaResultCh

	screenshotInput := input
	if strings.TrimSpace(resolvedMedia) != "" {
		screenshotInput.ReviewData.Mediainfo = resolvedMedia
	}
	screenshotResult := runScreenshotsRepairTask(screenshotInput, deps)

	contentResult := <-contentResultCh

	merged := ParallelFetchRepairResult{
		ReviewData:                input.ReviewData,
		IMDbLink:                  strings.TrimSpace(input.IMDbLink),
		DoubanLink:                strings.TrimSpace(input.DoubanLink),
		TMDbLink:                  strings.TrimSpace(input.TMDbLink),
		ScreenshotReviewStatus:    processingshared.ScreenshotReviewStatusNone,
		ScreenshotPreviewRequired: false,
	}

	if strings.TrimSpace(contentResult.Poster) != "" {
		merged.ReviewData.Poster = contentResult.Poster
	}
	if strings.TrimSpace(contentResult.Body) != "" {
		merged.ReviewData.Body = contentResult.Body
	}
	if strings.TrimSpace(screenshotResult.Screens) != "" {
		merged.ReviewData.Screens = screenshotResult.Screens
	}
	// 媒体文本：把步骤 3 就绪的文本带回结果，供草稿落库时直接使用。
	// 否则草稿仍沿用源站抓取值（可能为空），落库后又会触发一次 MediaInfo 提取。
	if strings.TrimSpace(resolvedMedia) != "" {
		merged.ReviewData.Mediainfo = resolvedMedia
	}
	merged.ScreenshotReviewStatus = processingshared.NormalizeScreenshotReviewStatus(screenshotResult.ScreenshotReviewStatus)
	merged.ScreenshotPreviewRequired = screenshotResult.ScreenshotPreviewRequired

	// 外链：内容任务内部已按「PTGen 覆盖源站」写回三个指针，这里直接采用结果，
	// 不再做「源站优先」的合并，避免同一份 PTGen 结果在两处出现相反口径。
	merged.IMDbLink = firstNonEmpty(strings.TrimSpace(contentResult.IMDbLink), merged.IMDbLink)
	merged.DoubanLink = firstNonEmpty(strings.TrimSpace(contentResult.DoubanLink), merged.DoubanLink)
	merged.TMDbLink = firstNonEmpty(strings.TrimSpace(contentResult.TMDbLink), merged.TMDbLink)
	tmdbBackfillAttempted := false
	merged.TMDbLink = firstNonEmpty(
		merged.TMDbLink,
		backfillTMDbByIMDbIfNeeded(
			merged.TMDbLink,
			merged.IMDbLink,
			&tmdbBackfillAttempted,
			fetchRepairLogModule,
			"并发修复汇总后",
		),
	)
	if strings.TrimSpace(merged.ReviewData.Body) != "" {
		merged.ReviewData.Body = ensureTMDbLinkLineForPTGenIntro(merged.ReviewData.Body, merged.TMDbLink)
	}

	logx.Infof(
		fetchRepairLogModule,
		"并发修复结束 task_id=%s elapsed_ms=%d poster_changed=%t intro_changed=%t screens_changed=%t",
		input.TaskID,
		time.Since(startedAt).Milliseconds(),
		strings.TrimSpace(input.ReviewData.Poster) != strings.TrimSpace(merged.ReviewData.Poster),
		strings.TrimSpace(input.ReviewData.Body) != strings.TrimSpace(merged.ReviewData.Body),
		strings.TrimSpace(input.ReviewData.Screens) != strings.TrimSpace(merged.ReviewData.Screens),
	)

	return merged
}

// Summary 返回并发修复结果摘要，便于日志输出。
func (r ParallelFetchRepairResult) Summary() string {
	return "poster=" + boolText(strings.TrimSpace(r.ReviewData.Poster) != "") +
		" intro=" + boolText(strings.TrimSpace(r.ReviewData.Body) != "") +
		" screens=" + boolText(strings.TrimSpace(r.ReviewData.Screens) != "") +
		" screenshot_review=" + processingshared.NormalizeScreenshotReviewStatus(r.ScreenshotReviewStatus) +
		" screenshot_preview_required=" + boolText(r.ScreenshotPreviewRequired)
}

// TriggerMediainfoRepairDuringFetch 在抓取流程内触发媒体信息修复。
func TriggerMediainfoRepairDuringFetch(input TriggerMediainfoRepairInput, deps FetchRepairDeps) {
	logx.Warnf(fetchRepairMediaLogModule, "媒体信息不合规，开始自动修复 seed_id=%s", input.SeedID)
	emitLog(deps, input.TaskID, "修复媒体信息", "媒体信息不合规，正在自动修复...", "processing")

	if deps.RefreshMediainfo == nil {
		logx.Warnf(fetchRepairMediaLogModule, "媒体信息自动修复跳过 seed_id=%s reason=RefreshMediainfo回调为空", input.SeedID)
		emitLog(deps, input.TaskID, "修复媒体信息", "媒体信息自动修复失败：服务未注册刷新回调", "warning")
		return
	}

	resp, status := deps.RefreshMediainfo(map[string]any{
		"seed_id":           strings.TrimSpace(input.SeedID),
		"save_path":         strings.TrimSpace(input.SavePath),
		"content_name":      strings.TrimSpace(input.ContentName),
		"downloader_id":     strings.TrimSpace(input.DownloaderID),
		"torrent_name":      strings.TrimSpace(input.TorrentNamePath),
		"current_mediainfo": strings.TrimSpace(input.CurrentMedia),
		"force_refresh":     true,
		"priority":          2,
	})
	if status >= 400 {
		message := toStringAny(resp["message"], toStringAny(resp["error"], "未知错误"))
		logx.Warnf(fetchRepairMediaLogModule, "媒体信息自动修复失败 seed_id=%s status=%d message=%s", input.SeedID, status, message)
		emitLog(deps, input.TaskID, "修复媒体信息", "媒体信息自动修复失败："+message, "warning")
		return
	}

	bdinfoAsync, _ := resp["bdinfo_async"].(map[string]any)
	bdinfoStatus := strings.TrimSpace(toStringAny(bdinfoAsync["bdinfo_status"], ""))
	bdinfoTaskID := strings.TrimSpace(toStringAny(bdinfoAsync["bdinfo_task_id"], ""))
	if bdinfoStatus == "processing" && bdinfoTaskID != "" {
		logx.Infof(fetchRepairMediaLogModule, "媒体信息自动修复已转BDInfo seed_id=%s task_id=%s", input.SeedID, bdinfoTaskID)
		emitLog(deps, input.TaskID, "修复媒体信息", "检测到蓝光目录，已启动 BDInfo 后台任务", "info")
		return
	}

	if strings.TrimSpace(toStringAny(resp["mediainfo"], "")) != "" {
		logx.Infof(fetchRepairMediaLogModule, "媒体信息自动修复成功 seed_id=%s", input.SeedID)
		emitLog(deps, input.TaskID, "修复媒体信息", "媒体信息自动修复成功", "success")
		return
	}

	logx.Warnf(fetchRepairMediaLogModule, "媒体信息自动修复未产出有效内容 seed_id=%s", input.SeedID)
	emitLog(deps, input.TaskID, "修复媒体信息", "媒体信息修复未产出有效内容", "warning")
}

func runContentRepairTask(input ParallelFetchRepairInput, deps FetchRepairDeps) contentRepairResult {
	localReview := input.ReviewData
	localIMDb := strings.TrimSpace(input.IMDbLink)
	localDouban := strings.TrimSpace(input.DoubanLink)
	localTMDb := strings.TrimSpace(input.TMDbLink)

	repairContentDuringFetch(
		input.TaskID,
		input.TorrentName,
		input.Subtitle,
		&localReview,
		&localIMDb,
		&localDouban,
		&localTMDb,
		deps,
	)

	return contentRepairResult{
		Poster:     localReview.Poster,
		Body:       localReview.Body,
		IMDbLink:   localIMDb,
		DoubanLink: localDouban,
		TMDbLink:   localTMDb,
	}
}

func runScreenshotsRepairTask(input ParallelFetchRepairInput, deps FetchRepairDeps) screenshotsRepairResult {
	localReview := input.ReviewData

	reviewStatus, previewRequired := repairScreenshotsDuringFetch(
		input.TaskID,
		input.SeedID,
		input.SavePath,
		input.DownloaderID,
		input.TorrentNameForPath,
		input.TorrentName,
		input.ScreenshotReviewMode,
		&localReview,
		deps,
	)

	return screenshotsRepairResult{
		Screens:                   localReview.Screens,
		ScreenshotReviewStatus:    processingshared.NormalizeScreenshotReviewStatus(reviewStatus),
		ScreenshotPreviewRequired: previewRequired,
	}
}

// repairContentDuringFetch 获取海报与正文：资源信息库优先，库内没有再走 PTGen。
// 参数/返回：reviewData 原地更新海报/正文；imdbLink/doubanLink/tmdbLink 原地更新；无返回值。
// 失败场景：PTGen 与全部兜底都取不到时保留源站内容，仅写 warning 日志，不中断抓取。
// 副作用：会发起 PTGen/豆瓣/TMDb/IMDb 网络请求；可能重写正文里的旧外链文本；可能写 resource_info。
//
// 口径（用户确认）：
//   - 先按豆瓣ID > IMDbID > TMDbID 查资源信息库，命中且有海报/正文时直接复用，不再为该字段请求 PTGen。
//   - 库里没有的字段才请求 PTGen：PTGen 返回海报/正文 → 覆盖源站对应字段（原有口径不变）。
//   - PTGen 返回任一外链 → 覆盖源站外链，并同步替换正文里的旧链接文本。
//   - 本次 PTGen 拉到的海报/正文强覆盖写回资源信息库，供后续种子复用。
//   - 取不到的一律保留源站内容，不降级为空。
func repairContentDuringFetch(
	taskID string,
	torrentName string,
	subtitle string,
	reviewData *parser.ReviewExtractedData,
	imdbLink *string,
	doubanLink *string,
	tmdbLink *string,
	deps FetchRepairDeps,
) {
	if reviewData == nil {
		return
	}

	reviewData.Poster = NormalizePosterBBCodeWithConfig(reviewData.Poster, deps.RootConfig)
	sitePosterURL := ""
	if urls := ExtractImageURLsFromText(reviewData.Poster); len(urls) > 0 {
		sitePosterURL = strings.TrimSpace(urls[0])
	}
	sitePosterReachable := sitePosterURL != "" && IsImageURLReachable(sitePosterURL)
	siteBody := strings.TrimSpace(reviewData.Body)
	siteBodyComplete := siteBody != "" && checkIntroBodyCompleteness(siteBody).IsComplete

	// 1) 资源信息库优先：命中且带内容时直接复用，避免同一作品反复请求 PTGen。
	libraryPoster, libraryBody := "", ""
	var libraryContent *processingshared.ResourceInfoContent
	if deps.ResourceInfoLookup != nil {
		libraryContent = deps.ResourceInfoLookup(
			strings.TrimSpace(stringValue(doubanLink)),
			strings.TrimSpace(stringValue(imdbLink)),
			strings.TrimSpace(stringValue(tmdbLink)),
		)
	}
	if libraryContent != nil {
		libraryPoster = strings.TrimSpace(libraryContent.Poster)
		libraryBody = strings.TrimSpace(libraryContent.Summary)
	}
	if libraryPoster != "" {
		reviewData.Poster = libraryPoster
		logx.Infof(fetchRepairContentLogModule, "海报复用资源信息库 task_id=%s", taskID)
		emitLog(deps, taskID, "获取海报", "已复用资源信息库海报", "success")
	}
	if libraryBody != "" {
		reviewData.Body = libraryBody
		logx.Infof(fetchRepairContentLogModule, "正文复用资源信息库 task_id=%s len=%d", taskID, len([]rune(libraryBody)))
		emitLog(deps, taskID, "获取正文", "已复用资源信息库简介", "success")
	}
	// 库内 ID 能还原标准外链，顺手补齐源站没给的外链（只补空）。
	if libraryContent != nil {
		fillExternalLinkIfEmpty(imdbLink, libraryContent.ImdbID, "imdb", reviewData)
		fillExternalLinkIfEmpty(doubanLink, libraryContent.DoubanID, "douban", reviewData)
		fillExternalLinkIfEmpty(tmdbLink, libraryContent.TmdbID, "tmdb", reviewData)
	}

	logx.Infof(
		fetchRepairContentLogModule,
		"内容获取开始 task_id=%s title=%s site_poster=%t site_poster_reachable=%t site_body_complete=%t library_poster=%t library_body=%t imdb=%s douban=%s tmdb=%s",
		taskID,
		CompactLogText(torrentName, 120),
		sitePosterURL != "",
		sitePosterReachable,
		siteBodyComplete,
		libraryPoster != "",
		libraryBody != "",
		CompactLogText(strings.TrimSpace(stringValue(imdbLink)), 120),
		CompactLogText(strings.TrimSpace(stringValue(doubanLink)), 120),
		CompactLogText(strings.TrimSpace(stringValue(tmdbLink)), 120),
	)

	// 2) 海报与正文都已在库内命中 → 不再请求 PTGen。
	if libraryPoster != "" && libraryBody != "" {
		logx.Infof(fetchRepairContentLogModule, "跳过 PTGen：海报与正文均来自资源信息库 task_id=%s", taskID)
		emitLog(deps, taskID, "获取内容", "海报与简介均复用资源信息库，跳过 PTGen", "info")
		return
	}

	emitLog(deps, taskID, "获取内容", "正在通过 PTGen 获取海报与正文...", "processing")
	sourceInfo := map[string]any{
		"imdb_link":   strings.TrimSpace(stringValue(imdbLink)),
		"douban_link": strings.TrimSpace(stringValue(doubanLink)),
		"tmdb_link":   strings.TrimSpace(stringValue(tmdbLink)),
	}
	result, fetchErr := FetchMovieInfoBundle(torrentName, subtitle, sourceInfo, deps.PTGenTokens, PTGenNodeSettingsFromRootConfig(deps.RootConfig))

	changes := applyPTGenExternalLinks(reviewData, imdbLink, doubanLink, tmdbLink, result)
	if len(changes) > 0 {
		names := make([]string, 0, len(changes))
		for _, change := range changes {
			names = append(names, change.Name)
			logx.Infof(
				fetchRepairContentLogModule,
				"外链覆盖 task_id=%s type=%s before=%s after=%s",
				taskID,
				change.Name,
				CompactLogText(change.Before, 160),
				CompactLogText(change.After, 160),
			)
		}
		emitLog(deps, taskID, "覆盖外链", "已按 PTGen 结果覆盖外链："+strings.Join(names, "、"), "success")
	}

	switch {
	case libraryPoster != "":
		logx.Infof(fetchRepairContentLogModule, "海报保留资源信息库结果，PTGen 结果不覆盖 task_id=%s", taskID)
	case strings.TrimSpace(result.Poster) != "":
		reviewData.Poster = NormalizePosterBBCodeWithConfig(result.Poster, deps.RootConfig)
		logx.Infof(fetchRepairContentLogModule, "海报按 PTGen 覆盖 task_id=%s", taskID)
		emitLog(deps, taskID, "获取海报", "已使用 PTGen 海报覆盖源站海报", "success")
	case sitePosterReachable:
		logx.Infof(fetchRepairContentLogModule, "PTGen 未返回海报，保留源站海报 task_id=%s url=%s", taskID, CompactLogText(sitePosterURL, 200))
		emitLog(deps, taskID, "获取海报", "PTGen 未返回海报，沿用源站海报", "info")
	default:
		logx.Warnf(fetchRepairContentLogModule, "海报缺失且 PTGen 未返回 task_id=%s site_poster=%t", taskID, sitePosterURL != "")
		emitLog(deps, taskID, "获取海报", "未获取到可用海报，保留源站结果", "warning")
	}

	body := strings.TrimSpace(result.Intro)
	switch {
	case libraryBody != "":
		logx.Infof(fetchRepairContentLogModule, "正文保留资源信息库结果，PTGen 结果不覆盖 task_id=%s", taskID)
	case body != "":
		reviewData.Body = body
		logx.Infof(fetchRepairContentLogModule, "正文按 PTGen 覆盖 task_id=%s len=%d discarded_site_body_len=%d", taskID, len([]rune(body)), len([]rune(siteBody)))
		emitLog(deps, taskID, "获取正文", "已使用 PTGen 正文覆盖源站正文", "success")
	case siteBodyComplete:
		logx.Infof(fetchRepairContentLogModule, "PTGen 未返回正文，保留源站正文 task_id=%s len=%d", taskID, len([]rune(siteBody)))
		emitLog(deps, taskID, "获取正文", "PTGen 未返回正文，沿用源站正文", "info")
	default:
		logx.Warnf(fetchRepairContentLogModule, "正文缺失且 PTGen 未返回 taskID=%s site_body_len=%d", taskID, len([]rune(siteBody)))
		emitLog(deps, taskID, "获取正文", "未获取到完整正文，保留源站结果", "warning")
	}

	if fetchErr != "" {
		logx.Warnf(fetchRepairContentLogModule, "PTGen 内容获取未完全成功 task_id=%s err=%s", taskID, fetchErr)
	}

	// 3) 本次 PTGen 结果写回资源信息库（强覆盖），后续同作品的种子直接命中。
	if deps.ResourceInfoSave != nil && (strings.TrimSpace(result.Poster) != "" || body != "") {
		deps.ResourceInfoSave(processingshared.ResourceInfoPTGenInput{
			Poster:     strings.TrimSpace(reviewData.Poster),
			Body:       strings.TrimSpace(reviewData.Body),
			DoubanLink: strings.TrimSpace(stringValue(doubanLink)),
			IMDbLink:   strings.TrimSpace(stringValue(imdbLink)),
			TMDbLink:   strings.TrimSpace(stringValue(tmdbLink)),
			Title:      strings.TrimSpace(reviewData.Title),
			Source:     strings.TrimSpace(reviewData.Source),
		})
	}
}

// fillExternalLinkIfEmpty 用资源信息库里的 ID 还原标准外链，仅在源站没给该链接时填入。
// 参数/返回：target 为外链指针；externalID 为库内 ID；kind 取 imdb/douban/tmdb；reviewData 同步字段。
// 失败场景：externalID 为空、target 已有值或 kind 未知时不做任何事。
// 副作用：可能写入 target 与 reviewData 的对应外链字段。
func fillExternalLinkIfEmpty(target *string, externalID, kind string, reviewData *parser.ReviewExtractedData) {
	if target == nil {
		return
	}
	id := strings.TrimSpace(externalID)
	if id == "" || strings.TrimSpace(*target) != "" {
		return
	}
	mediaType := ""
	if reviewData != nil {
		mediaType = reviewData.Type
	}
	doubanID, imdbID, tmdbID := "", "", ""
	switch kind {
	case "douban":
		doubanID = id
	case "imdb":
		imdbID = id
	case "tmdb":
		tmdbID = id
	default:
		return
	}
	douban, imdb, tmdb := processingshared.BuildResourceLinks(doubanID, imdbID, tmdbID, mediaType)
	link := ""
	switch kind {
	case "douban":
		link = douban
	case "imdb":
		link = imdb
	case "tmdb":
		link = tmdb
	}
	if link == "" {
		return
	}
	*target = link
	if reviewData != nil {
		switch kind {
		case "douban":
			reviewData.DoubanLink = link
		case "imdb":
			reviewData.IMDbLink = link
		case "tmdb":
			reviewData.TMDbLink = link
		}
	}
}

// externalLinkChange 描述一次外链覆盖的前后值，用于日志与正文同步替换。
type externalLinkChange struct {
	Name   string
	Before string
	After  string
}

// applyPTGenExternalLinks 用 PTGen 返回的外链覆盖源站外链，并同步替换正文里的旧链接文本。
// 参数/返回：reviewData.Body 可能被原地改写；三个外链指针原地更新；返回发生变化的条目。
// 失败场景：PTGen 对应链接为空时保持原值，不返回错误。
// 副作用：可能修改 reviewData.Body。
func applyPTGenExternalLinks(reviewData *parser.ReviewExtractedData, imdbLink, doubanLink, tmdbLink *string, result MovieInfoResult) []externalLinkChange {
	changes := make([]externalLinkChange, 0, 3)

	apply := func(name string, target *string, next string) {
		next = strings.TrimSpace(next)
		if target == nil || next == "" {
			return
		}
		before := strings.TrimSpace(*target)
		if before == next {
			return
		}
		*target = next
		changes = append(changes, externalLinkChange{Name: name, Before: before, After: next})
	}

	apply("豆瓣", doubanLink, result.Douban)
	apply("IMDb", imdbLink, result.IMDb)
	if tmdbLink != nil {
		apply("TMDb", tmdbLink, normalizeTMDbLinkKind(strings.TrimSpace(*tmdbLink), strings.TrimSpace(result.TMDb)))
	}

	if reviewData == nil || len(changes) == 0 {
		return changes
	}
	body := reviewData.Body
	for _, change := range changes {
		if change.Before == "" || body == "" {
			continue
		}
		body = strings.ReplaceAll(body, change.Before, change.After)
	}
	reviewData.Body = body
	return changes
}

func repairScreenshotsDuringFetch(
	taskID string,
	seedID string,
	savePath string,
	downloaderID string,
	torrentNameForPath string,
	contentName string,
	screenshotReviewMode string,
	reviewData *parser.ReviewExtractedData,
	deps FetchRepairDeps,
) (string, bool) {
	reviewStatus := processingshared.ScreenshotReviewStatusNone
	previewRequired := false
	mode := processingshared.NormalizeScreenshotReviewMode(screenshotReviewMode)
	if reviewData == nil {
		return reviewStatus, previewRequired
	}

	rawURLs := ExtractImageURLsFromText(reviewData.Screens)
	// 只认自有图床（Pixhost / 末日图床）的截图：源站详情页里带的图往往是站内缩略图、
	// 站标（如 hds_logo.png）或第三方图床，数量够也会被当成「截图已就绪」从而跳过重建。
	ownRawURLs := filterOwnImageHostURLs(rawURLs, deps.RootConfig)
	validateStartedAt := time.Now()
	logx.Infof(
		fetchRepairScreenshotLogModule,
		"截图并发校验开始 raw_count=%d own_count=%d dropped_count=%d workers=%d",
		len(rawURLs),
		len(ownRawURLs),
		len(rawURLs)-len(ownRawURLs),
		fetchScreenshotValidateWorker,
	)
	validURLs := filterReachableImageURLsConcurrently(ownRawURLs, fetchScreenshotValidateWorker)
	logx.Infof(fetchRepairScreenshotLogModule, "截图并发校验结束 raw_count=%d own_count=%d valid_count=%d elapsed_ms=%d", len(rawURLs), len(ownRawURLs), len(validURLs), time.Since(validateStartedAt).Milliseconds())

	configuredScreenshotCount := ScreenshotCountFromConfig(deps.RootConfig)
	_, isBDInfo, _ := processingmedia.ValidateMediaInfoFormat(reviewData.Mediainfo)
	hdrInfo := processingmedia.ExtractHDRInfoFromMediaText(reviewData.Mediainfo, isBDInfo)
	hasHDR := strings.TrimSpace(hdrInfo.StandardTag) != ""
	if len(validURLs) >= configuredScreenshotCount && hasHDR {
		reviewData.Screens = ToBBCodeImages(validURLs)
		logx.Infof(fetchRepairScreenshotLogModule, "截图校验通过 valid_count=%d required_count=%d hdr=%s", len(validURLs), configuredScreenshotCount, hdrInfo.StandardTag)
		emitLog(deps, taskID, "修复截图", "截图校验通过", "success")
		return reviewStatus, previewRequired
	}

	rebuildReason := "截图缺失或失效"
	switch {
	case !hasHDR:
		rebuildReason = "种子不是 HDR"
	case len(validURLs) == 0 && len(rawURLs) > 0:
		rebuildReason = "源站截图不是本站图床"
	}
	logx.Warnf(
		fetchRepairScreenshotLogModule,
		"开始自动重建截图 raw_count=%d valid_count=%d required_count=%d hdr=%s reason=%s",
		len(rawURLs),
		len(validURLs),
		configuredScreenshotCount,
		hdrInfo.StandardTag,
		rebuildReason,
	)
	emitLog(deps, taskID, "修复截图", rebuildReason+"，正在自动重建...", "processing")

	payload := map[string]any{
		"save_path":      strings.TrimSpace(savePath),
		"downloader_id":  strings.TrimSpace(downloaderID),
		"torrent_name":   strings.TrimSpace(torrentNameForPath),
		"content_name":   strings.TrimSpace(contentName),
		"current_images": reviewData.Screens,
	}
	// 媒体文本已由步骤 3（resolveFetchMediaText）统一就绪，这里直接复用，
	// 不再在截图任务内部按需刷新，避免两路各自触发一次提取。
	resolvedMedia := strings.TrimSpace(reviewData.Mediainfo)
	sourceInfo := map[string]any{
		"main_title": strings.TrimSpace(contentName),
		"mediainfo":  resolvedMedia,
	}
	usePendingReview, previewDecisionErr := ShouldUseScreenshotPreview(ScreenshotGenerateInput{
		Payload:     payload,
		SourceInfo:  sourceInfo,
		ContentName: contentName,
		RootConfig:  deps.RootConfig,
	})
	if previewDecisionErr != nil {
		logx.Warnf(fetchRepairScreenshotLogModule, "截图字幕流探测失败，继续按自动重建处理 task_id=%s err=%v", taskID, previewDecisionErr)
	} else if usePendingReview {
		reviewStatus = processingshared.ScreenshotReviewStatusPending
		if mode == processingshared.ScreenshotReviewModeInteractive {
			previewRequired = true
			if len(validURLs) > 0 {
				reviewData.Screens = ToBBCodeImages(validURLs)
			} else {
				reviewData.Screens = ""
			}
			logx.Warnf(fetchRepairScreenshotLogModule, "字幕未被明确识别为中文字幕，单条抓取改走候选截图选择 task_id=%s", taskID)
			emitLog(deps, taskID, "修复截图", "字幕未被明确识别为中文字幕，等待前端候选截图选择", "warning")
			return reviewStatus, previewRequired
		}
		logx.Warnf(fetchRepairScreenshotLogModule, "字幕未被明确识别为中文字幕，本次截图将标记为待人工确认 task_id=%s", taskID)
		emitLog(deps, taskID, "修复截图", "字幕未被明确识别为中文字幕，将自动生成截图并标记为待人工确认", "warning")
	}
	generatedURLs, err := GenerateAndUploadScreenshots(ScreenshotGenerateInput{
		Payload:     payload,
		SourceInfo:  sourceInfo,
		ContentName: contentName,
		RootConfig:  deps.RootConfig,
	})
	if err == nil && len(generatedURLs) > 0 {
		reviewData.Screens = ToBBCodeImages(generatedURLs)
		logx.Infof(fetchRepairScreenshotLogModule, "截图自动重建成功 generated_count=%d", len(generatedURLs))
		if processingshared.NeedsScreenshotManualReview(reviewStatus) {
			emitLog(deps, taskID, "修复截图", "截图自动重建成功，请在审查时人工确认字幕时间点", "warning")
		} else {
			emitLog(deps, taskID, "修复截图", "截图自动重建成功", "success")
		}
		return reviewStatus, previewRequired
	}

	if len(validURLs) > 0 {
		reviewData.Screens = ToBBCodeImages(validURLs)
		logx.Warnf(fetchRepairScreenshotLogModule, "截图自动重建失败，回退保留可用截图 valid_count=%d err=%v", len(validURLs), err)
		emitLog(deps, taskID, "修复截图", "截图重建失败，已回退保留可用截图", "warning")
		return processingshared.ScreenshotReviewStatusNone, false
	}

	// 自有图床一张可用截图都没有时，才回头校验源站第三方截图作为最后兜底：
	// 重建失败还硬丢图会让简介彻底没图，宁可保留并明确告警。
	if fallback := filterReachableImageURLsConcurrently(excludeImageURLs(rawURLs, ownRawURLs), fetchScreenshotValidateWorker); len(fallback) > 0 {
		reviewData.Screens = ToBBCodeImages(fallback)
		logx.Warnf(fetchRepairScreenshotLogModule, "截图自动重建失败，最后兜底沿用源站第三方截图 count=%d err=%v", len(fallback), err)
		emitLog(deps, taskID, "修复截图", "截图重建失败，已回退沿用源站截图（非本站图床）", "warning")
		return processingshared.ScreenshotReviewStatusNone, false
	}

	logx.Warnf(fetchRepairScreenshotLogModule, "截图自动重建失败且无可用回退截图 err=%v", err)
	emitLog(deps, taskID, "修复截图", "截图自动重建失败，未获得可用截图", "warning")
	return processingshared.ScreenshotReviewStatusNone, false
}

// resolveFetchMediaText 在抓取阶段把「用于判定中文字幕/HDR/标签的媒体文本」一次性就绪。
// 参数/返回：返回最终可用的 MediaInfo/BDInfo 文本（优先本次刷新结果，失败回退源站抓取值）。
// 失败场景：刷新回调未注册、刷新失败、未产出有效文本时回退现有文本，不返回错误。
// 副作用：可能触发一次同步媒体提取（本地 ffprobe 或盒子代理）并写库；蓝光会启动 BDInfo 后台任务。
//
// 单飞的原因：截图决策（中文字幕）、标签（HDR/音轨语种）与编码/媒介纠偏都依赖同一份媒体文本。
// 之前由截图任务内部按需刷新，流程重排后若两路各自刷新，会重复提取、互相覆盖 mediainfo，
// 甚至重复触发 BDInfo 任务，因此收敛为流程里的一个独立步骤。
//   - 现有 MediaInfo 已能明确判断中文字幕 → 直接返回，不额外刷新。
//   - 现有 MediaInfo 判不出中文字幕（缺失/无中文标记）→ 触发一次同步刷新。
//   - 刷新返回蓝光（bdinfo_async.processing）→ 不阻塞，返回现有文本，由 BDInfo 完成回调补全。
//   - 刷新失败 → 回退源站抓取的 MediaInfo。
func resolveFetchMediaText(input ParallelFetchRepairInput, deps FetchRepairDeps) string {
	currentMedia := strings.TrimSpace(input.ReviewData.Mediainfo)
	if currentMedia != "" && mediaTextHasChineseSubtitle(currentMedia) {
		logx.Infof(fetchRepairMediaLogModule, "媒体文本已可判定中文字幕，跳过刷新 task_id=%s", input.TaskID)
		return currentMedia
	}

	if deps.RefreshMediainfo == nil {
		logx.Warnf(fetchRepairMediaLogModule, "媒体信息刷新回调未注册，沿用源站 MediaInfo task_id=%s", input.TaskID)
		return currentMedia
	}

	seedID := strings.TrimSpace(input.SeedID)
	refreshPayload := map[string]any{
		"seed_id":           strings.TrimSpace(seedID),
		"save_path":         strings.TrimSpace(input.SavePath),
		"downloader_id":     strings.TrimSpace(input.DownloaderID),
		"torrent_name":      strings.TrimSpace(input.TorrentNameForPath),
		"content_name":      strings.TrimSpace(input.TorrentName),
		"current_mediainfo": currentMedia,
	}

	logx.Infof(fetchRepairMediaLogModule, "媒体文本判不出中文字幕，触发一次刷新 task_id=%s seed_id=%s current_bytes=%d", input.TaskID, seedID, len(currentMedia))
	refreshResult, statusCode := deps.RefreshMediainfo(refreshPayload)
	if statusCode != 200 {
		logx.Warnf(fetchRepairMediaLogModule, "媒体信息刷新失败，回退源站 MediaInfo task_id=%s status=%d", input.TaskID, statusCode)
		return currentMedia
	}

	if bdInfoAsync, ok := refreshResult["bdinfo_async"].(map[string]any); ok {
		if strings.TrimSpace(toStringAny(bdInfoAsync["bdinfo_status"], "")) == "processing" {
			logx.Infof(fetchRepairMediaLogModule, "蓝光资源转 BDInfo 后台任务，本轮沿用现有媒体文本 task_id=%s", input.TaskID)
			return currentMedia
		}
	}

	newMedia := strings.TrimSpace(toStringAny(refreshResult["mediainfo"], ""))
	if newMedia == "" {
		logx.Warnf(fetchRepairMediaLogModule, "媒体信息刷新未返回有效文本，回退源站 MediaInfo task_id=%s", input.TaskID)
		return currentMedia
	}

	logx.Infof(fetchRepairMediaLogModule, "媒体信息刷新完成 task_id=%s new_bytes=%d has_chinese=%t", input.TaskID, len(newMedia), mediaTextHasChineseSubtitle(newMedia))
	return newMedia
}

func filterReachableImageURLsConcurrently(urls []string, workers int) []string {
	trimmedURLs := make([]string, 0, len(urls))
	for _, url := range urls {
		trimmed := strings.TrimSpace(url)
		if trimmed == "" {
			continue
		}
		trimmedURLs = append(trimmedURLs, trimmed)
	}
	if len(trimmedURLs) == 0 {
		return []string{}
	}
	if workers <= 0 {
		workers = 1
	}
	if workers > len(trimmedURLs) {
		workers = len(trimmedURLs)
	}

	jobs := make(chan screenshotValidateJob, len(trimmedURLs))
	results := make(chan screenshotValidateResult, len(trimmedURLs))

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for job := range jobs {
				results <- screenshotValidateResult{
					index: job.index,
					ok:    IsImageURLReachable(job.url),
				}
			}
		}()
	}

	for idx, url := range trimmedURLs {
		jobs <- screenshotValidateJob{index: idx, url: url}
	}
	close(jobs)

	go func() {
		wg.Wait()
		close(results)
	}()

	okByIndex := make([]bool, len(trimmedURLs))
	for res := range results {
		if res.index >= 0 && res.index < len(okByIndex) {
			okByIndex[res.index] = res.ok
		}
	}

	reachable := make([]string, 0, len(trimmedURLs))
	for idx, ok := range okByIndex {
		if !ok {
			continue
		}
		reachable = appendUniqueURL(reachable, trimmedURLs[idx])
	}
	return reachable
}

func emitLog(deps FetchRepairDeps, taskID, step, message, status string) {
	if deps.EmitLog == nil {
		return
	}
	deps.EmitLog(taskID, step, message, status)
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func appendUniqueURL(items []string, value string) []string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return items
	}
	for _, item := range items {
		if strings.EqualFold(item, trimmed) {
			return items
		}
	}
	return append(items, trimmed)
}

func stringValue(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return *ptr
}
