<template>
  <div class="step-container site-selection-container">
    <h3 class="selection-title">请选择要发布的目标站点</h3>
    <p class="selection-subtitle">
      {{
        autoUpdateExistingTorrent
          ? '已存在的站点可被选择并更新。红色站点表示配置不完整。'
          : '已存在的站点已被自动禁用。红色站点表示配置不完整。'
      }}
    </p>
    <!-- 顺序口径：用户按“先点谁”理解成本高，这里显式说明按站点管理的排序序号执行 -->
    <p class="selection-order-hint">发种顺序按「站点管理」里的排序序号执行，与勾选先后无关。</p>

    <!-- 本次发布的种子关键参数：避免为了核对而反复退回编辑页 -->
    <div class="seed-summary-bar">
      <span v-for="item in seedSummaryItems" :key="item.label" class="seed-summary-item">
        <span class="seed-summary-label">{{ item.label }}</span>
        <span :class="['seed-summary-value', { empty: item.empty }]">{{ item.value }}</span>
      </span>
    </div>

    <!-- 禁止转载警告 -->
    <el-alert
      v-if="isUbitsDisabled"
      type="error"
      :closable="false"
      style="width: 410px; margin: 0 auto"
    >
      <template #title>
        <span style="font-weight: 600">禁止转载</span>
      </template>
      <div>
        检测到制作组包含禁止转载的内容，已自动禁用 UBits 站点。<br />
        禁止转载的制作组：CMCT、CMCTV、HDSky、HDSWEB、HDS、HDSTV、HDSPad
      </div>
    </el-alert>

    <div class="select-all-container" style="margin-top: 16px">
      <div class="site-selection-toolbar">
        <div class="toolbar-button-row">
          <el-button-group>
            <el-button type="primary" @click="selectAllTargetSites">全选</el-button>
            <el-button type="info" @click="clearAllTargetSites">清空</el-button>
          </el-button-group>
        </div>
        <div class="toolbar-toggle-row">
          <div class="toolbar-toggle-item">
            <span class="toolbar-toggle-text">目标站点已存在时是否添加到下载器</span>
            <el-switch v-model="autoAddExistingToDownloader" @change="saveAutoAddExistingSetting" />
          </div>
          <div class="toolbar-toggle-item">
            <span class="toolbar-toggle-text auto-update-toggle-text"
              >目标站点已存在时是否更新种子信息</span
            >
            <el-switch
              v-model="autoUpdateExistingTorrent"
              @change="saveAutoUpdateExistingTorrentSetting"
            />
          </div>
        </div>
        <div class="toolbar-toggle-row toolbar-interval-row">
          <div class="toolbar-toggle-item">
            <el-tooltip placement="top" :hide-after="0">
              <template #content>
                <div style="max-width: 320px; line-height: 1.6">
                  同一条种子发往多个目标站时的错峰节奏。<br />
                  <b>填 0</b>：沿用「设置 → 下载器」里该下载器的发布节奏（默认行为）。<br />
                  <b>填大于 0</b>：本次发布按此间隔错峰，每 N 分钟发一波；每波发几个站仍取该下载器的「并发数」。<br />
                  对「立即发布」与「加入下载器发布队列」都生效；加入队列时按当前下载器排入它自己的队列时间轴。
                </div>
              </template>
              <span class="toolbar-toggle-text interval-label">发种间隔时间</span>
            </el-tooltip>
            <el-input-number
              v-model="publishIntervalMinutes"
              :min="0"
              :max="1440"
              :step="1"
              size="small"
              controls-position="right"
              class="interval-input"
            />
            <span class="toolbar-toggle-text">分钟</span>
            <span v-if="publishIntervalMinutes > 0" class="interval-hint">
              已覆盖下载器节奏（每 {{ publishIntervalMinutes }} 分钟一波）
            </span>
          </div>
        </div>
      </div>
    </div>
    <div class="toolbar-tag-row">
      <SiteTagChips
        :sites="tagSiteItems"
        :selected="selectedTargetSites"
        @apply="applyTagSites"
        @remove="removeTagSites"
      />
    </div>
    <div class="site-buttons-group">
      <el-button
        v-for="site in allSitesStatus.filter((s) => s.is_target)"
        :key="site.name"
        class="site-button"
        :type="getButtonType(site)"
        :plain="!site.has_cookie"
        :disabled="site.can_publish === false || !isTargetSiteSelectable(site.name)"
        @click="toggleSiteSelection(site.name)"
      >
        <span
          :class="{
            'site-name-highlight': isAutoUpdateHighlightSite(site),
            'site-name-highlight-selected':
              isAutoUpdateHighlightSite(site) && selectedTargetSites.includes(site.name),
          }"
          >{{ site.name }}</span
        >
        <!-- 站点已开启发布前查重：提供入口直达该站点的查重设置（不触发站点的选中/取消） -->
        <span
          v-if="site.dupe_check_enabled"
          class="dupe-badge"
          title="该站点已开启发布前查重，点击前往查重设置"
          @click.stop="openDupeSettings(site.name)"
          >查重</span
        >
        <el-tooltip
          v-if="site.can_publish === false"
          content="该站点已设置为不可发种，请在站点管理中修改"
          placement="top"
        >
          <el-icon style="margin-left: 4px; color: #909399">
            <InfoFilled />
          </el-icon>
        </el-tooltip>
        <el-tooltip
          v-else-if="site.name === 'ubits' && !isTargetSiteSelectable(site.name)"
          content="该制作组禁止转载到 uBits 站点"
          placement="top"
        >
          <el-icon style="margin-left: 4px; color: #f56c6c">
            <InfoFilled />
          </el-icon>
        </el-tooltip>
        <el-tooltip
          v-else-if="isOfficialBackflowBlocked(site.name)"
          content="该种子是本站官组资源（官种），不允许回传到官种站自身"
          placement="top"
        >
          <el-icon style="margin-left: 4px; color: #f56c6c">
            <InfoFilled />
          </el-icon>
        </el-tooltip>
        <el-tooltip
          v-else-if="isTransferForbidden(site.name)"
          content="该种子的官种站已禁止转种到此站点"
          placement="top"
        >
          <el-icon style="margin-left: 4px; color: #f56c6c">
            <InfoFilled />
          </el-icon>
        </el-tooltip>
        <el-tooltip
          v-else-if="isIloliconSite(site) && !isCurrentSeedAnimationRelated"
          content="ilolicon 仅支持动漫/动画内容，当前种子已自动禁用"
          placement="top"
        >
          <el-icon style="margin-left: 4px; color: #f56c6c">
            <InfoFilled />
          </el-icon>
        </el-tooltip>
      </el-button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import axios from 'axios'
import { InfoFilled } from '@element-plus/icons-vue'
import SiteTagChips from '@/components/SiteTagChips.vue'
import { useCrossSeedPanelContext } from './crossSeedPanelContext'
import { orderTargetSitesBySiteList, saveSelectedTargetSites } from '@/utils/targetSites'

const {
  autoUpdateExistingTorrent,
  isUbitsDisabled,
  autoAddExistingToDownloader,
  saveAutoAddExistingSetting,
  saveAutoUpdateExistingTorrentSetting,
  selectAllTargetSites,
  clearAllTargetSites,
  allSitesStatus,
  torrentData,
  getButtonType,
  isTargetSiteSelectable,
  isTransferForbidden,
  isOfficialBackflowBlocked,
  toggleSiteSelection,
  isAutoUpdateHighlightSite,
  selectedTargetSites,
  publishIntervalMinutes,
  seedSizeText,
  getMappedValue,
  isIloliconSite,
  isCurrentSeedAnimationRelated,
} = useCrossSeedPanelContext()

// 顶部信息条：把本次要发出去的种子关键参数摊开显示。
// 取值口径与「发布参数预览」一致（standardized_params 经反向映射表转成展示名），
// 大小取自面板传入的种子体积（列表行优先，其次 MediaInfo/BDInfo 解析）。
const seedSummaryItems = computed(() => {
  const items: Array<{ label: string; value: string }> = [
    { label: '大小', value: String(seedSizeText.value || '').trim() },
    { label: '类型', value: getMappedValue('type') },
    { label: '媒介', value: getMappedValue('medium') },
    { label: '分辨率', value: getMappedValue('resolution') },
    { label: '视频编码', value: getMappedValue('video_codec') },
    { label: '音频编码', value: getMappedValue('audio_codec') },
    { label: '制作组', value: getMappedValue('team') },
  ]
  return items.map((item) => ({
    ...item,
    value: item.value || 'N/A',
    empty: !item.value || item.value === 'N/A',
  }))
})

// 目标站点 + 各自标签：不可发布的站点在标签里也会被排除（disabled）。
const tagSiteItems = computed(() =>
  allSitesStatus.value
    .filter((site) => site.is_target)
    .map((site) => ({
      name: site.name,
      tags: site.tags,
      disabled: site.can_publish === false || !isTargetSiteSelectable(site.name),
    })),
)

// 点击标签：把该标签下的站点追加到已选集合（不清掉已有选择）。
// 合并后按站点列表顺序（= 站点管理的 sort_order）重排，使面板里的选择顺序与真实发布顺序一致。
const applyTagSites = (names: string[]) => {
  if (!names.length) return
  const merged = new Set(selectedTargetSites.value)
  names.forEach((name) => merged.add(name))
  selectedTargetSites.value = orderTargetSitesBySiteList(
    Array.from(merged),
    allSitesStatus.value.filter((s) => s.is_target).map((s) => s.name),
  )
  saveSelectedTargetSites(selectedTargetSites.value)
}

// 再次点击已全选的标签：把这批站点移出已选集合，其余选择保留。
const removeTagSites = (names: string[]) => {
  if (!names.length) return
  const dropped = new Set(names)
  selectedTargetSites.value = selectedTargetSites.value.filter((name) => !dropped.has(name))
  saveSelectedTargetSites(selectedTargetSites.value)
}

// 点击「查重」标记：在新标签页打开该站点的搜索页，带 dupe 校验同款的检索条件。
// 检索 URL 由后端 /api/sites/dupe_search_url 复用 dupe 的检索计划构造（豆瓣优先、IMDb 次之、标题兜底），
// 保证跳转过去看到的与 dupe 校验实际查的一致，且各站 search_area 差异都在后端处理。
// ⚠️ 必须 @click.stop 阻断冒泡（否则会同时触发站点按钮的选中/取消），
// 且必须开新标签页 —— 转种面板是 AutoSeedView 的 overlay、无 keep-alive，路由跳转会整页卸载丢状态。
const openDupeSettings = async (siteName: string) => {
  const site = allSitesStatus.value.find((s) => s.name === siteName)
  if (!site) return
  const data = torrentData.value
  const params: Record<string, string> = {
    site: String(site.site || ''),
    base_url: String(site.base_url || ''),
    title: String(data?.original_main_title || ''),
    douban_id: String(data?.douban_link || ''),
    imdb_id: String(data?.imdb_link || ''),
  }
  try {
    const res = await axios.get('/api/sites/dupe_search_url', { params })
    const urls: Array<{ label: string; url: string }> = res.data?.urls || []
    // 取第一段（豆瓣优先）跳转；没有可用关键字时静默返回。
    const first = urls.find((u) => u.url)
    if (first?.url) {
      window.open(first.url, '_blank', 'noopener')
    }
  } catch (e) {
    console.error('构造查重搜索地址失败:', e)
  }
}
</script>
