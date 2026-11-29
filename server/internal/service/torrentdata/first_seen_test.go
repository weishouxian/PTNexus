package torrentdata

import "testing"

// TestTorrentTimeValueHandlesBothFormats 校验「添加时间」两种库内格式解析成同一时刻。
// 背景：MySQL parseTime=True 读出 RFC3339（带 T 和偏移），SQLite 是空格格式，
// 直接按字符串比较会把同一天的时间排乱。
func TestTorrentTimeValueHandlesBothFormats(t *testing.T) {
	mysqlValue := torrentTimeValue("2026-11-29T09:30:00+08:00")
	sqliteValue := torrentTimeValue("2026-11-29 09:30:00")
	if mysqlValue == 0 || sqliteValue == 0 {
		t.Fatalf("两种格式都应解析成功 mysql=%d sqlite=%d", mysqlValue, sqliteValue)
	}
	if mysqlValue != sqliteValue {
		t.Fatalf("同一时刻解析结果应一致 mysql=%d sqlite=%d", mysqlValue, sqliteValue)
	}
	if got := torrentTimeValue(""); got != 0 {
		t.Fatalf("空串应返回 0 实际=%d", got)
	}
}

// TestNormalizeTorrentTime 校验对外输出的时间格式统一为 YYYY-MM-DD HH:mm:ss。
func TestNormalizeTorrentTime(t *testing.T) {
	if got := normalizeTorrentTime("2026-11-29T09:30:00+08:00"); got != "2026-11-29 09:30:00" {
		t.Fatalf("RFC3339 归一化不符 实际=%s", got)
	}
	if got := normalizeTorrentTime("2026-11-29 09:30:00"); got != "2026-11-29 09:30:00" {
		t.Fatalf("空格格式应原样保留 实际=%s", got)
	}
	if got := normalizeTorrentTime(""); got != "" {
		t.Fatalf("空串应返回空串 实际=%q", got)
	}
}

// TestSortDataByFirstSeen 校验按「添加时间」排序：降序最新在前，空值排最后。
func TestSortDataByFirstSeen(t *testing.T) {
	service := &TorrentDataService{}
	data := []map[string]any{
		{"name": "old", "size": int64(100), "first_seen": "2026-11-20 10:00:00"},
		{"name": "empty", "size": int64(50), "first_seen": ""},
		{"name": "new", "size": int64(200), "first_seen": "2026-11-29T09:00:00+08:00"},
	}

	service.sortData(data, "first_seen", "descending")
	order := []string{data[0]["name"].(string), data[1]["name"].(string), data[2]["name"].(string)}
	want := []string{"new", "old", "empty"}
	for index := range want {
		if order[index] != want[index] {
			t.Fatalf("降序排序不符 期望=%v 实际=%v", want, order)
		}
	}

	service.sortData(data, "first_seen", "ascending")
	order = []string{data[0]["name"].(string), data[1]["name"].(string), data[2]["name"].(string)}
	want = []string{"empty", "old", "new"}
	for index := range want {
		if order[index] != want[index] {
			t.Fatalf("升序排序不符 期望=%v 实际=%v", want, order)
		}
	}
}
