package sitetask

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件实现「浏览器代签」：服务端签不了、必须由真实浏览器完成的那一类签到。
//
// 为什么需要它：Cloudflare Turnstile（OurBits 这类站）把 token 交给
// challenges.cloudflare.com 做 siteverify，token 只能由真实浏览器执行 CF 的 JS 换出来，
// 服务端拿 Cookie 拼请求一律失败（实测：空 token 回表单页、假 token 回「没有通过
// Cloudflare challenge」）。硬解只有两条路 —— 付费打码平台或真浏览器；
// PTNexus 选后者，但不在服务器上跑无头浏览器（既重又容易被判定为自动化），
// 而是复用用户本来就装在浏览器里的 Cookie 同步扩展：
//
//	服务端：打开签到页 → 认出 Turnstile → 标记 browser_required，不算失败
//	扩展  ：拉取代签清单 → 后台标签打开签到页 → 页面自己过验证并提交 → 关标签
//	服务端：收到回报后重新抓一次签到页，用页面真实状态落库（成功 / 今日已签 / 仍需人工）
//
// 这条链路的判定权始终在服务端：扩展只负责「让浏览器去访问一次页面」，
// 签没签成由服务端重新读页面确认，扩展回报什么都改不了结论。

const (
	// signinResultBrowser 是「需浏览器代签」的结果标记（写进 last_result，不算失败）。
	signinResultBrowser = "browser"
	// signinBrowserPendingMessage 是标记为需代签时给用户看的一句话。
	signinBrowserPendingMessage = "站点要求 Cloudflare 人机验证（Turnstile），需浏览器代签：安装并保持 PT Nexus Cookie 同步扩展在线即可自动完成"
	// signinBrowserUnfinishedMessage 是扩展访问过页面、但服务端复查仍是未签时的说明。
	signinBrowserUnfinishedMessage = "浏览器已打开签到页，但站点仍未显示签到成功：可能需要在浏览器里点一下验证，或登录态已失效"
)

// BrowserSigninTarget 是一条「需要浏览器代签」的站点记录（扩展直接消费）。
type BrowserSigninTarget struct {
	SiteCode string `json:"site"`
	Nickname string `json:"nickname"`
	// URL 是签到页绝对地址，扩展直接在后台标签打开它。
	URL string `json:"url"`
	// Message 是最近一次服务端判定给出的说明（扩展展示用）。
	Message string `json:"message"`
}

// signinNeedsBrowser 把「撞上 Turnstile」落库成需浏览器代签，而不是记一条失败。
//
// 参数/返回：target/probe/pageURL 给出上下文，siteKey 仅用于日志排查；返回（skip, 说明）。
// 失败场景：无（写库失败只记日志）。
// 副作用：写 site_task_states 与 site_signin_caps（browser_required=true，last_result=browser）。
//
// 返回 skip 而不是 fail 是刻意的：服务端在这里没有任何「做错」的地方，站点也没拒绝我们，
// 只是这道关服务端过不去。记成 fail 会让计划按重试间隔反复重签名（一天三次无意义请求），
// 也会在「今日汇总」里显示成失败。真正的失败原因（登录态失效等）由浏览器复查时再报。
func (s *Service) signinNeedsBrowser(target siteTarget, probe signinProbe, pageURL, siteKey string) (string, string) {
	probe.Status = signinStatusUnsigned
	probe.BrowserRequired = true
	probe.Message = truncateRunes(signinBrowserPendingMessage, 200)
	s.saveSigninState(target, probe, "", signinResultBrowser)
	logx.Infof(logModule, "签到需要浏览器代签 site=%s url=%s sitekey=%s", target.Nickname, pageURL, siteKey)
	return "skip", probe.Message
}

// BrowserSigninTargets 返回「今天还没签上、且必须由浏览器完成」的站点清单。
//
// 参数/返回：无参；返回按昵称排序的代签清单（无待办时返回空切片）。
// 失败场景：读取签到能力表失败时返回错误。
// 副作用：无（只读）。
//
// 过滤口径：
//   - browser_required=true：只有服务端真的判定过「这道关过不去」的站才进清单，
//     图片验证码站、普通站一律不进 —— 否则扩展每天会替所有站白开标签页；
//   - 今天已经签过的不进（last_sign_at 是今天）：扩展重复访问只会让站点多一次请求；
//   - 清单里没有签到页的站不进（signinSpecFor 未命中）。
func (s *Service) BrowserSigninTargets() ([]BrowserSigninTarget, error) {
	if s == nil || s.capRepo == nil {
		return []BrowserSigninTarget{}, nil
	}
	caps, err := s.capRepo.List()
	if err != nil {
		return nil, err
	}
	result := make([]BrowserSigninTarget, 0, len(caps))
	for _, cap := range caps {
		if !cap.BrowserRequired {
			continue
		}
		if s.signinSignedToday(cap.SiteCode) {
			continue
		}
		spec, ok := signinSpecFor(cap.SiteCode)
		if !ok || strings.TrimSpace(spec.URL) == "" {
			continue
		}
		result = append(result, BrowserSigninTarget{
			SiteCode: strings.TrimSpace(cap.SiteCode),
			Nickname: firstNonEmptyText(cap.Nickname, cap.SiteCode),
			URL:      strings.TrimSpace(spec.URL),
			Message:  strings.TrimSpace(cap.Message),
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Nickname < result[j].Nickname })
	logx.Infof(logModule, "浏览器代签清单 total=%d", len(result))
	return result, nil
}

// VerifyBrowserSignin 在扩展访问过签到页之后，重新抓页面确认签到结果并落库。
//
// 参数/返回：siteCode 为站点代码或昵称；返回（状态, 说明），状态口径与签到一致（success/skip/fail/browser）。
// 失败场景：站点不存在、抓页面失败（登录态失效/网络）时返回 fail 并写入状态。
// 副作用：向站点发起 1 次 GET，写 site_task_states / site_signin_caps，必要时补一条执行日志。
//
// 为什么要重新抓页面，而不是信扩展的回报：扩展能看到的只是「标签页打开了」，
// 站点的签到成功页、今日已签页、验证没过的表单页三者都在同一 URL 上，
// 只有服务端按 NexusPHP 的口径解析这一帧，才能给出「到底签成没有」的结论。
func (s *Service) VerifyBrowserSignin(ctx context.Context, siteCode string) (string, string) {
	target, err := s.findTarget(siteCode)
	if err != nil {
		return "fail", err.Error()
	}
	spec, ok := signinSpecFor(target.SiteCode)
	if !ok || strings.TrimSpace(spec.URL) == "" {
		return "fail", "该站点未配置签到页"
	}
	return s.verifyBrowserSigninWithSpec(ctx, target, spec)
}

// verifyBrowserSigninWithSpec 是复查的实际实现（拆出来便于用假站点做单测）。
//
// 参数/返回：target 提供 Cookie，spec 提供签到页地址；返回（状态, 说明）。
// 失败场景：抓页面失败时写 fail 并返回原因。
// 副作用：同 VerifyBrowserSignin。
func (s *Service) verifyBrowserSigninWithSpec(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, string) {
	pageURL := strings.TrimSpace(spec.URL)
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    signinSpecPath(spec),
		PageURL: pageURL,
	}
	page, err := fetchSigninPageURL(ctx, target, pageURL)
	if err != nil {
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(err.Error(), 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", err.Error()
	}
	state := parseNexusPHPAttendance(pageURL, page)
	signedToday := s.signinSignedToday(target.SiteCode)
	logx.Infof(logModule, "浏览器代签复查 site=%s signed_today=%v succeeded=%v signed=%v turnstile=%v",
		target.Nickname, signedToday, state.Succeeded, state.Signed, state.Turnstile)

	if outcome, decided := classifyNexusPHPLanding(state, signedToday); decided {
		probe.Status = signinStatusSigned
		probe.Message = "浏览器代签完成"
		status, message := "success", "签到成功"
		if outcome != "success" {
			status, message = "skip", "今日已签到"
			probe.Message = message
		}
		signedAt := ""
		if status == "success" {
			signedAt = formatTaskTime(time.Now())
		}
		s.saveSigninState(target, probe, signedAt, status)
		s.logBrowserSigninPlan(target, status, message)
		logx.Infof(logModule, "浏览器代签完成 site=%s status=%s", target.Nickname, status)
		return status, message
	}
	// 还是没签上：保持 browser_required，让扩展和用户都能看到「仍待处理」，
	// 但把原因写清楚（验证没过 / 登录态失效），不要退回一句笼统的「签到失败」。
	probe.Status = signinStatusUnsigned
	probe.BrowserRequired = true
	message := signinBrowserUnfinishedMessage
	if state.Turnstile {
		probe.Message = truncateRunes(message, 200)
	} else if !state.HasForm {
		probe.Message = "浏览器代签后签到页上没有签到表单：站点可能已改版或登录态失效"
	} else {
		probe.Message = truncateRunes(message, 200)
	}
	s.saveSigninState(target, probe, "", signinResultBrowser)
	return signinResultBrowser, probe.Message
}

// logBrowserSigninPlan 在存在签到计划时补一条执行日志（让「今日汇总」跟着变）。
//
// 参数/返回：target 提供站点，status/message 是本轮结论。
// 失败场景：读不到计划时静默返回（手动签到不要求有计划）。
// 副作用：写一条 site_task_logs，trigger 记为 manual。
func (s *Service) logBrowserSigninPlan(target siteTarget, status, message string) {
	if s == nil || s.configRepo == nil {
		return
	}
	plan, err := s.configRepo.Get(target.SiteCode, builtinSigninTaskID)
	if err != nil || plan.ID == 0 {
		return
	}
	claimed := 0
	if status == "success" {
		claimed = 1
	}
	s.finishPlan(plan, "manual", status, truncateRunes(message, 480), claimed)
}
