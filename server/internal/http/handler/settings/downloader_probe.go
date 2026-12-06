package settings

import (
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 连接探测缓存：首页 /api/downloader_info 会为每个下载器做一次真实登录探测，
// 页面刷新再频繁也不该反复打下载器。这里把探测结果按「配置指纹」缓存，
// 有效期与报表展示页的采集间隔（traffic_collect_interval_minutes）一致。
const (
	probeFailureTTLMinutes = 5
	probeMaxEntries        = 64
)

type probeEntry struct {
	ready   chan struct{}
	version string
	errMsg  string
	at      time.Time
	ttl     time.Duration
}

// downloaderProbe 是下载器版本探测的进程内缓存（含同 key 并发合并）。
type downloaderProbe struct {
	mu      sync.Mutex
	entries map[string]*probeEntry
}

func newDownloaderProbe() *downloaderProbe {
	return &downloaderProbe{entries: map[string]*probeEntry{}}
}

// resolve 返回探测结果：命中未过期缓存直接复用，未命中时执行 fn 并写入缓存。
// 参数/返回：key 为配置指纹，ttl 为成功结果的有效期；返回版本号与错误文本（空表示成功）。
// 失败场景：fn 返回错误时错误文本被缓存，但有效期收缩到 5 分钟，避免一次抖动被放大成整个采集周期。
// 副作用：可能发起一次真实网络探测（同一 key 并发调用只会探测一次）。
func (p *downloaderProbe) resolve(key string, ttl time.Duration, fn func() (string, error)) (string, string) {
	for {
		p.mu.Lock()
		entry, ok := p.entries[key]
		if ok {
			select {
			case <-entry.ready:
				if time.Since(entry.at) < entry.ttl {
					version, errMsg := entry.version, entry.errMsg
					p.mu.Unlock()
					return version, errMsg
				}
				delete(p.entries, key)
			default:
				// 已有 goroutine 在探测，等它出结果后重新取缓存。
				p.mu.Unlock()
				<-entry.ready
				continue
			}
		}
		p.pruneLocked()
		entry = &probeEntry{ready: make(chan struct{}), ttl: ttl}
		p.entries[key] = entry
		p.mu.Unlock()

		version, err := fn()
		errMsg := ""
		effectiveTTL := ttl
		if err != nil {
			errMsg = err.Error()
			failureTTL := time.Duration(probeFailureTTLMinutes) * time.Minute
			if failureTTL < effectiveTTL {
				effectiveTTL = failureTTL
			}
		}

		p.mu.Lock()
		entry.version = version
		entry.errMsg = errMsg
		entry.ttl = effectiveTTL
		entry.at = time.Now()
		close(entry.ready)
		p.mu.Unlock()
		return version, errMsg
	}
}

// pruneLocked 清理已过期条目，避免下载器配置反复改动导致 key 无限增长。
// 调用方必须已持有 p.mu。
func (p *downloaderProbe) pruneLocked() {
	if len(p.entries) < probeMaxEntries {
		return
	}
	now := time.Now()
	for key, entry := range p.entries {
		select {
		case <-entry.ready:
			if now.Sub(entry.at) >= entry.ttl {
				delete(p.entries, key)
			}
		default:
		}
	}
}

// downloaderProbeKey 用下载器配置生成缓存指纹。
// 配置改动（host / 账号 / 密码 / 代理）后 key 随之变化，首页会立刻重新探测，不会拿到旧结果。
func downloaderProbeKey(cfg map[string]any) string {
	h := fnv.New64a()
	parts := []string{
		handlerToString(cfg["id"], ""),
		strings.ToLower(strings.TrimSpace(handlerToString(cfg["type"], ""))),
		strings.TrimSpace(handlerToString(cfg["host"], "")),
		handlerToString(cfg["username"], ""),
		handlerToString(cfg["password"], ""),
		strconv.FormatBool(handlerToBool(cfg["use_proxy"], false)),
		strconv.Itoa(handlerToInt(cfg["proxy_port"], 9090)),
	}
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 16)
}
