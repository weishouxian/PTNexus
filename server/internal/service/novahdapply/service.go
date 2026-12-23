package novahdapply

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultBaseURL 为站点缺少 base_url 时的兜底地址。
	DefaultBaseURL = "https://pt.novahd.top"
	// ApplyPath 为外转链接登记入口（NexusPHP 页面，表单 POST）。
	ApplyPath = "/trainee-apply.php"

	requestTimeout   = 25 * time.Second
	rowIntervalDelay = 300 * time.Millisecond
	maxResponseBytes = 2 * 1024 * 1024
	defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36"
)

// ApplyResult 表示单条外转登记的执行结果。
// Skipped 为 true 表示该行此前已成功导入（或与本次已提交行重复），本次未再提交。
type ApplyResult struct {
	Row         int    `json:"row"`
	TorrentURL  string `json:"torrent_url"`
	TorrentID   string `json:"torrent_id"`
	TorrentName string `json:"torrent_name"`
	TargetURL   string `json:"target_link"`
	Success     bool   `json:"success"`
	Skipped     bool   `json:"skipped"`
	Message     string `json:"message"`
}

// ApplyReport 为整批导入的执行结果。
type ApplyReport struct {
	Total   int           `json:"total"`
	Success int           `json:"success"`
	Skipped int           `json:"skipped"`
	Failed  int           `json:"failed"`
	Items   []ApplyResult `json:"items"`
}

// NormalizeBaseURL 把站点 base_url 规范为带协议、无尾部斜杠的根地址。
// 参数/返回：raw 可为 pt.novahd.top 或 https://pt.novahd.top/；为空返回 DefaultBaseURL。
// 失败场景：不适用。
// 副作用：无。
func NormalizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultBaseURL
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "http://") && !strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		trimmed = "https://" + trimmed
	}
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return DefaultBaseURL
	}
	return trimmed
}

// ApplyLinks 逐条调用 NovaHD 的 trainee-apply.php 登记外转链接。
// 参数/返回：ctx 控制整批取消；baseURL 为站点根地址（可缺协议）；cookie 为站点会话 Cookie；
// rows 为 Excel 解析出的数据行；existing 为此前已成功导入的去重键集合（键为 DedupeKey，值为导入时间），可为 nil。
// 返回汇总与实际执行明细（含校验失败行与跳过行）。
// 失败场景：单行校验失败或站点拒绝只记录在对应明细中，不影响后续行。
// 副作用：向站点发起 POST 请求（会写入站点外转登记记录）。
func ApplyLinks(ctx context.Context, baseURL, cookie string, rows []LinkRow, existing map[string]string) ApplyReport {
	report := ApplyReport{
		Total: len(rows),
		Items: make([]ApplyResult, 0, len(rows)),
	}
	if ctx == nil {
		ctx = context.Background()
	}
	root := NormalizeBaseURL(baseURL)
	applyURL := root + ApplyPath
	referer := applyURL
	origin := root

	parsedRoot, parseErr := url.Parse(root)
	if parseErr == nil && parsedRoot.Scheme != "" && parsedRoot.Host != "" {
		origin = parsedRoot.Scheme + "://" + parsedRoot.Host
	}

	client := &http.Client{
		Timeout: requestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	trimmedCookie := strings.TrimSpace(cookie)
	// submittedKeys 记录本次已成功提交的去重键，避免同一个文件里的重复行再次推送。
	submittedKeys := make(map[string]struct{}, len(rows))
	submittedCount := 0
	for _, row := range rows {
		torrentURL := strings.TrimSpace(row.TorrentURL)
		result := ApplyResult{
			Row:         row.Row,
			TorrentURL:  torrentURL,
			TorrentID:   ExtractTorrentID(torrentURL),
			TorrentName: strings.TrimSpace(row.TorrentName),
			TargetURL:   strings.TrimSpace(row.TargetURL),
		}
		if reason := validateLinkRow(result); reason != "" {
			result.Success = false
			result.Message = reason
			report.Items = append(report.Items, result)
			report.Failed++
			continue
		}
		if trimmedCookie == "" {
			result.Success = false
			result.Message = "NovaHD 未配置 Cookie，请先在站点管理中填写"
			report.Items = append(report.Items, result)
			report.Failed++
			continue
		}

		dedupeKey := DedupeKey(result.TorrentID, result.TargetURL)
		if dedupeKey != "" {
			if createdAt, ok := existing[dedupeKey]; ok {
				result.Skipped = true
				if createdAt != "" {
					result.Message = "此前已导入成功（" + createdAt + "），本次跳过"
				} else {
					result.Message = "此前已导入成功，本次跳过"
				}
				report.Items = append(report.Items, result)
				report.Skipped++
				continue
			}
			if _, ok := submittedKeys[dedupeKey]; ok {
				result.Skipped = true
				result.Message = "与本次导入中已提交的行重复，已跳过"
				report.Items = append(report.Items, result)
				report.Skipped++
				continue
			}
		}

		if submittedCount > 0 {
			select {
			case <-ctx.Done():
				result.Success = false
				result.Message = "导入已取消"
				report.Items = append(report.Items, result)
				report.Failed++
				continue
			case <-time.After(rowIntervalDelay):
			}
		}

		ok, message := submitLink(ctx, client, applyURL, origin, referer, trimmedCookie, result)
		result.Success = ok
		result.Message = message
		if ok {
			report.Success++
			if dedupeKey != "" {
				submittedKeys[dedupeKey] = struct{}{}
			}
			submittedCount++
		} else {
			report.Failed++
		}
		report.Items = append(report.Items, result)
	}
	return report
}

// NormalizeTargetLink 规范化目标站地址，用于去重比较。
// 参数/返回：raw 为原目标站地址；返回去掉 uploaded 查询参数、URL 片段并统一 scheme/host 大小写后的地址。
// 失败场景：URL 解析失败时退化为去空白 + 转小写 + 去尾部斜杠。
// 副作用：无。
func NormalizeTargetLink(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.ToLower(strings.TrimRight(trimmed, "/"))
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Fragment = ""
	query := parsed.Query()
	changed := false
	for key := range query {
		if strings.EqualFold(key, "uploaded") {
			query.Del(key)
			changed = true
		}
	}
	if changed {
		parsed.RawQuery = query.Encode()
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String()
}

// DedupeKey 计算「种子ID + 规范化目标站地址」的去重键（SHA-256 十六进制）。
// 参数/返回：torrentID 为识别出的种子ID，targetURL 为目标站地址；任一为空返回空串。
// 失败场景：不适用。
// 副作用：无。
func DedupeKey(torrentID, targetURL string) string {
	id := strings.TrimSpace(torrentID)
	normalized := NormalizeTargetLink(targetURL)
	if id == "" || normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(id + "|" + normalized))
	return hex.EncodeToString(sum[:])
}

var (
	// 种子地址里的 ID：查询参数（details.php?id=123 / torrents.php?id=123）与路径段（/details/123、/torrents/123、/t/123）。
	torrentIDQueryRe = regexp.MustCompile(`(?i)[?&](?:id|torrent_id|tid)=(\d+)(?:[&#]|$)`)
	torrentIDPathRe  = regexp.MustCompile(`(?i)/(?:details?|torrents?|t)/(\d+)(?:[/?#&]|$)`)
)

// ExtractTorrentID 从种子地址中识别站点种子 ID。
// 参数/返回：raw 可为详情页地址（.../details.php?id=89823）、下载地址或纯数字 ID；
// 返回识别出的正整数 ID 字符串，无法识别时返回空串。
// 失败场景：不适用（无法识别返回空串）。
// 副作用：无。
func ExtractTorrentID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isPositiveInt(trimmed) {
		return trimmed
	}
	if match := torrentIDQueryRe.FindStringSubmatch(trimmed); len(match) >= 2 && isPositiveInt(match[1]) {
		return match[1]
	}
	if match := torrentIDPathRe.FindStringSubmatch(trimmed); len(match) >= 2 && isPositiveInt(match[1]) {
		return match[1]
	}
	return ""
}

// isPositiveInt 判断字符串是否为纯数字且大于 0。
func isPositiveInt(value string) bool {
	if value == "" {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return strings.TrimLeft(value, "0") != ""
}

// validateLinkRow 校验单行数据的必填项与格式。
// 参数/返回：row 为待提交行（TorrentID 已由种子地址识别）；返回空串表示通过，否则返回中文原因。
// 失败场景：不适用。
// 副作用：无。
func validateLinkRow(row ApplyResult) string {
	if row.TorrentURL == "" {
		return "种子地址不能为空"
	}
	if row.TorrentID == "" {
		return "无法从种子地址识别出种子ID（请填写详情页地址，如 https://站点/details.php?id=123）"
	}
	if !isPositiveInt(row.TorrentID) {
		return "识别出的种子ID无效"
	}
	lowerURL := strings.ToLower(row.TargetURL)
	if lowerURL == "" {
		return "目标站地址不能为空"
	}
	if !strings.HasPrefix(lowerURL, "http://") && !strings.HasPrefix(lowerURL, "https://") {
		return "目标站地址必须以 http:// 或 https:// 开头"
	}
	parsed, err := url.Parse(row.TargetURL)
	if err != nil || parsed.Host == "" {
		return "目标站地址格式不正确"
	}
	return ""
}

// submitLink 提交单条外转链接并判定站点返回结果。
// 参数/返回：返回是否成功与展示文案。
// 失败场景：网络错误、HTTP 非 2xx/3xx、站点提示错误均返回 (false, 原因)。
// 副作用：向站点发送一次 POST 请求。
func submitLink(ctx context.Context, client *http.Client, applyURL, origin, referer, cookie string, row ApplyResult) (bool, string) {
	form := url.Values{}
	form.Set("act", "add_link")
	form.Set("confirm_ok", "1")
	form.Set("torrent_id", row.TorrentID)
	form.Set("torrent_name", row.TorrentName)
	form.Set("target_link", row.TargetURL)
	encoded := form.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, applyURL, strings.NewReader(encoded))
	if err != nil {
		return false, "构造请求失败: " + err.Error()
	}
	request.Header.Set("User-Agent", defaultUserAgent)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("Referer", referer)
	request.Header.Set("Origin", origin)
	request.Header.Set("Cookie", cookie)

	response, err := client.Do(request)
	if err != nil {
		return false, "请求失败: " + err.Error()
	}
	defer response.Body.Close()
	bodyBytes, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if readErr != nil {
		return false, "读取响应失败: " + readErr.Error()
	}
	body := string(bodyBytes)

	if response.StatusCode >= 300 && response.StatusCode < 400 {
		location := strings.TrimSpace(response.Header.Get("Location"))
		if strings.Contains(strings.ToLower(location), "login") {
			return false, "Cookie 已失效或未登录"
		}
		return true, "已提交（站点跳转）"
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false, fmt.Sprintf("站点返回 HTTP %d", response.StatusCode)
	}
	return parseApplyResponse(body)
}

var (
	// 站点提示容器：<div class="tp-msg tp-ok">...</div> / <div class="tp-msg tp-err">...</div>
	applyMessageRe = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*tp-msg[^"]*"[^>]*>(.*?)</div>`)
	applyClassRe   = regexp.MustCompile(`(?is)<div[^>]*class="([^"]*tp-msg[^"]*)"`)
	htmlTagRe      = regexp.MustCompile(`(?s)<[^>]+>`)
	spacesRe       = regexp.MustCompile(`\s+`)
)

// parseApplyResponse 解析 trainee-apply.php 的响应页面。
// 参数/返回：body 为页面 HTML；返回 (是否成功, 提示文案)。
// 失败场景：未登录页面/错误提示容器/关键词判为失败；无法识别时按已提交处理并注明。
// 副作用：无。
func parseApplyResponse(body string) (bool, string) {
	lowerBody := strings.ToLower(body)
	if strings.Contains(lowerBody, `action="login.php"`) ||
		strings.Contains(lowerBody, "login.php?returnto=") ||
		strings.Contains(lowerBody, "你还没有登录") {
		return false, "Cookie 已失效或未登录"
	}

	if match := applyMessageRe.FindStringSubmatch(body); len(match) >= 2 {
		message := cleanHTMLText(match[1])
		class := ""
		if classMatch := applyClassRe.FindStringSubmatch(body); len(classMatch) >= 2 {
			class = strings.ToLower(classMatch[1])
		}
		if strings.Contains(class, "err") || strings.Contains(class, "error") || strings.Contains(class, "bad") {
			if message == "" {
				message = "站点拒绝提交"
			}
			return false, message
		}
		if message == "" {
			message = "提交成功"
		}
		return true, message
	}

	text := cleanHTMLText(body)
	successKeywords := []string{"提交成功", "登记成功", "添加成功", "已提交", "已登记", "已记录", "等待审核"}
	for _, keyword := range successKeywords {
		if strings.Contains(text, keyword) {
			return true, extractKeywordSnippet(text, keyword)
		}
	}
	failureKeywords := []string{"失败", "错误", "抱歉", "无权", "权限不足", "验证码", "无效", "非法", "请先登录", "不能", "已存在", "超出", "限制", "请填写"}
	for _, keyword := range failureKeywords {
		if strings.Contains(text, keyword) {
			return false, extractKeywordSnippet(text, keyword)
		}
	}
	return true, "已提交（未识别站点提示，请到站点确认）"
}

// cleanHTMLText 去掉 HTML 标签并压缩空白。
func cleanHTMLText(raw string) string {
	stripped := htmlTagRe.ReplaceAllString(raw, " ")
	decoded := html.UnescapeString(stripped)
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, decoded)
	return strings.TrimSpace(spacesRe.ReplaceAllString(cleaned, " "))
}

// extractKeywordSnippet 从页面文本中截取关键词附近的提示片段。
func extractKeywordSnippet(text, keyword string) string {
	runes := []rune(text)
	keyRunes := []rune(keyword)
	idx := strings.Index(text, keyword)
	if idx < 0 {
		if len(runes) > 80 {
			return string(runes[:80])
		}
		return text
	}
	byteIdx := idx
	// 将字节下标换算成 rune 下标，避免截断中文。
	runeIdx := len([]rune(text[:byteIdx]))
	start := runeIdx - 40
	if start < 0 {
		start = 0
	}
	end := runeIdx + len(keyRunes) + 60
	if end > len(runes) {
		end = len(runes)
	}
	snippet := strings.TrimSpace(string(runes[start:end]))
	if len([]rune(snippet)) > 120 {
		snippet = string([]rune(snippet)[:120])
	}
	return snippet
}
