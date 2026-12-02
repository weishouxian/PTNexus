package sitetask

import (
	"net/http"
	"net/url"
	"strings"
)

// 本文件维护「站点 → 签到入口」的静态清单（由用户指定，不再自动探测）。
//
// 为什么改成静态清单：签到页的形态太杂（attendance.php / sign_in.php AJAX /
// 自研 REST 接口 / SPA 页面），自动探测只能靠猜路径与按钮文案，猜错的代价是
// 每天刷一批红色失败，或者把已签到的站点反复打卡。现在由用户直接给出签到页，
// 代码只负责「打开这个页面 → 找到签到动作 → 提交」，能力判断也变成查表：
//   - 表里有该站点 = 可签到（attendance）；
//   - 表里没有 = 不参与签到（none），前端不展示、也不允许建签到计划。
//
// 新增站点：在 signinTargetSpecs 里按站点代码补一条即可。绝大多数 NexusPHP 站点
// 只填 URL；特殊站点再按需补 Method / Body / Headers / TokenFromCredential。

// signinTargetSpec 描述一个站点的签到入口。
type signinTargetSpec struct {
	// URL 是签到页或签到接口的绝对地址（用户指定，不参与探测）。
	URL string
	// Method 为空表示「打开 URL、解析页面里的签到表单/链接再提交」；
	// 显式指定时直接按给定方式请求（AJAX 接口、自研 API 用这种）。
	Method string
	// Body 是显式请求体（application/x-www-form-urlencoded），仅 Method 非空时使用。
	Body string
	// Headers 是额外请求头；值支持 ${token} 占位（见 TokenFromCredential）。
	Headers map[string]string
	// TokenFromCredential 为 true 时，把站点「Cookie」字段当作 Bearer Token，
	// 请求里发 Authorization 头而不是 Cookie 头（sunnypt 这类 JWT 站点）。
	TokenFromCredential bool
	// Note 是给页面/日志看的补充说明（可空）。
	Note string
}

// signinTargetSpecs 是站点代码（小写）到签到入口的映射。
//
// ⚠️ 站点代码必须与站点管理里的 site 字段一致（例如屌丝是 DS、星陨阁是 xingyunge）；
// 域名写进 URL 后不再依赖站点表的 base_url，站点换域名只改这里。
var signinTargetSpecs = map[string]signinTargetSpec{
	// ── NexusPHP 标准签到页（GET 页面 → 解析表单/链接 → 提交）──
	"qingwapt":     {URL: "https://www.qingwapt.com/attendance.php"},
	"siqi":         {URL: "https://si-qi.xyz/attendance.php"},
	"pt0ffcc":      {URL: "https://pt.0ff.cc/attendance.php"},
	"hdkyl":        {URL: "https://www.hdkyl.in/attendance.php"},
	"ourbits":      {URL: "https://ourbits.club/attendance.php"},
	"agsv":         {URL: "https://pt.agsvpt.cn/attendance.php"},
	"ds":           {URL: "https://dstudio.me/attendance.php"},
	"hhanclub":     {URL: "https://hhanclub.net/attendance.php"},
	"hdvideo":      {URL: "https://hdvideo.top/attendance.php"},
	"pandapt":      {URL: "https://pandapt.net/attendance.php"},
	"zmpt":         {URL: "https://zmpt.cc/attendance.php"},
	"cspt":         {URL: "https://cspt.top/attendance.php"},
	"luckpt":       {URL: "https://pt.luckpt.de/attendance.php"},
	"crabpt":       {URL: "https://crabpt.vip/attendance.php"},
	"carpt":        {URL: "https://carpt.net/attendance.php"},
	"hdtime":       {URL: "https://hdtime.org/attendance.php"},
	"longpt":       {URL: "https://longpt.org/attendance.php"},
	"ptzone":       {URL: "https://ptzone.xyz/attendance.php"},
	"cyanbug":      {URL: "https://cyanbug.net/attendance.php"},
	"dubhe":        {URL: "https://dubhe.site/attendance.php"},
	"discfan":      {URL: "https://discfan.net/attendance.php"},
	"lajidui":      {URL: "https://pt.lajidui.top/attendance.php"},
	"playletpt":    {URL: "https://playlet.cc/attendance.php"},
	"wintersakura": {URL: "https://wintersakura.net/attendance.php"},
	"mypt":         {URL: "https://cc.mypt.cc/attendance.php"},
	"nicept":       {URL: "https://www.nicept.net/attendance.php"},
	// 用户口径的「lemonhd」= lemonhd.net，对应站点代码 lemon（柠檬不甜）。
	"lemon":      {URL: "https://lemonhd.net/attendance.php"},
	"oshen":      {URL: "https://www.oshen.win/attendance.php"},
	"gamegamept": {URL: "https://www.gamegamept.com/attendance.php"},
	"pthome":     {URL: "https://www.pthome.net/attendance.php"},
	"ptfans":     {URL: "https://ptfans.cc/attendance.php"},
	// 52pt 的签到页不是 attendance.php，而是这个固定入口。
	"52pt": {URL: "https://52pt.site/bakatestfinal.php"},
	// 星陨阁：站点代码是 xingyunge，域名是 xingyungept.org。
	"xingyunge": {URL: "https://pt.xingyungept.org/attendance.php"},

	// ── 非标准页面 ──
	// 猪猪：签到在日历页上，交给页面解析（按钮/表单文案「签到」）。
	"piggo": {URL: "https://piggo.me/calendar", Note: "签到在日历页"},
	// 野马：SPA 站点，页面本身没有可提交的表单；后续补签到接口后把 URL 换成 API 并填 Method/Body。
	"yemapt": {
		URL:  "https://www.yemapt.org/#/user/growth",
		Note: "SPA 站点：页面无可提交表单，需补签到接口（URL/Method/Body）",
	},

	// ── AJAX / API 型 ──
	// 好大：NexusPHP 的 sign_in.php，需要 X-Requested-With 才会走 AJAX 分支。
	"hdarea": {
		URL:    "https://hdarea.club/sign_in.php",
		Method: http.MethodPost,
		Body:   "action=sign_in",
		Headers: map[string]string{
			"Accept":           "*/*",
			"Origin":           "https://hdarea.club",
			"Referer":          "https://hdarea.club/index.php",
			"X-Requested-With": "XMLHttpRequest",
		},
		Note: "AJAX 签到接口",
	},
	// sunnypt：自研 API，鉴权是 Bearer JWT（把登录后的 JWT 填到站点 Cookie 字段）。
	"sunny": {
		URL:                 "https://api.sunnypt.top/api/v1/attendance/check-in",
		Method:              http.MethodPost,
		TokenFromCredential: true,
		Headers: map[string]string{
			"Accept":  "*/*",
			"Origin":  "https://sunnypt.top",
			"Referer": "https://sunnypt.top/",
		},
		Note: "API 签到：站点 Cookie 填登录 JWT",
	},
}

// signinSpecFor 按站点代码查签到入口（大小写、首尾空格都不敏感）。
func signinSpecFor(siteCode string) (signinTargetSpec, bool) {
	key := strings.ToLower(strings.TrimSpace(siteCode))
	if key == "" {
		return signinTargetSpec{}, false
	}
	spec, ok := signinTargetSpecs[key]
	if !ok || strings.TrimSpace(spec.URL) == "" {
		return signinTargetSpec{}, false
	}
	return spec, true
}

// signinSpecPath 取签到入口的路径部分（写进状态、页面展示用，如 /attendance.php）。
func signinSpecPath(spec signinTargetSpec) string {
	parsed, err := url.Parse(strings.TrimSpace(spec.URL))
	if err != nil {
		return ""
	}
	path := parsed.Path
	if path == "" {
		path = "/"
	}
	if parsed.Fragment != "" {
		// SPA 的 hash 路由对服务端没有意义，但展示时保留能让人看懂点的是哪个页面。
		path += "#" + parsed.Fragment
	}
	return path
}

// signinSupportOf 返回站点签到能力：配置了签到入口 = attendance，否则 none。
func signinSupportOf(siteCode string) string {
	if _, ok := signinSpecFor(siteCode); ok {
		return signinSupportAttendance
	}
	return signinSupportNone
}
