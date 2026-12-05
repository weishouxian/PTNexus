package extract

import (
	"regexp"
	"strings"
)

// rePlayletTypeText 识别「短剧」写法：短剧 / 微短剧 / ShortDrama / Short Play / Playlet / Micro Drama。
// 站点类型与标签里都会出现这些写法（如 agsv 的「Playlet（短剧）」、hhanclub 的「短剧」、
// hdsky 的「Shortplay/短剧」），统一由这一处判定，避免各站点各写一份正则。
var rePlayletTypeText = regexp.MustCompile(`(?i)短剧|short[\s_\-/]*drama|short[\s_\-/]*play|playlet|micro[\s_\-/]*drama`)

// IsPlayletTypeText 判断类型或标签文本是否表示「短剧」。
// 参数/返回：value 为源站类型原文或标签文本；命中短剧写法返回 true。
// 失败场景：空串返回 false。
// 副作用：无。
func IsPlayletTypeText(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	return rePlayletTypeText.MatchString(trimmed)
}
