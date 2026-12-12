package repair

import (
	neturl "net/url"
	"regexp"
	"strings"
)

var (
	reImgBBCode = regexp.MustCompile(`(?is)\[img\](.*?)\[/img\]`)
	reImageURL  = regexp.MustCompile(`https?://[^\s\[\]"'<>]+\.(?:jpg|jpeg|png|webp|gif)`)
)

// ToBBCodeImages 将图片 URL 列表转换为 BBCode（每行一个 [img]...[/img]）。
func ToBBCodeImages(urls []string) string {
	clean := make([]string, 0, len(urls))
	for _, raw := range urls {
		url := strings.TrimSpace(raw)
		if url == "" {
			continue
		}
		clean = appendUniqueStringLocal(clean, url)
	}
	if len(clean) == 0 {
		return ""
	}
	rows := make([]string, 0, len(clean))
	for _, url := range clean {
		rows = append(rows, "[img]"+url+"[/img]")
	}
	return strings.Join(rows, "\n")
}

// ExtractImageURLsFromText 从 BBCode 或纯文本中提取图片 URL（去重）。
func ExtractImageURLsFromText(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return []string{}
	}
	result := make([]string, 0)
	for _, match := range reImgBBCode.FindAllStringSubmatch(trimmed, -1) {
		if len(match) < 2 {
			continue
		}
		url := strings.TrimSpace(match[1])
		if url != "" {
			result = appendUniqueStringLocal(result, url)
		}
	}
	for _, match := range reImageURL.FindAllString(trimmed, -1) {
		url := strings.TrimSpace(match)
		if url != "" {
			result = appendUniqueStringLocal(result, url)
		}
	}
	return result
}

// AbsolutizeURL 以 baseURL 为基准将相对链接补全为绝对链接。
func AbsolutizeURL(baseURL string, raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "//") {
		return "https:" + value
	}
	parsed, err := neturl.Parse(value)
	if err == nil && parsed.IsAbs() {
		return value
	}
	if strings.TrimSpace(baseURL) == "" {
		return value
	}
	base, err := neturl.Parse(baseURL)
	if err != nil {
		return value
	}
	resolved := base.ResolveReference(parsed)
	if resolved == nil {
		return value
	}
	return resolved.String()
}

// ownImageHostAllowlist 返回「自有图床」的域名白名单。
// 参数/返回：rootConfig 为应用根配置；返回可用于后缀匹配的域名列表（不含端口）。
// 失败场景：配置缺失时至少返回 Pixhost 两个根域名。
// 副作用：无。
//
// 判定口径：截图/海报上传的落点只可能是 Pixhost（img*.pixhost.to / .cc）或末日图床
// （Lsky Pro，域名固定 img.seedvault.cn）。两者都算「自有」，这样切换图床设置后，
// 之前上传过的截图仍可复用，不会因为换了图床就把自己的图当第三方图丢掉。
func ownImageHostAllowlist(rootConfig map[string]any) []string {
	hosts := []string{"pixhost.to", "pixhost.cc"}
	add := func(value string) {
		raw := strings.TrimSpace(value)
		if raw == "" {
			return
		}
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		parsed, err := neturl.Parse(raw)
		if err != nil || parsed == nil {
			return
		}
		host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
		if host == "" || !strings.Contains(host, ".") {
			return
		}
		hosts = appendUniqueStringLocal(hosts, host)
	}
	add(GetPixhostUploadConfigFromRootConfig(rootConfig).DirectHost)
	add(GetCheveretoConfigFromRootConfig(rootConfig).BaseURL)
	return hosts
}

// isOwnImageHostURL 判断图片地址是否落在自有图床域名内。
// 参数/返回：rawURL 为图片地址；rootConfig 提供图床配置；是自有图床返回 true。
// 失败场景：地址为空、无法解析或域名不在白名单时返回 false。
// 副作用：无。
func isOwnImageHostURL(rawURL string, rootConfig map[string]any) bool {
	return isOwnImageHostWithAllowlist(rawURL, ownImageHostAllowlist(rootConfig))
}

func isOwnImageHostWithAllowlist(rawURL string, allowlist []string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	parsed, err := neturl.Parse(trimmed)
	if err != nil || parsed == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return false
	}
	for _, allowed := range allowlist {
		allowed = strings.ToLower(strings.TrimSpace(allowed))
		if allowed == "" {
			continue
		}
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

// filterOwnImageHostURLs 只保留落在自有图床域名上的图片地址（保持原顺序、去重）。
// 参数/返回：urls 为候选图片地址；rootConfig 提供图床配置；返回过滤后的地址列表。
// 失败场景：所有地址都不是自有图床时返回空切片。
// 副作用：无。
func filterOwnImageHostURLs(urls []string, rootConfig map[string]any) []string {
	allowlist := ownImageHostAllowlist(rootConfig)
	result := make([]string, 0, len(urls))
	for _, raw := range urls {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if !isOwnImageHostWithAllowlist(trimmed, allowlist) {
			continue
		}
		result = appendUniqueStringLocal(result, trimmed)
	}
	return result
}

// ScreenshotsFromOwnImageHost 判断一段截图文本（BBCode/纯文本）里的图片是否全部落在自有图床。
// 参数/返回：text 为截图文本；rootConfig 提供图床配置；全部图片都在自有图床时返回 true。
// 失败场景：文本里没有图片、任一地址无法解析或不在白名单时返回 false。
// 副作用：无。
//
// 用途：自动发种在「源站自带截图」时默认直接复用，导致发到目标站的是源站图床的图
// （如 img.hdsky.me，目标站常见防盗链裂图）。调用方据此判断是否需要用本地/代理重新截图。
func ScreenshotsFromOwnImageHost(text string, rootConfig map[string]any) bool {
	urls := ExtractImageURLsFromText(text)
	if len(urls) == 0 {
		return false
	}
	allowlist := ownImageHostAllowlist(rootConfig)
	for _, raw := range urls {
		if !isOwnImageHostWithAllowlist(raw, allowlist) {
			return false
		}
	}
	return true
}

// excludeImageURLs 从 urls 中剔除 exclude 里的地址（用于「自有图床截图」与「源站第三方截图」分组）。
// 参数/返回：urls 为全量地址；exclude 为需要剔除的地址；返回剔除后的地址列表（保持原顺序）。
// 失败场景：输入为空时返回空切片。
// 副作用：无。
func excludeImageURLs(urls []string, exclude []string) []string {
	if len(urls) == 0 {
		return []string{}
	}
	skip := make(map[string]struct{}, len(exclude))
	for _, item := range exclude {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			skip[trimmed] = struct{}{}
		}
	}
	result := make([]string, 0, len(urls))
	for _, raw := range urls {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, ok := skip[trimmed]; ok {
			continue
		}
		result = appendUniqueStringLocal(result, trimmed)
	}
	return result
}

func appendUniqueStringLocal(items []string, value string) []string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return items
	}
	for _, existing := range items {
		if existing == trimmed {
			return items
		}
	}
	return append(items, trimmed)
}
