package repair

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
)

const ptgenLogModule = "媒体校验-PTGen"
const movieInfoLogModule = "媒体校验-电影信息"

var (
	reDoubanLink   = regexp.MustCompile(`https?://movie\.douban\.com/subject/\d+/?`)
	reIMDbLink     = regexp.MustCompile(`https?://(?:www\.)?imdb\.com/title/tt\d+/?`)
	reTMDbLink     = regexp.MustCompile(`https?://(?:www\.)?themoviedb\.org/[a-zA-Z]+/\d+/?`)
	reIMDbInFormat = regexp.MustCompile(`https?://(?:www\.)?imdb\.com/title/tt\d+/?`)
	reTMDbInFormat = regexp.MustCompile(`https?://(?:www\.)?themoviedb\.org/[a-zA-Z]+/\d+/?`)
	reDoubanInText = regexp.MustCompile(`https?://movie\.douban\.com/subject/\d+/?`)

	reOgImage      = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:image["'][^>]*content=["']([^"']+)["']`)
	reNbgPoster    = regexp.MustCompile(`(?is)<a[^>]+class=["']nbg["'][^>]*>\s*<img[^>]+src=["']([^"']+)["']`)
	reSummarySpan  = regexp.MustCompile(`(?is)<span[^>]+property=["']v:summary["'][^>]*>(.*?)</span>`)
	reMetaDesc     = regexp.MustCompile(`(?is)<meta[^>]+name=["']description["'][^>]*content=["']([^"']+)["']`)
	reOgDesc       = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:description["'][^>]*content=["']([^"']+)["']`)
	reJSONLDDesc   = regexp.MustCompile(`(?is)"description"\s*:\s*"(.*?)"`)
	reBreakLineTag = regexp.MustCompile(`(?is)<br\s*/?>`)
	reAnyHTMLTag   = regexp.MustCompile(`(?is)<[^>]+>`)
	reMultiSpace   = regexp.MustCompile(`[ \t]+`)
	reMultiNewLine = regexp.MustCompile(`\n{3,}`)
	reDoubanID     = regexp.MustCompile(`/subject/(\d+)`)
	reIMDbID       = regexp.MustCompile(`(tt\d+)`)

	// 豆瓣搜索兜底用：年份 token 与季集 token。
	reSearchYearToken   = regexp.MustCompile(`^(?:19|20)\d{2}$`)
	reSearchSeasonToken = regexp.MustCompile(`(?i)^(?:S\d{1,2}(?:E\d{1,3})?|E\d{1,3}|Season\d{1,2}|Complete|SP\d{1,3}|第.{1,3}季)$`)
	reSearchNameCleaner = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

// FetchMovieInfo 按 mediaType 获取海报或简介，并尽量补全 IMDb/豆瓣/TMDb 链接。
// 参数/返回：mediaType 支持 poster/intro；sourceInfo 为已有外链来源；tokens 为各 PTGen 节点鉴权密钥（键如 cspt_ptgen_token / doubaninfo_appkey）；ptgenNodes 为 PTGen 节点启停配置（为空时使用默认配置）。
// 失败场景：所有来源都无法返回有效数据时返回错误文案。
// 副作用：会访问 PTGen、豆瓣、TMDb 等外部网络接口。
func FetchMovieInfo(mediaType, contentName, subtitle string, sourceInfo map[string]any, tokens map[string]string, ptgenNodes []PTGenNodeSetting) (MovieInfoResult, string) {
	result := resolveMovieInfo(contentName, subtitle, sourceInfo, tokens, ptgenNodes)
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "poster":
		if strings.TrimSpace(result.Poster) == "" {
			logFetchMovieInfoResult("poster", "none", result, "未能获取有效海报")
			return result, "未能获取有效海报，请检查豆瓣/IMDb/TMDb链接或网络连通性。"
		}
		return result, ""
	case "intro":
		if strings.TrimSpace(result.Intro) == "" {
			logFetchMovieInfoResult("intro", "none", result, "未能获取有效简介")
			return result, "未能获取有效简介，请检查豆瓣/IMDb/TMDb链接或网络连通性。"
		}
		return result, ""
	default:
		return result, ""
	}
}

// FetchMovieInfoBundle 一次调用同时取回海报与简介（含外链补全），供抓取流程使用。
// 参数/返回：contentName 为种子标题，subtitle 为副标题（无外链时用于按名称搜索），sourceInfo 为源站外链，tokens/ptgenNodes 为 PTGen 节点配置；返回同时包含 Poster/Intro 与三个外链的结果。
// 失败场景：海报与简介都取不到时返回提示文案；只缺其中一项时仍返回成功，由调用方决定是否保留源站内容。
// 副作用：会访问 PTGen、豆瓣、TMDb、IMDb 等外部网络接口。
//
// 与分别调用 poster/intro 的差别：PTGen 只请求一次，海报与正文同源，外链口径一致。
// 抓取流程统一走本函数，避免两次独立请求返回不同外链、后到的覆盖先到的。
func FetchMovieInfoBundle(contentName, subtitle string, sourceInfo map[string]any, tokens map[string]string, ptgenNodes []PTGenNodeSetting) (MovieInfoResult, string) {
	result := resolveMovieInfo(contentName, subtitle, sourceInfo, tokens, ptgenNodes)
	if strings.TrimSpace(result.Poster) == "" && strings.TrimSpace(result.Intro) == "" {
		return result, "未能获取有效海报与简介，请检查豆瓣/IMDb/TMDb链接或网络连通性。"
	}
	return result, ""
}

// resolveMovieInfo 执行「PTGen → 豆瓣页 → TMDb → IMDb」全链路，同时填充海报与简介。
// 参数/返回：见 FetchMovieInfoBundle；返回结果中 Poster/Intro 可能只命中其一。
// 失败场景：不返回错误，由调用方按字段判空。
// 副作用：会发起外部网络请求。
//
// 外链口径：不再请求 imdb2douban 桥接（*.sqing33.dpdns.org / *.1395251710.workers.dev）。
// 该桥接在家宽/生产网络长期不可达，每个地址固定 12s 超时，一次点击会白等 24~48s；
// 现在直接请求 PTGen，PTGen 返回的豆瓣/IMDb/TMDb 链接有值即覆盖源站外链，为空才保留源站值。
func resolveMovieInfo(contentName, subtitle string, sourceInfo map[string]any, tokens map[string]string, ptgenNodes []PTGenNodeSetting) MovieInfoResult {
	result := MovieInfoResult{
		IMDb:   NormalizeExternalLink(toStringAny(sourceInfo["imdb_link"], ""), reIMDbLink),
		Douban: NormalizeExternalLink(toStringAny(sourceInfo["douban_link"], ""), reDoubanLink),
		TMDb:   NormalizeExternalLink(toStringAny(sourceInfo["tmdb_link"], ""), reTMDbLink),
	}
	tmdbBackfillAttempted := false
	doubanFallbackTried := false

	// 豆瓣链接兜底：豆影默认只做「豆瓣 → 其它」单向映射，必须显式带 douban=1 才启用「IMDb → 豆瓣」反查
	// （节点 URL 已带上该参数）。反查仍拿不到时，再用「片名 + 年份 + 影视类型」去豆瓣官方搜索取唯一命中项。
	// 两条路径都只补空值、不覆盖已有链接。
	ensureDoubanLink := func() {
		if doubanFallbackTried || strings.TrimSpace(result.Douban) != "" {
			return
		}
		doubanFallbackTried = true
		// 优先用豆影的 IMDb → 豆瓣反查（站点自有映射，权威、单次 1~2s）；
		// 未配置 Key / 节点停用 / 无映射时，再走豆瓣官方搜索按片名严格匹配。
		if link, ok := lookupDoubanByIMDb(result.IMDb, tokens, ptgenNodes); ok {
			result.Douban = link
			logx.Infof(movieInfoLogModule, "豆瓣链接按PTGen反查填充 imdb=%s link=%s", CompactLogText(result.IMDb, 120), CompactLogText(link, 160))
			return
		}
		link, ok := findDoubanLinkBySearch(contentName, subtitle, result.TMDb)
		if !ok {
			return
		}
		result.Douban = link
		logx.Infof(movieInfoLogModule, "豆瓣链接按严格校验兜底填充 link=%s", CompactLogText(link, 160))
	}

	format, formatIMDb, formatDouban, formatTMDb, errMsg := fetchPTGenFormat(result, tokens, ptgenNodes)
	if errMsg == "" && strings.TrimSpace(format) != "" {
		poster, intro, imdb, douban, tmdb := parseFormatContent(format, formatIMDb, formatDouban, formatTMDb)
		imdb = firstNonEmpty(imdb, result.IMDb)
		douban = firstNonEmpty(douban, result.Douban)
		tmdb = firstNonEmpty(tmdb, result.TMDb)
		if imdb != result.IMDb || douban != result.Douban || tmdb != result.TMDb {
			logx.Infof(
				movieInfoLogModule,
				"外链按PTGen覆盖 before_imdb=%s before_douban=%s before_tmdb=%s after_imdb=%s after_douban=%s after_tmdb=%s",
				CompactLogText(result.IMDb, 120),
				CompactLogText(result.Douban, 120),
				CompactLogText(result.TMDb, 120),
				CompactLogText(imdb, 120),
				CompactLogText(douban, 120),
				CompactLogText(tmdb, 120),
			)
		}
		result.IMDb = imdb
		result.Douban = douban
		result.TMDb = tmdb
		result.TMDb = firstNonEmpty(
			result.TMDb,
			backfillTMDbByIMDbIfNeeded(result.TMDb, result.IMDb, &tmdbBackfillAttempted, movieInfoLogModule, "PTGen解析后"),
		)
		if strings.TrimSpace(poster) != "" {
			result.Poster = poster
		}
		if strings.TrimSpace(intro) != "" {
			result.Intro = ensureTMDbLinkLineForPTGenIntro(intro, result.TMDb)
		}
		if strings.TrimSpace(result.Poster) != "" && strings.TrimSpace(result.Intro) != "" {
			ensureDoubanLink()
			logFetchMovieInfoResult("bundle", "ptgen", result, "PTGen格式返回海报与简介")
			return result
		}
		logx.Infof(movieInfoLogModule, "PTGen命中但未返回完整内容 poster_non_empty=%t intro_non_empty=%t", strings.TrimSpace(result.Poster) != "", strings.TrimSpace(result.Intro) != "")
	}

	// PTGen 已给出链接但内容不全时，仍有机会补到豆瓣链接，进而用豆瓣页面补齐海报/简介。
	ensureDoubanLink()

	if result.Douban != "" {
		doubanHTML, err := FetchPageWithTimeout(result.Douban)
		if err == nil && doubanHTML != "" {
			if result.IMDb == "" {
				result.IMDb = NormalizeExternalLink(reIMDbInFormat.FindString(doubanHTML), reIMDbLink)
			}
			if result.TMDb == "" {
				result.TMDb = NormalizeExternalLink(reTMDbInFormat.FindString(doubanHTML), reTMDbLink)
			}
			result.TMDb = firstNonEmpty(
				result.TMDb,
				backfillTMDbByIMDbIfNeeded(result.TMDb, result.IMDb, &tmdbBackfillAttempted, movieInfoLogModule, "豆瓣页面解析后"),
			)
			if strings.TrimSpace(result.Poster) == "" {
				if posterURLs := extractPosterURLs(doubanHTML, result.Douban); len(posterURLs) > 0 {
					result.Poster = ToBBCodeImages(posterURLs)
					logFetchMovieInfoResult("poster", "douban", result, "豆瓣页面提取海报")
				}
			}
			// 只有真正解析出剧情概要才组装简介，避免 BuildIntroText 的「暂无可用简介」占位文本
			// 覆盖掉源站已抓到的正文。
			if strings.TrimSpace(result.Intro) == "" {
				if summary := strings.TrimSpace(extractDoubanSummary(doubanHTML)); summary != "" {
					result.Intro = BuildIntroText(contentName, subtitle, summary, BuildSourceLinks(result.IMDb, result.Douban, result.TMDb))
					logFetchMovieInfoResult("intro", "douban", result, "豆瓣页面提取简介")
				}
			}
			if strings.TrimSpace(result.Poster) != "" && strings.TrimSpace(result.Intro) != "" {
				return result
			}
		}
	}

	if strings.TrimSpace(result.Poster) == "" || strings.TrimSpace(result.Intro) == "" {
		result.TMDb = firstNonEmpty(
			result.TMDb,
			backfillTMDbByIMDbIfNeeded(result.TMDb, result.IMDb, &tmdbBackfillAttempted, movieInfoLogModule, "TMDb内容兜底前"),
		)
		if result.TMDb != "" {
			tmdbPoster, tmdbOverview, tmdbIMDb := fetchTMDbDetails(result.TMDb)
			if result.IMDb == "" && tmdbIMDb != "" {
				result.IMDb = tmdbIMDb
			}
			if strings.TrimSpace(result.Poster) == "" && tmdbPoster != "" {
				result.Poster = "[img]" + tmdbPoster + "[/img]"
				logFetchMovieInfoResult("poster", "tmdb_fallback", result, "TMDb兜底返回海报")
			}
			if strings.TrimSpace(result.Intro) == "" && strings.TrimSpace(tmdbOverview) != "" {
				result.Intro = BuildIntroText(contentName, subtitle, tmdbOverview, BuildSourceLinks(result.IMDb, result.Douban, result.TMDb))
				logFetchMovieInfoResult("intro", "tmdb_fallback", result, "TMDb兜底返回简介")
			}
			if strings.TrimSpace(result.Poster) != "" && strings.TrimSpace(result.Intro) != "" {
				return result
			}
		}
	}

	// 纯 IMDb 兜底：当豆瓣/PTGen/TMDb 均未命中时，直接抓取 IMDb 标题页提取海报与剧情简介。
	// 用于种子仅有 IMDb 链接（无豆瓣/无 TMDb）且上游桥接不可达的场景。
	if (strings.TrimSpace(result.Poster) == "" || strings.TrimSpace(result.Intro) == "") && result.IMDb != "" {
		imdbPoster, imdbIntro := fetchIMDbMedia(result.IMDb)
		if strings.TrimSpace(result.Poster) == "" && imdbPoster != "" {
			result.Poster = "[img]" + imdbPoster + "[/img]"
			logFetchMovieInfoResult("poster", "imdb_page", result, "IMDb页面提取海报")
		}
		if strings.TrimSpace(result.Intro) == "" && strings.TrimSpace(imdbIntro) != "" {
			result.Intro = BuildIntroText(contentName, subtitle, imdbIntro, BuildSourceLinks(result.IMDb, result.Douban, result.TMDb))
			logFetchMovieInfoResult("intro", "imdb_page", result, "IMDb页面提取简介")
		}
	}

	if strings.TrimSpace(result.Poster) == "" || strings.TrimSpace(result.Intro) == "" {
		logx.Warnf(
			movieInfoLogModule,
			"获取媒体信息未完全命中 poster=%t intro=%t imdb=%s douban=%s tmdb=%s ptgen_err=%s",
			strings.TrimSpace(result.Poster) != "",
			strings.TrimSpace(result.Intro) != "",
			CompactLogText(result.IMDb, 120),
			CompactLogText(result.Douban, 120),
			CompactLogText(result.TMDb, 120),
			CompactLogText(errMsg, 180),
		)
	}
	return result
}

func logFetchMovieInfoResult(mediaType, source string, result MovieInfoResult, note string) {
	hasPayload := false
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "poster":
		hasPayload = strings.TrimSpace(result.Poster) != ""
	case "intro":
		hasPayload = strings.TrimSpace(result.Intro) != ""
	default:
		hasPayload = strings.TrimSpace(result.Poster) != "" || strings.TrimSpace(result.Intro) != ""
	}

	logx.Infof(
		movieInfoLogModule,
		"获取媒体信息命中 source=%s media_type=%s payload=%t note=%s imdb=%s douban=%s tmdb=%s",
		source,
		mediaType,
		hasPayload,
		note,
		CompactLogText(result.IMDb, 120),
		CompactLogText(result.Douban, 120),
		CompactLogText(result.TMDb, 120),
	)
}

// ptgenResourceLink 决定用哪个外链去请求 PTGen：豆瓣 > IMDb > TMDb。
// 参数/返回：links 为当前已知外链集合；全空时返回空串。
// 判定依据：豆影 douban=1 只支持 IMDb → 豆瓣反查，TMDb 入参永远拿不到豆瓣链接，
// 因此 IMDb 必须优先于 TMDb，否则「删掉豆瓣链接再重新获取」会一直补不回来。
// 副作用：无。
func ptgenResourceLink(links MovieInfoResult) string {
	return firstNonEmpty(links.Douban, links.IMDb, links.TMDb)
}

func fetchPTGenFormat(links MovieInfoResult, tokens map[string]string, ptgenNodes []PTGenNodeSetting) (string, string, string, string, string) {
	// 资源链接优先级：豆瓣 > IMDb > TMDb。
	// IMDb 排在 TMDb 之前，是因为豆影的 douban=1 反查只认 IMDb（TMDb 入参永远不给豆瓣链接）；
	// 用户删掉豆瓣链接后剩下的通常是 IMDb+TMDb，取 IMDb 才能一次请求同时拿回豆瓣与 IMDb。
	resource := ptgenResourceLink(links)
	traceID := fmt.Sprintf("ptgen-%d", time.Now().UnixNano())
	if resource == "" {
		logx.Debugf(
			ptgenLogModule,
			"跳过 PTGen 请求，缺少可用资源链接 流程ID=%s imdb=%s douban=%s tmdb=%s",
			traceID,
			CompactLogText(links.IMDb, 120),
			CompactLogText(links.Douban, 120),
			CompactLogText(links.TMDb, 120),
		)
		return "", "", "", "", ""
	}

	candidates := BuildPTGenCandidates(resource, links.Douban, tokens, ptgenNodes)
	logx.Infof(
		ptgenLogModule,
		"开始请求 PTGen 流程ID=%s 候选数量=%d 资源链接=%s",
		traceID,
		len(candidates),
		CompactLogText(resource, 160),
	)
	if len(candidates) == 0 {
		errMessage := "PTGen 候选节点全部停用或缺少必要配置"
		logx.Warnf(ptgenLogModule, "%s 流程ID=%s", errMessage, traceID)
		return "", "", "", "", errMessage
	}

	lastErr := ""
	for idx, candidate := range candidates {
		logURL := sanitizePTGenCandidateForLog(candidate.URL)
		// 有套餐额度的节点（豆影）先在本地过一遍配额：超限就跳过，直接换下一个候选。
		// 不做这一步的话，自动发种一轮几十条就能把当天 200 次打爆，之后整天都查不到豆瓣信息。
		if ok, reason := ptgenQuotaTake(candidate.NodeID, time.Now()); !ok {
			usedMinute, usedDay := ptgenQuotaUsage(candidate.NodeID, time.Now())
			lastErr = fmt.Sprintf("%s 已被本地频次限制跳过（%s）", candidate.NodeName, reason)
			logx.Warnf(
				ptgenLogModule,
				"PTGen 节点被本地频次限制跳过 流程ID=%s 候选=%d/%d 节点=%s 原因=%s 已用(分钟/天)=%d/%d 地址=%s",
				traceID,
				idx+1,
				len(candidates),
				candidate.NodeName,
				reason,
				usedMinute,
				usedDay,
				logURL,
			)
			continue
		}
		logx.Infof(
			ptgenLogModule,
			"发起 PTGen 请求 流程ID=%s 候选=%d/%d 节点=%s 地址=%s",
			traceID,
			idx+1,
			len(candidates),
			candidate.NodeName,
			logURL,
		)

		outcome := fetchPTGenOutcome(candidate.URL)
		costMs := outcome.ElapsedMS
		if strings.TrimSpace(outcome.Error) != "" {
			lastErr = outcome.Error
			logx.Warnf(ptgenLogModule, "PTGen 请求失败 流程ID=%s 候选=%d/%d 节点=%s 耗时=%dms 地址=%s 错误=%v", traceID, idx+1, len(candidates), candidate.NodeName, costMs, logURL, outcome.Error)
			continue
		}
		format := strings.TrimSpace(outcome.Format)
		if format == "" {
			logx.Warnf(ptgenLogModule, "PTGen 请求返回空格式 流程ID=%s 候选=%d/%d 节点=%s 耗时=%dms 地址=%s", traceID, idx+1, len(candidates), candidate.NodeName, costMs, logURL)
			continue
		}
		logx.Infof(
			ptgenLogModule,
			"PTGen 请求命中 流程ID=%s 候选=%d/%d 节点=%s 耗时=%dms 地址=%s 格式长度=%d imdb=%s douban=%s tmdb=%s",
			traceID,
			idx+1,
			len(candidates),
			candidate.NodeName,
			costMs,
			logURL,
			len([]rune(format)),
			CompactLogText(outcome.IMDb, 120),
			CompactLogText(outcome.Douban, 120),
			CompactLogText(outcome.TMDb, 120),
		)
		return format, outcome.IMDb, outcome.Douban, outcome.TMDb, ""
	}

	if strings.TrimSpace(lastErr) != "" {
		logx.Warnf(ptgenLogModule, "PTGen 候选全部失败，转入后续回退逻辑 流程ID=%s 最后错误=%s", traceID, CompactLogText(lastErr, 240))
	} else {
		logx.Warnf(ptgenLogModule, "PTGen 候选全部未返回有效格式，转入后续回退逻辑 流程ID=%s", traceID)
	}
	return "", "", "", "", lastErr
}

func preferredPTGenMethods(rawURL string) []string {
	parsed, err := neturl.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return []string{http.MethodGet}
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "pt-nexus-ptgen.sqing33.dpdns.org" || host == "pt-nexus-ptgen.1395251710.workers.dev" {
		return []string{http.MethodPost, http.MethodGet}
	}
	return []string{http.MethodGet}
}

func parsePTGenResponse(url, method, body string) (string, string, string, string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", "", "", "", fmt.Errorf("empty response")
	}

	lowerBody := strings.ToLower(body)
	if strings.Contains(lowerBody, "<!doctype html") && strings.Contains(lowerBody, "pt-gen - generate pt descriptions") {
		logx.Debugf(ptgenLogModule, "PTGen 返回首页 HTML，地址=%s 方法=%s 响应预览=%s", sanitizePTGenCandidateForLog(url), method, CompactLogText(body, 200))
		return "", "", "", "", fmt.Errorf("landing html response")
	}

	parsed := map[string]any{}
	if err := json.Unmarshal([]byte(body), &parsed); err == nil {
		if successRaw, exists := parsed["success"]; exists {
			if success, ok := successRaw.(bool); ok && !success {
				return "", "", "", "", fmt.Errorf("api failed: %s", pickFirstString(parsed, "message", "error"))
			}
		}
		if retRaw, exists := parsed["ret"]; exists {
			if retCode := numericToInt(retRaw); retCode != 0 && retCode != 200 {
				return "", "", "", "", fmt.Errorf("api ret=%d msg=%s", retCode, pickFirstString(parsed, "msg", "message", "error"))
			}
		}

		format := pickFirstString(parsed, "format", "content")
		dataMap, _ := parsed["data"].(map[string]any)
		if format == "" && dataMap != nil {
			format = pickFirstString(dataMap, "format", "content")
		}
		if format == "" {
			if strings.Contains(body, "[img]") || strings.Contains(body, "◎") || strings.Contains(body, "❁") {
				format = body
			}
		}
		if format == "" {
			logx.Debugf(ptgenLogModule, "PTGen 返回无可用格式，地址=%s 方法=%s 响应预览=%s", sanitizePTGenCandidateForLog(url), method, CompactLogText(body, 200))
			return "", "", "", "", fmt.Errorf("no format found")
		}

		imdb := NormalizeExternalLink(firstNonEmpty(pickFirstString(parsed, "imdb_link", "imdb"), pickFirstString(dataMap, "imdb_link", "imdb")), reIMDbLink)
		douban := NormalizeExternalLink(firstNonEmpty(pickFirstString(parsed, "douban_link", "douban"), pickFirstString(dataMap, "douban_link", "douban")), reDoubanLink)
		tmdb := NormalizeExternalLink(firstNonEmpty(pickFirstString(parsed, "tmdb_link", "tmdb"), pickFirstString(dataMap, "tmdb_link", "tmdb")), reTMDbLink)
		return format, imdb, douban, tmdb, nil
	}

	if strings.Contains(body, "[img]") || strings.Contains(body, "◎") || strings.Contains(body, "❁") {
		return body, "", "", "", nil
	}
	logx.Debugf(ptgenLogModule, "PTGen 返回内容无法识别，地址=%s 方法=%s 响应预览=%s", sanitizePTGenCandidateForLog(url), method, CompactLogText(body, 200))
	return "", "", "", "", fmt.Errorf("invalid response content")
}

func sanitizePTGenCandidateForLog(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := neturl.Parse(trimmed)
	if err != nil {
		return CompactLogText(trimmed, 260)
	}

	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "cspt.top" {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) >= 4 && parts[0] == "api" && parts[1] == "ptgen" && parts[2] == "query" {
			parts[3] = maskSensitiveToken(parts[3])
			parsed.Path = "/" + strings.Join(parts, "/")
		}
	}
	return CompactLogText(parsed.String(), 260)
}

func maskSensitiveToken(token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "***"
	}
	runes := []rune(trimmed)
	if len(runes) <= 6 {
		return "***"
	}
	return string(runes[:3]) + "***" + string(runes[len(runes)-3:])
}

func parseFormatContent(formatData, providedIMDb, providedDouban, providedTMDb string) (string, string, string, string, string) {
	imdb := NormalizeExternalLink(firstNonEmpty(providedIMDb, reIMDbInFormat.FindString(formatData)), reIMDbLink)
	douban := NormalizeExternalLink(firstNonEmpty(providedDouban, reDoubanInText.FindString(formatData)), reDoubanLink)
	tmdb := NormalizeExternalLink(firstNonEmpty(providedTMDb, reTMDbInFormat.FindString(formatData)), reTMDbLink)

	poster := ""
	if matches := reImgBBCode.FindAllStringSubmatch(formatData, -1); len(matches) > 0 {
		for _, match := range matches {
			if len(match) < 2 {
				continue
			}
			imageURL := strings.TrimSpace(match[1])
			if imageURL != "" {
				poster = "[img]" + imageURL + "[/img]"
				break
			}
		}
	}

	intro := reImgBBCode.ReplaceAllString(formatData, "")
	intro = strings.TrimSpace(intro)
	intro = reMultiNewLine.ReplaceAllString(intro, "\n\n")
	return poster, intro, imdb, douban, tmdb
}

// reTMDbKindID 匹配 TMDb 链接里的类型段与数字 ID，用于覆盖外链时保留原链接的 movie/tv 类型。
var reTMDbKindID = regexp.MustCompile(`(?i)/(movie|tv)/(\d+)`)

// normalizeTMDbLinkKind 保留原链接的 movie/tv 类型，只替换 ID。
// 参数/返回：previous 为源站已有链接，next 为 PTGen 返回链接；任一方缺少类型段时原样返回 next。
// 失败场景：无。
// 副作用：无。
//
// 背景：PTGen 返回的 TMDb 链接可能把剧集标成 movie（或反之），整条覆盖会让发种外链指错类型；
// 类型以源站/标题判定为准，PTGen 只提供更准确的 ID。
func normalizeTMDbLinkKind(previous, next string) string {
	prev := reTMDbKindID.FindStringSubmatch(strings.TrimSpace(previous))
	nxt := reTMDbKindID.FindStringSubmatch(strings.TrimSpace(next))
	if len(prev) < 3 || len(nxt) < 3 || strings.EqualFold(prev[1], nxt[1]) {
		return next
	}
	return "https://www.themoviedb.org/" + strings.ToLower(prev[1]) + "/" + nxt[2]
}

func extractDoubanID(doubanLink string) string {
	match := reDoubanID.FindStringSubmatch(strings.TrimSpace(doubanLink))
	if len(match) >= 2 {
		return match[1]
	}
	return ""
}

func extractIMDbID(imdbLink string) string {
	match := reIMDbID.FindStringSubmatch(strings.TrimSpace(imdbLink))
	if len(match) >= 2 {
		return match[1]
	}
	return ""
}

func backfillTMDbByIMDbIfNeeded(currentTMDb, imdb string, attempted *bool, logModule, stage string) string {
	if strings.TrimSpace(currentTMDb) != "" {
		return strings.TrimSpace(currentTMDb)
	}
	if attempted != nil && *attempted {
		return ""
	}
	normalizedIMDb := NormalizeExternalLink(imdb, reIMDbLink)
	if normalizedIMDb == "" {
		return ""
	}
	if attempted != nil {
		*attempted = true
	}
	module := strings.TrimSpace(logModule)
	if module == "" {
		module = movieInfoLogModule
	}
	logx.Infof(
		module,
		"开始尝试补全TMDb链接 stage=%s imdb=%s",
		stage,
		CompactLogText(normalizedIMDb, 120),
	)
	resolvedTMDb := NormalizeExternalLink(imdbToTMDb(normalizedIMDb), reTMDbLink)
	if resolvedTMDb == "" {
		logx.Warnf(
			module,
			"TMDb链接补全未命中 stage=%s imdb=%s",
			stage,
			CompactLogText(normalizedIMDb, 120),
		)
		return ""
	}
	logx.Infof(
		module,
		"TMDb链接补全命中 stage=%s imdb=%s tmdb=%s",
		stage,
		CompactLogText(normalizedIMDb, 120),
		CompactLogText(resolvedTMDb, 120),
	)
	return resolvedTMDb
}

// ResolveTMDbLinkWithIMDbFallback 规范化现有 TMDb 链接，并在缺失时通过 IMDb 补全。
// 参数/返回：currentTMDb 为已有 TMDb 链接；imdb 为可选 IMDb 链接；logModule/stage 用于补全日志；返回规范化后的 TMDb 详情页链接。
// 失败场景：现有链接无法规范化且 IMDb 补全未命中时返回空字符串。
// 副作用：可能发起 TMDb 查询请求，并打印补全命中/未命中日志。
func ResolveTMDbLinkWithIMDbFallback(currentTMDb, imdb, logModule, stage string) string {
	attempted := false
	normalizedTMDb := NormalizeExternalLink(currentTMDb, reTMDbLink)
	return firstNonEmpty(
		normalizedTMDb,
		backfillTMDbByIMDbIfNeeded(normalizedTMDb, imdb, &attempted, logModule, stage),
	)
}

func imdbToTMDb(imdbLink string) string {
	imdbID := extractIMDbID(imdbLink)
	if imdbID == "" {
		return ""
	}
	apiKey := "0f79586eb9d92afa2b7266f7928b055c"
	apiPath := fmt.Sprintf("/3/find/%s?external_source=imdb_id&api_key=%s", neturl.PathEscape(imdbID), neturl.QueryEscape(apiKey))
	baseURLs := []string{
		"https://api.tmdb.org",
		"https://api.themoviedb.org",
		"http://pt-nexus-proxy.sqing33.dpdns.org/https://api.themoviedb.org",
		"http://pt-nexus-proxy.1395251710.workers.dev/https://api.themoviedb.org",
	}
	for _, base := range baseURLs {
		body, err := FetchPageWithTimeout(base + apiPath)
		if err != nil || strings.TrimSpace(body) == "" {
			continue
		}
		parsed := map[string]any{}
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			continue
		}
		if tmdb := firstTMDbLinkFromFind(parsed); tmdb != "" {
			return tmdb
		}
	}
	return ""
}

func firstTMDbLinkFromFind(parsed map[string]any) string {
	for _, key := range []string{"movie_results", "tv_results"} {
		raw, exists := parsed[key]
		if !exists {
			continue
		}
		arr, ok := raw.([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		first, ok := arr[0].(map[string]any)
		if !ok {
			continue
		}
		id := numericToInt(first["id"])
		if id <= 0 {
			continue
		}
		if key == "movie_results" {
			return fmt.Sprintf("https://www.themoviedb.org/movie/%d", id)
		}
		return fmt.Sprintf("https://www.themoviedb.org/tv/%d", id)
	}
	return ""
}

func fetchTMDbDetails(tmdbLink string) (string, string, string) {
	tmdbLink = strings.TrimSpace(tmdbLink)
	if tmdbLink == "" {
		return "", "", ""
	}
	parsed, err := neturl.Parse(tmdbLink)
	if err != nil {
		return "", "", ""
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 2 {
		return "", "", ""
	}
	mediaType := strings.TrimSpace(segments[0])
	id := strings.TrimSpace(segments[1])
	if mediaType == "" || id == "" {
		return "", "", ""
	}
	apiKey := "0f79586eb9d92afa2b7266f7928b055c"
	baseURLs := []string{
		"https://api.tmdb.org",
		"https://api.themoviedb.org",
		"http://pt-nexus-proxy.sqing33.dpdns.org/https://api.themoviedb.org",
		"http://pt-nexus-proxy.1395251710.workers.dev/https://api.themoviedb.org",
	}
	for _, base := range baseURLs {
		apiURL := fmt.Sprintf("%s/3/%s/%s?api_key=%s&language=zh-CN", base, neturl.PathEscape(mediaType), neturl.PathEscape(id), neturl.QueryEscape(apiKey))
		body, err := FetchPageWithTimeout(apiURL)
		if err != nil || strings.TrimSpace(body) == "" {
			continue
		}
		data := map[string]any{}
		if err := json.Unmarshal([]byte(body), &data); err != nil {
			continue
		}
		posterPath := strings.TrimSpace(pickFirstString(data, "poster_path"))
		overview := strings.TrimSpace(pickFirstString(data, "overview"))
		imdb := NormalizeExternalLink(strings.TrimSpace(pickFirstString(data, "imdb_id")), reIMDbLink)
		if imdb == "" {
			imdb = fetchTMDbExternalIMDb(base, mediaType, id, apiKey)
		}
		poster := ""
		if posterPath != "" {
			poster = "https://image.tmdb.org/t/p/original" + posterPath
		}
		if poster != "" || overview != "" || imdb != "" {
			return poster, overview, imdb
		}
	}
	return "", "", ""
}

func fetchTMDbExternalIMDb(baseURL, mediaType, id, apiKey string) string {
	apiURL := fmt.Sprintf("%s/3/%s/%s/external_ids?api_key=%s", baseURL, neturl.PathEscape(mediaType), neturl.PathEscape(id), neturl.QueryEscape(apiKey))
	body, err := FetchPageWithTimeout(apiURL)
	if err != nil || strings.TrimSpace(body) == "" {
		return ""
	}
	data := map[string]any{}
	if err := json.Unmarshal([]byte(body), &data); err != nil {
		return ""
	}
	return NormalizeExternalLink(strings.TrimSpace(pickFirstString(data, "imdb_id")), reIMDbLink)
}

// fetchIMDbMedia 直接抓取 IMDb 标题页，提取 og:image 海报与剧情简介，作为纯 IMDb 资源的兜底来源。
// 参数/返回：imdbLink 为 IMDb 标题链接；命中返回海报直链与简介文本，未命中返回两个空字符串。
// 失败场景：IMDb 不可达或页面未返回有效字段时返回空（交由上层继续报错）。
// 副作用：会发起对 www.imdb.com 的网络请求。
func fetchIMDbMedia(imdbLink string) (string, string) {
	normalized := NormalizeExternalLink(imdbLink, reIMDbLink)
	if normalized == "" {
		return "", ""
	}
	html, err := FetchPageWithTimeout(normalized)
	if err != nil || strings.TrimSpace(html) == "" {
		logx.Warnf(movieInfoLogModule, "IMDb 标题页抓取失败 imdb=%s err=%v", CompactLogText(normalized, 120), err)
		return "", ""
	}
	poster := ""
	if m := reOgImage.FindStringSubmatch(html); len(m) >= 2 {
		poster = strings.TrimSpace(m[1])
	}
	desc := ""
	if m := reOgDesc.FindStringSubmatch(html); len(m) >= 2 {
		desc = sanitizeHTMLText(m[1], false)
	}
	if desc == "" {
		if m := reJSONLDDesc.FindStringSubmatch(html); len(m) >= 2 {
			desc = sanitizeHTMLText(m[1], false)
		}
	}
	return poster, desc
}

func extractPosterURLs(pageHTML string, baseURL string) []string {
	urls := make([]string, 0, 2)
	if strings.TrimSpace(pageHTML) == "" {
		return urls
	}
	for _, re := range []*regexp.Regexp{reOgImage, reNbgPoster} {
		match := re.FindStringSubmatch(pageHTML)
		if len(match) < 2 {
			continue
		}
		url := AbsolutizeURL(baseURL, strings.TrimSpace(match[1]))
		if url != "" {
			urls = appendUniqueStringLocal(urls, url)
		}
	}
	return urls
}

func extractDoubanSummary(pageHTML string) string {
	if strings.TrimSpace(pageHTML) == "" {
		return ""
	}
	if match := reSummarySpan.FindStringSubmatch(pageHTML); len(match) >= 2 {
		summary := sanitizeHTMLText(match[1], true)
		if summary != "" {
			return summary
		}
	}
	if match := reMetaDesc.FindStringSubmatch(pageHTML); len(match) >= 2 {
		return sanitizeHTMLText(match[1], false)
	}
	return ""
}

// ExtractDoubanSummary 从豆瓣详情页 HTML 中提取简介文本。
func ExtractDoubanSummary(pageHTML string) string {
	return extractDoubanSummary(pageHTML)
}

func sanitizeHTMLText(input string, keepLineBreak bool) string {
	text := input
	if keepLineBreak {
		text = reBreakLineTag.ReplaceAllString(text, "\n")
	}
	text = reAnyHTMLTag.ReplaceAllString(text, "")
	text = html.UnescapeString(text)
	lines := strings.Split(text, "\n")
	cleanLines := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(reMultiSpace.ReplaceAllString(line, " "))
		if trimmed == "" {
			continue
		}
		cleanLines = append(cleanLines, trimmed)
	}
	joined := strings.Join(cleanLines, "\n")
	joined = reMultiNewLine.ReplaceAllString(joined, "\n\n")
	return strings.TrimSpace(joined)
}

// BuildSourceLinks 构建简介末尾的来源链接列表。
func BuildSourceLinks(imdb, douban, tmdb string) []string {
	links := make([]string, 0, 3)
	if imdb != "" {
		links = append(links, "IMDb: "+imdb)
	}
	if douban != "" {
		links = append(links, "豆瓣: "+douban)
	}
	if tmdb != "" {
		links = append(links, "TMDb: "+tmdb)
	}
	return links
}

// BuildIntroText 组装统一格式的简介文案。
func BuildIntroText(contentName, subtitle, summary string, sourceLinks []string) string {
	title := firstNonEmpty(strings.TrimSpace(contentName), strings.TrimSpace(subtitle), "未知标题")
	sections := []string{"【简介】", title}

	if summary != "" {
		sections = append(sections, "", summary)
	} else {
		sections = append(sections, "", "暂无可用简介，已保留基础信息。")
	}
	if len(sourceLinks) > 0 {
		sections = append(sections, "", strings.Join(sourceLinks, "\n"))
	}
	return strings.TrimSpace(strings.Join(sections, "\n"))
}

func ensureTMDbLinkLineForPTGenIntro(introText, tmdbLink string) string {
	trimmedIntro := strings.TrimSpace(introText)
	normalizedTMDb := NormalizeExternalLink(tmdbLink, reTMDbLink)
	if trimmedIntro == "" || normalizedTMDb == "" {
		return trimmedIntro
	}
	if reTMDbInFormat.FindString(trimmedIntro) != "" {
		return trimmedIntro
	}
	compactIntro := strings.ToLower(strings.ReplaceAll(trimmedIntro, " ", ""))
	if strings.Contains(compactIntro, "tmdb链接") {
		return trimmedIntro
	}
	lines := strings.Split(trimmedIntro, "\n")
	insertAt := -1
	hasIMDbOrDoubanLink := false
	for idx, line := range lines {
		compactLine := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(line), " ", ""))
		if strings.Contains(compactLine, "豆瓣链接") || strings.Contains(compactLine, "imdb链接") {
			hasIMDbOrDoubanLink = true
			insertAt = idx
		}
	}
	if !hasIMDbOrDoubanLink {
		return trimmedIntro
	}
	prefix := detectIntroFieldPrefix(lines, insertAt)
	insertLine := prefix + "TMDB链接  " + normalizedTMDb
	if insertAt < 0 {
		lines = append(lines, insertLine)
		return strings.TrimSpace(strings.Join(lines, "\n"))
	}

	expanded := make([]string, 0, len(lines)+1)
	expanded = append(expanded, lines[:insertAt+1]...)
	expanded = append(expanded, insertLine)
	expanded = append(expanded, lines[insertAt+1:]...)
	return strings.TrimSpace(strings.Join(expanded, "\n"))
}

func detectIntroFieldPrefix(lines []string, preferredIndex int) string {
	detectFromLine := func(line string) string {
		trimmed := strings.TrimSpace(line)
		for _, symbol := range []string{"◎", "❁"} {
			if strings.HasPrefix(trimmed, symbol) {
				return symbol
			}
		}
		return ""
	}

	if preferredIndex >= 0 && preferredIndex < len(lines) {
		if symbol := detectFromLine(lines[preferredIndex]); symbol != "" {
			return symbol
		}
	}

	for _, line := range lines {
		compactLine := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(line), " ", ""))
		if strings.Contains(compactLine, "豆瓣链接") || strings.Contains(compactLine, "imdb链接") {
			if symbol := detectFromLine(line); symbol != "" {
				return symbol
			}
		}
	}

	for _, line := range lines {
		if symbol := detectFromLine(line); symbol != "" {
			return symbol
		}
	}
	return "◎"
}

func pickFirstString(source map[string]any, keys ...string) string {
	if source == nil {
		return ""
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		value, exists := source[key]
		if !exists {
			continue
		}
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return strings.TrimSpace(typed)
			}
		case fmt.Stringer:
			text := strings.TrimSpace(typed.String())
			if text != "" {
				return text
			}
		}
	}
	return ""
}

func numericToInt(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case float32:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case int32:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return parsed
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// doubanSuggestItem 描述豆瓣官方搜索建议接口返回的单条候选。
// 注意：接口的 Type 字段实测恒为 "movie"（剧集也返回 movie），不能用来判定影视类型；
// 剧集只能靠 Episode（集数）或标题里的「… 第N季」来识别。
type doubanSuggestItem struct {
	Title    string `json:"title"`
	SubTitle string `json:"sub_title"`
	Year     string `json:"year"`
	Type     string `json:"type"`
	Episode  string `json:"episode"`
	ID       string `json:"id"`
}

// searchStopTokens 是片名切片时的截断词：命中即视为「片名到此结束」。
// 覆盖分辨率/来源/编码/音轨/HDR/压制标记与常见语言标记，避免把 1080p、WEB-DL 之类带进搜索词。
var searchStopTokens = map[string]struct{}{
	// 分辨率
	"2160p": {}, "1080p": {}, "1080i": {}, "720p": {}, "480p": {}, "4k": {}, "8k": {}, "2k": {}, "uhd": {},
	// 来源/媒介
	"bluray": {}, "blu-ray": {}, "bdrip": {}, "brrip": {}, "bdmv": {}, "webrip": {}, "web-dl": {}, "webdl": {},
	"web": {}, "hdtv": {}, "hdrip": {}, "dvd": {}, "dvdrip": {}, "remux": {}, "encode": {}, "iso": {},
	// 视频编码
	"x264": {}, "x265": {}, "h264": {}, "h265": {}, "hevc": {}, "avc": {}, "av1": {}, "vc-1": {},
	"vc1": {}, "mpeg2": {}, "mpeg4": {}, "10bit": {}, "8bit": {}, "hi10p": {},
	// 音频
	"aac": {}, "ac3": {}, "eac3": {}, "e-ac-3": {}, "dd": {}, "ddp": {}, "dd+": {}, "dts": {},
	"dts-hd": {}, "dtshd": {}, "dts-x": {}, "truehd": {}, "atmos": {}, "flac": {}, "lpcm": {}, "pcm": {},
	"opus": {}, "mp3": {},
	// HDR
	"hdr": {}, "hdr10": {}, "hdr10+": {}, "dovi": {}, "dv": {}, "sdr": {},
	// 压制/版本标记
	"repack": {}, "proper": {}, "complete": {}, "internal": {}, "limited": {}, "extended": {},
	"uncut": {}, "remaster": {}, "remastered": {}, "multi": {}, "dual": {}, "subs": {}, "sub": {},
	// 语言/字幕
	"chs": {}, "cht": {}, "eng": {}, "chinese": {}, "国语": {}, "粤语": {}, "中字": {}, "简繁": {}, "双语": {},
}

// splitContentNameForSearch 从种子标题里切出「片名 / 年份 / 是否剧集」，供豆瓣搜索使用。
// 参数/返回：contentName 为原始标题（可含扩展名、点分隔、方括号）；返回片名（空格分隔）、四位年份、是否含季集标记。
// 失败场景：标题为空或片名被年份/技术词吃光时返回空片名，由调用方决定是否改用副标题。
// 副作用：无。
func splitContentNameForSearch(contentName string) (base string, year string, isTV bool) {
	text := strings.TrimSpace(contentName)
	if text == "" {
		return "", "", false
	}
	lower := strings.ToLower(text)
	for _, ext := range []string{".mkv", ".mp4", ".ts", ".m2ts", ".iso", ".avi", ".rmvb", ".wmv"} {
		if strings.HasSuffix(lower, ext) {
			text = text[:len(text)-len(ext)]
			break
		}
	}
	replaced := strings.NewReplacer(
		".", " ", "_", " ", "[", " ", "]", " ", "(", " ", ")", " ", "{", " ", "}", " ", "/", " ",
	).Replace(text)
	tokens := strings.Fields(replaced)

	baseEnd := -1
	for idx, token := range tokens {
		trimmed := strings.Trim(token, "-&+,;")
		if trimmed == "" {
			continue
		}
		if reSearchYearToken.MatchString(trimmed) {
			if year == "" {
				year = trimmed
			}
			if baseEnd < 0 {
				baseEnd = idx
			}
			continue
		}
		if reSearchSeasonToken.MatchString(trimmed) {
			isTV = true
			if baseEnd < 0 {
				baseEnd = idx
			}
			continue
		}
		if _, stop := searchStopTokens[strings.ToLower(trimmed)]; stop {
			if baseEnd < 0 {
				baseEnd = idx
			}
		}
	}
	if baseEnd < 0 {
		baseEnd = len(tokens)
	}
	base = strings.TrimSpace(strings.Join(tokens[:baseEnd], " "))
	return base, year, isTV
}

// normalizeNameForMatch 把片名压成只含字母/数字/汉字的形式，用于严格相等比较。
// 参数/返回：大小写、空格、标点、全半角差异都会被抹平。
// 失败场景：输入为空时返回空串。
// 副作用：无。
func normalizeNameForMatch(value string) string {
	return strings.ToLower(reSearchNameCleaner.ReplaceAllString(strings.TrimSpace(value), ""))
}

// doubanSuggestLooksTV 判断一条豆瓣候选是否是剧集：接口 Type 不可信，只能看集数或标题里的「第N季」。
// 参数/返回：item 为候选；是剧集返回 true。
// 失败场景：无。
// 副作用：无。
func doubanSuggestLooksTV(item doubanSuggestItem) bool {
	if strings.TrimSpace(item.Episode) != "" {
		return true
	}
	title := strings.TrimSpace(item.Title)
	return strings.Contains(title, "季") || strings.Contains(title, "电视剧")
}

// pickDoubanSuggest 在豆瓣搜索候选里挑出唯一严格匹配项。
// 参数/返回：items 为候选；base 为标题切出的片名，subtitle 为副标题，year 为四位年份，wantType 为 movie/tv（空表示不限）。
// 匹配口径（全部满足才算命中）：
//   - 年份相等（year 非空时）；
//   - 片名与候选的中文名或原名完全一致（base 与 subtitle 任一命中即可，不做模糊包含）；
//   - 影视类型与 wantType 一致（用集数/「第N季」判定，不用接口的 Type 字段）。
//
// 失败场景：没有命中或命中多条（存在歧义）时返回 false，交由调用方保持豆瓣为空。
// 副作用：无。
func pickDoubanSuggest(items []doubanSuggestItem, base, subtitle, year, wantType string) (string, bool) {
	baseKey := normalizeNameForMatch(base)
	subtitleKey := normalizeNameForMatch(subtitle)
	if baseKey == "" && subtitleKey == "" {
		return "", false
	}
	matched := make([]doubanSuggestItem, 0, 2)
	seenIDs := map[string]struct{}{}
	for _, item := range items {
		if year != "" && strings.TrimSpace(item.Year) != year {
			continue
		}
		titleKey := normalizeNameForMatch(item.Title)
		itemSubKey := normalizeNameForMatch(item.SubTitle)
		nameOK := (baseKey != "" && (titleKey == baseKey || itemSubKey == baseKey)) ||
			(subtitleKey != "" && (titleKey == subtitleKey || itemSubKey == subtitleKey))
		if !nameOK {
			continue
		}
		if wantType == "tv" && !doubanSuggestLooksTV(item) {
			continue
		}
		if wantType == "movie" && doubanSuggestLooksTV(item) {
			continue
		}
		if item.ID == "" {
			continue
		}
		if _, dup := seenIDs[item.ID]; dup {
			continue
		}
		seenIDs[item.ID] = struct{}{}
		matched = append(matched, item)
	}
	if len(matched) != 1 {
		if len(matched) > 1 {
			logx.Infof(movieInfoLogModule, "豆瓣搜索命中多条，放弃填充 count=%d base=%s year=%s type=%s", len(matched), CompactLogText(base, 80), year, wantType)
		}
		return "", false
	}
	return "https://movie.douban.com/subject/" + matched[0].ID + "/", true
}

// fetchDoubanSuggest 调用豆瓣官方搜索建议接口，返回候选列表。
// 参数/返回：query 为搜索词；返回解析后的候选，接口异常时为错误。
// 失败场景：状态码非 200、响应非 JSON、超时（6s）时返回错误。
// 副作用：发起外部 HTTP 请求。
func fetchDoubanSuggest(query string) ([]doubanSuggestItem, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, fmt.Errorf("empty douban query")
	}
	endpoint := "https://movie.douban.com/j/subject_suggest?q=" + neturl.QueryEscape(trimmed)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	// 豆瓣搜索接口对无 UA 的请求会拒绝，这里固定一个常见浏览器 UA。
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0 Safari/537.36")
	req.Header.Set("Referer", "https://movie.douban.com/")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("douban suggest http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	items := make([]doubanSuggestItem, 0, 8)
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("douban suggest decode: %w", err)
	}
	return items, nil
}

// findDoubanLinkBySearch 按「片名/副标题 + 年份 + 影视类型」到豆瓣搜索里补一个豆瓣链接。
// 参数/返回：contentName 为种子标题，subtitle 为副标题，tmdbLink 用于判定电影/剧集；命中时返回豆瓣链接。
// 失败场景：网络失败、无候选、候选不唯一或年份/类型/片名对不上时返回 false（宁可不填也不错填）。
// 副作用：最多发起两次豆瓣搜索请求。
func findDoubanLinkBySearch(contentName, subtitle, tmdbLink string) (string, bool) {
	base, year, isTV := splitContentNameForSearch(contentName)
	wantType := ""
	switch {
	case strings.Contains(tmdbLink, "/tv/"):
		wantType = "tv"
	case strings.Contains(tmdbLink, "/movie/"):
		wantType = "movie"
	case isTV:
		wantType = "tv"
	}
	trimmedSubtitle := strings.TrimSpace(subtitle)
	if strings.TrimSpace(base) == "" {
		base = trimmedSubtitle
	}
	if strings.TrimSpace(base) == "" && trimmedSubtitle == "" {
		return "", false
	}

	queries := make([]string, 0, 2)
	seenQueries := map[string]struct{}{}
	for _, candidate := range []string{base, trimmedSubtitle} {
		q := strings.TrimSpace(candidate)
		if q == "" {
			continue
		}
		key := strings.ToLower(q)
		if _, dup := seenQueries[key]; dup {
			continue
		}
		seenQueries[key] = struct{}{}
		queries = append(queries, q)
	}

	for _, query := range queries {
		items, err := fetchDoubanSuggest(query)
		if err != nil {
			logx.Warnf(movieInfoLogModule, "豆瓣搜索失败 query=%s err=%v", CompactLogText(query, 80), err)
			continue
		}
		if link, ok := pickDoubanSuggest(items, base, trimmedSubtitle, year, wantType); ok {
			logx.Infof(
				movieInfoLogModule,
				"豆瓣搜索命中 query=%s base=%s year=%s type=%s candidates=%d link=%s",
				CompactLogText(query, 80),
				CompactLogText(base, 80),
				year,
				wantType,
				len(items),
				link,
			)
			return link, true
		}
		logx.Infof(
			movieInfoLogModule,
			"豆瓣搜索无严格命中 query=%s base=%s year=%s type=%s candidates=%d",
			CompactLogText(query, 80),
			CompactLogText(base, 80),
			year,
			wantType,
			len(items),
		)
	}
	return "", false
}

// lookupDoubanByIMDb 用豆影 PTGen 的 douban=1 反查能力，把 IMDb ID 换成豆瓣链接。
// 参数/返回：imdb 为 IMDb 链接或裸 tt ID；tokens 用于取豆影 API Key；ptgenNodes 用于判断该节点是否启用。
// 失败场景：Key 未配置、节点停用、IMDb 无效、请求失败或返回里没有豆瓣链接时返回 false。
// 副作用：发起一次外部 HTTP 请求（约 1~2s，消耗一次豆影额度）。
func lookupDoubanByIMDb(imdb string, tokens map[string]string, ptgenNodes []PTGenNodeSetting) (string, bool) {
	id := reIMDbID.FindString(strings.TrimSpace(imdb))
	if id == "" {
		return "", false
	}
	key := strings.TrimSpace(tokens["doubaninfo_appkey"])
	if key == "" {
		return "", false
	}
	enabled := false
	for _, node := range ptgenNodes {
		if node.ID == "doubaninfo" {
			enabled = node.Enabled
			break
		}
	}
	if !enabled {
		return "", false
	}
	// 豆影有每日/每分钟额度，这里同样先过配额：超限就不查，交给上层回退逻辑。
	if ok, reason := ptgenQuotaTake("doubaninfo", time.Now()); !ok {
		logx.Infof(movieInfoLogModule, "豆瓣反查跳过（豆影已达本地频次限制）imdb=%s 原因=%s", id, reason)
		return "", false
	}

	requestURL := fmt.Sprintf(
		"https://doubaninfo.com/api/v1_douban.php?key=%s&url=%s&format&douban=1",
		neturl.QueryEscape(key),
		neturl.QueryEscape(id),
	)
	outcome := fetchPTGenOutcome(requestURL)
	if strings.TrimSpace(outcome.Error) != "" {
		logx.Warnf(movieInfoLogModule, "豆瓣反查失败 imdb=%s 耗时=%dms 错误=%s", id, outcome.ElapsedMS, CompactLogText(outcome.Error, 200))
		return "", false
	}
	link := NormalizeExternalLink(firstNonEmpty(outcome.Douban, reDoubanInText.FindString(outcome.Format)), reDoubanLink)
	if link == "" {
		logx.Infof(movieInfoLogModule, "豆瓣反查无映射 imdb=%s 耗时=%dms", id, outcome.ElapsedMS)
		return "", false
	}
	logx.Infof(movieInfoLogModule, "豆瓣反查命中 imdb=%s 耗时=%dms link=%s", id, outcome.ElapsedMS, CompactLogText(link, 160))
	return link, true
}
