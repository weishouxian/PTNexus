package sitetask

import (
	"strings"
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

const (
	// 调度器轮询间隔：按分钟精度判断是否到点，30 秒足够且不会漏掉某一分钟。
	taskScheduleInterval = 30 * time.Second
	// 一轮同时最多跑几个站点：任务页请求都不重，3 个既能压住总耗时也不至于被站点限频。
	taskScheduleConcurrency = 3
	// 执行日志保留天数：只留最近 30 天，避免日志表无限增长。
	taskLogKeepDays = 30
)

// Scheduler 负责「自动领取任务」的定时执行。
//
// 设计：计划挂在「站点 + 任务」上（site_task_configs），这里每 30 秒扫一次到点的任务，
// 按站点分组后一轮抓一次任务页、依次处理组内任务，并把轮次推进到下一次执行时间。
// 进程重启/停机期间错过的轮次不补跑多次（只补当前这一轮）。
type Scheduler struct {
	service *Service

	stopCh    chan struct{}
	doneCh    chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once

	lastPrune string
}

// NewScheduler 创建自动领取任务调度器。
func NewScheduler(service *Service) *Scheduler {
	return &Scheduler{
		service: service,
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
}

// Start 启动后台调度（幂等）。
func (s *Scheduler) Start() {
	if s == nil || s.service == nil {
		return
	}
	s.startOnce.Do(func() {
		go s.run()
		logx.Infof(logModule, "自动领取任务调度器已启动 检查间隔=%s", taskScheduleInterval)
	})
}

// Stop 停止后台调度。
func (s *Scheduler) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
	select {
	case <-s.doneCh:
	case <-time.After(5 * time.Second):
	}
}

func (s *Scheduler) run() {
	defer close(s.doneCh)
	ticker := time.NewTicker(taskScheduleInterval)
	defer ticker.Stop()
	// 启动即清理一次过期日志（之后每天一次）。
	s.pruneLogs(time.Now())
	for {
		select {
		case <-s.stopCh:
			return
		case now := <-ticker.C:
			s.tick(now)
		}
	}
}

// tick 扫一遍到点的任务，按站点分组后并发执行。
// 参数/返回：now 为当前时间；无返回值。
// 失败场景：读取计划失败时本 tick 跳过。
// 副作用：访问站点并写库/日志。
func (s *Scheduler) tick(now time.Time) {
	due, err := s.service.DueTaskPlans(now)
	if err != nil {
		logx.Warnf(logModule, "读取待执行任务失败 err=%v", err)
		return
	}
	if len(due) > 0 {
		logx.Infof(logModule, "定时执行开始 tasks=%d", len(due))
		s.runGroups(due)
		logx.Infof(logModule, "定时执行完成 tasks=%d", len(due))
	}
	s.pruneLogs(now)
}

// runGroups 按站点分组并发执行（同站任务串行，避免重复抓任务页）。
func (s *Scheduler) runGroups(plans []repository.SiteTaskConfig) {
	groups := make(map[string][]repository.SiteTaskConfig, len(plans))
	order := make([]string, 0, len(plans))
	for _, plan := range plans {
		key := strings.ToLower(strings.TrimSpace(plan.SiteCode))
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], plan)
	}

	sem := make(chan struct{}, taskScheduleConcurrency)
	var wg sync.WaitGroup
	for _, key := range order {
		batch := groups[key]
		wg.Add(1)
		go func(batch []repository.SiteTaskConfig) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			s.service.RunScheduledPlans(batch)
		}(batch)
	}
	wg.Wait()
}

// pruneLogs 每天清理一次过期执行日志（同一天内多次调用只生效一次）。
func (s *Scheduler) pruneLogs(now time.Time) {
	day := formatTaskTime(now)[:10]
	if s.lastPrune == day {
		return
	}
	s.lastPrune = day
	if s.service == nil || s.service.configRepo == nil {
		return
	}
	removed, err := s.service.configRepo.PruneLogs(taskLogKeepDays)
	if err != nil {
		logx.Warnf(logModule, "清理执行日志失败 err=%v", err)
		return
	}
	if removed > 0 {
		logx.Infof(logModule, "已清理 %d 条 %d 天前的执行日志", removed, taskLogKeepDays)
	}
}
