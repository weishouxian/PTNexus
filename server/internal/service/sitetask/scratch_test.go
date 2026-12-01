package sitetask

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// TestBuiltinTasksOnlyForScratchSites 校验内置刮刮乐只出现在支持的站点上。
func TestBuiltinTasksOnlyForScratchSites(t *testing.T) {
	if tasks := builtinTasks("hdvideo"); len(tasks) != 1 || tasks[0].ID != builtinScratchTaskID {
		t.Fatalf("hdvideo 应有一条内置刮刮乐 实际=%+v", tasks)
	}
	if tasks := builtinTasks("HDVideo"); len(tasks) != 1 {
		t.Fatalf("站点代码大小写不敏感 实际=%+v", tasks)
	}
	if tasks := builtinTasks("xingyunge"); len(tasks) != 0 {
		t.Fatalf("其它站点不应有内置任务 实际=%+v", tasks)
	}

	merged := mergeBuiltinTasks("hdvideo", []Task{{ID: "19", Name: "名声鹊起 Ⅰ"}})
	if len(merged) != 2 || merged[0].ID != builtinScratchTaskID || merged[1].ID != "19" {
		t.Fatalf("内置动作应拼在抓取结果前面 实际=%+v", merged)
	}
	if merged := mergeBuiltinTasks("xingyunge", []Task{{ID: "19"}}); len(merged) != 1 {
		t.Fatalf("不支持内置动作的站点应原样返回 实际=%+v", merged)
	}
}

// TestScratchRewardValue 校验从 reward 文案里取数值（含千分位与小数）。
func TestScratchRewardValue(t *testing.T) {
	cases := []struct {
		reward string
		want   float64
		ok     bool
	}{
		{"电影票 +500", 500, true},
		{"电影票 +1000", 1000, true},
		{"上传量 +50.00 GB", 50, true},
		{"电影票 +1,200", 1200, true},
		{"谢谢惠顾", 0, false},
		{"", 0, false},
	}
	for _, item := range cases {
		value, ok := scratchRewardValue(item.reward)
		if ok != item.ok || value != item.want {
			t.Fatalf("reward=%q 期望=(%v,%v) 实际=(%v,%v)", item.reward, item.want, item.ok, value, ok)
		}
	}
}

// TestSummarizeScratch 校验执行日志里的汇总文案。
func TestSummarizeScratch(t *testing.T) {
	summary := summarizeScratch(scratchTally{
		Draws: 100, Spent: 10000, Bonus: 25000, Upload: 150, Miss: 40,
		BonusN: 40, UploadN: 20, Balance: 2433087.9,
	})
	for _, want := range []string{
		"刮了 100 次",
		"消耗电影票 10,000",
		"获得电影票 25,000（中奖 40 次）",
		"获得上传量 150 GB（中奖 20 次）",
		"谢谢惠顾 40 次",
		"净收益 +15,000 电影票",
		"余额 2,433,087.9",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("汇总缺少 %q：%s", want, summary)
		}
	}

	// 提前停止：原因要跟在后面，不能丢。
	stopped := summarizeScratch(scratchTally{Draws: 3, Spent: 300, Bonus: 500, BonusN: 1, Stopped: "站点限流"})
	if !strings.Contains(stopped, "站点限流") || !strings.Contains(stopped, "刮了 3 次") {
		t.Fatalf("提前停止的汇总不符：%s", stopped)
	}

	// 一次都没刮成：也要能说明原因。
	if got := summarizeScratch(scratchTally{Stopped: "Cookie 已失效"}); !strings.Contains(got, "Cookie 已失效") {
		t.Fatalf("零次执行的汇总不符：%s", got)
	}
}

// TestFormatScratchAmount 校验金额格式化（去尾零 + 千分位）。
func TestFormatScratchAmount(t *testing.T) {
	cases := map[float64]string{
		0:          "0",
		500:        "500",
		1000:       "1,000",
		25000:      "25,000",
		50:         "50",
		2433087.9:  "2,433,087.9",
		-100:       "-100",
		1234567.89: "1,234,567.89",
	}
	for input, want := range cases {
		if got := formatTaskAmount(input); got != want {
			t.Fatalf("formatTaskAmount(%v)=%q 期望=%q", input, got, want)
		}
	}
}

// TestRunScratchLoop 用本地假接口跑一轮，校验汇总与提前停止（不会碰真实站点）。
func TestRunScratchLoop(t *testing.T) {
	draws := []string{
		`{"ok":true,"name":"500电影票","type":"bonus","reward":"电影票 +500","cost":100,"delta":400,"balance":1000}`,
		`{"ok":true,"name":"50G上传量","type":"upload","reward":"上传量 +50.00 GB","cost":100,"delta":-100,"balance":900}`,
		`{"ok":true,"name":"谢谢惠顾","type":"none","reward":"谢谢惠顾","cost":100,"delta":-100,"balance":800}`,
		`{"ok":false,"msg":"电影票不足"}`,
	}
	call := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/games/scratch/" {
			t.Errorf("请求路径不符：%s", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil || r.PostFormValue("action") != "buy" {
			t.Errorf("表单不符：action=%q err=%v", r.PostFormValue("action"), err)
		}
		if !strings.Contains(r.Header.Get("Cookie"), "c_secure_uid") {
			t.Errorf("请求没带 Cookie：%q", r.Header.Get("Cookie"))
		}
		if call >= len(draws) {
			_, _ = fmt.Fprint(w, draws[len(draws)-1])
			return
		}
		_, _ = fmt.Fprint(w, draws[call])
		call++
	}))
	defer server.Close()

	svc := &Service{}
	summary, err := svc.runScratchLoop(context.Background(), siteTarget{
		SiteCode: "hdvideo", BaseURL: server.URL, Cookie: "c_secure_uid=x",
	}, server.URL, 10, time.Millisecond)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	for _, want := range []string{
		"刮了 3 次", // 第 4 次返回 ok=false，停止
		"消耗电影票 300",
		"获得电影票 500（中奖 1 次）",
		"获得上传量 50 GB（中奖 1 次）",
		"谢谢惠顾 1 次",
		"净收益 +200 电影票",
		"电影票不足",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("汇总缺少 %q：%s", want, summary)
		}
	}
}

// TestRunScratchLoopDailyLimit 校验 ok=false + error 字段（站点每日上限）时原因要写进说明。
// 真实返回：{"ok":false,"error":"今天的刮卡次数已用完（每日上限 100 次），明天再来。"}
func TestRunScratchLoopDailyLimit(t *testing.T) {
	call := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			_, _ = fmt.Fprint(w, `{"ok":true,"name":"谢谢惠顾","type":"none","reward":"谢谢惠顾","cost":100,"delta":-100,"balance":800}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"ok":false,"error":"今天的刮卡次数已用完（每日上限 100 次），明天再来。"}`)
	}))
	defer server.Close()

	svc := &Service{}
	summary, err := svc.runScratchLoop(context.Background(), siteTarget{
		SiteCode: "hdvideo", BaseURL: server.URL, Cookie: "c_secure_uid=x",
	}, server.URL, 5, time.Millisecond)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if !strings.Contains(summary, "刮了 1 次") {
		t.Fatalf("应只刮成 1 次：%s", summary)
	}
	if !strings.Contains(summary, "每日上限 100 次") {
		t.Fatalf("拒绝原因丢失（error 字段没读）：%s", summary)
	}
}

// TestRunScratchLoopDailyLimitFirstDraw 校验「一次都没刮成」时按 skip 而不是 fail 处理：
// 当天额度已用完是站点侧限制，一天安排两轮时第二轮不该记成失败。
func TestRunScratchLoopDailyLimitFirstDraw(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"ok":false,"error":"今天的刮卡次数已用完（每日上限 100 次），明天再来。"}`)
	}))
	defer server.Close()

	svc := &Service{}
	summary, err := svc.runScratchLoop(context.Background(), siteTarget{
		SiteCode: "hdvideo", BaseURL: server.URL, Cookie: "c_secure_uid=x",
	}, server.URL, 5, time.Millisecond)
	if err == nil {
		t.Fatalf("一次都没刮成时应返回 skip 类错误")
	}
	var skipped claimSkippedError
	if !errors.As(err, &skipped) {
		t.Fatalf("应返回 claimSkippedError（记 skip）实际=%T %v", err, err)
	}
	if !strings.Contains(summary, "每日上限 100 次") || !strings.Contains(summary, "未执行") {
		t.Fatalf("说明不符：%s", summary)
	}
}

// TestRunTimeoutFor 校验刮刮乐用长预算、普通任务仍是 3 分钟。
func TestRunTimeoutFor(t *testing.T) {
	normal := []repository.SiteTaskConfig{{TaskID: "19"}}
	if got := runTimeoutFor(normal); got != taskRunTimeout {
		t.Fatalf("普通任务超时预算不符 实际=%v", got)
	}
	scratch := []repository.SiteTaskConfig{{TaskID: "19"}, {TaskID: builtinScratchTaskID}}
	if got := runTimeoutFor(scratch); got != builtinRunTimeout {
		t.Fatalf("含刮刮乐时应用长预算 实际=%v", got)
	}
	if !hasBuiltinPlan(scratch) || hasBuiltinPlan(normal) {
		t.Fatalf("hasScratchPlan 判定不符")
	}
	// 100 次 × 5 秒 + 每次请求耗时要落在预算内，否则跑不满就被截断。
	minimum := scratchMaxDraws * scratchDrawInterval
	if builtinRunTimeout <= minimum {
		t.Fatalf("刮刮乐预算 %v 不够跑满（仅间隔就要 %v）", builtinRunTimeout, minimum)
	}
}

// TestRunScratchLoopLoginPage 校验第一次就被跳到登录页时整轮报错（Cookie 失效要显式提示）。
func TestRunScratchLoopLoginPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body><form action="takelogin.php"><input name="password"></form>登录</body></html>`)
	}))
	defer server.Close()

	svc := &Service{}
	_, err := svc.runScratchLoop(context.Background(), siteTarget{
		SiteCode: "hdvideo", BaseURL: server.URL, Cookie: "c_secure_uid=x",
	}, server.URL, 3, 0)
	if err == nil || !strings.Contains(err.Error(), "Cookie") {
		t.Fatalf("应提示 Cookie 失效 实际=%v", err)
	}
}
