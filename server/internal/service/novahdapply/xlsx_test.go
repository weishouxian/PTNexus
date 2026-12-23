package novahdapply

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestBuildTemplateAndParseHeader(t *testing.T) {
	data, err := BuildTemplateXLSX()
	if err != nil {
		t.Fatalf("BuildTemplateXLSX: %v", err)
	}
	rows, err := ParseLinksXLSX(data)
	if err != nil {
		t.Fatalf("ParseLinksXLSX: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("模板应只有表头，实际解析出 %d 行", len(rows))
	}
}

func TestParseLinksXLSXWithSharedStrings(t *testing.T) {
	xlsx := buildTestXLSX(t,
		[]string{"种子地址", "种子名称", "目标站地址"},
		[]string{"https://pt.novahd.top/details.php?id=89823", "He Zhong Zhi Hai 2024", "https://pt.example.org/details.php?id=1&uploaded=1"},
		[]string{"", "", ""},
		[]string{"https://pt.novahd.top/details.php?id=81008", "", "https://pt.example.org/details.php?id=2"},
	)
	rows, err := ParseLinksXLSX(xlsx)
	if err != nil {
		t.Fatalf("ParseLinksXLSX: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("期望 2 行数据，实际 %d 行: %+v", len(rows), rows)
	}
	if rows[0].Row != 2 || rows[0].TorrentURL != "https://pt.novahd.top/details.php?id=89823" || rows[0].TorrentName != "He Zhong Zhi Hai 2024" ||
		rows[0].TargetURL != "https://pt.example.org/details.php?id=1&uploaded=1" {
		t.Fatalf("第一行解析错误: %+v", rows[0])
	}
	if rows[1].Row != 4 || rows[1].TorrentURL != "https://pt.novahd.top/details.php?id=81008" || rows[1].TargetURL != "https://pt.example.org/details.php?id=2" {
		t.Fatalf("第二行解析错误: %+v", rows[1])
	}
}

func TestParseLinksXLSXLegacyIDHeader(t *testing.T) {
	xlsx := buildTestXLSX(t,
		[]string{"种子ID", "种子名称", "目标站地址"},
		[]string{"89823", "Legacy", "https://pt.example.org/details.php?id=1"},
	)
	rows, err := ParseLinksXLSX(xlsx)
	if err != nil {
		t.Fatalf("ParseLinksXLSX: %v", err)
	}
	if len(rows) != 1 || rows[0].TorrentURL != "89823" {
		t.Fatalf("旧模板兼容解析错误: %+v", rows)
	}
	if id := ExtractTorrentID(rows[0].TorrentURL); id != "89823" {
		t.Fatalf("纯数字 ID 应原样识别，实际 %q", id)
	}
}

func TestExtractTorrentID(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://pt.novahd.top/details.php?id=89823", "89823"},
		{"https://pt.novahd.top/details.php?id=89823&uploaded=1", "89823"},
		{"https://pt.novahd.top/download.php?id=81008", "81008"},
		{"https://pt.novahd.top/torrents.php?id=123", "123"},
		{"https://pt.novahd.top/torrents/456", "456"},
		{"https://pt.novahd.top/detail/789/", "789"},
		{"https://pt.novahd.top/t/321/", "321"},
		{" 89823 ", "89823"},
		{"https://pt.novahd.top/details.php?id=0", ""},
		{"https://pt.novahd.top/index.php", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ExtractTorrentID(tc.raw); got != tc.want {
			t.Errorf("ExtractTorrentID(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestValidateLinkRowByTorrentURL(t *testing.T) {
	base := ApplyResult{
		TorrentURL: "https://pt.novahd.top/details.php?id=89823",
		TorrentID:  ExtractTorrentID("https://pt.novahd.top/details.php?id=89823"),
		TargetURL:  "https://pt.xingyungept.org/details.php?id=197681&uploaded=1",
	}
	if reason := validateLinkRow(base); reason != "" {
		t.Fatalf("有效行不应报错: %s", reason)
	}
	invalid := base
	invalid.TorrentURL = ""
	invalid.TorrentID = ""
	if reason := validateLinkRow(invalid); reason != "种子地址不能为空" {
		t.Fatalf("空种子地址提示不符: %q", reason)
	}
	unrecognized := base
	unrecognized.TorrentURL = "https://pt.novahd.top/index.php"
	unrecognized.TorrentID = ExtractTorrentID(unrecognized.TorrentURL)
	if reason := validateLinkRow(unrecognized); reason == "" {
		t.Fatalf("无法识别 ID 的种子地址应报错")
	}
}

func buildTestXLSX(t *testing.T, rows ...[]string) []byte {
	t.Helper()
	shared := []string{}
	index := map[string]int{}
	addShared := func(value string) int {
		if idx, ok := index[value]; ok {
			return idx
		}
		index[value] = len(shared)
		shared = append(shared, value)
		return index[value]
	}
	var sheet bytes.Buffer
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for rIdx, row := range rows {
		sheet.WriteString(`<row r="`)
		sheet.WriteString(itoa(rIdx + 1))
		sheet.WriteString(`">`)
		for cIdx, cell := range row {
			if cell == "" {
				continue
			}
			col := string(rune('A' + cIdx))
			sheet.WriteString(`<c r="`)
			sheet.WriteString(col)
			sheet.WriteString(itoa(rIdx + 1))
			sheet.WriteString(`" t="s"><v>`)
			sheet.WriteString(itoa(addShared(cell)))
			sheet.WriteString(`</v></c>`)
		}
		sheet.WriteString(`</row>`)
	}
	sheet.WriteString(`</sheetData></worksheet>`)

	var sst bytes.Buffer
	sst.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	for _, value := range shared {
		sst.WriteString(`<si><t>`)
		sst.WriteString(escapeXML(value))
		sst.WriteString(`</t></si>`)
	}
	sst.WriteString(`</sst>`)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	write("xl/sharedStrings.xml", sst.String())
	write("xl/worksheets/sheet1.xml", sheet.String())
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
