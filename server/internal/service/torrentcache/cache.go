// Package torrentcache 缓存「加种时用到的种子文件」，用于下载器元数据丢失后的自动恢复。
//
// 背景：qBittorrent 只把种子元数据存在自己的 BT_backup 目录里，一旦写盘失败
// （磁盘满是最常见原因），任务仍会以内存中的元数据继续做种，但重启后只剩
// .fastresume，任务退化成 metaDL 空壳：size=0、progress=0、种子文件也导不出来。
// 这种退化是静默的，只有重启才暴露。
//
// 因此加种成功时顺手在 PTNexus 侧留一份副本，同步发现空壳时直接从这里读回来重加，
// 不必回站重新下载（回站要登录、要过 passkey，站点种子还可能已经删了）。
package torrentcache

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/pt-nexus/server/internal/config"
	"github.com/pt-nexus/server/internal/platform/logx"
)

const (
	logModule = "种子缓存"
	// DirEnv 可覆盖缓存目录，缺省为 <data>/torrent_cache。
	DirEnv = "PTNEXUS_TORRENT_CACHE_DIR"
	// fileSuffix 是缓存文件后缀，文件名即 v1 infohash。
	fileSuffix = ".torrent"
)

var (
	dirOnce sync.Once
	dirPath string
)

// Dir 返回缓存目录，首次调用时创建。
// 参数/返回：无入参，返回绝对目录路径。
// 失败场景：目录创建失败时仍返回路径，具体写入失败由 Save 报错。
// 副作用：首次调用会创建目录。
func Dir() string {
	dirOnce.Do(func() {
		if custom := strings.TrimSpace(os.Getenv(DirEnv)); custom != "" {
			dirPath = custom
		} else {
			dirPath = filepath.Join(config.ResolveRuntimePaths().DataDir, "torrent_cache")
		}
	})
	_ = os.MkdirAll(dirPath, 0o755)
	return dirPath
}

// Save 按 infohash 保存种子内容（幂等，已存在同内容时跳过写入）。
// 参数/返回：content 为 .torrent 内容；返回 infohash 与 error。
// 失败场景：bencode 非法、内容为空、写盘失败时返回 error。
// 副作用：在缓存目录写入 <infohash>.torrent。
func Save(content []byte) (string, error) {
	hash, err := InfoHash(content)
	if err != nil {
		return "", err
	}
	if err := SaveAs(hash, content); err != nil {
		return "", err
	}
	return hash, nil
}

// SaveAs 以指定 infohash 保存种子内容。
// 参数/返回：hash 为 infohash；content 为 .torrent 内容；返回 error。
// 失败场景：hash/内容为空、写盘失败时返回 error。
// 副作用：同 Save。
func SaveAs(hash string, content []byte) error {
	normalized := NormalizeHash(hash)
	if normalized == "" {
		return errors.New("infohash 为空或格式非法")
	}
	if len(content) == 0 {
		return errors.New("torrent 内容为空")
	}
	target := filepath.Join(Dir(), normalized+fileSuffix)
	if existing, readErr := os.ReadFile(target); readErr == nil && len(existing) == len(content) {
		return nil
	}
	tmp, err := os.CreateTemp(Dir(), normalized+".tmp*")
	if err != nil {
		return fmt.Errorf("创建临时缓存文件失败: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("写入缓存文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭缓存文件失败: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("落盘缓存文件失败: %w", err)
	}
	return nil
}

// Read 读取指定 infohash 的缓存种子内容。
// 参数/返回：hash 为 infohash；返回内容与 error。
// 失败场景：hash 非法、缓存不存在、读盘失败时返回 error。
// 副作用：无。
func Read(hash string) ([]byte, error) {
	normalized := NormalizeHash(hash)
	if normalized == "" {
		return nil, errors.New("infohash 为空或格式非法")
	}
	content, err := os.ReadFile(filepath.Join(Dir(), normalized+fileSuffix))
	if err != nil {
		return nil, err
	}
	if len(content) == 0 {
		return nil, errors.New("缓存种子内容为空")
	}
	return content, nil
}

// Exists 判断指定 infohash 是否已有缓存。
// 参数/返回：hash 为 infohash；返回是否存在。
// 失败场景：hash 非法时返回 false。
// 副作用：无。
func Exists(hash string) bool {
	normalized := NormalizeHash(hash)
	if normalized == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(Dir(), normalized+fileSuffix))
	return err == nil && info.Size() > 0
}

// Remember 保存种子内容，失败只记录日志。
// 参数/返回：content 为 .torrent 内容；无返回。
// 失败场景：解析或写盘失败时打 warn 日志，不阻断加种主流程。
// 副作用：同 Save。
func Remember(content []byte) {
	hash, err := Save(content)
	if err != nil {
		logx.Warnf(logModule, "保存种子缓存失败 err=%v", err)
		return
	}
	logx.Infof(logModule, "已缓存种子 hash=%s size=%d dir=%s", hash, len(content), Dir())
}

// NormalizeHash 规范化 infohash（转小写并校验 40 位十六进制）。
// 参数/返回：hash 为原始 hash；合法时返回小写形式，非法返回空串。
// 失败场景：长度或字符集不符时返回空串。
// 副作用：无。
func NormalizeHash(hash string) string {
	trimmed := strings.ToLower(strings.TrimSpace(hash))
	if len(trimmed) != 40 {
		return ""
	}
	for _, r := range trimmed {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return ""
		}
	}
	return trimmed
}

// InfoHash 计算 torrent 的 v1 infohash（info 字典原始字节的 SHA1，小写十六进制）。
// 参数/返回：content 为 .torrent 内容；返回 infohash 与 error。
// 失败场景：bencode 非法、缺少 info 时返回 error。
// 副作用：无。
func InfoHash(content []byte) (string, error) {
	start, end, err := infoSpan(content)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(content[start:end])
	return hex.EncodeToString(sum[:]), nil
}

// bencodeParser 是仅够定位 info 字典的最小 bencode 扫描器。
type bencodeParser struct {
	data []byte
	idx  int
}

// span 记录字典里一个键值对「值」的字节区间。
type span struct {
	key   string
	start int
	end   int
}

func (p *bencodeParser) expect(ch byte) error {
	if p.idx >= len(p.data) || p.data[p.idx] != ch {
		return fmt.Errorf("bencode expect %q at %d", ch, p.idx)
	}
	p.idx++
	return nil
}

func (p *bencodeParser) parseValue() error {
	if p.idx >= len(p.data) {
		return errors.New("bencode unexpected eof")
	}
	switch p.data[p.idx] {
	case 'i':
		return p.parseInt()
	case 'l':
		p.idx++
		for p.idx < len(p.data) && p.data[p.idx] != 'e' {
			if err := p.parseValue(); err != nil {
				return err
			}
		}
		return p.expect('e')
	case 'd':
		if _, err := p.parseDictSpans(); err != nil {
			return err
		}
		return nil
	default:
		if p.data[p.idx] >= '0' && p.data[p.idx] <= '9' {
			_, err := p.parseBytes()
			return err
		}
		return fmt.Errorf("bencode invalid token %q at %d", p.data[p.idx], p.idx)
	}
}

func (p *bencodeParser) parseInt() error {
	if err := p.expect('i'); err != nil {
		return err
	}
	start := p.idx
	for p.idx < len(p.data) && p.data[p.idx] != 'e' {
		p.idx++
	}
	if p.idx >= len(p.data) {
		return errors.New("bencode int missing terminator")
	}
	if _, err := strconv.ParseInt(string(p.data[start:p.idx]), 10, 64); err != nil {
		return err
	}
	return p.expect('e')
}

func (p *bencodeParser) parseBytes() ([]byte, error) {
	start := p.idx
	for p.idx < len(p.data) && p.data[p.idx] >= '0' && p.data[p.idx] <= '9' {
		p.idx++
	}
	if p.idx >= len(p.data) || p.data[p.idx] != ':' || p.idx == start {
		return nil, fmt.Errorf("bencode string length invalid at %d", start)
	}
	length, err := strconv.Atoi(string(p.data[start:p.idx]))
	p.idx++
	if err != nil {
		return nil, err
	}
	if length < 0 || p.idx+length > len(p.data) {
		return nil, errors.New("bencode string out of bounds")
	}
	value := p.data[p.idx : p.idx+length]
	p.idx += length
	return value, nil
}

func (p *bencodeParser) parseDictSpans() ([]span, error) {
	if err := p.expect('d'); err != nil {
		return nil, err
	}
	spans := make([]span, 0, 12)
	for p.idx < len(p.data) && p.data[p.idx] != 'e' {
		keyBytes, err := p.parseBytes()
		if err != nil {
			return nil, err
		}
		start := p.idx
		if err := p.parseValue(); err != nil {
			return nil, err
		}
		spans = append(spans, span{key: string(keyBytes), start: start, end: p.idx})
	}
	if err := p.expect('e'); err != nil {
		return nil, err
	}
	return spans, nil
}

// infoSpan 定位顶层 info 字典的字节区间。
func infoSpan(content []byte) (int, int, error) {
	if len(content) == 0 {
		return 0, 0, errors.New("torrent 内容为空")
	}
	p := &bencodeParser{data: content}
	spans, err := p.parseDictSpans()
	if err != nil {
		return 0, 0, fmt.Errorf("解析 torrent 顶层结构失败: %w", err)
	}
	for _, item := range spans {
		if item.key == "info" {
			return item.start, item.end, nil
		}
	}
	return 0, 0, errors.New("torrent 缺少 info 字段")
}
