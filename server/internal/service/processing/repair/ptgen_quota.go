package repair

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// 本文件给「有套餐额度的第三方 PTGen 节点」加本地频次限制。
//
// 为什么要本地限流：豆影（doubaninfo.com）免费版每天只给 200 次，
// 超额后站点直接报错；自动发种一轮遇到几十条资源时很容易打爆，
// 打爆之后当天就再也查不到豆瓣信息。与其让站点拒绝，不如自己先数着，
// 到点就跳过这个节点、继续用下一个候选（用户口径：「超过限制换一个 ptgen」）。
//
// 口径：
//   - 每分钟 10 次、每天 200 次（用户指定）；
//   - 分钟窗口是滑动的（最近 60 秒内已用次数），避免固定窗口在边界处放过 20 次；
//   - 天窗口按北京时间自然日重置（站点额度就是这个口径）。
//
// 计数只在进程内保存：重启后清零属于可接受的取舍 —— 站点侧仍然会兜底拒绝，
// 失败后同样会切到下一个候选，不会把整条流程卡死。

// ptgenQuotaRule 描述一个节点的额度。
type ptgenQuotaRule struct {
	PerMinute int
	PerDay    int
}

// ptgenQuotaRules 是需要本地限流的节点（键为 PTGen 节点 ID，小写）。
// 新增受限节点：在这里补一行即可；数值改成 0 表示该维度不限。
var ptgenQuotaRules = map[string]ptgenQuotaRule{
	"doubaninfo": {PerMinute: 10, PerDay: 200},
}

// ptgenQuotaMinuteWindow 是分钟窗口的滑动长度。
const ptgenQuotaMinuteWindow = time.Minute

// ptgenQuotaLocation 固定东八区：站点额度按北京时间自然日刷新。
var ptgenQuotaLocation = time.FixedZone("CST", 8*60*60)

// ptgenQuotaState 是单个节点的窗口状态。
type ptgenQuotaState struct {
	recent   []time.Time // 最近一分钟内已放行的时间戳（最多 PerMinute 个）
	day      string      // 当前统计的自然日（北京时间，2006-01-02）
	dayCount int         // 当日已放行次数
}

var (
	ptgenQuotaMu     sync.Mutex
	ptgenQuotaStates = map[string]*ptgenQuotaState{}
)

// ptgenQuotaTake 尝试占用一次配额。
// 参数/返回：nodeID 为 PTGen 节点 ID；now 为当前时间（便于测试注入）；
// 返回 ok 表示这次可以请求，reason 是拒绝原因（ok=true 时为空）。
// 失败场景：无（nodeID 无规则时直接放行）。
// 副作用：占用成功时把时间戳计入分钟/天窗口。
func ptgenQuotaTake(nodeID string, now time.Time) (bool, string) {
	id := strings.ToLower(strings.TrimSpace(nodeID))
	rule, exists := ptgenQuotaRules[id]
	if !exists || (rule.PerMinute <= 0 && rule.PerDay <= 0) {
		return true, ""
	}

	ptgenQuotaMu.Lock()
	defer ptgenQuotaMu.Unlock()

	state := ptgenQuotaStates[id]
	if state == nil {
		state = &ptgenQuotaState{}
		ptgenQuotaStates[id] = state
	}

	// 天窗口：跨自然日就清零（时间戳列表顺带丢掉，那是上一天的东西）。
	day := now.In(ptgenQuotaLocation).Format("2006-01-02")
	if state.day != day {
		state.day = day
		state.dayCount = 0
		state.recent = state.recent[:0]
	}

	// 分钟窗口：只保留最近 60 秒的放行记录。
	cutoff := now.Add(-ptgenQuotaMinuteWindow)
	kept := state.recent[:0]
	for _, stamp := range state.recent {
		if stamp.After(cutoff) {
			kept = append(kept, stamp)
		}
	}
	state.recent = kept

	if rule.PerMinute > 0 && len(state.recent) >= rule.PerMinute {
		return false, fmt.Sprintf("本地限频：每分钟最多 %d 次", rule.PerMinute)
	}
	if rule.PerDay > 0 && state.dayCount >= rule.PerDay {
		return false, fmt.Sprintf("本地限频：每天最多 %d 次", rule.PerDay)
	}

	state.recent = append(state.recent, now)
	state.dayCount++
	return true, ""
}

// ptgenQuotaUsage 返回节点当前的已用次数（分钟/天），仅用于日志与排查。
// 参数/返回：nodeID 为节点 ID，now 为当前时间；无规则的节点返回 0,0。
// 失败场景：无。
// 副作用：无（只读，不清理窗口）。
func ptgenQuotaUsage(nodeID string, now time.Time) (int, int) {
	id := strings.ToLower(strings.TrimSpace(nodeID))
	if _, exists := ptgenQuotaRules[id]; !exists {
		return 0, 0
	}
	ptgenQuotaMu.Lock()
	defer ptgenQuotaMu.Unlock()
	state := ptgenQuotaStates[id]
	if state == nil {
		return 0, 0
	}
	cutoff := now.Add(-ptgenQuotaMinuteWindow)
	used := 0
	for _, stamp := range state.recent {
		if stamp.After(cutoff) {
			used++
		}
	}
	day := now.In(ptgenQuotaLocation).Format("2006-01-02")
	if state.day != day {
		return used, 0
	}
	return used, state.dayCount
}

// resetPTGenQuotaForTest 清空全部计数（单测专用，避免用例之间互相影响）。
func resetPTGenQuotaForTest() {
	ptgenQuotaMu.Lock()
	defer ptgenQuotaMu.Unlock()
	ptgenQuotaStates = map[string]*ptgenQuotaState{}
}
