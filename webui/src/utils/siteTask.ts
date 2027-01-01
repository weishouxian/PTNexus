// 站点任务（自动领取任务）共享类型与纯函数。
//
// 为什么单独抽：站点任务页要把同一批任务状态、间隔单位与排期时间口径用在
// 列表、弹窗与计划预览多处，散在页面里复制会慢慢漂移。

/**
 * 站点侧任务状态。
 *
 * builtin 是本应用内置的站点动作（HDvideo 刮刮乐）：它不来自 task.php，
 * 由后端调站点活动接口执行，所以状态文案单独给一个「可执行」。
 */
export type TaskStatus = 'claimable' | 'claimed' | 'running' | 'unknown' | 'builtin'

/** 站点侧任务快照（解析 /task.php 得到）。 */
export type SiteTaskItem = {
  id: string
  name: string
  status: TaskStatus
  status_text: string
  reward: string
  progress: string
  claim_kind: string
  claimed_at: string
  message: string
  /** 站点任务表格的表头列名（按页面原样，如 名称/指标/开始时间/完成奖励星焱…）。 */
  columns?: string[]
  /** 各列的值，key 为 columns 里的列名。 */
  fields?: Record<string, string>
}

/**
 * 站点签到能力快照。
 *
 * 签到入口由后端静态清单（signin_targets.go）决定，不再探测：
 * attendance 已配置签到页 / none 没有配置（前端只负责展示）。
 */
export type SiteSigninState = {
  support: 'attendance' | 'none' | ''
  status: 'signed' | 'unsigned' | 'unknown' | ''
  /** 签到页路径（如 /attendance.php，接口型站点为 API 路径）。 */
  path: string
  message: string
  /** 后端直出的中文文案（可签到 / 今日已签到 / 需浏览器代签 / 无签到）。 */
  label: string
  checked_at: string
  last_sign_at: string
  /**
   * 该站签到撞上 Cloudflare Turnstile 这类人机验证，服务端签不了，
   * 必须由用户在真实浏览器里打开签到页完成。签到列表给这种站显示
   * 「去签到 / 复查」按钮而不是普通「签到」。
   */
  browser_required?: boolean
}

/** 站点行：该站有哪些任务、上次抓取结果。 */
export type SiteTaskRow = {
  site_code: string
  nickname: string
  base_url: string
  last_run_at: string
  last_message: string
  last_claimed: number
  task_path: string
  tasks_fetched_at: string
  task_count: number
  claimable_count: number
  claimed_count: number
  plan_count: number
  running: boolean
  tasks: SiteTaskItem[]
  signin: SiteSigninState
}

/** 当日签到汇总里的一条站点记录。 */
export type SigninSiteBrief = {
  site_code: string
  nickname: string
  /** signed 已签到 / failed 失败 / pending 还没签 */
  status: 'signed' | 'failed' | 'pending'
  message: string
  at: string
}

/**
 * 当日签到汇总。
 *
 * 数字与站点列表都由后端算好（口径：当天日志以最后一条为准），
 * 前端只负责展示，避免两边各写一套「什么算成功」。
 */
export type SigninDaySummary = {
  date: string
  total: number
  success: number
  failed: number
  pending: number
  success_sites: SigninSiteBrief[]
  failed_sites: SigninSiteBrief[]
  pending_sites: SigninSiteBrief[]
  /** 直出的一句话：签到成功 10 个站，失败 2 个站（织梦、星陨阁） */
  text: string
  generated_at: string
}

/** 一键建签到计划的结果。 */
export type SigninPlanBatchResult = {
  created: number
  updated: number
  kept: number
  no_support: number
  no_cookie: number
  failed: { site_code: string; nickname: string; reason: string }[]
  window_start: string
  window_end: string
  message: string
}

/** 任务计划行（已设置任务）。 */
export type TaskPlanRow = {
  id: number
  site_code: string
  nickname: string
  task_id: string
  task_name: string
  enabled: boolean
  first_run_at: string
  interval_value: number
  interval_unit: string
  delay_minutes: number
  next_run_at: string
  /** 领取失败后的重试间隔（分钟）与最多重试次数；retry_max=0 表示不重试。 */
  retry_interval_minutes: number
  retry_max: number
  /** 当前这一轮已经重试的次数（成功/跳过/重试用尽后清零）。 */
  retry_count: number
  last_run_at: string
  last_status: string
  last_message: string
  last_claimed: number
  task_status: TaskStatus | ''
  task_status_text: string
  task_reward: string
  task_progress: string
  task_requirement: string
  task_found: boolean
  running: boolean
}

/**
 * 今日任务执行情况里的一条任务记录。
 *
 * status 三档由后端归一（success 含「站点显示已领取」的跳过 / failed / pending），
 * 前端不再自己判断什么算成功。
 */
export type TaskDayBrief = {
  site_code: string
  nickname: string
  task_id: string
  task_name: string
  status: 'success' | 'failed' | 'pending'
  message: string
  /** 今天最后一次执行时间（待执行时为空）。 */
  at: string
  /** 该计划的下次执行时间。 */
  next_run_at: string
}

/** 今日任务执行情况（页面顶部横条直接消费，数字与文案都由后端算好）。 */
export type TaskDaySummary = {
  date: string
  /** 今日需执行 = success + failed + pending。 */
  total: number
  success: number
  failed: number
  pending: number
  success_tasks: TaskDayBrief[]
  failed_tasks: TaskDayBrief[]
  pending_tasks: TaskDayBrief[]
  /** 全部已启用计划里最早的下次执行时间。 */
  next_run_at: string
  /** 横条上直接显示的时间：今天只显示 HH:mm，跨天带日期。 */
  next_run_label: string
  /** 直出的一句话：今日需执行 8 个任务，成功 5 个，失败 1 个，待执行 2 个，下一个任务 13:30 */
  text: string
  generated_at: string
}

/** 执行日志行。 */
export type TaskLogRow = {
  id: number
  site_code: string
  nickname: string
  task_id: string
  task_name: string
  trigger_type: string
  status: string
  message: string
  claimed: number
  created_at: string
}

/** 从请求异常里取人类可读的原因。 */
export const taskErrorReason = (error: unknown): string => {
  const anyError = error as {
    response?: { data?: { message?: string } }
    message?: string
  }
  return anyError?.response?.data?.message || anyError?.message || '未知错误'
}

const pad = (input: number) => `${input}`.padStart(2, '0')

export const formatDateTime = (value: Date): string =>
  `${value.getFullYear()}-${pad(value.getMonth() + 1)}-${pad(value.getDate())} ${pad(
    value.getHours(),
  )}:${pad(value.getMinutes())}:${pad(value.getSeconds())}`

export const nowText = (): string => formatDateTime(new Date())

/** 解析后端时间串（按本地时区解释，只用于展示相对时间与预览）。 */
export const parseTime = (value: string): Date | null => {
  const normalized = (value || '').replace('T', ' ').trim().slice(0, 19)
  if (!normalized) return null
  const [datePart, timePart] = normalized.split(' ')
  if (!datePart || !timePart) return null
  const [year, month, day] = datePart.split('-').map(Number)
  const [hour, minute, second] = timePart.split(':').map(Number)
  if ([year, month, day, hour, minute, second].some((item) => Number.isNaN(item))) return null
  return new Date(year, month - 1, day, hour, minute, second)
}

/**
 * 在基准时间上加 n 个自然月，日超出目标月天数时夹到该月最后一天。
 *
 * 与后端 addMonthsClamped 同口径：用户设「每月 31 号」时，2 月落到 28/29、
 * 3 月仍回 31 号；如果用固定 30 天步长，序列会逐月漂移。
 */
export const addMonthsClamped = (base: Date, months: number): Date => {
  const target = new Date(base.getFullYear(), base.getMonth() + months, 1)
  const lastDay = new Date(target.getFullYear(), target.getMonth() + 1, 0).getDate()
  return new Date(
    target.getFullYear(),
    target.getMonth(),
    Math.min(base.getDate(), lastDay),
    base.getHours(),
    base.getMinutes(),
    base.getSeconds(),
    base.getMilliseconds(),
  )
}

/** 间隔单位的中文名（后端存 day/hour/month）。 */
export const intervalUnitText = (unit?: string): string => {
  if (unit === 'hour') return '小时'
  if (unit === 'week') return '周'
  if (unit === 'month') return '月'
  return '天'
}

/** 「3 小时后 / 已过 2 天」这类相对时间标签。 */
export const relativeLabel = (value: string): string => {
  const target = parseTime(value)
  if (!target) return ''
  const diffMinutes = Math.round((target.getTime() - Date.now()) / 60_000)
  const abs = Math.abs(diffMinutes)
  if (abs < 1) return '即将执行'
  const text =
    abs >= 24 * 60
      ? `${Math.floor(abs / (24 * 60))} 天 ${Math.floor((abs % (24 * 60)) / 60)} 小时`
      : abs >= 60
        ? `${Math.floor(abs / 60)} 小时 ${abs % 60} 分钟`
        : `${abs} 分钟`
  return diffMinutes > 0 ? `${text}后` : `已过 ${text}`
}

/** 任务在库里的稳定标识：有站点侧 id 用 id，没有则退回 name: 前缀（与后端 planKey 一致）。 */
export const taskKey = (task: SiteTaskItem): string => {
  const id = (task.id || '').trim()
  return id || `name:${(task.name || '').trim()}`
}

export const taskStatusText = (status: TaskStatus | ''): string => {
  switch (status) {
    case 'claimable':
      return '可领取'
    case 'claimed':
      return '已领取'
    case 'running':
      return '进行中'
    case 'builtin':
      return '可执行'
    default:
      return '未识别'
  }
}

/**
 * 任务弹框里展示的状态文案。
 *
 * 站点页面的可领取状态，按钮文案本来就是「领取」（一个动词），直接透出会让人以为已经领过了；
 * 弹框里统一显示「未领取」，跟「已领取 / 进行中」形成一组。
 */
export const taskStatusDisplayText = (status: TaskStatus | '', statusText: string): string => {
  if (status === 'claimable') return '未领取'
  return statusText || taskStatusText(status)
}

export const taskStatusTagType = (
  status: TaskStatus | '',
  found: boolean,
): 'success' | 'warning' | 'info' | 'primary' | 'danger' => {
  if (!found) return 'danger'
  switch (status) {
    case 'claimable':
      return 'warning'
    case 'claimed':
      return 'success'
    case 'running':
      return 'primary'
    case 'builtin':
      // 内置动作（刮刮乐）不是「可领取」，用主色区分，避免被当成可领任务。
      return 'primary'
    default:
      return 'info'
  }
}

export const planTaskStatusText = (row: TaskPlanRow): string => {
  if (!row.task_found) return '页面上没找到'
  return row.task_status_text || taskStatusText(row.task_status)
}

export const logStatusText = (status: string): string => {
  switch (status) {
    case 'success':
      return '成功'
    case 'skip':
      return '跳过'
    case 'fail':
      return '失败'
    default:
      return status || '—'
  }
}

export const logStatusTagType = (status: string): 'success' | 'warning' | 'danger' | 'info' => {
  switch (status) {
    case 'success':
      return 'success'
    case 'skip':
      return 'warning'
    case 'fail':
      return 'danger'
    default:
      return 'info'
  }
}
