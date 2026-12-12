package sitetask

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestExecuteClaimsTask 校验完整链路：抓任务页 → 提交领取表单 → 复核状态。
func TestExecuteClaimsTask(t *testing.T) {
	var claimed atomic.Bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/task.php" && r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				t.Errorf("解析表单失败: %v", err)
			}
			if r.Form.Get("action") != "claim" || r.Form.Get("id") != "7" {
				t.Errorf("提交字段不符 action=%q id=%q", r.Form.Get("action"), r.Form.Get("id"))
			}
			claimed.Store(true)
			_, _ = w.Write([]byte("<html>领取成功</html>"))
			return
		}
		status, action := "未领取", "立即领取"
		if claimed.Load() {
			status, action = "已领取", "—"
		}
		_, _ = w.Write([]byte(`<html><body><table>
  <tr><th>任务</th><th>奖励</th><th>状态</th><th>操作</th></tr>
  <tr>
    <td><a href="task.php?id=7">每日签到</a></td>
    <td>50 魔力值</td>
    <td>` + status + `</td>
    <td><form action="task.php" method="post">
      <input type="hidden" name="action" value="claim">
      <input type="hidden" name="id" value="7">
      <button type="submit" name="submit" value="1">` + action + `</button>
    </form></td>
  </tr>
</table></body></html>`))
	}))
	defer server.Close()

	service := &Service{}
	result := service.execute(context.Background(), siteTarget{
		SiteCode: "demo",
		Nickname: "演示站",
		BaseURL:  server.URL,
		Cookie:   "c_secure_pass=demo",
	}, "", false)

	if result.Status != "ok" {
		t.Fatalf("执行状态不符 期望=ok 实际=%s msg=%s", result.Status, result.Message)
	}
	if result.Claimed != 1 {
		t.Fatalf("领取数量不符 期望=1 实际=%d msg=%s", result.Claimed, result.Message)
	}
	if result.TaskPath != "/task.php" {
		t.Fatalf("任务页路径不符 实际=%s", result.TaskPath)
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("任务条数不符 实际=%d", len(result.Tasks))
	}
	task := result.Tasks[0]
	if task.Status != "claimed" {
		t.Fatalf("复核后状态应为 claimed 实际=%s", task.Status)
	}
	if task.ClaimedAt == "" {
		t.Fatal("应记录领取时间")
	}
	if !claimed.Load() {
		t.Fatal("领取请求没有发到站点")
	}
	if !strings.Contains(result.Message, "已领取 1 个任务") {
		t.Fatalf("结果说明不符 实际=%s", result.Message)
	}
}

// TestExecuteFetchOnlySkipsClaim 校验只抓取模式：拿到任务快照但一个领取请求都不发。
func TestExecuteFetchOnlySkipsClaim(t *testing.T) {
	var posted atomic.Bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posted.Store(true)
			_, _ = w.Write([]byte("<html>领取成功</html>"))
			return
		}
		_, _ = w.Write([]byte(`<html><body><table>
  <tr><th>任务</th><th>奖励</th><th>状态</th><th>操作</th></tr>
  <tr>
    <td><a href="task.php?id=7">每日签到</a></td>
    <td>50 魔力值</td>
    <td>未领取</td>
    <td><form action="task.php" method="post">
      <input type="hidden" name="action" value="claim">
      <input type="hidden" name="id" value="7">
      <button type="submit" name="submit" value="1">立即领取</button>
    </form></td>
  </tr>
</table></body></html>`))
	}))
	defer server.Close()

	service := &Service{}
	result := service.execute(context.Background(), siteTarget{
		SiteCode: "demo",
		Nickname: "演示站",
		BaseURL:  server.URL,
		Cookie:   "c_secure_pass=demo",
	}, "", true)

	if result.Status != "ok" {
		t.Fatalf("执行状态不符 期望=ok 实际=%s msg=%s", result.Status, result.Message)
	}
	if result.Claimed != 0 {
		t.Fatalf("只抓取模式不应领取 实际=%d", result.Claimed)
	}
	if posted.Load() {
		t.Fatal("只抓取模式不应向站点提交领取请求")
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("任务条数不符 实际=%d", len(result.Tasks))
	}
	if result.Tasks[0].Status != "claimable" {
		t.Fatalf("任务状态应保持可领取 实际=%s", result.Tasks[0].Status)
	}
	if !strings.Contains(result.Message, "未领取") {
		t.Fatalf("结果说明应点明未领取 实际=%s", result.Message)
	}
}

// TestExecuteReportsMissingCookie 校验无 Cookie 时直接给出可读原因。
func TestExecuteReportsMissingCookie(t *testing.T) {
	service := &Service{}
	result := service.execute(context.Background(), siteTarget{SiteCode: "demo", BaseURL: "https://demo.test"}, "", false)
	if result.Status != "fail" {
		t.Fatalf("状态不符 期望=fail 实际=%s", result.Status)
	}
	if !strings.Contains(result.Message, "Cookie") {
		t.Fatalf("提示应点明 Cookie 实际=%s", result.Message)
	}
}

// TestExecuteSkipsForeignClaimURL 校验领取地址指到外域时直接跳过（不把 Cookie 送出去）。
func TestExecuteSkipsForeignClaimURL(t *testing.T) {
	var foreignHit atomic.Bool

	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHit.Store(true)
		_, _ = w.Write([]byte("ok"))
	}))
	defer foreign.Close()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><table>
  <tr><th>任务</th><th>状态</th></tr>
  <tr>
    <td><a href="task.php?id=3">外域任务</a></td>
    <td>可领取
      <form action="` + foreign.URL + `/claim" method="post">
        <input type="hidden" name="id" value="3">
        <button type="submit">领取</button>
      </form>
    </td>
  </tr>
</table></body></html>`))
	}))
	defer server.Close()

	service := &Service{}
	result := service.execute(context.Background(), siteTarget{
		SiteCode: "demo",
		BaseURL:  server.URL,
		Cookie:   "c_secure_pass=demo",
	}, "", false)
	if result.Claimed != 0 {
		t.Fatalf("外域领取不应计入成功 实际=%d", result.Claimed)
	}
	if foreignHit.Load() {
		t.Fatal("不应向外域地址提交领取请求")
	}
	if result.Status != "fail" || !strings.Contains(result.Message, "领取失败") {
		t.Fatalf("应记录领取失败 实际 status=%s msg=%s", result.Status, result.Message)
	}
}

// TestExecuteHandlesLoginPage 校验 Cookie 失效（站点回登录页）时的提示。
func TestExecuteHandlesLoginPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><form action="takelogin.php" method="post">
<input type="text" name="username"><input type="password" name="password"></form></body></html>`))
	}))
	defer server.Close()

	service := &Service{}
	result := service.execute(context.Background(), siteTarget{
		SiteCode: "demo",
		BaseURL:  server.URL,
		Cookie:   "stale=1",
	}, "", false)
	if result.Status != "fail" {
		t.Fatalf("状态不符 期望=fail 实际=%s", result.Status)
	}
	if !strings.Contains(result.Message, "Cookie") {
		t.Fatalf("提示应点明 Cookie 失效 实际=%s", result.Message)
	}
}
