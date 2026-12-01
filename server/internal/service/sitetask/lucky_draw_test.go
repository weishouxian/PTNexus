package sitetask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestLuckyDrawBuiltinTasks 校验幸运大转盘只挂在音乐乌托邦上，且与刮刮乐互不干扰。
func TestLuckyDrawBuiltinTasks(t *testing.T) {
	tasks := builtinTasks("musopia")
	if len(tasks) != 1 || tasks[0].ID != builtinLuckyDrawTaskID {
		t.Fatalf("musopia 应有一条幸运大转盘 实际=%+v", tasks)
	}
	if tasks[0].Name != "任务幸运大转盘" || tasks[0].Status != "builtin" {
		t.Fatalf("内置任务名称/状态不符 实际=%+v", tasks[0])
	}
	if tasks := builtinTasks("Musopia"); len(tasks) != 1 {
		t.Fatalf("站点代码大小写不敏感 实际=%+v", tasks)
	}
	if tasks := builtinTasks("hdvideo"); len(tasks) != 1 || tasks[0].ID != builtinScratchTaskID {
		t.Fatalf("hdvideo 只应有一条刮刮乐 实际=%+v", tasks)
	}
	if tasks := builtinTasks("xingyunge"); len(tasks) != 0 {
		t.Fatalf("其它站点不应有内置任务 实际=%+v", tasks)
	}
	// 两个内置动作都算「不依赖任务页」的内置计划。
	if !isBuiltinPlan(builtinLuckyDrawTaskID) || !isBuiltinPlan(builtinScratchTaskID) || isBuiltinPlan("19") {
		t.Fatalf("isBuiltinPlan 判定不符")
	}
}

// TestParseLuckyDrawNumber 校验站点返回的字符串数字解析（含千分位）。
func TestParseLuckyDrawNumber(t *testing.T) {
	cases := []struct {
		text string
		want float64
		ok   bool
	}{
		{"6660.0", 6660, true},
		{"666.0", 666, true},
		{"143200.1", 143200.1, true},
		{"143,200.1", 143200.1, true},
		{"0.0", 0, true},
		{"", 0, false},
		{"abc", 0, false},
	}
	for _, item := range cases {
		value, ok := parseLuckyDrawNumber(item.text)
		if ok != item.ok || value != item.want {
			t.Fatalf("parseLuckyDrawNumber(%q) 期望=(%v,%v) 实际=(%v,%v)",
				item.text, item.want, item.ok, value, ok)
		}
	}
}

// TestLuckyDrawUploadGiB 校验上传量从 label 解析：GiB 必须带 i，其它单位按进制折算。
func TestLuckyDrawUploadGiB(t *testing.T) {
	cases := []struct {
		label string
		want  float64
		ok    bool
	}{
		{"10 GiB 上传量", 10, true},
		{"1.5 TiB 上传量", 1536, true},
		{"512 MiB 上传量", 0.5, true},
		{"1 TB 上传量", 1e12 / (1 << 30), true},
		{"谢谢参与", 0, false},
		{"1000 魔力", 0, false},
	}
	for _, item := range cases {
		value, ok := luckyDrawUploadGiB(item.label)
		if ok != item.ok {
			t.Fatalf("luckyDrawUploadGiB(%q) 可解析性不符 实际=%v", item.label, ok)
		}
		if ok && value != item.want {
			t.Fatalf("luckyDrawUploadGiB(%q)=%v 期望=%v", item.label, value, item.want)
		}
	}
}

// TestNewLuckyDrawKey 校验幂等键是标准 UUID v4。
func TestNewLuckyDrawKey(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := make(map[string]bool, 64)
	for index := 0; index < 64; index++ {
		key, err := newLuckyDrawKey()
		if err != nil {
			t.Fatalf("生成失败：%v", err)
		}
		if !pattern.MatchString(key) {
			t.Fatalf("不是 UUID v4：%s", key)
		}
		if seen[key] {
			t.Fatalf("生成重复 key：%s", key)
		}
		seen[key] = true
	}
}

// TestSummarizeLuckyDraw 校验执行日志里的汇总文案。
func TestSummarizeLuckyDraw(t *testing.T) {
	summary := summarizeLuckyDraw(luckyDrawTally{
		Rounds: 10, Draws: 100, Spent: 66600, Bonus: 88000, Upload: 40,
		BonusN: 52, UploadN: 4, Cards: 6, Invites: 1, VIPs: 2, Miss: 35,
		Balance: 165400.1,
	})
	for _, want := range []string{
		"抽了 100 次（10 次请求）",
		"消耗魔力 66,600",
		"获得魔力 88,000（中奖 52 次）",
		"获得上传量 40 GiB（中奖 4 次）",
		"补签卡 6 张",
		"邀请 1 个",
		"VIP 2 天",
		"谢谢参与 35 次",
		"净收益 +21,400 魔力",
		"余额 165,400.1",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("汇总缺少 %q：%s", want, summary)
		}
	}

	if got := summarizeLuckyDraw(luckyDrawTally{Stopped: "今日次数已用完（100/100）"}); !strings.Contains(got, "未执行") {
		t.Fatalf("零次执行的汇总不符：%s", got)
	}
}

// luckyDrawStub 是一个假转盘站点：页面给 csrf、state 给额度、spin 按预设返回收据。
type luckyDrawStub struct {
	csrf        string
	state       luckyDrawState
	spins       int
	counts      []int
	keys        []string
	revisions   []int
	firstStatus int // 非 0 时，前 N 次 spin 返回该状态码（模拟 CSRF 过期）
	failTimes   int
	prizes      []luckyDrawPrize
}

func (stub *luckyDrawStub) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/plugin/lucky-draw":
			if !strings.Contains(r.Header.Get("Cookie"), "c_secure_pass") {
				t.Errorf("打开转盘页没带 Cookie")
			}
			fmt.Fprintf(w, `<html><head><meta name="csrf-token" content="%s"></head><body></body></html>`, stub.csrf)
		case "/plugin/lucky-draw/state":
			if r.Header.Get("Accept") != "application/json" {
				t.Errorf("state 请求 Accept 不符：%q", r.Header.Get("Accept"))
			}
			_ = json.NewEncoder(w).Encode(stub.state)
		case "/plugin/lucky-draw/spin":
			if r.Method != http.MethodPost {
				t.Errorf("spin 必须 POST 实际=%s", r.Method)
			}
			if r.Header.Get("X-CSRF-TOKEN") != stub.csrf {
				t.Errorf("CSRF 头不符：%q", r.Header.Get("X-CSRF-TOKEN"))
			}
			if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Errorf("Content-Type 必须是 JSON 实际=%q", ct)
			}
			var payload struct {
				Count      int    `json:"count"`
				RequestKey string `json:"request_key"`
				Revision   int    `json:"revision"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("请求体解析失败：%v", err)
			}
			stub.spins++
			stub.counts = append(stub.counts, payload.Count)
			stub.keys = append(stub.keys, payload.RequestKey)
			stub.revisions = append(stub.revisions, payload.Revision)
			if stub.failTimes > 0 && stub.spins <= stub.failTimes {
				w.WriteHeader(stub.firstStatus)
				_, _ = fmt.Fprint(w, `{"message":"CSRF token mismatch."}`)
				return
			}
			records := make([]luckyDrawPrize, 0, payload.Count)
			for index := 0; index < payload.Count; index++ {
				records = append(records, stub.prizes[(index+stub.spins)%len(stub.prizes)])
			}
			cost := float64(payload.Count) * 666
			stub.state.TodayCount += payload.Count
			stub.state.Balance = fmt.Sprintf("%.1f", mustFloat(stub.state.Balance)+cost)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"batch_id":    1000 + stub.spins,
				"replayed":    false,
				"count":       payload.Count,
				"total_cost":  fmt.Sprintf("%.1f", cost),
				"balance":     stub.state.Balance,
				"records":     records,
				"today_count": stub.state.TodayCount,
				"total_count": 400 + stub.state.TodayCount,
			})
		default:
			t.Errorf("意外路径：%s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func mustFloat(text string) float64 {
	value, _ := parseLuckyDrawNumber(text)
	return value
}

// TestRunLuckyDrawLoop 用假站点跑一轮：校验额度按 10 抽切分、汇总口径与请求头。
func TestRunLuckyDrawLoop(t *testing.T) {
	stub := &luckyDrawStub{
		csrf: "csrf-token-for-test",
		state: luckyDrawState{
			UserID: 12369, Balance: "143200.1", TodayCount: 80, Enabled: true,
			Revision: 34, Cost: "666.0", DailyLimit: 100,
		},
		prizes: []luckyDrawPrize{
			{Name: "小小幸运", Type: "bonus", Label: "1,000 魔力", Bonus: "1000.0"},
			{Name: "时光补给卡", Type: "attendance_card", Label: "1 张补签卡", Bonus: "1.0"},
			{Name: "上传加油包", Type: "upload", Label: "10 GiB 上传量", Bonus: "0.0"},
			{Name: "下次好运", Type: "nothing", Label: "谢谢参与", Bonus: "0.0"},
		},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	svc := &Service{}
	// 剩 20 抽额度 + 3 轮：前两轮各 10 抽，第三轮发现额度没了直接结束。
	summary, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 3, 0)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if stub.spins != 2 {
		t.Fatalf("应只发 2 次请求 实际=%d（counts=%v）", stub.spins, stub.counts)
	}
	for index, count := range stub.counts {
		if count != 10 {
			t.Fatalf("第 %d 次 count 应为 10 实际=%d", index+1, count)
		}
	}
	for _, revision := range stub.revisions {
		if revision != 34 {
			t.Fatalf("revision 应取自 state=34 实际=%d", revision)
		}
	}
	if !strings.Contains(summary, "抽了 20 次（2 次请求）") {
		t.Fatalf("抽奖次数不符：%s", summary)
	}
	if !strings.Contains(summary, "消耗魔力 13,320") {
		t.Fatalf("消耗不符：%s", summary)
	}
	if !strings.Contains(summary, "今日次数已用完（100/100）") {
		t.Fatalf("应说明额度用完：%s", summary)
	}
}

// TestRunLuckyDrawLoopSingleWhenQuotaLeft 校验额度不足 10 时降级成单抽（站点只接受 1 或 10）。
func TestRunLuckyDrawLoopSingleWhenQuotaLeft(t *testing.T) {
	stub := &luckyDrawStub{
		csrf: "csrf-token-for-test",
		state: luckyDrawState{
			Balance: "10000.0", TodayCount: 99, Enabled: true,
			Revision: 7, Cost: "666.0", DailyLimit: 100,
		},
		prizes: []luckyDrawPrize{{Name: "下次好运", Type: "nothing", Label: "谢谢参与", Bonus: "0.0"}},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	svc := &Service{}
	summary, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 5, 0)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if len(stub.counts) != 1 || stub.counts[0] != 1 {
		t.Fatalf("只剩 1 次额度时应单抽 实际=%v", stub.counts)
	}
	if !strings.Contains(summary, "抽了 1 次") {
		t.Fatalf("汇总不符：%s", summary)
	}
}

// TestRunLuckyDrawLoopQuotaExhausted 校验一开局额度就是 0 时记 skip（一天安排两轮不该第二轮报错）。
func TestRunLuckyDrawLoopQuotaExhausted(t *testing.T) {
	stub := &luckyDrawStub{
		csrf: "csrf-token-for-test",
		state: luckyDrawState{
			Balance: "10000.0", TodayCount: 100, Enabled: true,
			Revision: 7, Cost: "666.0", DailyLimit: 100,
		},
		prizes: []luckyDrawPrize{{Name: "下次好运", Type: "nothing"}},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	svc := &Service{}
	summary, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 3, 0)
	if stub.spins != 0 {
		t.Fatalf("额度用完不应发请求 实际=%d", stub.spins)
	}
	var skipped claimSkippedError
	if !errors.As(err, &skipped) {
		t.Fatalf("应返回 claimSkippedError 实际=%T %v", err, err)
	}
	if !strings.Contains(summary, "未执行") || !strings.Contains(summary, "今日次数已用完") {
		t.Fatalf("说明不符：%s", summary)
	}
}

// TestRunLuckyDrawLoopCSRFRetry 校验 419（CSRF 过期）后重抓 token 重试，且复用同一个幂等键。
func TestRunLuckyDrawLoopCSRFRetry(t *testing.T) {
	stub := &luckyDrawStub{
		csrf: "csrf-token-for-test",
		state: luckyDrawState{
			Balance: "10000.0", TodayCount: 90, Enabled: true,
			Revision: 12, Cost: "666.0", DailyLimit: 100,
		},
		firstStatus: 419,
		failTimes:   1,
		prizes:      []luckyDrawPrize{{Name: "小小幸运", Type: "bonus", Label: "1,000 魔力", Bonus: "1000.0"}},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	svc := &Service{}
	if _, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 1, 0); err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if stub.spins != 2 {
		t.Fatalf("419 后应重试一次 实际请求=%d", stub.spins)
	}
	if stub.keys[0] != stub.keys[1] {
		t.Fatalf("重试必须复用同一个幂等键（否则可能重复扣费）：%q vs %q", stub.keys[0], stub.keys[1])
	}
}

// TestRunLuckyDrawLoopDisabled 校验站点关闭转盘时记 skip 而不是失败。
func TestRunLuckyDrawLoopDisabled(t *testing.T) {
	stub := &luckyDrawStub{
		csrf:  "csrf-token-for-test",
		state: luckyDrawState{Enabled: false, Revision: 3, Cost: "666.0", DailyLimit: 100},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	svc := &Service{}
	_, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 3, 0)
	var skipped claimSkippedError
	if !errors.As(err, &skipped) {
		t.Fatalf("关闭转盘应记 skip 实际=%T %v", err, err)
	}
	if stub.spins != 0 {
		t.Fatalf("关闭时不应发抽奖请求 实际=%d", stub.spins)
	}
}

// TestRunLuckyDrawLoopLoginPage 校验 Cookie 失效时整轮报错。
func TestRunLuckyDrawLoopLoginPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body><form action="takelogin.php"><input name="password"></form>登录</body></html>`)
	}))
	defer server.Close()

	svc := &Service{}
	_, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 3, 0)
	if err == nil || !strings.Contains(err.Error(), "Cookie") {
		t.Fatalf("应提示 Cookie 失效 实际=%v", err)
	}
}

// TestRunLuckyDrawLoopInterval 校验轮间真的按间隔等待（避免连打被站点风控）。
func TestRunLuckyDrawLoopInterval(t *testing.T) {
	stub := &luckyDrawStub{
		csrf: "csrf-token-for-test",
		state: luckyDrawState{
			Balance: "10000.0", TodayCount: 80, Enabled: true,
			Revision: 5, Cost: "666.0", DailyLimit: 100,
		},
		prizes: []luckyDrawPrize{{Name: "下次好运", Type: "nothing", Label: "谢谢参与"}},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	svc := &Service{}
	started := time.Now()
	if _, err := svc.runLuckyDrawLoop(context.Background(), siteTarget{
		SiteCode: "musopia", BaseURL: server.URL, Cookie: "c_secure_pass=x",
	}, server.URL, 2, 120*time.Millisecond); err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if elapsed := time.Since(started); elapsed < 120*time.Millisecond {
		t.Fatalf("两轮之间应至少等待 120ms 实际=%v", elapsed)
	}
	if stub.spins != 2 {
		t.Fatalf("应发 2 次请求 实际=%d", stub.spins)
	}
}
