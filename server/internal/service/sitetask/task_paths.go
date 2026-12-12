package sitetask

import "strings"

// 本文件维护「站点 → 任务页路径」的例外清单。
//
// 绝大多数 NexusPHP 站点的任务页是 /task.php（部分皮肤叫 /tasks.php），
// 但少数站点把任务页做成了别的入口，用标准路径去抓只会拿到 404，
// 结果就是「站点任务」里永远显示没有任务、也建不了计划。
//
// 这里只登记「路径不在标准候选里」的站点：标准路径仍然会被尝试（站点改回标准页时不用改代码），
// 只是站点专属路径排在前面，避免标准路径返回一张空页面把真正的任务页挡在后面。
//
// 站点代码必须与站点管理里的 site 字段一致（统一小写）。

// siteTaskPaths 是站点代码（小写）到任务页路径的映射（按顺序尝试）。
var siteTaskPaths = map[string][]string{
	// 彩虹岛（CHDBits, ptchdbits.co）：任务页是 selfassess.php（自我考核 / 任务领取）。
	"chdbits": {"/selfassess.php"},
}

// taskPathCandidatesFor 返回某个站点的任务页候选路径。
// 参数/返回：siteCode 为站点代码；返回候选路径切片（站点专属路径在前，标准路径兜底）。
// 失败场景：无（站点未登记时返回标准候选）。
// 副作用：无。
func taskPathCandidatesFor(siteCode string) []string {
	extra := siteTaskPaths[strings.ToLower(strings.TrimSpace(siteCode))]
	if len(extra) == 0 {
		return taskPathCandidates
	}
	merged := make([]string, 0, len(extra)+len(taskPathCandidates))
	seen := make(map[string]struct{}, len(extra)+len(taskPathCandidates))
	for _, path := range append(append([]string{}, extra...), taskPathCandidates...) {
		if path == "" {
			continue
		}
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		merged = append(merged, path)
	}
	return merged
}

// defaultTaskPathFor 返回站点在「还没抓到过任务页」时应当展示的首个路径。
// 参数/返回：siteCode 为站点代码；返回形如 /task.php 的路径。
// 失败场景：无。
// 副作用：无。
//
// 用途：站点任务列表在首次执行前没有落库的 task_path，前端「打开任务页」的链接
// 会回落到 /task.php；对彩虹岛这类非标准路径的站点，点开就是 404。
func defaultTaskPathFor(siteCode string) string {
	if candidates := taskPathCandidatesFor(siteCode); len(candidates) > 0 {
		return candidates[0]
	}
	return defaultTaskPath
}
