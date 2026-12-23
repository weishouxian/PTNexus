package novahdapply

import (
	"context"
	"testing"
)

func TestNormalizeTargetLink(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://pt.xingyungept.org/details.php?id=197681&uploaded=1", "https://pt.xingyungept.org/details.php?id=197681"},
		{"https://pt.xingyungept.org/details.php?id=197681", "https://pt.xingyungept.org/details.php?id=197681"},
		{"  HTTPS://PT.XingYunGept.org/details.php?id=197681&uploaded=1#top ", "https://pt.xingyungept.org/details.php?id=197681"},
		{"https://pt.example.org/details.php?id=1&uploaded=1&foo=bar", "https://pt.example.org/details.php?foo=bar&id=1"},
		{"https://pt.example.org/", "https://pt.example.org"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeTargetLink(tc.raw); got != tc.want {
			t.Errorf("NormalizeTargetLink(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestDedupeKeyMatchesEquivalentLinks(t *testing.T) {
	a := DedupeKey("89823", "https://pt.example.org/details.php?id=1&uploaded=1")
	b := DedupeKey("89823", "https://pt.example.org/details.php?id=1")
	if a == "" || a != b {
		t.Fatalf("同一目标链接带不带 uploaded 应得到相同去重键: a=%q b=%q", a, b)
	}
	if other := DedupeKey("89824", "https://pt.example.org/details.php?id=1"); other == a {
		t.Fatalf("不同种子ID不应得到相同去重键")
	}
	if other := DedupeKey("89823", "https://pt.example.org/details.php?id=2"); other == a {
		t.Fatalf("不同目标链接不应得到相同去重键")
	}
	if empty := DedupeKey("", "https://pt.example.org/details.php?id=1"); empty != "" {
		t.Fatalf("缺少种子ID应返回空键，实际 %q", empty)
	}
}

func TestApplyLinksSkipsExistingRecords(t *testing.T) {
	rows := []LinkRow{
		{Row: 2, TorrentURL: "https://pt.novahd.top/details.php?id=89823", TorrentName: "A", TargetURL: "https://pt.example.org/details.php?id=1&uploaded=1"},
		{Row: 3, TorrentURL: "https://pt.novahd.top/details.php?id=81008", TorrentName: "B", TargetURL: "https://pt.example.org/details.php?id=2"},
	}
	existing := map[string]string{
		DedupeKey("89823", "https://pt.example.org/details.php?id=1"): "2026-12-23 20:00:00",
		DedupeKey("81008", "https://pt.example.org/details.php?id=2"): "2026-12-23 20:01:00",
	}
	report := ApplyLinks(context.Background(), DefaultBaseURL, "cookie=1", rows, existing)
	if report.Total != 2 || report.Skipped != 2 || report.Success != 0 || report.Failed != 0 {
		t.Fatalf("应全部跳过且不发请求，实际 %+v", report)
	}
	if len(report.Items) != 2 || !report.Items[0].Skipped || report.Items[0].Success {
		t.Fatalf("第一行应标记为跳过: %+v", report.Items[0])
	}
	if report.Items[0].Message == "" {
		t.Fatalf("跳过行应带说明文案")
	}
}
