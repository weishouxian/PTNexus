package sitetask

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// hdarea（好大）的 sign_in.php 返回纯文本，不是 JSON 也没有表单：
//   - 签成：「已连续签到165天，此次签到您获得了100魔力值奖励!」
//   - 重复：「请不要重复签到哦！」
//
// 2026-12-30 线上实测：首次提交其实已经签成，但两条文案都不在关键词表里 ⇒ 一直报
// 「签到结果无法确认」，重试三次后记 fail。
func TestExecuteSigninActionHDAreaSuccessText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("X-Requested-With"); got != "XMLHttpRequest" {
			t.Errorf("X-Requested-With = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "action=sign_in" {
			t.Errorf("body = %q", string(body))
		}
		_, _ = io.WriteString(w, "已连续签到165天，此次签到您获得了100魔力值奖励!")
	}))
	defer server.Close()

	action := &signinAction{
		method:  http.MethodPost,
		url:     server.URL + "/sign_in.php",
		form:    map[string][]string{"action": {"sign_in"}},
		headers: map[string]string{"X-Requested-With": "XMLHttpRequest"},
	}
	probe, err := executeSigninAction(context.Background(), "c_secure_pass=abc", server.URL+"/sign_in.php", action)
	if err != nil {
		t.Fatalf("executeSigninAction err = %v", err)
	}
	if probe.Status != signinStatusSigned {
		t.Fatalf("probe = %+v，好大签成文案没被识别", probe)
	}
}

func TestExecuteSigninActionHDAreaDuplicateText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "请不要重复签到哦！")
	}))
	defer server.Close()

	action := &signinAction{
		method: http.MethodPost,
		url:    server.URL + "/sign_in.php",
		form:   map[string][]string{"action": {"sign_in"}},
	}
	probe, err := executeSigninAction(context.Background(), "c_secure_pass=abc", server.URL+"/sign_in.php", action)
	if err != nil {
		t.Fatalf("重复签到应判为已签而不是失败，err = %v", err)
	}
	if probe.Status != signinStatusSigned {
		t.Fatalf("probe = %+v", probe)
	}
}

func TestHDAreaSpecIsAJAX(t *testing.T) {
	spec, ok := signinSpecFor("hdarea")
	if !ok {
		t.Fatal("hdarea 未配置签到入口")
	}
	if spec.Method != http.MethodPost || spec.Body != "action=sign_in" {
		t.Fatalf("hdarea spec = %+v", spec)
	}
	if spec.Headers["X-Requested-With"] != "XMLHttpRequest" {
		t.Fatalf("hdarea 缺 X-Requested-With，站点不会走 AJAX 分支：%+v", spec.Headers)
	}
}
