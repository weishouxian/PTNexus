<template>
  <div class="publish-logs-view">
    <el-alert
      v-if="error"
      :title="error"
      type="error"
      show-icon
      :closable="false"
      style="margin: 0; border-radius: 0"
    />

    <!-- 加种补偿概况：发布成功但种子没进下载器的记录（站点有种子、本地 0 做种） -->
    <div class="auto-add-stats">
      <button
        v-for="card in autoAddStatCards"
        :key="card.value"
        type="button"
        class="auto-add-stat-card"
        :class="[`is-${card.tone}`, { 'is-active': autoAddStatusFilter === card.value }]"
        @click="selectAutoAddStat(card.value)"
      >
        <span class="auto-add-stat-value">{{ card.count }}</span>
        <span class="auto-add-stat-label">{{ card.label }}</span>
      </button>
      <span class="auto-add-stats-hint">
        站点已发布、种子没进下载器的记录会自动按 30 分钟 → 1 小时 → 3 小时 → 6 小时重试
      </span>
    </div>

    <div class="search-and-controls glass-table">
      <MobileFilterCollapse>
      <el-input
        v-model="searchQuery"
        placeholder="搜索标题/副标题/种子ID/站点/触发/场景..."
        clearable
        class="search-input"
        style="width: 320px; margin-right: 15px"
        @keyup.enter="applyFilters"
      />

      <el-date-picker
        v-model="timeRange"
        type="datetimerange"
        range-separator="至"
        start-placeholder="开始时间"
        end-placeholder="结束时间"
        value-format="YYYY-MM-DD HH:mm:ss"
        style="width: 360px; margin-right: 15px"
        @change="applyFilters"
      />

      <el-select
        v-model="sceneFilter"
        placeholder="场景"
        clearable
        style="width: 140px; margin-right: 15px"
      >
        <el-option label="一种多站" value="multi_site" />
        <el-option label="一站多种" value="multi_torrent" />
        <el-option label="自动发种" value="auto_seed" />
        <el-option label="定时发种" value="scheduled_seeding" />
      </el-select>

      <el-input
        v-model="queueGroupFilter"
        placeholder="队列分组ID"
        clearable
        style="width: 170px; margin-right: 15px"
        @keyup.enter="applyFilters"
      />

      <el-select
        v-model="statusFilter"
        placeholder="发布状态"
        clearable
        style="width: 160px; margin-right: 15px"
      >
        <el-option label="待发布" value="queued" />
        <el-option label="发布成功" value="success" />
        <el-option label="发布失败" value="failed" />
        <el-option label="已过滤" value="filtered" />
        <el-option label="已存在" value="exists" />
        <el-option label="已编辑" value="edited" />
        <el-option label="已取消" value="cancelled" />
        <el-option label="已作废" value="invalidated" />
        <el-option label="预检查限制" value="pre_check_limit" />
      </el-select>

      <el-select
        v-model="autoAddStatusFilter"
        placeholder="加种补偿"
        clearable
        style="width: 150px; margin-right: 15px"
      >
        <el-option label="待补偿" value="pending" />
        <el-option label="已加入" value="ok,shared" />
        <el-option label="已放弃" value="abandoned" />
        <el-option label="已忽略" value="ignored" />
      </el-select>

      <el-input
        v-model="sourceSiteFilter"
        placeholder="源站点"
        clearable
        style="width: 140px; margin-right: 15px"
        @keyup.enter="applyFilters"
      />

      <el-input
        v-model="targetSiteFilter"
        placeholder="目标站点"
        clearable
        style="width: 140px; margin-right: 15px"
        @keyup.enter="applyFilters"
      />

      <el-button type="primary" plain @click="applyFilters">查询</el-button>
      <el-button type="danger" plain style="margin-left: 8px" @click="clearFilters">清空</el-button>
      <el-button
        type="success"
        plain
        style="margin-left: 8px"
        :loading="exportingLogs"
        @click="exportLogs"
      >
        导出 CSV
      </el-button>
      </MobileFilterCollapse>
      <el-button
        type="danger"
        plain
        style="margin-left: 8px"
        :loading="clearingLogs"
        @click="clearAllLogs"
      >
        清空日志
      </el-button>
      <el-button
        type="warning"
        plain
        style="margin-left: 8px"
        :disabled="selectedReAddRows.length === 0"
        @click="batchReAddSelected"
      >
        批量补偿{{ selectedReAddRows.length > 0 ? ` (${selectedReAddRows.length})` : '' }}
      </el-button>
      <el-button
        plain
        style="margin-left: 8px"
        :disabled="selectedPendingRows.length === 0"
        @click="batchIgnoreSelected"
      >
        忽略{{ selectedPendingRows.length > 0 ? ` (${selectedPendingRows.length})` : '' }}
      </el-button>

      <div class="pagination-controls" v-if="total > 0">
        <el-pagination
          v-model:current-page="currentPage"
          v-model:page-size="pageSize"
          :page-sizes="[5, 10, 20, 50, 100]"
          :total="total"
          :layout="paginationLayout"
          :pager-count="isMobile ? 5 : 7"
          :small="isMobile"
          @size-change="handleSizeChange"
          @current-change="handleCurrentChange"
          background
        />
      </div>
    </div>

    <div v-if="!isMobile" class="table-container">
      <el-table
        ref="tableRef"
        :data="rows"
        row-key="id"
        v-loading="loading"
        border
        style="width: 100%"
        height="100%"
        empty-text="暂无发种日志"
        class="glass-table"
        @selection-change="handleSelectionChange"
      >
        <el-table-column type="selection" width="45" />
        <el-table-column label="加入时间" width="150" align="center">
          <template #default="scope">
            <div class="datetime-cell">{{ formatDateTimeTwoLines(scope.row.created_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="150" align="center">
          <template #default="scope">
            <div class="datetime-cell">{{ formatDateTimeTwoLines(scope.row.updated_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="场景" width="110" align="center">
          <template #default="scope">
            {{ formatScene(scope.row.scene) }}
          </template>
        </el-table-column>
        <el-table-column label="触发" width="120" align="center">
          <template #default="scope">
            {{ formatTrigger(scope.row.trigger) }}
          </template>
        </el-table-column>
        <el-table-column prop="source_site" label="源站" width="90" align="center" />
        <el-table-column prop="target_site" label="目标站" width="90" align="center" />
        <el-table-column prop="torrent_id" label="ID" width="90" align="center" show-overflow-tooltip />

        <el-table-column label="标题" min-width="360">
          <template #default="scope">
            <div class="title-cell">
              <div class="subtitle-line" :title="scope.row.subtitle">{{ scope.row.subtitle || '' }}</div>
              <div class="main-title-line" :title="scope.row.title">{{ scope.row.title || '' }}</div>
            </div>
          </template>
        </el-table-column>

        <el-table-column label="大小" width="100" align="center">
          <template #default="scope">
            <span :title="scope.row.size ? `${scope.row.size} 字节` : ''">
              {{ scope.row.size_formatted || '-' }}
            </span>
          </template>
        </el-table-column>

        <el-table-column label="发布状态" width="120" align="center">
          <template #default="scope">
            <div class="status-tags">
              <el-tag :type="publishStatusTagType(scope.row.status)" size="small">
                {{ formatPublishStatus(scope.row.status) }}
              </el-tag>
            </div>
          </template>
        </el-table-column>

        <!-- 失败原因：从日志里抽出「发布结果 / 站点错误提示」那一行，免得每次都要点开整段日志找原因 -->
        <el-table-column label="失败原因" min-width="240" show-overflow-tooltip>
          <template #default="scope">
            <span v-if="failureReason(scope.row)" class="failure-reason">
              {{ failureReason(scope.row) }}
            </span>
            <span v-else class="text-muted">-</span>
          </template>
        </el-table-column>

        <el-table-column label="下载器" width="230" align="center">
          <template #default="scope">
            <div class="downloader-cell">
              <el-tag
                v-if="scope.row.status !== 'queued' && scope.row.status !== 'cancelled'"
                :type="downloaderTagType(scope.row)"
                size="small"
                :style="downloaderTagStyle(scope.row)"
              >
                {{ formatDownloaderStatus(scope.row) }}
              </el-tag>
              <el-tag
                v-if="formatAutoAddStatus(scope.row)"
                :type="autoAddTagType(scope.row)"
                size="small"
                effect="plain"
                :title="rowAutoAddHint(scope.row)"
              >
                {{ formatAutoAddStatus(scope.row) }}
              </el-tag>
              <el-button
                v-if="canReAddToDownloader(scope.row)"
                link
                type="primary"
                size="small"
                title="发布已成功，种子没进下载器；点击立即重新添加"
                @click="openReAddDialog(scope.row)"
              >
                补偿
              </el-button>
              <div v-if="rowAutoAddHint(scope.row)" class="auto-add-next">
                {{ rowAutoAddHint(scope.row) }}
              </div>
            </div>
          </template>
        </el-table-column>

        <el-table-column label="操作" width="170" align="center" fixed="right">
          <template #default="scope">
            <div class="action-buttons">
              <el-button size="small" type="primary" @click="openLogs(scope.row)">日志</el-button>
              <el-button
                size="small"
                type="success"
                style="margin-left: 5px"
                :disabled="!scope.row.result_url"
                @click="openResultURL(scope.row)"
              >
                打开
              </el-button>
              <el-button
                size="small"
                type="danger"
                style="margin-left: 5px"
                @click="deleteSingleLog(scope.row)"
              >
                删除
              </el-button>
            </div>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <!-- 手机端：同一条记录渲染成卡片，桌面端用上面的表格 -->
    <div v-else v-loading="loading" class="mobile-log-list pt-mobile-cards">
      <div v-for="row in rows" :key="row.id" class="pt-m-card">
        <div class="pt-m-card__head">
          <div class="pt-m-card__head-main">
            <el-checkbox
              class="pt-m-card__checkbox"
              :model-value="isCardSelected(row)"
              @change="toggleCardSelection(row)"
            />
            <div class="card-title-block">
              <div class="pt-m-card__title">{{ row.title || '（无标题）' }}</div>
              <div v-if="row.subtitle" class="pt-m-card__sub">{{ row.subtitle }}</div>
            </div>
          </div>
          <el-tag :type="publishStatusTagType(row.status)" size="small">
            {{ formatPublishStatus(row.status) }}
          </el-tag>
        </div>

        <div class="pt-m-card__tags">
          <el-tag size="small" type="info" effect="plain">{{ formatScene(row.scene) }}</el-tag>
          <el-tag size="small" type="info" effect="plain">{{ formatTrigger(row.trigger) }}</el-tag>
          <el-tag v-if="row.target_site" size="small" effect="plain">{{ row.target_site }}</el-tag>
          <el-tag v-if="row.size_formatted" size="small" type="info" effect="plain">
            {{ row.size_formatted }}
          </el-tag>
        </div>

        <div class="pt-m-card__rows">
          <div class="pt-m-card__row">
            <span class="pt-m-card__label">源站 → 目标</span>
            <span class="pt-m-card__value">
              {{ row.source_site || '-' }} → {{ row.target_site || '-' }}
            </span>
          </div>
          <div class="pt-m-card__row">
            <span class="pt-m-card__label">种子 ID</span>
            <span class="pt-m-card__value">{{ row.torrent_id || '-' }}</span>
          </div>
          <div class="pt-m-card__row">
            <span class="pt-m-card__label">加入时间</span>
            <span class="pt-m-card__value">{{ formatDateTimeOneLine(row.created_at) }}</span>
          </div>
          <div class="pt-m-card__row">
            <span class="pt-m-card__label">更新时间</span>
            <span class="pt-m-card__value">{{ formatDateTimeOneLine(row.updated_at) }}</span>
          </div>
          <div class="pt-m-card__row">
            <span class="pt-m-card__label">下载器</span>
            <span class="pt-m-card__value downloader-cell">
              <el-tag
                v-if="row.status !== 'queued' && row.status !== 'cancelled'"
                :type="downloaderTagType(row)"
                size="small"
                :style="downloaderTagStyle(row)"
              >
                {{ formatDownloaderStatus(row) }}
              </el-tag>
              <el-tag
                v-if="formatAutoAddStatus(row)"
                :type="autoAddTagType(row)"
                size="small"
                effect="plain"
              >
                {{ formatAutoAddStatus(row) }}
              </el-tag>
              <el-button
                v-if="canReAddToDownloader(row)"
                link
                type="primary"
                size="small"
                title="发布已成功，种子没进下载器；点击立即重新添加"
                @click="openReAddDialog(row)"
              >
                补偿
              </el-button>
              <span v-if="rowAutoAddHint(row)" class="auto-add-next">{{ rowAutoAddHint(row) }}</span>
            </span>
          </div>
          <div v-if="failureReason(row)" class="pt-m-card__row">
            <span class="pt-m-card__label">失败原因</span>
            <span class="pt-m-card__value failure-reason">{{ failureReason(row) }}</span>
          </div>
        </div>

        <div class="pt-m-card__actions">
          <el-button size="small" type="primary" @click="openLogs(row)">日志</el-button>
          <el-button
            size="small"
            type="success"
            :disabled="!row.result_url"
            @click="openResultURL(row)"
          >
            打开
          </el-button>
          <el-button size="small" type="danger" @click="deleteSingleLog(row)">删除</el-button>
        </div>
      </div>
      <div v-if="!loading && rows.length === 0" class="pt-m-card__empty">暂无发种日志</div>
    </div>

    <el-dialog
      v-model="reAddDialogVisible"
      title="重新添加到下载器"
      width="440px"
      :close-on-click-modal="false"
    >
      <div class="re-add-dialog-body">
        <div class="re-add-line">
          <span class="re-add-label">目标站点</span>
          <span>{{ reAddRow?.target_site || '-' }}</span>
        </div>
        <div class="re-add-line">
          <span class="re-add-label">种子标题</span>
          <span class="re-add-title" :title="reAddRow?.title || ''">{{ reAddRow?.title || '-' }}</span>
        </div>
        <div class="re-add-line">
          <span class="re-add-label">下载器</span>
          <el-select
            v-model="reAddDownloaderId"
            placeholder="请选择下载器"
            style="flex: 1"
            filterable
          >
            <el-option
              v-for="item in reAddDownloaderOptions"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </div>
        <div class="re-add-hint">
          仅重新下载站点种子并加入下载器，不会再次向站点发种。
        </div>
      </div>
      <template #footer>
        <el-button @click="reAddDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="reAddSubmitting" @click="submitReAdd">
          重新添加
        </el-button>
      </template>
    </el-dialog>

    <LogViewerCard v-model="dialogVisible" :title="dialogTitle" :content="dialogContent" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import axios from 'axios'
import { useTorrentsViewState } from '@/stores/torrentsViewState'
import { useGlobalDownloaderStore } from '@/stores/globalDownloader'
import LogViewerCard from '@/components/LogViewerCard.vue'
import MobileFilterCollapse from '@/components/MobileFilterCollapse.vue'
import type { Downloader } from '@/types'
import { ElMessage } from '@/utils/uiNotify'
import { resolvePublishFailureReason } from '@/utils/publishReason'
import { useIsMobile } from '@/utils/useIsMobile'

const emits = defineEmits(['ready'])

type PublishLogRow = {
  id: number | string
  created_at: string
  updated_at: string
  scene: string
  trigger: string
  source_site: string
  target_site: string
  torrent_id: number | string
  title?: string | null
  subtitle?: string | null
  status: string
  result_url?: string | null
  queue_task_id?: number | string | null
  logs?: string | null
  auto_add_result?: string | null
  /** 加种补偿状态：空=未涉及 / ok / shared / failed / retrying / abandoned / ignored */
  auto_add_status?: string | null
  auto_add_attempts?: number | null
  auto_add_error?: string | null
  auto_add_next_at?: string | null
  /** 种子体积（字节）与人类可读文本，由后端按 torrent_id 关联 seed_parameters.hash → torrents.size 得到；0/空表示未取到。 */
  size?: number | null
  size_formatted?: string | null
  [key: string]: unknown
}

type ParsedAutoAddResult = {
  success: boolean
  message: string
  downloaderName: string
  downloaderId: string
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null

const loading = ref(false)
const error = ref('')

const torrentsViewState = useTorrentsViewState()
const globalDownloader = useGlobalDownloaderStore()
const allDownloadersList = ref<Downloader[]>([])
const route = useRoute()
const router = useRouter()

const rows = ref<PublishLogRow[]>([])
const selectedRows = ref<PublishLogRow[]>([])
const tableRef = ref()
const total = ref(0)
const currentPage = ref(1)
const pageSize = ref(20)

/** 手机端：分页去掉「总条数 / 每页条数」两块，只留翻页，否则一行放不下 */
const isMobile = useIsMobile()
const paginationLayout = computed(() =>
  isMobile.value ? 'prev, pager, next' : 'total, sizes, prev, pager, next',
)

const searchQuery = ref('')
const statusFilter = ref('')
const sceneFilter = ref('')
const queueGroupFilter = ref('')
const sourceSiteFilter = ref('')
const targetSiteFilter = ref('')
/** 加种补偿筛选：pending（failed+retrying）/ ok,shared / abandoned / ignored */
const autoAddStatusFilter = ref('')
/** 时间范围（加入时间 created_at），[开始, 结束]，格式 YYYY-MM-DD HH:mm:ss；空数组表示不限 */
const timeRange = ref<string[]>([])
const exportingLogs = ref(false)

/** 加种补偿计数（顶部卡片）：只统计「站点已发布」的记录，与后端 CountAutoAddStatus 口径一致。 */
type AutoAddStats = {
  pending: number
  ok: number
  shared: number
  failed: number
  retrying: number
  abandoned: number
  ignored: number
}
const autoAddStats = ref<AutoAddStats>({
  pending: 0,
  ok: 0,
  shared: 0,
  failed: 0,
  retrying: 0,
  abandoned: 0,
  ignored: 0,
})

const autoAddStatCards = computed(() => [
  { value: 'pending', label: '待补偿', count: autoAddStats.value.pending, tone: 'danger' },
  { value: 'ok,shared', label: '已加入下载器', count: autoAddStats.value.ok + autoAddStats.value.shared, tone: 'success' },
  { value: 'abandoned', label: '已放弃', count: autoAddStats.value.abandoned, tone: 'warning' },
  { value: 'ignored', label: '已忽略', count: autoAddStats.value.ignored, tone: 'info' },
])

/** 批量补偿只针对「需要补偿」的勾选行，其余行不参与（避免把已加入的记录又加一遍）。 */
const selectedReAddRows = computed(() => selectedRows.value.filter((row) => canReAddToDownloader(row)))

/** 批量忽略只针对「真正待补偿」的行：已放弃/已加入的忽略没有意义。 */
const selectedPendingRows = computed(() =>
  selectedRows.value.filter((row) => {
    const status = String(row?.auto_add_status || '').trim()
    return status === 'failed' || status === 'retrying'
  }),
)

const dialogVisible = ref(false)
const dialogTitle = ref('日志')
const dialogContent = ref('')

/** 「重新添加到下载器」弹窗状态：仅针对已发布成功但自动加入下载器失败的记录。 */
const reAddDialogVisible = ref(false)
const reAddSubmitting = ref(false)
const reAddRow = ref<PublishLogRow | null>(null)
const reAddDownloaderId = ref('')

const reAddDownloaderOptions = computed(() =>
  allDownloadersList.value.filter((item) => item.enabled !== false),
)

let fetchSeq = 0

const readStringSetting = (value: unknown) => {
  if (typeof value === 'string') return value
  if (value === undefined || value === null) return ''
  return String(value)
}

const readTimeRangeFromFilters = (filters: Record<string, unknown>) => {
  const start = readStringSetting(filters.start_time).trim()
  const end = readStringSetting(filters.end_time).trim()
  return start && end ? [start, end] : []
}

/** 当前筛选条件（列表查询与导出共用，保证导出范围与页面筛选一致；不含分页） */
const buildFilterParams = () => ({
  search: searchQuery.value.trim(),
  status: statusFilter.value,
  scene: sceneFilter.value,
  queue_group_id: queueGroupFilter.value.trim(),
  source_site: sourceSiteFilter.value.trim(),
  target_site: targetSiteFilter.value.trim(),
  auto_add_status: autoAddStatusFilter.value.trim(),
  start_time: (timeRange.value?.[0] || '').trim(),
  end_time: (timeRange.value?.[1] || '').trim(),
})

const buildUiSettings = () => ({
  page_size: pageSize.value,
  search_query: searchQuery.value,
  active_filters: {
    status: statusFilter.value,
    scene: sceneFilter.value,
    queue_group_id: queueGroupFilter.value,
    source_site: sourceSiteFilter.value,
    target_site: targetSiteFilter.value,
    auto_add_status: autoAddStatusFilter.value,
    start_time: (timeRange.value?.[0] || '').trim(),
    end_time: (timeRange.value?.[1] || '').trim(),
  },
})

const loadUiSettings = async () => {
  try {
    const response = await axios.get('/api/ui_settings/publish_logs')
    const settings = response.data
    const loadedPageSize = Number(settings?.page_size)
    pageSize.value = Number.isFinite(loadedPageSize) && loadedPageSize > 0 ? loadedPageSize : 20
    searchQuery.value = readStringSetting(settings?.search_query)

    const activeFilters = settings?.active_filters
    if (isRecord(activeFilters)) {
      statusFilter.value = readStringSetting(activeFilters.status)
      sceneFilter.value = readStringSetting(activeFilters.scene)
      queueGroupFilter.value = readStringSetting(activeFilters.queue_group_id)
      sourceSiteFilter.value = readStringSetting(activeFilters.source_site)
      targetSiteFilter.value = readStringSetting(activeFilters.target_site)
      autoAddStatusFilter.value = readStringSetting(activeFilters.auto_add_status)
      timeRange.value = readTimeRangeFromFilters(activeFilters)
    }
  } catch (e) {
    console.error('加载发布日志 UI 设置时出错:', e)
  }
}

const saveUiSettings = async () => {
  try {
    await axios.post('/api/ui_settings/publish_logs', buildUiSettings())
  } catch (e) {
    console.error('无法保存发布日志 UI 设置:', e)
  }
}

const publishStatusTagType = (status: string) => {
  if (status === 'queued') return 'info'
  if (status === 'success') return 'success'
  if (status === 'edited') return 'success'
  if (status === 'exists') return 'warning'
  if (status === 'filtered') return 'warning'
  if (status === 'pre_check_limit') return 'danger'
  if (status === 'cancelled') return 'info'
  if (status === 'invalidated') return 'info'
  if (status === 'failed') return 'danger'
  return 'info'
}

const formatPublishStatus = (status: string) => {
  if (status === 'queued') return '待发布'
  if (status === 'success') return '发布成功'
  if (status === 'failed') return '发布失败'
  if (status === 'filtered') return '已过滤'
  if (status === 'exists') return '已存在'
  if (status === 'edited') return '已编辑'
  if (status === 'pre_check_limit') return '预检查限制'
  if (status === 'cancelled') return '已取消'
  if (status === 'invalidated') return '已作废'
  return status || '未知'
}

const formatTrigger = (trigger: string) => {
  if (trigger === 'queue') return '队列'
  if (trigger === 'manual') return '手动'
  return trigger || '未知'
}

/** 失败记录的失败原因（从日志里抽取，非失败状态返回空串）。 */
const failureReason = (row: PublishLogRow): string =>
  resolvePublishFailureReason(row.status, row.logs, 120)

const formatScene = (scene: string) => {
  if (scene === 'multi_site') return '一种多站'
  if (scene === 'multi_torrent') return '一站多种'
  // 自动发种 / 定时发种的日志同样写进 publish_logs，场景要显示中文而不是裸 key
  if (scene === 'auto_seed') return '自动发种'
  if (scene === 'scheduled_seeding') return '定时发种'
  return scene || '未知'
}

const formatDateTimeTwoLines = (raw: string) => {
  const trimmed = (raw || '').trim()
  if (!trimmed) return '-\n-'

  const parts = trimmed.split(' ')
  if (parts.length >= 2) {
    const datePart = parts[0] || ''
    const timePart = parts[1] || ''
    return `${datePart}\n${timePart}`
  }

  const dt = new Date(trimmed)
  if (!Number.isNaN(dt.getTime())) {
    const yyyy = dt.getFullYear()
    const mm = String(dt.getMonth() + 1).padStart(2, '0')
    const dd = String(dt.getDate()).padStart(2, '0')
    const hh = String(dt.getHours()).padStart(2, '0')
    const mi = String(dt.getMinutes()).padStart(2, '0')
    const ss = String(dt.getSeconds()).padStart(2, '0')
    return `${yyyy}-${mm}-${dd}\n${hh}:${mi}:${ss}`
  }

  return trimmed
}

/** 卡片里时间压成一行，表格用的两行版在窄屏会把卡片撑高 */
const formatDateTimeOneLine = (raw: string) => formatDateTimeTwoLines(raw).replace(/\n/g, ' ')

/** 卡片勾选与表格 selection 共用 selectedRows，批量补偿/忽略按勾选执行 */
const isCardSelected = (row: PublishLogRow) =>
  selectedRows.value.some((item) => String(item.id) === String(row.id))

const toggleCardSelection = (row: PublishLogRow) => {
  if (isCardSelected(row)) {
    selectedRows.value = selectedRows.value.filter((item) => String(item.id) !== String(row.id))
    return
  }
  selectedRows.value = [...selectedRows.value, row]
}

const parseAutoAddResult = (row: PublishLogRow | null | undefined): ParsedAutoAddResult => {
  const raw = String(row?.auto_add_result || '').trim()
  if (!raw) return { success: false, message: '', downloaderName: '', downloaderId: '' }
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!isRecord(parsed)) {
      return { success: false, message: raw, downloaderName: '', downloaderId: '' }
    }
    return {
      success: parsed.success === true,
      message: typeof parsed.message === 'string' ? parsed.message : String(parsed.message || ''),
      downloaderName:
        typeof parsed.downloader_name === 'string' ? parsed.downloader_name : String(parsed.downloader_name || ''),
      downloaderId: typeof parsed.downloader_id === 'string' ? parsed.downloader_id : String(parsed.downloader_id || ''),
    }
  } catch {
    return { success: false, message: raw, downloaderName: '', downloaderId: '' }
  }
}

const deriveDownloaderColor = (seed: string) => {
  const value = (seed || '').trim()
  if (!value) return ''

  let hash = 0
  for (let i = 0; i < value.length; i++) {
    hash = value.charCodeAt(i) + ((hash << 5) - hash)
  }

  const hue = (Math.abs(hash) % 320) + 20
  const saturation = 72
  const lightness = 45
  return `hsl(${hue} ${saturation}% ${lightness}%)`
}

const resolveDownloaderColor = (downloaderId: string, downloaderName: string) => {
  const id = (downloaderId || '').trim()
  if (id) {
    const item = allDownloadersList.value.find((d) => d.id === id)
    const configured = String(item?.color || '').trim()
    if (configured) return configured
    return deriveDownloaderColor(id)
  }

  const name = (downloaderName || '').trim()
  if (name) return deriveDownloaderColor(name)
  return ''
}

const isWaitingDownloaderStatus = (row: PublishLogRow, message: string) =>
  row.status === 'queued' || message.startsWith('等待发布')

const isSkippedDownloaderStatus = (row: PublishLogRow, message: string) =>
  row.status === 'cancelled' || message.startsWith('未执行')

const downloaderTagType = (row: PublishLogRow) => {
  const parsed = parseAutoAddResult(row)
  if (parsed.success) return 'info'
  if ((parsed.message || '').trim().startsWith('未执行')) return 'info'
  return 'info'
}

type DownloaderTagStyle = Record<string, string>

const downloaderTagStyle = (row: PublishLogRow): DownloaderTagStyle => {
  const parsed = parseAutoAddResult(row)
  const message = (parsed.message || '').trim()
  if (isWaitingDownloaderStatus(row, message) || isSkippedDownloaderStatus(row, message)) {
    return {} as DownloaderTagStyle
  }

  let color = ''
  if (parsed.success) {
    color = resolveDownloaderColor(parsed.downloaderId || '', parsed.downloaderName || '')
  } else {
    color = '#f56c6c'
  }

  if (!color) return {} as DownloaderTagStyle

  return {
    '--el-tag-bg-color': color,
    '--el-tag-border-color': color,
    '--el-tag-text-color': '#ffffff',
  }
}

const formatDownloaderStatus = (row: PublishLogRow) => {
  const parsed = parseAutoAddResult(row)
  const message = (parsed.message || '').trim()
  if (isWaitingDownloaderStatus(row, message)) return message || '等待发布'
  if (isSkippedDownloaderStatus(row, message)) return '未执行'
  if (parsed.success) {
    return parsed.downloaderName || parsed.downloaderId || '成功'
  }
  return '失败'
}

const fetchLogs = async (options: { silent?: boolean } = {}) => {
  const silent = options.silent === true
  const currentFetchSeq = ++fetchSeq
  if (!silent) {
    loading.value = true
    error.value = ''
  }
  try {
    const response = await axios.get('/api/publish_logs', {
      params: {
        page: currentPage.value,
        page_size: pageSize.value,
        ...buildFilterParams(),
      },
    })

    if (!response.data?.success) {
      throw new Error(response.data?.message || '获取发种日志失败')
    }

    if (currentFetchSeq !== fetchSeq) return
    rows.value = Array.isArray(response.data.data) ? (response.data.data as PublishLogRow[]) : []
    total.value = Number(response.data.total || 0)
    selectedRows.value = []
    tableRef.value?.clearSelection?.()
    void fetchAutoAddStats()
    if (error.value) {
      error.value = ''
    }
  } catch (e: unknown) {
    if (currentFetchSeq !== fetchSeq) return
    if (!silent) {
      const message = axios.isAxiosError(e)
        ? ((e.response?.data as { message?: string; error?: string } | undefined)?.message ||
          (e.response?.data as { error?: string } | undefined)?.error ||
          e.message)
        : e instanceof Error
          ? e.message
          : '获取发种日志失败'
      error.value = message
    }
  } finally {
    if (!silent && currentFetchSeq === fetchSeq) {
      loading.value = false
    }
  }
}

const fetchAutoAddStats = async () => {
  try {
    const response = await axios.get('/api/publish_logs/auto_add_stats')
    const data = response.data || {}
    if (data.success === false) return
    autoAddStats.value = {
      pending: Number(data.pending || 0),
      ok: Number(data.ok || 0),
      shared: Number(data.shared || 0),
      failed: Number(data.failed || 0),
      retrying: Number(data.retrying || 0),
      abandoned: Number(data.abandoned || 0),
      ignored: Number(data.ignored || 0),
    }
  } catch (e) {
    console.error('获取加种补偿统计失败:', e)
  }
}

/** 点统计卡片直接切筛选：再点一次同卡片等于取消筛选。 */
const selectAutoAddStat = async (value: string) => {
  autoAddStatusFilter.value = autoAddStatusFilter.value === value ? '' : value
  await applyFilters()
}

const applyFilters = async () => {
  currentPage.value = 1
  await fetchLogs()
  void saveUiSettings()
}

/** 按当前筛选条件导出 CSV：列固定为 时间/源站/是否是官种/源站种子地址/目标站/目标站地址/状态 */
const exportLogs = async () => {
  if (exportingLogs.value) return
  exportingLogs.value = true
  try {
    const response = await axios.get('/api/publish_logs/export', {
      params: buildFilterParams(),
      responseType: 'blob',
      timeout: 120000,
    })

    const blob = new Blob([response.data], { type: 'text/csv;charset=utf-8' })
    const contentDisposition = String(response.headers['content-disposition'] || '')
    const utf8Match = contentDisposition.match(/filename\*=UTF-8''([^;]+)/i)
    let fileName = 'publish-logs.csv'
    if (utf8Match?.[1]) {
      try {
        fileName = decodeURIComponent(utf8Match[1])
      } catch {
        fileName = 'publish-logs.csv'
      }
    } else {
      const plainMatch = contentDisposition.match(/filename="?([^";]+)"?/i)
      if (plainMatch?.[1]) fileName = plainMatch[1]
    }

    const fileUrl = window.URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = fileUrl
    link.download = fileName
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    window.URL.revokeObjectURL(fileUrl)

    const exportedCount = Number(response.headers['x-export-count'] || 0)
    ElMessage.success(exportedCount > 0 ? `已导出 ${exportedCount} 条发种日志` : '导出成功')
  } catch (e: unknown) {
    let message = '导出发种日志失败'
    if (axios.isAxiosError(e)) {
      const data = e.response?.data
      if (data instanceof Blob) {
        try {
          const text = await data.text()
          const parsed = JSON.parse(text) as { message?: string }
          if (parsed?.message) message = parsed.message
        } catch {
          // 非 JSON 错误体，沿用默认文案
        }
      } else {
        message =
          (data as { message?: string } | undefined)?.message || e.message || '导出发种日志失败'
      }
    } else if (e instanceof Error) {
      message = e.message
    }
    ElMessage.error(message)
  } finally {
    exportingLogs.value = false
  }
}

const clearFilters = async () => {
  searchQuery.value = ''
  statusFilter.value = ''
  sceneFilter.value = ''
  queueGroupFilter.value = ''
  sourceSiteFilter.value = ''
  targetSiteFilter.value = ''
  autoAddStatusFilter.value = ''
  timeRange.value = []
  currentPage.value = 1
  if (Object.keys(route.query || {}).length > 0) {
    await router.replace({ path: '/publish-logs', query: {} })
  }
  await fetchLogs()
  void saveUiSettings()
}

const handleSizeChange = async (size: number) => {
  pageSize.value = size
  currentPage.value = 1
  await fetchLogs()
  void saveUiSettings()
}

const handleCurrentChange = async (page: number) => {
  currentPage.value = page
  await fetchLogs()
}

const openLogs = (row: PublishLogRow) => {
  dialogTitle.value = `日志 - ${row.target_site || ''}`
  const base = row.logs || ''
  const parsed = parseAutoAddResult(row)
  const message = (parsed.message || '').trim()
  let addon = ''
  if (isWaitingDownloaderStatus(row, message)) {
    addon = `\n\n--- [下载器] ---\n${message || '等待发布'}`
  } else if (isSkippedDownloaderStatus(row, message)) {
    addon = '\n\n--- [下载器] ---\n未执行'
  } else if (parsed.success) {
    const name = parsed.downloaderName || parsed.downloaderId
    addon = `\n\n--- [下载器] ---\n成功${name ? `：${name}` : ''}`
  } else {
    addon = `\n\n--- [下载器] ---\n失败${message ? `：${message}` : ''}`
  }
  dialogContent.value = `${base}${addon}`.trim()
  dialogVisible.value = true
}

const openResultURL = (row: PublishLogRow) => {
  const url = String(row?.result_url || '').trim()
  if (!url) return
  window.open(url, '_blank', 'noopener,noreferrer')
}

/** 已发布成功的日志状态：种子已落在目标站点，只有「添加到下载器」这一步失败，可单独重试。 */
const PUBLISHED_LOG_STATUSES = new Set(['success', 'exists', 'edited'])

const canReAddToDownloader = (row: PublishLogRow) => {
  if (!PUBLISHED_LOG_STATUSES.has(String(row?.status || '').trim())) return false
  if (!String(row?.result_url || '').trim()) return false

  const autoAddStatus = String(row?.auto_add_status || '').trim()
  if (autoAddStatus) {
    // 新口径：按后端的补偿状态判断。ok/shared/retrying 不需要人工再点。
    return autoAddStatus === 'failed' || autoAddStatus === 'abandoned' || autoAddStatus === 'ignored'
  }
  // 历史记录没有 auto_add_status（补列之前写入的）：沿用旧判定。
  return parseAutoAddResult(row).success !== true
}

/** 加种补偿状态的展示文案；空字符串表示不显示（未涉及自动加种 / 已正常加入）。 */
const formatAutoAddStatus = (row: PublishLogRow): string => {
  const status = String(row?.auto_add_status || '').trim()
  if (status === 'failed') return '未加入'
  if (status === 'retrying') return '补偿中'
  if (status === 'abandoned') return '已放弃'
  if (status === 'ignored') return '已忽略'
  if (status === 'shared') return '已有任务'
  return ''
}

const autoAddTagType = (row: PublishLogRow) => {
  const status = String(row?.auto_add_status || '').trim()
  if (status === 'failed') return 'danger'
  if (status === 'retrying') return 'primary'
  if (status === 'abandoned') return 'warning'
  if (status === 'ignored') return 'info'
  if (status === 'shared') return 'success'
  return 'info'
}

/** 待补偿行的补充说明：失败原因 + 下次自动补偿时间。 */
const rowAutoAddHint = (row: PublishLogRow): string => {
  const status = String(row?.auto_add_status || '').trim()
  const errorText = String(row?.auto_add_error || '').trim()
  const nextAt = String(row?.auto_add_next_at || '').trim()
  const attempts = Number(row?.auto_add_attempts || 0)

  if (status === 'retrying') return '补偿进行中…'
  if (status === 'abandoned') {
    const parts = [`已补偿 ${attempts} 次`]
    if (errorText) parts.push(errorText)
    return parts.join('｜')
  }
  if (status === 'ignored') return ''
  if (status !== 'failed') return ''

  const parts: string[] = []
  if (attempts > 0) parts.push(`已试 ${attempts} 次`)
  if (nextAt) parts.push(`下次 ${nextAt.slice(5, 16)}`)
  if (errorText) parts.push(errorText)
  return parts.join('｜')
}

const openReAddDialog = async (row: PublishLogRow) => {
  reAddRow.value = row
  const parsed = parseAutoAddResult(row)
  const originalDownloaderId = (parsed.downloaderId || String(row?.downloader_id || '')).trim()

  let globalDownloaderId = ''
  try {
    globalDownloaderId = (await globalDownloader.loadSelection()).trim()
  } catch {
    globalDownloaderId = String(globalDownloader.selectedDownloaderId || '').trim()
  }

  reAddDownloaderId.value =
    originalDownloaderId || globalDownloaderId || reAddDownloaderOptions.value[0]?.id || ''
  reAddDialogVisible.value = true
}

const submitReAdd = async () => {
  const row = reAddRow.value
  if (!row) return

  const logId = Number(row.id)
  if (!Number.isFinite(logId) || logId <= 0) {
    ElMessage.error('日志 ID 无效')
    return
  }
  if (!reAddDownloaderId.value) {
    ElMessage.warning('请选择下载器')
    return
  }

  reAddSubmitting.value = true
  try {
    const response = await axios.post('/api/publish_logs/re_add_downloader', {
      id: logId,
      downloader_id: reAddDownloaderId.value,
    })
    const data = response.data || {}
    if (data.success) {
      ElMessage.success(data.message || '已重新添加到下载器')
      reAddDialogVisible.value = false
    } else {
      ElMessage.error(data.message || '重新添加到下载器失败')
    }
    // 无论成败都刷新：后端会把最新结果回写到该条日志，刷新后可直接看到真实状态。
    await fetchLogs()
  } catch (e: unknown) {
    const message = axios.isAxiosError(e)
      ? ((e.response?.data as { message?: string } | undefined)?.message || e.message)
      : e instanceof Error
        ? e.message
        : '重新添加到下载器失败'
    ElMessage.error(message)
    await fetchLogs()
  } finally {
    reAddSubmitting.value = false
  }
}

const deleteSingleLog = async (row: PublishLogRow) => {
  const id = Number(row.id)
  if (id <= 0) return
  const isQueued = String(row.status).trim() === 'queued' && Number(row.queue_task_id || 0) > 0
  const confirmMsg = isQueued
    ? '确认删除该日志？关联的队列任务也会被取消。'
    : '确认删除该日志？'
  try {
    await ElMessageBox.confirm(confirmMsg, '删除日志', {
      confirmButtonText: '确定',
      cancelButtonText: '取消',
      type: 'warning',
    })

    const response = await axios.post('/api/publish_logs/delete', { ids: [id] })
    if (!response.data?.success) {
      throw new Error(response.data?.message || '删除失败')
    }

    ElMessage.success(response.data?.message || '删除成功')
    await fetchLogs()
  } catch (error: unknown) {
    if (error === 'cancel' || error === 'close') return
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '删除失败'
    ElMessage.error(message)
  }
}

const handleSelectionChange = (rows: PublishLogRow[]) => {
  selectedRows.value = rows
}

const clearingLogs = ref(false)

// 清空日志：仅保留「待发布」「待补偿」，其余日志全部删除。
const clearAllLogs = async () => {
  if (clearingLogs.value) return

  try {
    await ElMessageBox.confirm(
      '确认清空发种日志？将删除除「待发布」「待补偿」之外的全部日志，此操作不可撤销。',
      '清空日志',
      {
        confirmButtonText: '确定清空',
        cancelButtonText: '取消',
        type: 'warning',
      },
    )

    clearingLogs.value = true
    const response = await axios.post('/api/publish_logs/clear')
    if (!response.data?.success) {
      throw new Error(response.data?.message || '清空失败')
    }

    ElMessage.success(response.data?.message || '日志已清空')
    selectedRows.value = []
    tableRef.value?.clearSelection?.()
    await fetchLogs()
  } catch (error: unknown) {
    if (error === 'cancel' || error === 'close') return
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '清空日志失败'
    ElMessage.error(message)
  } finally {
    clearingLogs.value = false
  }
}

const batchReAddSelected = async () => {
  const targets = selectedReAddRows.value
  if (targets.length === 0) {
    ElMessage.warning('选中的记录里没有「未加入下载器」的项')
    return
  }
  const ids = targets.map((row) => Number(row.id)).filter((id) => id > 0)
  if (ids.length === 0) return

  try {
    await ElMessageBox.confirm(`确认把选中的 ${ids.length} 条种子重新添加到下载器？`, '批量补偿', {
      confirmButtonText: '开始补偿',
      cancelButtonText: '取消',
      type: 'warning',
    })

    const response = await axios.post('/api/publish_logs/re_add_downloader', { ids })
    const data = response.data || {}
    if (data.success === false) {
      throw new Error(data.message || '批量补偿失败')
    }
    ElMessage.success(data.message || `批量补偿完成：成功 ${data.succeeded ?? 0} 条`)
    selectedRows.value = []
    tableRef.value?.clearSelection?.()
    await fetchLogs()
  } catch (error: unknown) {
    if (error === 'cancel' || error === 'close') return
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string } | undefined)?.message || error.message)
      : error instanceof Error
        ? error.message
        : '批量补偿失败'
    ElMessage.error(message)
  }
}

const batchIgnoreSelected = async () => {
  const targets = selectedPendingRows.value
  if (targets.length === 0) {
    ElMessage.warning('选中的记录里没有待补偿的项')
    return
  }
  const ids = targets.map((row) => Number(row.id)).filter((id) => id > 0)
  if (ids.length === 0) return

  try {
    await ElMessageBox.confirm(
      `确认忽略选中的 ${ids.length} 条记录？忽略后不再自动补偿，需要手动点「补偿」才会重试。`,
      '忽略加种补偿',
      { confirmButtonText: '忽略', cancelButtonText: '取消', type: 'warning' },
    )

    const response = await axios.post('/api/publish_logs/auto_add_ignore', { ids })
    const data = response.data || {}
    if (data.success === false) {
      throw new Error(data.message || '忽略失败')
    }
    ElMessage.success(data.message || '已忽略')
    selectedRows.value = []
    tableRef.value?.clearSelection?.()
    await fetchLogs()
  } catch (error: unknown) {
    if (error === 'cancel' || error === 'close') return
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string } | undefined)?.message || error.message)
      : error instanceof Error
        ? error.message
        : '忽略失败'
    ElMessage.error(message)
  }
}

const readQuery = (key: string) => {
  const raw = route.query[key]
  if (Array.isArray(raw)) return String(raw[0] || '')
  if (raw === undefined || raw === null) return ''
  return String(raw)
}

const applyRouteFilters = () => {
  let changed = false

  const queryScene = readQuery('scene').trim()
  const queryStatus = readQuery('status').trim()
  const querySearch = readQuery('search').trim()
  const queryTargetSite = readQuery('target_site').trim()
  const querySourceSite = readQuery('source_site').trim()
  const queryQueueGroupID = readQuery('queue_group_id').trim()

  if (queryScene && sceneFilter.value !== queryScene) {
    sceneFilter.value = queryScene
    changed = true
  }
  if (queryStatus && statusFilter.value !== queryStatus) {
    statusFilter.value = queryStatus
    changed = true
  }
  if (querySearch && searchQuery.value !== querySearch) {
    searchQuery.value = querySearch
    changed = true
  }
  if (querySourceSite && sourceSiteFilter.value !== querySourceSite) {
    sourceSiteFilter.value = querySourceSite
    changed = true
  }
  if (queryTargetSite && targetSiteFilter.value !== queryTargetSite) {
    targetSiteFilter.value = queryTargetSite
    changed = true
  }
  if (queryQueueGroupID && queueGroupFilter.value !== queryQueueGroupID) {
    queueGroupFilter.value = queryQueueGroupID
    changed = true
  }

  return changed
}

onMounted(async () => {
  try {
    const result = await torrentsViewState.fetchDownloadersList(false)
    allDownloadersList.value = result.allDownloadersList || []
  } catch {
    allDownloadersList.value = []
  }

  await loadUiSettings()

  let routeFiltersApplied = false
  if (applyRouteFilters()) {
    currentPage.value = 1
    routeFiltersApplied = true
  }

  await fetchLogs()
  if (routeFiltersApplied) {
    void saveUiSettings()
  }
  emits('ready', fetchLogs)
})

watch(
  () => route.query,
  async () => {
    if (applyRouteFilters()) {
      currentPage.value = 1
      await fetchLogs()
      void saveUiSettings()
    }
  },
)
</script>

<style scoped>
.publish-logs-view {
  height: 100%;
  display: flex;
  flex-direction: column;
  padding: 0;
  box-sizing: border-box;
}

.search-and-controls {
  display: flex;
  align-items: center;
  padding: 10px 15px;
  background-color: #ffffff;
  border-bottom: 1px solid #ebeef5;
}

.pagination-controls {
  flex: 1;
  display: flex;
  justify-content: flex-end;
}

.table-container {
  flex: 1;
  overflow: hidden;
  min-height: 300px;
}

.table-container :deep(.el-table) {
  height: 100%;
}

.table-container :deep(.el-table__body-wrapper) {
  overflow-y: auto;
}

.table-container :deep(.el-table__header-wrapper) {
  overflow-x: hidden;
}

.datetime-cell {
  white-space: pre-line;
  line-height: 1.2;
  font-size: 12px;
}

.status-tags {
  display: flex;
  justify-content: center;
  align-items: center;
  width: 100%;
  height: 100%;
}

/* 失败原因：单行省略，悬浮看全文（完整日志仍走「日志」按钮） */
.failure-reason {
  display: block;
  color: #f56c6c;
  font-size: 12px;
  line-height: 1.4;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.text-muted {
  color: #c0c4cc;
}

.action-buttons {
  display: flex;
  justify-content: center;
  align-items: center;
  width: 100%;
  height: 100%;
}

/* 手机卡片列表：占满表格原来的剩余高度，自己内部滚动 */
.mobile-log-list {
  flex: 1 1 auto;
  min-height: 0;
}

.card-title-block {
  min-width: 0;
}

.downloader-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

@media (max-width: 768px) {
  .mobile-log-list {
    overflow-y: auto;
    -webkit-overflow-scrolling: touch;
  }

  /* 卡片里失败原因折两行即可；表格那套「单行省略」会把原因截得看不见 */
  .mobile-log-list .failure-reason {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    white-space: normal;
  }
}

.title-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.subtitle-line {
  font-size: 12px;
  color: #909399;
  line-height: 1.2;
}
.main-title-line {
  font-size: 13px;
  line-height: 1.25;
  white-space: normal;
}

.re-add-dialog-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.re-add-line {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: #303133;
}

.re-add-label {
  flex: 0 0 64px;
  color: #909399;
}

.re-add-title {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.re-add-hint {
  font-size: 12px;
  color: #909399;
  line-height: 1.4;
}

/* 加种补偿概况：待补偿 / 已加入 / 已放弃 / 已忽略，点卡片直接切筛选 */
.auto-add-stats {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 8px 15px;
  background-color: #ffffff;
  border-bottom: 1px solid #ebeef5;
}

.auto-add-stat-card {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  min-width: 96px;
  padding: 6px 12px;
  border: 1px solid #e4e7ed;
  border-radius: 6px;
  background: #ffffff;
  cursor: pointer;
  transition:
    border-color 0.15s,
    box-shadow 0.15s;
}

.auto-add-stat-card:hover {
  border-color: #c0c4cc;
}

.auto-add-stat-card.is-active {
  border-color: currentColor;
  box-shadow: 0 0 0 1px currentColor inset;
}

.auto-add-stat-value {
  font-size: 18px;
  font-weight: 600;
  line-height: 1.1;
}

.auto-add-stat-label {
  font-size: 12px;
  color: #909399;
}

.auto-add-stat-card.is-danger .auto-add-stat-value {
  color: #f56c6c;
}

.auto-add-stat-card.is-success .auto-add-stat-value {
  color: #67c23a;
}

.auto-add-stat-card.is-warning .auto-add-stat-value {
  color: #e6a23c;
}

.auto-add-stat-card.is-info .auto-add-stat-value {
  color: #909399;
}

.auto-add-stats-hint {
  margin-left: auto;
  font-size: 12px;
  color: #a8abb2;
}

/* 下载器列里的「下次补偿时间/失败原因」：独占一行，不跟标签抢宽度 */
.auto-add-next {
  width: 100%;
  font-size: 11px;
  line-height: 1.3;
  color: #e6a23c;
  word-break: break-all;
}

@media (max-width: 768px) {
  .auto-add-stats-hint {
    display: none;
  }

  .auto-add-stat-card {
    min-width: 72px;
    padding: 4px 8px;
  }

  .auto-add-stat-value {
    font-size: 16px;
  }
}
</style>
