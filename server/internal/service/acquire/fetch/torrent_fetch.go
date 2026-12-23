package fetch

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/platform/logx"
	"github.com/pt-nexus/server/internal/service/colaptapi"
	"github.com/pt-nexus/server/internal/service/mteamapi"
)

var (
	reDownloadLink = regexp.MustCompile(`(?is)href\s*=\s*["']([^"']*(?:download\.php[^"']*|/api/torrent/[^"']*/download/[^"']+|[^"']*\.torrent[^"']*|/dl/\d+/[a-zA-Z0-9]+[^"']*))["']`)
	reIDInURL      = regexp.MustCompile(`id=(\d+)`)
	reTorrentIDURL = regexp.MustCompile(`torrent_id=(\d+)`)
	reUUIDInURL    = regexp.MustCompile(`([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)
	rePathUnsafe   = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
	reTTGDetailURL = regexp.MustCompile(`(?is)/dl/(\d+)(?:/([a-zA-Z0-9]+))?`)
	// TTG 详情页规范地址是 /t/{id}/（站内链接也写 details.php?id=N，两种都能用）。
	reTTGPageURL = regexp.MustCompile(`(?i)/t/(\d+)`)
	// YemaPT 详情页为 SPA hash 路由：https://www.yemapt.org/#/torrent/detail/{id}
	reYemaPTDetailID = regexp.MustCompile(`(?i)/torrent/detail/(\d+)`)
	// 肉丝（PeerGo）详情页 /torrents/{id}、下载直链 /api/v1/torrents/{id}/download，ID 都是纯数字。
	reRousiTorrentPathID = regexp.MustCompile(`(?i)/(?:api/v1/)?torrents/(\d+)`)
	// 好学（hxpt）详情页是单数 /torrent/{id}，下载直链是复数 /api/v1/torrents/{id}/download，都要能认出来。
	reHxptTorrentPathID = regexp.MustCompile(`(?i)/(?:api/v1/)?torrents?/(\d+)`)
)

const sourceDownloadLogModule = "迁移-种子下载"

// SiteInfoReader 定义源站信息读取接口。
// 参数/返回：按站点名称读取站点配置行。
// 失败场景：站点不存在或数据库读取异常。
// 副作用：无。
type SiteInfoReader interface {
	GetSiteByName(name string) (map[string]any, error)
}

// TorrentMeta 表示 torrent 元信息。
// 参数/返回：包含种子名称、总大小与 infohash。
// 失败场景：不适用。
// 副作用：无。
type TorrentMeta struct {
	Name     string
	Size     int64
	InfoHash string
}

// TorrentFileEntry 描述种子内的单个文件（文件名 + 字节数）。
// 文件名取路径末段、大小取 torrent 内的 length，组合成「文件名+大小」的文件级指纹，
// 用于判断一颗分集种子里的文件是否已完整包含在某个合集种子里（同一份压制必然同名同大小）。
type TorrentFileEntry struct {
	Name string
	Size int64
}

// TorrentContentMeta 表示 .torrent 内容解析后的元信息与文件名采样。
type TorrentContentMeta struct {
	Meta      TorrentMeta
	FileNames []string
	// Files 与 FileNames 同源，额外带出每个文件的字节数，供文件级指纹比较使用。
	Files []TorrentFileEntry
}

type bdecodeParser struct {
	data []byte
	idx  int
}

// PrepareSourceSite 校验并返回源站配置。
// 参数/返回：reader 用于读取站点；siteName 为站点名称；返回站点配置。
// 失败场景：站点不存在、未开启迁移、缺少 cookie/passkey。
// 副作用：无。
func PrepareSourceSite(reader SiteInfoReader, siteName string) (map[string]any, error) {
	siteInfo, err := reader.GetSiteByName(siteName)
	if err != nil {
		return nil, fmt.Errorf("源站点 '%s' 不存在", siteName)
	}
	migration := int(toFloatAny(siteInfo["migration"]))
	if migration != 1 && migration != 3 {
		return nil, fmt.Errorf("站点 '%s' 不允许作为源站点", siteName)
	}
	cookie := strings.TrimSpace(toStringAny(siteInfo["cookie"], ""))
	passkey := strings.TrimSpace(toStringAny(siteInfo["passkey"], ""))
	if cookie == "" && passkey == "" {
		return nil, fmt.Errorf("源站点 '%s' 缺少 cookie/passkey", siteName)
	}
	return siteInfo, nil
}

// DownloadTorrentForSource 根据源站配置下载种子文件并写入临时目录。
// 参数/返回：sourceInfo 为站点配置，torrentID 为详情页 ID/URL；返回 torrent 文件路径、详情页 URL 与字节内容。
// 失败场景：详情页不可访问、下载链接无效、下载内容不是 torrent、写文件失败。
// 副作用：会发起网络请求并在 data/tmp/torrents 写入临时文件。
func DownloadTorrentForSource(sourceInfo map[string]any, torrentID string) (string, string, []byte, error) {
	trimmedID := strings.TrimSpace(torrentID)
	if trimmedID == "" {
		logx.Warnf(sourceDownloadLogModule, "参数校验失败 torrent_id 为空")
		return "", "", nil, errors.New("torrent_id 不能为空")
	}
	baseURL := normalizeSiteBaseURL(toStringAny(sourceInfo["base_url"], ""))
	siteCode := strings.ToLower(strings.TrimSpace(toStringAny(sourceInfo["site"], "")))
	if siteCode == "" {
		siteCode = strings.ToLower(strings.TrimSpace(toStringAny(sourceInfo["nickname"], "site")))
	}
	cookie := strings.TrimSpace(toStringAny(sourceInfo["cookie"], ""))
	passkey := strings.TrimSpace(toStringAny(sourceInfo["passkey"], ""))
	siteName := strings.TrimSpace(toStringAny(sourceInfo["nickname"], siteCode))
	logx.Infof(sourceDownloadLogModule, "开始下载 source_site=%s site_code=%s torrent_id=%s base_url=%s", siteName, siteCode, trimmedID, baseURL)

	detailURL := trimmedID
	if !strings.HasPrefix(strings.ToLower(detailURL), "http://") && !strings.HasPrefix(strings.ToLower(detailURL), "https://") {
		if baseURL == "" {
			logx.Warnf(sourceDownloadLogModule, "构造详情页失败 source_site=%s torrent_id=%s 缺少base_url", siteName, trimmedID)
			return "", "", nil, fmt.Errorf("站点 '%s' 缺少 base_url，无法构造详情页", toStringAny(sourceInfo["nickname"], siteCode))
		}
		detailURL = buildDetailURL(baseURL, siteCode, trimmedID)
	}
	// TTG: 若已存储的 torrentID 为 /dl/ 下载 URL，转换为详情页 URL
	if match := reTTGDetailURL.FindStringSubmatch(detailURL); len(match) >= 2 && baseURL != "" {
		detailURL = buildDetailURL(baseURL, siteCode, trimmedID)
	}
	logx.Infof(sourceDownloadLogModule, "详情页地址已确定 source_site=%s torrent_id=%s detail_url=%s", siteName, trimmedID, detailURL)

	// 可乐PT 是纯 SPA + 自研 JSON API：详情页里既没有下载链接也没有可解析字段，
	// 下载必须先用 API Key 申请下载授权，再按授权 ID 拉 .torrent，因此完全跳过候选链接流程。
	if colaptapi.IsSite(siteCode, baseURL, detailURL) {
		body, apiErr := downloadColaptTorrent(baseURL, passkey, cookie, trimmedID, siteName)
		if apiErr != nil {
			return "", detailURL, nil, apiErr
		}
		return persistTorrentFile(siteCode, trimmedID, detailURL, siteName, body)
	}

	// YemaPT 为 UmiJS SPA + 自研 REST API：详情页是前端 hash 路由，
	// 无法通过静态 HTML 解析下载链接，需先换取 token 再拼接 download1 直链。
	isYemaPT := isYemaPTSource(siteCode, baseURL, detailURL)
	// M-Team（馒头）同样是 SPA，详情页里没有任何 .torrent 链接；
	// 下载直链必须用存取令牌调 /api/torrent/genDlToken 换取（站点对同一顆種子每天最多下载 10 次）。
	isMTeam := isMTeamSource(siteCode, baseURL, detailURL)
	// 肉丝（rousi.pro）升级 PeerGo 后详情页同样是 React Router SPA，HTML 里没有任何下载链接，
	// 直链固定为 /api/v1/torrents/{id}/download，凭会话 Cookie 鉴权。
	isRousi := isRousiSource(siteCode, baseURL, detailURL)
	// 好学（hxpt）改版成 Next.js + 自研 JSON API：详情页 /torrent/{id} 是前端渲染，
	// 下载走 /api/v1/torrents/{id}/download（会话 Cookie 鉴权，不需要 CSRF 头）。
	isHxpt := isHxptSource(siteCode, baseURL, detailURL)
	isSPADetail := isYemaPT || isMTeam || isRousi || isHxpt

	downloadCandidates := make([]string, 0)
	if isYemaPT {
		if direct := resolveYemaPTDownloadURL(baseURL, cookie, detailURL, trimmedID); direct != "" {
			downloadCandidates = append(downloadCandidates, direct)
		}
	}
	if isMTeam {
		if direct := resolveMTeamSourceDownloadURL(mteamapi.APIBaseFor(baseURL, detailURL), cookie, passkey, detailURL, trimmedID, siteName); direct != "" {
			downloadCandidates = append(downloadCandidates, direct)
		}
	}
	if direct := buildDirectDownloadURL(baseURL, siteCode, detailURL, trimmedID, passkey); direct != "" {
		downloadCandidates = append(downloadCandidates, direct)
	}

	var html string
	var htmlErr error
	if isSPADetail {
		spaKind := "YemaPT"
		if isMTeam {
			spaKind = "M-Team"
		}
		if isRousi {
			spaKind = "肉丝(PeerGo)"
		}
		if isHxpt {
			spaKind = "好学(hxpt)"
		}
		logx.Infof(sourceDownloadLogModule, "%s 详情页为 SPA，跳过 HTML 解析 source_site=%s torrent_id=%s", spaKind, siteName, trimmedID)
	} else {
		html, htmlErr = fetchPageWithCookie(detailURL, cookie, 45*time.Second)
	}
	if htmlErr != nil && errors.Is(htmlErr, ErrSourceCookieExpired) && strings.TrimSpace(passkey) == "" {
		logx.Warnf(sourceDownloadLogModule, "详情页鉴权失败 source_site=%s torrent_id=%s detail_url=%s err=%v", siteName, trimmedID, detailURL, htmlErr)
		return "", detailURL, nil, htmlErr
	}
	if htmlErr == nil && strings.TrimSpace(html) != "" {
		links := extractDownloadCandidatesFromDetail(html, baseURL, siteCode, detailURL)
		downloadCandidates = append(downloadCandidates, links...)
		logx.Infof(sourceDownloadLogModule, "详情页解析成功 source_site=%s torrent_id=%s html_len=%d 新增候选=%d", siteName, trimmedID, len(html), len(links))
	} else if htmlErr != nil {
		logx.Warnf(sourceDownloadLogModule, "详情页获取失败 source_site=%s torrent_id=%s detail_url=%s err=%v", siteName, trimmedID, detailURL, htmlErr)
	}

	downloadCandidates = deduplicateURLs(downloadCandidates)
	logx.Infof(sourceDownloadLogModule, "下载候选已生成 source_site=%s torrent_id=%s 候选数量=%d", siteName, trimmedID, len(downloadCandidates))
	if len(downloadCandidates) == 0 {
		if htmlErr != nil {
			logx.Warnf(sourceDownloadLogModule, "下载候选为空 source_site=%s torrent_id=%s 原因=详情页获取失败", siteName, trimmedID)
			return "", detailURL, nil, fmt.Errorf("未能获取详情页并解析下载链接: %v", htmlErr)
		}
		if isYemaPT {
			logx.Warnf(sourceDownloadLogModule, "下载候选为空 source_site=%s torrent_id=%s 原因=YemaPT 接口未返回下载 token", siteName, trimmedID)
			return "", detailURL, nil, errors.New("YemaPT 未能通过接口换取下载 token")
		}
		if isMTeam {
			logx.Warnf(sourceDownloadLogModule, "下载候选为空 source_site=%s torrent_id=%s 原因=M-Team 接口未返回下载直链", siteName, trimmedID)
			return "", detailURL, nil, errors.New("馒头未能通过接口换取下载直链：请在站点配置的 Passkey 或 Cookie 栏填写控制台生成的存取令牌（网页 Cookie 无效）")
		}
		if isRousi {
			logx.Warnf(sourceDownloadLogModule, "下载候选为空 source_site=%s torrent_id=%s detail_url=%s 原因=肉丝未识别出数字种子 ID", siteName, trimmedID, detailURL)
			return "", detailURL, nil, fmt.Errorf("肉丝未能识别出种子 ID（详情页应为 %s/torrents/{数字ID}）", strings.TrimRight(baseURL, "/"))
		}
		if isHxpt {
			logx.Warnf(sourceDownloadLogModule, "下载候选为空 source_site=%s torrent_id=%s detail_url=%s 原因=好学未识别出数字种子 ID", siteName, trimmedID, detailURL)
			return "", detailURL, nil, fmt.Errorf("好学未能识别出种子 ID（详情页应为 %s/torrent/{数字ID}）", strings.TrimRight(baseURL, "/"))
		}
		logx.Warnf(sourceDownloadLogModule, "下载候选为空 source_site=%s torrent_id=%s 原因=详情页无有效链接", siteName, trimmedID)
		return "", detailURL, nil, errors.New("详情页中未找到可用下载链接")
	}

	var torrentBytes []byte
	var lastErr error
	var cookieExpiredErr error
	for _, candidate := range downloadCandidates {
		logx.Infof(sourceDownloadLogModule, "尝试下载候选 source_site=%s torrent_id=%s candidate=%s", siteName, trimmedID, candidate)
		body, err := fetchBinaryWithCookie(candidate, detailURL, cookie, 90*time.Second)
		if err != nil {
			logx.Warnf(sourceDownloadLogModule, "候选下载失败 source_site=%s torrent_id=%s candidate=%s err=%v", siteName, trimmedID, candidate, err)
			if errors.Is(err, ErrSourceCookieExpired) {
				cookieExpiredErr = err
				if strings.TrimSpace(passkey) == "" {
					lastErr = err
					break
				}
			}
			lastErr = err
			continue
		}
		if !isLikelyTorrent(body) {
			// 部分站点在限流/鉴权失败时仍返回 HTTP 200，真正原因只写在 JSON 体里
			// （M-Team 的「相同種子當天最多下載10次」即为此形态），因此要连同响应摘要一起记录。
			message := extractJSONErrorMessage(body)
			if message == "" {
				// 大部分 NexusPHP/自研站鉴权失败时仍返回 HTTP 200 的 HTML 页面，
				// 只有从正文能判断是「Cookie 失效」「Passkey 无效」还是「无权下载」。
				message = extractHTMLAuthErrorMessage(body)
			}
			logx.Warnf(sourceDownloadLogModule, "候选内容无效 source_site=%s torrent_id=%s candidate=%s bytes=%d resp=%s",
				siteName, trimmedID, candidate, len(body), mteamapi.BodySnippet(body))
			if message != "" {
				lastErr = fmt.Errorf("下载内容不是 torrent 文件（站点返回：%s）", message)
			} else {
				lastErr = fmt.Errorf("下载内容不是 torrent 文件: %s", candidate)
			}
			continue
		}
		torrentBytes = body
		logx.Infof(sourceDownloadLogModule, "候选下载成功 source_site=%s torrent_id=%s candidate=%s bytes=%d", siteName, trimmedID, candidate, len(body))
		break
	}
	if len(torrentBytes) == 0 {
		if lastErr == nil {
			lastErr = errors.New("下载失败")
		}
		if cookieExpiredErr != nil {
			lastErr = cookieExpiredErr
		}
		logx.Errorf(sourceDownloadLogModule, "全部候选下载失败 source_site=%s torrent_id=%s err=%v", siteName, trimmedID, lastErr)
		return "", detailURL, nil, lastErr
	}

	return persistTorrentFile(siteCode, trimmedID, detailURL, siteName, torrentBytes)
}

// persistTorrentFile 把下载到的种子写入运行期临时目录并返回统一结果。
// 参数/返回：siteCode 为站点代码（用于文件名），torrentID 为用户输入的种子标识，detailURL 为详情页地址，
// siteName 为站点昵称（仅日志），body 为种子二进制；返回文件路径、详情页地址、种子内容与错误。
// 失败场景：创建目录或写文件失败。
// 副作用：在 data/tmp/torrents 写入临时文件。
func persistTorrentFile(siteCode, torrentID, detailURL, siteName string, body []byte) (string, string, []byte, error) {
	paths := config.ResolveRuntimePaths()
	torrentDir := filepath.Join(paths.DataDir, "tmp", "torrents")
	if err := os.MkdirAll(torrentDir, 0o755); err != nil {
		logx.Errorf(sourceDownloadLogModule, "创建临时目录失败 source_site=%s torrent_id=%s dir=%s err=%v", siteName, torrentID, torrentDir, err)
		return "", detailURL, nil, err
	}
	fileName := fmt.Sprintf("%s-%s-%d.torrent", sanitizeTorrentFilePart(siteCode), sanitizeTorrentFilePart(torrentID), time.Now().UnixNano())
	torrentPath := filepath.Join(torrentDir, fileName)
	if err := os.WriteFile(torrentPath, body, 0o644); err != nil {
		logx.Errorf(sourceDownloadLogModule, "写入临时种子失败 source_site=%s torrent_id=%s torrent_path=%s err=%v", siteName, torrentID, torrentPath, err)
		return "", detailURL, nil, err
	}
	logx.Infof(sourceDownloadLogModule, "下载流程完成 source_site=%s torrent_id=%s torrent_path=%s detail_url=%s", siteName, torrentID, torrentPath, detailURL)
	return torrentPath, detailURL, body, nil
}

// downloadColaptTorrent 通过可乐PT 的 JSON API 下载种子。
// 流程：POST .../authorizations 取授权 → GET .../download?authorization_id=。
// 参数/返回：baseURL 为站点根地址，passkey 为站点 API Key，cookie 为浏览器登录态（Key 缺失时兜底），
// torrentID 为用户输入的种子标识，siteName 仅用于日志；返回 .torrent 原始内容。
// 失败场景：缺少凭据、种子 ID 非法、站点拒绝（未过审/禁止下载/授权作废）。
// 副作用：发起 2~3 次 HTTP 请求，站点侧会记录一次下载授权。
func downloadColaptTorrent(baseURL, passkey, cookie, torrentID, siteName string) ([]byte, error) {
	client, err := colaptapi.NewClientWithAuth(baseURL, passkey, cookie)
	if err != nil {
		logx.Warnf(sourceDownloadLogModule, "可乐站缺少凭据 source_site=%s torrent_id=%s", siteName, torrentID)
		return nil, errors.New("可乐站缺少凭据：请在站点设置填 API 密钥（Passkey 栏，需 torrent.upload 权限），或在 Cookie 栏粘贴浏览器登录后的 /api/v1 请求 Cookie")
	}
	logx.Infof(sourceDownloadLogModule, "可乐站下载鉴权模式 source_site=%s torrent_id=%s mode=%s", siteName, torrentID, client.AuthMode())
	body, err := client.DownloadTorrent(torrentID)
	if err != nil {
		logx.Warnf(sourceDownloadLogModule, "可乐站 API 下载失败 source_site=%s torrent_id=%s err=%v", siteName, torrentID, err)
		return nil, err
	}
	if !isLikelyTorrent(body) {
		logx.Warnf(sourceDownloadLogModule, "可乐站返回内容不是 torrent source_site=%s torrent_id=%s bytes=%d resp=%s",
			siteName, torrentID, len(body), mteamapi.BodySnippet(body))
		return nil, fmt.Errorf("可乐站返回内容不是 torrent 文件（%d 字节）", len(body))
	}
	logx.Infof(sourceDownloadLogModule, "可乐站 API 下载成功 source_site=%s torrent_id=%s bytes=%d", siteName, torrentID, len(body))
	return body, nil
}

// NormalizeSiteBaseURL 规范化站点根地址。
// 参数/返回：输入任意 base_url 文本，返回补全协议并去除尾部斜杠后的 URL。
// 失败场景：不适用。
// 副作用：无。
func NormalizeSiteBaseURL(baseURL string) string {
	return normalizeSiteBaseURL(baseURL)
}

// FetchPageWithCookie 使用 Cookie 抓取页面 HTML 文本。
// 参数/返回：targetURL 为页面地址，cookie 为站点登录态，timeout 为请求超时；返回页面文本。
// 失败场景：网络错误、HTTP 非 2xx、读取响应失败。
// 副作用：发起网络请求。
func FetchPageWithCookie(targetURL, cookie string, timeout time.Duration) (string, error) {
	return fetchPageWithCookie(targetURL, cookie, timeout)
}

// MinInt 返回两个整数中的较小值。
// 参数/返回：a、b 为输入整数，返回较小者。
// 失败场景：不适用。
// 副作用：无。
func MinInt(a, b int) int {
	return minInt(a, b)
}

// ParseTorrentMeta 解析 torrent 字节并提取 name/size/infohash。
// 参数/返回：content 为 torrent 文件内容，返回解析后的元信息。
// 失败场景：bencode 非法、缺少 info 字段、结构异常。
// 副作用：无。
func ParseTorrentMeta(content []byte) (TorrentMeta, error) {
	parsed, err := ParseTorrentContentMeta(content)
	if err != nil {
		return TorrentMeta{}, err
	}
	return parsed.Meta, nil
}

// ParseTorrentContentMeta 解析 torrent 字节并提取 name/size/infohash/文件名列表。
// 参数/返回：content 为 torrent 文件内容，返回解析后的元信息与 info.files 文件名。
// 失败场景：bencode 非法、缺少 info 字段、结构异常。
// 副作用：无。
func ParseTorrentContentMeta(content []byte) (TorrentContentMeta, error) {
	if len(content) == 0 {
		return TorrentContentMeta{}, errors.New("torrent 内容为空")
	}
	p := &bdecodeParser{data: content}
	if err := p.expect('d'); err != nil {
		return TorrentContentMeta{}, err
	}
	var infoValue any
	infoStart := -1
	infoEnd := -1
	for p.idx < len(p.data) && p.data[p.idx] != 'e' {
		keyBytes, err := p.parseBytes()
		if err != nil {
			return TorrentContentMeta{}, err
		}
		key := string(keyBytes)
		if key == "info" {
			infoStart = p.idx
			value, err := p.parseValue()
			if err != nil {
				return TorrentContentMeta{}, err
			}
			infoEnd = p.idx
			infoValue = value
			continue
		}
		if _, err := p.parseValue(); err != nil {
			return TorrentContentMeta{}, err
		}
	}
	if err := p.expect('e'); err != nil {
		return TorrentContentMeta{}, err
	}
	if infoStart < 0 || infoEnd <= infoStart || infoValue == nil {
		return TorrentContentMeta{}, errors.New("torrent 缺少 info 字段")
	}

	infoBytes := content[infoStart:infoEnd]
	hash := sha1.Sum(infoBytes)
	meta := TorrentMeta{InfoHash: strings.ToLower(hex.EncodeToString(hash[:]))}

	infoMap, ok := infoValue.(map[string]any)
	if !ok {
		return TorrentContentMeta{}, errors.New("torrent info 结构异常")
	}
	meta.Name = strings.TrimSpace(firstNonEmptyString(infoMap["name.utf-8"], infoMap["name"]))
	if meta.Name == "" {
		meta.Name = meta.InfoHash
	}
	meta.Size = calculateTorrentSize(infoMap)
	if meta.Size < 0 {
		meta.Size = 0
	}
	files := extractTorrentFiles(infoMap)
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Name)
	}
	return TorrentContentMeta{
		Meta:      meta,
		FileNames: names,
		Files:     files,
	}, nil
}

// extractTorrentFiles 提取种子内文件名与大小，按文件名去重（与 FileNames 的历史口径一致）。
// 单文件种子（info 里只有 length，没有 files 数组）按种子名生成一条记录。
// 参数/返回：info 为 torrent 的 info 字典；返回文件列表，取不到时返回空切片。
// 失败场景：结构异常时跳过对应条目，不返回错误。
// 副作用：无。
func extractTorrentFiles(info map[string]any) []TorrentFileEntry {
	if len(info) == 0 {
		return []TorrentFileEntry{}
	}

	files, ok := info["files"].([]any)
	if !ok {
		name := strings.TrimSpace(firstNonEmptyString(info["name.utf-8"], info["name"]))
		if name == "" {
			return []TorrentFileEntry{}
		}
		return []TorrentFileEntry{{Name: name, Size: toInt64Any(info["length"])}}
	}

	result := make([]TorrentFileEntry, 0, len(files))
	seen := map[string]struct{}{}
	for _, item := range files {
		fileMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pathValue, ok := fileMap["path.utf-8"]
		if !ok {
			pathValue = fileMap["path"]
		}
		pathList, ok := pathValue.([]any)
		if !ok || len(pathList) == 0 {
			continue
		}
		name := strings.TrimSpace(toStringAny(pathList[len(pathList)-1], ""))
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		result = append(result, TorrentFileEntry{Name: name, Size: toInt64Any(fileMap["length"])})
	}
	return result
}

// extractTorrentFileNames 只取文件名列表（历史调用点使用）。
func extractTorrentFileNames(info map[string]any) []string {
	files := extractTorrentFiles(info)
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Name)
	}
	return names
}

func (p *bdecodeParser) expect(ch byte) error {
	if p.idx >= len(p.data) || p.data[p.idx] != ch {
		return fmt.Errorf("bdecode expect %q at %d", ch, p.idx)
	}
	p.idx++
	return nil
}

func (p *bdecodeParser) parseValue() (any, error) {
	if p.idx >= len(p.data) {
		return nil, errors.New("bdecode unexpected eof")
	}
	switch p.data[p.idx] {
	case 'i':
		return p.parseInt()
	case 'l':
		p.idx++
		items := make([]any, 0)
		for p.idx < len(p.data) && p.data[p.idx] != 'e' {
			item, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if err := p.expect('e'); err != nil {
			return nil, err
		}
		return items, nil
	case 'd':
		p.idx++
		m := map[string]any{}
		for p.idx < len(p.data) && p.data[p.idx] != 'e' {
			keyBytes, err := p.parseBytes()
			if err != nil {
				return nil, err
			}
			value, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			m[string(keyBytes)] = value
		}
		if err := p.expect('e'); err != nil {
			return nil, err
		}
		return m, nil
	default:
		if p.data[p.idx] >= '0' && p.data[p.idx] <= '9' {
			return p.parseBytes()
		}
		return nil, fmt.Errorf("bdecode invalid token %q at %d", p.data[p.idx], p.idx)
	}
}

func (p *bdecodeParser) parseInt() (int64, error) {
	if err := p.expect('i'); err != nil {
		return 0, err
	}
	start := p.idx
	for p.idx < len(p.data) && p.data[p.idx] != 'e' {
		p.idx++
	}
	if p.idx >= len(p.data) {
		return 0, errors.New("bdecode int missing terminator")
	}
	text := string(p.data[start:p.idx])
	if err := p.expect('e'); err != nil {
		return 0, err
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, err
	}
	return value, nil
}

func (p *bdecodeParser) parseBytes() ([]byte, error) {
	start := p.idx
	for p.idx < len(p.data) && p.data[p.idx] >= '0' && p.data[p.idx] <= '9' {
		p.idx++
	}
	if p.idx >= len(p.data) || p.data[p.idx] != ':' || p.idx == start {
		return nil, fmt.Errorf("bdecode string length invalid at %d", start)
	}
	lengthText := string(p.data[start:p.idx])
	p.idx++
	length, err := strconv.Atoi(lengthText)
	if err != nil {
		return nil, err
	}
	if length < 0 || p.idx+length > len(p.data) {
		return nil, errors.New("bdecode string out of bounds")
	}
	value := p.data[p.idx : p.idx+length]
	p.idx += length
	return value, nil
}

func calculateTorrentSize(info map[string]any) int64 {
	if val, ok := info["length"]; ok {
		return toInt64Any(val)
	}
	files, ok := info["files"].([]any)
	if !ok {
		return 0
	}
	var total int64
	for _, item := range files {
		fileMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		total += toInt64Any(fileMap["length"])
	}
	return total
}

func toInt64Any(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed
	default:
		return 0
	}
}

func firstNonEmptyString(values ...any) string {
	for _, value := range values {
		text := strings.TrimSpace(toStringAny(value, ""))
		if text != "" {
			return text
		}
	}
	return ""
}

func normalizeSiteBaseURL(baseURL string) string {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "http://") && !strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		trimmed = "https://" + trimmed
	}
	return strings.TrimRight(trimmed, "/")
}

func buildDetailURL(baseURL, siteCode, torrentID string) string {
	trimmed := strings.TrimSpace(torrentID)
	if trimmed == "" {
		return baseURL
	}
	// YemaPT: 详情页为 SPA hash 路由，需构造 /#/torrent/detail/{id}
	if isYemaPTSource(siteCode, baseURL, trimmed) {
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
		if id := extractYemaPTTorrentID(trimmed); id != "" {
			return fmt.Sprintf("%s/#/torrent/detail/%s", strings.TrimRight(baseURL, "/"), id)
		}
	}
	// 可乐PT: 详情页为 SPA 路由 /torrents/{id}，不是 NexusPHP 的 details.php?id=
	if colaptapi.IsSite(siteCode, baseURL, trimmed) {
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
		if id := colaptapi.ExtractTorrentID(trimmed); id != "" {
			return colaptapi.DetailURL(baseURL, id)
		}
	}
	// M-Team: 详情页为 SPA 路径 /detail/{id}，不是 NexusPHP 的 details.php?id=
	if isMTeamSource(siteCode, baseURL, trimmed) {
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
		if id := mteamapi.ExtractTorrentID(trimmed); id != "" {
			return fmt.Sprintf("%s/detail/%s", strings.TrimRight(baseURL, "/"), id)
		}
	}
	// 肉丝（PeerGo）：详情页为 SPA 路由 /torrents/{id}，下载直链 /api/v1/torrents/{id}/download
	if isRousiSource(siteCode, baseURL, trimmed) {
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
		if id := extractRousiTorrentID(trimmed); id != "" {
			return fmt.Sprintf("%s/torrents/%s", strings.TrimRight(baseURL, "/"), id)
		}
	}
	// 好学（hxpt）：详情页为单数 SPA 路由 /torrent/{id}，下载直链是复数 /api/v1/torrents/{id}/download
	if isHxptSource(siteCode, baseURL, trimmed) {
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
		if id := extractHxptTorrentID(trimmed); id != "" {
			return fmt.Sprintf("%s/torrent/%s", strings.TrimRight(baseURL, "/"), id)
		}
	}
	if strings.Contains(trimmed, "details.php") || strings.Contains(trimmed, "torrent/") {
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
		return strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(trimmed, "/")
	}
	// TTG: 详情页规范地址是 /t/{id}/，/dl/{id}/{passkey} 下载链接与裸 ID 都按详情页规则还原。
	if isTTGSource(siteCode, baseURL, trimmed) {
		if id := extractTTGTorrentID(trimmed); id != "" {
			return fmt.Sprintf("%s/t/%s/", strings.TrimRight(baseURL, "/"), id)
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return trimmed
		}
	}
	// TTG: 将 /dl/{id}/{passkey} 下载 URL 转换为详情页 URL
	if match := reTTGDetailURL.FindStringSubmatch(trimmed); len(match) >= 2 {
		return fmt.Sprintf("%s/details.php?id=%s", strings.TrimRight(baseURL, "/"), match[1])
	}
	if reIDInURL.MatchString(trimmed) {
		id := reIDInURL.FindStringSubmatch(trimmed)[1]
		return fmt.Sprintf("%s/details.php?id=%s", strings.TrimRight(baseURL, "/"), id)
	}
	if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return fmt.Sprintf("%s/details.php?id=%s", strings.TrimRight(baseURL, "/"), trimmed)
	}
	return strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(trimmed, "/")
}

func buildDirectDownloadURL(baseURL, siteCode, detailURL, torrentID, passkey string) string {
	if baseURL == "" {
		return ""
	}
	// YemaPT 与 M-Team 的直链都必须先调各自接口换取，
	// 不走 NexusPHP 的 download.php 形式，避免生成无效候选。
	if isYemaPTSource(siteCode, baseURL, detailURL) || isMTeamSource(siteCode, baseURL, detailURL) {
		return ""
	}
	// 可乐PT 没有 download.php，直链必须先用 API Key 申请下载授权
	if colaptapi.IsSite(siteCode, baseURL, detailURL) {
		return ""
	}
	trimmedPasskey := strings.TrimSpace(passkey)
	// 好学（hxpt）：直链是 API 形式 /api/v1/torrents/{id}/download，凭会话 Cookie 鉴权，不需要 passkey。
	// 用户/发布结果给的就是直链时原样使用，避免再拼一次。
	if isHxptSource(siteCode, baseURL, detailURL) {
		if id := extractHxptTorrentID(detailURL, torrentID); id != "" {
			if strings.Contains(strings.ToLower(detailURL), "/download") &&
				strings.Contains(strings.ToLower(detailURL), "/torrents/") {
				return strings.TrimSpace(detailURL)
			}
			return fmt.Sprintf("%s/api/v1/torrents/%s/download", strings.TrimRight(baseURL, "/"), id)
		}
		return ""
	}
	// 肉丝（PeerGo）：直链是 API 形式 /api/v1/torrents/{id}/download，凭会话 Cookie 鉴权，不再需要 passkey。
	// 用户直接把下载直链粘进来时原样使用，避免再拼一次。
	if isRousiSource(siteCode, baseURL, detailURL) {
		if id := extractRousiTorrentID(detailURL, torrentID); id != "" {
			if strings.Contains(strings.ToLower(detailURL), "/download") {
				return strings.TrimSpace(detailURL)
			}
			return fmt.Sprintf("%s/api/v1/torrents/%s/download", strings.TrimRight(baseURL, "/"), id)
		}
		return ""
	}
	// TTG: 直链是 /dl/{id}/{passkey}，不是 NexusPHP 的 download.php。
	// 用户直接把 /dl/ 链接粘进来时原样使用（链接里已含 passkey）；
	// 站点配置没有 passkey 时也不能拼 download.php（TTG 没有这个入口），
	// 返回空交给详情页解析出的 /dl/{id}/{token} 链接（凭会话 Cookie 也能下）。
	if isTTGSource(siteCode, baseURL, detailURL) {
		for _, raw := range []string{torrentID, detailURL} {
			trimmedRaw := strings.TrimSpace(raw)
			if !reTTGDetailURL.MatchString(trimmedRaw) {
				continue
			}
			if strings.HasPrefix(strings.ToLower(trimmedRaw), "http://") || strings.HasPrefix(strings.ToLower(trimmedRaw), "https://") {
				return trimmedRaw
			}
			return strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(trimmedRaw, "/")
		}
		if trimmedPasskey == "" {
			return ""
		}
		if id := extractTTGTorrentID(detailURL, torrentID); id != "" {
			return fmt.Sprintf("%s/dl/%s/%s", strings.TrimRight(baseURL, "/"), id, trimmedPasskey)
		}
		return ""
	}
	id := extractDownloadID(siteCode, detailURL, torrentID)
	if id == "" {
		return ""
	}
	if trimmedPasskey != "" {
		return fmt.Sprintf("%s/download.php?id=%s&passkey=%s", strings.TrimRight(baseURL, "/"), id, neturl.QueryEscape(trimmedPasskey))
	}
	return fmt.Sprintf("%s/download.php?id=%s", strings.TrimRight(baseURL, "/"), id)
}

// isTTGSource 判断源站是否为 TTG（ToTheGlory）。
// 参数/返回：siteCode 为站点代码，baseURL/detailURL 为站点地址；命中返回 true。
// 失败场景：不适用。
// 副作用：无。
func isTTGSource(siteCode, baseURL, detailURL string) bool {
	if strings.Contains(strings.ToLower(strings.TrimSpace(siteCode)), "ttg") {
		return true
	}
	for _, raw := range []string{baseURL, detailURL} {
		if strings.Contains(strings.ToLower(strings.TrimSpace(raw)), "totheglory.im") {
			return true
		}
	}
	return false
}

// extractTTGTorrentID 从详情页 /t/{id}/、下载链接 /dl/{id}/{passkey}、details.php?id= 或裸 ID 中取 TTG 数字种子 ID。
// 参数/返回：依次尝试各值，识别到 ID 时返回，否则返回空串。
// 失败场景：输入为空或无法识别 ID。
// 副作用：无。
func extractTTGTorrentID(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if match := reTTGPageURL.FindStringSubmatch(trimmed); len(match) >= 2 {
			return strings.TrimSpace(match[1])
		}
		if match := reTTGDetailURL.FindStringSubmatch(trimmed); len(match) >= 2 {
			return strings.TrimSpace(match[1])
		}
		if match := reIDInURL.FindStringSubmatch(trimmed); len(match) >= 2 {
			return strings.TrimSpace(match[1])
		}
		if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return trimmed
		}
	}
	return ""
}

// isRousiSource 判断源站是否为肉丝（PeerGo 平台）。
// 参数/返回：siteCode 为站点代码，baseURL/detailURL 为站点地址；命中返回 true。
// 失败场景：不适用。
// 副作用：无。
func isRousiSource(siteCode, baseURL, detailURL string) bool {
	if strings.Contains(strings.ToLower(strings.TrimSpace(siteCode)), "rousi") {
		return true
	}
	for _, raw := range []string{baseURL, detailURL} {
		if strings.Contains(strings.ToLower(strings.TrimSpace(raw)), "rousi.pro") {
			return true
		}
	}
	return false
}

// extractRousiTorrentID 从详情页、下载直链或裸 ID 中提取肉丝的数字种子 ID。
// 参数/返回：依次尝试各值，命中 /torrents/{id}、/api/v1/torrents/{id}/download 或纯数字时返回 ID。
// 失败场景：输入为空或无法识别 ID 时返回空串。
// 副作用：无。
func extractRousiTorrentID(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if match := reRousiTorrentPathID.FindStringSubmatch(trimmed); len(match) >= 2 {
			return match[1]
		}
		if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return trimmed
		}
	}
	return ""
}

// isHxptSource 判断源站是否为好学（hxpt，Next.js + 自研 JSON API）。
// 参数/返回：siteCode 为站点代码，baseURL/detailURL 为站点地址；命中返回 true。
// 失败场景：不适用。
// 副作用：无。
func isHxptSource(siteCode, baseURL, detailURL string) bool {
	for _, raw := range []string{siteCode, baseURL, detailURL} {
		if strings.Contains(strings.ToLower(strings.TrimSpace(raw)), "hxpt") {
			return true
		}
	}
	return false
}

// extractHxptTorrentID 从详情页、下载直链或裸 ID 中提取好学的数字种子 ID。
// 参数/返回：依次尝试各值，命中 /torrent/{id}、/torrents/{id}、/api/v1/torrents/{id}/download 或纯数字时返回 ID。
// 失败场景：输入为空或无法识别 ID 时返回空串。
// 副作用：无。
func extractHxptTorrentID(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if match := reHxptTorrentPathID.FindStringSubmatch(trimmed); len(match) >= 2 {
			return match[1]
		}
		if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return trimmed
		}
	}
	return ""
}

// isYemaPTSource 判断源站是否为 YemaPT。
// 参数/返回：siteCode 为站点代码，baseURL/detailURL 为站点地址；命中返回 true。
// 失败场景：不适用。
// 副作用：无。
func isYemaPTSource(siteCode, baseURL, detailURL string) bool {
	needle := "yemapt"
	if strings.Contains(strings.ToLower(strings.TrimSpace(siteCode)), needle) {
		return true
	}
	for _, raw := range []string{baseURL, detailURL} {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.Contains(strings.ToLower(trimmed), needle) {
			return true
		}
	}
	return false
}

// extractYemaPTTorrentID 从 YemaPT 详情地址或裸 ID 中提取数字种子 ID。
// 参数/返回：value 可为 /#/torrent/detail/{id} 形式的 URL、含 id= 的 URL 或纯数字；未命中返回空串。
// 失败场景：输入为空或无法识别 ID。
// 副作用：无。
func extractYemaPTTorrentID(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if match := reYemaPTDetailID.FindStringSubmatch(trimmed); len(match) >= 2 {
		return match[1]
	}
	if match := reIDInURL.FindStringSubmatch(trimmed); len(match) >= 2 {
		return match[1]
	}
	if _, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return trimmed
	}
	return ""
}

// resolveYemaPTDownloadURL 通过 YemaPT 自研接口换取下载 token 并拼接直链。
// 流程：GET /api/torrent/generateDownloadKey?id={id}（响应 data 即 token），
// 再拼接 /api/torrent/download1?token={token} 作为 .torrent 直链。
// 参数/返回：baseURL 站点根地址，cookie 登录态，detailURL/torrentID 用于提取数字种子 ID；返回直链，失败返回空串。
// 失败场景：缺少站点地址、无法提取种子 ID、接口请求失败、响应解析失败或 token 为空。
// 副作用：发起网络请求。
func resolveYemaPTDownloadURL(baseURL, cookie, detailURL, torrentID string) string {
	root := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if root == "" {
		logx.Warnf(sourceDownloadLogModule, "YemaPT 换取下载直链失败 原因=缺少base_url")
		return ""
	}
	id := extractYemaPTTorrentID(torrentID)
	if id == "" {
		id = extractYemaPTTorrentID(detailURL)
	}
	if id == "" {
		logx.Warnf(sourceDownloadLogModule, "YemaPT 换取下载直链失败 detail_url=%s 原因=无法提取种子ID", detailURL)
		return ""
	}

	keyURL := fmt.Sprintf("%s/api/torrent/generateDownloadKey?id=%s", root, id)
	body, err := fetchBinaryWithCookie(keyURL, root+"/", cookie, 45*time.Second)
	if err != nil {
		logx.Warnf(sourceDownloadLogModule, "YemaPT 换取下载直链失败 torrent_id=%s err=%v", id, err)
		return ""
	}
	var resp struct {
		Success      bool   `json:"success"`
		Data         string `json:"data"`
		ErrorMessage string `json:"errorMessage"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		logx.Warnf(sourceDownloadLogModule, "YemaPT 换取下载直链失败 torrent_id=%s 原因=响应解析失败 err=%v", id, err)
		return ""
	}
	token := strings.TrimSpace(resp.Data)
	if !resp.Success || token == "" {
		reason := strings.TrimSpace(resp.ErrorMessage)
		if reason == "" {
			reason = "接口未返回下载 token"
		}
		logx.Warnf(sourceDownloadLogModule, "YemaPT 换取下载直链失败 torrent_id=%s 原因=%s", id, reason)
		return ""
	}
	downloadURL := fmt.Sprintf("%s/api/torrent/download1?token=%s", root, token)
	logx.Infof(sourceDownloadLogModule, "YemaPT 下载直链已生成 torrent_id=%s", id)
	return downloadURL
}

// isMTeamSource 判断源站是否为 M-Team（馒头）。
// 参数/返回：siteCode 为站点代码，baseURL/detailURL 为站点地址；命中返回 true。
// 失败场景：不适用。
// 副作用：无。
func isMTeamSource(siteCode, baseURL, detailURL string) bool {
	return mteamapi.IsSite(siteCode, baseURL, detailURL)
}

// resolveMTeamSourceDownloadURL 用存取令牌换取 M-Team 的种子下载直链。
//
// 流程：POST {apiBase}/api/torrent/genDlToken（multipart，字段 id={种子ID}）
// → 响应 data 即带签名的直链；该直链会 302 到站点下载网关（halomt.com），
// 跟随跳转后返回的才是真正的 .torrent 内容。
//
// 参数/返回：apiBase 为 API 根地址，cookie/passkey 为站点配置的两栏凭据，
// detailURL/torrentID 用于提取数字种子 ID，siteName 仅用于日志；失败返回空串。
// 失败场景：缺少 apiBase、无法提取种子 ID、两栏都解析不出令牌、接口返回失败。
// 副作用：发起网络请求。
func resolveMTeamSourceDownloadURL(apiBase, cookie, passkey, detailURL, torrentID, siteName string) string {
	if strings.TrimSpace(apiBase) == "" {
		logx.Warnf(sourceDownloadLogModule, "M-Team 换取下载直链失败 原因=缺少API根地址")
		return ""
	}
	id := mteamapi.ExtractTorrentID(torrentID)
	if id == "" {
		id = mteamapi.ExtractTorrentID(detailURL)
	}
	if id == "" {
		logx.Warnf(sourceDownloadLogModule, "M-Team 换取下载直链失败 detail_url=%s 原因=无法提取种子ID", detailURL)
		return ""
	}

	// 站点鉴权走 x-api-key，而 PTNexus 站点配置只有 Passkey / Cookie 两栏，
	// 因此两栏都尝试；网页 Cookie 形态会被 ExtractToken 拒绝，不会误当令牌发出。
	token := mteamapi.ResolveToken([]mteamapi.Credential{
		{Source: "Passkey 栏", Value: passkey},
		{Source: "Cookie 栏", Value: cookie},
	})
	if token.Value == "" {
		logx.Warnf(sourceDownloadLogModule, "M-Team 换取下载直链失败 source_site=%s torrent_id=%s 原因=Passkey/Cookie 栏均未解析出存取令牌", siteName, id)
		return ""
	}

	link, err := mteamapi.GenDlToken(apiBase, token.Value, id, 45*time.Second)
	if err != nil {
		logx.Warnf(sourceDownloadLogModule, "M-Team 换取下载直链失败 source_site=%s torrent_id=%s 令牌=%s（来源 %s）err=%v",
			siteName, id, mteamapi.Fingerprint(token.Value), token.Source, err)
		return ""
	}
	logx.Infof(sourceDownloadLogModule, "M-Team 下载直链已生成 source_site=%s torrent_id=%s 令牌=%s（来源 %s）",
		siteName, id, mteamapi.Fingerprint(token.Value), token.Source)
	return link
}

// extractJSONErrorMessage 从响应体中提取站点返回的错误文案，取不到返回空串。
//
// 部分站点在限流或鉴权失败时仍返回 HTTP 200，真正原因只写在 JSON 体里，
// 只按「内容不是 torrent」判断会把原因丢掉，让排查失去线索。
func extractJSONErrorMessage(body []byte) string {
	text := strings.TrimSpace(string(body))
	if !strings.HasPrefix(text, "{") {
		return ""
	}
	var parsed struct {
		Message string `json:"message"`
		Msg     string `json:"msg"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return ""
	}
	if message := strings.TrimSpace(parsed.Message); message != "" {
		return message
	}
	return strings.TrimSpace(parsed.Msg)
}

// extractHTMLAuthErrorMessage 从非 torrent 的 HTML 响应正文里识别鉴权类失败原因。
// 参数/返回：body 为站点响应字节；返回可读结论，判断不出时返回空串。
// 失败场景：不适用。
// 副作用：无。
//
// 站点在 Cookie 失效、Passkey 错误或权限不足时通常返回登录页/错误页（甚至 HTTP 200），
// 只报「内容不是 torrent」会让用户无法区分是配置问题还是资源问题。
func extractHTMLAuthErrorMessage(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	text := strings.ToLower(string(body))
	if len(text) > 16384 {
		text = text[:16384]
	}
	switch {
	case strings.Contains(text, "invalid passkey"),
		strings.Contains(text, "passkey 错误"),
		strings.Contains(text, "passkey不正确"),
		strings.Contains(text, "passkey 不正确"),
		strings.Contains(text, "校验码错误"),
		strings.Contains(text, "密钥错误"):
		return "Passkey 无效，请更新站点配置中的 Passkey"
	case strings.Contains(text, "login.php"),
		strings.Contains(text, "请先登录"),
		strings.Contains(text, "登录后继续"),
		strings.Contains(text, "您还未登录"):
		return "登录页（Cookie 已失效，请更新站点配置中的 Cookie）"
	case strings.Contains(text, "没有权限"),
		strings.Contains(text, "无权下载"),
		strings.Contains(text, "permission denied"),
		strings.Contains(text, "access denied"):
		return "帐号无权下载该种子"
	case strings.Contains(text, "passkey"):
		return "错误页并提及 passkey（可能是 Passkey 无效或未配置）"
	}
	return ""
}

func extractDownloadCandidatesFromDetail(html, baseURL, siteCode, detailURL string) []string {
	matches := reDownloadLink.FindAllStringSubmatch(html, -1)
	candidates := make([]string, 0, len(matches))
	haidanTorrentID := ""
	if strings.Contains(strings.ToLower(strings.TrimSpace(siteCode)), "haidan") {
		haidanTorrentID = extractTorrentIDParam(detailURL)
	}
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		candidate := strings.TrimSpace(stdhtml.UnescapeString(match[1]))
		if candidate == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(candidate), "javascript:") {
			continue
		}
		if strings.HasPrefix(candidate, "//") {
			candidate = "https:" + candidate
		} else if !strings.HasPrefix(strings.ToLower(candidate), "http://") && !strings.HasPrefix(strings.ToLower(candidate), "https://") {
			candidate = strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(candidate, "/")
		}
		if haidanTorrentID != "" {
			candidate = rewriteDownloadIDParam(candidate, haidanTorrentID)
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

func extractDownloadID(siteCode, detailURL, torrentID string) string {
	trimmedSiteCode := strings.ToLower(strings.TrimSpace(siteCode))
	// TTG 的详情页是 /t/{id}/，路径里没有 id= 参数，通用正则取不到，先走专用提取。
	if strings.Contains(trimmedSiteCode, "ttg") {
		if id := extractTTGTorrentID(detailURL, torrentID); id != "" {
			return id
		}
	}
	if strings.Contains(trimmedSiteCode, "haidan") {
		if id := extractTorrentIDParam(detailURL); id != "" {
			return id
		}
		if id := extractTorrentIDParam(torrentID); id != "" {
			return id
		}
	}

	if sub := reIDInURL.FindStringSubmatch(detailURL); len(sub) >= 2 {
		return sub[1]
	}
	if sub := reIDInURL.FindStringSubmatch(torrentID); len(sub) >= 2 {
		return sub[1]
	}
	if _, err := strconv.ParseInt(strings.TrimSpace(torrentID), 10, 64); err == nil {
		return strings.TrimSpace(torrentID)
	}
	return ""
}

func extractTorrentIDParam(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if sub := reTorrentIDURL.FindStringSubmatch(trimmed); len(sub) >= 2 {
		return strings.TrimSpace(sub[1])
	}
	parsed, err := neturl.Parse(trimmed)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Query().Get("torrent_id"))
}

func rewriteDownloadIDParam(candidate, desiredID string) string {
	trimmedCandidate := strings.TrimSpace(candidate)
	trimmedDesiredID := strings.TrimSpace(desiredID)
	if trimmedCandidate == "" || trimmedDesiredID == "" {
		return trimmedCandidate
	}
	parsed, err := neturl.Parse(trimmedCandidate)
	if err != nil {
		return reIDInURL.ReplaceAllString(trimmedCandidate, "id="+trimmedDesiredID)
	}
	query := parsed.Query()
	if query.Get("id") == "" {
		return trimmedCandidate
	}
	query.Set("id", trimmedDesiredID)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func deduplicateURLs(urls []string) []string {
	result := make([]string, 0, len(urls))
	seen := map[string]struct{}{}
	for _, item := range urls {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

func fetchPageWithCookie(targetURL, cookie string, timeout time.Duration) (string, error) {
	body, err := fetchBinaryWithCookie(targetURL, "", cookie, timeout)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func fetchBinaryWithCookie(targetURL, referer, cookie string, timeout time.Duration) ([]byte, error) {
	request, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36")
	if strings.TrimSpace(cookie) != "" {
		request.Header.Set("Cookie", cookie)
	}
	if strings.TrimSpace(referer) != "" {
		request.Header.Set("Referer", referer)
	}
	redirectCount := 0
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			redirectCount = len(via)
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	finalURL := ""
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL.String()
	}
	if isLikelyLoginResponse(response.StatusCode, finalURL, body) {
		redactedTarget := redactURLQuery(targetURL)
		redactedFinal := redactURLQuery(finalURL)
		logx.Warnf(
			sourceDownloadLogModule,
			"请求命中登录页 target_url=%s final_url=%s status=%d redirects=%d",
			redactedTarget,
			redactedFinal,
			response.StatusCode,
			redirectCount,
		)
		return nil, ErrSourceCookieExpired
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func redactURLQuery(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := neturl.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func isLikelyLoginResponse(statusCode int, finalURL string, body []byte) bool {
	if isLoginURL(finalURL) {
		return true
	}
	if statusCode < 200 || statusCode >= 400 {
		return false
	}
	return isLikelyLoginHTML(body)
}

func isLoginURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := neturl.Parse(trimmed)
	if err != nil {
		return strings.Contains(strings.ToLower(trimmed), "login.php")
	}
	path := strings.ToLower(strings.TrimSpace(parsed.Path))
	if strings.HasSuffix(path, "/login.php") || path == "login.php" {
		return true
	}
	query := strings.ToLower(parsed.RawQuery)
	return strings.Contains(path, "login.php") && strings.Contains(query, "returnto=")
}

func isLikelyLoginHTML(content []byte) bool {
	if len(content) == 0 {
		return false
	}
	limit := minInt(len(content), 4096)
	sample := strings.ToLower(string(content[:limit]))
	trimmed := strings.TrimSpace(sample)
	if !strings.HasPrefix(trimmed, "<!doctype") && !strings.HasPrefix(trimmed, "<html") {
		return false
	}
	if strings.Contains(sample, "login.php") && strings.Contains(sample, "returnto=") {
		return true
	}
	if strings.Contains(sample, "name=\"username\"") && strings.Contains(sample, "name=\"password\"") {
		return true
	}
	return strings.Contains(sample, "action=\"login.php\"")
}

func isLikelyTorrent(content []byte) bool {
	if len(content) < 32 {
		return false
	}
	prefix := strings.ToLower(strings.TrimSpace(string(content[:minInt(len(content), 96)])))
	if strings.HasPrefix(prefix, "<html") || strings.HasPrefix(prefix, "<!doctype") {
		return false
	}
	if strings.Contains(prefix, "access denied") || strings.Contains(prefix, "cloudflare") {
		return false
	}
	return bytesHasPrefix(content, []byte("d"))
}

func bytesHasPrefix(content []byte, prefix []byte) bool {
	if len(content) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if content[i] != prefix[i] {
			return false
		}
	}
	return true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func sanitizeTorrentFilePart(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "unknown"
	}
	cleaned := rePathUnsafe.ReplaceAllString(trimmed, "_")
	cleaned = strings.Trim(cleaned, "._-")
	if cleaned == "" {
		return "unknown"
	}
	return cleaned
}

func toStringAny(value any, fallback string) string {
	switch typed := value.(type) {
	case nil:
		return fallback
	case string:
		return typed
	case []byte:
		return string(typed)
	case int:
		return strconv.Itoa(typed)
	case int8:
		return strconv.FormatInt(int64(typed), 10)
	case int16:
		return strconv.FormatInt(int64(typed), 10)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint:
		return strconv.FormatUint(uint64(typed), 10)
	case uint8:
		return strconv.FormatUint(uint64(typed), 10)
	case uint16:
		return strconv.FormatUint(uint64(typed), 10)
	case uint32:
		return strconv.FormatUint(uint64(typed), 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return fallback
	}
}

func toFloatAny(value any) float64 {
	switch typed := value.(type) {
	case nil:
		return 0
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int8:
		return float64(typed)
	case int16:
		return float64(typed)
	case int32:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint:
		return float64(typed)
	case uint8:
		return float64(typed)
	case uint16:
		return float64(typed)
	case uint32:
		return float64(typed)
	case uint64:
		return float64(typed)
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return 0
		}
		if parsed, err := strconv.ParseFloat(text, 64); err == nil {
			return parsed
		}
		return 0
	default:
		return 0
	}
}
