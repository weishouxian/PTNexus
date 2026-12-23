/**
 * 媒体信息文本（MediaInfo / BDInfo）格式校验。
 *
 * 发布前门禁（publishFlow「下一步」按钮）与发布前提醒（crossSeedWarnings）共用同一套判定，
 * 避免两处口径漂移：门禁已拦下的格式问题，提醒列表里也必须能看到原因。
 *
 * 判定规则：
 *   - MediaInfo：至少命中 3 个标准字段（General / Video / Audio / Complete name / File size /
 *     Duration / Width / Height），且不含明显的乱码/装饰符号；
 *     校验前会把 `Description: ...` 及其后续缩进续行剔除，避免描述正文里的关键字造成误判。
 *   - BDInfo：同时含 DISC INFO + PLAYLIST REPORT，或至少含 1 个必要字段 + 2 个可选字段。
 */

const MEDIAINFO_KEYWORDS = [
  'General',
  'Video',
  'Audio',
  'Complete name',
  'File size',
  'Duration',
  'Width',
  'Height',
]

const BDINFO_REQUIRED_KEYWORDS = ['DISC INFO', 'PLAYLIST REPORT']
const BDINFO_OPTIONAL_KEYWORDS = [
  'VIDEO:',
  'AUDIO:',
  'SUBTITLES:',
  'FILES:',
  'Disc Label',
  'Disc Size',
  'BDInfo:',
  'Protection:',
  'Codec',
  'Bitrate',
  'Language',
  'Description',
]

const FORBIDDEN_MEDIA_TEXT_PATTERNS: RegExp[] = [/★{2,}/, /。{3,}/, /…{2,}/, /……{2,}/]

/** 媒体信息里的段落标题行（General / Video / Audio / DISC INFO / VIDEO: 等）。 */
export function isMediaTextSectionHeaderLike(line: string): boolean {
  const trimmed = line.trim()
  if (!trimmed) return false
  return (
    /^(General|Video|Audio|Text|Menu|Chapters)(\s*#\d+)?$/i.test(trimmed) ||
    /^(DISC INFO|PLAYLIST REPORT|QUICK SUMMARY|VIDEO:|AUDIO:|SUBTITLES:|FILES:|CHAPTERS:|DISC SIZE)$/i.test(
      trimmed,
    )
  )
}

/**
 * 校验前清洗媒体文本：统一换行，并把 Description 及其缩进续行截掉。
 * MediaInfo/BDInfo 的 Description 字段里常有大段剧情/广告文案，可能混入 General/Video 等关键字。
 */
export function sanitizeMediaTextForValidation(text: string): string {
  const normalized = (text || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n').trim()
  if (!normalized) return ''

  const lines = normalized.split('\n')
  const sanitized: string[] = []
  let skipContinuation = false

  for (const line of lines) {
    const trimmed = line.trim()

    if (skipContinuation) {
      if (!trimmed) {
        continue
      }
      if (isMediaTextSectionHeaderLike(line)) {
        skipContinuation = false
      } else if (/^[\t ]/.test(line)) {
        continue
      } else {
        skipContinuation = false
      }
    }

    if (/^\s*Description\s*:/i.test(line)) {
      const idx = line.indexOf(':')
      sanitized.push(idx >= 0 ? line.slice(0, idx + 1) : line.trimEnd())
      skipContinuation = true
      continue
    }

    sanitized.push(line)
  }

  return sanitized.join('\n').trim()
}

/** 检测明显的非媒体信息装饰符号（连续星星 / 句号 / 省略号）。 */
export function hasForbiddenMediaTextPatterns(text: string): boolean {
  return FORBIDDEN_MEDIA_TEXT_PATTERNS.some((pattern) => pattern.test(text))
}

/** 是否为有效的 MediaInfo 标准文本。 */
export function isValidMediainfoText(text: string): boolean {
  const sanitizedText = sanitizeMediaTextForValidation(text)
  const matches = MEDIAINFO_KEYWORDS.filter((keyword) => sanitizedText.includes(keyword))
  if (matches.length < 3) {
    return false
  }
  if (hasForbiddenMediaTextPatterns(sanitizedText)) {
    return false
  }
  return true
}

/** 是否为有效的 BDInfo 文本。 */
export function isValidBDInfoText(text: string): boolean {
  const sanitizedText = sanitizeMediaTextForValidation(text)
  const requiredMatches = BDINFO_REQUIRED_KEYWORDS.filter((keyword) =>
    sanitizedText.includes(keyword),
  ).length
  const optionalMatches = BDINFO_OPTIONAL_KEYWORDS.filter((keyword) =>
    sanitizedText.includes(keyword),
  ).length

  const hasRequiredKeywords =
    requiredMatches === BDINFO_REQUIRED_KEYWORDS.length ||
    (requiredMatches >= 1 && optionalMatches >= 2)

  if (!hasRequiredKeywords) {
    return false
  }
  if (hasForbiddenMediaTextPatterns(sanitizedText)) {
    return false
  }
  return true
}

/** 媒体信息是否有效（MediaInfo 或 BDInfo 任一通过）。 */
export function isValidMediaText(text: string): boolean {
  return isValidMediainfoText(text) || isValidBDInfoText(text)
}
