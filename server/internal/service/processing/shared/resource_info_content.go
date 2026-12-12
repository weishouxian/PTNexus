package shared

import "strings"

// ResourceInfoContent 是资源信息库命中后供发布链路复用的内容快照。
//
// 用途：自动发种 / 转种缓存补全 / 源站抓取在请求 PTGen 之前先查资源信息库，
// 命中且内容非空时直接复用，避免同一部作品反复请求豆瓣/财神节点。
// 字段口径：Poster 已是可直接写进种子的 BBCode（[img]url[/img]），Summary 为 PTGen 格式正文。
type ResourceInfoContent struct {
	Poster   string
	Summary  string
	Title    string
	Year     string
	Country  string
	DoubanID string
	ImdbID   string
	TmdbID   string
}

// HasPosterOrSummary 判断快照里是否有可复用的海报或正文。
// 参数/返回：Poster/Summary 任一非空返回 true。
// 失败场景：nil 接收者返回 false。
// 副作用：无。
func (c *ResourceInfoContent) HasPosterOrSummary() bool {
	if c == nil {
		return false
	}
	return c.Poster != "" || c.Summary != ""
}

// ResourceInfoPTGenInput 是发布链路把本次 PTGen 结果写回资源信息库的入参。
//
// 写入口径（用户确认）：PTGen 结果强覆盖——本次非空字段覆盖库内值，本次为空则保留库内原值。
// 参数说明：Poster 为转存图床后的海报（BBCode 或纯链接均可，仓储会剥成纯 URL）；
// Body 为 PTGen 正文；Title/Year/Country 为调用方已知的解析结果，留空时由正文推导。
type ResourceInfoPTGenInput struct {
	Poster      string
	Body        string
	DoubanLink  string
	IMDbLink    string
	TMDbLink    string
	Title       string
	Year        string
	Country     string
	Source      string
	Screenshots string
}

// ResourceInfoLookupFunc 是「按外链查资源信息库」的注入点（避免 repair 反向依赖 persist）。
// 参数/返回：三个外链；未命中返回 nil。
type ResourceInfoLookupFunc func(doubanLink, imdbLink, tmdbLink string) *ResourceInfoContent

// ResourceInfoSaveFunc 是「把 PTGen 结果写回资源信息库」的注入点。
type ResourceInfoSaveFunc func(input ResourceInfoPTGenInput)

// BuildResourceLinks 用三个外部 ID 还原标准外链，供抓取流程在资源信息库命中时补齐缺失外链。
// 参数/返回：doubanID/imdbID/tmdbID 为库内 ID；mediaTypeKey 为种子类型（含 movie 时 TMDb 走 /movie/，
// 否则按 tv 处理）；对应 ID 为空时该链接返回空字符串。
// 失败场景：无。
// 副作用：无。
func BuildResourceLinks(doubanID, imdbID, tmdbID, mediaTypeKey string) (douban, imdb, tmdb string) {
	if id := strings.TrimSpace(doubanID); id != "" {
		douban = "https://movie.douban.com/subject/" + id + "/"
	}
	if id := strings.TrimSpace(imdbID); id != "" {
		imdb = "https://www.imdb.com/title/" + id + "/"
	}
	if id := strings.TrimSpace(tmdbID); id != "" {
		segment := "tv"
		if strings.Contains(strings.ToLower(strings.TrimSpace(mediaTypeKey)), "movie") {
			segment = "movie"
		}
		tmdb = "https://www.themoviedb.org/" + segment + "/" + id
	}
	return douban, imdb, tmdb
}
