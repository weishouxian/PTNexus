package extract

import (
	"fmt"
	stdhtml "html"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

var (
	reTopTitle             = regexp.MustCompile(`(?is)<h1[^>]*id=["']top["'][^>]*>(.*?)</h1>`)
	rePageTitle            = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reNexusPageTitleQuoted = regexp.MustCompile(`(?is)^[^:]+::\s*(?:种子详情|種子詳情|torrent\s*details?)\s*["“](.+?)["”]\s*(?:-|—|–)\s*powered\s+by\s+nexusphp.*$`)
	reNexusPageTitlePlain  = regexp.MustCompile(`(?is)^[^:]+::\s*(?:种子详情|種子詳情|torrent\s*details?)\s*(.+?)\s*(?:-|—|–)\s*powered\s+by\s+nexusphp.*$`)
	reNexusPageTitlePrefix = regexp.MustCompile(`(?is)^[^:]+::\s*(?:种子详情|種子詳情|torrent\s*details?)\s*`)
	reNexusPageTitleSuffix = regexp.MustCompile(`(?is)\s*(?:-|—|–)\s*powered\s+by\s+nexusphp.*$`)
	reSubTitleRow          = regexp.MustCompile(`(?is)(?:副标题|副標題|subtitle)\s*[:：]\s*([^\n<]{2,200})`)
	reSubtitleByAby        = regexp.MustCompile(`(?i)\s*\|\s*aby\s+[^|]+$`)
	reSubtitleByBy         = regexp.MustCompile(`(?i)\s*\|\s*by\s+[^|]+$`)
	reSubtitleByA          = regexp.MustCompile(`(?i)\s*\|\s*a\s+[^|]+$`)
	reSubtitleToolID       = regexp.MustCompile(`(?i)\s*\|\s*(?:atu|dtu|pter)\s*$`)
	reQuoteBlock           = regexp.MustCompile(`(?is)\[quote\](.*?)\[/quote\]`)
	rePreBlock             = regexp.MustCompile(`(?is)<pre[^>]*>(.*?)</pre>`)
	// 注意：latin 分支必须用 \btags?\b，否则 TTG 这类把 release info 写进 <td>（TAGLiNE...）的页面
	// 会被 "TAG" 子串命中，随后把下一个 <td>（如「类型」值）当成标签。
	reTagsFieldRow   = regexp.MustCompile(`(?is)<td[^>]*>.*?(?:标签|標籤|\btags?\b|类别与标签|類別與標籤).*?</td>\s*<td[^>]*>(.*?)</td>`)
	reTeamFieldRow   = regexp.MustCompile(`(?is)<td[^>]*>.*?(?:制作组|製作組|团队|團隊|team).*?</td>\s*<td[^>]*>(.*?)</td>`)
	reTeamInline     = regexp.MustCompile(`(?is)(?:制作组|製作組|团队|團隊|team)\s*[:：]\s*([^\n<]{1,80})`)
	reCellSpan       = regexp.MustCompile(`(?is)<span[^>]*>(.*?)</span>`)
	reCellAnchor     = regexp.MustCompile(`(?is)<a[^>]*>(.*?)</a>`)
	reBBCodeTag      = regexp.MustCompile(`(?is)\[(?:/?(?:img|url|quote|b|i|u|color|size)[^\]]*)\]`)
	reManyNewlines   = regexp.MustCompile(`\n{3,}`)
	reLeadingBullets = regexp.MustCompile(`(?m)^\s*[-*]\s+`)
	reTitleBadgeHTML = regexp.MustCompile(`(?is)(?:\s*<(?:b|span|font)[^>]*>.*?</(?:b|span|font)>\s*|\s*<img[^>]*>\s*)+$`)
	// 标题尾部状态徽标（[免费]/[优惠]/[Free]…）：站点常见多个连续挂载，
	// 且渲染时偶尔会丢右括号（如「... Atmos-HDS [免费][优惠」），故右括号设为可选，
	// 由 cleanTopTitleText 循环逐个剥离。
	reTitleBadgeText         = regexp.MustCompile(`(?i)\s*\[[^\]]*(?:免费|优惠|折扣|促销|活动|限时|置顶|热门|推荐|通过|hot|free)[^\]]*\]?\s*$`)
	reTitleBadgeWord         = regexp.MustCompile(`(?i)\s*(?:免费|优惠|折扣|促销|活动|限时|置顶|热门|推荐|通过|hot|free)\s*$`)
	reTitleRemainingTimeText = regexp.MustCompile(`(?i)\s*(?:剩余时间|剩餘時間|remaining\s*time)\s*[:：].*$`)
	reTitleLimitedTimeText   = regexp.MustCompile(`(?i)\s*[（(]\s*限时[^）)]*[）)]\s*$`)
	// 标题前缀中文片名：形如「焦点Focus Blu-ray 2015 …」「流浪地球 The Wandering Earth 2019 …」。
	// 仅当中文段之后紧跟 ASCII 字母时才剥离，避免把「庆余年 2019 1080p」这类纯中文标题剥成半截。
	reLeadingChineseTitle = regexp.MustCompile(`(?s)^([\p{Han}·・]+)[\s\x{3000}]*([A-Za-z].*)$`)
	reQuotePrefix         = regexp.MustCompile(`(?im)^\s*(?:\[?(?:引用|quote)\]?\s*[:：]?\s*)`)
	reQuoteOpen           = regexp.MustCompile(`(?is)^\s*\[quote\]\s*`)
	reQuoteClose          = regexp.MustCompile(`(?is)\s*\[/quote\]\s*$`)
	reBoldOpen            = regexp.MustCompile(`(?is)^\s*\[b\]\s*`)
	reBoldClose           = regexp.MustCompile(`(?is)\s*\[/b\]\s*$`)
	reNestedQuoteIn       = regexp.MustCompile(`(?is)\[quote\]\s*\[quote\]`)
	reNestedQuoteOut      = regexp.MustCompile(`(?is)\[/quote\]\s*\[/quote\]`)
	reQuoteOrImage        = regexp.MustCompile(`(?is)\[quote\].*?\[/quote\]|\[img\].*?\[/img\]`)
	reByARDTU             = regexp.MustCompile(`(?i)\s*By ARDTU\s*`)
	reFontSizeCSS         = regexp.MustCompile(`(?i)^\s*([0-9]+(?:\.[0-9]+)?)\s*(px|pt)\s*$`)
	reRGBColorCSS         = regexp.MustCompile(`(?i)^\s*rgba?\(\s*([0-9]{1,3})\s*,\s*([0-9]{1,3})\s*,\s*([0-9]{1,3})(?:\s*,\s*([0-9.]+))?\s*\)\s*$`)
	// 详情页 HTML 往往会在 <br> 后面带源码换行与缩进（例如：<br>\n    ◎片名...）。
	// x/net/html 会把这些换行当作文本节点保留，导致 HTML→BBCode 时把单个 <br> 误变成空白行（\n\n）。
	// 这里在解析前清理 <br> 后面的源码换行，仅保留 <br> 语义本身。
	reBRFollowedBySourceNewline = regexp.MustCompile(`(?i)(<br\s*/?>)[ \t]*\n+[ \t]*`)
	reVideoSection              = regexp.MustCompile(`(?is)Video[\s\S]*?(?:\n\s*\n|$)`)
	reWidthPixels               = regexp.MustCompile(`(?i)\bwidth\s*:\s*(\d+)\s*(\d*)\s*pixels?`)
	reHeightPixels              = regexp.MustCompile(`(?i)\bheight\s*:\s*(\d+)\s*(\d*)\s*pixels?`)
	reResolutionSlash           = regexp.MustCompile(`(?i)\b(\d{3,5})\s*/\s*(\d{3,5})\b`)
	reResolutionX               = regexp.MustCompile(`(?i)\b(\d{3,5})\s*[xX]\s*(\d{3,5})\b`)
	reResolutionToken           = regexp.MustCompile(`(?i)\b(4320p|8k|2160p|4k|1080i|1080p|720p|480p)\b`)
	// BDInfo 的字幕/图形轨（Presentation Graphics、Text #1）恒为 1920x1080，
	// 用它反推视频宽高会把带杜比视界增强层的 4K 正片误判成 1080p，检索前先剔除这些行。
	reGraphicsTrackLine         = regexp.MustCompile(`(?im)^[ \t]*(?:presentation\s+graphics|text(?:\s*#\d+)?|subtitle\w*)\b[^\n]*$`)
	reMediaInfoGeneralAnchor    = regexp.MustCompile(`(?is)\bGeneral\s*(?:\r?\n|\s{2,})\s*Unique ID\b`)
	reMediaInfoSectionStartLine = regexp.MustCompile(`(?im)^\s*(General|Video|Audio|Text(?:\s*#\d+)?|Menu|Chapters)\s*$`)
	reBDInfoDiscAnchor          = regexp.MustCompile(`(?is)\bDISC INFO\b`)
	reBDInfoSectionStartLine    = regexp.MustCompile(`(?im)^\s*(DISC INFO|PLAYLIST REPORT|QUICK SUMMARY|FILES:|CHAPTERS:|DISC SIZE)\s*$`)
	reTVSeriesEpisodeToken      = regexp.MustCompile(`(?i)\bS\d{1,2}\s*E\d{1,3}\b|\bE[Pp]?(?:ISODE)?\s*0?\d{1,3}\b|第\s*\d{1,4}\s*[集话話期]\b`)
	reTVSeriesSeasonToken       = regexp.MustCompile(`(?i)\bSEASON\s*(?:\d{1,2}|[IVX]+)\b|\bS\d{1,2}\b`)
	reTVSeriesPackToken         = regexp.MustCompile(`(?i)\b(?:COMPLETE|全集|全季|全\d{1,4}集|PACK)\b`)
	reTVSeriesWordToken         = regexp.MustCompile(`(?i)\bTV[\s._-]*SERIES\b|\bTV[\s._-]*PACK\b|\bTV[\s._-]*EPISODE\b|剧集|电视剧`)
)

var movieIntroQuotePatterns = []*regexp.Regexp{
	regexp.MustCompile(`[◎❁]片　　名`),
	regexp.MustCompile(`[◎❁]译　　名`),
	regexp.MustCompile(`[◎❁]年　　代`),
	regexp.MustCompile(`[◎❁]产　　地`),
	regexp.MustCompile(`[◎❁]类　　别`),
	regexp.MustCompile(`[◎❁]语　　言`),
	regexp.MustCompile(`[◎❁]导　　演`),
	regexp.MustCompile(`[◎❁]主　　演`),
	regexp.MustCompile(`[◎❁]简　　介`),
	regexp.MustCompile(`[◎❁]演　　员`),
	regexp.MustCompile(`[◎❁]演  员`),
	regexp.MustCompile(`[◎❁]IMDB评分`),
	regexp.MustCompile(`[◎❁]IMDb评分`),
	regexp.MustCompile(`[◎❁]获奖情况`),
	regexp.MustCompile(`制片国家/地区`),
}

type reviewExtractedData struct {
	Title                    string
	Subtitle                 string
	Statement                string
	Poster                   string
	Body                     string
	Screens                  string
	Mediainfo                string
	RemovedARDTUDeclarations []string
	Tags                     []string
	Type                     string
	Medium                   string
	VideoCodec               string
	AudioCodec               string
	Resolution               string
	Team                     string
	Source                   string
	IMDbLink                 string
	DoubanLink               string
	TMDbLink                 string
}

func extractReviewDataFromHTML(pageHTML, fallbackTitle string) reviewExtractedData {
	return extractReviewDataFromHTMLWithSite(pageHTML, fallbackTitle, "")
}

func extractReviewDataFromHTMLWithSite(pageHTML, fallbackTitle string, siteCode string) reviewExtractedData {
	result := reviewExtractedData{}
	page := strings.TrimSpace(pageHTML)
	if page == "" {
		result.Title = strings.TrimSpace(fallbackTitle)
		return result
	}

	title := extractTopTitle(page)
	if title == "" {
		title = strings.TrimSpace(fallbackTitle)
	}
	result.Title = title

	result.Subtitle = extractSubtitle(page)
	descrHTML := extractElementInnerHTMLByID(page, "div", "kdescr")
	if strings.TrimSpace(descrHTML) == "" {
		descrHTML = extractElementInnerHTMLByID(page, "td", "kdescr")
	}
	// 剥掉站点模板注入的封面块：它与正文海报是同一张图，却会抢走海报锚点位置，
	// 导致紧随其后的引用声明被误判成正文（详见 stripTemplateCoverFromDescr）。
	var templateCoverURL string
	descrHTML, templateCoverURL = stripTemplateCoverFromDescr(descrHTML)

	descrBBCode := htmlToBBCode(descrHTML)
	extraStatementBBCode := extractExtraTextBBCode(page)
	statement, poster, body, screens, mediainfo, statementTags, ardtuDeclarations := extractDescriptionSections(descrHTML, descrBBCode, extraStatementBBCode)
	result.Statement = statement
	result.Poster = poster
	// 封面块已剥离：正文里没有海报时用被剥的封面图兜底，避免海报字段丢失。
	if strings.TrimSpace(result.Poster) == "" && templateCoverURL != "" {
		result.Poster = "[img]" + templateCoverURL + "[/img]"
	}
	result.Screens = screens
	if strings.TrimSpace(mediainfo) == "" {
		mediainfo = extractMediaInfoFallbackFromPage(page)
	}
	result.Mediainfo = mediainfo
	result.Body = body
	result.RemovedARDTUDeclarations = ardtuDeclarations

	if imdb := normalizeExternalLink(reIMDbLink.FindString(page+"\n"+descrBBCode), reIMDbLink); imdb != "" {
		result.IMDbLink = imdb
	}
	if douban := normalizeExternalLink(reDoubanLink.FindString(page+"\n"+descrBBCode), reDoubanLink); douban != "" {
		result.DoubanLink = douban
	}
	if tmdb := normalizeExternalLink(reTMDbLink.FindString(page+"\n"+descrBBCode), reTMDbLink); tmdb != "" {
		result.TMDbLink = tmdb
	}
	// 部分站点只在简介正文里给出外链（详情页其它区域没有），按页抽取会拿不到，
	// 这里用已解析出的简介正文兜底补一次；仅填空缺，不覆盖上面已抽取到的链接。
	fillExternalLinkFromBody(&result)

	basicInfo := extractMappedBasicInfoFromPage(page, siteCode)
	inferred := inferStandardizedValues(result.Title, result.Mediainfo, result.Body)
	result.Medium = inferred["medium"]
	result.VideoCodec = inferred["video_codec"]
	result.AudioCodec = inferred["audio_codec"]
	result.Resolution = inferred["resolution"]
	result.Team = inferred["team"]
	result.Type = strings.TrimSpace(basicInfo.Standard["type"])
	// 简介正文「类别」行写“纪录/纪录片”时，类型强制对齐纪录片，
	// 优先于站点页面「类型」字段（该字段常缺项，或把纪录片填成电影/剧集）。
	if categoryType := InferTypeFromDescriptionCategory(result.Body); categoryType != "" {
		result.Type = categoryType
	}

	applyFallbackBasicInfo(&result, basicInfo.Standard)
	if teamFromPage := extractTeamFromPage(page); teamFromPage != "" &&
		(strings.TrimSpace(result.Team) == "" || strings.TrimSpace(result.Team) == "team.other") {
		teamKey := normalizeTeamKey(teamFromPage)
		if teamKey != "" && teamKey != "team.other" {
			result.Team = teamKey
		}
	}
	// 产地以简介“产地/国家/地区”行为准（inferStandardizedValues 已按该口径推断）。
	// 简介推断不出可识别产地时，保留 applyFallbackBasicInfo 写入的站点页面地区字段，
	// 最后才兜底 source.other；不能再无条件覆盖，否则站点自带地区字段永远失效。
	if inferredSource := strings.TrimSpace(inferred["source"]); inferredSource != "" && !strings.EqualFold(inferredSource, "source.other") {
		result.Source = inferredSource
	} else if strings.TrimSpace(result.Source) == "" {
		result.Source = "source.other"
	}
	mergedExtraTags := append([]string{}, statementTags...)
	mergedExtraTags = append(mergedExtraTags, extractTagsFromPage(page)...)
	// 源站类型写着短剧：类型已归到电视剧，这里补一条「短剧」原始标签，
	// 后续标准化为 tag.短剧（标签是否落到目标站由站点 tag 映射决定）。
	if basicInfo.Playlet {
		mergedExtraTags = append(mergedExtraTags, "短剧")
	}
	result.Tags = mergeExplicitSourceTags(mergedExtraTags)

	return result
}

// fillExternalLinkFromBody 用简介正文兜底补全缺失的豆瓣/IMDb/TMDb 链接。
// 参数/返回：result 为已抽取的评审数据，原地补全三个外链字段。
// 失败场景：正文为空或正文内没有对应链接时保持原值（不写入空值）。
// 副作用：原地修改 result 的 DoubanLink/IMDbLink/TMDbLink。
func fillExternalLinkFromBody(result *reviewExtractedData) {
	if result == nil {
		return
	}
	body := strings.TrimSpace(result.Body)
	if body == "" {
		return
	}
	if strings.TrimSpace(result.DoubanLink) == "" {
		result.DoubanLink = normalizeExternalLink(reDoubanLink.FindString(body), reDoubanLink)
	}
	if strings.TrimSpace(result.IMDbLink) == "" {
		result.IMDbLink = normalizeExternalLink(reIMDbLink.FindString(body), reIMDbLink)
	}
	if strings.TrimSpace(result.TMDbLink) == "" {
		result.TMDbLink = normalizeExternalLink(reTMDbLink.FindString(body), reTMDbLink)
	}
}

func applyFallbackBasicInfo(result *reviewExtractedData, values map[string]string) {
	if result == nil || len(values) == 0 {
		return
	}
	if value := strings.TrimSpace(values["medium"]); value != "" &&
		shouldUseFallbackBasicInfo(result.Medium, "medium.other") {
		result.Medium = value
	}
	if value := strings.TrimSpace(values["video_codec"]); value != "" &&
		shouldUseFallbackBasicInfo(result.VideoCodec, "video.other") {
		result.VideoCodec = value
	}
	if value := strings.TrimSpace(values["audio_codec"]); value != "" &&
		shouldUseFallbackBasicInfo(result.AudioCodec, "audio.other") {
		result.AudioCodec = value
	}
	if value := strings.TrimSpace(values["resolution"]); value != "" &&
		shouldUseFallbackBasicInfo(result.Resolution, "resolution.other") {
		result.Resolution = value
	}
	if value := strings.TrimSpace(values["team"]); value != "" &&
		shouldUseFallbackBasicInfo(result.Team, "team.other") {
		result.Team = value
	}
	if value := strings.TrimSpace(values["source"]); value != "" &&
		shouldUseFallbackBasicInfo(result.Source, "source.other") {
		result.Source = value
	}
}

func shouldUseFallbackBasicInfo(current string, fallbackValues ...string) bool {
	trimmed := strings.TrimSpace(current)
	if trimmed == "" {
		return true
	}
	for _, fallback := range fallbackValues {
		if strings.EqualFold(trimmed, strings.TrimSpace(fallback)) {
			return true
		}
	}
	return false
}

// mergeExplicitSourceTags 合并“显式来源”的标签：声明类标签（tag.*）与页面标签字段（原始文本）。
// 约束：不在这里做关键词推断/降级（例如不把 HDR10+ 变成 HDR），只做 trim/去重/保序。
func mergeExplicitSourceTags(items []string) []string {
	result := make([]string, 0, len(items))
	for _, raw := range items {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if len(tag) >= 4 && strings.EqualFold(tag[:4], "tag.") {
			rest := strings.TrimSpace(tag[4:])
			if rest == "" {
				continue
			}
			tag = "tag." + rest
		}
		result = appendUniqueString(result, tag)
	}
	return result
}

type quoteBlock struct {
	Full  string
	Inner string
	Start int
}

func extractDescriptionSections(descrHTML, descrBBCode, extraStatementBBCode string) (string, string, string, string, string, []string, []string) {
	normalizedBBCode := normalizeNestedQuoteBlocks(stripOuterBoldBlocks(strings.TrimSpace(descrBBCode)))
	extraStatementBBCode = normalizeNestedQuoteBlocks(stripOuterBoldBlocks(strings.TrimSpace(normalizeExtraTextBBCode(extraStatementBBCode))))
	statementTags := detectStatementTags(strings.TrimSpace(normalizedBBCode + "\n" + extraStatementBBCode))
	useDescrStatement := strings.TrimSpace(extraStatementBBCode) == ""

	poster, screens := splitPosterAndScreenshots(normalizedBBCode)
	quoteBlocks := extractQuoteBlocks(normalizedBBCode)
	posterIndex := findPosterIndexInBBCode(normalizedBBCode)
	beforePoster, afterPoster := splitQuotesByPoster(quoteBlocks, posterIndex)

	finalStatementQuotes := make([]string, 0, len(beforePoster))
	ardtuDeclarations := make([]string, 0, 8)
	quotesForBody := make([]string, 0, len(afterPoster))
	mediainfoFromQuote := ""
	foundMediainfoInQuote := false

	for _, block := range beforePoster {
		quoteFull := strings.TrimSpace(block.Full)
		if quoteFull == "" {
			continue
		}
		quoteText := cleanQuoteInnerText(block.Inner)
		if quoteText == "" {
			continue
		}

		isMediainfo := isLikelyMediaInfoText(quoteText)
		isBDInfo := isLikelyBDInfoText(quoteText)
		isReleaseInfoStyle := isReleaseInfoStyleQuote(quoteText)
		if !foundMediainfoInQuote && (isMediainfo || isBDInfo || isReleaseInfoStyle) {
			preserved := cleanQuoteInnerTextPreserveSpacing(block.Inner)
			if preserved == "" {
				preserved = quoteText
			}
			mediainfoFromQuote = preserved
			foundMediainfoInQuote = true
			continue
		}

		if isUnwantedPatternQuote(quoteText) || isTechnicalParamsQuote(quoteText) {
			ardtuDeclarations = appendUniqueString(ardtuDeclarations, quoteText)
			continue
		}

		isArdtuAutoPublish := strings.Contains(quoteFull, "ARDTU工具自动发布")
		isDisclaimer := strings.Contains(quoteFull, "郑重声明：")
		isCswebDisclaimer := strings.Contains(quoteFull, "财神CSWEB提供的所有资源均是在网上搜集且由用户上传")
		isByArdtuGroupInfo := strings.Contains(quoteFull, "By ARDTU") && strings.Contains(quoteFull, "官组作品")
		hasAtuToolSignature := strings.Contains(quoteFull, "| A | By ATU")

		if isArdtuAutoPublish || isDisclaimer || isCswebDisclaimer || hasAtuToolSignature {
			ardtuDeclarations = appendUniqueString(ardtuDeclarations, quoteText)
			continue
		}

		if isByArdtuGroupInfo {
			filteredQuote := strings.TrimSpace(reByARDTU.ReplaceAllString(quoteFull, " "))
			if normalized := normalizeQuoteBlockForOutput(filteredQuote); normalized != "" {
				finalStatementQuotes = append(finalStatementQuotes, normalized)
			}
			continue
		}

		if strings.Contains(quoteFull, "ARDTU") {
			ardtuDeclarations = appendUniqueString(ardtuDeclarations, quoteText)
			continue
		}

		if useDescrStatement {
			if normalized := normalizeQuoteBlockForOutput(quoteFull); normalized != "" {
				finalStatementQuotes = append(finalStatementQuotes, normalized)
			}
		}
	}

	for _, block := range afterPoster {
		quoteFull := strings.TrimSpace(block.Full)
		if quoteFull == "" {
			continue
		}
		quoteText := cleanQuoteInnerText(block.Inner)
		if quoteText == "" {
			continue
		}

		isMediainfo := isLikelyMediaInfoText(quoteText)
		isBDInfo := isLikelyBDInfoText(quoteText)
		isReleaseInfoStyle := isReleaseInfoStyleQuote(quoteText)
		isTechnical := isTechnicalParamsQuote(quoteText)
		isUnwanted := isUnwantedPatternQuote(quoteText)

		if isMediainfo || isBDInfo || isReleaseInfoStyle {
			if !foundMediainfoInQuote {
				preserved := cleanQuoteInnerTextPreserveSpacing(block.Inner)
				if preserved == "" {
					preserved = quoteText
				}
				mediainfoFromQuote = preserved
				foundMediainfoInQuote = true
			}
			continue
		}
		if isTechnical || isUnwanted {
			ardtuDeclarations = appendUniqueString(ardtuDeclarations, quoteText)
			continue
		}

		if normalized := normalizeQuoteBlockForOutput(quoteFull); normalized != "" {
			quotesForBody = append(quotesForBody, normalized)
		}
	}

	statement := strings.TrimSpace(strings.Join(finalStatementQuotes, "\n"))
	if statement != "" {
		statement = strings.TrimSpace(reManyNewlines.ReplaceAllString(statement, "\n\n"))
	}
	if !useDescrStatement {
		statement = buildStatementFromExtraBBCode(extraStatementBBCode)
	}

	body := buildBodyFromQuoteFlow(normalizedBBCode, quotesForBody)
	if useDescrStatement && statement != "" {
		body = removeStatementResidueFromBody(body, statement)
	}
	for _, declaration := range ardtuDeclarations {
		trimmed := strings.TrimSpace(declaration)
		if trimmed == "" {
			continue
		}
		body = strings.ReplaceAll(body, trimmed, "")
	}
	body = strings.TrimSpace(reManyNewlines.ReplaceAllString(strings.TrimSpace(body), "\n\n"))
	body = collapseLineBreaks(body, 1)

	mediainfo := extractMediaInfoFromDetail(descrHTML, "")
	if mediainfo == "" && strings.TrimSpace(mediainfoFromQuote) != "" {
		mediainfo = strings.TrimSpace(mediainfoFromQuote)
	}

	// 声明输出前统一剥离链接（源站声明常带原盘/DIY 出处链接），保留其可见文字；
	// 正文（body）不清洗，外链抽取仍依赖正文里的豆瓣/IMDb/TMDb 链接。
	statement = stripStatementLinks(statement)

	return statement, poster, body, screens, mediainfo, statementTags, ardtuDeclarations
}

func extractExtraTextBBCode(pageHTML string) string {
	page := strings.TrimSpace(pageHTML)
	if page == "" {
		return ""
	}
	for _, tag := range []string{"div", "textarea", "pre"} {
		inner := extractElementInnerHTMLByID(page, tag, "torrent-extra-text-bbcode")
		if strings.TrimSpace(inner) == "" {
			continue
		}
		clean := strings.TrimSpace(normalizeExtraTextBBCode(inner))
		if clean != "" {
			return clean
		}
	}
	return ""
}

func normalizeExtraTextBBCode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "\r\n", "\n")
	trimmed = strings.ReplaceAll(trimmed, "\r", "\n")
	trimmed = reBreakLineTag.ReplaceAllString(trimmed, "\n")
	trimmed = reAnyHTMLTag.ReplaceAllString(trimmed, "")
	trimmed = stdhtml.UnescapeString(trimmed)
	trimmed = strings.ReplaceAll(trimmed, "\u00a0", " ")
	return strings.TrimSpace(trimmed)
}

func buildStatementFromExtraBBCode(extraStatementBBCode string) string {
	trimmed := strings.TrimSpace(extraStatementBBCode)
	if trimmed == "" {
		return ""
	}

	if !strings.Contains(strings.ToLower(trimmed), "[quote]") {
		trimmed = "[quote]" + trimmed + "[/quote]"
	}
	trimmed = normalizeNestedQuoteBlocks(trimmed)
	blocks := extractQuoteBlocks(trimmed)
	if len(blocks) == 0 {
		return ""
	}

	finalStatementQuotes := make([]string, 0, len(blocks))
	for _, block := range blocks {
		quoteFull := strings.TrimSpace(block.Full)
		if quoteFull == "" {
			continue
		}
		quoteText := cleanQuoteInnerText(block.Inner)
		if quoteText == "" {
			continue
		}

		if isUnwantedPatternQuote(quoteText) || isTechnicalParamsQuote(quoteText) {
			continue
		}

		isArdtuAutoPublish := strings.Contains(quoteFull, "ARDTU工具自动发布")
		isDisclaimer := strings.Contains(quoteFull, "郑重声明：")
		isCswebDisclaimer := strings.Contains(quoteFull, "财神CSWEB提供的所有资源均是在网上搜集且由用户上传")
		isByArdtuGroupInfo := strings.Contains(quoteFull, "By ARDTU") && strings.Contains(quoteFull, "官组作品")
		hasAtuToolSignature := strings.Contains(quoteFull, "| A | By ATU")
		if isArdtuAutoPublish || isDisclaimer || isCswebDisclaimer || hasAtuToolSignature {
			continue
		}
		if strings.Contains(quoteFull, "ARDTU") {
			continue
		}

		if isByArdtuGroupInfo {
			filteredQuote := strings.TrimSpace(reByARDTU.ReplaceAllString(quoteFull, " "))
			if normalized := normalizeQuoteBlockForOutput(filteredQuote); normalized != "" {
				finalStatementQuotes = append(finalStatementQuotes, normalized)
			}
			continue
		}

		if normalized := normalizeQuoteBlockForOutput(quoteFull); normalized != "" {
			finalStatementQuotes = append(finalStatementQuotes, normalized)
		}
	}

	statement := strings.TrimSpace(strings.Join(finalStatementQuotes, "\n"))
	if statement == "" {
		return ""
	}
	return stripStatementLinks(strings.TrimSpace(reManyNewlines.ReplaceAllString(statement, "\n\n")))
}

// 声明（statement）链接清理相关正则。
// 源站声明常把「原盘/DIY 出处」「站内原盘」「群组/站点地址」写成 BBCode 链接
// （[url=https://…/details.php?id=…]文字[/url]）或直接写成纯文本网址，转种到目标站后
// 这类内容属于源站/外站引流信息，声明中一律不留：
// 带可见文字的链接标签只保留文字，其余链接（纯链接标签、裸网址）整段删除。
var (
	// reStatementURLTagged 匹配带参链接标签对；内容上限 600 字节，避免源站漏写 [/url] 时跨段吞掉后文。
	reStatementURLTagged = regexp.MustCompile(`(?is)\[url=[^\]]*\](.{0,600}?)\[/url\]`)
	// reStatementURLBare 匹配无参链接标签对（[url]https://…[/url]）。
	reStatementURLBare = regexp.MustCompile(`(?is)\[url\](.{0,600}?)\[/url\]`)
	// reStatementURLDanglingOpen / Close 兜底清理不配对的孤立 url 标签（源站 BBCode 本身写坏时会出现）。
	// 开启标签后紧跟的裸链接一并删除，闭合标签直接删除。
	reStatementURLDanglingOpen  = regexp.MustCompile(`(?is)\[url[^\]]*\]\s*(?:https?://\S+)?`)
	reStatementURLDanglingClose = regexp.MustCompile(`(?is)\s*\[/url\]`)
	// reStatementBareURL 判断链接标签内的可见文字本身是否就是链接。
	reStatementBareURL = regexp.MustCompile(`(?i)^https?://\S+$`)
	// reStatementImgBlock 用于在清理裸网址前把图片块（官组 logo 等）摘出来保护，图片地址不能被误删。
	reStatementImgBlock = regexp.MustCompile(`(?is)\[img\][^\[\]]*?\[/img\]`)
	// 纯文本网址（无任何 BBCode 包裹）同样不允许出现在声明里。
	reStatementSchemeURL = regexp.MustCompile(`(?i)https?://[^\s\[\]<>"']+`)
	reStatementWWWURL    = regexp.MustCompile(`(?i)\bwww\.[^\s\[\]<>"']+`)
	// reStatementBareDomain 匹配无协议的裸域名（pt.example.com、hdsky.me/details.php?id=1）。
	// 只在小写 TLD 时命中：发布组名/资源名里的 2160p.WEB、x265.RARBG 等大写形式不会被误删。
	reStatementBareDomain = regexp.MustCompile(`\b[A-Za-z0-9][A-Za-z0-9-]*(?:\.[A-Za-z0-9-]+)*\.(?:com|net|org|me|cc|top|info|cn|tv|xyz|io|link|site|online|club|vip|pw|us|uk|de|fr|ru|jp|kr|hk|tw|sg|eu|it|nl|pl|se|ca|au|br|mx)(?:/[^\s\[\]<>"']*)?`)
	// reStatementExtraSpaces 删除网址后压缩行内残留的多余空格。
	reStatementExtraSpaces = regexp.MustCompile(`[ \t]{2,}`)
)

// stripStatementLinks 剥离声明文本中的链接与纯文本网址，链接标签仅保留其可见文字。
// 参数/返回：text 为声明 BBCode；返回清理后的声明（未含链接时原样返回，空输入原样返回）。
// 失败场景：无失败场景。
func stripStatementLinks(text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	out := stripStatementURLLabeledBlocks(text, reStatementURLTagged)
	out = stripStatementURLLabeledBlocks(out, reStatementURLBare)
	out = reStatementURLDanglingOpen.ReplaceAllString(out, "")
	out = reStatementURLDanglingClose.ReplaceAllString(out, "")
	out = stripStatementBareURLs(out)
	return strings.TrimSpace(out)
}

// stripStatementURLLabeledBlocks 把「链接标签对」替换为其内部可见文字；文字为空或文字本身就是链接时整段删除。
func stripStatementURLLabeledBlocks(text string, pattern *regexp.Regexp) string {
	return pattern.ReplaceAllStringFunc(text, func(match string) string {
		sub := pattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		label := strings.TrimSpace(sub[1])
		if label == "" || reStatementBareURL.MatchString(label) {
			return ""
		}
		return label
	})
}

// stripStatementBareURLs 删除声明中的纯文本网址（无 BBCode 标签包裹的裸链接）。
// 规则：整行只由网址构成时连该行一起删除；行内还有其它文字时只删网址本身，并压缩删除后残留的多余空格。
// 说明：[img]…[/img] 内的图片地址先摘出来保护，官组 logo 等图片不受影响。
func stripStatementBareURLs(text string) string {
	if text == "" {
		return text
	}
	images := reStatementImgBlock.FindAllString(text, -1)
	protected := text
	for idx, img := range images {
		protected = strings.Replace(protected, img, statementImgPlaceholder(idx), 1)
	}

	lines := strings.Split(protected, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			out = append(out, line)
			continue
		}
		cleaned := reStatementSchemeURL.ReplaceAllString(line, "")
		cleaned = reStatementWWWURL.ReplaceAllString(cleaned, "")
		cleaned = reStatementBareDomain.ReplaceAllString(cleaned, "")
		if cleaned == line {
			out = append(out, line)
			continue
		}
		cleaned = strings.TrimRight(reStatementExtraSpaces.ReplaceAllString(cleaned, " "), " \t")
		if strings.TrimSpace(cleaned) == "" {
			continue
		}
		out = append(out, cleaned)
	}
	joined := reManyNewlines.ReplaceAllString(strings.Join(out, "\n"), "\n\n")
	for idx, img := range images {
		joined = strings.Replace(joined, statementImgPlaceholder(idx), img, 1)
	}
	return joined
}

// statementImgPlaceholder 生成裸网址清理期间使用的图片占位符（不含可能被网址正则命中的字符）。
func statementImgPlaceholder(idx int) string {
	return "\x00" + strconv.Itoa(idx) + "\x00"
}

func normalizeNestedQuoteBlocks(bbcode string) string {
	normalized := strings.TrimSpace(bbcode)
	if normalized == "" {
		return ""
	}

	for {
		next := reNestedQuoteIn.ReplaceAllString(normalized, "[quote]")
		next = reNestedQuoteOut.ReplaceAllString(next, "[/quote]")
		if next == normalized {
			return strings.TrimSpace(next)
		}
		normalized = next
	}
}

func stripOuterBoldBlocks(bbcode string) string {
	trimmed := strings.TrimSpace(bbcode)
	if trimmed == "" {
		return ""
	}

	for hasWholeOuterBBCodePair(trimmed, "[b]", "[/b]") {
		inner := reBoldOpen.ReplaceAllString(trimmed, "")
		inner = reBoldClose.ReplaceAllString(inner, "")
		inner = strings.TrimSpace(inner)
		if inner == "" || inner == trimmed {
			break
		}
		trimmed = inner
	}
	return trimmed
}

func hasWholeOuterBBCodePair(text string, openTag string, closeTag string) bool {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	open := strings.ToLower(openTag)
	close := strings.ToLower(closeTag)
	if !strings.HasPrefix(lower, open) || !strings.HasSuffix(lower, close) {
		return false
	}

	depth := 0
	for pos := 0; pos < len(trimmed); {
		remaining := strings.ToLower(trimmed[pos:])
		switch {
		case strings.HasPrefix(remaining, open):
			depth++
			pos += len(open)
			continue
		case strings.HasPrefix(remaining, close):
			depth--
			pos += len(close)
			if depth < 0 {
				return false
			}
			if depth == 0 && strings.TrimSpace(trimmed[pos:]) != "" {
				return false
			}
			continue
		default:
			pos++
		}
	}
	return depth == 0
}

func detectStatementTags(_ string) []string {
	// 对齐 Python：不再从声明文本推断“禁转/限转/分集”标签。
	// 受限标签仅允许来自页面标签字段或站点特殊提取器（如种子列表显式标签）。
	return []string{}
}

func extractQuoteBlocks(bbcode string) []quoteBlock {
	if strings.TrimSpace(bbcode) == "" {
		return []quoteBlock{}
	}
	indexes := reQuoteBlock.FindAllStringSubmatchIndex(bbcode, -1)
	blocks := make([]quoteBlock, 0, len(indexes))
	for _, idx := range indexes {
		if len(idx) < 4 {
			continue
		}
		full := strings.TrimSpace(bbcode[idx[0]:idx[1]])
		inner := strings.TrimSpace(bbcode[idx[2]:idx[3]])
		if full == "" {
			continue
		}
		blocks = append(blocks, quoteBlock{
			Full:  full,
			Inner: inner,
			Start: idx[0],
		})
	}
	return blocks
}

func findPosterIndexInBBCode(bbcode string) int {
	images := extractImageURLsFromText(bbcode)
	if len(images) == 0 {
		return -1
	}
	first := strings.TrimSpace(images[0])
	if first == "" {
		return -1
	}
	return strings.Index(bbcode, first)
}

func splitQuotesByPoster(blocks []quoteBlock, posterIndex int) ([]quoteBlock, []quoteBlock) {
	before := make([]quoteBlock, 0, len(blocks))
	after := make([]quoteBlock, 0, len(blocks))
	for _, block := range blocks {
		if posterIndex >= 0 {
			if block.Start < posterIndex {
				before = append(before, block)
			} else {
				after = append(after, block)
			}
			continue
		}

		if isAcknowledgmentQuote(block.Full) {
			before = append(before, block)
		} else {
			after = append(after, block)
		}
	}
	return before, after
}

func isAcknowledgmentQuote(quote string) bool {
	if strings.TrimSpace(quote) == "" {
		return false
	}
	keywords := []string{"官组", "感谢", "原制作者", "FRDS", "FraMeSToR", "CHD", "字幕组"}
	for _, kw := range keywords {
		if strings.Contains(quote, kw) {
			return true
		}
	}
	return len([]rune(strings.TrimSpace(quote))) < 200
}

func cleanQuoteInnerText(inner string) string {
	clean := strings.TrimSpace(inner)
	if clean == "" {
		return ""
	}
	clean = reBBCodeTag.ReplaceAllString(clean, "")
	clean = strings.TrimSpace(sanitizeBBCodeText(clean))
	clean = strings.TrimSpace(removeQuoteMarkerFromText(clean))
	return strings.TrimSpace(clean)
}

func cleanQuoteInnerTextPreserveSpacing(inner string) string {
	clean := strings.TrimSpace(inner)
	if clean == "" {
		return ""
	}
	clean = strings.TrimSpace(sanitizeBBCodeTextPreserveSpacing(clean))
	clean = strings.TrimSpace(removeQuoteMarkerFromText(clean))
	return strings.TrimSpace(clean)
}

func normalizeQuoteBlockForOutput(quote string) string {
	trimmed := strings.TrimSpace(quote)
	if trimmed == "" {
		return ""
	}
	inner := reQuoteOpen.ReplaceAllString(trimmed, "")
	inner = reQuoteClose.ReplaceAllString(inner, "")
	inner = strings.TrimSpace(sanitizeBBCodeText(inner))
	inner = strings.TrimSpace(removeQuoteMarkerFromText(inner))
	if inner == "" {
		return ""
	}
	return "[quote]" + inner + "[/quote]"
}

func isReleaseInfoStyleQuote(text string) bool {
	upper := strings.ToUpper(strings.TrimSpace(text))
	if upper == "" {
		return false
	}
	return strings.Contains(upper, ".RELEASE.INFO") && strings.Contains(upper, "ENCODER")
}

func isNHDWEBDeclarationText(text string) bool {
	plain := strings.TrimSpace(reBBCodeTag.ReplaceAllString(text, ""))
	if plain == "" {
		return false
	}
	patterns := []string{
		"NovaHD · 资源声明",
		"本站提供的所有资源",
		"不得下载用于商业盈利",
		"本站用户发布的资源链接",
		"本站列出的资源本身并没有保存在本站的服务器上",
		"所有内容仅作宽带测试使用",
		"下载后24小时内删除",
		"联系管理员",
		"pt.NovaHD.top/contactstaff.php",
	}
	for _, pattern := range patterns {
		if strings.Contains(plain, pattern) {
			return true
		}
	}
	return false
}

func isUnwantedPatternQuote(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	if isNHDWEBDeclarationText(trimmed) {
		return true
	}
	unwantedPatterns := []string{
		"ARDTU工具自动发布",
		"CSAUTO工具自动发布",
		"FWAUTO工具自动发布",
		"有错误请评论或举报",
		"郑重声明：",
		"本站提供的所有作品均是用户自行搜集并且上传",
		"用户自行搜集",
		"禁止任何涉及商业盈利目的使用",
		"请在下载后24小时内尽快删除",
		"自动发布",
		"财神CSWEB提供的所有资源均是在网上搜集且由用户上传",
		"不可用于任何形式的商业盈利活动",
		"网上搜集",
		"宽带测试",
		"| A | By ATU",
		"A | By ATU",
		"| By ARDTU",
		"| ARDTU",
		"ARDTU",
		"| A",
		"By ARDTU",
		"By CSAUTO",
		"By FWAUTO",
		".Release.Info",
	}
	for _, pattern := range unwantedPatterns {
		if strings.Contains(trimmed, pattern) {
			return true
		}
	}
	return false
}

func isTechnicalParamsQuote(content string) bool {
	upper := strings.ToUpper(strings.TrimSpace(content))
	if upper == "" {
		return false
	}

	if containsAllKeywords(upper, ".RELEASE.INFO", "ENCODER") {
		return true
	}
	if containsAllKeywords(upper, "ENCODER", "RELEASE NAME") {
		return true
	}
	if containsAllKeywords(upper, ".RELEASE.INFO", ".MEDIA.INFO") {
		return true
	}
	if containsAllKeywords(upper, "VIDEO CODEC", "AUDIO CODEC") {
		return true
	}
	if containsAllKeywords(upper, ".X265.INFO", "X265") {
		return true
	}
	if containsAllKeywords(upper, "RELEASE.NAME", "VIDEO.CODEC") {
		return true
	}
	if containsAllKeywords(upper, "RELEASE NAME", "VIDEO CODEC") {
		return true
	}
	if containsAllKeywords(upper, "RELEASE.NAME", "FRAME.RATE") {
		return true
	}
	if containsAllKeywords(upper, "RELEASE NAME", "FRAME RATE") {
		return true
	}
	if containsAllKeywords(upper, "SUBTITLES", "RELEASE") && strings.Count(content, ".") >= 5 {
		return true
	}
	if containsAllKeywords(upper, "GENERAL INFORMATION", "RELEASE") {
		return true
	}
	if containsAllKeywords(upper, "GENERAL INFORMATION", "VIDEO") {
		return true
	}
	if containsAllKeywords(upper, "COMPARISON", "SOURCE", "ENCODE") && (strings.Contains(content, "___") || strings.Contains(content, "____")) {
		return true
	}
	if containsAllKeywords(upper, "文件名称", "文件体积") {
		return true
	}
	if strings.Contains(upper, "★★★★★ GENERAL INFORMATION ★★★★★") {
		return true
	}
	return false
}

func containsAllKeywords(text string, keywords ...string) bool {
	for _, keyword := range keywords {
		if !strings.Contains(text, strings.ToUpper(strings.TrimSpace(keyword))) {
			return false
		}
	}
	return true
}

func isMovieIntroQuote(quoteText string) bool {
	for _, pattern := range movieIntroQuotePatterns {
		if pattern.MatchString(quoteText) {
			return true
		}
	}
	return false
}

func buildBodyFromQuoteFlow(bbcode string, quotesForBody []string) string {
	body := strings.TrimSpace(reQuoteOrImage.ReplaceAllString(bbcode, ""))
	body = strings.ReplaceAll(body, "\r", "")
	body = filterComparisonGuideLines(body)

	if len(quotesForBody) > 0 {
		mergedQuotes := make([]string, 0, len(quotesForBody))
		for _, quote := range quotesForBody {
			normalized := strings.TrimSpace(quote)
			if normalized == "" {
				continue
			}
			mergedQuotes = append(mergedQuotes, normalized)
		}
		if len(mergedQuotes) > 0 {
			if body == "" {
				body = strings.Join(mergedQuotes, "\n")
			} else {
				body = body + "\n\n" + strings.Join(mergedQuotes, "\n")
			}
		}
	}

	body = filterStandaloneKeywordLines(body)
	body = stripDeclarationLines(body)
	return sanitizeBBCodeText(body)
}

func filterComparisonGuideLines(body string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	filtered := make([]string, 0, len(lines))
	skipNext := false
	for idx, line := range lines {
		if skipNext {
			skipNext = false
			continue
		}

		plainLine := strings.TrimSpace(reBBCodeTag.ReplaceAllString(line, ""))
		upper := strings.ToUpper(plainLine)

		if strings.Contains(upper, "COMPARISON") && (strings.Contains(upper, "RIGHT") || strings.Contains(upper, "CLICK")) {
			if idx+1 < len(lines) {
				nextPlain := strings.TrimSpace(reBBCodeTag.ReplaceAllString(lines[idx+1], ""))
				nextUpper := strings.ToUpper(nextPlain)
				if strings.Contains(nextUpper, "SOURCE") && strings.Contains(nextUpper, "ENCODE") && strings.Count(lines[idx+1], "_") >= 10 {
					skipNext = true
				}
			}
			continue
		}

		if strings.HasPrefix(upper, "SOURCE") && strings.HasSuffix(upper, "ENCODE") && strings.Count(line, "_") >= 10 {
			continue
		}
		if strings.Contains(upper, "COMPARISON") && strings.Contains(upper, "SOURCE") && strings.Contains(upper, "ENCODE") && strings.Count(line, "_") >= 5 {
			continue
		}

		filtered = append(filtered, line)
	}
	return strings.Join(filtered, "\n")
}

func filterStandaloneKeywordLines(body string) string {
	keywords := map[string]struct{}{
		"mediainfo":  {},
		"screenshot": {},
		"source":     {},
		"encode":     {},
	}

	lines := strings.Split(strings.TrimSpace(body), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		plainLine := strings.TrimSpace(reBBCodeTag.ReplaceAllString(line, ""))
		if plainLine == "" {
			cleaned = append(cleaned, line)
			continue
		}
		if _, exists := keywords[strings.ToLower(plainLine)]; exists {
			continue
		}
		cleaned = append(cleaned, line)
	}
	return strings.Join(cleaned, "\n")
}

func collapseLineBreaks(text string, maxConsecutive int) string {
	if maxConsecutive < 1 {
		maxConsecutive = 1
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	out := make([]string, 0, len(lines))
	emptyCount := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			emptyCount++
			if emptyCount > maxConsecutive {
				continue
			}
			out = append(out, "")
			continue
		}
		emptyCount = 0
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func extractTopTitle(page string) string {
	if match := reTopTitle.FindStringSubmatch(page); len(match) >= 2 {
		clean := cleanTopTitleText(match[1])
		if clean != "" {
			return clean
		}
	}
	if match := rePageTitle.FindStringSubmatch(page); len(match) >= 2 {
		clean := cleanTopTitleText(match[1])
		if clean != "" {
			if normalized := cleanNexusPHPPageTitle(clean); normalized != "" {
				return normalized
			}
			clean = strings.TrimSuffix(clean, " - PT Nexus")
			clean = strings.TrimSuffix(clean, " - PTNexus")
			return strings.TrimSpace(clean)
		}
	}
	return ""
}

func cleanNexusPHPPageTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if title == "" {
		return ""
	}

	lower := strings.ToLower(title)
	if !strings.Contains(lower, "nexusphp") &&
		!strings.Contains(lower, "torrent detail") &&
		!strings.Contains(title, "种子详情") &&
		!strings.Contains(title, "種子詳情") {
		return title
	}
	if match := reNexusPageTitleQuoted.FindStringSubmatch(title); len(match) >= 2 {
		return strings.TrimSpace(strings.Trim(match[1], `"'“”`))
	}
	if match := reNexusPageTitlePlain.FindStringSubmatch(title); len(match) >= 2 {
		return strings.TrimSpace(strings.Trim(match[1], `"'“”`))
	}

	title = strings.TrimSpace(reNexusPageTitlePrefix.ReplaceAllString(title, ""))
	title = strings.TrimSpace(reNexusPageTitleSuffix.ReplaceAllString(title, ""))
	return strings.TrimSpace(strings.Trim(title, `"'“”`))
}

func cleanTopTitleText(rawHTML string) string {
	trimmed := strings.TrimSpace(rawHTML)
	if trimmed == "" {
		return ""
	}

	// 先移除标题尾部常见的状态徽标节点（如 [免费]、通过图标）。
	cleanHTML := reTitleBadgeHTML.ReplaceAllString(trimmed, "")
	if strings.TrimSpace(cleanHTML) == "" {
		cleanHTML = trimmed
	}

	text := strings.TrimSpace(sanitizeHTMLText(cleanHTML, true))
	if text == "" {
		text = strings.TrimSpace(sanitizeHTMLText(trimmed, true))
	}
	text = strings.Join(strings.Fields(text), " ")

	// 去除“剩余时间：...”这类非标题信息（通常出现在促销徽标后面）。
	text = strings.TrimSpace(reTitleRemainingTimeText.ReplaceAllString(text, ""))
	text = strings.TrimSpace(reTitleLimitedTimeText.ReplaceAllString(text, ""))

	// 再兜底移除文本层面的尾部状态词，避免把“免费”等误当成标题。
	for {
		next := reTitleBadgeText.ReplaceAllString(text, "")
		next = reTitleBadgeWord.ReplaceAllString(next, "")
		next = reTitleRemainingTimeText.ReplaceAllString(next, "")
		next = reTitleLimitedTimeText.ReplaceAllString(next, "")
		next = strings.TrimSpace(next)
		if next == text {
			break
		}
		text = next
	}
	return stripLeadingChineseTitle(strings.TrimSpace(text))
}

// stripLeadingChineseTitle 剥离标题最前面的中文片名，返回其后的英文标题。
// 仅当中文段后面紧跟 ASCII 字母（可含空白分隔）时才剥离；否则原样返回。
func stripLeadingChineseTitle(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	match := reLeadingChineseTitle.FindStringSubmatch(trimmed)
	if len(match) < 3 {
		return trimmed
	}
	rest := strings.TrimSpace(match[2])
	if rest == "" {
		return trimmed
	}
	return rest
}

func extractSubtitle(page string) string {
	// 站点详情页通常是表格结构：<td>副标题</td><td>xxx</td>，优先用 DOM 方式提取以对齐 Python 行为。
	if fromTable := strings.TrimSpace(extractSubtitleFromTable(page)); fromTable != "" {
		if cleaned := cleanSubtitleValue(fromTable); cleaned != "" {
			return cleaned
		}
		return fromTable
	}

	if match := reSubTitleRow.FindStringSubmatch(page); len(match) >= 2 {
		if text := strings.TrimSpace(sanitizeHTMLText(match[1], true)); text != "" {
			if cleaned := cleanSubtitleValue(text); cleaned != "" {
				return cleaned
			}
			return text
		}
	}
	if summary := strings.TrimSpace(extractDoubanSummary(page)); summary != "" {
		if len([]rune(summary)) > 220 {
			runes := []rune(summary)
			return string(runes[:220]) + "..."
		}
		return summary
	}
	return ""
}

func cleanSubtitleValue(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}

	value = strings.TrimSpace(reSubtitleByAby.ReplaceAllString(value, ""))
	value = strings.TrimSpace(reSubtitleByBy.ReplaceAllString(value, ""))
	value = strings.TrimSpace(reSubtitleByA.ReplaceAllString(value, ""))
	value = strings.TrimSpace(reSubtitleToolID.ReplaceAllString(value, ""))
	value = normalizeSubtitleBracketTags(value)
	return strings.TrimSpace(value)
}

var (
	// reSubtitleBracketTag 匹配副标题里的方括号段（半角 [] 与全角【】都识别），
	// 连带前置空白一起吃掉，替换后不留双空格。
	reSubtitleBracketTag = regexp.MustCompile(`[ \t]*(?:【([^【】]{1,80})】|\[([^\[\]]{1,80})\])`)
	// subtitleMediaTagKeywords 判定方括号里的内容是否属于媒体属性标签（字幕/音轨/原盘/画质等）。
	// 命中才把方括号改写成「 /内容」；不命中的视为片名、原名或宣传语的一部分原样保留，
	// 例如 DS 的「借出去的魔力要用【分期还款】强制收回」「原名：貸した魔力は【リボ払い】で強制徴収」、
	// hdsky 的「抢红 [张涵予 黎明 杜鹃 苍井空]」。
	subtitleMediaTagKeywords = []string{
		"字幕", "中字", "简繁", "繁中", "繁英", "简英", "双语", "国语", "粤语", "英语", "国配", "台配", "港配",
		"配音", "音轨", "原盘", "压制", "重制", "内封", "内嵌", "外挂", "特效", "杜比", "全景声",
		"DIY", "HDR", "HDR10", "Dolby", "Vision", "UHD", "4K", "1080", "2160",
	}
)

// normalizeSubtitleBracketTags 把副标题里的【媒体标签】改写成「 /标签」：
// 去掉方括号、保留内容，并在内容前加「/」，与副标题里「译名 / 译名」的分隔风格一致。
// 参数/返回：value 为已做尾部清理的副标题；无方括号或内容不是媒体标签时原样返回。
// 半角 [] 与全角【】使用同一套规则，例如「花开伊吕波 [内封中字]」→「花开伊吕波 /内封中字」。
// 失败场景：无失败场景。
// 副作用：无，纯函数。
func normalizeSubtitleBracketTags(value string) string {
	if !strings.ContainsAny(value, "【[") {
		return value
	}
	matches := reSubtitleBracketTag.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return value
	}

	var builder strings.Builder
	last := 0
	for _, m := range matches {
		if len(m) < 6 || m[0] < 0 {
			continue
		}
		content := ""
		if m[2] >= 0 {
			content = value[m[2]:m[3]]
		} else if m[4] >= 0 {
			content = value[m[4]:m[5]]
		}
		content = strings.TrimSpace(content)
		if content == "" || !isSubtitleMediaTag(content) {
			continue
		}
		builder.WriteString(value[last:m[0]])
		builder.WriteString(" /")
		builder.WriteString(content)
		// 方括号闭合后若紧跟正文（无空格），补一个空格，避免「…字幕基努·李维斯…」这类粘连。
		if subtitleBracketNeedsSpace(value[m[1]:]) {
			builder.WriteString(" ")
		}
		last = m[1]
	}
	if last == 0 {
		return value
	}
	builder.WriteString(value[last:])
	return builder.String()
}

// subtitleBracketNeedsSpace 判断方括号闭合后是否需要补空格：
// 后续紧邻空白或标点分隔符时不补，紧邻正文时补。
func subtitleBracketNeedsSpace(rest string) bool {
	if rest == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if unicode.IsSpace(r) {
		return false
	}
	return !strings.ContainsRune("|/\\，。、；：！？）」』】》)]}>,.;:!?", r)
}

// isSubtitleMediaTag 判断方括号里的内容是否属于媒体属性标签（大小写不敏感）。
func isSubtitleMediaTag(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	for _, keyword := range subtitleMediaTagKeywords {
		if strings.Contains(lower, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

func extractSubtitleFromTable(pageHTML string) string {
	if cell := findDetailValueCellByLabels(pageHTML, []string{"副标题", "副標題", "subtitle"}); cell != nil {
		return strings.TrimSpace(extractVisibleText(cell))
	}
	return ""
}

func nextSiblingElement(node *xhtml.Node, tag string) *xhtml.Node {
	if node == nil {
		return nil
	}
	for sib := node.NextSibling; sib != nil; sib = sib.NextSibling {
		if sib.Type != xhtml.ElementNode {
			continue
		}
		if tag == "" || strings.EqualFold(strings.TrimSpace(sib.Data), strings.TrimSpace(tag)) {
			return sib
		}
		return nil
	}
	return nil
}

func extractVisibleText(node *xhtml.Node) string {
	if node == nil {
		return ""
	}
	var builder strings.Builder
	var walk func(n *xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n == nil {
			return
		}
		switch n.Type {
		case xhtml.TextNode:
			text := stdhtml.UnescapeString(n.Data)
			text = strings.ReplaceAll(text, "\u00a0", " ")
			builder.WriteString(text)
			builder.WriteString(" ")
		case xhtml.ElementNode:
			// 跳过不影响可见文本的节点
			if strings.EqualFold(n.Data, "script") || strings.EqualFold(n.Data, "style") {
				return
			}
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		default:
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
	}
	walk(node)

	text := strings.TrimSpace(builder.String())
	text = strings.Join(strings.Fields(text), " ")
	return strings.TrimSpace(text)
}

func findDetailValueCellByLabels(pageHTML string, labels []string) *xhtml.Node {
	page := strings.TrimSpace(pageHTML)
	if page == "" || len(labels) == 0 {
		return nil
	}

	doc, err := xhtml.Parse(strings.NewReader(page))
	if err != nil || doc == nil {
		return nil
	}

	labelSet := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		normalized := normalizeDetailFieldLabel(label)
		if normalized == "" {
			continue
		}
		labelSet[normalized] = struct{}{}
	}
	if len(labelSet) == 0 {
		return nil
	}

	var found *xhtml.Node
	var walk func(node *xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node == nil || found != nil {
			return
		}
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "td") {
			label := normalizeDetailFieldLabel(extractVisibleText(node))
			if _, ok := labelSet[label]; ok {
				if next := nextSiblingElement(node, "td"); next != nil {
					found = next
					return
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
			if found != nil {
				return
			}
		}
	}

	walk(doc)
	return found
}

func normalizeDetailFieldLabel(text string) string {
	normalized := strings.ToLower(strings.TrimSpace(text))
	if normalized == "" {
		return ""
	}
	normalized = strings.ReplaceAll(normalized, "\u00a0", " ")
	normalized = strings.ReplaceAll(normalized, "\u3000", " ")
	normalized = strings.Join(strings.Fields(normalized), "")
	return strings.TrimRight(normalized, ":：")
}

func extractTeamFromPage(page string) string {
	trimmed := strings.TrimSpace(page)
	if trimmed == "" {
		return ""
	}

	if match := reTeamFieldRow.FindStringSubmatch(trimmed); len(match) >= 2 {
		cell := strings.TrimSpace(sanitizeHTMLText(match[1], true))
		if cell != "" {
			return cell
		}
	}

	if match := reTeamInline.FindStringSubmatch(trimmed); len(match) >= 2 {
		inline := strings.TrimSpace(sanitizeHTMLText(match[1], true))
		if inline != "" {
			return inline
		}
	}
	return ""
}

func extractTagsFromPage(page string) []string {
	trimmed := strings.TrimSpace(page)
	if trimmed == "" {
		return []string{}
	}

	tags := make([]string, 0, 8)
	appendTag := func(raw string) {
		tag := normalizeSourceTagText(raw)
		if tag == "" {
			return
		}
		if shouldIgnoreSourceTag(tag) {
			return
		}
		tags = appendUniqueString(tags, tag)
	}

	if cellNode := findDetailValueCellByLabels(trimmed, []string{"标签", "標籤", "tags", "类别与标签", "類別與標籤"}); cellNode != nil {
		var walk func(node *xhtml.Node)
		walk = func(node *xhtml.Node) {
			if node == nil {
				return
			}
			if node.Type == xhtml.ElementNode && (strings.EqualFold(node.Data, "span") || strings.EqualFold(node.Data, "a")) {
				appendTag(extractVisibleText(node))
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
		walk(cellNode)
		if len(tags) == 0 {
			plain := normalizeSourceTagText(extractVisibleText(cellNode))
			for _, token := range strings.FieldsFunc(plain, func(r rune) bool {
				return r == ',' || r == '，' || r == '、' || r == '/' || r == '|' || r == ';'
			}) {
				appendTag(token)
			}
		}
		if len(tags) > 0 {
			return tags
		}
	}

	match := reTagsFieldRow.FindStringSubmatch(trimmed)
	if len(match) < 2 {
		return []string{}
	}
	cell := strings.TrimSpace(match[1])
	if cell == "" {
		return []string{}
	}

	for _, item := range reCellSpan.FindAllStringSubmatch(cell, -1) {
		if len(item) >= 2 {
			appendTag(item[1])
		}
	}
	for _, item := range reCellAnchor.FindAllStringSubmatch(cell, -1) {
		if len(item) >= 2 {
			appendTag(item[1])
		}
	}

	if len(tags) == 0 {
		plain := normalizeSourceTagText(sanitizeHTMLText(cell, true))
		for _, token := range strings.FieldsFunc(plain, func(r rune) bool {
			return r == ',' || r == '，' || r == '、' || r == '/' || r == '|' || r == ';'
		}) {
			appendTag(token)
		}
	}

	return tags
}

func normalizeSourceTagText(raw string) string {
	plain := strings.TrimSpace(sanitizeHTMLText(raw, true))
	if plain == "" {
		return ""
	}
	plain = strings.Trim(plain, "[](){}<> ")
	plain = strings.TrimSpace(reMultiSpace.ReplaceAllString(plain, " "))
	return plain
}

func shouldIgnoreSourceTag(tag string) bool {
	ignore := []string{"官方", "官种", "首发", "自购", "自抓", "应求"}
	for _, item := range ignore {
		if strings.EqualFold(strings.TrimSpace(tag), item) {
			return true
		}
	}
	return false
}

func extractElementInnerHTMLByID(pageHTML, tagName, elementID string) string {
	if strings.TrimSpace(pageHTML) == "" || strings.TrimSpace(tagName) == "" || strings.TrimSpace(elementID) == "" {
		return ""
	}
	lower := strings.ToLower(pageHTML)
	tagStart := "<" + strings.ToLower(strings.TrimSpace(tagName))
	idPattern1 := `id="` + strings.ToLower(strings.TrimSpace(elementID)) + `"`
	idPattern2 := `id='` + strings.ToLower(strings.TrimSpace(elementID)) + `'`

	searchPos := 0
	for {
		relStart := strings.Index(lower[searchPos:], tagStart)
		if relStart < 0 {
			return ""
		}
		start := searchPos + relStart
		endTag := strings.Index(lower[start:], ">")
		if endTag < 0 {
			return ""
		}
		startTagEnd := start + endTag + 1
		startTagText := lower[start:startTagEnd]
		if strings.Contains(startTagText, idPattern1) || strings.Contains(startTagText, idPattern2) {
			closeTag := "</" + strings.ToLower(strings.TrimSpace(tagName))
			depth := 1
			cursor := startTagEnd
			for cursor < len(lower) {
				nextOpenRel := strings.Index(lower[cursor:], tagStart)
				nextCloseRel := strings.Index(lower[cursor:], closeTag)
				if nextCloseRel < 0 {
					return ""
				}
				nextClose := cursor + nextCloseRel
				nextOpen := -1
				if nextOpenRel >= 0 {
					nextOpen = cursor + nextOpenRel
				}

				if nextOpen >= 0 && nextOpen < nextClose {
					depth++
					cursor = nextOpen + len(tagStart)
					continue
				}

				depth--
				if depth == 0 {
					return pageHTML[startTagEnd:nextClose]
				}
				cursor = nextClose + len(closeTag)
			}
			return ""
		}
		searchPos = startTagEnd
	}
}

var (
	// reTemplateCoverOpen 匹配简介容器首位的站点模板封面容器开启标签。
	// luckpt 等站在 #kdescr 最前面注入 div.torrent-detail-poster（内含与正文同一张海报）。
	reTemplateCoverOpen = regexp.MustCompile(`(?is)^\s*<div[^>]*class=["'][^"']*\btorrent-detail-poster\b[^"']*["'][^>]*>`)
	// reTemplateCoverImgSrc 提取封面块内的图片地址，作为正文缺少海报时的兜底。
	reTemplateCoverImgSrc = regexp.MustCompile(`(?is)<img[^>]+src\s*=\s*["']([^"']+)["']`)
	// reHTMLDivToken 用于按嵌套层级定位封面块的闭合标签。
	reHTMLDivToken = regexp.MustCompile(`(?is)</?div\b`)
)

// stripTemplateCoverFromDescr 剥掉详情页简介容器首位由站点模板注入的封面块，并返回其图片地址。
// 参数/返回：descrHTML 为 #kdescr 内部 HTML；返回剥离后的 HTML 与封面图地址（无封面时地址为空）。
// 说明：封面图与正文海报常是同一张，但它作为第一个 [img] 出现会让「海报之前 = 声明」的判定失效，
// 把紧随其后的引用声明（fieldset → [quote]）误判进正文，随后又被正文的声明行清洗删掉，
// 表现为源站声明整体丢失、正文里也找不到。
// 失败场景：容器不在首位、块内含可见文字（不是纯封面）、闭合标签定位失败时原样返回。
// 副作用：无，纯函数。
func stripTemplateCoverFromDescr(descrHTML string) (string, string) {
	trimmed := strings.TrimSpace(descrHTML)
	if trimmed == "" {
		return descrHTML, ""
	}
	open := reTemplateCoverOpen.FindStringIndex(trimmed)
	if open == nil || open[0] != 0 {
		return descrHTML, ""
	}
	end := templateCoverBlockEnd(strings.ToLower(trimmed), open[1])
	if end <= open[1] {
		return descrHTML, ""
	}
	block := trimmed[:end]
	// 只剥「纯封面图」块：块内除图片外还有可见文字时不处理，避免把真正的内容一起删掉。
	if plain := strings.TrimSpace(reAnyHTMLTag.ReplaceAllString(block, "")); plain != "" {
		return descrHTML, ""
	}
	coverURL := ""
	if img := reTemplateCoverImgSrc.FindStringSubmatch(block); len(img) >= 2 {
		coverURL = strings.TrimSpace(stdhtml.UnescapeString(img[1]))
	}
	return strings.TrimSpace(trimmed[end:]), coverURL
}

// templateCoverBlockEnd 从开标签结束位置起按 div 嵌套层级找封面块闭合标签之后的下标。
// 参数/返回：lowerHTML 为小写 HTML，start 为开标签「>」之后的位置；找不到闭合标签时返回 -1。
func templateCoverBlockEnd(lowerHTML string, start int) int {
	depth := 0
	cursor := start
	for cursor < len(lowerHTML) {
		loc := reHTMLDivToken.FindStringIndex(lowerHTML[cursor:])
		if loc == nil {
			return -1
		}
		tokenStart := cursor + loc[0]
		tokenEnd := cursor + loc[1]
		closeOfTag := strings.IndexByte(lowerHTML[tokenEnd:], '>')
		if closeOfTag < 0 {
			return -1
		}
		next := tokenEnd + closeOfTag + 1
		if strings.HasPrefix(lowerHTML[tokenStart:tokenEnd], "</") {
			depth--
			if depth <= 0 {
				return next
			}
		} else {
			depth++
		}
		cursor = next
	}
	return -1
}

func htmlToBBCode(fragment string) string {
	trimmed := strings.TrimSpace(fragment)
	if trimmed == "" {
		return ""
	}

	trimmed = strings.ReplaceAll(trimmed, "\r\n", "\n")
	trimmed = strings.ReplaceAll(trimmed, "\r", "\n")
	trimmed = reBRFollowedBySourceNewline.ReplaceAllString(trimmed, "$1")

	doc, err := xhtml.Parse(strings.NewReader("<div>" + trimmed + "</div>"))
	if err != nil {
		return sanitizeBBCodeText(sanitizeHTMLText(trimmed, true))
	}

	root := findFirstElementByTag(doc, "div")
	if root == nil {
		return sanitizeBBCodeText(sanitizeHTMLText(trimmed, true))
	}

	var builder strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		builder.WriteString(renderNodeAsBBCode(child))
	}
	return sanitizeBBCodeText(builder.String())
}

func normalizeCSSColorToBBCode(color string) string {
	c := strings.ToLower(strings.TrimSpace(color))
	c = strings.TrimSuffix(c, ";")
	if c == "" {
		return ""
	}
	if match := reRGBColorCSS.FindStringSubmatch(c); len(match) >= 4 {
		r, _ := strconv.Atoi(match[1])
		g, _ := strconv.Atoi(match[2])
		b, _ := strconv.Atoi(match[3])
		if r < 0 || r > 255 || g < 0 || g > 255 || b < 0 || b > 255 {
			return ""
		}
		return fmt.Sprintf("#%02x%02x%02x", r, g, b)
	}
	if strings.HasPrefix(c, "#") {
		if len(c) == 4 {
			return fmt.Sprintf("#%c%c%c%c%c%c", c[1], c[1], c[2], c[2], c[3], c[3])
		}
		if len(c) == 7 {
			return c
		}
		return ""
	}
	for _, r := range c {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			continue
		}
		return ""
	}
	return c
}

func mapPixelSizeToBBCodeSize(px float64) string {
	if px <= 0 {
		return ""
	}
	type item struct {
		size string
		px   float64
	}
	candidates := []item{
		{size: "1", px: 12},
		{size: "2", px: 14},
		{size: "3", px: 16},
		{size: "4", px: 18},
		{size: "5", px: 24},
		{size: "6", px: 32},
		{size: "7", px: 48},
	}
	best := candidates[0]
	bestDiff := math.Abs(px - best.px)
	for _, cand := range candidates[1:] {
		diff := math.Abs(px - cand.px)
		if diff < bestDiff {
			best = cand
			bestDiff = diff
		}
	}
	return best.size
}

func extractFontSizeBBCode(styleValue string) string {
	s := strings.TrimSpace(styleValue)
	if s == "" {
		return ""
	}
	if match := reFontSizeCSS.FindStringSubmatch(s); len(match) >= 3 {
		value, err := strconv.ParseFloat(match[1], 64)
		if err != nil || value <= 0 {
			return ""
		}
		unit := strings.ToLower(strings.TrimSpace(match[2]))
		px := value
		if unit == "pt" {
			px = value * 4.0 / 3.0
		}
		return mapPixelSizeToBBCodeSize(px)
	}
	return ""
}

func styleValue(style, key string) string {
	s := strings.TrimSpace(style)
	if s == "" || key == "" {
		return ""
	}
	lowerKey := strings.ToLower(strings.TrimSpace(key))
	parts := strings.Split(s, ";")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		if k == lowerKey && v != "" {
			return v
		}
	}
	return ""
}

func findFirstElementByTag(node *xhtml.Node, tag string) *xhtml.Node {
	if node == nil {
		return nil
	}
	if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, tag) {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if matched := findFirstElementByTag(child, tag); matched != nil {
			return matched
		}
	}
	return nil
}

func renderNodeAsBBCode(node *xhtml.Node) string {
	if node == nil {
		return ""
	}
	if node.Type == xhtml.TextNode {
		text := stdhtml.UnescapeString(node.Data)
		return text
	}
	if node.Type != xhtml.ElementNode {
		var builder strings.Builder
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			builder.WriteString(renderNodeAsBBCode(child))
		}
		return builder.String()
	}

	tag := strings.ToLower(strings.TrimSpace(node.Data))
	renderChildren := func() string {
		var b strings.Builder
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			b.WriteString(renderNodeAsBBCode(child))
		}
		return b.String()
	}

	switch tag {
	case "br":
		return "\n"
	case "legend":
		// fieldset 标题（如“引用”）是 UI 标签，不属于简介正文。
		return ""
	case "fieldset":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return ""
		}
		return "[quote]" + content + "[/quote]\n\n"
	case "p", "div", "section", "article":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return "\n"
		}
		return content + "\n\n"
	case "li":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return ""
		}
		return "- " + content + "\n"
	case "img":
		src := strings.TrimSpace(getAttr(node, "src"))
		if src == "" {
			return ""
		}
		return "[img]" + src + "[/img]"
	case "a":
		href := strings.TrimSpace(getAttr(node, "href"))
		content := strings.TrimSpace(renderChildren())
		if href == "" {
			return content
		}
		if content == "" {
			content = href
		}
		return "[url=" + href + "]" + content + "[/url]"
	case "strong", "b":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return ""
		}
		return "[b]" + content + "[/b]"
	case "em", "i":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return ""
		}
		return "[i]" + content + "[/i]"
	case "u":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return ""
		}
		return "[u]" + content + "[/u]"
	case "blockquote", "pre", "code":
		content := strings.TrimSpace(renderChildren())
		if content == "" {
			return ""
		}
		return "[quote]" + content + "[/quote]\n\n"
	case "span", "font":
		content := renderChildren()
		if strings.TrimSpace(content) == "" {
			return ""
		}
		style := getAttr(node, "style")

		color := normalizeCSSColorToBBCode(styleValue(style, "color"))
		if color == "" {
			color = normalizeCSSColorToBBCode(getAttr(node, "color"))
		}

		size := ""
		if rawSize := strings.TrimSpace(getAttr(node, "size")); rawSize != "" {
			if _, err := strconv.Atoi(rawSize); err == nil {
				size = rawSize
			}
		}
		if size == "" {
			size = extractFontSizeBBCode(styleValue(style, "font-size"))
		}

		fontWeight := strings.ToLower(strings.TrimSpace(styleValue(style, "font-weight")))
		isBold := fontWeight == "bold"
		if !isBold && fontWeight != "" {
			if n, err := strconv.Atoi(fontWeight); err == nil && n >= 600 {
				isBold = true
			}
		}
		isItalic := strings.EqualFold(strings.TrimSpace(styleValue(style, "font-style")), "italic")
		textDecoration := strings.ToLower(strings.TrimSpace(styleValue(style, "text-decoration")))
		isUnderline := strings.Contains(textDecoration, "underline")

		if color == "" && size == "" && !isBold && !isItalic && !isUnderline {
			return content
		}

		inner := strings.TrimSpace(content)
		wrapped := inner
		if color != "" {
			wrapped = "[color=" + color + "]" + wrapped + "[/color]"
		}
		if size != "" {
			wrapped = "[size=" + size + "]" + wrapped + "[/size]"
		}
		if isUnderline {
			wrapped = "[u]" + wrapped + "[/u]"
		}
		if isItalic {
			wrapped = "[i]" + wrapped + "[/i]"
		}
		if isBold {
			wrapped = "[b]" + wrapped + "[/b]"
		}
		return wrapped
	default:
		return renderChildren()
	}
}

func getAttr(node *xhtml.Node, key string) string {
	if node == nil {
		return ""
	}
	for _, attr := range node.Attr {
		if strings.EqualFold(strings.TrimSpace(attr.Key), strings.TrimSpace(key)) {
			return attr.Val
		}
	}
	return ""
}

func sanitizeBBCodeText(text string) string {
	clean := strings.ReplaceAll(text, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	clean = reLeadingBullets.ReplaceAllString(clean, "- ")
	lines := strings.Split(clean, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		// 说明：简介正文里常见 &nbsp; 用于首行缩进（如演员表），需要保留。
		// 因此这里不做全量 TrimSpace（会把 \u00a0 也当作空白去掉），而是：
		// - 将“纯空白行”视为真正空行
		// - 对非空行保留行首缩进（包含 \u00a0），仅压缩正文部分多余空格
		line = strings.TrimRight(line, " \t\f\v")
		if strings.TrimSpace(strings.ReplaceAll(line, "\u00a0", " ")) == "" {
			out = append(out, "")
			continue
		}

		prefixEnd := 0
		for i, r := range line {
			if unicode.IsSpace(r) {
				prefixEnd = i + utf8.RuneLen(r)
				continue
			}
			break
		}
		prefix := line[:prefixEnd]
		body := strings.TrimSpace(line[prefixEnd:])
		body = reMultiSpace.ReplaceAllString(body, " ")

		// 将行首 ASCII 空白提升为 NBSP，避免前端预览（HTML）把缩进折叠掉；
		// 全角空格等非 ASCII 空白保留原宽度，便于对齐（例如演员表）。
		if prefix != "" {
			var b strings.Builder
			b.Grow(len(prefix))
			for _, r := range prefix {
				switch r {
				case ' ', '\t', '\f', '\v':
					b.WriteRune('\u00a0')
				default:
					b.WriteRune(r)
				}
			}
			prefix = b.String()
		}
		out = append(out, prefix+body)
	}
	joined := strings.Join(out, "\n")
	joined = reManyNewlines.ReplaceAllString(joined, "\n\n")
	joined = strings.ReplaceAll(joined, "[quote]\n", "[quote]")
	joined = strings.ReplaceAll(joined, "\n[/quote]", "[/quote]")
	return strings.TrimSpace(joined)
}

func sanitizeBBCodeTextPreserveSpacing(text string) string {
	clean := strings.ReplaceAll(text, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	clean = reBBCodeTag.ReplaceAllString(clean, "")
	clean = stdhtml.UnescapeString(clean)
	clean = strings.ReplaceAll(clean, "\u00a0", " ")

	lines := strings.Split(clean, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\f\v")
	}

	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	joined := strings.Join(lines[start:end], "\n")
	joined = reManyNewlines.ReplaceAllString(joined, "\n\n")
	return joined
}

func detectOfficialStatement(bbcode string) (string, []string) {
	trimmed := strings.TrimSpace(bbcode)
	if trimmed == "" {
		return "", nil
	}

	officialKeywords := []string{
		"禁转", "限转", "谢绝转载", "严禁转载", "禁止转载", "官组", "官方发布", "本站首发",
		"原盘来自", "字幕来自", "转载务必", "保留原作者", "如有侵权", "联系删除", "在此感谢", "感谢各位",
	}
	statementTags := make([]string, 0, 3)
	addTag := func(tag string) {
		if tag == "" {
			return
		}
		if !containsString(statementTags, tag) {
			statementTags = append(statementTags, tag)
		}
	}

	matches := reQuoteBlock.FindAllStringSubmatch(trimmed, 3)
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		quoteBody := strings.TrimSpace(match[1])
		if quoteBody == "" {
			continue
		}

		cleanQuote := strings.TrimSpace(sanitizeBBCodeText(quoteBody))
		cleanQuote = strings.TrimSpace(removeQuoteMarkerFromText(cleanQuote))
		if cleanQuote == "" {
			continue
		}
		if isLikelyMediaInfoText(cleanQuote) || isLikelyBDInfoText(cleanQuote) {
			continue
		}

		// 仅当 quote 块看起来像声明文本时才检测标签
		if looksLikeDeclarationText(cleanQuote) {
			if strings.Contains(cleanQuote, "禁转") {
				addTag("tag.禁转")
			}
			if strings.Contains(cleanQuote, "限转") {
				addTag("tag.限转")
			}
			if strings.Contains(cleanQuote, "分集") {
				addTag("tag.分集")
			}
			return "[quote]" + cleanQuote + "[/quote]", statementTags
		}
		for _, kw := range officialKeywords {
			if strings.Contains(cleanQuote, kw) {
				if strings.Contains(cleanQuote, "禁转") {
					addTag("tag.禁转")
				}
				if strings.Contains(cleanQuote, "限转") {
					addTag("tag.限转")
				}
				if strings.Contains(cleanQuote, "分集") {
					addTag("tag.分集")
				}
				return "[quote]" + cleanQuote + "[/quote]", statementTags
			}
		}
	}

	header := trimmed
	if len([]rune(header)) > 220 {
		r := []rune(header)
		header = string(r[:220])
	}
	for _, kw := range officialKeywords {
		cleanHeader := strings.TrimSpace(sanitizeBBCodeText(header))
		cleanHeader = strings.TrimSpace(removeQuoteMarkerFromText(cleanHeader))
		if cleanHeader == "" {
			continue
		}
		if looksLikeDeclarationText(cleanHeader) || strings.Contains(cleanHeader, kw) {
			return "[quote]" + cleanHeader + "[/quote]", statementTags
		}
	}
	return "", statementTags
}

func splitPosterAndScreenshots(bbcode string) (string, string) {
	images := extractImageURLsFromText(bbcode)
	images = filterUnwantedImageURLs(images)
	if len(images) == 0 {
		return "", ""
	}

	posterURL := images[0]
	for _, img := range images {
		lower := strings.ToLower(img)
		if strings.Contains(lower, "doubanio") || strings.Contains(lower, "tmdb") || strings.Contains(lower, "poster") {
			posterURL = img
			break
		}
	}

	screens := make([]string, 0, len(images)-1)
	for _, img := range images {
		if img == posterURL {
			continue
		}
		screens = appendUniqueString(screens, img)
	}

	poster := ""
	if posterURL != "" {
		poster = "[img]" + posterURL + "[/img]"
	}
	return poster, toBBCodeImages(screens)
}

func extractMediaInfoFromDetail(descrHTML, descrBBCode string) string {
	preCandidates := make([]string, 0, 4)
	for _, match := range rePreBlock.FindAllStringSubmatch(descrHTML, -1) {
		if len(match) < 2 {
			continue
		}
		clean := sanitizeHTMLPreText(match[1], true)
		if clean != "" {
			preCandidates = append(preCandidates, clean)
		}
	}
	quoteCandidates := make([]string, 0, 4)
	for _, match := range reQuoteBlock.FindAllStringSubmatch(descrBBCode, -1) {
		if len(match) < 2 {
			continue
		}
		clean := strings.TrimSpace(sanitizeBBCodeTextPreserveSpacing(match[1]))
		if clean != "" {
			quoteCandidates = append(quoteCandidates, clean)
		}
	}

	// 优先从 <pre> 块提取 MediaInfo，避免被 quote 中的 BDInfo 抢占。
	if picked := pickMediaInfoCandidate(preCandidates); picked != "" {
		return picked
	}
	if picked := pickMediaInfoCandidate(quoteCandidates); picked != "" {
		return picked
	}

	// 找不到 MediaInfo 时再回退 BDInfo。
	if picked := pickBDInfoCandidate(preCandidates); picked != "" {
		return picked
	}
	if picked := pickBDInfoCandidate(quoteCandidates); picked != "" {
		return picked
	}
	return ""
}

// extractMediaInfoFallbackFromPage 在简介区域未提取到媒体文本时，从整页 HTML 中回退扫描 MediaInfo/BDInfo。
// 参数/返回：入参为完整详情页 HTML；返回命中的 MediaInfo/BDInfo 文本，若无则返回空字符串。
// 失败场景：无（内部按空值兜底）。
// 副作用：无。
func extractMediaInfoFallbackFromPage(pageHTML string) string {
	page := strings.TrimSpace(pageHTML)
	if page == "" {
		return ""
	}

	candidates := make([]string, 0, 12)

	// 优先收集 <pre> 块：大部分站点会把原始 MediaInfo/BDInfo 放在 <pre> 内。
	for _, match := range rePreBlock.FindAllStringSubmatch(page, -1) {
		if len(match) < 2 {
			continue
		}
		clean := sanitizeHTMLPreText(match[1], true)
		if clean != "" {
			candidates = append(candidates, clean)
		}
	}

	// 补充收集 codemain 内容：适配部分站点不直接暴露 <pre> 的场景。
	for _, item := range extractRegexCandidates(page, reMediaInfoCodeMain) {
		clean := sanitizeHTMLPreText(item, true)
		if clean != "" {
			candidates = append(candidates, clean)
		}
	}

	if picked := pickMediaInfoCandidate(candidates); picked != "" {
		return picked
	}
	if picked := pickBDInfoCandidate(candidates); picked != "" {
		return picked
	}
	return ""
}

func pickMediaInfoCandidate(candidates []string) string {
	mediaInfoCandidates := make([]string, 0, len(candidates))
	for _, item := range candidates {
		trimmed := trimMediaInfoLeadingNoise(item)
		if isLikelyMediaInfoText(trimmed) {
			mediaInfoCandidates = append(mediaInfoCandidates, trimmed)
		}
	}
	if picked := pickLongestCandidate(mediaInfoCandidates, 40); picked != "" {
		return picked
	}
	return ""
}

func trimMediaInfoLeadingNoise(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}

	// 青蛙等站点会把“简化摘要 + 原始 MediaInfo”塞进同一个 <pre>，
	// 这里优先从 General 区段起裁剪，避免摘要污染最终结果。
	if loc := reMediaInfoGeneralAnchor.FindStringIndex(trimmed); len(loc) == 2 && loc[0] >= 0 {
		cut := strings.TrimSpace(trimmed[loc[0]:])
		if cut != "" {
			return cut
		}
	}

	if loc := reMediaInfoSectionStartLine.FindStringIndex(trimmed); len(loc) == 2 && loc[0] > 0 {
		cut := strings.TrimSpace(trimmed[loc[0]:])
		if cut != "" {
			return cut
		}
	}
	return trimmed
}

func pickBDInfoCandidate(candidates []string) string {
	bdinfoCandidates := make([]string, 0, len(candidates))
	for _, item := range candidates {
		trimmed := trimBDInfoLeadingNoise(item)
		if isLikelyBDInfoText(trimmed) {
			bdinfoCandidates = append(bdinfoCandidates, trimmed)
		}
	}
	return pickLongestCandidate(bdinfoCandidates, 40)
}

func trimBDInfoLeadingNoise(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}

	// 与 MediaInfo 相同，优先从 BDInfo 正文锚点截取，去掉前置“摘要文本”污染。
	if loc := reBDInfoDiscAnchor.FindStringIndex(trimmed); len(loc) == 2 && loc[0] >= 0 {
		cut := strings.TrimSpace(trimmed[loc[0]:])
		if cut != "" {
			return cut
		}
	}

	if loc := reBDInfoSectionStartLine.FindStringIndex(trimmed); len(loc) == 2 && loc[0] > 0 {
		cut := strings.TrimSpace(trimmed[loc[0]:])
		if cut != "" {
			return cut
		}
	}
	return trimmed
}

func isLikelyMediaInfoText(text string) bool {
	upper := strings.ToUpper(strings.TrimSpace(text))
	if upper == "" {
		return false
	}
	if isLikelyBDInfoText(upper) {
		return false
	}

	strong := 0
	for _, marker := range []string{"GENERAL", "VIDEO", "AUDIO", "COMPLETE NAME", "DURATION", "FILE SIZE"} {
		if strings.Contains(upper, marker) {
			strong++
		}
	}
	if strong >= 2 {
		return true
	}

	extra := []string{"MEDIAINFO", "FORMAT", "BIT RATE", "LANGUAGE", "UNIQUE ID", "OVERALL BIT RATE"}
	hits := 0
	for _, marker := range extra {
		if strings.Contains(upper, marker) {
			hits++
		}
	}
	if hits >= 2 && (strings.Contains(upper, "VIDEO") || strings.Contains(upper, "AUDIO")) {
		return true
	}
	if strings.Contains(upper, "COMPLETE NAME") && strings.Contains(upper, "FORMAT") {
		return true
	}
	if strings.Contains(upper, ".RELEASE.INFO") && strings.Contains(upper, "ENCODER") {
		return true
	}
	return false
}

func isLikelyBDInfoText(text string) bool {
	upper := strings.ToUpper(strings.TrimSpace(text))
	if upper == "" {
		return false
	}
	markers := []string{"DISC INFO", "PLAYLIST REPORT", "QUICK SUMMARY", "FILES:", "CHAPTERS:", "DISC SIZE"}
	for _, marker := range markers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

func pickLongestCandidate(candidates []string, minLen int) string {
	best := ""
	bestLen := -1
	for _, item := range candidates {
		length := len([]rune(strings.TrimSpace(item)))
		if length < minLen {
			continue
		}
		if length > bestLen {
			best = item
			bestLen = length
		}
	}
	return strings.TrimSpace(best)
}

func buildBodyBBCode(descr, statement, poster, screens string) string {
	body := strings.TrimSpace(descr)
	if body == "" {
		return ""
	}

	// 先按规则剔除声明类 quote，避免声明和正文混在一起。
	body = stripDeclarationBlocks(body, statement)

	if statement != "" {
		body = strings.Replace(body, statement, "", 1)
	}
	if poster != "" {
		body = strings.Replace(body, poster, "", 1)
	}
	if screens != "" {
		for _, line := range strings.Split(screens, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			body = strings.ReplaceAll(body, line, "")
		}
	}
	body = reBBCodeTag.ReplaceAllStringFunc(body, func(tag string) string {
		lower := strings.ToLower(tag)
		if strings.HasPrefix(lower, "[url") || strings.HasPrefix(lower, "[/url") || strings.HasPrefix(lower, "[b") || strings.HasPrefix(lower, "[/b") || strings.HasPrefix(lower, "[i") || strings.HasPrefix(lower, "[/i") || strings.HasPrefix(lower, "[u") || strings.HasPrefix(lower, "[/u") || strings.HasPrefix(lower, "[quote") || strings.HasPrefix(lower, "[/quote") {
			return tag
		}
		return ""
	})
	body = stripDeclarationLines(body)
	body = removeStatementResidueFromBody(body, statement)
	return sanitizeBBCodeText(body)
}

func stripDeclarationBlocks(text, statement string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}

	statementNorm := normalizeForStatementCompare(statement)
	return reQuoteBlock.ReplaceAllStringFunc(trimmed, func(full string) string {
		match := reQuoteBlock.FindStringSubmatch(full)
		inner := ""
		if len(match) >= 2 {
			inner = match[1]
		}
		innerNorm := normalizeForStatementCompare(inner)
		fullNorm := normalizeForStatementCompare(full)

		if statementNorm != "" {
			if strings.Contains(fullNorm, statementNorm) || strings.Contains(statementNorm, innerNorm) || strings.Contains(innerNorm, statementNorm) {
				return ""
			}
		}
		if looksLikeDeclarationText(inner) {
			return ""
		}
		return full
	})
}

func stripDeclarationLines(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	kept := make([]string, 0, len(lines))
	inNHDWEBDeclaration := false
	for _, line := range lines {
		plain := strings.TrimSpace(reBBCodeTag.ReplaceAllString(line, ""))
		plain = strings.ReplaceAll(plain, "\u00a0", " ")
		if inNHDWEBDeclaration {
			if plain == "" || isNHDWEBDeclarationContinuationLine(plain) {
				continue
			}
			inNHDWEBDeclaration = false
		}
		if isNHDWEBDeclarationStartLine(plain) {
			inNHDWEBDeclaration = true
			continue
		}
		if isQuoteMarkerLine(plain) {
			continue
		}
		if plain != "" && looksLikeDeclarationText(plain) && len([]rune(plain)) <= 220 {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func isNHDWEBDeclarationStartLine(plain string) bool {
	compact := strings.Join(strings.Fields(strings.TrimSpace(plain)), "")
	return strings.Contains(compact, "NovaHD") && strings.Contains(compact, "资源声明")
}

func isNHDWEBDeclarationContinuationLine(plain string) bool {
	trimmed := strings.TrimSpace(plain)
	if trimmed == "" {
		return true
	}
	if isNHDWEBDeclarationText(trimmed) {
		return true
	}
	patterns := []string{
		"否则产生的一切后果",
		"不负任何法律责任",
		"对用户的提交内容",
		"若喜欢请联系正版厂商",
		"侵犯了您的合法权益",
		"提供相关证明",
		"将立即删除",
		"删除相关资源",
	}
	for _, pattern := range patterns {
		if strings.Contains(trimmed, pattern) {
			return true
		}
	}
	return strings.HasPrefix(trimmed, "-")
}

func looksLikeDeclarationText(text string) bool {
	plain := strings.TrimSpace(reBBCodeTag.ReplaceAllString(text, ""))
	if plain == "" {
		return false
	}
	if isNHDWEBDeclarationText(plain) {
		return true
	}
	keywords := []string{
		"禁转", "限转", "谢绝转载", "严禁转载", "禁止转载", "官组", "官方发布", "本站首发",
		"ARDTU", "自动发布", "郑重声明", "宽带测试", "用户自行搜集", "网上搜集", "商业盈利活动",
		"原盘来自", "字幕来自", "转载务必", "保留原作者", "如有侵权", "联系删除", "在此感谢", "感谢各位",
	}
	for _, kw := range keywords {
		if strings.Contains(plain, kw) {
			return true
		}
	}
	return false
}

func normalizeForStatementCompare(text string) string {
	clean := strings.TrimSpace(reBBCodeTag.ReplaceAllString(text, ""))
	if clean == "" {
		return ""
	}
	clean = strings.ToLower(clean)
	clean = strings.NewReplacer(
		"，", " ", "。", " ", "！", " ", "？", " ", "：", " ", "；", " ", "、", " ",
		",", " ", ".", " ", "!", " ", "?", " ", ":", " ", ";", " ", "|", " ",
		"[", " ", "]", " ", "(", " ", ")", " ", "{", " ", "}", " ",
		"【", " ", "】", " ", "<", " ", ">", " ", "\"", " ", "'", " ", "`", " ",
		"-", " ", "_", " ", "/", " ", "\\", " ",
	).Replace(clean)
	return strings.Join(strings.Fields(clean), "")
}

func removeStatementResidueFromBody(body, statement string) string {
	trimmedBody := strings.TrimSpace(body)
	if trimmedBody == "" || strings.TrimSpace(statement) == "" {
		return trimmedBody
	}

	// 直接清理整段声明和去标签后的声明内容。
	plainStatement := strings.TrimSpace(reBBCodeTag.ReplaceAllString(statement, ""))
	for _, candidate := range []string{strings.TrimSpace(statement), plainStatement} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		trimmedBody = strings.ReplaceAll(trimmedBody, candidate, "")
	}

	statementLines := collectComparableStatementLines(plainStatement)
	if len(statementLines) == 0 {
		return strings.TrimSpace(trimmedBody)
	}

	lines := strings.Split(trimmedBody, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		plainLine := strings.TrimSpace(reBBCodeTag.ReplaceAllString(line, ""))
		if isQuoteMarkerLine(plainLine) {
			continue
		}
		lineNorm := normalizeForStatementCompare(line)
		if lineNorm == "" {
			kept = append(kept, line)
			continue
		}
		shouldDrop := false
		for _, stmtLine := range statementLines {
			if len([]rune(stmtLine)) < 3 {
				continue
			}
			if lineNorm == stmtLine || strings.Contains(lineNorm, stmtLine) || strings.Contains(stmtLine, lineNorm) {
				shouldDrop = true
				break
			}
			if lineSimilarByTokens(lineNorm, stmtLine) {
				shouldDrop = true
				break
			}
		}
		if !shouldDrop {
			kept = append(kept, line)
		}
	}

	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func collectComparableStatementLines(statement string) []string {
	lines := strings.Split(strings.TrimSpace(statement), "\n")
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		plainLine := strings.TrimSpace(reBBCodeTag.ReplaceAllString(line, ""))
		if isQuoteMarkerLine(plainLine) {
			continue
		}
		norm := normalizeForStatementCompare(line)
		if norm == "" {
			continue
		}
		result = append(result, norm)
	}
	return result
}

func removeQuoteMarkerFromText(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		raw := strings.TrimSpace(line)
		if raw == "" {
			kept = append(kept, "")
			continue
		}
		plain := strings.TrimSpace(reBBCodeTag.ReplaceAllString(raw, ""))
		plain = strings.TrimSpace(reQuotePrefix.ReplaceAllString(plain, ""))
		if isQuoteMarkerLine(plain) {
			continue
		}
		if strings.TrimSpace(plain) == "" {
			continue
		}
		kept = append(kept, raw)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func isQuoteMarkerLine(text string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(text))
	if trimmed == "" {
		return false
	}
	switch trimmed {
	case "引用", "引用:", "引用：", "[引用]", "quote", "quote:", "quote：", "[quote]":
		return true
	default:
		return false
	}
}

func lineSimilarByTokens(lineNorm, stmtNorm string) bool {
	lineTokens := splitCompactTokens(lineNorm)
	stmtTokens := splitCompactTokens(stmtNorm)
	if len(lineTokens) == 0 || len(stmtTokens) == 0 {
		return false
	}
	matches := 0
	for _, token := range lineTokens {
		if len([]rune(token)) < 2 {
			continue
		}
		for _, candidate := range stmtTokens {
			if token == candidate {
				matches++
				break
			}
		}
	}
	return matches >= 2
}

func splitCompactTokens(text string) []string {
	parts := strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n'
	})
	if len(parts) == 0 {
		return []string{}
	}
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item != "" {
			result = append(result, item)
		}
	}
	return result
}

func inferStandardizedValues(title, mediainfo, body string) map[string]string {
	sanitizedMediainfo := SanitizeMediaTextForAnalysis(mediainfo)
	upperTech := strings.ToUpper(strings.TrimSpace(title + "\n" + sanitizedMediainfo))
	values := map[string]string{
		"type":        "category.movie",
		"medium":      "medium.other",
		"video_codec": "video.other",
		"audio_codec": "audio.other",
		"resolution":  "resolution.other",
		"team":        inferTeamKey(title),
		"source":      "source.other",
		"tags_array":  "",
	}

	hasTech := func(parts ...string) bool {
		for _, part := range parts {
			if part != "" && strings.Contains(upperTech, strings.ToUpper(part)) {
				return true
			}
		}
		return false
	}

	if looksLikeTVSeriesText(upperTech) {
		values["type"] = "category.tv_series"
	} else if hasTech("ANIME", "动画") {
		values["type"] = "category.animation"
	} else if hasTech("DOCUMENTARY", "纪录片") {
		values["type"] = "category.documentaries"
	} else if hasTech("MUSIC", "演唱会", "音乐") {
		values["type"] = "category.music"
	}

	// 简介正文「类别」行写“纪录/纪录片”时，类型一律对齐纪录片：
	// 站点页面「类型」字段常缺该项，标题与 MediaInfo 也基本不会出现“纪录片”字样（只有片名+年份），
	// 只按标题推断会漏判成 category.movie。此规则以正文类别为准，覆盖上面的推断结果。
	if categoryType := InferTypeFromDescriptionCategory(body); categoryType != "" {
		values["type"] = categoryType
	}

	switch {
	case hasTech("REMUX"):
		values["medium"] = "medium.remux"
	case hasTech("UHDTV"):
		values["medium"] = "medium.uhdtv"
	case hasTech("TVRIP", "TV-RIP", "TV RIP"):
		values["medium"] = "medium.tvrip"
	case hasTech("DVDRIP", "DVD-RIP", "DVD RIP"):
		values["medium"] = "medium.dvdr"
	case hasTech("UHD", "ULTRA HD"):
		values["medium"] = "medium.uhd_bluray"
	case hasTech("BLURAY", "BLU-RAY", "BDMV", "BD25", "BD50", "BD66", "BD100"):
		values["medium"] = "medium.bluray"
	case hasTech("BDRIP", "BD-RIP", "BD RIP"):
		values["medium"] = "medium.bdrip"
	case hasTech("WEB-DL", "WEBDL"):
		values["medium"] = "medium.webdl"
	case hasTech("WEBRIP"):
		values["medium"] = "medium.webrip"
	case hasTech("HDTV"):
		values["medium"] = "medium.hdtv"
	case hasTech("DVD5", "DVD9", "DVD"):
		values["medium"] = "medium.dvd"
	}

	// 视频编码优先从 MediaInfo 第一条 Video 段的 Format 字段提取，缺失时才回退标题 token。
	if fromMediaInfo := inferVideoCodecFromMediainfo(sanitizedMediainfo); fromMediaInfo != "" {
		values["video_codec"] = fromMediaInfo
	} else {
		switch {
		case hasTech("AV1"):
			values["video_codec"] = "video.av1"
		case hasTech("VP9", "VP8/9", "VPB/VP9"):
			values["video_codec"] = "video.vp9"
		case hasTech("AVS2"):
			values["video_codec"] = "video.avs2"
		case hasTech("X265"):
			values["video_codec"] = "video.x265"
		case hasTech("H.265", "H265", "HEVC"):
			values["video_codec"] = "video.h265"
		case hasTech("X264", "H.264", "H264", "AVC"):
			values["video_codec"] = "video.h264"
		case hasTech("VC-1", "VC1"):
			values["video_codec"] = "video.vc1"
		case hasTech("MPEG-2"):
			values["video_codec"] = "video.mpeg2"
		}
	}

	// 音频编码统一走 InferAudioCodecKey（与标签链路同源）：
	// MediaInfo/BDInfo 的 Audio 段（取第一条音轨）> 标题 token > 「标题+媒体文本」合并文本 token，
	// 并在同族编码内按 Atmos 线索升级（标题只写 TrueHD7.1、Atmos 落在 BDInfo/MediaInfo 音轨描述时不再漏判）。
	if codecKey := InferAudioCodecKey(title, mediainfo); codecKey != "" {
		values["audio_codec"] = codecKey
	}

	switch {
	case true:
		// 对齐 Python：优先使用 MediaInfo 的 Width/Height 推断分辨率，避免 "k" 子串误判 8K。
		if fromMediaInfo := inferResolutionFromMediainfo(sanitizedMediainfo); fromMediaInfo != "" {
			values["resolution"] = fromMediaInfo
			break
		}
		if fromToken := inferResolutionFromTokens(title + "\n" + sanitizedMediainfo); fromToken != "" {
			values["resolution"] = fromToken
		}
	}

	// 产地只认简介里的“产地/国家/地区”行（见 source_infer.go），标题与 MediaInfo 一律不参与：
	// MediaInfo 的音轨/字幕轨语言行（TITLE : 日本語 / LANGUAGE : JAPANESE）曾被裸子串匹配命中，
	// 把印度、巴西、西班牙、意大利等片源误判为 source.japan。
	// 归一口径统一在 source_key.go 的 sourceKeyAliasGroups，此处不再单独维护分支。
	if sourceKey := InferSourceFromDescription(body); sourceKey != "" {
		values["source"] = sourceKey
	}

	// 对齐 Python：标签补全不在这里基于“正文/全页文本”做推断，避免噪声误判。
	values["tags_array"] = ""
	return values
}

func looksLikeTVSeriesText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if reTVSeriesEpisodeToken.MatchString(trimmed) || reTVSeriesWordToken.MatchString(trimmed) {
		return true
	}
	return reTVSeriesSeasonToken.MatchString(trimmed) && reTVSeriesPackToken.MatchString(trimmed)
}

// inferResolutionFromMediainfo 从 MediaInfo 文本提取 Width/Height 并映射标准分辨率键。
// 规则与 Python 版 extract_resolution_from_mediainfo 对齐：先解析 Video 区块中的宽高，不命中再尝试 "W/H" 与 "WxH"。
func inferResolutionFromMediainfo(mediainfo string) string {
	trimmed := strings.TrimSpace(mediainfo)
	if trimmed == "" {
		return ""
	}

	videoSection := ""
	if m := reVideoSection.FindString(trimmed); strings.TrimSpace(m) != "" {
		videoSection = m
	} else {
		videoSection = trimmed
	}
	// BDInfo/MediaInfo 的字幕与图形轨描述里同样会写 1920x1080，
	// 若把它们当成视频宽高，4K（尤其带杜比视界增强层）的正片会被误判成 1080p。
	videoSection = reGraphicsTrackLine.ReplaceAllString(videoSection, "")

	width, height := 0, 0
	if w, h := parseWidthHeightFromPixels(videoSection); w > 0 && h > 0 {
		width, height = w, h
	}
	if (width == 0 || height == 0) && strings.TrimSpace(videoSection) != "" {
		if m := reResolutionSlash.FindStringSubmatch(videoSection); len(m) >= 3 {
			if w, err := strconv.Atoi(strings.TrimSpace(m[1])); err == nil {
				width = w
			}
			if h, err := strconv.Atoi(strings.TrimSpace(m[2])); err == nil {
				height = h
			}
		}
	}
	// WxH 兜底同样只在视频区块内找（视频区块缺失时退化为全文），
	// 否则字幕轨的 1920x1080 会覆盖正片分辨率。
	if (width == 0 || height == 0) && strings.TrimSpace(videoSection) != "" {
		if m := reResolutionX.FindStringSubmatch(videoSection); len(m) >= 3 {
			if w, err := strconv.Atoi(strings.TrimSpace(m[1])); err == nil {
				width = w
			}
			if h, err := strconv.Atoi(strings.TrimSpace(m[2])); err == nil {
				height = h
			}
		}
	}

	if width <= 0 || height <= 0 {
		return ""
	}

	switch {
	case height <= 480:
		return "resolution.r480p"
	case height <= 576:
		return "resolution.r576p"
	case height <= 720:
		return "resolution.r720p"
	case height <= 1080:
		return "resolution.r1080p"
	case height <= 1440:
		return "resolution.r1440p"
	case height <= 2160:
		return "resolution.r2160p"
	case height <= 4320:
		return "resolution.r8k"
	default:
		return "resolution.other"
	}
}

// parseWidthHeightFromPixels 解析 "Width: 1 920 pixels / Height: 1 080 pixels" 形式的宽高。
func parseWidthHeightFromPixels(section string) (int, int) {
	width := 0
	height := 0

	if m := reWidthPixels.FindStringSubmatch(section); len(m) >= 3 {
		raw := strings.TrimSpace(m[1] + m[2])
		raw = strings.ReplaceAll(raw, " ", "")
		if v, err := strconv.Atoi(raw); err == nil {
			width = v
		}
	}
	if m := reHeightPixels.FindStringSubmatch(section); len(m) >= 3 {
		raw := strings.TrimSpace(m[1] + m[2])
		raw = strings.ReplaceAll(raw, " ", "")
		if v, err := strconv.Atoi(raw); err == nil {
			height = v
		}
	}
	return width, height
}

// inferResolutionFromTokens 从标题/媒体文本里的标准 token 兜底提取分辨率。
// 使用词边界正则，避免 "23800 kb/s" 这类片段误命中 "8k"。
func inferResolutionFromTokens(text string) string {
	match := strings.TrimSpace(reResolutionToken.FindString(text))
	if match == "" {
		return ""
	}
	switch strings.ToUpper(match) {
	case "8K", "4320P":
		return "resolution.r8k"
	case "4K", "2160P":
		return "resolution.r2160p"
	case "1080I":
		return "resolution.r1080i"
	case "1080P":
		return "resolution.r1080p"
	case "720P":
		return "resolution.r720p"
	case "480P":
		return "resolution.r480p"
	default:
		return ""
	}
}

func inferTeamKey(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "team.other"
	}
	if idx := strings.LastIndex(trimmed, "-"); idx > 0 && idx < len(trimmed)-1 {
		rawTeam := strings.TrimSpace(trimmed[idx+1:])
		if rawTeam != "" {
			return NormalizeTeamKey(rawTeam)
		}
	}
	return "team.other"
}

func normalizeTeamLabel(raw string) string {
	team := strings.TrimSpace(raw)
	if team == "" {
		return ""
	}
	team = strings.Trim(team, "[](){}<> ")
	team = strings.TrimLeft(team, "-@")

	// 与 Python 的标准化阶段对齐：优先使用 @ 后半段做映射输入。
	if strings.Contains(team, "@") {
		parts := strings.Split(team, "@")
		for idx := len(parts) - 1; idx >= 0; idx-- {
			part := strings.TrimSpace(parts[idx])
			part = strings.Trim(part, "[](){}<> ")
			part = strings.TrimLeft(part, "-@")
			if part != "" {
				team = part
				break
			}
		}
	}

	team = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(team, "team."), "TEAM."))
	team = strings.Trim(team, "._- ")
	return strings.TrimSpace(team)
}

func normalizeTeamKey(value string) string {
	// 兼容旧调用点：制作组键统一由 NormalizeTeamKey 负责，未命中一律返回 team.other。
	return NormalizeTeamKey(value)
}

func mergeAndNormalizeTags(tagCSV string, extra []string) []string {
	result := []string{}
	for _, item := range strings.Split(strings.TrimSpace(tagCSV), ",") {
		item = normalizeTag(item)
		if item == "" {
			continue
		}
		result = appendUniqueString(result, item)
	}
	for _, item := range extra {
		item = normalizeTag(item)
		if item == "" {
			continue
		}
		result = appendUniqueString(result, item)
	}
	return result
}

func normalizeTag(tag string) string {
	trimmed := strings.TrimSpace(tag)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "tag.") {
		return "tag." + strings.TrimPrefix(strings.TrimPrefix(trimmed, "tag."), "TAG.")
	}
	if strings.EqualFold(trimmed, "DIY") {
		return "tag.DIY"
	}
	if strings.Contains(trimmed, "中字") {
		return "tag.中字"
	}
	if strings.Contains(trimmed, "HDR") {
		return "tag.HDR"
	}
	if strings.Contains(trimmed, "禁转") {
		return "tag.禁转"
	}
	if strings.Contains(trimmed, "限转") {
		return "tag.限转"
	}
	if strings.Contains(trimmed, "分集") {
		return "tag.分集"
	}
	return "tag." + trimmed
}

func containsString(items []string, item string) bool {
	for _, existing := range items {
		if existing == item {
			return true
		}
	}
	return false
}
