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
// 只填 URL（attendance.php 的执行细节由 signin_nexusphp.go 负责，含图片验证码）；
// 特殊站点再按需补 Method / Body / Headers / TokenFromCredential，
// 「先取页面签名参数再提交」的站点（TTG）补 SignURL / SignFields / SignedMarkRegex。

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
	// APIBase 是业务 API 的基址（仅 Flow 型站点使用；如 Sunny 网页在 sunnypt.top、
	// API 在 api.sunnypt.top，需要分别拼 /api/auth/session 与 /api/v1/attendance*）。
	APIBase string
	// SignURL 非空表示「签名接口」型签到：先 GET URL 打开签到页，
	// 从页面里按 SignFields 提取一次性签名参数，再 POST 到 SignURL。
	// （TTG 的 /signed.php 属于这种：参数由首页 JS 现生成，写死必然失效。）
	SignURL string
	// SignFields 是「表单字段名 → 页面提取正则（第 1 个捕获组）」，仅 SignURL 非空时使用。
	SignFields map[string]string
	// VerifyURL 非空表示「提交后用这个 GET 接口回读真实签到状态」。
	// 自研 REST 站点（Sunny 这类）既没有签到页可复查，成功响应也只有 code/msg，
	// 单靠文案判不出「真签上了还是只是操作成功」，只能以状态接口的 checked_in 为准。
	// 响应 JSON 里 checked_in / signed / checked / is_signed / has_signed 任一为 true 即视为今天已签。
	VerifyURL string
	// SignedMarkRegex 匹配页面里表示「今天已签到」的状态块（第 1 个捕获组是块内 HTML），
	// 命中且块内含已签到文案时直接跳过，不再提交，避免重复打卡。
	SignedMarkRegex string
	// Flow 非空表示该站点走专用签到链路（页面结构特殊，套不进通用/插件/NexusPHP 套路）。
	// URL 指向该链路自己解析的入口页（如首页）；目前取值：hdsky（首页弹框 showup.php）。
	Flow string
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
	"hdkyl":        {URL: "https://www.hdkyl.in/attendance.php"},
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
	// 樱花：标准 NexusPHP 图片验证码签到（form POST attendance.php + imagehash / imagestring），
	// 验证码图片走 image.php?action=regimage&imagehash=…，交给 NexusPHP 专用链路还原。
	"yinghua": {URL: "https://pt.yinghuapt.top/attendance.php"},
	// 慕雪阁：标准 NexusPHP 签到页（已签页文案「签到成功 这是您的第 N 次签到…」），无验证码，走 NexusPHP 专用链路。
	"muxuege": {URL: "https://pt.muxuege.org/attendance.php"},
	// 海棠：自定义 NexusPHP 每日签到页（日历/连续签到/补签卡），无验证码与 Turnstile；
	// 已签页显示「今日已签到 ✓」，未签页按通用 NexusPHP 表单/按钮解析提交。
	"htpt": {URL: "https://www.htpt.cc/attendance.php"},
	// PT Hive：TCloud 主题 NexusPHP，签到是 attendance.php 表单 POST（验证码图仍是标准
	// image.php?action=regimage，已签页是「签到成功 · 第 N 次签到」+ 日历），走 NexusPHP 专用链路。
	"pthive": {URL: "https://pthive.site/attendance.php"},
	// 躺平（TangPT）：NexusPHP 标准签到页，未签页是 POST attendance.php 表单（按钮「立即签到」，
	// 无验证码、无隐藏域），提交后是标准成功页「签到成功 / 这是您的第 N 次签到…」，走 NexusPHP 专用链路。
	"tangpt": {URL: "https://www.tangpt.top/attendance.php"},
	// 三月传媒（March）：NexusPHP 新版标准签到页（带补签日历），打开 attendance.php 即签，
	// 成功页「签到成功 / 这是您的第 N 次签到，已连续签到 N 天，本次签到获得 N 个魔力值」，走 NexusPHP 专用链路。
	"march": {URL: "https://duckboobee.org/attendance.php"},
	// 星陨阁：站点代码是 xingyunge，域名是 xingyungept.org。
	"xingyunge": {URL: "https://pt.xingyungept.org/attendance.php"},
	// 包子：Laravel 版 NexusPHP（c_secure_pass 会话），签到验证码默认关，
	// 打开 attendance.php 这一下就把签到做完（attendance.php:49），皮肤是定制皮肤但结构同源。
	"baozi": {URL: "https://p.t-baozi.cc/attendance.php"},
	// 皇后：签到是 plugin_sign-in.php 弹框（首页右上角「簽到」按钮），要 csrf_token + 图片验证码，
	// 返回 JSON。URL 指首页是有意的 —— 首页「簽到」变「查看簽到記錄」就说明今天签过了，
	// 已签的那天只要 1 个请求，不用白跑一轮验证码识别（见 signin_signinplugin.go）。
	"opencd": {URL: "https://open.cd/index.php", Note: "签到在 plugin_sign-in.php 弹框，先看首页按钮状态"},
	// 天空（HDSky）：签到是首页头部「签到」弹框（showup.php），验证码走标准 imagehash/imagestring，
	// 已签后首页服务端直接渲染「已签到」。URL 指向首页，专用链路见 signin_hdsky.go。
	"hdsky": {
		URL:  "https://hdsky.me/index.php",
		Flow: "hdsky",
		Note: "首页弹框签到：image_code_ajax 取 hash → 验证码 → showup.php",
	},
	// 好学（HXPT）：FluxTorrent（Next.js + JSON API），/checkin 只是个前端页，
	// 签到必须走 GET/POST /api/v1/attendance*（Cookie 会话 + x-csrf-token），专用链路见 signin_hxpt.go。
	// ⚠️ Cookie 里的 flux_token 是 JWT，约 30 天过期，失效后需重新登录更新站点 Cookie。
	"hxpt": {
		URL:  "https://www.hxpt.org/checkin",
		Flow: "hxpt",
		Note: "API 签到：GET /api/v1/attendance → POST /api/v1/attendance/checkin（需 Cookie + flux_csrf）",
	},
	// 猫站（PTerClub）：首页「签到得猫粮」按钮直接 GET attendance-ajax.php 返回 JSON
	// （status=1 签成 / status=0 已签或出错），无表单、无验证码；专用链路见 signin_pterclub.go。
	"pterclub": {
		URL:  "https://pterclub.net/",
		Flow: "pterclub",
		Note: "首页「签到得猫粮」按钮：GET attendance-ajax.php（JSON：status=1 签成 / status=0 已签）",
	},

	// ── 非标准页面 ──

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
	// sunnypt：自研 REST（Next.js 0.0.24 升级后鉴权拆两层）：
	// 先用 Cookie（AuthSession=…）GET https://sunnypt.top/api/auth/session 换 data.accessToken，
	// 再以 Bearer 调 api.sunnypt.top 的 /api/v1/attendance/status 与 /check-in。
	// ⚠️ AuthSession 直接当 Bearer 会 401「用户未登录」（2026-12-29 实测），专用链路见 signin_sunny.go。
	"sunny": {
		URL:     "https://sunnypt.top/home",
		APIBase: "https://api.sunnypt.top",
		Flow:    "sunny",
		Note:    "API 签到：Cookie 换 /api/auth/session 的 accessToken，再查状态并 POST /attendance/check-in，提交后回读确认",
	},

	// ── 签名接口型（先取页面里的签名参数，再 POST 接口）──
	// TTG：签到由首页 JS 发起（$.post /signed.php），signed_timestamp / signed_token
	// 每次打开首页现生成，所以必须「先取首页 → 再提交」，参数不能写死。
	// 已签到标记在页脚状态块 <span id="sp_signed">，未签到那里是「签到」链接。
	"ttg": {
		URL:     "https://totheglory.im/",
		SignURL: "https://totheglory.im/signed.php",
		SignFields: map[string]string{
			"signed_timestamp": `signed_timestamp\s*:\s*"(\d+)"`,
			"signed_token":     `signed_token\s*:\s*"([0-9A-Fa-f]+)"`,
		},
		SignedMarkRegex: `(?is)<span[^>]*id=["']?sp_signed["']?[^>]*>(.*?)</span>`,
		Headers: map[string]string{
			"Accept":           "*/*",
			"Origin":           "https://totheglory.im",
			"Referer":          "https://totheglory.im/",
			"X-Requested-With": "XMLHttpRequest",
		},
		Note: "首页 JS 带签名参数：先取首页 signed_token，再 POST /signed.php",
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
//
// 签名接口型站点展示提交地址（/signed.php）而不是首页（/）：状态栏写「签到页 /」没有信息量，
// 排查时看的是真正被打的接口。
func signinSpecPath(spec signinTargetSpec) string {
	raw := strings.TrimSpace(spec.URL)
	if action := strings.TrimSpace(spec.SignURL); action != "" {
		raw = action
	}
	parsed, err := url.Parse(raw)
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
