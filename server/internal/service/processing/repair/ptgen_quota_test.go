package repair

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestPTGenQuotaRules 校验豆影的额度就是用户指定的 10 次/分钟、200 次/天。
func TestPTGenQuotaRules(t *testing.T) {
	rule, ok := ptgenQuotaRules["doubaninfo"]
	if !ok {
		t.Fatalf("豆影应配置本地额度")
	}
	if rule.PerMinute != 10 || rule.PerDay != 200 {
		t.Fatalf("豆影额度不符 实际=%d/分钟 %d/天", rule.PerMinute, rule.PerDay)
	}
	// 其它节点（自建 workers 等）不在规则表里，不该被限。
	if _, exists := ptgenQuotaRules["workers"]; exists {
		t.Fatalf("自建节点不应被本地限频")
	}
}

// TestPTGenQuotaPerMinute 校验每分钟 10 次的滑动窗口。
func TestPTGenQuotaPerMinute(t *testing.T) {
	resetPTGenQuotaForTest()
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, ptgenQuotaLocation)

	for index := 0; index < 10; index++ {
		// 每次隔 5 秒，全部落在同一分钟内。
		ok, reason := ptgenQuotaTake("doubaninfo", start.Add(time.Duration(index)*5*time.Second))
		if !ok {
			t.Fatalf("第 %d 次应放行 实际被拒：%s", index+1, reason)
		}
	}
	ok, reason := ptgenQuotaTake("doubaninfo", start.Add(50*time.Second))
	if ok {
		t.Fatalf("第 11 次应被分钟限制拒绝")
	}
	if !strings.Contains(reason, "每分钟最多 10 次") {
		t.Fatalf("拒绝原因不符：%s", reason)
	}

	// 滑动窗口：等到第 1 次滑出 60 秒窗口（第 1 次在 0s，61s 时过期）就能再放行一次。
	ok, reason = ptgenQuotaTake("doubaninfo", start.Add(61*time.Second))
	if !ok {
		t.Fatalf("窗口滑过后应恢复 实际被拒：%s", reason)
	}
	// 但只恢复 1 个名额：紧接着再要一次就会被拒（此时窗口内是 2..10 次 + 61s 这次共 10 条）。
	if ok, _ := ptgenQuotaTake("doubaninfo", start.Add(62*time.Second)); ok {
		t.Fatalf("恢复名额应只有一个")
	}
}

// TestPTGenQuotaPerDay 校验每日 200 次上限。
func TestPTGenQuotaPerDay(t *testing.T) {
	resetPTGenQuotaForTest()
	start := time.Date(2026, 12, 10, 9, 0, 0, 0, ptgenQuotaLocation)

	// 每分钟打满 10 次，20 分钟正好用掉 200 次。
	allowed := 0
	for minute := 0; minute < 20; minute++ {
		for index := 0; index < 10; index++ {
			at := start.Add(time.Duration(minute)*time.Minute + time.Duration(index)*time.Second)
			if ok, reason := ptgenQuotaTake("doubaninfo", at); ok {
				allowed++
			} else {
				t.Fatalf("第 %d 分钟第 %d 次不该被拒：%s", minute+1, index+1, reason)
			}
		}
	}
	if allowed != 200 {
		t.Fatalf("应放行 200 次 实际=%d", allowed)
	}

	usedMinute, usedDay := ptgenQuotaUsage("doubaninfo", start.Add(20*time.Minute))
	if usedDay != 200 {
		t.Fatalf("当日用量统计不符 实际=%d", usedDay)
	}
	if usedMinute > 10 {
		t.Fatalf("分钟用量不可能超过上限 实际=%d", usedMinute)
	}

	// 等一分钟窗口彻底空掉（21 分钟后），此时只剩每日上限生效。
	ok, reason := ptgenQuotaTake("doubaninfo", start.Add(21*time.Minute))
	if ok {
		t.Fatalf("第 201 次应被每日上限拒绝")
	}
	if !strings.Contains(reason, "每天最多 200 次") {
		t.Fatalf("拒绝原因不符：%s", reason)
	}
}

// TestPTGenQuotaResetsNextDay 校验北京时间跨天后额度重置。
func TestPTGenQuotaResetsNextDay(t *testing.T) {
	resetPTGenQuotaForTest()
	// 先把某天用满。
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, ptgenQuotaLocation)
	allowed := 0
	for minute := 0; minute < 20; minute++ {
		for index := 0; index < 10; index++ {
			if ok, _ := ptgenQuotaTake("doubaninfo", start.Add(time.Duration(minute)*time.Minute+time.Duration(index)*time.Second)); ok {
				allowed++
			}
		}
	}
	if allowed != 200 {
		t.Fatalf("首日应放行 200 次 实际=%d", allowed)
	}
	if ok, _ := ptgenQuotaTake("doubaninfo", start.Add(30*time.Minute)); ok {
		t.Fatalf("首日用满后应被拒")
	}

	// 次日 00:00:01：天窗口重置，立刻可用。
	nextDay := time.Date(2026, 12, 11, 0, 0, 1, 0, ptgenQuotaLocation)
	if ok, reason := ptgenQuotaTake("doubaninfo", nextDay); !ok {
		t.Fatalf("跨天后应重置 实际被拒：%s", reason)
	}
	if _, usedDay := ptgenQuotaUsage("doubaninfo", nextDay); usedDay != 1 {
		t.Fatalf("跨天后当日用量应重新从 1 开始 实际=%d", usedDay)
	}
}

// TestPTGenQuotaIgnoresUnknownNodes 校验没配额度的节点完全不受影响。
func TestPTGenQuotaIgnoresUnknownNodes(t *testing.T) {
	resetPTGenQuotaForTest()
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, ptgenQuotaLocation)
	for index := 0; index < 500; index++ {
		if ok, reason := ptgenQuotaTake("workers", start); !ok {
			t.Fatalf("自建节点不该被限频 实际被拒：%s", reason)
		}
	}
	// 大小写与空格不敏感。
	if ok, _ := ptgenQuotaTake("  DoubanInfo  ", start); !ok {
		t.Fatalf("节点 ID 应大小写/空格不敏感")
	}
}

// TestPTGenQuotaConcurrent 校验并发下也不会超额放行。
func TestPTGenQuotaConcurrent(t *testing.T) {
	resetPTGenQuotaForTest()
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, ptgenQuotaLocation)

	var allowed int64
	var wg sync.WaitGroup
	for index := 0; index < 40; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := ptgenQuotaTake("doubaninfo", start); ok {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != 10 {
		t.Fatalf("并发下应恰好放行 10 次 实际=%d", allowed)
	}
}
