package sitetask

import (
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// TestSigninStatusTodayRollsOverAtMidnight 昨天签成后，跨过 0 点不再算「今日已签到」。
// 根因：site_signin_caps.status 只在执行签到时写入，0 点不会自动归零；
// 不按 last_sign_at 校正的话，页面会一直藏掉「签到」按钮直到当天计划执行（默认 08:00 起）。
func TestSigninStatusTodayRollsOverAtMidnight(t *testing.T) {
	location := taskLocation()
	now := time.Date(2026, 12, 19, 0, 30, 0, 0, location)
	cases := []struct {
		name       string
		status     string
		lastSignAt string
		want       string
	}{
		{"昨天签成", signinStatusSigned, "2026-12-18 23:55:00", signinStatusUnsigned},
		{"今天签成", signinStatusSigned, "2026-12-19 00:05:00", signinStatusSigned},
		{"今天最后一刻", signinStatusSigned, "2026-12-19 23:59:59", signinStatusSigned},
		{"缺上次签到时间", signinStatusSigned, "", signinStatusUnsigned},
		{"时间格式非法", signinStatusSigned, "not-a-time", signinStatusUnsigned},
		{"未签不变", signinStatusUnsigned, "", signinStatusUnsigned},
		{"未知状态不变", signinStatusUnknown, "", signinStatusUnknown},
	}
	for _, tc := range cases {
		if got := signinStatusToday(tc.status, tc.lastSignAt, now); got != tc.want {
			t.Errorf("%s: signinStatusToday(%q, %q) = %q, want %q", tc.name, tc.status, tc.lastSignAt, got, tc.want)
		}
	}
}

// TestNormalizeSigninSnapshotUsesTodayStatus 列表快照（前端按钮可见性依据）在 0 点后应恢复「可签到」。
func TestNormalizeSigninSnapshotUsesTodayStatus(t *testing.T) {
	location := taskLocation()
	today := time.Now().In(location).Format("2006-01-02")
	yesterday := time.Now().In(location).AddDate(0, 0, -1).Format("2006-01-02")

	old := normalizeSigninSnapshot(SigninSnapshot{
		Support:    signinSupportAttendance,
		Status:     signinStatusSigned,
		LastSignAt: yesterday + " 23:50:00",
	})
	if old.Status != signinStatusUnsigned || old.Label != "可签到" {
		t.Fatalf("昨天签成的快照应回到可签到，实际 status=%q label=%q", old.Status, old.Label)
	}

	fresh := normalizeSigninSnapshot(SigninSnapshot{
		Support:    signinSupportAttendance,
		Status:     signinStatusSigned,
		LastSignAt: today + " 00:01:00",
	})
	if fresh.Status != signinStatusSigned || fresh.Label != "今日已签到" {
		t.Fatalf("今天签成的快照应保持已签到，实际 status=%q label=%q", fresh.Status, fresh.Label)
	}

	// 能力为 none 时仍强制 unknown，不受日期校正影响。
	none := normalizeSigninSnapshot(SigninSnapshot{
		Support:    signinSupportNone,
		Status:     signinStatusSigned,
		LastSignAt: today + " 00:01:00",
	})
	if none.Status != signinStatusUnknown || none.Label != "无签到" {
		t.Fatalf("无签到能力应强制 unknown，实际 status=%q label=%q", none.Status, none.Label)
	}
}

// TestSigninSnapshotForYesterdayCapIsUnsigned 签到能力表残留昨天 signed 时，前端拿到的应是可签到。
func TestSigninSnapshotForYesterdayCapIsUnsigned(t *testing.T) {
	snapshot := signinSnapshotFor(repository.SiteSigninCap{
		SiteCode:   "ds",
		Support:    signinSupportAttendance,
		Status:     signinStatusSigned,
		LastSignAt: "2020-01-01 12:00:00",
	}, repository.SiteTaskState{})
	if snapshot.Support != signinSupportAttendance {
		t.Fatalf("能力应来自静态清单: %+v", snapshot)
	}
	if snapshot.Status != signinStatusUnsigned || snapshot.Label != "可签到" {
		t.Fatalf("旧 signed 应被校正为可签到，实际 %+v", snapshot)
	}
}
