package autoseed

import (
	neturl "net/url"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
	processingpersist "github.com/pt-nexus/server/internal/service/processing/persist"
	processingrepair "github.com/pt-nexus/server/internal/service/processing/repair"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

// prepareItemForPublish 在自动发种入队前补齐发布所需数据，并写「获取成功/失败」日志。
//
// 参数/返回：item 为已完成下载的自动发种记录；siteName 为源站名称；
// forceMediaRefresh 为规则级「强制刷新素材」开关，为 true 时无视库里已有 MediaInfo 重新提取；
// 返回最新的种子参数行（可能为空 map）。
//
// 执行顺序（每一步都独立，失败不阻断后续步骤）：
//  1. MediaInfo：库内没有时按下载器实际保存路径提取并回写；
//  2. PTGen：库内没有海报/简介时重新拉取并回写（海报一律转存图床，避免防盗链裂图）；
//  3. 标题重建：用 MediaInfo 的技术参数 + PTGen 年份重写标题（中文主标题换成 PTGen 英文名）。
//
// 失败场景：单步失败只写日志并保留原数据，由发布流程按原有逻辑继续或失败退避。
// 副作用：会调用外部命令（mediainfo/ffprobe）、外部网络（PTGen），并回写 seed_parameters。
func (s *Service) prepareItemForPublish(
	item *repository.AutoSeedItem,
	siteName string,
	forceMediaRefresh bool,
) map[string]any {
	if s == nil || s.repo == nil || item == nil {
		return map[string]any{}
	}
	torrentID := strings.TrimSpace(item.TorrentID)
	if torrentID == "" {
		torrentID = inferTorrentID(*item)
	}
	row := map[string]any{}
	if strings.TrimSpace(torrentID) != "" && strings.TrimSpace(siteName) != "" {
		if fetched, err := s.repo.GetSeedParameter(torrentID, siteName); err == nil {
			row = fetched
		} else {
			logx.Warnf(moduleAutoSeed, "读取种子参数失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
		}
	}
	if strings.TrimSpace(torrentID) == "" || strings.TrimSpace(siteName) == "" {
		return row
	}

	// 1) MediaInfo
	s.ensureItemMediainfo(item, torrentID, siteName, row, forceMediaRefresh)
	// 2) PTGen（海报/简介/外链）
	s.ensureItemPTGen(item, torrentID, siteName, row)
	// 3) 标题重建
	s.rebuildItemTitle(item, torrentID, siteName, row)
	return row
}

// ensureItemMediainfo 确保种子参数里有 MediaInfo，没有则从下载器实际文件提取并回写。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 为当前行（原地更新）；
// force 为规则级「强制刷新素材」开关，为 true 时即使库里已有文本也重新提取（源站自带摘要时尤其需要）。
// 失败场景：找不到下载器任务、文件不可读、mediainfo/ffprobe 不可用时写「获取失败」日志。
// 副作用：可能调用外部命令并回写 seed_parameters.mediainfo。
func (s *Service) ensureItemMediainfo(
	item *repository.AutoSeedItem,
	torrentID, siteName string,
	row map[string]any,
	force bool,
) {
	existing := strings.TrimSpace(toString(row["mediainfo"], ""))
	if !shouldExtractItemMediainfo(existing, force) {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusSuccess,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取成功（已入库）")
		return
	}

	record, ok, err := s.resolveItemCurrentTorrentRecord(*item)
	if err != nil {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败：读取下载器任务出错 "+err.Error())
		return
	}
	if !ok {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败：未在下载器中找到已完成任务")
		return
	}
	savePath := strings.TrimSpace(record.SavePath)
	if savePath == "" {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败：下载器任务缺少保存路径")
		return
	}

	contentName := firstNonEmpty(record.Name, item.Name, item.Subtitle)
	rootConfig := s.rootConfig()
	// 下载器返回的是它自己容器内的路径（如 /downloads/...），必须先按 path_mappings 翻译成本地路径，
	// 否则 stat 一定失败——这正是「天空摘要一直没被替换」的原因。
	translatedSavePath := strings.TrimSpace(downloaderclient.TranslateDownloaderPath(rootConfig, item.DownloaderID, savePath))
	localCandidates := uniqueNonEmptyStrings(translatedSavePath, savePath)
	localErr := "本地路径不可访问"

	// 1) 本地直接提取：映射后的路径优先，原始路径兜底（下载器与本机同挂载时用得上）
	for _, candidate := range localCandidates {
		target, pickErr := processingmedia.PickMediaTarget(candidate)
		if pickErr != nil {
			localErr = pickErr.Error()
			continue
		}
		text, extractErr := processingmedia.ExtractMediaInfo(target)
		if extractErr != nil {
			localErr = extractErr.Error()
			continue
		}
		if strings.TrimSpace(text) == "" {
			localErr = "提取结果为空"
			continue
		}
		s.saveItemMediainfo(item, torrentID, siteName, row, text,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取成功（本次从下载器文件提取）")
		return
	}

	// 2) 盒子代理远程提取：本机没挂载媒体目录时（剧情主机常见），交给 proxy 读下载器那边的文件
	proxyReason := ""
	if strings.TrimSpace(item.DownloaderID) != "" {
		if downloader, decision, decideErr := downloaderclient.DecideProxy(rootConfig, item.DownloaderID); decision.Enabled {
			remoteCandidates := downloaderclient.BuildProxyPathCandidates(
				[]string{savePath, translatedSavePath}, contentName, contentName, false)
			for _, remoteCandidate := range remoteCandidates {
				text, isBDMV, fetchErr := downloader.FetchMediaInfoByProxy(remoteCandidate, contentName)
				if fetchErr != nil {
					proxyReason = fetchErr.Error()
					continue
				}
				if isBDMV {
					s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
						autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败：代理识别为蓝光原盘目录，需走 BDInfo 提取")
					return
				}
				if strings.TrimSpace(text) == "" {
					proxyReason = "代理返回空结果"
					continue
				}
				s.saveItemMediainfo(item, torrentID, siteName, row, text,
					autoSeedResourceLabel(item)+" 资源 mediainfo 获取成功（本次由盒子代理远程提取）")
				return
			}
			if proxyReason == "" {
				proxyReason = "代理未能定位媒体文件"
			}
		} else if decideErr != nil {
			proxyReason = "盒子代理未启用：" + strings.TrimSpace(decision.Reason)
		} else {
			proxyReason = "盒子代理未启用"
		}
	}

	reason := localErr
	if strings.TrimSpace(proxyReason) != "" {
		reason += "；" + proxyReason
	}
	s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
		autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败："+reason)
}

// saveItemMediainfo 把提取到的 MediaInfo 回写种子参数并写成功日志。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 为当前行（原地更新）；
// text 为提取到的媒体文本；logMessage 为完整成功日志文案。
// 失败场景：回写失败只记 warn，不影响发布（内存 row 已更新，本次发布仍用新文本）。
// 副作用：写 seed_parameters 与 auto_seed_logs。
func (s *Service) saveItemMediainfo(
	item *repository.AutoSeedItem,
	torrentID, siteName string,
	row map[string]any,
	text, logMessage string,
) {
	if err := s.repo.UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName, map[string]any{
		"mediainfo":        text,
		"mediainfo_status": "done",
	}); err != nil {
		logx.Warnf(moduleAutoSeed, "回写 mediainfo 失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
	}
	row["mediainfo"] = text
	s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusSuccess, logMessage)
}

// uniqueNonEmptyStrings 去空白并按顺序去重，用于「映射路径 + 原始路径」两个候选只试一次。
func uniqueNonEmptyStrings(items ...string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// shouldExtractItemMediainfo 判断是否需要从下载器文件重新提取 MediaInfo。
// 参数/返回：existing 为库里已有的文本，force 为规则级「强制刷新素材」开关；
// 返回 true 表示需要提取（库里没有，或被要求强制刷新）。
// 失败场景：无。副作用：无。
func shouldExtractItemMediainfo(existing string, force bool) bool {
	return force || strings.TrimSpace(existing) == ""
}

// ensureItemPTGen 确保种子参数里有 PTGen 数据（海报/简介/外链）。//
// 取数顺序（省请求，也避免同一作品被多个种子反复抓）：
//  1. 种子参数行里海报与正文都有 → 直接复用（只做海报图床转存与可达性处理）；
//  2. 缺字段 → 先查资源信息库（按豆瓣ID > IMDbID > TMDbID），命中就用库内值补齐缺的那部分；
//  3. 仍缺 → 才请求 PTGen，且只补空字段；
//  4. 本次 PTGen 拿到的东西强覆盖写回资源信息库，供后续种子复用。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 为当前行（原地更新）。
// 失败场景：库内有记录但内容为空、未配置 PTGen 节点、网络不可达、返回内容为空时写日志说明。
// 副作用：可能发起外部网络请求（PTGen / 图床）并回写 seed_parameters 与 resource_info。
//
// 海报口径：PTGen 返回的是豆瓣（img*.doubanio.com）等第三方原图，带去防盗链，直接写进海报字段
// 会在发布页裂图；因此无论本次新拉取还是「已入库」走短路，海报都要保证是图床直链
// （转存失败时才回退原始链接，并在日志里说明原因）。
func (s *Service) ensureItemPTGen(item *repository.AutoSeedItem, torrentID, siteName string, row map[string]any) {
	poster := strings.TrimSpace(toString(row["poster"], ""))
	body := strings.TrimSpace(toString(row["body"], ""))
	rootConfig := s.rootConfig()
	bridge := s.resourceInfoBridge()
	if poster != "" && body != "" {
		s.transferItemPosterIfNeeded(item, torrentID, siteName, row, poster, rootConfig)
		s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
			autoSeedResourceLabel(item)+" 资源 ptgen 获取成功（海报/简介已入库）")
		return
	}

	// 资源信息库优先：命中就复用库内海报/正文，缺的字段再走 PTGen。
	libraryHit := false
	if bridge != nil {
		info := bridge.Lookup(
			strings.TrimSpace(toString(row["douban_link"], "")),
			strings.TrimSpace(toString(row["imdb_link"], "")),
			strings.TrimSpace(toString(row["tmdb_link"], "")),
		)
		if info != nil {
			// 补齐的字段必须落库：后续流程会重新读 seed_parameters，
			// 只在内存 row 里补会导致海报/简介又变回空。
			before := autoSeedSnapshotFields(row, "poster", "body", "douban_link", "imdb_link", "tmdb_link")
			posterFilled, bodyFilled := processingpersist.FillRowFromResourceInfo(row, info)
			if posterFilled || bodyFilled {
				libraryHit = true
				s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusInfo,
					autoSeedResourceLabel(item)+" 资源信息库命中：已复用海报/简介（"+resourceInfoFilledLabel(posterFilled, bodyFilled)+"）")
			}
			if updates := autoSeedDiffFields(row, before); len(updates) > 0 {
				if err := s.repo.UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName, updates); err != nil {
					logx.Warnf(moduleAutoSeed, "回写资源信息库补齐结果失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
				}
			}
			poster = strings.TrimSpace(toString(row["poster"], ""))
			body = strings.TrimSpace(toString(row["body"], ""))
		}
	}
	if poster != "" && body != "" {
		s.transferItemPosterIfNeeded(item, torrentID, siteName, row, poster, rootConfig)
		s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
			autoSeedResourceLabel(item)+" 资源 ptgen 获取成功（"+libraryHitSummary(libraryHit)+"）")
		return
	}

	contentName := firstNonEmpty(
		strings.TrimSpace(toString(row["title"], "")),
		strings.TrimSpace(toString(row["name"], "")),
		item.Name,
	)
	result, reason := processingrepair.FetchMovieInfoBundle(
		contentName,
		strings.TrimSpace(toString(row["subtitle"], "")),
		map[string]any{
			"imdb_link":   strings.TrimSpace(toString(row["imdb_link"], "")),
			"douban_link": strings.TrimSpace(toString(row["douban_link"], "")),
			"tmdb_link":   strings.TrimSpace(toString(row["tmdb_link"], "")),
		},
		s.ptgenTokens(),
		processingrepair.PTGenNodeSettingsFromRootConfig(rootConfig),
	)
	if strings.TrimSpace(result.Poster) == "" && strings.TrimSpace(result.Intro) == "" {
		if strings.TrimSpace(reason) == "" {
			reason = "未返回海报与简介"
		}
		s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 ptgen 获取失败："+reason)
		return
	}

	ptgenPoster := ""
	updates := map[string]any{}
	if poster == "" && strings.TrimSpace(result.Poster) != "" {
		// 新拉取的海报同样是第三方原图，必须转存图床后再入库。
		normalized, warning := processingrepair.NormalizePosterBBCodeWithConfigDetailed(result.Poster, rootConfig)
		normalized = firstNonEmpty(strings.TrimSpace(normalized), strings.TrimSpace(result.Poster))
		updates["poster"] = normalized
		ptgenPoster = normalized
		if warning != "" {
			logx.Warnf(moduleAutoSeed, "海报转存图床失败已回退原始链接 item_id=%d torrent_id=%s site=%s reason=%s", item.ID, torrentID, siteName, warning)
			s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusInfo,
				autoSeedResourceLabel(item)+" 海报转存图床失败，已保留原始链接："+warning)
		} else if normalized != strings.TrimSpace(result.Poster) {
			s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
				autoSeedResourceLabel(item)+" 海报已转存图床："+normalized)
		}
	}
	ptgenBody := ""
	if body == "" && strings.TrimSpace(result.Intro) != "" {
		updates["body"] = strings.TrimSpace(result.Intro)
		ptgenBody = updates["body"].(string)
	}
	for _, pair := range [][2]string{
		{"imdb_link", result.IMDb},
		{"douban_link", result.Douban},
		{"tmdb_link", result.TMDb},
	} {
		if strings.TrimSpace(toString(row[pair[0]], "")) == "" && strings.TrimSpace(pair[1]) != "" {
			updates[pair[0]] = strings.TrimSpace(pair[1])
		}
	}
	if len(updates) > 0 {
		if err := s.repo.UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName, updates); err != nil {
			logx.Warnf(moduleAutoSeed, "回写 ptgen 数据失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
		}
		for key, value := range updates {
			row[key] = value
		}
	}
	// 本次 PTGen 结果写回资源信息库（强覆盖），后续同作品的种子直接命中，不再请求 PTGen。
	// 海报只写图床直链：本次新拉取的海报已转存；行内原有海报若仍是第三方原图（豆瓣等）则不入库，
	// 否则库内会积累带防盗链的海报，又把发布页搞裂图。
	posterForLibrary := ptgenPoster
	if posterForLibrary == "" {
		if existing := strings.TrimSpace(toString(row["poster"], "")); existing != "" && !autoSeedPosterNeedsImageHostTransfer(existing, rootConfig) {
			posterForLibrary = existing
		}
	}
	if bridge != nil && (posterForLibrary != "" || ptgenBody != "" || len(updates) > 0) {
		bridge.SavePTGen(processingshared.ResourceInfoPTGenInput{
			Poster:      posterForLibrary,
			Body:        firstNonEmpty(ptgenBody, strings.TrimSpace(toString(row["body"], ""))),
			DoubanLink:  strings.TrimSpace(toString(row["douban_link"], "")),
			IMDbLink:    strings.TrimSpace(toString(row["imdb_link"], "")),
			TMDbLink:    strings.TrimSpace(toString(row["tmdb_link"], "")),
			Title:       strings.TrimSpace(toString(row["title"], "")),
			Source:      strings.TrimSpace(toString(row["source"], "")),
			Screenshots: strings.TrimSpace(toString(row["screenshots"], "")),
		})
	}
	s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
		autoSeedResourceLabel(item)+" 资源 ptgen 获取成功（已补齐海报/简介/外链）")
}

// resourceInfoFilledLabel 生成「命中资源信息库后补了哪些字段」的日志文案。
func resourceInfoFilledLabel(posterFilled, bodyFilled bool) string {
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

// libraryHitSummary 区分「本次是库内复用」还是「本次实时抓取」。
func libraryHitSummary(libraryHit bool) string {
	if libraryHit {
		return "已复用资源信息库数据"
	}
	return "已补齐海报/简介/外链"
}

// autoSeedSnapshotFields 记录若干字段的当前值，配合 autoSeedDiffFields 判断补齐时改了哪些字段。
// 参数/返回：row 为种子参数行；keys 为字段名；返回「字段 → 去空白后的值」快照。
// 失败场景：无。
// 副作用：无。
func autoSeedSnapshotFields(row map[string]any, keys ...string) map[string]string {
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		out[key] = strings.TrimSpace(toString(row[key], ""))
	}
	return out
}

// autoSeedDiffFields 对比快照，返回本次新增或变化且非空的字段（用于回写 seed_parameters）。
// 参数/返回：row 为原地更新后的行；before 为快照；返回可直接交给仓储更新的字段表。
// 失败场景：无。
// 副作用：无。
func autoSeedDiffFields(row map[string]any, before map[string]string) map[string]any {
	updates := make(map[string]any, len(before))
	for key, old := range before {
		now := strings.TrimSpace(toString(row[key], ""))
		if now == "" || now == old {
			continue
		}
		updates[key] = now
	}
	return updates
}

// resourceInfoBridge 返回资源信息库桥接器（与自动发种共用同一个数据库连接）。
// 参数/返回：仓储不可用时返回 nil，调用方按「无缓存」继续。
// 失败场景：无。
// 副作用：无。
func (s *Service) resourceInfoBridge() *processingpersist.ResourceInfoBridge {
	if s == nil || s.repo == nil {
		return nil
	}
	return processingpersist.NewResourceInfoBridge(s.repo.ResourceInfoStore())
}

// transferItemPosterIfNeeded 把库里已有的海报转存到配置的图床并回写。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 原地更新 poster；返回是否发生了改写。
// 失败场景：海报为空、已是图床直链、下载或上传失败时返回 false（失败时保留原始链接并写日志）。
// 副作用：可能发起外部网络请求（下载原图 + 上传图床）并回写 seed_parameters.poster。
func (s *Service) transferItemPosterIfNeeded(item *repository.AutoSeedItem, torrentID, siteName string, row map[string]any, poster string, rootConfig map[string]any) bool {
	if strings.TrimSpace(poster) == "" || !autoSeedPosterNeedsImageHostTransfer(poster, rootConfig) {
		return false
	}
	normalized, warning := processingrepair.NormalizePosterBBCodeWithConfigDetailed(poster, rootConfig)
	normalized = strings.TrimSpace(normalized)
	if normalized == "" || normalized == strings.TrimSpace(poster) {
		if warning == "" {
			warning = "转存结果与原链接一致"
		}
		logx.Warnf(moduleAutoSeed, "存量海报转存图床失败 item_id=%d torrent_id=%s site=%s reason=%s", item.ID, torrentID, siteName, warning)
		s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusInfo,
			autoSeedResourceLabel(item)+" 海报转存图床失败，已保留原始链接："+warning)
		return false
	}
	if err := s.repo.UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName, map[string]any{
		"poster": normalized,
	}); err != nil {
		logx.Warnf(moduleAutoSeed, "回写转存海报失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
		return false
	}
	row["poster"] = normalized
	s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
		autoSeedResourceLabel(item)+" 海报已转存图床："+normalized)
	return true
}

// autoSeedPosterNeedsImageHostTransfer 判断海报是否仍是第三方原图（需要转存图床）。
//
// 参数/返回：poster 为海报 BBCode 或纯链接；rootConfig 提供 image_hoster 配置；返回 true 表示需要转存。
// 失败场景：解析不出图片链接时返回 false（不发起无意义请求）。
// 副作用：无（只做字符串与 URL 解析）。
func autoSeedPosterNeedsImageHostTransfer(poster string, rootConfig map[string]any) bool {
	urls := processingrepair.ExtractImageURLsFromText(poster)
	if len(urls) == 0 {
		return false
	}
	parsed, err := neturl.Parse(strings.TrimSpace(urls[0]))
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.Contains(host, "pixhost.to") || strings.Contains(host, "pixhost.cc") {
		return false
	}
	if processingrepair.GetImageHosterFromConfig(rootConfig) == "agsv" {
		base := processingrepair.GetCheveretoConfigFromRootConfig(rootConfig).BaseURL
		if base != "" {
			if baseURL, err := neturl.Parse(base); err == nil && strings.EqualFold(baseURL.Hostname(), host) {
				return false
			}
		}
	}
	return true
}

// rebuildItemTitle 按 MediaInfo + PTGen 年份重建标题，并在变化时回写 seed_parameters。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 为当前行（原地更新）。
// 失败场景：缺少 MediaInfo 或媒体文本无法识别时保留原标题，仅写进程日志。
// 副作用：可能回写 seed_parameters 的 title / title_components。
func (s *Service) rebuildItemTitle(item *repository.AutoSeedItem, torrentID, siteName string, row map[string]any) {
	newTitle, componentsJSON, changed, reason := rebuildTitleFromMedia(item, row)
	if reason != "" {
		logx.Infof(moduleAutoSeed, "自动发种标题重建跳过 item_id=%d reason=%s", item.ID, reason)
		return
	}
	if !changed || strings.TrimSpace(newTitle) == "" {
		return
	}
	oldTitle := strings.TrimSpace(toString(row["title"], ""))
	updates := map[string]any{"title": newTitle}
	if strings.TrimSpace(componentsJSON) != "" {
		updates["title_components"] = componentsJSON
	}
	if err := s.repo.UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName, updates); err != nil {
		logx.Warnf(moduleAutoSeed, "回写重建标题失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
		return
	}
	row["title"] = newTitle
	if strings.TrimSpace(componentsJSON) != "" {
		row["title_components"] = componentsJSON
	}
	s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusSuccess,
		autoSeedResourceLabel(item)+" 标题已按 mediainfo/ptgen 重新生成："+newTitle)
	logx.Infof(moduleAutoSeed, "自动发种标题重建完成 item_id=%d torrent_id=%s site=%s before=%q after=%q", item.ID, torrentID, siteName, oldTitle, newTitle)
}

// ptgenTokens 读取设置页配置的 PTGen 节点鉴权密钥。
// 参数/返回：返回键为 cspt_ptgen_token / doubaninfo_appkey 的令牌表（未配置时为空表）。
// 失败场景：配置不可用时返回空表，PTGen 会按无鉴权节点尝试。
// 副作用：无。
func (s *Service) ptgenTokens() map[string]string {
	tokens := map[string]string{}
	root := s.rootConfig()
	crossSeed, ok := root["cross_seed"].(map[string]any)
	if !ok {
		return tokens
	}
	for _, key := range []string{"cspt_ptgen_token", "doubaninfo_appkey"} {
		if value := strings.TrimSpace(toString(crossSeed[key], "")); value != "" {
			tokens[key] = value
		}
	}
	return tokens
}
