package sitetask

import (
	"strings"
	"testing"
)

// TestParseTaskPageFormClaim 校验表单型任务行：识别任务名、状态、领取动作（含隐藏域）。
func TestParseTaskPageFormClaim(t *testing.T) {
	page := `
<html><body>
<table class="torrents">
  <tr class="colhead"><td>任务名称</td><td>奖励</td><td>状态</td><td>操作</td></tr>
  <tr>
    <td><a href="task.php?id=11">每日签到</a></td>
    <td>50 魔力值</td>
    <td>可领取</td>
    <td>
      <form action="task.php" method="post">
        <input type="hidden" name="action" value="claim">
        <input type="hidden" name="id" value="11">
        <input type="hidden" name="csrf_token" value="abc123">
        <input type="submit" name="submit" value="领取奖励">
      </form>
    </td>
  </tr>
  <tr>
    <td><a href="task.php?id=12">做种 1 天</a></td>
    <td>100 魔力值</td>
    <td>已领取</td>
    <td>—</td>
  </tr>
</table>
</body></html>`

	tasks, err := parseTaskPage(page, "https://demo.test/task.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务条数不符 期望=2 实际=%d (%+v)", len(tasks), tasks)
	}
	first := tasks[0]
	if first.Name != "每日签到" {
		t.Fatalf("任务名不符 实际=%q", first.Name)
	}
	if first.Status != "claimable" {
		t.Fatalf("状态不符 期望=claimable 实际=%s", first.Status)
	}
	if first.ClaimKind != "form" {
		t.Fatalf("领取方式不符 期望=form 实际=%s", first.ClaimKind)
	}
	if first.ID != "11" {
		t.Fatalf("任务 id 不符 实际=%s", first.ID)
	}
	if first.Reward == "" || !strings.Contains(first.Reward, "魔力") {
		t.Fatalf("奖励识别不符 实际=%q", first.Reward)
	}
	if first.plan == nil {
		t.Fatal("应识别出领取动作")
	}
	if first.plan.method != "POST" {
		t.Fatalf("领取方法不符 实际=%s", first.plan.method)
	}
	if first.plan.url != "https://demo.test/task.php" {
		t.Fatalf("表单 action 未补成绝对地址 实际=%s", first.plan.url)
	}
	if first.plan.form.Get("csrf_token") != "abc123" {
		t.Fatalf("隐藏域未带上 实际=%v", first.plan.form)
	}
	if first.plan.form.Get("submit") != "领取奖励" {
		t.Fatalf("提交按钮未带上 实际=%v", first.plan.form)
	}

	second := tasks[1]
	if second.Status != "claimed" {
		t.Fatalf("已领取任务状态不符 期望=claimed 实际=%s", second.Status)
	}
	if second.plan != nil {
		t.Fatal("已领取任务不应带领取动作")
	}
}

// TestParseTaskPageLinkClaim 校验链接型任务行（含相对地址与 action=claim 识别）。
func TestParseTaskPageLinkClaim(t *testing.T) {
	page := `
<table>
  <tr><th>任务</th><th>说明</th><th>状态</th><th>操作</th></tr>
  <tr>
    <td>首次发布</td>
    <td>发布任意一个种子</td>
    <td>未领取</td>
    <td><a href="task.php?action=claim&amp;id=7">立即领取</a></td>
  </tr>
  <tr>
    <td>新手任务</td>
    <td>完成新手引导</td>
    <td>进行中</td>
    <td><a href="details.php?id=9">查看</a></td>
  </tr>
</table>`

	tasks, err := parseTaskPage(page, "https://demo.test/task.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务条数不符 期望=2 实际=%d (%+v)", len(tasks), tasks)
	}
	if tasks[0].Status != "claimable" || tasks[0].plan == nil {
		t.Fatalf("链接型任务未识别为可领取 实际=%+v", tasks[0])
	}
	if tasks[0].plan.method != "GET" {
		t.Fatalf("链接型任务方法应为 GET 实际=%s", tasks[0].plan.method)
	}
	if !strings.Contains(tasks[0].plan.url, "action=claim") {
		t.Fatalf("领取地址不符 实际=%s", tasks[0].plan.url)
	}
	if !strings.HasPrefix(tasks[0].plan.url, "https://demo.test/") {
		t.Fatalf("相对地址未补全 实际=%s", tasks[0].plan.url)
	}
	if tasks[1].Status != "running" {
		t.Fatalf("进行中任务状态不符 期望=running 实际=%s", tasks[1].Status)
	}
	if tasks[1].plan != nil {
		t.Fatal("「查看」链接不应被当成领取动作")
	}
}

// TestParseTaskPageIgnoresUnrelatedRows 校验普通表格行不会被打成任务。
func TestParseTaskPageIgnoresUnrelatedRows(t *testing.T) {
	page := `
<table>
  <tr><td>用户名</td><td>tester</td></tr>
  <tr><td>上传量</td><td>1.2 TB</td></tr>
</table>`
	tasks, err := parseTaskPage(page, "https://demo.test/task.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 0 {
		t.Fatalf("不应识别出任务 实际=%d (%+v)", len(tasks), tasks)
	}
}

// TestIsLoginPage 校验登录页识别（Cookie 失效的典型返回）。
func TestIsLoginPage(t *testing.T) {
	if !isLoginPage(`<form action="takelogin.php" method="post">`) {
		t.Fatal("takelogin.php 应判为登录页")
	}
	if isLoginPage(`<table><tr><td>任务名称</td><td>奖励</td></tr></table>`) {
		t.Fatal("普通任务页不应判为登录页")
	}
}

// TestParseTaskPageKeepsTableColumns 校验按站点原表头带回列名与列值（任务列表按标题展示）。
func TestParseTaskPageKeepsTableColumns(t *testing.T) {
	page := `
<html><body>
<table class="torrents">
  <tr>
    <td>名称</td><td>指标</td><td>开始时间</td><td>结束时间</td><td>目标用户</td>
    <td>完成奖励星焱</td><td>失败扣除星焱</td><td>认领人数</td><td>描述</td>
  </tr>
  <tr>
    <td>发种发种</td><td>发布 1 个种子</td><td>2026-11-29 10:00:00</td><td>2026-12-06 10:00:00</td>
    <td>全部用户</td><td>1000</td><td>100</td><td>3/10</td><td>在任意分区发布一个种子</td>
    <td><input type="button" class="claim" data-id="7" value="领取"></td>
  </tr>
</table>
<script>
  jQuery.post('ajax.php', {action: "claimTask", params: {exam_id: id}}, cb, 'json')
</script>
</body></html>`

	tasks, err := parseTaskPage(page, "https://demo.test/task.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("任务条数不符 期望=1 实际=%d (%+v)", len(tasks), tasks)
	}
	task := tasks[0]
	if task.Name != "发种发种" {
		t.Fatalf("任务名不符 实际=%q", task.Name)
	}
	wanted := []string{"名称", "指标", "开始时间", "结束时间", "目标用户", "完成奖励星焱", "失败扣除星焱", "认领人数", "描述"}
	if len(task.Columns) != len(wanted) {
		t.Fatalf("列名数量不符 期望=%v 实际=%v", wanted, task.Columns)
	}
	for index, name := range wanted {
		if task.Columns[index] != name {
			t.Fatalf("第 %d 列列名不符 期望=%s 实际=%s（全部=%v）", index, name, task.Columns[index], task.Columns)
		}
	}
	if task.Fields["完成奖励星焱"] != "1000" {
		t.Fatalf("完成奖励列值不符 实际=%q", task.Fields["完成奖励星焱"])
	}
	if task.Fields["认领人数"] != "3/10" {
		t.Fatalf("认领人数列值不符 实际=%q", task.Fields["认领人数"])
	}
	if task.Reward != "1000" {
		t.Fatalf("奖励应优先取表头列 实际=%q", task.Reward)
	}
}

// TestParseTaskPageSkipsShellAndHeader 校验外壳容器、表头行、说明块、占位行都不会变成任务。
func TestParseTaskPageSkipsShellAndHeader(t *testing.T) {
	page := `
<html><body>
<div class="baozi-task-table-scroll">
  <table class="task-table">
    <thead>
      <tr>
        <td class="colhead">名称</td><td class="colhead">指标</td><td class="colhead">开始时间</td>
        <td class="colhead">描述</td><td class="colhead">领取</td>
      </tr>
    </thead>
    <tbody>
      <tr>
        <td><strong>临时邀请任务</strong></td><td>做种积分增量: 100000</td>
        <td>2026-11-01 00:00:00</td><td>做种即可</td>
        <td><input type="button" class="claim" data-id="2" value="领取"></td>
      </tr>
    </tbody>
  </table>
</div>
<table>
  <tr><td>名称：测试任务 时间：2026-11-01 00:00:00 ~ 2026-11-30 23:59:59 指标1：发种增量, 要求：10</td></tr>
</table>
<table class="task-table">
  <thead><tr><td class="colhead">名称</td><td class="colhead">指标</td><td class="colhead">描述</td></tr></thead>
  <tbody><tr><td colspan="3">Nothing</td></tr></tbody>
</table>
<script>
  jQuery('.claim').on('click', function () {
    jQuery.post('ajax.php', {action: "claimTask", params: {exam_id: id}}, null, 'json')
  })
</script>
</body></html>`

	tasks, err := parseTaskPage(page, "https://demo.test/task.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("只应识别出 1 条任务 实际=%d (%+v)", len(tasks), tasks)
	}
	task := tasks[0]
	if task.Name != "临时邀请任务" || task.ID != "2" {
		t.Fatalf("任务识别不符 name=%q id=%q", task.Name, task.ID)
	}
	// 「领取」列放的是按钮，会被跳过，所以只剩 4 列。
	if len(task.Columns) != 4 || task.Columns[1] != "指标" {
		t.Fatalf("列名不符 实际=%v", task.Columns)
	}
	if task.Fields["指标"] != "做种积分增量: 100000" {
		t.Fatalf("指标列值不符 实际=%q", task.Fields["指标"])
	}
}

// TestParseTaskPageSkipsUserBanner 校验站点页头的用户信息栏不会被当成任务。
//
// 13City 的页头是 `<td class="bottom">欢迎回来, xxx … [任务] … 捐赠进度：77.17%`：
// 既有导航的「[任务]」链接，又有「进度」字样，只靠行文本兜底就会把它当成一条「未识别」任务。
func TestParseTaskPageSkipsUserBanner(t *testing.T) {
	page := `
<html><body>
<table class="main">
  <tr>
    <td class="bottom" align="left"><span class="medium">
      欢迎回来, <a href="userdetails.php?id=10310">tester</a>
      [<a href="logout.php">退出</a>]
      [<a href="usercp.php"> 控制面板 </a>]
      <a href="task.php">[任务]</a>
      <font class="color_ratio">分享率:</font> 42.976
      <font class="color_bonus">站免捐赠:</font> [<a href="donation.php">捐赠进度：77.17%</a>]
    </span></td>
  </tr>
</table>
<table class="task-table">
  <thead>
    <tr><td class="colhead">名称</td><td class="colhead">完成奖励</td><td class="colhead">领取</td></tr>
  </thead>
  <tbody>
    <tr>
      <td><strong>发种组每周奖励</strong></td>
      <td>+150,000</td>
      <td><input type="button" class="claim" data-id="11" value="领取"></td>
    </tr>
  </tbody>
</table>
<script>
  jQuery('.claim').on('click', function () {
    jQuery.post('ajax.php', {action: "claimTask", params: {exam_id: id}}, null, 'json')
  })
</script>
</body></html>`

	tasks, err := parseTaskPage(page, "https://13city.org/task.php")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("只应识别出 1 条任务（页头用户栏不算） 实际=%d (%+v)", len(tasks), tasks)
	}
	if tasks[0].ID != "11" || tasks[0].Name != "发种组每周奖励" {
		t.Fatalf("任务识别不符 id=%q name=%q", tasks[0].ID, tasks[0].Name)
	}
}
