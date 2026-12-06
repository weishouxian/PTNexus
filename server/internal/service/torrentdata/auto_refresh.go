package torrentdata

import (
	"strings"
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
)

const (
	autoRefreshLogModule          = "定时刷新种子"
	autoRefreshMinIntervalMinutes = 5
	autoRefreshDefaultMinutes     = 30
	autoRefreshMaxIntervalMinutes = 1440
	// autoRefreshHeartbeat 是调度检查的最小节拍：每 30 秒扫一遍，判断哪些下载器到期。
	// 它只做内存判断，不碰网络，因此可以比最小采集间隔（5 分钟）细得多。
	autoRefreshHeartbeat = 30 * time.Second
)

// TrafficCollector 是流量采集能力的最小接口（由 tracker.Service 实现）。
// 定时刷新每跑完一台下载器的种子同步，顺手采一次该台流量，把两条独立轮询合并成一条。
type TrafficCollector interface {
	CollectOnceFor(downloaderID string) int
}

// refreshScheduleState 记录每台下载器上一次执行同步的时间，用于判断是否到期。
// 只放内存：进程重启后全部视为到期，启动即采一轮，行为与原来「启动先采一次」一致。
type refreshScheduleState struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func newRefreshScheduleState() *refreshScheduleState {
	return &refreshScheduleState{last: map[string]time.Time{}}
}

// markRun 记录某台下载器本轮执行时间。
func (st *refreshScheduleState) markRun(downloaderID string, at time.Time) {
	st.mu.Lock()
	st.last[downloaderID] = at
	st.mu.Unlock()
}

// dueSince 返回该下载器距上次执行的时间；从未执行过时返回 (zero, false)。
func (st *refreshScheduleState) dueSince(downloaderID string) (time.Time, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	at, ok := st.last[downloaderID]
	return at, ok
}

// StartAutoRefresh 启动后台定时刷新种子信息任务。
// 复用 RefreshData（即 api/refresh_data 接口）逻辑，按「每台下载器自己的开关与频率」轮询；
// 每台同步结束后顺带采集该台流量，因此「种子数据同步」与「流量采集」共用同一次下载器登录。
// 失败场景：s 为空时直接返回。
// 副作用：启动后台 goroutine，重复调用幂等。
func (s *TorrentDataService) StartAutoRefresh() {
	if s == nil {
		return
	}
	s.refreshOnce.Do(func() {
		go s.runAutoRefresh()
		logx.Infof(autoRefreshLogModule, "定时刷新种子调度器已启动")
	})
}

// StopAutoRefresh 停止后台定时刷新任务，等待 goroutine 退出。
func (s *TorrentDataService) StopAutoRefresh() {
	if s == nil {
		return
	}
	select {
	case <-s.refreshStopCh:
	default:
		close(s.refreshStopCh)
		<-s.refreshDoneCh
	}
}

func (s *TorrentDataService) runAutoRefresh() {
	defer close(s.refreshDoneCh)

	state := newRefreshScheduleState()
	ticker := time.NewTicker(autoRefreshHeartbeat)
	defer ticker.Stop()

	// 启动后立刻跑一轮：重启后内存里没有上次执行时间，全部下载器都视为到期。
	s.refreshDueDownloaders(state)

	for {
		select {
		case <-s.refreshStopCh:
			logx.Infof(autoRefreshLogModule, "定时刷新种子调度器已停止")
			return
		case <-ticker.C:
			s.refreshDueDownloaders(state)
		}
	}
}

// refreshDueDownloaders 扫描全部启用下载器，对「已开启采集且到期」的逐台执行同步 + 采集。
// 参数/返回：state 记录各下载器上次执行时间；无返回。
// 失败场景：单台失败只记录日志，不影响其它下载器；同一时间只跑一台，避免并发登录同一实例。
// 副作用：会向下载器发起网络请求并写库。
func (s *TorrentDataService) refreshDueDownloaders(state *refreshScheduleState) {
	if s == nil || s.cfg == nil || state == nil {
		return
	}
	settings := s.cfg.Get()
	downloaders := resolveTrafficCollectTargets(settings)
	if len(downloaders) == 0 {
		return
	}

	now := time.Now()
	for _, downloader := range downloaders {
		interval := time.Duration(downloader.TrafficCollectIntervalMinutes) * time.Minute
		lastAt, ran := state.dueSince(downloader.ID)
		if ran && now.Sub(lastAt) < interval {
			continue
		}
		// 先记时间再执行：即便本轮失败，也要等满一个间隔再重试，避免失败时每 30 秒狂刷下载器。
		state.markRun(downloader.ID, now)
		s.refreshOneDownloader(downloader)
	}
}

// refreshOneDownloader 同步单台下载器的种子数据，并顺带采集该台流量。
// 参数/返回：downloader 为目标下载器；无返回。
// 失败场景：同步失败只记录日志；同步成功后才采集流量，避免重复登录一台连不上的实例。
// 副作用：同 RefreshData + 流量采集。
func (s *TorrentDataService) refreshOneDownloader(downloader downloaderclient.Downloader) {
	result := s.refreshScheduledFor(downloader.ID)
	if result == nil {
		return
	}
	if ok, _ := result["success"].(bool); !ok {
		return
	}
	s.collectTrafficFor(downloader.ID)
}

// collectTrafficFor 触发指定下载器的一轮流量采集；未注入采集器时静默跳过。
func (s *TorrentDataService) collectTrafficFor(downloaderID string) {
	if s == nil || s.trafficCollector == nil {
		return
	}
	s.trafficCollector.CollectOnceFor(downloaderID)
}

// resolveTrafficCollectTargets 从配置解析出「开启了定时采集」的下载器列表。
// 参数/返回：settings 为配置快照；返回已启用且开启采集的下载器（频率已钳制到 5~1440 分钟）。
// 失败场景：单个下载器配置无效时跳过并记日志。
// 副作用：无，仅解析内存配置。
func resolveTrafficCollectTargets(settings map[string]any) []downloaderclient.Downloader {
	rawDownloaders := toSlice(settings["downloaders"])
	result := make([]downloaderclient.Downloader, 0, len(rawDownloaders))
	for _, raw := range rawDownloaders {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := strings.TrimSpace(toString(item["id"], ""))
		if id == "" || !toBool(item["enabled"], true) {
			continue
		}
		downloader, err := downloaderclient.FromConfig(settings, id)
		if err != nil {
			continue
		}
		if !downloader.TrafficCollectEnabled {
			continue
		}
		minutes := downloader.TrafficCollectIntervalMinutes
		if minutes < autoRefreshMinIntervalMinutes {
			minutes = autoRefreshMinIntervalMinutes
		}
		if minutes > autoRefreshMaxIntervalMinutes {
			minutes = autoRefreshMaxIntervalMinutes
		}
		downloader.TrafficCollectIntervalMinutes = minutes
		result = append(result, downloader)
	}
	return result
}
