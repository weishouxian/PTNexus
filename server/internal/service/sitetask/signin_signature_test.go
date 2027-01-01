package sitetask

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// 本文件覆盖「签名接口」型签到（TTG /signed.php）：
// 参数从签到页现取、已签到跳过、提交后回读确认，三条口径缺一不可。
//
// 为什么重点测这里：signed_token 每次打开页面都会变，写死/取错都会让签到天天失败；
// 而失败时页面只会显示一句笼统的「签到未生效」，排查成本很高。

// withFastSigninRetry 把回读与整轮重试的等待时间清零。
//
// 参数/返回：t 用于注册清理；无返回值。
// 副作用：临时改写包级等待参数，测试结束（t.Cleanup）恢复。
func withFastSigninRetry(t *testing.T) {
	t.Helper()
	confirmOld := signinSignatureConfirmDelay
	retryOld := signinSignatureRetryDelay
	signinSignatureConfirmDelay = 0
	signinSignatureRetryDelay = 0
	t.Cleanup(func() {
		signinSignatureConfirmDelay = confirmOld
		signinSignatureRetryDelay = retryOld
	})
}

// ttgHomePage 拼一个 TTG 风格的首页片段：页脚状态块 + 首页 JS 里的签名参数。
func ttgHomePage(signed bool) string {
	state := `<a href="javascript:;" data-signed="1">签到</a>`
	if signed {
		state = `<b style="color:green;">已签到</b>`
	}
	return fmt.Sprintf(`<html><head><script>
$(document).ready(function(){
  $(document).on("click", "a[data-signed]", function(e){
    e.preventDefault();
    $.post("/signed.php", {signed_timestamp: "1797094444", signed_token: "0b240d1b0a7baa8eed8e867bf9bfa68b"}, function(data) {
      $('#sp_signed').html("<b>已签到</b>");
    });
  });
});
</script></head><body>
[<span id="sp_signed">%s</span>]&nbsp;[<a href="/donate.php">捐助</a>]
</body></html>`, state)
}

// TestSigninSpecForTTGUsesSignature 验证 TTG 声明式配置：签名接口、参数正则、状态块都在。
func TestSigninSpecForTTGUsesSignature(t *testing.T) {
	spec, ok := signinSpecFor("TTG")
	if !ok {
		t.Fatal("TTG 没配置签到入口")
	}
	if spec.SignURL != "https://totheglory.im/signed.php" {
		t.Fatalf("TTG 签到接口地址不对: %q", spec.SignURL)
	}
	if spec.Method != "" {
		t.Fatalf("TTG 走签名分支，不该写死 Method: %q", spec.Method)
	}
	if len(spec.SignFields) != 2 || spec.SignedMarkRegex == "" {
		t.Fatalf("TTG 签名配置不全: %+v", spec)
	}
	if got := signinSpecPath(spec); got != "/signed.php" {
		t.Fatalf("展示路径应取签到接口，实际 %q", got)
	}
}

// TestExtractSigninSignatureFields 验证参数提取：正常页面能取到，缺字段要报出字段名。
func TestExtractSigninSignatureFields(t *testing.T) {
	spec := mustSpecForTest(t, "ttg")
	values, err := extractSigninSignatureFields(ttgHomePage(false), spec.SignFields)
	if err != nil {
		t.Fatalf("提取签名参数失败: %v", err)
	}
	if values.Get("signed_timestamp") != "1797094444" {
		t.Fatalf("signed_timestamp = %q", values.Get("signed_timestamp"))
	}
	if values.Get("signed_token") != "0b240d1b0a7baa8eed8e867bf9bfa68b" {
		t.Fatalf("signed_token = %q", values.Get("signed_token"))
	}

	// 页面改版（JS 里没有签名参数）：必须明确指出缺哪个，不能发一个空请求过去。
	_, err = extractSigninSignatureFields(`<html><body>已签到</body></html>`, spec.SignFields)
	if err == nil {
		t.Fatal("缺签名参数时应报错")
	}
	if !strings.Contains(err.Error(), "signed_token") || !strings.Contains(err.Error(), "signed_timestamp") {
		t.Fatalf("错误信息应列出缺失字段，实际 %q", err.Error())
	}
}

// TestSigninSignaturePageSigned 验证状态块判定：只认状态块里的「已签到」，不看整页文案。
func TestSigninSignaturePageSigned(t *testing.T) {
	spec := mustSpecForTest(t, "ttg")
	if signinSignaturePageSigned(ttgHomePage(false), spec.SignedMarkRegex) {
		t.Fatal("未签到的页面不该判成已签到")
	}
	if !signinSignaturePageSigned(ttgHomePage(true), spec.SignedMarkRegex) {
		t.Fatal("已签到的页面必须判成已签到")
	}
	// 正则写错时宁可当未签到（多试一次提交），也不能把未签判成已签导致整天不签到。
	if signinSignaturePageSigned(ttgHomePage(true), "(") {
		t.Fatal("无效正则应返回 false")
	}
}

// TestSigninByPageSignatureFlow 跑完整链路：取页面 → 提交 → 回读确认 → 落库。
func TestSigninByPageSignatureFlow(t *testing.T) {
	withFastSigninRetry(t)
	signed := false
	var gotForm url.Values
	var gotCookies map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		// TTG 首页会下发/轮换 PHPSESSID，后续签名提交必须使用这个新会话。
		w.Header().Add("Set-Cookie", "PHPSESSID=session-from-get; Path=/; HttpOnly")
		fmt.Fprint(w, ttgHomePage(signed))
	})
	mux.HandleFunc("/signed.php", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotForm = r.PostForm
		gotCookies = map[string]string{}
		for _, name := range []string{"uid", "pass", "PHPSESSID"} {
			if cookie, err := r.Cookie(name); err == nil {
				gotCookies[name] = cookie.Value
			}
		}
		signed = true
		fmt.Fprint(w, "签到成功，获得 1 点魔力值")
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	service, capRepo := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "ttg", Nickname: "TTG", BaseURL: server.URL, Cookie: "uid=1; pass=x"}
	spec := signinTargetSpec{
		URL:             server.URL + "/",
		SignURL:         server.URL + "/signed.php",
		SignFields:      mustSpecForTest(t, "ttg").SignFields,
		SignedMarkRegex: mustSpecForTest(t, "ttg").SignedMarkRegex,
		Headers:         map[string]string{"X-Requested-With": "XMLHttpRequest"},
	}

	status, message := service.signinByPageSignature(context.Background(), target, spec)
	if status != "success" {
		t.Fatalf("首轮签到应成功，实际 status=%s msg=%s", status, message)
	}
	if gotForm.Get("signed_timestamp") != "1797094444" || gotForm.Get("signed_token") == "" {
		t.Fatalf("提交的表单缺少签名参数: %v", gotForm)
	}
	if gotCookies["uid"] != "1" || gotCookies["pass"] != "x" {
		t.Fatalf("签到接口必须携带站点登录 Cookie，实际 %v", gotCookies)
	}
	if gotCookies["PHPSESSID"] != "session-from-get" {
		t.Fatalf("签到接口必须复用首页下发的 PHPSESSID，实际 %v", gotCookies)
	}
	cap1, err := capRepo.GetBySiteCode("ttg")
	if err != nil {
		t.Fatalf("读取签到能力失败: %v", err)
	}
	if cap1.SignCount != 1 || cap1.LastResult != "success" || cap1.Path != "/signed.php" {
		t.Fatalf("签到成功落库不对: %+v", cap1)
	}
	if cap1.LastSignAt == "" {
		t.Fatalf("签到成功应记上次签到时间: %+v", cap1)
	}

	// 第二轮：页面已显示「已签到」，必须跳过且不再提交（不能重复打卡、不能重复计数）。
	gotForm = nil
	status, message = service.signinByPageSignature(context.Background(), target, spec)
	if status != "skip" || message != "今日已签到" {
		t.Fatalf("已签到应跳过，实际 status=%s msg=%s", status, message)
	}
	if gotForm != nil {
		t.Fatalf("已签到时不该再调签到接口，实际提交了 %v", gotForm)
	}
	cap2, err := capRepo.GetBySiteCode("ttg")
	if err != nil {
		t.Fatalf("读取签到能力失败: %v", err)
	}
	if cap2.SignCount != 1 || cap2.LastResult != "skip" {
		t.Fatalf("跳过不该累计签到次数: %+v", cap2)
	}
}

// TestSigninByPageSignatureAlreadySignedReply 验证接口回「今天已签到过」时按跳过处理。
func TestSigninByPageSignatureAlreadySignedReply(t *testing.T) {
	withFastSigninRetry(t)
	mux := http.NewServeMux()
	// 页面状态块始终显示未签到（站点有时状态没刷新），但接口明确回「已签到过」。
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signed.php" {
			fmt.Fprint(w, "亲，您今天已签到过，不要太贪哦。欢迎明天再来！")
			return
		}
		fmt.Fprint(w, ttgHomePage(false))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	service, capRepo := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "ttg", Nickname: "TTG", Cookie: "uid=1"}
	spec := signinTargetSpec{
		URL:             server.URL + "/",
		SignURL:         server.URL + "/signed.php",
		SignFields:      mustSpecForTest(t, "ttg").SignFields,
		SignedMarkRegex: mustSpecForTest(t, "ttg").SignedMarkRegex,
	}
	status, message := service.signinByPageSignature(context.Background(), target, spec)
	if status != "skip" {
		t.Fatalf("接口回已签到应跳过，实际 status=%s msg=%s", status, message)
	}
	cap, err := capRepo.GetBySiteCode("ttg")
	if err != nil {
		t.Fatalf("读取签到能力失败: %v", err)
	}
	if cap.SignCount != 0 || cap.LastSignAt != "" {
		t.Fatalf("已签到过不该记成本次签成: %+v", cap)
	}
}

// TestSigninByPageSignatureNotEffective 验证提交后状态一直没变时记失败，而不是凭文案记成功。
func TestSigninByPageSignatureNotEffective(t *testing.T) {
	withFastSigninRetry(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signed.php" {
			fmt.Fprint(w, "操作成功")
			return
		}
		fmt.Fprint(w, ttgHomePage(false))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	service, _ := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "ttg", Nickname: "TTG", Cookie: "uid=1"}
	spec := signinTargetSpec{
		URL:             server.URL + "/",
		SignURL:         server.URL + "/signed.php",
		SignFields:      mustSpecForTest(t, "ttg").SignFields,
		SignedMarkRegex: mustSpecForTest(t, "ttg").SignedMarkRegex,
	}
	status, message := service.signinByPageSignature(context.Background(), target, spec)
	if status != "fail" {
		t.Fatalf("页面状态没变应记失败，实际 status=%s msg=%s", status, message)
	}
	if !strings.Contains(message, "签到未生效") {
		t.Fatalf("失败文案应点明没生效，实际 %q", message)
	}
}

// TestSigninByPageSignatureEmptyReplyThenEffective 复现 2026-12-14 线上 TTG 的误判：
// 接口返回 HTTP 200 空响应（签到其实已落库），但紧接着第一次回读拿到的还是
// 「未签到」的旧渲染。旧实现读一次就判 fail，把当天已经签成记成失败。
//
// 期望：多次回读等到状态变化 → success；且不能因为回读没读到就重复提交。
func TestSigninByPageSignatureEmptyReplyThenEffective(t *testing.T) {
	withFastSigninRetry(t)
	var pageHits int32
	var postHits int32
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signed.php" {
			atomic.AddInt32(&postHits, 1)
			// 空响应：站点签到写库了，只是不回任何文案。
			w.WriteHeader(http.StatusOK)
			return
		}
		hit := atomic.AddInt32(&pageHits, 1)
		// 第 1 次取参数时未签；第 2 次回读仍是旧渲染；第 3 次才变成已签到。
		fmt.Fprint(w, ttgHomePage(hit >= 3))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	service, capRepo := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "ttg", Nickname: "TTG", Cookie: "uid=1"}
	spec := signinTargetSpec{
		URL:             server.URL + "/",
		SignURL:         server.URL + "/signed.php",
		SignFields:      mustSpecForTest(t, "ttg").SignFields,
		SignedMarkRegex: mustSpecForTest(t, "ttg").SignedMarkRegex,
	}
	status, message := service.signinByPageSignature(context.Background(), target, spec)
	if status != "success" {
		t.Fatalf("空响应但状态已生效应记成功，实际 status=%s msg=%s", status, message)
	}
	if got := atomic.LoadInt32(&postHits); got != 1 {
		t.Fatalf("回读等待期间不该重复提交，实际提交 %d 次", got)
	}
	cap, err := capRepo.GetBySiteCode("ttg")
	if err != nil {
		t.Fatalf("读取签到能力失败: %v", err)
	}
	if cap.LastResult != "success" || cap.SignCount != 1 {
		t.Fatalf("签到成功应累计次数，实际 %+v", cap)
	}
}

// TestSigninByPageSignatureRetryWithFreshToken 验证「空响应且页面确实没生效」时，
// 会重新打开页面换一套新签名参数再提交，而不是拿旧 token 反复撞。
func TestSigninByPageSignatureRetryWithFreshToken(t *testing.T) {
	withFastSigninRetry(t)
	var postHits int32
	var tokens []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signed.php" {
			_ = r.ParseForm()
			atomic.AddInt32(&postHits, 1)
			tokens = append(tokens, r.PostForm.Get("signed_token"))
			if atomic.LoadInt32(&postHits) == 1 {
				// 第一轮空响应且没生效
				w.WriteHeader(http.StatusOK)
				return
			}
			fmt.Fprint(w, "签到成功")
			return
		}
		fmt.Fprint(w, ttgHomePage(atomic.LoadInt32(&postHits) >= 2))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	service, _ := newSigninCapTestService(t)
	target := siteTarget{SiteCode: "ttg", Nickname: "TTG", Cookie: "uid=1"}
	spec := signinTargetSpec{
		URL:             server.URL + "/",
		SignURL:         server.URL + "/signed.php",
		SignFields:      mustSpecForTest(t, "ttg").SignFields,
		SignedMarkRegex: mustSpecForTest(t, "ttg").SignedMarkRegex,
	}
	status, message := service.signinByPageSignature(context.Background(), target, spec)
	if status != "success" {
		t.Fatalf("第二轮应签成，实际 status=%s msg=%s", status, message)
	}
	if len(tokens) != 2 {
		t.Fatalf("应提交两次，实际 %d 次", len(tokens))
	}
	if tokens[0] == "" || tokens[1] == "" {
		t.Fatalf("提交缺少签名参数: %v", tokens)
	}
}
