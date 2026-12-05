package repository

import (
	"regexp"
	"strings"
)

// queueFailureReasonLimit 限制「失败原因」列的展示长度（按字符数），更长的部分由前端 tooltip 承载。
const queueFailureReasonLimit = 240

// reQueueFailureHTMLTag 用于剥掉 last_error 里残留的 HTML 标签。
// 历史记录可能把整页站点响应摘要写进 last_error，直接展示会挤爆表格。
var reQueueFailureHTMLTag = regexp.MustCompile(`(?is)<[^>]+>`)

// queueFailureReasonPrefixes 为「标记之后才是原因」的分隔语，按由具体到笼统排列。
// 发布链路的 last_error 是「前缀 + 站点提示」拼接而成，逐层剥离才能拿到站点原话。
var queueFailureReasonPrefixes = []string{
	"站点拒绝上传:", "站点拒绝上传：",
	"上传被拒:", "上传被拒：",
	"站点错误提示:", "站点错误提示：",
	"发布结果：", "发布结果:",
	"尝试结论:", "尝试结论：",
}

// queueFailureTailMarkers 为无前缀命中时仍可从中间截取的失败标记，覆盖「发布到 X 失败: <原因>」形态。
var queueFailureTailMarkers = []string{
	"上传失败: ", "上传失败：",
	"站点响应摘要: ", "站点响应摘要：",
}

// deriveQueueFailureReason 从 last_error 中抽出可直接展示的失败原因。
// 参数/返回：lastError 为任务最近一次失败的原始文本（可能含整段发布日志甚至 HTML）；
// 返回适合表格展示的一句话原因，取不到有效内容时返回空串。
// 失败场景：无失败场景。
// 副作用：无。
func deriveQueueFailureReason(lastError string) string {
	text := strings.TrimSpace(lastError)
	if text == "" {
		return ""
	}

	// 「超过最大重试次数(3): …」是重试机制的描述，对排查没有信息量，先剥掉。
	if strings.HasPrefix(text, "超过最大重试次数(") {
		if idx := strings.Index(text, "):"); idx >= 0 {
			text = text[idx+2:]
		}
	}

	// 逐层剥离已知前缀（如「站点错误提示: 上传被拒: 原因」需要剥两次）。
	trimmed := strings.TrimSpace(text)
	for round := 0; round < 3; round++ {
		matched := false
		for _, prefix := range queueFailureReasonPrefixes {
			idx := strings.Index(trimmed, prefix)
			if idx < 0 {
				continue
			}
			trimmed = strings.TrimSpace(trimmed[idx+len(prefix):])
			matched = true
			break
		}
		if !matched {
			break
		}
	}

	// 仍无前缀命中时，从「上传失败: 原因」这类片段中间截取。
	if containsAnyQueueMarker(trimmed, queueFailureReasonPrefixes) == false {
		for _, marker := range queueFailureTailMarkers {
			if idx := strings.Index(trimmed, marker); idx >= 0 {
				trimmed = strings.TrimSpace(trimmed[idx+len(marker):])
				break
			}
		}
	}

	return cleanQueueFailureReason(trimmed)
}

// containsAnyQueueMarker 判断文本是否已含原因前缀标记，避免二次截取把正文吃掉。
func containsAnyQueueMarker(text string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// cleanQueueFailureReason 归一空白、剥掉 HTML 标签与首尾标点，并按展示上限截断。
func cleanQueueFailureReason(text string) string {
	line := strings.TrimSpace(text)
	if cut := strings.IndexByte(line, '\n'); cut >= 0 {
		line = line[:cut]
	}
	line = reQueueFailureHTMLTag.ReplaceAllString(line, " ")
	line = strings.Join(strings.Fields(line), " ")
	// 只清掉拼接产生的分隔符，中文句号等正常标点保留，读起来才像站点原话。
	line = strings.Trim(line, "-—:：,， ")
	if line == "" {
		return ""
	}
	runes := []rune(line)
	if len(runes) > queueFailureReasonLimit {
		return strings.TrimSpace(string(runes[:queueFailureReasonLimit])) + "…"
	}
	return line
}
