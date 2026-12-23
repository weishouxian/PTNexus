// Package novahdapply 负责 NovaHD 外转链接批量登记：解析 Excel 模板并逐条调用站点 trainee-apply.php。
package novahdapply

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// LinkRow 表示 Excel 模板里的一行外转登记数据。
type LinkRow struct {
	// Row 为 Excel 行号（从 1 开始，便于前端定位问题行）。
	Row         int    `json:"row"`
	TorrentURL  string `json:"torrent_url"`
	TorrentName string `json:"torrent_name"`
	TargetURL   string `json:"target_link"`
}

// 模板表头（顺序即模板列顺序）。
var templateHeaders = []string{"种子地址", "种子名称", "目标站地址"}

// BuildTemplateXLSX 生成导入模板（最小可用 xlsx，无第三方依赖）。
// 参数/返回：返回 xlsx 文件字节；失败时返回错误。
// 失败场景：zip 写入失败（极少数）。
// 副作用：无。
func BuildTemplateXLSX() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := []struct {
		name string
		body string
	}{
		{
			name: "[Content_Types].xml",
			body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>
</Types>`,
		},
		{
			name: "_rels/.rels",
			body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`,
		},
		{
			name: "xl/workbook.xml",
			body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="外转链接" sheetId="1" r:id="rId1"/></sheets>
</workbook>`,
		},
		{
			name: "xl/_rels/workbook.xml.rels",
			body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`,
		},
		{
			name: "xl/styles.xml",
			body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts>
<fills count="1"><fill><patternFill patternType="none"/></fill></fills>
<borders count="1"><border/></borders>
<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>
<cellXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/></cellXfs>
</styleSheet>`,
		},
		{
			name: "xl/worksheets/sheet1.xml",
			body: buildTemplateSheetXML(),
		},
	}

	for _, file := range files {
		writer, err := zw.Create(file.name)
		if err != nil {
			return nil, err
		}
		if _, err := writer.Write([]byte(file.body)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildTemplateSheetXML 生成模板第一行（表头）的 sheet XML。
func buildTemplateSheetXML() string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sb.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1">`)
	for idx, header := range templateHeaders {
		col := string(rune('A' + idx))
		sb.WriteString(fmt.Sprintf(`<c r="%s1" t="inlineStr"><is><t>%s</t></is></c>`, col, escapeXML(header)))
	}
	sb.WriteString(`</row></sheetData></worksheet>`)
	return sb.String()
}

func escapeXML(text string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(text))
	return buf.String()
}

// ParseLinksXLSX 解析导入的 xlsx 文件，返回去空行后的数据行。
// 参数/返回：data 为 xlsx 字节；返回按行号升序的 LinkRow（不在此处做业务校验）。
// 失败场景：非 xlsx、文件损坏或缺少工作表时返回错误。
// 副作用：无。
func ParseLinksXLSX(data []byte) ([]LinkRow, error) {
	if len(data) == 0 {
		return nil, errors.New("文件为空")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errors.New("不是有效的 Excel(.xlsx) 文件")
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/")] = f
	}
	sharedStrings, _ := readXLSXSharedStrings(entries)
	sheetFile, err := pickXLSXSheet(entries)
	if err != nil {
		return nil, err
	}
	sheetXML, err := readZipText(sheetFile)
	if err != nil {
		return nil, err
	}
	var sheet sheetDocument
	if err := xml.Unmarshal([]byte(sheetXML), &sheet); err != nil {
		return nil, fmt.Errorf("解析工作表失败: %w", err)
	}

	type rawRow struct {
		rowNumber int
		cells     []string
	}
	rawRows := make([]rawRow, 0, len(sheet.SheetData.Rows))
	for idx, row := range sheet.SheetData.Rows {
		cells := make([]string, 0, len(row.Cells))
		for cellIdx, cell := range row.Cells {
			col := cellColumnIndex(cell.Ref)
			if col < 0 {
				col = cellIdx
			}
			for len(cells) <= col {
				cells = append(cells, "")
			}
			cells[col] = resolveCellText(cell, sharedStrings)
		}
		if !hasNonEmptyCell(cells) {
			continue
		}
		rowNumber := row.Number
		if rowNumber <= 0 {
			rowNumber = idx + 1
		}
		rawRows = append(rawRows, rawRow{rowNumber: rowNumber, cells: cells})
	}
	if len(rawRows) == 0 {
		return nil, nil
	}

	urlCol, nameCol, targetCol := 0, 1, 2
	startIdx := 0
	if idx, ok := detectHeaderRow(rawRows[0].cells); ok {
		urlCol, nameCol, targetCol = idx[0], idx[1], idx[2]
		startIdx = 1
	}

	rows := make([]LinkRow, 0, len(rawRows)-startIdx)
	for _, raw := range rawRows[startIdx:] {
		cellAt := func(i int) string {
			if i < 0 || i >= len(raw.cells) {
				return ""
			}
			return strings.TrimSpace(raw.cells[i])
		}
		row := LinkRow{
			Row:         raw.rowNumber,
			TorrentURL:  cellAt(urlCol),
			TorrentName: cellAt(nameCol),
			TargetURL:   cellAt(targetCol),
		}
		if row.TorrentURL == "" && row.TorrentName == "" && row.TargetURL == "" {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// detectHeaderRow 识别首行是否为表头，返回 [种子地址列, 种子名称列, 目标站地址列] 索引。
func detectHeaderRow(cells []string) ([3]int, bool) {
	result := [3]int{0, 1, 2}
	found := [3]bool{}
	for col, raw := range cells {
		key := normalizeHeader(raw)
		if key == "" {
			continue
		}
		switch {
		case (isHeaderTorrentURL(key) || isHeaderID(key)) && !found[0]:
			result[0] = col
			found[0] = true
		case isHeaderName(key) && !found[1]:
			result[1] = col
			found[1] = true
		case isHeaderURL(key) && !found[2]:
			result[2] = col
			found[2] = true
		}
	}
	if found[0] && found[2] {
		return result, true
	}
	if found[0] || found[1] || found[2] {
		return result, true
	}
	return result, false
}

func normalizeHeader(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	replacer := strings.NewReplacer(" ", "", "\t", "", "\n", "", "_", "", "-", "", "（", "(", "）", ")")
	return replacer.Replace(trimmed)
}

// isHeaderTorrentURL 判断表头是否为「种子地址」列；兼容旧模板的「种子ID」列（纯数字也能识别）。
func isHeaderTorrentURL(key string) bool {
	switch key {
	case "种子地址", "源站地址", "种子链接", "源站链接", "种子url", "源站url", "torrenturl", "torrentlink", "sourceurl", "sourcelink":
		return true
	}
	return false
}

func isHeaderID(key string) bool {
	switch key {
	case "种子id", "种子编号", "torrentid", "tid", "id":
		return true
	}
	return false
}

func isHeaderName(key string) bool {
	switch key {
	case "种子名称", "种子名", "名称", "标题", "torrentname", "name", "title":
		return true
	}
	return false
}

func isHeaderURL(key string) bool {
	switch key {
	case "目标站地址", "目标地址", "外站链接", "外转链接", "目标链接", "targetlink", "targeturl", "target", "链接", "url", "地址":
		return true
	}
	return false
}

func hasNonEmptyCell(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(cell) != "" {
			return true
		}
	}
	return false
}

// --- 以下为最小 xlsx 读取实现（sharedStrings + inlineStr + 普通值） ---

type sheetDocument struct {
	SheetData struct {
		Rows []sheetRow `xml:"row"`
	} `xml:"sheetData"`
}

type sheetRow struct {
	Number int         `xml:"r,attr"`
	Cells  []sheetCell `xml:"c"`
}

type sheetCell struct {
	Ref          string `xml:"r,attr"`
	Type         string `xml:"t,attr"`
	Value        string `xml:"v"`
	InlineString struct {
		Text string `xml:"t"`
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	} `xml:"is"`
}

type sharedStringsDocument struct {
	Items []struct {
		Text string `xml:"t"`
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	} `xml:"si"`
}

func resolveCellText(cell sheetCell, sharedStrings []string) string {
	switch strings.ToLower(strings.TrimSpace(cell.Type)) {
	case "s":
		idx, err := strconv.Atoi(strings.TrimSpace(cell.Value))
		if err == nil && idx >= 0 && idx < len(sharedStrings) {
			return sharedStrings[idx]
		}
		return ""
	case "inlinestr":
		text := cell.InlineString.Text
		if text == "" {
			var sb strings.Builder
			for _, run := range cell.InlineString.Runs {
				sb.WriteString(run.Text)
			}
			text = sb.String()
		}
		return text
	case "str", "b", "e":
		return cell.Value
	case "", "n":
		return cell.Value
	default:
		return cell.Value
	}
}

func cellColumnIndex(ref string) int {
	letters := strings.TrimSpace(ref)
	end := 0
	for end < len(letters) && ((letters[end] >= 'A' && letters[end] <= 'Z') || (letters[end] >= 'a' && letters[end] <= 'z')) {
		end++
	}
	if end == 0 {
		return -1
	}
	col := 0
	for i := 0; i < end; i++ {
		ch := letters[i]
		if ch >= 'a' && ch <= 'z' {
			ch = ch - 'a' + 'A'
		}
		col = col*26 + int(ch-'A'+1)
	}
	return col - 1
}

func readXLSXSharedStrings(entries map[string]*zip.File) ([]string, error) {
	file, ok := entries["xl/sharedStrings.xml"]
	if !ok {
		return nil, nil
	}
	text, err := readZipText(file)
	if err != nil {
		return nil, err
	}
	var doc sharedStringsDocument
	if err := xml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	result := make([]string, 0, len(doc.Items))
	for _, item := range doc.Items {
		value := item.Text
		if value == "" && len(item.Runs) > 0 {
			var sb strings.Builder
			for _, run := range item.Runs {
				sb.WriteString(run.Text)
			}
			value = sb.String()
		}
		result = append(result, value)
	}
	return result, nil
}

func pickXLSXSheet(entries map[string]*zip.File) (*zip.File, error) {
	if file, ok := entries["xl/worksheets/sheet1.xml"]; ok {
		return file, nil
	}
	names := make([]string, 0)
	for name := range entries {
		if strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml") {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("Excel 文件中没有工作表")
	}
	sort.Strings(names)
	return entries[names[0]], nil
}

func readZipText(file *zip.File) (string, error) {
	reader, err := file.Open()
	if err != nil {
		return "", err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, 20*1024*1024))
	if err != nil {
		return "", err
	}
	return string(data), nil
}
