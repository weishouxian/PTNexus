package migrationflow

import (
	"strings"
	"testing"
)

func TestPublishLogExportHeaderOrder(t *testing.T) {
	want := []string{"时间", "源站", "是否是官种", "源站种子地址", "标题", "目标站地址", "目标站", "状态"}
	if len(publishLogExportHeader) != len(want) {
		t.Fatalf("表头列数 = %d, want %d", len(publishLogExportHeader), len(want))
	}
	for i := range want {
		if publishLogExportHeader[i] != want[i] {
			t.Fatalf("第 %d 列表头 = %q, want %q（完整: %s）", i+1, publishLogExportHeader[i], want[i], strings.Join(publishLogExportHeader, ","))
		}
	}
}

func TestFormatPublishLogExportTime(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"2026-12-23 20:26:43", "2026-12-23 20:26:43"},
		{"2026-12-23T20:26:43+08:00", "2026-12-23 20:26:43"},
		{"2026-12-23T20:26:43.123456+08:00", "2026-12-23 20:26:43"},
		{"", ""},
		{"not-a-time", "not-a-time"},
	}
	for _, tc := range cases {
		if got := formatPublishLogExportTime(tc.raw); got != tc.want {
			t.Fatalf("formatPublishLogExportTime(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestNormalizePublishLogResultURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://site.example/details.php?id=123", "https://site.example/details.php?id=123"},
		{"https://site.example/details.php?id=123&uploaded=1", "https://site.example/details.php?id=123"},
		{"https://site.example/details.php?uploaded=1", "https://site.example/details.php"},
		{"https://site.example/details.php?uploaded=1&id=123", "https://site.example/details.php?id=123"},
		{"https://site.example/details.php?a=1&uploaded=1&b=2", "https://site.example/details.php?a=1&b=2"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizePublishLogResultURL(tc.raw); got != tc.want {
			t.Fatalf("normalizePublishLogResultURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
