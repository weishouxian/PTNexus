package persist

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/repository"
	parser "github.com/pt-nexus/server/internal/service/acquire/extract"
)

const resourceInfoLogModule = "迁移-资源信息"

var (
	doubanIDPattern = regexp.MustCompile(`movie\.douban\.com/subject/(\d+)`)
	imdbIDPattern   = regexp.MustCompile(`tt\d{7,10}`)
	tmdbIDPattern   = regexp.MustCompile(`themoviedb\.org/(?:movie|tv)/(\d+)`)
	yearPattern     = regexp.MustCompile(`(?:19|20)\d{2}`)
	// 从简介正文中按行提取“译名 / 产地”原始值（兼容 ◎ 标记与全角空格）。
	translatedNamePattern   = regexp.MustCompile(`(?im)^[◎❁]?\s*译\s*名\s*[:：]?\s*(.+?)(?:\r?\n|$)`)
	countryFromIntroPattern = regexp.MustCompile(`(?im)^[◎❁]?\s*(?:制\s*片\s*国\s*家/地\s*区|国\s*家|地\s*区|产\s*地)\s*[:：]?\s*(.+?)(?:\r?\n|$)`)
	// ptgenSummaryHeadPattern 匹配 PTGen 正文的固定首行（`◎片　　名`，兼容全角空格）。
	ptgenSummaryHeadPattern = regexp.MustCompile(`^[◎❁]\s*片\s*名`)

	// introTitlePatterns 是候选标题行：片名 > 译名 > 原名。
	// 两个 PTGen 节点的「片名/译名」语义相反（豆影片名是外文、财神片名是中文原名），
	// 所以不能固定用某一行，而是给候选打分后取简体中文最完整的那条，见 pickResourceTitle。
	introTitlePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?im)^[◎❁]?\s*片\s*名\s*[:：]?\s*(.+?)(?:\r?\n|$)`),
		regexp.MustCompile(`(?im)^[◎❁]?\s*译\s*名\s*[:：]?\s*(.+?)(?:\r?\n|$)`),
		regexp.MustCompile(`(?im)^[◎❁]?\s*原\s*名\s*[:：]?\s*(.+?)(?:\r?\n|$)`),
	}
	// seasonPrefixPattern 匹配「第二季 Stranger Things Season 2」这类以季数开头的伪标题。
	seasonPrefixPattern = regexp.MustCompile(`^(?:第\s*[0-9０-９一二三四五六七八九十]+\s*[季期部篇]|season\s*[0-9]+|part\s*[0-9]+)`)
	// regionSuffixPattern 匹配标题末尾的地区标注（`盗音天才(台)`、`爱你致死不渝(港/台)`）。
	// 只认地区词，避免误剥「(上)(下)」这类分卷标注。
	regionSuffixPattern = regexp.MustCompile(`(?i)\s*[（(\[]\s*(?:中国大陆|中国香港|中国台湾|大陆|香港|台湾|港|台|澳|日|韩|美|英|法|德|意)` +
		`(?:\s*[/／]\s*(?:中国大陆|中国香港|中国台湾|大陆|香港|台湾|港|台|澳|日|韩|美|英|法|德|意))*\s*[）)\]]\s*$`)
	// digitSlashPattern 匹配数字之间的斜杠——`1/2次同床` 是片名的一部分，不能当分隔符。
	digitSlashPattern = regexp.MustCompile(`([0-9０-９])[/／]([0-9０-９])`)
	cjkPattern        = regexp.MustCompile(`[\x{4e00}-\x{9fff}\x{3400}-\x{4dbf}]`)
	kanaPattern       = regexp.MustCompile(`[\x{3040}-\x{30ff}]`)
	// mediaInfoTailPattern 匹配简介尾部混入的 MediaInfo 技术参数块首行。
	// 源站把 MediaInfo 贴在简介后面时，PTGen 正文会突然接上 `Quote:General` / `Unique ID : …`；
	// 实测一条 12166 字的记录里 97% 是这类参数，且会被后续种子当简介缓存复用。
	mediaInfoTailPattern = regexp.MustCompile(`(?im)^[ \t\x{00a0}]*(?:quote[ \t]*[:：]?[ \t]*general|general[ \t\x{00a0}]*$|unique id[ \t\x{00a0}]*[:：]|complete name[ \t\x{00a0}]*[:：]|format[ \t\x{00a0}]*[:：][ \t\x{00a0}]*matroska)`)
)

// summaryLooksLikePTGen 判断一段正文是否为 PTGen 生成格式（首行为 `◎片　　名 …`）。
//
// 用途：资源信息库的正文只作兜底，必须只接受 PTGen 格式；源站模板正文（`◎首　　播`
// 开头 + `[b]片名[/b]` 之类）一旦入库，会被同作品的后续每个种子当成缓存复用到发布页。
// 现存 358 条正常记录全部符合该口径，源站模板正文则不符合。
//
// 参数/返回：summary 为待判定的正文；符合 PTGen 格式返回 true。
// 失败场景：无。
// 副作用：无。
func summaryLooksLikePTGen(summary string) bool {
	return ptgenSummaryHeadPattern.MatchString(strings.ReplaceAll(strings.TrimSpace(summary), "\u3000", " "))
}

// resourceInfoStoreFromRepo 从流水线仓储中提取资源信息仓储能力。
// 参数/返回：repo 为流水线仓储；支持时返回 ResourceInfoStore，不支持时返回 nil。
// 失败场景：仓储未实现资源信息接口时返回 nil。
// 副作用：无。
func resourceInfoStoreFromRepo(repo FetchPersistPipelineRepo) ResourceInfoStore {
	if store, ok := repo.(ResourceInfoStore); ok && store != nil {
		return store
	}
	return nil
}

// ResourceInfoStore 定义资源信息库读写所需的最小仓储接口。
// 失败场景：实现方在数据库异常时返回错误。
type ResourceInfoStore interface {
	FindResourceInfoByDoubanID(doubanID string) (*repository.ResourceInfo, error)
	FindResourceInfoByImdbID(imdbID string) (*repository.ResourceInfo, error)
	FindResourceInfoByTmdbID(tmdbID string) (*repository.ResourceInfo, error)
	UpsertResourceInfo(info *repository.ResourceInfo) error
	UpdateResourceInfo(info *repository.ResourceInfo) error
}

// ExtractDoubanID 从豆瓣链接中提取 subject 数字 ID。
// 参数/返回：link 为豆瓣详情页链接；未匹配返回空字符串。
// 失败场景：无。
// 副作用：无。
func ExtractDoubanID(link string) string {
	match := doubanIDPattern.FindStringSubmatch(link)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

// ExtractImdbID 从 IMDb 链接或文本中提取 tt 开头的 ID。
// 参数/返回：link 为 IMDb 链接；未匹配返回空字符串。
// 失败场景：无。
// 副作用：无。
func ExtractImdbID(link string) string {
	match := imdbIDPattern.FindStringSubmatch(link)
	if len(match) > 0 {
		return match[0]
	}
	return ""
}

// ExtractTmdbID 从 TMDB 链接中提取数字 ID。
// 参数/返回：link 为 themoviedb.org 详情页链接；未匹配返回空字符串。
// 失败场景：无。
// 副作用：无。
func ExtractTmdbID(link string) string {
	match := tmdbIDPattern.FindStringSubmatch(link)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

// ExtractYearFromText 从文本（如种子标题）中提取首个 4 位年份。
// 参数/返回：text 为待解析文本；未匹配返回空字符串。
// 失败场景：无。
// 副作用：无。
func ExtractYearFromText(text string) string {
	match := yearPattern.FindStringSubmatch(text)
	if len(match) > 0 {
		return match[0]
	}
	return ""
}

// ResolveResourceYear 解析资源年份，供资源信息库入库使用。
// 参数/返回：summary 为简介正文（PTGen 返回的 ◎ 行正文）；title 为种子标题；未解析到返回空字符串。
// 失败场景：无。
// 副作用：无。
//
// 取值顺序：简介「年代」行 > 简介里首个 4 位年份 > 种子标题里首个 4 位年份。
// 必须先看「年代」行：片名本身常带年份（银翼杀手2049 / 2001太空漫游 / 刺激1995(台)），
// 直接取首个 4 位数字会把片名里的数字当发行年，实测已产生 2049、1995 这类错值。
func ResolveResourceYear(summary, title string) string {
	if year := parser.InferYearFromDescription(summary); year != "" {
		return year
	}
	if year := ExtractYearFromText(summary); year != "" {
		return year
	}
	return ExtractYearFromText(title)
}

// extractIntroLineValue 从简介文本中按行提取指定标记后的取值，兼容全角空格（U+3000）。
func extractIntroLineValue(body string, pattern *regexp.Regexp) string {
	if body == "" {
		return ""
	}
	norm := strings.ReplaceAll(body, "\u3000", " ")
	if m := pattern.FindStringSubmatch(norm); len(m) >= 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// ExtractTranslatedName 从简介文本中提取“译名”作为资源标题。
// 参数/返回：body 为简介正文；未匹配返回空字符串。
// 失败场景：无。
// 副作用：无。
func ExtractTranslatedName(body string) string {
	return extractIntroLineValue(body, translatedNamePattern)
}

// isPlaceholderIntroValue 判断简介里取到的值是否为无意义占位（`无` / `暂无` / `-`）。
// 豆瓣不少条目把产地直接写成「暂无」，这种值不能当国家名落库。
func isPlaceholderIntroValue(value string) bool {
	switch strings.TrimSpace(value) {
	case "", "无", "暂无", "未知", "不详", "-", "—", "/", "N/A", "n/a":
		return true
	}
	return false
}

// ExtractCountryFromIntro 从简介文本中提取“产地/制片国家/地区”作为国家名（人类可读，如“日本”）。
// 参数/返回：body 为简介正文；未匹配或取到占位值时返回空字符串。
// 失败场景：无。
// 副作用：无。
func ExtractCountryFromIntro(body string) string {
	country := extractIntroLineValue(body, countryFromIntroPattern)
	if isPlaceholderIntroValue(country) {
		return ""
	}
	return country
}

// trimMediaInfoTail 截掉简介尾部混入的 MediaInfo 技术参数块。
// 参数/返回：summary 为待清洗正文；无 MediaInfo 尾巴时原样返回。
// 失败场景：无。
// 副作用：无。
//
// 只在切完仍是 PTGen 正文时采用：正常简介里偶然出现的 `Format:` 行不该被当成尾巴，
// 而源站模板正文（非 PTGen）本来就进不了库，保持原样交给后续校验拦。
func trimMediaInfoTail(summary string) string {
	if summary == "" {
		return ""
	}
	loc := mediaInfoTailPattern.FindStringIndex(summary)
	if loc == nil || loc[0] <= 0 {
		return summary
	}
	head := strings.TrimRight(summary[:loc[0]], " \t\r\n\u3000\u00a0")
	if head == "" || !summaryLooksLikePTGen(head) {
		return summary
	}
	logx.Infof(resourceInfoLogModule, "简介已截断 MediaInfo 尾巴 cut_at=%d before=%d after=%d", loc[0], len(summary), len(head))
	return head
}

// splitTitleSegments 按斜杠把「片名/译名」整行拆成候选标题段。
// 数字之间的斜杠保留（`1/2次同床` 是片名，不是别名分隔）。
func splitTitleSegments(raw string) []string {
	src := digitSlashPattern.ReplaceAllString(raw, "$1\x00$2")
	parts := strings.FieldsFunc(src, func(r rune) bool { return r == '/' || r == '／' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(strings.ReplaceAll(part, "\x00", "/"))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// cleanTitleSegment 清理单个候选标题段：归一空白、剥地区后缀、剥「中文名 外文名」混写里的外文尾巴。
func cleanTitleSegment(seg string) string {
	seg = strings.TrimSpace(strings.NewReplacer("\u3000", " ", "\u00a0", " ").Replace(seg))
	seg = strings.Join(strings.Fields(seg), " ")
	for {
		trimmed := strings.TrimSpace(regionSuffixPattern.ReplaceAllString(seg, ""))
		if trimmed == seg || trimmed == "" {
			break
		}
		seg = trimmed
	}
	// 中文在前、外文（拉丁/假名/谚文）在后（`法警小队 第一季 Marshals Season 1`）时截到最后一个汉字。
	// 判据是「尾巴以空白分隔且含外文字母」：纯数字尾巴必须保留，
	// `穿普拉达的女王2`「狮子王3」的续集编号就是片名的一部分，按字母判能自动排除 "2"、"2049"。
	lastEnd := -1
	for i, r := range seg {
		if r >= 0x4e00 && r <= 0x9fff || r >= 0x3400 && r <= 0x4dbf {
			lastEnd = i + 3 // CJK 基本区与扩展 A 均为三字节
		}
	}
	if lastEnd > 0 && lastEnd < len(seg) {
		tail := seg[lastEnd:]
		if !cjkPattern.MatchString(tail) && hasForeignLetter(tail) &&
			(strings.HasPrefix(tail, " ") || strings.HasPrefix(tail, "\u3000")) {
			seg = strings.TrimSpace(seg[:lastEnd])
		}
	}
	return seg
}

// hasForeignLetter 判断一段文本里是否有非汉字的外文字母（英文/假名/谚文等），纯数字不算。
func hasForeignLetter(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) && !(r >= 0x4e00 && r <= 0x9fff) && !(r >= 0x3400 && r <= 0x4dbf) {
			return true
		}
	}
	return false
}

// firstChineseTitleSegment 从一行候选里取第一个「含中文且不含假名」的段。
// 假名段一律跳过：日文原名混在译名行里，取到会得到「ケロロ軍曹☆」这种标题。
func firstChineseTitleSegment(line string) string {
	for _, seg := range splitTitleSegments(line) {
		seg = cleanTitleSegment(seg)
		if seg == "" || kanaPattern.MatchString(seg) || !cjkPattern.MatchString(seg) {
			continue
		}
		if len([]rune(seg)) > 40 {
			continue
		}
		return seg
	}
	return ""
}

// pickResourceTitle 从 PTGen 正文取单一中文主标题。
// 参数/返回：summary 为 PTGen 正文；取不到返回空字符串。
// 失败场景：无。
// 副作用：无。
//
// 两个节点的「片名/译名」语义相反，因此对「片名 > 译名 > 原名」三行各取首个中文段再打分：
// 先比 GB2312 之外的字符数（繁简/日文汉字越少越好），仍相同则按行序取靠前的。
// 不再比字数——更长的候选往往是港台别名（`八恶人` 对 `冰天血地8恶人`），反而更差。
func pickResourceTitle(summary string) string {
	best, bestScore := "", 0
	for _, pattern := range introTitlePatterns {
		line := extractIntroLineValue(summary, pattern)
		if line == "" {
			continue
		}
		cand := firstChineseTitleSegment(line)
		if cand == "" || seasonPrefixPattern.MatchString(strings.ToLower(cand)) {
			continue
		}
		if score := countNonSimplifiedRunes(cand); best == "" || score < bestScore {
			best, bestScore = cand, score
		}
	}
	return best
}

// countNonSimplifiedRunes 统计候选标题里 GB2312 之外的字符数（繁体字、日文汉字）。
// 用编码判定而不是维护繁体字表：PTGen 两个节点的片名/译名繁简不一致，
// 需要的是「哪条更像简体中文」的相对分数，硬编码字表永远会漏字。
// 参数/返回：text 为候选标题；返回非简体字符个数。
// 失败场景：无。
// 副作用：无。
func countNonSimplifiedRunes(text string) int {
	encoder := simplifiedchinese.HZGB2312.NewEncoder()
	count := 0
	for _, r := range text {
		if _, err := encoder.Bytes([]byte(string(r))); err != nil {
			count++
		}
	}
	return count
}

// releaseNameTokens 是种子发布名里的技术词，命中即认为整串是发布名而不是作品名。
var releaseNameTokens = []string{
	"1080p", "2160p", "720p", "480p", "web-dl", "webrip", "bluray", "blu-ray",
	"remux", "x264", "x265", "h264", "h265", "hevc", "avc", "ddp", "dts", "aac",
}

// looksLikeReleaseName 判断一段标题是否像种子发布名（含分辨率/编码等技术词）。
func looksLikeReleaseName(title string) bool {
	lower := strings.ToLower(title)
	for _, token := range releaseNameTokens {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// resolveResourceTitle 决定写库标题：优先 PTGen 正文里的单一中文名；
// 退回来源标题时排除种子发布名——发布名（含 2160p/x265）一旦入库，
// 该作品后续每个种子都会拿到这串当标题，历史库曾因此积累 279 条发布名标题。
// 参数/返回：summary 为 PTGen 正文；fallback 为草稿/归一化数据里的标题；都不可用时返回空。
// 失败场景：无。
// 副作用：无。
func resolveResourceTitle(summary, fallback string) string {
	if title := pickResourceTitle(summary); title != "" {
		return title
	}
	candidate := strings.TrimSpace(fallback)
	if candidate == "" || looksLikeReleaseName(candidate) {
		return ""
	}
	return candidate
}

// resolveResourceCountry 决定写库国家：优先 PTGen 正文「◎产地」，
// 退回来源标识时把内部枚举翻译成中文（source.western → 美国），翻不出来就留空。
// 参数/返回：summary 为 PTGen 正文；fallback 为 draft.Source / normalized["source"]。
// 失败场景：无。
// 副作用：无。
//
// 历史行为是把 draft.Source 原样写入，于是 country 里出现 source.western 这类内部键
// （曾累积 60 条），前端国家筛选与发种参数都拿不到可读值。
func resolveResourceCountry(summary, fallback string) string {
	if country := ExtractCountryFromIntro(summary); country != "" {
		return normalizeCountryDisplay(country)
	}
	raw := strings.TrimSpace(fallback)
	if raw == "" || isPlaceholderIntroValue(raw) {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "source.") {
		name := parser.SourceKeyDisplayName(raw)
		if name == "" {
			logx.Infof(resourceInfoLogModule, "跳过无法识别的来源枚举 source=%s", raw)
			return ""
		}
		return normalizeCountryDisplay(name)
	}
	return normalizeCountryDisplay(raw)
}

// countrySeparatorPattern 拆分产地多值：斜杠/全角斜杠/中英文逗号/顿号。
var countrySeparatorPattern = regexp.MustCompile(`[/／,，、]`)

// countryPlainAliases 把简写产地补成库内统一口径（与已清洗的 1400+ 条一致）。
var countryPlainAliases = map[string]string{
	"中国": "中国大陆",
	"香港": "中国香港",
	"台湾": "中国台湾",
}

// countryKeyOverrides 修正别名表给不出的口径：source.china 的首个别名是「中国」。
var countryKeyOverrides = map[string]string{
	"source.china": "中国大陆",
}

// countryEnglishDisplay 兜住产地归一表里没有的国家（波兰/土耳其/爱尔兰等）。
// 只用于展示口径，不参与 source.* 归一，避免动到站点发种参数的映射。
var countryEnglishDisplay = map[string]string{
	"poland": "波兰", "turkey": "土耳其", "ireland": "爱尔兰", "belgium": "比利时",
	"netherlands": "荷兰", "norway": "挪威", "finland": "芬兰", "mexico": "墨西哥",
	"czech republic": "捷克", "czechia": "捷克", "austria": "奥地利", "switzerland": "瑞士",
	"portugal": "葡萄牙", "argentina": "阿根廷", "new zealand": "新西兰", "south africa": "南非",
	"hungary": "匈牙利", "bulgaria": "保加利亚", "iceland": "冰岛", "greece": "希腊",
	"ukraine": "乌克兰", "israel": "以色列", "iran": "伊朗", "vietnam": "越南",
	"philippines": "菲律宾", "indonesia": "印度尼西亚", "croatia": "克罗地亚",
	"romania": "罗马尼亚", "serbia": "塞尔维亚", "estonia": "爱沙尼亚", "chile": "智利",
	"colombia": "哥伦比亚", "peru": "秘鲁", "egypt": "埃及", "nigeria": "尼日利亚",
}

// normalizeCountryDisplay 把产地整成库内统一口径：逐段翻中文、用「 / 」连接、去重保序。
// 参数/返回：raw 为 PTGen 产地原文（`美国/意大利`、`United States of America`）；返回统一口径文本。
// 失败场景：无法识别的外文段原样保留，不丢信息。
// 副作用：无。
//
// 资源库已有 1400+ 条按该口径清洗过，新写入若直接落原文，会重新长出
// 「美国/意大利」与「美国 / 意大利」两套并行写法，国家筛选又会分裂。
func normalizeCountryDisplay(raw string) string {
	parts := countrySeparatorPattern.Split(raw, -1)
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if cjkPattern.MatchString(part) {
			// 「芬兰 Finland」这类中英混写只留中文部分。
			part = cleanTitleSegment(part)
			if alias, ok := countryPlainAliases[part]; ok {
				part = alias
			}
		} else if key := parser.NormalizeSourceKeyFromText(part); key != "" {
			if override, ok := countryKeyOverrides[key]; ok {
				part = override
			} else if name := parser.SourceKeyDisplayName(key); name != "" {
				part = name
			}
		} else if name, ok := countryEnglishDisplay[strings.ToLower(part)]; ok {
			part = name
		}
		if _, dup := seen[part]; dup {
			continue
		}
		seen[part] = struct{}{}
		out = append(out, part)
	}
	return strings.Join(out, " / ")
}

// StandardizeSourceKeyFromCountryText 将人类可读的产地文本（如“日本”）映射为标准化 source.* 键；无法识别返回空。
// 参数/返回：text 为产地文本；返回 source.japan 等标准化键或空字符串。
// 失败场景：text 为空或无法识别时返回空字符串。
// 副作用：无。
func StandardizeSourceKeyFromCountryText(text string) string {
	// 归一口径统一在 acquire/extract 的 sourceKeyAliasGroups（见 extract/source_key.go），避免多处维护漂移。
	return parser.NormalizeSourceKeyFromText(text)
}

// ResourceSeedIDs 依次从豆瓣/IMDb/TMDb 链接提取三个外部 ID。
// 参数/返回：三个链接文本；返回对应的 doubanID/imdbID/tmdbID（可能为空）。
// 失败场景：无。
// 副作用：无。
func ResourceSeedIDs(doubanLink, imdbLink, tmdbLink string) (string, string, string) {
	return ExtractDoubanID(doubanLink), ExtractImdbID(imdbLink), ExtractTmdbID(tmdbLink)
}

// FindResourceInfoForDraft 按 豆瓣ID > IMDbID > TMDbID 的固定优先级查库匹配资源信息。
// 参数/返回：store 为资源信息仓储；draft 为种子草稿；命中返回匹配记录，未命中返回 nil。
// 失败场景：查库错误仅记录日志并继续尝试下一优先级，不中断主流程。
// 副作用：仅读取 resource_info 表。
func FindResourceInfoForDraft(store ResourceInfoStore, draft *SeedDraft) *repository.ResourceInfo {
	if store == nil || draft == nil {
		return nil
	}
	doubanID, imdbID, tmdbID := ResourceSeedIDs(draft.DoubanLink, draft.IMDbLink, draft.TMDbLink)
	lookups := []struct {
		id     string
		source string
		lookup func(string) (*repository.ResourceInfo, error)
	}{
		{doubanID, "douban_id", store.FindResourceInfoByDoubanID},
		{imdbID, "imdb_id", store.FindResourceInfoByImdbID},
		{tmdbID, "tmdb_id", store.FindResourceInfoByTmdbID},
	}
	for _, item := range lookups {
		if item.id == "" {
			continue
		}
		row, err := item.lookup(item.id)
		if err != nil {
			logx.Warnf(resourceInfoLogModule, "按 %s 查询资源信息失败 id=%s err=%v", item.source, item.id, err)
			continue
		}
		if row != nil {
			logx.Infof(resourceInfoLogModule, "资源信息库命中 source=%s id=%s title=%s", item.source, item.id, strings.TrimSpace(row.Title))
			return row
		}
	}
	return nil
}

// BuildResourceLinks 用资源信息库记录里的三个 ID 还原标准外链。
// 参数/返回：info 为命中的资源信息；mediaTypeKey 为种子类型（如 category.tv_series / category.movie），
// 用于判断 TMDb 走 /movie/ 还是 /tv/ 路径，无法判断时按 tv 处理；对应 ID 为空时该链接返回空字符串。
// 失败场景：info 为空时三个链接均为空。
// 副作用：无。
func BuildResourceLinks(info *repository.ResourceInfo, mediaTypeKey string) (string, string, string) {
	if info == nil {
		return "", "", ""
	}
	douban := ""
	if id := strings.TrimSpace(info.DoubanID); id != "" {
		douban = "https://movie.douban.com/subject/" + id + "/"
	}
	imdb := ""
	if id := strings.TrimSpace(info.ImdbID); id != "" {
		imdb = "https://www.imdb.com/title/" + id + "/"
	}
	tmdb := ""
	if id := strings.TrimSpace(info.TmdbID); id != "" {
		segment := "tv"
		if strings.Contains(strings.ToLower(strings.TrimSpace(mediaTypeKey)), "movie") {
			segment = "movie"
		}
		tmdb = "https://www.themoviedb.org/" + segment + "/" + id
	}
	return douban, imdb, tmdb
}

// ApplyResourceInfoToDraft 用命中的资源信息补齐草稿里缺失的字段（海报/简介/外链）。
// 标题、国家/来源、视频截图保持本次抓取（种子）得到的值，不被库内数据覆盖。
//
// 海报与简介一律「只补空值」：本次抓取（PTGen 与源站）已经拿到值时以本次结果为准，
// 资源库只做兜底。历史行为是无条件覆盖，导致库内一条旧记录（可能是很久以前按源站模板
// 正文入库的）会把本次 PTGen 刚取到的豆瓣简介整段换掉，同一部剧的后续每一集都重复踩坑。
// 外链同样只补空值，避免源站未给外链时丢豆瓣/IMDb/TMDb 链接。
//
// 参数/返回：draft 为种子草稿；info 为命中的资源信息；字段为空时保持草稿原值。
// 失败场景：无（入参为空时直接返回）。
// 副作用：原地修改 draft.Poster/Body/DoubanLink/IMDbLink/TMDbLink。
func ApplyResourceInfoToDraft(draft *SeedDraft, info *repository.ResourceInfo) {
	if draft == nil || info == nil {
		return
	}
	if strings.TrimSpace(draft.Poster) == "" {
		if poster := strings.TrimSpace(info.PosterURL); poster != "" {
			// 库内 PosterURL 为纯 URL，复用到种子草稿时需包裹为 BBCode [img]...[/img]（已包裹则原样）。
			draft.Poster = repository.WrapPosterURL(poster)
		}
	}
	if strings.TrimSpace(draft.Body) == "" {
		if summary := strings.TrimSpace(info.Summary); summary != "" {
			draft.Body = summary
		}
	}
	// 命中即代表库内记录与当前种子是同一部作品，用库内 ID 补齐草稿里缺失的外链，
	// 只填空值、不覆盖本次抓取到的链接，避免源站未提供外链时丢豆瓣/IMDb/TMDb 链接。
	douban, imdb, tmdb := BuildResourceLinks(info, draft.Type)
	if strings.TrimSpace(draft.DoubanLink) == "" {
		draft.DoubanLink = douban
	}
	if strings.TrimSpace(draft.IMDbLink) == "" {
		draft.IMDbLink = imdb
	}
	if strings.TrimSpace(draft.TMDbLink) == "" {
		draft.TMDbLink = tmdb
	}
}

// SaveResourceInfoFromDraft 在资源信息库未命中时，把当前草稿解析出的资源信息入库以便后续复用。
// 参数/返回：store 为资源信息仓储；draft 为种子草稿；三个 ID 均为空时不入库。
// 失败场景：入库失败仅记录日志，不中断抓取主流程。
// 副作用：仅当资源不存在时向 resource_info 表插入新记录；已存在则不写入（已存在则不修改）。
func SaveResourceInfoFromDraft(store ResourceInfoStore, draft *SeedDraft) {
	if store == nil || draft == nil {
		return
	}
	doubanID, imdbID, tmdbID := ResourceSeedIDs(draft.DoubanLink, draft.IMDbLink, draft.TMDbLink)
	if doubanID == "" && imdbID == "" && tmdbID == "" {
		return
	}
	summary := strings.TrimSpace(draft.Body)
	if summary == "" {
		summary = strings.TrimSpace(draft.Subtitle)
	}
	summary = trimMediaInfoTail(summary)
	// 只接受 PTGen 格式正文：抓取时 PTGen 可能失败并回退成源站模板正文，
	// 那种正文不能进库，否则会被同作品后续所有种子当缓存复用。
	if summary != "" && !summaryLooksLikePTGen(summary) {
		preview := []rune(summary)
		if len(preview) > 40 {
			preview = preview[:40]
		}
		logx.Infof(resourceInfoLogModule, "跳过入库正文（非 PTGen 格式）douban_id=%s 正文预览=%s", doubanID, string(preview))
		summary = ""
	}
	title := resolveResourceTitle(summary, draft.Title)
	country := resolveResourceCountry(summary, draft.Source)
	year := ResolveResourceYear(summary, draft.Title)
	info := &repository.ResourceInfo{
		Title:       title,
		Year:        year,
		Country:     country,
		DoubanID:    doubanID,
		ImdbID:      imdbID,
		TmdbID:      tmdbID,
		PosterURL:   strings.TrimSpace(draft.Poster),
		Summary:     summary,
		Screenshots: strings.TrimSpace(draft.Screenshots),
	}
	if err := store.UpsertResourceInfo(info); err != nil {
		logx.Warnf(resourceInfoLogModule, "保存资源信息失败 douban_id=%s imdb_id=%s tmdb_id=%s err=%v", doubanID, imdbID, tmdbID, err)
		return
	}
	logx.Infof(resourceInfoLogModule, "资源信息已入库 douban_id=%s imdb_id=%s tmdb_id=%s title=%s", doubanID, imdbID, tmdbID, info.Title)
}

// SaveResourceInfoFromRow 在资源信息库未命中时，把 get_db_seed_info 归一化数据中的资源信息入库以便后续复用。
// 参数/返回：store 为资源信息仓储；normalized 为归一化种子数据；三个 ID 均为空时不入库。
// 失败场景：入库失败仅记录日志，不影响预览响应。
// 副作用：仅当资源不存在时向 resource_info 表插入新记录；已存在则不写入（已存在则不修改）。
func SaveResourceInfoFromRow(store ResourceInfoStore, normalized map[string]any) {
	if store == nil || normalized == nil {
		return
	}
	doubanID, imdbID, tmdbID := ResourceSeedIDs(
		toStringSimple(normalized["douban_link"]),
		toStringSimple(normalized["imdb_link"]),
		toStringSimple(normalized["tmdb_link"]),
	)
	if doubanID == "" && imdbID == "" && tmdbID == "" {
		return
	}
	title := strings.TrimSpace(toStringSimple(normalized["title"]))
	name := strings.TrimSpace(toStringSimple(normalized["name"]))
	if title == "" {
		title = name
	}
	summary := strings.TrimSpace(toStringSimple(normalized["body"]))
	if summary == "" {
		summary = strings.TrimSpace(toStringSimple(normalized["subtitle"]))
	}
	summary = trimMediaInfoTail(summary)
	// 同 SaveResourceInfoFromDraft：只接受 PTGen 格式正文，源站模板正文不入库。
	if summary != "" && !summaryLooksLikePTGen(summary) {
		preview := []rune(summary)
		if len(preview) > 40 {
			preview = preview[:40]
		}
		logx.Infof(resourceInfoLogModule, "预览时跳过入库正文（非 PTGen 格式）douban_id=%s 正文预览=%s", doubanID, string(preview))
		summary = ""
	}
	title = resolveResourceTitle(summary, title)
	country := resolveResourceCountry(summary, toStringSimple(normalized["source"]))
	year := ResolveResourceYear(summary, title+" "+name)
	info := &repository.ResourceInfo{
		Title:       title,
		Year:        year,
		Country:     country,
		DoubanID:    doubanID,
		ImdbID:      imdbID,
		TmdbID:      tmdbID,
		PosterURL:   strings.TrimSpace(toStringSimple(normalized["poster"])),
		Summary:     summary,
		Screenshots: strings.TrimSpace(toStringSimple(normalized["screenshots"])),
	}
	if err := store.UpsertResourceInfo(info); err != nil {
		logx.Warnf(resourceInfoLogModule, "预览时保存资源信息失败 douban_id=%s imdb_id=%s tmdb_id=%s err=%v", doubanID, imdbID, tmdbID, err)
		return
	}
	logx.Infof(resourceInfoLogModule, "预览时资源信息已入库 douban_id=%s imdb_id=%s tmdb_id=%s title=%s", doubanID, imdbID, tmdbID, info.Title)
}

// AttachResourceInfoToRow 按归一化种子数据中的外链 ID 匹配资源信息并附加到响应。
// 参数/返回：store 为资源信息仓储；normalized 为 get_db_seed_info 的归一化数据；
// 命中时写入 normalized["resource_info"]，并用库内 ID 补齐种子里缺失的外链（仅填空值）。
// 失败场景：查库错误仅记录日志，不影响主响应。
// 副作用：仅读取 resource_info 表，可能原地写入 normalized 的 resource_info/douban_link/imdb_link/tmdb_link 键。
func AttachResourceInfoToRow(store ResourceInfoStore, normalized map[string]any) {
	if store == nil || normalized == nil {
		return
	}
	doubanID, imdbID, tmdbID := ResourceSeedIDs(
		toStringSimple(normalized["douban_link"]),
		toStringSimple(normalized["imdb_link"]),
		toStringSimple(normalized["tmdb_link"]),
	)
	if doubanID == "" && imdbID == "" && tmdbID == "" {
		return
	}
	var matched *repository.ResourceInfo
	lookups := []struct {
		id     string
		lookup func(string) (*repository.ResourceInfo, error)
	}{
		{doubanID, store.FindResourceInfoByDoubanID},
		{imdbID, store.FindResourceInfoByImdbID},
		{tmdbID, store.FindResourceInfoByTmdbID},
	}
	for _, item := range lookups {
		if item.id == "" {
			continue
		}
		row, err := item.lookup(item.id)
		if err != nil {
			logx.Warnf(resourceInfoLogModule, "预览查询资源信息失败 id=%s err=%v", item.id, err)
			continue
		}
		if row != nil {
			matched = row
			break
		}
	}
	if matched == nil {
		return
	}
	// 命中即代表库内记录与当前种子是同一部作品，用库内 ID 补齐种子里缺失的外链，
	// 只填空值、不覆盖种子自身抽取到的链接（源站没给外链时面板与发种参数也能拿到豆瓣/IMDb/TMDb）。
	douban, imdb, tmdb := BuildResourceLinks(matched, toStringSimple(normalized["type"]))
	fillExternalLinkIfEmpty := func(key, value string) {
		if value == "" || strings.TrimSpace(toStringSimple(normalized[key])) != "" {
			return
		}
		normalized[key] = value
	}
	fillExternalLinkIfEmpty("douban_link", douban)
	fillExternalLinkIfEmpty("imdb_link", imdb)
	fillExternalLinkIfEmpty("tmdb_link", tmdb)
	normalized["resource_info"] = map[string]any{
		"title":       strings.TrimSpace(matched.Title),
		"year":        strings.TrimSpace(matched.Year),
		"country":     strings.TrimSpace(matched.Country),
		"douban_id":   strings.TrimSpace(matched.DoubanID),
		"imdb_id":     strings.TrimSpace(matched.ImdbID),
		"tmdb_id":     strings.TrimSpace(matched.TmdbID),
		"poster_url":  strings.TrimSpace(matched.PosterURL),
		"summary":     strings.TrimSpace(matched.Summary),
		"screenshots": strings.TrimSpace(matched.Screenshots),
	}
}

// SyncResourceInfoFromParams 将用户在转种面板中编辑后的参数强制同步到资源信息库。
// 与 UpsertResourceInfo（已存在则不修改）不同，本函数是用户主动触发的同步操作：
//   - 按豆瓣ID > IMDbID > TMDbID 优先级查库；
//   - 命中则用 UpdateResourceInfo 覆写整行可编辑字段（标题/年份/国家/海报/简介/截图）；
//   - 未命中则插入新记录。
//
// 参数/返回：store 为资源信息仓储；params 为前端 updated_parameters（含 title/poster/body/screenshots/douban_link 等）。
// 失败场景：三个 ID 均为空或仓储为 nil 时静默跳过；写入失败仅记录日志。
// 副作用：可能更新或插入 resource_info 表记录。
func SyncResourceInfoFromParams(store ResourceInfoStore, params map[string]any) {
	if store == nil || params == nil {
		return
	}
	doubanLink := toStringSimple(params["douban_link"])
	imdbLink := toStringSimple(params["imdb_link"])
	tmdbLink := toStringSimple(params["tmdb_link"])
	doubanID, imdbID, tmdbID := ResourceSeedIDs(doubanLink, imdbLink, tmdbLink)
	if doubanID == "" && imdbID == "" && tmdbID == "" {
		return
	}

	title := strings.TrimSpace(toStringSimple(params["title"]))
	summary := strings.TrimSpace(toStringSimple(params["body"]))
	if summary == "" {
		summary = strings.TrimSpace(toStringSimple(params["statement"]))
	}
	summary = trimMediaInfoTail(summary)
	// 这里同步的是用户在转种面板里编辑过的参数，标题以用户填的为准；
	// 只有用户没填时才从正文推，避免把用户改好的标题又换回译名行。
	if title == "" {
		title = resolveResourceTitle(summary, "")
	}
	country := resolveResourceCountry(summary, toStringSimple(params["source"]))
	year := ResolveResourceYear(summary, title)
	info := &repository.ResourceInfo{
		Title:       title,
		Year:        year,
		Country:     country,
		DoubanID:    doubanID,
		ImdbID:      imdbID,
		TmdbID:      tmdbID,
		PosterURL:   strings.TrimSpace(toStringSimple(params["poster"])),
		Summary:     summary,
		Screenshots: strings.TrimSpace(toStringSimple(params["screenshots"])),
	}

	// 按优先级查找已有记录
	matched := findResourceInfoByAnyID(store, doubanID, imdbID, tmdbID)
	if matched != nil {
		info.ID = matched.ID // 复用主键，走 UpdateResourceInfo 强制覆写
		if err := store.UpdateResourceInfo(info); err != nil {
			logx.Warnf(resourceInfoLogModule, "同步资源信息失败(更新) id=%d err=%v", matched.ID, err)
			return
		}
		logx.Infof(resourceInfoLogModule, "资源信息已同步(更新) id=%d title=%s", matched.ID, info.Title)
		return
	}

	// 未命中则插入新记录
	if err := store.UpsertResourceInfo(info); err != nil {
		logx.Warnf(resourceInfoLogModule, "同步资源信息失败(插入) douban_id=%s err=%v", doubanID, err)
		return
	}
	logx.Infof(resourceInfoLogModule, "资源信息已同步(新建) douban_id=%s imdb_id=%s tmdb_id=%s title=%s", doubanID, imdbID, tmdbID, info.Title)
}

// findResourceInfoByAnyID 按优先级尝试三个 ID 查找资源信息记录，返回首个命中的记录。
func findResourceInfoByAnyID(store ResourceInfoStore, doubanID, imdbID, tmdbID string) *repository.ResourceInfo {
	lookups := []struct {
		id     string
		lookup func(string) (*repository.ResourceInfo, error)
	}{
		{doubanID, store.FindResourceInfoByDoubanID},
		{imdbID, store.FindResourceInfoByImdbID},
		{tmdbID, store.FindResourceInfoByTmdbID},
	}
	for _, item := range lookups {
		if item.id == "" {
			continue
		}
		row, err := item.lookup(item.id)
		if err != nil {
			continue
		}
		if row != nil {
			return row
		}
	}
	return nil
}
