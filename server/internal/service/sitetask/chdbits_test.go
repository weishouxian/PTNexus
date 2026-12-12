package sitetask

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// 本文件用彩虹岛 selfassess.php 的真实结构做回归：
// 任务 = 「价格卡 + 报名表单」（隐藏域 action=order&id=N），商品 = action=price。
// 夹具 testdata/chdbits_selfassess.html 是从真实页面截出的表单块（已去掉用户信息）。

const chdbitsFixturePath = "testdata/chdbits_selfassess.html"

// loadChdbitsFixture 读取夹具页面（可用 state 覆盖页面注入的任务系统状态）。
func loadChdbitsFixture(t *testing.T, state string) string {
	t.Helper()
	raw, err := os.ReadFile(chdbitsFixturePath)
	if err != nil {
		t.Fatalf("读取夹具失败: %v", err)
	}
	page := string(raw)
	if state != "" {
		page = strings.Replace(page, `var state = "tasking"`, `var state = "`+state+`"`, 1)
	}
	return page
}

// TestParseChdbitsSelfAssess 校验彩虹岛任务页能解析出 5 个考核任务，商品卡不会被当成任务。
func TestParseChdbitsSelfAssess(t *testing.T) {
	tasks, err := parseTaskPageForSite("chdbits", loadChdbitsFixture(t, ""), "https://ptchdbits.co/selfassess.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 5 {
		t.Fatalf("应解析出 5 个考核任务 实际=%d", len(tasks))
	}

	wantNames := []string{"Master", "Ultimate", "Extreme", "Veteran", "Insane"}
	for index, want := range wantNames {
		task := tasks[index]
		if task.Name != want {
			t.Errorf("第 %d 个任务名 期望=%s 实际=%s", index+1, want, task.Name)
		}
		if task.ID == "" {
			t.Errorf("任务 %s 缺少 id", want)
		}
		// 页面此时 state=tasking：已有进行中的任务，不能报名。
		if task.Status != "running" {
			t.Errorf("任务 %s 状态 期望=running 实际=%s", want, task.Status)
		}
		if task.plan == nil || task.plan.form.Get("action") != "order" || task.plan.form.Get("id") != task.ID {
			t.Errorf("任务 %s 的报名请求不符: %+v", want, task.plan)
		}
		if task.plan.url != "https://ptchdbits.co/selfassess.php" {
			t.Errorf("任务 %s 报名地址不符: %s", want, task.plan.url)
		}
	}

	master := tasks[0]
	if master.Fields["报名费"] != "100000" {
		t.Errorf("Master 报名费 期望=100000 实际=%s", master.Fields["报名费"])
	}
	if master.Fields["任务要求"] != "上传 2000G / 下载 600G / 做种积分 45000" {
		t.Errorf("Master 任务要求不符: %s", master.Fields["任务要求"])
	}
	insane := tasks[4]
	if insane.Reward != "15000" || insane.Fields["报名费"] != "1000" {
		t.Errorf("Insane 奖励/报名费不符 reward=%s fee=%s", insane.Reward, insane.Fields["报名费"])
	}

	// 商品卡（VIP / 永久邀请 …）是 action=price，要花魔力，绝不能变成可领取任务。
	for _, task := range tasks {
		if strings.Contains(task.Name, "VIP") || strings.Contains(task.Name, "邀请") || strings.Contains(task.Name, "射魔") {
			t.Fatalf("商品卡被当成了任务: %s", task.Name)
		}
	}
}

// TestParseChdbitsSelfAssessClaimable 校验没有进行中任务时，5 个任务都可报名。
func TestParseChdbitsSelfAssessClaimable(t *testing.T) {
	tasks, err := parseTaskPageForSite("chdbits", loadChdbitsFixture(t, "none"), "https://ptchdbits.co/selfassess.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 5 {
		t.Fatalf("应解析出 5 个考核任务 实际=%d", len(tasks))
	}
	for _, task := range tasks {
		if task.Status != "claimable" {
			t.Errorf("任务 %s 状态 期望=claimable 实际=%s", task.Name, task.Status)
		}
	}
}

// TestParseChdbitsSelfAssessClosed 校验任务系统关闭/名额满时不会被误判成可报名。
func TestParseChdbitsSelfAssessClosed(t *testing.T) {
	for _, state := range []string{"close", "excess"} {
		tasks, err := parseTaskPageForSite("chdbits", loadChdbitsFixture(t, state), "https://ptchdbits.co/selfassess.php")
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if len(tasks) == 0 {
			t.Fatalf("state=%s 时仍应解析出任务", state)
		}
		if tasks[0].Status == "claimable" {
			t.Errorf("state=%s 不应判成可报名", state)
		}
	}
}

// TestExecuteChdbitsOrdersOneTask 校验站点级执行只报名一个任务，并在复核后变成进行中。
func TestExecuteChdbitsOrdersOneTask(t *testing.T) {
	var orderCount atomic.Int32
	var ordered atomic.Bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/selfassess.php" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				t.Errorf("解析表单失败: %v", err)
			}
			if r.Form.Get("action") != "order" || r.Form.Get("id") != "1" {
				t.Errorf("报名参数不符 action=%q id=%q", r.Form.Get("action"), r.Form.Get("id"))
			}
			orderCount.Add(1)
			ordered.Store(true)
			_, _ = w.Write([]byte("<html><body>报名成功</body></html>"))
			return
		}
		state := "none"
		if ordered.Load() {
			state = "tasking"
		}
		_, _ = w.Write([]byte(loadChdbitsFixture(t, state)))
	}))
	defer server.Close()

	service := &Service{}
	result := service.execute(context.Background(), siteTarget{
		SiteCode: "chdbits",
		Nickname: "彩虹岛",
		BaseURL:  server.URL,
		Cookie:   "c_secure_pass=demo",
	}, "", false)

	if result.Status != "ok" {
		t.Fatalf("执行状态 期望=ok 实际=%s msg=%s", result.Status, result.Message)
	}
	if result.TaskPath != "/selfassess.php" {
		t.Fatalf("任务页路径 期望=/selfassess.php 实际=%s", result.TaskPath)
	}
	// 报名要扣魔力：单轮只允许提交一次，剩下的留给下一轮（站点也只允许一个进行中）。
	if got := orderCount.Load(); got != 1 {
		t.Fatalf("报名请求次数 期望=1 实际=%d", got)
	}
	if result.Claimed != 1 {
		t.Fatalf("领取数量 期望=1 实际=%d msg=%s", result.Claimed, result.Message)
	}
	if len(result.Tasks) != 5 {
		t.Fatalf("任务条数 期望=5 实际=%d", len(result.Tasks))
	}
	// 复核页面 state=tasking：全部任务应变成进行中。
	for _, task := range result.Tasks {
		if task.Status != "running" {
			t.Fatalf("复核后任务 %s 状态 期望=running 实际=%s", task.Name, task.Status)
		}
	}
}

// TestJudgeChdbitsBusyResponse 校验「不能同时领取多个任务」被判定为站点忙（跳过而非失败）。
func TestJudgeChdbitsBusyResponse(t *testing.T) {
	err := judgeClaimResponse(http.StatusOK, []byte(`<html><script>alert("不能同时领取多个任务！");</script></html>`))
	var busy claimBusyError
	if !errors.As(err, &busy) {
		t.Fatalf("应判定为 busy 实际=%v", err)
	}
}

// TestJudgeChdbitsBonusShortage 校验魔力不足记为跳过，避免每轮刷红色失败。
func TestJudgeChdbitsBonusShortage(t *testing.T) {
	err := judgeClaimResponse(http.StatusOK, []byte(`<html><body>您的魔力值不足，无法报名该任务</body></html>`))
	var skipped claimSkippedError
	if !errors.As(err, &skipped) {
		t.Fatalf("应判定为跳过 实际=%v", err)
	}
}
