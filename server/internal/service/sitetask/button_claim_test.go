package sitetask

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// xingyungeTaskRow 是星陨阁 task.php 的真实行结构（截取两行：可领取 + 已认领）。
// 领取控件是 <input type="button" class="claim" data-id="N" value="领取">，
// 点击后由页面 JS POST ajax.php(action=claimTask)。
const xingyungeTaskHTML = `<table>
<thead><tr>
<td class="colhead">任务名称</td><td class="colhead">任务要求</td><td class="colhead">开始时间</td>
<td class="colhead">结束时间</td><td class="colhead">目标用户</td><td class="colhead">完成奖励星焱</td>
<td class="colhead">失败扣除星焱</td><td class="colhead">认领人数</td><td class="colhead">描述</td>
<td class="colhead">领取</td>
</tr></thead><tbody>
<tr><td class="nowrap"><strong>刷刷刷</strong></td><td class="nowrap">上传增量: 1000 GB<br/>下载增量: 100 GB</td><td>2026-11-29 00:19:40</td><td>2026-12-29 00:19:40</td><td>用户等级: Power User(大斗师)</td><td>100,000</td><td>10,000</td><td>5/无限</td><td>30天1t100g</td><td><input type="button" class="claim" data-id="6" value="领取"></td></tr>
<tr><td class="nowrap"><strong>发种发种</strong></td><td class="nowrap">发种增量: 10 </td><td>2026-11-29 00:19:40</td><td>2026-11-30 00:19:40</td><td>用户等级: Power User(大斗师)</td><td>66,666</td><td>6,666</td><td>1/30</td><td>一日十种</td><td><input type="button" class="" data-id="5" value="已经认领" disabled></td></tr>
</tbody></table>`

// TestParseButtonClaimRows 校验「按钮型领取」的表单页面也能解析出任务与状态。
func TestParseButtonClaimRows(t *testing.T) {
	tasks, err := parseTaskPage(xingyungeTaskHTML, "https://pt.xingyungept.org/task.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("want 2 tasks, got %d: %+v", len(tasks), tasks)
	}

	first := tasks[0]
	if first.Status != "claimable" {
		t.Errorf("first status: want claimable, got %s (%s)", first.Status, first.StatusText)
	}
	if first.ClaimKind != "button" {
		t.Errorf("first claim kind: want button, got %s", first.ClaimKind)
	}
	if first.ButtonID != "6" || first.ID != "6" {
		t.Errorf("first id: want 6, got button=%q id=%q", first.ButtonID, first.ID)
	}
	if first.Name != "刷刷刷" {
		t.Errorf("first name: want 刷刷刷, got %q", first.Name)
	}

	second := tasks[1]
	if second.Status != "claimed" {
		t.Errorf("second status: want claimed, got %s (%s)", second.Status, second.StatusText)
	}
	if second.ButtonID != "5" {
		t.Errorf("second button id: want 5, got %q", second.ButtonID)
	}
}

// TestBuildXingyungeClaimPlan 校验星陨阁领取请求的表单编码与地址。
func TestBuildXingyungeClaimPlan(t *testing.T) {
	task := &Task{ID: "7", ButtonID: "7", Status: "claimable", ClaimKind: "button"}
	plan, err := buildSiteClaimPlan("xingyunge", "https://pt.xingyungept.org", "https://pt.xingyungept.org/task.php", task)
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	if plan.method != http.MethodPost {
		t.Errorf("method: want POST, got %s", plan.method)
	}
	if plan.url != "https://pt.xingyungept.org/ajax.php" {
		t.Errorf("url: got %s", plan.url)
	}
	encoded := plan.form.Encode()
	for _, want := range []string{"action=claimTask", "params%5Bexam_id%5D=7"} {
		if !strings.Contains(encoded, want) {
			t.Errorf("payload %q missing %q", encoded, want)
		}
	}
	if plan.headers["X-Requested-With"] != "XMLHttpRequest" {
		t.Errorf("missing ajax header: %+v", plan.headers)
	}
}

// TestBuildSiteClaimPlanUnknownSite 校验未注册站点的按钮型领取给出明确提示而不是空请求。
func TestBuildSiteClaimPlanUnknownSite(t *testing.T) {
	if _, err := buildSiteClaimPlan("unknown-site", "https://example.org", "https://example.org/task.php", &Task{ID: "1"}); err == nil {
		t.Fatal("want error for site without adapter")
	}
}

// TestJudgeAjaxClaimResponse 校验 JSON 领取结果的判定（成功 / 站点限制 / 真失败）。
func TestJudgeAjaxClaimResponse(t *testing.T) {
	if err := judgeAjaxClaimResponse([]byte(`{"ret":0,"msg":"ok"}`)); err != nil {
		t.Errorf("ret=0 should pass, got %v", err)
	}
	if err := judgeAjaxClaimResponse([]byte(`<html>not json</html>`)); err != nil {
		t.Errorf("non-json should pass, got %v", err)
	}

	// 「有其他进行中的任务」单独一类（busy）：站点级批量领取遇到它就该收手。
	err := judgeAjaxClaimResponse([]byte(`{"ret":-1,"msg":"\u6709\u5176\u4ed6\u8fdb\u884c\u4e2d\u7684\u4efb\u52a1"}`))
	var busy claimBusyError
	if !errors.As(err, &busy) {
		t.Fatalf("expect busy error, got %v", err)
	}
	if !strings.Contains(busy.Error(), "进行中") {
		t.Errorf("busy reason lost: %s", busy.Error())
	}

	err = judgeAjaxClaimResponse([]byte(`{"ret":-1,"msg":"权限不足"}`))
	if err == nil {
		t.Fatal("want failure for 权限不足")
	}
	var skip claimSkippedError
	if errors.As(err, &skip) {
		t.Fatalf("权限不足 must not be treated as skip: %v", err)
	}
}

// xingyungeScript 是任务中心插件的前端脚本（星陨阁/13City/藏宝阁/HDvideo 等站完全一致）。
const claimTaskScript = `<script>jQuery('.claim').on('click', function (e) {
  let id = jQuery(this).attr('data-id')
  layer.confirm("确定要认领吗？", function (index) {
    let params = { action: "claimTask", params: {exam_id: id} }
    jQuery.post('ajax.php', params, function(response) {
      if (response.ret != 0) { layer.alert(response.msg); return }
      window.location.reload()
    }, 'json')
  })
})</script>`

// TestDetectClaimProtocolFromScript 校验从页面脚本识别「按钮型领取」接口。
func TestDetectClaimProtocolFromScript(t *testing.T) {
	protocol := detectClaimProtocol(xingyungeTaskHTML+claimTaskScript, "https://pt.xingyungept.org/task.php", "")
	if protocol == nil {
		t.Fatal("protocol not detected")
	}
	if protocol.endpoint != "https://pt.xingyungept.org/ajax.php" {
		t.Errorf("endpoint: got %s", protocol.endpoint)
	}
	if protocol.action != "claimTask" || protocol.idField != "exam_id" {
		t.Errorf("action/idField: got %s/%s", protocol.action, protocol.idField)
	}

	// 完整链路：解析页面 → 任务自带领取请求。
	tasks, err := parseTaskPage(xingyungeTaskHTML+claimTaskScript, "https://pt.xingyungept.org/task.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	found := false
	for _, task := range tasks {
		if task.Status != "claimable" {
			continue
		}
		if task.ClaimKind != "ajax" || task.plan == nil {
			t.Fatalf("claimable task should carry ajax plan: %+v", task)
		}
		if !strings.Contains(task.plan.form.Encode(), "params%5Bexam_id%5D") {
			t.Errorf("payload missing exam_id: %s", task.plan.form.Encode())
		}
		found = true
	}
	if !found {
		t.Fatal("no claimable task parsed")
	}
}

// TestDetectClaimProtocolAbsent 校验没有该脚本的页面不会被误判。
func TestDetectClaimProtocolAbsent(t *testing.T) {
	if protocol := detectClaimProtocol("<html><body>no script</body></html>", "https://example.org/task.php", ""); protocol != nil {
		t.Fatalf("unexpected protocol: %+v", protocol)
	}
}

// TestJudgeClaimResponseThrottled 校验 HTTP 429/503 归为「站点限流」而不是领取失败。
func TestJudgeClaimResponseThrottled(t *testing.T) {
	for _, status := range []int{429, 503} {
		err := judgeClaimResponse(status, []byte("Too Many Request"))
		var backoff claimBackoffError
		if !errors.As(err, &backoff) {
			t.Errorf("status %d should be backoff error, got %v", status, err)
		}
	}
	if err := judgeClaimResponse(403, []byte("forbidden")); err == nil {
		t.Error("403 should still be a failure")
	}
}
