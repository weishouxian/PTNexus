package migrationflow

import (
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// TestPublishResultAwaitingAdd 校验「待加种」判定口径：
// 站点发布成功（success=true）且自动加种真的执行了、却失败了，才算待加种。
func TestPublishResultAwaitingAdd(t *testing.T) {
	cases := []struct {
		name      string
		result    map[string]any
		wantWait  bool
		wantError string
	}{
		{
			name: "发布成功但加种失败",
			result: map[string]any{
				"success":           true,
				"auto_add_executed": true,
				"auto_add_result":   map[string]any{"success": false, "message": "下载器返回 500"},
			},
			wantWait:  true,
			wantError: "下载器返回 500",
		},
		{
			name: "发布成功且加种成功",
			result: map[string]any{
				"success":           true,
				"auto_add_executed": true,
				"auto_add_result":   map[string]any{"success": true},
			},
			wantWait: false,
		},
		{
			name: "没有开启自动加种（配置跳过不算失败）",
			result: map[string]any{
				"success":           true,
				"auto_add_executed": false,
				"auto_add_result":   map[string]any{"success": false, "message": "自动添加已跳过：缺少 downloaderId"},
			},
			wantWait: false,
		},
		{
			name: "发布本身失败（留在发布失败，不进待加种）",
			result: map[string]any{
				"success":           false,
				"auto_add_executed": true,
				"auto_add_result":   map[string]any{"success": false, "message": "站点拒绝上传"},
			},
			wantWait: false,
		},
		{
			name: "目标站点已存在（不是自己发的，状态留已存在）",
			result: map[string]any{
				"success":             true,
				"is_existing_torrent": true,
				"auto_add_executed":   true,
				"auto_add_result":     map[string]any{"success": false, "message": "下载器返回 500"},
			},
			wantWait: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wait, reason := publishResultAwaitingAdd(tc.result)
			if wait != tc.wantWait {
				t.Fatalf("awaitingAdd = %v, want %v", wait, tc.wantWait)
			}
			if tc.wantError != "" && reason != tc.wantError {
				t.Fatalf("reason = %q, want %q", reason, tc.wantError)
			}
		})
	}
}

// TestResolveAutoAddCompensationStateMatchesAwaitingAdd 校验「待加种」与加种补偿口径一致：
// 判定为待加种的发布结果，其补偿状态必须就是 failed。
func TestResolveAutoAddCompensationStateMatchesAwaitingAdd(t *testing.T) {
	result := map[string]any{
		"success":           true,
		"auto_add_executed": true,
		"auto_add_result":   map[string]any{"success": false, "message": "添加到下载器失败"},
	}
	status, _, nextAt := resolveAutoAddCompensationState(result)
	if status != repository.AutoAddStatusFailed {
		t.Fatalf("status = %q, want %q", status, repository.AutoAddStatusFailed)
	}
	if nextAt == nil {
		t.Fatalf("失败必须给出下一次补偿时间")
	}
}
