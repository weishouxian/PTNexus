package sitetask

import (
	"testing"
	"time"
)

// TestResolveNextRunMatchesUserFormula 校验用户给出的口径：
// 开始时间 2026-11-28 10:10:10、间隔 1 天、延后 10 分钟
// → 第 1 次就是开始时间本身 11-28 10:10:10
// → 第 2 次 11-29 10:20:10（延后逐轮累计）。
func TestResolveNextRunMatchesUserFormula(t *testing.T) {
	now := mustParse(t, "2026-11-28 09:00:00")

	next, runs, err := resolveNextRun("2026-11-28 10:10:10", 1, "day", 10, 0, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-11-28 10:10:10" {
		t.Fatalf("首次执行时间不符 期望=2026-11-28 10:10:10 实际=%s", next)
	}
	if runs != 0 {
		t.Fatalf("轮次不符 期望=0 实际=%d", runs)
	}

	next, runs, err = resolveNextRun("2026-11-28 10:10:10", 1, "day", 10, 1, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-11-29 10:20:10" {
		t.Fatalf("第二次执行时间不符 期望=2026-11-29 10:20:10 实际=%s", next)
	}
	if runs != 1 {
		t.Fatalf("轮次不符 期望=1 实际=%d", runs)
	}
}

// TestResolveNextRunByHour 校验按小时间隔 + 延后的组合。
func TestResolveNextRunByHour(t *testing.T) {
	now := mustParse(t, "2026-11-28 08:00:00")
	next, _, err := resolveNextRun("2026-11-28 07:00:00", 2, "hour", 5, 0, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	// 基准 07:00 + 2h05m = 09:05
	if next != "2026-11-28 09:05:00" {
		t.Fatalf("按小时排期不符 期望=2026-11-28 09:05:00 实际=%s", next)
	}
}

// TestResolveNextRunSkipsMissedRounds 校验停机多轮后只补当前一轮、但序列仍对齐公式。
func TestResolveNextRunSkipsMissedRounds(t *testing.T) {
	now := mustParse(t, "2026-12-05 12:00:00")
	next, runs, err := resolveNextRun("2026-11-28 10:10:10", 1, "day", 10, 0, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	parsed, ok := parseTaskTime(next)
	if !ok {
		t.Fatalf("返回时间无法解析: %s", next)
	}
	if !parsed.After(now) {
		t.Fatalf("下次执行时间必须晚于当前时间 实际=%s now=%s", next, formatTaskTime(now))
	}
	// 第 k 次 = 基准 + k × 24h10m，k = runs+1；验证对齐。
	first, _ := parseTaskTime("2026-11-28 10:10:10")
	step, _ := scheduleStep(1, "day", 10)
	expected := runTimeAt(first, step, runs+1)
	if !expected.Equal(parsed) {
		t.Fatalf("序列未对齐 期望=%s 实际=%s", formatTaskTime(expected), next)
	}
	// 延后累计意味着序列里时刻会逐轮 +10 分钟：第 8 轮应跳过整天后偏移 20 分钟。
	if runs < 7 {
		t.Fatalf("应跳过至少 7 轮 实际=%d", runs)
	}
}

// TestResolveNextRunRejectsBadInput 校验非法配置被拒。
func TestResolveNextRunRejectsBadInput(t *testing.T) {
	now := mustParse(t, "2026-11-28 09:00:00")
	if _, _, err := resolveNextRun("2026/11/28 10:10:10", 1, "day", 0, 0, now); err == nil {
		t.Fatal("非法基准时间应报错")
	}
	if _, _, err := resolveNextRun("2026-11-28 10:10:10", 0, "day", 0, 0, now); err == nil {
		t.Fatal("间隔 0 应报错")
	}
	if _, _, err := resolveNextRun("2026-11-28 10:10:10", 1, "day", maxDelayMinutes+1, 0, now); err == nil {
		t.Fatal("延后超上限应报错")
	}
}

// TestScheduleStepUnits 校验按天/按小时步长换算。
func TestScheduleStepUnits(t *testing.T) {
	day, err := scheduleStep(2, "day", 15)
	if err != nil {
		t.Fatalf("scheduleStep 失败: %v", err)
	}
	if day != 48*time.Hour+15*time.Minute {
		t.Fatalf("按天步长不符 实际=%s", day)
	}
	hour, err := scheduleStep(3, "hour", 0)
	if err != nil {
		t.Fatalf("scheduleStep 失败: %v", err)
	}
	if hour != 3*time.Hour {
		t.Fatalf("按小时步长不符 实际=%s", hour)
	}
	week, err := scheduleStep(2, "week", 30)
	if err != nil {
		t.Fatalf("scheduleStep 失败: %v", err)
	}
	if week != 14*24*time.Hour+30*time.Minute {
		t.Fatalf("按周步长不符 实际=%s", week)
	}
}

// TestResolveNextRunByWeek 校验按周排期：第 1 次 = 开始时间、第 2 次 +7 天、延后逐轮累计、跨月不漂移。
func TestResolveNextRunByWeek(t *testing.T) {
	now := mustParse(t, "2026-11-29 20:00:00")

	// 第 1 次就是开始时间本身。
	next, runs, err := resolveNextRun("2026-12-02 19:05:18", 1, "week", 0, 0, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-12-02 19:05:18" {
		t.Fatalf("首次执行时间不符 期望=2026-12-02 19:05:18 实际=%s", next)
	}
	if runs != 0 {
		t.Fatalf("轮次不符 期望=0 实际=%d", runs)
	}

	// 第 2 次 = 开始时间 + 7 天。
	next, _, err = resolveNextRun("2026-12-02 19:05:18", 1, "week", 0, 1, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-12-09 19:05:18" {
		t.Fatalf("第 2 次执行时间不符 期望=2026-12-09 19:05:18 实际=%s", next)
	}

	// 跨月：12-28 + 1 周 = 次年 01-04，不因月末长度漂移。
	next, _, err = resolveNextRun("2026-12-28 08:00:00", 1, "week", 0, 1, mustParse(t, "2026-12-27 00:00:00"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2027-01-04 08:00:00" {
		t.Fatalf("跨月执行时间不符 期望=2027-01-04 08:00:00 实际=%s", next)
	}

	// 延后逐轮累计：第 3 次比开始时间晚 2×10 分钟。
	next, _, err = resolveNextRun("2026-12-02 19:05:18", 1, "week", 10, 2, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-12-16 19:25:18" {
		t.Fatalf("延后累计不符 期望=2026-12-16 19:25:18 实际=%s", next)
	}

	// 每 2 周：第 2 次推 14 天。
	next, _, err = resolveNextRun("2026-12-02 19:05:18", 2, "week", 0, 1, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-12-16 19:05:18" {
		t.Fatalf("多周间隔不符 期望=2026-12-16 19:05:18 实际=%s", next)
	}
}

// TestResolveNextRunGraceForJustPassedStart 校验「开始时间刚过几分钟」不会被当成错过的轮次跳过。
//
// 典型场景：用户把开始时间选成「现在」，再填间隔/延后、点保存，花的几十秒到几分钟里
// 开始时间已经过了；没有宽限就会直接跳到下一个周期，看起来像「第一次根本没执行」。
func TestResolveNextRunGraceForJustPassedStart(t *testing.T) {
	const first = "2026-11-29 20:57:27"

	// 保存时已过 1 分 3 秒：仍算第 1 次，下次就是开始时间本身（且不再额外加延后）。
	next, runs, err := resolveNextRun(first, 1, "month", 20, 0, mustParse(t, "2026-11-29 20:58:30"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != first {
		t.Fatalf("宽限内应保留第 1 次 期望=%s 实际=%s", first, next)
	}
	if runs != 0 {
		t.Fatalf("轮次不符 期望=0 实际=%d", runs)
	}

	// 过了宽限（33 分钟）才轮到真实跳过：第 2 次 = 12-29 20:57:27 + 20 分钟延后。
	next, runs, err = resolveNextRun(first, 1, "month", 20, 0, mustParse(t, "2026-11-29 21:30:00"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-12-29 21:17:27" {
		t.Fatalf("超出宽限后应按第 2 次排 期望=2026-12-29 21:17:27 实际=%s", next)
	}
	if runs != 1 {
		t.Fatalf("轮次不符 期望=1 实际=%d", runs)
	}

	// 天/小时单位同样适用宽限：10:00 起、10:05 保存，下次仍是 10:00 当天。
	next, runs, err = resolveNextRun("2026-11-29 10:00:00", 1, "day", 0, 0, mustParse(t, "2026-11-29 10:05:00"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-11-29 10:00:00" || runs != 0 {
		t.Fatalf("按天宽限不符 实际 next=%s runs=%d", next, runs)
	}
}

// TestResolveNextRunByMonth 校验按自然月排期：第 1 次 = 开始时间、月末夹取、延后逐轮累计、跨年、多月间隔。
func TestResolveNextRunByMonth(t *testing.T) {
	// 第一步先确认用户场景：开始时间 12-02 19:05、间隔 1 月 ⇒ 第 1 次就是 12-02 本身。
	next, runs, err := resolveNextRun("2026-12-02 19:05:18", 1, "month", 0, 0, mustParse(t, "2026-11-29 19:05:18"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-12-02 19:05:18" {
		t.Fatalf("首次执行时间不符 期望=2026-12-02 19:05:18 实际=%s", next)
	}
	if runs != 0 {
		t.Fatalf("轮次不符 期望=0 实际=%d", runs)
	}

	// 1-31 起点：第 2 次是 2 月，没有 31 号 ⇒ 夹到 2-28（2026 非闰年）。
	now := mustParse(t, "2026-01-30 09:00:00")
	next, runs, err = resolveNextRun("2026-01-31 08:00:00", 1, "month", 0, 1, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-02-28 08:00:00" {
		t.Fatalf("次月执行时间不符 期望=2026-02-28 08:00:00 实际=%s", next)
	}
	if runs != 1 {
		t.Fatalf("轮次不符 期望=1 实际=%d", runs)
	}

	// 第 3 次从开始时间算 2 个月，3 月有 31 号 ⇒ 回到 31 号（不是夹取后的 28 号逐月传递）。
	next, _, err = resolveNextRun("2026-01-31 08:00:00", 1, "month", 0, 2, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-03-31 08:00:00" {
		t.Fatalf("第三次执行时间不符 期望=2026-03-31 08:00:00 实际=%s", next)
	}

	// 延后逐轮累计：第 2 次比开始时间晚 10 分钟，第 3 次晚 20 分钟。
	next, _, err = resolveNextRun("2026-01-31 08:00:00", 1, "month", 10, 2, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2026-03-31 08:20:00" {
		t.Fatalf("延后累计不符 期望=2026-03-31 08:20:00 实际=%s", next)
	}

	// 跨年：12-15 的第 2 次是次年 01-15。
	next, _, err = resolveNextRun("2026-12-15 22:00:00", 1, "month", 0, 1, mustParse(t, "2026-12-14 00:00:00"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2027-01-15 22:00:00" {
		t.Fatalf("跨年执行时间不符 期望=2027-01-15 22:00:00 实际=%s", next)
	}

	// 每 2 个月：11-30 的第 2 次 = 次年 01-30（1 月有 30 号，不触发夹取）。
	next, _, err = resolveNextRun("2026-11-30 00:00:00", 2, "month", 0, 1, mustParse(t, "2026-11-29 00:00:00"))
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	if next != "2027-01-30 00:00:00" {
		t.Fatalf("多月间隔不符 期望=2027-01-30 00:00:00 实际=%s", next)
	}
}

// TestResolveNextRunByMonthSkipsMissedRounds 校验按月计划错过若干轮后只补当前一轮、序列仍对齐。
func TestResolveNextRunByMonthSkipsMissedRounds(t *testing.T) {
	now := mustParse(t, "2026-06-10 12:00:00")
	next, runs, err := resolveNextRun("2026-01-31 08:00:00", 1, "month", 0, 0, now)
	if err != nil {
		t.Fatalf("resolveNextRun 失败: %v", err)
	}
	parsed, ok := parseTaskTime(next)
	if !ok {
		t.Fatalf("返回时间无法解析: %s", next)
	}
	if !parsed.After(now) {
		t.Fatalf("下次执行时间必须晚于当前时间 实际=%s now=%s", next, formatTaskTime(now))
	}
	first, _ := parseTaskTime("2026-01-31 08:00:00")
	expected := runTimeAtUnit(first, 1, "month", 0, runs+1)
	if !expected.Equal(parsed) {
		t.Fatalf("序列未对齐 期望=%s 实际=%s", formatTaskTime(expected), next)
	}
	// 开始 1-31、now 6-10：1/31、2/28、3/31、4/30、5/31 都过了，第 6 次落在 6/30 ⇒ 推进到 runs=5。
	if runs != 5 {
		t.Fatalf("应推进到第 5 轮 期望=5 实际=%d", runs)
	}
	if next != "2026-06-30 08:00:00" {
		t.Fatalf("下次执行时间不符 期望=2026-06-30 08:00:00 实际=%s", next)
	}
}

// TestAddMonthsClamped 直接校验月末夹取（闰年 2 月拿到 29 号）。
func TestAddMonthsClamped(t *testing.T) {
	base := mustParse(t, "2024-01-31 10:00:00")
	cases := []struct {
		months int
		want   string
	}{
		{1, "2024-02-29 10:00:00"},
		{2, "2024-03-31 10:00:00"},
		{12, "2025-01-31 10:00:00"},
		{13, "2025-02-28 10:00:00"},
	}
	for _, item := range cases {
		got := formatTaskTime(addMonthsClamped(base, item.months))
		if got != item.want {
			t.Fatalf("加 %d 个月不符 期望=%s 实际=%s", item.months, item.want, got)
		}
	}
}

func mustParse(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, ok := parseTaskTime(value)
	if !ok {
		t.Fatalf("时间解析失败: %s", value)
	}
	return parsed
}
