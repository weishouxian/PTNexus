package sitetask

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestPlayletDrawBuiltinTasks 校验抽卡只挂在 PlayLet 上，且被算作内置动作。
func TestPlayletDrawBuiltinTasks(t *testing.T) {
	tasks := builtinTasks("playletpt")
	if len(tasks) != 1 || tasks[0].ID != builtinPlayletDrawTaskID {
		t.Fatalf("playletpt 应有一条内置抽卡 实际=%+v", tasks)
	}
	if tasks[0].Name != "任务抽卡" || tasks[0].Status != "builtin" {
		t.Fatalf("内置任务名称/状态不符 实际=%+v", tasks[0])
	}
	if tasks := builtinTasks("PlayletPT"); len(tasks) != 1 {
		t.Fatalf("站点代码大小写不敏感 实际=%+v", tasks)
	}
	if tasks := builtinTasks("hdvideo"); len(tasks) != 1 || tasks[0].ID != builtinScratchTaskID {
		t.Fatalf("hdvideo 只应有一条刮刮乐 实际=%+v", tasks)
	}
	if tasks := builtinTasks("xingyunge"); len(tasks) != 0 {
		t.Fatalf("其它站点不应有内置任务 实际=%+v", tasks)
	}
	if !isBuiltinPlan(builtinPlayletDrawTaskID) || isBuiltinPlan("12") {
		t.Fatalf("isBuiltinPlan 判定不符")
	}
	if !isPlayletDrawPlan(builtinPlayletDrawTaskID) || !isPlayletDrawPlan(" builtin:playlet-draw ") {
		t.Fatalf("isPlayletDrawPlan 判定不符")
	}
	// 三个内置动作各归各的执行链路，不能互相误判。
	if isPlayletDrawPlan(builtinScratchTaskID) || isPlayletDrawPlan(builtinLuckyDrawTaskID) {
		t.Fatalf("抽卡计划判定误命中了其它内置动作")
	}
}

// TestPlayletFlexFloat 校验金额字段的宽松解析（数字 / 字符串 / 千分位 / null）。
func TestPlayletFlexFloat(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
	}{
		{`3000`, 3000},
		{`47246.7`, 47246.7},
		{`"3000"`, 3000},
		{`"3,000"`, 3000},
		{`""`, 0},
		{`null`, 0},
		{`"abc"`, 0},
	}
	for _, item := range cases {
		var value playletFlexFloat
		if err := json.Unmarshal([]byte(item.raw), &value); err != nil {
			t.Fatalf("%s 解析报错：%v", item.raw, err)
		}
		if got := float64(value); got != item.want {
			t.Fatalf("%s 期望 %v 实际 %v", item.raw, item.want, got)
		}
	}
}

// TestSummarizePlayletDraw 校验执行日志里的汇总文案。
func TestSummarizePlayletDraw(t *testing.T) {
	summary := summarizePlayletDraw(playletDrawTally{
		Rounds: 2, Cards: 2, Spent: 6000, Remaining: 41246.7,
		Rarity: map[string]int{"R": 1, "SR": 1},
		Names:  []string{"吉泽明步", "星野里子"},
	})
	for _, want := range []string{
		"抽卡 2 次（2 次请求）",
		"吉泽明步、星野里子",
		"稀有度 SR×1、R×1",
		"消耗积分 6,000",
		"剩余积分 41,246.7",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("汇总缺少 %q：%s", want, summary)
		}
	}

	// 卡名超过 3 个时要收口，避免日志一行过长。
	many := summarizePlayletDraw(playletDrawTally{
		Rounds: 10, Cards: 10, Rarity: map[string]int{"N": 10},
		Names: []string{"A", "B", "C", "D", "E"},
	})
	if !strings.Contains(many, "A、B、C 等 5 张") {
		t.Fatalf("卡名收口不符：%s", many)
	}

	stopped := summarizePlayletDraw(playletDrawTally{Stopped: "站点拒绝抽卡（积分不足）"})
	if !strings.Contains(stopped, "未执行") || !strings.Contains(stopped, "积分不足") {
		t.Fatalf("零次执行的汇总不符：%s", stopped)
	}

	// 未标注稀有度也要计数，不能丢。
	unmarked := summarizePlayletDraw(playletDrawTally{
		Rounds: 1, Cards: 1, Rarity: map[string]int{"未标注": 1}, Names: []string{"神秘卡"},
	})
	if !strings.Contains(unmarked, "未标注×1") {
		t.Fatalf("未标注稀有度计数不符：%s", unmarked)
	}
}

// playletStub 是一个假抽卡站点：按顺序返回预设响应，并记录每次请求的入参。
type playletStub struct {
	responses []string // 逐次返回的 JSON；用完后重复最后一条
	statuses  []int    // 逐次返回的状态码；为空时全 200
	calls     int
	bodies    []string
	cookies   []string
	referers  []string
}

// handler 模拟 /cards.php?action=api。
func (stub *playletStub) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cards.php" {
			t.Errorf("路径不符：%s", r.URL.Path)
		}
		if got := r.URL.Query().Get("action"); got != "api" {
			t.Errorf("action 参数不符：%q", got)
		}
		if r.Method != http.MethodPost {
			t.Errorf("抽卡必须 POST 实际=%s", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/x-www-form-urlencoded") {
			t.Errorf("Content-Type 必须是表单 实际=%q", ct)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("表单解析失败：%v", err)
		}
		stub.bodies = append(stub.bodies, r.PostForm.Encode())
		stub.cookies = append(stub.cookies, r.Header.Get("Cookie"))
		stub.referers = append(stub.referers, r.Header.Get("Referer"))

		index := stub.calls
		if index >= len(stub.responses) {
			index = len(stub.responses) - 1
		}
		if len(stub.statuses) > 0 {
			status := stub.statuses[stub.calls]
			if status != 0 && status != http.StatusOK {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(stub.responses[index]))
				stub.calls++
				return
			}
		}
		stub.calls++
		_, _ = w.Write([]byte(stub.responses[index]))
	}
}

// playletOKResponse 拼一条抽卡成功的返回。
func playletOKResponse(names []string, rarities []string, cost float64, remaining float64) string {
	cards := make([]map[string]any, 0, len(names))
	rarityCounts := map[string]int{"N": 0, "R": 0, "SR": 0, "SSR": 0, "UR": 0}
	for index, name := range names {
		rarity := rarities[index]
		rarityCounts[rarity]++
		cards = append(cards, map[string]any{
			"id": index + 1, "series_id": playletDrawPoolID, "name": name,
			"rarity": rarity, "image_url": "https://example.invalid/card.jpg",
			"attack": 100, "defense": 90,
		})
	}
	payload := map[string]any{
		"success": true,
		"cards":   cards,
		"summary": map[string]any{
			"draw_count": len(cards), "unique_cards": len(cards), "rarity_counts": rarityCounts,
		},
		"cost":            cost,
		"remaining_bonus": remaining,
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// TestRunPlayletDrawLoop 校验两连抽的请求形态与汇总。
func TestRunPlayletDrawLoop(t *testing.T) {
	stub := &playletStub{responses: []string{
		playletOKResponse([]string{"吉泽明步"}, []string{"R"}, 3000, 44246.7),
		playletOKResponse([]string{"星野里子"}, []string{"SR"}, 3000, 41246.7),
	}}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	service := &Service{}
	target := siteTarget{
		SiteCode: playletDrawSiteCode, Nickname: "PlayLet",
		BaseURL: server.URL, Cookie: "c_secure_pass=abc",
	}
	message, err := service.runPlayletDrawLoop(context.Background(), target, server.URL, 2, 0)
	if err != nil {
		t.Fatalf("抽卡失败：%v", err)
	}
	if stub.calls != 2 {
		t.Fatalf("应请求 2 次 实际=%d", stub.calls)
	}
	for _, body := range stub.bodies {
		for _, want := range []string{"method=draw", "pool_id=12", "draw_type=single", "draw_count=1"} {
			if !strings.Contains(body, want) {
				t.Fatalf("请求体缺少 %q：%s", want, body)
			}
		}
	}
	if !strings.HasPrefix(stub.cookies[0], "c_secure_pass=") {
		t.Fatalf("请求没带站点 Cookie：%q", stub.cookies[0])
	}
	if !strings.HasSuffix(stub.referers[0], "/cards.php") {
		t.Fatalf("Referer 不符：%q", stub.referers[0])
	}

	for _, want := range []string{
		"抽卡 2 次（2 次请求）",
		"吉泽明步、星野里子",
		"稀有度 SR×1、R×1",
		"消耗积分 6,000",
		"剩余积分 41,246.7",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("汇总缺少 %q：%s", want, message)
		}
	}
}

// TestRunPlayletDrawLoopRejected 校验「一次都没抽成」记 skip 而不是 fail。
func TestRunPlayletDrawLoopRejected(t *testing.T) {
	stub := &playletStub{responses: []string{`{"success":false,"message":"积分不足，无法抽卡"}`}}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	service := &Service{}
	target := siteTarget{SiteCode: playletDrawSiteCode, Nickname: "PlayLet", BaseURL: server.URL, Cookie: "c_secure_pass=abc"}
	message, err := service.runPlayletDrawLoop(context.Background(), target, server.URL, 2, 0)
	var skipped claimSkippedError
	if !errors.As(err, &skipped) {
		t.Fatalf("首次被拒应返回 claimSkippedError 实际=%v", err)
	}
	if !strings.Contains(message, "积分不足") {
		t.Fatalf("说明里应带站点原因：%s", message)
	}
	if stub.calls != 1 {
		t.Fatalf("首次被拒后应停止 实际请求=%d", stub.calls)
	}
}

// TestRunPlayletDrawLoopStopsMidway 校验第二次被拒时保留第一次的战果、不算失败。
func TestRunPlayletDrawLoopStopsMidway(t *testing.T) {
	stub := &playletStub{responses: []string{
		playletOKResponse([]string{"吉泽明步"}, []string{"R"}, 3000, 3000),
		`{"success":false,"error":"今日抽卡次数已用完"}`,
	}}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	service := &Service{}
	target := siteTarget{SiteCode: playletDrawSiteCode, Nickname: "PlayLet", BaseURL: server.URL, Cookie: "c_secure_pass=abc"}
	message, err := service.runPlayletDrawLoop(context.Background(), target, server.URL, 2, 0)
	if err != nil {
		t.Fatalf("中途停下不应报错：%v", err)
	}
	if !strings.Contains(message, "吉泽明步") {
		t.Fatalf("应保留第一次的卡：%s", message)
	}
	if !strings.Contains(message, "站点拒绝继续抽卡") {
		t.Fatalf("应说明提前结束的原因：%s", message)
	}
}

// TestRunPlayletDrawLoopLoginPage 校验 Cookie 失效时给出可读原因。
func TestRunPlayletDrawLoopLoginPage(t *testing.T) {
	stub := &playletStub{responses: []string{`<html><body><form action="takelogin.php"><input name="password"></form>登录后才能继续</body></html>`}}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	service := &Service{}
	target := siteTarget{SiteCode: playletDrawSiteCode, Nickname: "PlayLet", BaseURL: server.URL, Cookie: "c_secure_pass=abc"}
	_, err := service.runPlayletDrawLoop(context.Background(), target, server.URL, 1, 0)
	if err == nil || !strings.Contains(err.Error(), "Cookie 已失效") {
		t.Fatalf("应提示 Cookie 失效 实际=%v", err)
	}
}

// TestRunPlayletDrawLoopRateLimited 校验限流时提前结束并写进说明。
func TestRunPlayletDrawLoopRateLimited(t *testing.T) {
	stub := &playletStub{
		responses: []string{playletOKResponse([]string{"吉泽明步"}, []string{"R"}, 3000, 3000), `{"success":false}`},
		statuses:  []int{http.StatusOK, http.StatusTooManyRequests},
	}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	service := &Service{}
	target := siteTarget{SiteCode: playletDrawSiteCode, Nickname: "PlayLet", BaseURL: server.URL, Cookie: "c_secure_pass=abc"}
	message, err := service.runPlayletDrawLoop(context.Background(), target, server.URL, 2, 0)
	if err != nil {
		t.Fatalf("限流不应报错：%v", err)
	}
	if !strings.Contains(message, "限流") {
		t.Fatalf("应说明限流：%s", message)
	}
	if !strings.Contains(message, "吉泽明步") {
		t.Fatalf("应保留限流前的战果：%s", message)
	}
}

// TestRunPlayletDrawInterval 确认两次请求之间真的等了 interval（用小间隔验证不阻塞）。
func TestRunPlayletDrawInterval(t *testing.T) {
	if playletDrawInterval != 2*time.Second {
		t.Fatalf("间隔应为 2 秒 实际=%s", playletDrawInterval)
	}
	if playletDrawRounds != 2 || playletDrawBatch != 1 || playletDrawPoolID != 12 {
		t.Fatalf("抽卡参数不符 rounds=%d batch=%d pool=%d", playletDrawRounds, playletDrawBatch, playletDrawPoolID)
	}

	stub := &playletStub{responses: []string{
		playletOKResponse([]string{"吉泽明步"}, []string{"R"}, 3000, 3000),
		playletOKResponse([]string{"星野里子"}, []string{"SR"}, 3000, 0),
	}}
	server := httptest.NewServer(stub.handler(t))
	defer server.Close()

	service := &Service{}
	target := siteTarget{SiteCode: playletDrawSiteCode, Nickname: "PlayLet", BaseURL: server.URL, Cookie: "c_secure_pass=abc"}
	start := time.Now()
	if _, err := service.runPlayletDrawLoop(context.Background(), target, server.URL, 2, 120*time.Millisecond); err != nil {
		t.Fatalf("抽卡失败：%v", err)
	}
	if elapsed := time.Since(start); elapsed < 120*time.Millisecond {
		t.Fatalf("两次抽卡之间没有按间隔等待 实际耗时=%s", elapsed)
	}
}
