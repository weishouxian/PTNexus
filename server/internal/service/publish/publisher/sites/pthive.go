package sites

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/service/publish/publisher"
	publishuploader "github.com/pt-nexus/server/internal/service/publish/uploader"
	"gopkg.in/yaml.v3"
)

// pthiveConfig 对应 server/configs/pthive.yaml 的字典。
//
// PT Hive（pthive.site）是深度定制版 NexusPHP，发种分音乐区（upload.php）与视频区（upload.php?section=5）。
// 本站适配视频区：表单不是标准 NexusPHP 六维度 + description 的结构，而是「分类 type + 艺术家 artists[] /
// importance[0][] + 作品名称 video_title + MediaInfo(technical_info) + 截图 shot_urls + 简介 descr」，
// 因此走专属适配器（engine.go 注册 case "pthive"），不复用通用 SitePublishConfig。
type pthiveConfig struct {
	SiteName         string              `yaml:"site_name"`
	UploadFileField  string              `yaml:"upload_file_field"`
	UploadPagePath   string              `yaml:"upload_page_path"`
	UploadSubmitPath string              `yaml:"upload_submit_path"`
	Category         map[string]string   `yaml:"category"`
	CategoryKeywords []pthiveKeywordRule `yaml:"category_keywords"`
	Medium           map[string]string   `yaml:"medium"`
	VideoCodec       map[string]string   `yaml:"video_codec"`
	Resolution       map[string]string   `yaml:"resolution"`
	AudioCodec       map[string]string   `yaml:"audio_codec"`
	Tags             map[string]string   `yaml:"tags"`
	Defaults         pthiveDefaults      `yaml:"defaults"`
}

// pthiveKeywordRule 描述「标题关键词 → 站点分类 ID」的细化规则。
type pthiveKeywordRule struct {
	Value    string   `yaml:"value"`
	Keywords []string `yaml:"keywords"`
}

// pthiveDefaults 定义无法从 PTNexus 发布数据推导时的兜底值。
type pthiveDefaults struct {
	Category  string `yaml:"category"`
	Artist    string `yaml:"artist"`
	VideoSubs string `yaml:"video_subs"`
}

// pthiveDefaultConfig 是 configs/pthive.yaml 缺失时的最小兜底字典。
// 完整字典以 server/configs/pthive.yaml 为准；改动站点映射请同步两处。
var pthiveDefaultConfig = pthiveConfig{
	SiteName:         "PT Hive",
	UploadFileField:  "file",
	UploadPagePath:   "/upload.php?section=5",
	UploadSubmitPath: "/takeupload.php",
	Category: map[string]string{
		"category.mv":            "420",
		"category.music":         "420",
		"category.audio":         "420",
		"category.documentaries": "424",
		"category.documentary":   "424",
		"category.movie":         "426",
		"category.tv_series":     "426",
		"category.tv_shows":      "426",
		"category.animation":     "426",
		"category.sports":        "426",
		"category.other":         "426",
		"default":                "426",
	},
	CategoryKeywords: []pthiveKeywordRule{
		{Value: "425", Keywords: []string{"音乐剧", "Musical"}},
		{Value: "423", Keywords: []string{"音乐节", "音乐祭", "Festival"}},
		{Value: "427", Keywords: []string{"演唱会", "Concert"}},
		{Value: "422", Keywords: []string{"音乐会", "Philharmonic", "Symphony", "Recital"}},
		{Value: "421", Keywords: []string{"现场", "Live"}},
		{Value: "424", Keywords: []string{"纪录片", "Documentary"}},
	},
	Medium: map[string]string{
		"medium.bluray": "11", "medium.uhd_bluray": "11", "medium.uhd_diy": "11",
		"medium.remux": "12", "medium.webdl": "13", "medium.webrip": "14",
		"medium.hdtv": "15", "medium.tv": "15", "medium.uhdtv": "15",
		"medium.dvd": "16", "medium.dvdr": "16",
		"medium.encode": "17", "medium.bdrip": "17", "medium.other": "17",
	},
	VideoCodec: map[string]string{
		"video.h264": "7", "video.x264": "7",
		"video.h265": "8", "video.x265": "8",
		"video.av1": "9", "video.vc1": "10",
		"video.mpeg2": "11", "video.xvid": "12",
	},
	Resolution: map[string]string{
		"resolution.r480p": "13", "resolution.sd": "13",
		"resolution.r720p": "14", "resolution.r1080i": "15",
		"resolution.r1080p": "16", "resolution.r2160p": "17",
	},
	AudioCodec: map[string]string{
		"audio.aac": "8", "audio.ac3": "9",
		"audio.ddp": "10", "audio.eac3": "10",
		"audio.dts": "11", "audio.dts_hd": "11",
		"audio.dts_hd_ma": "12", "audio.dtsx": "12",
		"audio.truehd": "13", "audio.truehd_atmos": "14",
		"audio.ddp_atmos": "14", "audio.atmos": "14",
		"audio.flac": "15", "audio.lpcm": "16", "audio.pcm": "16",
	},
	Tags: map[string]string{
		"tag.禁转": "1", "tag.独占": "1", "tag.首发": "2", "tag.官方": "3",
		"tag.国语": "5", "tag.无损": "14", "tag.24bit": "15", "tag.Hi-Res": "16",
		"tag.AI生成": "17", "tag.CD抓轨": "18", "tag.LIVE现场": "19", "tag.现场": "19",
		"tag.原声带": "20", "tag.原声": "20",
	},
	Defaults: pthiveDefaults{
		Category:  "426",
		Artist:    "群星",
		VideoSubs: "none",
	},
}

var (
	pthiveTrailingBracketPattern = regexp.MustCompile(`\s*\[[^\[\]]*\]\s*$`)
	pthiveYearParenPattern       = regexp.MustCompile(`\((19\d{2}|20\d{2})\)`)
	pthiveYearPlainPattern       = regexp.MustCompile(`(?:^|[.\s(])((?:19|20)\d{2})(?:[.\s)]|$)`)

	pthiveChannelCountPattern  = regexp.MustCompile(`(?mi)^Channel\(s\)\s*:\s*(\d+)\s*channels?`)
	pthiveChannelLayoutPattern = regexp.MustCompile(`(?mi)^Channel layout\s*:\s*([0-9]+(?:\.[0-9]+)?)`)
	pthiveDurationLinePattern  = regexp.MustCompile(`(?mi)^Duration\s*:\s*([^\r\n]+)`)
	pthiveDurationClockPattern = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})`)
	pthiveDurationHourPattern  = regexp.MustCompile(`(?i)(\d+)\s*h\b`)
	pthiveDurationMinPattern   = regexp.MustCompile(`(?i)(\d+)\s*min\b`)
	pthiveDurationSecPattern   = regexp.MustCompile(`(?i)(\d+)\s*s\b`)
	pthiveTextTrackPattern     = regexp.MustCompile(`(?m)^Text(?:\s*#\d+)?\s*$`)
)

// PublishPTHive 将种子发布到 PT Hive 视频区（pthive.site/upload.php?section=5）。
// 参数/返回：input 提供站点信息、Cookie、种子路径与统一发布字段；返回详情页 URL、已存在标记与过程日志。
// 失败场景：缺少 base_url / cookie / 标题 / 种子文件、缺少站点必填的 MediaInfo（*PreCheckError）、
// 站点鉴权失败或字段校验拒绝（返回站点提示页原因）。
// 副作用：读取本地种子文件并向站点发起上传请求；成功后站点上新增一条视频区种子。
func PublishPTHive(input publisher.PublishInput) (publisher.PublishResult, error) {
	baseURL := normalizeBaseURL(input.BaseURL)
	if baseURL == "" {
		return publisher.PublishResult{}, fmt.Errorf("PT Hive 发种缺少 base_url")
	}
	cookie := strings.TrimSpace(input.Cookie)
	if cookie == "" {
		return publisher.PublishResult{}, fmt.Errorf("PT Hive 发种缺少 cookie：请在 webui 站点配置的 Cookie 栏填写登录态")
	}

	cfg := loadPTHiveConfig()
	uploadURL := strings.TrimRight(baseURL, "/") + firstNonEmpty(cfg.UploadSubmitPath, pthiveDefaultConfig.UploadSubmitPath)
	fileField := firstNonEmpty(cfg.UploadFileField, "file")

	if os.Getenv("UPLOAD_TEST_MODE") == "true" {
		return publisher.PublishResult{
			PublishURL:       strings.TrimRight(baseURL, "/") + "/details.php?id=999999999",
			AttemptDetailLog: fmt.Sprintf("--- [PT Hive] 测试模式：跳过实际发种（目标 %s）---", strings.TrimSpace(input.TargetName)),
		}, nil
	}

	std := map[string]any{}
	if raw, ok := input.UploadData["standardized_params"].(map[string]any); ok && raw != nil {
		std = raw
	}

	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(strings.TrimSpace(input.TorrentPath)), ".torrent")
	}
	if title == "" {
		return publisher.PublishResult{}, fmt.Errorf("PT Hive 发种缺少标题")
	}

	// 站点视频区把 MediaInfo（technical_info）标为必填且参与自动提取参数；
	// 缺失属于确定性拒绝，直接按预检查失败跳过，不读取种子也不发起网络请求。
	mediaInfo := strings.TrimSpace(input.MediaInfo)
	if mediaInfo == "" {
		mediaInfo = strings.TrimSpace(toStringAny(input.UploadData["mediainfo"], ""))
	}
	if mediaInfo == "" {
		reason := "PT Hive 视频区要求必须提供 MediaInfo（technical_info 为站点必填项），当前发布数据里为空"
		return publisher.PublishResult{AttemptDetailLog: "发布前校验失败: " + reason}, publisher.NewPreCheckError(reason)
	}

	torrentPath := strings.TrimSpace(input.TorrentPath)
	if torrentPath == "" {
		return publisher.PublishResult{}, fmt.Errorf("PT Hive 发种缺少种子文件路径")
	}
	torrentBytes, err := os.ReadFile(torrentPath)
	if err != nil {
		return publisher.PublishResult{}, fmt.Errorf("读取种子文件失败: %w", err)
	}

	tagsSet := resolveSiteCombinedTags(input.UploadData)
	tags := sortedTagList(tagsSet)

	// 标题解析：站点建议格式「Artist - Title (Year) [1080p Blu-ray H.264]」。
	parsedArtist, workTitle, year := parsePTHiveTitle(title)
	if workTitle == "" {
		workTitle = strings.TrimSpace(pthiveTrailingBracketPattern.ReplaceAllString(title, ""))
	}
	if workTitle == "" {
		workTitle = title
	}
	if year == "" {
		if components := parseTitleComponentsLocal(input.UploadData["title_components"]); len(components) > 0 {
			if v := strings.TrimSpace(findTitleComponentValue(components, "年份")); pthiveIsYear(v) {
				year = v
			}
		}
	}
	if year == "" {
		if ri, ok := input.UploadData["resource_info"].(map[string]any); ok && ri != nil {
			if v := strings.TrimSpace(toStringAny(ri["year"], "")); pthiveIsYear(v) {
				year = v
			}
		}
	}

	notes := make([]string, 0, 6)
	artist, artistSource := resolvePTHiveArtist(input, parsedArtist, cfg)
	if artistSource != "标题解析" {
		notes = append(notes, fmt.Sprintf("艺术家按「%s」取值: %s（标题未能按「Artist - Title」解析，请人工复核）", artistSource, artist))
	}

	categoryID, categorySource := resolvePTHiveCategory(cfg, title, strings.TrimSpace(toStringAny(std["type"], "")))
	if strings.TrimSpace(categoryID) == "" {
		categoryID = firstNonEmpty(cfg.Defaults.Category, "426")
	}

	fields := map[string]string{
		"name":            title,
		"type":            categoryID,
		"artists[]":       artist,
		"importance[0][]": "1",
		"video_title":     workTitle,
		"technical_info":  mediaInfo,
	}
	if subtitle := strings.TrimSpace(input.Subtitle); subtitle != "" {
		fields["small_descr"] = subtitle
	}
	if year != "" {
		fields["video_year"] = year
	} else {
		fields["video_year_unknown"] = "1"
	}

	description := strings.TrimSpace(input.Description)
	if description == "" {
		description = title
		notes = append(notes, "简介(descr)为空，已用主标题兜底（站点要求简介必填）")
	}
	fields["descr"] = description

	if cover := resolvePTHiveCover(input.UploadData); cover != "" {
		fields["cover_url"] = cover
	}
	if v, ok := pthivePickMapValue(cfg.Medium, strings.TrimSpace(toStringAny(std["medium"], ""))); ok {
		fields["medium_sel[5]"] = v
	}
	if v, ok := pthivePickMapValue(cfg.VideoCodec, strings.TrimSpace(toStringAny(std["video_codec"], ""))); ok {
		fields["codec_sel[5]"] = v
	}
	if v, ok := pthivePickMapValue(cfg.Resolution, strings.TrimSpace(toStringAny(std["resolution"], ""))); ok {
		fields["standard_sel[5]"] = v
	}
	if v, ok := pthivePickMapValue(cfg.AudioCodec, strings.TrimSpace(toStringAny(std["audio_codec"], ""))); ok {
		fields["audiocodec_sel[5]"] = v
	}
	if channels := resolvePTHiveChannels(mediaInfo); channels != "" {
		fields["video_channels"] = channels
	}
	if hdr := resolvePTHiveHDR(tagsSet, mediaInfo); hdr != "" {
		fields["video_hdr"] = hdr
	}
	fields["video_subs"] = resolvePTHiveSubs(cfg, tagsSet, mediaInfo)
	if duration := resolvePTHiveDuration(mediaInfo); duration != "" {
		fields["video_duration"] = duration
	}
	if shots := resolvePTHiveShotURLs(input.UploadData); len(shots) > 0 {
		fields["shot_urls"] = strings.Join(shots, "\n")
	}

	tagIDs := resolvePTHiveTagIDs(cfg, tags)
	multiFields := map[string][]string{}
	if len(tagIDs) > 0 {
		multiFields["tags[5][]"] = tagIDs
	}

	notes = append(notes, fmt.Sprintf("分类命中方式: %s", categorySource))

	logLines := []string{
		fmt.Sprintf("PT Hive 字段装配: 标题=%s | 分类=%s | 艺术家=%s | 作品名=%s | 年份=%s",
			title, categoryID, artist, workTitle, emptyDash(year)),
		fmt.Sprintf("PT Hive 可选属性: 片源=%s 编码=%s 分辨率=%s 音轨=%s 声道=%s HDR=%s 字幕=%s 时长=%s",
			emptyDash(fields["medium_sel[5]"]),
			emptyDash(fields["codec_sel[5]"]),
			emptyDash(fields["standard_sel[5]"]),
			emptyDash(fields["audiocodec_sel[5]"]),
			emptyDash(fields["video_channels"]),
			emptyDash(fields["video_hdr"]),
			emptyDash(fields["video_subs"]),
			emptyDash(fields["video_duration"]),
		),
		fmt.Sprintf("PT Hive 标签: tags[5][]=%s", emptyDash(strings.Join(tagIDs, ","))),
	}
	for _, note := range notes {
		logLines = append(logLines, "提示: "+note)
	}

	publishURL, existing, attemptDetail, attemptErr := publishuploader.TryUploadTorrentMulti(
		uploadURL,
		baseURL,
		cookie,
		fileField,
		torrentBytes,
		filepath.Base(torrentPath),
		fields,
		multiFields,
	)
	if strings.TrimSpace(attemptDetail) != "" {
		logLines = append(logLines, attemptDetail)
	}

	result := publisher.PublishResult{
		PublishURL:        publishURL,
		IsExistingTorrent: existing,
		UploadFormFields:  fields,
		AttemptDetailLog:  strings.Join(logLines, "\n"),
	}
	if attemptErr != nil {
		return result, attemptErr
	}
	return result, nil
}

// loadPTHiveConfig 读取 configs/pthive.yaml 并与内置兜底字典合并。
// 参数/返回：返回每次独立的配置副本（逐张 map clone 后再合并，避免就地改写全局兜底 map）。
// 失败场景：文件缺失或 YAML 解析失败时返回内置兜底配置。
// 副作用：读取磁盘文件。
func loadPTHiveConfig() pthiveConfig {
	cfg := pthiveConfig{
		SiteName:         pthiveDefaultConfig.SiteName,
		UploadFileField:  pthiveDefaultConfig.UploadFileField,
		UploadPagePath:   pthiveDefaultConfig.UploadPagePath,
		UploadSubmitPath: pthiveDefaultConfig.UploadSubmitPath,
		Category:         clonePTHiveMap(pthiveDefaultConfig.Category),
		CategoryKeywords: clonePTHiveKeywords(pthiveDefaultConfig.CategoryKeywords),
		Medium:           clonePTHiveMap(pthiveDefaultConfig.Medium),
		VideoCodec:       clonePTHiveMap(pthiveDefaultConfig.VideoCodec),
		Resolution:       clonePTHiveMap(pthiveDefaultConfig.Resolution),
		AudioCodec:       clonePTHiveMap(pthiveDefaultConfig.AudioCodec),
		Tags:             clonePTHiveMap(pthiveDefaultConfig.Tags),
		Defaults:         pthiveDefaultConfig.Defaults,
	}

	paths := config.ResolveRuntimePaths()
	data, err := os.ReadFile(filepath.Join(paths.BaseDir, "configs", "pthive.yaml"))
	if err != nil {
		return cfg
	}
	var override pthiveConfig
	if err := yaml.Unmarshal(data, &override); err != nil {
		return cfg
	}

	if v := strings.TrimSpace(override.SiteName); v != "" {
		cfg.SiteName = v
	}
	if v := strings.TrimSpace(override.UploadFileField); v != "" {
		cfg.UploadFileField = v
	}
	if v := strings.TrimSpace(override.UploadPagePath); v != "" {
		cfg.UploadPagePath = v
	}
	if v := strings.TrimSpace(override.UploadSubmitPath); v != "" {
		cfg.UploadSubmitPath = v
	}
	mergePTHiveMap(cfg.Category, override.Category)
	mergePTHiveMap(cfg.Medium, override.Medium)
	mergePTHiveMap(cfg.VideoCodec, override.VideoCodec)
	mergePTHiveMap(cfg.Resolution, override.Resolution)
	mergePTHiveMap(cfg.AudioCodec, override.AudioCodec)
	mergePTHiveMap(cfg.Tags, override.Tags)
	if len(override.CategoryKeywords) > 0 {
		cfg.CategoryKeywords = clonePTHiveKeywords(override.CategoryKeywords)
	}
	if v := strings.TrimSpace(override.Defaults.Category); v != "" {
		cfg.Defaults.Category = v
	}
	if v := strings.TrimSpace(override.Defaults.Artist); v != "" {
		cfg.Defaults.Artist = v
	}
	if v := strings.TrimSpace(override.Defaults.VideoSubs); v != "" {
		cfg.Defaults.VideoSubs = v
	}
	return cfg
}

func clonePTHiveMap(source map[string]string) map[string]string {
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func clonePTHiveKeywords(source []pthiveKeywordRule) []pthiveKeywordRule {
	cloned := make([]pthiveKeywordRule, 0, len(source))
	for _, rule := range source {
		keywords := make([]string, len(rule.Keywords))
		copy(keywords, rule.Keywords)
		cloned = append(cloned, pthiveKeywordRule{Value: strings.TrimSpace(rule.Value), Keywords: keywords})
	}
	return cloned
}

func mergePTHiveMap(base, override map[string]string) {
	for key, value := range override {
		trimmedKey := strings.TrimSpace(key)
		if trimmedKey == "" {
			continue
		}
		base[trimmedKey] = strings.TrimSpace(value)
	}
}

// pthivePickMapValue 用标准值查字典：依次尝试完整值、小写完整值、去掉第一个前缀的短值。
// 参数/返回：table 为字典；standardValue 为 PTNexus 标准化值（如 medium.bluray）；命中返回站点取值与 true。
// 失败场景：standardValue 为空或未命中返回 "", false。
// 副作用：无。
func pthivePickMapValue(table map[string]string, standardValue string) (string, bool) {
	trimmed := strings.TrimSpace(standardValue)
	if trimmed == "" || len(table) == 0 {
		return "", false
	}
	candidates := []string{trimmed, strings.ToLower(trimmed)}
	if idx := strings.Index(trimmed, "."); idx > 0 && idx < len(trimmed)-1 {
		suffix := trimmed[idx+1:]
		candidates = append(candidates, suffix, strings.ToLower(suffix))
	}
	for _, key := range candidates {
		if value, ok := table[key]; ok {
			trimmedValue := strings.TrimSpace(value)
			if trimmedValue != "" {
				return trimmedValue, true
			}
		}
	}
	for key, value := range table {
		for _, candidate := range candidates {
			if strings.EqualFold(strings.TrimSpace(key), candidate) {
				if trimmedValue := strings.TrimSpace(value); trimmedValue != "" {
					return trimmedValue, true
				}
			}
		}
	}
	return "", false
}

// parsePTHiveTitle 从完整发布标题中拆出艺术家、作品名与年份。
// 期望标题形态：「Artist - Title (2024) [1080p Blu-ray H.264]」。
// 参数/返回：title 为发布主标题；返回 artist（可能为空）、work（作品名，至少为去技术后缀后的标题）、year（可能为空）。
// 失败场景：无（解析不到时对应返回空串）。
// 副作用：无。
func parsePTHiveTitle(title string) (artist, work, year string) {
	stripped := strings.TrimSpace(title)
	for {
		next := strings.TrimSpace(pthiveTrailingBracketPattern.ReplaceAllString(stripped, ""))
		if next == stripped {
			break
		}
		stripped = next
	}
	if m := pthiveYearParenPattern.FindStringSubmatch(stripped); len(m) >= 2 {
		year = m[1]
		stripped = strings.TrimSpace(pthiveYearParenPattern.ReplaceAllString(stripped, ""))
	}
	if year == "" {
		if m := pthiveYearPlainPattern.FindStringSubmatch(title); len(m) >= 2 {
			year = m[1]
		}
	}
	stripped = strings.Join(strings.Fields(stripped), " ")
	if idx := strings.Index(stripped, " - "); idx > 0 {
		artist = strings.TrimSpace(stripped[:idx])
		work = strings.TrimSpace(stripped[idx+3:])
	} else {
		work = stripped
	}
	return artist, work, year
}

func pthiveIsYear(value string) bool {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) != 4 {
		return false
	}
	n, err := strconv.Atoi(trimmed)
	return err == nil && n >= 1900 && n <= 2100
}

// resolvePTHiveArtist 解析站点必填的艺术家：标题解析优先，其次发布数据字段，最后默认兜底。
// 参数/返回：返回艺术家名称与来源说明（用于日志提示）。
// 失败场景：无。
// 副作用：无。
func resolvePTHiveArtist(input publisher.PublishInput, parsed string, cfg pthiveConfig) (string, string) {
	if trimmed := strings.TrimSpace(parsed); trimmed != "" {
		return trimmed, "标题解析"
	}
	if sourceParams, ok := input.UploadData["source_params"].(map[string]any); ok && sourceParams != nil {
		for _, key := range []string{"艺术家", "艺人", "歌手", "Artist", "artist", "演唱者"} {
			if value := strings.TrimSpace(toStringAny(sourceParams[key], "")); value != "" {
				return value, "source_params." + key
			}
		}
	}
	for _, key := range []string{"artist", "artists", "artist_name"} {
		for _, value := range parseFlexibleStringArray(input.UploadData[key]) {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed, "uploadData." + key
			}
		}
	}
	return firstNonEmpty(cfg.Defaults.Artist, pthiveDefaultConfig.Defaults.Artist), "默认兜底"
}

// resolvePTHiveCategory 解析视频区分类：标题关键词优先（站点把现场/音乐会/演唱会等拆成了独立分类），
// 再按 PTNexus 标准 type 映射，最后落默认分类。
// 参数/返回：返回分类 ID 与命中方式说明。
// 失败场景：无。
// 副作用：无。
func resolvePTHiveCategory(cfg pthiveConfig, title, standardType string) (string, string) {
	for _, rule := range cfg.CategoryKeywords {
		if strings.TrimSpace(rule.Value) == "" {
			continue
		}
		for _, keyword := range rule.Keywords {
			if pthiveKeywordMatch(title, keyword) {
				return strings.TrimSpace(rule.Value), fmt.Sprintf("标题关键词「%s」", strings.TrimSpace(keyword))
			}
		}
	}
	if value, ok := pthivePickMapValue(cfg.Category, standardType); ok {
		return value, fmt.Sprintf("标准类型 %s", standardType)
	}
	return firstNonEmpty(cfg.Defaults.Category, pthiveDefaultConfig.Defaults.Category), "默认兜底"
}

// pthiveKeywordMatch 判断标题是否命中关键词：中文按子串匹配，英文/数字关键词要求两侧不是字母数字（避免 Live 命中 Oliver）。
func pthiveKeywordMatch(title, keyword string) bool {
	trimmedKeyword := strings.TrimSpace(keyword)
	if trimmedKeyword == "" {
		return false
	}
	lowerTitle := strings.ToLower(title)
	lowerKeyword := strings.ToLower(trimmedKeyword)
	if pthiveContainsNonASCII(trimmedKeyword) {
		return strings.Contains(lowerTitle, lowerKeyword)
	}
	from := 0
	for {
		idx := strings.Index(lowerTitle[from:], lowerKeyword)
		if idx < 0 {
			return false
		}
		start := from + idx
		end := start + len(lowerKeyword)
		leftOK := start == 0 || !pthiveIsASCIIAlphaNum(lowerTitle[start-1])
		rightOK := end >= len(lowerTitle) || !pthiveIsASCIIAlphaNum(lowerTitle[end])
		if leftOK && rightOK {
			return true
		}
		from = start + 1
		if from >= len(lowerTitle) {
			return false
		}
	}
}

func pthiveContainsNonASCII(text string) bool {
	for _, r := range text {
		if r > 127 {
			return true
		}
	}
	return false
}

func pthiveIsASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// resolvePTHiveCover 取站点的海报(cover_url)：优先简介海报区的图片地址，其次 poster_url / cover_url。
func resolvePTHiveCover(uploadData map[string]any) string {
	poster := resolveUploadSection(uploadData, "poster")
	if urls := extractImageURLsFromText(poster); len(urls) > 0 {
		return urls[0]
	}
	if trimmed := strings.TrimSpace(poster); strings.HasPrefix(strings.ToLower(trimmed), "http") {
		return trimmed
	}
	for _, key := range []string{"poster_url", "cover_url"} {
		if value := strings.TrimSpace(toStringAny(uploadData[key], "")); value != "" {
			return value
		}
	}
	if resourceInfo, ok := uploadData["resource_info"].(map[string]any); ok && resourceInfo != nil {
		if value := strings.TrimSpace(toStringAny(resourceInfo["poster_url"], "")); value != "" {
			return value
		}
	}
	return ""
}

// resolvePTHiveShotURLs 取站点截图外链列表（shot_urls 一行一个）。
// 优先使用简介截图区的图片地址；无截图时回退 resource_info.screenshots。最多提交 10 张，避免表单过长。
func resolvePTHiveShotURLs(uploadData map[string]any) []string {
	urls := extractImageURLsFromText(resolveUploadSection(uploadData, "screenshots"))
	if len(urls) == 0 {
		if resourceInfo, ok := uploadData["resource_info"].(map[string]any); ok && resourceInfo != nil {
			urls = extractImageURLsFromText(toStringAny(resourceInfo["screenshots"], ""))
		}
	}
	if len(urls) > 10 {
		urls = urls[:10]
	}
	return urls
}

// resolvePTHiveChannels 从 MediaInfo 推断声道（站点仅接受 1.0 / 2.0 / 5.1 / 7.1）。
func resolvePTHiveChannels(mediaInfo string) string {
	if m := pthiveChannelLayoutPattern.FindStringSubmatch(mediaInfo); len(m) >= 2 {
		layout := strings.TrimSpace(m[1])
		switch layout {
		case "1.0", "2.0", "5.1", "7.1":
			return layout
		}
	}
	if m := pthiveChannelCountPattern.FindStringSubmatch(mediaInfo); len(m) >= 2 {
		switch strings.TrimSpace(m[1]) {
		case "1":
			return "1.0"
		case "2":
			return "2.0"
		case "6":
			return "5.1"
		case "8":
			return "7.1"
		}
	}
	return ""
}

// resolvePTHiveHDR 从标签与 MediaInfo 推断 HDR 取值（SDR / HDR10 / HDR10+ / HLG / DV）；无 HDR 线索时返回空（不提交）。
func resolvePTHiveHDR(tags map[string]struct{}, mediaInfo string) string {
	normalized := map[string]struct{}{}
	for tag := range tags {
		normalized[normalizePTHiveTag(tag)] = struct{}{}
	}
	hasTag := func(names ...string) bool {
		for _, name := range names {
			if _, ok := normalized[normalizePTHiveTag(name)]; ok {
				return true
			}
		}
		return false
	}
	lowerMedia := strings.ToLower(mediaInfo)
	switch {
	case hasTag("tag.DV", "tag.杜比", "DV", "杜比") || strings.Contains(lowerMedia, "dolby vision"):
		return "DV"
	case hasTag("tag.HDR10+", "HDR10+") || strings.Contains(lowerMedia, "hdr10+"):
		return "HDR10+"
	case hasTag("tag.HDR10", "HDR10") || strings.Contains(lowerMedia, "hdr10"):
		return "HDR10"
	case hasTag("tag.HLG", "HLG") || strings.Contains(lowerMedia, "hlg"):
		return "HLG"
	case hasTag("tag.HDR", "HDR"):
		return "HDR10"
	default:
		return ""
	}
}

// resolvePTHiveSubs 推断字幕形态（none / soft / hard / ext）。
// 优先标签明确语义：外挂字幕 → ext、内嵌/硬字幕 → hard；其次有中字标签或 MediaInfo 含 Text 字幕轨 → soft（内封）。
func resolvePTHiveSubs(cfg pthiveConfig, tags map[string]struct{}, mediaInfo string) string {
	normalized := map[string]struct{}{}
	for tag := range tags {
		normalized[normalizePTHiveTag(tag)] = struct{}{}
	}
	has := func(names ...string) bool {
		for _, name := range names {
			if _, ok := normalized[normalizePTHiveTag(name)]; ok {
				return true
			}
		}
		return false
	}
	switch {
	case has("tag.外挂字幕", "外挂字幕", "tag.外挂", "外挂"):
		return "ext"
	case has("tag.内嵌字幕", "内嵌字幕", "tag.内嵌", "内嵌", "tag.硬字幕", "硬字幕"):
		return "hard"
	case has("tag.中字", "中字") || pthiveTextTrackPattern.MatchString(mediaInfo):
		return "soft"
	}
	return firstNonEmpty(cfg.Defaults.VideoSubs, "none")
}

// resolvePTHiveDuration 从 MediaInfo 的 Duration 行解析视频时长，输出 H:MM:SS；解析不到返回空串（不提交）。
func resolvePTHiveDuration(mediaInfo string) string {
	m := pthiveDurationLinePattern.FindStringSubmatch(mediaInfo)
	if len(m) < 2 {
		return ""
	}
	raw := strings.TrimSpace(m[1])
	totalSeconds := 0
	if clock := pthiveDurationClockPattern.FindStringSubmatch(raw); len(clock) >= 4 {
		hours, _ := strconv.Atoi(clock[1])
		minutes, _ := strconv.Atoi(clock[2])
		seconds, _ := strconv.Atoi(clock[3])
		totalSeconds = hours*3600 + minutes*60 + seconds
	} else {
		hours, minutes, seconds := 0, 0, 0
		if h := pthiveDurationHourPattern.FindStringSubmatch(raw); len(h) >= 2 {
			hours, _ = strconv.Atoi(h[1])
		}
		if mi := pthiveDurationMinPattern.FindStringSubmatch(raw); len(mi) >= 2 {
			minutes, _ = strconv.Atoi(mi[1])
		}
		if s := pthiveDurationSecPattern.FindStringSubmatch(raw); len(s) >= 2 {
			seconds, _ = strconv.Atoi(s[1])
		}
		totalSeconds = hours*3600 + minutes*60 + seconds
	}
	if totalSeconds <= 0 {
		return ""
	}
	return fmt.Sprintf("%d:%02d:%02d", totalSeconds/3600, (totalSeconds%3600)/60, totalSeconds%60)
}

func normalizePTHiveTag(tag string) string {
	trimmed := strings.ToLower(strings.TrimSpace(tag))
	return strings.TrimPrefix(trimmed, "tag.")
}

func sortedTagList(tags map[string]struct{}) []string {
	list := make([]string, 0, len(tags))
	for tag := range tags {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			list = append(list, trimmed)
		}
	}
	sort.Strings(list)
	return list
}

// resolvePTHiveTagIDs 把发布数据的标签映射为站点 tags[5][] 的取值列表（去重、按数字升序）。
func resolvePTHiveTagIDs(cfg pthiveConfig, tags []string) []string {
	if len(tags) == 0 || len(cfg.Tags) == 0 {
		return nil
	}
	lookup := make(map[string]string, len(cfg.Tags))
	for key, value := range cfg.Tags {
		normalizedKey := normalizePTHiveTag(key)
		trimmedValue := strings.TrimSpace(value)
		if normalizedKey == "" || trimmedValue == "" {
			continue
		}
		lookup[normalizedKey] = trimmedValue
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		id, ok := lookup[normalizePTHiveTag(tag)]
		if !ok || id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		left, leftErr := strconv.Atoi(out[i])
		right, rightErr := strconv.Atoi(out[j])
		if leftErr == nil && rightErr == nil {
			return left < right
		}
		return out[i] < out[j]
	})
	return out
}
