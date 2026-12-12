package siteprofile

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// 本文件负责「发种数」的补抓：各站账号接口里只有一部分直接下发该项，
// 其余站点要打一个额外的接口才能拿到（PT-depiler 的站点定义里也是这么拆的）。
//
//   - M-Team  POST /api/tracker/myPeerStatistics  {"uid":<id>} → data.uploadCount
//   - 可乐    GET  /api/v1/users/<id>/profile              → contributions.torrents
//   - 朱雀    GET  /api/plugins/ptppUserInfo               → data.uploadCount
//
// 好学（兼容层 user.json）与猪猪（stats.uploads）的账号接口自带该字段，不在这里重复请求。
// 失败一律静默：发种数缺失不该把整站资料判成抓取失败。

// enrichJSONUploads 在账号数据解析完成后，按站点补一次「发种数」请求。
// 参数/返回：base 为接口域名，endpoint 为通道描述，headers 为已带鉴权的请求头，profile 为待补全结果。
// 失败场景：uid 不是数字、请求失败、响应结构不符 —— 全部静默跳过（profile.Uploads 保持原值）。
// 副作用：最多发起一次 HTTP 请求。
func enrichJSONUploads(ctx context.Context, base string, endpoint jsonEndpoint, headers map[string]string, profile *Profile) {
	if profile == nil || profile.Uploads > 0 {
		return
	}
	userID := strings.TrimSpace(profile.UserID)
	switch endpoint.Channel {
	case jsonChannelMTeam:
		// 接口声明 uid 必填；非数字（如空串或异常值）直接跳过，避免拼出非法 body。
		if _, err := strconv.Atoi(userID); err != nil {
			return
		}
		body := []byte(fmt.Sprintf(`{"uid":%s}`, userID))
		postHeaders := make(map[string]string, len(headers)+1)
		for key, value := range headers {
			postHeaders[key] = value
		}
		// 同一 headers 上一轮是 form-urlencoded，这里必须覆盖成 JSON。
		postHeaders["Content-Type"] = "application/json"
		root, err := requestJSONBody(ctx, http.MethodPost, base+"/api/tracker/myPeerStatistics", postHeaders, body)
		if err != nil {
			return
		}
		applyUploadsFromJSON(profile, root)
		// 同一响应里的 seederCount / seederSize 就是站点「当前做种 / 保种总体积」的口径，
		// 顺手补上（只在账号接口没给该字段时填，不覆盖已有值）。
		applyMTeamTrackerStats(profile, root)
	case jsonChannelColapt:
		if _, err := strconv.Atoi(userID); err != nil {
			return
		}
		root, err := requestJSON(ctx, http.MethodGet, base+"/api/v1/users/"+userID+"/profile", headers)
		if err != nil {
			return
		}
		applyUploadsFromJSON(profile, root)
	case jsonChannelZhuque:
		// 插件接口一次给全（uploadCount / seeding / seedingSize / bonusPerHour），
		// 这里只取发种数，其余字段保持 getInfo 的口径不动。
		root, err := requestJSON(ctx, http.MethodGet, base+"/api/plugins/ptppUserInfo", headers)
		if err != nil {
			return
		}
		applyUploadsFromJSON(profile, root)
	}
}

// applyUploadsFromJSON 从补充接口的响应里取发种数并写入 profile。
// 参数/返回：profile 为待补全结果，root 为响应根；取不到时保持原值。
// 失败场景：无。
// 副作用：修改 profile.Uploads。
func applyUploadsFromJSON(profile *Profile, root any) {
	if profile == nil || root == nil {
		return
	}
	value := pickJSON(collectJSONHits(root), jsonAliasUploads)
	if value == "" {
		return
	}
	if count, ok := parseInteger(value); ok {
		profile.Uploads = count
	}
}

// applyMTeamTrackerStats 用 myPeerStatistics 的 seederCount / seederSize 补做种数与做种体积。
// 参数/返回：profile 为待补全结果，root 为响应根；已有值不覆盖。
// 失败场景：无。
// 副作用：修改 profile.Seeding / profile.SeedingSize。
func applyMTeamTrackerStats(profile *Profile, root any) {
	if profile == nil || root == nil {
		return
	}
	hits := collectJSONHits(root)
	if profile.Seeding == 0 {
		if value := pickJSON(hits, []string{"seedercount"}); value != "" {
			if count, ok := parseInteger(value); ok {
				profile.Seeding = count
			}
		}
	}
	if profile.SeedingSize == 0 {
		if value := pickJSON(hits, []string{"seedersize"}); value != "" {
			if bytes, ok := toBytes(value); ok {
				profile.SeedingSize = bytes
			}
		}
	}
}

// requestJSONBody 发起一次带请求体的请求并把响应解析成任意 JSON（M-Team 的统计接口是 POST + JSON）。
// 参数/返回：method/url/headers/body 描述请求；返回解码后的根节点。
// 失败场景：网络错误、HTTP 非 2xx、空响应、非法 JSON。
// 副作用：发起一次 HTTP 请求。
func requestJSONBody(ctx context.Context, method, rawURL string, headers map[string]string, body []byte) (any, error) {
	payload, status, err := doRequest(ctx, method, rawURL, headers, body)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("接口返回 HTTP %d: %s", status, snippet(payload))
	}
	if len(strings.TrimSpace(string(payload))) == 0 {
		return nil, fmt.Errorf("接口返回空响应（HTTP %d）", status)
	}
	var root any
	if err := json.Unmarshal(payload, &root); err != nil {
		return nil, fmt.Errorf("响应不是合法 JSON: %s", snippet(payload))
	}
	return root, nil
}
