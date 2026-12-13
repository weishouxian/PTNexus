import { inject } from 'vue'
import type {
  ComputedRef,
  InjectionKey,
  Ref,
  WritableComputedRef,
} from 'vue'

export interface TitleComponent {
  key: string
  value: string
}

/** 一条音轨在前端「多音轨预生成标题」里展示所需的最小信息。 */
export interface AudioTrackPreview {
  codec_key: string
  display: string
  bit_rate_kbps: number
  channels: number
  index: number
}

/** 按某条音轨策略预生成的标题。 */
export interface AudioTitlePreview {
  policy: number
  label: string
  codec_key: string
  title: string
}

export interface ReverseMappings {
  type: Record<string, string>
  medium: Record<string, string>
  video_codec: Record<string, string>
  audio_codec: Record<string, string>
  resolution: Record<string, string>
  source: Record<string, string>
  team: Record<string, string>
  tags: Record<string, string>
}

export interface StandardizedParams {
  type: string
  medium: string
  video_codec: string
  audio_codec: string
  resolution: string
  team: string
  source: string
  tags: string[]
  official_site?: string
}

export type ScreenshotReviewStatus = 'none' | 'pending' | 'confirmed'

export type StandardParamKey = Exclude<keyof StandardizedParams, 'tags' | 'official_site'>

export interface IntroData {
  statement: string
  poster: string
  body: string
  screenshots: string
  removed_ardtudeclarations: string[]
}

export interface TorrentData {
  seed_id: string | null
  title_components: TitleComponent[]
  /** 多音轨种子解析出的音轨列表（>1 条时由 parse_title 返回，用于预生成标题）。 */
  audio_tracks?: AudioTrackPreview[]
  /** 后端按音轨策略（第一条/码率最高/规格最高）决策出的 codec_key，作为前端重拼标题的权威来源。 */
  audio_title_previews?: AudioTitlePreview[]
  original_main_title: string
  subtitle: string
  imdb_link: string
  douban_link: string
  tmdb_link: string
  bangumi_link: string
  screenshot_review_status: ScreenshotReviewStatus
  intro: IntroData
  mediainfo: string
  source_params: Record<string, unknown>
  standardized_params: StandardizedParams
  final_publish_parameters: Record<string, string>
  complete_publish_params: Record<string, unknown>
  raw_params_for_preview: Record<string, unknown>
  skip_restricted_check?: boolean
  official_site?: string
  resource_info?: {
    title: string
    year: string
    country: string
    douban_id: string
    imdb_id: string
    tmdb_id: string
    poster_url: string
    summary: string
    screenshots: string
  }
}

export interface BdinfoProgress {
  visible: boolean
  percent: number
  currentFile: string
  elapsedTime: string
  remainingTime: string
}

export interface SiteStatus {
  name: string
  site: string
  /** 站点根地址（如 springsunday.net），用于跳转站内搜索页。 */
  base_url?: string
  has_cookie: boolean
  has_passkey: boolean
  is_source: boolean
  is_target: boolean
  can_publish: boolean
  /** 站点设置里是否开启了发布前查重（/api/sites/status 返回），用于展示「查重」标记 */
  dupe_check_enabled?: boolean
  /** 站点自定义标签（站点管理里配置），发布时按标签一键勾选站点。 */
  tags?: string[]
  uses_public_publisher?: boolean
  uses_public_extractor?: boolean
  forbidden_transfer_sites?: string[]
  /** 允许官组资源回传到本站（sites_data.json:allow_official_backflow），默认 false。 */
  allow_official_backflow?: boolean
}

export type PublishDisplayStatus =
  | 'waiting'
  | 'publishing'
  | 'success'
  | 'warning'
  | 'error'
  | 'paused'

export interface AutoAddResult {
  success: boolean
  message?: string
  downloader_id?: string
  limit_reached?: boolean
  [key: string]: unknown
}

export type PublishDisplayResult = {
  siteName: string
  displayStatus: PublishDisplayStatus
  success?: boolean
  url?: string | null
  logs?: string
  message?: string
  isExisted?: boolean
  // raw fields from backend responses (used by CrossSeedPanel)
  is_existing_torrent?: boolean
  pre_check?: boolean
  limit_reached?: boolean
  /** 本次发布被 dupe 查重拦截（后端 PreCheckError.Meta 回传）。 */
  dupe_blocked?: boolean
  /** 命中 dupe 时所用的站点检索地址，供「查重地址」跳转。 */
  dupe_search_url?: string
  /** 命中的重复种子详情页地址，供「重复种子」跳转。 */
  dupe_torrent_url?: string
  /** 本次发布是「候选申请」而非正式发种（站点只有候选权限时走这条路径） */
  offer_mode?: boolean
  auto_add_result?: AutoAddResult | null
  auto_edit_result?: { success?: boolean } | null
  downloaderStatus?: { success: boolean; message?: string; downloaderName?: string } | null
}

export type ElButtonType =
  | 'default'
  | 'primary'
  | 'success'
  | 'warning'
  | 'danger'
  | 'info'
  | 'text'

export interface ProgressCounter {
  current: number
  total: number
}

export interface LimitAlert {
  visible: boolean
  title: string
  message: string
}

// 分波发布（设置了发种间隔）时的整体进度汇总：已发布多少、还剩多少在队列中待发布。
export interface PublishWaveSummary {
  /** 已处理完成的站点数（含成功 / 失败 / 跳过）。 */
  published: number
  /** 仍在队列中等待后续波次发布的站点数。 */
  remaining: number
  /** 目标站点总数。 */
  total: number
  /** 每波并发站点数。 */
  perWave: number
  /** 波间隔（分钟）。 */
  intervalMinutes: number
}

export interface TagOption {
  label: string
  value: string
}

export interface CrossSeedPanelContext {
  // Step state
  steps: Array<{ title: string }>
  activeStep: Ref<number>
  activeTab: Ref<string>

  // Core data
  torrentData: Ref<TorrentData>
  reverseMappings: Ref<ReverseMappings>

  // Step 0
  filteredTitleComponents: ComputedRef<TitleComponent[]>
  initialTitleComponents: ComputedRef<TitleComponent[]>
  /** 多音轨种子的 3 个预生成标题（第一条音轨 / 码率最高 / 规格最高），随标题组件编辑实时联动。 */
  audioTitlePreviews: ComputedRef<AudioTitlePreview[]>
  unrecognizedValue: WritableComputedRef<string>
  invalidStandardParams: ComputedRef<string[]>
  reparseTitle: () => Promise<void>
  isReparsing: Ref<boolean>
  handleTeamInput: (param: TitleComponent, val: string) => void
  allTagOptions: ComputedRef<TagOption[]>
  invalidTagsList: ComputedRef<string[]>
  isRestrictedTag: (tag: string) => boolean
  getTagType: (tag: string) => 'danger' | 'info'
  handleTagClose: (tag: string) => void
  refreshPosters: () => Promise<void>
  isRefreshingPosters: Ref<boolean>
  posterErrorMessage: Ref<string>
  posterImages: ComputedRef<string[]>
  getProxyImageUrl: (url: string) => string
  /** 生成用于预览的缩略图 URL：pixhost 原图转缩略图，其余走代理逻辑。 */
  getThumbImageUrl: (url: string) => string
  /** 将 pixhost 原图直链转换为缩略图直链（非 pixhost 原样返回）。 */
  toPixhostThumbnail: (url: string) => string
  /** 仅 pixhost 原图返回缩略图直链（非 pixhost 返回空串），用于「原图下方跟缩略图」布局。 */
  getPixhostThumbnailOnly: (url: string) => string
  handleImageErrorWithProxy: (url: string, type: 'poster' | 'screenshot', index: number) => void
  /** 缩略图加载失败时回退原图（pixhost 缩略图专用，其余走代理逻辑）。 */
  handleThumbErrorWithFallback: (url: string, type: 'poster' | 'screenshot', index: number) => void
  refreshScreenshots: () => Promise<void>
  isRefreshingScreenshots: Ref<boolean>
  screenshotCount: Ref<number>
  confirmScreenshotReview: () => Promise<void>
  isConfirmingScreenshotReview: Ref<boolean>
  isScreenshotReviewPending: ComputedRef<boolean>
  screenshotImages: ComputedRef<string[]>
  refreshIntro: () => Promise<void>
  isRefreshingIntro: Ref<boolean>
  refreshMediainfo: () => Promise<void>
  isRefreshingMediainfo: Ref<boolean>
  bdinfoProgress: Ref<BdinfoProgress>
  discSize: Ref<number>
  formatFileSize: (size: number) => string
  runInBackground: () => void
  stopBDInfoSSE: (showNotification?: boolean | Event) => void
  filteredDeclarationsCount: ComputedRef<number>
  filteredDeclarationsList: ComputedRef<string[]>

  // Step 1
  getMappedValue: (category: StandardParamKey) => string
  getMappedTags: () => string[]
  filteredTags: ComputedRef<string[]>
  parseBBCode: (text?: string | null) => string

  // Step 2
  autoUpdateExistingTorrent: Ref<boolean>
  autoAddExistingToDownloader: Ref<boolean>
  saveAutoAddExistingSetting: () => Promise<void>
  saveAutoUpdateExistingTorrentSetting: () => Promise<void>
  isUbitsDisabled: ComputedRef<boolean>
  allSitesStatus: Ref<SiteStatus[]>
  selectedTargetSites: Ref<string[]>
  publishIntervalMinutes: Ref<number>
  /** 本次发布种子的体积文本（列表行已知大小优先，其次 MediaInfo/BDInfo 解析），未知时为空串。 */
  seedSizeText: ComputedRef<string>
  selectAllTargetSites: () => void
  clearAllTargetSites: () => void
  getButtonType: (site: SiteStatus) => ElButtonType
  isTargetSiteSelectable: (siteName: string) => boolean
  isTransferForbidden: (siteName: string) => boolean
  /** 官组资源回传到它自己的官种站（被硬规则拦截，非禁转黑名单命中）。 */
  isOfficialBackflowBlocked: (siteName: string) => boolean
  toggleSiteSelection: (siteName: string) => void
  isAutoUpdateHighlightSite: (site: SiteStatus) => boolean
  isIloliconSite: (site: SiteStatus) => boolean
  isCurrentSeedAnimationRelated: ComputedRef<boolean>

  // Step 3
  publishProgress: Ref<ProgressCounter>
  downloaderProgress: Ref<ProgressCounter>
  limitAlert: Ref<LimitAlert>
  publishWaveSummary: ComputedRef<PublishWaveSummary | null>
  groupedResults: ComputedRef<PublishDisplayResult[][]>
  showSiteLog: (siteName: string, logs: string | undefined) => void
  filterUploadedParam: (url: string) => string
  hasValidUrlsInRow: (row: PublishDisplayResult[]) => boolean
  openAllSitesInRow: (row: PublishDisplayResult[]) => void
  getValidUrlsCount: (row: PublishDisplayResult[]) => number
  /** 对 dupe 拦截的站点强制再发布一次（二次确认后跳过查重）。 */
  forceRepublishSite: (siteName: string) => Promise<void>
  /** 正在强制发布的站点名，用于按钮 loading。 */
  forceRepublishingSite: Ref<string>
  /** 发布成功但自动加入下载器失败的站点：单站一键重新添加（只加种子，不会再次发种）。 */
  reAddSiteToDownloader: (siteName: string, options?: { silent?: boolean }) => Promise<boolean>
  /** 一键把全部「加种失败」的站点逐个重新添加。 */
  reAddFailedSitesToDownloader: () => Promise<void>
  /** 正在重新添加的站点名，用于卡片按钮 loading。 */
  reAddingSites: Ref<string[]>
  /** 批量重新添加进行中。 */
  isReAddingFailedSites: Ref<boolean>
  /** 当前可一键重试的失败站点名列表。 */
  failedDownloaderSites: ComputedRef<string[]>

  // Footer
  showCompleteButton: ComputedRef<boolean>
  isLoading: Ref<boolean>
  isEnqueueing: Ref<boolean>
  isNextButtonDisabled: ComputedRef<boolean>
  nextButtonTooltipContent: ComputedRef<string>
  /** 按当前标题组件重拼的发布标题（发布前字符集校验用）。 */
  publishTitlePreview: ComputedRef<string>
  /** 发布标题里出现的中文字符（去重）；非空即禁止发种，UI 需标红。 */
  titleChineseChars: ComputedRef<string[]>
  /** 标题含中文时的警告文案（无问题为空串）。 */
  titleChineseWarning: ComputedRef<string>
  handleCancelClick: () => void
  goToPublishPreviewStep: () => void
  /** 步骤 1（发布参数预览）直接进入步骤 2（选择发布站点），不再要求先滚到底。 */
  goToSelectSiteStep: () => Promise<void>
  handlePreviousStep: () => void
  /** 步骤 2（选择发布站点）返回步骤 0「核对种子详情」编辑页。 */
  handleBackToEditStep: () => void
  handleCompleteClick: () => void
  handleEnqueue: () => Promise<void>
  handlePublish: () => Promise<void>
  syncResourceInfo: Ref<boolean>
}

export const crossSeedPanelContextKey: InjectionKey<CrossSeedPanelContext> = Symbol(
  'crossSeedPanelContext',
)

export function useCrossSeedPanelContext(): CrossSeedPanelContext {
  const ctx = inject(crossSeedPanelContextKey)
  if (!ctx) {
    throw new Error('useCrossSeedPanelContext must be used within CrossSeedPanel')
  }
  return ctx
}
