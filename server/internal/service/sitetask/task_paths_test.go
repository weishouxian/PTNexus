package sitetask

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestTaskPathCandidatesForSite 校验站点专属任务页路径排在标准路径前面。
func TestTaskPathCandidatesForSite(t *testing.T) {
	candidates := taskPathCandidatesFor("CHDBits")
	if len(candidates) == 0 || candidates[0] != "/selfassess.php" {
		t.Fatalf("彩虹岛任务页路径应排在首位 实际=%v", candidates)
	}
	// 标准路径仍要留在候选里：站点改回 task.php 时不用再改代码。
	if !containsPath(candidates, defaultTaskPath) || !containsPath(candidates, "/tasks.php") {
		t.Fatalf("候选应包含标准路径 实际=%v", candidates)
	}
	if got := defaultTaskPathFor("chdbits"); got != "/selfassess.php" {
		t.Fatalf("默认展示路径不符 期望=/selfassess.php 实际=%s", got)
	}

	// 未登记的站点不受影响。
	plain := taskPathCandidatesFor("demo")
	if len(plain) != len(taskPathCandidates) || plain[0] != defaultTaskPath {
		t.Fatalf("未登记站点应只返回标准路径 实际=%v", plain)
	}
	if got := defaultTaskPathFor("demo"); got != defaultTaskPath {
		t.Fatalf("未登记站点默认路径不符 实际=%s", got)
	}
}

// TestExecuteUsesSiteSpecificTaskPath 校验「任务页不在标准路径」的站点能被抓取、解析并领取。
// 站点只提供 /selfassess.php，标准路径一律 404：抓取层必须按站点清单回落到专属路径。
//
// 这里临时注册一个只走通用解析的站点，避免和彩虹岛的专属解析器（chdbits_test.go）互相干扰。
func TestExecuteUsesSiteSpecificTaskPath(t *testing.T) {
	siteTaskPaths["pathdemo"] = []string{"/selfassess.php"}
	defer delete(siteTaskPaths, "pathdemo")

	var claimed atomic.Bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/selfassess.php" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("action") == "claim" {
			if r.URL.Query().Get("id") != "3" {
				t.Errorf("领取参数不符 id=%q", r.URL.Query().Get("id"))
			}
			claimed.Store(true)
			_, _ = w.Write([]byte("<html><body>领取成功</body></html>"))
			return
		}
		cell := `<a href="selfassess.php?action=claim&id=3">领取</a>`
		if claimed.Load() {
			cell = "已领取"
		}
		_, _ = w.Write([]byte(`<html><body><table>
  <tr><th>任务名称</th><th>任务要求</th><th>奖励</th><th>操作</th></tr>
  <tr>
    <td><strong>每日做种</strong></td>
    <td>做种满 24 小时</td>
    <td>100 魔力值</td>
    <td>` + cell + `</td>
  </tr>
</table></body></html>`))
	}))
	defer server.Close()

	service := &Service{}
	result := service.execute(context.Background(), siteTarget{
		SiteCode: "pathdemo",
		Nickname: "路径演示站",
		BaseURL:  server.URL,
		Cookie:   "c_secure_pass=demo",
	}, "", false)

	if result.Status != "ok" {
		t.Fatalf("执行状态不符 期望=ok 实际=%s msg=%s", result.Status, result.Message)
	}
	if result.TaskPath != "/selfassess.php" {
		t.Fatalf("任务页路径不符 期望=/selfassess.php 实际=%s", result.TaskPath)
	}
	if result.Claimed != 1 {
		t.Fatalf("领取数量不符 期望=1 实际=%d msg=%s", result.Claimed, result.Message)
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("任务条数不符 实际=%d", len(result.Tasks))
	}
	if task := result.Tasks[0]; task.Status != "claimed" || task.Name != "每日做种" {
		t.Fatalf("任务状态/名称不符 实际 status=%s name=%s", task.Status, task.Name)
	}
	if !claimed.Load() {
		t.Fatal("领取请求没有发到站点")
	}
}

// containsPath 判断路径切片里是否包含指定路径。
func containsPath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

// TestTaskPathCandidatesKeepsStandardFirst 校验未登记站点不会被站点清单影响（防止误配串站）。
func TestTaskPathCandidatesKeepsStandardFirst(t *testing.T) {
	joined := strings.Join(taskPathCandidatesFor(""), ",")
	if joined != strings.Join(taskPathCandidates, ",") {
		t.Fatalf("空站点代码应返回标准路径 实际=%s", joined)
	}
}
