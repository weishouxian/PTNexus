package sitetask

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件处理猫站（pterclub.net）的签到。
//
// 站点是 NexusPHP 定制版：首页魔力值旁有「签到得猫粮」按钮
// （<span id="attendance-wrap"><a href="#" data-url="attendance-ajax.php" id="do-attendance">签到得猫粮</a></span>），
// 点击后前端直接 `$.ajax({url: url, dataType: 'json', method: 'get'})` 打 attendance-ajax.php，
// 不用表单、无验证码、无 csrf token。
//
// 响应契约（2027-01-01 真站实测）：
//   - 签成：{"status":"1","data":"&nbsp;(签到已得100)","message":"<p>这是您的第 <b>403</b> 次签到，已连续签到 <b>1</b> 天。</p><p>本次签到获得 <b>100</b> 克猫粮。</p>"}
//   - 已签：{"status":"0","data":"抱歉","message":"您今天已经签到过了，请勿重复刷新。"}
//
// 首页已签后 #attendance-wrap 变成 "&nbsp;(签到已得100)"（按钮消失），但这里直接打 ajax：
// 已签时接口幂等返回 status=0 的「已经签到」文案，一次请求就能判 skip，不用先抓首页。

const (
	// pterclubAttendancePath 是猫站签到 AJAX 接口（GET，返回 JSON）。
	pterclubAttendancePath = "/attendance-ajax.php"
)

// pterclubAttendanceResponse 是 attendance-ajax.php 的 JSON 响应。
// status="1" 表示签成，status="0" 表示未签成（已签或出错，看 message）。
type pterclubAttendanceResponse struct {
	Status  string `json:"status"`
	Data    string `json:"data"`
	Message string `json:"message"`
}

// parsePterclubAttendanceBody 解析猫站签到接口响应。
// 失败场景：响应非 JSON（多半被重定向到登录页）或缺 status 字段。
func parsePterclubAttendanceBody(body []byte) (pterclubAttendanceResponse, error) {
	var resp pterclubAttendanceResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return pterclubAttendanceResponse{}, fmt.Errorf("猫站签到接口响应非 JSON：%s", snippet(string(body)))
	}
	resp.Status = strings.TrimSpace(resp.Status)
	if resp.Status == "" {
		return pterclubAttendanceResponse{}, fmt.Errorf("猫站签到接口缺少 status 字段：%s", snippet(string(body)))
	}
	return resp, nil
}

// pterclubPlainText 把接口 message/data 里的 HTML 片段转成一行可读文字。
func pterclubPlainText(raw string) string {
	text := html.UnescapeString(stripHTMLTags(raw))
	text = strings.ReplaceAll(text, "\u00a0", " ")
	return normalizeText(text)
}

// isPterclubAlreadySigned 判断 status=0 的响应是不是「今天已经签过」。
func isPterclubAlreadySigned(resp pterclubAttendanceResponse) bool {
	text := pterclubPlainText(resp.Message) + " " + pterclubPlainText(resp.Data)
	for _, keyword := range []string{"已经签到", "已签到", "签到过", "重复刷新", "明天再来", "明日再来"} {
		if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}

// signinPterclub 执行一轮猫站签到，返回（状态, 说明）。
//
// 参数/返回：spec.URL 是站点首页（取 origin 拼 attendance-ajax.php）。
// 返回状态口径与 signinOnce 一致：success 签成 / skip 今日已签 / fail 出错。
func (s *Service) signinPterclub(ctx context.Context, target siteTarget, spec signinTargetSpec) (string, string) {
	origin := hxptOrigin(spec.URL)
	pageURL := strings.TrimSpace(spec.URL)
	if origin == "" {
		pageURL = "https://pterclub.net/"
		origin = "https://pterclub.net"
	}
	probe := signinProbe{
		Support: signinSupportAttendance,
		Status:  signinStatusUnknown,
		Path:    pterclubAttendancePath,
		PageURL: pageURL,
	}
	fail := func(message string) (string, string) {
		probe.Status = signinStatusUnsigned
		probe.Message = truncateRunes(message, 200)
		s.saveSigninState(target, probe, "", "fail")
		return "fail", message
	}
	skip := func(message string) (string, string) {
		probe.Status = signinStatusSigned
		probe.Message = message
		s.saveSigninState(target, probe, "", "skip")
		return "skip", message
	}
	succeed := func(detail string) (string, string) {
		probe.Status = signinStatusSigned
		probe.Message = truncateRunes(detail, 200)
		s.saveSigninState(target, probe, formatTaskTime(time.Now()), "success")
		logx.Infof(logModule, "签到成功 site=%s url=%s msg=%s", target.Nickname, probe.PageURL, detail)
		return "success", "签到成功"
	}

	cookie := strings.TrimSpace(target.Cookie)
	if cookie == "" {
		return fail("缺少猫站站点 Cookie：请粘贴登录后的 Cookie")
	}
	headers := map[string]string{
		"Cookie":           cookie,
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Accept-Language":  "zh-CN,zh;q=0.9",
		"Referer":          origin + "/",
		"X-Requested-With": "XMLHttpRequest",
	}
	body, code, err := doTaskRequest(ctx, http.MethodGet, origin+pterclubAttendancePath, headers, "")
	if err != nil {
		return fail("猫站签到接口请求失败：" + err.Error())
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fail(fmt.Sprintf("猫站登录态已失效（HTTP %d）：请重新登录 pterclub.net 并更新站点 Cookie", code))
	}
	if code < 200 || code >= 300 {
		return fail(fmt.Sprintf("猫站签到接口返回 HTTP %d：%s", code, snippet(string(body))))
	}
	resp, err := parsePterclubAttendanceBody(body)
	if err != nil {
		return fail(err.Error())
	}
	message := pterclubPlainText(resp.Message)
	switch resp.Status {
	case "1":
		detail := firstNonEmptyText(message, pterclubPlainText(resp.Data))
		return succeed(firstNonEmptyText(detail, "签到成功"))
	case "0":
		if isPterclubAlreadySigned(resp) {
			return skip("今日已签到")
		}
		title := pterclubPlainText(resp.Data)
		detail := message
		if title != "" && message != "" {
			detail = title + "：" + message
		} else {
			detail = firstNonEmptyText(message, title)
		}
		return fail(firstNonEmptyText(detail, "猫站签到失败（接口返回 status=0）"))
	default:
		return fail(fmt.Sprintf("猫站签到接口返回未知 status=%q：%s", resp.Status, snippet(string(body))))
	}
}
