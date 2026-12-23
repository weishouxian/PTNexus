<template>
  <div class="torrents-view">
    <el-alert
      v-if="error"
      :title="error"
      type="error"
      show-icon
      :closable="false"
      center
      style="margin-bottom: 15px"
    ></el-alert>

    <div class="page-actions">
      <el-button type="warning" @click="openBatchFetchDialog" plain>
        <el-icon style="margin-right: 5px">
          <Download />
        </el-icon>
        获取数据
      </el-button>

      <div class="standard-filter-group">
        <MobileFilterCollapse>
        <el-select
          v-model="activeFilters.mediumFilters"
          multiple
          collapse-tags
          collapse-tags-tooltip
          clearable
          placeholder="媒介"
          class="standard-filter-select"
          @change="handleStandardFilterChange"
        >
          <el-option
            v-for="value in uniqueMediums"
            :key="value"
            :label="formatStandardValue('medium', value)"
            :value="value"
          />
        </el-select>
        <el-select
          v-model="activeFilters.typeFilters"
          multiple
          collapse-tags
          collapse-tags-tooltip
          clearable
          placeholder="类型"
          class="standard-filter-select"
          @change="handleStandardFilterChange"
        >
          <el-option
            v-for="value in uniqueTypes"
            :key="value"
            :label="formatStandardValue('type', value)"
            :value="value"
          />
        </el-select>
        <el-select
          v-model="activeFilters.sourceFilters"
          multiple
          collapse-tags
          collapse-tags-tooltip
          clearable
          placeholder="地区"
          class="standard-filter-select"
          @change="handleStandardFilterChange"
        >
          <el-option
            v-for="value in uniqueSources"
            :key="value"
            :label="formatStandardValue('source', value)"
            :value="value"
          />
        </el-select>
        </MobileFilterCollapse>
      </div>

      <div class="name-header-container">
        <MobileFilterCollapse>
        <el-input
          v-model="nameSearch"
          placeholder="搜索名称..."
          clearable
          class="search-input"
          @click.stop
        />
        </MobileFilterCollapse>
        <span class="name-header-actions" @click.stop>
              <ColumnToggle
                v-model="visibleColumns"
                :columns="torrentsColumns"
                :defaults="defaultTorrentsVisibleColumns"
              />
              <el-button type="primary" @click="openFilterDialog" plain class="filter-trigger">
                筛选
              </el-button>
              <!-- 一键扫描问题资源：按编辑页「发布前提醒」口径扫描全部资源并落库告警状态 -->
              <el-button
                type="warning"
                plain
                class="filter-trigger"
                :loading="scanningWarnings"
                @click="handleScanWarnings"
              >
                一键扫描问题资源
              </el-button>
              <el-checkbox
                v-model="warningOnly"
                @change="handleWarningOnlyChange"
                style="margin: 0 8px 0 4px"
              >
                只看有警告
              </el-checkbox>
              <!-- 清空筛选项：一键清掉弹窗里的站点/路径/状态/标签/做种数/最后发种时间等全部条件 -->
              <el-button
                v-if="activeFilterCount > 0"
                type="danger"
                plain
                class="filter-trigger"
                :title="`清空全部筛选项（当前 ${activeFilterCount} 项生效）`"
                @click="clearAllFilters"
              >
                清空筛选({{ activeFilterCount }})
              </el-button>
              <!-- 顶栏刷新在该页已收起，刷新按钮挪到这里，紧挨筛选按钮 -->
              <el-button
                type="success"
                plain
                :loading="syncingDownloaderData"
                :disabled="syncingDownloaderData"
                @click="handleHeaderRefresh"
              >
                刷新
              </el-button>
            </span>
      </div>
    </div>

    <!-- 剧集坐标筛选：从「删除分集被合集拦下 → 查看该资源全部种子」跳转过来时显示 -->
    <div v-if="seriesFilter" class="series-filter-bar">
      <span class="series-filter-label">按资源筛选：</span>
      <el-tag type="warning" closable @close="clearSeriesFilter">{{ seriesFilterLabel }}</el-tag>
      <span class="series-filter-hint">同一部剧的分集与合集都会列在这里</span>
    </div>

    <!-- 最近一次获取下载器数据的时间与各下载器磁盘余量（跟随顶部下载器选择） -->
    <div class="sync-meta-bar">
      <span class="sync-meta-label">最近获取下载器数据：</span>
      <span class="sync-meta-time">{{ syncMetaTimeText }}</span>
      <span
        v-for="item in visibleSyncMetaDownloaders"
        :key="item.id"
        class="sync-meta-space"
        :title="item.error || ''"
      >
        <span class="sync-meta-name">{{ item.name }}</span>
        <span>剩余</span>
        <b :class="{ 'space-warning': isLowSpace(item) }">
          {{ item.free_bytes > 0 ? formatBytes(item.free_bytes) : '未知' }}
        </b>
      </span>
    </div>

    <!-- 顶部工具栏分页：和底部共用同一套分页状态 -->
    <el-pagination
      v-if="totalTorrents > 0"
      class="glass-pagination top-pagination"
      style="justify-content: flex-end"
      v-model:current-page="currentPage"
      v-model:page-size="pageSize"
      :page-sizes="[5, 10, 20, 50, 100, 1000]"
      :total="totalTorrents"
      layout="total, sizes, prev, pager, next, jumper"
      size="small"
      @size-change="handleSizeChange"
      @current-change="handleCurrentChange"
      background
    />

    <!-- [修改] 使用 v-if 确保在加载设置后再渲染表格 -->
    <el-table
      v-if="settingsLoaded"
      :data="allData"
      v-loading="loading"
      element-loading-text="正在刷新种子数据..."
      border
      height="100%"
      ref="tableRef"
      row-key="unique_id"
      @row-click="handleRowClick"
      @sort-change="handleSortChange"
      @selection-change="handleSelectionChange"
      :default-sort="defaultSortForTable"
      empty-text="无数据或当前筛选条件下无结果"
      class="glass-table"
    >
      <!-- ... (其他列保持不变) ... -->
      <el-table-column type="expand" width="1">
        <template #default="props">
          <div class="expand-content">
            <template v-for="siteName in expandedSiteNames(props.row)" :key="siteName">
              <template v-if="props.row.sites[siteName]">
                <!-- 对于未做种状态的站点，使用可点击的div而不是链接 -->
                <div
                  v-if="props.row.sites[siteName].state === '未做种'"
                  style="cursor: pointer; display: inline-block; width: 100%; text-align: center"
                  @click.stop="
                    handleSiteClick(props.row.name, {
                      name: siteName,
                      data: props.row.sites[siteName],
                    })
                  "
                >
                  <el-tag
                    effect="dark"
                    :type="getTagType(props.row.sites[siteName], props.row, siteName)"
                    :title="siteTagTooltip(props.row, siteName)"
                    style="text-align: center; width: 100%"
                  >
                    <span class="site-tag-label">
                      <span
                        v-if="publishRecordForSite(props.row, siteName)"
                        class="publish-mark"
                        :class="`publish-mark--${publishRecordForSite(props.row, siteName)!.group}`"
                        >{{ publishMarkOf(publishRecordForSite(props.row, siteName)!) }}</span
                      >{{ siteName }}
                    </span>
                    <div>({{ formatBytes(props.row.sites[siteName].uploaded) }})</div>
                    <span
                      v-if="canRemoveSiteLink(props.row, siteName)"
                      class="site-link-remove"
                      :class="{ 'is-busy': removingSiteLinkKey === siteLinkKey(props.row, siteName) }"
                      title="删除站点连接（只清除该站点的详情链接地址）"
                      @click.stop.prevent="confirmRemoveSiteLink(props.row, siteName)"
                    >
                      <el-icon><Close /></el-icon>
                    </span>
                  </el-tag>
                </div>
                <!-- 对于有链接的站点，使用链接 -->
                <a
                  v-else-if="
                    props.row.sites[siteName] && hasLink(props.row.sites[siteName], siteName)
                  "
                  :href="getLink(props.row.sites[siteName], siteName)!"
                  target="_blank"
                  style="text-decoration: none"
                >
                  <el-tag
                    effect="dark"
                    :type="getTagType(props.row.sites[siteName], props.row, siteName)"
                    :title="siteTagTooltip(props.row, siteName)"
                    style="text-align: center"
                  >
                    <span class="site-tag-label">
                      <span
                        v-if="publishRecordForSite(props.row, siteName)"
                        class="publish-mark"
                        :class="`publish-mark--${publishRecordForSite(props.row, siteName)!.group}`"
                        >{{ publishMarkOf(publishRecordForSite(props.row, siteName)!) }}</span
                      >{{ siteName }}
                    </span>
                    <div>({{ formatBytes(props.row.sites[siteName].uploaded) }})</div>
                    <span
                      v-if="canRemoveSiteLink(props.row, siteName)"
                      class="site-link-remove"
                      :class="{ 'is-busy': removingSiteLinkKey === siteLinkKey(props.row, siteName) }"
                      title="删除站点连接（只清除该站点的详情链接地址）"
                      @click.stop.prevent="confirmRemoveSiteLink(props.row, siteName)"
                    >
                      <el-icon><Close /></el-icon>
                    </span>
                  </el-tag>
                </a>
                <!-- 对于其他站点，使用可点击的div -->
                <div
                  v-else
                  style="cursor: pointer; display: inline-block; width: 100%; text-align: center"
                  @click.stop="
                    handleSiteClick(props.row.name, {
                      name: siteName,
                      data: props.row.sites[siteName],
                    })
                  "
                >
                  <el-tag
                    effect="dark"
                    :type="getTagType(props.row.sites[siteName], props.row, siteName)"
                    :title="siteTagTooltip(props.row, siteName)"
                    style="text-align: center; width: 100%"
                  >
                    <span class="site-tag-label">
                      <span
                        v-if="publishRecordForSite(props.row, siteName)"
                        class="publish-mark"
                        :class="`publish-mark--${publishRecordForSite(props.row, siteName)!.group}`"
                        >{{ publishMarkOf(publishRecordForSite(props.row, siteName)!) }}</span
                      >{{ siteName }}
                    </span>
                    <div>({{ formatBytes(props.row.sites[siteName].uploaded) }})</div>
                    <span
                      v-if="canRemoveSiteLink(props.row, siteName)"
                      class="site-link-remove"
                      :class="{ 'is-busy': removingSiteLinkKey === siteLinkKey(props.row, siteName) }"
                      title="删除站点连接（只清除该站点的详情链接地址）"
                      @click.stop.prevent="confirmRemoveSiteLink(props.row, siteName)"
                    >
                      <el-icon><Close /></el-icon>
                    </span>
                  </el-tag>
                </div>
              </template>
              <!-- 没有做种数据：若曾有发布记录，仍按发布状态着色（如发布失败/站点已存在） -->
              <template v-else>
                <el-tag
                  v-if="publishRecordForSite(props.row, siteName)"
                  effect="dark"
                  :type="getTagType(undefined, props.row, siteName)"
                  :title="siteTagTooltip(props.row, siteName)"
                  style="width: 100%"
                >
                  <span class="site-tag-label">
                    <span
                      class="publish-mark"
                      :class="`publish-mark--${publishRecordForSite(props.row, siteName)!.group}`"
                      >{{ publishMarkOf(publishRecordForSite(props.row, siteName)!) }}</span
                    >{{ siteName }}
                  </span>
                </el-tag>
                <el-tag v-else type="info" effect="plain">{{ siteName }}</el-tag>
              </template>
            </template>
          </div>

          <!-- 该种子的发布记录明细：发过哪些站点、结果、失败原因（默认折叠，点标题展开） -->
          <div v-if="props.row.publish_sites && props.row.publish_sites.length" class="publish-detail">
            <div
              class="publish-detail__header"
              :class="{ 'is-expanded': isPublishDetailExpanded(props.row) }"
              role="button"
              tabindex="0"
              :title="isPublishDetailExpanded(props.row) ? '收起发布记录' : '展开发布记录'"
              @click.stop="togglePublishDetail(props.row)"
              @keydown.enter.stop.prevent="togglePublishDetail(props.row)"
              @keydown.space.stop.prevent="togglePublishDetail(props.row)"
            >
              <el-icon class="publish-detail__arrow"><CaretBottom /></el-icon>
              <span class="publish-detail__title">发布记录</span>
              <span class="publish-detail__hint">
                共 {{ props.row.publish_sites.length }} 个站点，同一站点多次发布取最新状态
              </span>
              <span class="publish-detail__toggle-text">{{
                isPublishDetailExpanded(props.row) ? '收起' : '展开'
              }}</span>
            </div>
            <el-table
              v-if="isPublishDetailExpanded(props.row)"
              :data="props.row.publish_sites"
              size="small"
              border
              max-height="230"
              class="publish-detail__table"
            >
              <el-table-column prop="site" label="站点" width="150" />
              <el-table-column label="状态" width="140" align="center">
                <template #default="detail">
                  <span class="publish-status-text" :class="`publish-status-text--${detail.row.group}`">
                    {{ publishStatusLabel(detail.row) }}
                  </span>
                </template>
              </el-table-column>
              <el-table-column label="次数" width="70" align="center">
                <template #default="detail">
                  <span :title="`该站点共发布 ${detail.row.count} 次`">{{ detail.row.count }}</span>
                </template>
              </el-table-column>
              <el-table-column label="最后发布" width="165" align="center">
                <template #default="detail">
                  <span :title="detail.row.last_at || '未知'">
                    {{ detail.row.last_at ? formatElapsedPublishTime(detail.row.last_at) : '-' }}
                  </span>
                </template>
              </el-table-column>
              <el-table-column label="失败原因" min-width="280">
                <template #default="detail">
                  <span v-if="detail.row.reason" class="publish-reason" :title="detail.row.reason">
                    {{ detail.row.reason }}
                  </span>
                  <span v-else class="publish-reason publish-reason--empty">-</span>
                </template>
              </el-table-column>
              <el-table-column label="详情" width="90" align="center">
                <template #default="detail">
                  <el-link
                    v-if="detail.row.result_url"
                    type="primary"
                    :href="detail.row.result_url"
                    target="_blank"
                    :underline="false"
                    @click.stop
                  >
                    发布页
                  </el-link>
                  <span v-else class="publish-reason--empty">-</span>
                </template>
              </el-table-column>
            </el-table>
          </div>
        </template>
      </el-table-column>

      <el-table-column label="转种" width="80" align="center">
        <template #default="scope">
          <el-button
            type="primary"
            size="small"
            @click.stop="startCrossSeed(scope.row)"
            :disabled="!isDevEnv && scope.row.progress < 100"
          >
            转种
          </el-button>
        </template>
      </el-table-column>

      <el-table-column type="selection" width="45" align="center" :selectable="checkSelectable" />

      <el-table-column
        prop="name" min-width="450" sortable="custom">
        <template #header>
          <div class="name-header-title">种子</div>
        </template>
        <template #default="scope">
          <span class="torrent-name-cell" :class="getSourceDataStatusClass(scope.row)">
            {{ scope.row.name }}
          </span>
        </template>
      </el-table-column>

      <el-table-column
        v-for="col in orderedColumns"
        :key="col.prop"
        :prop="col.prop"
        :label="col.label"
        :width="columnRenderMeta(col.prop).width"
        :min-width="columnRenderMeta(col.prop).minWidth"
        :align="columnRenderMeta(col.prop).align"
        :header-align="columnRenderMeta(col.prop).headerAlign"
        :sortable="columnRenderMeta(col.prop).sortable"
      >
        <template #header v-if="col.prop === 'publish_status'">
          <div class="publish-header-title" title="各目标站点的发布结果汇总：✓成功 =已存在 ✗失败 ⏳进行中">
            发布
          </div>
        </template>
        <template #default="scope">
          <span v-if="col.prop === 'source_data_status'" :class="getSourceDataStatusClass(scope.row)">
            {{ getSourceDataStatusLabel(scope.row) }}
          </span>

          <span v-else-if="col.prop === 'type'" :title="scope.row.type || ''">{{
            formatStandardValue('type', scope.row.type)
          }}</span>

          <span v-else-if="col.prop === 'medium'" :title="scope.row.medium || ''">{{
            formatStandardValue('medium', scope.row.medium)
          }}</span>

          <span v-else-if="col.prop === 'source'" :title="scope.row.source || ''">{{
            formatStandardValue('source', scope.row.source)
          }}</span>

          <div
            v-else-if="col.prop === 'tags'"
            class="tags-cell"
            :title="(scope.row.tags || []).join(' / ') || '无标签'"
          >
            <template v-if="scope.row.tags && scope.row.tags.length > 0">
              <el-tag
                v-for="tag in scope.row.tags"
                :key="tag"
                size="small"
                type="info"
                effect="plain"
                >{{ tag }}</el-tag
              >
            </template>
            <span v-else class="tags-cell-empty">-</span>
          </div>

          <div v-else-if="col.prop === 'warnings'" class="warning-cell">
            <el-tooltip
              v-if="getRowWarnings(scope.row).length > 0"
              placement="top"
              :teleported="true"
            >
              <template #content>
                <div class="row-warning-tooltip">
                  <div
                    v-for="warning in getRowWarnings(scope.row)"
                    :key="warning.key"
                    class="row-warning-tooltip__item"
                  >
                    <strong>{{ warning.label }}</strong>：{{ warning.message }}
                  </div>
                </div>
              </template>
              <el-tag type="warning" size="small" class="warning-tag">
                {{ getRowWarnings(scope.row).length }} 项警告
              </el-tag>
            </el-tooltip>
            <span v-else class="warning-empty">-</span>
          </div>

          <span
            v-else-if="col.prop === 'site_count'"
            style="display: inline-block; width: 100%; text-align: center"
          >
            {{ scope.row.site_count }} / {{ scope.row.total_site_count }}
          </span>

          <div
            v-else-if="col.prop === 'save_path'"
            :title="scope.row.save_path"
            style="width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap"
          >
            {{ shortenPath(scope.row.save_path, SAVE_PATH_DISPLAY_MAX_LENGTH) }}
          </div>

          <div
            v-else-if="col.prop === 'downloader'"
            style="display: flex; justify-content: center; align-items: center; width: 100%; height: 100%"
          >
            <div v-if="scope.row.downloaderIds && scope.row.downloaderIds.length > 0">
              <el-tag
                v-for="downloaderId in sortedDownloaderIds(scope.row.downloaderIds)"
                :key="downloaderId"
                size="small"
                :type="getDownloaderTagType(downloaderId)"
                :style="getDownloaderTagStyle(downloaderId)"
                style="margin: 2px"
              >
                {{ getDownloaderName(downloaderId) }}
              </el-tag>
            </div>
            <el-tag v-else type="info" size="small"> 未知下载器 </el-tag>
          </div>

          <div
            v-else-if="col.prop === 'progress'"
            style="padding: 1px 0; width: 100%"
          >
            <el-progress
              :percentage="scope.row.progress"
              :stroke-width="10"
              :color="progressColors"
              :show-text="false"
              style="width: 100%"
            />
            <div style="text-align: center; font-size: 12px; margin-top: 5px; line-height: 1">
              {{ scope.row.progress }}%
            </div>
          </div>

          <div
            v-else-if="col.prop === 'state'"
            style="display: flex; justify-content: center; align-items: center; width: 100%; height: 100%"
          >
            <el-tag :type="getStateTagType(scope.row.state, scope.row)" size="large">{{
              getDisplayState(scope.row)
            }}</el-tag>
          </div>

          <span
            v-else-if="col.prop === 'first_seen'"
            class="first-seen-cell"
            :title="scope.row.first_seen ? `首次收录：${scope.row.first_seen}` : '无记录'"
          >
            {{ formatFirstSeen(scope.row.first_seen) }}
          </span>

          <template v-else-if="col.prop === 'publish_at'">
            <div v-if="editingPublishAtId === scope.row.unique_id" class="publish-at-edit" @click.stop>
              <el-input-number
                v-model="editingPublishAtHours"
                :min="1"
                :step="1"
                size="small"
                style="width: 90px"
                controls-position="right"
                placeholder="小时"
                @keyup.enter="confirmPublishAt(scope.row)"
                ref="publishAtInputRef"
              />
              <span style="font-size: 12px; white-space: nowrap; margin-left: 2px; color: #909399">小时</span>
              <el-button
                type="danger"
                size="small"
                link
                style="margin-left: 4px"
                @click.stop="clearPublishAt(scope.row)"
                title="清除"
              >
                ✕
              </el-button>
            </div>
            <div
              v-else
              class="publish-at-cell clickable-cell"
              @click.stop="startPublishAtEdit(scope.row)"
              title="点击设置可发种时间(小时)"
            >
              {{ scope.row.publish_at ? formatPublishAt(scope.row.publish_at) : '未设置' }}
            </div>
          </template>

          <span
            v-else-if="col.prop === 'last_publish_at'"
            :title="scope.row.last_publish_at ? formatPublishAt(scope.row.last_publish_at) : '未发种'"
          >
            {{
              scope.row.last_publish_at
                ? formatElapsedPublishTime(scope.row.last_publish_at)
                : '未发种'
            }}
          </span>

          <div v-else-if="col.prop === 'publish_status'">
            <div v-if="hasPublishRecords(scope.row)" class="publish-summary-cell">
              <el-tooltip
                v-for="item in publishSummaryBadges(scope.row)"
                :key="item.group"
                :content="item.tip"
                placement="top"
              >
                <span class="publish-badge" :class="`publish-badge--${item.group}`">
                  <span class="publish-badge__icon">{{ item.icon }}</span>{{ item.count }}
                </span>
              </el-tooltip>
            </div>
            <span v-else class="publish-summary-empty">-</span>
          </div>

          <div
            v-else-if="col.prop === 'target_sites_count'"
            style="display: flex; justify-content: center; align-items: center; width: 100%; height: 100%"
          >
            <span v-if="scope.row.target_sites_count !== undefined">{{
              scope.row.target_sites_count
            }}</span>
            <span v-else>-</span>
          </div>

          <!-- 无自定义渲染的列（如 大小/总上传量）直接按 prop 显示 -->
          <template v-else>{{ scope.row[col.prop] }}</template>
        </template>
      </el-table-column>

      <el-table-column label="操作" width="288" align="center" header-align="center">
        <template #default="scope">
          <div
            style="
              display: flex;
              justify-content: center;
              align-items: center;
              gap: 8px;
              width: 100%;
              height: 100%;
            "
          >
            <el-button
              type="primary"
              size="small"
              @click.stop="startCrossSeed(scope.row)"
              :disabled="!isDevEnv && scope.row.progress < 100"
            >
              转种
            </el-button>
            <el-button
              type="info"
              size="small"
              @click.stop="openChangeLocationDialog(scope.row)"
              :disabled="!scope.row.hash || scope.row.downloaderIds?.length === 0"
            >
              改位置
            </el-button>
            <el-button
              type="success"
              size="small"
              plain
              :loading="reseedRunningKey !== '' && reseedRunningKey === rowReseedKey(scope.row)"
              :disabled="
                rowReseedHashes(scope.row).length === 0 ||
                (reseedRunningKey !== '' && reseedRunningKey !== rowReseedKey(scope.row))
              "
              title="向所有可辅种站点（已配置 Cookie/Passkey 且 IYUU 收录）发起一次辅种"
              @click.stop="reseedRow(scope.row)"
            >
              辅种
            </el-button>
<!--            <el-button
              size="small"
              @click.stop="resolveTorrentUrl(scope.row)"
              :loading="resolvingUrlHash === scope.row.hash"
              :disabled="!scope.row.hash"
            >
              地址
            </el-button>-->
            <el-button
              type="danger"
              size="small"
              @click.stop="deleteTorrentRow(scope.row)"
              :loading="deletingRowHash === scope.row.hash"
              :disabled="!scope.row.hash || deletingRowHash !== '' || batchDeleting"
            >
              删除
            </el-button>
          </div>
        </template>
      </el-table-column>
    </el-table>

    <div v-if="selectedRows.length > 0" class="batch-action-bar">
      <span>已选择 {{ selectedRows.length }} 项</span>
      <el-button type="success" @click="openBatchPublishDialog" plain size="small">
        批量发种
      </el-button>
      <el-button
        type="danger"
        @click="batchDeleteTorrents"
        :loading="batchDeleting"
        :disabled="batchDeleting"
        plain
        size="small"
      >
        批量删除
      </el-button>
      <el-button @click="clearSelection" plain size="small">取消选择</el-button>
    </div>

    <el-pagination
      v-if="totalTorrents > 0"
      class="glass-pagination"
      style="justify-content: flex-end"
      v-model:current-page="currentPage"
      v-model:page-size="pageSize"
      :page-sizes="[5, 10, 20, 50, 100, 1000]"
      :total="totalTorrents"
      layout="total, sizes, prev, pager, next, jumper"
      @size-change="handleSizeChange"
      @current-change="handleCurrentChange"
      background
    />

    <!-- 转种弹窗 -->
    <div v-if="crossSeedDialogVisible" class="modal-overlay">
      <el-card class="cross-seed-card" shadow="always">
        <template #header>
          <div class="modal-header">
            <span>转种 - {{ selectedTorrentForMigration?.name }}</span>
            <el-button type="danger" circle @click="closeCrossSeedDialog" plain>X</el-button>
          </div>
        </template>
        <div class="cross-seed-content" v-if="selectedTorrentForMigration">
          <CrossSeedPanel
            publish-scene="multi_site"
            @complete="handleCrossSeedComplete"
            @cancel="closeCrossSeedDialog"
            @close-with-refresh="handleCloseWithRefresh"
          />
        </div>
      </el-card>
    </div>

    <!-- 筛选器弹窗 (无改动) -->
    <div
      v-if="filterDialogVisible"
      class="filter-overlay"
      @click.self="filterDialogVisible = false"
    >
      <el-card class="filter-card">
        <template #header>
          <div class="filter-card-header">
            <span>筛选选项</span>
            <el-button type="danger" circle @click="filterDialogVisible = false" plain>X</el-button>
          </div>
        </template>
        <div class="filter-card-body">
          <el-divider content-position="left">站点筛选</el-divider>
          <div class="site-filter-container">
            <div style="display: flex; align-items: center; gap: 15px; margin-bottom: 5px">
              <el-radio-group v-model="siteFilterMode" size="default">
                <el-radio-button label="exist" class="compact-radio-button">存在于</el-radio-button>
                <el-radio-button label="not-exist" class="compact-radio-button"
                  >不存在于</el-radio-button
                >
              </el-radio-group>
              <el-input
                v-model="siteSearch"
                placeholder="搜索站点"
                clearable
                style="width: 280px; font-size: 14px"
                size="default"
              />
              <div style="display: flex; align-items: center; gap: 10px">
                <div
                  v-if="tempFilters.existSiteNames.length > 0"
                  style="display: flex; align-items: center"
                >
                  <el-tag type="info" size="default" effect="plain"
                    >存在于: {{ tempFilters.existSiteNames.length }}</el-tag
                  >
                  <el-button
                    type="danger"
                    link
                    style="padding: 0; margin-left: 5px"
                    @click="clearExistSiteFilter"
                    >清除</el-button
                  >
                </div>
                <div
                  v-if="tempFilters.notExistSiteNames.length > 0"
                  style="display: flex; align-items: center"
                >
                  <el-tag type="info" size="default" effect="plain"
                    >不存在于: {{ tempFilters.notExistSiteNames.length }}</el-tag
                  >
                  <el-button
                    type="danger"
                    link
                    style="padding: 0; margin-left: 5px"
                    @click="clearNotExistSiteFilter"
                    >清除</el-button
                  >
                </div>
              </div>
            </div>
            <div class="site-checkbox-container">
              <el-checkbox-group v-model="currentSiteNames">
                <el-checkbox
                  v-for="site in filteredSiteOptions"
                  :key="site"
                  :label="site"
                  :disabled="!isSiteAvailable(site)"
                  :class="{ 'disabled-site': !isSiteAvailable(site) }"
                  >{{ site }}</el-checkbox
                >
              </el-checkbox-group>
            </div>
          </div>
          <el-divider content-position="left">保存路径</el-divider>
          <div style="margin-bottom: 10px">
            <div v-if="tempFilters.paths.length > 0" style="display: flex; align-items: center">
              <el-tag type="info" size="default" effect="plain"
                >路径: {{ tempFilters.paths.length }}</el-tag
              >
              <el-button
                type="danger"
                link
                style="padding: 0; margin-left: 5px"
                @click="clearPathFilter"
                >清除</el-button
              >
            </div>
          </div>
          <div class="path-tree-container">
            <el-tree
              ref="pathTreeRef"
              :data="pathTreeData"
              show-checkbox
              node-key="path"
              default-expand-all
              :expand-on-click-node="false"
              check-on-click-node
              :check-strictly="true"
              :props="{ class: 'path-tree-node' }"
            />
          </div>
          <el-divider content-position="left">状态</el-divider>
          <div style="margin-bottom: 10px">
            <div v-if="tempFilters.states.length > 0" style="display: flex; align-items: center">
              <el-tag type="info" size="default" effect="plain"
                >状态: {{ tempFilters.states.length }}</el-tag
              >
              <el-button
                type="danger"
                link
                style="padding: 0; margin-left: 5px"
                @click="clearStateFilter"
                >清除</el-button
              >
            </div>
          </div>
          <el-checkbox-group v-model="tempFilters.states">
            <el-checkbox v-for="state in unique_states" :key="state" :label="state">{{
              state
            }}</el-checkbox>
          </el-checkbox-group>
          <el-divider content-position="left">源站数据状态</el-divider>
          <div style="margin-bottom: 10px">
            <div
              v-if="tempFilters.sourceDataStatuses.length > 0"
              style="display: flex; align-items: center"
            >
              <el-tag type="info" size="default" effect="plain"
                >源站数据状态: {{ tempFilters.sourceDataStatuses.length }}</el-tag
              >
              <el-button
                type="danger"
                link
                style="padding: 0; margin-left: 5px"
                @click="clearSourceDataStatusFilter"
                >清除</el-button
              >
            </div>
          </div>
          <el-checkbox-group v-model="tempFilters.sourceDataStatuses">
            <el-checkbox
              v-for="status in sourceDataStatusOptions"
              :key="status.value"
              :label="status.value"
            >
              {{ status.label }}
            </el-checkbox>
          </el-checkbox-group>
          <el-divider content-position="left">标签</el-divider>
          <div style="margin-bottom: 10px">
            <div v-if="tempFilters.tags.length > 0" style="display: flex; align-items: center">
              <el-tag type="info" size="default" effect="plain"
                >标签: {{ tempFilters.tags.length }}</el-tag
              >
              <el-button
                type="danger"
                link
                style="padding: 0; margin-left: 5px"
                @click="clearTagFilter"
                >清除</el-button
              >
            </div>
          </div>
          <div v-if="uniqueTags.length > 0" class="tag-checkbox-container">
            <el-checkbox-group v-model="tempFilters.tags">
              <el-checkbox v-for="tag in uniqueTags" :key="tag" :label="tag">{{
                tag
              }}</el-checkbox>
            </el-checkbox-group>
          </div>
          <div v-else class="tag-empty-hint">
            暂无可筛选的标签（种子还没有带标签的发种参数）
          </div>
          <el-divider content-position="left">做种数</el-divider>
          <div class="range-filter-row">
            <div class="range-filter-inputs">
              <el-input
                v-model="tempFilters.minSiteCount"
                type="number"
                min="0"
                step="1"
                clearable
                placeholder="最少"
                class="range-number-input"
              />
              <span class="range-filter-separator">~</span>
              <el-input
                v-model="tempFilters.maxSiteCount"
                type="number"
                min="0"
                step="1"
                clearable
                placeholder="最多"
                class="range-number-input"
              />
              <span class="range-filter-hint"
                >留空表示不限；做种数 = 该种子已做种的站点数</span
              >
            </div>
            <div v-if="hasSiteCountFilter" class="range-filter-clear">
              <el-tag type="info" size="default" effect="plain"
                >做种数: {{ siteCountFilterSummary }}</el-tag
              >
              <el-button
                type="danger"
                link
                style="padding: 0; margin-left: 5px"
                @click="clearSiteCountFilter"
                >清除</el-button
              >
            </div>
          </div>
          <el-divider content-position="left">最后发种时间</el-divider>
          <div class="range-filter-row">
            <div class="range-filter-inputs">
              <el-select
                v-model="tempFilters.lastPublishPreset"
                placeholder="不限"
                class="last-publish-preset"
              >
                <el-option label="不限" value="" />
                <el-option
                  v-for="item in LAST_PUBLISH_PRESETS"
                  :key="item.value"
                  :label="item.label"
                  :value="item.value"
                />
                <el-option label="X 天前" value="x" />
                <el-option label="自定义日期" value="custom" />
              </el-select>
              <template v-if="tempFilters.lastPublishPreset === 'x'">
                <el-input
                  v-model="tempFilters.lastPublishDays"
                  type="number"
                  min="1"
                  step="1"
                  placeholder="天数"
                  class="last-publish-days"
                />
                <span class="range-filter-hint">天前</span>
              </template>
              <el-date-picker
                v-if="tempFilters.lastPublishPreset === 'custom'"
                v-model="customLastPublishRange"
                type="daterange"
                unlink-panels
                range-separator="至"
                start-placeholder="开始日期"
                end-placeholder="结束日期"
                value-format="YYYY-MM-DD"
                class="last-publish-range"
              />
              <span class="range-filter-hint"
                >选「N 天前」= 只看 N 天前及更早发过种（含失败）的种子</span
              >
            </div>
            <div v-if="hasLastPublishFilter" class="range-filter-clear">
              <el-tag type="info" size="default" effect="plain"
                >最后发种: {{ lastPublishFilterSummary }}</el-tag
              >
              <el-button
                type="danger"
                link
                style="padding: 0; margin-left: 5px"
                @click="clearLastPublishFilter"
                >清除</el-button
              >
            </div>
          </div>
        </div>
        <div class="filter-card-footer">
          <el-button @click="clearFilters">清除筛选</el-button>
          <el-button @click="filterDialogVisible = false">取消</el-button>
          <el-button type="primary" @click="applyFilters">确认</el-button>
        </div>
      </el-card>
    </div>

    <!-- 站点操作弹窗 -->
    <div
      v-if="siteOperationDialogVisible"
      class="filter-overlay"
      @click.self="siteOperationDialogVisible = false"
    >
      <el-card class="filter-card" style="max-width: 500px">
        <template #header>
          <div class="filter-card-header">
            <span>站点操作</span>
            <el-button type="danger" circle @click="siteOperationDialogVisible = false" plain
              >X</el-button
            >
          </div>
        </template>
        <div class="site-operation-body">
          <div class="torrent-name-container">
            <p class="label">种子名称:</p>
            <p class="torrent-name">{{ selectedTorrentName }}</p>
          </div>
          <p>站点名称: {{ selectedSite?.name }}</p>
          <p>当前状态: {{ selectedSite?.data.state }}</p>
          <div
            v-if="
              selectedSite && selectedSite.data && hasLink(selectedSite.data, selectedSite.name)
            "
            class="site-operation-link"
          >
            <p class="label">详情页链接:</p>
            <el-link
              :href="getLink(selectedSite.data, selectedSite.name)!"
              target="_blank"
              type="primary"
              :underline="false"
            >
              {{ getLink(selectedSite.data, selectedSite.name) }}
            </el-link>
          </div>
          <div v-else class="site-operation-input">
            <p class="label">添加详情页链接或种子ID:</p>
            <el-input
              v-model="newCommentInput"
              placeholder="请输入完整的详情页链接或种子ID"
              clearable
              @keyup.enter="updateSiteComment"
            />
            <p class="input-hint">
              支持输入完整链接（如：https://example.com/details.php?id=123）或仅输入数字ID（如：9999999996）
            </p>
          </div>
          <div class="site-operation-buttons">
            <el-button @click="siteOperationDialogVisible = false">取消</el-button>
            <el-button
              v-if="!hasLink(selectedSite?.data, selectedSite?.name)"
              type="success"
              @click="updateSiteComment"
              :disabled="!newCommentInput || newCommentInput.trim() === ''"
            >
              添加链接
            </el-button>
            <el-button
              v-if="hasLink(selectedSite?.data, selectedSite?.name)"
              type="primary"
              @click="setSiteNotExist"
            >
              设为不存在
            </el-button>
          </div>
        </div>
      </el-card>
    </div>

    <!-- 更改保存位置弹窗 -->
    <div
      v-if="changeLocationDialogVisible"
      class="filter-overlay"
      @click.self="changeLocationDialogVisible = false"
    >
      <el-card class="filter-card" style="max-width: 560px">
        <template #header>
          <div class="filter-card-header">
            <span>更改保存位置</span>
            <el-button type="danger" circle @click="changeLocationDialogVisible = false" plain
              >X</el-button
            >
          </div>
        </template>
        <div class="change-location-body">
          <div class="torrent-name-container">
            <p class="label">种子名称:</p>
            <p class="torrent-name">{{ changeLocationTorrent?.name }}</p>
          </div>
          <p class="label">当前路径:</p>
          <p class="torrent-name">{{ changeLocationTorrent?.save_path || '未知' }}</p>
          <p class="label" style="margin-top: 12px">新保存路径:</p>
          <el-select
            v-model="newLocationPath"
            class="location-path-select"
            placeholder="选择常用路径，或直接输入新路径"
            filterable
            allow-create
            default-first-option
            clearable
          >
            <el-option
              v-for="path in changeLocationCommonPaths"
              :key="path"
              :label="path"
              :value="path"
            />
          </el-select>
          <p class="input-hint">
            将调用下载器接口，把任务文件移动到新目录（移动后自动恢复做种）。目录必须存在于下载器所在主机上。
          </p>
          <div class="site-operation-buttons">
            <el-button @click="changeLocationDialogVisible = false">取消</el-button>
            <el-button
              type="primary"
              :loading="changingLocation"
              :disabled="!newLocationPath || newLocationPath.trim() === ''"
              @click="submitChangeLocation"
            >
              确定移动
            </el-button>
          </div>
        </div>
      </el-card>
    </div>

    <!-- 源站点选择弹窗 -->
    <div v-if="sourceSelectionDialogVisible" class="filter-overlay">
      <el-card class="filter-card" style="max-width: 600px">
        <template #header>
          <div class="filter-card-header">
            <span>请选择转种的源站点</span>
            <el-button type="danger" circle @click="sourceSelectionDialogVisible = false" plain
              >X</el-button
            >
          </div>
        </template>
        <div class="source-site-selection-body">
          <p class="source-site-tip">
            <el-tag type="success" size="large" style="margin-right: 5px">可获取数据</el-tag>
            <el-tag type="primary" size="large" style="margin-right: 5px">点击尝试使用iyuu获取链接</el-tag>
            <el-tag type="error" size="large" style="margin-right: 5px; opacity: 0.5">缺少配置参数</el-tag>
          </p>

          <!-- 已缓存站点区域 -->
          <div v-if="cachedSites.length > 0" class="cached-sites-section">
            <p class="cached-sites-label">已缓存的站点 ({{ cachedSites.length }})</p>
            <div class="site-list-box glass-site-box cached-sites-box">
              <span
                v-for="site in allSourceSitesStatus.filter((s) => s.is_source && cachedSites.includes(s.name))"
                :key="site.name"
                class="cached-site-item"
              >
                <el-tag
                  :type="getSiteTagType(site)"
                  :class="{
                    'is-selectable': isSourceSiteSelectable(site.name),
                    'cached-site-tag': true,
                  }"
                  class="site-tag"
                  @click="
                    isSourceSiteSelectable(site.name) &&
                    confirmSourceSiteAndProceed(getSiteDetails(site.name))
                  "
                  v-loading="sourceSiteQueryLoading[site.name]"
                  element-loading-spinner="el-icon-loading"
                  element-loading-background="rgba(0, 0, 0, 0.5)"
                >
                  {{ site.name }} ✓
                </el-tag>
                <el-tooltip content="删除该站点的缓存数据" placement="top" :hide-after="0">
                  <el-icon
                    class="cached-site-delete"
                    :class="{ 'is-busy': deletingCachedSite === site.name }"
                    @click.stop="deleteCachedSite(site.name)"
                  >
                    <Close />
                  </el-icon>
                </el-tooltip>
              </span>
            </div>
          </div>

          <!-- 未缓存站点区域 -->
          <div
            v-if="allSourceSitesStatus.some((s) => s.is_source && !cachedSites.includes(s.name))"
            class="uncached-sites-section"
          >
            <p class="uncached-sites-label">未缓存的站点</p>
            <div class="site-list-box glass-site-box">
              <el-tag
                v-for="site in allSourceSitesStatus.filter((s) => s.is_source && !cachedSites.includes(s.name))"
                :key="site.name"
                :type="getSiteTagType(site)"
                :class="{ 'is-selectable': isSourceSiteSelectable(site.name) }"
                :style="
                  !site.has_cookie ||
                  ((site.name === '杜比' || site.name === 'HDtime') && !site.has_passkey)
                    ? 'opacity: 0.5'
                    : ''
                "
                class="site-tag"
                size="large"
                @click="
                  isSourceSiteSelectable(site.name) &&
                  confirmSourceSiteAndProceed(getSiteDetails(site.name))
                "
                v-loading="sourceSiteQueryLoading[site.name]"
                element-loading-spinner="el-icon-loading"
                element-loading-background="rgba(0, 0, 0, 0.5)"
              >
                {{ site.name }}
              </el-tag>
            </div>
          </div>
        </div>
        <div class="filter-card-footer">
          <el-button
            type="warning"
            @click="triggerIYUUQueryForFiltered"
            :loading="iyuuBatchQueryLoading"
            plain
          >
            IYUU查询
          </el-button>
          <el-button type="success" @click="openSiteDataViewer(selectedTorrentForMigration)" plain
            >上盒</el-button
          >
          <el-button @click="sourceSelectionDialogVisible = false">取消</el-button>
        </div>
      </el-card>
    </div>

    <!-- 站点数据查看器 -->
    <SiteDataViewer @refresh="handleTorrentRefresh" />

    <!-- 批量获取数据弹窗 -->
    <div v-if="batchFetchDialogVisible" class="modal-overlay">
      <el-card class="batch-fetch-main-card" shadow="always">
        <template #header>
          <div class="modal-header">
            <span>批量获取种子数据</span>
            <el-button type="danger" circle @click="closeBatchFetchDialog" plain>X</el-button>
          </div>
        </template>
        <div class="batch-fetch-main-content">
          <BatchFetchPanel
            @cancel="closeBatchFetchDialog"
            @fetch-completed="handleBatchFetchCompleted"
          />
        </div>
      </el-card>
    </div>

    <!-- IYUU 批量查询进度弹窗（筛选结果） -->
    <div v-if="iyuuBatchDialogVisible" class="filter-overlay" @click.self="closeIyuuBatchDialog">
      <el-card class="filter-card" style="max-width: 720px">
        <template #header>
          <div class="filter-card-header">
            <span>IYUU 批量查询进度</span>
            <el-button type="danger" circle @click="closeIyuuBatchDialog" plain>X</el-button>
          </div>
        </template>
        <div class="filter-card-body">
          <el-descriptions :column="2" border size="small">
            <el-descriptions-item label="任务ID">
              {{ iyuuBatchTask?.task_id || '-' }}
            </el-descriptions-item>
            <el-descriptions-item label="状态">
              <el-tag
                :type="
                  iyuuBatchTask?.isRunning
                    ? 'warning'
                    : iyuuBatchTask?.success
                      ? 'success'
                      : 'danger'
                "
                size="small"
              >
                {{
                  iyuuBatchTask?.isRunning ? '进行中' : iyuuBatchTask?.success ? '已完成' : '失败'
                }}
              </el-tag>
            </el-descriptions-item>
            <el-descriptions-item label="总数">
              {{ iyuuBatchTask?.total ?? 0 }}
            </el-descriptions-item>
            <el-descriptions-item label="已处理">
              {{ iyuuBatchTask?.processed ?? 0 }}
            </el-descriptions-item>
            <el-descriptions-item label="开始时间">
              {{ iyuuBatchTask?.created_at || '-' }}
            </el-descriptions-item>
            <el-descriptions-item label="完成时间">
              {{ iyuuBatchTask?.finished_at || '-' }}
            </el-descriptions-item>
          </el-descriptions>

          <el-divider content-position="left">结果</el-divider>
          <div style="color: #606266; margin-bottom: 10px">
            {{ iyuuBatchTask?.message || '等待任务更新...' }}
          </div>

          <el-descriptions v-if="iyuuBatchTask?.stats" :column="3" border size="small">
            <el-descriptions-item label="找到">
              {{ iyuuBatchTask.stats.total_found ?? 0 }}
            </el-descriptions-item>
            <el-descriptions-item label="新增">
              {{ iyuuBatchTask.stats.new_records ?? 0 }}
            </el-descriptions-item>
            <el-descriptions-item label="更新">
              {{ iyuuBatchTask.stats.updated_records ?? 0 }}
            </el-descriptions-item>
          </el-descriptions>
        </div>
        <div class="filter-card-footer">
          <el-button type="primary" @click="refreshIyuuBatchProgress" plain>刷新</el-button>
          <el-button @click="closeIyuuBatchDialog">关闭</el-button>
        </div>
      </el-card>
    </div>

    <!-- 批量发种弹窗 -->
    <div v-if="batchPublishDialogVisible" class="modal-overlay" @click.self="batchPublishDialogVisible = false">
      <el-card class="batch-publish-card" shadow="always">
        <template #header>
          <div class="modal-header">
            <div class="batch-publish-header-info">
              <span class="batch-publish-title">批量发种</span>
              <el-tag type="success" size="small" effect="plain">{{ selectedRows.length }} 个种子</el-tag>
            </div>
            <el-button type="danger" circle @click="batchPublishDialogVisible = false" plain>X</el-button>
          </div>
        </template>
        <div class="batch-publish-body">
          <div class="batch-publish-hint">选择要发布到的目标站点：</div>
          <el-input
            v-model="batchSiteSearch"
            placeholder="搜索站点..."
            clearable
            size="small"
            class="batch-site-search"
          />
          <div class="batch-site-grid">
            <div
              v-for="site in filteredBatchTargetSites"
              :key="site"
              class="batch-site-card"
              :class="{ 'batch-site-card--active': batchPublishTargetSite === site }"
              @click="batchPublishTargetSite = site"
            >
              <span class="batch-site-name">{{ site }}</span>
              <div v-if="batchPublishTargetSite === site" class="batch-site-check">✓</div>
            </div>
            <div v-if="filteredBatchTargetSites.length === 0" class="batch-site-empty">
              无匹配站点
            </div>
          </div>
        </div>
        <div class="batch-publish-footer">
          <el-button @click="batchPublishDialogVisible = false">取消</el-button>
          <el-button
            type="primary"
            @click="executeBatchPublish"
            :loading="batchPublishLoading"
            :disabled="!batchPublishTargetSite"
          >
            发种到 {{ batchPublishTargetSite || '...' }}
          </el-button>
        </div>
      </el-card>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted, onUnmounted, reactive, watch, nextTick, computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Download, Close, CaretBottom } from '@element-plus/icons-vue'
import { ElMessageBox } from 'element-plus'
import type { TableInstance, Sort } from 'element-plus'
import type { ElTree } from 'element-plus'
import axios from 'axios'
import CrossSeedPanel from '../components/CrossSeedPanel.vue'
import BatchFetchPanel from '../components/BatchFetchPanel.vue'
import MobileFilterCollapse from '@/components/MobileFilterCollapse.vue'
import SiteDataViewer from '../components/SiteDataViewer.vue'
import ColumnToggle from '../components/ColumnToggle.vue'
import type { ColumnDef } from '../components/ColumnToggle.vue'
import { useCrossSeedStore } from '@/stores/crossSeed'
import { useSiteDataStore } from '@/stores/siteData'
import { useTorrentsViewState } from '@/stores/torrentsViewState'
import { useGlobalDownloaderStore } from '@/stores/globalDownloader'
import type { ISourceInfo, Torrent, SiteData, Downloader, PublishSiteStatus, PublishStatusGroup } from '@/types'
import { resolveSourceTorrentId } from '@/utils/sourceTorrentId'
import { sortSitesByManagedOrder } from '@/utils/siteOrder'
import { ElMessage, ElNotification } from '@/utils/uiNotify'
import { useEscapeClose } from '@/utils/useEscapeClose'

const emits = defineEmits(['ready'])

const torrentsViewState = useTorrentsViewState()
const globalDownloader = useGlobalDownloaderStore()

interface OtherSite {
  name: string
  data: SiteData
}
interface SiteStatus {
  name: string
  site: string // IYUU中的站点标识符，例如 'tjupt'
  has_cookie: boolean
  has_passkey: boolean
  is_source: boolean
  is_target: boolean
  can_publish: boolean
}
/** 「最后发种时间」快捷范围：'' 不限；1d/2d/3d 表示 N 天前及更早；x 自定义天数；custom 自定义日期区间 */
type LastPublishPreset = '' | '1d' | '2d' | '3d' | 'x' | 'custom'

interface ActiveFilters {
  paths: string[]
  states: string[]
  sourceDataStatuses: SourceDataStatus[]
  existSiteNames: string[]
  notExistSiteNames: string[]
  downloaderIds: string[]
  /** 顶部独立下拉：按源站数据类型/媒介/地区标准值筛选 */
  typeFilters: string[]
  mediumFilters: string[]
  sourceFilters: string[]
  /** 筛选弹窗：按种子发布参数里的标签筛选（多选之间 OR） */
  tags: string[]
  /** 筛选弹窗：做种数（该种子已做种的站点数）范围，空串表示该端不限 */
  minSiteCount: string
  maxSiteCount: string
  /** 筛选弹窗：最后发种时间范围（快捷范围 + 自定义天数/日期区间） */
  lastPublishPreset: LastPublishPreset
  /** 自定义天数（preset 为 x 时生效）：只看 N 天前及更早发过种的种子 */
  lastPublishDays: string
  lastPublishFrom: string
  lastPublishTo: string
}
interface PathNode {
  path: string
  label: string
  children?: PathNode[]
}

type SourceSiteOption = { siteName: string } & SiteData

const router = useRouter()
const route = useRoute()

const tableRef = ref<TableInstance | null>(null)
const loading = ref<boolean>(true)
const syncingDownloaderData = ref<boolean>(false)
const allData = ref<Torrent[]>([])
const error = ref<string | null>(null)

// 批量发种状态
const selectedRows = ref<Torrent[]>([])
const batchPublishDialogVisible = ref(false)
const batchPublishTargetSite = ref('')
const batchPublishLoading = ref(false)
// 批量删除状态：请求期间锁住按钮，避免重复提交导致同一批 hash 被删两次。
const batchDeleting = ref(false)

// 批量获取数据相关
const batchFetchDialogVisible = ref(false)

const emitGlobalRefreshLoading = (refreshing: boolean) => {
  window.dispatchEvent(
    new CustomEvent('app-global-refresh-loading', {
      detail: { refreshing },
    }),
  )
}

// 仅供页面顶部刷新按钮调用：先从下载器同步数据，再读取数据库。
// 参数/返回：options.downloaderId 为空表示全量同步，非空时只同步该下载器（来自顶部下载器选择）。
// 失败场景：同步接口报错时仅记录告警，仍会继续重新读取数据库。
// 副作用：请求刷新接口、重新拉取下载器列表与站点状态，并更新表格数据。
// 顶部刷新按钮在 /torrents 会委托到这里：先触发下载器同步，再用最新缓存重载列表。
// 返回 refresh_data 的结果，供顶部按钮区分「被后台任务互斥拦下」与「真的刷新成功」。
const syncDownloadersAndReload = async (
  options?: { downloaderId?: string },
): Promise<{ success?: boolean; message?: string } | void> => {
  if (syncingDownloaderData.value) return

  const targetDownloaderId = (options?.downloaderId ?? globalDownloader.selectedDownloaderId).trim()

  syncingDownloaderData.value = true
  loading.value = true
  emitGlobalRefreshLoading(true)

  let outcome: { success?: boolean; message?: string } | undefined
  try {
    const response = await axios.post('/api/refresh_data', { downloader_id: targetDownloaderId })
    outcome = response.data
  } catch (error) {
    console.warn('种子数据刷新失败:', error)
    outcome = {
      success: false,
      message: axios.isAxiosError(error)
        ? (error.response?.data as { message?: string } | undefined)?.message || error.message
        : '网络错误',
    }
  }

  try {
    // 先获取下载器列表和站点状态，再获取数据
    // 使用 forceRefresh = true 强制刷新缓存
    // 同步被拦下时同样重载一次，避免界面停留在旧数据上却不自知
    await Promise.all([fetchDownloadersList(true), fetchAllSitesStatus(true)])
    await fetchDataWithoutLoadingControl()
  } finally {
    loading.value = false
    emitGlobalRefreshLoading(false)
    syncingDownloaderData.value = false
    // 同步结束后刷新「最近获取时间 + 磁盘余量」，与表格数据保持同一份结果。
    void fetchSyncMeta()
  }

  return outcome
}

// 页面工具栏上的刷新按钮（顶栏刷新在本页已收起，按钮挪到筛选按钮旁）。
// 行为与顶栏一致：先同步下载器数据，再按最新缓存重载列表，并给出刷新范围提示。
const handleHeaderRefresh = async () => {
  if (syncingDownloaderData.value) return
  const targetDownloaderId = (globalDownloader.selectedDownloaderId || '').trim()
  const downloaderName = targetDownloaderId
    ? globalDownloader.downloaders.find((item) => item.id === targetDownloaderId)?.name ||
      targetDownloaderId
    : ''
  const scopeLabel = downloaderName ? `下载器「${downloaderName}」` : '全部下载器'

  ElMessage.info(`后台正在刷新${scopeLabel}的缓存...`)
  const outcome = await syncDownloadersAndReload({ downloaderId: targetDownloaderId })
  // 后台已有刷新任务时会返回 success=false，必须显式判断，避免误报刷新成功。
  if (outcome && outcome.success === false) {
    ElMessage.warning(outcome.message || '后台刷新未执行，请稍后再试。')
    return
  }
  ElMessage.success(`${scopeLabel}数据已刷新！`)
}

const fetchDataWithSpinner = async () => {
  loading.value = true
  await fetchData()
}

const openBatchFetchDialog = () => {
  batchFetchDialogVisible.value = true
}

const closeBatchFetchDialog = () => {
  batchFetchDialogVisible.value = false
}

const handleBatchFetchCompleted = async () => {
  ElMessage.success('批量获取种子数据已完成，正在刷新列表...')
  batchFetchDialogVisible.value = false
  await fetchData()
}

// --- [新增] 控制表格渲染的状态 ---
const settingsLoaded = ref<boolean>(false)
const isDevEnv = ref<boolean>(false)
// 标记是否正在初始化，防止 watch 在初始化期间触发
const isInitializing = ref<boolean>(true)

const SAVE_PATH_MAX_COLUMN_WIDTH = 220
const SAVE_PATH_MIN_COLUMN_WIDTH = 90
const SAVE_PATH_DISPLAY_MAX_LENGTH = 30

const nameSearch = ref<string>('')
type SortOrder = 'ascending' | 'descending' | null
type SortState = { prop: string; order: SortOrder }
const currentSort = ref<SortState>({ prop: 'size', order: 'descending' })
const defaultSortForTable = computed<Sort | undefined>(() => {
  const order = currentSort.value.order
  if (order === null) return undefined
  return { prop: currentSort.value.prop, order }
})

const activeFilters = reactive<ActiveFilters>({
  paths: [],
  states: [],
  sourceDataStatuses: [],
  existSiteNames: [],
  notExistSiteNames: [],
  downloaderIds: [],
  typeFilters: [],
  mediumFilters: [],
  sourceFilters: [],
  tags: [],
  minSiteCount: '',
  maxSiteCount: '',
  lastPublishPreset: '',
  lastPublishDays: '',
  lastPublishFrom: '',
  lastPublishTo: '',
})
const tempFilters = reactive<ActiveFilters>({ ...activeFilters })

// ── 「最后发种时间」快捷范围 ──
// 语义：N 天前 = 只看「N 天前及更早」发过种的种子（最后发种时间 ≤ 当前时间 − N 天）。
// 快捷范围存相对值，每次请求时再换算成绝对时间，避免设置里存下来的时间过期。
const LAST_PUBLISH_PRESETS: Array<{ value: LastPublishPreset; label: string }> = [
  { value: '1d', label: '1 天前' },
  { value: '2d', label: '2 天前' },
  { value: '3d', label: '3 天前' },
]

const pad2 = (value: number) => String(value).padStart(2, '0')

// 转成后端统一的时间格式（与列表「添加时间」一致）。
const formatDateTimeValue = (date: Date) =>
  `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`

// 做种数输入框转数字：空串或非法值统一按 -1（该端不限）处理。
const parseSiteCount = (raw: string): number => {
  const trimmed = String(raw ?? '').trim()
  if (trimmed === '') return -1
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed) || parsed < 0) return -1
  return Math.floor(parsed)
}

// 自定义天数转数字：空串或非法值返回 -1（不生效）。
const parsePublishDays = (raw: string): number => {
  const trimmed = String(raw ?? '').trim()
  if (trimmed === '') return -1
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed) || parsed <= 0) return -1
  return Math.floor(parsed)
}

// 把「最后发种时间」的快捷范围换算成绝对区间；空串表示该端不限。
// 「N 天前」= 只看 N 天前及更早发过种的种子，因此只给上限（to）。
const resolveLastPublishRange = (): { from: string; to: string } => {
  const preset = activeFilters.lastPublishPreset
  const now = Date.now()
  const daysAgo = (days: number) => formatDateTimeValue(new Date(now - days * 24 * 3600 * 1000))
  switch (preset) {
    case '1d':
      return { from: '', to: daysAgo(1) }
    case '2d':
      return { from: '', to: daysAgo(2) }
    case '3d':
      return { from: '', to: daysAgo(3) }
    case 'x': {
      const days = parsePublishDays(activeFilters.lastPublishDays)
      return days > 0 ? { from: '', to: daysAgo(days) } : { from: '', to: '' }
    }
    case 'custom':
      return {
        from: activeFilters.lastPublishFrom ? `${activeFilters.lastPublishFrom} 00:00:00` : '',
        to: activeFilters.lastPublishTo ? `${activeFilters.lastPublishTo} 23:59:59` : '',
      }
    default:
      return { from: '', to: '' }
  }
}

// 自定义日期区间（el-date-picker 的 v-model），与 lastPublishFrom/To 双向同步。
const customLastPublishRange = computed<string[] | null>({
  get: () => {
    if (!tempFilters.lastPublishFrom || !tempFilters.lastPublishTo) return null
    return [tempFilters.lastPublishFrom, tempFilters.lastPublishTo]
  },
  set: (value) => {
    tempFilters.lastPublishFrom = value?.[0] || ''
    tempFilters.lastPublishTo = value?.[1] || ''
  },
})

// 弹窗里的「做种数」摘要（如 3 ~ 5 / ≥ 3 / ≤ 5），为空表示未设置。
const siteCountFilterSummary = computed(() => {
  const min = parseSiteCount(tempFilters.minSiteCount)
  const max = parseSiteCount(tempFilters.maxSiteCount)
  if (min < 0 && max < 0) return ''
  if (min >= 0 && max >= 0) return `${min} ~ ${max}`
  return min >= 0 ? `≥ ${min}` : `≤ ${max}`
})
const hasSiteCountFilter = computed(() => siteCountFilterSummary.value !== '')

// 弹窗里的「最后发种时间」摘要，为空表示未设置。
const lastPublishFilterSummary = computed(() => {
  const preset = tempFilters.lastPublishPreset
  if (!preset) return ''
  if (preset === 'x') {
    const days = parsePublishDays(tempFilters.lastPublishDays)
    return days > 0 ? `${days} 天前及更早` : '自定义天数（未填）'
  }
  if (preset === 'custom') {
    if (!tempFilters.lastPublishFrom && !tempFilters.lastPublishTo) return '自定义（未选日期）'
    return `${tempFilters.lastPublishFrom || '不限'} 至 ${tempFilters.lastPublishTo || '不限'}`
  }
  return `${LAST_PUBLISH_PRESETS.find((item) => item.value === preset)?.label || ''}及更早`
})
const hasLastPublishFilter = computed(() => lastPublishFilterSummary.value !== '')

// 顶部「清空筛选」按钮上显示的条件数量（按区块计数，同一区块多项算 1 项）。
const activeFilterCount = computed(() => {
  const filters = activeFilters
  const groups: boolean[] = [
    filters.paths.length > 0,
    filters.states.length > 0,
    filters.sourceDataStatuses.length > 0,
    filters.existSiteNames.length > 0,
    filters.notExistSiteNames.length > 0,
    filters.typeFilters.length > 0,
    filters.mediumFilters.length > 0,
    filters.sourceFilters.length > 0,
    filters.tags.length > 0,
    parseSiteCount(filters.minSiteCount) >= 0 || parseSiteCount(filters.maxSiteCount) >= 0,
    filters.lastPublishPreset === 'custom'
      ? Boolean(filters.lastPublishFrom || filters.lastPublishTo)
      : filters.lastPublishPreset === 'x'
        ? parsePublishDays(filters.lastPublishDays) > 0
        : Boolean(filters.lastPublishPreset),
  ]
  return groups.filter(Boolean).length
})

// 组装 /api/data 的筛选参数：列表与「IYUU 批量查询」共用同一套口径，避免两处漏字段。
// ── 剧集坐标筛选（分集 ⇄ 合集 同资源视图） ──
// 触发方式只有一处：删除分集种子时被「该分集已被合集覆盖」拦下，点「查看该资源全部种子」跳过来。
// 这里不复用名称搜索：同一个资源的分集/合集命名不同，只有系列键 + 季号才能把它们串在一起。
type SeriesPackMatch = {
  hash: string
  name: string
  size: number
  episodes: string
  season: number
  confirmed: boolean
  fingerprint_matched: number
  fingerprint_total: number
  fingerprint_ratio: number
  note: string
}

type SeriesPackGuard = {
  blocked: boolean
  confirmed: boolean
  reason: string
  resource: string
  series_key: string
  season: number
  packs: SeriesPackMatch[]
}

const seriesFilter = ref<{ key: string; season: number; label: string } | null>(null)

const seriesFilterLabel = computed(() => seriesFilter.value?.label || '')

// 把「系列键|年份」还原成可读标题（只用于展示）。
const seriesKeyToLabel = (key: string, season: number) => {
  const title = (key.split('|')[0] || '').trim() || '该资源'
  return season > 0 ? `${title} 第${season}季` : title
}

const applySeriesFilterFromRoute = () => {
  const key = String(route.query.series_key || '').trim()
  if (!key) return
  const rawSeason = Number(route.query.series_season || 0)
  const season = Number.isFinite(rawSeason) && rawSeason > 0 ? rawSeason : 0
  const labelParam = String(route.query.series_label || '').trim()
  seriesFilter.value = {
    key,
    season,
    label: labelParam || seriesKeyToLabel(key, season),
  }
}

const clearSeriesFilter = async () => {
  seriesFilter.value = null
  if (route.query.series_key) {
    const nextQuery = { ...route.query }
    delete nextQuery.series_key
    delete nextQuery.series_season
    delete nextQuery.series_label
    await router.replace({ path: '/torrents', query: nextQuery })
  }
  currentPage.value = 1
  await fetchData()
}

// 删种弹窗里点「查看该资源全部种子」时人已经在 /torrents 上，路由不会重挂组件，
// 因此必须监听 query 变化自行重新应用筛选，否则跳转后列表毫无变化。
watch(
  () => [route.query.series_key, route.query.series_season, route.query.series_label].join('|'),
  async (current, previous) => {
    if (current === previous) return
    const key = String(route.query.series_key || '').trim()
    if (!key) {
      if (seriesFilter.value) {
        seriesFilter.value = null
        currentPage.value = 1
        if (!isInitializing.value) await fetchData()
      }
      return
    }
    applySeriesFilterFromRoute()
    currentPage.value = 1
    if (!isInitializing.value) await fetchData()
  },
)

// 发布前提醒：告警扫描与「只看有警告」筛选
const scanningWarnings = ref(false)
const warningOnly = ref(false)
const getRowWarnings = (row: Torrent) => (Array.isArray(row.warnings) ? row.warnings : [])

const handleScanWarnings = async () => {
  if (scanningWarnings.value) return
  scanningWarnings.value = true
  try {
    const response = await axios.post('/api/cross-seed-data/scan_warnings')
    const result = response.data
    if (result?.success) {
      const warned = Number(result.warning_resources || 0)
      const totalWarnings = Number(result.total_warnings || 0)
      const scanned = Number(result.scanned || 0)
      if (warned > 0) {
        warningOnly.value = true
        ElMessage.success(
          `扫描完成：共 ${scanned} 条资源，发现 ${warned} 条有警告（共 ${totalWarnings} 项），已筛选显示`,
        )
      } else {
        warningOnly.value = false
        ElMessage.success(`扫描完成：共 ${scanned} 条资源，未发现警告`)
      }
      currentPage.value = 1
      await fetchData()
    } else {
      ElMessage.error(result?.error || result?.message || '扫描失败')
    }
  } catch (e: unknown) {
    const message = axios.isAxiosError(e)
      ? ((e.response?.data as { error?: string; message?: string } | undefined)?.error ||
        (e.response?.data as { message?: string } | undefined)?.message ||
        e.message)
      : e instanceof Error
        ? e.message
        : '网络错误'
    ElMessage.error(message)
  } finally {
    scanningWarnings.value = false
  }
}

const handleWarningOnlyChange = () => {
  currentPage.value = 1
  fetchData()
}

const buildFilterQueryParams = () => {
  const lastPublish = resolveLastPublishRange()
  return {
    existSiteNames: JSON.stringify(activeFilters.existSiteNames),
    notExistSiteNames: JSON.stringify(activeFilters.notExistSiteNames),
    path_filters: JSON.stringify(activeFilters.paths || []),
    state_filters: JSON.stringify(activeFilters.states),
    source_data_status_filters: JSON.stringify(activeFilters.sourceDataStatuses),
    downloader_filters: JSON.stringify(activeFilters.downloaderIds),
    type_filters: JSON.stringify(activeFilters.typeFilters),
    medium_filters: JSON.stringify(activeFilters.mediumFilters),
    source_filters: JSON.stringify(activeFilters.sourceFilters),
    tag_filters: JSON.stringify(activeFilters.tags),
    // 做种数范围：-1 表示该端不限；最后发种时间由快捷范围换算成绝对区间（闭区间）。
    min_site_count: String(parseSiteCount(activeFilters.minSiteCount)),
    max_site_count: String(parseSiteCount(activeFilters.maxSiteCount)),
    last_publish_from: lastPublish.from,
    last_publish_to: lastPublish.to,
    // 剧集坐标筛选：删种保护的「查看该资源全部种子」跳转带过来的条件。
    series_key: seriesFilter.value?.key ?? '',
    series_season: seriesFilter.value?.season ? String(seriesFilter.value.season) : '',
    // 发布前提醒：只看有告警的种子。
    has_warning: warningOnly.value ? '1' : '',
  }
}

// 站点筛选模式相关
const siteFilterMode = ref<'exist' | 'not-exist'>('exist')

// 计算当前显示的站点名称（根据筛选模式）
const currentSiteNames = computed({
  get: () => {
    return siteFilterMode.value === 'exist'
      ? tempFilters.existSiteNames
      : tempFilters.notExistSiteNames
  },
  set: (val) => {
    if (siteFilterMode.value === 'exist') {
      tempFilters.existSiteNames = val
    } else {
      tempFilters.notExistSiteNames = val
    }
  },
})
const filterDialogVisible = ref<boolean>(false)

const currentPage = ref<number>(1)
const pageSize = ref<number>(50)
const totalTorrents = ref<number>(0)

const unique_paths = ref<string[]>([])
const unique_states = ref<string[]>([])
// 顶部「媒介 / 类型 / 地区」下拉候选项（源站标准值，如 category.movie、medium.remux、source.china）
const uniqueTypes = ref<string[]>([])
const uniqueMediums = ref<string[]>([])
const uniqueSources = ref<string[]>([])
// 筛选弹窗「标签」候选项：所有种子发布参数里出现过的标签（跨站点并集）
const uniqueTags = ref<string[]>([])
// 标准值 -> 中文显示名，由 /api/data 的 reverse_mappings 下发
const reverseMappings = ref<Record<string, Record<string, string>>>({
  type: {},
  medium: {},
  source: {},
})

// 把源站标准值翻译成站点常见写法；无对应记录时原样显示。
const formatStandardValue = (category: 'type' | 'medium' | 'source', value?: string) => {
  const raw = (value || '').trim()
  if (!raw) return '-'
  return reverseMappings.value[category]?.[raw] || raw
}

// 顶部下拉变更后即时刷新列表（与分页/排序保持同一套持久化流程）
const handleStandardFilterChange = () => {
  currentPage.value = 1
  syncUiSettingsCache()
  fetchDataWithSpinner()
  saveUiSettings()
}

type SourceDataStatus = NonNullable<Torrent['source_data_status']>
const sourceDataStatusOptions: Array<{ value: SourceDataStatus; label: string }> = [
  { value: 'missing', label: '未获取' },
  { value: 'unreviewed', label: '待整理' },
  { value: 'reviewed', label: '已整理' },
]
const all_sites = ref<string[]>([])
const site_link_rules = ref<Record<string, { base_url: string }>>({})
const allDownloadersList = ref<Downloader[]>([])

const pathTreeRef = ref<InstanceType<typeof ElTree> | null>(null)
const pathTreeData = ref<PathNode[]>([])

const sourceSelectionDialogVisible = ref<boolean>(false)
const allSourceSitesStatus = ref<SiteStatus[]>([])

const batchTargetSites = computed(() => {
  // 与「定时发种」的目标站点清单保持一致：可发种 + 目标站 + 已配 Cookie 或 Passkey。
  // 批量入队时后端不做凭据预检，但真正发种会卡在凭据缺失上，提前过滤避免用户踩坑。
  return allSourceSitesStatus.value
    .filter((s) => s.is_target && s.can_publish && (s.has_cookie || s.has_passkey))
    .map((s) => s.name)
})

const batchSiteSearch = ref('')
const filteredBatchTargetSites = computed(() => {
  const kw = batchSiteSearch.value.trim().toLowerCase()
  if (!kw) return batchTargetSites.value
  return batchTargetSites.value.filter((s) => s.toLowerCase().includes(kw))
})

const iyuuBatchQueryLoading = ref<boolean>(false)
const iyuuBatchDialogVisible = ref<boolean>(false)
const iyuuBatchTaskId = ref<string | null>(null)
type IyuuBatchTaskStats = {
  total_found?: number
  new_records?: number
  updated_records?: number
  [key: string]: unknown
}

type IyuuBatchTask = {
  task_id?: string
  isRunning?: boolean
  success?: boolean
  total?: number
  processed?: number
  created_at?: string
  finished_at?: string
  message?: string
  stats?: IyuuBatchTaskStats
  [key: string]: unknown
}

const iyuuBatchTask = ref<IyuuBatchTask | null>(null)
const iyuuBatchRefreshTimer = ref<ReturnType<typeof setInterval> | null>(null)
const iyuuBatchNotified = ref<boolean>(false)
const IYUU_BATCH_MAX_GROUPS = 200
const IYUU_BATCH_POLL_INTERVAL_MS = 2000
const cachedSites = ref<string[]>([]) // 存储已缓存的站点列表
const cachedSitesLoading = ref<boolean>(false) // 查询缓存站点的加载状态
const deletingCachedSite = ref<string>('') // 正在删除缓存数据的站点，用于图标 loading 态

// 可发种时间编辑（小时数输入）
const editingPublishAtId = ref<string | null>(null)
const editingPublishAtHours = ref<number>(24)
const publishAtInputRef = ref<InstanceType<any> | null>(null)
const relativeTimeNow = ref(Date.now())
let relativeTimeTimer: ReturnType<typeof setInterval> | null = null

const formatPublishAt = (dateString: string) => {
  if (!dateString) return ''
  try {
    const date = new Date(dateString)
    if (isNaN(date.getTime())) return dateString
    const year = date.getFullYear()
    const month = String(date.getMonth() + 1).padStart(2, '0')
    const day = String(date.getDate()).padStart(2, '0')
    const hours = String(date.getHours()).padStart(2, '0')
    const minutes = String(date.getMinutes()).padStart(2, '0')
    const seconds = String(date.getSeconds()).padStart(2, '0')
    return `${year}-${month}-${day} ${hours}:${minutes}:${seconds}`
  } catch {
    return dateString
  }
}

/** 添加时间（首次收录）显示到分钟，空值给个占位符，完整值放 tooltip。 */
const formatFirstSeen = (value?: string | null) => {
  const trimmed = (value || '').trim().replace('T', ' ')
  return trimmed ? trimmed.slice(0, 16) : '—'
}

const formatElapsedPublishTime = (dateString: string) => {
  const timestamp = new Date(dateString).getTime()
  if (Number.isNaN(timestamp)) return dateString
  const elapsedHours = Math.max(0, Math.floor((relativeTimeNow.value - timestamp) / 3_600_000))
  const days = Math.floor(elapsedHours / 24)
  const hours = elapsedHours % 24
  return days > 0 ? `${days}天${hours}小时` : `${hours}小时`
}

const startPublishAtEdit = (row: Torrent) => {
  editingPublishAtId.value = row.unique_id
  editingPublishAtHours.value = 24
  nextTick(() => {
    if (publishAtInputRef.value) {
      const inner = publishAtInputRef.value.$el?.querySelector('input')
      inner?.focus()
      inner?.select()
    }
  })
}

const cancelPublishAtEdit = () => {
  editingPublishAtId.value = null
  editingPublishAtHours.value = 24
}

const computePublishAtFromHours = (hours: number): string => {
  const targetDate = new Date(Date.now() + hours * 60 * 60 * 1000)
  const year = targetDate.getFullYear()
  const month = String(targetDate.getMonth() + 1).padStart(2, '0')
  const day = String(targetDate.getDate()).padStart(2, '0')
  const h = String(targetDate.getHours()).padStart(2, '0')
  const m = String(targetDate.getMinutes()).padStart(2, '0')
  const s = String(targetDate.getSeconds()).padStart(2, '0')
  return `${year}-${month}-${day}T${h}:${m}:${s}`
}

const confirmPublishAt = async (row: Torrent) => {
  const hours = editingPublishAtHours.value
  if (!hours || hours <= 0) {
    ElMessage.warning('请输入有效的小时数')
    return
  }
  const publishAt = computePublishAtFromHours(hours)
  try {
    const response = await axios.post('/api/data/update_publish_at', {
      name: row.name,
      publish_at: publishAt,
    })
    const result = response.data
    if (result.success) {
      row.publish_at = publishAt
      ElMessage.success(`可发种时间已设置为 ${hours} 小时后`)
    } else {
      ElMessage.error(result.error || '更新失败')
    }
  } catch (e: unknown) {
    const message = axios.isAxiosError(e)
      ? ((e.response?.data as { error?: string } | undefined)?.error || e.message)
      : e instanceof Error
        ? e.message
        : '网络错误'
    ElMessage.error(message)
  } finally {
    editingPublishAtId.value = null
    editingPublishAtHours.value = 24
  }
}

const handlePublishAtChange = confirmPublishAt

const clearPublishAt = async (row: Torrent) => {
  try {
    const response = await axios.post('/api/data/update_publish_at', {
      name: row.name,
      publish_at: null,
    })
    const result = response.data
    if (result.success) {
      row.publish_at = null
      ElMessage.success('已清除可发种时间')
    } else {
      ElMessage.error(result.error || '清除失败')
    }
  } catch (e: unknown) {
    const message = axios.isAxiosError(e)
      ? ((e.response?.data as { error?: string } | undefined)?.error || e.message)
      : e instanceof Error
        ? e.message
        : '网络错误'
    ElMessage.error(message)
  } finally {
    editingPublishAtId.value = null
    editingPublishAtHours.value = 24
  }
}

const crossSeedStore = useCrossSeedStore()
const siteDataStore = useSiteDataStore()

// 控制转种弹窗的显示，当 taskId 存在时显示
const crossSeedDialogVisible = computed(() => !!crossSeedStore.taskId)
// 从 store 获取选中的种子信息
const selectedTorrentForMigration = computed(() => crossSeedStore.workingParams as Torrent | null)

// 站点操作弹窗相关
const siteOperationDialogVisible = ref<boolean>(false)
const selectedTorrentName = ref<string>('')
const selectedSite = ref<OtherSite | null>(null)
const newCommentInput = ref<string>('')

// 更改保存位置弹窗相关
const changeLocationDialogVisible = ref<boolean>(false)
const changeLocationTorrent = ref<Torrent | null>(null)
const newLocationPath = ref<string>('')
const changingLocation = ref<boolean>(false)

// 当前种子的下载器 ID，用于取常用路径。
const changeLocationDownloaderId = computed(() => {
  const row = changeLocationTorrent.value
  if (!row) return ''
  return (row.downloaderId || row.downloaderIds?.[0] || '').trim()
})

// 当前下载器配置的常用保存路径。
const changeLocationCommonPaths = computed(() => {
  const id = changeLocationDownloaderId.value
  if (!id) return []
  const downloader = allDownloadersList.value.find((d) => d.id === id)
  return Array.isArray(downloader?.common_paths) ? downloader.common_paths : []
})

// 用于跟踪在源站点选择弹窗中进行IYUU查询的站点
const sourceSiteQueryLoading = ref<Record<string, boolean>>({})

/**
 * 站点展示顺序：统一按「站点管理」页的排序（sort_order），不再按拼音重排，
 * 否则用户看到的站点筛选/站点标签顺序会和站点管理页对不上。
 */
const sorted_all_sites = computed(() => sortSitesByManagedOrder(all_sites.value))

/**
 * 展开行要渲染的站点列表。
 * all_discovered_sites 只统计「做种过」的站点，发布过但从未做种的站点（如发布失败、站点已存在）
 * 不在其中；这里把该行 publish_sites 里的站点补进渲染列表，否则这些站点的发布结果在展开行看不到。
 * 参数：row 为列表行。
 * 返回：站点名数组（已按站点管理顺序排序，做种过的站点在前）。
 */
const expandedSiteNames = (row: Torrent): string[] => {
  const base = sorted_all_sites.value
  const published = (row.publish_sites || []).map((record) => (record.site || '').trim()).filter(Boolean)
  if (published.length === 0) return base

  const known = new Set(base.map((site) => site.toLowerCase()))
  const extra = Array.from(new Set(published.filter((site) => !known.has(site.toLowerCase()))))
  if (extra.length === 0) return base
  return [...base, ...sortSitesByManagedOrder(extra)]
}

const siteSearch = ref('')
const filteredSiteOptions = computed(() => {
  if (!siteSearch.value) return sorted_all_sites.value
  const kw = siteSearch.value.toLowerCase()
  return sorted_all_sites.value.filter((s) => s.toLowerCase().includes(kw))
})

const estimateSavePathDisplayWidth = (text: string) => {
  let width = 0
  for (const ch of text) {
    width += ch.charCodeAt(0) > 255 ? 14 : 8
  }
  return width
}

const savePathColumnWidth = computed(() => {
  const rows = allData.value || []
  let maxWidth = 0
  for (const row of rows) {
    const raw = String(row?.save_path || '')
    const display = shortenPath(raw, SAVE_PATH_DISPLAY_MAX_LENGTH) || ''
    maxWidth = Math.max(maxWidth, estimateSavePathDisplayWidth(display))
  }
  // 预留单元格 padding + tooltip 空间
  const padded = maxWidth + 40
  return Math.min(
    SAVE_PATH_MAX_COLUMN_WIDTH,
    Math.max(SAVE_PATH_MIN_COLUMN_WIDTH, Math.round(padded)),
  )
})

// 检查特定站点在当前模式下是否可用
const isSiteAvailable = (site: string) => {
  if (siteFilterMode.value === 'exist') {
    // 在"存在于"模式下，检查是否未在"不存在于"中选择
    return !tempFilters.notExistSiteNames.includes(site)
  } else {
    // 在"不存在于"模式下，检查是否未在"存在于"中选择
    return !tempFilters.existSiteNames.includes(site)
  }
}

const progressColors = [
  { color: '#f56c6c', percentage: 80 },
  { color: '#e6a23c', percentage: 99 },
  { color: '#67c23a', percentage: 100 },
]

// 列定义与可见性
const torrentsColumns: ColumnDef[] = [
  { prop: 'source_data_status', label: '源站数据状态' },
  // 警告 = 发布前提醒（编辑页顶部）扫描结果，由 seed_parameters 告警列聚合，默认显示。
  { prop: 'warnings', label: '警告' },
  { prop: 'type', label: '类型' },
  { prop: 'medium', label: '媒介' },
  { prop: 'source', label: '地区' },
  // 标签 = 种子发布参数里的标签（seed_parameters.tags，多站点并集）。默认不显示，需在列设置里勾选。
  { prop: 'tags', label: '标签' },
  { prop: 'site_count', label: '做种数' },
  { prop: 'save_path', label: '保存路径' },
  { prop: 'downloader', label: '下载器' },
  { prop: 'size_formatted', label: '大小' },
  { prop: 'total_uploaded_formatted', label: '总上传量' },
  { prop: 'progress', label: '进度' },
  { prop: 'state', label: '状态' },
  // 添加时间 = 种子首次被同步进 PTNexus 的时间（只在首次入库时写入，之后不随同步刷新）。
  { prop: 'first_seen', label: '添加时间' },
  { prop: 'publish_at', label: '可发种时间' },
  { prop: 'last_publish_at', label: '最后发种时间' },
  { prop: 'publish_status', label: '发布' },
  { prop: 'target_sites_count', label: '可转种' },
]

// 「标签」列默认隐藏：标签数量不定，默认展示会挤占其它列宽度，需要用户在列设置里手动勾选。
// 所以默认可见列不能直接用 torrentsColumns.map()，要把这里列出的 prop 排除掉。
const defaultHiddenColumns = new Set(['tags'])
const defaultTorrentsVisibleColumns = torrentsColumns
  .map((c) => c.prop)
  .filter((prop) => !defaultHiddenColumns.has(prop))
// 列结构版本：v2 起新增「类型 / 媒介 / 地区」列，老设置升级时补一次默认可见，之后完全由用户控制。
// v3 起新增「发布」列（各目标站点发布成功/失败/已存在汇总）。
// v4 起新增「添加时间」列（种子首次收录时间，可排序）。
// v5 起新增「警告」列（发布前提醒扫描结果）。
// 注：「标签」列默认隐藏，因此刻意不升版本号、也不进老设置的补列列表，只出现在列设置里。
const TORRENTS_COLUMNS_VERSION = 5
const visibleColumns = ref<string[]>([...defaultTorrentsVisibleColumns])

// 可显隐/可排序的列按用户设定顺序返回（隐藏的列不渲染）。
// visibleColumns 的顺序即表格列显示顺序，供 <el-table-column v-for> 动态渲染。
const orderedColumns = computed<ColumnDef[]>(() => {
  return visibleColumns.value
    .map((prop) => torrentsColumns.find((c) => c.prop === prop))
    .filter((c): c is ColumnDef => Boolean(c))
})

// 每列的静态渲染属性（width/align/sortable 等），供 v-for 动态渲染时绑定。
interface ColumnRenderMeta {
  width?: number | string
  minWidth?: number | string
  align?: string
  headerAlign?: string
  sortable?: boolean | 'custom'
}
const columnRenderMeta = (prop: string): ColumnRenderMeta => {
  switch (prop) {
    case 'source_data_status':
      return { width: 120, align: 'center', headerAlign: 'center' }
    case 'warnings':
      return { width: 110, align: 'center', headerAlign: 'center' }
    case 'type':
      return { width: 100, align: 'center', headerAlign: 'center' }
    case 'medium':
      return { width: 110, align: 'center', headerAlign: 'center' }
    case 'source':
      return { width: 100, align: 'center', headerAlign: 'center' }
    case 'tags':
      return { width: 180, align: 'center', headerAlign: 'center' }
    case 'site_count':
      return { width: 95, align: 'center', headerAlign: 'center', sortable: 'custom' }
    case 'save_path':
      return { width: savePathColumnWidth.value, headerAlign: 'center' }
    case 'downloader':
      return { width: 130, align: 'center', headerAlign: 'center' }
    case 'size_formatted':
      return { width: 100, align: 'center', sortable: 'custom' }
    case 'total_uploaded_formatted':
      return { width: 110, align: 'center', sortable: 'custom' }
    case 'progress':
      return { width: 90, align: 'center', sortable: 'custom' }
    case 'state':
      return { width: 120, align: 'center', headerAlign: 'center' }
    case 'first_seen':
      return { width: 155, align: 'center', headerAlign: 'center', sortable: 'custom' }
    case 'publish_at':
      return { width: 170, align: 'center', headerAlign: 'center', sortable: 'custom' }
    case 'last_publish_at':
      return { width: 125, align: 'center', headerAlign: 'center' }
    case 'publish_status':
      return { width: 152, align: 'center', headerAlign: 'center' }
    case 'target_sites_count':
      return { width: 100, align: 'center', headerAlign: 'center', sortable: 'custom' }
    default:
      return {}
  }
}

const buildCurrentUiSettings = () => ({
  page_size: pageSize.value,
  sort_prop: currentSort.value.prop,
  sort_order: currentSort.value.order,
  name_search: nameSearch.value,
  active_filters: {
    paths: [...activeFilters.paths],
    states: [...activeFilters.states],
    sourceDataStatuses: [...activeFilters.sourceDataStatuses],
    existSiteNames: [...activeFilters.existSiteNames],
    notExistSiteNames: [...activeFilters.notExistSiteNames],
    downloaderIds: [...activeFilters.downloaderIds],
    typeFilters: [...activeFilters.typeFilters],
    mediumFilters: [...activeFilters.mediumFilters],
    sourceFilters: [...activeFilters.sourceFilters],
    tags: [...activeFilters.tags],
    minSiteCount: activeFilters.minSiteCount,
    maxSiteCount: activeFilters.maxSiteCount,
    lastPublishPreset: activeFilters.lastPublishPreset,
    lastPublishDays: activeFilters.lastPublishDays,
    lastPublishFrom: activeFilters.lastPublishFrom,
    lastPublishTo: activeFilters.lastPublishTo,
  },
  visible_columns: [...visibleColumns.value],
  columns_version: TORRENTS_COLUMNS_VERSION,
})

const syncUiSettingsCache = () => {
  torrentsViewState.updateCachedUiSettings(buildCurrentUiSettings())
}

const saveUiSettings = async () => {
  try {
    const settingsToSave = buildCurrentUiSettings()
    syncUiSettingsCache()
    await axios.post('/api/ui_settings', settingsToSave)
  } catch (e: unknown) {
    const message = e instanceof Error ? e.message : String(e)
    console.error('无法保存UI设置:', message)
  }
}

// 从缓存或API加载UI设置
const loadUiSettings = async (forceRefresh = false) => {
  try {
    const settings = await torrentsViewState.fetchUiSettings(forceRefresh)
    pageSize.value = settings.page_size ?? 50
    const order =
      settings.sort_order === null
        ? null
        : settings.sort_order === 'ascending' || settings.sort_order === 'descending'
          ? settings.sort_order
          : 'descending'
    currentSort.value = {
      prop: settings.sort_prop || 'size',
      // --- [修改] 正确处理 null (取消排序) 状态 ---
      order,
    }
    nameSearch.value = settings.name_search ?? ''
    if (settings.active_filters) {
      Object.assign(activeFilters, settings.active_filters)
      // 确保新的站点筛选字段存在
      if (!activeFilters.existSiteNames) {
        activeFilters.existSiteNames = []
      }
      if (!activeFilters.notExistSiteNames) {
        activeFilters.notExistSiteNames = []
      }
      if (!activeFilters.sourceDataStatuses) {
        activeFilters.sourceDataStatuses = []
      }
      // 兼容旧设置：早期版本没有类型/媒介/地区筛选
      if (!Array.isArray(activeFilters.typeFilters)) {
        activeFilters.typeFilters = []
      }
      if (!Array.isArray(activeFilters.mediumFilters)) {
        activeFilters.mediumFilters = []
      }
      if (!Array.isArray(activeFilters.sourceFilters)) {
        activeFilters.sourceFilters = []
      }
      // 兼容旧设置：早期版本没有「标签」筛选
      if (!Array.isArray(activeFilters.tags)) {
        activeFilters.tags = []
      }
      // 兼容旧设置：早期版本没有「做种数 / 最后发种时间」筛选
      if (typeof activeFilters.minSiteCount !== 'string') {
        activeFilters.minSiteCount = ''
      }
      if (typeof activeFilters.maxSiteCount !== 'string') {
        activeFilters.maxSiteCount = ''
      }
      if (typeof activeFilters.lastPublishPreset !== 'string') {
        activeFilters.lastPublishPreset = ''
      }
      if (typeof activeFilters.lastPublishDays !== 'string') {
        activeFilters.lastPublishDays = ''
      }
      if (typeof activeFilters.lastPublishFrom !== 'string') {
        activeFilters.lastPublishFrom = ''
      }
      if (typeof activeFilters.lastPublishTo !== 'string') {
        activeFilters.lastPublishTo = ''
      }
      // 兼容旧的数据结构
      // 注意：TypeScript类型检查会报错，因为这些属性已不存在于接口定义中
      // 但在运行时可能仍然存在旧数据，所以需要处理
      const legacyFilters = activeFilters as unknown as Record<string, unknown>
      if (legacyFilters.siteExistence) {
        // 旧的siteExistence字段不再使用
        delete legacyFilters.siteExistence
      }
      if (legacyFilters.siteNames) {
        // 旧的siteNames字段不再使用
        delete legacyFilters.siteNames
      }
    }
    if (Array.isArray(settings.visible_columns)) {
      const savedColumns = [...settings.visible_columns]
      // 老设置（没有列结构版本号）补上新增的类型/媒介/地区列；保存过新版本的设置不再强制注入。
      if ((settings.columns_version ?? 1) < TORRENTS_COLUMNS_VERSION) {
        for (const column of ['type', 'medium', 'source', 'publish_status', 'first_seen', 'warnings']) {
          if (!savedColumns.includes(column)) {
            savedColumns.push(column)
          }
        }
      }
      const requiredColumns = ['source_data_status', 'last_publish_at']
      visibleColumns.value = [
        ...savedColumns,
        ...requiredColumns.filter((column) => !savedColumns.includes(column)),
      ]
    }
    syncUiSettingsCache()
  } catch (e) {
    console.error('加载UI设置时出错:', e)
  } finally {
    // --- [修改] 无论加载成功与否，都设置此值为 true，以渲染表格 ---
    settingsLoaded.value = true
  }
}

const buildPathTree = (paths: string[]): PathNode[] => {
  const root: PathNode[] = []
  const nodeMap = new Map<string, PathNode>()
  paths.sort().forEach((fullPath) => {
    const parts = fullPath.replace(/^\/|\/$/g, '').split('/')
    let currentPath = ''
    let parentChildren = root
    parts.forEach((part, index) => {
      currentPath = index === 0 ? `/${part}` : `${currentPath}/${part}`
      if (!nodeMap.has(currentPath)) {
        const newNode: PathNode = {
          path: index === parts.length - 1 ? fullPath : currentPath,
          label: part,
          children: [],
        }
        nodeMap.set(currentPath, newNode)
        parentChildren.push(newNode)
      }
      const currentNode = nodeMap.get(currentPath)!
      parentChildren = currentNode.children!
    })
  })
  nodeMap.forEach((node) => {
    if (node.children && node.children.length === 0) {
      delete node.children
    }
  })
  return root
}

// 「最近一次获取下载器数据」的时间与各下载器磁盘余量：由后端同步流程写入，
// 这里只读展示，不在前端另行探测下载器。
interface DownloaderSyncMetaItem {
  id: string
  name: string
  free_bytes: number
  // 各台下载器按自己的频率同步，时间可能各不相同。
  synced_at?: string
  error?: string
}

const syncMeta = ref<{ synced_at: string; downloaders: DownloaderSyncMetaItem[] }>({
  synced_at: '',
  downloaders: [],
})

// 头部只展示「顶部菜单当前选中的下载器」；未选择（全部）时展示全部。
const visibleSyncMetaDownloaders = computed(() => {
  const selectedId = (globalDownloader.selectedDownloaderId || '').trim()
  const list = syncMeta.value.downloaders
  if (!selectedId) return list
  return list.filter((item) => item.id === selectedId)
})

// 时间同样跟随选择：选中单台时用该台自己的同步时间，否则用全局最近一次。
const syncMetaTimeText = computed(() => {
  const selectedId = (globalDownloader.selectedDownloaderId || '').trim()
  if (!selectedId) return syncMeta.value.synced_at || '尚未获取'
  const target = syncMeta.value.downloaders.find((item) => item.id === selectedId)
  return target?.synced_at || '尚未获取'
})

// 剩余空间低于该值时标黄提示（下载器所在磁盘快满了，加种会失败）。
const LOW_SPACE_BYTES = 100 * 1024 ** 3

const isLowSpace = (item: DownloaderSyncMetaItem) =>
  item.free_bytes > 0 && item.free_bytes < LOW_SPACE_BYTES

const fetchSyncMeta = async () => {
  try {
    const { data } = await axios.get('/api/downloader_sync_meta')
    syncMeta.value = {
      synced_at: typeof data?.synced_at === 'string' ? data.synced_at : '',
      downloaders: Array.isArray(data?.downloaders) ? data.downloaders : [],
    }
  } catch (e) {
    console.warn('获取下载器同步信息失败:', e)
  }
}

// 从缓存或API加载下载器列表
const fetchDownloadersList = async (forceRefresh = false) => {
  try {
    const result = await torrentsViewState.fetchDownloadersList(forceRefresh)
    // 页面内不再提供下载器筛选：只取全量列表，用于「下载器」列与标签展示。
    allDownloadersList.value = result.allDownloadersList
  } catch (e: unknown) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

// 从缓存或API加载站点状态
const fetchAllSitesStatus = async (forceRefresh = false) => {
  try {
    allSourceSitesStatus.value = await torrentsViewState.fetchSitesStatus(forceRefresh)
  } catch (e: unknown) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

// 内部数据获取函数，不控制 loading 状态（供下载器同步和页面初始化使用）
const fetchDataWithoutLoadingControl = async () => {
  error.value = null
  try {
    const params = new URLSearchParams({
      page: currentPage.value.toString(),
      pageSize: pageSize.value.toString(),
      nameSearch: nameSearch.value,
      sortProp: currentSort.value.prop || 'size',
      sortOrder: currentSort.value.order || 'descending',
      ...buildFilterQueryParams(),
    })

    const response = await axios.get(`/api/data?${params.toString()}`)
    const result = response.data
    if (result.error) throw new Error(result.error)

    allData.value = result.data
    totalTorrents.value = result.total
    if (pageSize.value !== result.pageSize) pageSize.value = result.pageSize

    unique_paths.value = result.unique_paths
    unique_states.value = result.unique_states
    uniqueTypes.value = result.unique_types || []
    uniqueMediums.value = result.unique_mediums || []
    uniqueSources.value = result.unique_sources || []
    uniqueTags.value = result.unique_tags || []
    if (result.reverse_mappings) {
      reverseMappings.value = {
        type: result.reverse_mappings.type || {},
        medium: result.reverse_mappings.medium || {},
        source: result.reverse_mappings.source || {},
      }
    }
    all_sites.value = result.all_discovered_sites
    site_link_rules.value = result.site_link_rules
    activeFilters.paths = result.active_path_filters

    pathTreeData.value = buildPathTree(result.unique_paths)
  } catch (e: unknown) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

const fetchData = async () => {
  loading.value = true
  try {
    await fetchDataWithoutLoadingControl()
  } finally {
    loading.value = false
  }
}

// ── 列表行内辅种：把单个种子向「所有可辅种站点」发起一次 IYUU 辅种 ──
// 可辅种站点 = 已配置 Cookie/Passkey 且 IYUU 收录（由 /api/reseed/status 的 can_reseed 判定）。
const reseedRunningKey = ref('')
const reseedTaskId = ref('')
let reseedPollTimer: ReturnType<typeof setInterval> | null = null
let reseedTaskNotified = false
// 站点集合按需加载一次并记住失败的 Promise 重置，避免每点一行都请求一次状态接口。
let reseedTargetsPromise: Promise<{
  tokenConfigured: boolean
  sites: string[]
  defaultTags: string[]
}> | null = null

interface ReseedSiteSummary {
  nickname?: string
  can_reseed?: boolean
}

// 行的唯一标识：优先 unique_id，退化用 hash，用于锁定「正在辅种」的那一行。
const rowReseedKey = (row: Torrent) => row.unique_id || row.hash || ''

// 该行可用于 IYUU 查询的 infohash：聚合行的 hashes 优先，再补主 hash，统一小写去重。
const rowReseedHashes = (row: Torrent): string[] => {
  const collected = new Set<string>()
  const push = (value?: string) => {
    const trimmed = String(value ?? '').trim().toLowerCase()
    if (trimmed) collected.add(trimmed)
  }
  if (Array.isArray(row.hashes)) row.hashes.forEach(push)
  push(row.hash)
  return Array.from(collected)
}

// 默认标签里的站名占位符写成「站点/站名」给用户看（实际替换由后端按目标站完成）。
const describeReseedTag = (tag: string) => (tag === '站点/{站点名称}' ? '站点/站名' : tag)

const loadReseedTargets = () => {
  if (!reseedTargetsPromise) {
    reseedTargetsPromise = axios
      .get('/api/reseed/status')
      .then((response) => {
        const data = (response.data ?? {}) as {
          token_configured?: boolean
          sites?: ReseedSiteSummary[]
          default_tags?: unknown[]
        }
        const sites = Array.isArray(data.sites) ? data.sites : []
        const rawTags = Array.isArray(data.default_tags) ? data.default_tags : []
        return {
          tokenConfigured: data.token_configured === true,
          sites: sites
            .filter((site) => site.can_reseed !== false)
            .map((site) => String(site.nickname ?? '').trim())
            .filter((name) => name !== ''),
          // 默认标签来自辅种页保存的全局配置：列表页一键辅种也带上，两个入口口径一致。
          defaultTags: rawTags
            .filter((item): item is string => typeof item === 'string' && item.trim() !== '')
            .map((item) => item.trim()),
        }
      })
      .catch((error: unknown) => {
        reseedTargetsPromise = null
        throw error
      })
  }
  return reseedTargetsPromise
}

const stopReseedPolling = () => {
  if (reseedPollTimer) {
    clearInterval(reseedPollTimer)
    reseedPollTimer = null
  }
}

const refreshReseedProgress = async () => {
  if (!reseedTaskId.value) return
  try {
    const response = await axios.get('/api/reseed/progress', {
      params: { task_id: reseedTaskId.value },
    })
    const task = response.data?.task as
      | { isRunning?: boolean; success?: boolean | null; message?: string }
      | undefined
    if (!task || task.isRunning) return

    stopReseedPolling()
    reseedRunningKey.value = ''
    reseedTaskId.value = ''
    if (reseedTaskNotified) return
    reseedTaskNotified = true
    ElNotification({
      title: task.success ? '辅种完成' : '辅种结束',
      message: task.message || (task.success ? '辅种任务已完成' : '辅种任务未完成'),
      type: task.success ? 'success' : 'warning',
      duration: 12000,
    })
    // 辅种会回填 torrents 里的站点记录，刷新一次让展开行立刻看到新站点。
    await fetchDataWithoutLoadingControl()
  } catch (error: unknown) {
    // 轮询失败只停表，不打扰用户：任务本身仍在后端跑，可到辅种页查看记录。
    stopReseedPolling()
    reseedRunningKey.value = ''
    console.warn('查询辅种进度失败:', error)
  }
}

const startReseedPolling = (taskId: string) => {
  stopReseedPolling()
  reseedTaskId.value = taskId
  reseedTaskNotified = false
  reseedPollTimer = setInterval(() => {
    void refreshReseedProgress()
  }, 2000)
}

const reseedRow = async (row: Torrent) => {
  if (reseedRunningKey.value) return
  const hashes = rowReseedHashes(row)
  if (hashes.length === 0) {
    ElMessage.warning('该种子缺少 infohash，无法辅种')
    return
  }
  const key = rowReseedKey(row)
  reseedRunningKey.value = key
  let started = false
  try {
    const targets = await loadReseedTargets()
    if (!targets.tokenConfigured) {
      ElMessage.warning('未配置 IYUU Token，请先到「设置 → IYUU设置」填写后再辅种')
      return
    }
    if (targets.sites.length === 0) {
      ElMessage.warning('没有可辅种的站点：请先到「设置 → 站点」为站点配置 Cookie / Passkey')
      return
    }
    const tagHint =
      targets.defaultTags.length > 0
        ? `，并打上默认标签「${targets.defaultTags.map(describeReseedTag).join('、')}」`
        : ''
    try {
      await ElMessageBox.confirm(
        `将对「${row.name}」向 ${targets.sites.length} 个可辅种站点发起 IYUU 辅种${tagHint}，命中后会把种子加入对应下载器。是否继续？`,
        '辅种',
        {
          confirmButtonText: '开始辅种',
          cancelButtonText: '取消',
          type: 'info',
          closeOnClickModal: false,
        },
      )
    } catch {
      return
    }
    const response = await axios.post('/api/reseed/run', {
      sites: targets.sites,
      hashes,
      // 指定种子试跑：不再叠加路径/下载器/体积筛选，交由后端按 hash 精确命中。
      paths: [],
      skip_checking: true,
      tags: targets.defaultTags,
      tag_by_site: false,
    })
    if (!response.data?.success) {
      ElMessage.error(response.data?.message || '启动辅种失败')
      return
    }
    // 后端 message 会列出全部目标站，列表页只需要一个简短回执，完成后另有通知汇总。
    ElMessage.success(
      `已启动辅种：向 ${targets.sites.length} 个可辅种站点查询，共 ${Number(response.data.total ?? 0)} 个种子组`,
    )
    started = true
    startReseedPolling(String(response.data.task_id ?? ''))
  } catch (error: unknown) {
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string } | undefined)?.message || error.message)
      : error instanceof Error
        ? error.message
        : '启动辅种失败'
    ElMessage.error(message)
  } finally {
    // 未真正启动（缺 Token/无站点/取消确认/接口报错）时立刻解锁，成功则保持 loading 到任务结束。
    if (!started) reseedRunningKey.value = ''
  }
}

const startCrossSeed = async (row: Torrent) => {
  // 在开始转种流程前，先重置 store，防止旧数据污染
  crossSeedStore.reset()

  const availableSources = Object.entries(row.sites)
    .map(([siteName, siteDetails]) => ({ siteName, ...siteDetails }))
    .filter((site) => {
      const isSourceSite = site.migration === 1 || site.migration === 3
      if (!isSourceSite) return false
      return !!resolveSourceTorrentId({ siteDetails: site })
    })

  // 将当前要操作的种子信息存入 store
  crossSeedStore.setParams(row)

  // 查询缓存站点
  await queryCachedSites(row)

  // 即使没有可用的源站点，也打开弹窗，让用户可以使用 IYUU 查询
  if (availableSources.length === 0) {
    ElMessage.warning('该种子暂无可用的源站点，您可以使用 IYUU 查询来发现更多站点。')
  }

  sourceSelectionDialogVisible.value = true
}

// 种子地址反查：调用后端按 info_hash 在站点内搜索同名种子并返回下载直链
const resolvingUrlHash = ref('')
// 删除按钮的 loading 标记：删除时会向相关下载器下发删除任务，耗时比普通请求长。
const deletingRowHash = ref('')
const resolveTorrentUrl = async (row: Torrent) => {
  const hash = (row.hash || '').trim()
  if (!hash) {
    ElMessage.warning('当前种子缺少 hash，无法反查种子地址')
    return
  }
  resolvingUrlHash.value = hash
  try {
    const response = await axios.post('/api/data/resolve_torrent_url', {
      hash,
      name: row.name || '',
      sites: Object.keys(row.sites || {}).join(','),
    })
    const result = response.data
    if (result.success && result.data?.torrent_url) {
      const { site, torrent_url: torrentUrl, detail_url: detailUrl } = result.data
      let copied = false
      try {
        await navigator.clipboard.writeText(torrentUrl)
        copied = true
      } catch {
        copied = false
      }
      if (copied) {
        ElMessage.success(`已在站点「${site}」命中该种子，下载直链已复制到剪贴板`)
      } else {
        ElMessageBox.alert(
          `${torrentUrl}${detailUrl ? `<br/><br/>详情页：${detailUrl}` : ''}`,
          `种子地址（${site}）`,
          { dangerouslyUseHTMLString: false, confirmButtonText: '知道了' },
        ).catch(() => {})
      }
    } else {
      ElMessage.warning(result.message || '未能获取到该种子的下载地址')
    }
  } catch (error: unknown) {
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string } | undefined)?.message || error.message)
      : error instanceof Error
        ? error.message
        : '反查失败'
    ElMessage.error(message)
  } finally {
    resolvingUrlHash.value = ''
  }
}

// ── 删种前的「合集覆盖」保护 ──
// 服务端在真正删文件前会判断这份分集是否已被某个合集种子完整覆盖：
// 命中时返回 409 + series_pack_guard，这里弹二次确认，并把「查看该资源全部种子」接到列表筛选。
const escapeHtmlText = (value: string) =>
  value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')

const formatBytesForHint = (bytes: number) => {
  if (!Number.isFinite(bytes) || bytes <= 0) return '-'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${value.toFixed(value >= 100 || unit === 0 ? 0 : 1)} ${units[unit]}`
}

const jumpToSeriesResource = (guard: SeriesPackGuard) => {
  const query: Record<string, string> = { series_key: guard.series_key }
  if (guard.season > 0) query.series_season = String(guard.season)
  if (guard.resource) query.series_label = guard.resource
  void router.push({ path: '/torrents', query })
}

// 返回 true 表示用户确认「仍然删除」；false 表示放弃（选「查看该资源全部种子」时会顺带跳转）。
const confirmSeriesPackGuard = async (guard: SeriesPackGuard): Promise<boolean> => {
  const packs = Array.isArray(guard.packs) ? guard.packs.slice(0, 5) : []
  const items = packs
    .map((pack) => {
      const evidence = pack.confirmed
        ? `文件指纹 ${pack.fingerprint_matched}/${pack.fingerprint_total}`
        : pack.fingerprint_total > 0
          ? `指纹仅命中 ${pack.fingerprint_matched}/${pack.fingerprint_total}`
          : '未取到文件列表'
      const meta = [formatBytesForHint(pack.size), pack.episodes ? `集 ${pack.episodes}` : '']
        .filter(Boolean)
        .join(' · ')
      return `<li style="margin-bottom:6px;line-height:1.5">${escapeHtmlText(pack.name || pack.hash)}<br>
        <span style="opacity:.75">${escapeHtmlText(meta)}｜${escapeHtmlText(evidence)}</span></li>`
    })
    .join('')
  const more = guard.packs && guard.packs.length > packs.length
    ? `<p style="opacity:.75">另有 ${guard.packs.length - packs.length} 个合集未列出。</p>`
    : ''
  const html = `<p style="line-height:1.6">${escapeHtmlText(guard.reason)}</p>
    <ul style="padding-left:18px;margin:8px 0">${items}</ul>${more}
    <p style="opacity:.75;line-height:1.6">删除后这份资源只剩合集，请先确认合集仍在做种。</p>`
  try {
    await ElMessageBox.confirm(html, `该分集已被合集覆盖${guard.confirmed ? '（指纹已确认）' : ''}`, {
      dangerouslyUseHTMLString: true,
      confirmButtonText: '仍然删除分集',
      cancelButtonText: '查看该资源全部种子',
      distinguishCancelAndClose: true,
      type: 'warning',
      closeOnClickModal: false,
    })
    return true
  } catch (error: unknown) {
    if (error === 'cancel') {
      jumpToSeriesResource(guard)
    }
    return false
  }
}

// 统一删除请求：命中合集保护时先二次确认，确认后带 confirm_series_pack 重发。
// 返回 cancelled=true 表示用户在看提示时放弃删除（调用方直接返回，不当成错误）。
const requestDeleteWithSeriesGuard = async (
  payload: Record<string, unknown>,
): Promise<{ data: Record<string, unknown> } | { cancelled: true }> => {
  try {
    const response = await axios.post('/api/data/delete', payload)
    return { data: response.data as Record<string, unknown> }
  } catch (error: unknown) {
    const response = axios.isAxiosError(error) ? error.response : undefined
    const guard = (response?.data as { series_pack_guard?: SeriesPackGuard } | undefined)?.series_pack_guard
    if (response?.status === 409 && guard) {
      const force = await confirmSeriesPackGuard(guard)
      if (!force) return { cancelled: true }
      const retried = await axios.post('/api/data/delete', { ...payload, confirm_series_pack: true })
      return { data: retried.data as Record<string, unknown> }
    }
    throw error
  }
}

const deleteTorrentRow = async (row: Torrent) => {
	const hash = (row.hash || '').trim()
	const hashes = Array.from(new Set([...(row.hashes || []), hash].map((item) => item.trim()).filter(Boolean)))
	if (hashes.length === 0) {
		ElMessage.warning('当前种子缺少 hash，无法删除')
		return
	}

  let deleteFiles = false
  try {
    await ElMessageBox.confirm(
      `确定要删除「${row.name}」吗？“删除记录和文件”会删除本系统已记录的全部下载器任务与文件（含同名同大小的隐藏残留记录）；若该下载器在设置中开启了“删除前核对副本”，未同步入库的副本也会一并删除。发布队列里该种子尚未执行的任务会一并取消。`,
      '删除种子',
      {
        confirmButtonText: '删除记录和文件',
        cancelButtonText: '只删除记录',
        distinguishCancelAndClose: true,
        type: 'warning',
        closeOnClickModal: false,
      },
    )
    deleteFiles = true
  } catch (error: unknown) {
    if (error === 'cancel') {
      deleteFiles = false
    } else {
      return
    }
  }

	if (deletingRowHash.value) return
	deletingRowHash.value = hash
	try {
		const outcome = await requestDeleteWithSeriesGuard({
			hash,
			hashes,
			delete_files: deleteFiles,
		})
		if ('cancelled' in outcome) {
			// 用户在「已被合集覆盖」提示里选择了查看资源，删除意图已撤销。
			return
		}
    const result = outcome.data as {
      success?: boolean
      message?: string
      error?: string
    }
    if (result.success) {
      ElMessage.success(result.message || '删除成功')
      await fetchData()
    } else {
      ElMessage.error(result.error || '删除失败')
    }
  } catch (error: unknown) {
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '网络错误'
    ElMessage.error(message)
  } finally {
    deletingRowHash.value = ''
  }
}

// 更改保存位置相关
const openChangeLocationDialog = (row: Torrent) => {
  changeLocationTorrent.value = row
  newLocationPath.value = row.save_path || ''
  changeLocationDialogVisible.value = true
}

const submitChangeLocation = async () => {
  const row = changeLocationTorrent.value
  if (!row) return
  const newPath = (newLocationPath.value || '').trim()
  // 收集该资源（聚合行）的全部 hash：同一资源不同站点的种子 hash 不同，需一并移动。
  // 优先用 hashes 数组（含所有站点/下载器的 hash），缺失时回退到单值 hash。
  const hashes = Array.from(
    new Set(
      [...(row.hashes || []), row.hash || '']
        .map((h) => (h || '').trim())
        .filter(Boolean),
    ),
  )
  // 取该种子的下载器：优先单值 downloaderId，否则取 downloaderIds 第一个（仅作数据库查不到时的回退）。
  const downloaderId = (row.downloaderId || row.downloaderIds?.[0] || '').trim()
  if (hashes.length === 0) {
    ElMessage.warning('当前种子缺少 hash，无法更改位置')
    return
  }
  if (!downloaderId) {
    ElMessage.warning('当前种子未关联下载器，无法更改位置')
    return
  }
  if (!newPath) {
    ElMessage.warning('请输入新的保存路径')
    return
  }
  if (newPath === row.save_path) {
    ElMessage.warning('新路径与当前路径相同')
    return
  }

  changingLocation.value = true
  try {
    const response = await axios.post('/api/migrate/set_torrent_location', {
      downloader_id: downloaderId,
      hashes,
      new_path: newPath,
    })
    const result = response.data as { success?: boolean; message?: string; error?: string; moved_count?: number }
    if (result.success) {
      ElMessage.success(result.message || '保存位置已更改')
      changeLocationDialogVisible.value = false
      await fetchData()
    } else {
      ElMessage.error(result.message || result.error || '更改保存位置失败')
    }
  } catch (error: unknown) {
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '网络错误'
    ElMessage.error(message)
  } finally {
    changingLocation.value = false
  }
}

// 打开站点数据查看器
const openSiteDataViewer = (row: Torrent | null) => {
  if (!row) return
  siteDataStore.openDialog(row, allDownloadersList.value)
}

// 批量发种相关
const handleSelectionChange = (selection: Torrent[]) => {
  selectedRows.value = selection
}

// 勾选口径：任意状态的种子都可勾选，批量删除需要能处理未完成/卡住的任务；
// 批量发种对「未下载完成」的过滤改在 openBatchPublishDialog 内完成。
const checkSelectable = () => true

const clearSelection = () => {
  tableRef.value?.clearSelection()
  selectedRows.value = []
}

// 批量发种只接受已下载完成的种子：未完成的从选择里剔除并提示，避免入队后被发布方拒收。
const openBatchPublishDialog = () => {
  if (selectedRows.value.length === 0) {
    ElMessage.warning('请先选择要批量发种的种子')
    return
  }
  const unfinished = selectedRows.value.filter((row) => row.progress < 100)
  if (unfinished.length > 0) {
    unfinished.forEach((row) => tableRef.value?.toggleRowSelection(row, false))
    ElMessage.info(`已排除 ${unfinished.length} 项未下载完成的种子`)
  }
  if (selectedRows.value.length === 0) {
    ElMessage.warning('选中的种子都未下载完成，无法批量发种')
    return
  }
  batchPublishTargetSite.value = ''
  batchPublishDialogVisible.value = true
}

// 批量删除：把选中行（含聚合行）的全部 hash 汇总后一次性下发给后端。
// 后端按「名称+大小」内容组扩展，因此同名同大小的隐藏副本会一并清理。
const batchDeleteTorrents = async () => {
  if (selectedRows.value.length === 0) {
    ElMessage.warning('请先选择要删除的种子')
    return
  }
  if (batchDeleting.value) return

  const hashes = Array.from(
    new Set(
      selectedRows.value
        .flatMap((row) => [...(row.hashes || []), row.hash || ''])
        .map((hash) => (hash || '').trim())
        .filter(Boolean),
    ),
  )
  if (hashes.length === 0) {
    ElMessage.warning('选中的种子缺少 hash，无法删除')
    return
  }

  const rowCount = selectedRows.value.length
  let deleteFiles = false
  try {
    await ElMessageBox.confirm(
      `确定要删除选中的 ${rowCount} 项种子吗？“删除记录和文件”会删除本系统已记录的全部下载器任务与文件（含同名同大小的隐藏残留记录）；若该下载器在设置中开启了“删除前核对副本”，未同步入库的副本也会一并删除。发布队列里这些种子尚未执行的任务会一并取消。`,
      '批量删除种子',
      {
        confirmButtonText: '删除记录和文件',
        cancelButtonText: '只删除记录',
        distinguishCancelAndClose: true,
        type: 'warning',
        closeOnClickModal: false,
      },
    )
    deleteFiles = true
  } catch (error: unknown) {
    if (error === 'cancel') {
      deleteFiles = false
    } else {
      return
    }
  }

  batchDeleting.value = true
  try {
    const outcome = await requestDeleteWithSeriesGuard({
      hashes,
      delete_files: deleteFiles,
    })
    if ('cancelled' in outcome) {
      return
    }
    const result = outcome.data as {
      success?: boolean
      message?: string
      error?: string
      file_delete_errors?: string[]
    }
    if (result.success) {
      ElMessage.success(result.message || `已删除 ${rowCount} 项种子`)
      clearSelection()
    } else {
      const failures = Array.isArray(result.file_delete_errors) ? result.file_delete_errors : []
      const detail = failures.length > 0
        ? `（${failures.slice(0, 3).join('；')}${failures.length > 3 ? ' 等' : ''}）`
        : ''
      ElMessage.error(`${result.error || '批量删除失败'}${detail}`)
    }
    // 无论成功与否都刷新一次：部分下载器失败时数据库可能已删掉部分记录，需要以服务端为准。
    await fetchData()
  } catch (error: unknown) {
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '网络错误'
    ElMessage.error(message)
  } finally {
    batchDeleting.value = false
  }
}

const executeBatchPublish = async () => {
  if (!batchPublishTargetSite.value || selectedRows.value.length === 0) return

  batchPublishLoading.value = true
  try {
    const response = await axios.post('/api/migrate/publish_queue/enqueue_batch_by_names', {
      torrent_names: selectedRows.value.map((r) => r.name),
      target_site_name: batchPublishTargetSite.value,
      publish_scene: 'multi_site',
    })
    const result = response.data
    if (result.success) {
      const publishTrigger = String(result?.publish_trigger || '').trim()
      const groupID = String(result?.group_id || '').trim()
      const queued = Number(result?.queued || 0)
      const requested = Number(result?.requested_names || selectedRows.value.length)
      ElMessage.success(
        `${result.message || `批量加入下载器发布队列完成（${queued}/${requested}）`}${publishTrigger ? `（${publishTrigger}）` : ''}`,
      )

      const unresolved = result.unresolved_names as string[] | undefined
      if (unresolved && unresolved.length > 0) {
        ElMessage.warning(`${unresolved.length} 个种子无发种记录，已跳过`)
      }

      batchPublishDialogVisible.value = false
      clearSelection()

      if (publishTrigger) {
        await router.push({
          path: '/publish-logs',
          query: {
            trigger: publishTrigger,
            scene: 'multi_site',
            ...(groupID ? { queue_group_id: groupID } : {}),
          },
        })
      }
    } else {
      ElMessage.error(result.message || '批量入队失败')
    }
  } catch (e: unknown) {
    const message = axios.isAxiosError(e)
      ? ((e.response?.data as { message?: string } | undefined)?.message || e.message)
      : e instanceof Error
        ? e.message
        : String(e)
    ElMessage.error(message)
  } finally {
    batchPublishLoading.value = false
  }
}

// 处理种子数据刷新
const handleTorrentRefresh = async () => {
  console.log('触发种子数据刷新')
  await fetchData()
}

// 查询缓存站点
const queryCachedSites = async (row: Torrent) => {
  cachedSitesLoading.value = true
  cachedSites.value = []

  try {
    const response = await axios.get(
      `/api/cached_sites?name=${encodeURIComponent(row.name)}&size=${row.size}`,
    )
    const result = response.data

    if (result.success) {
      cachedSites.value = result.cached_sites || []
      console.log('缓存站点查询结果:', cachedSites.value)
    } else {
      console.warn('查询缓存站点失败:', result.error)
    }
  } catch (error) {
    console.error('查询缓存站点时出错:', error)
  } finally {
    cachedSitesLoading.value = false
  }
}

// 删除某个已缓存站点的缓存数据：只清掉该站点在这颗种子下的上传参数缓存，
// 删除后该站点从「已缓存」落到「未缓存」，可重新抓取；其它站点缓存不受影响。
const deleteCachedSite = async (siteName: string) => {
  const row = selectedTorrentForMigration.value
  if (!row || !siteName) {
    ElMessage.error('发生内部错误：未找到选中的种子或站点信息。')
    return
  }
  if (deletingCachedSite.value) return

  try {
    await ElMessageBox.confirm(
      `确定删除站点「${siteName}」的缓存数据？删除后该站点会回到「未缓存」，可重新抓取。`,
      '删除缓存数据',
      {
        type: 'warning',
        confirmButtonText: '删除',
        cancelButtonText: '取消',
      },
    )
  } catch {
    return
  }

  deletingCachedSite.value = siteName
  try {
    const response = await axios.post('/api/data/delete_cached_site', {
      name: row.name,
      size: row.size,
      site: siteName,
    })
    const result = response.data
    if (result.success) {
      cachedSites.value = cachedSites.value.filter((name) => name !== siteName)
      ElMessage.success(result.message || `已删除站点「${siteName}」的缓存数据`)
    } else {
      ElMessage.error(result.error || '删除缓存数据失败')
    }
  } catch (error) {
    console.error('删除缓存数据时出错:', error)
    ElMessage.error('删除缓存数据失败')
  } finally {
    deletingCachedSite.value = ''
  }
}

const confirmSourceSiteAndProceed = async (sourceSite: SourceSiteOption | null) => {
  const row = selectedTorrentForMigration.value
  if (!row || !sourceSite) {
    ElMessage.error('发生内部错误：未找到选中的种子或站点信息。')
    return
  }

  const siteDetails = row.sites[sourceSite.siteName]
  const siteName = sourceSite.siteName
  const torrentId = resolveSourceTorrentId({ siteDetails })

  // 1. 检查站点数据是否存在
  if (!siteDetails) {
    ElMessage.error(`未找到站点 [${siteName}] 的数据。`)
    return
  }

  // 2. 检查站点是否有有效链接
  if (!hasLink(siteDetails, siteName) && !torrentId) {
    // 2. 如果没有链接，触发IYUU查询
    ElMessage.info(`站点 [${siteName}] 缺少详情链接，正在触发 IYUU 查询...`)
    sourceSiteQueryLoading.value[siteName] = true
    // 默认使用“当前筛选结果”的批量查询（确保包含当前种子）
    await triggerIYUUQueryForFiltered()
    // 查询完成后，无论成功与否，都结束加载状态
    sourceSiteQueryLoading.value[siteName] = false
    // 停止执行，让用户在弹窗刷新后再次点击
    return
  }

  // 3. 如果有链接，执行原有的获取ID和转种的逻辑
  if (!torrentId) {
    ElMessage.error(
      `无法从源站点 ${siteName} 的详情页链接或已缓存种子ID中提取有效的源站ID。请尝试使用 IYUU 查询更新链接。`,
    )
    return // 留在弹窗中，让用户重试或使用IYUU
  }

  const sourceSiteIdentifier =
    allSourceSitesStatus.value.find((s) => s.name === siteName)?.site || siteName.toLowerCase()
  ElMessage.success(`准备从站点 [${siteName}] 开始迁移种子...`)
  const sourceInfo: ISourceInfo = {
    name: siteName,
    site: sourceSiteIdentifier,
    torrentId,
  }
  crossSeedStore.setSourceInfo(sourceInfo)
  crossSeedStore.setTaskId(row.name + '_' + Date.now())

  sourceSelectionDialogVisible.value = false
}

const isSourceSiteSelectable = (siteName: string): boolean => {
  // 首先检查站点是否存在于当前种子中
  const existsInTorrent = !!(
    selectedTorrentForMigration.value && selectedTorrentForMigration.value.sites[siteName]
  )
  if (!existsInTorrent) {
    return false
  }

  // 然后检查站点是否已配置Cookie
  const siteStatus = allSourceSitesStatus.value.find((s) => s.name === siteName)
  if (!siteStatus || !siteStatus.has_cookie) {
    return false
  }

  // 对于杜比(hddolby)、HDtime站点，还需要检查passkey
  if (siteName === '杜比' || siteName === 'HDtime') {
    return !!siteStatus.has_passkey
  }

  return true
}

const closeCrossSeedDialog = () => {
  crossSeedStore.reset()
  // 编辑可能已保存并重算告警（修完问题时警告自动取消），关闭后刷新列表同步显示。
  fetchData()
}

// 转种弹窗是自定义遮罩层（非 el-dialog），这里补上 Esc 关闭
useEscapeClose(
  () => crossSeedDialogVisible.value,
  () => closeCrossSeedDialog(),
)

// 处理站点点击事件
const handleSiteClick = (torrentName: string, site: OtherSite) => {
  selectedTorrentName.value = torrentName
  selectedSite.value = site
  newCommentInput.value = '' // 清空输入框
  siteOperationDialogVisible.value = true
}

// 更新站点详情页链接
const updateSiteComment = async () => {
  if (!selectedTorrentName.value || !selectedSite.value) {
    ElMessage.error('缺少必要的参数')
    return
  }

  if (!newCommentInput.value || newCommentInput.value.trim() === '') {
    ElMessage.error('请输入详情页链接或ID')
    return
  }

  try {
    const response = await axios.post('/api/sites/update_comment', {
      torrent_name: selectedTorrentName.value,
      site_name: selectedSite.value.name,
      comment: newCommentInput.value.trim(),
    })

    const result = response.data

    if (result.success) {
      ElMessage.success('详情页链接已成功添加')
      siteOperationDialogVisible.value = false
      newCommentInput.value = ''
      // 重新加载数据以反映更改
      await fetchData()
    } else {
      ElMessage.error(result.error || '添加详情页链接失败')
    }
  } catch (error) {
    console.error('添加详情页链接时出错:', error)
    ElMessage.error('添加详情页链接时发生网络错误')
  }
}

// 设置站点为不存在
const setSiteNotExist = async () => {
  if (!selectedTorrentName.value || !selectedSite.value) {
    ElMessage.error('缺少必要的参数')
    return
  }

  try {
    await axios.post('/api/sites/set_not_exist', {
      torrent_name: selectedTorrentName.value,
      site_name: selectedSite.value.name,
    })

    ElMessage.success('站点状态已成功设置为不存在')
    siteOperationDialogVisible.value = false
    // 重新加载数据以反映更改
    fetchData()
  } catch (error: unknown) {
    console.error('设置站点状态时出错:', error)
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { error?: string; message?: string } | undefined)?.error ||
        (error.response?.data as { error?: string; message?: string } | undefined)?.message ||
        error.message)
      : error instanceof Error
        ? error.message
        : '设置站点状态时发生错误'
    ElMessage.error(message)
  }
}

const handleCrossSeedComplete = async () => {
  ElMessage.success('转种操作已完成！')
  crossSeedStore.reset()
  await fetchData()
}

// 处理带刷新的关闭事件（在步骤3点击关闭按钮时触发）
const handleCloseWithRefresh = async () => {
  ElMessage.success('转种操作已完成！')
  crossSeedStore.reset()
  await fetchData()
}

const getSiteDetails = (siteName: string) => {
  if (!selectedTorrentForMigration.value) return null
  const siteData = selectedTorrentForMigration.value.sites[siteName]
  if (!siteData) return null
  return { siteName, ...siteData }
}

const stopIyuuBatchPolling = () => {
  if (iyuuBatchRefreshTimer.value) {
    clearInterval(iyuuBatchRefreshTimer.value)
    iyuuBatchRefreshTimer.value = null
  }
}

const refreshIyuuBatchProgress = async () => {
  if (!iyuuBatchTaskId.value) return
  try {
    const response = await axios.get(
      `/api/iyuu_query_batch_progress?task_id=${encodeURIComponent(iyuuBatchTaskId.value)}`,
    )
    if (response.data?.success) {
      iyuuBatchTask.value = response.data.task
      if (iyuuBatchTask.value && !iyuuBatchTask.value.isRunning) {
        stopIyuuBatchPolling()
        if (!iyuuBatchNotified.value) {
          iyuuBatchNotified.value = true
          if (iyuuBatchTask.value.success) {
            ElMessage.success(iyuuBatchTask.value.message || 'IYUU批量查询已完成')
            await fetchData()

            // 如果当前还在源站点选择弹窗中，尝试刷新 store 中的种子信息
            const row = selectedTorrentForMigration.value
            if (row) {
              const updatedRow = allData.value.find(
                (t) => t.name === row.name && t.size === row.size,
              )
              if (updatedRow) {
                crossSeedStore.setParams(updatedRow)
              }
            }
          } else {
            ElMessage.error(iyuuBatchTask.value.message || 'IYUU批量查询失败')
          }
        }
      }
    } else {
      ElMessage.error(response.data?.message || '获取IYUU批量查询进度失败')
    }
  } catch (error: unknown) {
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '获取IYUU批量查询进度时发生网络错误'
    ElMessage.error(message)
  }
}

const startIyuuBatchPolling = () => {
  stopIyuuBatchPolling()
  refreshIyuuBatchProgress()
  iyuuBatchRefreshTimer.value = setInterval(async () => {
    await refreshIyuuBatchProgress()
  }, IYUU_BATCH_POLL_INTERVAL_MS)
}

const closeIyuuBatchDialog = () => {
  iyuuBatchDialogVisible.value = false
  stopIyuuBatchPolling()
}

const triggerIYUUQueryForFiltered = async () => {
  const anchorRow = selectedTorrentForMigration.value
  const total = totalTorrents.value || 0
  if (total <= 0) {
    ElMessage.warning('当前筛选条件下无可查询的种子')
    return
  }

  const planned = Math.min(total, IYUU_BATCH_MAX_GROUPS)

  try {
    await ElMessageBox.confirm(
      `将对当前筛选结果的前 ${planned} 个种子组执行 IYUU 查询（当前筛选共 ${total} 个）。继续？`,
      'IYUU 批量查询',
      {
        confirmButtonText: '开始查询',
        cancelButtonText: '取消',
        type: 'warning',
        closeOnClickModal: false,
      },
    )
  } catch {
    return
  }

  iyuuBatchQueryLoading.value = true
  try {
    // 拉取筛选结果前 200 个种子组（复用 /api/data 的筛选逻辑）
    const params = new URLSearchParams({
      page: '1',
      pageSize: planned.toString(),
      nameSearch: nameSearch.value,
      sortProp: currentSort.value.prop || 'size',
      sortOrder: currentSort.value.order || 'descending',
      ...buildFilterQueryParams(),
    })

    const listResp = await axios.get(`/api/data?${params.toString()}`)
    const listResult = listResp.data
    if (listResult.error) throw new Error(listResult.error)

    type IyuuBatchCandidate = { name: string; size: number; save_path: string }
    const listData = Array.isArray(listResult.data) ? (listResult.data as Torrent[]) : []
    const candidates = listData
      .slice(0, IYUU_BATCH_MAX_GROUPS)
      .map((t): IyuuBatchCandidate => ({
        name: t.name,
        size: t.size,
        save_path: t.save_path,
      }))
      .filter((t) => t.name && t.size)

    // 确保包含当前正在处理的种子（避免筛选结果过大时不在前 200 里）
    if (anchorRow && anchorRow.name && anchorRow.size) {
      const hasAnchor = candidates.some(
        (t) => t.name === anchorRow.name && t.size === anchorRow.size,
      )
      if (!hasAnchor) {
        const anchorItem = {
          name: anchorRow.name,
          size: anchorRow.size,
          save_path: anchorRow.save_path,
        }
        if (candidates.length >= IYUU_BATCH_MAX_GROUPS) {
          candidates.pop()
        }
        candidates.unshift(anchorItem)
      }
    }

    if (candidates.length === 0) {
      ElMessage.warning('当前筛选结果中未找到可查询的种子组')
      return
    }

    if ((listResult.total || 0) > IYUU_BATCH_MAX_GROUPS) {
      ElMessage.info(`筛选结果共 ${listResult.total} 个，本次仅查询前 ${candidates.length} 个`)
    }

    const startResp = await axios.post('/api/iyuu_query_batch', {
      torrents: candidates,
      max_groups: IYUU_BATCH_MAX_GROUPS,
      force_query: true,
    })

    const startResult = startResp.data
    if (!startResult?.success) {
      ElMessage.error(startResult?.message || '启动批量IYUU查询失败')
      return
    }

    iyuuBatchTaskId.value = startResult.task_id
    iyuuBatchTask.value = null
    iyuuBatchNotified.value = false
    iyuuBatchDialogVisible.value = true
    startIyuuBatchPolling()
  } catch (error: unknown) {
    console.error('触发筛选结果 IYUU 批量查询时出错:', error)
    const message = axios.isAxiosError(error)
      ? ((error.response?.data as { message?: string; error?: string } | undefined)?.message ||
        (error.response?.data as { error?: string } | undefined)?.error ||
        error.message)
      : error instanceof Error
        ? error.message
        : '触发IYUU批量查询失败'
    ElMessage.error(message)
  } finally {
    iyuuBatchQueryLoading.value = false
  }
}

onUnmounted(() => {
  stopIyuuBatchPolling()
  stopReseedPolling()
  if (relativeTimeTimer) {
    clearInterval(relativeTimeTimer)
    relativeTimeTimer = null
  }
  emitGlobalRefreshLoading(false)
})

const handleSizeChange = (val: number) => {
  pageSize.value = val
  currentPage.value = 1
  syncUiSettingsCache()
  fetchDataWithSpinner()
  saveUiSettings()
}
const handleCurrentChange = (val: number) => {
  currentPage.value = val
  syncUiSettingsCache()
  fetchDataWithSpinner()
}
const handleSortChange = (sort: { prop: string; order: SortOrder }) => {
  currentSort.value = sort
  currentPage.value = 1
  syncUiSettingsCache()
  fetchDataWithSpinner()
  saveUiSettings()
}

const openFilterDialog = () => {
  Object.assign(tempFilters, activeFilters)
  filterDialogVisible.value = true
  nextTick(() => {
    if (pathTreeRef.value) {
      pathTreeRef.value.setCheckedKeys(activeFilters.paths, false)
    }
  })
}
const applyFilters = async () => {
  if (pathTreeRef.value) {
    // 获取所有选中的节点，包括父节点和叶子节点
    // getCheckedKeys(false) 会返回所有选中的节点，包括半选状态的父节点
    const selectedPaths = pathTreeRef.value.getCheckedKeys(false)
    tempFilters.paths = selectedPaths as string[]
  }

  Object.assign(activeFilters, tempFilters)
  // 下载器范围不参与页面筛选，始终以顶部菜单的全局下载器为准。
  syncDownloaderScope()
  filterDialogVisible.value = false
  currentPage.value = 1
  syncUiSettingsCache()
  await fetchDataWithSpinner()
  saveUiSettings()
}

// 把「筛选弹窗」里的条件重置为无筛选状态（不含顶部独立下拉的类型/媒介/地区）。
const resetDialogFilterValues = (filters: ActiveFilters) => {
  filters.paths = []
  filters.states = []
  filters.sourceDataStatuses = []
  filters.existSiteNames = []
  filters.notExistSiteNames = []
  filters.tags = []
  filters.minSiteCount = ''
  filters.maxSiteCount = ''
  filters.lastPublishPreset = ''
  filters.lastPublishDays = ''
  filters.lastPublishFrom = ''
  filters.lastPublishTo = ''
}

// 把全部筛选条件重置为无筛选状态（弹窗条件 + 顶部下拉）。
const resetFilterValues = (filters: ActiveFilters) => {
  resetDialogFilterValues(filters)
  filters.typeFilters = []
  filters.mediumFilters = []
  filters.sourceFilters = []
}

// 清除筛选条件（弹窗内「清除筛选」）：只清弹窗里的临时条件，仍需点「确认」才生效。
const clearFilters = () => {
  // 重置临时筛选条件（顶部下拉的条件由顶部自己的清空入口负责）
  resetDialogFilterValues(tempFilters)

  // 重置站点筛选模式
  siteFilterMode.value = 'exist'

  // 重置搜索
  siteSearch.value = ''

  // 清除路径树的选中状态
  if (pathTreeRef.value) {
    pathTreeRef.value.setCheckedKeys([], false)
  }
}

// 顶部「清空筛选」：清掉全部筛选项（含顶部下拉）并立即刷新列表。
// 名称搜索是独立的搜索框，不在清空范围内。
const clearAllFilters = async () => {
  resetFilterValues(activeFilters)
  resetFilterValues(tempFilters)
  siteFilterMode.value = 'exist'
  siteSearch.value = ''
  if (pathTreeRef.value) {
    pathTreeRef.value.setCheckedKeys([], false)
  }
  currentPage.value = 1
  syncUiSettingsCache()
  await fetchDataWithSpinner()
  saveUiSettings()
  ElMessage.success('已清空全部筛选项')
}

// 清除「做种数」范围
const clearSiteCountFilter = () => {
  tempFilters.minSiteCount = ''
  tempFilters.maxSiteCount = ''
}

// 清除「最后发种时间」范围
const clearLastPublishFilter = () => {
  tempFilters.lastPublishPreset = ''
  tempFilters.lastPublishDays = ''
  tempFilters.lastPublishFrom = ''
  tempFilters.lastPublishTo = ''
}

// 清除"存在于"站点筛选
const clearExistSiteFilter = () => {
  tempFilters.existSiteNames = []
  // 如果当前是"存在于"模式，更新树的选中状态
  if (siteFilterMode.value === 'exist' && pathTreeRef.value) {
    const selectedPaths = pathTreeRef.value.getCheckedKeys(true)
    tempFilters.paths = selectedPaths as string[]
  }
}

// 清除"不存在于"站点筛选
const clearNotExistSiteFilter = () => {
  tempFilters.notExistSiteNames = []
  // 如果当前是"不存在于"模式，更新树的选中状态
  if (siteFilterMode.value === 'not-exist' && pathTreeRef.value) {
    const selectedPaths = pathTreeRef.value.getCheckedKeys(true)
    tempFilters.paths = selectedPaths as string[]
  }
}

// 清除路径筛选
const clearPathFilter = () => {
  tempFilters.paths = []
  // 清除路径树的选中状态
  if (pathTreeRef.value) {
    pathTreeRef.value.setCheckedKeys([], false)
  }
}

// 清除状态筛选
const clearStateFilter = () => {
  tempFilters.states = []
}

const clearSourceDataStatusFilter = () => {
  tempFilters.sourceDataStatuses = []
}

const clearTagFilter = () => {
  tempFilters.tags = []
}

const formatBytes = (b: number | null): string => {
  if (b == null || b <= 0) return '0 B'
  const s = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  const i = Math.floor(Math.log(b) / Math.log(1024))
  return `${(b / Math.pow(1024, i)).toFixed(2)} ${s[i]}`
}
const hasLink = (siteData?: SiteData | null, siteName?: string | null): boolean => {
  if (!siteData || !siteName) return false
  const { comment } = siteData
  return !!(
    comment &&
    (comment.startsWith('http') || (/^\d+$/.test(comment) && site_link_rules.value[siteName]))
  )
}
const getLink = (siteData?: SiteData | null, siteName?: string | null): string | null => {
  if (!siteData || !siteName) return null
  const { comment } = siteData
  if (comment.startsWith('http')) {
    // 过滤掉 &existed=1 参数
    return comment.replace(/&existed=1/g, '').replace(/\?&/, '?').replace(/\?$/, '')
  }
  const rule = site_link_rules.value[siteName]
  if (rule && /^\d+$/.test(comment)) {
    const baseUrl = rule.base_url.startsWith('http') ? rule.base_url : `https://${rule.base_url}`
    return `${baseUrl.replace(/\/$/, '')}/details.php?id=${comment}`
  }
  return null
}
/** 发布状态分组 → ElementPlus 标签类型（决定站点标签底色）。 */
const publishGroupTagType: Record<PublishStatusGroup, string> = {
  success: 'success',
  exists: 'primary',
  failed: 'danger',
  pending: 'warning',
  void: 'info',
  other: 'info',
}

/** 发布状态分组 → 标签内前缀符号，用于在色块上再叠一层形状区分（色弱也可辨）。 */
const publishGroupMark: Record<PublishStatusGroup, string> = {
  success: '✓',
  exists: '=',
  failed: '✗',
  pending: '⋯',
  void: '∅',
  other: '?',
}

/** 发布状态分组 → 中文文案（内嵌明细表用）。 */
const publishGroupLabel: Record<PublishStatusGroup, string> = {
  success: '成功',
  exists: '已存在',
  failed: '失败',
  pending: '进行中',
  void: '已作废',
  other: '未知',
}

/** 汇总徽标展示顺序：失败最需要被看到，放在最前。 */
const publishSummaryOrder: PublishStatusGroup[] = ['failed', 'pending', 'exists', 'success', 'void', 'other']

/**
 * 站点名（小写）→ 发布记录的缓存。
 * 展开行会按「全部站点 × 多次调用」查发布记录（138 站 × 4 处/站点），
 * 每次 find 线性扫 publish_sites 会造成不必要的重复计算；按行对象缓存一张映射表即可。
 * 用 WeakMap 是为了列表刷新后旧行对象自动释放，不需要手工清理。
 */
const publishRecordIndexCache = new WeakMap<Torrent, Map<string, PublishSiteStatus>>()

/**
 * 取某一行种子的指定站点发布记录。
 * 参数：row 为列表行；siteName 为站点昵称（大小写不敏感）。
 * 返回：命中的发布状态聚合，未发布过该站点时返回 undefined。
 */
const publishRecordForSite = (row: Torrent, siteName: string): PublishSiteStatus | undefined => {
  if (!row.publish_sites || row.publish_sites.length === 0) return undefined
  let index = publishRecordIndexCache.get(row)
  if (!index) {
    index = new Map<string, PublishSiteStatus>()
    for (const record of row.publish_sites) {
      const key = (record.site || '').trim().toLowerCase()
      if (key && !index.has(key)) index.set(key, record)
    }
    publishRecordIndexCache.set(row, index)
  }
  return index.get(siteName.trim().toLowerCase())
}

/**
 * 站点标签类型：有发布记录时以发布结果着色（成功/已存在/失败/进行中），
 * 否则退回原有的做种状态着色逻辑。
 * 参数：siteData 为该站点的做种数据（可能不存在）；row/siteName 用于查发布记录。
 * 返回：ElementPlus 标签类型字符串。
 */
const getTagType = (siteData?: SiteData, row?: Torrent, siteName?: string) => {
  const record = row && siteName ? publishRecordForSite(row, siteName) : undefined
  if (record) return publishGroupTagType[record.group] || 'info'
  if (!siteData) return 'info'
  if (siteData.state === '未做种') {
    return 'danger'
  } else if (siteData.state === '不存在') {
    return 'info'
  } else if (siteData.comment) {
    return 'success'
  } else if (siteData.state === '做种中') {
    return 'primary'
  } else return 'info'
}

/** 取发布状态标签内展示的前缀符号。 */
const publishMarkOf = (record: PublishSiteStatus) => publishGroupMark[record.group] || '?'

/** 取发布状态的中文文案。 */
const publishStatusLabel = (record: PublishSiteStatus) => {
  const base = publishGroupLabel[record.group] || record.status || '未知'
  // 精确状态与分组名不同时（如 pre_check_limit 属「失败」组），把原始状态补在括号里便于排查。
  const rawStatus = (record.status || '').trim()
  if (!rawStatus || record.group === 'other') return base
  const sameAsGroup =
    (record.group === 'success' && (rawStatus === 'success' || rawStatus === 'edited')) ||
    (record.group === 'exists' && rawStatus === 'exists') ||
    (record.group === 'failed' && rawStatus === 'failed') ||
    (record.group === 'pending' && rawStatus === 'queued') ||
    (record.group === 'void' && rawStatus === 'invalidated')
  return sameAsGroup ? base : `${base}（${rawStatus}）`
}

/**
 * 站点标签的悬浮提示：有发布记录时展示发布结果、次数、时间与失败原因。
 * 参数：row 为列表行；siteName 为站点昵称。
 * 返回：提示文本，无发布记录时返回空串（不显示提示）。
 */
const siteTagTooltip = (row: Torrent, siteName: string): string => {
  const record = publishRecordForSite(row, siteName)
  if (!record) return ''
  const parts = [`${siteName}：${publishStatusLabel(record)}`]
  if (record.count > 1) parts.push(`共发布 ${record.count} 次`)
  if (record.last_at) parts.push(`最后发布 ${record.last_at}`)
  if (record.reason) parts.push(`原因：${record.reason}`)
  return parts.join('｜')
}

/** 判断该行是否存在任何发布记录。 */
const hasPublishRecords = (row: Torrent) => Boolean(row.publish_sites && row.publish_sites.length)

// 展开行里的「发布记录」明细默认折叠：站点多时一口气铺开会把列表撑得很长，
// 想看再点标题展开。按种子 unique_id 记住状态，收起/展开不会因为重渲染丢失。
const expandedPublishDetails = ref<Set<string>>(new Set())
const publishDetailKey = (row: Torrent) => String(row.unique_id ?? `${row.name}__${row.size}`)
const isPublishDetailExpanded = (row: Torrent) => expandedPublishDetails.value.has(publishDetailKey(row))
const togglePublishDetail = (row: Torrent) => {
  const key = publishDetailKey(row)
  const next = new Set(expandedPublishDetails.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedPublishDetails.value = next
}

// 删除「站点连接」= 清掉该站点在这颗种子下的详情链接地址（torrents.details）。
// 只对「绿色」标签开放：绿色代表该站点已发布成功/有详情链接，才有链接可删；
// 做种记录、发种记录与下载器任务都不动，因此删除后站点仍留在列表里（标签变蓝/无链接）。
const removingSiteLinkKey = ref('')
const siteLinkKey = (row: Torrent, siteName: string) => `${row.name}__${row.size}__${siteName}`

/**
 * 该站点是否允许删除链接。
 * 参数：row 为列表行；siteName 为站点昵称。
 * 返回：有做种记录、有详情链接且标签为绿色（ElementPlus success）时为 true。
 */
const canRemoveSiteLink = (row: Torrent, siteName: string): boolean => {
  const siteData = row.sites?.[siteName]
  if (!siteData) return false
  if (!hasLink(siteData, siteName)) return false
  return getTagType(siteData, row, siteName) === 'success'
}

/**
 * 二次确认后删除站点连接。
 * 参数：row 为列表行；siteName 为站点昵称。
 * 返回：无（内部处理提示与刷新）。
 */
const confirmRemoveSiteLink = async (row: Torrent, siteName: string) => {
  if (removingSiteLinkKey.value) return
  try {
    await ElMessageBox.confirm(
      `是否确认删除站点连接？将清除「${row.name}」在站点「${siteName}」的详情链接地址；做种记录、发种记录与下载器任务都不受影响。`,
      '删除站点连接',
      {
        type: 'warning',
        confirmButtonText: '确认删除',
        cancelButtonText: '取消',
      },
    )
  } catch {
    return
  }

  const key = siteLinkKey(row, siteName)
  removingSiteLinkKey.value = key
  try {
    const response = await axios.post('/api/data/delete_site_link', {
      name: row.name,
      size: row.size,
      site: siteName,
    })
    const result = response.data
    if (result?.success) {
      ElMessage.success(result.message || `已删除站点「${siteName}」的链接地址`)
      await fetchData()
    } else {
      ElMessage.error(result?.error || '删除站点连接失败')
    }
  } catch (error) {
    console.error('删除站点连接失败:', error)
    ElMessage.error('删除站点连接失败')
  } finally {
    removingSiteLinkKey.value = ''
  }
}

/**
 * 生成列表「发布」列的汇总徽标（按失败优先顺序）。
 * 参数：row 为列表行。
 * 返回：{ group, icon, count, tip } 数组，无记录时返回空数组。
 */
const publishSummaryBadges = (row: Torrent) => {
  const summary = row.publish_summary
  if (!summary) return []
  const badges: { group: PublishStatusGroup; icon: string; count: number; tip: string }[] = []
  for (const group of publishSummaryOrder) {
    const count = summary[group] || 0
    if (count <= 0) continue
    badges.push({
      group,
      icon: publishGroupMark[group] || '?',
      count,
      tip: `${publishGroupLabel[group] || group}：${count} 个站点`,
    })
  }
  return badges
}

const getDownloaderName = (downloaderId: string | null) => {
  if (!downloaderId) return '未知下载器'
  const downloader = allDownloadersList.value.find((d) => d.id === downloaderId)
  return downloader ? downloader.name : '未知下载器'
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

type DownloaderTagStyle = Record<string, string>

const getDownloaderTagStyle = (downloaderId: string | null): DownloaderTagStyle => {
  if (!downloaderId) return {} as DownloaderTagStyle
  const downloader = allDownloadersList.value.find((d) => d.id === downloaderId)
  const configured = typeof downloader?.color === 'string' ? downloader.color.trim() : ''
  const color = configured || deriveDownloaderColor(downloaderId)
  if (!color) return {} as DownloaderTagStyle
  return {
    '--el-tag-bg-color': color,
    '--el-tag-border-color': color,
    '--el-tag-text-color': '#ffffff',
  }
}

const getDownloaderTagType = (downloaderId: string | null) => {
  if (!downloaderId) return 'info'
  return 'info'
}

const sortedDownloaderIds = (downloaderIds: string[]) => {
  // Create a copy of the array to avoid modifying the original
  const sortedIds = [...downloaderIds]

  // Sort by downloader name for consistent ordering
  return sortedIds.sort((a, b) => {
    const nameA = getDownloaderName(a)
    const nameB = getDownloaderName(b)
    return nameA.localeCompare(nameB, 'zh-CN')
  })
}

const shortenPath = (path: string, maxLength: number = 50) => {
  if (!path || path.length <= maxLength) {
    return path
  }

  // 对于路径，我们尝试保留开头和结尾的部分
  const halfLength = Math.floor((maxLength - 3) / 2)

  // 确保我们不会在路径分隔符中间截断
  let start = path.substring(0, halfLength)
  let end = path.substring(path.length - halfLength)

  // 如果可能的话，尝试在路径分隔符处截断
  const lastSeparatorInStart = start.lastIndexOf('/')
  const firstSeparatorInEnd = end.indexOf('/')

  if (lastSeparatorInStart > 0 && firstSeparatorInEnd >= 0) {
    start = start.substring(0, lastSeparatorInStart)
    end = end.substring(firstSeparatorInEnd + 1)
  }

  return `${start}...${end}`
}

// 根据站点配置返回标签类型
const getSiteTagType = (site: SiteStatus) => {
  // 检查站点是否存在于当前种子中
  const existsInTorrent = !!(
    selectedTorrentForMigration.value && selectedTorrentForMigration.value.sites[site.name]
  )

  // 如果站点不存在于当前种子中，显示为灰色
  if (!existsInTorrent) {
    return 'info'
  }

  // 获取站点数据以检查是否有comment
  const siteData = selectedTorrentForMigration.value!.sites[site.name]

  // 如果站点未配置Cookie，显示为红色错误样式
  if (!site.has_cookie || (site.name === '杜比' && !site.has_passkey)) {
    return 'error'
  }

  // 如果站点存在于种子中且已配置Cookie且有comment，显示为绿色（可点击）
  if (site.has_cookie && siteData.comment) {
    return 'success'
  }

  // 如果站点存在于种子中但没有comment，显示为蓝色（不可点击，可尝试IYUU）
  return 'primary'
}

const getDisplayState = (row: Torrent) => {
  if (row.state === '做种中' && row.progress < 100) {
    return '部分做种'
  }
  return row.state
}

const getStateTagType = (state: string, row?: Torrent) => {
  if (row && row.state === '做种中' && row.progress < 100) return 'warning'
  if (state.includes('下载')) return 'primary'
  if (state.includes('做种')) return 'success'
  if (state.includes('暂停')) return 'warning'
  if (state.includes('错误') || state.includes('丢失')) return 'danger'
  return 'info'
}

const handleRowClick = (row: Torrent) => tableRef.value?.toggleRowExpansion(row)
const getSourceDataStatus = (row: Torrent): SourceDataStatus => {
  if (row.source_data_status === 'reviewed' || row.source_data_status === 'unreviewed') {
    return row.source_data_status
  }
  return 'missing'
}

const getSourceDataStatusClass = (row: Torrent) =>
  `source-data-status-${getSourceDataStatus(row)}`

const getSourceDataStatusLabel = (row: Torrent) => {
  const status = getSourceDataStatus(row)
  return sourceDataStatusOptions.find((item) => item.value === status)?.label || '未获取'
}

onMounted(async () => {
  relativeTimeTimer = setInterval(() => {
    relativeTimeNow.value = Date.now()
  }, 60_000)

  // 标记正在初始化，防止 watch 触发额外请求
  isInitializing.value = true
  loading.value = true

  // 剧集坐标筛选先落位：后面的 fetchDataWithoutLoadingControl 会把它带进查询参数。
  applySeriesFilterFromRoute()

  try {
    const isFirstVisit = !torrentsViewState.hasInitializedOnce
    await loadUiSettings(isFirstVisit)
    // 下载器范围只由顶部菜单决定：无论顶部是“全部”还是某个下载器，都覆盖页面保存的旧筛选值。
    await loadGlobalDownloaderSelection()
    syncDownloaderScope()
    await Promise.all([fetchDownloadersList(false), fetchAllSitesStatus(false)])
    // 页面进入和普通查询只读数据库，不触发下载器同步。
    await fetchDataWithoutLoadingControl()
    void fetchSyncMeta()
    if (isFirstVisit) torrentsViewState.setInitialized()
  } finally {
    loading.value = false
    isInitializing.value = false
  }

  // 只将下载器同步方法注册给 App 顶部全局刷新按钮。
  emits('ready', syncDownloadersAndReload)

  // 检查开发环境
  checkDevEnv()

})

const checkDevEnv = () => {
  isDevEnv.value = import.meta.env.DEV
}

// loadGlobalDownloaderSelection 读取顶部全局下载器选择（首次请求服务端，之后走内存缓存）。
// 参数/返回：无参数；返回选中下载器 ID，读取失败时返回空字符串。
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

// 下载器范围的唯一来源：顶部菜单的全局下载器选择。
// 参数/返回：无参数；返回 [选中的下载器 ID]，顶部为“全部下载器”时返回空数组。
const resolveDownloaderScope = (): string[] => {
  const id = (globalDownloader.selectedDownloaderId || '').trim()
  return id ? [id] : []
}

// 把顶部下载器选择写入生效筛选与临时筛选。
// 页面内已移除下载器筛选入口，这里同时覆盖两者，避免历史 UI 设置里的旧值残留。
const syncDownloaderScope = () => {
  const scope = resolveDownloaderScope()
  activeFilters.downloaderIds = [...scope]
  tempFilters.downloaderIds = [...scope]
}

// sameIdList 比较两个下载器 ID 列表内容是否一致（忽略顺序与重复）。
const sameIdList = (left: string[], right: string[]) => {
  const normalizedLeft = Array.from(new Set(left.map((item) => (item || '').trim()).filter(Boolean))).sort()
  const normalizedRight = Array.from(
    new Set(right.map((item) => (item || '').trim()).filter(Boolean)),
  ).sort()
  if (normalizedLeft.length !== normalizedRight.length) return false
  return normalizedLeft.every((item, index) => item === normalizedRight[index])
}

// 顶部下载器切换即生效：以顶部选择为准重算下载器范围并重新查询。
watch(
  () => globalDownloader.selectedDownloaderId,
  (id) => {
    // 初始化阶段由 onMounted 统一处理，避免重复请求。
    if (isInitializing.value) return
    const nextId = (id || '').trim()
    const expected = nextId ? [nextId] : []
    if (sameIdList(activeFilters.downloaderIds, expected)) return
    syncDownloaderScope()
    currentPage.value = 1
    fetchDataWithSpinner()
    // 头部「最近获取下载器数据」跟随选中下载器，切换后重新读一次快照。
    void fetchSyncMeta()
    saveUiSettings()
  },
)

watch(nameSearch, () => {
  // 在初始化期间跳过，避免 loadUiSettings 修改 nameSearch 时触发
  if (isInitializing.value) return
  currentPage.value = 1
  syncUiSettingsCache()
  fetchDataWithSpinner()
  saveUiSettings()
})

watch(visibleColumns, () => {
  if (isInitializing.value) return
  syncUiSettingsCache()
  saveUiSettings()
})
// 移除旧的监听器，现在不需要根据siteExistence值清空siteNames
</script>

<style scoped>
.torrents-view {
  height: 100%;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  min-width: 0;
}

/* 表格和分页器样式已移至 glass-morphism.scss */

.first-seen-cell {
  font-size: 12px;
  line-height: 1.3;
  white-space: nowrap;
  color: var(--el-text-color-regular);
}

.publish-at-cell {
  cursor: pointer;
  transition: background-color 0.2s;
  white-space: nowrap;
  font-size: 12px;
  line-height: 1.3;
  text-align: center;
  padding: 4px;
}

.publish-at-cell:hover {
  background-color: #f0f7ff;
  color: #409eff;
}

.publish-at-edit {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
}

.clickable-cell {
  cursor: pointer;
}

.batch-action-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 15px;
  background-color: #f0f9eb;
  border: 1px solid #e1f3d8;
  border-radius: 4px;
  margin: 8px 0;
  font-size: 14px;
  color: #67c23a;
}

.batch-publish-card {
  width: 520px;
  max-width: 90vw;
  max-height: 70vh;
  display: flex;
  flex-direction: column;
}

.batch-publish-header-info {
  display: flex;
  align-items: center;
  gap: 10px;
}

.batch-publish-title {
  font-weight: 600;
  font-size: 15px;
}

.batch-publish-body {
  padding: 4px 0;
  overflow-y: auto;
}

.batch-publish-hint {
  font-size: 13px;
  color: #909399;
  margin-bottom: 10px;
}

.batch-site-search {
  margin-bottom: 12px;
}

.batch-site-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(130px, 1fr));
  gap: 10px;
  max-height: 320px;
  overflow-y: auto;
  padding: 2px;
}

.batch-site-card {
  position: relative;
  border: 1px solid #dcdfe6;
  border-radius: 8px;
  padding: 12px 10px;
  background: #fafbfc;
  text-align: center;
  cursor: pointer;
  transition: all 0.2s ease;
  user-select: none;
}

.batch-site-card:hover {
  border-color: #409eff;
  background: #ecf5ff;
  transform: translateY(-1px);
  box-shadow: 0 2px 8px rgba(64, 158, 255, 0.15);
}

.batch-site-card--active {
  border-color: #409eff;
  background: #ecf5ff;
  box-shadow: 0 0 0 2px rgba(64, 158, 255, 0.25);
}

.batch-site-name {
  font-size: 13px;
  font-weight: 500;
  color: #303133;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  display: block;
}

.batch-site-check {
  position: absolute;
  top: 4px;
  right: 6px;
  font-size: 12px;
  color: #409eff;
  font-weight: 700;
}

.batch-site-empty {
  grid-column: 1 / -1;
  text-align: center;
  color: #c0c4cc;
  padding: 24px 0;
  font-size: 13px;
}

.batch-publish-footer {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  padding-top: 12px;
  border-top: 1px solid #ebeef5;
  margin-top: 12px;
}

.disabled-site {
  opacity: 0.5;
  text-decoration: line-through;
}

.disabled-site :deep(.el-checkbox__input.is-disabled) {
  opacity: 0.5;
}

.compact-radio-button :deep(.el-radio-button__inner) {
  font-size: 14px;
  padding: 8px 20px;
  border-radius: 0;
}

.compact-radio-button:first-child :deep(.el-radio-button__inner) {
  border-top-left-radius: 4px;
  border-bottom-left-radius: 4px;
}

.compact-radio-button:last-child :deep(.el-radio-button__inner) {
  border-top-right-radius: 4px;
  border-bottom-right-radius: 4px;
  margin-left: -1px;
}

:deep(.el-table__body .cell) {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

:deep(.el-table__header .cell) {
  display: flex;
  align-items: center;
  justify-content: center;
}

.name-header-container {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 15px;
  flex-wrap: nowrap;
  min-width: max-content;
}

.name-header-title,
.filter-trigger {
  flex: 0 0 auto;
  white-space: nowrap;
}

.name-header-container .search-input {
  width: calc(30vw - 300px);
  margin: 0 15px;
  flex: 0 0 auto;
}

.name-header-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  flex: 0 0 auto;
  white-space: nowrap;
}

.expand-content {
  padding: 10px 20px;
  background-color: #fafcff;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(90px, 1fr));
  gap: 5px;
}

.expand-content :deep(.el-tag) {
  height: 35px;
  width: 100%;
  white-space: normal;
  text-align: center;
  display: inline-flex;
  justify-content: center;
  align-items: center;
  line-height: 1.2;
  padding: 0;
  position: relative;
}

/* 站点标签右上角的「删除站点连接」×：只对绿色（已发布/有链接）站点出现。 */
.site-link-remove {
  position: absolute;
  top: 2px;
  right: 2px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  font-size: 11px;
  line-height: 1;
  color: #fff;
  background: rgba(0, 0, 0, 0.45);
  opacity: 0.55;
  cursor: pointer;
  transition: opacity 0.15s ease, background-color 0.15s ease;
}

.site-link-remove:hover {
  opacity: 1;
  background: var(--el-color-danger);
}

.site-link-remove.is-busy {
  opacity: 0.4;
  cursor: progress;
}

/* 站点标签内的「发布状态前缀符号」：色块本身已按状态着色，符号再叠一层形状区分。 */
.site-tag-label {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.publish-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 13px;
  height: 13px;
  border-radius: 50%;
  font-size: 10px;
  font-weight: 700;
  line-height: 1;
  margin-right: 2px;
  background: rgba(255, 255, 255, 0.9);
}

.publish-mark--success {
  color: #3a9e4a;
}

.publish-mark--exists {
  color: #2f6fd0;
}

.publish-mark--failed {
  color: #d9363e;
}

.publish-mark--pending {
  color: #c78012;
}

.publish-mark--void,
.publish-mark--other {
  color: #8a8f99;
}

/* 列表「发布」列：各状态计数徽标。 */
.publish-header-title {
  display: inline-block;
  cursor: help;
}

.publish-summary-cell {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 4px;
}

.publish-badge {
  display: inline-flex;
  align-items: center;
  gap: 1px;
  padding: 0 5px;
  height: 18px;
  border-radius: 9px;
  font-size: 12px;
  font-weight: 600;
  line-height: 1;
  border: 1px solid transparent;
}

.publish-badge__icon {
  font-size: 10px;
  font-weight: 700;
}

.publish-badge--success {
  color: #2f8f43;
  background: #eaf7ec;
  border-color: #bfe3c6;
}

.publish-badge--exists {
  color: #2f6fd0;
  background: #eaf1fc;
  border-color: #c2d6f5;
}

.publish-badge--failed {
  color: #d9363e;
  background: #fdecec;
  border-color: #f5c2c4;
}

.publish-badge--pending {
  color: #b8790f;
  background: #fdf5e6;
  border-color: #f0d9a8;
}

.publish-badge--void,
.publish-badge--other {
  color: #7a7f88;
  background: #f2f3f5;
  border-color: #dcdfe6;
}

.publish-summary-empty {
  color: #b1b5bd;
}

/* 展开行内嵌的发布记录明细表 */
.publish-detail {
  padding: 8px 20px 12px;
  background-color: #fafcff;
  border-top: 1px dashed #e4e8ef;
}

.publish-detail__header {
  display: flex;
  align-items: center;
  gap: 10px;
  cursor: pointer;
  user-select: none;
  padding: 2px 0;
  border-radius: 4px;
  outline: none;
}

.publish-detail__header:hover .publish-detail__title,
.publish-detail__header:focus-visible .publish-detail__title {
  color: #2f6fd0;
}

.publish-detail__arrow {
  font-size: 12px;
  color: #909399;
  transition: transform 0.2s ease;
}

.publish-detail__header.is-expanded .publish-detail__arrow {
  transform: rotate(180deg);
}

.publish-detail__toggle-text {
  font-size: 12px;
  color: #2f6fd0;
}

.publish-detail__title {
  font-size: 13px;
  font-weight: 600;
  color: #3d4450;
}

.publish-detail__hint {
  font-size: 12px;
  color: #909399;
}

.publish-detail__table {
  background: #fff;
  margin-top: 8px;
}

.publish-status-text {
  font-weight: 600;
}

.publish-status-text--success {
  color: #2f8f43;
}

.publish-status-text--exists {
  color: #2f6fd0;
}

.publish-status-text--failed {
  color: #d9363e;
}

.publish-status-text--pending {
  color: #b8790f;
}

.publish-status-text--void,
.publish-status-text--other {
  color: #7a7f88;
}

.publish-reason {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
  color: #4a5058;
}

.publish-reason--empty {
  color: #b1b5bd;
}

.el-table__row,
.el-table .sortable-header .cell {
  cursor: pointer;
}

:deep(.el-table__expand-icon) {
  display: none;
}

.torrents-view :deep(.el-table__header-wrapper),
.torrents-view :deep(.el-table__body-wrapper) {
  overflow-x: auto;
}

.page-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
  flex-wrap: wrap;
}

/* 顶部工具栏分页：比底部更紧凑，避免挤压表格高度 */
.sync-meta-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 14px;
  margin: -4px 0 8px;
  font-size: 12px;
  color: #6b7280;
}

/* 剧集坐标筛选条：只在从「合集覆盖」提示跳转过来时出现 */
.series-filter-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 10px;
  margin: -4px 0 8px;
  font-size: 12px;
}

.series-filter-label {
  color: #6b7280;
}

.series-filter-hint {
  color: #9ca3af;
}

.sync-meta-time {
  color: #303133;
  font-weight: 600;
}

.sync-meta-space {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.sync-meta-name {
  color: #606266;
}

.sync-meta-space b {
  font-weight: 600;
  color: #303133;
}

.sync-meta-space b.space-warning {
  color: #e6a23c;
}

.top-pagination {
  padding: 4px 8px;
  margin-bottom: 8px;
  flex: 0 0 auto;
}

:deep(.expanded-row > td) {
  background-color: #ecf5ff !important;
}

.torrent-name-cell {
  white-space: normal;
}

.source-data-status-missing {
  color: #8f6436;
}

.source-data-status-unreviewed {
  color: #00a2e8;
}

.source-data-status-reviewed {
  color: #22b14c;
}

.filter-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background-color: rgba(0, 0, 0, 0.5);
  display: flex;
  justify-content: center;
  align-items: center;
  z-index: 2000;
}

.filter-card {
  width: 800px;
  max-width: 95vw;
  max-height: 90vh;
  display: flex;
  flex-direction: column;
}

.filter-card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}

:deep(.filter-card .el-card__body) {
  padding: 0;
  flex: 1;
  overflow-y: auto;
}

:deep(.el-card__header) {
  padding: 5px 10px;
}

:deep(.el-divider--horizontal) {
  margin: 18px 0;
}

.filter-card-body {
  overflow-y: auto;
  padding: 10px 15px;
}

.filter-card-footer {
  padding: 5px 10px;
  border-top: 1px solid var(--el-border-color-lighter);
  display: flex;
  justify-content: flex-end;
}

.filter-card .el-checkbox-group,
.filter-card .el-radio-group {
  display: flex;
  flex-wrap: wrap;
  gap: 5px 0;
}

.filter-card .el-checkbox,
.filter-card .el-radio {
  margin-right: 15px !important;
}

.path-tree-container {
  max-height: 200px;
  overflow-y: auto;
  border: 1px solid #dcdfe6;
  border-radius: 4px;
  padding: 5px;
}

:deep(.path-tree-node .el-tree-node__content) {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.site-filter-container {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
}

.site-checkbox-container {
  width: 100%;
  height: 160px;
  /* 固定高度，避免筛选结果变少时区域高度跳变 */
  overflow-y: auto;
  border: 1px solid #dcdfe6;
  border-radius: 4px;
  padding: 10px;
  margin-top: 10px;
  box-sizing: border-box;
}

:deep(.site-checkbox-container .el-checkbox-group) {
  display: grid;
  grid-template-columns: repeat(6, 1fr);
  gap: 8px;
}

:deep(.site-checkbox-container .el-checkbox) {
  margin-right: 0 !important;
}

/* 列表「标签」列：多个标签换行平铺，居中显示 */
.tags-cell {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  align-items: center;
  gap: 4px;
  width: 100%;
}

.tags-cell-empty {
  color: #c0c4cc;
}

/* 列表「警告」列：发布前提醒告警数量标签 + 悬停明细 */
.warning-cell {
  display: flex;
  justify-content: center;
  align-items: center;
  height: 100%;
}

.warning-tag {
  cursor: default;
}

.warning-empty {
  color: #909399;
}

.row-warning-tooltip {
  max-width: 420px;
  line-height: 1.6;
  white-space: normal;
}

.row-warning-tooltip__item + .row-warning-tooltip__item {
  margin-top: 4px;
}

/* 筛选弹窗的「标签」候选区：标签可能很多，固定高度内部滚动，避免弹窗被撑高 */
.tag-checkbox-container {
  max-height: 140px;
  overflow-y: auto;
  border: 1px solid #dcdfe6;
  border-radius: 4px;
  padding: 8px 10px;
  box-sizing: border-box;
}

.tag-empty-hint {
  font-size: 13px;
  color: #909399;
}

/* 筛选弹窗的「做种数 / 最后发种时间」范围行 */
.range-filter-row {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.range-filter-inputs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.range-number-input {
  width: 110px;
}

.range-filter-separator {
  color: #909399;
}

.range-filter-hint {
  font-size: 12px;
  color: #909399;
}

.range-filter-clear {
  display: flex;
  align-items: center;
}

.last-publish-preset {
  width: 160px;
}

.last-publish-days {
  width: 100px;
}

.last-publish-range {
  width: 280px;
}

/* 分页器样式已移至 glass-morphism.css */

.source-site-selection-body {
  padding: 5px 20px 20px 20px;
}

.source-site-tip {
  font-size: 13px;
  color: #909399;
  margin-bottom: 15px;
  text-align: center;
}

.site-list-box {
  border: 1px solid #dcdfe6;
  border-radius: 6px;
  padding: 16px;
  background-color: #fafafa;
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-content: flex-start;
}

.site-list-box .site-tag {
  font-size: 14px;
  height: 28px;
  line-height: 26px;
  opacity: 0.5;
}

.site-list-box .site-tag.is-selectable {
  cursor: pointer;
  opacity: 1;
}

.site-list-box .site-tag.is-selectable:hover {
  filter: brightness(1.1);
}

/* 已缓存站点：右上角悬浮删除图标，点击清掉该站点在这颗种子下的缓存数据 */
.cached-site-item {
  position: relative;
  display: inline-flex;
}

.cached-site-delete {
  position: absolute;
  top: -6px;
  right: -6px;
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background-color: #f56c6c;
  color: #fff;
  font-size: 10px;
  cursor: pointer;
  opacity: 0.8;
  z-index: 1;
  box-shadow: 0 0 0 1px #fff;
  transition:
    opacity 0.2s,
    transform 0.2s;
}

.cached-site-delete:hover {
  opacity: 1;
  transform: scale(1.15);
}

.cached-site-delete.is-busy {
  opacity: 0.4;
  cursor: not-allowed;
}

/* 站点操作弹窗样式 */
.site-operation-body {
  padding: 20px;
}

.site-operation-body p {
  margin: 10px 0;
}

.torrent-name-container {
  margin: 10px 0;
}

.torrent-name-container .label {
  font-weight: bold;
  margin-bottom: 5px;
}

.torrent-name {
  word-wrap: break-word;
  word-break: break-all;
  white-space: normal;
  max-height: 100px;
  overflow-y: auto;
  padding: 5px;
  background-color: #f5f7fa;
  border-radius: 4px;
}

.site-operation-link {
  margin: 15px 0;
}

.site-operation-link .label {
  font-weight: bold;
  margin-bottom: 5px;
}

.site-operation-link :deep(.el-link) {
  word-wrap: break-word;
  word-break: break-all;
  white-space: normal;
}

.site-operation-input {
  margin: 15px 0;
}

.site-operation-input .label {
  font-weight: bold;
  margin-bottom: 8px;
}

.site-operation-input .input-hint {
  font-size: 12px;
  color: #909399;
  margin-top: 5px;
  line-height: 1.4;
}

.site-operation-buttons {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 20px;
}

/* 更改保存位置弹窗 */
.change-location-body {
  padding: 20px;
}

.change-location-body p {
  margin: 10px 0;
}

.change-location-body .label {
  font-weight: bold;
}

.change-location-body .input-hint {
  font-size: 12px;
  color: #909399;
  margin-top: 5px;
  line-height: 1.4;
}

.location-path-select {
  width: 100%;
}

/* 顶部「媒介 / 类型 / 地区」筛选下拉 */
.standard-filter-group {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 0 0 auto;
}

.standard-filter-select {
  width: 150px;
}

/* 转种弹窗样式 */
.modal-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background-color: rgba(0, 0, 0, 0.5);
  display: flex;
  justify-content: center;
  align-items: center;
  z-index: 2000;
}

.batch-fetch-main-card {
  width: 95vw;
  max-width: 1400px;
  height: 85vh;
  max-height: 900px;
  display: flex;
  flex-direction: column;
}

:deep(.batch-fetch-main-card .el-card__body) {
  padding: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.batch-fetch-main-content {
  flex: 1;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.cross-seed-card {
  width: 90vw;
  max-width: 1200px;
  height: 90vh;
  display: flex;
  flex-direction: column;
  position: relative; /* 添加相对定位，作为 LogProgress 的定位上下文 */
}

:deep(.cross-seed-card.el-card) {
  background-color: #ffffff !important;
  backdrop-filter: none !important;
  -webkit-backdrop-filter: none !important;
}

:deep(.cross-seed-card .el-card__header) {
  background-color: #ffffff !important;
  border-bottom: 1px solid #e4e7ed;
}

:deep(.cross-seed-card .el-card__body) {
  padding: 10px;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.modal-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}

.cross-seed-content {
  flex: 1;
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

@media (max-width: 768px) {
  .name-header-container {
    gap: 8px;
  }

  .name-header-container .search-input {
    width: max(120px, calc(100vw - 270px));
    margin: 0 8px;
  }

  .filter-card {
    width: calc(100vw - 20px);
    max-width: calc(100vw - 20px);
  }

  :deep(.site-checkbox-container .el-checkbox-group) {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .site-list-box {
    padding: 10px;
  }

  .site-operation-body {
    padding: 12px;
  }

  .site-operation-buttons {
    justify-content: flex-start;
    flex-wrap: wrap;
  }

  .cross-seed-card {
    width: calc(100vw - 12px);
    max-width: calc(100vw - 12px);
    height: calc(100vh - 20px);
  }
}
</style>
