package siteprofile

import (
	"strings"
	"unicode/utf8"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件负责「当前等级是否已达保号线」的判定与落库。
//
// 为什么单独成文件：这个结论要跟着站点数据一起存（site_profiles.keep_alive_reached），
// 「抓取落库后」「手动改保号线后」两处都要重算，逻辑集中在 computeKeepAliveReached 一处，
// 前端只读字段，不再自己按等级表猜一遍。

// computeKeepAliveReached 判断某站账号的当前等级是否已经达到该站保号线。
//
// 参数：levels 必须是**已应用手动覆盖**的等级表（即 applyKeepAliveOverride 之后的结果），
// userClass 为资料页抓到的当前等级名。
// 返回：true 已保号 / false 未保号 / nil 无法判定。
//
// 无法判定有四种情况，都返回 nil：
//  1. 站点没有等级数据；
//  2. 站点没写保号规则（等级表里没有 keep_alive 标记）；
//  3. 当前等级在等级表里匹配不到（中文别名、站点改过等级名等）；
//  4. 当前等级是隐藏/工作组等级（UserLevel.Special，如猪猪的「保种员」）——
//     这类组不能靠做种量升上去，数组里只是排在阶梯后面，按下标比会把它们算成「已保号」。
//
// 这四种**不能**算成「未保号」——否则会把压根没有保号概念的站点误报成需要养号。
//
// 判定依据是等级表顺序：数组下标即等级高低（UserLevel.Order 也是下标，由低到高），
// 当前等级下标 >= 保号等级下标即视为已保号（同级别也算）。
func computeKeepAliveReached(levels []UserLevel, userClass string) *bool {
	if len(levels) == 0 {
		return nil
	}
	keepIndex := -1
	for index, level := range levels {
		if level.Special {
			continue
		}
		if level.KeepAlive {
			keepIndex = index
			break
		}
	}
	if keepIndex < 0 {
		return nil
	}
	currentKey := keepAliveNameKey(userClass)
	if currentKey == "" {
		return nil
	}

	bestScore, bestIndex := 0, -1
	for index, level := range levels {
		if level.Special {
			continue
		}
		if score := levelKeyMatchScore(keepAliveNameKey(level.Name), currentKey); score > bestScore {
			bestScore, bestIndex = score, index
		}
	}
	if bestIndex < 0 {
		return nil
	}
	reached := bestIndex >= keepIndex
	return &reached
}

// levelKeyMatchScore 计算「等级表某行」与「当前等级」的匹配分，0 表示不匹配。
//
// 与前端 utils/levelFilter.ts:levelMatchScore 同口径，按「越贴近越可信」排序：
// 全等 > 前后缀相等 > 任意包含；同档内长度差越小分越高（上限罚 400）。
// 不能简单做双向 contains：`User` 是 `Power User` / `Elite User` 的子串，
// 否则一整个等级序列都会被判成「当前等级」。
func levelKeyMatchScore(levelKey, currentKey string) int {
	if levelKey == "" || currentKey == "" {
		return 0
	}
	if levelKey == currentKey {
		return 1000
	}
	penalty := utf8.RuneCountInString(levelKey) - utf8.RuneCountInString(currentKey)
	if penalty < 0 {
		penalty = -penalty
	}
	if penalty > 400 {
		penalty = 400
	}
	switch {
	case strings.HasPrefix(levelKey, currentKey) || strings.HasSuffix(levelKey, currentKey):
		return 600 - penalty
	case strings.HasPrefix(currentKey, levelKey) || strings.HasSuffix(currentKey, levelKey):
		return 500 - penalty
	case strings.Contains(levelKey, currentKey):
		return 400 - penalty
	case strings.Contains(currentKey, levelKey):
		return 300 - penalty
	default:
		return 0
	}
}

// refreshKeepAliveState 按库里最新一行的等级表 + 手动保号线重算并落库「是否已保号」。
//
// 参数：siteCode 为站点代码；找不到记录或写入失败只记日志，不影响抓取主流程。
// 副作用：更新 site_profiles.keep_alive_reached 一列。
//
// 为什么要回读一次再算：抓取成功时 Upsert 会对部分字段做「保留旧值」处理
// （失败/跳过时 user_class 与 levels_json 沿用上次的），回读能拿到真正落库的结果，
// 判定口径只有一份，不在 Upsert 里再复刻一遍保留逻辑。
func (s *Service) refreshKeepAliveState(siteCode string) {
	if s == nil || s.profileRepo == nil {
		return
	}
	code := strings.TrimSpace(siteCode)
	if code == "" {
		return
	}
	profile, err := s.profileRepo.GetBySiteCode(code)
	if err != nil {
		logx.Warnf(logModule, "读取站点数据失败(保号判定) site=%s err=%v", code, err)
		return
	}
	if profile.ID == 0 {
		return
	}
	levels := applyKeepAliveOverride(parseLevelsJSON(profile.LevelsJSON), profile.KeepAliveLevel)
	reached := computeKeepAliveReached(levels, profile.UserClass)
	if err := s.profileRepo.UpdateKeepAliveReached(code, reached); err != nil {
		logx.Warnf(logModule, "写入保号判定失败 site=%s err=%v", code, err)
	}
}
