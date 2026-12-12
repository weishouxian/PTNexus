package persist

import (
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

// ResourceInfoBridge 把资源信息库接到发布链路（自动发种 / 转种 / 源站抓取）上。
//
// 背景：自动发种与转种过去每次都直接请求 PTGen（豆瓣 / 财神），同一部作品被多个种子
// 反复抓取，既慢又吃免费额度。资源信息库（resource_info）本来就是这类数据的落库点，
// 只是此前只在「获取资源」页面被写入。现在发布链路统一走这里：
//  1. Lookup：按豆瓣ID > IMDbID > TMDbID 查库，命中且海报或正文非空就直接复用；
//  2. 缺失的字段才去 PTGen；
//  3. 本次 PTGen 拉到的数据用 SavePTGen 强覆盖写回库内。
//
// 实现同时在 map 行（seed_parameters）与指针字段（抓取流程的 ReviewData）两种形态上工作，
// 后者通过 LookupContent / SavePTGenInput 两个导出函数供 repair 包以注入方式使用。
type ResourceInfoBridge struct {
	store ResourceInfoStore
}

// NewResourceInfoBridge 构造资源信息桥接器。
// 参数/返回：store 为资源信息仓储（*repository.MigrateRepository 即可）；nil 时返回 nil。
// 失败场景：store 为 nil 时返回 nil，调用方按「无桥接能力」走原有纯 PTGen 流程。
// 副作用：无。
func NewResourceInfoBridge(store ResourceInfoStore) *ResourceInfoBridge {
	if store == nil {
		return nil
	}
	return &ResourceInfoBridge{store: store}
}

// Lookup 按外链查资源信息库。
// 参数/返回：三个外链（可为空）；命中返回库内记录，未命中返回 nil。
// 失败场景：查库失败仅记日志并返回 nil（不影响主流程）。
// 副作用：仅读取 resource_info 表。
func (b *ResourceInfoBridge) Lookup(doubanLink, imdbLink, tmdbLink string) *repository.ResourceInfo {
	if b == nil || b.store == nil {
		return nil
	}
	doubanID, imdbID, tmdbID := ResourceSeedIDs(doubanLink, imdbLink, tmdbLink)
	if doubanID == "" && imdbID == "" && tmdbID == "" {
		return nil
	}
	info := findResourceInfoByAnyID(b.store, doubanID, imdbID, tmdbID)
	if info == nil {
		logx.Infof(resourceInfoLogModule, "资源信息库未命中 douban_id=%s imdb_id=%s tmdb_id=%s", doubanID, imdbID, tmdbID)
		return nil
	}
	logx.Infof(resourceInfoLogModule, "资源信息库命中 id=%d title=%s poster=%t summary=%t",
		info.ID, strings.TrimSpace(info.Title), strings.TrimSpace(info.PosterURL) != "", strings.TrimSpace(info.Summary) != "")
	return info
}

// LookupContent 按外链查库并转换为发布链路可直接使用的快照（海报已包成 BBCode）。
// 参数/返回：三个外链；命中且海报/正文至少一项非空时返回快照，否则返回 nil。
// 失败场景：查库失败返回 nil。
// 副作用：仅读取 resource_info 表。
func (b *ResourceInfoBridge) LookupContent(doubanLink, imdbLink, tmdbLink string) *processingshared.ResourceInfoContent {
	info := b.Lookup(doubanLink, imdbLink, tmdbLink)
	if info == nil {
		return nil
	}
	poster := repository.WrapPosterURL(strings.TrimSpace(info.PosterURL))
	summary := strings.TrimSpace(info.Summary)
	if poster == "" && summary == "" {
		return nil
	}
	return &processingshared.ResourceInfoContent{
		Poster:   poster,
		Summary:  summary,
		Title:    strings.TrimSpace(info.Title),
		Year:     strings.TrimSpace(info.Year),
		Country:  strings.TrimSpace(info.Country),
		DoubanID: strings.TrimSpace(info.DoubanID),
		ImdbID:   strings.TrimSpace(info.ImdbID),
		TmdbID:   strings.TrimSpace(info.TmdbID),
	}
}

// FillRow 用库内记录补齐种子参数行里空着的海报/正文/外链（只补空，不覆盖已有值）。
// 参数/返回：row 为 seed_parameters 行（原地更新）；info 为命中的库内记录；
// 返回是否补到了海报、是否补到了正文。
// 失败场景：入参为空时返回 false/false。
// 副作用：原地写入 row 的 poster/body/douban_link/imdb_link/tmdb_link。
func FillRowFromResourceInfo(row map[string]any, info *repository.ResourceInfo) (posterFilled, bodyFilled bool) {
	if row == nil || info == nil {
		return false, false
	}
	if strings.TrimSpace(toStringSimple(row["poster"])) == "" {
		if poster := repository.WrapPosterURL(strings.TrimSpace(info.PosterURL)); poster != "" {
			row["poster"] = poster
			posterFilled = true
		}
	}
	if strings.TrimSpace(toStringSimple(row["body"])) == "" {
		if summary := strings.TrimSpace(info.Summary); summary != "" {
			row["body"] = summary
			bodyFilled = true
		}
	}
	// 外链只补空：库内命中的三个 ID 能还原标准链接，用于补齐源站/参数里缺失的项。
	douban, imdb, tmdb := BuildResourceLinks(info, toStringSimple(row["type"]))
	for key, value := range map[string]string{
		"douban_link": douban,
		"imdb_link":   imdb,
		"tmdb_link":   tmdb,
	} {
		if value == "" || strings.TrimSpace(toStringSimple(row[key])) != "" {
			continue
		}
		row[key] = value
	}
	return posterFilled, bodyFilled
}

// SavePTGen 把本次 PTGen 结果强覆盖写入资源信息库。
//
// 口径（用户确认）：PTGen 结果强覆盖。命中已有记录时，本次非空字段覆盖库内值；
// 本次为空的字段保留库内原值，避免一次「只有海报没有正文」的抓取把简介清空。
// 未命中时按常规插入。
//
// 参数/返回：in 为本次结果（海报/正文/外链/标题/年份/国家/来源）。
// 失败场景：三个 ID 都缺失时静默跳过；写库失败仅记日志。
// 副作用：可能更新或插入 resource_info 表记录。
func (b *ResourceInfoBridge) SavePTGen(in processingshared.ResourceInfoPTGenInput) {
	if b == nil || b.store == nil {
		return
	}
	SaveResourceInfoFromPTGen(b.store, in)
}

// SavePTGenInput 供 repair 包以注入方式调用的写库入口（无桥接器实例时的函数形式）。
// 参数/返回：store 为资源信息仓储；in 为本次 PTGen 结果。
// 失败场景：store 为 nil 时静默返回。
// 副作用：可能更新或插入 resource_info 表记录。
func SavePTGenInput(store ResourceInfoStore, in processingshared.ResourceInfoPTGenInput) {
	SaveResourceInfoFromPTGen(store, in)
}

// LookupContent 供 repair 包以注入方式调用的查库入口。
// 参数/返回：store 为资源信息仓储；三个外链；命中且内容非空时返回快照。
// 失败场景：store 为 nil 时返回 nil。
// 副作用：仅读取 resource_info 表。
func LookupContent(store ResourceInfoStore, doubanLink, imdbLink, tmdbLink string) *processingshared.ResourceInfoContent {
	bridge := NewResourceInfoBridge(store)
	if bridge == nil {
		return nil
	}
	return bridge.LookupContent(doubanLink, imdbLink, tmdbLink)
}

// SaveResourceInfoFromPTGen 是强覆盖写入的实现体。
// 参数/返回：store 为资源信息仓储；in 为本次 PTGen 结果。
// 失败场景：三个 ID 都缺失、正文非 PTGen 格式、写库失败时按各自口径跳过或记日志。
// 副作用：可能更新（命中）或插入（未命中）resource_info 表记录。
func SaveResourceInfoFromPTGen(store ResourceInfoStore, in processingshared.ResourceInfoPTGenInput) {
	if store == nil {
		return
	}
	doubanID, imdbID, tmdbID := ResourceSeedIDs(in.DoubanLink, in.IMDbLink, in.TMDbLink)
	if doubanID == "" && imdbID == "" && tmdbID == "" {
		return
	}

	existing := findResourceInfoByAnyID(store, doubanID, imdbID, tmdbID)
	// 同一作品可能只带了其中一条链接，用库内已有的 ID 补齐，避免写库后 ID 变少。
	if existing != nil {
		if doubanID == "" {
			doubanID = strings.TrimSpace(existing.DoubanID)
		}
		if imdbID == "" {
			imdbID = strings.TrimSpace(existing.ImdbID)
		}
		if tmdbID == "" {
			tmdbID = strings.TrimSpace(existing.TmdbID)
		}
	}

	summary := trimMediaInfoTail(strings.TrimSpace(in.Body))
	// 与 SaveResourceInfoFromRow 同口径：非 PTGen 格式正文不入库，
	// 否则会被同作品的后续种子当缓存复用成发布正文。
	if summary != "" && !summaryLooksLikePTGen(summary) {
		preview := []rune(summary)
		if len(preview) > 40 {
			preview = preview[:40]
		}
		logx.Infof(resourceInfoLogModule, "PTGen 结果写库跳过正文（非 PTGen 格式）预览=%s", string(preview))
		summary = ""
	}

	title := resolveResourceTitle(summary, in.Title)
	country := strings.TrimSpace(in.Country)
	if country == "" {
		country = resolveResourceCountry(summary, in.Source)
	}
	year := strings.TrimSpace(in.Year)
	if year == "" {
		year = ResolveResourceYear(summary, title)
	}

	info := &repository.ResourceInfo{
		Title:       strings.TrimSpace(title),
		Year:        year,
		Country:     strings.TrimSpace(country),
		DoubanID:    doubanID,
		ImdbID:      imdbID,
		TmdbID:      tmdbID,
		PosterURL:   strings.TrimSpace(in.Poster),
		Summary:     summary,
		Screenshots: strings.TrimSpace(in.Screenshots),
	}

	if existing == nil {
		if err := store.UpsertResourceInfo(info); err != nil {
			logx.Warnf(resourceInfoLogModule, "PTGen 结果写库失败(插入) douban_id=%s imdb_id=%s tmdb_id=%s err=%v", doubanID, imdbID, tmdbID, err)
			return
		}
		logx.Infof(resourceInfoLogModule, "PTGen 结果已入库 douban_id=%s imdb_id=%s tmdb_id=%s title=%s", doubanID, imdbID, tmdbID, info.Title)
		return
	}

	// 强覆盖：本次为空则保留库内原值。UpdateResourceInfo 是全字段写入，
	// 所以清空前必须先把库内有值、本次没给的字段补回去。
	info.ID = existing.ID
	if info.PosterURL == "" {
		info.PosterURL = existing.PosterURL
	}
	if info.Summary == "" {
		info.Summary = existing.Summary
	}
	if info.Title == "" {
		info.Title = strings.TrimSpace(existing.Title)
	}
	if info.Year == "" {
		info.Year = strings.TrimSpace(existing.Year)
	}
	if info.Country == "" {
		info.Country = strings.TrimSpace(existing.Country)
	}
	if info.Screenshots == "" {
		info.Screenshots = strings.TrimSpace(existing.Screenshots)
	}
	if err := store.UpdateResourceInfo(info); err != nil {
		logx.Warnf(resourceInfoLogModule, "PTGen 结果写库失败(覆盖) id=%d err=%v", existing.ID, err)
		return
	}
	logx.Infof(resourceInfoLogModule, "PTGen 结果已覆盖库内记录 id=%d title=%s", existing.ID, info.Title)
}
