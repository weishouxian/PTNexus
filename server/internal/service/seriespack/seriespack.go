package seriespack

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pt-nexus/server/internal/service/processing/title"
)

// 剧集资源坐标：把一颗种子压缩成「同一部剧的哪一季的哪几集」，用于判断
// 「分集种子」与「合集（整季包）种子」是不是同一个资源的不同粒度。
//
// 判定口径：
//   - 系列键（Series + Year）相同，才可能是同一个作品；
//   - 季号相同或任一方未知，才可能落在同一季；
//   - 集号集合做集合比较：一方是真子集 → 同资源不同粒度；完全相等 → 同一粒度（真重复）；不相交 → 不同资源。
//
// 之所以不靠 infohash / 体积：分集与合集的 infohash 必然不同，体积差一个数量级，
// 这两条路都判不出关系。集号集合是目前唯一稳定可得的结构化信号；
// 文件级指纹（同名同大小文件）只作为「确定同源」的加强证据，由调用方在集号判定之后附加。

// Key 描述一颗种子在剧集维度上的坐标。
type Key struct {
	// Series 为归一化后的主标题（作品键）。为空表示这条记录不参与剧集判定。
	Series string
	// Title 为原始主标题（未归一化），仅用于界面展示，不参与比较。
	Title string
	// Year 为年份，可为空；有值时参与系列键，用于区分同名不同年的作品。
	Year string
	// Season 为季号，0 表示未知（无季号 / 跨季）。
	Season int
	// Episodes 为集号集合（升序去重）。空表示没有集号证据。
	Episodes []int
	// Pack 为 true 表示标题或文件列表明确是整季包/合集（全集、COMPLETE、全N集）。
	Pack bool
	// SeasonOnly 为 true 表示只标了季号没有集号（如 "S01"），按整季候选处理。
	SeasonOnly bool
}

// SeriesID 返回系列键：主标题 + 年份。Series 为空时返回空串（不可判定）。
func (k Key) SeriesID() string {
	series := strings.TrimSpace(k.Series)
	if series == "" {
		return ""
	}
	if year := strings.TrimSpace(k.Year); year != "" {
		return series + "|" + year
	}
	return series
}

// Usable 判断这条坐标是否足够参与关系判定：必须有系列键，且至少一方有集号证据。
func (k Key) Usable() bool {
	if k.SeriesID() == "" {
		return false
	}
	return len(k.Episodes) > 0 || k.Pack || k.SeasonOnly
}

// CoversAll 判断当前坐标是否覆盖目标坐标的全部集（整季包无条件覆盖）。
func (k Key) CoversAll(target Key) bool {
	if len(target.Episodes) == 0 {
		return false
	}
	if (k.Pack || k.SeasonOnly) && len(k.Episodes) == 0 {
		return true
	}
	owned := make(map[int]struct{}, len(k.Episodes))
	for _, ep := range k.Episodes {
		owned[ep] = struct{}{}
	}
	for _, ep := range target.Episodes {
		if _, ok := owned[ep]; !ok {
			return false
		}
	}
	return true
}

// Relation 表示两颗种子在剧集维度上的关系。
type Relation int

const (
	// RelUnknown 无法判定（缺系列键或双方都无集号证据）。
	RelUnknown Relation = iota
	// RelDisjoint 不同作品 / 不同季 / 集号无交集。
	RelDisjoint
	// RelEqual 集号集合完全相同：同一粒度，属于真重复。
	RelEqual
	// RelSubset 前者是后者的真子集：前者是被合集包含的分集。
	RelSubset
	// RelSuperset 前者是后者的真超集：前者是覆盖后者的合集。
	RelSuperset
	// RelOverlap 有交集但互不包含（跨集包，或集号解析有误）。
	RelOverlap
)

// String 返回关系的中文名，用于日志与前端提示。
func (r Relation) String() string {
	switch r {
	case RelDisjoint:
		return "不同资源"
	case RelEqual:
		return "同一粒度"
	case RelSubset:
		return "分集（被合集包含）"
	case RelSuperset:
		return "合集（包含分集）"
	case RelOverlap:
		return "部分重叠"
	default:
		return "无法判定"
	}
}

var (
	// 明确的整季包 / 合集标记。
	rePackMarker = regexp.MustCompile(`(?i)\b(?:complete|season\s*pack|batch)\b|全集|合集|全\s*[0-9０-９]{1,4}\s*[集话話期]`)

	// SxxExx：标准剧集标记，逐个收集。
	rePair = regexp.MustCompile(`(?i)\bS([0-9]{1,2})E([0-9]{1,4})`)

	// 紧跟在上一处 SxxExx 之后的集号区间：S01E01-E12 / S01E01-12 / S01E01~E12。
	reRangeAfter = regexp.MustCompile(`(?i)^\s*[-~—]\s*(?:S[0-9]{1,2})?E?([0-9]{1,4})`)

	// 紧跟在上一处 SxxExx 之后连写的集号：S01E01E02E03 / S01E01.E02。
	reNextEpisode = regexp.MustCompile(`(?i)^[.\-_ ]?E([0-9]{1,4})`)

	// 连写的集号串（用于从主标题里清掉残留的 E02E03）。
	reEpisodeRun = regexp.MustCompile(`(?i)\bE[0-9]{1,4}(?:[.\-_ ]?E[0-9]{1,4})*`)

	// 季号：S01 / 第1季 / 第一季 / Season 1。
	reSeasonToken = regexp.MustCompile(`(?i)\bS([0-9]{1,2})\b|第\s*([0-9]{1,2}|[一二三四五六七八九十]{1,3})\s*季|\bSeason\s*([0-9]{1,2})\b`)

	// 中文集号区间：第1-12集 / 第1话至12话。
	reCNEpRange = regexp.MustCompile(`第\s*([0-9０-９]{1,4})\s*[-~—至]\s*([0-9０-９]{1,4})\s*[集话話期]`)

	// 中文单集号：第5集 / 第5话。
	reCNEp = regexp.MustCompile(`第\s*([0-9０-９]{1,4})\s*[集话話期]`)

	// 裸集号：EP05 / E05 / Episode 5。
	reBareEp = regexp.MustCompile(`(?i)\b(?:EP|E|Episode)\s*([0-9]{1,4})\b`)

	// 归一化主标题时剔除的首尾标点与填充符号。
	seriesTrimCutset = " \t-–—~·・_.,;:：；、!！?？\"'“”‘’()（）[]【】{}"

	// 集号上限：超过这个范围视为解析噪声（如年份、码率被当成集号）。
	maxEpisodeNumber = 2000
)

// FromName 从种子名解析剧集坐标。
// 参数/返回：name 为种子名/标题；返回坐标，Series 为空表示无法作为剧集资源判定。
// 失败场景：空名或完全无标题信息时返回零值 Key。
// 副作用：无。
func FromName(name string) Key {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return Key{}
	}
	mainTitle, seasonEpisode, year := titleParts(trimmed)

	key := Key{Series: normalizeSeries(mainTitle), Title: strings.TrimSpace(mainTitle), Year: normalizeYear(year)}

	// 季集组件与整条种名各解析一次再取并集：组件口径更权威，但多集连写（S02E01E02E03）
	// 与中文写法（第05集）在组件里可能只截到第一个，必须由整名解析补齐。
	componentSeason, componentEpisodes, componentSeasonOnly, componentPack := parseSeasonEpisodes(seasonEpisode)
	fullSeason, fullEpisodes, fullSeasonOnly, fullPack := parseSeasonEpisodes(trimmed)

	season := componentSeason
	if season == 0 {
		season = fullSeason
	}
	key.Season = season
	key.Episodes = normalizeEpisodes(append(append([]int{}, componentEpisodes...), fullEpisodes...))
	key.Pack = componentPack || fullPack
	key.SeasonOnly = (componentSeasonOnly || fullSeasonOnly) && len(key.Episodes) == 0
	return key
}

// titleParts 用现有标题解析链路取主标题、季集与年份，保证与发种侧的标题口径一致。
func titleParts(name string) (mainTitle string, seasonEpisode string, year string) {
	components := title.BuildSimpleTitleComponentsWithMediaInfo(name, "", "")
	for _, component := range components {
		if component == nil {
			continue
		}
		key := strings.TrimSpace(toString(component["key"]))
		value := strings.TrimSpace(toString(component["value"]))
		switch key {
		case "主标题":
			if mainTitle == "" {
				mainTitle = value
			}
		case "季集":
			if seasonEpisode == "" {
				seasonEpisode = value
			}
		case "年份":
			if year == "" {
				year = value
			}
		}
	}
	if mainTitle == "" {
		// 组件解析不出主标题时，退化为「剔除方括号与季集标记后的首个分段」。
		mainTitle = name
		if loc := rePair.FindStringIndex(mainTitle); loc != nil {
			mainTitle = mainTitle[:loc[0]] + " " + mainTitle[loc[1]:]
		}
	}
	return mainTitle, seasonEpisode, year
}

// normalizeSeries 归一化主标题：剔除方括号内容、季集/技术残渣，压缩空白并统一小写。
func normalizeSeries(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	text = bracketPattern.ReplaceAllString(text, " ")
	text = rePackMarker.ReplaceAllString(text, " ")
	text = rePair.ReplaceAllString(text, " ")
	text = reSeasonToken.ReplaceAllString(text, " ")
	text = reCNEpRange.ReplaceAllString(text, " ")
	text = reCNEp.ReplaceAllString(text, " ")
	// 多集连写时标题组件只截走第一段（S02E01E02E03 → 主标题残留 "E02E03"），这里补齐清掉。
	text = reEpisodeRun.ReplaceAllString(text, " ")
	text = strings.Join(strings.Fields(text), " ")
	text = strings.Trim(text, seriesTrimCutset)
	if text == "" {
		return ""
	}
	return strings.ToLower(text)
}

// normalizeYear 只接受 4 位年份，其它一律丢弃（避免把集号当成年份）。
func normalizeYear(raw string) string {
	year := strings.TrimSpace(raw)
	if match := reYear.FindString(year); match != "" {
		return match
	}
	return ""
}

var reYear = regexp.MustCompile(`(19|20)[0-9]{2}`)

// bracketPattern 匹配方括号/圆括号包裹的发布组、画质、字幕等信息。
var bracketPattern = regexp.MustCompile(`[\[\(【（][^\[\]\(\)【】（）]*[\]\)】）]`)

// parseSeasonEpisodes 从文本中解析季号、集号集合与整季标记。
// 参数/返回：text 为季集字段或整条种名；返回 (季号, 集号集合, 是否仅季号, 是否整季包)。
// 失败场景：无任何可识别标记时返回 0 / nil / false / false。
// 副作用：无。
func parseSeasonEpisodes(text string) (int, []int, bool, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, nil, false, false
	}
	pack := rePackMarker.MatchString(trimmed)

	season, episodes := extractSEPairs(trimmed)
	if len(episodes) == 0 {
		if cnSeason, cnEpisodes := extractCNEpisodes(trimmed); len(cnEpisodes) > 0 {
			episodes = cnEpisodes
			if season == 0 {
				season = cnSeason
			}
		}
	}
	if len(episodes) == 0 {
		if bare, ok := extractBareEpisodes(trimmed); ok {
			episodes = bare
		}
	}
	if season == 0 {
		season = parseSeasonNumberOnly(trimmed)
	}
	return season, normalizeEpisodes(episodes), season > 0 && len(episodes) == 0, pack
}

// extractSEPairs 收集所有 SxxExx 及其紧随的集号区间，返回季号与集号集合。
// 同一条文本里出现多个季号时把季号归零（视为跨季合集），避免把 S01-S03 误判成单季。
func extractSEPairs(text string) (int, []int) {
	matches := rePair.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return 0, nil
	}
	seasons := map[int]struct{}{}
	episodes := make([]int, 0, len(matches))
	for _, match := range matches {
		season, err := strconv.Atoi(text[match[2]:match[3]])
		if err != nil {
			continue
		}
		episode, err := strconv.Atoi(text[match[4]:match[5]])
		if err != nil || !validEpisode(episode) {
			continue
		}
		seasons[season] = struct{}{}
		episodes = append(episodes, episode)
		if end := match[1]; end < len(text) {
			rest := text[end:]
			if rangeMatch := reRangeAfter.FindStringSubmatch(rest); len(rangeMatch) >= 2 {
				upper, convErr := strconv.Atoi(rangeMatch[1])
				if convErr == nil && validEpisode(upper) && upper > episode {
					for ep := episode + 1; ep <= upper; ep++ {
						episodes = append(episodes, ep)
					}
				}
			}
			// 多集连写（S01E01E02E03）：逐个吃掉紧随其后的 E 集号。
			for {
				next := reNextEpisode.FindStringSubmatch(rest)
				if len(next) < 2 {
					break
				}
				value, convErr := strconv.Atoi(next[1])
				if convErr != nil || !validEpisode(value) {
					break
				}
				episodes = append(episodes, value)
				rest = rest[len(next[0]):]
			}
		}
	}
	season := 0
	if len(seasons) == 1 {
		for value := range seasons {
			season = value
		}
	}
	return season, episodes
}

// extractCNEpisodes 解析中文集号（第1-12集 / 第5集），返回季号与集号集合。
func extractCNEpisodes(text string) (int, []int) {
	for _, match := range reCNEpRange.FindAllStringSubmatch(text, -1) {
		lower, err1 := strconv.Atoi(normalizeDigits(match[1]))
		upper, err2 := strconv.Atoi(normalizeDigits(match[2]))
		if err1 != nil || err2 != nil || !validEpisode(lower) || !validEpisode(upper) || upper < lower {
			continue
		}
		episodes := make([]int, 0, upper-lower+1)
		for ep := lower; ep <= upper; ep++ {
			episodes = append(episodes, ep)
		}
		return parseSeasonNumberOnly(text), episodes
	}
	episodes := make([]int, 0, 2)
	for _, match := range reCNEp.FindAllStringSubmatch(text, -1) {
		value, err := strconv.Atoi(normalizeDigits(match[1]))
		if err != nil || !validEpisode(value) {
			continue
		}
		episodes = append(episodes, value)
	}
	return parseSeasonNumberOnly(text), episodes
}

// extractBareEpisodes 解析裸集号（EP05 / E05 / Episode 5）。
// 仅在没有任何 SxxExx 与中文集号时才启用，避免把编码参数（如 E-AC3）误读成集号。
func extractBareEpisodes(text string) ([]int, bool) {
	matches := reBareEp.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil, false
	}
	episodes := make([]int, 0, len(matches))
	for _, match := range matches {
		value, err := strconv.Atoi(match[1])
		if err != nil || !validEpisode(value) {
			continue
		}
		episodes = append(episodes, value)
	}
	if len(episodes) == 0 {
		return nil, false
	}
	return episodes, true
}

// parseSeasonNumberOnly 只解析季号，支持 S01 / 第1季 / 第一季 / Season 1。
func parseSeasonNumberOnly(text string) int {
	for _, match := range reSeasonToken.FindAllStringSubmatch(text, -1) {
		for idx := 1; idx < len(match); idx++ {
			value := normalizeDigits(strings.TrimSpace(match[idx]))
			if value == "" {
				continue
			}
			if number, err := strconv.Atoi(value); err == nil && number > 0 && number <= 99 {
				return number
			}
			if number, ok := chineseNumber(value); ok {
				return number
			}
		}
	}
	return 0
}

// normalizeEpisodes 去重升序，并剔除明显噪声。
func normalizeEpisodes(episodes []int) []int {
	if len(episodes) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(episodes))
	result := make([]int, 0, len(episodes))
	for _, episode := range episodes {
		if !validEpisode(episode) {
			continue
		}
		if _, exists := seen[episode]; exists {
			continue
		}
		seen[episode] = struct{}{}
		result = append(result, episode)
	}
	if len(result) == 0 {
		return nil
	}
	sort.Ints(result)
	return result
}

func validEpisode(episode int) bool {
	return episode > 0 && episode <= maxEpisodeNumber
}

// normalizeDigits 把全角数字归一为半角。
func normalizeDigits(text string) string {
	var builder strings.Builder
	for _, r := range text {
		if r >= '０' && r <= '９' {
			builder.WriteRune(r - '０' + '0')
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

var chineseDigits = map[rune]int{
	'一': 1, '二': 2, '三': 3, '四': 4, '五': 5,
	'六': 6, '七': 7, '八': 8, '九': 9,
}

// chineseNumber 把「三 / 十 / 十二」等中文数字转成整数（仅支持 1-99）。
func chineseNumber(text string) (int, bool) {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return 0, false
	}
	total := 0
	if runes[0] == '十' {
		total = 10
		runes = runes[1:]
	}
	for _, r := range runes {
		if r == '十' {
			if total == 0 {
				total = 1
			}
			total *= 10
			continue
		}
		digit, ok := chineseDigits[r]
		if !ok {
			return 0, false
		}
		total += digit
	}
	if total <= 0 {
		return 0, false
	}
	return total, true
}

// Relate 判定两颗种子在剧集维度上的关系。
// 参数/返回：a 为待判定种子，b 为对比种子；返回关系枚举。
//
// 判定顺序：
//  1. 任一方缺系列键 → RelUnknown（不参与判定，避免跨剧误拦）；
//  2. 系列键不同 → RelDisjoint；
//  3. 季号都已知且不同 → RelDisjoint（同剧不同季各自独立）；
//  4. 集号集合比较（整季包视为全集）→ Equal / Subset / Superset / Overlap / Disjoint。
//
// 副作用：无。
func Relate(a, b Key) Relation {
	aID, bID := a.SeriesID(), b.SeriesID()
	if aID == "" || bID == "" {
		return RelUnknown
	}
	if aID != bID {
		return RelDisjoint
	}
	if a.Season > 0 && b.Season > 0 && a.Season != b.Season {
		return RelDisjoint
	}
	if !a.Usable() || !b.Usable() {
		// 感觉像剧集但拿不到集号证据：既不能说一样，也不能说不一样。
		if a.Pack || b.Pack || a.SeasonOnly || b.SeasonOnly {
			return RelUnknown
		}
		return RelUnknown
	}

	aPack := (a.Pack || a.SeasonOnly) && len(a.Episodes) == 0
	bPack := (b.Pack || b.SeasonOnly) && len(b.Episodes) == 0
	switch {
	case aPack && bPack:
		return RelEqual
	case aPack:
		return RelSuperset
	case bPack:
		return RelSubset
	}

	overlap, aOnly, bOnly := compareEpisodes(a.Episodes, b.Episodes)
	switch {
	case !overlap:
		return RelDisjoint
	case !aOnly && !bOnly:
		return RelEqual
	case !aOnly:
		return RelSubset
	case !bOnly:
		return RelSuperset
	default:
		return RelOverlap
	}
}

// compareEpisodes 比较两个集号集合，返回 (是否有交集, 前者独有, 后者独有)。
func compareEpisodes(a, b []int) (overlap bool, aOnly bool, bOnly bool) {
	aSet := make(map[int]struct{}, len(a))
	for _, ep := range a {
		aSet[ep] = struct{}{}
	}
	bSet := make(map[int]struct{}, len(b))
	for _, ep := range b {
		bSet[ep] = struct{}{}
	}
	for _, ep := range a {
		if _, ok := bSet[ep]; ok {
			overlap = true
		} else {
			aOnly = true
		}
	}
	for _, ep := range b {
		if _, ok := aSet[ep]; !ok {
			bOnly = true
		}
	}
	return overlap, aOnly, bOnly
}

// EncodeEpisodes 把集号集合编码成紧凑字符串（如 "1-12,15"），用于落库。
// 参数/返回：episodes 为集号集合；返回编码结果，空集合返回空串。
// 副作用：无。
func EncodeEpisodes(episodes []int) string {
	normalized := normalizeEpisodes(episodes)
	if len(normalized) == 0 {
		return ""
	}
	parts := make([]string, 0, 4)
	start, prev := normalized[0], normalized[0]
	for _, ep := range normalized[1:] {
		if ep == prev+1 {
			prev = ep
			continue
		}
		parts = append(parts, encodeRange(start, prev))
		start, prev = ep, ep
	}
	parts = append(parts, encodeRange(start, prev))
	return strings.Join(parts, ",")
}

func encodeRange(start, end int) string {
	if start == end {
		return strconv.Itoa(start)
	}
	return strconv.Itoa(start) + "-" + strconv.Itoa(end)
}

// DecodeEpisodes 还原 EncodeEpisodes 的结果。
// 参数/返回：raw 为编码字符串；返回集号集合，非法片段被忽略。
// 副作用：无。
func DecodeEpisodes(raw string) []int {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	episodes := make([]int, 0, 16)
	for _, part := range strings.Split(text, ",") {
		segment := strings.TrimSpace(part)
		if segment == "" {
			continue
		}
		if strings.Contains(segment, "-") {
			bounds := strings.SplitN(segment, "-", 2)
			lower, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			upper, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 != nil || err2 != nil || !validEpisode(lower) || !validEpisode(upper) || upper < lower {
				continue
			}
			for ep := lower; ep <= upper; ep++ {
				episodes = append(episodes, ep)
			}
			continue
		}
		value, err := strconv.Atoi(segment)
		if err != nil || !validEpisode(value) {
			continue
		}
		episodes = append(episodes, value)
	}
	return normalizeEpisodes(episodes)
}

// toString 读取组件值（组件值可能是 string 或其它标量）。
func toString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	default:
		return ""
	}
}
