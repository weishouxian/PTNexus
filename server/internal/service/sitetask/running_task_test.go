package sitetask

import (
	"strings"
	"testing"
)

// azusaRunningPage 复刻梓喵「已有一个进行中任务」时的任务页关键结构：
//  1. 页面顶部多出一块蓝底进度框（「名称：… 时间：… 指标1：…」），它是当前任务的镜像，
//     不能当成独立任务条目；
//  2. 表格里已认领的那一行，领取按钮变成 disabled 的 value="正在进行" +「放弃任务」，
//     文案在属性上（textOf 取不到），要靠控件兜底判成 running，并把 data-id 留住。
const azusaRunningPage = `<html><head><meta name="csrf-token" content="` + azusaCSRFToken + `" /></head><body>
<table border="0" cellspacing="0" cellpadding="10"><tr>
<td style='border: none; padding: 10px; background: blue'><b><a href="task.php"><font color="white">名称：azusa每日任务2<br /> 时间：2026-11-30 00:00:00 ~ 2026-11-30 23:59:59<br /> 指标1：上传增量, 要求：2 GB, 当前：0.00 KB, 结果：<span style="color: red">未完成！</span><br /> 指标2：做种积分增量, 要求：3000 , 当前：397, 结果：<span style="color: red">未完成！</span></font></a></b></td>
</tr></table>
<table border="1" cellspacing="0" cellpadding="5" width="100%">
<thead><tr>
<td class="colhead">名称</td><td class="colhead">指标</td><td class="colhead">开始时间</td><td class="colhead">结束时间</td>
<td class="colhead">目标用户</td><td class="colhead">完成奖励魔力</td><td class="colhead">失败扣除魔力</td>
<td class="colhead">认领人数</td><td class="colhead">描述</td><td class="colhead">操作</td>
</tr></thead><tbody>
<tr><td class="nowrap"><strong>azusa每日任务2</strong></td><td class="nowrap">上传增量: 2 GB<br/>做种积分增量: 3000 </td><td>2026-11-30 00:00:00</td><td>2026-11-30 23:59:59</td><td>用户等级: User</td><td>1,500</td><td>300</td><td>1/无限</td><td></td><td><input type="button" class="" data-id="7" value="正在进行" disabled><input type="button" class="giveup" data-id="7" value="放弃任务"></td></tr>
<tr><td class="nowrap"><strong>azusa每日任务1</strong></td><td class="nowrap">发种增量: 1 </td><td>2026-11-30 00:00:00</td><td>2026-11-30 23:59:59</td><td>用户等级: User</td><td>1,500</td><td>300</td><td>5/无限</td><td></td><td><input type="button" class="claim" data-id="6" value="领取"></td></tr>
</tbody></table>
` + azusaClaimScript + `
</body></html>`

// TestParseRunningTaskPage 校验「顶部进度框不产生任务条目」「进行中任务带 id 且状态为 running」。
func TestParseRunningTaskPage(t *testing.T) {
	tasks, err := parseTaskPage(azusaRunningPage, "https://azusa.wiki/task.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(tasks) != 2 {
		names := make([]string, 0, len(tasks))
		for _, task := range tasks {
			names = append(names, task.ID+":"+task.Name+":"+task.Status)
		}
		t.Fatalf("want 2 tasks, got %d: %s", len(tasks), strings.Join(names, " | "))
	}
	running := tasks[0]
	if running.Name != "azusa每日任务2" || running.ID != "7" {
		t.Errorf("running row: got id=%q name=%q", running.ID, running.Name)
	}
	if running.Status != "running" {
		t.Errorf("running status: want running, got %s (%s)", running.Status, running.StatusText)
	}

	claimable := tasks[1]
	if claimable.Status != "claimable" || claimable.ID != "6" || claimable.plan == nil {
		t.Fatalf("claimable row: %+v", claimable)
	}
	if got := claimable.plan.form.Get("csrf_token"); got != azusaCSRFToken {
		t.Errorf("csrf_token: got %q", got)
	}
}
