/**
 * 转种编辑页「发布前提醒」。
 *
 * 只做提示不做拦截：把手工编辑时最容易发错的几处集中算出来，交给详情页顶部展示。
 * 口径（与站点/后端一致的地方不重复实现，只做展示层比对）：
 *   1. 标题有季集、但类型是电影 —— 类型大概率选错；
 *   2. 原始/待解析标题含中文 —— 解析出的英文标题可能被带偏；
 *   3. 类型是剧集但没有 Complete（完结）标记 —— 需要人工确认是否连载中
 *      （带「分集」标签的不提醒：分集本身就是连载中的单集，不该要求完结标记）；
 *   4. 标题组件（上方）与标准参数（下方）的 视频编码/音频编码/分辨率/媒介 不一致；
 *   5. 来源 (source)、年份为空；
 *   6. 豆瓣链接为空；
 *   7. 海报链接（海报与声明 Tab）里没有任何图片地址；
 *   8. 视频截图数量不足（默认要求至少 3 张）；
 *   9. 简介正文不是标准格式（缺 ◎片名 / ◎产地 / ◎简介，例如源站只给了「【简介】+ 一段剧情」）；
 *  10. MediaInfo / BDInfo 为空或格式异常（与下一步门禁共用 mediaTextValidation 判定）；
 *  11. 分辨率里的 p 大小写写成了大写（1080P / 2160P / 1080I 等，应为小写 p/i）。
 *
 * 编码/分辨率/媒介的不同写法按站点习惯做了归一：
 *   HEVC ≡ H.265、AVC ≡ H.264、4K ≡ 2160p、2K ≡ 1440p、8K ≡ 4320p，
 *   音频编码忽略标题里追加的声道与音轨数
 *   （「DTS-HD MA 5.1」的 5.1、「TrueHD 7.1 Atmos 4Audios」的 7.1 与 4Audios）。
 */

import { findChineseChars } from './titleCharset'
import { isValidMediaText } from './mediaTextValidation'

export interface CrossSeedWarnInput {
  originalTitle?: string
  doubanLink?: string
  /** 海报与声明 Tab 的海报字段（可能是 BBCode 或纯链接）。 */
  poster?: string
  /** 视频截图 Tab 的截图字段（BBCode 或按行/逗号分隔的链接）。 */
  screenshots?: string
  /** 简介详情 Tab 的正文文本。 */
  introBody?: string
  /** 媒体信息 Tab 的 MediaInfo / BDInfo 文本。 */
  mediainfo?: string
  titleComponents: ReadonlyArray<{ key: string; value: string }>
  standardized: {
    type?: string
    medium?: string
    video_codec?: string
    audio_codec?: string
    resolution?: string
    source?: string
    tags?: string[]
  }
  /** 标准值 -> 展示名（后端 reverse_mappings），仅用于提示文案。 */
  reverseMappings?: {
    type?: Record<string, string>
    medium?: Record<string, string>
    video_codec?: Record<string, string>
    audio_codec?: Record<string, string>
    resolution?: Record<string, string>
  }
}

export interface CrossSeedWarning {
  /** 稳定标识，便于前端 key / 后续按项过滤。 */
  key: string
  /** 提醒的短标题。 */
  label: string
  /** 具体说明。 */
  message: string
}

const STANDARD_VALUE_PREFIXES = [
  'category',
  'video',
  'audio',
  'medium',
  'resolution',
  'source',
  'team',
  'tag',
]

/** 去掉标准值前缀：`video.h265` -> `h265`、`category.movie` -> `movie`。 */
export function stripStandardPrefix(value: string): string {
  const trimmed = (value || '').trim()
  const dot = trimmed.indexOf('.')
  if (dot <= 0) return trimmed
  if (!STANDARD_VALUE_PREFIXES.includes(trimmed.slice(0, dot).toLowerCase())) return trimmed
  return trimmed.slice(dot + 1)
}

/** 比较用的紧凑形式：小写并去掉空格与常见分隔符（H.265 / H265 / h_265 等价）。 */
function compact(value: string): string {
  return (value || '')
    .toLowerCase()
    .replace(/[\s._\-/\\()（）：:]/g, '')
}

const VIDEO_CODEC_ALIASES: Record<string, string> = {
  h265: 'h265',
  hevc: 'h265',
  x265: 'h265',
  h264: 'h264',
  avc: 'h264',
  x264: 'h264',
  vc1: 'vc1',
  mpeg2: 'mpeg2',
  mpeg4: 'mpeg4',
  av1: 'av1',
  vp9: 'vp9',
}

/** 视频编码归一：HEVC/H.265/x265 视为同一编码，AVC/H.264/x264 视为同一编码。 */
export function canonicalVideoCodec(value: string): string {
  const key = compact(stripStandardPrefix(value))
  return VIDEO_CODEC_ALIASES[key] || key
}

const RESOLUTION_ALIASES: Record<string, string> = {
  '8k': '4320p',
  '4320p': '4320p',
  r8k: '4320p',
  '4k': '2160p',
  uhd: '2160p',
  '2160p': '2160p',
  r4k: '2160p',
  r2160p: '2160p',
  '2k': '1440p',
  '1440p': '1440p',
  r2k: '1440p',
  r1440p: '1440p',
  '1080p': '1080p',
  r1080p: '1080p',
  '1080i': '1080i',
  r1080i: '1080i',
  '720p': '720p',
  r720p: '720p',
  '480p': '480p',
  r480p: '480p',
}

/** 分辨率归一：4K ≡ 2160p、2K ≡ 1440p、8K ≡ 4320p。 */
export function canonicalResolution(value: string): string {
  const key = compact(stripStandardPrefix(value))
  return RESOLUTION_ALIASES[key] || key
}

/**
 * 去掉音频编码里追加的「装饰信息」：声道数、音轨数。
 * 标题组件常被拼成 `TrueHD 7.1 Atmos 4Audios`，标准参数却只有 `TrueHD Atmos`，两者其实同义。
 * 处理：
 *   - 音轨数：`4Audios` / `2 Audios` / `4Audio`（后端 `simple_components.go` 会把 `3Audio` 补成 `3Audios`）；
 *   - 声道数：`7.1` / `5.1.4` / `2.0`，可紧贴编码（`DDP5.1`）也可被括号包住。
 * 只认带小数点的声道写法，`AC-3` / `E-AC-3` 这类编码不会被削。
 */
export function stripAudioDecorations(value: string): string {
  return (value || '')
    .replace(/\d+\s*Audios?\b/gi, ' ')
    .replace(/(?<![\d.])\d(?:\.\d){1,2}(?![\d.])/g, ' ')
    .replace(/[（(]\s*[)）]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
}

/** 兼容旧调用点：只关心声道时用这个，行为已扩展为同时剥掉音轨数。 */
export function stripAudioChannels(value: string): string {
  return stripAudioDecorations(value)
}

const AUDIO_CODEC_ALIASES: Record<string, string> = {
  dtshdma: 'dtshdma',
  dtshdmasteraudio: 'dtshdma',
  dtshd: 'dtshd',
  dtsx: 'dtsx',
  dts: 'dts',
  truehdatmos: 'truehdatmos',
  truehd: 'truehd',
  eac3: 'eac3',
  ddp: 'eac3',
  'dd+': 'eac3',
  ddplus: 'eac3',
  ac3: 'ac3',
  dd: 'ac3',
  aac: 'aac',
  flac: 'flac',
  mp3: 'mp3',
  lpcm: 'lpcm',
  pcm: 'lpcm',
  opus: 'opus',
}

/** 音频编码归一：先剥掉声道/音轨数，再统一 E-AC-3/DDP、LPCM/PCM 等写法。 */
export function canonicalAudioCodec(value: string): string {
  const key = compact(stripStandardPrefix(stripAudioDecorations(value)))
  return AUDIO_CODEC_ALIASES[key] || key
}

const MEDIUM_ALIASES: Record<string, string> = {
  bluray: 'bluray',
  bd: 'bluray',
  bdmv: 'bluray',
  bluraydisc: 'bluray',
  uhdbluray: 'uhdbluray',
  uhd: 'uhdbluray',
  '4kbluray': 'uhdbluray',
  // 标题里常把它当独立词元（`4K Remux`、`Blu-ray 4K Remux`），不认就和 Remux 拆不开。
  '4k': 'uhdbluray',
  remux: 'remux',
  encode: 'encode',
  webdl: 'webdl',
  web: 'webdl',
  webrip: 'webrip',
  hdtv: 'hdtv',
  dvd: 'dvd',
  dvdrip: 'dvd',
}

/**
 * 各标准媒介允许出现的标题写法。
 * 关键点：Encode 的标题通常只写「Blu-ray」，不能算冲突；Remux 例外，见 MEDIUM_REQUIRED_TOKENS。
 */
const MEDIUM_COMPATIBLE: Record<string, string[]> = {
  bluray: ['bluray'],
  uhdbluray: ['uhdbluray', 'bluray', 'remux'],
  remux: ['remux', 'bluray', 'uhdbluray'],
  encode: ['encode', 'bluray', 'uhdbluray'],
  webdl: ['webdl'],
  webrip: ['webrip', 'webdl'],
  hdtv: ['hdtv'],
  dvd: ['dvd'],
}

/**
 * 标准值必须由标题明确写出的词元。
 * 标准参数选 Remux 时，标题媒介没标 remux（只有 `BluRay` / `UHD BluRay` 这类载体词）就提醒；
 * 反过来 `UHD BluRay` 这类载体词元只是 Remux 的附属修饰，仍留在 MEDIUM_COMPATIBLE 的允许集合里。
 */
const MEDIUM_REQUIRED_TOKENS: Record<string, string> = {
  remux: 'remux',
}

/** 已排序的媒介别名表（最长优先），用于把 `blurayremux` 这类复合写法拆回单个词元。 */
const MEDIUM_ALIAS_KEYS = Object.keys(MEDIUM_ALIASES).sort((a, b) => b.length - a.length)

/**
 * 把标题侧的媒介串拆成标准媒介词元：`blurayremux` -> ['bluray', 'remux']。
 * 拆不开（含无法识别的片段）时返回空数组，由调用方退回精确匹配。
 */
function splitMediumTokens(text: string): string[] {
  const tokens: string[] = []
  let rest = text
  while (rest) {
    const hit = MEDIUM_ALIAS_KEYS.find((alias) => rest.startsWith(alias))
    if (!hit) return []
    tokens.push(MEDIUM_ALIASES[hit])
    rest = rest.slice(hit.length)
  }
  return tokens
}

/** 媒介是否与所选标准值兼容（标题侧 -> 标准侧）。 */
export function isMediumCompatible(titleMedium: string, standardMedium: string): boolean {
  const rawTitle = compact(titleMedium)
  if (!rawTitle) return true
  const standardKey = compact(stripStandardPrefix(standardMedium))
  const allowed = MEDIUM_COMPATIBLE[standardKey]
  if (!allowed) return true
  const titleKey = MEDIUM_ALIASES[rawTitle] || rawTitle
  const splitTokens = splitMediumTokens(rawTitle)
  // 拆不开时保持原来的整串匹配口径，避免把无法识别的写法放行。
  const tokens = splitTokens.length > 0 ? splitTokens : [titleKey]

  const required = MEDIUM_REQUIRED_TOKENS[standardKey]
  if (required && !tokens.includes(required)) return false

  // 标题常把媒介与制作方式拼在一起（`BluRay Remux`、`UHD BluRay Remux`），拆成词元后要求逐个都在允许集合内：
  // 这样 `BluRay Remux` 配 Remux 不再误报，而 `BluRay Encode` 配 Remux 仍会被拦下。
  return tokens.every((token) => allowed.includes(token))
}

/** 剧集状态是否算「已完结」（后端只提取 Complete，人工也可能写成中文）。 */
function isCompletedStatus(value: string): boolean {
  const text = (value || '').trim().toLowerCase()
  if (!text) return false
  return text.includes('complete') || text.includes('完结') || text.includes('全')
}

/** 标签里是否带「完结」标记（标准键 tag.完结 / tag.Complete 或人工填的中文）。 */
function hasCompletionTag(tags: string[] | undefined): boolean {
  return (tags || []).some((tag) => {
    const text = (tag || '').trim().toLowerCase()
    if (!text) return false
    if (text.includes('未完结') || text.includes('not complete')) return false
    return text.includes('完结') || text.includes('complete')
  })
}

/** 标签里是否带「分集」标记（标准键 tag.分集 或人工填的中文分集）。 */
function hasEpisodeTag(tags: string[] | undefined): boolean {
  return (tags || []).some((tag) => {
    const text = (tag || '').trim().toLowerCase()
    if (!text) return false
    if (text.includes('非分集') || text.includes('不分集')) return false
    return text.includes('分集') || text.includes('episode')
  })
}

/** 视频截图最少张数（少于该值提醒）。 */
export const MIN_SCREENSHOT_COUNT = 3

/**
 * 找出分辨率 token 中把 p/i 写成大写的情况（1080P、2160P、1080I 等）。
 * 标题解析会保留原始大小写 token，大写会原样带进发布标题，因此单独做大小写提醒。
 * 参数：text 为标题组件「分辨率」值（或原始标题）；返回命中的 token，未命中返回空串。
 */
export function findUppercaseResolutionToken(text: string): string {
  const match = (text || '').match(/\b(?:4320|2160|1440|1080|720|576|480)[PI]\b/)
  return match ? match[0] : ''
}

/**
 * 从海报/截图字段里数出图片地址数量。
 * 与编辑页 `parseImageUrls` 同口径：优先认 `[img]http...[/img]`，没有则按行/逗号切分纯链接。
 */
export function countImageUrls(value: string | string[] | null | undefined): number {
  if (!value) return 0
  if (Array.isArray(value)) {
    return value.filter((item) => /^https?:\/\//i.test(String(item || '').trim())).length
  }
  const text = String(value).trim()
  if (!text) return 0
  const bbcodeMatches = [
    ...text.matchAll(/\[img\](https?:\/\/[^\s[\]]+)\[\/img\]/gi),
  ].map((match) => match[1])
  if (bbcodeMatches.length > 0) return bbcodeMatches.length
  return text
    .split(/[\n,]+/)
    .map((item) => item.trim())
    .filter((item) => /^https?:\/\//i.test(item)).length
}

/** 简介正文完整性检查结果。 */
export interface IntroBodyCompleteness {
  isComplete: boolean
  missingFields: string[]
  foundFields: string[]
}

/**
 * 检查简介正文是否具备标准资料块（◎片名 / ◎产地 / ◎简介）。
 * 与 publishFlow 的下一步门禁同口径：发布流程会把不完整的正文拦在「下一步」。
 */
export function checkIntroBodyCompleteness(bodyText: string | undefined): IntroBodyCompleteness {
  if (!bodyText || bodyText.trim() === '') {
    return { isComplete: false, missingFields: ['所有字段'], foundFields: [] }
  }

  const requiredPatterns: Record<string, RegExp[]> = {
    片名: [
      /[◎❁]\s*片\s*名/i,
      /[◎❁]\s*译\s*名/i,
      /[◎❁]\s*标\s*题/i,
      /片名\s*[:：]/i,
      /译名\s*[:：]/i,
      /Title\s*[:：]/i,
    ],
    产地: [
      /[◎❁]\s*产\s*地/i,
      /[◎❁]\s*国\s*家/i,
      /[◎❁]\s*地\s*区/i,
      /制片国家\/地区\s*[:：]/i,
      /制片国家\s*[:：]/i,
      /国家\s*[:：]/i,
      /产地\s*[:：]/i,
      /Country\s*[:：]/i,
    ],
    简介: [
      /[◎❁]\s*简\s*介/i,
      /[◎❁]\s*剧\s*情/i,
      /[◎❁]\s*内\s*容/i,
      /简介\s*[:：]/i,
      /剧情\s*[:：]/i,
      /内容简介\s*[:：]/i,
      /Plot\s*[:：]/i,
      /Synopsis\s*[:：]/i,
    ],
  }

  const foundFields: string[] = []
  const missingFields: string[] = []

  for (const [fieldName, patterns] of Object.entries(requiredPatterns)) {
    if (patterns.some((pattern) => pattern.test(bodyText))) {
      foundFields.push(fieldName)
    } else {
      missingFields.push(fieldName)
    }
  }

  const criticalFields = ['片名', '产地', '简介']
  return {
    isComplete: criticalFields.every((field) => foundFields.includes(field)),
    missingFields,
    foundFields,
  }
}

/** 计算编辑页顶部要展示的提醒列表（空数组表示没有发现问题）。 */
export function buildCrossSeedWarnings(input: CrossSeedWarnInput): CrossSeedWarning[] {
  const warnings: CrossSeedWarning[] = []
  const components = input.titleComponents || []
  const componentValue = (key: string) =>
    (components.find((item) => item.key === key)?.value || '').trim()
  const standardized = input.standardized || {}
  const display = (category: keyof NonNullable<CrossSeedWarnInput['reverseMappings']>, value: string) =>
    input.reverseMappings?.[category]?.[value] || value

  const typeValue = (standardized.type || '').trim()
  const typeName = typeValue ? display('type', typeValue) : ''
  const seasonEpisode = componentValue('季集')
  const year = componentValue('年份')
  const completion = componentValue('剧集状态')

  // 1. 季集有值但类型是电影
  if (seasonEpisode && typeValue === 'category.movie') {
    warnings.push({
      key: 'season-episode-with-movie',
      label: '季集与类型冲突',
      message: `标题里有季集「${seasonEpisode}」，但类型选的是「${typeName}」。电影不带季集，请确认类型是否选错。`,
    })
  }

  // 2. 原始/待解析标题含中文字符
  const titleChineseChars = findChineseChars(input.originalTitle || '')
  if (titleChineseChars.length > 0) {
    const shown = titleChineseChars.slice(0, 8).join(' ')
    warnings.push({
      key: 'original-title-chinese',
      label: '原始标题含中文',
      message: `原始/待解析标题含中文字符「${shown}${
        titleChineseChars.length > 8 ? ' …' : ''
      }」，解析出的发布标题可能带中文，请核对后再发。`,
    })
  }

  // 3. 电视剧缺完结标记（标签 tag.完结 或标题里的 Complete 都算）
  // 带「分集」标签时跳过：分集种子本身即连载中的单集，要求完结标记没有意义。
  if (
    typeValue === 'category.tv_series' &&
    !isCompletedStatus(completion) &&
    !hasCompletionTag(standardized.tags) &&
    !hasEpisodeTag(standardized.tags)
  ) {
    warnings.push({
      key: 'tv-series-not-completed',
      label: '缺少完结标记',
      message: `类型是「${typeName}」，但标签里没有「完结」、标题里也没有 Complete。若该剧已完结请补上完结标签，连载中请确认副标题说明是否足够。`,
    })
  }

  // 4. 标题组件（上方）与标准参数（下方）不一致
  const videoTitle = componentValue('视频编码')
  if (
    videoTitle &&
    standardized.video_codec &&
    canonicalVideoCodec(videoTitle) !== canonicalVideoCodec(standardized.video_codec)
  ) {
    warnings.push({
      key: 'video-codec-mismatch',
      label: '视频编码不一致',
      message: `标题组件是「${videoTitle}」，标准参数选的是「${display(
        'video_codec',
        standardized.video_codec,
      )}」，请统一后再发。`,
    })
  }

  const audioTitle = componentValue('音频编码')
  if (
    audioTitle &&
    standardized.audio_codec &&
    canonicalAudioCodec(audioTitle) !== canonicalAudioCodec(standardized.audio_codec)
  ) {
    warnings.push({
      key: 'audio-codec-mismatch',
      label: '音频编码不一致',
      message: `标题组件是「${audioTitle}」，标准参数选的是「${display(
        'audio_codec',
        standardized.audio_codec,
      )}」，请统一后再发。`,
    })
  }

  const resolutionTitle = componentValue('分辨率')
  if (
    resolutionTitle &&
    standardized.resolution &&
    canonicalResolution(resolutionTitle) !== canonicalResolution(standardized.resolution)
  ) {
    warnings.push({
      key: 'resolution-mismatch',
      label: '分辨率不一致',
      message: `标题组件是「${resolutionTitle}」，标准参数选的是「${display(
        'resolution',
        standardized.resolution,
      )}」，请统一后再发。`,
    })
  }

  const mediumTitle = componentValue('媒介')
  if (mediumTitle && standardized.medium && !isMediumCompatible(mediumTitle, standardized.medium)) {
    warnings.push({
      key: 'medium-mismatch',
      label: '媒介不一致',
      message: `标题组件是「${mediumTitle}」，标准参数选的是「${display(
        'medium',
        standardized.medium,
      )}」，请统一后再发。`,
    })
  }

  // 5. 来源 / 年份为空
  if (!(standardized.source || '').trim()) {
    warnings.push({
      key: 'source-empty',
      label: '来源为空',
      message: '来源 (source) 没有选值，请补充产地。',
    })
  }
  if (!year) {
    warnings.push({
      key: 'year-empty',
      label: '年份为空',
      message: '标题组件「年份」为空，请补充影片年份。',
    })
  }

  // 6. 豆瓣链接为空
  if (!(input.doubanLink || '').trim()) {
    warnings.push({
      key: 'douban-link-empty',
      label: '豆瓣链接为空',
      message: '豆瓣链接没有填，海报/简介/评分都依赖它，请补充。',
    })
  }

  // 7. 海报为空（海报与声明 Tab 里没有任何图片地址）
  const posterCount = countImageUrls(input.poster)
  if (posterCount === 0) {
    warnings.push({
      key: 'poster-empty',
      label: '海报为空',
      message: (input.poster || '').trim()
        ? '海报字段里没有可识别的图片链接（需要 http/https 开头或 [img]…[/img]），请检查格式或重新获取海报。'
        : '海报链接为空，站点简介会没有海报，请点「重新获取海报」或手动补充。',
    })
  }

  // 8. 视频截图不足
  const screenshotCount = countImageUrls(input.screenshots)
  if (screenshotCount < MIN_SCREENSHOT_COUNT) {
    warnings.push({
      key: 'screenshots-not-enough',
      label: '截图数量不足',
      message: `当前只有 ${screenshotCount} 张视频截图，少于建议的 ${MIN_SCREENSHOT_COUNT} 张，请补足后再发。`,
    })
  }

  // 9. 简介正文格式校验（标准资料块缺失，如源站给的是「【简介】+ 一段剧情」）
  const introCompleteness = checkIntroBodyCompleteness(input.introBody)
  if (!introCompleteness.isComplete) {
    const missing = introCompleteness.missingFields.join('、')
    warnings.push({
      key: 'intro-body-format-invalid',
      label: '简介格式异常',
      message: (input.introBody || '').trim()
        ? `简介正文不是标准格式，缺少「${missing}」字段（正常应为 ◎片名 / ◎产地 / ◎简介 的资料块，源站原始正文可能是【简介】之类的非标准格式）。请点「重新获取」或手动改写后再发。`
        : '简介正文为空，请点「重新获取」或手动补充标准资料块（◎片名 / ◎产地 / ◎简介）。',
    })
  }

  // 9.5 MediaInfo / BDInfo 为空或格式异常（与下一步门禁共用 mediaTextValidation 判定）
  if (!isValidMediaText(input.mediainfo || '')) {
    warnings.push({
      key: 'mediainfo-format-invalid',
      label: 'MediaInfo 格式异常',
      message: (input.mediainfo || '').trim()
        ? 'MediaInfo 信息不是标准格式（应为含 General / Video / Audio 等字段的 MediaInfo 文本，或含 DISC INFO / PLAYLIST REPORT 的 BDInfo 文本），请点「刷新媒体信息」重新获取或修正后再发。'
        : 'MediaInfo 信息为空，请点「刷新媒体信息」或手动补充后再发。',
    })
  }

  // 10. 分辨率里的 p 大小写（1080P -> 应为 1080p；标题组件缺失时退回检查原始标题）
  const resolutionComponent = componentValue('分辨率')
  const resolutionCaseSource = resolutionComponent || (input.originalTitle || '')
  const uppercaseResolution = findUppercaseResolutionToken(resolutionCaseSource)
  if (uppercaseResolution) {
    const lowercaseResolution =
      uppercaseResolution.slice(0, -1) + uppercaseResolution.slice(-1).toLowerCase()
    warnings.push({
      key: 'resolution-case-invalid',
      label: '分辨率大小写有误',
      message: `${
        resolutionComponent ? '标题组件「分辨率」' : '原始/待解析标题'
      }写成了「${uppercaseResolution}」，分辨率里的 p 应为小写（${lowercaseResolution}），请修改后再发。`,
    })
  }

  return warnings
}
