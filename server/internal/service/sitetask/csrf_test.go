package sitetask

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
)

// azusaCSRFToken 是梓喵任务页里的 token 形态（40 位 hex）。
const azusaCSRFToken = "1c7d86cf4921c2560ee2699b4029295e099ba835"

// azusaClaimScript 是梓喵 task.php 的领取脚本：比原版任务中心多了一行 params.csrf_token。
const azusaClaimScript = `<script>
jQuery('.claim').on('click', function (e) {
  let id = jQuery(this).attr('data-id')
  let params = { action: "claimTask", params: {exam_id: id} }
  params.csrf_token = '` + azusaCSRFToken + `';
  jQuery.post('ajax.php', params, function (response) {}, 'json')
})
</script>`

// wrapTaskPage 把任务表格包成整页（可选 head 里的 meta + 页尾脚本）。
func wrapTaskPage(head, script string) string {
	return `<html><head>` + head + `</head><body>` + xingyungeTaskHTML + script + `</body></html>`
}

// TestClaimCarriesCSRFToken 校验领取请求带上页面里的 csrf_token。
//
// 梓喵（azusa）的 ajax.php 走新版 NexusPHP 的 CSRF 校验：不带 token 会被安全层
// 直接 403（「出于安全原因，本次请求已被拦截」），浏览器脚本里就是一起提交的。
func TestClaimCarriesCSRFToken(t *testing.T) {
	head := `<meta name="csrf-token" content="` + azusaCSRFToken + `" />`
	tasks, err := parseTaskPage(wrapTaskPage(head, azusaClaimScript), "https://azusa.wiki/task.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var plan *claimPlan
	for _, task := range tasks {
		if task.Status == "claimable" {
			plan = task.plan
			break
		}
	}
	if plan == nil {
		t.Fatal("claimable task without plan")
	}
	if got := plan.form.Get("csrf_token"); got != azusaCSRFToken {
		t.Fatalf("csrf_token: want %s, got %q (payload=%s)", azusaCSRFToken, got, plan.form.Encode())
	}
	if plan.form.Get("action") != "claimTask" || plan.form.Get("params[exam_id]") != "6" {
		t.Fatalf("payload 丢字段: %s", plan.form.Encode())
	}
	if plan.url != "https://azusa.wiki/ajax.php" || plan.method != http.MethodPost {
		t.Fatalf("request: %s %s", plan.method, plan.url)
	}
}

// TestExtractCSRFTokenFallbacks 校验三种写法都能取到 token（meta → input → 脚本赋值）。
func TestExtractCSRFTokenFallbacks(t *testing.T) {
	cases := []struct {
		name string
		page string
	}{
		{"meta", `<html><head><meta name="csrf-token" content="` + azusaCSRFToken + `" /></head><body></body></html>`},
		{"input", `<html><body><form><input type="hidden" name="csrf_token" value="` + azusaCSRFToken + `" /></form></body></html>`},
		{"script", `<html><body><script>let p = {}; p.csrf_token = '` + azusaCSRFToken + `';</script></body></html>`},
	}
	for _, tc := range cases {
		root, err := xhtml.Parse(strings.NewReader(tc.page))
		if err != nil {
			t.Fatalf("%s: parse: %v", tc.name, err)
		}
		if got := extractCSRFToken(root, tc.page); got != azusaCSRFToken {
			t.Errorf("%s: want %s, got %q", tc.name, azusaCSRFToken, got)
		}
	}
	// 页面里只有 `csrf_token=xxx&csrf_token=yyy` 这种 URL 形态时不能误当成 token。
	plain := `<html><body><a href="/x.php?csrf_token=abcdef1234567890&csrf_token=0987654321fedcba">go</a></body></html>`
	root, err := xhtml.Parse(strings.NewReader(plain))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := extractCSRFToken(root, plain); got != "" {
		t.Errorf("URL 形态不应被当成 token: %q", got)
	}
}

// TestJudgeClaimResponseCSRFBlock 校验 CSRF 拦截页被翻译成可读原因（而不是甩一坨 HTML）。
func TestJudgeClaimResponseCSRFBlock(t *testing.T) {
	body := []byte(`<h2>出于安全原因，本次请求已被拦截</h2><h1>站点正在进行一系列调整，正常访问出现此页面，请<a href='/contactstaff.php'>汇报管理组</a></h1>`)
	err := judgeClaimResponse(http.StatusForbidden, body)
	if err == nil {
		t.Fatal("403 拦截页应当判为失败")
	}
	if !strings.Contains(err.Error(), "csrf_token") {
		t.Errorf("错误信息没有点明 csrf_token: %v", err)
	}
}

// TestJudgeAjaxClaimResponseDataDetail 校验 msg 只有占位词时用 data 里的具体原因，
// 并把「已领取过」判成跳过（梓喵的形状：{"ret":-1,"msg":"ERROR","data":"…"}）。
func TestJudgeAjaxClaimResponseDataDetail(t *testing.T) {
	body := []byte(`{"ret":-1,"msg":"ERROR","data":"\u5728\u4efb\u52a1\u5468\u671f\u5185\u4f60\u5df2\u7ecf\u9886\u53d6\u8fc7\u8fd9\u4e2a\u4efb\u52a1\u4e86\uff0c\u8bf7\u57282026-11-30 23:59:59\u540e\u518d\u6765","time":0.007}`)
	err := judgeAjaxClaimResponse(body)
	var skip claimSkippedError
	if !errors.As(err, &skip) {
		t.Fatalf("已领取过应判跳过，got %v", err)
	}
	if !strings.Contains(skip.Error(), "领取过") {
		t.Errorf("跳过原因应取 data 原文: %s", skip.Error())
	}

	// 任务不存在（data 是 PHP 异常）：仍然是失败，且原因来自 data。
	err = judgeAjaxClaimResponse([]byte(`{"ret":-1,"msg":"ERROR","data":"Call to a member function isTypeExam() on null"}`))
	if err == nil {
		t.Fatal("want failure")
	}
	if errors.As(err, &skip) {
		t.Fatalf("任务不存在不应判跳过: %v", err)
	}
	if !strings.Contains(err.Error(), "isTypeExam") {
		t.Errorf("原因应取 data: %v", err)
	}

	// data 是对象时不 panic，消息退回 msg。
	if err := judgeAjaxClaimResponse([]byte(`{"ret":-1,"msg":"权限不足","data":{"code":403}}`)); err == nil {
		t.Error("want failure for 权限不足")
	}
	// 成功响应即使带 data 也不误判。
	if err := judgeAjaxClaimResponse([]byte(`{"ret":0,"msg":"ok","data":{"reward":10}}`)); err != nil {
		t.Errorf("ret=0 should pass: %v", err)
	}
}

// TestJudgeAjaxClaimResponseTargetUser 校验「目标用户不符」归为跳过（站点侧永久限制，不该每轮刷红）。
func TestJudgeAjaxClaimResponseTargetUser(t *testing.T) {
	err := judgeAjaxClaimResponse([]byte(`{"ret":-1,"msg":"你不是匹配的目标用户！"}`))
	var skip claimSkippedError
	if !errors.As(err, &skip) {
		t.Fatalf("目标用户不符应判跳过，got %v", err)
	}
	if !strings.Contains(skip.Error(), "目标用户") {
		t.Errorf("原因丢失: %s", skip.Error())
	}
}

// TestJudgeAjaxClaimResponseQuotaFull 校验「认领人数已达上限」归为跳过（站点名额限制，不是失败）。
func TestJudgeAjaxClaimResponseQuotaFull(t *testing.T) {
	err := judgeAjaxClaimResponse([]byte(`{"ret":-1,"msg":"认领人数已达上限"}`))
	var skip claimSkippedError
	if !errors.As(err, &skip) {
		t.Fatalf("名额已满应判跳过，got %v", err)
	}
}
