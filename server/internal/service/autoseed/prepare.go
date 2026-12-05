package autoseed

import (
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	processingmedia "github.com/pt-nexus/server/internal/service/processing/media"
	processingrepair "github.com/pt-nexus/server/internal/service/processing/repair"
)

// prepareItemForPublish 在自动发种入队前补齐发布所需数据，并写「获取成功/失败」日志。
//
// 参数/返回：item 为已完成下载的自动发种记录；siteName 为源站名称；返回最新的种子参数行（可能为空 map）。
//
// 执行顺序（每一步都独立，失败不阻断后续步骤）：
//  1. MediaInfo：库内没有时按下载器实际保存路径提取并回写；
//  2. PTGen：库内没有海报/简介时重新拉取并回写；
//  3. 标题重建：用 MediaInfo 的技术参数 + PTGen 年份重写标题（中文主标题换成 PTGen 英文名）。
//
// 失败场景：单步失败只写日志并保留原数据，由发布流程按原有逻辑继续或失败退避。
// 副作用：会调用外部命令（mediainfo/ffprobe）、外部网络（PTGen），并回写 seed_parameters。
func (s *Service) prepareItemForPublish(item *repository.AutoSeedItem, siteName string) map[string]any {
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
	s.ensureItemMediainfo(item, torrentID, siteName, row)
	// 2) PTGen（海报/简介/外链）
	s.ensureItemPTGen(item, torrentID, siteName, row)
	// 3) 标题重建
	s.rebuildItemTitle(item, torrentID, siteName, row)
	return row
}

// ensureItemMediainfo 确保种子参数里有 MediaInfo，没有则从下载器实际文件提取并回写。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 为当前行（原地更新）。
// 失败场景：找不到下载器任务、文件不可读、mediainfo/ffprobe 不可用时写「获取失败」日志。
// 副作用：可能调用外部命令并回写 seed_parameters.mediainfo。
func (s *Service) ensureItemMediainfo(item *repository.AutoSeedItem, torrentID, siteName string, row map[string]any) {
	if existing := strings.TrimSpace(toString(row["mediainfo"], "")); existing != "" {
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
	target, pickErr := processingmedia.PickMediaTarget(savePath)
	if pickErr != nil {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败："+pickErr.Error())
		return
	}
	text, extractErr := processingmedia.ExtractMediaInfo(target)
	if extractErr != nil {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败："+extractErr.Error())
		return
	}
	if strings.TrimSpace(text) == "" {
		s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusFailed,
			autoSeedResourceLabel(item)+" 资源 mediainfo 获取失败：提取结果为空")
		return
	}
	if err := s.repo.UpdateSeedParameterFieldsByTorrentIDAndSiteName(torrentID, siteName, map[string]any{
		"mediainfo":        text,
		"mediainfo_status": "done",
	}); err != nil {
		logx.Warnf(moduleAutoSeed, "回写 mediainfo 失败 item_id=%d torrent_id=%s site=%s err=%v", item.ID, torrentID, siteName, err)
	}
	row["mediainfo"] = text
	s.appendLog(item, repository.AutoSeedLogStageMediainfo, repository.AutoSeedLogStatusSuccess,
		autoSeedResourceLabel(item)+" 资源 mediainfo 获取成功（本次从下载器文件提取）")
}

// ensureItemPTGen 确保种子参数里有 PTGen 数据（海报/简介/外链），缺失时重新拉取并回写。
//
// 参数/返回：item 为自动发种记录；torrentID/siteName 定位种子参数行；row 为当前行（原地更新）。
// 失败场景：未配置 PTGen 节点、网络不可达、返回内容为空时写「获取失败」日志。
// 副作用：可能发起外部网络请求并回写 seed_parameters 的 poster/body/外链。
func (s *Service) ensureItemPTGen(item *repository.AutoSeedItem, torrentID, siteName string, row map[string]any) {
	poster := strings.TrimSpace(toString(row["poster"], ""))
	body := strings.TrimSpace(toString(row["body"], ""))
	if poster != "" || body != "" {
		s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
			autoSeedResourceLabel(item)+" 资源 ptgen 获取成功（海报/简介已入库）")
		return
	}

	rootConfig := s.rootConfig()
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

	updates := map[string]any{}
	if poster == "" && strings.TrimSpace(result.Poster) != "" {
		updates["poster"] = strings.TrimSpace(result.Poster)
	}
	if body == "" && strings.TrimSpace(result.Intro) != "" {
		updates["body"] = strings.TrimSpace(result.Intro)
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
	s.appendLog(item, repository.AutoSeedLogStagePTGen, repository.AutoSeedLogStatusSuccess,
		autoSeedResourceLabel(item)+" 资源 ptgen 获取成功（已补齐海报/简介/外链）")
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
