package extract

import (
	"regexp"
	"strings"
)

var (
	reDescriptionSourceLine  = regexp.MustCompile(`(?im)^[◎❁]\s*产\s*地\s*[:：]?\s*(.+?)(?:\r?\n|$)`)
	reDescriptionCountryLine = regexp.MustCompile(`(?im)^[◎❁]\s*(?:国\s*家|地\s*区)\s*[:：]?\s*(.+?)(?:\r?\n|$)`)
	reRegionSourceLine       = regexp.MustCompile(`(?im)^\s*(?:制片国家/地区|制片國家/地區)\s*[:：]\s*(.+?)(?:\r?\n|$)`)
	// reMarkupSourceLine 匹配「标记包裹」的产地写法：`[b]产地[/b]中国大陆`、`【产地】中国大陆`。
	//
	// 背景：NovaHD 一类的源站正文把字段塞在一行里，形如
	// `◎首　播 2026(中国大陆) [b]片名[/b]庶女 [b]产地[/b]中国大陆 [b]类别[/b]爱情 / 古装`。
	// 上面的行首正则只认 `◎产地`/`◎国家`/`◎地区`，对这种内嵌写法一律不命中，
	// 导致产地恒为 source.other，「华语片补国语/中字」的兜底随之失效（2026-12-07 实测 230072）。
	// 取值到下一个 BBCode 标记或行尾为止，避免把后面 `[b]类别[/b]` 的内容也吞进来。
	reMarkupSourceLine = regexp.MustCompile(`(?i)(?:\[b\]|【)\s*产\s*地\s*(?:\[/b\]|】)\s*[:：]?\s*([^\[\r\n【】]+)`)
)

// InferSourceFromDescription 从简介文本中提取“产地/制片国家/地区”并映射为标准 source.* 键。
// 参数/返回：description 为声明与正文拼接文本；成功返回 source.china/source.japan 等；未命中或无法识别返回空字符串。
// 失败场景：description 为空或不存在产地行时返回空字符串。
// 副作用：无。
func InferSourceFromDescription(description string) string {
	text := strings.TrimSpace(description)
	if text == "" {
		return ""
	}

	// 兼容“◎产　　地　日本”里的全角空格（U+3000）。
	normalized := strings.ReplaceAll(text, "\u3000", " ")

	sourceText := ""
	if matches := reDescriptionSourceLine.FindStringSubmatch(normalized); len(matches) >= 2 {
		sourceText = strings.TrimSpace(matches[1])
	} else if matches := reDescriptionCountryLine.FindStringSubmatch(normalized); len(matches) >= 2 {
		sourceText = strings.TrimSpace(matches[1])
	} else if matches := reRegionSourceLine.FindStringSubmatch(normalized); len(matches) >= 2 {
		sourceText = strings.TrimSpace(matches[1])
	} else if matches := reMarkupSourceLine.FindStringSubmatch(normalized); len(matches) >= 2 {
		// 内嵌标记写法（`[b]产地[/b]中国大陆`）只在标准行式全落空时才取，
		// 避免与正文里其它出现「产地」字样的句子抢优先级。
		sourceText = strings.TrimSpace(matches[1])
	}
	if sourceText == "" {
		return ""
	}

	// 常见形式：日本 / 韩国、美国, 英国、China/Hong Kong 等。
	// 归一口径统一在 sourceKeyAliasGroups（见 source_key.go），此处不再单独维护分支。
	return NormalizeSourceKeyFromText(sourceText)
}
