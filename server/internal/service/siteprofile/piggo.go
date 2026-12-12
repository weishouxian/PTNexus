package siteprofile

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// 本文件实现猪猪（piggo）的账号数据抓取。
//
// 站点已改版为 Vue SPA：旧 NexusPHP 的 index.php / userdetails.php 全部 404，网页侧只剩 SPA 壳，
// 账号数据只能走站点给第三方用的「实验室」接口（前台「使用说明」页，PT-depiler 的 piggo 定义
// 用的也是这一套）：
//   - 接口在独立域名 api.piggo.me，路径 /v1/api/me，除 /ping 外一律 POST + JSON，
//     没有参数也要发 `{}`；
//   - 鉴权用「个人中心 → 安全设定 → 存取令牌」签发的 32 位令牌（等同账号密码），
//     请求头 `Authorization: Bearer <token>`；站点关闭存取令牌后接口整体不可用；
//   - 统一信封 `{code, data, msg, time}`，成功时外层 code 为 0；
//   - 有未读的必读公告时除 /ping 外一律 HTTP 403，此时外层 code 仍是 0，
//     业务码在 `data.code`（`notice_unread`）；实验室既不能标已读也不能绕开，只能让用户去前台读完。
//
// 一个 /me 就够：资料、统计、等级与三项积分都在里面（字段见 piggoProfileFields 注释）。
// 等级门槛接口不返回，按站点规则页内置（见 builtin_levels.go 的 piggoLevelSpecs）。
const (
	// piggoAPIBase 是实验室接口域名，与前台 piggo.me 不是同一个域（前台 /v1/web/* 是另一套登录态接口）。
	piggoAPIBase = "https://api.piggo.me"
	piggoMePath  = "/v1/api/me"
	// piggoWebBase 只用于 Origin / Referer，部分 CDN 会按来源拦请求。
	piggoWebBase = "https://piggo.me"
)

// piggoEnvelope 是实验室接口的统一信封。
// Data 先留成 RawMessage：出错时它可能是 `{"code":"notice_unread",...}`，成功时才是用户对象。
type piggoEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// piggoGateData 是 403 拦截时 data 里的内容。
type piggoGateData struct {
	Code       string `json:"code"`
	NoticeGate struct {
		Title    string `json:"title"`
		ReadWait int    `json:"read_wait"`
	} `json:"notice_gate"`
}

// piggoToken 归一化存取令牌：粘贴时常带 `Bearer ` 前缀或首尾空白，统一剥掉。
// 站点令牌本身是 32 位小写十六进制，这里不校验长度 —— 站点改格式时不至于卡在本地。
func piggoToken(raw string) string {
	value := strings.TrimSpace(raw)
	if len(value) > 7 && strings.EqualFold(value[:7], "bearer ") {
		value = strings.TrimSpace(value[7:])
	}
	return value
}

// fetchPiggoProfile 抓取猪猪账号数据（POST /v1/api/me + Bearer 存取令牌）。
//
// 参数/返回：target 为站点凭据快照（令牌按 Passkey 栏优先、Cookie 栏兜底，与 M-Team 同口径）；
// cachedLevels 为 7 天内抓过的等级表，命中就直接复用。
// 失败场景：未填令牌、网络错误、令牌失效（401）、必读公告未读（403 notice_unread）、限流（429）。
// 副作用：向 api.piggo.me 发起一次 POST 请求。
func fetchPiggoProfile(ctx context.Context, target SiteTarget, cachedLevels []UserLevel) (Profile, error) {
	token := piggoToken(firstNonEmpty(target.Passkey, target.Cookie))
	if token == "" {
		return Profile{}, fmt.Errorf("未填写猪猪存取令牌（个人中心 → 安全设定 → 存取令牌，填在 Passkey 栏）")
	}

	headers := map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  "application/json",
		"Accept":        "application/json, text/plain, */*",
		"Origin":        piggoWebBase,
		"Referer":       piggoWebBase + "/",
	}
	body, status, err := doRequest(ctx, http.MethodPost, piggoAPIBase+piggoMePath, headers, []byte("{}"))
	if err != nil {
		return Profile{}, err
	}
	if status < 200 || status >= 300 {
		return Profile{}, piggoStatusError(status, body)
	}

	var envelope piggoEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Profile{}, fmt.Errorf("猪猪接口响应不是合法 JSON: %s", snippet(body))
	}
	if envelope.Code != 0 {
		return Profile{}, fmt.Errorf("猪猪接口返回 code=%d：%s", envelope.Code, firstNonEmpty(envelope.Msg, "未知错误"))
	}

	var root any
	if err := json.Unmarshal(envelope.Data, &root); err != nil {
		return Profile{}, fmt.Errorf("猪猪接口 data 不是合法 JSON: %s", snippet(envelope.Data))
	}

	// 字段全部走通用探测：data.user.username / data.user.class.name /
	// data.user.stats.{uploaded,downloaded,true_uploaded,true_downloaded,true_ratio,
	// seeding,seeding_size,leeching,bonus,seed_points,seedbonus_per_hour,uploads,invites}
	// 都在别名表覆盖范围内，无需逐字段写死。
	// 注意：seedbonus_per_hour 是站点「我的时魔」的基础值，不含官种/勋章/捐赠加成，
	// 与前台展示的合计值可能差一个系数（接口没有合计口径）。
	profile := Profile{Source: "json"}
	applyJSONPayload(&profile, root)
	if profile.UserID == "" && profile.Username == "" {
		return profile, fmt.Errorf("猪猪接口未返回用户信息（存取令牌可能已失效）")
	}
	profile.UserID = firstNonEmpty(profile.UserID, target.UserID)

	// 接口只给绝对量、不给分享率是常态；下载为 0 且有上传量时站点显示 ∞，用 -1 表示。
	if profile.Ratio == 0 {
		switch {
		case profile.Downloaded > 0:
			profile.Ratio = float64(profile.Uploaded) / float64(profile.Downloaded)
		case profile.Uploaded > 0:
			profile.Ratio = -1
		}
	}

	// 等级：新站没有等级说明页，等级体系按站点等级页内置，当前等级取接口的 class.name。
	// 内置表是静态的，不走 7 天缓存（站点调过阶梯时也能立刻生效）。
	if builtin, ok := builtinSiteLevels("piggo"); ok {
		profile.Levels = builtin
	} else if len(cachedLevels) > 0 {
		profile.Levels = cachedLevels
	} else {
		profile.Levels = singleLevelFallback(profile.UserClass)
	}
	return profile, nil
}

// piggoStatusError 把实验室接口的 HTTP 状态翻成人话。
//
// 站点错误口径：401 = 没带令牌 / 令牌无效；403 = 无权，或必读公告未读；
// 404 = 不存在或无权当不存在；422 = 参数无效；429 = 超限；500 = 服务端错误。
// 必读公告是最容易踩的一个：令牌完全有效，只是接口被公告闸门拦住，
// 若不单独识别就会报成「令牌失效」，用户会白换一次令牌。
func piggoStatusError(status int, body []byte) error {
	var envelope piggoEnvelope
	_ = json.Unmarshal(body, &envelope)
	var gate piggoGateData
	_ = json.Unmarshal(envelope.Data, &gate)

	if status == http.StatusForbidden && gate.Code == "notice_unread" {
		title := strings.TrimSpace(gate.NoticeGate.Title)
		if title == "" {
			title = "未命名公告"
		}
		if gate.NoticeGate.ReadWait > 0 {
			return fmt.Errorf("猪猪有未读的必读公告《%s》，请先到网站前台读完（需停留约 %d 秒）后再刷新", title, gate.NoticeGate.ReadWait)
		}
		return fmt.Errorf("猪猪有未读的必读公告《%s》，请先到网站前台读完后再刷新", title)
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("猪猪存取令牌无效或已失效（HTTP 401），请到 个人中心 → 安全设定 → 存取令牌 重新生成")
	case http.StatusForbidden:
		return fmt.Errorf("猪猪接口拒绝访问（HTTP 403）：%s", firstNonEmpty(envelope.Msg, "账号无权限或必读公告未读"))
	case http.StatusNotFound:
		return fmt.Errorf("猪猪接口返回 HTTP 404（接口地址可能已调整）")
	case http.StatusTooManyRequests:
		return fmt.Errorf("触发猪猪接口限流（HTTP 429），请稍后再刷新")
	}
	return fmt.Errorf("猪猪接口返回 HTTP %d：%s", status, firstNonEmpty(envelope.Msg, snippet(body)))
}
