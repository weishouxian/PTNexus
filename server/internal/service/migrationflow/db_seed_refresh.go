package migrationflow

import (
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	processingpersist "github.com/pt-nexus/server/internal/service/processing/persist"
	processingrepair "github.com/pt-nexus/server/internal/service/processing/repair"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

const cachedSeedRefreshLogModule = "迁移-缓存补全"

// refreshCachedSeedIfIncomplete 在转种命中数据库缓存后，按字段完整性补齐缺失数据。
// 参数/返回：seed 为读库结果；返回 true 表示写入了新数据，调用方需重新读取后再返回前端。
// 失败场景：读行失败或单个步骤刷新失败只记日志，返回 false/继续后续步骤，不阻断转种。
// 副作用：可能触发 PTGen 请求、媒体信息刷新（含 BDInfo 异步任务）、截图重传图床，并写库。
//
// 口径（用户确认）：
//   - 只补缺失，不覆盖已有值：海报/正文为空才补，外链为空才填。
//   - is_reviewed=true 的行整行跳过（在 BuildSeedDataRefreshPlan 内判定）。
//   - 媒体信息处于 processing（BDInfo 正在跑）时不重复触发。
func (s *MigrateService) refreshCachedSeedIfIncomplete(seed processingpersist.DBSeedLookupResult) bool {
	if s == nil || s.repo == nil {
		return false
	}
	hash := strings.TrimSpace(seed.Hash)
	torrentID := strings.TrimSpace(seed.TorrentID)
	siteName := strings.TrimSpace(seed.SiteName)
	if hash == "" || torrentID == "" || siteName == "" {
		return false
	}

	row, err := s.repo.GetSeedParameterByKey(hash, torrentID, siteName)
	if err != nil || len(row) == 0 {
		return false
	}

	rootConfig := map[string]any{}
	if s.cfg != nil {
		rootConfig = s.cfg.Get()
	}
	plan := processingpersist.BuildSeedDataRefreshPlan(row, processingrepair.ScreenshotCountFromConfig(rootConfig))
	if plan.Empty() {
		return false
	}
	logx.Infof(cachedSeedRefreshLogModule, "缓存数据不完整，开始补全 seed_id=%s 缺失=%s", seed.SeedID, plan.Describe())

	savePath := strings.TrimSpace(toStringAny(row["save_path"]))
	contentName := strings.TrimSpace(toStringAny(row["title"]))
	if contentName == "" {
		contentName = strings.TrimSpace(toStringAny(row["name"]))
	}
	torrentNamePath := strings.TrimSpace(toStringAny(row["name"]))
	downloaderID := strings.TrimSpace(toStringAny(row["downloader_id"]))

	updated := false
	if plan.Content {
		if s.refreshCachedSeedContent(seed, row, contentName, rootConfig) {
			updated = true
		}
	}

	if plan.Mediainfo {
		payload := map[string]any{
			"seed_id":           strings.TrimSpace(seed.SeedID),
			"save_path":         savePath,
			"content_name":      contentName,
			"downloader_id":     downloaderID,
			"torrent_name":      torrentNamePath,
			"current_mediainfo": strings.TrimSpace(toStringAny(row["mediainfo"])),
		}
		resp, status := s.refreshMediainfoAsync(payload)
		if status == 200 {
			updated = true
			logx.Infof(cachedSeedRefreshLogModule, "缓存媒体信息补全完成 seed_id=%s message=%s", seed.SeedID, strings.TrimSpace(toStringAny(resp["message"])))
		} else {
			logx.Warnf(cachedSeedRefreshLogModule, "缓存媒体信息补全失败 seed_id=%s status=%d message=%s", seed.SeedID, status, strings.TrimSpace(toStringAny(resp["message"])))
		}
	}

	if plan.Screenshots {
		if s.refreshCachedSeedScreenshots(seed, row, savePath, contentName, torrentNamePath, downloaderID, rootConfig) {
			updated = true
		}
	}

	return updated
}

// refreshCachedSeedContent 补全缓存行里缺失的海报/正文/外链，只填空值不覆盖已有内容。
//
// 取数顺序（用户确认）：
//  1. 先查资源信息库（按豆瓣ID > IMDbID > TMDbID），命中就把库内海报/正文/外链补进来；
//  2. 补齐后仍缺的字段才请求 PTGen；
//  3. 本次 PTGen 拉到的数据强覆盖写回资源信息库，供后续种子复用。
//
// 参数/返回：返回 true 表示写入了新数据。
// 失败场景：PTGen 取不到内容时仅记日志。
// 副作用：会发起外部网络请求并写库（seed_parameters + resource_info）。
func (s *MigrateService) refreshCachedSeedContent(
	seed processingpersist.DBSeedLookupResult,
	row map[string]any,
	contentName string,
	rootConfig map[string]any,
) bool {
	// 记录补齐前的值，后面统一按 diff 落库，避免多路写入互相覆盖。
	before := map[string]string{}
	for _, key := range []string{"poster", "body", "douban_link", "imdb_link", "tmdb_link"} {
		before[key] = strings.TrimSpace(toStringAny(row[key]))
	}

	bridge := processingpersist.NewResourceInfoBridge(s.repo)
	libraryHit := false
	if bridge != nil {
		info := bridge.Lookup(
			strings.TrimSpace(toStringAny(row["douban_link"])),
			strings.TrimSpace(toStringAny(row["imdb_link"])),
			strings.TrimSpace(toStringAny(row["tmdb_link"])),
		)
		if info != nil {
			posterFilled, bodyFilled := processingpersist.FillRowFromResourceInfo(row, info)
			if posterFilled || bodyFilled {
				libraryHit = true
				logx.Infof(cachedSeedRefreshLogModule, "缓存内容命中资源信息库 seed_id=%s 补齐=%s", seed.SeedID, seedContentFilledLabel(posterFilled, bodyFilled))
			}
		}
	}

	// 资源库补齐后仍缺字段才请求 PTGen。
	if strings.TrimSpace(toStringAny(row["poster"])) == "" || strings.TrimSpace(toStringAny(row["body"])) == "" {
		sourceInfo := map[string]any{
			"imdb_link":   strings.TrimSpace(toStringAny(row["imdb_link"])),
			"douban_link": strings.TrimSpace(toStringAny(row["douban_link"])),
			"tmdb_link":   strings.TrimSpace(toStringAny(row["tmdb_link"])),
		}
		result, errMsg := processingrepair.FetchMovieInfoBundle(
			contentName,
			strings.TrimSpace(toStringAny(row["subtitle"])),
			sourceInfo,
			s.ptgenTokens(),
			processingrepair.PTGenNodeSettingsFromRootConfig(rootConfig),
		)
		if errMsg != "" {
			logx.Warnf(cachedSeedRefreshLogModule, "缓存海报/正文补全未完全成功 seed_id=%s err=%s", seed.SeedID, errMsg)
		}
		ptgenPoster := ""
		if poster := strings.TrimSpace(result.Poster); poster != "" && strings.TrimSpace(toStringAny(row["poster"])) == "" {
			normalized, _ := processingrepair.NormalizePosterBBCodeWithConfigDetailed(poster, rootConfig)
			row["poster"] = normalized
			ptgenPoster = normalized
		}
		ptgenBody := ""
		if body := strings.TrimSpace(result.Intro); body != "" && strings.TrimSpace(toStringAny(row["body"])) == "" {
			row["body"] = body
			ptgenBody = body
		}
		// 外链只补空：缓存里已有的人工确认过的链接不覆盖。
		for _, pair := range [][2]string{
			{"imdb_link", result.IMDb},
			{"douban_link", result.Douban},
			{"tmdb_link", result.TMDb},
		} {
			if link := strings.TrimSpace(pair[1]); link != "" && strings.TrimSpace(toStringAny(row[pair[0]])) == "" {
				row[pair[0]] = link
			}
		}
		// 本次 PTGen 结果强覆盖写回资源信息库。
		if bridge != nil && (ptgenPoster != "" || ptgenBody != "") {
			bridge.SavePTGen(processingshared.ResourceInfoPTGenInput{
				Poster:      ptgenPoster,
				Body:        ptgenBody,
				DoubanLink:  strings.TrimSpace(toStringAny(row["douban_link"])),
				IMDbLink:    strings.TrimSpace(toStringAny(row["imdb_link"])),
				TMDbLink:    strings.TrimSpace(toStringAny(row["tmdb_link"])),
				Title:       strings.TrimSpace(toStringAny(row["title"])),
				Source:      strings.TrimSpace(toStringAny(row["source"])),
				Screenshots: strings.TrimSpace(toStringAny(row["screenshots"])),
			})
		}
	}

	updates := map[string]any{}
	for key, old := range before {
		now := strings.TrimSpace(toStringAny(row[key]))
		if now == "" || now == old {
			continue
		}
		updates[key] = now
	}
	if len(updates) == 0 {
		return libraryHit
	}

	updates["updated_at"] = time.Now().Format("2006-01-02 15:04:05")
	if err := s.repo.UpdateSeedParameterByKey(seed.Hash, seed.TorrentID, seed.SiteName, updates); err != nil {
		logx.Warnf(cachedSeedRefreshLogModule, "缓存海报/正文写库失败 seed_id=%s err=%v", seed.SeedID, err)
		return false
	}
	logx.Infof(cachedSeedRefreshLogModule, "缓存海报/正文补全完成 seed_id=%s fields=%d library=%t", seed.SeedID, len(updates)-1, libraryHit)
	return true
}

// seedContentFilledLabel 生成「资源信息库补了哪些内容」的日志文案。
func seedContentFilledLabel(posterFilled, bodyFilled bool) string {
	switch {
	case posterFilled && bodyFilled:
		return "海报+简介"
	case posterFilled:
		return "海报"
	case bodyFilled:
		return "简介"
	default:
		return "无"
	}
}

// refreshCachedSeedScreenshots 重新截图并写回缓存行（数量取「设置-图床设置-获取图片数量」）。
// 参数/返回：返回 true 表示写入了新数据。
// 失败场景：截图或上传失败时仅记日志，保留原有截图。
// 副作用：会执行 ffmpeg/mpv 截帧并上传图床，然后写库。
func (s *MigrateService) refreshCachedSeedScreenshots(
	seed processingpersist.DBSeedLookupResult,
	row map[string]any,
	savePath string,
	contentName string,
	torrentNamePath string,
	downloaderID string,
	rootConfig map[string]any,
) bool {
	payload := map[string]any{
		"save_path":      savePath,
		"downloader_id":  downloaderID,
		"torrent_name":   torrentNamePath,
		"content_name":   contentName,
		"current_images": strings.TrimSpace(toStringAny(row["screenshots"])),
	}
	sourceInfo := map[string]any{
		"main_title": contentName,
		"mediainfo":  strings.TrimSpace(toStringAny(row["mediainfo"])),
	}
	urls, genErr := processingrepair.GenerateAndUploadScreenshots(processingrepair.ScreenshotGenerateInput{
		Payload:     payload,
		SourceInfo:  sourceInfo,
		ContentName: contentName,
		RootConfig:  rootConfig,
	})
	if genErr != nil || len(urls) == 0 {
		logx.Warnf(cachedSeedRefreshLogModule, "缓存截图补全失败 seed_id=%s err=%v", seed.SeedID, genErr)
		return false
	}

	if err := s.repo.UpdateSeedParameterByKey(seed.Hash, seed.TorrentID, seed.SiteName, map[string]any{
		"screenshots": processingrepair.ToBBCodeImages(urls),
		"updated_at":  time.Now().Format("2006-01-02 15:04:05"),
	}); err != nil {
		logx.Warnf(cachedSeedRefreshLogModule, "缓存截图写库失败 seed_id=%s err=%v", seed.SeedID, err)
		return false
	}
	logx.Infof(cachedSeedRefreshLogModule, "缓存截图补全完成 seed_id=%s count=%d", seed.SeedID, len(urls))
	return true
}
