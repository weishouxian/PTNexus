<template>
  <div class="publish-panel">
    <!-- 筛选栏：统计粒度 + 区间 + 站点过滤 -->
    <div class="publish-toolbar glass-card glass-rounded">
      <div class="toolbar-row">
        <div class="selected-time" :title="`当前统计区间：${timeLabel}`">
          <el-icon class="selected-time-icon"><Calendar /></el-icon>
          <span class="selected-time-text">{{ timeLabel }}</span>
        </div>
        <span class="toolbar-sep" aria-hidden="true"></span>
        <el-radio-group v-model="mode" size="small" @change="onModeChange">
          <el-radio-button label="day">按日</el-radio-button>
          <el-radio-button label="month">按月</el-radio-button>
        </el-radio-group>
        <span class="toolbar-sep" aria-hidden="true"></span>
        <template v-if="mode === 'day'">
          <!-- 单日视图的游标：前一天 / 当日 / 后一天 都作用在当前选定日期上 -->
          <div class="period-cursor">
            <el-button size="small" @click="shiftAnchor(-1)">前一天</el-button>
            <el-button
              size="small"
              :type="preset === 'day' ? 'primary' : 'default'"
              @click="backToToday"
            >
              当日
            </el-button>
            <el-button size="small" :disabled="!canGoNextDay" @click="shiftAnchor(1)">
              后一天
            </el-button>
          </div>
          <el-radio-group v-model="preset" size="small" @change="onPresetChange">
            <el-radio-button label="7">近 7 天</el-radio-button>
            <el-radio-button label="30">近 30 天</el-radio-button>
          </el-radio-group>
        </template>
        <template v-else>
          <!-- 月份游标：前一月 / 本月 / 后一月，语义与按日的前一天/当日/后一天一致 -->
          <div class="period-cursor">
            <el-button size="small" @click="shiftMonthAnchor(-1)">前一月</el-button>
            <el-button
              size="small"
              :type="preset === 'month' ? 'primary' : 'default'"
              @click="backToThisMonth"
            >
              本月
            </el-button>
            <el-button size="small" :disabled="!canGoNextMonth" @click="shiftMonthAnchor(1)">
              后一月
            </el-button>
          </div>
          <el-radio-group v-model="preset" size="small" @change="onPresetChange">
            <el-radio-button label="3m">近 3 个月</el-radio-button>
            <el-radio-button label="thisYear">今年</el-radio-button>
            <el-radio-button label="lastYear">去年</el-radio-button>
          </el-radio-group>
        </template>
        <el-select
          v-model="selectedTags"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          clearable
          size="small"
          placeholder="筛选标签（默认全部）"
          class="tag-select"
          @change="onTagsChange"
        >
          <el-option v-for="tag in tagOptions" :key="tag" :label="tag" :value="tag" />
        </el-select>
        <el-select
          v-model="selectedSites"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          clearable
          size="small"
          placeholder="筛选站点（默认全部）"
          class="site-select"
          @change="renderChart"
        >
          <el-option
            v-for="option in siteOptions"
            :key="option.site_code"
            :label="`${option.nickname}（${option.total}）`"
            :value="option.site_code"
          />
        </el-select>
        <el-button size="small" :icon="Refresh" :loading="loading" @click="load()">刷新</el-button>
      </div>
      <div class="publish-summary">
        <span>区间总发布 <b class="is-total">{{ summary.total }}</b> 个</span>
        <span>成功 <b class="is-success">{{ summary.success }}</b></span>
        <span>已存在 <b class="is-exists">{{ summary.exists }}</b></span>
        <span>失败 <b class="is-failed">{{ summary.failed }}</b></span>
        <span class="muted">覆盖 {{ summary.sites }} 个站点</span>
        <span v-if="data" class="muted range-text">{{ formatRange(data.from, data.to, mode) }}</span>
      </div>
    </div>

    <div class="publish-chart-card glass-card glass-rounded">
      <div class="chart-head">
        <div class="chart-head-left">
          <span class="chart-title">站点发布数</span>
          <span class="chart-hint">{{ chartHint }}</span>
        </div>
        <span v-if="data" class="chart-range">{{ formatRange(data.from, data.to, mode) }}</span>
      </div>
      <div v-show="hasData" ref="chartRef" class="publish-chart"></div>
      <el-empty
        v-if="!hasData && !loading"
        description="所选区间还没有发布记录：发布成功后这里会自动累计"
        :image-size="64"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import * as echarts from 'echarts'
import type { BarSeriesOption, EChartsOption, EChartsType } from 'echarts'
import axios from 'axios'
import { Calendar, Refresh } from '@element-plus/icons-vue'
import { ElMessage } from '@/utils/uiNotify'
import { siteMatchesAnyTagKey, siteTagKey } from '@/utils/siteTag'

/** 统计粒度：按日看几天，按月看几个自然月 */
type ReportMode = 'day' | 'month'
/** 按日粒度下的区间：单日（游标所在那天） / 近 7 天 / 近 30 天 */
type DayPreset = 'day' | '7' | '30'
/** 按月粒度下的区间：单月（游标所在月） / 近 3 个月 / 今年 / 去年 */
type MonthPreset = 'month' | '3m' | 'thisYear' | 'lastYear'
type Preset = DayPreset | MonthPreset

type PublishSiteStat = {
  site_code: string
  nickname: string
  /** 站点标签，用于按标签筛选 */
  tags?: string[]
  success: number
  exists: number
  failed: number
  total: number
  /** 逐月明细，顺序与 month_axis 一致 */
  months?: PublishSiteMonthStat[]
}

/** 某站点在某一个自然月内的发布数，供「按月」视图逐月画柱 */
type PublishSiteMonthStat = {
  month: string
  success: number
  exists: number
  failed: number
  total: number
}

type PublishStatsData = {
  from: string
  to: string
  days: number
  month_axis: string[]
  sites: PublishSiteStat[]
  total_success: number
  total_exists: number
  total_failed: number
  total: number
}

const MODE_KEY = 'ptnexus.report.publish.mode'
// key 带 v4：按日区间改成「游标 + 单日/7天/30天」，旧的 today/yesterday 已无对应项。
const PRESET_KEY = 'ptnexus.report.publish.preset.v4'
const PRESET_KEY_LEGACY = 'ptnexus.report.publish.preset.v3'
const SITE_KEY = 'ptnexus.report.publish.sites'
const TAG_KEY = 'ptnexus.report.publish.tags'

const DAY_PRESETS: DayPreset[] = ['day', '7', '30']
const MONTH_PRESETS: MonthPreset[] = ['month', '3m', 'thisYear', 'lastYear']

/** 成功 / 已存在 / 失败 三段的颜色，和发种日志页的状态色保持一致 */
const COLOR_SUCCESS = '#67c23a'
const COLOR_EXISTS = '#409eff'
const COLOR_FAILED = '#f56c6c'

/** 切换粒度时的默认区间：按日看近 7 天，按月看当月 */
const defaultPreset = (value: ReportMode): Preset => (value === 'day' ? '7' : 'month')

const readMode = (): ReportMode => (localStorage.getItem(MODE_KEY) === 'day' ? 'day' : 'month')

/** 存的区间必须属于当前粒度，否则（比如从「按月·今年」切到按日）回落到该粒度的默认值 */
const readPreset = (value: ReportMode): Preset => {
  const stored = localStorage.getItem(PRESET_KEY) || localStorage.getItem(PRESET_KEY_LEGACY) || ''
  // 旧版 today / yesterday 归为「单日」；thisMonth / lastMonth 归为「单月」
  const normalized =
    stored === 'today' || stored === 'yesterday'
      ? 'day'
      : stored === 'thisMonth' || stored === 'lastMonth'
        ? 'month'
        : stored
  if (value === 'day' && (DAY_PRESETS as string[]).includes(normalized)) return normalized as DayPreset
  if (value === 'month' && (MONTH_PRESETS as string[]).includes(normalized)) return normalized as MonthPreset
  return defaultPreset(value)
}

/** 站点/标签选择都是字符串数组，共用同一套读取逻辑 */
const readStoredList = (key: string): string[] => {
  try {
    const parsed = JSON.parse(localStorage.getItem(key) || '[]')
    return Array.isArray(parsed)
      ? parsed.filter((item): item is string => typeof item === 'string')
      : []
  } catch {
    return []
  }
}

const formatLocalDate = (date: Date) => {
  const year = date.getFullYear()
  const month = `${date.getMonth() + 1}`.padStart(2, '0')
  const day = `${date.getDate()}`.padStart(2, '0')
  return `${year}-${month}-${day}`
}

const todayStr = () => formatLocalDate(new Date())

/** 在 YYYY-MM-DD 上加减天数（用本地时间，跨月跨年由 Date 处理） */
const shiftLocalDate = (day: string, delta: number): string => {
  const [year, month, date] = day.split('-').map(Number)
  const shifted = new Date(year, (month || 1) - 1, date || 1)
  shifted.setDate(shifted.getDate() + delta)
  return formatLocalDate(shifted)
}

const currentMonthStr = () => todayStr().slice(0, 7)

/** 在 YYYY-MM 上加减月份 */
const shiftLocalMonth = (month: string, delta: number): string => {
  const [year, mon] = month.split('-').map(Number)
  const shifted = new Date(year, (mon || 1) - 1 + delta, 1)
  return `${shifted.getFullYear()}-${`${shifted.getMonth() + 1}`.padStart(2, '0')}`
}

/** 某个月的最后一刻（YYYY-MM-DD，月末） */
const monthEndStr = (month: string): string => {
  const [year, mon] = month.split('-').map(Number)
  return formatLocalDate(new Date(year, mon || 1, 0))
}

/** 旧版存过「上一月」的用户，游标直接落在上个月（其余情况都从当月开始） */
const initialAnchorMonth = (): string => {
  const stored = localStorage.getItem(PRESET_KEY) || localStorage.getItem(PRESET_KEY_LEGACY) || ''
  return stored === 'lastMonth' ? shiftLocalMonth(currentMonthStr(), -1) : currentMonthStr()
}

const mode = ref<ReportMode>(readMode())
const preset = ref<Preset>(readPreset(mode.value))
/** 「按日」的游标：当前选定的那一天；单日视图取它本身，近 7/30 天以它为区间终点 */
const anchorDate = ref<string>(todayStr())
const canGoNextDay = computed(() => anchorDate.value < todayStr())
/** 「按月」的游标：当前选定的那个月（YYYY-MM）；单月取它本身，近 3 个月以它为区间终点 */
const anchorMonth = ref<string>(initialAnchorMonth())
const canGoNextMonth = computed(() => anchorMonth.value < currentMonthStr())
const selectedSites = ref<string[]>(readStoredList(SITE_KEY))
const selectedTags = ref<string[]>(readStoredList(TAG_KEY))

const data = ref<PublishStatsData | null>(null)
const loading = ref(false)
const chartRef = ref<HTMLDivElement | null>(null)
let chart: EChartsType | null = null
let resizeObserver: ResizeObserver | null = null

/** 站点下拉只列「所选区间内确实有发布记录」的站点（接口只返回这些站点） */
const siteOptions = computed(() => data.value?.sites || [])

/** 可选标签：只列当前区间内有发布记录的站点身上出现过的标签 */
const tagOptions = computed(() => {
  const set = new Set<string>()
  for (const site of data.value?.sites || []) {
    for (const tag of site.tags || []) {
      const trimmed = String(tag).trim()
      if (trimmed) set.add(trimmed)
    }
  }
  return Array.from(set).sort((a, b) => a.localeCompare(b, 'zh-Hans-CN'))
})

/** 图表要画的站点：站点筛选与标签筛选取交集，都没选就是全部 */
const visibleSites = computed(() => {
  const all = data.value?.sites || []
  const pickedSites = new Set(selectedSites.value)
  const pickedTags = new Set(selectedTags.value.map(siteTagKey).filter((key) => key !== ''))
  return all.filter((item) => {
    if (pickedSites.size && !pickedSites.has(item.site_code)) return false
    return siteMatchesAnyTagKey(item.tags, pickedTags)
  })
})

const hasData = computed(() => visibleSites.value.length > 0)

/** 汇总跟着筛选走：选了站点就只统计选中的站点 */
const summary = computed(() => {
  const sites = visibleSites.value
  const result = { total: 0, success: 0, exists: 0, failed: 0, sites: sites.length }
  for (const item of sites) {
    result.success += item.success
    result.exists += item.exists
    result.failed += item.failed
    result.total += item.total
  }
  return result
})

/** 图表说明跟着视图走：按月是逐月成功数 + 汇总柱，按日是按站点堆叠柱 */
const chartHint = computed(() => {
  if (mode.value === 'month') {
    const months = data.value?.month_axis?.length ?? 0
    const tail = months > 1 ? '，最后一根是该站点的成功合计' : ''
    return `仅统计发布成功：每个站点按自然月并排，缺月补 0${tail}；已存在 / 失败 / 已作废 / 排队中都不计入`
  }
  return '按站点统计所选区间内的发布结果；成功含「已编辑」，失败含「预检未通过」，已作废 / 排队中不计入'
})

/**
 * 把粒度 + 区间换算成接口参数。
 * 按日以 anchorDate（游标）为基准：单日就取那一天，近 7/30 天以它为区间终点，
 * 所以「前一天 / 后一天」既能翻单日，也能把整个窗口往前/往后挪。
 * 按月同理以 anchorMonth 为基准：单月取整月、近 3 个月以它为终点；
 * 游标落在当前月/今天时终点一律收到今天，不查未来日期（否则结算会写入一堆空行）。
 * 「今年 / 去年」是固定的自然年，与游标无关。
 */
const resolveQuery = (): { from: string; to: string } => {
  const today = new Date()
  const to = formatLocalDate(today)

  if (mode.value === 'day') {
    // 单日：就看游标那一天（含当天，游标默认是今天）
    if (preset.value === 'day') {
      return { from: anchorDate.value, to: anchorDate.value }
    }
    // 近 7 天 / 近 30 天：含游标当天在内共 7 / 30 天
    const days = preset.value === '30' ? 30 : 7
    return { from: shiftLocalDate(anchorDate.value, -(days - 1)), to: anchorDate.value }
  }

  const year = today.getFullYear()

  // 单月：游标那一整月；若游标就是本月，终点收到今天（不查未来日期）
  if (preset.value === 'month') {
    const end = monthEndStr(anchorMonth.value)
    return { from: `${anchorMonth.value}-01`, to: end > to ? to : end }
  }
  // 近 3 个月：含游标所在月在内共 3 个自然月，同样不越过今天
  if (preset.value === '3m') {
    const end = monthEndStr(anchorMonth.value)
    return { from: `${shiftLocalMonth(anchorMonth.value, -2)}-01`, to: end > to ? to : end }
  }

  switch (preset.value) {
    case 'thisYear':
      return { from: `${year}-01-01`, to }
    case 'lastYear':
      return { from: `${year - 1}-01-01`, to: `${year - 1}-12-31` }
    default:
      // 兜底等同单月
      return { from: `${anchorMonth.value}-01`, to }
  }
}

/**
 * 区间文案：范围只有一天/一个月时只显示一个值（2026-12-11 / 2026-12），
 * 跨天/跨月才用 `~` 连起来。按月统一收敛到「年-月」，不显示日。
 */
const formatRange = (from: string, to: string, granularity: ReportMode): string => {
  if (!from) return ''
  const end = to || from
  if (granularity === 'month') {
    const fromMonth = from.slice(0, 7)
    const toMonth = end.slice(0, 7)
    return fromMonth === toMonth ? fromMonth : `${fromMonth} ~ ${toMonth}`
  }
  return from === end ? from : `${from} ~ ${end}`
}

/** 工具栏最左侧显示的「当前统计时间」，跟实际查询用的是同一套换算 */
const timeLabel = computed(() => {
  const query = resolveQuery()
  return formatRange(query.from, query.to, mode.value)
})

/** 前后翻一天：游标移动到目标日并重新查询；不允许翻到未来 */
const shiftAnchor = (delta: number) => {
  const next = shiftLocalDate(anchorDate.value, delta)
  if (next > todayStr()) return
  anchorDate.value = next
  void load()
}

/** 「当日」= 游标回到今天，并且切回单日视图 */
const backToToday = () => {
  anchorDate.value = todayStr()
  if (preset.value !== 'day') {
    preset.value = 'day'
    localStorage.setItem(PRESET_KEY, preset.value)
  }
  void load()
}

/**
 * 前后翻一个月：游标移动后重新查询。
 * 「近 3 个月」跟着游标整体平移；「今年 / 去年」是固定的自然年、跟游标无关，
 * 这时按游标落到对应月份的单月视图，避免出现「点了没反应」。
 */
const shiftMonthAnchor = (delta: number) => {
  const next = shiftLocalMonth(anchorMonth.value, delta)
  if (next > currentMonthStr()) return
  anchorMonth.value = next
  if (preset.value === 'thisYear' || preset.value === 'lastYear') {
    preset.value = 'month'
    localStorage.setItem(PRESET_KEY, preset.value)
  }
  void load()
}

/** 「本月」= 游标回到当月，并且切回单月视图 */
const backToThisMonth = () => {
  anchorMonth.value = currentMonthStr()
  if (preset.value !== 'month') {
    preset.value = 'month'
    localStorage.setItem(PRESET_KEY, preset.value)
  }
  void load()
}

/** 各月柱子的配色：12 个月互不相同的定性色板（避开橙黄，把橙色留给「汇总」） */
const MONTH_COLORS = [
  '#5470c6', '#91cc75', '#73c0de', '#ee6666', '#3ba272', '#9a60b4',
  '#ea7ccc', '#4992ff', '#7c8df5', '#5daf34', '#6e7079', '#c4a2fc',
]
/** 「汇总」柱固定用橙色，和月份色区分开 */
const COLOR_TOTAL = '#e6a23c'

/** 月份轴跨年时标签带年份，否则只显示「N 月」 */
const makeMonthLabel = (axis: string[]) => {
  const years = new Set(axis.map((month) => month.slice(0, 4)))
  return (month: string) => (years.size > 1 ? month : `${Number(month.slice(5))}月`)
}

/** 按日视图：x 轴是站点，每根柱子按成功 / 已存在 / 失败堆叠 */
const buildDailyOption = (sites: PublishSiteStat[]): EChartsOption => {
  const labels = sites.map((item) => item.nickname || item.site_code)
  const dense = sites.length > 12

  return {
    color: [COLOR_SUCCESS, COLOR_EXISTS, COLOR_FAILED],
    // 旋转标签的包围盒 ECharts 的 containLabel 算不全，密集时手动留出底部空间，避免站点名被裁掉
    grid: { left: 12, right: 24, top: 38, bottom: dense ? 76 : 8, containLabel: true },
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [params]
        if (!list.length) return ''
        const title = (list[0] as { axisValue?: string }).axisValue ?? ''
        let total = 0
        const rows = list.map((item) => {
          const point = item as { marker?: string; seriesName?: string; value?: number }
          const value = point.value ?? 0
          total += value
          return `${point.marker ?? ''}${point.seriesName ?? ''}：${value} 个`
        })
        return [`<b>${title}</b>`, ...rows, `合计：${total} 个`].join('<br/>')
      },
    },
    legend: {
      top: 0,
      itemWidth: 10,
      itemHeight: 10,
      textStyle: { fontSize: 11 },
    },
    xAxis: {
      type: 'category',
      data: labels,
      axisTick: { alignWithLabel: true },
      axisLabel: {
        fontSize: 11,
        rotate: dense ? 45 : 0,
        hideOverlap: true,
      },
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      axisLabel: { fontSize: 11, formatter: (value: number) => `${value}` },
      splitLine: { lineStyle: { type: 'dashed' } },
    },
    series: [
      {
        name: '成功',
        type: 'bar',
        stack: 'publish',
        barMaxWidth: 40,
        data: sites.map((item) => item.success),
      },
      {
        name: '已存在',
        type: 'bar',
        stack: 'publish',
        barMaxWidth: 40,
        data: sites.map((item) => item.exists),
      },
      {
        name: '失败',
        type: 'bar',
        stack: 'publish',
        barMaxWidth: 40,
        data: sites.map((item) => item.failed),
      },
    ],
  }
}

/**
 * 按月视图：x 轴仍是站点，每个站点下面并排各月一根细柱，最后再加一根「汇总」表示该站点的区间合计。
 * 柱内不再堆叠成功 / 已存在 / 失败（站点 × 月份后柱子只有几像素，堆叠看不出来），明细放进 tooltip。
 */
const buildMonthlyOption = (sites: PublishSiteStat[], axis: string[]): EChartsOption => {
  const labels = sites.map((item) => item.nickname || item.site_code)
  const dense = sites.length > 12
  const monthLabel = makeMonthLabel(axis)
  // 只有一个月时「汇总」和那个月完全一样，不再重复画一根
  const showTotal = axis.length > 1

  const series: BarSeriesOption[] = axis.map((month) => ({
    name: monthLabel(month),
    type: 'bar',
    barMaxWidth: 18,
    barGap: '12%',
    // 按月只看发布成功数：已存在 / 失败不计入柱高
    data: sites.map((site) => site.months?.find((item) => item.month === month)?.success ?? 0),
  }))
  if (showTotal) {
    series.push({
      name: '汇总',
      type: 'bar',
      barMaxWidth: 18,
      // 汇总 ≈ 各月之和（十几倍），和月度柱共用一条轴会把月度柱压成贴地的一条，
      // 所以走右侧独立 Y 轴，两边各自按自己的量级铺满。
      yAxisIndex: 1,
      itemStyle: { color: COLOR_TOTAL },
      data: sites.map((site) => site.success),
    })
  }

  const dot = (color: string) =>
    `<span style="display:inline-block;width:8px;height:8px;border-radius:50%;background:${color};margin-right:4px"></span>`

  return {
    color: MONTH_COLORS,
    // 图例是多个月份，用滚动图例避免换行挤掉图表高度；右侧要留出汇总轴的刻度
    grid: { left: 12, right: showTotal ? 52 : 24, top: 44, bottom: dense ? 76 : 8, containLabel: true },
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [params]
        const label = (list[0] as { axisValue?: string }).axisValue ?? ''
        const site = sites.find((item) => (item.nickname || item.site_code) === label)
        if (!site) return `<b>${label}</b>`
        const lines = [`<b>${label}</b>`]
        axis.forEach((month, index) => {
          const stat = site.months?.find((item) => item.month === month)
          if (!stat || stat.success <= 0) return
          lines.push(
            `${dot(MONTH_COLORS[index % MONTH_COLORS.length])}${monthLabel(month)}：成功 ${stat.success} 个`,
          )
        })
        if (showTotal) {
          lines.push(`${dot(COLOR_TOTAL)}汇总：成功 ${site.success} 个`)
        }
        return lines.join('<br/>')
      },
    },
    legend: {
      type: 'scroll',
      top: 0,
      itemWidth: 10,
      itemHeight: 10,
      textStyle: { fontSize: 11 },
    },
    xAxis: {
      type: 'category',
      data: labels,
      axisTick: { alignWithLabel: true },
      axisLabel: {
        fontSize: 11,
        rotate: dense ? 45 : 0,
        hideOverlap: true,
      },
    },
    yAxis: showTotal
      ? [
          {
            type: 'value',
            minInterval: 1,
            axisLabel: { fontSize: 11, formatter: (value: number) => `${value}` },
            splitLine: { lineStyle: { type: 'dashed' } },
          },
          {
            type: 'value',
            minInterval: 1,
            name: '汇总',
            nameTextStyle: { fontSize: 10 },
            axisLabel: { fontSize: 11, formatter: (value: number) => `${value}` },
            // 网格线只画左侧一套，右轴不再重复画
            splitLine: { show: false },
          },
        ]
      : {
          type: 'value',
          minInterval: 1,
          axisLabel: { fontSize: 11, formatter: (value: number) => `${value}` },
          splitLine: { lineStyle: { type: 'dashed' } },
        },
    series,
  }
}

const buildOption = (sites: PublishSiteStat[]): EChartsOption => {
  const axis = data.value?.month_axis || []
  if (mode.value === 'month' && axis.length) {
    return buildMonthlyOption(sites, axis)
  }
  return buildDailyOption(sites)
}

/** 重绘图表（容器不可见时宽度为 0，由 ResizeObserver 在切回 Tab 时补一次 resize） */
const renderChart = async () => {
  await nextTick()
  const sites = visibleSites.value
  if (!sites.length || !chartRef.value) {
    chart?.dispose()
    chart = null
    return
  }
  if (!chart) {
    chart = echarts.init(chartRef.value)
  }
  chart.setOption(buildOption(sites), true)
  chart.resize()
}

/** 拉取站点发布数（接口内部会先结算 publish_stats_daily，再读表） */
const load = async () => {
  const query = resolveQuery()
  loading.value = true
  try {
    const response = await axios.get<PublishStatsData>('/api/publish_stats', { params: query })
    data.value = response.data ?? null
    // 只保留仍然有数据的站点选择（换区间后某些站点可能不再出现）
    const existing = new Set(siteOptions.value.map((item) => item.site_code))
    selectedSites.value = selectedSites.value.filter((code) => existing.has(code))
    // 标签同理：换区间后某些标签可能不再有站点命中
    const availableTags = new Set(tagOptions.value)
    const prunedTags = selectedTags.value.filter((tag) => availableTags.has(tag))
    if (prunedTags.length !== selectedTags.value.length) {
      selectedTags.value = prunedTags
      localStorage.setItem(TAG_KEY, JSON.stringify(prunedTags))
    }
    void renderChart()
  } catch (caught: unknown) {
    console.error('加载站点发布数失败:', caught)
    ElMessage.error('加载站点发布数失败')
  } finally {
    loading.value = false
  }
}

/** 换粒度：区间落到该粒度的默认值（按日→近 7 天，按月→当月），游标一并回到今天/当月 */
const onModeChange = () => {
  localStorage.setItem(MODE_KEY, mode.value)
  preset.value = defaultPreset(mode.value)
  localStorage.setItem(PRESET_KEY, preset.value)
  if (mode.value === 'day') {
    anchorDate.value = todayStr()
  } else {
    anchorMonth.value = currentMonthStr()
  }
  void load()
}

const onPresetChange = () => {
  localStorage.setItem(PRESET_KEY, preset.value)
  void load()
}

/** 标签筛选纯前端过滤，不用重新请求 */
const onTagsChange = () => {
  localStorage.setItem(TAG_KEY, JSON.stringify(selectedTags.value))
  void renderChart()
}

const handleWindowResize = () => {
  chart?.resize()
}

onMounted(() => {
  void load()
  window.addEventListener('resize', handleWindowResize)
  if (chartRef.value) {
    // Tab 切换会先 display:none 再恢复，尺寸变化由 ResizeObserver 兜住
    resizeObserver = new ResizeObserver(() => chart?.resize())
    resizeObserver.observe(chartRef.value)
  }
})

onUnmounted(() => {
  window.removeEventListener('resize', handleWindowResize)
  resizeObserver?.disconnect()
  resizeObserver = null
  chart?.dispose()
  chart = null
})
</script>

<style scoped>
.publish-panel {
  display: flex;
  flex-direction: column;
  gap: 12px;
  height: 100%;
  min-height: 0;
  box-sizing: border-box;
}

.publish-toolbar {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  flex-shrink: 0;
}

.toolbar-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

/* 当前统计时间：放在粒度/区间之前，一眼看到现在看的是哪一天/哪个月 */
.selected-time {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 0 8px;
  height: 24px;
  border-radius: 6px;
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

.selected-time-icon {
  font-size: 13px;
  color: var(--el-color-primary);
}

/* 前后翻一组（前一天/当日/后一天、前一月/本月/后一月）当成一个整体 */
.period-cursor {
  display: inline-flex;
  align-items: center;
}

/* 粒度与区间是两组按钮，加一道细线避免看成一整排 */
.toolbar-sep {
  width: 1px;
  height: 18px;
  background: var(--el-border-color);
}

.tag-select {
  min-width: 160px;
  max-width: 240px;
}

.site-select {
  min-width: 220px;
  max-width: 320px;
}

.publish-summary {
  display: flex;
  align-items: center;
  gap: 18px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.publish-summary b {
  font-size: 13px;
  color: var(--el-text-color-primary);
}

.publish-summary b.is-total {
  color: var(--el-color-primary);
}

.publish-summary b.is-success {
  color: #67c23a;
}

.publish-summary b.is-exists {
  color: #409eff;
}

.publish-summary b.is-failed {
  color: #f56c6c;
}

.muted {
  color: var(--el-text-color-secondary);
}

.range-text {
  margin-left: auto;
}

.publish-chart-card {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: 16px;
}

.chart-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  flex-shrink: 0;
}

.chart-head-left {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
}

.chart-title {
  font-size: 16px;
  font-weight: bold;
  color: var(--el-text-color-primary);
}

.chart-hint {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.chart-range {
  font-size: 12px;
  color: var(--el-text-color-secondary);
  white-space: nowrap;
}

.publish-chart {
  flex: 1;
  width: 100%;
  min-height: 0;
}

@media (max-width: 768px) {
  .publish-panel {
    height: auto;
    gap: 10px;
  }

  .publish-toolbar {
    padding: 8px 10px;
  }

  /* 区间按钮最多 5 个（本月/上一月/近3个月/今年/去年），
     el-radio-group 默认不换行，窄屏会横向溢出，这里放开换行 */
  .toolbar-row {
    gap: 8px;
  }

  .toolbar-row :deep(.el-radio-group) {
    display: flex;
    flex-wrap: wrap;
    row-gap: 6px;
  }

  .toolbar-row :deep(.el-radio-button__inner) {
    padding: 5px 9px;
  }

  /* 刷新按钮跟筛选器一样铺满一行，避免和下拉挤在半行 */
  .toolbar-row > .el-button {
    width: 100%;
    margin-left: 0;
  }

  .publish-summary {
    gap: 6px 14px;
    line-height: 1.5;
  }

  .publish-chart-card {
    flex: none;
    padding: 10px 8px;
  }

  .chart-head {
    gap: 4px;
  }

  /* 口径说明在手机上占三行，字号收紧一档，不整段隐藏（口径不能丢） */
  .chart-hint {
    font-size: 11px;
    line-height: 1.35;
  }

  .publish-chart {
    height: 360px;
    min-height: 360px;
  }

  .site-select,
  .tag-select {
    min-width: 0;
    max-width: none;
    width: 100%;
  }

  .toolbar-sep {
    display: none;
  }

  .range-text {
    margin-left: 0;
  }
}
</style>
