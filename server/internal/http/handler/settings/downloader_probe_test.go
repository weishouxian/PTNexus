package settings

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDownloaderProbeCachesWithinTTL 验证同一份探测结果在 TTL 内只真正执行一次。
func TestDownloaderProbeCachesWithinTTL(t *testing.T) {
	probe := newDownloaderProbe()
	var calls int32
	fn := func() (string, error) {
		atomic.AddInt32(&calls, 1)
		return "v4.6.0", nil
	}

	for i := 0; i < 5; i++ {
		version, errMsg := probe.resolve("key", time.Minute, fn)
		if version != "v4.6.0" || errMsg != "" {
			t.Fatalf("第 %d 次探测结果异常 version=%q err=%q", i, version, errMsg)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("TTL 内应只探测一次，实际 %d 次", got)
	}
}

// TestDownloaderProbeExpires 验证超过 TTL 后会重新探测。
func TestDownloaderProbeExpires(t *testing.T) {
	probe := newDownloaderProbe()
	var calls int32
	fn := func() (string, error) {
		atomic.AddInt32(&calls, 1)
		return "v1", nil
	}

	probe.resolve("key", 20*time.Millisecond, fn)
	time.Sleep(30 * time.Millisecond)
	probe.resolve("key", 20*time.Millisecond, fn)
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("TTL 过期后应重新探测，实际 %d 次", got)
	}
}

// TestDownloaderProbeFailureTTLShrinks 验证失败结果的有效期被收缩，避免一次抖动被放大。
func TestDownloaderProbeFailureTTLShrinks(t *testing.T) {
	probe := newDownloaderProbe()
	var calls int32
	fn := func() (string, error) {
		atomic.AddInt32(&calls, 1)
		return "", errors.New("连接失败")
	}

	// 传入 1 小时 TTL，失败后实际有效期应收缩到 5 分钟。
	_, errMsg := probe.resolve("key", time.Hour, fn)
	if errMsg == "" {
		t.Fatal("失败探测应返回错误文本")
	}

	probe.mu.Lock()
	entry := probe.entries["key"]
	probe.mu.Unlock()
	if entry == nil {
		t.Fatal("失败结果也应写入缓存")
	}
	if entry.ttl > probeFailureTTLMinutes*time.Minute {
		t.Fatalf("失败缓存有效期应收缩到 %dm，实际 %s", probeFailureTTLMinutes, entry.ttl)
	}
}

// TestDownloaderProbeMergesConcurrentCalls 验证并发请求只会触发一次真实探测。
func TestDownloaderProbeMergesConcurrentCalls(t *testing.T) {
	probe := newDownloaderProbe()
	var calls int32
	fn := func() (string, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(20 * time.Millisecond)
		return "v1", nil
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if version, errMsg := probe.resolve("key", time.Minute, fn); version != "v1" || errMsg != "" {
				t.Errorf("并发探测结果异常 version=%q err=%q", version, errMsg)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("并发调用应合并为一次探测，实际 %d 次", got)
	}
}

// TestDownloaderProbeKeyChangesWithConfig 验证下载器配置改动后缓存 key 变化。
func TestDownloaderProbeKeyChangesWithConfig(t *testing.T) {
	base := map[string]any{
		"id":       "dl1",
		"type":     "qbittorrent",
		"host":     "http://192.168.5.3:8080",
		"username": "admin",
		"password": "old",
	}
	keyA := downloaderProbeKey(base)

	changed := map[string]any{
		"id":       "dl1",
		"type":     "qbittorrent",
		"host":     "http://192.168.5.3:8080",
		"username": "admin",
		"password": "new",
	}
	keyB := downloaderProbeKey(changed)

	if keyA == keyB {
		t.Fatal("密码变更后 key 应变化，否则会复用旧探测结果")
	}
}
