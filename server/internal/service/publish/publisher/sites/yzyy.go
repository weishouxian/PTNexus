package sites

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/config"
	acquirefetch "github.com/pt-nexus/server/internal/service/acquire/fetch"
	"github.com/pt-nexus/server/internal/service/publish/publisher"
	publishuploader "github.com/pt-nexus/server/internal/service/publish/uploader"
	"gopkg.in/yaml.v3"
)

// yzyyConfig 对应 server/configs/yzyy.yaml：版块 ID 与路径。
// YzYY（www.yzyy.org）是 Discuz + dz_seed 插件站，发种走「帖子 + 分类信息 + 种子 base64」，
// 不是 NexusPHP 六维度表单，因此走专属适配器而不是通用 PublishPublic。
type yzyyConfig struct {
	SiteName      string            `yaml:"site_name"`
	Categories    map[string]string `yaml:"categories"`
	NewThreadPath string            `yaml:"newthread_path"`
	PostPath      string            `yaml:"post_path"`
}

var yzyyDefaultConfig = yzyyConfig{
	SiteName: "YzYY",
	Categories: map[string]string{
		"movie_cn":      "13",
		"movie_foreign": "14",
		"tv_cn":         "9",
		"tv_foreign":    "8",
		"variety":       "42",
		"ai_tv":         "30",
		"ai_movie":      "31",
		"music_cn":      "10",
		"music_foreign": "11",
		"software":      "34",
		"audiobook":     "43",
	},
	NewThreadPath: "/forum.php?mod=post&action=newthread",
	PostPath:      "/forum.php?mod=post&action=newthread&extra=&topicsubmit=yes",
}

func loadYzYYConfig() yzyyConfig {
	cfg := yzyyConfig{SiteName: yzyyDefaultConfig.SiteName, Categories: map[string]string{}, NewThreadPath: yzyyDefaultConfig.NewThreadPath, PostPath: yzyyDefaultConfig.PostPath}
	for k, v := range yzyyDefaultConfig.Categories {
		cfg.Categories[k] = v
	}
	paths := config.ResolveRuntimePaths()
	data, err := os.ReadFile(filepath.Join(paths.BaseDir, "configs", "yzyy.yaml"))
	if err != nil {
		return cfg
	}
	var override yzyyConfig
	if err := yaml.Unmarshal(data, &override); err != nil {
		return cfg
	}
	if v := strings.TrimSpace(override.SiteName); v != "" {
		cfg.SiteName = v
	}
	if v := strings.TrimSpace(override.NewThreadPath); v != "" {
		cfg.NewThreadPath = v
	}
	if v := strings.TrimSpace(override.PostPath); v != "" {
		cfg.PostPath = v
	}
	for k, v := range override.Categories {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key != "" && val != "" {
			cfg.Categories[key] = val
		}
	}
	return cfg
}

const yzyyBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:162.0) Gecko/20100101 Firefox/162.0"

var (
	yzyyInputTagRe    = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	yzyyControlTagRe  = regexp.MustCompile(`(?is)<(?:select|textarea)\b[^>]*>`)
	yzyyFormTagRe     = regexp.MustCompile(`(?is)<form\b[^>]*>`)
	yzyyAttrRe        = regexp.MustCompile(`(?i)([a-zA-Z0-9_:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	yzyyAlertErrorRe  = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*alert_error[^"]*"[^>]*>(.*?)</div>`)
	yzyyAlertRightRe  = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*alert_right[^"]*"[^>]*>(.*?)</div>`)
	yzyyMessageTextRe = regexp.MustCompile(`(?is)<div[^>]*id="messagetext"[^>]*>(.*?)</div>`)
	yzyyScriptBlockRe = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	yzyyStyleBlockRe  = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	yzyyTagStripRe    = regexp.MustCompile(`(?s)<[^>]+>`)
	yzyyJSONURLRe     = regexp.MustCompile(`(?i)"url"\s*:\s*"([^"]+)"`)
	yzyyTidParamRe    = regexp.MustCompile(`(?i)(?:[?&](?:amp;)?|[\s"'])tid=(\d+)`)
	yzyyTidPathRe     = regexp.MustCompile(`(?i)thread-(\d+)-1-1\.html`)
	yzyyJSRedirectRe  = regexp.MustCompile(`(?is)(?:location\.href\s*=\s*|location\.replace\s*\(\s*)["']([^"']+)["']`)
	yzyyLinkURLRe     = regexp.MustCompile(`href\s*=\s*["']([^"']+)["']`)
	yzyyURLRe         = regexp.MustCompile(`https?://[^\s\[\]"'<>]+`)
	yzyyCJKRe         = regexp.MustCompile(`[\p{Han}]`)
	yzyyLatinWordRe   = regexp.MustCompile(`[A-Za-z]{2,}`)
	yzyyKanaRe        = regexp.MustCompile(`[\x{3040}-\x{309f}\x{30a0}-\x{30ff}]`)
	yzyyDiscuzUIDRe   = regexp.MustCompile(`discuz_uid\s*=\s*'(\d+)'`)
)

// ---------- 会话与 HTTP ----------

type yzyyFormField struct {
	Name  string
	Value string
}

type yzyySession struct {
	base    string
	client  *http.Client
	cookies map[string]string
	order   []string
}

func newYzYYSession(baseURL, cookie string) *yzyySession {
	s := &yzyySession{
		base:    strings.TrimRight(baseURL, "/"),
		client:  &http.Client{Timeout: 120 * time.Second},
		cookies: map[string]string{},
	}
	// CheckRedirect 必须返回 ErrUseLastResponse：不自动跟随，才能同时捕获 Set-Cookie 与 302 Location。
	s.client.CheckRedirect = func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx := strings.Index(part, "=")
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:idx])
		value := strings.TrimSpace(part[idx+1:])
		if name == "" {
			continue
		}
		if _, exists := s.cookies[name]; !exists {
			s.order = append(s.order, name)
		}
		s.cookies[name] = value
	}
	return s
}

func (s *yzyySession) cookieHeader() string {
	parts := make([]string, 0, len(s.order))
	for _, name := range s.order {
		value, ok := s.cookies[name]
		if !ok {
			continue
		}
		parts = append(parts, name+"="+value)
	}
	return strings.Join(parts, "; ")
}

func (s *yzyySession) absorbCookies(resp *http.Response) {
	if resp == nil {
		return
	}
	now := time.Now()
	for _, c := range resp.Cookies() {
		if c.Name == "" {
			continue
		}
		if c.MaxAge < 0 || (!c.Expires.IsZero() && c.Expires.Before(now)) {
			delete(s.cookies, c.Name)
			continue
		}
		if _, exists := s.cookies[c.Name]; !exists {
			s.order = append(s.order, c.Name)
		}
		s.cookies[c.Name] = c.Value
	}
}

func yzyyResolveReferer(baseRef, location string) string {
	base, err1 := url.Parse(baseRef)
	ref, err2 := url.Parse(location)
	if err1 != nil || err2 != nil {
		return location
	}
	return base.ResolveReference(ref).String()
}

func (s *yzyySession) do(method, target string, body []byte, contentType, referer string, follow bool) (int, http.Header, []byte, error) {
	current := target
	curMethod := method
	curBody := body
	curCT := contentType
	curRef := referer
	for hop := 0; hop < 6; hop++ {
		var reader io.Reader
		if curBody != nil {
			reader = bytes.NewReader(curBody)
		}
		req, err := http.NewRequest(curMethod, current, reader)
		if err != nil {
			return 0, nil, nil, err
		}
		req.Header.Set("User-Agent", yzyyBrowserUA)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		if curRef != "" {
			req.Header.Set("Referer", curRef)
		}
		if curCT != "" {
			req.Header.Set("Content-Type", curCT)
		}
		if curMethod != "GET" {
			req.Header.Set("Origin", s.base)
		}
		if c := s.cookieHeader(); c != "" {
			req.Header.Set("Cookie", c)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return 0, nil, nil, err
		}
		data, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return 0, nil, data, readErr
		}
		s.absorbCookies(resp)
		status := resp.StatusCode
		if follow && (status == http.StatusMovedPermanently || status == http.StatusFound || status == http.StatusSeeOther || status == http.StatusTemporaryRedirect || status == http.StatusPermanentRedirect) {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			if loc == "" {
				return status, resp.Header, data, nil
			}
			next := yzyyResolveReferer(current, loc)
			if status == http.StatusSeeOther || ((status == http.StatusMovedPermanently || status == http.StatusFound) && curMethod != "GET") {
				curMethod = "GET"
				curBody = nil
				curCT = ""
			}
			curRef = current
			current = next
			continue
		}
		return status, resp.Header, data, nil
	}
	return 0, nil, nil, fmt.Errorf("YzYY 请求重定向次数过多: %s", target)
}

// ---------- 页面解析 ----------

func yzyyParseTagAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range yzyyAttrRe.FindAllStringSubmatch(tag, -1) {
		key := strings.ToLower(strings.TrimSpace(m[1]))
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if _, exists := out[key]; !exists {
			out[key] = stdhtml.UnescapeString(val)
		}
	}
	return out
}

func yzyyScanInputs(page string) (map[string]string, map[string]bool) {
	values := map[string]string{}
	present := map[string]bool{}
	for _, tag := range yzyyInputTagRe.FindAllString(page, -1) {
		attrs := yzyyParseTagAttrs(tag)
		name := strings.TrimSpace(attrs["name"])
		if name == "" {
			continue
		}
		present[name] = true
		if _, exists := values[name]; !exists {
			values[name] = attrs["value"]
		}
	}
	for _, tag := range yzyyControlTagRe.FindAllString(page, -1) {
		attrs := yzyyParseTagAttrs(tag)
		name := strings.TrimSpace(attrs["name"])
		if name != "" {
			present[name] = true
		}
	}
	return values, present
}

func yzyyExtractFormAction(page, baseURL, fid, fallbackPath string) string {
	for _, tag := range yzyyFormTagRe.FindAllString(page, -1) {
		attrs := yzyyParseTagAttrs(tag)
		if !strings.EqualFold(strings.TrimSpace(attrs["id"]), "postform") {
			continue
		}
		action := strings.TrimSpace(attrs["action"])
		if action == "" {
			break
		}
		return yzyyResolveReferer(baseURL+"/", action)
	}
	if fallbackPath != "" {
		if strings.HasPrefix(fallbackPath, "/") {
			return strings.TrimRight(baseURL, "/") + fallbackPath
		}
		return strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(fallbackPath, "/")
	}
	return strings.TrimRight(baseURL, "/") + "/forum.php?mod=post&action=newthread&fid=" + url.QueryEscape(fid)
}

func yzyyVisibleText(raw string) string {
	raw = yzyyScriptBlockRe.ReplaceAllString(raw, " ")
	raw = yzyyStyleBlockRe.ReplaceAllString(raw, " ")
	text := yzyyTagStripRe.ReplaceAllString(raw, " ")
	text = stdhtml.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

func yzyyExtractNoticeText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if m := yzyyAlertErrorRe.FindStringSubmatch(raw); len(m) >= 2 {
		if text := yzyyVisibleText(m[1]); text != "" {
			return text
		}
	}
	if m := yzyyMessageTextRe.FindStringSubmatch(raw); len(m) >= 2 {
		if text := yzyyVisibleText(m[1]); text != "" {
			return text
		}
	}
	// 插件自绘错误页：取 div 内纯文本，过长时截断
	if strings.Contains(raw, "alert_error") || strings.Contains(raw, "提示信息") || strings.Contains(raw, "传送中") {
		text := yzyyVisibleText(raw)
		if len(text) > 300 {
			text = text[:300] + "..."
		}
		if text != "" {
			return text
		}
	}
	return ""
}

func yzyyLooksLikeLoginPage(page string) bool {
	if strings.Contains(page, `id="postform"`) {
		return false
	}
	// Discuz 页头即使已登录也带 member.php?mod=logging&action=logout（“退出登录”），
	// dz_seed 配置里还带 loginUrl=member.php?mod=logging...&action=login，
	// 所以不能按 mod=logging 判断。页面脚本里的 discuz_uid 最可靠：未登录为 '0'，登录后为真实 UID。
	if m := yzyyDiscuzUIDRe.FindStringSubmatch(page); len(m) >= 2 {
		return strings.TrimSpace(m[1]) == "0"
	}
	// 兜底：页面出现登录表单或明确的“请先登录”提示。
	return strings.Contains(page, `id="loginform`) ||
		strings.Contains(page, `name="loginform`) ||
		strings.Contains(page, "请先登录") ||
		strings.Contains(page, "立即登录")
}

func (s *yzyySession) fetchNewThreadPage(fid string) (string, string, map[string]string, map[string]bool, error) {
	pageURL := strings.TrimRight(s.base, "/") + "/forum.php?mod=post&action=newthread&fid=" + url.QueryEscape(fid)
	status, _, body, err := s.do("GET", pageURL, nil, "", strings.TrimRight(s.base, "/")+"/", true)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("YzYY 打开发帖页失败: %w", err)
	}
	if status != http.StatusOK {
		return "", "", nil, nil, fmt.Errorf("YzYY 打开发帖页失败: HTTP %d", status)
	}
	page := string(body)
	if yzyyLooksLikeLoginPage(page) {
		return "", "", nil, nil, &publishuploader.RejectedError{Reason: "YzYY Cookie 已失效或未登录，请重新填写站点 Cookie"}
	}
	// 新版账号首次发帖会先弹出「发帖须知」插件页，需要同意后才会出现 postform。
	if strings.Contains(page, "liangzai_postingnotice:remind") && !strings.Contains(page, `id="postform"`) {
		values, _ := yzyyScanInputs(page)
		formhash := strings.TrimSpace(values["formhash"])
		if formhash == "" {
			return "", "", nil, nil, fmt.Errorf("YzYY 发帖须知页缺少 formhash")
		}
		form := url.Values{}
		form.Set("formhash", formhash)
		form.Set("action", "newthread")
		form.Set("fid", fid)
		form.Set("tid", "")
		form.Set("repquote", "")
		form.Set("pid", "")
		noticeURL := strings.TrimRight(s.base, "/") + "/plugin.php?id=liangzai_postingnotice:remind"
		st2, _, b2, err := s.do("POST", noticeURL, []byte(form.Encode()), "application/x-www-form-urlencoded", pageURL, true)
		if err != nil {
			return "", "", nil, nil, fmt.Errorf("YzYY 同意发帖须知失败: %w", err)
		}
		if st2 != http.StatusOK {
			return "", "", nil, nil, fmt.Errorf("YzYY 同意发帖须知失败: HTTP %d", st2)
		}
		page = string(b2)
		if yzyyLooksLikeLoginPage(page) {
			return "", "", nil, nil, &publishuploader.RejectedError{Reason: "YzYY Cookie 已失效或未登录，请重新填写站点 Cookie"}
		}
	}
	if !strings.Contains(page, `id="postform"`) {
		text := yzyyExtractNoticeText(page)
		if text == "" {
			text = "页面未包含发帖表单"
		}
		if strings.Contains(page, "请先登录") || strings.Contains(page, "没有权限") || strings.Contains(page, "无权") || strings.Contains(page, "禁止") {
			return "", "", nil, nil, &publishuploader.RejectedError{Reason: "YzYY 无法打开发帖页: " + text}
		}
		return "", "", nil, nil, fmt.Errorf("YzYY 未找到发帖表单: %s", text)
	}
	values, present := yzyyScanInputs(page)
	action := yzyyExtractFormAction(page, s.base, fid, "")
	if strings.TrimSpace(action) == "" {
		action = strings.TrimRight(s.base, "/") + "/forum.php?mod=post&action=newthread&fid=" + url.QueryEscape(fid) + "&extra=&topicsubmit=yes"
	}
	return page, action, values, present, nil
}

// ---------- 发布主流程 ----------

type yzyyTorrentInfo struct {
	Name      string
	Size      int64
	SizeText  string
	FileNames []string
}

// PublishYzYY 将种子发布到 YzYY（www.yzyy.org）。
// 参数/返回：input 提供站点配置、Cookie、种子路径与统一发布字段；返回帖子 URL、已存在标记与过程日志。
// 失败场景：缺少关键信息、类型暂不支持或年份缺失时返回 *publisher.PreCheckError；
// 站点校验/权限拒绝返回 *uploader.RejectedError；其余网络/解析异常返回普通 error。
// 副作用：读取本地种子文件，并向 www.yzyy.org 发起 GET 发帖页、查重与 multipart 发帖请求。
func PublishYzYY(input publisher.PublishInput) (publisher.PublishResult, error) {
	logs := make([]string, 0, 12)
	appendLog := func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	buildResult := func(url string, existing bool) publisher.PublishResult {
		return publisher.PublishResult{PublishURL: url, IsExistingTorrent: existing, AttemptDetailLog: strings.Join(logs, "\n")}
	}
	precheck := func(reason string) (publisher.PublishResult, error) {
		appendLog("发布前校验失败: %s", reason)
		return buildResult("", false), publisher.NewPreCheckError(reason)
	}

	baseURL := normalizeBaseURL(input.BaseURL)
	if baseURL == "" {
		return buildResult("", false), fmt.Errorf("YzYY 发种缺少 base_url")
	}
	cookie := strings.TrimSpace(input.Cookie)
	if cookie == "" {
		return buildResult("", false), fmt.Errorf("YzYY 发种缺少 cookie：请在 webui 站点配置的 Cookie 栏填写登录态")
	}

	cfg := loadYzYYConfig()
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(strings.TrimSpace(input.TorrentPath)), ".torrent")
	}
	if title == "" {
		return buildResult("", false), fmt.Errorf("YzYY 发种缺少标题")
	}

	mediaInfo := strings.TrimSpace(input.MediaInfo)
	if mediaInfo == "" {
		mediaInfo = strings.TrimSpace(toStringAny(input.UploadData["mediainfo"], ""))
	}
	if mediaInfo == "" {
		mediaInfo = strings.TrimSpace(toStringAny(input.UploadData["media_info"], ""))
	}
	if mediaInfo == "" {
		mediaInfo = strings.TrimSpace(toStringAny(input.UploadData["mediainfo_text"], ""))
	}
	if mediaInfo == "" {
		return precheck("YzYY 发种页要求必须填写 MediaInfo（分类信息字段由 MediaInfo 推导），当前发布数据里为空")
	}

	fid, kind, err := yzyyResolveCategory(input, cfg)
	if err != nil {
		if reason, ok := publisher.AsPreCheckError(err); ok {
			return precheck(reason)
		}
		return buildResult("", false), err
	}

	yearText, yearSource, ok := yzyyResolveYear(input)
	if !ok {
		return precheck("YzYY 分类信息「发行时间」为必填，无法从标题/资源信息/简介中识别 4 位年份")
	}
	appendLog("发行年份: %s（%s）", yearText, yearSource)

	torrentPath := strings.TrimSpace(input.TorrentPath)
	if torrentPath == "" {
		return buildResult("", false), fmt.Errorf("YzYY 发种缺少种子文件路径")
	}
	torrentBytes, err := os.ReadFile(torrentPath)
	if err != nil {
		return buildResult("", false), fmt.Errorf("读取种子文件失败: %w", err)
	}
	torrentInfo := yzyyParseTorrentInfo(torrentBytes, torrentPath)
	if torrentInfo.SizeText == "" {
		appendLog("警告: 未能解析种子体积，尝试使用 MediaInfo 的 File size")
	}

	if os.Getenv("UPLOAD_TEST_MODE") == "true" {
		appendLog("--- [YzYY] 测试模式：跳过实际发种（版块 fid=%s，类型 %s）---", fid, kind)
		return publisher.PublishResult{
			PublishURL:       strings.TrimRight(baseURL, "/") + "/forum.php?mod=viewthread&tid=999999999",
			AttemptDetailLog: strings.Join(logs, "\n"),
		}, nil
	}

	body := yzyyNormalizeIntroText(resolveUploadSection(input.UploadData, "body"))
	if body == "" {
		body = yzyyNormalizeIntroText(strings.TrimSpace(input.Description))
	}
	statement := strings.TrimSpace(resolveUploadSection(input.UploadData, "statement"))
	media := yzyyParseMediaInfo(mediaInfo)
	cnName, enName, nameNotes := yzyyResolveNames(input, body, title)
	for _, note := range nameNotes {
		appendLog("%s", note)
	}

	tags := resolveSiteCombinedTags(input.UploadData)
	countries, countryNotes := yzyyResolveCountries(input, body, fid, cfg, title)
	appendLog("版块: fid=%s（%s） 地区选项: %s", fid, kind, strings.Join(countries, ","))
	for _, note := range countryNotes {
		appendLog("%s", note)
	}

	session := newYzYYSession(baseURL, cookie)
	page, postActionURL, hiddenValues, present, err := session.fetchNewThreadPage(fid)
	if err != nil {
		if _, ok := publishuploader.AsRejectedError(err); ok {
			return buildResult("", false), err
		}
		appendLog("打开 YzYY 发帖页失败: %v", err)
		return buildResult("", false), err
	}
	if strings.Contains(page, "updateseccode") || strings.Contains(page, `id="seccheck"`) {
		appendLog("提示: 发帖页包含图形验证码（seccheck），当前账号若被站点强制验证码，自动发种会被拒绝")
	}
	formhash := strings.TrimSpace(hiddenValues["formhash"])
	if formhash == "" {
		return buildResult("", false), fmt.Errorf("YzYY 发帖页缺少 formhash（Cookie 可能已失效）")
	}
	posttime := strings.TrimSpace(hiddenValues["posttime"])
	if posttime == "" {
		posttime = strconv.FormatInt(time.Now().Unix(), 10)
	}

	ctx := yzyyPublishContext{
		input:         input,
		cfg:           cfg,
		fid:           fid,
		kind:          kind,
		title:         title,
		subtitle:      strings.TrimSpace(input.Subtitle),
		cnName:        cnName,
		enName:        enName,
		year:          yearText,
		body:          body,
		statement:     statement,
		mediaInfo:     mediaInfo,
		media:         media,
		torrentInfo:   torrentInfo,
		tags:          tags,
		present:       present,
		countries:     countries,
		message:       "",
		base64Torrent: base64.StdEncoding.EncodeToString(torrentBytes),
	}
	ctx.poster = yzyyResolvePoster(input)
	ctx.screenshots = yzyyExtractScreenshotURLs(input)
	ctx.group = yzyyResolveReleaseGroup(input, title, torrentInfo)
	ctx.genres = yzyyExtractGenres(body)
	ctx.message = yzyyBuildMessage(ctx)

	fields := make([]yzyyFormField, 0, 64)
	addField := func(name, value string) {
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if name == "" || value == "" {
			return
		}
		fields = append(fields, yzyyFormField{Name: name, Value: value})
	}

	addField("formhash", formhash)
	addField("posttime", posttime)
	addField("wysiwyg", "0")
	if strings.TrimSpace(hiddenValues["sortid"]) != "" {
		addField("sortid", strings.TrimSpace(hiddenValues["sortid"]))
		addField("selectsortid", strings.TrimSpace(hiddenValues["sortid"]))
	}
	addField("typeid", "0")
	addField("subject", title)
	addField("message", ctx.message)
	addField("usesig", "1")
	addField("allownoticeauthor", "1")

	// 分类信息字段（typeoption[...]）
	typeFields, typeNotes := yzyyBuildTypeOptionFields(ctx)
	for _, note := range typeNotes {
		appendLog("%s", note)
	}
	if missing := yzyyMissingRequiredTypeOptions(ctx, typeFields); len(missing) > 0 {
		return precheck("YzYY 分类信息缺少必填字段: " + strings.Join(missing, "、"))
	}
	fields = append(fields, typeFields...)

	// dz_seed 插件隐藏字段：最终发帖时由插件落库种子
	addField("dz_seed_torrent_b64", ctx.base64Torrent)
	addField("dz_seed_torrent_origname", filepath.Base(torrentPath))
	addField("dz_seed_promotion", "1")
	addField("dz_seed_tid", "0")
	if yzyyHasNoRepostTag(tags, title) {
		addField("dz_seed_no_repost", "1")
	}
	if v := yzyyResolveIMDbID(input); v != "" {
		addField("dz_seed_imdb_id", v)
	}
	if v := yzyyResolveDoubanID(input); v != "" {
		addField("dz_seed_douban_id", v)
	}

	// 重复种子预检：命中则按“已存在”返回，避免无人值守重复发帖。
	if dupTID, dupSubject, dup := session.checkDuplicate(ctx.base64Torrent, strings.TrimRight(baseURL, "/")+"/forum.php?mod=post&action=newthread&fid="+url.QueryEscape(fid)); dup {
		existingURL := strings.TrimRight(baseURL, "/") + "/forum.php"
		if dupTID > 0 {
			existingURL = strings.TrimRight(baseURL, "/") + "/forum.php?mod=viewthread&tid=" + strconv.Itoa(dupTID)
		}
		msg := "YzYY 该种子已发布"
		if dupTID > 0 {
			msg += fmt.Sprintf("（tid=%d）", dupTID)
		}
		if strings.TrimSpace(dupSubject) != "" {
			msg += "：" + strings.TrimSpace(dupSubject)
		}
		appendLog("%s", msg)
		return buildResult(existingURL, true), fmt.Errorf("%s", msg)
	}

	appendLog("提交发帖: fid=%s subject=%s 字段数=%d", fid, title, len(fields))
	appendLog("分类信息: 中文名=%s 英文名=%s 体积=%s 国家=%s", cnName, enName, firstNonEmpty(torrentInfo.SizeText, ctx.media.fileSize), strings.Join(countries, ","))

	bodyBytes, contentType := yzyyEncodeMultipart(fields)
	status, headers, respBody, err := session.do("POST", postActionURL, bodyBytes, contentType, strings.TrimRight(baseURL, "/")+"/forum.php?mod=post&action=newthread&fid="+url.QueryEscape(fid), false)
	if err != nil {
		appendLog("提交发帖请求失败: %v", err)
		return buildResult("", false), fmt.Errorf("YzYY 提交发帖请求失败: %w", err)
	}
	tid, publishURL, submitErr := yzyyParseSubmitResponse(baseURL, fid, status, headers, respBody, session, postActionURL)
	if submitErr != nil {
		appendLog("发帖失败: %v", submitErr)
		return buildResult(publishURL, false), submitErr
	}
	appendLog("发布成功: tid=%d url=%s", tid, publishURL)
	return buildResult(publishURL, false), nil
}

// ---------- 上下文与字段构造 ----------

type yzyyPublishContext struct {
	input         publisher.PublishInput
	cfg           yzyyConfig
	fid           string
	kind          string
	title         string
	subtitle      string
	cnName        string
	enName        string
	year          string
	body          string
	statement     string
	mediaInfo     string
	media         yzyyParsedMedia
	torrentInfo   yzyyTorrentInfo
	tags          map[string]struct{}
	present       map[string]bool
	countries     []string
	poster        string
	screenshots   []string
	group         string
	genres        []string
	message       string
	base64Torrent string
}

func yzyyEncodeMultipart(fields []yzyyFormField) ([]byte, string) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for _, field := range fields {
		_ = writer.WriteField(field.Name, field.Value)
	}
	_ = writer.Close()
	return buf.Bytes(), writer.FormDataContentType()
}

func (s *yzyySession) checkDuplicate(base64Torrent, referer string) (int, string, bool) {
	form := url.Values{}
	form.Set("dz_seed_torrent_b64", base64Torrent)
	form.Set("tid", "0")
	status, _, body, err := s.do("POST", strings.TrimRight(s.base, "/")+"/plugin.php?id=dz_seed:seed_detail&action=check_duplicate", []byte(form.Encode()), "application/x-www-form-urlencoded; charset=UTF-8", referer, false)
	if err != nil || status != http.StatusOK {
		return 0, "", false
	}
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil {
		return 0, "", false
	}
	dup := false
	switch v := payload["dup"].(type) {
	case float64:
		dup = v != 0
	case bool:
		dup = v
	case string:
		dup = v == "1" || strings.EqualFold(v, "true")
	}
	if !dup {
		return 0, "", false
	}
	tid := yzyyAnyToInt(payload["tid"])
	if tid == 0 {
		tid = yzyyAnyToInt(payload["thread_id"])
	}
	subject := toStringAny(payload["subject"], "")
	return tid, subject, true
}

func yzyyAnyToInt(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	default:
		return 0
	}
}

func yzyyExtractTID(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	if m := yzyyTidPathRe.FindStringSubmatch(text); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	if m := yzyyTidParamRe.FindStringSubmatch(text); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func yzyyParseSubmitResponse(baseURL, fid string, status int, headers http.Header, body []byte, session *yzyySession, postURL string) (int, string, error) {
	base := strings.TrimRight(baseURL, "/")
	viewURL := func(tid int) string {
		return fmt.Sprintf("%s/forum.php?mod=viewthread&tid=%d", base, tid)
	}
	loc := ""
	if headers != nil {
		loc = strings.TrimSpace(headers.Get("Location"))
	}
	if (status == http.StatusMovedPermanently || status == http.StatusFound || status == http.StatusSeeOther) && loc != "" {
		if tid := yzyyExtractTID(loc); tid > 0 {
			return tid, viewURL(tid), nil
		}
		nextURL := yzyyResolveReferer(postURL, loc)
		st2, hd2, body2, err := session.do("GET", nextURL, nil, "", postURL, false)
		if err != nil {
			return 0, "", fmt.Errorf("YzYY 发帖后跳转失败: %w", err)
		}
		status, headers, body = st2, hd2, body2
		if headers != nil {
			loc = strings.TrimSpace(headers.Get("Location"))
			if tid := yzyyExtractTID(loc); tid > 0 {
				return tid, viewURL(tid), nil
			}
		}
	}
	text := string(body)
	if status >= 500 || strings.Contains(text, "cf-challenge") || strings.Contains(text, "Just a moment") {
		return 0, "", fmt.Errorf("YzYY 发帖失败: HTTP %d %s", status, yzyyShortText(text, 160))
	}
	// Discuz 的提示信息页：发帖被拒（如「抱歉，验证码填写错误」）返回的也是 200 + alert_error。
	// 必须在找 tid 之前判断：错误页同样带页头全局公告链接（thread-6956-1-1.html），
	// 绝不能扫整页抓 tid，否则会把公告误认成本次发帖的 tid。
	if yzyyHasAlertError(text) {
		notice := yzyyExtractNoticeText(text)
		if notice == "" {
			notice = "站点返回错误提示页（未提供具体原因）"
		}
		return 0, "", yzyyRejectedErrorFromNotice(notice)
	}
	// 只从提示区域（#messagetext / alert_right）或成功跳转脚本里取本次发帖 tid。
	if tid := yzyyExtractSubmitTID(text); tid > 0 {
		return tid, viewURL(tid), nil
	}
	notice := yzyySubmitNoticeText(text)
	if notice != "" && (strings.Contains(notice, "审核") || strings.Contains(notice, "发表成功") || strings.Contains(notice, "发帖成功") || strings.Contains(notice, "感谢您的分享") || strings.Contains(notice, "帖子已发表") || strings.Contains(notice, "分享成功")) {
		// 审核/无跳转的帖子：没有 tid 时按成功处理，返回版块列表页兜底。
		return 0, base + "/forum.php?mod=forumdisplay&fid=" + url.QueryEscape(fid), nil
	}
	if yzyyLooksLikeLoginPage(text) || strings.Contains(text, "请先登录") || strings.Contains(text, "无权") || strings.Contains(text, "没有权限") {
		return 0, "", &publishuploader.RejectedError{Reason: "YzYY 发帖被拒绝: Cookie 无效或账号无发帖权限"}
	}
	if notice != "" {
		return 0, "", yzyyRejectedErrorFromNotice(notice)
	}
	if status != http.StatusOK && status != http.StatusMovedPermanently && status != http.StatusFound && status != http.StatusSeeOther {
		return 0, "", fmt.Errorf("YzYY 发帖失败: HTTP %d", status)
	}
	return 0, "", fmt.Errorf("YzYY 发帖返回无法识别（HTTP %d）: %s", status, yzyyShortText(text, 200))
}

// yzyyExtractMessageBlock 提取 Discuz 提示信息页的正文容器（#messagetext 或 alert_right）。
// 参数/返回：raw 为响应 HTML；返回容器内部 HTML，找不到返回空字符串。
// 失败场景：不适用。
// 副作用：无。
func yzyyExtractMessageBlock(raw string) string {
	if m := yzyyMessageTextRe.FindStringSubmatch(raw); len(m) >= 2 {
		return m[1]
	}
	if m := yzyyAlertRightRe.FindStringSubmatch(raw); len(m) >= 2 {
		return m[1]
	}
	return ""
}

// yzyyHasAlertError 判断响应是否为 Discuz 错误提示页（alert_error）。
// 参数/返回：raw 为响应 HTML；命中返回 true。
// 失败场景：不适用。
// 副作用：无。
func yzyyHasAlertError(raw string) bool {
	return yzyyAlertErrorRe.MatchString(raw) ||
		strings.Contains(raw, `class="alert_error"`) ||
		strings.Contains(raw, `class='alert_error'`)
}

// yzyySubmitNoticeText 读取发帖结果提示文案（优先提示容器正文，其次 alert_error/提示信息页）。
// 参数/返回：raw 为响应 HTML；返回压缩后的纯文本。
// 失败场景：不适用。
// 副作用：无。
func yzyySubmitNoticeText(raw string) string {
	if block := yzyyExtractMessageBlock(raw); block != "" {
		if text := yzyyVisibleText(block); text != "" {
			return text
		}
	}
	return yzyyExtractNoticeText(raw)
}

// yzyyExtractTIDFromFragment 从一段可信片段（提示容器或跳转脚本）里提取帖子 tid。
// 参数/返回：fragment 为 HTML/JS 片段；返回 tid，找不到返回 0。
// 失败场景：不适用。
// 副作用：无。
func yzyyExtractTIDFromFragment(fragment string) int {
	if strings.TrimSpace(fragment) == "" {
		return 0
	}
	threadURL := func(u string) bool {
		return strings.Contains(u, "viewthread") || strings.Contains(u, "thread-")
	}
	for _, m := range yzyyJSRedirectRe.FindAllStringSubmatch(fragment, -1) {
		if len(m) >= 2 && threadURL(m[1]) {
			if tid := yzyyExtractTID(m[1]); tid > 0 {
				return tid
			}
		}
	}
	for _, m := range yzyyJSONURLRe.FindAllStringSubmatch(fragment, -1) {
		if len(m) < 2 {
			continue
		}
		u := stdhtml.UnescapeString(strings.ReplaceAll(m[1], `\/`, `/`))
		if threadURL(u) {
			if tid := yzyyExtractTID(u); tid > 0 {
				return tid
			}
		}
	}
	for _, m := range yzyyLinkURLRe.FindAllStringSubmatch(fragment, -1) {
		if len(m) >= 2 && threadURL(m[1]) {
			if tid := yzyyExtractTID(m[1]); tid > 0 {
				return tid
			}
		}
	}
	return 0
}

// yzyyExtractSubmitTID 从发帖响应中提取本次新帖 tid。
// 参数/返回：raw 为响应 HTML；返回 tid，找不到返回 0。
// 失败场景：不适用。
// 副作用：无。
// 注意：不扫描整页普通链接——YzYY 每页页头都带全局公告（thread-6956-1-1.html），
// 整页扫 tid 会把公告帖误当成本次发帖的 tid（曾导致发布记录写「成功 tid=6956」而实际未发出）。
func yzyyExtractSubmitTID(raw string) int {
	if block := yzyyExtractMessageBlock(raw); block != "" {
		if tid := yzyyExtractTIDFromFragment(block); tid > 0 {
			return tid
		}
	}
	if strings.Contains(raw, "alert_right") || strings.Contains(raw, "succeedhandle_newthread") {
		for _, m := range yzyyJSRedirectRe.FindAllStringSubmatch(raw, -1) {
			if len(m) >= 2 && (strings.Contains(m[1], "viewthread") || strings.Contains(m[1], "thread-")) {
				if tid := yzyyExtractTID(m[1]); tid > 0 {
					return tid
				}
			}
		}
	}
	return 0
}

// yzyyRejectedErrorFromNotice 把站点提示文案包装为不可重试的拒绝错误。
// 参数/返回：notice 为站点提示文本；返回 *publishuploader.RejectedError。
// 失败场景：不适用。
// 副作用：无。
func yzyyRejectedErrorFromNotice(notice string) error {
	notice = strings.TrimSpace(notice)
	if notice == "" {
		notice = "站点未返回具体原因"
	}
	reason := "YzYY 发帖被拒绝: " + notice
	if strings.Contains(notice, "验证码") {
		reason += "（当前账号在 YzYY 发帖需要输入图形验证码，自动发种无法代填；请提升账号等级或联系站点关闭发帖验证码后重试）"
	}
	return &publishuploader.RejectedError{Reason: reason}
}

func yzyyShortText(text string, maxRunes int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes]) + "..."
}

// ---------- 分类与字段映射 ----------

func yzyyStandardizedValue(uploadData map[string]any, key string) string {
	if standardized, ok := uploadData["standardized_params"].(map[string]any); ok && standardized != nil {
		return strings.TrimSpace(toStringAny(standardized[key], ""))
	}
	return ""
}

func yzyyResolveCategory(input publisher.PublishInput, cfg yzyyConfig) (string, string, error) {
	stdType := strings.ToLower(strings.TrimSpace(yzyyStandardizedValue(input.UploadData, "type")))
	if stdType == "" {
		stdType = strings.ToLower(strings.TrimSpace(toStringAny(input.UploadData["type"], "")))
	}
	stdType = strings.TrimPrefix(stdType, "category.")
	isMovie := false
	isTV := false
	isVariety := false
	switch stdType {
	case "movie", "movies", "movie_3d", "movie3d":
		isMovie = true
	case "tv_series", "tv_series_episode", "tv_pack", "tv_episode", "tv", "series", "drama":
		isTV = true
	case "tv_shows", "tv_show", "variety", "sports", "mv":
		isVariety = true
	case "animation", "animations", "anime", "cartoon":
		if yzyyLooksLikeTV(input) {
			isTV = true
		} else {
			isMovie = true
		}
	case "documentaries", "documentary", "doc":
		if yzyyLooksLikeTV(input) {
			isTV = true
		} else {
			isMovie = true
		}
	case "music", "audio", "audiobook", "books", "ebook", "software", "game", "games", "study":
		return "", "", publisher.NewPreCheckError(fmt.Sprintf("YzYY 适配暂不支持发布该类型（%s）：当前支持电影/剧集/动画/纪录片/综艺视频", stdType))
	case "":
		if yzyyLooksLikeTV(input) {
			isTV = true
		} else {
			isMovie = true
		}
	default:
		// 未知类型按 TV/电影兜底，但记录在日志里
		if yzyyLooksLikeTV(input) {
			isTV = true
		} else {
			isMovie = true
		}
	}

	if isVariety {
		fid := firstNonEmpty(cfg.Categories["variety"], yzyyDefaultConfig.Categories["variety"])
		return fid, "variety", nil
	}
	chinese := yzyyIsChineseResource(input)
	if isTV {
		if chinese {
			return firstNonEmpty(cfg.Categories["tv_cn"], "9"), "tv", nil
		}
		return firstNonEmpty(cfg.Categories["tv_foreign"], "8"), "tv", nil
	}
	if isMovie {
		if chinese {
			return firstNonEmpty(cfg.Categories["movie_cn"], "13"), "movie", nil
		}
		return firstNonEmpty(cfg.Categories["movie_foreign"], "14"), "movie", nil
	}
	return firstNonEmpty(cfg.Categories["movie_foreign"], "14"), "movie", nil
}

func yzyyLooksLikeTV(input publisher.PublishInput) bool {
	components := parseTitleComponentsLocal(input.UploadData["title_components"])
	if strings.TrimSpace(findTitleComponentValue(components, "季集")) != "" {
		return true
	}
	probe := strings.TrimSpace(input.Title)
	if probe == "" {
		probe = strings.TrimSuffix(filepath.Base(strings.TrimSpace(input.TorrentPath)), ".torrent")
	}
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bS\d{1,2}(?:E\d{1,3})?(?:[-~]S?\d{1,2})?\b`),
		regexp.MustCompile(`(?i)\bEP?\d{1,3}\b`),
		regexp.MustCompile(`(?i)\bSeason\s*\d+\b`),
		regexp.MustCompile(`第[一二三四五六七八九十0-9]+季`),
		regexp.MustCompile(`全\d+集|\d+集全|全集`),
	}
	for _, pattern := range patterns {
		if pattern.MatchString(probe) {
			return true
		}
	}
	tags := resolveSiteCombinedTags(input.UploadData)
	for tag := range tags {
		lower := strings.ToLower(tag)
		if strings.Contains(lower, "剧集") || strings.Contains(lower, "分集") || strings.Contains(lower, "合集") || strings.Contains(lower, "tv") {
			return true
		}
	}
	return false
}

func yzyyIsChineseResource(input publisher.PublishInput) bool {
	sourceRaw := strings.ToLower(strings.TrimSpace(yzyyStandardizedValue(input.UploadData, "source")))
	sourceRaw = strings.TrimPrefix(sourceRaw, "source.")
	switch sourceRaw {
	case "china", "hongkong", "taiwan", "hongkong_taiwan", "macau", "macao":
		return true
	case "japan", "korea", "western", "uk", "france", "germany", "europe", "india", "russia", "canada":
		return false
	}
	body := yzyyNormalizeIntroText(resolveUploadSection(input.UploadData, "body"))
	texts := yzyyCollectCountryTexts(input.UploadData, body)
	keys := yzyyMatchCountryKeys(texts)
	for _, key := range keys {
		if key == "cn" || key == "hk" || key == "tw" || key == "mo" {
			return true
		}
	}
	if len(keys) > 0 {
		return false
	}
	// 最后兜底：标题全是汉字且没有拉丁单词 → 按华语资源处理，否则外语。
	probe := strings.TrimSpace(input.Title)
	if probe == "" {
		probe = filepath.Base(input.TorrentPath)
	}
	hasCJK := yzyyCJKRe.MatchString(probe)
	hasLatin := yzyyLatinWordRe.MatchString(probe)
	return hasCJK && !hasLatin
}

func yzyyResolveYear(input publisher.PublishInput) (string, string, bool) {
	uploadData := input.UploadData
	if components := parseTitleComponentsLocal(uploadData["title_components"]); len(components) > 0 {
		if year := yzyyParseYear(findTitleComponentValue(components, "年份")); year != "" {
			return year, "标题组件年份", true
		}
	}
	if ri, ok := uploadData["resource_info"].(map[string]any); ok && ri != nil {
		if year := yzyyParseYear(discfanJoinAnyText(ri["year"])); year != "" {
			return year, "resource_info.year", true
		}
	}
	if sourceParams, ok := uploadData["source_params"].(map[string]any); ok && sourceParams != nil {
		for _, key := range []string{"年份", "年代", "上映年份", "发行年份", "上映日期", "首映日期", "Year", "year"} {
			if year := yzyyParseYear(discfanJoinAnyText(sourceParams[key])); year != "" {
				return year, "source_params." + key, true
			}
		}
	}
	if year := yzyyParseYear(discfanJoinAnyText(uploadData["year"])); year != "" {
		return year, "uploadData.year", true
	}
	body := yzyyNormalizeIntroText(resolveUploadSection(uploadData, "body"))
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s*◎?\s*年\s*代\s*[:：]?\s*((?:19|20)\d{2})`),
		regexp.MustCompile(`(?m)^\s*◎?\s*(?:上映日期|首播|首映日期|上映年份|年份)\s*[:：]?\s*.*?((?:19|20)\d{2})`),
	} {
		if m := pattern.FindStringSubmatch(body); len(m) >= 2 {
			return m[1], "简介年份行", true
		}
	}
	if match := regexp.MustCompile(`\b((?:19|20)\d{2})\b`).FindStringSubmatch(input.Title); len(match) >= 2 {
		return match[1], "标题年份", true
	}
	return "", "", false
}

func yzyyParseYear(text string) string {
	m := regexp.MustCompile(`\b((?:19|20)\d{2})\b`).FindStringSubmatch(strings.TrimSpace(text))
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func yzyyResolvePoster(input publisher.PublishInput) string {
	candidates := []any{
		input.UploadData["poster_url"],
		input.UploadData["poster"],
		input.UploadData["cover"],
	}
	if ri, ok := input.UploadData["resource_info"].(map[string]any); ok && ri != nil {
		candidates = append(candidates, ri["poster_url"], ri["poster"])
	}
	intro, _ := input.UploadData["intro"].(map[string]any)
	if intro != nil {
		candidates = append(candidates, intro["poster"], intro["poster_url"])
	}
	for _, c := range candidates {
		text := strings.TrimSpace(toStringAny(c, ""))
		if text == "" {
			continue
		}
		if m := yzyyURLRe.FindString(text); m != "" {
			return m
		}
		if strings.HasPrefix(strings.ToLower(text), "http://") || strings.HasPrefix(strings.ToLower(text), "https://") {
			return text
		}
	}
	return ""
}

func yzyyExtractScreenshotURLs(input publisher.PublishInput) []string {
	raw := resolveUploadSection(input.UploadData, "screenshots")
	if raw == "" {
		if ri, ok := input.UploadData["resource_info"].(map[string]any); ok && ri != nil {
			raw = strings.TrimSpace(toStringAny(ri["screenshots"], ""))
		}
	}
	urls := yzyyURLRe.FindAllString(raw, -1)
	seen := map[string]struct{}{}
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		u = strings.TrimSpace(strings.TrimRight(u, ".,;)]}"))
		if u == "" {
			continue
		}
		if _, exists := seen[u]; exists {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func yzyyResolveReleaseGroup(input publisher.PublishInput, title string, info yzyyTorrentInfo) string {
	components := parseTitleComponentsLocal(input.UploadData["title_components"])
	group := strings.TrimSpace(findTitleComponentValue(components, "制作组"))
	if group == "" {
		group = strings.TrimSpace(toStringAny(input.UploadData["release_group"], ""))
	}
	if group == "" {
		probe := strings.TrimSpace(title)
		if probe == "" && info.Name != "" {
			probe = info.Name
		}
		probe = strings.TrimSuffix(probe, ".torrent")
		if m := regexp.MustCompile(`-([A-Za-z0-9_@]{2,})$`).FindStringSubmatch(probe); len(m) >= 2 {
			group = m[1]
		}
	}
	if group == "" {
		return ""
	}
	group = strings.ReplaceAll(group, "YZYY.ORG", "YzYY")
	if !strings.HasPrefix(group, "-") && !strings.HasPrefix(group, "@") {
		group = "-" + group
	}
	return group
}

// ---------- 基本信息解析 ----------

func yzyyParseTorrentInfo(torrentBytes []byte, torrentPath string) yzyyTorrentInfo {
	info := yzyyTorrentInfo{Name: strings.TrimSuffix(filepath.Base(torrentPath), ".torrent")}
	meta, err := acquirefetch.ParseTorrentContentMeta(torrentBytes)
	if err != nil {
		return info
	}
	info.Name = firstNonEmpty(meta.Meta.Name, info.Name)
	info.Size = meta.Meta.Size
	info.SizeText = yzyyFormatSize(meta.Meta.Size)
	info.FileNames = meta.FileNames
	return info
}

func yzyyFormatSize(size int64) string {
	if size <= 0 {
		return ""
	}
	switch {
	case size >= 1<<40:
		return fmt.Sprintf("%.2f TB", float64(size)/float64(1<<40))
	case size >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(size)/float64(1<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.2f MB", float64(size)/float64(1<<20))
	default:
		return fmt.Sprintf("%.2f KB", float64(size)/1024)
	}
}

func yzyyNormalizeIntroText(text string) string {
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "\u3000", " ")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return text
}

func yzyyResolveNames(input publisher.PublishInput, body, title string) (string, string, []string) {
	notes := []string{}
	normalized := yzyyNormalizeIntroText(body)
	cnCandidates := []string{}
	enCandidates := []string{}
	addCandidates := func(raw string) {
		clean := yzyyCleanNameValue(raw)
		if clean == "" {
			return
		}
		for _, piece := range regexp.MustCompile(`[/／]`).Split(clean, -1) {
			piece = yzyyCleanNameValue(piece)
			if piece == "" {
				continue
			}
			switch {
			case yzyyKanaRe.MatchString(piece):
				// 日文原名不当作中文/英文名
			case yzyyCJKRe.MatchString(piece):
				cnCandidates = append(cnCandidates, piece)
			case regexp.MustCompile(`[A-Za-z]`).MatchString(piece):
				enCandidates = append(enCandidates, piece)
			}
		}
	}
	linePatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s*◎?\s*中文\s*(?:片)?\s*名\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*(?:译|譯)\s*名\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*又\s*名\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*片\s*名\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*原\s*名\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*英文\s*(?:片)?\s*名\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*外\s*文\s*名\s*[:：]?\s*(.+)$`),
	}
	for _, pattern := range linePatterns {
		for _, m := range pattern.FindAllStringSubmatch(normalized, -1) {
			if len(m) >= 2 {
				addCandidates(m[1])
			}
		}
	}
	components := parseTitleComponentsLocal(input.UploadData["title_components"])
	mainTitle := strings.TrimSpace(findTitleComponentValue(components, "主标题"))
	resourceTitle := ""
	if ri, ok := input.UploadData["resource_info"].(map[string]any); ok && ri != nil {
		resourceTitle = strings.TrimSpace(toStringAny(ri["title"], ""))
	}
	titleLatin := ""
	if m := regexp.MustCompile(`[A-Za-z][A-Za-z0-9 .:'&!?,()\-]{2,}`).FindString(title); m != "" {
		titleLatin = strings.TrimSpace(m)
	}
	cn := ""
	if len(cnCandidates) > 0 {
		cn = cnCandidates[0]
	} else {
		for _, candidate := range []string{resourceTitle, mainTitle, title} {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" && yzyyCJKRe.MatchString(candidate) {
				cn = candidate
				break
			}
		}
		if cn == "" {
			cn = firstNonEmpty(resourceTitle, mainTitle, title)
			if cn != "" {
				notes = append(notes, fmt.Sprintf("YzYY 中文名无中文来源，已用标题兜底: %s", cn))
			}
		}
	}
	en := ""
	if len(enCandidates) > 0 {
		en = enCandidates[0]
	} else {
		for _, candidate := range []string{mainTitle, titleLatin, title, resourceTitle, mainTitle} {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			if yzyyLatinWordRe.MatchString(candidate) && !yzyyCJKRe.MatchString(candidate) {
				en = candidate
				break
			}
		}
		if en == "" {
			if titleLatin != "" {
				en = titleLatin
			} else {
				en = firstNonEmpty(mainTitle, title, cn)
				if en != "" {
					notes = append(notes, fmt.Sprintf("YzYY 英文名无拉丁来源，已用标题兜底: %s", en))
				}
			}
		}
	}
	en = strings.TrimSpace(strings.TrimSuffix(en, "-"))
	if en == "" {
		en = cn
	}
	if cn == "" {
		cn = en
	}
	return cn, en, notes
}

func yzyyCleanNameValue(value string) string {
	value = strings.TrimSpace(stdhtml.UnescapeString(value))
	value = regexp.MustCompile(`\([^)]*\)|（[^）]*）`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`\[[^\]]*\]`).ReplaceAllString(value, "")
	value = strings.ReplaceAll(value, "\u3000", " ")
	value = strings.Join(strings.Fields(value), " ")
	value = strings.Trim(value, " -/／:：")
	return value
}

func yzyyExtractGenres(body string) []string {
	normalized := yzyyNormalizeIntroText(body)
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s*◎?\s*类\s*(?:别|型)\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*分\s*类\s*[:：]?\s*(.+)$`),
	}
	raw := ""
	for _, pattern := range patterns {
		if m := pattern.FindStringSubmatch(normalized); len(m) >= 2 {
			raw = strings.TrimSpace(m[1])
			break
		}
	}
	if raw == "" {
		return nil
	}
	parts := regexp.MustCompile(`[/／,，]`).Split(raw, -1)
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, exists := seen[part]; exists {
			continue
		}
		seen[part] = struct{}{}
		out = append(out, part)
	}
	return out
}

// ---------- 地区 / 语言 / 媒体参数 ----------

func yzyyCollectCountryTexts(uploadData map[string]any, body string) []string {
	texts := make([]string, 0, 6)
	normalized := yzyyNormalizeIntroText(body)
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s*◎?\s*(?:产|產)\s*地\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*(?:制|製)\s*片\s*国\s*家(?:\s*/\s*地\s*区)?\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*(?:国\s*家|國\s*家|地\s*区|地\s*區)\s*[:：]?\s*(.+)$`),
		regexp.MustCompile(`(?m)^\s*◎?\s*制片地区\s*[:：]?\s*(.+)$`),
	}
	for _, pattern := range patterns {
		for _, m := range pattern.FindAllStringSubmatch(normalized, -1) {
			if len(m) >= 2 {
				texts = append(texts, strings.TrimSpace(m[1]))
			}
		}
	}
	if ri, ok := uploadData["resource_info"].(map[string]any); ok && ri != nil {
		if v := discfanJoinAnyText(ri["country"]); v != "" {
			texts = append(texts, v)
		}
	}
	if sp, ok := uploadData["source_params"].(map[string]any); ok && sp != nil {
		for _, key := range []string{"产地", "產地", "地区", "地區", "国家", "國家", "制片国家", "製片國家", "制片国家/地区", "Country", "country"} {
			if v := discfanJoinAnyText(sp[key]); v != "" {
				texts = append(texts, v)
			}
		}
	}
	return texts
}

type yzyyCountryAlias struct {
	alias  string
	key    string
	ascii  bool
	length int
}

type yzyyCountryDef struct {
	key       string
	cnValue   string
	fullValue string
	aliases   []string
}

var (
	yzyyCountryDefs = []yzyyCountryDef{
		{key: "cn", cnValue: "1", fullValue: "1", aliases: []string{"中国大陆", "中国", "大陆", "内地", "mainland china", "china", "mainland", "cn", "chn", "prc"}},
		{key: "hk", cnValue: "2", fullValue: "2", aliases: []string{"中国香港", "香港", "hong kong", "hongkong", "hk", "hkg"}},
		{key: "tw", cnValue: "3", fullValue: "3", aliases: []string{"中国台湾", "台湾", "台灣", "臺灣", "taiwan", "tw", "twn"}},
		{key: "mo", cnValue: "1", fullValue: "1", aliases: []string{"中国澳门", "澳门", "澳門", "macau", "macao"}},
		{key: "sg", cnValue: "4", fullValue: "40", aliases: []string{"新加坡", "singapore", "sgp"}},
		{key: "my", cnValue: "5", fullValue: "51", aliases: []string{"马来西亚", "馬來西亞", "malaysia"}},
		{key: "ph", cnValue: "10", fullValue: "19", aliases: []string{"菲律宾", "菲律賓", "philippines", "the philippines"}},
		{key: "jp", cnValue: "7", fullValue: "31", aliases: []string{"日本", "japan", "jpn"}},
		{key: "us", cnValue: "9", fullValue: "26", aliases: []string{"美国", "美國", "united states", "usa", "america", "us", "欧美"}},
		{key: "kr", cnValue: "8", fullValue: "22", aliases: []string{"韩国", "韓國", "south korea", "korea", "kor"}},
		{key: "uk", cnValue: "8", fullValue: "48", aliases: []string{"英国", "英國", "united kingdom", "england", "uk", "gbr"}},
		{key: "fr", cnValue: "8", fullValue: "18", aliases: []string{"法国", "法國", "france", "fra"}},
		{key: "de", cnValue: "8", fullValue: "16", aliases: []string{"德国", "德國", "germany", "deu", "ger"}},
		{key: "ru", cnValue: "8", fullValue: "17", aliases: []string{"俄罗斯", "俄羅斯", "苏联", "soviet", "russia", "rus"}},
		{key: "it", cnValue: "8", fullValue: "45", aliases: []string{"意大利", "italy", "ita"}},
		{key: "es", cnValue: "8", fullValue: "37", aliases: []string{"西班牙", "spain", "spa"}},
		{key: "ca", cnValue: "8", fullValue: "24", aliases: []string{"加拿大", "canada"}},
		{key: "au", cnValue: "8", fullValue: "10", aliases: []string{"澳大利亚", "澳洲", "australia"}},
		{key: "in", cnValue: "8", fullValue: "46", aliases: []string{"印度", "india"}},
		{key: "id", cnValue: "8", fullValue: "47", aliases: []string{"印度尼西亚", "印尼", "indonesia"}},
		{key: "th", cnValue: "8", fullValue: "35", aliases: []string{"泰国", "泰國", "thailand"}},
		{key: "vn", cnValue: "8", fullValue: "49", aliases: []string{"越南", "vietnam"}},
		{key: "nz", cnValue: "8", fullValue: "41", aliases: []string{"新西兰", "new zealand"}},
		{key: "br", cnValue: "8", fullValue: "12", aliases: []string{"巴西", "brazil"}},
		{key: "mx", cnValue: "8", fullValue: "27", aliases: []string{"墨西哥", "mexico"}},
		{key: "ar", cnValue: "8", fullValue: "5", aliases: []string{"阿根廷", "argentina"}},
		{key: "ae", cnValue: "8", fullValue: "6", aliases: []string{"阿拉伯联合酋长国", "阿联酋", "united arab emirates", "uae"}},
		{key: "eg", cnValue: "8", fullValue: "7", aliases: []string{"埃及", "egypt"}},
		{key: "ie", cnValue: "8", fullValue: "8", aliases: []string{"爱尔兰", "ireland"}},
		{key: "at", cnValue: "8", fullValue: "9", aliases: []string{"奥地利", "austria"}},
		{key: "pk", cnValue: "8", fullValue: "11", aliases: []string{"巴基斯坦", "pakistan"}},
		{key: "be", cnValue: "8", fullValue: "13", aliases: []string{"比利时", "belgium"}},
		{key: "pl", cnValue: "8", fullValue: "14", aliases: []string{"波兰", "poland"}},
		{key: "dk", cnValue: "8", fullValue: "15", aliases: []string{"丹麦", "denmark"}},
		{key: "fi", cnValue: "8", fullValue: "20", aliases: []string{"芬兰", "finland"}},
		{key: "co", cnValue: "8", fullValue: "21", aliases: []string{"哥伦比亚", "colombia"}},
		{key: "nl", cnValue: "8", fullValue: "23", aliases: []string{"荷兰", "netherlands", "dutch"}},
		{key: "cz", cnValue: "8", fullValue: "25", aliases: []string{"捷克", "czech"}},
		{key: "za", cnValue: "8", fullValue: "28", aliases: []string{"南非", "south africa"}},
		{key: "no", cnValue: "8", fullValue: "29", aliases: []string{"挪威", "norway"}},
		{key: "pt", cnValue: "8", fullValue: "30", aliases: []string{"葡萄牙", "portugal"}},
		{key: "se", cnValue: "8", fullValue: "32", aliases: []string{"瑞典", "sweden"}},
		{key: "ch", cnValue: "8", fullValue: "33", aliases: []string{"瑞士", "switzerland"}},
		{key: "su", cnValue: "8", fullValue: "34", aliases: []string{"苏联", "soviet union"}},
		{key: "tr", cnValue: "8", fullValue: "36", aliases: []string{"土耳其", "turkey"}},
		{key: "gr", cnValue: "8", fullValue: "39", aliases: []string{"希腊", "greece"}},
		{key: "hu", cnValue: "8", fullValue: "42", aliases: []string{"匈牙利", "hungary"}},
		{key: "ir", cnValue: "8", fullValue: "43", aliases: []string{"伊朗", "iran"}},
		{key: "il", cnValue: "8", fullValue: "44", aliases: []string{"以色列", "israel"}},
		{key: "cl", cnValue: "8", fullValue: "50", aliases: []string{"智利", "chile"}},
		{key: "wg", cnValue: "8", fullValue: "38", aliases: []string{"西德", "west germany"}},
		{key: "other", cnValue: "8", fullValue: "51", aliases: []string{"其他国家", "other countries"}},
	}
	yzyyCountryAliasList []yzyyCountryAlias
)

func init() {
	for _, def := range yzyyCountryDefs {
		for _, alias := range def.aliases {
			normalized := strings.ToLower(strings.TrimSpace(alias))
			if normalized == "" {
				continue
			}
			yzyyCountryAliasList = append(yzyyCountryAliasList, yzyyCountryAlias{
				alias: normalized, key: def.key, ascii: yzyyIsASCII(normalized), length: len([]rune(normalized)),
			})
		}
	}
	sort.SliceStable(yzyyCountryAliasList, func(i, j int) bool {
		if yzyyCountryAliasList[i].length == yzyyCountryAliasList[j].length {
			return yzyyCountryAliasList[i].ascii && !yzyyCountryAliasList[j].ascii
		}
		return yzyyCountryAliasList[i].length > yzyyCountryAliasList[j].length
	})
}

func yzyyIsASCII(s string) bool {
	for _, r := range s {
		if r > unicodeMaxASCII {
			return false
		}
	}
	return true
}

const unicodeMaxASCII = 127

func yzyyMaskSubstring(text, sub string) string {
	idx := strings.Index(text, sub)
	if idx < 0 {
		return text
	}
	return text[:idx] + strings.Repeat(" ", len(sub)) + text[idx+len(sub):]
}

func yzyyMatchCountryKeys(texts []string) []string {
	keys := make([]string, 0, 4)
	seen := map[string]struct{}{}
	for _, raw := range texts {
		working := strings.ToLower(strings.TrimSpace(raw))
		if working == "" {
			continue
		}
		// 全角转半角空格，便于英文/中文混排
		working = strings.ReplaceAll(working, "\u3000", " ")
		for _, alias := range yzyyCountryAliasList {
			needle := alias.alias
			if needle == "" {
				continue
			}
			if alias.ascii && len(needle) <= 3 {
				// 短英文代码要求独立词边界，避免 "us" 命中 "australia" 之类的意外
				if !regexp.MustCompile(`(?:^|[^a-z0-9])` + regexp.QuoteMeta(needle) + `(?:$|[^a-z0-9])`).MatchString(working) {
					continue
				}
			}
			if strings.Contains(working, needle) {
				if _, exists := seen[alias.key]; !exists {
					seen[alias.key] = struct{}{}
					keys = append(keys, alias.key)
				}
				working = yzyyMaskSubstring(working, needle)
			}
		}
	}
	return keys
}

func yzyySourceKeyToCountryKeys(source string) []string {
	raw := strings.ToLower(strings.TrimSpace(source))
	raw = strings.TrimPrefix(raw, "source.")
	switch raw {
	case "china":
		return []string{"cn"}
	case "hongkong":
		return []string{"hk"}
	case "taiwan":
		return []string{"tw"}
	case "hongkong_taiwan":
		return []string{"hk", "tw"}
	case "macau", "macao":
		return []string{"mo"}
	case "japan":
		return []string{"jp"}
	case "korea":
		return []string{"kr"}
	case "western":
		return []string{"us"}
	case "uk":
		return []string{"uk"}
	case "france":
		return []string{"fr"}
	case "germany":
		return []string{"de"}
	case "india":
		return []string{"in"}
	case "russia":
		return []string{"ru"}
	case "canada":
		return []string{"ca"}
	case "europe":
		return []string{"other"}
	default:
		return nil
	}
}

func yzyyResolveCountries(input publisher.PublishInput, body, fid string, cfg yzyyConfig, title string) ([]string, []string) {
	notes := []string{}
	texts := yzyyCollectCountryTexts(input.UploadData, body)
	keys := yzyyMatchCountryKeys(texts)
	if len(keys) == 0 {
		if sourceKeys := yzyySourceKeyToCountryKeys(yzyyStandardizedValue(input.UploadData, "source")); len(sourceKeys) > 0 {
			keys = sourceKeys
			notes = append(notes, fmt.Sprintf("地区文本未命中，使用标准化来源映射: %s", strings.Join(keys, ",")))
		}
	}
	cnTemplate := yzyyIsChineseBoardFid(input, fid, cfg)
	// 合并澳门/其他兜底
	if len(keys) == 0 {
		if cnTemplate {
			keys = []string{"cn"}
			notes = append(notes, "地区无法识别，华语版块默认按中国大陆（1）提交，请人工复核")
		} else {
			keys = []string{"other"}
			notes = append(notes, "地区无法识别，外语版块默认按其他国家（51）提交，请人工复核")
		}
	}
	values := make([]string, 0, len(keys))
	seen := map[string]struct{}{}
	for _, key := range keys {
		value := ""
		for _, def := range yzyyCountryDefs {
			if def.key != key {
				continue
			}
			if cnTemplate {
				value = def.cnValue
			} else {
				value = def.fullValue
			}
			break
		}
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	if len(values) == 0 {
		if cnTemplate {
			values = []string{"1"}
		} else {
			values = []string{"51"}
		}
	}
	return values, notes
}

func yzyyIsChineseBoardFid(input publisher.PublishInput, fid string, cfg yzyyConfig) bool {
	fid = strings.TrimSpace(fid)
	if fid == firstNonEmpty(cfg.Categories["movie_cn"], "13") || fid == firstNonEmpty(cfg.Categories["tv_cn"], "9") {
		return true
	}
	if fid == firstNonEmpty(cfg.Categories["variety"], "42") {
		return false
	}
	// 兜底按内容判断
	return yzyyIsChineseResource(input)
}

// ---------- MediaInfo 解析 ----------

type yzyyParsedMedia struct {
	raw            string
	completeName   string
	width          int
	height         int
	bitDepth       int
	videoFormatRaw string
	writingLibrary string
	fileSize       string
	audioTracks    int
	audioLanguages []string
	subLanguages   []string
	hasTextTracks  bool
	commentarySubs bool
	channels       string
	hasAtmos       bool
	hasAC3         bool
	hasTrueHD      bool
	hdrDolbyVision bool
	hdr10          bool
	hdr10plus      bool
	hlg            bool
	mode3D         string
}

var (
	yzyyReCompleteName = regexp.MustCompile(`(?mi)^\s*(?:Complete name|完整名称)\s*:\s*(.+)$`)
	yzyyReWidth        = regexp.MustCompile(`(?mi)^\s*(?:Width|宽度)\s*:\s*([0-9][0-9\s]*)\s*(?:pixels|像素)`)
	yzyyReHeight       = regexp.MustCompile(`(?mi)^\s*(?:Height|高度)\s*:\s*([0-9][0-9\s]*)\s*(?:pixels|像素)`)
	yzyyReBitDepth     = regexp.MustCompile(`(?mi)^\s*(?:Bit depth|位深度)\s*:\s*(\d+)\s*bits?`)
	yzyyReFileSize     = regexp.MustCompile(`(?mi)^\s*(?:File size|文件大小)\s*:\s*([0-9.]+\s*[KMGTPE]?i?B)`)
	yzyyReVideoFormat  = regexp.MustCompile(`(?is)(?:^|\n)\s*Video(?:\s*#?\d+)?\s*\n[\s\S]{0,500}?\bFormat\s*:\s*([^\r\n]+)`)
	yzyyReWritingLib   = regexp.MustCompile(`(?is)(?:^|\n)\s*Video(?:\s*#?\d+)?\s*\n[\s\S]{0,800}?\bWriting library\s*:\s*([^\r\n]+)`)
	yzyyReTitleLine    = regexp.MustCompile(`(?mi)^\s*(?:Title|标题)\s*:\s*(.+)$`)
	yzyyReChannelCount = regexp.MustCompile(`(?mi)^\s*Channel\(s\)\s*:\s*([^\r\n]+)`)
	yzyyReMultiView    = regexp.MustCompile(`(?mi)^\s*MultiView_Layout\s*:\s*([^\r\n]+)`)
)

func yzyyParseMediaInfo(raw string) yzyyParsedMedia {
	m := yzyyParsedMedia{raw: raw}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if match := yzyyReCompleteName.FindStringSubmatch(normalized); len(match) >= 2 {
		m.completeName = strings.TrimSpace(match[1])
	}
	if match := yzyyReWidth.FindStringSubmatch(normalized); len(match) >= 2 {
		m.width, _ = strconv.Atoi(strings.ReplaceAll(match[1], " ", ""))
	}
	if match := yzyyReHeight.FindStringSubmatch(normalized); len(match) >= 2 {
		m.height, _ = strconv.Atoi(strings.ReplaceAll(match[1], " ", ""))
	}
	if match := yzyyReBitDepth.FindStringSubmatch(normalized); len(match) >= 2 {
		m.bitDepth, _ = strconv.Atoi(strings.TrimSpace(match[1]))
	}
	if match := yzyyReFileSize.FindStringSubmatch(normalized); len(match) >= 2 {
		m.fileSize = strings.TrimSpace(match[1])
	}
	if match := yzyyReVideoFormat.FindStringSubmatch(normalized); len(match) >= 2 {
		m.videoFormatRaw = strings.TrimSpace(match[1])
	}
	if match := yzyyReWritingLib.FindStringSubmatch(normalized); len(match) >= 2 {
		m.writingLibrary = strings.TrimSpace(match[1])
	}
	lower := strings.ToLower(normalized)
	m.hasAtmos = strings.Contains(lower, "atmos")
	m.hasTrueHD = strings.Contains(lower, "truehd") || strings.Contains(lower, "mlp fba")
	m.hasAC3 = strings.Contains(lower, "ac-3") || strings.Contains(lower, "e-ac-3") || strings.Contains(lower, "dolby digital")
	m.hdrDolbyVision = strings.Contains(lower, "dolby vision") || strings.Contains(lower, "dovi")
	m.hdr10plus = strings.Contains(lower, "hdr10+")
	m.hdr10 = strings.Contains(lower, "hdr10") && !m.hdr10plus
	m.hlg = regexp.MustCompile(`(?i)\bhlg\b`).MatchString(normalized)
	if layout := yzyyReMultiView.FindStringSubmatch(normalized); len(layout) >= 2 {
		l := strings.ToLower(layout[1])
		if strings.Contains(l, "side") && strings.Contains(l, "side") {
			m.mode3D = "Half-SBS"
		} else if strings.Contains(l, "top") || strings.Contains(l, "bottom") {
			m.mode3D = "Half-OU"
		}
	}
	// 按空行切成块解析音轨/字幕
	blocks := regexp.MustCompile(`\n\s*\n+`).Split(normalized, -1)
	langSet := map[string]struct{}{}
	subSet := map[string]struct{}{}
	channelRank := 0
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		firstLine := strings.ToLower(strings.TrimSpace(strings.SplitN(block, "\n", 2)[0]))
		if regexp.MustCompile(`^(?:audio|音频)(?:\s*#?\d+)?$`).MatchString(strings.TrimSpace(firstLine)) {
			title := ""
			if match := yzyyReTitleLine.FindStringSubmatch(block); len(match) >= 2 {
				title = strings.TrimSpace(match[1])
			}
			if yzyyIsCommentary(strings.ToLower(title + " " + block)) {
				continue
			}
			m.audioTracks++
			if lang := yzyyDetectAudioLanguage(strings.ToLower(title + " " + block)); lang != "" {
				langSet[lang] = struct{}{}
			}
			if match := yzyyReChannelCount.FindStringSubmatch(block); len(match) >= 2 {
				if label, rank := yzyyNormalizeChannelLabel(strings.TrimSpace(match[1])); rank > channelRank {
					channelRank = rank
					m.channels = label
				}
			}
			continue
		}
		if regexp.MustCompile(`^(?:text|文本|字幕)(?:\s*#?\d+)?$`).MatchString(strings.TrimSpace(firstLine)) {
			m.hasTextTracks = true
			lowerBlock := strings.ToLower(block)
			if strings.Contains(lowerBlock, "commentary") || strings.Contains(lowerBlock, "评论字幕") {
				m.commentarySubs = true
			}
			for _, subLang := range yzyyDetectSubtitleLanguages(lowerBlock) {
				subSet[subLang] = struct{}{}
			}
		}
	}
	m.audioLanguages = sortedKeys(langSet)
	m.subLanguages = sortedKeys(subSet)
	return m
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func yzyyIsCommentary(textLower string) bool {
	for _, kw := range []string{"commentary", "评论音轨", "导评音轨", "导评", "导演评论", "解说音轨", "评论声轨", "评述音轨", "audio commentary"} {
		if strings.Contains(textLower, kw) {
			return true
		}
	}
	return false
}

func yzyyNormalizeChannelLabel(raw string) (string, int) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if regexp.MustCompile(`\d\.\d`).MatchString(lower) {
		if m := regexp.MustCompile(`(\d\.\d)`).FindStringSubmatch(lower); len(m) >= 2 {
			return yzyyChannelRankLabel(m[1])
		}
	}
	if m := regexp.MustCompile(`(\d+)\s*channels?`).FindStringSubmatch(lower); len(m) >= 2 {
		n, _ := strconv.Atoi(m[1])
		return yzyyChannelCountToLabel(n)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(lower)); err == nil {
		return yzyyChannelCountToLabel(n)
	}
	return "", 0
}

func yzyyChannelCountToLabel(n int) (string, int) {
	switch {
	case n >= 8:
		return "7.1", 5
	case n >= 6:
		return "5.1", 4
	case n == 3:
		return "2.1", 3
	case n == 2:
		return "2.0", 2
	case n == 1:
		return "1.0", 1
	default:
		return "", 0
	}
}

func yzyyChannelRankLabel(label string) (string, int) {
	switch label {
	case "7.1":
		return "7.1", 5
	case "5.1":
		return "5.1", 4
	case "2.1":
		return "2.1", 3
	case "2.0":
		return "2.0", 2
	case "1.0":
		return "1.0", 1
	default:
		return label, 1
	}
}

func yzyyDetectAudioLanguage(textLower string) string {
	checks := []struct {
		pattern *regexp.Regexp
		lang    string
	}{
		{regexp.MustCompile(`cantonese|\byue\b|粤语|粤`), "粤语"},
		{regexp.MustCompile(`minnan|\bnan\b|闽南语`), "闽南语"},
		{regexp.MustCompile(`taiwan|\btw\b|台湾国语|台区国语|台湾`), "台湾国语"},
		{regexp.MustCompile(`mandarin|cmn|普通话|国语`), "普通话"},
		{regexp.MustCompile(`chinese|zho|chi|中文`), "普通话"},
		{regexp.MustCompile(`english|\beng\b|\ben\b|英语|英文`), "英语"},
		{regexp.MustCompile(`japanese|jpn|\bja\b|日语|日文`), "日语"},
		{regexp.MustCompile(`korean|kor|\bko\b|韩语|韩文`), "韩语"},
		{regexp.MustCompile(`french|fre|fra|\bfr\b|法语|法文`), "法语"},
		{regexp.MustCompile(`russian|rus|\bru\b|俄语|俄罗斯`), "俄罗斯语"},
		{regexp.MustCompile(`german|deu|ger|\bde\b|德语|德文`), "德语"},
		{regexp.MustCompile(`spanish|spa|\bes\b|西班牙语`), "西班牙语"},
		{regexp.MustCompile(`italian|ita|\bit\b|意大利语`), "意大利语"},
		{regexp.MustCompile(`portuguese|por|\bpt\b|葡萄牙语`), "葡萄牙语"},
		{regexp.MustCompile(`dutch|nld|dut|\bnl\b|荷兰语`), "荷兰语"},
		{regexp.MustCompile(`swedish|swe|瑞典语`), "瑞典语"},
		{regexp.MustCompile(`norwegian|nor|挪威语`), "挪威语"},
		{regexp.MustCompile(`greek|ell|gre|希腊语`), "希腊语"},
		{regexp.MustCompile(`thai|tha|\bth\b|泰语`), "泰语"},
		{regexp.MustCompile(`vietnamese|vie|\bvi\b|越南语`), "越南语"},
		{regexp.MustCompile(`indonesian|\bind\b|印度尼西亚语|印尼语`), "印度尼西亚语"},
		{regexp.MustCompile(`mongolian|mon|蒙古语`), "蒙古语"},
		{regexp.MustCompile(`persian|per|波斯语`), "波斯语"},
		{regexp.MustCompile(`nospeech|nodialogue|no\s*dialogue|无对白|无声`), "无对白"},
	}
	for _, check := range checks {
		if check.pattern.MatchString(textLower) {
			return check.lang
		}
	}
	if regexp.MustCompile(`language\s*:\s*[a-z]{2,}`).MatchString(textLower) && !strings.Contains(textLower, "und") && !strings.Contains(textLower, "unknown") {
		return "其他语言"
	}
	return ""
}

func yzyyDetectSubtitleLanguages(blockLower string) []string {
	out := []string{}
	if strings.Contains(blockLower, "commentary") || strings.Contains(blockLower, "评论") {
		return []string{"评论字幕"}
	}
	hasSim := regexp.MustCompile(`simplified|\bchs\b|简|zh-hans|zh-cn|gb`).MatchString(blockLower)
	hasTra := regexp.MustCompile(`traditional|\bcht\b|繁|zh-hant|zh-tw|big5`).MatchString(blockLower)
	hasEng := regexp.MustCompile(`english|\beng\b|\ben\b|英文|英语`).MatchString(blockLower)
	hasChinese := regexp.MustCompile(`chinese|\bzho\b|\bchi\b|中文|中字|\bzh\b`).MatchString(blockLower)
	if hasSim || hasTra || hasEng {
		switch {
		case hasSim && hasEng:
			out = append(out, "简英")
		case hasTra && hasEng:
			out = append(out, "繁英")
		case hasSim:
			out = append(out, "简体中文")
		case hasTra:
			out = append(out, "繁体中文")
		default:
			if hasEng && !hasSim && !hasTra {
				out = append(out, "英文")
			}
		}
	} else if hasChinese {
		out = append(out, "简体中文")
	}
	if regexp.MustCompile(`japanese|jpn|\bja\b|日文|日语`).MatchString(blockLower) {
		out = append(out, "日文")
	}
	if regexp.MustCompile(`korean|kor|\bko\b|韩文|韩语`).MatchString(blockLower) {
		out = append(out, "韩文")
	}
	if regexp.MustCompile(`thai|tha|泰语`).MatchString(blockLower) {
		out = append(out, "泰语")
	}
	if regexp.MustCompile(`vietnamese|vie|越南语`).MatchString(blockLower) {
		out = append(out, "越南语")
	}
	if regexp.MustCompile(`indonesian|印度尼西亚语|印尼语`).MatchString(blockLower) {
		out = append(out, "印度尼西亚语")
	}
	if regexp.MustCompile(`malay|\bms\b|马来语`).MatchString(blockLower) {
		out = append(out, "马来语")
	}
	if len(out) == 0 && regexp.MustCompile(`french|german|spanish|italian|portuguese|russian|dutch|swedish|norwegian|greek|persian|arabic|turkish|polish|czech|hungarian|finnish|romanian|ukrainian|hebrew|hindi|(\bfre\b|\bger\b|\bdeu\b|\bspa\b|\bita\b|\bpor\b|\brus\b)`).MatchString(blockLower) {
		out = append(out, "多国字幕")
	}
	return out
}

func yzyyResolutionOption(ctx yzyyPublishContext) string {
	raw := strings.ToLower(strings.TrimSpace(yzyyStandardizedValue(ctx.input.UploadData, "resolution")))
	switch raw {
	case "resolution.r4320p", "r4320p":
		return "8"
	case "resolution.r2160p", "r2160p":
		return "1"
	case "resolution.r1080p", "r1080p":
		return "2"
	case "resolution.r1080i", "r1080i":
		return "6"
	case "resolution.r720p", "r720p":
		return "3"
	case "resolution.r720i", "r720i":
		return "7"
	case "resolution.r540p", "r540p":
		return "4"
	case "resolution.r540i", "r540i":
		return "9"
	case "resolution.r480p", "r480p":
		return "5"
	case "resolution.r480i", "r480i":
		return "10"
	}
	w, h := ctx.media.width, ctx.media.height
	isInterlaced := regexp.MustCompile(`(?i)(?:Scan type|扫描类型)\s*:\s*(?:Interlaced|隔行扫描)`).MatchString(ctx.media.raw) ||
		regexp.MustCompile(`(?i)(?:^|[^\d])(1080|720)i(?:[^0-9]|$)`).MatchString(ctx.title+" "+ctx.media.completeName)
	if h > 0 || w > 0 {
		switch {
		case h >= 4000 || w >= 7000:
			return "8"
		case h >= 2000 || w >= 3800:
			return "1"
		case h >= 1000 || w >= 1800:
			if isInterlaced {
				return "6"
			}
			return "2"
		case h >= 700 || w >= 1200:
			if isInterlaced {
				return "7"
			}
			return "3"
		case h >= 540 || w >= 960:
			if isInterlaced {
				return "9"
			}
			return "4"
		case h > 0:
			if isInterlaced {
				return "10"
			}
			return "5"
		}
	}
	// 从标题兜底
	probe := strings.ToLower(ctx.title + " " + ctx.media.completeName)
	switch {
	case strings.Contains(probe, "2160p") || strings.Contains(probe, "4k") || strings.Contains(probe, "uhd"):
		return "1"
	case strings.Contains(probe, "1080p"):
		return "2"
	case strings.Contains(probe, "1080i"):
		return "6"
	case strings.Contains(probe, "720p"):
		return "3"
	case strings.Contains(probe, "720i"):
		return "7"
	case strings.Contains(probe, "540p"):
		return "4"
	case strings.Contains(probe, "480p"):
		return "5"
	}
	return "2"
}

func yzyyVideoCodecOption(ctx yzyyPublishContext) string {
	writingLower := strings.ToLower(ctx.media.writingLibrary)
	if strings.Contains(writingLower, "x265") {
		return "7"
	}
	if strings.Contains(writingLower, "x264") {
		return "6"
	}
	std := strings.ToLower(strings.TrimSpace(yzyyStandardizedValue(ctx.input.UploadData, "video_codec")))
	std = strings.TrimPrefix(std, "video.")
	switch std {
	case "x265":
		return "7"
	case "x264":
		return "6"
	}
	if strings.Contains(strings.ToLower(ctx.title), "x265") {
		return "7"
	}
	if strings.Contains(strings.ToLower(ctx.title), "x264") {
		return "6"
	}
	format := strings.ToUpper(strings.TrimSpace(ctx.media.videoFormatRaw))
	switch {
	case strings.Contains(format, "AVC") || strings.Contains(format, "H.264") || strings.Contains(format, "H264"):
		return "1"
	case strings.Contains(format, "HEVC") || strings.Contains(format, "H.265") || strings.Contains(format, "H265"):
		return "2"
	case strings.Contains(format, "AV1"):
		return "9"
	case strings.Contains(format, "VC-1"):
		return "3"
	case strings.Contains(format, "VP6"):
		return "10"
	case strings.Contains(format, "VP9"):
		return "8"
	case strings.Contains(format, "MPEG"):
		return "4"
	}
	switch std {
	case "h265", "hevc":
		return "2"
	case "h264", "avc":
		return "1"
	case "av1":
		return "9"
	case "vc1":
		return "3"
	case "vp6":
		return "10"
	case "vp9":
		return "8"
	case "mpeg1", "mpeg2", "mpeg4":
		return "4"
	}
	return "5"
}

func yzyyAudioFormatOption(ctx yzyyPublishContext) string {
	lower := strings.ToLower(ctx.media.raw)
	switch {
	case strings.Contains(lower, "truehd") || strings.Contains(lower, "mlp fba"):
		return "2"
	case regexp.MustCompile(`dts-hd\s*ma|dts-hd\s*master`).MatchString(lower):
		return "1"
	case strings.Contains(lower, "dts"):
		return "4"
	case strings.Contains(lower, "e-ac-3") || strings.Contains(lower, "dolby digital plus") || strings.Contains(lower, "dd+") || strings.Contains(lower, "ac-3") || strings.Contains(lower, "dolby digital"):
		return "5"
	case strings.Contains(lower, "aac"):
		return "6"
	case strings.Contains(lower, "flac"):
		return "8"
	case strings.Contains(lower, "lpcm") || strings.Contains(lower, "linear pcm"):
		return "3"
	case strings.Contains(lower, "mp3") || strings.Contains(lower, "mpeg-1 audio"):
		return "9"
	case strings.Contains(lower, "opus"):
		return "12"
	case strings.Contains(lower, "vorbis") || strings.Contains(lower, "ogg"):
		return "13"
	case strings.Contains(lower, "wav") || strings.Contains(lower, "wave"):
		return "7"
	case strings.Contains(lower, "pcm"):
		return "14"
	case strings.Contains(lower, "mpeg"):
		return "11"
	}
	std := strings.ToLower(strings.TrimSpace(yzyyStandardizedValue(ctx.input.UploadData, "audio_codec")))
	std = strings.TrimPrefix(std, "audio.")
	switch std {
	case "truehd", "truehd_atmos":
		return "2"
	case "dts_hd_ma", "dts_hd_hr":
		return "1"
	case "dts", "dtsx":
		return "4"
	case "ac3", "ddp", "ddp_atmos", "eac3":
		return "5"
	case "aac":
		return "6"
	case "flac":
		return "8"
	case "lpcm":
		return "3"
	case "pcm":
		return "14"
	case "mp3":
		return "9"
	case "opus":
		return "12"
	case "ogg", "vorbis":
		return "13"
	case "wav":
		return "7"
	case "mpeg":
		return "11"
	}
	return "10"
}

func yzyyMediumOptions(ctx yzyyPublishContext, isUHD bool) (string, string) {
	std := strings.ToLower(strings.TrimSpace(yzyyStandardizedValue(ctx.input.UploadData, "medium")))
	std = strings.TrimPrefix(std, "medium.")
	switch std {
	case "webdl", "webrip", "web":
		return "4", "3"
	case "remux":
		return "5", "1"
	case "uhd_bluray", "uhd_diy", "bluray", "bluray_diy", "diy", "hddvd":
		if isUHD {
			return "9", "3"
		}
		return "1", "3"
	case "encode", "bdrip", "other":
		if isUHD {
			return "10", "2"
		}
		return "5", "2"
	case "hdtv", "tv", "tvrip":
		return "7", "2"
	case "uhdtv":
		return "11", "2"
	case "dvd":
		return "2", "3"
	case "dvdr":
		return "6", "2"
	case "vcd":
		return "3", "3"
	}
	probe := strings.ToLower(strings.Join([]string{ctx.title, ctx.torrentInfo.Name, ctx.media.completeName}, " "))
	switch {
	case regexp.MustCompile(`webrip|web-dl|webdl|\bweb\b`).MatchString(probe):
		return "4", ""
	case regexp.MustCompile(`uhd[\s\-]*bdrip`).MatchString(probe):
		return "10", "2"
	case regexp.MustCompile(`bdrip`).MatchString(probe):
		return "5", "2"
	case regexp.MustCompile(`remux`).MatchString(probe):
		return "5", "1"
	case regexp.MustCompile(`bluray|blu-ray|bd1080p`).MatchString(probe):
		if regexp.MustCompile(`x264|x265`).MatchString(probe) || regexp.MustCompile(`x264|x265`).MatchString(strings.ToLower(ctx.media.raw)) {
			if isUHD {
				return "10", "2"
			}
			return "5", "2"
		}
		if isUHD {
			return "9", "3"
		}
		return "1", "3"
	case regexp.MustCompile(`hdtv`).MatchString(probe):
		return "7", "2"
	case regexp.MustCompile(`dvd`).MatchString(probe) || regexp.MustCompile(`video_ts|\.ifo$|\.vob$`).MatchString(probe):
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(ctx.media.completeName)), ".mkv") {
			return "2", "1"
		}
		return "2", "3"
	case regexp.MustCompile(`x264|x265`).MatchString(probe):
		return "5", "2"
	}
	return "", ""
}

func yzyyResolveSubtitleEmbed(ctx yzyyPublishContext) string {
	if ctx.media.hasTextTracks {
		return "2" // 软字幕
	}
	tagsJoined := strings.ToLower(strings.Join(mapKeys(ctx.tags), ","))
	probe := strings.ToLower(ctx.title + " " + ctx.body)
	if strings.Contains(probe, "硬字幕") || strings.Contains(probe, "hardsub") || strings.Contains(probe, "hard sub") || strings.Contains(tagsJoined, "硬字幕") {
		return "1"
	}
	if strings.Contains(probe, "外挂字幕") || strings.Contains(tagsJoined, "外挂字幕") {
		return "4"
	}
	if strings.Contains(tagsJoined, "中字") || strings.Contains(probe, "中字") || strings.Contains(probe, "内嵌") {
		return "1" // 无内封字幕轨但标了中字，按硬字幕提交
	}
	return "3" // 无字幕
}

func mapKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func yzyyGenresToOptionValues(ctx yzyyPublishContext) []string {
	valueByGenre := map[string]string{
		"剧情": "0", "drama": "0",
		"喜剧": "1", "comedy": "1",
		"家庭": "2", "family": "2",
		"爱情": "3", "romance": "3",
		"动作": "4", "action": "4",
		"惊悚": "5", "thriller": "5",
		"恐怖": "6", "horror": "6",
		"武侠": "7", "wuxia": "7",
		"仙侠": "8", "immortal": "8",
		"玄幻": "9", "metaphysical": "9",
		"奇幻": "10", "fantasy": "10",
		"魔幻": "11", "magic-fantasy": "11",
		"魔法": "12", "magic": "12",
		"科幻": "13", "science fiction": "13", "sci-fi": "13",
		"警匪": "14", "police": "14",
		"犯罪": "15", "crime": "15",
		"冒险": "16", "adventure": "16",
		"传记": "21", "biography": "21",
		"战争": "22", "war": "22",
		"儿童": "24", "children": "24",
		"动画": "25", "animation": "25",
		"短片": "26", "short films": "26",
		"音乐": "27", "music": "27",
		"悬疑": "28", "mystery": "28",
		"历史": "29", "history": "29",
		"古装": "30", "costume": "30",
		"歌舞": "32", "musical": "32",
		"运动": "33", "sport": "33",
		"戏曲": "35", "chinese opera": "35",
		"西部": "36", "western": "36",
		"情色": "39", "erotic": "39",
		"同性": "40", "homosexuality": "40",
		"灾难": "42", "disaster": "42",
		"成人": "43", "adult": "43",
	}
	out := []string{}
	seen := map[string]struct{}{}
	for _, genre := range ctx.genres {
		key := strings.ToLower(strings.TrimSpace(genre))
		if key == "纪录片" || key == "记录片" || key == "documentary" || key == "纪录" {
			continue
		}
		value, ok := valueByGenre[key]
		if !ok {
			// 尝试包含匹配（如「动作/冒险」已被切分，这里处理带括号的译名）
			for g, v := range valueByGenre {
				if strings.Contains(key, g) {
					value, ok = v, true
					break
				}
			}
		}
		if !ok {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func yzyyVarietyOptionValues(ctx yzyyPublishContext) []string {
	byGenre := map[string]string{
		"单口喜剧": "1", "stand-up": "1", "脱口秀": "1",
		"电子竞技": "2", "esports": "2",
		"短片微电影": "3", "short film": "3",
		"访谈": "4", "talk show": "4", "谈话": "4",
		"歌剧": "5", "舞剧": "5", "opera": "5",
		"花絮": "6", "behind the scenes": "6",
		"纪录片": "7", "记录片": "7", "documentary": "7",
		"健身": "8", "fitness": "8",
		"讲座": "9", "lectures": "9",
		"教学": "10", "tutorials": "10",
		"选秀": "11", "竞技": "11", "talent show": "11",
		"科普": "12", "science & technology": "12",
		"旅游": "13", "travel": "13",
		"美食": "14", "food": "14",
		"汽车": "15", "automotive": "15",
		"少儿": "16", "亲子": "16", "kids": "16",
		"体育": "17", "sports": "17",
		"晚会": "18", "典礼": "18", "gala": "18",
		"舞台": "19", "话剧": "19", "theater": "19",
		"戏曲": "20", "曲艺": "20",
		"相声": "21", "小品": "21",
		"新闻": "22", "news": "22",
		"演唱会": "23", "concert": "23",
		"音乐会": "24", "classical": "24",
		"音乐录影带": "25", "音乐视频": "25", "music video": "25",
		"游戏节目": "26", "game show": "26",
		"真人秀": "27", "reality": "27",
		"自然生态": "28", "nature": "28",
	}
	out := []string{}
	seen := map[string]struct{}{}
	add := func(v string) {
		if v == "" {
			return
		}
		if _, exists := seen[v]; exists {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	for _, genre := range ctx.genres {
		key := strings.ToLower(strings.TrimSpace(genre))
		for g, v := range byGenre {
			if key == g || strings.Contains(key, g) {
				add(v)
			}
		}
	}
	probe := strings.ToLower(ctx.title + " " + ctx.body)
	keywordMap := []struct{ kw, value string }{
		{"演唱会", "23"}, {"concert", "23"},
		{"音乐会", "24"},
		{"脱口秀", "1"}, {"stand-up", "1"},
		{"访谈", "4"}, {"talk show", "4"},
		{"晚会", "18"}, {"颁奖", "18"},
		{"纪录片", "7"}, {"记录片", "7"}, {"documentary", "7"},
		{"体育赛事", "17"}, {"比赛", "17"},
		{"真人秀", "27"}, {"选秀", "11"},
		{"自然生态", "28"}, {"野生动物", "28"},
		{"春节晚会", "18"}, {"跨年晚会", "18"},
	}
	for _, item := range keywordMap {
		if strings.Contains(probe, item.kw) {
			add(item.value)
		}
	}
	if len(out) == 0 {
		return []string{"4"} // 采访/谈话，兜底必填字段
	}
	return out
}

func yzyyResolveSeasons(ctx yzyyPublishContext) []string {
	components := parseTitleComponentsLocal(ctx.input.UploadData["title_components"])
	probe := strings.Join([]string{ctx.title, findTitleComponentValue(components, "季集"), ctx.media.completeName}, " ")
	seasons := []int{}
	multiRequested := false
	for _, m := range regexp.MustCompile(`(?i)S(\d{1,2})\s*[-~]\s*S?(\d{1,2})`).FindAllStringSubmatch(probe, -1) {
		first, _ := strconv.Atoi(m[1])
		last, _ := strconv.Atoi(m[2])
		if first > 0 && last >= first {
			seasons = append(seasons, first, last)
			multiRequested = true
		}
	}
	for _, m := range regexp.MustCompile(`(?i)(?:S(\d{1,2})\b|Season\s*(\d{1,2}))`).FindAllStringSubmatch(probe, -1) {
		num := m[1]
		if num == "" {
			num = m[2]
		}
		if n, err := strconv.Atoi(num); err == nil && n > 0 {
			seasons = appendUniqueInt(seasons, n)
		}
	}
	for _, m := range regexp.MustCompile(`第\s*([0-9一二三四五六七八九十]+)\s*季`).FindAllStringSubmatch(probe, -1) {
		if n := yzyyParseChineseOrArabicNumber(m[1]); n > 0 {
			seasons = appendUniqueInt(seasons, n)
		}
	}
	if len(seasons) > 1 {
		multiRequested = true
	}
	values := make([]string, 0, len(seasons)+1)
	if multiRequested {
		values = append(values, "22") // 剧集包专用“-”
	}
	if len(seasons) == 0 {
		values = append(values, "1")
		return values
	}
	sort.Ints(seasons)
	for _, n := range seasons {
		if n > 21 {
			n = 21
		}
		values = appendUniqueStr(values, strconv.Itoa(n))
	}
	if multiRequested {
		// 站点说明：“剧集包请选中-，仅勾选 S01 与最后一季”
		if len(seasons) > 1 {
			last := seasons[len(seasons)-1]
			if last > 21 {
				last = 21
			}
			values = appendUniqueStr(values, strconv.Itoa(last))
		}
	}
	return values
}

func appendUniqueInt(list []int, value int) []int {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

func appendUniqueStr(list []string, value string) []string {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

func yzyyParseChineseOrArabicNumber(text string) int {
	if n, err := strconv.Atoi(text); err == nil {
		return n
	}
	digits := map[rune]int{'一': 1, '二': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9, '十': 10}
	runes := []rune(text)
	if len(runes) == 1 {
		if v, ok := digits[runes[0]]; ok {
			return v
		}
	}
	if len(runes) == 2 && runes[0] == '十' {
		if v, ok := digits[runes[1]]; ok {
			return 10 + v
		}
	}
	if len(runes) == 2 && runes[1] == '十' {
		if v, ok := digits[runes[0]]; ok {
			return v * 10
		}
	}
	if len(runes) == 3 && runes[1] == '十' {
		a, ok1 := digits[runes[0]]
		b, ok2 := digits[runes[2]]
		if ok1 && ok2 {
			return a*10 + b
		}
	}
	return 0
}

func yzyyLanguageOptionValue(lang string, cnTemplate bool) string {
	lang = strings.TrimSpace(lang)
	if cnTemplate {
		switch lang {
		case "普通话":
			return "1"
		case "粤语":
			return "2"
		case "闽南语":
			return "3"
		case "台湾国语":
			return "4"
		case "英语":
			return "5"
		case "其他华语":
			return "6"
		case "日语":
			return "7"
		case "韩语":
			return "8"
		case "其他语言", "法语", "德语", "西班牙语", "意大利语", "葡萄牙语", "俄罗斯语", "荷兰语", "瑞典语", "挪威语", "希腊语", "泰语", "越南语", "印度尼西亚语", "蒙古语", "波斯语", "无对白":
			return "9"
		default:
			return "9"
		}
	}
	switch lang {
	case "普通话":
		return "1"
	case "台湾国语":
		return "2"
	case "闽南语":
		return "3"
	case "粤语":
		return "4"
	case "其他华语":
		return "5"
	case "英语":
		return "6"
	case "荷兰语":
		return "7"
	case "法语":
		return "8"
	case "德语":
		return "9"
	case "希腊语":
		return "10"
	case "意大利语":
		return "11"
	case "日语":
		return "12"
	case "韩语":
		return "13"
	case "葡萄牙语":
		return "14"
	case "俄罗斯语":
		return "15"
	case "西班牙语":
		return "16"
	case "瑞典语":
		return "17"
	case "泰语":
		return "18"
	case "越南语":
		return "19"
	case "其他语言":
		return "20"
	case "蒙古语":
		return "21"
	case "印度尼西亚语":
		return "22"
	case "挪威语":
		return "23"
	case "波斯语":
		return "24"
	case "无对白":
		return "25"
	default:
		return "20"
	}
}

func yzyySubtitleOptionValue(sub string) string {
	switch sub {
	case "简体中文":
		return "1"
	case "繁体中文":
		return "2"
	case "英文":
		return "3"
	case "简英":
		return "4"
	case "繁英":
		return "5"
	case "日文":
		return "6"
	case "韩文":
		return "7"
	case "其他文本":
		return "8"
	case "多国字幕":
		return "9"
	case "评论字幕":
		return "10"
	case "越南语":
		return "11"
	case "泰语":
		return "12"
	case "马来语":
		return "13"
	case "印度尼西亚语":
		return "14"
	default:
		return ""
	}
}

func yzyyBuildTypeOptionFields(ctx yzyyPublishContext) ([]yzyyFormField, []string) {
	fields := make([]yzyyFormField, 0, 48)
	notes := []string{}
	add := func(name, value string) {
		value = strings.TrimSpace(value)
		if name == "" || value == "" {
			return
		}
		fields = append(fields, yzyyFormField{Name: name, Value: value})
	}
	addMulti := func(name string, values []string) {
		seen := map[string]struct{}{}
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if _, exists := seen[value]; exists {
				continue
			}
			seen[value] = struct{}{}
			add(name, value)
		}
	}
	has := func(name string) bool { return ctx.present[name] }

	add("typeoption[zhongwen]", ctx.cnName)
	add("typeoption[en_name]", ctx.enName)
	add("typeoption[play_time]", ctx.year)
	subtitleValue := ctx.subtitle
	if strings.TrimSpace(subtitleValue) == "" && ctx.kind == "variety" {
		// 综艺版块(fid=42)的「副标题」是必填项，没有副标题时用标题兜底。
		subtitleValue = ctx.title
		notes = append(notes, "YzYY 综艺版块副标题为空，已用标题兜底")
	}
	add("typeoption[subtitle]", subtitleValue)
	add("typeoption[zhuanzai]", ctx.group)
	add("typeoption[tulian]", ctx.poster)

	// 地区：华语模板是 zhipian_diqu[]，外语模板是 diqu[]
	switch {
	case has("typeoption[zhipian_diqu][]"):
		addMulti("typeoption[zhipian_diqu][]", ctx.countries)
	case has("typeoption[diqu][]"):
		addMulti("typeoption[diqu][]", ctx.countries)
	}
	// 分辨率/编码/音轨等
	resolution := yzyyResolutionOption(ctx)
	add("typeoption[fenbianlv]", resolution)
	isUHD := resolution == "1" || resolution == "8"
	videoCodec := yzyyVideoCodecOption(ctx)
	add("typeoption[shipin_bianma]", videoCodec)
	audioCodec := yzyyAudioFormatOption(ctx)
	if has("typeoption[yinpin_bianma][]") {
		add("typeoption[yinpin_bianma][]", audioCodec)
	}
	medium, processing := yzyyMediumOptions(ctx, isUHD)
	if medium == "" {
		medium = "8" // Other：视频出处为必填，识别不出时不能留空
		notes = append(notes, "YzYY 未能识别视频出处(媒介)，按 Other(8) 兜底，请人工复核")
	}
	add("typeoption[shipin_jiezhi]", medium)
	if processing != "" && has("typeoption[v_zhiliang]") {
		add("typeoption[v_zhiliang]", processing)
	}
	if ctx.media.bitDepth == 10 && has("typeoption[shipin_bit][]") {
		add("typeoption[shipin_bit][]", "1")
	}

	// 语种
	cnTemplate := has("typeoption[yuyan][]") && !has("typeoption[yingui_yuyan][]")
	langField := ""
	if has("typeoption[yuyan][]") {
		langField = "typeoption[yuyan][]"
	} else if has("typeoption[yingui_yuyan][]") {
		langField = "typeoption[yingui_yuyan][]"
	}
	if langField != "" {
		langs := ctx.media.audioLanguages
		values := make([]string, 0, len(langs))
		for _, lang := range langs {
			if v := yzyyLanguageOptionValue(lang, cnTemplate); v != "" {
				values = appendUniqueStr(values, v)
			}
		}
		if len(values) == 0 {
			fallbackLang, source := yzyyFallbackLanguage(ctx, cnTemplate)
			if v := yzyyLanguageOptionValue(fallbackLang, cnTemplate); v != "" {
				values = append(values, v)
				notes = append(notes, fmt.Sprintf("YzYY 音轨语言未识别，按%s兜底为 %s（字段 %s 必填）", source, fallbackLang, langField))
			}
		}
		addMulti(langField, values)
	}

	// 字幕
	subs := ctx.media.subLanguages
	subValues := make([]string, 0, len(subs))
	for _, sub := range subs {
		if v := yzyySubtitleOptionValue(sub); v != "" {
			subValues = appendUniqueStr(subValues, v)
		}
	}
	if len(subValues) == 0 {
		tagsJoined := strings.ToLower(strings.Join(mapKeys(ctx.tags), ","))
		if strings.Contains(tagsJoined, "中字") {
			subValues = append(subValues, "1")
		}
	}
	if has("typeoption[zimu][]") {
		addMulti("typeoption[zimu][]", subValues)
	}
	if has("typeoption[zimu_qianru]") {
		add("typeoption[zimu_qianru]", yzyyResolveSubtitleEmbed(ctx))
	}

	// HDR / 3D / 杜比 / 声道 / 音轨数
	if has("typeoption[dovi][]") {
		tagText := strings.ToLower(strings.Join(mapKeys(ctx.tags), ","))
		dovi := []string{}
		if ctx.media.hdrDolbyVision || strings.Contains(tagText, "杜比视界") || strings.Contains(tagText, "dovi") || strings.Contains(tagText, "dv") {
			dovi = append(dovi, "1")
		}
		if ctx.media.hdr10 || ctx.media.hdr10plus || ctx.media.hlg || strings.Contains(tagText, "hdr") {
			dovi = append(dovi, "2")
		}
		if ctx.media.mode3D != "" || strings.Contains(tagText, "3d") {
			dovi = append(dovi, "3")
		}
		addMulti("typeoption[dovi][]", dovi)
	}
	if has("typeoption[mode_3d]") && ctx.media.mode3D != "" {
		if ctx.media.mode3D == "Half-SBS" {
			add("typeoption[mode_3d]", "1")
		} else if ctx.media.mode3D == "Half-OU" {
			add("typeoption[mode_3d]", "2")
		}
	}
	if has("typeoption[doa][]") {
		if ctx.media.hasAtmos {
			add("typeoption[doa][]", "1")
		} else if audioCodec == "5" {
			add("typeoption[doa][]", "2")
		}
	}
	if has("typeoption[channel]") && ctx.media.channels != "" {
		switch ctx.media.channels {
		case "1.0":
			add("typeoption[channel]", "5")
		case "2.0":
			add("typeoption[channel]", "1")
		case "2.1":
			add("typeoption[channel]", "4")
		case "5.1":
			add("typeoption[channel]", "2")
		case "7.1":
			add("typeoption[channel]", "3")
		}
	}
	if has("typeoption[yinguishu]") && ctx.media.audioTracks > 0 {
		n := ctx.media.audioTracks
		if n > 10 {
			n = 10
		}
		value := ""
		switch {
		case n == 1:
			value = "5"
		case n >= 2 && n <= 5:
			value = strconv.Itoa(n - 1)
		case n >= 6:
			value = strconv.Itoa(n)
		}
		if value != "" {
			add("typeoption[yinguishu]", value)
		}
	}

	// 后缀（fid 9 华语剧无此字段）
	extValue := yzyyExtensionOption(ctx)
	if extValue != "" && has("typeoption[houzui]") {
		add("typeoption[houzui]", extValue)
	}
	// 体积
	sizeText := torrentOrMediaSize(ctx)
	add("typeoption[tiji]", sizeText)

	// 剧情类型 / 综艺类型
	if has("typeoption[nr_tye][]") {
		addMulti("typeoption[nr_tye][]", yzyyGenresToOptionValues(ctx))
	}
	if has("typeoption[variety][]") {
		varietyValues := yzyyVarietyOptionValues(ctx)
		addMulti("typeoption[variety][]", varietyValues)
		if len(varietyValues) == 1 && varietyValues[0] == "4" {
			notes = append(notes, "YzYY 综艺类型未识别，按「访谈谈话(4)」兜底，请人工复核")
		}
	}

	// 季别（仅剧集版块：电影/综艺版块虽也有该字段但非必填，误导提交反而出问题）
	if has("typeoption[season][]") && ctx.kind == "tv" {
		addMulti("typeoption[season][]", yzyyResolveSeasons(ctx))
	}
	return fields, notes
}

// yzyyMissingRequiredTypeOptions 校验各版块标记为必填的分类信息字段是否都已带上非空值。
// 这些必填项来自实测发帖页 checkoption('字段','1',...)：留空会被站点直接拒绝，提前报错更直观。
func yzyyMissingRequiredTypeOptions(ctx yzyyPublishContext, fields []yzyyFormField) []string {
	hasValue := map[string]bool{}
	for _, f := range fields {
		if strings.TrimSpace(f.Value) != "" {
			hasValue[f.Name] = true
		}
	}
	missing := []string{}
	need := func(name, label string) {
		if !hasValue[name] {
			missing = append(missing, label)
		}
	}
	need("typeoption[zhongwen]", "中文名")
	need("typeoption[en_name]", "英文名")
	need("typeoption[play_time]", "发行时间")
	need("typeoption[tiji]", "体积")
	need("typeoption[fenbianlv]", "分辨率")
	need("typeoption[shipin_bianma]", "视频编码")
	need("typeoption[yinpin_bianma][]", "音频编码")
	need("typeoption[shipin_jiezhi]", "视频出处")
	need("typeoption[zimu_qianru]", "字幕嵌入方式")
	if ctx.present["typeoption[yuyan][]"] && !hasValue["typeoption[yuyan][]"] {
		missing = append(missing, "音频语言")
	}
	if ctx.present["typeoption[yingui_yuyan][]"] && !hasValue["typeoption[yingui_yuyan][]"] {
		missing = append(missing, "音频语言")
	}
	if ctx.present["typeoption[zhipian_diqu][]"] && !hasValue["typeoption[zhipian_diqu][]"] {
		missing = append(missing, "制片地区")
	}
	if ctx.present["typeoption[diqu][]"] && !hasValue["typeoption[diqu][]"] {
		missing = append(missing, "地区")
	}
	if ctx.present["typeoption[houzui]"] && !hasValue["typeoption[houzui]"] {
		missing = append(missing, "视频后缀")
	}
	if ctx.present["typeoption[season][]"] && ctx.kind == "tv" && !hasValue["typeoption[season][]"] {
		missing = append(missing, "季别")
	}
	if ctx.present["typeoption[variety][]"] && !hasValue["typeoption[variety][]"] {
		missing = append(missing, "综艺类型")
	}
	if ctx.present["typeoption[subtitle]"] && ctx.kind == "variety" && !hasValue["typeoption[subtitle]"] {
		missing = append(missing, "副标题")
	}
	return missing
}

func torrentOrMediaSize(ctx yzyyPublishContext) string {
	if strings.TrimSpace(ctx.torrentInfo.SizeText) != "" {
		return ctx.torrentInfo.SizeText
	}
	if strings.TrimSpace(ctx.media.fileSize) != "" {
		return ctx.media.fileSize
	}
	return "未知大小"
}

func yzyyExtensionOption(ctx yzyyPublishContext) string {
	candidates := make([]string, 0, len(ctx.torrentInfo.FileNames)+1)
	candidates = append(candidates, ctx.torrentInfo.FileNames...)
	if strings.TrimSpace(ctx.media.completeName) != "" {
		candidates = append(candidates, ctx.media.completeName)
	}
	priority := []struct {
		ext   string
		value string
	}{
		{".mkv", "1"}, {".mp4", "2"}, {".ts", "3"}, {".iso", "4"}, {".m2ts", "6"}, {".vob", "7"}, {".mov", "8"}, {".mpg", "9"}, {".mpeg", "9"},
	}
	counts := map[string]int{}
	for _, name := range candidates {
		ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
		if ext == "" {
			continue
		}
		for _, item := range priority {
			if ext == item.ext {
				counts[item.value]++
			}
		}
	}
	bestValue := ""
	bestCount := 0
	for _, item := range priority {
		if counts[item.value] > bestCount {
			bestCount = counts[item.value]
			bestValue = item.value
		}
	}
	if bestValue != "" {
		return bestValue
	}
	if len(candidates) > 0 {
		return "5" // .Other
	}
	return "1"
}

func yzyyFallbackLanguage(ctx yzyyPublishContext, cnTemplate bool) (string, string) {
	tags := strings.ToLower(strings.Join(mapKeys(ctx.tags), ","))
	if strings.Contains(tags, "国语") || strings.Contains(tags, "普通话") {
		return "普通话", "标签「国语」"
	}
	if strings.Contains(tags, "粤语") {
		return "粤语", "标签「粤语」"
	}
	// 按国家选项反推
	countryProbe := strings.ToLower(strings.Join(yzyyCollectCountryTexts(ctx.input.UploadData, ctx.body), " "))
	switch {
	case strings.Contains(countryProbe, "日本"):
		return "日语", "地区日本"
	case strings.Contains(countryProbe, "韩国") || strings.Contains(countryProbe, "韓國"):
		return "韩语", "地区韩国"
	case strings.Contains(countryProbe, "法国"):
		return "法语", "地区法国"
	case strings.Contains(countryProbe, "德国"):
		return "德语", "地区德国"
	case strings.Contains(countryProbe, "西班牙"):
		return "西班牙语", "地区西班牙"
	case strings.Contains(countryProbe, "俄罗斯"):
		return "俄罗斯语", "地区俄罗斯"
	case strings.Contains(countryProbe, "香港"):
		return "粤语", "地区香港"
	case strings.Contains(countryProbe, "台湾") || strings.Contains(countryProbe, "台灣"):
		return "台湾国语", "地区台湾"
	}
	if cnTemplate {
		return "普通话", "华语版块默认"
	}
	return "英语", "外语版块默认"
}

func yzyyResolveIMDbID(input publisher.PublishInput) string {
	candidates := []string{strings.TrimSpace(input.IMDbLink), strings.TrimSpace(toStringAny(input.UploadData["imdb"], "")), strings.TrimSpace(toStringAny(input.UploadData["imdb_id"], ""))}
	if ri, ok := input.UploadData["resource_info"].(map[string]any); ok && ri != nil {
		candidates = append(candidates, strings.TrimSpace(toStringAny(ri["imdb_id"], "")))
	}
	pattern := regexp.MustCompile(`(?i)tt(\d{5,10})`)
	for _, c := range candidates {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			continue
		}
		if m := pattern.FindStringSubmatch(trimmed); len(m) >= 2 {
			return "tt" + m[1]
		}
		if regexp.MustCompile(`^\d{5,10}$`).MatchString(trimmed) {
			return "tt" + trimmed
		}
		if regexp.MustCompile(`^\d{5,10}$`).MatchString(strings.TrimPrefix(strings.ToLower(trimmed), "tt")) {
			return "tt" + strings.TrimPrefix(strings.ToLower(trimmed), "tt")
		}
	}
	return ""
}

func yzyyResolveDoubanID(input publisher.PublishInput) string {
	candidates := []string{strings.TrimSpace(input.DoubanLink), strings.TrimSpace(toStringAny(input.UploadData["douban"], "")), strings.TrimSpace(toStringAny(input.UploadData["douban_id"], ""))}
	if ri, ok := input.UploadData["resource_info"].(map[string]any); ok && ri != nil {
		candidates = append(candidates, strings.TrimSpace(toStringAny(ri["douban_id"], "")))
	}
	pattern := regexp.MustCompile(`subject/(\d{3,})`)
	for _, c := range candidates {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			continue
		}
		if m := pattern.FindStringSubmatch(trimmed); len(m) >= 2 {
			return m[1]
		}
		if regexp.MustCompile(`^\d{3,}$`).MatchString(trimmed) {
			return trimmed
		}
	}
	return ""
}

func yzyyHasNoRepostTag(tags map[string]struct{}, title string) bool {
	for tag := range tags {
		lower := strings.ToLower(tag)
		if strings.Contains(lower, "禁转") || strings.Contains(lower, "禁止转载") {
			return true
		}
	}
	probe := strings.ToLower(title)
	return strings.Contains(probe, "禁转") || strings.Contains(probe, "禁止转载")
}

func yzyyBuildMessage(ctx yzyyPublishContext) string {
	parts := make([]string, 0, 6)
	if statement := strings.TrimSpace(ctx.statement); statement != "" {
		parts = append(parts, statement)
	}
	if body := publishuploader.TrimDescriptionAtMovieParams(ctx.body); strings.TrimSpace(body) != "" {
		parts = append(parts, "[collapse=0,影片信息]\n"+strings.TrimSpace(body)+"\n[/collapse]")
	}
	if len(ctx.screenshots) > 0 {
		lines := make([]string, 0, len(ctx.screenshots))
		for _, u := range ctx.screenshots {
			lines = append(lines, "[img]"+u+"[/img]")
		}
		parts = append(parts, "[collapse=0,截图欣赏]\n"+strings.Join(lines, "\n")+"\n[/collapse]")
	}
	if mi := strings.TrimSpace(ctx.mediaInfo); mi != "" {
		parts = append(parts, "[collapse=0,MediaInfo 参数]\n[code]\n"+mi+"\n[/code]\n[/collapse]")
	}
	message := strings.TrimSpace(strings.Join(parts, "\n"))
	if message == "" {
		message = ctx.title
	}
	return message
}
