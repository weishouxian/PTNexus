package autoseed

import (
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

// 自动发种日志模块名：写库的同时也落到进程日志，便于 NAS 上直接 tail 排查。
const moduleAutoSeedLog = "自动发种日志"

// SetLogRepository 注入自动发种日志仓储。
// 参数/返回：repo 为日志仓储；未注入时所有日志写入自动降级为进程日志，不影响主流程。
// 失败场景：无。副作用：无。
func (s *Service) SetLogRepository(repo *repository.AutoSeedLogRepository) {
	if s == nil {
		return
	}
	s.logRepo = repo
}

// ListLogs 分页查询自动发种日志。
// 参数/返回：query 为筛选条件；返回日志列表与总数。
// 失败场景：仓储未初始化时返回空列表，查询失败时返回错误。
// 副作用：只读数据库。
func (s *Service) ListLogs(query repository.AutoSeedLogQuery) ([]repository.AutoSeedLog, int64, error) {
	if s == nil || s.logRepo == nil {
		return []repository.AutoSeedLog{}, 0, nil
	}
	return s.logRepo.List(query)
}

// ClearLogs 清空自动发种日志。
// 参数/返回：无参数；返回删除行数。
// 失败场景：仓储未初始化时返回 0，删除失败时返回错误。
// 副作用：清空 auto_seed_logs 表。
func (s *Service) ClearLogs() (int64, error) {
	if s == nil || s.logRepo == nil {
		return 0, nil
	}
	return s.logRepo.Clear()
}

// appendLog 写一条自动发种日志（写库 + 进程日志）。
//
// 参数/返回：item 为关联记录（可为 nil，此时仅落 name/torrent_id）；stage 为流程阶段；status 为结果；message 为文案。
// 失败场景：写库失败只记进程日志，不阻断发种主流程。
// 副作用：向 auto_seed_logs 追加一行。
//
// 日志文案统一由调用方拼好（含资源名与站点名），这里只做裁剪与去重后的落库。
func (s *Service) appendLog(item *repository.AutoSeedItem, stage, status, message string) {
	s.appendRuleLog(nil, item, stage, status, message)
}

// appendRuleLog 写一条自动发种日志，并补齐「下载器 / 源站」归属。
//
// 参数/返回：rule 为规则（可为 nil，RSS 拉取等规则级事件使用）；item 为自动发种记录（可为 nil）；
// stage/status/message 同 appendLog。
// 失败场景：写库失败只记进程日志，不阻断主流程。
// 副作用：向 auto_seed_logs 追加一行；前端按全局下载器筛选日志依赖这里填的 downloader_id。
func (s *Service) appendRuleLog(rule *repository.AutoSeedRule, item *repository.AutoSeedItem, stage, status, message string) {
	message = strings.TrimSpace(message)
	if message == "" {
		return
	}
	status = strings.TrimSpace(status)
	if status == "" {
		status = repository.AutoSeedLogStatusInfo
	}
	record := repository.AutoSeedLog{
		Stage:   strings.TrimSpace(stage),
		Status:  status,
		Message: message,
	}
	if rule != nil {
		record.DownloaderID = strings.TrimSpace(rule.DownloaderID)
		record.SourceSite = strings.TrimSpace(rule.SourceSite)
		record.Name = strings.TrimSpace(rule.Name)
	}
	if item != nil {
		record.ItemID = item.ID
		if torrentID := strings.TrimSpace(item.TorrentID); torrentID != "" {
			record.TorrentID = torrentID
		}
		if name := strings.TrimSpace(item.Name); name != "" {
			record.Name = name
		}
		if site := strings.TrimSpace(item.SourceSite); site != "" {
			record.SourceSite = site
		}
		// 记录自身的下载器优先：规则改过下载器后，历史日志仍应跟着当时的记录走。
		if downloaderID := strings.TrimSpace(item.DownloaderID); downloaderID != "" {
			record.DownloaderID = downloaderID
		}
	}
	if status == repository.AutoSeedLogStatusFailed {
		logx.Warnf(moduleAutoSeedLog, "%s", message)
	} else {
		logx.Infof(moduleAutoSeedLog, "%s", message)
	}
	if s == nil || s.logRepo == nil {
		return
	}
	if err := s.logRepo.Add(record); err != nil {
		logx.Warnf(moduleAutoSeedLog, "写入自动发种日志失败 err=%v message=%s", err, message)
	}
}

// trimLogs 截断日志表，只保留最近 2 万条，避免长期运行后无限膨胀。
// 参数/返回：无参数；失败仅记录进程日志。
// 副作用：删除 auto_seed_logs 中的旧记录。
func (s *Service) trimLogs() {
	if s == nil || s.logRepo == nil {
		return
	}
	if deleted, err := s.logRepo.Trim(20000); err != nil {
		logx.Warnf(moduleAutoSeedLog, "裁剪自动发种日志失败 err=%v", err)
	} else if deleted > 0 {
		logx.Infof(moduleAutoSeedLog, "自动发种日志已裁剪 deleted=%d", deleted)
	}
}

// autoSeedResourceLabel 返回日志里使用的资源称呼：优先名称，其次种子 ID，最后站点。
// 参数/返回：item 为自动发种记录；返回非空文案。
// 失败场景：全部为空时返回「该资源」。
// 副作用：无。
func autoSeedResourceLabel(item *repository.AutoSeedItem) string {
	if item == nil {
		return "该资源"
	}
	return firstNonEmpty(
		strings.TrimSpace(item.Name),
		strings.TrimSpace(item.Subtitle),
		strings.TrimSpace(item.TorrentID),
		"该资源",
	)
}
