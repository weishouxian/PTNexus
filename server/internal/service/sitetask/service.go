package sitetask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
)

const (
	logModule = "自动领取任务"
	// 单次请求超时：任务页是普通 HTML，最慢的站点也就几秒。
	taskRequestTimeout = 30 * time.Second
	// 单站单轮总超时：1 次抓取 + N 次领取 + 1 次复核。
	taskRunTimeout = 3 * time.Minute
	// 内置动作（刮刮乐 / 幸运大转盘）单轮总超时：几十到上百次请求 × 5 秒间隔，
	// 再加每次请求耗时，合计十几分钟；沿用上面的 3 分钟会在中途被取消，只跑完一小半。
	builtinRunTimeout = 20 * time.Minute
	maxResponseBytes  = 4 << 20
	// 单轮最多领取多少个任务：防止页面结构异常时一次点上几十个请求。
	maxClaimsPerRun = 20
	// 两次领取之间的间隔：NexusPHP 的 ajax 接口普遍有速率限制，
	// 连点会被 429（实测星陨阁 3 连击就限流），隔一下再点既能领全又不触发站点风控。
	claimInterval = 1200 * time.Millisecond
	// 全局同时抓取站点的上限：「全部立即执行」会一次拉起几十个站，
	// 不限并发既容易被站点限流，也会让容器内存短暂飙高。
	maxConcurrentSites = 5
	// 任务页候选路径（用户口径是 /task.php，部分 NexusPHP 皮肤叫 /tasks.php）。
	defaultTaskPath  = "/task.php"
	defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:128.0) Gecko/20100101 Firefox/128.0"
)

// taskPathCandidates 是标准 NexusPHP 站点的任务页候选路径，按顺序试探。
// 非标准路径的站点（例如彩虹岛用 /selfassess.php）登记在 task_paths.go，
// 由 taskPathCandidatesFor 拼成「站点专属路径 + 标准路径」的完整候选。
var taskPathCandidates = []string{defaultTaskPath, "/tasks.php"}

// SiteTaskRow 是「站点任务」页每一行的数据结构（站点 + 最近一次任务快照）。
//
// 说明：自动领取的计划已经下沉到「站点 + 任务」级别（见 task_plan.go / site_task_configs），
// 这一层只负责「这个站点有哪些任务、上次抓取结果如何」，不再承载执行计划。
type SiteTaskRow struct {
	SiteCode string `json:"site_code"`
	Nickname string `json:"nickname"`
	BaseURL  string `json:"base_url"`

	LastRunAt   string `json:"last_run_at"`
	LastMessage string `json:"last_message"`
	// LastClaimed 是最近一次站点级执行领到的数量。站点级现在只抓取不领取（fetch_only），
	// 新数据恒为 0；字段保留用于兼容历史记录，任务级领取数记在计划行上。
	LastClaimed int `json:"last_claimed"`

	TaskPath       string `json:"task_path"`
	TasksFetchedAt string `json:"tasks_fetched_at"`
	TaskCount      int    `json:"task_count"`
	ClaimableCount int    `json:"claimable_count"`
	ClaimedCount   int    `json:"claimed_count"`
	// PlanCount 是本站已设置自动领取计划的任务数。
	PlanCount int `json:"plan_count"`
	// Signin 是该站的签到能力快照（是否支持签到、今天签没签、上次签到时间）。
	Signin SigninSnapshot `json:"signin"`
	// Running 表示该站点正在执行（手动或到点触发），前端据此显示转圈并轮询。
	Running bool   `json:"running"`
	Tasks   []Task `json:"tasks"`
}

// Service 负责站点任务的抓取、领取与计划维护。
type Service struct {
	siteRepo   *repository.SiteRepository
	stateRepo  *repository.SiteTaskRepository
	configRepo *repository.SiteTaskConfigRepository
	// capRepo 是独立的「签到能力」表：能力是站点级资产，不跟任务快照同生共死（见 repository 注释）。
	capRepo *repository.SiteSigninCapRepository

	mu      sync.Mutex
	running map[string]struct{}
	// siteSem 限制全局同时抓取的站点数（nil 表示不限制）。
	siteSem chan struct{}
}

// NewService 创建自动领取任务服务。
// 参数/返回：capRepo 可为 nil（旧调用方/测试），此时签到能力退回 site_task_states 的列。
func NewService(siteRepo *repository.SiteRepository, stateRepo *repository.SiteTaskRepository, configRepo *repository.SiteTaskConfigRepository, capRepo *repository.SiteSigninCapRepository) *Service {
	return &Service{
		siteRepo:   siteRepo,
		stateRepo:  stateRepo,
		configRepo: configRepo,
		capRepo:    capRepo,
		running:    map[string]struct{}{},
		siteSem:    make(chan struct{}, maxConcurrentSites),
	}
}

// siteTarget 是一次任务抓取所需的站点快照。
type siteTarget struct {
	SiteCode string
	Nickname string
	BaseURL  string
	Cookie   string
}

// List 返回全部「有凭据站点」的自动领取任务视图（未配置的站点也会出现，便于一次性设置）。
// 参数/返回：无参数；返回按站点昵称排序的行。
// 失败场景：站点或配置查询失败。
// 副作用：无（只读）。
func (s *Service) List() ([]SiteTaskRow, error) {
	if s == nil || s.siteRepo == nil {
		return nil, nil
	}
	targets, err := s.credentialTargets()
	if err != nil {
		return nil, err
	}
	states := map[string]repository.SiteTaskState{}
	if s.stateRepo != nil {
		items, err := s.stateRepo.List()
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			states[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
		}
	}

	// 已设置计划的任务数（按站点汇总），用于「站点任务」列表的提示。
	planCounts := map[string]int{}
	if s.configRepo != nil {
		if configs, err := s.configRepo.List(); err == nil {
			for _, config := range configs {
				planCounts[strings.ToLower(strings.TrimSpace(config.SiteCode))]++
			}
		}
	}

	// 签到状态优先读能力表（最近一次执行结果），能力本身由静态签到清单决定，
	// 历史行里残留的旧探测结论不会再把「已配置签到页」的站点误标成无签到。
	caps := map[string]repository.SiteSigninCap{}
	if s.capRepo != nil {
		if items, err := s.capRepo.List(); err == nil {
			for _, item := range items {
				caps[strings.ToLower(strings.TrimSpace(item.SiteCode))] = item
			}
		} else {
			logx.Warnf(logModule, "读取签到能力表失败 err=%v", err)
		}
	}

	rows := make([]SiteTaskRow, 0, len(targets))
	for _, target := range targets {
		key := strings.ToLower(strings.TrimSpace(target.SiteCode))
		state := states[key]
		// 签到行按静态清单现拼：配置了签到页的站点，任务列表里就有「每日签到」这一行（排在最前）。
		signin := signinSnapshotFor(caps[key], state)
		row := SiteTaskRow{
			SiteCode:    target.SiteCode,
			Nickname:    firstNonEmptyText(target.Nickname, target.SiteCode),
			BaseURL:     target.BaseURL,
			LastRunAt:   state.LastRunAt,
			LastMessage: state.LastMessage,
			LastClaimed: state.LastClaimed,
			// 还没抓到过任务页时，按站点登记的首选路径展示 —— 否则前端「打开任务页」
			// 会一律回落到 /task.php，彩虹岛这类非标准路径的站点点开就是 404。
			TaskPath:       firstNonEmptyText(state.TaskPath, defaultTaskPathFor(target.SiteCode)),
			TasksFetchedAt: state.TasksFetchedAt,
			// 内置动作（如 HDvideo 刮刮乐）不来自页面，读取时现拼，避免被快照覆盖；
			// 每日签到同理，能力与当日状态都来自签到清单 + 签到能力表。
			Tasks:     mergeSiteTasks(signin, state, decodeTasks(state.TasksJSON)),
			Signin:    signin,
			PlanCount: planCounts[key],
			Running:   s.isRunning(target.SiteCode),
		}
		row.TaskCount, row.ClaimableCount = countTasks(row.Tasks)
		row.ClaimedCount = countClaimed(row.Tasks)
		rows = append(rows, row)
	}
	return rows, nil
}

// RunNow 立即执行指定站点（异步）。
// 参数/返回：siteCodes 为空表示全部已配置站点，fetchOnly 为 true 时只抓取任务页不领取；
// 返回实际启动的站点数。
// 失败场景：无（单站失败只体现在该站的状态列）。
// 副作用：后台抓取站点任务页；fetchOnly=false 时还会领取可领取任务。两种情况都写库。
//
// 为什么异步：一轮要访问站点多次，同步接口会让前端等到超时；页面改为轮询列表看 running/结果。
//
// 为什么要有 fetchOnly：站点级的唯一入口本来是「抓取并领取」，配计划前想先看任务清单
// 就得点它，结果把站点上所有可领取任务一并领了。抓取快照与领取动作必须能分开。
func (s *Service) RunNow(siteCodes []string, fetchOnly bool) int {
	if s == nil || s.stateRepo == nil {
		return 0
	}
	wanted := make(map[string]struct{}, len(siteCodes))
	for _, code := range siteCodes {
		if trimmed := strings.TrimSpace(code); trimmed != "" {
			wanted[strings.ToLower(trimmed)] = struct{}{}
		}
	}
	targets, err := s.credentialTargets()
	if err != nil {
		logx.Warnf(logModule, "读取站点列表失败 err=%v", err)
		return 0
	}
	started := 0
	for _, target := range targets {
		if len(wanted) > 0 {
			if _, ok := wanted[strings.ToLower(target.SiteCode)]; !ok {
				if _, ok := wanted[strings.ToLower(target.Nickname)]; !ok {
					continue
				}
			}
		}
		if target.Cookie == "" {
			continue
		}
		if s.startRun(target, false, fetchOnly) {
			started++
		}
	}
	return started
}

// startRun 在后台跑一轮（同一站点同时只允许一轮）。
// 参数/返回：target 为站点快照，scheduled 表示是否由调度器按计划触发（决定是否推进轮次），
// fetchOnly 表示本轮只抓取任务页、不提交领取请求；返回是否真正启动（已在执行时返回 false）。
// 失败场景：无（失败写该站状态）。
// 副作用：写库并访问站点。
func (s *Service) startRun(target siteTarget, scheduled, fetchOnly bool) bool {
	key := strings.ToLower(target.SiteCode)
	if !s.acquire(key) {
		return false
	}
	go func() {
		s.acquireSlot()
		defer func() {
			if recovered := recover(); recovered != nil {
				logx.Warnf(logModule, "自动领取任务 panic site=%s err=%v", target.Nickname, recovered)
			}
			s.releaseSlot()
			s.release(key)
		}()

		ctx, cancel := context.WithTimeout(context.Background(), taskRunTimeout)
		defer cancel()
		s.runOnce(ctx, target, scheduled, fetchOnly)
	}()
	return true
}

// acquire 占用站点执行位（同一站点同一时刻只跑一轮，避免手动与定时撞车）。
func (s *Service) acquire(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.running[key]; exists {
		return false
	}
	s.running[key] = struct{}{}
	return true
}

// release 释放站点执行位。
func (s *Service) release(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, key)
}

// acquireSlot 占一个全局抓取名额（容量由 maxConcurrentSites 控制）。
func (s *Service) acquireSlot() {
	if s == nil || s.siteSem == nil {
		return
	}
	s.siteSem <- struct{}{}
}

// releaseSlot 归还全局抓取名额。
func (s *Service) releaseSlot() {
	if s == nil || s.siteSem == nil {
		return
	}
	select {
	case <-s.siteSem:
	default:
	}
}

// runOnce 执行一轮「抓任务页 → 领取 → 复核 → 落库」。
// fetchOnly 为 true 时省掉领取与复核，只把任务快照落库。
func (s *Service) runOnce(ctx context.Context, target siteTarget, scheduled, fetchOnly bool) {
	state, err := s.stateRepo.GetBySiteCode(target.SiteCode)
	if err != nil {
		logx.Warnf(logModule, "读取站点任务配置失败 site=%s err=%v", target.Nickname, err)
		return
	}
	state.SiteCode = target.SiteCode
	state.Nickname = firstNonEmptyText(target.Nickname, state.Nickname)

	start := time.Now()
	result := s.execute(ctx, target, state.TaskPath, fetchOnly)
	logx.Infof(logModule, "任务执行完成 site=%s status=%s claimed=%d tasks=%d fetch_only=%t cost=%s msg=%s",
		target.Nickname, result.Status, result.Claimed, len(result.Tasks), fetchOnly, time.Since(start).Round(time.Second), result.Message)

	state.TaskPath = firstNonEmptyText(result.TaskPath, state.TaskPath)
	state.TasksJSON = encodeTasks(result.Tasks)
	state.TasksFetchedAt = formatTaskTime(time.Now())
	state.LastRunAt = formatTaskTime(time.Now())
	state.LastStatus = result.Status
	state.LastMessage = truncateRunes(result.Message, 480)
	state.LastClaimed = result.Claimed
	if scheduled {
		// 计划轮次只在「到点触发」时推进；手动执行不改变排期，否则用户点几次「立即执行」就把序列带偏。
		// 注意：本轮即使失败（Cookie 失效、站点 404）也要推进 —— 否则 next_run_at 一直停在过去，
		// 调度器每 30 秒就会重试一次失败站点。
		if next, runs, err := resolveNextRun(state.FirstRunAt, state.IntervalValue, state.IntervalUnit, state.DelayMinutes, state.RunsDone+1, time.Now()); err == nil {
			state.NextRunAt = next
			state.RunsDone = runs
		} else {
			// 配置缺基准时间/间隔（正常保存流程不会出现）：清空下次时间，避免死循环重试。
			logx.Warnf(logModule, "站点计划无效，已停止自动执行 site=%s err=%v", target.Nickname, err)
			state.NextRunAt = ""
		}
	}
	if err := s.stateRepo.Save(state); err != nil {
		logx.Warnf(logModule, "写入任务执行结果失败 site=%s err=%v", target.Nickname, err)
	}
}

// runResult 是一轮执行的结论。
type runResult struct {
	Status   string
	Message  string
	Claimed  int
	TaskPath string
	Tasks    []Task
}

// execute 抓取任务页、领取可领取任务并复核。
// 参数/返回：target 为站点快照，preferPath 为上次成功使用的路径（空则按候选顺序试），
// fetchOnly 为 true 时只抓取并解析任务页，不提交任何领取请求。
// 失败场景：Cookie 失效、站点无任务页、解析失败；这些都以 Status=fail 返回。
// 副作用：向站点发起多次请求（fetchOnly 时只发抓取请求）。
func (s *Service) execute(ctx context.Context, target siteTarget, preferPath string, fetchOnly bool) runResult {
	base := normalizeBaseURL(target.BaseURL)
	if base == "" {
		return runResult{Status: "fail", Message: "站点缺少域名（base_url）"}
	}
	if strings.TrimSpace(target.Cookie) == "" {
		return runResult{Status: "fail", Message: "未配置 Cookie，任务页需要登录态"}
	}

	pageURL, page, path, err := fetchTaskPage(ctx, target.SiteCode, base, target.Cookie, preferPath)
	if err != nil {
		return runResult{Status: "fail", Message: err.Error()}
	}
	dumpTaskPage(target.SiteCode, path, page)

	tasks, parseErr := parseTaskPageForSite(target.SiteCode, page, pageURL)
	if parseErr != nil {
		return runResult{Status: "fail", Message: parseErr.Error(), TaskPath: path}
	}
	if len(tasks) == 0 {
		return runResult{
			Status:   "fail",
			Message:  "任务页没有识别到任务条目（站点可能已改版，或该站没有任务系统）",
			TaskPath: path,
		}
	}
	if fetchOnly {
		// 只抓取模式：抓完就结束，不构造领取请求、不碰站点的 ajax 接口。
		// 这样「先看有哪些任务，再挑一个设计划」不会顺带把其他任务全领了。
		return runResult{
			Status:   "ok",
			Message:  fmt.Sprintf("已抓取 %d 个任务（可领取 %d 个，本次未领取）", len(tasks), countClaimable(tasks)),
			TaskPath: path,
			Tasks:    tasks,
		}
	}

	claimed := 0
	skipped := 0
	throttled := false
	// 单轮领取上限按站点算：彩虹岛考核任务一次只能报一个，多报要白扣报名费（见 siteClaimBudgets）。
	claimBudget := siteClaimBudget(target.SiteCode)
	// busy 表示站点已经有进行中的任务（任务中心只允许一个）：本轮剩下的不用再请求了。
	busy := false
	failures := make([]string, 0, 2)
	for index := range tasks {
		task := &tasks[index]
		if task.Status != "claimable" {
			continue
		}
		if claimed >= claimBudget {
			break
		}
		if throttled {
			// 已被站点限流：本轮剩下的不再硬撞，留给下次执行。
			task.Message = "站点限流，本轮未提交"
			continue
		}
		if busy {
			// 站点已有进行中的任务：剩下的一律不会再被接受，标清楚原因不再发请求。
			task.Message = "站点已有进行中的任务，本轮未提交"
			skipped++
			continue
		}
		if task.plan == nil {
			// 按钮型领取（页面 JS 发请求）：请求格式只有站点知道，交给适配层翻译。
			plan, err := buildSiteClaimPlan(target.SiteCode, base, pageURL, task)
			if err != nil {
				task.Message = truncateRunes(err.Error(), 200)
				failures = append(failures, task.Name)
				logx.Warnf(logModule, "领取任务跳过 site=%s task=%s err=%v", target.Nickname, task.Name, err)
				continue
			}
			task.plan = plan
		}
		// 两次领取之间歇一下，避免触发站点速率限制（ajax 接口基本都有）。
		if claimed+skipped > 0 {
			time.Sleep(claimInterval)
		}
		if err := claimTask(ctx, target.Cookie, pageURL, task); err != nil {
			var busyErr claimBusyError
			if errors.As(err, &busyErr) {
				// 站点已有进行中的任务：剩下的不再提交，本轮到此为止。
				busy = true
				skipped++
				task.Message = "跳过：" + busyErr.Error()
				continue
			}
			var skip claimSkippedError
			if errors.As(err, &skip) {
				// 站点状态限制（已有进行中的任务等）：不是失败，别刷失败记录。
				skipped++
				task.Message = "跳过：" + skip.Error()
				continue
			}
			var backoff claimBackoffError
			if errors.As(err, &backoff) {
				throttled = true
				task.Message = "站点限流（" + backoff.Error() + "），本轮停止领取"
				logx.Warnf(logModule, "站点限流，结束本轮 site=%s task=%s err=%v", target.Nickname, task.Name, err)
				continue
			}
			task.Message = truncateRunes(err.Error(), 200)
			failures = append(failures, task.Name)
			logx.Warnf(logModule, "领取任务失败 site=%s task=%s err=%v", target.Nickname, task.Name, err)
			continue
		}
		claimed++
		task.Status = "claimed"
		task.StatusText = statusLabel("claimed")
		task.ClaimedAt = formatTaskTime(time.Now())
		task.Message = "已领取"
	}

	// 复核：重新抓一次任务页，用站点返回的真实状态覆盖本地乐观标记（领取请求被站点拒绝时能看出来）。
	if claimed > 0 {
		if _, refreshed, _, err := fetchTaskPage(ctx, target.SiteCode, base, target.Cookie, path); err == nil {
			if latest, err := parseTaskPageForSite(target.SiteCode, refreshed, pageURL); err == nil {
				tasks = mergeClaimed(tasks, latest)
			}
		}
	}

	message := fmt.Sprintf("共 %d 个任务，可领取 %d 个", len(tasks), countClaimable(tasks))
	if claimed > 0 {
		message = fmt.Sprintf("已领取 %d 个任务（共 %d 个）", claimed, len(tasks))
	}
	if skipped > 0 {
		message = fmt.Sprintf("%s；%d 个跳过（站点限制）", message, skipped)
	}
	if throttled {
		message = fmt.Sprintf("%s；站点限流，本轮已停止领取（下次执行接着领）", message)
	}
	if len(failures) > 0 {
		message = fmt.Sprintf("%s；领取失败 %d 个：%s", message, len(failures), truncateRunes(strings.Join(failures, "、"), 120))
	}
	status := "ok"
	if claimed == 0 && len(failures) > 0 {
		status = "fail"
	}
	return runResult{Status: status, Message: message, Claimed: claimed, TaskPath: path, Tasks: tasks}
}

// claimTask 执行单个任务的领取动作。
// 参数/返回：cookie 为登录态，pageURL 用于补 Referer，task 携带领取动作。
// 失败场景：请求失败、HTTP 非 2xx、站点返回明显错误文案。
// 副作用：向站点提交一次领取请求。
func claimTask(ctx context.Context, cookie, pageURL string, task *Task) error {
	plan := task.plan
	if plan == nil {
		return fmt.Errorf("未识别到领取动作")
	}
	// 只允许向任务页同域提交：领取请求会带上整份 Cookie，页面里若出现外站地址
	// （被挂马/被劫持的第三方表单）绝不能把登录态送出去。
	if err := ensureSameHost(pageURL, plan.url); err != nil {
		return err
	}
	method := strings.ToUpper(firstNonEmptyText(plan.method, http.MethodPost))
	headers := map[string]string{
		"Cookie":  cookie,
		"Referer": pageURL,
		"Accept":  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	// 站点适配层要求的额外头（ajax 接口要 X-Requested-With 之类）。
	for key, value := range plan.headers {
		if strings.TrimSpace(value) != "" {
			headers[key] = value
		}
	}
	if method == http.MethodGet {
		respBody, status, err := doTaskRequest(ctx, http.MethodGet, plan.url, headers, "")
		if err != nil {
			return err
		}
		return judgeClaimResponse(status, respBody)
	}
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	payload := ""
	if plan.form != nil {
		payload = plan.form.Encode()
	}
	respBody, status, err := doTaskRequest(ctx, http.MethodPost, plan.url, headers, payload)
	if err != nil {
		return err
	}
	return judgeClaimResponse(status, respBody)
}

// ensureSameHost 校验领取地址与任务页同域（防止把 Cookie 提交到页面里出现的外域链接）。
func ensureSameHost(pageURL, targetURL string) error {
	page, err := url.Parse(pageURL)
	if err != nil {
		return fmt.Errorf("任务页地址非法: %w", err)
	}
	target, err := url.Parse(targetURL)
	if err != nil {
		return fmt.Errorf("领取地址非法: %w", err)
	}
	if !strings.EqualFold(page.Host, target.Host) {
		return fmt.Errorf("领取地址不在站点域名内（%s），已跳过", target.Host)
	}
	return nil
}

// judgeClaimResponse 判断领取请求是否被站点接受。
// 参数/返回：status 为 HTTP 状态码，body 为响应体；返回 error 表示明显失败。
// 失败场景：HTTP 非 2xx、正文包含登录页或错误提示。
// 副作用：无。
func judgeClaimResponse(status int, body []byte) error {
	text := string(body)
	// 429/503 是站点限流，不是「领取失败」：本轮应该停下来，下次再领。
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		return claimBackoffError{reason: fmt.Sprintf("HTTP %d", status)}
	}
	if status < 200 || status >= 300 {
		// 新版 NexusPHP 的 CSRF 拦截页长得像正常 HTML（「出于安全原因，本次请求已被拦截」），
		// 直接甩 160 字原文看不出原因，这里点明是 token 问题。
		if status == http.StatusForbidden && (strings.Contains(text, "出于安全原因") || strings.Contains(text, "请求已被拦截")) {
			return fmt.Errorf("站点安全策略拦截（HTTP 403）：领取请求缺少 csrf_token 或 token 已失效")
		}
		return fmt.Errorf("站点返回 HTTP %d：%s", status, snippet(text))
	}
	// 领取接口返回 JSON 的站点（星陨阁 ajax.php）先按 ret/msg 判。
	if err := judgeAjaxClaimResponse(body); err != nil {
		return err
	}
	if isLoginPage(text) {
		return fmt.Errorf("Cookie 已失效（站点返回登录页）")
	}
	// 彩虹岛考核任务（selfassess.php 报名）的两个站点级回答：
	// 同一时间只允许一个进行中的考核任务，撞上了不是本次请求出错，按 busy 结束本轮；
	// 报名费不够则记跳过，免得每轮刷一条红色失败。
	if strings.Contains(text, "不能同时领取多个任务") {
		return claimBusyError{reason: "站点已有进行中的考核任务"}
	}
	if strings.Contains(text, "魔力") && strings.Contains(text, "不足") {
		return claimSkippedError{reason: "魔力值不足，未报名"}
	}
	for _, keyword := range []string{"领取失败", "操作失败", "任务不存在", "任务已结束", "无法领取", "不能领取", "权限不足", "非法请求"} {
		if strings.Contains(text, keyword) {
			return fmt.Errorf("站点提示：%s", truncateRunes(snippet(text), 80))
		}
	}
	return nil
}

// mergeClaimed 用复核后的页面数据覆盖任务状态，保留本地记录的领取时间。
// 参数/返回：before 为领取后的本地状态，after 为复核页面解析结果；返回合并后的列表。
// 失败场景：无。
// 副作用：无。
//
// 匹配顺序：任务 id 优先，其次任务名 —— 站点刷新后 id 不变，名字可能带进度后缀。
func mergeClaimed(before, after []Task) []Task {
	indexByID := make(map[string]int, len(after))
	indexByName := make(map[string]int, len(after))
	for index, task := range after {
		if task.ID != "" {
			indexByID[task.ID] = index
		}
		indexByName[task.Name] = index
	}
	for index := range before {
		item := &before[index]
		target, ok := indexByID[item.ID]
		if !ok || item.ID == "" {
			target, ok = indexByName[item.Name]
		}
		if !ok {
			continue
		}
		latest := after[target]
		// 站点仍显示可领取（复核页面还没刷新/领取被拒）时保留失败说明，别把结论抹成「已领取」。
		if latest.Status == "claimable" && item.Status == "claimed" {
			item.Message = "已提交领取，页面仍显示可领取"
			item.StatusText = latest.StatusText
			continue
		}
		item.Status = latest.Status
		item.StatusText = firstNonEmptyText(latest.StatusText, item.StatusText)
		item.Reward = firstNonEmptyText(latest.Reward, item.Reward)
		item.Progress = firstNonEmptyText(latest.Progress, item.Progress)
		// 列名/列值以复核页面为准（站点一列一列地展示，领取后状态列也会变）。
		if len(latest.Columns) > 0 {
			item.Columns = latest.Columns
			item.Fields = latest.Fields
		}
		if latest.Status == "claimed" && item.ClaimedAt == "" {
			item.ClaimedAt = formatTaskTime(time.Now())
		}
		item.plan = latest.plan
	}
	return before
}

// fetchTaskPage 按候选路径抓取任务页。
// 参数/返回：siteCode 用于取该站点的任务页候选路径（见 task_paths.go），base 为站点根地址，
// cookie 为登录态，preferPath 为上次成功路径；返回页面地址、HTML 与命中的路径。
// 失败场景：所有候选路径都不可用或返回登录页。
// 副作用：向站点发起 1~N 次 GET。
func fetchTaskPage(ctx context.Context, siteCode, base, cookie, preferPath string) (string, string, string, error) {
	candidates := make([]string, 0, len(taskPathCandidates)+1)
	if path := strings.TrimSpace(preferPath); path != "" {
		candidates = append(candidates, path)
	}
	for _, path := range taskPathCandidatesFor(siteCode) {
		if path == strings.TrimSpace(preferPath) {
			continue
		}
		candidates = append(candidates, path)
	}

	headers := map[string]string{
		"Cookie": cookie,
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}
	var lastErr error
	// failures 累积每个候选路径的结论：只留最后一条会把真正的原因盖掉
	//（例如 /task.php 是 Cookie 失效、/tasks.php 是 404，报出来只剩 404）。
	failures := make([]string, 0, len(candidates))
	for _, path := range candidates {
		pageURL := base + path
		body, status, err := doTaskRequest(ctx, http.MethodGet, pageURL, headers, "")
		if err != nil {
			lastErr = err
			failures = append(failures, fmt.Sprintf("%s %v", path, err))
			continue
		}
		text := string(body)
		if status == http.StatusNotFound || status == http.StatusGone {
			lastErr = fmt.Errorf("任务页不存在（%s 返回 HTTP %d）", path, status)
			failures = append(failures, fmt.Sprintf("%s HTTP %d", path, status))
			continue
		}
		if status >= 400 {
			lastErr = fmt.Errorf("任务页请求失败（%s 返回 HTTP %d）", path, status)
			failures = append(failures, fmt.Sprintf("%s HTTP %d", path, status))
			continue
		}
		if isLoginPage(text) {
			lastErr = fmt.Errorf("Cookie 已失效（%s 跳到登录页）", path)
			failures = append(failures, fmt.Sprintf("%s 返回登录页", path))
			continue
		}
		return pageURL, text, path, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未找到任务页")
	}
	if len(failures) > 1 {
		// 多路径都失败时把每条结论都列出来（例如「/task.php 返回登录页；/tasks.php HTTP 404」），
		// 只报最后一条容易把 Cookie 失效这种关键原因藏掉。
		detail := strings.Join(failures, "；")
		for _, item := range failures {
			if strings.Contains(item, "登录页") {
				return "", "", "", fmt.Errorf("Cookie 已失效（%s）", detail)
			}
		}
		return "", "", "", fmt.Errorf("任务页不可用：%s", detail)
	}
	return "", "", "", lastErr
}

// doTaskRequest 发起一次请求并读取响应体。
// 参数/返回：method/url/headers 描述请求，body 为表单编码后的请求体（GET 传空串）；
// 返回响应体、状态码与错误。
// 失败场景：构造请求失败、网络错误、读取失败。
// 副作用：发起网络请求。
func doTaskRequest(ctx context.Context, method, rawURL string, headers map[string]string, body string) ([]byte, int, error) {
	return doTaskRequestWithClient(ctx, &http.Client{Timeout: taskRequestTimeout}, method, rawURL, headers, body)
}

// doTaskRequestWithClient 用调用方持有的客户端发请求。
// 签名签到这类多步接口必须复用同一个客户端及其 CookieJar：首页下发的会话 Cookie
// 要原样带到后续提交和回读，不能每一步都新建客户端丢掉会话。
func doTaskRequestWithClient(ctx context.Context, client *http.Client, method, rawURL string, headers map[string]string, body string) ([]byte, int, error) {
	start := time.Now()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, 0, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	for key, value := range headers {
		if strings.TrimSpace(value) != "" {
			req.Header.Set(key, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		logx.Warnf(logModule, "请求站点失败 method=%s url=%s cost=%s err=%v", method, rawURL, time.Since(start).Round(time.Millisecond), err)
		return nil, 0, fmt.Errorf("请求站点失败: %w", err)
	}
	defer resp.Body.Close()
	// 非 2xx 记一条：多候选路径时只有日志能看出每一条各自的结论。
	if resp.StatusCode >= 400 {
		logx.Warnf(logModule, "站点返回非 2xx method=%s url=%s status=%d cost=%s", method, rawURL, resp.StatusCode, time.Since(start).Round(time.Millisecond))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取响应失败: %w", err)
	}
	return data, resp.StatusCode, nil
}

// credentialTargets 返回所有「填了 Cookie / Passkey」的站点快照。
// 说明：任务页需要登录态，只用 Passkey 的站点也能拿到 Cookie 字段以外的凭据，
// 但真正发起请求时会被 execute 拦下并提示「未配置 Cookie」。
func (s *Service) credentialTargets() ([]siteTarget, error) {
	sites, err := s.siteRepo.ListSites("all")
	if err != nil {
		return nil, err
	}
	targets := make([]siteTarget, 0, len(sites))
	for _, site := range sites {
		code := strings.TrimSpace(mapString(site, "site"))
		nickname := strings.TrimSpace(mapString(site, "nickname"))
		if code == "" {
			continue
		}
		if mapString(site, "cookie") == "" && mapString(site, "passkey") == "" {
			continue
		}
		targets = append(targets, siteTarget{
			SiteCode: code,
			Nickname: nickname,
			BaseURL:  strings.TrimSpace(mapString(site, "base_url")),
			Cookie:   strings.TrimSpace(mapString(site, "cookie")),
		})
	}
	return targets, nil
}

// findTarget 按站点代码或昵称定位一个站点快照。
func (s *Service) findTarget(code string) (siteTarget, error) {
	targets, err := s.credentialTargets()
	if err != nil {
		return siteTarget{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(code))
	for _, target := range targets {
		if strings.ToLower(target.SiteCode) == needle || strings.ToLower(target.Nickname) == needle {
			return target, nil
		}
	}
	return siteTarget{}, fmt.Errorf("站点不存在或未配置凭据：%s", code)
}

// isRunning 判断该站点当前是否在执行。
func (s *Service) isRunning(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, exists := s.running[strings.ToLower(strings.TrimSpace(code))]
	return exists
}

// encodeTasks 把任务列表序列化进库（失败返回空串，不影响主流程）。
func encodeTasks(tasks []Task) string {
	if len(tasks) == 0 {
		return ""
	}
	// plan 里可能带 CSRF token，不落库。
	snapshot := make([]Task, 0, len(tasks))
	for _, task := range tasks {
		copied := task
		copied.plan = nil
		snapshot = append(snapshot, copied)
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return ""
	}
	return string(data)
}

// decodeTasks 把库里的任务快照还原成结构体。
func decodeTasks(raw string) []Task {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return []Task{}
	}
	var tasks []Task
	if err := json.Unmarshal([]byte(trimmed), &tasks); err != nil {
		return []Task{}
	}
	if tasks == nil {
		return []Task{}
	}
	return tasks
}

// countTasks 统计任务总数与可领取数。
func countTasks(tasks []Task) (int, int) {
	claimable := 0
	for _, task := range tasks {
		if task.Status == "claimable" {
			claimable++
		}
	}
	return len(tasks), claimable
}

// countClaimable 统计可领取任务数。
func countClaimable(tasks []Task) int {
	_, claimable := countTasks(tasks)
	return claimable
}

// mapString 从 SQL 行结果里安全取字符串。
func mapString(row map[string]any, key string) string {
	if row == nil {
		return ""
	}
	if value, ok := row[key].(string); ok {
		return value
	}
	if value, ok := row[key].([]byte); ok {
		return string(value)
	}
	return ""
}

// normalizeBaseURL 归一化站点根地址：补协议、去尾部斜杠。
func normalizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimRight(trimmed, "/")
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		trimmed = "https://" + trimmed
	}
	return trimmed
}

// snippet 把响应体裁剪成一行短文本，用于错误信息。
func snippet(body string) string {
	text := normalizeText(spaceRe.ReplaceAllString(body, " "))
	// 去掉标签，只保留可读文字，避免错误信息里塞满 HTML。
	text = normalizeText(stripHTMLTags(text))
	runes := []rune(text)
	if len(runes) > 160 {
		return string(runes[:160]) + "…"
	}
	if text == "" {
		return "(空响应)"
	}
	return text
}

// stripHTMLTags 去掉 HTML 标签（错误提示用，够用即可）。
func stripHTMLTags(text string) string {
	var builder strings.Builder
	depth := 0
	for _, char := range text {
		switch char {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				builder.WriteRune(char)
			}
		}
	}
	return builder.String()
}
