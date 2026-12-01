package sitetask

import (
	"fmt"
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// 本文件实现「自动领取任务」的时间口径。
//
// 用户口径（与页面上展示的一致）：
//
//	第 1 次执行 = 开始时间
//	第 2 次执行 = 开始时间 + 1 × (间隔 + 延后)
//	第 3 次执行 = 开始时间 + 2 × (间隔 + 延后)
//	…
//
// 「开始时间」就是第一次执行时刻，不额外加一个间隔 —— 用户填 12-02 19:05，
// 第一次就在 12-02 19:05，第二次才是 1 个月后（如果间隔设 1 月）。
// 「延后」不是每次都固定推后 N 分钟，而是**每轮累计**：第 2 次 +1×延后，
// 第 3 次 +2×延后（基准 12-02 19:05、间隔 1 天、延后 10 分钟 → 12-03 19:15 → 12-04 19:25）。
// 因此库里存的是「开始时间 + 已跑轮次」，下次时间永远由公式现算，
// 中间漏跑几轮也不会把序列算歪。

const (
	// taskTimeLayout 是所有对外时间字段的格式（不带时区，统一按 Asia/Shanghai 解释）。
	taskTimeLayout = "2006-01-02 15:04:05"
	// 间隔单位：day / hour / week / month。
	// week 是固定 7 天（国内无夏令时，不存在时区跳变问题）；
	// month 走「自然月」推进（不是 30 天），否则「每月 31 号」这类计划会逐月漂移。
	intervalUnitDay   = "day"
	intervalUnitHour  = "hour"
	intervalUnitWeek  = "week"
	intervalUnitMonth = "month"
	maxIntervalValue  = 365
	maxDelayMinutes   = 24 * 60
	advanceMaxRounds  = 100000
	minTaskIntervalHr = 1
	// 失败重试策略的默认值与上限。
	// 默认 5 分钟重试 3 次：站点限流/临时 500/任务刚上架没开都会在几分钟内自愈，
	// 直接用「间隔」重试（按天算）等于把一次小故障拖到明天。
	defaultRetryIntervalMinutes = repository.DefaultTaskRetryIntervalMinutes
	defaultRetryMax             = repository.DefaultTaskRetryMax
	maxRetryIntervalMinutes     = 24 * 60
	maxRetryMax                 = 10
	// scheduleGrace 是「开始时间刚过」的宽限窗口。
	// 用户常把开始时间选成「现在」，但接着填间隔/延后、点保存会花掉几十秒到几分钟；
	// 没有宽限就会把这一次当成错过的轮次直接跳过 —— 表现为「刚设好，下次执行时间就跳到了下一个周期」。
	// 宽限内的轮次仍算「下一次执行」，调度器下一轮巡检（30 秒）就会补跑。
	scheduleGrace = 10 * time.Minute
	// immediateRunWindow 是「保存即执行」的判定窗口。
	// 开始时间只能设成未来，但前端选到「现在」、或填完表单点保存时已经过了这个时刻，
	// 都按「立即执行」处理（第 1 次就是现在），而不是报错或跳过一个周期。
	immediateRunWindow = 10 * time.Second
)

// taskLocation 返回调度使用的时区：优先 Asia/Shanghai，缺 tzdata 时退回固定 UTC+8。
// 说明：容器内 /etc/localtime 常是 UTC，必须显式换算，否则用户设的 10:10 会晚 8 小时执行。
func taskLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// parseTaskTime 按统一格式解析站点任务时间；空串或格式非法返回 ok=false。
func parseTaskTime(value string) (time.Time, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}, false
	}
	// 前端 el-date-picker 可能提交 ISO 串（带 T），统一兜一下。
	layouts := []string{taskTimeLayout, "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04"}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, trimmed, taskLocation()); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// formatTaskTime 把时间格式化成库/接口统一使用的字符串。
func formatTaskTime(value time.Time) string {
	return value.In(taskLocation()).Format(taskTimeLayout)
}

// normalizeIntervalUnit 归一化间隔单位，默认按天。
func normalizeIntervalUnit(unit string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case intervalUnitHour, "hours", "h", "小时":
		return intervalUnitHour
	case intervalUnitWeek, "weeks", "w", "周", "星期":
		return intervalUnitWeek
	case intervalUnitMonth, "months", "月":
		return intervalUnitMonth
	default:
		return intervalUnitDay
	}
}

// validateSchedule 校验间隔与延后的取值范围（与单位无关）。
// 参数/返回：intervalValue 间隔数值，unit 为 day/hour/month，delayMinutes 延后分钟数。
// 失败场景：间隔不是 1~maxIntervalValue、延后超出 0~maxDelayMinutes。
// 副作用：无。
func validateSchedule(intervalValue int, unit string, delayMinutes int) error {
	// unit 只为兼容既有调用签名，越界判断不区分单位；unit 归一化本身不会报错。
	_ = normalizeIntervalUnit(unit)
	if intervalValue < 1 {
		return fmt.Errorf("间隔必须是大于 0 的整数")
	}
	if intervalValue > maxIntervalValue {
		return fmt.Errorf("间隔不能超过 %d", maxIntervalValue)
	}
	if delayMinutes < 0 || delayMinutes > maxDelayMinutes {
		return fmt.Errorf("延后时间必须在 0~%d 分钟之间", maxDelayMinutes)
	}
	return nil
}

// validateRetry 校验失败重试策略。
// 参数/返回：retryIntervalMinutes 重试间隔分钟，retryMax 最多重试次数（0 表示不重试）。
// 失败场景：间隔不在 1~maxRetryIntervalMinutes、次数不在 0~maxRetryMax。
// 副作用：无。
func validateRetry(retryIntervalMinutes, retryMax int) error {
	if retryMax < 0 || retryMax > maxRetryMax {
		return fmt.Errorf("重试次数必须在 0~%d 次之间（0 表示不重试）", maxRetryMax)
	}
	if retryMax == 0 {
		// 不重试时不再校验间隔，允许前端把间隔留在 0。
		return nil
	}
	if retryIntervalMinutes < 1 || retryIntervalMinutes > maxRetryIntervalMinutes {
		return fmt.Errorf("重试间隔必须在 1~%d 分钟之间", maxRetryIntervalMinutes)
	}
	return nil
}

// retryIntervalMinutesOrDefault 返回实际生效的重试间隔（分钟）。
func retryIntervalMinutesOrDefault(retryIntervalMinutes int) int {
	if retryIntervalMinutes <= 0 || retryIntervalMinutes > maxRetryIntervalMinutes {
		return defaultRetryIntervalMinutes
	}
	return retryIntervalMinutes
}

// retryIntervalOrDefault 返回实际生效的重试间隔。
func retryIntervalOrDefault(retryIntervalMinutes int) time.Duration {
	return time.Duration(retryIntervalMinutesOrDefault(retryIntervalMinutes)) * time.Minute
}

// retryMaxOrDefault 返回实际生效的重试次数上限（未配置时用默认 3 次）。
func retryMaxOrDefault(retryMax int) int {
	if retryMax < 0 {
		return 0
	}
	if retryMax > maxRetryMax {
		return maxRetryMax
	}
	return retryMax
}

// scheduleStep 返回「间隔 + 延后」的总步长（即每轮序列推进的时间）。
// 参数/返回：intervalValue 间隔数值，unit 为 day/hour/week，delayMinutes 延后分钟数。
// 失败场景：间隔小于 1 时返回错误（步长必须为正，否则序列不推进）；
// unit 为 month 时返回错误 —— 自然月长度不固定，无法用 time.Duration 表示，
// 走 runTimeAtUnit 按月现算。
// 副作用：无。
func scheduleStep(intervalValue int, unit string, delayMinutes int) (time.Duration, error) {
	if err := validateSchedule(intervalValue, unit, delayMinutes); err != nil {
		return 0, err
	}
	if normalizeIntervalUnit(unit) == intervalUnitMonth {
		return 0, fmt.Errorf("月间隔无法用固定步长表示，请使用按月排期计算")
	}
	return fixedIntervalDuration(intervalValue, unit) + time.Duration(delayMinutes)*time.Minute, nil
}

// fixedIntervalDuration 返回长度固定的单轮间隔（hour / day / week）。
// 参数/返回：intervalValue 间隔数值，unit 为间隔单位。
// 失败场景：无 —— month 不适用本函数（自然月长度不固定），调用方须先排除；其余按天兜底。
// 副作用：无。
func fixedIntervalDuration(intervalValue int, unit string) time.Duration {
	switch normalizeIntervalUnit(unit) {
	case intervalUnitHour:
		return time.Duration(intervalValue) * time.Hour
	case intervalUnitWeek:
		return time.Duration(intervalValue) * 7 * 24 * time.Hour
	default:
		return time.Duration(intervalValue) * 24 * time.Hour
	}
}

// addMonthsClamped 在基准时间上加 n 个自然月，日超出目标月天数时夹到该月最后一天。
// 参数/返回：base 基准时间，months 月数（可为 0/负数）；返回推进后的时间。
// 失败场景：无。
// 副作用：无。
//
// 为什么不直接用 AddDate：Go 的 AddDate 会做日期归一化（1-31 加一个月得到 3-03），
// 用户设「每月 31 号」时 2 月会跳到 3 月，序列整体错位。这里夹到月末更符合直觉：
// 1-31 → 2-28/29 → 3-31（每次都从基准时间现算，所以 3 月仍回到 31 号）。
func addMonthsClamped(base time.Time, months int) time.Time {
	if months == 0 {
		return base
	}
	year, month, day := base.Date()
	hour, minute, sec := base.Clock()
	// 先落到目标月 1 号，避免 time.Date 遇到「2-31」时把月份顶到 3 月。
	firstOfTarget := time.Date(year, month+time.Month(months), 1, hour, minute, sec, base.Nanosecond(), base.Location())
	// 目标月最后一天：下个月 1 号往前退一天。
	lastDay := time.Date(firstOfTarget.Year(), firstOfTarget.Month()+1, 0, hour, minute, sec, base.Nanosecond(), base.Location()).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(firstOfTarget.Year(), firstOfTarget.Month(), day, hour, minute, sec, base.Nanosecond(), base.Location())
}

// runTimeAtUnit 返回第 k 次执行时间（k 从 1 开始），支持 day/hour/week/month 四种单位。
// 参数/返回：first 开始时间，intervalValue/unit/delayMinutes 为配置，k 为轮次（从 1 开始）。
// 失败场景：无（unit 非法时按天处理）。
// 副作用：无。
//
// 公式（与页面一致）：第 k 次 = 开始时间 + (k-1) × 间隔 + (k-1) × 延后。
// 第 1 次不加间隔也不加延后 —— 用户填的开始时间就是第一次执行时刻。
func runTimeAtUnit(first time.Time, intervalValue int, unit string, delayMinutes int, k int) time.Time {
	if k < 1 {
		k = 1
	}
	steps := k - 1
	delay := time.Duration(steps*delayMinutes) * time.Minute
	if normalizeIntervalUnit(unit) == intervalUnitMonth {
		return addMonthsClamped(first, intervalValue*steps).Add(delay)
	}
	step := fixedIntervalDuration(intervalValue, unit)
	return first.Add(time.Duration(steps) * step).Add(delay)
}

// advanceRunsUnit 从 runsDone 往后推进到「下一次执行时间晚于 now」为止（支持月）。
// 参数/返回：first/intervalValue/unit/delayMinutes 同 runTimeAtUnit，runsDone 当前轮次，now 当前时间。
// 失败场景：无。
// 副作用：无。
func advanceRunsUnit(first time.Time, intervalValue int, unit string, delayMinutes int, runsDone int, now time.Time) int {
	runs := runsDone
	if runs < 0 {
		runs = 0
	}
	for i := 0; i < advanceMaxRounds; i++ {
		if runTimeAtUnit(first, intervalValue, unit, delayMinutes, runs+1).After(now) {
			return runs
		}
		runs++
	}
	return runs
}

// runTimeAt 返回第 k 次执行时间（k 从 1 开始）。
// runTimeAt 返回第 k 次执行时间（k 从 1 开始，第 1 次就是基准时间本身）。
func runTimeAt(first time.Time, step time.Duration, k int) time.Time {
	if k < 1 {
		k = 1
	}
	return first.Add(time.Duration(k-1) * step)
}

// nextRunTime 由「基准时间 + 已跑轮次」现算下次执行时间。
// 参数/返回：first 为基准时间，step 为每轮步长，runsDone 为已跑轮次；返回第 runsDone+1 次的时间。
// 失败场景：无（step 非正时由调用方提前校验）。
// 副作用：无。
func nextRunTime(first time.Time, step time.Duration, runsDone int) time.Time {
	if runsDone < 0 {
		runsDone = 0
	}
	return runTimeAt(first, step, runsDone+1)
}

// advanceRuns 从 runsDone 往后推进到「下一次执行时间晚于 now」为止。
// 参数/返回：first/step 同 nextRunTime，runsDone 为当前轮次，now 为当前时间；返回新的轮次。
// 失败场景：无。
// 副作用：无。
//
// 用途：进程停机、站点连续失败等导致到点时已经是好几轮之后，
// 只补跑一次（不连发），但轮次要一次推到位，保证下一次仍落在用户设定的序列上。
func advanceRuns(first time.Time, step time.Duration, runsDone int, now time.Time) int {
	runs := runsDone
	for i := 0; i < advanceMaxRounds; i++ {
		if nextRunTime(first, step, runs).After(now) {
			return runs
		}
		runs++
	}
	return runs
}

// resolveNextRun 计算配置生效时的「下次执行时间」。
// 参数/返回：firstRunAt 基准时间，intervalValue/unit/delayMinutes 为配置，runsDone 已跑轮次；
// now 为当前时间（用于跳过已经错过的轮次）；返回下次执行时间字符串与新的轮次。
// 失败场景：基准时间格式非法、间隔非法。
// 副作用：无。
func resolveNextRun(firstRunAt string, intervalValue int, unit string, delayMinutes int, runsDone int, now time.Time) (string, int, error) {
	first, ok := parseTaskTime(firstRunAt)
	if !ok {
		return "", runsDone, fmt.Errorf("基准时间格式必须是 YYYY-MM-DD HH:mm:ss")
	}
	if err := validateSchedule(intervalValue, unit, delayMinutes); err != nil {
		return "", runsDone, err
	}
	runs := runsDone
	if runs < 0 {
		runs = 0
	}
	// 宽限窗口：把「现在」往前拨 scheduleGrace 再比较，刚过几分钟的轮次仍算未到点，
	// 否则用户把开始时间设成「现在」、保存花掉一两分钟，第 1 次就被跳过了。
	reference := now.Add(-scheduleGrace)
	if normalizeIntervalUnit(unit) == intervalUnitMonth {
		// 月间隔：自然月长度不固定，逐轮按月现算（含月末夹取）。
		runs = advanceRunsUnit(first, intervalValue, unit, delayMinutes, runs, reference)
		return formatTaskTime(runTimeAtUnit(first, intervalValue, unit, delayMinutes, runs+1)), runs, nil
	}
	step, err := scheduleStep(intervalValue, unit, delayMinutes)
	if err != nil {
		return "", runsDone, err
	}
	// 第 1 次就是 first 本身；这里只把已经错过的轮次推掉，让下次落在 future。
	runs = advanceRuns(first, step, runs, reference)
	return formatTaskTime(nextRunTime(first, step, runs)), runs, nil
}
