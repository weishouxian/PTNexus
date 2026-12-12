<template>
  <div class="auto-seed-view">
    <el-tabs v-model="activeTab" class="auto-tabs">
      <el-tab-pane label="自动发种列表" name="items">
        <div class="toolbar glass-table">
          <el-button @click="openManualDialog">添加种子地址</el-button>
          <MobileFilterCollapse>
            <el-select v-model="filters.source_site" placeholder="源站" clearable class="filter">
              <el-option v-for="site in sourceSiteNames" :key="site" :label="site" :value="site" />
            </el-select>
            <el-select v-model="filters.status" placeholder="状态" clearable class="filter">
              <el-option label="未推送" value="not_pushed" />
              <el-option label="已推送" value="pushed" />
              <el-option label="已整理" value="organized" />
              <el-option label="已发布" value="published" />
              <el-option label="保种到期（已清理）" value="retained" />
              <el-option label="有未推送原因" value="rejected" />
            </el-select>
            <!-- 按规则筛选：只列当前下载器下的规则（手动添加的条目 rule_id 为空，选「全部规则」才看得到） -->
            <el-select v-model="filters.rule_id" placeholder="规则" clearable class="filter filter-rule">
              <el-option v-for="rule in visibleRules" :key="rule.id" :label="ruleLabel(rule)" :value="String(rule.id)" />
            </el-select>
            <el-input
              v-model="filters.search"
              placeholder="搜索名称或地址"
              clearable
              class="search"
            />
            <el-button @click="applyFilters">筛选</el-button>
          </MobileFilterCollapse>
          <el-button :loading="progressSyncing" @click="syncProgress">获取进度</el-button>
          <div class="spacer" />
          <el-button
            :disabled="selectedRows.length === 0"
            type="primary"
            :icon="Upload"
            @click="pushItems(selectedRows)"
          >
            批量推送
          </el-button>
          <el-button
            :disabled="selectedRows.length === 0"
            type="success"
            @click="openPublishDialog(selectedRows)"
          >
            批量发布
          </el-button>
          <el-button
            :disabled="selectedRows.length === 0"
            type="danger"
            @click="deleteItems(selectedRows)"
          >
            批量删除
          </el-button>
        </div>

        <el-table
          :data="items"
          row-key="id"
          height="100%"
          border
          v-if="!isMobile"
          class="glass-table table"
          v-loading="loading"
          @selection-change="selectedRows = $event"
        >
          <el-table-column type="selection" width="44" />
          <el-table-column prop="source_site" label="源站" width="110" />
          <el-table-column label="名称" min-width="260" show-overflow-tooltip>
            <template #default="{ row }">
              <el-link
                v-if="sourceDetailURL(row)"
                :href="sourceDetailURL(row)"
                target="_blank"
                :underline="false"
                class="source-torrent-link"
              >
                {{ row.name }}
              </el-link>
              <span v-else>{{ row.name }}</span>
            </template>
          </el-table-column>
          <el-table-column label="副标题" min-width="220">
            <template #default="{ row }">
              <el-tooltip :content="row.subtitle || ''" :disabled="!row.subtitle" placement="top">
                <span class="subtitle-cell">{{ subtitlePreview(row.subtitle) }}</span>
              </el-tooltip>
            </template>
          </el-table-column>
          <el-table-column label="大小" width="90" align="right">
            <template #default="{ row }">{{ formatGB(row.size_bytes) }}</template>
          </el-table-column>
          <el-table-column label="推送时间" width="170">
            <template #default="{ row }">{{ formatElapsedTime(row.pushed_at) }}</template>
          </el-table-column>
          <el-table-column label="类型" width="90">
            <template #default="{ row }">{{ displayType(row.resource_type) }}</template>
          </el-table-column>
          <el-table-column label="媒介" width="100">
            <template #default="{ row }">{{ displayMedium(row.medium) }}</template>
          </el-table-column>
          <el-table-column label="标签" min-width="140">
            <template #default="{ row }">
              <el-tag v-for="tag in parseJSON(row.tags_json)" :key="tag" size="small" class="tag">
                {{ tag }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="100">
            <template #default="{ row }">
              <el-tag :type="statusType(row)" size="small">{{
                statusText(row)
              }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column
            prop="reject_reason"
            label="未推送原因"
            min-width="150"
            show-overflow-tooltip
          />
          <el-table-column label="发布结果" min-width="220">
            <template #default="{ row }">
              <div v-if="publishResults(row).length" class="publish-results">
                <el-link
                  v-for="result in publishResults(row)"
                  :key="result.label"
                  :href="result.url || undefined"
                  target="_blank"
                  :underline="false"
                  class="publish-result"
                >
                  {{ result.label }}
                </el-link>
              </div>
              <span v-else>-</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="290" fixed="right">
            <template #default="{ row }">
              <el-button size="small" :disabled="isRetained(row.status)" @click="openOrganizeDialog(row)"
                >整理</el-button
              >
              <!-- 已推送/已整理/已发布的记录按钮置灰：外面套一层 tooltip，点不动时也能看到原因 -->
              <el-tooltip
                :disabled="!isWorkflowStarted(row.status)"
                :content="`当前状态：${statusText(row)}，无需重复推送`"
                placement="top"
              >
                <span class="push-action-wrap">
                  <el-button
                    size="small"
                    type="primary"
                    :icon="Upload"
                    :disabled="isWorkflowStarted(row.status)"
                    @click="pushItems([row])"
                  >
                    {{ isRetained(row.status) ? '重新推送' : '推送' }}
                  </el-button>
                </span>
              </el-tooltip>
              <el-button
                size="small"
                type="success"
                :disabled="isRetained(row.status)"
                @click="openPublishDialog([row])"
                >发布</el-button
              >
              <el-button size="small" type="info" @click="openLogs(row)">日志</el-button>
              <el-button size="small" type="danger" @click="deleteItems([row])">删除</el-button>
            </template>
          </el-table-column>
        </el-table>

        <!-- 手机端：列表项渲染成卡片，桌面端用上面的表格 -->
        <div v-else v-loading="loading" class="mobile-card-scroll pt-mobile-cards">
          <div v-for="row in items" :key="row.id" class="pt-m-card">
            <div class="pt-m-card__head">
              <div class="pt-m-card__head-main">
                <el-checkbox
                  class="pt-m-card__checkbox"
                  :model-value="isItemSelected(row)"
                  @change="toggleItemSelection(row)"
                />
                <div class="card-title-block">
                  <el-link
                    v-if="sourceDetailURL(row)"
                    :href="sourceDetailURL(row)"
                    target="_blank"
                    :underline="false"
                    class="pt-m-card__title"
                  >
                    {{ row.name || row.torrent_id || '-' }}
                  </el-link>
                  <div v-else class="pt-m-card__title">
                    {{ row.name || row.torrent_id || '-' }}
                  </div>
                  <div v-if="row.subtitle" class="pt-m-card__sub">{{ row.subtitle }}</div>
                </div>
              </div>
              <el-tag :type="statusType(row)" size="small">{{ statusText(row) }}</el-tag>
            </div>

            <div class="pt-m-card__tags">
              <el-tag v-if="row.source_site" size="small" effect="plain">{{ row.source_site }}</el-tag>
              <el-tag size="small" type="info" effect="plain">
                {{ displayType(row.resource_type) }}
              </el-tag>
              <el-tag size="small" type="info" effect="plain">
                {{ displayMedium(row.medium) }}
              </el-tag>
              <el-tag size="small" type="info" effect="plain">{{ formatGB(row.size_bytes) }}</el-tag>
              <el-tag v-for="tag in parseJSON(row.tags_json)" :key="tag" size="small">
                {{ tag }}
              </el-tag>
            </div>

            <div class="pt-m-card__rows">
              <div class="pt-m-card__row">
                <span class="pt-m-card__label">推送时间</span>
                <span class="pt-m-card__value">{{ formatElapsedTime(row.pushed_at) }}</span>
              </div>
              <div v-if="row.reject_reason" class="pt-m-card__row">
                <span class="pt-m-card__label">未推送原因</span>
                <span class="pt-m-card__value pt-m-card__clamp">{{ row.reject_reason }}</span>
              </div>
              <div v-if="publishResults(row).length" class="pt-m-card__row">
                <span class="pt-m-card__label">发布结果</span>
                <span class="pt-m-card__value publish-results">
                  <el-link
                    v-for="result in publishResults(row)"
                    :key="result.label"
                    :href="result.url || undefined"
                    target="_blank"
                    :underline="false"
                    class="publish-result"
                  >
                    {{ result.label }}
                  </el-link>
                </span>
              </div>
            </div>

            <div class="pt-m-card__actions">
              <el-button size="small" :disabled="isRetained(row.status)" @click="openOrganizeDialog(row)">
                整理
              </el-button>
              <el-button
                size="small"
                type="primary"
                :icon="Upload"
                :disabled="isWorkflowStarted(row.status)"
                @click="pushItems([row])"
              >
                {{ isRetained(row.status) ? '重新推送' : '推送' }}
              </el-button>
              <el-button
                size="small"
                type="success"
                :disabled="isRetained(row.status)"
                @click="openPublishDialog([row])"
              >
                发布
              </el-button>
              <el-button size="small" type="info" @click="openLogs(row)">日志</el-button>
              <el-button size="small" type="danger" @click="deleteItems([row])">删除</el-button>
            </div>
          </div>
          <div v-if="!loading && items.length === 0" class="pt-m-card__empty">
            暂无自动发种记录
          </div>
        </div>

        <div class="pager">
          <el-pagination
            v-model:current-page="page"
            v-model:page-size="pageSize"
            :total="total"
            :page-sizes="[20, 50, 100, 200]"
            :layout="paginationLayout"
            :pager-count="isMobile ? 5 : 7"
            :small="isMobile"
            background
            @current-change="fetchItems"
            @size-change="handleSizeChange"
          />
        </div>
      </el-tab-pane>

      <el-tab-pane label="规则配置" name="rules">
        <div class="toolbar glass-table">
          <el-button type="primary" @click="openRuleDialog()">新增规则</el-button>
          <el-tag
            v-if="filters.downloader_id"
            type="info"
            effect="plain"
            class="rule-scope-tag"
            title="规则列表跟随顶部全局下载器；在顶部切到「全部下载器」可查看所有规则"
          >
            仅显示下载器「{{ downloaderName(filters.downloader_id) }}」的规则
          </el-tag>
          <div class="scheduler-setting">
            <span class="scheduler-label">调度轮询间隔</span>
            <el-input-number
              v-model="tickIntervalMinutes"
              :min="1"
              :max="1440"
              :step="1"
              :precision="0"
              size="small"
              controls-position="right"
              class="scheduler-input"
            />
            <span class="scheduler-unit">分钟</span>
            <el-button
              size="small"
              type="primary"
              :loading="schedulerSaving"
              @click="saveScheduler"
            >
              保存
            </el-button>
            <span class="scheduler-hint">
              调度器多久检查一次到期规则并同步下载进度，最低 1 分钟；各规则自身的拉取频率不受影响。
            </span>
          </div>
        </div>
        <el-table
          :data="visibleRules"
          border
          v-if="!isMobile"
          class="glass-table table"
          height="100%"
          v-loading="rulesLoading"
          :empty-text="filters.downloader_id ? '该下载器下暂无规则' : '暂无规则'"
        >
          <el-table-column prop="name" label="规则名称" min-width="160" />
          <el-table-column prop="source_site" label="源站" width="120" />
          <el-table-column prop="downloader_id" label="下载器" width="150">
            <template #default="{ row }">{{ downloaderName(row.downloader_id) }}</template>
          </el-table-column>
          <el-table-column label="拉取频率" width="110">
            <template #default="{ row }">{{ row.pull_interval_minutes }} 分钟</template>
          </el-table-column>
          <el-table-column label="发布节奏" width="170">
            <template #default="{ row }">
              <span :class="{ 'pacing-inherited': !row.publish_interval_minutes && !row.publish_concurrency }">
                {{ publishPacingText(row) }}
              </span>
            </template>
          </el-table-column>
          <el-table-column label="保种时间" width="110">
            <template #default="{ row }">{{ formatRetentionMinutes(row.seed_retention_minutes) }}</template>
          </el-table-column>
          <el-table-column label="素材刷新" width="100">
            <template #default="{ row }">
              <el-tag v-if="row.force_media_refresh" size="small" type="warning" effect="plain">强制刷新</el-tag>
              <span v-else class="pacing-inherited">按需补齐</span>
            </template>
          </el-table-column>
          <el-table-column label="是否开启" width="150">
            <template #default="{ row }">
              <AutoSeedToggle
                :model-value="row.enabled"
                @update:model-value="(val: boolean) => toggleRuleEnabled(row, val)"
              />
            </template>
          </el-table-column>
          <el-table-column
            prop="paused_reason"
            label="暂停原因"
            min-width="180"
            show-overflow-tooltip
          />
          <el-table-column label="操作" width="260" fixed="right">
            <template #default="{ row }">
              <el-button size="small" @click="triggerRule(row)">拉取</el-button>
              <el-button size="small" type="primary" @click="openRuleDialog(row)">修改</el-button>
              <el-button size="small" type="danger" @click="deleteRule(row)">删除</el-button>
            </template>
          </el-table-column>
        </el-table>

        <!-- 手机端：规则渲染成卡片，桌面端用上面的表格 -->
        <div v-else v-loading="rulesLoading" class="mobile-card-scroll pt-mobile-cards">
          <div v-for="row in visibleRules" :key="row.id" class="pt-m-card">
            <div class="pt-m-card__head">
              <div class="pt-m-card__head-main">
                <div class="card-title-block">
                  <div class="pt-m-card__title">{{ row.name || '未命名规则' }}</div>
                  <div class="pt-m-card__sub">
                    {{ row.source_site || '-' }} · {{ downloaderName(row.downloader_id) }}
                  </div>
                </div>
              </div>
              <AutoSeedToggle
                :model-value="row.enabled"
                @update:model-value="(val: boolean) => toggleRuleEnabled(row, val)"
              />
            </div>

            <div class="pt-m-card__tags">
              <el-tag size="small" type="info" effect="plain">
                拉取 {{ row.pull_interval_minutes }} 分钟
              </el-tag>
              <el-tag size="small" type="info" effect="plain">
                发布 {{ publishPacingText(row) }}
              </el-tag>
              <el-tag size="small" type="info" effect="plain">
                保种 {{ formatRetentionMinutes(row.seed_retention_minutes) }}
              </el-tag>
              <el-tag v-if="row.force_media_refresh" size="small" type="warning" effect="plain">
                强制刷新素材
              </el-tag>
            </div>

            <div v-if="row.paused_reason" class="pt-m-card__rows">
              <div class="pt-m-card__row">
                <span class="pt-m-card__label">暂停原因</span>
                <span class="pt-m-card__value pt-m-card__clamp">{{ row.paused_reason }}</span>
              </div>
            </div>

            <div class="pt-m-card__actions">
              <el-button size="small" @click="triggerRule(row)">拉取</el-button>
              <el-button size="small" type="primary" @click="openRuleDialog(row)">修改</el-button>
              <el-button size="small" type="danger" @click="deleteRule(row)">删除</el-button>
            </div>
          </div>
          <div v-if="!rulesLoading && visibleRules.length === 0" class="pt-m-card__empty">
            {{ filters.downloader_id ? '该下载器下暂无规则' : '暂无规则' }}
          </div>
        </div>
      </el-tab-pane>

      <el-tab-pane label="自动发种日志" name="logs">
        <div class="toolbar glass-table">
          <el-tag
            v-if="logFocusItem"
            type="warning"
            effect="light"
            closable
            class="log-focus-tag"
            title="当前只显示该种子的日志，点击关闭或「查看全部日志」恢复全部"
            @close="clearLogFocus"
          >
            只看：{{ logFocusItem.label }}
          </el-tag>
          <el-button v-if="logFocusItem" size="small" class="log-focus-clear" @click="clearLogFocus">
            查看全部日志
          </el-button>
          <el-tag
            v-if="filters.downloader_id && !logFocusItem"
            type="info"
            effect="plain"
            class="log-focus-tag"
            title="日志跟随顶部全局下载器；早期未记录下载器的日志请在顶部切到「全部下载器」查看"
          >
            下载器：{{ downloaderName(filters.downloader_id) }}
          </el-tag>
          <MobileFilterCollapse>
            <el-select v-model="logFilters.stage" placeholder="阶段" clearable class="filter">
              <el-option
                v-for="item in logStageOptions"
                :key="item.value"
                :label="item.label"
                :value="item.value"
              />
            </el-select>
            <el-select v-model="logFilters.status" placeholder="结果" clearable class="filter">
              <el-option label="成功" value="success" />
              <el-option label="失败" value="failed" />
              <el-option label="提示" value="info" />
            </el-select>
            <el-input
              v-model="logFilters.search"
              placeholder="搜索资源名 / 种子 ID / 日志内容"
              clearable
              class="search"
              @keyup.enter="searchLogs"
            />
            <el-button @click="searchLogs">筛选</el-button>
          </MobileFilterCollapse>
          <div class="spacer" />
          <el-button :loading="logsLoading" @click="fetchLogs">刷新</el-button>
          <el-button type="danger" plain @click="clearLogs">清空日志</el-button>
        </div>
        <el-table
          :data="logs"
          row-key="id"
          border
          v-if="!isMobile"
          class="glass-table table"
          height="100%"
          v-loading="logsLoading"
        >
          <template #empty>
            <el-empty
              :description="logFocusItem ? '该种子暂无自动发种日志' : '暂无自动发种日志'"
              :image-size="60"
            />
          </template>
          <el-table-column label="时间" width="170">
            <template #default="{ row }">
              <span class="time-text">{{ row.created_at }}</span>
            </template>
          </el-table-column>
          <el-table-column label="阶段" width="110">
            <template #default="{ row }">
              <el-tag size="small" effect="light" :type="logStageTagType(row.stage)">
                {{ logStageText(row.stage) }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="结果" width="90">
            <template #default="{ row }">
              <el-tag size="small" effect="light" :type="logStatusTagType(row.status)">
                {{ logStatusText(row.status) }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column prop="name" label="资源" min-width="240" show-overflow-tooltip>
            <template #default="{ row }">
              <span>{{ row.name || row.torrent_id || '-' }}</span>
            </template>
          </el-table-column>
          <el-table-column
            prop="message"
            label="内容"
            min-width="380"
            show-overflow-tooltip
          />
        </el-table>

        <!-- 手机端：日志渲染成卡片，桌面端用上面的表格 -->
        <div v-else v-loading="logsLoading" class="mobile-card-scroll pt-mobile-cards">
          <div v-for="row in logs" :key="row.id" class="pt-m-card">
            <div class="pt-m-card__head">
              <div class="pt-m-card__head-main">
                <div class="card-title-block">
                  <div class="pt-m-card__title">{{ row.name || row.torrent_id || '-' }}</div>
                  <div class="pt-m-card__sub">{{ row.created_at }}</div>
                </div>
              </div>
              <div class="pt-m-card__tags">
                <el-tag size="small" effect="light" :type="logStageTagType(row.stage)">
                  {{ logStageText(row.stage) }}
                </el-tag>
                <el-tag size="small" effect="light" :type="logStatusTagType(row.status)">
                  {{ logStatusText(row.status) }}
                </el-tag>
              </div>
            </div>

            <div class="pt-m-card__rows">
              <div class="pt-m-card__row">
                <span class="pt-m-card__label">内容</span>
                <span class="pt-m-card__value log-message">{{ row.message || '-' }}</span>
              </div>
            </div>
          </div>
          <div v-if="!logsLoading && logs.length === 0" class="pt-m-card__empty">
            {{ logFocusItem ? '该种子暂无自动发种日志' : '暂无自动发种日志' }}
          </div>
        </div>

        <div class="pager">
          <el-pagination
            v-model:current-page="logPage"
            v-model:page-size="logPageSize"
            :total="logTotal"
            :page-sizes="[50, 100, 200]"
            :layout="paginationLayout"
            :pager-count="isMobile ? 5 : 7"
            :small="isMobile"
            background
            @current-change="fetchLogs"
            @size-change="handleLogSizeChange"
          />
        </div>
      </el-tab-pane>
    </el-tabs>

    <el-dialog
      v-model="ruleDialogVisible"
      :title="editingRule.id ? '修改规则' : '新增规则'"
      width="720px"
    >
      <el-form :model="editingRule" label-width="110px">
        <el-form-item label="名称"><el-input v-model="editingRule.name" /></el-form-item>
        <el-form-item label="源站">
          <el-select
            v-model="editingRule.source_site"
            filterable
            clearable
            style="width: 100%"
            :loading="sitesLoading"
          >
            <el-option
              v-for="site in sourceSiteOptions"
              :key="site.name"
              :label="site.name"
              :value="site.name"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="RSS 地址">
          <el-input
            v-model="editingRule.rss_url"
            placeholder="粘贴站点 RSS 地址，失焦后自动识别源站"
            @change="onRuleRssChange"
          />
        </el-form-item>
        <el-form-item label="下载器">
          <el-select
            v-model="editingRule.downloader_id"
            style="width: 100%"
            @change="onRuleDownloaderChange"
          >
            <el-option
              v-for="item in downloaders"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="保存路径">
          <el-input
            v-model="editingRule.save_path"
            placeholder="留空则使用下载器实际路径，填写则发布时用此路径"
          />
        </el-form-item>
        <el-form-item label="大小 GB">
          <div class="inline-fields">
            <el-input-number
              v-model="editingRule.min_size_gb"
              :min="0"
              :precision="1"
              placeholder="最小"
            />
            <el-input-number
              v-model="editingRule.max_size_gb"
              :min="0"
              :precision="1"
              placeholder="最大"
            />
          </div>
        </el-form-item>
        <el-form-item label="允许分集">
          <el-switch v-model="editingRule.allow_episode" />
          <div class="form-tip">
            开启后，电视剧分集资源照常推送下载器；关闭时（默认）分集只抓详情、不加入下载器。
            该判定只看本开关，与目标站是否开启分集发布无关；由关改开时，本规则下因分集被拦的条目会自动重新排队。
          </div>
        </el-form-item>
        <el-form-item label="标签"
          ><el-input v-model="ruleTagsText" placeholder="多个用逗号分隔"
        /></el-form-item>
        <el-form-item label="发布站点">
          <el-select
            v-model="ruleTargetSites"
            multiple
            filterable
            clearable
            collapse-tags
            collapse-tags-tooltip
            placeholder="请选择发布站点"
            style="width: 100%"
            :loading="sitesLoading"
          >
            <el-option
              v-for="site in targetSiteOptions"
              :key="site.name"
              :label="site.name"
              :value="site.name"
              :disabled="site.can_publish === false"
            />
          </el-select>
          <SiteTagChips
            :sites="tagSiteItems"
            :selected="ruleTargetSites"
            @apply="applyTagSitesToRule"
            @remove="removeTagSitesFromRule"
          />
        </el-form-item>
        <el-form-item label="拉取频率">
          <el-input-number v-model="editingRule.pull_interval_minutes" :min="1" :max="1440" />
          <span class="unit">分钟</span>
        </el-form-item>
        <el-form-item label="发布节奏">
          <div class="inline-fields">
            <el-input-number
              v-model="editingRule.publish_interval_minutes"
              :min="0"
              :max="1440"
              style="width: 132px"
            />
            <span class="unit">分钟/波</span>
            <el-input-number
              v-model="editingRule.publish_concurrency"
              :min="0"
              :max="20"
              style="width: 132px"
            />
            <span class="unit">个/波</span>
          </div>
          <div class="pacing-tip">
            <div v-if="downloaderPacingHint" class="pacing-tip__source">
              {{ downloaderPacingHint }}（切换下载器会自动带出，可直接修改）
            </div>
            0 表示沿用下载器设置。自动发种整理完成后只入队，由发布队列按该节奏排波：每 N 分钟最多发一波、每波最多
            M 个，多目标站也按此错开；只填「个/波」时沿用下载器的发种间隔。实际并行数还受下载器队列线程数限制。
          </div>
        </el-form-item>
        <el-form-item label="保种时间">
          <div class="retention-fields">
            <el-input-number
              :model-value="retentionDisplayValue"
              :min="0"
              :max="retentionUnit === 'day' ? 365 : 525600"
              :step="retentionUnit === 'day' ? 1 : 10"
              style="width: 132px"
              @update:model-value="onRetentionValueChange"
            />
            <el-select v-model="retentionUnit" style="width: 88px">
              <el-option label="分钟" value="minute" />
              <el-option label="天" value="day" />
            </el-select>
            <span class="unit">
              {{
                retentionUnit === 'day'
                  ? `天，等价 ${editingRule.seed_retention_minutes} 分钟，0 表示不自动清理`
                  : '0 表示不自动清理'
              }}
            </span>
          </div>
        </el-form-item>
        <el-form-item label="是否开启">
          <AutoSeedToggle v-model="editingRule.enabled" />
          <span class="toggle-tip">关闭后该规则不再拉取 RSS，已推送的种子仍会继续整理与发布。</span>
        </el-form-item>
        <el-form-item label="下载">
          <AutoSeedToggle v-model="downloadEnabled" />
          <span class="toggle-tip">
            开启：加入下载器后立即开始下载；关闭：加入后保持暂停，等你在下载器里手动开始（对应旧版「添加暂停」）。
          </span>
        </el-form-item>
        <el-form-item label="自动整理">
          <AutoSeedToggle v-model="editingRule.auto_organize" />
          <span class="toggle-tip">
            开启：进度到 100% 后自动整理并发布；关闭：只推到下载器，整理与发布由你在列表里手动触发。
          </span>
        </el-form-item>
        <el-form-item label="强制刷新素材">
          <AutoSeedToggle v-model="editingRule.force_media_refresh" />
          <span class="toggle-tip">
            开启：发种前无视库里已有数据，重新生成截图并从下载器文件重新提取 MediaInfo（源站自带截图或只给摘要时用）。
            关闭：只在缺失或截图待人工确认时才补，已有内容一律沿用。
          </span>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="ruleDialogVisible = false">取消</el-button>
        <el-button type="primary" @click="saveRule">保存</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="manualDialogVisible" title="添加种子地址" width="560px">
      <el-form label-width="90px">
        <el-form-item label="种子地址"><el-input v-model="manualForm.torrent_url" /></el-form-item>
        <el-form-item label="源站">
          <el-select
            v-model="manualForm.source_site"
            filterable
            clearable
            style="width: 100%"
            :loading="sitesLoading"
          >
            <el-option
              v-for="site in sourceSiteOptions"
              :key="site.name"
              :label="site.name"
              :value="site.name"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="下载器">
          <el-select v-model="manualForm.downloader_id" style="width: 100%">
            <el-option
              v-for="item in downloaders"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="manualDialogVisible = false">取消</el-button>
        <el-button type="primary" @click="addManual">添加</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="organizeDialogVisible" title="整理种子数据" width="560px">
      <el-form :model="organizeForm" label-width="90px">
        <el-form-item label="名称"><el-input v-model="organizeForm.name" /></el-form-item>
        <el-form-item label="类型">
          <el-select v-model="organizeForm.resource_type" style="width: 100%">
            <el-option label="电影" value="电影" />
            <el-option label="电视剧" value="电视剧" />
          </el-select>
        </el-form-item>
        <el-form-item label="媒介">
          <el-select v-model="organizeForm.medium" filterable clearable style="width: 100%">
            <el-option
              v-for="medium in mediumOptions"
              :key="medium"
              :label="medium"
              :value="medium"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="标签"><el-input v-model="organizeTagsText" /></el-form-item>
        <el-form-item label="源站 ID"><el-input v-model="organizeForm.torrent_id" /></el-form-item>
        <el-form-item label="源站名"><el-input v-model="organizeForm.site_name" /></el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="organizeDialogVisible = false">取消</el-button>
        <el-button type="primary" @click="saveOrganize">保存</el-button>
      </template>
    </el-dialog>

    <div v-if="crossSeedDialogVisible" class="auto-cross-seed-overlay">
      <el-card class="auto-cross-seed-card" shadow="always">
        <template #header>
          <div class="auto-cross-seed-header">
            <span>整理种子数据 - {{ organizingRow?.name }}</span>
            <el-button type="danger" circle plain @click="closeCrossSeedOrganize">X</el-button>
          </div>
        </template>
        <CrossSeedPanel
          :key="crossSeedPanelKey"
          publish-scene="auto_seed"
          @seed-info-updated="handleCrossSeedSeedInfoUpdated"
          @complete="handleCrossSeedOrganizeComplete"
          @close-with-refresh="handleCrossSeedOrganizeComplete"
          @cancel="closeCrossSeedOrganize"
        />
      </el-card>
    </div>

    <el-dialog v-model="publishDialogVisible" title="发布到站点" width="520px">
      <el-form label-width="90px">
        <el-form-item label="目标站点">
          <el-select
            v-model="publishTargetSites"
            multiple
            filterable
            clearable
            collapse-tags
            collapse-tags-tooltip
            placeholder="请选择发布站点"
            style="width: 100%"
            :loading="sitesLoading"
          >
            <el-option
              v-for="site in targetSiteOptions"
              :key="site.name"
              :label="site.name"
              :value="site.name"
              :disabled="site.can_publish === false"
            />
          </el-select>
          <SiteTagChips
            :sites="tagSiteItems"
            :selected="publishTargetSites"
            @apply="applyTagSitesToPublish"
            @remove="removeTagSitesFromPublish"
          />
        </el-form-item>
        <el-form-item label="发布前">
          <div class="form-tip">
            会先补齐素材：MediaInfo 从下载器文件（或盒子代理）重新提取，截图换成本系统自截的 3 张。
            目标站已有同一种子时按「更新已有种子信息」处理，只改描述与截图，不会重复上传种子文件。
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="publishDialogVisible = false">取消</el-button>
        <el-button type="success" @click="publishSelected">发布</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import axios from 'axios'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Upload } from '@element-plus/icons-vue'
import CrossSeedPanel from '@/components/CrossSeedPanel.vue'
import AutoSeedToggle from '@/components/AutoSeedToggle.vue'
import MobileFilterCollapse from '@/components/MobileFilterCollapse.vue'
import SiteTagChips from '@/components/SiteTagChips.vue'
import { useCrossSeedStore } from '@/stores/crossSeed'
import { useGlobalDownloaderStore } from '@/stores/globalDownloader'
import { ensureSiteOrderLoaded, sortSitesByManagedOrder } from '@/utils/siteOrder'
import { useIsMobile } from '@/utils/useIsMobile'
import type { WorkingTorrent } from '@/components/cross-seed/panel/types'

const globalDownloader = useGlobalDownloaderStore()

// 下载器简要信息：发布节奏随 /api/all_downloaders 一起返回，规则弹框选下载器时直接带出。
type Downloader = {
  id: string
  name: string
  publish_interval_minutes?: number
  publish_concurrency?: number
}
type SiteItem = { name: string; can_publish: boolean }
// 与转种「选择要发布的目标站点」所用的 /api/sites/status 数据结构一致
// （参考 @/components/cross-seed/crossSeedPanelContext.ts 的 SiteStatus）
type SiteStatus = {
  name: string
  site: string
  /** 站点域名（仅域名不含协议），用于按 RSS 地址反查源站。 */
  base_url?: string
  has_cookie: boolean
  has_passkey: boolean
  is_source: boolean
  is_target: boolean
  can_publish: boolean
  /** 站点自定义标签（站点管理里配置），发布时按标签一键勾选站点。 */
  tags?: string[]
}
type Rule = {
  id: number
  name: string
  enabled: boolean
  paused_reason: string
  source_site: string
  rss_url: string
  downloader_id: string
  save_path: string
  download_url: string
  auto_pause: boolean
  auto_organize: boolean
  min_size_gb: number
  max_size_gb: number
  /** 仅下载免费种：开启后详情页未识别出免费的条目一律跳过 */
  only_free: boolean
  /** 允许分集：开启后电视剧分集资源照常推送下载器（不再按目标站分集发布能力判断） */
  allow_episode: boolean
  /** 强制刷新素材：开启后入队前无视库里已有数据，重新截图并重新提取 MediaInfo */
  force_media_refresh: boolean
  types_json: string
  media_json: string
  tags_json: string
  target_sites_json: string
  pull_interval_minutes: number
  publish_interval_minutes: number
  publish_concurrency: number
  seed_retention_minutes: number
}
type Item = {
  id: number
  source_site: string
  torrent_url: string
  detail_url: string
  name: string
  save_path: string
  size_bytes: number
  resource_type: string
  medium: string
  subtitle: string
  tags_json: string
  status: string
  reject_reason: string
  publish_results_json: string
  downloader_id: string
  downloader_hash: string
  progress: number
  downloaded: boolean
  deleted_from_downloader?: boolean
  pushed_at?: string
  retained_at?: string
  torrent_id: string
  site_name: string
}

// 自动发种日志（后端 auto_seed_logs）：一条事件一行，按阶段/结果着色。
type SeedLog = {
  id: number
  item_id: number
  torrent_id: string
  name: string
  source_site: string
  stage: string
  status: string
  message: string
  created_at: string
}

const activeTab = ref('items')
const loading = ref(false)
const rulesLoading = ref(false)
// 「获取进度」按钮：手动触发一次下载器进度同步（同步完成后后端会写「进度已达100%」等日志）。
const progressSyncing = ref(false)
const logsLoading = ref(false)
const logs = ref<SeedLog[]>([])
const logPage = ref(1)
const logPageSize = ref(50)
const logTotal = ref(0)
const logFilters = ref({ stage: '', status: '', search: '' })
// 「自动发种列表」点「日志」后聚焦的记录：非空时日志页签只查该种子的日志。
const logFocusItem = ref<{ id: number; label: string } | null>(null)
// 调度轮询间隔（分钟）：由设置页保存到 ui_settings.auto_seed_scheduler，最低 1 分钟。
const tickIntervalMinutes = ref(1)
const schedulerSaving = ref(false)
const items = ref<Item[]>([])
const rules = ref<Rule[]>([])
const downloaders = ref<Downloader[]>([])
const sourceSiteOptions = ref<SiteStatus[]>([])
const targetSiteOptions = ref<SiteStatus[]>([])
const sitesLoading = ref(false)

// 发布站点按标签快捷勾选：不可发布的站点在标签里也会被排除（disabled）。
const tagSiteItems = computed(() =>
  targetSiteOptions.value.map((site) => ({
    name: site.name,
    tags: site.tags,
    disabled: site.can_publish === false,
  })),
)

// 点击标签：把该标签下的站点追加到已选集合（不清掉已有选择）。
const mergeSites = (current: string[], names: string[]): string[] => {
  if (!names.length) return current
  const merged = new Set(current)
  names.forEach((name) => merged.add(name))
  return Array.from(merged)
}
// 再次点击已全选的标签：把这批站点移出已选集合，其余选择保留。
const dropSites = (current: string[], names: string[]): string[] => {
  if (!names.length) return current
  const dropped = new Set(names)
  return current.filter((name) => !dropped.has(name))
}
const applyTagSitesToRule = (names: string[]) => {
  ruleTargetSites.value = mergeSites(ruleTargetSites.value, names)
}
const removeTagSitesFromRule = (names: string[]) => {
  ruleTargetSites.value = dropSites(ruleTargetSites.value, names)
}
const applyTagSitesToPublish = (names: string[]) => {
  publishTargetSites.value = mergeSites(publishTargetSites.value, names)
}
const removeTagSitesFromPublish = (names: string[]) => {
  publishTargetSites.value = dropSites(publishTargetSites.value, names)
}
const selectedRows = ref<Item[]>([])
const page = ref(1)
const pageSize = ref(20)
const total = ref(0)

/** 手机端分页去掉「总条数 / 每页条数」，只留翻页 */
const isMobile = useIsMobile()
const paginationLayout = computed(() =>
  isMobile.value ? 'prev, pager, next' : 'total, sizes, prev, pager, next',
)

/** 卡片勾选与表格 selection 共用 selectedRows，批量按钮不用区分来源 */
const isItemSelected = (row: Item) =>
  selectedRows.value.some((item) => Number(item.id) === Number(row.id))

const toggleItemSelection = (row: Item) => {
  if (isItemSelected(row)) {
    selectedRows.value = selectedRows.value.filter((item) => Number(item.id) !== Number(row.id))
    return
  }
  selectedRows.value = [...selectedRows.value, row]
}
// 页面内不再提供下载器筛选入口：downloader_id 只由顶部菜单的全局下载器选择驱动（见下方 watch），
// 同时作为「任务列表」查询条件与「获取进度」的同步范围。
const filters = ref({
  source_site: '',
  status: '',
  downloader_id: '',
  // 规则筛选：字符串形式的规则 ID，空字符串表示全部规则（含手动添加的条目）。
  rule_id: '',
  search: '',
})

// 初始化标记：避免加载顶部下载器选择时触发重复查询。
const uiInitializing = ref(true)

// 规则列表跟随顶部全局下载器：默认只显示该下载器的规则，顶部选「全部」时显示全部。
// 规则一定绑定具体下载器（空 ID 在 processRule 里会直接报「未找到下载器配置」），所以这里可以严格匹配。
const visibleRules = computed(() => {
  const downloaderID = (filters.value.downloader_id || '').trim()
  if (!downloaderID) return rules.value
  return rules.value.filter((rule) => (rule.downloader_id || '').trim() === downloaderID)
})

const ruleDialogVisible = ref(false)
const manualDialogVisible = ref(false)
const organizeDialogVisible = ref(false)
const publishDialogVisible = ref(false)
const editingRule = ref<Rule>(emptyRule())
// 规则弹框「下载」开关：底层字段是 auto_pause（添加即暂停），这里反相成用户视角的「是否下载」。
const downloadEnabled = computed({
  get: () => !editingRule.value.auto_pause,
  set: (val: boolean) => {
    editingRule.value.auto_pause = !val
  },
})
const ruleTagsText = ref('')
const ruleTargetSites = ref<string[]>([])
const manualForm = ref({ torrent_url: '', source_site: '', downloader_id: '' })
const organizeForm = ref<Partial<Item>>({})
const organizeTagsText = ref('')
const publishRows = ref<Item[]>([])
const publishTargetSites = ref<string[]>([])
const crossSeedStore = useCrossSeedStore()
const crossSeedDialogVisible = ref(false)
const crossSeedPanelKey = ref(0)
const organizingRow = ref<Item | null>(null)

const mediumOptions = ['Blu-ray', 'Remux', 'WEB-DL', 'WEBRip', 'HDTV', 'DVD', 'UHD']
// 自动发种日志的阶段选项与文案：与后端 repository.AutoSeedLogStage* 一一对应。
const logStageOptions = [
  { value: 'pull', label: 'RSS 拉取' },
  { value: 'progress', label: '进度同步' },
  { value: 'screenshot', label: '资源截图' },
  { value: 'mediainfo', label: 'MediaInfo' },
  { value: 'ptgen', label: 'PTGen' },
  { value: 'publish', label: '站点发种' },
  { value: 'done', label: '发种完毕' },
  { value: 'retention', label: '保种清理' },
]
const logStageText = (stage: string) =>
  logStageOptions.find((item) => item.value === (stage || '').trim())?.label || stage || '-'
const logStageTagType = (stage: string) =>
  ({
    pull: 'primary',
    progress: 'primary',
    screenshot: 'warning',
    mediainfo: 'info',
    ptgen: 'info',
    publish: 'success',
    done: 'success',
    retention: 'danger',
  })[(stage || '').trim()] || 'info'
const logStatusText = (status: string) =>
  ({
    success: '成功',
    failed: '失败',
    info: '提示',
  })[(status || '').trim()] || status || '-'
const logStatusTagType = (status: string) =>
  ({
    success: 'success',
    failed: 'danger',
    info: 'info',
  })[(status || '').trim()] || 'info'
const typeDisplayMap: Record<string, string> = {
  'category.movie': '电影',
  'category.tv_series': '电视剧',
  'category.tv_shows': '综艺',
  'category.animation': '动画',
  'category.documentaries': '纪录片',
  'category.documentary': '纪录片',
  'category.music': '音乐',
  'category.sports': '体育',
  'category.other': '其他',
}
const mediumDisplayMap: Record<string, string> = {
  'medium.bluray': 'Blu-ray',
  'medium.uhd_bluray': 'UHD Blu-ray',
  'medium.uhd_bluray_remux': 'UHD Blu-ray Remux',
  'medium.remux': 'Remux',
  'medium.encode': 'Encode',
  'medium.webdl': 'WEB-DL',
  'medium.webd': 'WEB-DL',
  'medium.webrip': 'WEBRip',
  'medium.hdtv': 'HDTV',
  'medium.dvd': 'DVD',
  'medium.dvdr': 'DVD',
  'medium.bdrip': 'BDRip',
  'medium.other': '其他',
}
const sourceSiteNames = computed(() => {
  const names = new Set<string>()
  sourceSiteOptions.value.forEach((site) => names.add(site.name))
  items.value
    .map((item) => item.source_site)
    .filter(Boolean)
    .forEach((site) => names.add(site))
  // 站点筛选下拉按「站点管理」页的顺序，规则里出现的其它站点排最后。
  return sortSitesByManagedOrder([...names])
})

function emptyRule(): Rule {
  return {
    id: 0,
    name: '',
    enabled: true,
    paused_reason: '',
    source_site: '',
    rss_url: '',
    downloader_id: '',
    save_path: '',
    download_url: '',
    auto_pause: false,
    auto_organize: true,
    min_size_gb: 0,
    max_size_gb: 0,
    // 默认关闭，保持既有规则行为不变
    only_free: false,
    // 默认关闭：电视剧分集不进下载器
    allow_episode: false,
    // 默认开启：发种前重新生成截图、重新提取 MediaInfo（不沿用源站自带的旧图/摘要）
    force_media_refresh: true,
    types_json: '[]',
    media_json: '[]',
    tags_json: '["PT Nexus","自动发种"]',
    target_sites_json: '[]',
    pull_interval_minutes: 30,
    publish_interval_minutes: 0,
    // 0 表示沿用下载器并发（不要默认 1，否则会覆盖下载器节奏）
    publish_concurrency: 0,
    seed_retention_minutes: 0,
  }
}

const splitText = (value: string) =>
  value
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)
const normalizeSiteName = (site: unknown) => {
  if (typeof site === 'string') return site.trim()
  if (site && typeof site === 'object') {
    const record = site as Record<string, unknown>
    return String(record.name || record.site || record.nickname || '').trim()
  }
  return ''
}
const parseJSON = (value: string): string[] => {
  try {
    const parsed = JSON.parse(value || '[]')
    return Array.isArray(parsed) ? parsed.map(String) : []
  } catch {
    return []
  }
}

const fetchDownloaders = async () => {
  const response = await axios.get('/api/all_downloaders')
  downloaders.value = Array.isArray(response.data) ? response.data : []
}

const fetchSiteOptions = async () => {
  sitesLoading.value = true
  try {
    // 源站与发布站点共用同一份数据源：/api/sites/status，与转种流程保持一致
    const statusRes = await axios.get('/api/sites/status')

    const buildFromStatus = (filterField: 'is_source' | 'is_target') => {
      const result: SiteStatus[] = []
      if (!Array.isArray(statusRes.data)) return result
      for (const raw of statusRes.data) {
        const site = raw as SiteStatus
        if (!site || !site.name) continue
        if (site[filterField] !== true) continue
        // 仅展示在站点设置里配置了 Cookie 的站点，未配置则不出现
        if (site.has_cookie !== true) continue
        result.push(site)
      }
      return result
    }

    // 源站（拉取种子）：is_source 且 has_cookie
    sourceSiteOptions.value = buildFromStatus('is_source')
    // 发布站点：is_target 且 has_cookie，保留完整 SiteStatus 字段
    targetSiteOptions.value = buildFromStatus('is_target')
  } catch (error) {
    console.error('获取站点列表失败:', error)
  } finally {
    sitesLoading.value = false
  }
}

const fetchRules = async () => {
  rulesLoading.value = true
  try {
    const response = await axios.get('/api/auto-seed/rules')
    rules.value = response.data?.data || []
  } finally {
    rulesLoading.value = false
  }
}

// fetchScheduler 读取调度轮询间隔（分钟），失败时保持默认 1 分钟，不阻断页面。
const fetchScheduler = async () => {
  try {
    const response = await axios.get('/api/config/auto_seed_scheduler')
    const minutes = Number(response.data?.data?.tick_interval_minutes || 1)
    tickIntervalMinutes.value = Number.isFinite(minutes) && minutes >= 1 ? Math.floor(minutes) : 1
  } catch (e) {
    console.error('读取自动发种调度设置失败:', e)
  }
}

// saveScheduler 保存调度轮询间隔，后端会立即唤醒调度器按新间隔重算。
const saveScheduler = async () => {
  const minutes = Math.max(1, Math.floor(Number(tickIntervalMinutes.value) || 1))
  schedulerSaving.value = true
  try {
    const response = await axios.post('/api/config/auto_seed_scheduler', {
      tick_interval_minutes: minutes,
    })
    const saved = Number(response.data?.data?.tick_interval_minutes || minutes)
    tickIntervalMinutes.value = saved
    ElMessage.success(`调度轮询间隔已保存为 ${saved} 分钟`)
  } catch (e: unknown) {
    const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message
    ElMessage.error(message || '保存调度设置失败')
  } finally {
    schedulerSaving.value = false
  }
}

const fetchItems = async () => {
  loading.value = true
  try {
    const response = await axios.get('/api/auto-seed/items', {
      params: { page: page.value, page_size: pageSize.value, ...filters.value },
    })
    items.value = response.data?.data || []
    total.value = Number(response.data?.total || 0)
  } finally {
    loading.value = false
  }
}

// 点击「筛选」：换规则/源站后回到第一页再查，避免停在旧页码看到空列表。
const applyFilters = () => {
  page.value = 1
  selectedRows.value = []
  fetchItems()
}

// 选中的规则被删除、或顶部下载器切换导致该规则不在列表里时，自动回落到「全部规则」，
// 否则会出现「列表空白但筛选条看起来没选任何东西」的困惑。
watch(
  () => visibleRules.value.map((rule) => String(rule.id)).join(','),
  () => {
    const current = (filters.value.rule_id || '').trim()
    if (!current) return
    if (visibleRules.value.some((rule) => String(rule.id) === current)) return
    filters.value.rule_id = ''
    page.value = 1
    fetchItems()
  },
)

// syncProgress 手动同步一次下载器进度：后端会回写进度、对完成项触发自动发种，并写发种日志。
// 同步完刷新「自动发种列表」和「自动发种日志」，避免用户看到过期状态。
const syncProgress = async () => {
  progressSyncing.value = true
  try {
    const response = await axios.post('/api/auto-seed/progress/sync', null, {
      params: { downloader_id: filters.value.downloader_id },
    })
    const message = String(response.data?.message || '进度已同步')
    if (response.data?.success === false) ElMessage.warning(message)
    else ElMessage.success(message)
    await Promise.all([fetchItems(), fetchLogs()])
  } catch (error: unknown) {
    const message = (error as { response?: { data?: { message?: string } } })?.response?.data?.message
    ElMessage.error(message || '获取进度失败')
  } finally {
    progressSyncing.value = false
  }
}

const fetchLogs = async () => {
  logsLoading.value = true
  try {
    const response = await axios.get('/api/auto-seed/logs', {
      params: {
        page: logPage.value,
        page_size: logPageSize.value,
        ...logFilters.value,
        item_id: logFocusItem.value?.id || undefined,
        // 跟随顶部全局下载器：只拉该下载器的日志（未选时为全部）。
        // 从列表点「日志」聚焦单个种子时不加下载器条件，确保这颗种子的日志不会因切换下载器而看不到。
        downloader_id: logFocusItem.value ? undefined : filters.value.downloader_id || undefined,
      },
    })
    logs.value = response.data?.data || []
    logTotal.value = Number(response.data?.total || 0)
  } finally {
    logsLoading.value = false
  }
}

const searchLogs = () => {
  logPage.value = 1
  fetchLogs()
}

const handleLogSizeChange = () => {
  logPage.value = 1
  fetchLogs()
}

const clearLogs = async () => {
  await ElMessageBox.confirm('确定清空全部自动发种日志吗？', '清空日志')
  await axios.post('/api/auto-seed/logs/clear')
  ElMessage.success('日志已清空')
  logPage.value = 1
  await fetchLogs()
}

const handleSizeChange = () => {
  page.value = 1
  fetchItems()
}

// defaultDownloaderID 返回「新建时预填」的下载器：优先顶部全局选择；
// 顶部选的是「全部」且只有一台下载器时直接用它，避免用户还要手选。
const defaultDownloaderID = (): string => {
  const selected = (globalDownloader.selectedDownloaderId || '').trim()
  if (selected) return selected
  return downloaders.value.length === 1 ? downloaders.value[0]?.id || '' : ''
}

// normalizeSiteHost 把 RSS 地址/站点域名归一成可比较的 host：
// 去协议、去 userinfo、去端口与路径查询串、转小写、去末尾点与 www 前缀。
const normalizeSiteHost = (input: string): string => {
  let host = (input || '').trim()
  if (!host) return ''
  const schemeIndex = host.indexOf('://')
  if (schemeIndex >= 0) host = host.slice(schemeIndex + 3)
  host = host.split('/')[0].split('?')[0].split('#')[0]
  host = host.split('@').pop() || ''
  host = host.split(':')[0]
  return host.toLowerCase().replace(/\.$/, '').replace(/^www\./, '')
}

// inferSourceSiteFromRSS 按 RSS 地址的域名识别源站：
// 与站点 base_url 完全一致或为其子域（如 rss.pt.xxx.org 命中 pt.xxx.org），多个命中取最长域名。
// 识别不到返回 null —— 调用方保持用户已选值，不报错（RSSHub 等第三方地址本就对不上站点域名）。
const inferSourceSiteFromRSS = (rssUrl: string): SiteStatus | null => {
  const host = normalizeSiteHost(rssUrl)
  if (!host) return null
  let matched: SiteStatus | null = null
  let matchedLength = 0
  for (const site of sourceSiteOptions.value) {
    const baseHost = normalizeSiteHost(site.base_url || '')
    if (!baseHost) continue
    if (host !== baseHost && !host.endsWith(`.${baseHost}`)) continue
    if (baseHost.length <= matchedLength) continue
    matched = site
    matchedLength = baseHost.length
  }
  return matched
}

// onRuleRssChange RSS 地址改完（失焦/回车）后自动把源站填上，识别成功给一次轻提示。
const onRuleRssChange = () => {
  const matched = inferSourceSiteFromRSS(editingRule.value.rss_url)
  if (!matched) return
  if (editingRule.value.source_site === matched.name) return
  editingRule.value.source_site = matched.name
  ElMessage.success(`已根据 RSS 地址识别源站：${matched.name}`)
}

// onRuleDownloaderChange 切换下载器时把该下载器的发布节奏带进规则表单，用户仍可再改。
// 下载器未配置间隔（0）就带 0（=不限波），并发按下载器默认 1，语义等于「沿用下载器」。
const onRuleDownloaderChange = (downloaderID: string | number) => {
  const target = downloaders.value.find((item) => String(item.id) === String(downloaderID))
  if (!target) return
  editingRule.value.publish_interval_minutes = Number(target.publish_interval_minutes || 0)
  editingRule.value.publish_concurrency = Number(target.publish_concurrency || 1)
}

// 保种时间的输入单位：库里只有 seed_retention_minutes（分钟），单位只影响表单显示。
// 「天」按 1440 分钟换算，切换单位不改变实际保种时长。
const retentionUnit = ref<'minute' | 'day'>('minute')

// retentionDisplayValue 把分钟数换算成当前单位下的显示值（天保留 2 位，避免 60 分钟显示成 0）。
const retentionDisplayValue = computed(() => {
  const minutes = Number(editingRule.value.seed_retention_minutes || 0)
  if (retentionUnit.value === 'day') return Number((minutes / 1440).toFixed(2))
  return minutes
})

// onRetentionValueChange 把输入值换算回分钟写进规则（保存接口只认分钟）。
const onRetentionValueChange = (value: number | null | undefined) => {
  const raw = Number(value || 0)
  const minutes = retentionUnit.value === 'day' ? Math.round(raw * 1440) : Math.round(raw)
  editingRule.value.seed_retention_minutes = Math.max(0, minutes)
}

// downloaderPacingHint 在「发布节奏」下展示当前下载器的节奏，解释带出值的来源。
const downloaderPacingHint = computed(() => {
  const downloaderID = (editingRule.value.downloader_id || '').trim()
  if (!downloaderID) return ''
  const target = downloaders.value.find((item) => item.id === downloaderID)
  if (!target) return ''
  const minutes = Number(target.publish_interval_minutes || 0)
  const concurrency = Number(target.publish_concurrency || 1)
  const intervalText = minutes > 0 ? `每 ${minutes} 分钟一波` : '不限发种间隔'
  return `下载器「${target.name}」当前节奏：${intervalText}，每波 ${concurrency} 个`
})

const openRuleDialog = (rule?: Rule) => {
  if (rule) {
    const draft = { ...rule }
    // 旧版本保存规则时把节奏硬编码成 0/1：编辑时归一成「沿用下载器」，避免保存后又覆盖下载器并发
    if (!draft.publish_interval_minutes && draft.publish_concurrency <= 1) {
      draft.publish_concurrency = 0
    }
    // 旧接口不返回该字段时按默认「开启」回显；库里有值则照实回显
    draft.force_media_refresh =
      draft.force_media_refresh === undefined || draft.force_media_refresh === null
        ? true
        : Boolean(draft.force_media_refresh)
    editingRule.value = draft
  } else {
    // 新增规则默认用顶部全局下载器：避免每条规则都要手选一遍。
    const draft = emptyRule()
    draft.downloader_id = defaultDownloaderID()
    editingRule.value = draft
    // 下载器已预填时同步带出其发布节奏，用户可直接改。
    if (draft.downloader_id) onRuleDownloaderChange(draft.downloader_id)
  }
  ruleTagsText.value = parseJSON(editingRule.value.tags_json).join(',')
  ruleTargetSites.value = parseJSON(editingRule.value.target_sites_json)
  // 保种时间按「能整天/半天的值」回显成天，其余按分钟 —— 避免编辑 7 天规则时看到 10080 分钟。
  const retentionMinutes = Number(editingRule.value.seed_retention_minutes || 0)
  retentionUnit.value =
    retentionMinutes >= 1440 && retentionMinutes % 60 === 0 ? 'day' : 'minute'
  ruleDialogVisible.value = true
}

const saveRule = async () => {
  if (!(editingRule.value.downloader_id || '').trim()) {
    ElMessage.warning('请选择下载器')
    return
  }
  const payload = {
    ...editingRule.value,
    // 发布节奏：0 表示沿用下载器；不能写死，否则保存后规则里的节奏永远失效
    publish_interval_minutes: Number(editingRule.value.publish_interval_minutes || 0),
    publish_concurrency: Number(editingRule.value.publish_concurrency || 0),
    types_json: '[]',
    media_json: '[]',
    tags_json: JSON.stringify(splitText(ruleTagsText.value)),
    target_sites_json: JSON.stringify(ruleTargetSites.value),
  }
  const url = payload.id ? `/api/auto-seed/rules/${payload.id}` : '/api/auto-seed/rules'
  await axios[payload.id ? 'put' : 'post'](url, payload)
  ElMessage.success('规则已保存')
  ruleDialogVisible.value = false
  await fetchRules()
}

const toggleRuleEnabled = async (row: Rule, val: boolean) => {
  const prev = row.enabled
  row.enabled = val
  try {
    await axios.put(`/api/auto-seed/rules/${row.id}`, { ...row, enabled: val })
    ElMessage.success(val ? '规则已开启' : '规则已关闭')
  } catch {
    row.enabled = prev
    ElMessage.error('切换失败')
  }
}

const triggerRule = async (rule: Rule) => {
  await axios.post(`/api/auto-seed/rules/${rule.id}/trigger`)
  ElMessage.success('已触发拉取')
}

const deleteRule = async (rule: Rule) => {
  await ElMessageBox.confirm('确定删除这条自动发种规则吗？', '删除规则')
  await axios.delete(`/api/auto-seed/rules/${rule.id}`)
  ElMessage.success('规则已删除')
  await fetchRules()
}

// openManualDialog 打开「添加种子地址」弹框，下载器默认取顶部全局选择。
const openManualDialog = () => {
  manualForm.value = {
    torrent_url: '',
    source_site: '',
    downloader_id: defaultDownloaderID(),
  }
  manualDialogVisible.value = true
}

const addManual = async () => {  await axios.post('/api/auto-seed/items/manual', manualForm.value)
  ElMessage.success('已添加')
  manualDialogVisible.value = false
  manualForm.value = { torrent_url: '', source_site: '', downloader_id: '' }
  await fetchItems()
}

const openOrganizeDialog = (row: Item) => {
  if (!row.torrent_id || !(row.source_site || row.site_name)) {
    ElMessage.warning('缺少源站或种子 ID，无法打开完整整理页面')
    return
  }
  crossSeedStore.reset()
  const sourceName = row.source_site || row.site_name
  const siteIdentifier = row.site_name || sourceName
  const workingTorrent: WorkingTorrent = {
    name: row.name,
    save_path: row.save_path || '',
    size: Number(row.size_bytes || 0),
    size_formatted: formatGB(Number(row.size_bytes || 0)),
    progress: Number(row.progress || 0),
    state: row.downloaded || Number(row.progress || 0) >= 99.9 ? '已完成' : '下载中',
    sites: {
      [sourceName]: {
        comment: row.detail_url || row.torrent_url || row.torrent_id,
        torrentId: row.torrent_id,
        site: siteIdentifier,
        site_name: siteIdentifier,
        migration: 1,
      },
    },
    total_uploaded: 0,
    total_uploaded_formatted: '-',
    downloaderId: row.downloader_id,
    downloaderIds: row.downloader_id ? [row.downloader_id] : [],
    downloaderHash: row.downloader_hash || '',
  }
  crossSeedStore.setParams(workingTorrent)
  crossSeedStore.setSourceInfo({
    name: sourceName,
    site: siteIdentifier,
    torrentId: row.torrent_id,
  })
  crossSeedStore.setTaskId(`db_${row.torrent_id}_${siteIdentifier}`)
  organizingRow.value = row
  crossSeedPanelKey.value += 1
  crossSeedDialogVisible.value = true
}

const saveOrganize = async () => {
  if (!organizeForm.value.id) return
  try {
    await axios.put(`/api/auto-seed/items/${organizeForm.value.id}/organize`, {
      ...organizeForm.value,
      tags: splitText(organizeTagsText.value),
    })
    ElMessage.success('已整理')
    organizeDialogVisible.value = false
  } catch (error) {
    ElMessage.error(`保存整理失败：${apiErrorMessage(error, '请求未完成，请稍后重试')}`)
  } finally {
    await Promise.allSettled([fetchItems()])
  }
}

const handleCrossSeedSeedInfoUpdated = async () => {
  const row = organizingRow.value
  if (!row?.id) return
  await axios.put(`/api/auto-seed/items/${row.id}/organize`, {})
  await fetchItems()
}

const closeCrossSeedOrganize = () => {
  crossSeedDialogVisible.value = false
  organizingRow.value = null
  crossSeedStore.reset()
}

const handleCrossSeedOrganizeComplete = async () => {
  await handleCrossSeedSeedInfoUpdated()
  closeCrossSeedOrganize()
}

const openPublishDialog = (rows: Item[]) => {
  publishRows.value = rows
  publishTargetSites.value = []
  publishDialogVisible.value = true
}

// ElMessageBox 的「取消 / 关闭」是以 reject 字符串的形式抛出的，不能当成接口失败弹错误。
const isDialogCancel = (error: unknown) => error === 'cancel' || error === 'close'

// 从接口错误里取可读原因：推送/发布失败时后端返回 HTTP 4xx，
// 正文形如 {success:false, message, data:{results:[{message}]}}，逐条原因比外层 message 更有用。
const apiErrorMessage = (error: unknown, fallback: string): string => {
  if (axios.isAxiosError(error)) {
    const payload = error.response?.data as
      | { message?: string; error?: string; data?: { results?: Array<{ message?: string }> } }
      | undefined
    const firstResult = payload?.data?.results?.find((item) => item?.message)?.message
    return firstResult || payload?.message || payload?.error || error.message || fallback
  }
  if (error instanceof Error && error.message) return error.message
  return fallback
}

const pushItems = async (rows: Item[]) => {
  const candidates = rows.filter((row) => !isWorkflowStarted(row.status))
  if (!candidates.length) {
    ElMessage.warning('选中的记录都已经进入后续流程了')
    return
  }
  const retainedCount = candidates.filter((row) => isRetained(row.status)).length
  const hint = retainedCount
    ? `其中 ${retainedCount} 条是已清理的记录，会重新抓取种子并再次下载。`
    : ''
  try {
    await ElMessageBox.confirm(
      `确定将 ${candidates.length} 条记录推送到下载器并进入后续流程吗？${hint}`,
      '推送种子',
    )
  } catch (error) {
    // 取消确认：静默返回，不弹任何提示。
    if (isDialogCancel(error)) return
    throw error
  }

  try {
    const response = await axios.post('/api/auto-seed/items/push', {
      ids: candidates.map((row) => row.id),
    })
    const results = (response.data?.results || []) as Array<{ success?: boolean; message?: string }>
    const pushedCount =
      Number(response.data?.pushed_count ?? 0) || results.filter((item) => item?.success).length
    const failed = results.filter((item) => item && item.success === false)
    if (failed.length > 0) {
      // 部分成功：说清成功/失败条数并给出第一条原因，其余可在「未推送原因」列查看。
      ElMessage.warning(
        `已推送 ${pushedCount} 条，${failed.length} 条失败：${failed[0].message || '原因未知'}`,
      )
    } else {
      ElMessage.success(`已推送 ${pushedCount} 条`)
    }
  } catch (error) {
    ElMessage.error(`推送失败：${apiErrorMessage(error, '请求未完成，请查看自动发种日志')}`)
  } finally {
    // 无论成功失败都刷新：失败原因会写进「未推送原因」列，刷新后立刻能看到。
    await Promise.allSettled([fetchItems()])
  }
}

const publishSelected = async () => {
  try {
    await axios.post('/api/auto-seed/items/publish', {
      ids: publishRows.value.map((row) => row.id),
      target_sites: publishTargetSites.value,
    })
    ElMessage.success('已加入下载器发布队列')
    publishDialogVisible.value = false
  } catch (error) {
    ElMessage.error(`加入发布队列失败：${apiErrorMessage(error, '请求未完成，请查看发布日志')}`)
  } finally {
    await Promise.allSettled([fetchItems()])
  }
}

const deleteItems = async (rows: Item[]) => {
  try {
    await ElMessageBox.confirm('确定删除记录，并删除下载器里的种子和文件吗？', '删除种子')
  } catch (error) {
    if (isDialogCancel(error)) return
    throw error
  }
  try {
    await axios.post('/api/auto-seed/items/delete', {
      ids: rows.map((row) => row.id),
      delete_files: true,
    })
    ElMessage.success('已删除')
  } catch (error) {
    ElMessage.error(`删除失败：${apiErrorMessage(error, '请求未完成，请稍后重试')}`)
  } finally {
    await Promise.allSettled([fetchItems()])
  }
}

// 点击列表里的「日志」：切到「自动发种日志」页签，并只显示该种子的日志。
// 用 item_id 精确过滤（同一条记录重新推送后日志仍归属同一 ID），同时清掉旧的阶段/结果/搜索条件。
const openLogs = (row: Item) => {
  logFocusItem.value = { id: row.id, label: row.name || row.torrent_id || `#${row.id}` }
  logFilters.value = { stage: '', status: '', search: '' }
  logPage.value = 1
  if (activeTab.value === 'logs') {
    fetchLogs()
    return
  }
  // 切页签由 watch(activeTab) 触发 fetchLogs，此时 logFocusItem 已就绪。
  activeTab.value = 'logs'
}

// 清除「只看某个种子」的聚焦，恢复全部日志。
const clearLogFocus = () => {
  if (!logFocusItem.value) return
  logFocusItem.value = null
  logPage.value = 1
  fetchLogs()
}

const downloaderName = (id: string) =>
  downloaders.value.find((item) => item.id === id)?.name || id || '-'
// 保种时间展示：库里只存分钟，整天（或整小时级的天）用「天」读，其余仍按分钟。
// 0 表示不自动清理，用 zeroText 表达。
const formatRetentionMinutes = (minutes: number, zeroText = '不清理') => {
  const value = Number(minutes || 0)
  if (!(value > 0)) return zeroText
  if (value % 1440 === 0) return `${value / 1440} 天`
  // 1.5 天 = 2160 分钟这类整小时值也用天展示，避免出现 2160 分钟这种读不动的数字。
  if (value >= 1440 && value % 60 === 0) return `${Number((value / 1440).toFixed(2))} 天`
  return `${value} 分钟`
}
// 规则下拉展示：名称 + ID，重名时也能区分。
const ruleLabel = (row: Rule) => `${row.name || '未命名规则'}（#${row.id}）`
// 发布节奏展示：间隔与并发都为 0（或历史默认的 0/1）表示沿用下载器设置。
const publishPacingText = (row: Rule) => {
  const interval = Number(row.publish_interval_minutes || 0)
  const concurrency = Number(row.publish_concurrency || 0)
  // 旧版本保存规则时硬编码成 0/1，这里的 1 不是用户配置，按未配置处理
  if (interval <= 0 && concurrency <= 1) return '沿用下载器'
  const parts: string[] = []
  if (interval > 0) parts.push(`${interval} 分钟/波`)
  if (concurrency > 0) parts.push(`${concurrency} 个/波`)
  return parts.join(' · ')
}
const sourceDetailURL = (row: Item) => row.detail_url || row.torrent_url || ''
const formatGB = (bytes: number) =>
  bytes > 0 ? `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB` : '-'
const displayType = (value: string) => typeDisplayMap[(value || '').trim()] || value || '-'
const displayMedium = (value: string) => mediumDisplayMap[(value || '').trim()] || value || '-'
const isWorkflowStarted = (status: string) =>
  ['pushed', 'organized', 'published'].includes((status || '').trim())
// 保种到期已清理：记录保留仅用于 RSS 去重，种子与文件已从下载器删除；重新推送可将它拉回正常流程。
const isRetained = (status: string) => (status || '').trim() === 'retained'
const subtitlePreview = (value: string) => {
  const text = (value || '').trim()
  if (!text) return '-'
  const chars = Array.from(text)
  return chars.length > 20 ? `${chars.slice(0, 20).join('')}...` : text
}
const statusText = (row: Item) => {
  // retained 比 deleted_from_downloader 更具体：保种清理后下载器里自然也没有该种子，优先显示保种状态。
  const status = (row.status || '').trim()
  if (status === 'retained') return '保种到期'
  if (row.deleted_from_downloader) return '已删除'
  return (
    ({
      pending: '未推送',
      pushed: '已推送',
      organized: '已整理',
      published: '已发布',
      rejected: '未推送',
    })[status] || status
  )
}
const statusType = (row: Item) => {
  const status = (row.status || '').trim()
  if (status === 'retained') return 'info'
  if (row.deleted_from_downloader) return 'danger'
  return (
    ({
      pending: 'info',
      pushed: 'primary',
      organized: 'warning',
      published: 'success',
      rejected: 'danger',
    })[status] || 'info'
  )
}
const publishResults = (row: Item): { label: string; url?: string }[] => {
  if (!row.publish_results_json) return []
  try {
    const raw = JSON.parse(row.publish_results_json)
    if (!Array.isArray(raw)) return []
    return raw.map((item) => {
      if (typeof item === 'string') return { label: item }
      const target = item?.target_site || item?.targetSite || item?.result?.target_site || '站点'
      const result = item?.result || {}
      const status =
        item?.status_text || result?.message || (result?.success ? '发布成功' : '已入队')
      const seedingTime = item?.seeding_time || elapsedSince(item?.updated_at)
      return {
        label: [target, status, seedingTime].filter(Boolean).join(' · '),
        url: item?.result_url || result?.result_url || result?.url,
      }
    })
  } catch {
    return []
  }
}

const elapsedSince = (value?: string): string => {
  if (!value) return ''
  const publishedAt = new Date(value.replace(' ', 'T'))
  const elapsed = Date.now() - publishedAt.getTime()
  if (!Number.isFinite(elapsed) || elapsed < 0) return ''
  const minutes = Math.floor(elapsed / 60_000)
  if (minutes < 1) return '刚刚'
  if (minutes < 60) return `${minutes}分钟`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}小时`
  const days = Math.floor(hours / 24)
  return `${days}天${hours % 24 ? `${hours % 24}小时` : ''}`
}

const formatElapsedTime = (value?: string): string => elapsedSince(value) || '-'

watch(activeTab, (tab) => {
  if (tab === 'rules') fetchRules()
  // 日志页签按需拉取：切过去时重新查一次，保证看到的是最新事件。
  if (tab === 'logs') fetchLogs()
})

// loadGlobalDownloaderSelection 读取顶部全局下载器选择（首次请求服务端，之后走内存缓存）。
// 参数/返回：无参数；返回选中的下载器 ID，读取失败时返回空字符串。
// 失败场景：请求异常时降级为“全部下载器”，不阻断页面加载。
// 副作用：可能发起一次 GET /api/ui_settings/global_downloader 请求。
const loadGlobalDownloaderSelection = async () => {
  try {
    return (await globalDownloader.loadSelection()).trim()
  } catch (e) {
    console.error('读取全局下载器选择失败:', e)
    return ''
  }
}

// 顶部下载器切换即生效：同步「任务列表」的下载器筛选，并作为「获取进度」的同步范围。
watch(
  () => globalDownloader.selectedDownloaderId,
  (id) => {
    // 初始化阶段由 onMounted 统一处理，避免重复请求。
    if (uiInitializing.value) return
    const normalized = (id || '').trim()
    if ((filters.value.downloader_id || '') === normalized) return
    filters.value.downloader_id = normalized
    page.value = 1
    fetchItems()
    // 日志页签同步切换范围：否则停在旧下载器的日志上看不出变化。
    logPage.value = 1
    if (activeTab.value === 'logs') fetchLogs()
  },
)

onMounted(async () => {
  await Promise.all([fetchDownloaders(), fetchSiteOptions()])
  // 下载器范围只由顶部菜单决定：无论顶部是“全部”还是某个下载器，都覆盖页面默认值。
  const globalDownloaderId = await loadGlobalDownloaderSelection()
  filters.value.downloader_id = globalDownloaderId
  await Promise.all([fetchItems(), fetchRules(), fetchScheduler()])
  uiInitializing.value = false
})
</script>

<style scoped>
.auto-seed-view {
  height: 100%;
  display: flex;
  flex-direction: column;
}
.auto-tabs {
  flex: 1;
  min-height: 0;
}
.auto-tabs :deep(.el-tabs__content) {
  height: calc(100% - 48px);
}
.auto-tabs :deep(.el-tab-pane) {
  height: 100%;
  display: flex;
  flex-direction: column;
}
.toolbar {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  border-bottom: 1px solid var(--el-border-color-lighter);
}
/* 从列表跳转过来时的聚焦提示：长标题不撑破工具栏。 */
.log-focus-tag {
  max-width: 320px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 「查看全部日志」：与聚焦标签同一行，明确给出退出该种子过滤的入口 */
.log-focus-clear {
  flex-shrink: 0;
}
.scheduler-setting {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-left: auto;
  min-width: 0;
}
.scheduler-label {
  color: var(--el-text-color-regular);
  white-space: nowrap;
}
.scheduler-input {
  width: 110px;
}
.scheduler-unit {
  color: var(--el-text-color-regular);
  white-space: nowrap;
}
.scheduler-hint {
  color: var(--el-text-color-secondary);
  font-size: 12px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.filter {
  width: 130px;
}
/* 规则名较长，单独给宽一点 */
.filter-rule {
  width: 190px;
}
.search {
  width: 220px;
}
.spacer {
  flex: 1;
}
.table {
  flex: 1;
  min-height: 0;
}
.subtitle-cell {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  vertical-align: bottom;
}
.pager {
  padding: 10px 14px;
  display: flex;
  justify-content: flex-end;
}

/* 手机卡片列表容器：接替表格占满剩余高度 */
.mobile-card-scroll {
  flex: 1 1 auto;
  min-height: 0;
}
.card-title-block {
  min-width: 0;
}
.log-message {
  white-space: pre-wrap;
  word-break: break-word;
}
.tag {
  margin: 2px;
}
.publish-results {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.publish-result {
  font-size: 12px;
}
/* 「推送」按钮外面套了 tooltip 容器，这里补回 el-button + el-button 的左右间距 */
.push-action-wrap {
  display: inline-block;
  margin: 0 12px;
}
.inline-fields {
  display: flex;
  gap: 10px;
}
/* 保种时间：数值 + 单位下拉 + 说明，纵向居中对齐，避免 input 被 stretch */
.retention-fields {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.retention-fields .unit {
  margin-left: 0;
}
.unit {
  margin-left: 8px;
  color: var(--el-text-color-secondary);
}
.switch-gap {
  margin-left: 18px;
}
/* 规则弹框里的「开启 / 关闭」按钮组说明 */
.toggle-tip {
  margin-left: 12px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}
/* 规则弹框「发布节奏」说明：换行不挤压输入框 */
.pacing-tip {
  flex-basis: 100%;
  margin-top: 6px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}
/* 未配置节奏（沿用下载器）时弱化显示，避免误读成「0 分钟一波」 */
.pacing-inherited {
  color: var(--el-text-color-placeholder);
}
/* 「发布节奏」里显示下载器当前节奏（带出的来源） */
.pacing-tip__source {
  margin-bottom: 2px;
  color: var(--el-text-color-regular);
}
.auto-cross-seed-overlay {
  position: fixed;
  inset: 0;
  z-index: 2000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: rgba(0, 0, 0, 0.45);
}
.auto-cross-seed-card {
  width: min(1280px, calc(100vw - 48px));
  height: min(860px, calc(100vh - 48px));
  display: flex;
  flex-direction: column;
}
.auto-cross-seed-card :deep(.el-card__body) {
  flex: 1;
  min-height: 0;
  padding: 0;
}
.auto-cross-seed-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
@media (max-width: 900px) {
  .toolbar {
    flex-wrap: wrap;
  }
  .filter,
  .search {
    width: 100%;
  }
}

@media (max-width: 768px) {
  /* 手机上由整页滚动：页签不再锁 100% 高度，否则卡片列表会被压成一条 */
  .auto-seed-view {
    height: auto;
    min-height: 100%;
  }
  .auto-tabs {
    /* 不再用 flex:1 锁高：手机端高度由卡片内容撑开，交给外层 .main-content 滚动 */
    flex: none;
  }
  .auto-tabs :deep(.el-tabs__content) {
    height: auto;
    /* Element Plus 默认 overflow:hidden，会把超出的卡片裁掉 */
    overflow: visible;
  }
  .auto-tabs :deep(.el-tab-pane) {
    height: auto;
  }
  .mobile-card-scroll {
    /* 由整页滚动，容器不自己滚也不限高 */
    flex: none;
    min-height: 0;
    overflow: visible;
  }

  .toolbar {
    gap: 8px;
    padding: 8px 10px;
  }
  /* 工具栏按钮两两一行，点按区域够大 */
  .toolbar > .el-button {
    flex: 1 1 calc(50% - 4px);
    margin-left: 0;
  }
  .toolbar .spacer {
    display: none;
  }
  .log-focus-tag {
    max-width: 100%;
  }

  .scheduler-setting {
    flex-wrap: wrap;
    margin-left: 0;
    width: 100%;
  }
  .scheduler-hint {
    white-space: normal;
  }

  /* 卡片操作按钮：一行三个，窄屏也能一次点准 */
  .pt-m-card__actions .el-button {
    flex: 1 1 calc(33.333% - 6px);
  }

  .pager {
    justify-content: flex-start;
    padding: 8px 10px;
  }
}
</style>
