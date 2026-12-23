package crossseed

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/pt-nexus/server/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func warningKeys(warnings []Warning) map[string]bool {
	result := make(map[string]bool, len(warnings))
	for _, warning := range warnings {
		result[warning.Key] = true
	}
	return result
}

const validWarningMediainfo = "General\nComplete name : /media/movie.mkv\nVideo\nDuration : 1 h 30 min\nWidth : 1920\nHeight : 1080\nAudio"

func baseWarningInput() WarningInput {
	return WarningInput{
		OriginalTitle: "Samui Song 2018 WEB-DL 1080p HEVC AAC-ZmWeb",
		DoubanLink:    "https://movie.douban.com/subject/123456/",
		Poster:        "[img]https://img.example/poster.jpg[/img]",
		Screenshots: strings.Join([]string{
			"https://img.example/1.jpg",
			"https://img.example/2.jpg",
			"https://img.example/3.jpg",
		}, "\n"),
		IntroBody: "◎片名 Samui Song\n◎产地 泰国\n◎简介 一段剧情。",
		Mediainfo: validWarningMediainfo,
		TitleComponents: []WarningTitleComponent{
			{Key: "年份", Value: "2018"},
			{Key: "分辨率", Value: "1080p"},
			{Key: "媒介", Value: "WEB-DL"},
			{Key: "视频编码", Value: "H.265"},
			{Key: "音频编码", Value: "AAC"},
			{Key: "制作组", Value: "ZmWeb"},
		},
		Type:       "category.movie",
		Medium:     "medium.webdl",
		VideoCodec: "video.h265",
		AudioCodec: "audio.aac",
		Resolution: "resolution.r1080p",
		Source:     "source.thailand",
		Tags:       []string{"tag.中字"},
	}
}

func TestBuildWarningsCleanSeedHasNoWarnings(t *testing.T) {
	warnings := BuildWarnings(baseWarningInput())
	if len(warnings) != 0 {
		t.Fatalf("完整资源不应有提醒，实际=%+v", warnings)
	}
}

func TestBuildWarningsResolutionCase(t *testing.T) {
	input := baseWarningInput()
	for i := range input.TitleComponents {
		if input.TitleComponents[i].Key == "分辨率" {
			input.TitleComponents[i].Value = "1080P"
		}
	}
	warnings := BuildWarnings(input)
	keys := warningKeys(warnings)
	if !keys["resolution-case-invalid"] {
		t.Fatalf("1080P 应提醒分辨率大小写，实际=%+v", warnings)
	}
	if keys["resolution-mismatch"] {
		t.Fatalf("1080P 与 r1080p 仅大小写差异，不应额外报不一致: %+v", warnings)
	}
	for _, warning := range warnings {
		if warning.Key == "resolution-case-invalid" {
			if !strings.Contains(warning.Message, "1080P") || !strings.Contains(warning.Message, "1080p") {
				t.Fatalf("提示文案应包含原值与建议值，实际=%q", warning.Message)
			}
		}
	}

	// 标题组件缺失分辨率时退回检查原始标题。
	fallback := baseWarningInput()
	fallback.OriginalTitle = "Samui Song 2018 WEB-DL 2160P HEVC AAC-ZmWeb"
	fallback.TitleComponents = []WarningTitleComponent{
		{Key: "年份", Value: "2018"},
		{Key: "视频编码", Value: "H.265"},
		{Key: "音频编码", Value: "AAC"},
	}
	fallback.Resolution = "resolution.r2160p"
	if !warningKeys(BuildWarnings(fallback))["resolution-case-invalid"] {
		t.Fatalf("原始标题里的 2160P 应提醒大小写")
	}

	// 4K / 2160p 写法不应误报。
	valid := baseWarningInput()
	valid.TitleComponents[1].Value = "2160p"
	valid.OriginalTitle = "Samui Song 2018 WEB-DL 2160p HEVC AAC-ZmWeb"
	valid.Resolution = "resolution.r2160p"
	if warningKeys(BuildWarnings(valid))["resolution-case-invalid"] {
		t.Fatalf("2160p 应视为合法写法")
	}
}

func TestBuildWarningsCoreRules(t *testing.T) {
	// 季集与电影类型冲突。
	input := baseWarningInput()
	input.TitleComponents = append(input.TitleComponents, WarningTitleComponent{Key: "季集", Value: "S01"})
	if !warningKeys(BuildWarnings(input))["season-episode-with-movie"] {
		t.Fatalf("电影带季集应提醒")
	}

	// 原始标题含中文。
	input = baseWarningInput()
	input.OriginalTitle = "苏梅之歌 2018 WEB-DL 1080p HEVC AAC-ZmWeb"
	if !warningKeys(BuildWarnings(input))["original-title-chinese"] {
		t.Fatalf("原始标题含中文应提醒")
	}

	// 剧集缺完结标记；带「分集」标签或「完结」标签不提醒。
	input = baseWarningInput()
	input.Type = "category.tv_series"
	input.Tags = []string{"tag.中字"}
	if !warningKeys(BuildWarnings(input))["tv-series-not-completed"] {
		t.Fatalf("剧集缺完结标记应提醒")
	}
	input.Tags = []string{"tag.完结"}
	if warningKeys(BuildWarnings(input))["tv-series-not-completed"] {
		t.Fatalf("带完结标签不应提醒")
	}
	input.Tags = []string{"tag.分集"}
	if warningKeys(BuildWarnings(input))["tv-series-not-completed"] {
		t.Fatalf("分集不应要求完结标记")
	}

	// 标题组件与标准参数编码不一致。
	input = baseWarningInput()
	input.AudioCodec = "audio.ac3"
	if !warningKeys(BuildWarnings(input))["audio-codec-mismatch"] {
		t.Fatalf("AAC 与 AC-3 应提醒音频编码不一致")
	}

	// 音频编码带声道/音轨数视为同义。
	input = baseWarningInput()
	input.TitleComponents[4].Value = "TrueHD 7.1 Atmos 4Audios"
	input.AudioCodec = "audio.truehdatmos"
	if warningKeys(BuildWarnings(input))["audio-codec-mismatch"] {
		t.Fatalf("TrueHD 7.1 Atmos 4Audios 与 audio.truehdatmos 应视为一致")
	}

	// 媒介兼容：Blu-ray Remux 配 medium.remux 合法；WEB-DL 配 medium.remux 冲突。
	input = baseWarningInput()
	input.TitleComponents[2].Value = "Blu-ray Remux"
	input.Medium = "medium.remux"
	if warningKeys(BuildWarnings(input))["medium-mismatch"] {
		t.Fatalf("Blu-ray Remux 与 medium.remux 应兼容")
	}
	input.Medium = "medium.webdl"
	if !warningKeys(BuildWarnings(input))["medium-mismatch"] {
		t.Fatalf("Blu-ray Remux 与 medium.webdl 应提醒不一致")
	}

	// 来源、年份、豆瓣、海报、截图、简介。
	input = baseWarningInput()
	input.Source = ""
	input.DoubanLink = ""
	input.Poster = ""
	input.Screenshots = "https://img.example/1.jpg"
	input.IntroBody = "【简介】\n一段剧情"
	input.TitleComponents = []WarningTitleComponent{
		{Key: "分辨率", Value: "1080p"},
		{Key: "媒介", Value: "WEB-DL"},
		{Key: "视频编码", Value: "H.265"},
		{Key: "音频编码", Value: "AAC"},
	}
	keys := warningKeys(BuildWarnings(input))
	for _, key := range []string{
		"source-empty",
		"year-empty",
		"douban-link-empty",
		"poster-empty",
		"screenshots-not-enough",
		"intro-body-format-invalid",
	} {
		if !keys[key] {
			t.Fatalf("缺少预期提醒 %s，实际=%v", key, keys)
		}
	}
}

func TestWarningRecordParseAndEncodeRoundTrip(t *testing.T) {
	record := map[string]any{
		"title":            "Samui Song 2018 WEB-DL 1080P HEVC AAC-ZmWeb",
		"douban_link":      "https://movie.douban.com/subject/1/",
		"poster":           "[img]https://img.example/p.jpg[/img]",
		"screenshots":      "a.jpg",
		"body":             "◎片名 X\n◎产地 中国\n◎简介 Y",
		"mediainfo":        validWarningMediainfo,
		"type":             "category.movie",
		"medium":           "medium.webdl",
		"video_codec":      "video.h265",
		"audio_codec":      "audio.aac",
		"resolution":       "resolution.r1080p",
		"source":           "source.china",
		"tags":             `["tag.中字"]`,
		"title_components": `[{"key":"年份","value":"2018"},{"key":"分辨率","value":"1080P"},{"key":"媒介","value":"WEB-DL"},{"key":"视频编码","value":"H.265"},{"key":"音频编码","value":"AAC"}]`,
	}
	warnings := BuildWarningsFromSeedRecord(record)
	keys := warningKeys(warnings)
	if !keys["resolution-case-invalid"] || !keys["screenshots-not-enough"] {
		t.Fatalf("应识别大小写与截图不足，实际=%+v", warnings)
	}
	encoded := EncodeWarnings(warnings)
	parsed := ParseWarningsJSON(encoded)
	if len(parsed) != len(warnings) {
		t.Fatalf("序列化往返后数量不一致: %d vs %d", len(parsed), len(warnings))
	}
	if EncodeWarnings(nil) != "" || len(ParseWarningsJSON("")) != 0 {
		t.Fatalf("空告警应编码为空串并解析为空切片")
	}
}

func newCrossSeedWarningTestDB(t *testing.T) (*gorm.DB, *CrossSeedService) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	stmts := []string{
		`CREATE TABLE seed_parameters (
			hash TEXT NOT NULL,
			torrent_id TEXT NOT NULL,
			site_name TEXT NOT NULL,
			nickname TEXT,
			name TEXT,
			title TEXT,
			subtitle TEXT,
			imdb_link TEXT,
			douban_link TEXT,
			tmdb_link TEXT,
			bangumi_link TEXT,
			type TEXT,
			medium TEXT,
			video_codec TEXT,
			audio_codec TEXT,
			resolution TEXT,
			team TEXT,
			official_site TEXT,
			source TEXT,
			tags TEXT,
			poster TEXT,
			screenshots TEXT,
			screenshot_review_status TEXT,
			statement TEXT,
			body TEXT,
			mediainfo TEXT,
			title_components TEXT,
			is_reviewed INTEGER NOT NULL DEFAULT 0,
			warning_count INTEGER NOT NULL DEFAULT 0,
			warnings_json TEXT,
			publish_at TEXT,
			last_publish_at TEXT,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE torrents (
			hash TEXT,
			name TEXT,
			save_path TEXT,
			downloader_id TEXT,
			state TEXT,
			last_seen TEXT,
			size INTEGER,
			seeders INTEGER,
			sites TEXT,
			is_hidden INTEGER
		)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("建表失败: %v", err)
		}
	}
	repo := repository.NewCrossSeedRepository(&repository.Store{DB: db, DBType: "sqlite"})
	return db, NewCrossSeedService(repo, nil)
}

func TestScanWarningsPersistsAndClearsAfterFix(t *testing.T) {
	db, svc := newCrossSeedWarningTestDB(t)
	components := `[{"key":"年份","value":"2018"},{"key":"分辨率","value":"1080p"},{"key":"媒介","value":"WEB-DL"},{"key":"视频编码","value":"H.265"},{"key":"音频编码","value":"AAC"}]`
	insert := `INSERT INTO seed_parameters (hash, torrent_id, site_name, nickname, name, title, douban_link, type, medium, video_codec, audio_codec, resolution, source, tags, poster, screenshots, body, mediainfo, title_components, is_reviewed)
		VALUES (?, ?, 'zmpt', 'zmpt', ?, ?, ?, 'category.movie', 'medium.webdl', 'video.h265', 'audio.aac', 'resolution.r1080p', 'source.thailand', '["tag.中字"]', ?, ?, ?, ?, ?, 1)`
	cleanPoster := "[img]https://img.example/p.jpg[/img]"
	cleanShots := "https://img.example/1.jpg\nhttps://img.example/2.jpg\nhttps://img.example/3.jpg"
	cleanBody := "◎片名 Samui Song\n◎产地 泰国\n◎简介 test"
	if err := db.Exec(insert, "h-clean", "1001", "Clean Movie 2018 1080p WEB-DL H.265 AAC-ZmWeb", "Clean Movie 2018 1080p WEB-DL H.265 AAC-ZmWeb", "https://movie.douban.com/subject/1/", cleanPoster, cleanShots, cleanBody, validWarningMediainfo, components).Error; err != nil {
		t.Fatalf("插入干净资源失败: %v", err)
	}
	if err := db.Exec(insert, "h-warn", "1002", "Warn Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb", "Warn Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb", "", "", "https://img.example/1.jpg", "【简介】bad", validWarningMediainfo, `[{"key":"年份","value":"2018"},{"key":"分辨率","value":"1080P"},{"key":"媒介","value":"WEB-DL"},{"key":"视频编码","value":"H.265"},{"key":"音频编码","value":"AAC"}]`).Error; err != nil {
		t.Fatalf("插入问题资源失败: %v", err)
	}
	// 扫描范围只覆盖「一种多站」当前 torrents 里的种子。
	for _, name := range []string{"Clean Movie 2018 1080p WEB-DL H.265 AAC-ZmWeb", "Warn Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb"} {
		if err := db.Exec(`INSERT INTO torrents (hash, name, state, is_hidden) VALUES (?, ?, 'seeding', 0)`, "t-"+name, name).Error; err != nil {
			t.Fatalf("插入当前种子失败: %v", err)
		}
	}

	result, status := svc.ScanWarnings()
	if status != 200 || result["success"] != true {
		t.Fatalf("扫描失败: status=%d result=%+v", status, result)
	}
	if result["scanned"] != 2 || result["warning_resources"] != 1 || result["updated"] != 1 {
		t.Fatalf("扫描统计不符: %+v", result)
	}

	var count int
	var warningsJSON string
	if err := db.Raw("SELECT warning_count, warnings_json FROM seed_parameters WHERE hash = 'h-warn'").Row().Scan(&count, &warningsJSON); err != nil {
		t.Fatalf("读取告警列失败: %v", err)
	}
	if count == 0 || len(ParseWarningsJSON(warningsJSON)) != count {
		t.Fatalf("告警落库不符: count=%d json=%s", count, warningsJSON)
	}

	// 再次扫描结果未变：不应重复写入。
	result, _ = svc.ScanWarnings()
	if result["updated"] != 0 {
		t.Fatalf("重复扫描不应再更新，实际=%+v", result)
	}

	// 列表按 has_warning=1 只返回有告警的资源，并带上告警明细。
	list, err := svc.QueryData(CrossSeedQueryParams{Page: 1, PageSize: 20, HasWarning: "1"})
	if err != nil {
		t.Fatalf("查询有告警资源失败: %v", err)
	}
	rows, _ := list["data"].([]map[string]any)
	if len(rows) != 1 || rows[0]["torrent_id"] != "1002" {
		t.Fatalf("has_warning 筛选结果不符: %+v", rows)
	}
	rowWarnings, _ := rows[0]["warnings"].([]Warning)
	if len(rowWarnings) != count || rows[0]["warning_count"] != count {
		t.Fatalf("列表告警明细不符: %+v", rows[0])
	}

	// 模拟编辑保存后不再有问题：告警清空，再扫描也不再计入警告资源。
	if err := db.Exec(`UPDATE seed_parameters SET title = ?, douban_link = ?, poster = ?, screenshots = ?, body = ?, mediainfo = ?, title_components = ?, warning_count = 0, warnings_json = '' WHERE hash = 'h-warn'`,
		"Warn Movie 2018 1080p WEB-DL H.265 AAC-ZmWeb", "https://movie.douban.com/subject/2/", cleanPoster, cleanShots, cleanBody, validWarningMediainfo, components).Error; err != nil {
		t.Fatalf("更新修复后的资源失败: %v", err)
	}
	result, status = svc.ScanWarnings()
	if status != 200 || result["warning_resources"] != 0 {
		t.Fatalf("修复后扫描应无警告资源: %+v", result)
	}
	list, err = svc.QueryData(CrossSeedQueryParams{Page: 1, PageSize: 20, HasWarning: "1"})
	if err != nil {
		t.Fatalf("修复后查询失败: %v", err)
	}
	rows, _ = list["data"].([]map[string]any)
	if len(rows) != 0 {
		t.Fatalf("修复后 has_warning 筛选应为空，实际=%+v", rows)
	}
}

// TestBuildWarningsIntroAllowsFullWidthSpaces 简介标准资料块（◎片　　名 / ◎产　　地 / ◎简　　介）
// 字段名之间常带全角空格（U+3000），不能误报「简介格式异常」。
func TestBuildWarningsIntroAllowsFullWidthSpaces(t *testing.T) {
	input := baseWarningInput()
	input.IntroBody = "◎译\u3000\u3000名\u3000不存在的罪人 / 维丽蒂\n" +
		"◎片\u3000\u3000名\u3000Verity\n" +
		"◎年\u3000\u3000代\u30002026\n" +
		"◎产\u3000\u3000地\u3000美国\n" +
		"◎简\u3000\u3000介\n\n一段剧情。"
	warnings := BuildWarnings(input)
	if keys := warningKeys(warnings); keys["intro-body-format-invalid"] {
		t.Fatalf("标准资料块带全角空格不应误报简介格式异常，实际=%+v", warnings)
	}

	// 真缺字段时仍要报。
	missing := baseWarningInput()
	missing.IntroBody = "【简介】只有一段普通剧情，没有标准资料块。"
	if keys := warningKeys(BuildWarnings(missing)); !keys["intro-body-format-invalid"] {
		t.Fatalf("非标准简介仍应提醒")
	}
}

// TestBuildWarningsDoubanLinkFallsBackToBody 结构化 douban_link 为空但正文带豆瓣链接时不应误报，
// 与编辑页自动从正文提取并填充豆瓣链接的行为一致；正文也没有才报警。
func TestBuildWarningsDoubanLinkFallsBackToBody(t *testing.T) {
	input := baseWarningInput()
	input.DoubanLink = ""
	input.IntroBody = "◎片\u3000\u3000名\u3000黑死病\n◎产\u3000\u3000地\u3000泰国\n◎豆瓣链接\u3000https://movie.douban.com/subject/26310146/\n◎简\u3000\u3000介\n\n一段剧情。"
	if keys := warningKeys(BuildWarnings(input)); keys["douban-link-empty"] {
		t.Fatalf("正文含豆瓣链接不应报豆瓣链接为空: %+v", BuildWarnings(input))
	}

	missing := baseWarningInput()
	missing.DoubanLink = ""
	if keys := warningKeys(BuildWarnings(missing)); !keys["douban-link-empty"] {
		t.Fatalf("字段和正文都没有豆瓣链接时应提醒")
	}
}

// TestBuildWarningsDoubanLinkVariants 正文里的豆瓣链接常写成省略 movie. 的简写
// （douban.com / www.douban.com / m.douban.com），也要识别为已填，并规范化为标准链接。
func TestBuildWarningsDoubanLinkVariants(t *testing.T) {
	cases := []string{
		"◎豆瓣链接\u3000https://douban.com/subject/35410431/",
		"◎豆瓣链接\u3000http://www.douban.com/subject/35410431/",
		"◎豆瓣链接\u3000https://m.douban.com/subject/35410431/",
	}
	for _, body := range cases {
		got := extractWarningDoubanLink(body)
		if got != "https://movie.douban.com/subject/35410431" {
			t.Fatalf("简写链接应规范化为标准链接，body=%q got=%q", body, got)
		}
		input := baseWarningInput()
		input.DoubanLink = ""
		input.IntroBody = body
		if keys := warningKeys(BuildWarnings(input)); keys["douban-link-empty"] {
			t.Fatalf("正文含简写豆瓣链接不应报空: %q", body)
		}
	}
	// 非豆瓣链接（IMDb、仿冒域名）不能误判。
	if got := extractWarningDoubanLink("◎IMDb链接 https://www.imdb.com/title/tt15614596 和 https://notdouban.com/subject/1"); got != "" {
		t.Fatalf("非豆瓣链接不应提取，got=%q", got)
	}
}

// TestBuildWarningsMediainfoFormat 校验 MediaInfo/BDInfo 格式异常或为空时给出「发布前提醒」。
func TestBuildWarningsMediainfoFormat(t *testing.T) {
	valid := baseWarningInput()
	if warningKeys(BuildWarnings(valid))["mediainfo-format-invalid"] {
		t.Fatalf("标准 MediaInfo 不应误报格式异常")
	}

	bdinfo := baseWarningInput()
	bdinfo.Mediainfo = "DISC INFO:/nDisc Title: Movie\nBDInfo: 0.7.9.2\nPLAYLIST REPORT:/nVIDEO:/nCodec: MPEG-4 AVC"
	if warningKeys(BuildWarnings(bdinfo))["mediainfo-format-invalid"] {
		t.Fatalf("标准 BDInfo 不应误报格式异常")
	}

	empty := baseWarningInput()
	empty.Mediainfo = ""
	warnings := BuildWarnings(empty)
	if !warningKeys(warnings)["mediainfo-format-invalid"] {
		t.Fatalf("MediaInfo 为空应提醒，实际=%+v", warnings)
	}
	for _, warning := range warnings {
		if warning.Key == "mediainfo-format-invalid" && !strings.Contains(warning.Message, "为空") {
			t.Fatalf("空值时提示应说明为空，实际=%q", warning.Message)
		}
	}

	plain := baseWarningInput()
	plain.Mediainfo = "这是一段随便写的文本，不是媒体信息"
	warnings = BuildWarnings(plain)
	if !warningKeys(warnings)["mediainfo-format-invalid"] {
		t.Fatalf("非媒体文本应提醒格式异常，实际=%+v", warnings)
	}
	for _, warning := range warnings {
		if warning.Key == "mediainfo-format-invalid" && !strings.Contains(warning.Message, "不是标准格式") {
			t.Fatalf("格式异常提示文案不符，实际=%q", warning.Message)
		}
	}

	garbage := baseWarningInput()
	garbage.Mediainfo = "General\nVideo\nAudio\n★★★"
	if !warningKeys(BuildWarnings(garbage))["mediainfo-format-invalid"] {
		t.Fatalf("含连续星星等装饰符号应提醒格式异常")
	}
}

// TestScanWarningsLimitsToCurrentTorrents 扫描只统计当前 torrents 里的种子：
// 隐藏 / state=不存在 / 已不在 torrents 里的历史资源不计入统计，残留旧告警会被清零。
func TestScanWarningsLimitsToCurrentTorrents(t *testing.T) {
	db, svc := newCrossSeedWarningTestDB(t)
	insert := `INSERT INTO seed_parameters (hash, torrent_id, site_name, nickname, name, title, douban_link, type, medium, video_codec, audio_codec, resolution, source, tags, poster, screenshots, body, mediainfo, title_components, is_reviewed)
		VALUES (?, ?, 'zmpt', 'zmpt', ?, ?, '', 'category.movie', 'medium.webdl', 'video.h265', 'audio.aac', 'resolution.r1080p', 'source.thailand', '["tag.中字"]', 'https://img.example/1.jpg', '', '【简介】bad', '', ?, 1)`

	names := map[string]string{
		"h-cur":    "Current Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb",
		"h-hidden": "Hidden Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb",
		"h-gone":   "Gone Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb",
		"h-state":  "Missing Movie 2018 1080P WEB-DL H.265 AAC-ZmWeb",
	}
	components := `[{"key":"年份","value":"2018"},{"key":"分辨率","value":"1080P"},{"key":"媒介","value":"WEB-DL"},{"key":"视频编码","value":"H.265"},{"key":"音频编码","value":"AAC"}]`
	torrentID := map[string]string{"h-cur": "2001", "h-hidden": "2002", "h-gone": "2003", "h-state": "2004"}
	for hash, name := range names {
		if err := db.Exec(insert, hash, torrentID[hash], name, name, components).Error; err != nil {
			t.Fatalf("插入资源 %s 失败: %v", hash, err)
		}
	}
	// 仅有 h-gone 带着旧告警，模拟改动前全表扫描留下的落库结果。
	if err := db.Exec(`UPDATE seed_parameters SET warning_count = 2, warnings_json = '[{"key":"old","label":"旧告警","message":"旧"}]' WHERE hash = 'h-gone'`).Error; err != nil {
		t.Fatalf("写入旧告警失败: %v", err)
	}

	torrents := []struct {
		hash, name, state string
		hidden            int
	}{
		{"t-cur", names["h-cur"], "seeding", 0},
		{"t-hidden", names["h-hidden"], "seeding", 1},
		{"t-state", names["h-state"], "不存在", 0},
	}
	for _, row := range torrents {
		if err := db.Exec(`INSERT INTO torrents (hash, name, state, is_hidden) VALUES (?, ?, ?, ?)`, row.hash, row.name, row.state, row.hidden).Error; err != nil {
			t.Fatalf("插入 torrents 失败: %v", err)
		}
	}

	result, status := svc.ScanWarnings()
	if status != 200 || result["success"] != true {
		t.Fatalf("扫描失败: status=%d result=%+v", status, result)
	}
	if result["scanned"] != 1 || result["warning_resources"] != 1 || result["updated"] != 1 || result["cleaned"] != 1 {
		t.Fatalf("扫描统计只应包含当前 torrents 种子并清掉范围外旧告警: %+v", result)
	}

	readWarning := func(hash string) (int, string) {
		var count int
		var raw string
		if err := db.Raw("SELECT warning_count, COALESCE(warnings_json, '') FROM seed_parameters WHERE hash = ?", hash).Row().Scan(&count, &raw); err != nil {
			t.Fatalf("读取 %s 告警列失败: %v", hash, err)
		}
		return count, raw
	}
	if count, raw := readWarning("h-cur"); count == 0 || len(ParseWarningsJSON(raw)) != count {
		t.Fatalf("当前种子的告警应正常落库: count=%d json=%s", count, raw)
	}
	for _, hash := range []string{"h-hidden", "h-gone", "h-state"} {
		if count, raw := readWarning(hash); count != 0 || raw != "" {
			t.Fatalf("范围外资源 %s 不应带告警: count=%d json=%s", hash, count, raw)
		}
	}

	// 范围未变再次扫描：无写入。
	result, _ = svc.ScanWarnings()
	if result["updated"] != 0 || result["cleaned"] != 0 {
		t.Fatalf("重复扫描不应再写入: %+v", result)
	}
}

// TestBuildWarningsDTSXColonAndChannels 校验「DTS:X 7.1」和「DTS:X」视为同一音频编码，不报不一致。
func TestBuildWarningsDTSXColonAndChannels(t *testing.T) {
	for _, titleValue := range []string{"DTS:X 7.1", "DTS:X 5.1", "DTS:X", "DTS-X", "DTSX 7.1"} {
		input := baseWarningInput()
		for i := range input.TitleComponents {
			if input.TitleComponents[i].Key == "音频编码" {
				input.TitleComponents[i].Value = titleValue
			}
		}
		input.AudioCodec = "audio.dtsx"
		if warningKeys(BuildWarnings(input))["audio-codec-mismatch"] {
			t.Errorf("标题组件「%s」与标准参数 audio.dtsx 不应报音频编码不一致", titleValue)
		}
	}

	// DTS 与 DTS:X 仍是不同音频编码，必须继续提醒。
	input := baseWarningInput()
	for i := range input.TitleComponents {
		if input.TitleComponents[i].Key == "音频编码" {
			input.TitleComponents[i].Value = "DTS 5.1"
		}
	}
	input.AudioCodec = "audio.dtsx"
	if !warningKeys(BuildWarnings(input))["audio-codec-mismatch"] {
		t.Fatal("DTS 5.1 与 audio.dtsx 应继续报音频编码不一致")
	}
}
