package settings

import (
	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service"
)

type Handler struct {
	settings    *service.SettingsService
	torrents    *repository.TorrentRepository
	torrentData *repository.TorrentDataRepository
	sites       *repository.SiteRepository
	// probe 缓存首页连接探测结果，避免前端刷新频率直接放大成下载器请求量。
	probe *downloaderProbe
}

func New(settings *service.SettingsService, torrents *repository.TorrentRepository, torrentData *repository.TorrentDataRepository, sites *repository.SiteRepository) *Handler {
	return &Handler{settings: settings, torrents: torrents, torrentData: torrentData, sites: sites, probe: newDownloaderProbe()}
}
