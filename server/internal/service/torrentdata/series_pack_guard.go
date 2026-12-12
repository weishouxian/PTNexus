package torrentdata

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/service/acquire/fetch"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
	"github.com/pt-nexus/server/internal/service/seriespack"
)

// 删种前的「合集覆盖」保护。
//
// 背景：一部剧既会按单集发种，也会打包成整季合集发种。两者 infohash 不同、体积差一个数量级，
// 站点侧也不认为它们是重复，所以 dupe 链路永远不会把它们关联起来。
// 但删种时它们必须被当成同一个资源对待：分集种子的文件可能已经完整包含在某个合集里，
// 删掉分集就等于把这份资源从下载器里抹掉了。
//
// 判定分两步：
//  1. 集号集合覆盖（主判据）：同系列键 + 季号相容 + 候选集号集合真包含待删集号集合；
//  2. 文件级指纹（加强确认）：把两颗种子各自的 .torrent 导出解析，比较「文件名+字节数」交集。
//     同一份压制产出的文件必然同名同大小，命中率够高就确认「确实是同一批文件」而不只是同名同季。
//
// 第 2 步依赖下载器可导出种子，远程/代理场景可能失败；失败时保留第 1 步的结论并标记为「未确认」，
// 宁可多提醒一次，也不要在拿不到证据时静默放行。

// 文件指纹确认阈值：待删种子的有效文件里，有多大比例能在候选合集里找到同名同大小的文件。
const seriesPackFingerprintThreshold = 0.8

// 最多对几个候选做指纹确认，避免一次删种导出过多种子。
const seriesPackFingerprintCandidateLimit = 3

// SeriesPackGuard 描述一次删种前的合集覆盖检查结果。
type SeriesPackGuard struct {
	// Blocked 为 true 表示存在覆盖该分集的合集资源。
	Blocked bool `json:"blocked"`
	// Confirmed 为 true 表示已用文件级指纹确认同源（而非仅按集号判定）。
	Confirmed bool `json:"confirmed"`
	// Reason 为可直接展示的拦截说明。
	Reason string `json:"reason"`
	// Resource 为资源称呼（系列名 + 季号），用于前端提示。
	Resource string `json:"resource"`
	// SeriesKey / Season 为跳转「一种多站」筛选该资源全部种子所需的参数。
	SeriesKey string `json:"series_key"`
	Season    int    `json:"season"`
	// Packs 为覆盖该分集的合集种子。
	Packs []SeriesPackMatch `json:"packs"`
}

// SeriesPackMatch 描述一个覆盖待删分集的合集种子。
type SeriesPackMatch struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Episodes string `json:"episodes"`
	Season   int    `json:"season"`
	// Confirmed 表示文件级指纹已确认同源。
	Confirmed bool `json:"confirmed"`
	// FingerprintMatched / FingerprintTotal 为指纹命中数与待删种子的有效文件数（0 表示未取到文件列表）。
	FingerprintMatched int     `json:"fingerprint_matched"`
	FingerprintTotal   int     `json:"fingerprint_total"`
	FingerprintRatio   float64 `json:"fingerprint_ratio"`
	// Note 为单条候选的判定说明。
	Note string `json:"note"`
}

// CheckSeriesPackCoverage 判断待删种子是否已被某个合集资源覆盖。
// 参数/返回：hashes 为准备删除的种子 hash；返回检查结果；无覆盖时返回 Blocked=false 的空结果。
// 失败场景：数据库读取失败时返回 error，由调用方决定是否放行（当前实现按「查询失败不拦截」处理，并记告警）。
// 副作用：可能向下载器导出 .torrent 用于文件级指纹比对（只读操作）。
func (s *TorrentDataService) CheckSeriesPackCoverage(hashes []string) (SeriesPackGuard, error) {
	guard := SeriesPackGuard{}
	if s == nil || s.repo == nil {
		return guard, nil
	}
	targets, err := s.repo.ListTorrentsByHashes(hashes)
	if err != nil {
		return guard, err
	}
	if len(targets) == 0 {
		return guard, nil
	}

	// 本次要删的 hash 全部排除掉：同内容的多条记录互相之间不算「已有合集」。
	deleting := make(map[string]struct{}, len(hashes))
	for _, hash := range hashes {
		deleting[normalizeHash(hash)] = struct{}{}
	}

	seriesKeys := make([]string, 0, len(targets))
	targetKeys := make(map[string]seriespack.Key, len(targets))
	for _, target := range targets {
		key := seriespack.FromName(target.Name)
		if !key.Usable() {
			continue
		}
		targetKeys[normalizeHash(target.Hash)] = key
		seriesKeys = append(seriesKeys, key.SeriesID())
	}
	if len(targetKeys) == 0 {
		return guard, nil
	}

	candidates, err := s.repo.ListSeriesCandidates(seriesKeys)
	if err != nil {
		return guard, err
	}

	// 文件列表按需取一次（同一 hash 只导出一次）。
	fileCache := map[string][]seriespack.File{}
	loadFiles := func(hash, downloaderID string) []seriespack.File {
		normalized := normalizeHash(hash)
		if files, cached := fileCache[normalized]; cached {
			return files
		}
		files := s.exportTorrentFiles(hash, downloaderID)
		fileCache[normalized] = files
		return files
	}

	matches := make([]SeriesPackMatch, 0, 4)
	var confirmedAny bool
	for _, target := range targets {
		targetKey, ok := targetKeys[normalizeHash(target.Hash)]
		if !ok {
			continue
		}
		candidateRows := candidates[targetKey.SeriesID()]
		fingerprintTries := 0
		for _, candidate := range candidateRows {
			if _, isDeleting := deleting[normalizeHash(candidate.Hash)]; isDeleting {
				continue
			}
			if normalizeHash(candidate.Hash) == normalizeHash(target.Hash) {
				continue
			}
			candidateKey := candidate.Key()
			if relation := seriespack.Relate(targetKey, candidateKey); relation != seriespack.RelSubset {
				continue
			}

			match := SeriesPackMatch{
				Hash:     candidate.Hash,
				Name:     candidate.Name,
				Size:     candidate.Size,
				Episodes: candidate.SeriesEpisodes,
				Season:   candidate.SeriesSeason,
				Note:     "集号集合被该合集完整包含",
			}
			if fingerprintTries < seriesPackFingerprintCandidateLimit {
				fingerprintTries++
				targetFiles := loadFiles(target.Hash, target.Downloader)
				candidateFiles := loadFiles(candidate.Hash, candidate.DownloaderID)
				matched, total, ratio := seriespack.Overlap(targetFiles, candidateFiles)
				match.FingerprintMatched = matched
				match.FingerprintTotal = total
				match.FingerprintRatio = ratio
				if total > 0 && ratio >= seriesPackFingerprintThreshold {
					match.Confirmed = true
					confirmedAny = true
					match.Note = fmt.Sprintf("文件级指纹确认同源（%d/%d 个文件同名同大小）", matched, total)
				} else if total > 0 {
					match.Note = fmt.Sprintf("集号集合被包含，但文件指纹只命中 %d/%d，疑似不同压制", matched, total)
				}
			}
			matches = append(matches, match)
		}
	}

	if len(matches) == 0 {
		return guard, nil
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Confirmed != matches[j].Confirmed {
			return matches[i].Confirmed
		}
		return matches[i].Size > matches[j].Size
	})

	// 跳转参数取第一个真正解析出坐标的待删种子（列表首行可能是电影或命名异常）。
	var primary seriespack.Key
	for _, target := range targets {
		if key, ok := targetKeys[normalizeHash(target.Hash)]; ok {
			primary = key
			break
		}
	}
	guard.Blocked = true
	guard.Confirmed = confirmedAny
	guard.Packs = matches
	guard.SeriesKey = primary.SeriesID()
	guard.Season = primary.Season
	guard.Resource = describeSeriesResource(primary)
	guard.Reason = buildSeriesPackReason(guard)
	return guard, nil
}

// exportTorrentFiles 导出下载器里的 .torrent 并解析出文件列表，用于文件级指纹比对。
// 参数/返回：hash 为种子 hash，downloaderID 为所属下载器；返回文件列表，失败时返回 nil。
// 失败场景：下载器缺失、导出失败或解析失败时返回 nil（调用方据此退化为集号判定）。
// 副作用：向下载器发起一次导出请求（只读）。
func (s *TorrentDataService) exportTorrentFiles(hash, downloaderID string) []seriespack.File {
	settings := s.rootConfig()
	downloader, err := downloaderclient.FromConfig(settings, strings.TrimSpace(downloaderID))
	if err != nil {
		return nil
	}
	content, err := downloader.ExportTorrent(hash)
	if err != nil {
		logx.Infof(torrentDataLogModule, "导出种子失败，跳过文件级指纹 hash=%s downloader_id=%s err=%v", hash, downloaderID, err)
		return nil
	}
	meta, err := fetch.ParseTorrentContentMeta(content)
	if err != nil {
		logx.Infof(torrentDataLogModule, "解析种子文件列表失败 hash=%s err=%v", hash, err)
		return nil
	}
	files := make([]seriespack.File, 0, len(meta.Files))
	for _, file := range meta.Files {
		files = append(files, seriespack.File{Name: file.Name, Size: file.Size})
	}
	return files
}

// describeSeriesResource 生成资源称呼：优先「主标题 第N季」。
func describeSeriesResource(key seriespack.Key) string {
	title := strings.TrimSpace(key.Title)
	if title == "" {
		title = strings.TrimSpace(key.Series)
	}
	if title == "" {
		title = "该资源"
	}
	if key.Season > 0 {
		return fmt.Sprintf("%s 第%d季", title, key.Season)
	}
	return title
}

// buildSeriesPackReason 拼装拦截提示文案。
func buildSeriesPackReason(guard SeriesPackGuard) string {
	names := make([]string, 0, len(guard.Packs))
	for idx, pack := range guard.Packs {
		if idx >= 3 {
			names = append(names, fmt.Sprintf("等 %d 个合集", len(guard.Packs)))
			break
		}
		label := strings.TrimSpace(pack.Name)
		if label == "" {
			label = pack.Hash
		}
		names = append(names, fmt.Sprintf("「%s」", label))
	}
	prefix := "该分集已被合集资源覆盖"
	if guard.Confirmed {
		prefix = "该分集的文件已确认包含在合集资源里"
	}
	return fmt.Sprintf("%s：%s。删除分集会丢失这份资源，请先确认合集是否仍在做种。", prefix, strings.Join(names, "、"))
}

// seriesPackCheckTimeout 限制删种检查的整体耗时，避免导出种子过慢拖住删除请求。
const seriesPackCheckTimeout = 20 * time.Second

// CheckSeriesPackCoverageWithTimeout 给 CheckSeriesPackCoverage 套一层超时保护。
// 参数/返回：hashes 为待删 hash；返回检查结果；超时或出错时返回空结果与 false（不阻断删除）。
// 失败场景：超时、查询失败均返回 (空结果, false)。
// 副作用：同 CheckSeriesPackCoverage。
func (s *TorrentDataService) CheckSeriesPackCoverageWithTimeout(hashes []string) (SeriesPackGuard, bool) {
	type outcome struct {
		guard SeriesPackGuard
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		guard, err := s.CheckSeriesPackCoverage(hashes)
		done <- outcome{guard: guard, err: err}
	}()
	select {
	case result := <-done:
		if result.err != nil {
			logx.Warnf(torrentDataLogModule, "合集覆盖检查失败，本次不做保护 hashes=%v err=%v", hashes, result.err)
			return SeriesPackGuard{}, false
		}
		return result.guard, true
	case <-time.After(seriesPackCheckTimeout):
		logx.Warnf(torrentDataLogModule, "合集覆盖检查超时，本次不做保护 hashes=%v", hashes)
		return SeriesPackGuard{}, false
	}
}
