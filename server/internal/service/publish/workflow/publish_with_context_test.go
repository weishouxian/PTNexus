package workflow

import (
	"strings"
	"testing"
)

// TestExecutePublishWithContextRejectsClosedSite 覆盖「站点管理里关闭可发种站后仍然发出去」的问题：
// 队列任务可能是开关打开时入队、关闭后才轮到执行，因此执行期必须再判一次 can_publish。
func TestExecutePublishWithContextRejectsClosedSite(t *testing.T) {
	cases := []struct {
		name     string
		value    any
		rejected bool
	}{
		{name: "int64 0", value: int64(0), rejected: true},
		{name: "bool false", value: false, rejected: true},
		{name: "bytes 0", value: []byte("0"), rejected: true},
		{name: "string false", value: "false", rejected: true},
		{name: "int64 1", value: int64(1), rejected: false},
		{name: "bool true", value: true, rejected: false},
		{name: "bytes 1", value: []byte("1"), rejected: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, status := ExecutePublishWithContext(PublishWithContextInput{
				TargetSite: "1ptba",
				TaskID:     "task-1",
			}, PublishWithContextDeps{
				GetSiteByName: func(string) (map[string]any, error) {
					return map[string]any{
						"site":        "1ptba",
						"nickname":    "1ptba",
						"migration":   int64(2),
						"can_publish": tc.value,
					}, nil
				},
			})
			if tc.rejected {
				if status != 403 {
					t.Fatalf("期望 403，实际 %d（%v）", status, result)
				}
				logs, _ := result["logs"].(string)
				if !strings.Contains(logs, "可发种站") {
					t.Fatalf("日志未说明关闭原因: %s", logs)
				}
				if result["success"] != false {
					t.Fatalf("拒绝时 success 必须为 false: %v", result)
				}
				return
			}
			// 放行后因为没给种子路径，会落在后面的路径校验上；只要不是 403 就说明开关没误拦。
			if status == 403 {
				t.Fatalf("开关为开时不应被拦: %v", result)
			}
		})
	}
}

// TestExecutePublishWithContextAllowsMissingSwitch 覆盖老库缺列的情况：字段不存在时按「可发」处理。
func TestExecutePublishWithContextAllowsMissingSwitch(t *testing.T) {
	_, status := ExecutePublishWithContext(PublishWithContextInput{
		TargetSite: "1ptba",
		TaskID:     "task-1",
	}, PublishWithContextDeps{
		GetSiteByName: func(string) (map[string]any, error) {
			return map[string]any{"site": "1ptba", "migration": int64(2)}, nil
		},
	})
	if status == 403 {
		t.Fatal("缺少 can_publish 字段时不应按「已关闭」拦截")
	}
}
