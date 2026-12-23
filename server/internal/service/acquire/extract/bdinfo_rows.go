package extract

import "regexp"

// reBDInfoGluedRowStart 匹配被粘到上一行末尾的 BDInfo 表格行首（编码/类型列）。
//
// 背景：部分源站贴出的 BDInfo 文本会丢掉行尾换行，上一行的 Description 列
// 直接和下一行的首列粘在同一行，例如：
//
//	... 24-bit)DTS Audio                       Chinese           768 kbps ...
//	... 2015 CaptionsPresentation Graphics           Chinese         29.64 kbps ...
//
// 表格按行解析时第二列仍取到上一行的语言（Tamil / English），被粘连的那条
// 中文音轨/字幕行会整行丢失：音轨语种漏判成无国语，进而被 reconcile 剔掉源站标签。
//
// 只用「紧贴前一非空白字符 + 已知首列名」判定，不会误伤 Description 里以空格
// 分隔的普通文字（如 `... DTS Audio` 前后有空格的描述文本）。
var reBDInfoGluedRowStart = regexp.MustCompile(`(?i)([^\s])((?:DTS-HD Master Audio|DTS-HD High-Res Audio|DTS-HD High Resolution Audio|Dolby Digital Plus Audio|Dolby Digital Audio|Dolby TrueHD Audio|Dolby Atmos Audio|DTS Audio|LPCM Audio|PCM Audio|MPEG Audio|FLAC Audio|Presentation Graphics)\b)`)

// NormalizeBDInfoGluedRows 在丢失换行、被粘到上一行末尾的 BDInfo 表格行前补回换行。
// 参数/返回：text 为 BDInfo 原文（任意换行风格）；返回补齐行分隔后的文本。
// 失败场景：文本为空或不存在粘连行时原样返回。
// 副作用：无。
func NormalizeBDInfoGluedRows(text string) string {
	if text == "" {
		return text
	}
	return reBDInfoGluedRowStart.ReplaceAllString(text, "$1\n$2")
}
