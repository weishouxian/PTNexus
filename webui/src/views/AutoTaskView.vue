<template>
  <div class="auto-task-view">
    <div class="page-header glass-card glass-rounded">
      <div class="header-main">
        <div class="header-title">
          <h2 class="page-title">自动领取任务</h2>
          <!-- 今日任务执行情况：需执行 / 成功 / 失败 / 待执行 + 下一个执行时间 -->
          <div class="today-summary">
            <span class="today-label">今日任务执行情况</span>
            <span class="today-stat">
              需执行 <b>{{ taskSummary?.total ?? 0 }}</b>
            </span>
            <span class="today-stat is-ok">
              成功 <b>{{ taskSummary?.success ?? 0 }}</b>
            </span>
            <el-tooltip placement="bottom" :disabled="!taskSummary?.failed_tasks?.length">
              <template #content>
                <div
                  v-for="item in taskSummary?.failed_tasks || []"
                  :key="`${item.site_code}-${item.task_id}`"
                  class="tip-line"
                >
                  {{ item.nickname }} · {{ item.task_name }}：{{ item.message }}
                </div>
              </template>
              <span class="today-stat is-fail">
                失败 <b>{{ taskSummary?.failed ?? 0 }}</b>
              </span>
            </el-tooltip>
            <el-tooltip placement="bottom" :disabled="!taskSummary?.pending_tasks?.length">
              <template #content>
                <div
                  v-for="item in taskSummary?.pending_tasks || []"
                  :key="`${item.site_code}-${item.task_id}`"
                  class="tip-line"
                >
                  {{ item.nickname }} · {{ item.task_name }}：{{ item.next_run_at || '未排期' }}
                </div>
              </template>
              <span class="today-stat is-pending">
                待执行 <b>{{ taskSummary?.pending ?? 0 }}</b>
              </span>
            </el-tooltip>
            <el-tooltip
              v-if="taskSummary?.next_run_at"
              placement="bottom"
              :content="`下一个任务执行时间：${taskSummary.next_run_at}`"
            >
              <span class="today-stat is-next">
                下一任务 <b>{{ taskSummary.next_run_label }}</b>
              </span>
            </el-tooltip>
            <span
              v-else-if="(taskSummary?.total ?? 0) > 0"
              class="today-stat is-muted"
              >今日任务已全部跑完</span
            >
            <span v-else class="today-empty">
              还没有需要执行的任务：到「站点任务」里挑任务设计划
            </span>
          </div>
        </div>
        <div class="header-actions">
          <span class="header-stat">
            有任务 <b>{{ taskSiteCount }}</b> 站 · 已设计划 <b>{{ plans.length }}</b> 个
          </span>
          <el-button :icon="Refresh" :loading="refreshing" @click="reloadAll">刷新</el-button>
        </div>
      </div>
    </div>

    <el-tabs v-model="activeTab" class="task-tabs" @tab-change="onTabChange">
      <!-- ───────────── 站点任务 ───────────── -->
      <el-tab-pane label="站点任务" name="sites">
        <div class="tab-pane-body">
          <div class="tab-toolbar glass-card glass-rounded">
            <div class="toolbar-left">
              <MobileFilterCollapse>
              <el-input
                v-model="siteKeyword"
                size="small"
                clearable
                placeholder="筛选站点"
                class="search-input"
              />
              <el-switch v-model="showAllSites" size="small" active-text="显示全部站点" />
              </MobileFilterCollapse>
              <span v-if="SIGNIN_TAB_ENABLED" class="form-hint inline">
                签到已独立成「签到」页签：批量签到与每日计划都在那里设置
              </span>
            </div>
          </div>

          <div class="table-card glass-card glass-rounded">
            <div class="card-head">
              <div class="card-head-left">
                <span class="card-title">站点任务</span>
                <span class="card-hint">
                  有任务 {{ taskSiteCount }} 站 / 共 {{ sites.length }} 站 · 正在执行
                  {{ runningCount }}
                </span>
              </div>
            </div>

            <div class="table-body">
              <el-table
                v-if="!isMobile"
                v-loading="loadingSites"
                :data="filteredSites"
                row-key="site_code"
                border
                height="100%"
                size="small"
              >
                <template #empty>
                  <el-empty description="当前没有站点抓到任务">
                    <el-button
                      size="small"
                      type="primary"
                      :loading="runningAll"
                      @click="runAllSites"
                      >抓取全部站点</el-button
                    >
                    <p class="empty-hint">
                      还没有任务快照时列表是空的；抓取只读取任务列表、不领取任务，领哪些由「任务计划」决定。
                    </p>
                  </el-empty>
                </template>

                <el-table-column label="站点" min-width="170">
                  <template #default="scope">
                    <div class="site-cell">
                      <a
                        :href="taskPageUrl(scope.row) || undefined"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="site-name site-detail-link"
                        :title="`在站点打开任务页：${taskPageUrl(scope.row) || '未配置站点域名'}`"
                        >{{ scope.row.nickname || scope.row.site_code }}</a
                      >
                      <el-icon v-if="scope.row.running" class="is-loading running-icon">
                        <Loading />
                      </el-icon>
                      <span class="site-code">{{ scope.row.site_code }}</span>
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="任务" width="200" align="center">
                  <template #default="scope">
                    <el-button
                      v-if="scope.row.task_count > 0"
                      link
                      type="primary"
                      size="small"
                      @click="openTasks(scope.row)"
                    >
                      可领取
                      <b :class="scope.row.claimable_count > 0 ? 'is-warn' : 'muted'">{{
                        scope.row.claimable_count
                      }}</b>
                      / 共 {{ scope.row.task_count }}
                    </el-button>
                    <span v-else class="muted">—</span>
                  </template>
                </el-table-column>

                <el-table-column label="已设计划" width="100" align="center">
                  <template #default="scope">
                    <el-tag
                      v-if="scope.row.plan_count > 0"
                      size="small"
                      effect="light"
                      type="success"
                      >{{ scope.row.plan_count }} 个</el-tag
                    >
                    <span v-else class="muted">—</span>
                  </template>
                </el-table-column>

                <el-table-column label="最近抓取" width="175" align="center">
                  <template #default="scope">
                    <span class="time-text">{{ scope.row.tasks_fetched_at || '—' }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="上次抓取结果" min-width="220">
                  <template #default="scope">
                    <div class="result-cell">
                      <span class="time-text">{{ scope.row.last_run_at || '—' }}</span>
                      <el-tooltip
                        v-if="scope.row.last_message"
                        :content="scope.row.last_message"
                        placement="top"
                      >
                        <span class="result-message">{{ scope.row.last_message }}</span>
                      </el-tooltip>
                      <span v-else-if="scope.row.last_run_at" class="muted">
                        领取 {{ scope.row.last_claimed }} 个
                      </span>
                    </div>
                  </template>
                </el-table-column>
              </el-table>

              <div v-else v-loading="loadingSites" class="mobile-list">
                <!-- 移动端卡片：表格列太多，手机上横向滚动看不全 -->
                <el-empty
                  v-if="!filteredSites.length"
                  description="当前没有站点抓到任务"
                  :image-size="60"
                />
                <div v-for="row in filteredSites" :key="row.site_code" class="mobile-card">
                  <div class="mobile-card-head">
                    <a
                      :href="taskPageUrl(row) || undefined"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="mobile-card-title site-detail-link"
                      :title="`在站点打开任务页：${taskPageUrl(row) || '未配置站点域名'}`"
                      >{{ row.nickname || row.site_code }}</a
                    >
                    <el-icon v-if="row.running" class="is-loading running-icon">
                      <Loading />
                    </el-icon>
                    <el-tag
                      size="small"
                      effect="light"
                      :type="row.claimable_count > 0 ? 'warning' : 'info'"
                      >可领取 {{ row.claimable_count }} / 共 {{ row.task_count }}</el-tag
                    >
                  </div>
                  <div class="mobile-meta">
                    <span>已设计划 {{ row.plan_count }}</span>
                    <span>已领取 {{ row.claimed_count }}</span>
                    <span>{{ row.tasks_fetched_at || '未抓取' }}</span>
                  </div>
                  <div v-if="row.last_message" class="mobile-note">{{ row.last_message }}</div>
                  <div class="mobile-actions">
                    <el-button
                      size="small"
                      type="primary"
                      plain
                      :disabled="!row.task_count"
                      @click="openTasks(row)"
                      >任务列表</el-button
                    >
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </el-tab-pane>

      <!-- ───────────── 已设置任务 ───────────── -->
      <el-tab-pane name="plans">
        <template #label>
          已设置任务
          <el-badge v-if="plans.length" :value="plans.length" type="primary" class="tab-badge" />
        </template>
        <div class="tab-pane-body">
          <div class="tab-toolbar glass-card glass-rounded">
            <div class="toolbar-left">
              <MobileFilterCollapse>
              <el-input
                v-model="planKeyword"
                size="small"
                clearable
                placeholder="筛选站点 / 任务"
                class="search-input"
              />
              <el-switch v-model="onlyEnabledPlans" size="small" active-text="只看已启用" />
              </MobileFilterCollapse>
            </div>
            <div class="toolbar-right">
              <span class="toolbar-hint"> 第 1 次 = 开始时间，之后每轮推一个「间隔 + 延后」 </span>
            </div>
          </div>

          <div class="table-card glass-card glass-rounded">
            <div class="card-head">
              <div class="card-head-left">
                <span class="card-title">任务计划</span>
                <span class="card-hint">
                  共 {{ plans.length }} 个 · 已启用 {{ enabledPlanCount }} · 正在执行
                  {{ runningPlanCount }}
                </span>
              </div>
            </div>

            <div class="table-body">
              <el-table
                v-if="!isMobile"
                v-loading="loadingPlans"
                :data="filteredPlans"
                row-key="id"
                border
                height="100%"
                size="small"
              >
                <template #empty>
                  <el-empty description="还没有设置任何任务计划">
                    <el-button size="small" type="primary" @click="activeTab = 'sites'"
                      >去站点任务里选任务</el-button
                    >
                    <p class="empty-hint">
                      在「站点任务」里点任务列的「可领取 N / 共 M」，再对具体任务设置计划。
                    </p>
                  </el-empty>
                </template>

                <el-table-column label="站点" min-width="150">
                  <template #default="scope">
                    <div class="site-cell">
                      <a
                        :href="taskPageUrl(scope.row) || undefined"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="site-name site-detail-link"
                        :title="`在站点打开任务页：${taskPageUrl(scope.row) || '未配置站点域名'}`"
                        >{{ scope.row.nickname || scope.row.site_code }}</a
                      >
                      <el-icon v-if="scope.row.running" class="is-loading running-icon">
                        <Loading />
                      </el-icon>
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="任务名称" min-width="200">
                  <template #default="scope">
                    <div class="plan-cell">
                      <span class="plan-main">{{ scope.row.task_name || scope.row.task_id }}</span>
                      <span v-if="scope.row.task_requirement" class="plan-sub"
                        >指标 {{ scope.row.task_requirement }}</span
                      >
                      <span class="plan-sub">
                        <template v-if="scope.row.task_reward"
                          >奖励 {{ scope.row.task_reward }}</template
                        >
                        <template v-if="scope.row.task_progress">
                          · 进度 {{ scope.row.task_progress }}
                        </template>
                      </span>
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="状态" width="190" align="center">
                  <template #default="scope">
                    <div class="status-cell">
                      <el-switch
                        v-model="scope.row.enabled"
                        size="small"
                        :disabled="scope.row.running"
                        @change="onTogglePlan(scope.row)"
                      />
                      <el-tag
                        size="small"
                        effect="light"
                        :type="taskStatusTagType(scope.row.task_status, scope.row.task_found)"
                        >{{ planTaskStatusText(scope.row) }}</el-tag
                      >
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="下次执行时间" width="195" align="center">
                  <template #default="scope">
                    <div class="plan-cell is-center">
                      <span class="plan-main">{{ scope.row.next_run_at || '—' }}</span>
                      <span v-if="scope.row.next_run_at" class="plan-sub">{{
                        relativeLabel(scope.row.next_run_at)
                      }}</span>
                      <span v-if="scope.row.retry_count > 0" class="plan-sub is-retry">
                        第 {{ scope.row.retry_count }}/{{ scope.row.retry_max }} 次重试
                      </span>
                      <span v-else-if="!scope.row.next_run_at" class="plan-sub">{{
                        scope.row.enabled ? '计划无效' : '已暂停'
                      }}</span>
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="最近一次" min-width="210">
                  <template #default="scope">
                    <div class="result-cell">
                      <el-tag size="small" effect="light" :type="lastStatusTagType(scope.row)">
                        {{ lastStatusText(scope.row) }}
                      </el-tag>
                      <span class="time-text">{{ scope.row.last_run_at || '—' }}</span>
                      <el-tooltip
                        v-if="scope.row.last_message"
                        :content="scope.row.last_message"
                        placement="top"
                      >
                        <span class="result-message">{{ scope.row.last_message }}</span>
                      </el-tooltip>
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="操作" width="215" align="center" fixed="right">
                  <template #default="scope">
                    <el-button
                      link
                      type="primary"
                      size="small"
                      :loading="scope.row.running"
                      @click="runPlan(scope.row)"
                      >立即执行</el-button
                    >
                    <el-button link type="primary" size="small" @click="openLogs(scope.row)"
                      >执行日志</el-button
                    >
                    <el-button link type="primary" size="small" @click="openPlanConfig(scope.row)"
                      >设置</el-button
                    >
                    <el-button
                      link
                      type="danger"
                      size="small"
                      :disabled="scope.row.running"
                      @click="deletePlan(scope.row)"
                      >删除</el-button
                    >
                  </template>
                </el-table-column>
              </el-table>

              <div v-else v-loading="loadingPlans" class="mobile-list">
                <!-- 移动端卡片：计划列表 -->
                <el-empty
                  v-if="!filteredPlans.length"
                  description="还没有设置任何任务计划"
                  :image-size="60"
                />
                <div v-for="row in filteredPlans" :key="row.id" class="mobile-card">
                  <div class="mobile-card-head">
                    <span class="mobile-card-title">{{ row.task_name || row.task_id }}</span>
                    <el-icon v-if="row.running" class="is-loading running-icon">
                      <Loading />
                    </el-icon>
                    <el-tag
                      size="small"
                      effect="light"
                      :type="taskStatusTagType(row.task_status, row.task_found)"
                      >{{ planTaskStatusText(row) }}</el-tag
                    >
                  </div>
                  <div v-if="row.task_requirement" class="mobile-meta">
                    <span>指标 {{ row.task_requirement }}</span>
                  </div>
                  <div class="mobile-meta">
                    <a
                      :href="taskPageUrl(row) || undefined"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="site-detail-link"
                      :title="`在站点打开任务页：${taskPageUrl(row) || '未配置站点域名'}`"
                      >{{ row.nickname || row.site_code }}</a
                    >
                    <span>{{ row.enabled ? '已启用' : '已暂停' }}</span>
                    <span
                      >每 {{ row.interval_value }} {{ intervalUnitText(row.interval_unit) }}</span
                    >
                    <span v-if="row.delay_minutes > 0">延后 {{ row.delay_minutes }} 分</span>
                    <span v-if="row.retry_max > 0"
                      >失败重试 {{ row.retry_interval_minutes }} 分 ×{{ row.retry_max }}</span
                    >
                  </div>
                  <div class="mobile-meta">
                    <span>下次 {{ row.next_run_at || '—' }}</span>
                    <span v-if="row.next_run_at">（{{ relativeLabel(row.next_run_at) }}）</span>
                    <span v-if="row.retry_count > 0" class="is-retry"
                      >第 {{ row.retry_count }}/{{ row.retry_max }} 次重试</span
                    >
                  </div>
                  <div class="mobile-meta">
                    <span>最近 {{ row.last_run_at || '未执行' }}</span>
                    <el-tag size="small" effect="light" :type="lastStatusTagType(row)">
                      {{ lastStatusText(row) }}
                    </el-tag>
                  </div>
                  <div v-if="row.last_message" class="mobile-note">{{ row.last_message }}</div>
                  <div class="mobile-actions">
                    <el-button
                      size="small"
                      type="primary"
                      plain
                      :loading="row.running"
                      @click="runPlan(row)"
                      >立即执行</el-button
                    >
                    <el-button size="small" @click="openLogs(row)">执行日志</el-button>
                    <el-button size="small" @click="openPlanConfig(row)">设置</el-button>
                    <el-button
                      size="small"
                      type="danger"
                      plain
                      :disabled="row.running"
                      @click="deletePlan(row)"
                      >删除</el-button
                    >
                  </div>
                  <div class="mobile-actions is-inline">
                    <span class="mobile-meta">自动执行</span>
                    <el-switch
                      v-model="row.enabled"
                      size="small"
                      :disabled="row.running"
                      @change="onTogglePlan(row)"
                    />
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </el-tab-pane>

      <!-- ───────────── 签到 ───────────── -->
      <!-- 签到是站点级动作，与「任务」不是一回事：批量签到、每日自动签到都在这里。
           签到入口由后端 signin_targets.go 的静态清单决定，页面不再提供「探测」。
           后端 /tasks/signin/* 路由与 SIGNIN_TAB_ENABLED 同开同关，改动时两处要一起看。 -->
      <el-tab-pane v-if="SIGNIN_TAB_ENABLED" name="signin">
        <template #label>
          签到
          <el-badge
            v-if="signinPendingCount"
            :value="signinPendingCount"
            type="warning"
            class="tab-badge"
          />
        </template>
        <div class="tab-pane-body">
          <div class="tab-toolbar glass-card glass-rounded">
            <div class="toolbar-left">
              <el-input
                v-model="signinKeyword"
                size="small"
                clearable
                placeholder="筛选站点"
                class="search-input"
              />
              <el-select v-model="signinSupportFilter" size="small" class="filter-select">
                <el-option label="只看可签到" value="attendance" />
                <el-option label="未配置签到页" value="none" />
                <el-option label="全部站点" value="all" />
              </el-select>
              <el-select v-model="signinStatusFilter" size="small" class="filter-select narrow">
                <el-option label="全部状态" value="" />
                <el-option label="今日未签" value="unsigned" />
                <el-option label="今日已签" value="signed" />
              </el-select>
              <span v-if="selectedSigninCodes.length" class="form-hint inline"
                >已选 {{ selectedSigninCodes.length }} 站</span
              >
              <el-button
                v-if="selectedSigninCodes.length"
                link
                size="small"
                @click="clearSigninSelection"
                >清空选择</el-button
              >
            </div>
            <div class="toolbar-right">
              <el-button
                size="small"
                type="success"
                plain
                :disabled="!selectedSigninCodes.length"
                @click="signinSelected"
                >立即签到{{
                  selectedSigninCodes.length ? `（${selectedSigninCodes.length}）` : ''
                }}</el-button
              >
              <el-button size="small" type="primary" plain @click="openBatchSignin"
                >设置自动签到</el-button
              >
            </div>
          </div>

          <!-- 当日签到汇总：成功/失败/待签各多少站，失败站点直接点名 -->
          <div class="signin-summary glass-card glass-rounded">
            <div class="summary-head">
              <span class="summary-title">今日签到</span>
              <span class="summary-date">{{ signinSummary?.date || '—' }}</span>
              <span class="summary-text">{{ signinSummary?.text || '尚未统计' }}</span>
              <el-button
                link
                size="small"
                :loading="loadingSummary"
                class="summary-refresh"
                @click="loadSummary()"
                >刷新</el-button
              >
            </div>
            <div v-if="signinSummary?.failed_sites?.length" class="summary-row">
              <span class="summary-label is-fail">失败</span>
              <el-tooltip
                v-for="site in signinSummary.failed_sites"
                :key="site.site_code"
                :content="site.message || '签到失败'"
                placement="top"
              >
                <el-tag
                  size="small"
                  type="danger"
                  effect="light"
                  class="summary-tag is-clickable"
                  @click="filterBySite(site.nickname)"
                  >{{ site.nickname }}</el-tag
                >
              </el-tooltip>
            </div>
            <div v-if="signinSummary?.pending_sites?.length" class="summary-row">
              <span class="summary-label">待签</span>
              <el-tooltip
                v-for="site in signinSummary.pending_sites"
                :key="site.site_code"
                :content="site.message || '今日尚未签到'"
                placement="top"
              >
                <el-tag
                  size="small"
                  type="warning"
                  effect="plain"
                  class="summary-tag is-clickable"
                  @click="filterBySite(site.nickname)"
                  >{{ site.nickname }}</el-tag
                >
              </el-tooltip>
            </div>
            <div v-if="signinSummary?.success_sites?.length" class="summary-row">
              <span class="summary-label is-ok">成功</span>
              <el-tooltip
                v-for="site in signinSummary.success_sites.slice(0, 12)"
                :key="site.site_code"
                :content="site.message || '签到成功'"
                placement="top"
              >
                <el-tag
                  size="small"
                  type="success"
                  effect="plain"
                  class="summary-tag is-clickable"
                  @click="filterBySite(site.nickname)"
                  >{{ site.nickname }}</el-tag
                >
              </el-tooltip>
              <span v-if="signinSummary.success_sites.length > 12" class="summary-more">
                等 {{ signinSummary.success_sites.length }} 站
              </span>
            </div>
          </div>

          <div class="table-card glass-card glass-rounded">
            <div class="card-head">
              <div class="card-head-left">
                <span class="card-title">站点签到</span>
                <span class="card-hint">
                  共 {{ filteredSigninSites.length }} 站 · 可签到 {{ signinAttendanceCount }} ·
                  今日待签
                  {{ signinPendingCount }}
                </span>
              </div>
              <div class="card-head-right">
                <span class="card-hint">勾选站点后可批量签到 / 设每日自动签到</span>
              </div>
            </div>

            <div class="table-body">
              <el-table
                v-if="!isMobile"
                ref="signinTableRef"
                v-loading="loadingSites"
                :data="filteredSigninSites"
                row-key="site_code"
                border
                height="100%"
                size="small"
                @selection-change="onSigninSelectionChange"
              >
                <template #empty>
                  <el-empty description="当前筛选下没有站点" :image-size="60">
                    <p class="empty-hint">
                      签到入口由后端的站点清单决定：清单里没有的站点显示「无签到」，不会被执行。
                    </p>
                  </el-empty>
                </template>

                <el-table-column type="selection" width="44" reserve-selection />

                <el-table-column label="站点" min-width="170">
                  <template #default="scope">
                    <div class="site-cell">
                      <a
                        :href="signinPageUrl(scope.row) || taskPageUrl(scope.row) || undefined"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="site-name site-detail-link"
                        :title="`在站点打开签到页：${signinPageUrl(scope.row) || taskPageUrl(scope.row) || '未配置站点域名'}`"
                        >{{ scope.row.nickname || scope.row.site_code }}</a
                      >
                      <el-icon v-if="scope.row.running" class="is-loading running-icon">
                        <Loading />
                      </el-icon>
                      <span class="site-code">{{ scope.row.site_code }}</span>
                    </div>
                  </template>
                </el-table-column>

                <el-table-column label="签到状态" width="150" align="center">
                  <template #default="scope">
                    <el-tooltip
                      :content="signinTip(scope.row)"
                      placement="top"
                      :disabled="!signinTip(scope.row)"
                    >
                      <el-tag size="small" effect="light" :type="signinTagType(scope.row)">
                        {{ scope.row.signin?.label || '无签到' }}
                      </el-tag>
                    </el-tooltip>
                  </template>
                </el-table-column>

                <el-table-column label="上次签到" width="165" align="center">
                  <template #default="scope">
                    <span class="time-text">{{ scope.row.signin?.last_sign_at || '—' }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="签到页" width="165" align="center">
                  <template #default="scope">
                    <span class="time-text">{{ scope.row.signin?.path || '—' }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="最近检查" width="165" align="center">
                  <template #default="scope">
                    <span class="time-text">{{ scope.row.signin?.checked_at || '—' }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="自动签到" min-width="200">
                  <template #default="scope">
                    <div v-if="signinPlanMap[scope.row.site_code]" class="plan-cell">
                      <el-tag
                        size="small"
                        effect="light"
                        :type="signinPlanMap[scope.row.site_code]?.enabled ? 'success' : 'info'"
                      >
                        {{ signinPlanMap[scope.row.site_code]?.enabled ? '已启用' : '已暂停' }}
                      </el-tag>
                      <span v-if="signinPlanMap[scope.row.site_code]?.next_run_at" class="plan-sub">
                        下次 {{ signinPlanMap[scope.row.site_code]?.next_run_at }}
                      </span>
                    </div>
                    <span v-else class="muted">未设置</span>
                  </template>
                </el-table-column>

                <el-table-column label="操作" width="150" align="center" fixed="right">
                  <template #default="scope">
                    <template
                      v-if="
                        scope.row.signin?.browser_required &&
                        scope.row.signin?.status !== 'signed'
                      "
                    >
                      <el-button
                        link
                        size="small"
                        type="primary"
                        @click="openBrowserSignin(scope.row)"
                        >去签到</el-button
                      >
                      <el-button
                        link
                        size="small"
                        type="success"
                        :disabled="scope.row.running"
                        @click="verifyBrowserSignin(scope.row)"
                        >复查</el-button
                      >
                    </template>
                    <el-button
                      v-else-if="canSigninNow(scope.row)"
                      link
                      size="small"
                      type="success"
                      :disabled="scope.row.running"
                      @click="signinSite(scope.row)"
                      >签到</el-button
                    >
                    <span v-else class="muted">—</span>
                  </template>
                </el-table-column>
              </el-table>

              <div v-else v-loading="loadingSites" class="mobile-list">
                <!-- 移动端卡片：勾选框 + 站点 + 状态，批量操作走顶部工具栏 -->
                <el-empty
                  v-if="!filteredSigninSites.length"
                  description="当前筛选下没有站点"
                  :image-size="60"
                />
                <div v-for="row in filteredSigninSites" :key="row.site_code" class="mobile-card">
                  <div class="mobile-card-head">
                    <el-checkbox
                      :model-value="selectedSigninCodes.includes(row.site_code)"
                      @change="toggleSigninSelect(row.site_code, $event)"
                    />
                    <a
                      :href="signinPageUrl(row) || taskPageUrl(row) || undefined"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="mobile-card-title site-detail-link"
                      :title="`在站点打开签到页：${signinPageUrl(row) || taskPageUrl(row) || '未配置站点域名'}`"
                      >{{ row.nickname || row.site_code }}</a
                    >
                    <el-icon v-if="row.running" class="is-loading running-icon">
                      <Loading />
                    </el-icon>
                    <el-tag size="small" effect="light" :type="signinTagType(row)">{{
                      row.signin?.label || '无签到'
                    }}</el-tag>
                  </div>
                  <div class="mobile-meta">
                    <span>上次签到 {{ row.signin?.last_sign_at || '—' }}</span>
                    <span>最近检查 {{ row.signin?.checked_at || '—' }}</span>
                  </div>
                  <div class="mobile-meta">
                    <span v-if="signinPlanMap[row.site_code]">
                      自动签到{{ signinPlanMap[row.site_code]?.enabled ? '已启用' : '已暂停' }}
                      <template v-if="signinPlanMap[row.site_code]?.next_run_at"
                        >· 下次 {{ signinPlanMap[row.site_code]?.next_run_at }}</template
                      >
                    </span>
                    <span v-else>自动签到未设置</span>
                  </div>
                  <div v-if="row.signin?.message" class="mobile-note">
                    {{ row.signin.message }}
                  </div>
                  <div class="mobile-actions">
                    <template
                      v-if="row.signin?.browser_required && row.signin?.status !== 'signed'"
                    >
                      <el-button size="small" type="primary" plain @click="openBrowserSignin(row)"
                        >去签到</el-button
                      >
                      <el-button
                        size="small"
                        type="success"
                        plain
                        :disabled="row.running"
                        @click="verifyBrowserSignin(row)"
                        >复查</el-button
                      >
                    </template>
                    <el-button
                      v-else-if="canSigninNow(row)"
                      size="small"
                      type="success"
                      plain
                      :disabled="row.running"
                      @click="signinSite(row)"
                      >立即签到</el-button
                    >
                    <span v-else class="muted">该站点未配置签到页</span>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </el-tab-pane>

      <!-- ───────────── 执行日志 ───────────── -->
      <el-tab-pane label="执行日志" name="logs">
        <div class="tab-pane-body">
          <div class="tab-toolbar glass-card glass-rounded log-filter">
            <div class="toolbar-left">
              <MobileFilterCollapse>
              <el-select
                v-model="logQuery.site"
                size="small"
                clearable
                filterable
                placeholder="全部站点"
                class="filter-select"
                @change="reloadLogs"
              >
                <el-option
                  v-for="item in siteOptions"
                  :key="item.code"
                  :label="item.nickname"
                  :value="item.code"
                />
              </el-select>
              <el-select
                v-model="logQuery.status"
                size="small"
                clearable
                placeholder="全部结果"
                class="filter-select narrow"
                @change="reloadLogs"
              >
                <el-option label="成功" value="success" />
                <el-option label="失败" value="fail" />
                <el-option label="跳过" value="skip" />
              </el-select>
              <el-input
                v-model="logQuery.keyword"
                size="small"
                clearable
                placeholder="任务名 / 说明关键字"
                class="search-input"
                @keyup.enter="reloadLogs"
              />
              <el-date-picker
                v-model="logQuery.range"
                type="datetimerange"
                size="small"
                value-format="YYYY-MM-DD HH:mm:ss"
                start-placeholder="开始时间"
                end-placeholder="结束时间"
                class="filter-datetime"
                @change="reloadLogs"
              />
              </MobileFilterCollapse>
            </div>
            <div class="toolbar-right">
              <el-button v-if="logQuery.task_id" size="small" @click="clearTaskFilter"
                >清除任务筛选</el-button
              >
              <el-button size="small" :icon="Search" @click="reloadLogs">查询</el-button>
              <el-button
                size="small"
                type="danger"
                plain
                :icon="Delete"
                :loading="clearingLogs"
                @click="clearLogs"
                >清空日志</el-button
              >
            </div>
          </div>

          <div class="table-card glass-card glass-rounded">
            <div class="card-head">
              <div class="card-head-left">
                <span class="card-title">执行日志</span>
                <span class="card-hint">共 {{ logTotal }} 条 · 只保留最近 30 天</span>
                <el-tag
                  v-if="logTaskLabel"
                  size="small"
                  effect="plain"
                  closable
                  @close="clearTaskFilter"
                  >任务：{{ logTaskLabel }}</el-tag
                >
              </div>
              <div class="card-head-right">
                <el-pagination
                  v-model:current-page="logPage"
                  v-model:page-size="logPageSize"
                  size="small"
                  layout="total, sizes, prev, pager, next"
                  :page-sizes="[20, 50, 100]"
                  :total="logTotal"
                  @current-change="loadLogs"
                  @size-change="reloadLogs"
                />
              </div>
            </div>

            <div class="table-body">
              <el-table
                v-if="!isMobile"
                v-loading="loadingLogs"
                :data="logs"
                row-key="id"
                border
                height="100%"
                size="small"
                class="log-table"
                :row-class-name="logRowClassName"
                :span-method="logSpanMethod"
              >
                <template #empty>
                  <el-empty description="没有符合条件的执行日志" :image-size="60" />
                </template>

                <!-- 日期列按天合并：同一天只显示一次，且每天的底色与圆点颜色不同 -->
                <el-table-column label="日期" width="118" align="center">
                  <template #default="scope">
                    <span class="log-day" :class="`log-day-tone-${logDayTone(scope.row)}`">
                      <i class="log-day-dot"></i>{{ logDate(scope.row) }}
                    </span>
                  </template>
                </el-table-column>

                <el-table-column label="时间" width="92" align="center">
                  <template #default="scope">
                    <span class="time-text">{{ logClock(scope.row) }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="站点" width="150">
                  <template #default="scope">
                    <span class="site-name">{{ scope.row.nickname || scope.row.site_code }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="任务" min-width="180">
                  <template #default="scope">
                    <span class="plan-main">{{ scope.row.task_name || scope.row.task_id }}</span>
                  </template>
                </el-table-column>

                <el-table-column label="触发" width="90" align="center">
                  <template #default="scope">
                    <el-tag
                      size="small"
                      effect="plain"
                      :type="scope.row.trigger_type === 'manual' ? 'info' : 'primary'"
                    >
                      {{ scope.row.trigger_type === 'manual' ? '手动' : '定时' }}
                    </el-tag>
                  </template>
                </el-table-column>

                <el-table-column label="结果" width="90" align="center">
                  <template #default="scope">
                    <el-tag size="small" effect="light" :type="logStatusTagType(scope.row.status)">
                      {{ logStatusText(scope.row.status) }}
                    </el-tag>
                  </template>
                </el-table-column>

                <el-table-column label="说明" min-width="320">
                  <template #default="scope">
                    <span class="log-message">{{ scope.row.message || '—' }}</span>
                  </template>
                </el-table-column>
              </el-table>

              <div v-else v-loading="loadingLogs" class="mobile-list">
                <!-- 移动端卡片：执行日志 -->
                <el-empty
                  v-if="!logs.length"
                  description="没有符合条件的执行日志"
                  :image-size="60"
                />
                <div
                  v-for="row in logs"
                  :key="row.id"
                  class="mobile-card log-mobile-card"
                  :class="`log-day-tone-${logDayTone(row)}`"
                >
                  <div class="mobile-card-head">
                    <span class="mobile-card-title">{{ row.task_name || row.task_id }}</span>
                    <el-tag size="small" effect="light" :type="logStatusTagType(row.status)">
                      {{ logStatusText(row.status) }}
                    </el-tag>
                  </div>
                  <div class="mobile-meta">
                    <span class="log-day" :class="`log-day-tone-${logDayTone(row)}`">
                      <i class="log-day-dot"></i>{{ logDate(row) }}
                    </span>
                    <span>{{ row.nickname || row.site_code }}</span>
                    <el-tag
                      size="small"
                      effect="plain"
                      :type="row.trigger_type === 'manual' ? 'info' : 'primary'"
                      >{{ row.trigger_type === 'manual' ? '手动' : '定时' }}</el-tag
                    >
                    <span class="time-text">{{ row.created_at }}</span>
                  </div>
                  <div v-if="row.message" class="mobile-note">{{ row.message }}</div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </el-tab-pane>
    </el-tabs>

    <!-- 站点任务明细：点「任务」列弹出该站点全部任务。
         移动端全屏 + 头部 sticky，避免「关闭按钮被顶部导航/滚动带走」 -->
    <el-dialog
      v-model="tasksVisible"
      :title="`${currentSite?.nickname || ''} · 任务列表`"
      :width="tasksDialogWidth"
      :fullscreen="isMobile"
      top="6vh"
      class="task-list-dialog"
      append-to-body
    >
      <div class="dialog-summary">
        <span>任务页：{{ currentSite?.task_path || '/task.php' }}</span>
        <span>最近抓取：{{ currentSite?.tasks_fetched_at || '—' }}</span>
        <span>
          可领取 <b class="is-warn">{{ currentSite?.claimable_count || 0 }}</b> / 共
          {{ currentSite?.task_count || 0 }}
        </span>
        <el-button
          link
          type="primary"
          size="small"
          :loading="currentSite?.running"
          @click="currentSite && runSite(currentSite)"
          >重新抓取（不领取）</el-button
        >
      </div>

      <el-table
        v-if="!isMobile"
        :data="dialogTasks"
        row-key="rowKey"
        border
        size="small"
        max-height="56vh"
      >
        <template #empty>
          <el-empty description="还没有任务快照，点上方「重新抓取（不领取）」" :image-size="60" />
        </template>

        <!-- 操作列放最左：右侧有站点动态列 + 执行计划/最近执行，按钮在最右要横向滑很远。 -->
        <el-table-column label="操作" width="100" align="center" fixed="left">
          <template #default="scope">
            <el-button link type="primary" size="small" @click="openTaskConfig(scope.row)"
              >设置计划</el-button
            >
          </template>
        </el-table-column>

        <el-table-column label="名称" min-width="200" fixed="left">
          <template #default="scope">
            <span class="plan-main">{{ scope.row.name }}</span>
          </template>
        </el-table-column>

        <!-- 状态紧跟名称：用户先要判断能不能领，再关心站点自己的列。 -->
        <el-table-column label="状态" width="105" align="center">
          <template #default="scope">
            <el-tag size="small" effect="light" :type="taskStatusTagType(scope.row.status, true)">
              {{ taskStatusDisplayText(scope.row.status, scope.row.status_text) }}
            </el-tag>
          </template>
        </el-table-column>

        <!-- 站点任务表格自己的列（指标/开始时间/结束时间/目标用户/奖励/扣除/认领人数/描述…） -->
        <el-table-column
          v-for="column in dialogColumns"
          :key="column"
          :label="column"
          :min-width="dialogColumnWidth(column)"
          show-overflow-tooltip
        >
          <template #default="scope">
            <span :class="scope.row.fields?.[column] ? '' : 'muted'">{{
              scope.row.fields?.[column] || '—'
            }}</span>
          </template>
        </el-table-column>

        <template v-if="!dialogColumns.length">
          <el-table-column label="奖励" width="130" align="center">
            <template #default="scope">
              <span class="muted">{{ scope.row.reward || '—' }}</span>
            </template>
          </el-table-column>

          <el-table-column label="进度" width="100" align="center">
            <template #default="scope">
              <span class="muted">{{ scope.row.progress || '—' }}</span>
            </template>
          </el-table-column>
        </template>

        <el-table-column label="执行计划" min-width="190" fixed="right">
          <template #default="scope">
            <div v-if="planOf(scope.row)" class="plan-cell">
              <span class="plan-main">
                {{ scope.row.planEnabled ? '已启用' : '已暂停' }} · 每
                {{ scope.row.planInterval }}
                <template v-if="scope.row.planDelay > 0">
                  · 延后 {{ scope.row.planDelay }} 分钟
                </template>
              </span>
              <span class="plan-sub">下次 {{ scope.row.planNext || '—' }}</span>
              <span v-if="scope.row.planRetry" class="plan-sub">{{ scope.row.planRetry }}</span>
              <span
                v-if="planOf(scope.row) && planOf(scope.row)!.retry_count > 0"
                class="plan-sub is-retry"
                >第 {{ planOf(scope.row)!.retry_count }}/{{
                  planOf(scope.row)!.retry_max
                }}
                次重试</span
              >
            </div>
            <span v-else class="muted">未设置</span>
          </template>
        </el-table-column>

        <el-table-column label="最近执行" width="165" align="center">
          <template #default="scope">
            <div class="plan-cell is-center">
              <span class="plan-main">{{ scope.row.planLastRun || '—' }}</span>
              <span v-if="scope.row.planLastStatus" class="plan-sub">{{
                logStatusText(scope.row.planLastStatus)
              }}</span>
            </div>
          </template>
        </el-table-column>
      </el-table>

      <div v-else class="mobile-list is-dialog">
        <!-- 移动端卡片：名称 + 站点原表头字段竖排，长文本换行不截断 -->
        <el-empty
          v-if="!dialogTasks.length"
          description="还没有任务快照，点上方「重新抓取（不领取）」"
          :image-size="60"
        />
        <div v-for="row in dialogTasks" :key="row.rowKey" class="mobile-card">
          <div class="mobile-card-head">
            <span class="mobile-card-title">{{ row.name }}</span>
            <el-tag size="small" effect="light" :type="taskStatusTagType(row.status, true)">
              {{ taskStatusDisplayText(row.status, row.status_text) }}
            </el-tag>
          </div>

          <div class="kv-grid">
            <template v-if="dialogColumns.length">
              <template v-for="column in dialogColumns" :key="column">
                <span class="kv-label">{{ column }}</span>
                <span class="kv-value" :class="row.fields?.[column] ? '' : 'muted'">{{
                  row.fields?.[column] || '—'
                }}</span>
              </template>
            </template>
            <template v-else>
              <span class="kv-label">奖励</span>
              <span class="kv-value">{{ row.reward || '—' }}</span>
              <span class="kv-label">进度</span>
              <span class="kv-value">{{ row.progress || '—' }}</span>
            </template>
          </div>

          <div class="mobile-meta">
            <span v-if="planOf(row)">
              {{ row.planEnabled ? '已启用' : '已暂停' }} · 每 {{ row.planInterval }}
              <template v-if="row.planDelay > 0"> · 延后 {{ row.planDelay }} 分</template>
              <template v-if="row.planRetry"> · {{ row.planRetry }}</template>
            </span>
            <span v-else>未设置计划</span>
            <span v-if="row.planNext">下次 {{ row.planNext }}</span>
          </div>
          <div v-if="row.planLastRun" class="mobile-meta">
            <span>最近 {{ row.planLastRun }}</span>
            <span v-if="row.planLastStatus">{{ logStatusText(row.planLastStatus) }}</span>
          </div>
          <div v-if="row.message" class="mobile-note">{{ row.message }}</div>

          <div class="mobile-actions">
            <el-button size="small" type="primary" plain @click="openTaskConfig(row)"
              >设置计划</el-button
            >
          </div>
        </div>
      </div>

      <template #footer>
        <div class="dialog-footer">
          <a
            v-if="currentSite && taskPageUrl(currentSite)"
            :href="taskPageUrl(currentSite)"
            target="_blank"
            rel="noopener noreferrer"
            class="detail-entry"
            >在站点打开任务页 →</a
          >
          <el-button @click="tasksVisible = false">关闭</el-button>
        </div>
      </template>
    </el-dialog>

    <!-- 单任务计划设置：开始时间 + 间隔（天/小时/周/月）+ 延后分钟，延后逐轮累计 -->
    <el-dialog
      v-model="configVisible"
      :title="`任务设置 · ${configSiteName}`"
      width="540px"
      top="12vh"
      :fullscreen="isMobile"
      class="task-config-dialog"
      append-to-body
    >
      <div class="config-task-name">{{ configTaskName }}</div>
      <el-form label-width="92px">
        <el-form-item label="启用">
          <el-switch v-model="configForm.enabled" />
          <span class="form-hint inline">关闭后不再按计划执行，仍可手动「立即执行」</span>
        </el-form-item>
        <el-form-item label="开始时间">
          <div class="start-time-row">
            <el-switch
              v-model="configForm.run_now"
              size="small"
              active-text="此刻"
              @change="onRunNowChange"
            />
            <el-date-picker
              v-if="!configForm.run_now"
              v-model="configForm.first_run_at"
              type="datetime"
              placeholder="选择开始时间（只能选将来）"
              value-format="YYYY-MM-DD HH:mm:ss"
              :clearable="false"
              :disabled-date="disablePastDate"
              class="config-datetime"
            />
            <span v-else class="form-hint inline">保存后立即执行第 1 次</span>
          </div>
          <span class="form-hint inline">
            <template v-if="configForm.run_now">
              立即执行一次，之后按「间隔 + 延后」排下一次
            </template>
            <template v-else>
              第 1 次就在这个时间执行；只能选当前时间之后，已到点或 10 秒内保存会立即执行
            </template>
          </span>
        </el-form-item>
        <el-form-item label="间隔">
          <el-input-number
            v-model="configForm.interval_value"
            :min="1"
            :max="365"
            controls-position="right"
            class="config-number"
          />
          <el-select v-model="configForm.interval_unit" class="config-unit">
            <el-option label="天" value="day" />
            <el-option label="小时" value="hour" />
            <el-option label="周" value="week" />
            <el-option label="月" value="month" />
          </el-select>
        </el-form-item>
        <el-form-item label="延后">
          <el-input-number
            v-model="configForm.delay_minutes"
            :min="0"
            :max="1440"
            controls-position="right"
            class="config-number"
          />
          <span class="form-hint inline">单位分钟，每轮累计</span>
        </el-form-item>
        <el-form-item label="失败重试">
          <el-input-number
            v-model="configForm.retry_interval_minutes"
            :min="1"
            :max="1440"
            :disabled="configForm.retry_max === 0"
            controls-position="right"
            class="config-number"
          />
          <span class="form-hint inline">分钟后重试，最多</span>
          <el-input-number
            v-model="configForm.retry_max"
            :min="0"
            :max="10"
            controls-position="right"
            class="config-number is-retry"
          />
          <span class="form-hint inline">次（0 = 不重试）</span>
        </el-form-item>
      </el-form>

      <div class="preview-box">
        <span class="preview-title">接下来 3 次执行时间</span>
        <div v-if="configForm.run_now" class="preview-list">
          <span class="preview-item is-immediate">保存后立即执行第 1 次</span>
          <span v-for="(item, index) in previewRuns.slice(1)" :key="index" class="preview-item">{{
            item
          }}</span>
        </div>
        <div v-else-if="previewRuns.length" class="preview-list">
          <span v-for="(item, index) in previewRuns" :key="index" class="preview-item">{{
            item
          }}</span>
        </div>
        <span v-else class="muted">先填开始时间</span>
      </div>

      <el-alert
        type="info"
        :closable="false"
        show-icon
        title="第 1 次 = 开始时间（这一轮不加延后），第 N 次 = 开始时间 + (N-1) × 间隔 + (N-1) × 延后；按「月」时按自然月推进（月末自动取当月最后一天）；时间按服务器时区（Asia/Shanghai）解释。打开「此刻」或开始时间已到点，保存后会立即执行第 1 次。"
      />
      <el-alert
        class="retry-alert"
        type="warning"
        :closable="false"
        show-icon
        title="只有领取成功才按「间隔」排下一次；领取失败（站点报错、限流、Cookie 失效等）会按上面设置的「失败重试」隔几分钟重试，重试期间不推进正常轮次。站点已领取 / 任务进行中这类情况不算失败，不重试，直接等下一个正常周期。"
      />
      <template #footer>
        <el-button @click="configVisible = false">取消</el-button>
        <el-button type="primary" :loading="configSaving" @click="saveConfig">保存</el-button>
      </template>
    </el-dialog>

    <!-- 每日自动签到：给勾选的站点（或全部可签到站点）建计划，每天固定基准点 + 随机延后 -->
    <el-dialog
      v-model="batchVisible"
      title="设置每日自动签到"
      width="540px"
      top="14vh"
      :fullscreen="isMobile"
      append-to-body
    >
      <el-form label-width="96px">
        <el-form-item label="作用范围">
          <el-radio-group v-model="batchForm.scope" size="small">
            <el-radio-button value="selected" :disabled="!selectedSigninCodes.length">
              选中站点（{{ selectedSigninCodes.length }}）
            </el-radio-button>
            <el-radio-button value="all">全部可签到站点</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="每天">
          <el-time-picker
            v-model="batchForm.time"
            format="HH:mm"
            value-format="HH:mm"
            placeholder="08:00"
            :clearable="false"
            class="config-datetime"
          />
          <span class="form-hint inline">基准时刻，实际执行在此基础上随机延后</span>
        </el-form-item>
        <el-form-item label="随机延后">
          <el-input-number
            v-model="batchForm.jitter"
            :min="0"
            :max="180"
            controls-position="right"
            class="config-number"
          />
          <span class="form-hint inline">
            分钟（0 = 所有站点同一时刻；几十个站同时打卡容易被站点风控）
          </span>
        </el-form-item>
        <el-form-item label="已有计划">
          <el-switch v-model="batchForm.overwrite" />
          <span class="form-hint inline"
            >开启后连已有签到计划一起重置；默认只给还没计划的站点建</span
          >
        </el-form-item>
      </el-form>
      <el-alert
        type="info"
        :closable="false"
        show-icon
        title="只处理「后端清单里已配置签到页」的站点：其余站点会被跳过，范围外的站点不会被改动。"
      />
      <template #footer>
        <el-button @click="batchVisible = false">取消</el-button>
        <el-button type="primary" :loading="batchSaving" @click="submitBatchSignin"
          >保存计划</el-button
        >
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import axios from 'axios'
import { Delete, Loading, Refresh, Search } from '@element-plus/icons-vue'
import { ElMessageBox } from 'element-plus'
import { ElMessage } from '@/utils/uiNotify'
import MobileFilterCollapse from '@/components/MobileFilterCollapse.vue'
import type {
  SigninDaySummary,
  SiteTaskItem,
  SiteTaskRow,
  TaskDaySummary,
  TaskLogRow,
  TaskPlanRow,
} from '@/utils/siteTask'
import {
  addMonthsClamped,
  formatDateTime,
  intervalUnitText,
  logStatusTagType,
  logStatusText,
  nowText,
  parseTime,
  planTaskStatusText,
  relativeLabel,
  taskErrorReason as errorReason,
  taskKey,
  taskStatusDisplayText,
  taskStatusTagType,
} from '@/utils/siteTask'

/** 弹窗里的一行：任务快照 + 已设置的计划（拍平便于表格直接取用）。 */
type DialogTaskRow = SiteTaskItem & {
  rowKey: string
  planEnabled: boolean
  planInterval: string
  planDelay: number
  /** 失败重试配置的展示文本（空串表示不重试）。 */
  planRetry: string
  planNext: string
  planLastRun: string
  planLastStatus: string
}

// 窄屏（手机）走卡片视图：任务表格少则 5 列、多则 9 列，手机上横向滚动永远看不全。
const MOBILE_BREAKPOINT = 768
const isMobile = ref(false)
const syncViewport = () => {
  isMobile.value = window.innerWidth <= MOBILE_BREAKPOINT
}

// 页签：站点任务 / 已设置任务 / 签到 / 执行日志。
// 签到页签由 SIGNIN_TAB_ENABLED 控制：后端 /api/sites/tasks/signin/* 已恢复注册，
// 站点任务行里也会现拼「每日签到」（能力来自 signin_targets.go 的静态清单）。
const SIGNIN_TAB_ENABLED = true
const activeTab = ref<'sites' | 'plans' | 'signin' | 'logs'>('sites')

const sites = ref<SiteTaskRow[]>([])
const plans = ref<TaskPlanRow[]>([])
const loadingSites = ref(false)
const loadingPlans = ref(false)
const refreshing = ref(false)
const runningAll = ref(false)
/** 当日签到汇总（成功/失败/待签站点，后端算好直接展示）。 */
const signinSummary = ref<SigninDaySummary | null>(null)
/** 今日任务执行情况（需执行/成功/失败/待执行 + 下一个执行时间，后端算好直接展示）。 */
const taskSummary = ref<TaskDaySummary | null>(null)
const loadingSummary = ref(false)
/** 「一键建签到计划」弹窗与提交态。 */
const batchVisible = ref(false)
const batchSaving = ref(false)
const batchForm = ref({
  /** 作用范围：勾选的站点 / 全部可签到站点。 */
  scope: 'all' as 'selected' | 'all',
  /** 基准时刻 HH:mm，默认 8 点（与用户口径一致）。 */
  time: '08:00',
  /** 随机延后窗口（分钟），各站点在这一区间内随机取点，避免同一秒一起打卡。 */
  jitter: 10,
  /** 是否连已有签到计划一起重置。 */
  overwrite: false,
})
const showAllSites = ref(false)
const siteKeyword = ref('')
const planKeyword = ref('')
const onlyEnabledPlans = ref(false)

// ── 签到页签：站点筛选与多选（批量签到 / 批量设自动签到） ──
/** 能力筛选：默认只看「可签到」的站点，避免一屏都是「无签到」。 */
const signinSupportFilter = ref<'attendance' | 'none' | 'all'>('attendance')
/** 今日状态筛选（signed / unsigned，空 = 全部）。 */
const signinStatusFilter = ref<'' | 'signed' | 'unsigned'>('')
const signinKeyword = ref('')
/** 当前勾选的站点代码；桌面表格与手机卡片共用这一份，动作只认代码。 */
const selectedSigninCodes = ref<string[]>([])
const signinTableRef = ref<{ clearSelection: () => void } | null>(null)

const taskSiteCount = computed(() => sites.value.filter(hasTasks).length)
const runningCount = computed(() => sites.value.filter((row) => row.running).length)
const enabledPlanCount = computed(() => plans.value.filter((row) => row.enabled).length)
const runningPlanCount = computed(() => plans.value.filter((row) => row.running).length)

function hasTasks(row: SiteTaskRow): boolean {
  return row.task_count > 0 || (Array.isArray(row.tasks) && row.tasks.length > 0)
}

/**
 * 站点自己的任务页地址（新窗口打开）：base_url + task_path，站点没配域名时返回空串。
 *
 * ⚠️ sites 表里的 base_url 常写成裸域名（如 pt.xingyungept.org），直接拼进 href 会变成
 * 相对路径，所以这里同后端 normalizeBaseURL 口径补 https://。
 */
const siteTaskUrl = (row: { base_url?: string; task_path?: string }): string => {
  const path = (row.task_path || '/task.php').trim()
  // 个别站点解析出来的就是完整地址，直接用。
  if (/^https?:\/\//i.test(path)) return path
  let base = (row.base_url || '').trim().replace(/\/+$/, '')
  if (!base) return ''
  if (!/^https?:\/\//i.test(base)) base = `https://${base}`
  return `${base}/${path.replace(/^\/+/, '')}`
}

/**
 * 取某一行的站点任务页地址。
 * 计划行（已设置任务）不带 base_url/task_path，按 site_code 回站点列表里查。
 */
const taskPageUrl = (row: { site_code: string; base_url?: string; task_path?: string }): string => {
  if (row.base_url) return siteTaskUrl(row)
  const found = sites.value.find((item) => item.site_code === row.site_code)
  return found ? siteTaskUrl(found) : ''
}

/**
 * 站点签到页地址：base_url + 签到页路径（如 /attendance.php，由后端清单给出）。
 *
 * 没有路径时返回空串，调用方回退到任务页，避免给一个必然 404 的链接。
 */
const signinPageUrl = (row: SiteTaskRow): string => {
  const path = (row.signin?.path || '').trim()
  if (!path) return ''
  if (/^https?:\/\//i.test(path)) return path
  let base = (row.base_url || '').trim().replace(/\/+$/, '')
  if (!base) return ''
  if (!/^https?:\/\//i.test(base)) base = `https://${base}`
  return `${base}/${path.replace(/^\/+/, '')}`
}

const filteredSites = computed(() => {
  const needle = siteKeyword.value.trim().toLowerCase()
  return sites.value.filter((row) => {
    // 正在执行的站点始终展示，否则刚点「立即执行」的站会因为还没抓到任务而消失。
    if (!showAllSites.value && !hasTasks(row) && !row.running) return false
    if (!needle) return true
    return (
      row.nickname.toLowerCase().includes(needle) || row.site_code.toLowerCase().includes(needle)
    )
  })
})

const filteredPlans = computed(() => {
  const needle = planKeyword.value.trim().toLowerCase()
  return plans.value.filter((row) => {
    if (onlyEnabledPlans.value && !row.enabled) return false
    if (!needle) return true
    return (
      row.nickname.toLowerCase().includes(needle) ||
      row.site_code.toLowerCase().includes(needle) ||
      row.task_name.toLowerCase().includes(needle)
    )
  })
})

/**
 * 签到页签的站点列表：能力筛选 + 今日状态筛选 + 站名关键字。
 *
 * 能力只有两种（attendance / none），后端会把空值归一成 none，
 * 这里再兜一层，避免字段缺失时整行被筛掉。
 */
const filteredSigninSites = computed(() => {
  const needle = signinKeyword.value.trim().toLowerCase()
  return sites.value.filter((row) => {
    const support = row.signin?.support === 'attendance' ? 'attendance' : 'none'
    if (signinSupportFilter.value !== 'all' && support !== signinSupportFilter.value) return false
    // unknown（还没执行过）在文案上就是「可签到」，所以也算「今日未签」，否则新站点筛不出来。
    const status = row.signin?.status || 'unknown'
    if (signinStatusFilter.value === 'unsigned' && status !== 'unsigned' && status !== 'unknown') {
      return false
    }
    if (signinStatusFilter.value === 'signed' && status !== 'signed') return false
    if (!needle) return true
    return (
      row.nickname.toLowerCase().includes(needle) || row.site_code.toLowerCase().includes(needle)
    )
  })
})

/** 可签到的站点数（签到页签的头部统计）。 */
const signinAttendanceCount = computed(
  () => sites.value.filter((row) => row.signin?.support === 'attendance').length,
)

/** 今日待签站点数：页签角标与表格统计共用，直接取后端汇总口径。 */
const signinPendingCount = computed(() => signinSummary.value?.pending ?? 0)

/** 站点代码 → 该站的每日签到计划（task_id 固定为 builtin:signin）。 */
const signinPlanMap = computed<Record<string, TaskPlanRow>>(() => {
  const map: Record<string, TaskPlanRow> = {}
  for (const plan of plans.value) {
    if ((plan.task_id || '').trim().toLowerCase() === 'builtin:signin') {
      map[plan.site_code] = plan
    }
  }
  return map
})

// ───────────────────────── 计划执行状态（页面专属展示） ─────────────────────────

const lastStatusText = (row: TaskPlanRow): string => {
  if (row.running) return '执行中'
  if (!row.last_run_at) return '未执行'
  return logStatusText(row.last_status)
}

const lastStatusTagType = (
  row: TaskPlanRow,
): 'success' | 'warning' | 'danger' | 'info' | 'primary' => {
  if (row.running) return 'primary'
  if (!row.last_run_at) return 'info'
  switch (row.last_status) {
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

// ───────────────────────── 数据加载 ─────────────────────────

const loadSites = async (silent = false) => {
  if (!silent) loadingSites.value = true
  try {
    const response = await axios.get('/api/sites/tasks')
    const data = response.data?.data
    sites.value = Array.isArray(data) ? (data as SiteTaskRow[]) : []
    syncCurrentSite()
  } catch (error) {
    if (!silent) ElMessage.error(`获取站点任务失败：${errorReason(error)}`)
  } finally {
    if (!silent) loadingSites.value = false
  }
}

const loadPlans = async (silent = false) => {
  if (!silent) loadingPlans.value = true
  try {
    const response = await axios.get('/api/sites/tasks/items')
    const data = response.data?.data
    plans.value = Array.isArray(data) ? (data as TaskPlanRow[]) : []
  } catch (error) {
    if (!silent) ElMessage.error(`获取任务计划失败：${errorReason(error)}`)
  } finally {
    if (!silent) loadingPlans.value = false
  }
}

/** 拉当日签到汇总；失败只提示不阻塞列表（汇总坏了不该让整页不可用）。 */
const loadSummary = async (silent = false) => {
  // 签到页签隐藏时不再请求汇总接口，避免页面打开/刷新时白跑一次。
  if (!SIGNIN_TAB_ENABLED) return
  if (!silent) loadingSummary.value = true
  try {
    const response = await axios.get('/api/sites/tasks/signin/summary')
    const data = response.data?.data
    signinSummary.value = data && typeof data === 'object' ? (data as SigninDaySummary) : null
  } catch (error) {
    if (!silent) ElMessage.error(`获取签到汇总失败：${errorReason(error)}`)
  } finally {
    if (!silent) loadingSummary.value = false
  }
}

/** 拉今日任务执行情况；失败只提示不阻塞列表（汇总坏了不该让整页不可用）。 */
const loadTaskSummary = async (silent = false) => {
  try {
    const response = await axios.get('/api/sites/tasks/summary')
    const data = response.data?.data
    taskSummary.value = data && typeof data === 'object' ? (data as TaskDaySummary) : null
  } catch (error) {
    if (!silent) ElMessage.error(`获取今日任务执行情况失败：${errorReason(error)}`)
  }
}

const reloadAll = async () => {
  refreshing.value = true
  await Promise.all([loadSites(), loadPlans(), loadSummary(true), loadTaskSummary(true)])
  refreshing.value = false
}

// 执行是异步的：提交后轮询，直到没有 running 的行（最多 90 次 ≈ 3 分钟）
let pollTimer: number | null = null
let pollTicks = 0

const stopPolling = () => {
  if (pollTimer !== null) {
    window.clearInterval(pollTimer)
    pollTimer = null
  }
  pollTicks = 0
}

const startPolling = () => {
  stopPolling()
  pollTimer = window.setInterval(async () => {
    pollTicks += 1
    await Promise.all([loadSites(true), loadPlans(true), loadSummary(true), loadTaskSummary(true)])
    const stillRunning =
      sites.value.some((row) => row.running) || plans.value.some((row) => row.running)
    if (!stillRunning || pollTicks >= 90) {
      stopPolling()
      runningAll.value = false
      if (activeTab.value === 'logs') void loadLogs(true)
    }
  }, 2500)
}

// ───────────────────────── 站点抓取 ─────────────────────────
//
// 站点级只有「抓取」：这两个入口一律 fetch_only，只刷新任务快照、不提交领取请求。
// 为什么：配计划前必须先从站点拉一次任务列表，若这一步顺带把可领取的任务全领了，
// 用户就失去了「先看有哪些任务，再挑一个来领」的机会。领取统一由任务计划触发
// （见 runPlan → /api/sites/tasks/items/run）。

const runSite = async (row: SiteTaskRow) => {
  try {
    await axios.post('/api/sites/tasks/run', { site: row.site_code, fetch_only: true })
    row.running = true
    ElMessage.success(`已开始抓取：${row.nickname || row.site_code}（不领取）`)
    startPolling()
  } catch (error) {
    ElMessage.error(`抓取失败：${errorReason(error)}`)
  }
}

const runAllSites = async () => {
  if (!sites.value.length) return
  runningAll.value = true
  try {
    const response = await axios.post('/api/sites/tasks/run', {
      sites: sites.value.map((row) => row.site_code),
      fetch_only: true,
    })
    const started = response.data?.data?.started ?? 0
    ElMessage.success(`已开始抓取 ${started} 个站点（不领取）`)
    sites.value.forEach((row) => {
      row.running = true
    })
    startPolling()
  } catch (error) {
    runningAll.value = false
    ElMessage.error(`抓取失败：${errorReason(error)}`)
  }
}

const runPlan = async (row: TaskPlanRow) => {
  try {
    await axios.post('/api/sites/tasks/items/run', {
      site: row.site_code,
      task_id: row.task_id,
    })
    row.running = true
    ElMessage.success(`已开始执行：${row.task_name || row.task_id}`)
    startPolling()
  } catch (error) {
    ElMessage.error(`执行失败：${errorReason(error)}`)
  }
}

// ───────────────────────── 签到能力 ─────────────────────────

/**
 * 签到标签配色。
 *
 * 口径：能签还没签 = 警示（今天该处理了）；今天签完了 = 成功；
 * 「无签到」用中性色 —— 那不是一个需要处理的问题，标红只会制造焦虑。
 */
const signinTagType = (row: SiteTaskRow): 'success' | 'warning' | 'danger' | 'info' | 'primary' => {
  const signin = row.signin
  if (!signin || signin.support !== 'attendance') return 'info'
  if (signin.status === 'signed') return 'success'
  // 需浏览器代签的站用主色，和普通「待签到」的 warning 区分开。
  if (signin.browser_required) return 'primary'
  if (signin.status === 'unsigned') return 'warning'
  return 'primary'
}

/** 签到标签的悬浮说明：最近结果 + 上次签到时间 + 最近检查时间。 */
const signinTip = (row: SiteTaskRow): string => {
  const signin = row.signin
  if (!signin) return ''
  const parts: string[] = []
  if (signin.path) parts.push(`签到页 ${signin.path}`)
  if (signin.browser_required && signin.status !== 'signed') {
    parts.push('需浏览器代签：点「去签到」在新标签打开签到页，签完回来点「复查」')
  }
  if (signin.message) parts.push(signin.message)
  if (signin.last_sign_at) parts.push(`上次签到 ${signin.last_sign_at}`)
  if (signin.checked_at) parts.push(`最近检查 ${signin.checked_at}`)
  return parts.join(' · ')
}

/** 只有「已配置签到页、今天还没签、且不需要浏览器代签」才给普通「签到」按钮。
 *  browser_required 的站走「去签到 / 复查」分支，不能直接 POST /run（点了也只是再标一次 browser_required）。 */
const canSigninNow = (row: SiteTaskRow): boolean =>
  row.signin?.support === 'attendance' &&
  row.signin?.status !== 'signed' &&
  !row.signin?.browser_required

// ── 签到页签：多选与批量动作 ──

/** 桌面表格勾选变化：只记站点代码，刷新后仍按代码对齐（表格开了 reserve-selection）。 */
const onSigninSelectionChange = (rows: SiteTaskRow[]) => {
  selectedSigninCodes.value = rows.map((row) => row.site_code)
}

/** 手机卡片的勾选框：手动维护同一份代码列表。 */
const toggleSigninSelect = (siteCode: string, checked: string | number | boolean) => {
  const set = new Set(selectedSigninCodes.value)
  if (checked) {
    set.add(siteCode)
  } else {
    set.delete(siteCode)
  }
  selectedSigninCodes.value = Array.from(set)
}

const clearSigninSelection = () => {
  selectedSigninCodes.value = []
  signinTableRef.value?.clearSelection()
}

const signinSite = async (row: SiteTaskRow) => {
  try {
    await axios.post('/api/sites/tasks/signin/run', { site: row.site_code })
    row.running = true
    ElMessage.success(`已开始签到：${row.nickname || row.site_code}`)
    startPolling()
  } catch (error) {
    ElMessage.error(`签到失败：${errorReason(error)}`)
  }
}

/**
 * 浏览器代签：撞 Cloudflare Turnstile 的站点服务端签不了，
 * 这里在新标签打开签到页，让用户在自己的浏览器里完成人机验证与提交。
 * 用户在 Firefox 里本来就登录着该站，Cookie 自动带上，CF 的 JS 自动跑 Turnstile 并提交。
 */
const openBrowserSignin = (row: SiteTaskRow) => {
  const url = signinPageUrl(row)
  if (!url) {
    ElMessage.warning(`未配置签到页地址：${row.nickname || row.site_code}`)
    return
  }
  window.open(url, '_blank', 'noopener,noreferrer')
}

/**
 * 浏览器代签复查：用户在新标签完成签到后，回来点「复查」让后端用存储的 Cookie
 * 重新抓签到页，按页面真实状态判定签成没有（见 VerifyBrowserSignin）。
 * 后端结论权威：扩展/按钮回报都改不了，只认服务端读到的那一帧。
 */
const verifyBrowserSignin = async (row: SiteTaskRow) => {
  try {
    row.running = true
    const response = await axios.post('/api/sites/tasks/signin/browser_report', {
      sites: [row.site_code],
    })
    const result = response.data?.data?.results?.[0]
    const name = row.nickname || row.site_code
    if (result) {
      if (result.status === 'success') {
        ElMessage.success(`复查通过：${name} 签到成功`)
      } else if (result.status === 'skip') {
        ElMessage.info(`复查：${name} ${result.message || '今日已签到'}`)
      } else if (result.status === 'browser') {
        ElMessage.warning(`复查未通过：${name} ${result.message || '仍需在浏览器里完成验证'}`)
      } else {
        ElMessage.error(`复查失败：${name} ${result.message || ''}`)
      }
    } else {
      ElMessage.error(`复查失败：${name}`)
    }
    startPolling()
  } catch (error) {
    ElMessage.error(`复查失败：${errorReason(error)}`)
  } finally {
    row.running = false
  }
}

/** 批量签到：只对勾选的站点执行一次（后端异步跑，前端轮询状态）。 */
const signinSelected = async () => {
  const codes = [...selectedSigninCodes.value]
  if (!codes.length) {
    ElMessage.warning('先在列表里勾选要签到的站点')
    return
  }
  try {
    const response = await axios.post('/api/sites/tasks/signin/run', { sites: codes })
    const started = response.data?.data?.started ?? 0
    ElMessage.success(`已开始签到 ${started} 个站点`)
    sites.value.forEach((row) => {
      if (codes.includes(row.site_code)) row.running = true
    })
    startPolling()
  } catch (error) {
    ElMessage.error(`签到失败：${errorReason(error)}`)
  }
}

// ───────────────────────── 每日自动签到（建计划） ─────────────────────────

/** 打开弹窗：有勾选默认只给勾选的站点建，没有勾选就是全部可签到站点。 */
const openBatchSignin = () => {
  batchForm.value.scope = selectedSigninCodes.value.length ? 'selected' : 'all'
  batchVisible.value = true
}

/** 把 HH:mm 拆成 hour / minute（后端只认数字，省得两边各写一套时间解析）。 */
const splitClock = (value: string): { hour: number; minute: number } => {
  const [hourText, minuteText] = (value || '').split(':')
  const hour = Number(hourText)
  const minute = Number(minuteText)
  return {
    hour: Number.isFinite(hour) ? hour : 8,
    minute: Number.isFinite(minute) ? minute : 0,
  }
}

const submitBatchSignin = async () => {
  const { hour, minute } = splitClock(batchForm.value.time)
  const scopedCodes = batchForm.value.scope === 'selected' ? [...selectedSigninCodes.value] : []
  if (batchForm.value.scope === 'selected' && !scopedCodes.length) {
    ElMessage.warning('请先在列表里勾选要自动签到的站点')
    return
  }
  batchSaving.value = true
  try {
    const payload: Record<string, unknown> = {
      hour,
      minute,
      jitter_minutes: batchForm.value.jitter,
      overwrite: batchForm.value.overwrite,
    }
    // 传了 sites 后端就只动这批站点，范围外的计划保持原样。
    if (scopedCodes.length) payload.sites = scopedCodes
    const response = await axios.post('/api/sites/tasks/signin/plans', payload)
    ElMessage.success(response.data?.message || '已保存签到计划')
    batchVisible.value = false
    await Promise.all([loadSites(true), loadPlans(true), loadSummary(true)])
  } catch (error) {
    ElMessage.error(`保存签到计划失败：${errorReason(error)}`)
  } finally {
    batchSaving.value = false
  }
}

/** 点汇总里的站点标签 = 在签到页签按站名筛选（能力筛选放宽到全部，否则无签到的站点筛不出来）。 */
const filterBySite = (nickname: string) => {
  signinKeyword.value = nickname || ''
  signinSupportFilter.value = 'all'
  signinStatusFilter.value = ''
}

// ───────────────────────── 站点任务弹窗 ─────────────────────────

const tasksVisible = ref(false)
const currentSite = ref<SiteTaskRow | null>(null)

const openTasks = (row: SiteTaskRow) => {
  currentSite.value = row
  tasksVisible.value = true
}

/** 列表刷新后把弹窗指向最新的那一行（避免弹窗里还是旧快照）。 */
const syncCurrentSite = () => {
  if (!tasksVisible.value || !currentSite.value) return
  const latest = sites.value.find((row) => row.site_code === currentSite.value?.site_code)
  if (latest) currentSite.value = latest
}

const planOf = (task: SiteTaskItem): TaskPlanRow | undefined => {
  const siteCode = currentSite.value?.site_code || ''
  const key = taskKey(task)
  return plans.value.find((plan) => plan.site_code === siteCode && plan.task_id === key)
}

const dialogTasks = computed<DialogTaskRow[]>(() => {
  const list = currentSite.value?.tasks ?? []
  return list.map((task) => {
    const plan = planOf(task)
    return {
      ...task,
      rowKey: taskKey(task),
      planEnabled: plan?.enabled ?? false,
      planInterval: plan
        ? `${plan.interval_value || 1} ${intervalUnitText(plan.interval_unit)}`
        : '',
      planDelay: plan?.delay_minutes ?? 0,
      planRetry:
        plan && (plan.retry_max ?? 0) > 0
          ? `失败重试 ${plan.retry_interval_minutes || 5} 分 ×${plan.retry_max}`
          : '',
      planNext: plan?.next_run_at || '',
      planLastRun: plan?.last_run_at || '',
      planLastStatus: plan?.last_status || '',
    }
  })
})

/**
 * 弹窗里的动态列：取站点任务表格自己的表头（名称/指标/开始时间/结束时间/目标用户/
 * 完成奖励星焱/失败扣除星焱/认领人数/描述…）。
 *
 * 为什么不写死列：各站任务页的列不一样（星陨阁叫「完成奖励星焱」，其他站叫「奖励」），
 * 直接按站点表头渲染，站点改列也不用改前端。名称列已单独展示、状态列有固定标签，都跳过。
 */
const dialogColumns = computed<string[]>(() => {
  const result: string[] = []
  for (const task of dialogTasks.value) {
    for (const column of task.columns || []) {
      if (!result.includes(column)) result.push(column)
    }
  }
  // 名称列已在卡片/表格首列单独展示，状态用固定标签，繁体站（名稱/狀態）同样跳过。
  return result.filter((column) => !/名称|名稱|任务名|任務名|^任务$|^任務$|状态|狀態/.test(column))
})

/** 列宽：时间列和描述列给宽一点，其余紧凑。 */
const dialogColumnWidth = (label: string): number => {
  if (/描述|说明|备注/.test(label)) return 220
  if (/时间/.test(label)) return 165
  if (/指标|目标/.test(label)) return 140
  return 110
}

/** 列多了弹窗要跟着变宽，否则九列挤在一起。 */
const tasksDialogWidth = computed(() =>
  dialogColumns.value.length >= 4 ? 'min(1320px, 96vw)' : 'min(1060px, 94vw)',
)

// ───────────────────────── 任务计划设置 ─────────────────────────
const configVisible = ref(false)
const configSaving = ref(false)
const configSiteCode = ref('')
const configSiteName = ref('')
const configTaskKey = ref('')
const configTaskName = ref('')
const configForm = ref({
  enabled: true,
  /** 「此刻」：勾上就不需要选时间，保存后立即执行第 1 次 */
  run_now: false,
  first_run_at: '',
  interval_value: 1,
  interval_unit: 'day',
  delay_minutes: 0,
  retry_interval_minutes: 5,
  retry_max: 3,
})

/** 弹窗里「设置计划」：任务快照 → 计划表单。 */
const openTaskConfig = (row: DialogTaskRow) => {
  const plan = planOf(row)
  configSiteCode.value = currentSite.value?.site_code || ''
  configSiteName.value = currentSite.value?.nickname || currentSite.value?.site_code || ''
  configTaskKey.value = row.rowKey
  configTaskName.value = row.name
  configForm.value = {
    enabled: plan?.enabled ?? true,
    run_now: false,
    first_run_at: plan?.first_run_at || nextRunText(),
    interval_value: plan?.interval_value || 1,
    interval_unit: plan?.interval_unit || 'day',
    delay_minutes: plan?.delay_minutes || 0,
    retry_interval_minutes: plan?.retry_interval_minutes || 5,
    retry_max: plan?.retry_max ?? 3,
  }
  configVisible.value = true
}

/** 已设置任务列表里「设置」：计划行 → 计划表单（不需要站点快照）。 */
const openPlanConfig = (row: TaskPlanRow) => {
  configSiteCode.value = row.site_code
  configSiteName.value = row.nickname || row.site_code
  configTaskKey.value = row.task_id
  configTaskName.value = row.task_name || row.task_id
  configForm.value = {
    enabled: row.enabled,
    run_now: false,
    first_run_at: row.first_run_at || nextRunText(),
    interval_value: row.interval_value || 1,
    interval_unit: row.interval_unit || 'day',
    delay_minutes: row.delay_minutes || 0,
    retry_interval_minutes: row.retry_interval_minutes || 5,
    retry_max: row.retry_max ?? 3,
  }
  configVisible.value = true
}

/** 打开设置时的默认开始时间：给一个「将来」的时刻，避免一打开就是过去时间被折成立即执行。 */
const nextRunText = (): string => formatDateTime(new Date(Date.now() + 5 * 60_000))

/** 开始时间只能选将来：日期选择器禁掉今天之前的日期（今天的更早时刻由后端折成立即执行）。 */
const disablePastDate = (date: Date): boolean => {
  const startOfToday = new Date()
  startOfToday.setHours(0, 0, 0, 0)
  return date.getTime() < startOfToday.getTime()
}

/** 「此刻」开关：关掉时把开始时间补成一个将来的时刻，避免残留过去时间。 */
const onRunNowChange = (value: string | number | boolean) => {
  if (value === true) return
  const parsed = parseTime(configForm.value.first_run_at)
  if (!parsed || parsed.getTime() <= Date.now() + 10_000) {
    configForm.value.first_run_at = nextRunText()
  }
}

/** 预览接下来 3 次执行时间（与后端一致：第 1 次 = 开始时间，第 N 次 = 开始时间 + (N-1)×（间隔 + 延后））。 */
const previewRuns = computed(() => {
  // 「此刻」时基准就是现在：第 1 次立即执行，后面两次按间隔排。
  const first = parseTime(configForm.value.run_now ? nowText() : configForm.value.first_run_at)
  if (!first) return []
  const value = Math.max(1, Number(configForm.value.interval_value) || 1)
  const unit = configForm.value.interval_unit
  const delayMs = Math.max(0, Number(configForm.value.delay_minutes) || 0) * 60_000
  const monthMode = unit === 'month'
  const unitMs = unit === 'hour' ? 3600_000 : unit === 'week' ? 7 * 86_400_000 : 86_400_000

  // 第 k 次执行时间（k 从 1 开始）：第 1 次就是开始时间本身，之后每轮各推一个「间隔 + 延后」。
  // 月按自然月推进 + 月末夹取，天/小时/周按固定步长。
  const runAtMs = (k: number) => {
    const steps = k - 1
    return monthMode
      ? addMonthsClamped(first, value * steps).getTime() + steps * delayMs
      : first.getTime() + steps * value * unitMs + steps * delayMs
  }

  // 宽限窗口：与后端 scheduleGrace 同口径（10 分钟）——开始时间刚过一点点仍算第 1 次，
  // 不然用户把开始时间选成「现在」，填完表点保存第 1 次就被跳过了。
  const now = Date.now() - 10 * 60_000
  let skipped: number
  if (monthMode) {
    // 自然月没有固定毫秒步长：先用平均月长估算轮次，再前后修正到「第一个未到点的轮次」。
    skipped = Math.max(1, Math.floor((now - first.getTime()) / (30.44 * 86_400_000 * value)) + 1)
    while (skipped > 1 && runAtMs(skipped - 1) > now) skipped -= 1
    while (skipped < 100000 && runAtMs(skipped) <= now) skipped += 1
  } else {
    const stepMs = value * unitMs + delayMs
    if (stepMs <= 0) return []
    skipped = Math.max(1, Math.floor((now - first.getTime()) / stepMs) + 1)
    while (skipped > 1 && runAtMs(skipped - 1) > now) skipped -= 1
    while (skipped < 100000 && runAtMs(skipped) <= now) skipped += 1
  }

  const result: string[] = []
  for (let index = 0; index < 3; index += 1) {
    result.push(formatDateTime(new Date(runAtMs(skipped + index))))
  }
  return result
})

const saveConfig = async () => {
  if (!configSiteCode.value || !configTaskKey.value) return
  const runNow = configForm.value.run_now
  if (configForm.value.enabled && !runNow && !configForm.value.first_run_at) {
    ElMessage.warning('启用自动领取前请先设置开始时间，或打开「此刻」立即执行')
    return
  }
  // 开始时间只能设成将来：已到点或落在 10 秒内，保存后直接执行第 1 次（与后端同口径）。
  const parsed = runNow ? null : parseTime(configForm.value.first_run_at)
  const immediate = runNow || (!!parsed && parsed.getTime() <= Date.now() + 10_000)
  configSaving.value = true
  try {
    const response = await axios.post('/api/sites/tasks/items/config', {
      site: configSiteCode.value,
      task_id: configTaskKey.value,
      task_name: configTaskName.value,
      enabled: configForm.value.enabled,
      run_now: runNow,
      first_run_at: runNow ? '' : configForm.value.first_run_at,
      interval_value: configForm.value.interval_value,
      interval_unit: configForm.value.interval_unit,
      delay_minutes: configForm.value.delay_minutes,
      retry_interval_minutes: configForm.value.retry_interval_minutes,
      retry_max: configForm.value.retry_max,
    })
    const data = response.data?.data as TaskPlanRow | undefined
    if (!configForm.value.enabled) {
      ElMessage.success('已保存（未启用自动执行）')
    } else if (immediate) {
      ElMessage.success('已保存，正在立即执行第 1 次')
    } else {
      ElMessage.success(`已保存：${data?.next_run_at || previewRuns.value[0] || ''} 开始按计划执行`)
    }
    configVisible.value = false
    await Promise.all([loadPlans(true), loadSites(true), loadTaskSummary(true)])
    if (immediate) {
      // 立即执行是异步的：稍等再刷一次，让「正在执行 / 最近一次」及时反映出来。
      setTimeout(() => {
        void loadPlans(true)
      }, 1500)
    }
  } catch (error) {
    ElMessage.error(`保存失败：${errorReason(error)}`)
  } finally {
    configSaving.value = false
  }
}

/** 删除任务计划：只删计划本身，站点上的任务与已领取记录都不受影响。 */
const deletePlan = async (row: TaskPlanRow) => {
  const label = `${row.nickname || row.site_code} · ${row.task_name || row.task_id}`
  try {
    await ElMessageBox.confirm(
      `将删除「${label}」的自动领取计划，删除后不再按计划执行。\n站点上的任务本身、已领取记录与下载器中的种子都不受影响。`,
      '删除任务计划',
      {
        type: 'warning',
        confirmButtonText: '删除',
        cancelButtonText: '取消',
        confirmButtonClass: 'el-button--danger',
        distinguishCancelAndClose: true,
      },
    )
  } catch {
    return
  }
  try {
    await axios.delete('/api/sites/tasks/items/config', {
      params: { site: row.site_code, task_id: row.task_id },
    })
    ElMessage.success('已删除任务计划')
    await Promise.all([loadPlans(true), loadSites(true), loadTaskSummary(true)])
  } catch (error) {
    ElMessage.error(`删除失败：${errorReason(error)}`)
  }
}

/** 行内开关：启用前要求已有开始时间。 */
const onTogglePlan = async (row: TaskPlanRow) => {
  if (row.enabled && !row.first_run_at) {
    row.enabled = false
    ElMessage.warning('请先设置开始时间，再启用自动领取')
    openPlanConfig(row)
    return
  }
  try {
    await axios.post('/api/sites/tasks/items/config', {
      site: row.site_code,
      task_id: row.task_id,
      task_name: row.task_name,
      enabled: row.enabled,
      first_run_at: row.first_run_at || nowText(),
      interval_value: row.interval_value || 1,
      interval_unit: row.interval_unit || 'day',
      delay_minutes: row.delay_minutes || 0,
      retry_interval_minutes: row.retry_interval_minutes || 5,
      retry_max: row.retry_max ?? 3,
    })
    ElMessage.success(row.enabled ? '已启用自动领取' : '已暂停自动领取')
    await Promise.all([loadPlans(true), loadTaskSummary(true)])
  } catch (error) {
    row.enabled = !row.enabled
    ElMessage.error(`保存失败：${errorReason(error)}`)
  }
}

// ───────────────────────── 执行日志 ─────────────────────────

const logs = ref<TaskLogRow[]>([])
const loadingLogs = ref(false)
const logTotal = ref(0)
const logPage = ref(1)
const logPageSize = ref(20)
const logQuery = ref({
  site: '',
  task_id: '',
  status: '',
  keyword: '',
  range: [] as string[],
})

const siteOptions = computed(() => {
  const map = new Map<string, string>()
  sites.value.forEach((row) => map.set(row.site_code, row.nickname || row.site_code))
  plans.value.forEach((row) => map.set(row.site_code, row.nickname || row.site_code))
  return Array.from(map, ([code, nickname]) => ({ code, nickname })).sort((a, b) =>
    a.nickname.localeCompare(b.nickname, 'zh-CN'),
  )
})

const logTaskLabel = computed(() => {
  if (!logQuery.value.task_id) return ''
  const found = plans.value.find((plan) => plan.task_id === logQuery.value.task_id)
  return found?.task_name || logQuery.value.task_id
})

/**
 * 日志按天配色。
 *
 * 口径：一页里出现的日期按先后顺序轮流分配一个色调（5 个色轮换），
 * 所以相邻两天一定不同色；天数超过 5 天时颜色会重复，但那时中间隔了好几天，
 * 不会出现「上下挨着同色」的误读。用 computed 而不是给每行存字段：
 * 换页/换筛选后要重新分配，行数据是后端直出的，不该被前端改。
 */
const LOG_DAY_TONE_COUNT = 5

/** 日期部分（YYYY-MM-DD），后端时间串是定长的 "YYYY-MM-DD HH:mm:ss"。 */
const logDate = (row: TaskLogRow): string => (row.created_at || '').slice(0, 10) || '—'

/** 时分秒部分，日期已经单独成列，时间列只显示钟点。 */
const logClock = (row: TaskLogRow): string => (row.created_at || '').slice(11) || '—'

const logDayTones = computed(() => {
  const tones = new Map<string, number>()
  for (const row of logs.value) {
    const date = logDate(row)
    if (!tones.has(date)) tones.set(date, tones.size % LOG_DAY_TONE_COUNT)
  }
  return tones
})

/** 取某条日志所属日期的色调序号（0 ~ LOG_DAY_TONE_COUNT-1）。 */
const logDayTone = (row: TaskLogRow): number => logDayTones.value.get(logDate(row)) ?? 0

/** 给表格行挂上当天色调类，配合样式里的底色使用。 */
const logRowClassName = ({ row }: { row: TaskLogRow }): string => `log-day-tone-${logDayTone(row)}`

/**
 * 合并「日期」列：同一天的日志共用一个单元格，日期只显示一次。
 *
 * 只处理第一列（日期）：其余列每行都要显示自己的值，返回 undefined 让表格走默认。
 */
const logSpanMethod = ({
  rowIndex,
  columnIndex,
}: {
  rowIndex: number
  columnIndex: number
}): number[] | undefined => {
  if (columnIndex !== 0) return undefined
  const rows = logs.value
  const current = logDate(rows[rowIndex])
  // 和上一行同一天 → 被上面的单元格合并掉。
  if (rowIndex > 0 && logDate(rows[rowIndex - 1]) === current) return [0, 0]
  let span = 1
  while (rowIndex + span < rows.length && logDate(rows[rowIndex + span]) === current) span += 1
  return [span, 1]
}

const loadLogs = async (silent = false) => {
  if (!silent) loadingLogs.value = true
  try {
    const range = logQuery.value.range || []
    const response = await axios.get('/api/sites/tasks/logs', {
      params: {
        site: logQuery.value.site || undefined,
        task_id: logQuery.value.task_id || undefined,
        status: logQuery.value.status || undefined,
        keyword: logQuery.value.keyword || undefined,
        from: range[0] || undefined,
        to: range[1] || undefined,
        page: logPage.value,
        page_size: logPageSize.value,
      },
    })
    const data = response.data?.data
    logs.value = Array.isArray(data?.items) ? data.items : []
    logTotal.value = data?.total ?? 0
  } catch (error) {
    if (!silent) ElMessage.error(`查询执行日志失败：${errorReason(error)}`)
  } finally {
    if (!silent) loadingLogs.value = false
  }
}

const reloadLogs = () => {
  logPage.value = 1
  void loadLogs()
}

/** 当前日志筛选条件（清空接口与查询接口共用这套口径）。 */
const logFilterPayload = () => {
  const range = logQuery.value.range || []
  return {
    site: logQuery.value.site || '',
    task_id: logQuery.value.task_id || '',
    status: logQuery.value.status || '',
    keyword: logQuery.value.keyword || '',
    from: range[0] || '',
    to: range[1] || '',
  }
}

/** 当前是否带筛选（决定清空按钮的提示文案）。 */
const hasLogFilter = computed(() => {
  const payload = logFilterPayload()
  return Boolean(
    payload.site ||
      payload.task_id ||
      payload.status ||
      payload.keyword ||
      payload.from ||
      payload.to,
  )
})

const clearingLogs = ref(false)

/** 清空执行日志：有筛选就只删筛选内的，没筛选则删全部（都需二次确认）。 */
const clearLogs = async () => {
  if (clearingLogs.value) return
  const scope = hasLogFilter.value
    ? `当前筛选条件下的 ${logTotal.value} 条执行日志`
    : '全部执行日志'
  try {
    await ElMessageBox.confirm(`确定清空${scope}吗？此操作不可恢复。`, '清空执行日志', {
      type: 'warning',
      confirmButtonText: '清空',
      cancelButtonText: '取消',
      confirmButtonClass: 'el-button--danger',
    })
  } catch {
    return // 用户取消
  }
  clearingLogs.value = true
  try {
    const response = await axios.post('/api/sites/tasks/logs/clear', logFilterPayload())
    const removed = response.data?.data?.removed ?? 0
    ElMessage.success(`已清空 ${removed} 条执行日志`)
    logPage.value = 1
    await loadLogs()
  } catch (error) {
    ElMessage.error(`清空执行日志失败：${errorReason(error)}`)
  } finally {
    clearingLogs.value = false
  }
}

/** 从「已设置任务」跳到日志 Tab 并按该任务过滤。 */
const openLogs = (row: TaskPlanRow) => {
  activeTab.value = 'logs'
  logQuery.value.site = row.site_code
  logQuery.value.task_id = row.task_id
  logQuery.value.status = ''
  logQuery.value.keyword = ''
  logPage.value = 1
  void loadLogs()
}

const clearTaskFilter = () => {
  logQuery.value.task_id = ''
  reloadLogs()
}

const onTabChange = (name: string | number) => {
  if (name === 'logs' && !logs.value.length) void loadLogs()
  if (name === 'plans' && !plans.value.length) void loadPlans()
  // 签到页签的汇总与站点状态可能被后台计划改过，进来时静默刷新一次。
  if (name === 'signin') void loadSummary(true)
}

onMounted(async () => {
  syncViewport()
  window.addEventListener('resize', syncViewport)
  await Promise.all([loadSites(), loadPlans(), loadSummary(true), loadTaskSummary(true)])
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', syncViewport)
  stopPolling()
})
</script>

<style scoped>
.auto-task-view {
  display: flex;
  flex-direction: column;
  gap: 12px;
  height: 100%;
  padding: 12px;
  box-sizing: border-box;
}

.glass-rounded {
  border-radius: 12px;
}

.page-header {
  padding: 14px 18px;
  flex-shrink: 0;
}

.header-main {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
}

.header-title {
  display: flex;
  align-items: baseline;
  gap: 12px;
  flex-wrap: wrap;
}

.page-title {
  margin: 0;
  font-size: 18px;
  font-weight: 600;
}

/* 今日任务执行情况：一行计数 + 下一个执行时间，窄屏自动换行。 */
.today-summary {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.today-label {
  color: var(--el-text-color-secondary);
}

.today-stat {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 8px;
  border-radius: 10px;
  background: var(--el-fill-color-light);
  line-height: 18px;
  cursor: default;
}

.today-stat b {
  color: var(--el-text-color-primary);
  font-size: 13px;
  font-weight: 600;
}

.today-stat.is-ok {
  background: var(--el-color-success-light-9);
  color: var(--el-color-success-dark-2);
}

.today-stat.is-ok b {
  color: var(--el-color-success-dark-2);
}

.today-stat.is-fail {
  background: var(--el-color-danger-light-9);
  color: var(--el-color-danger-dark-2);
}

.today-stat.is-fail b {
  color: var(--el-color-danger-dark-2);
}

.today-stat.is-pending {
  background: var(--el-color-warning-light-9);
  color: var(--el-color-warning-dark-2);
}

.today-stat.is-pending b {
  color: var(--el-color-warning-dark-2);
}

.today-stat.is-next {
  background: var(--el-color-primary-light-9);
  color: var(--el-color-primary-dark-2);
}

.today-stat.is-next b {
  color: var(--el-color-primary-dark-2);
}

.today-stat.is-muted,
.today-empty {
  color: var(--el-text-color-secondary);
}

/* 悬浮提示里的任务明细：每条一行，长文案自动折行。 */
.tip-line {
  max-width: 320px;
  line-height: 1.5;
  word-break: break-all;
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}

.header-stat {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.header-stat b {
  color: var(--el-text-color-primary);
}

.task-tabs {
  display: flex;
  flex-direction: column;
  flex: 1 1 0;
  min-height: 0;
}

.task-tabs :deep(.el-tabs__header) {
  flex-shrink: 0;
  margin-bottom: 8px;
}

.task-tabs :deep(.el-tabs__content) {
  flex: 1 1 0;
  min-height: 0;
}

.task-tabs :deep(.el-tab-pane) {
  height: 100%;
  box-sizing: border-box;
}

.tab-badge {
  margin-left: 4px;
  vertical-align: middle;
}

.tab-pane-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  height: 100%;
  min-height: 0;
}

.tab-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 8px 12px;
  flex-shrink: 0;
}

.toolbar-left,
.toolbar-right {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.toolbar-hint {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.search-input {
  width: 200px;
}

.filter-select {
  width: 160px;
}

.filter-select.narrow {
  width: 120px;
}

.filter-datetime {
  max-width: 380px;
}

.table-card {
  display: flex;
  flex-direction: column;
  flex: 1 1 0;
  min-height: 0;
  padding: 8px;
  overflow: hidden;
}

.card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 2px 6px 8px;
  flex-shrink: 0;
  flex-wrap: wrap;
}

.card-head-left,
.card-head-right {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.card-title {
  font-size: 13px;
  font-weight: 600;
}

.card-hint {
  font-size: 11px;
  color: var(--el-text-color-secondary);
}

.empty-hint {
  margin: 10px 0 0;
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.table-body {
  flex: 1;
  min-height: 0;
}

.site-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.site-name {
  font-weight: 600;
}

/* 签到列：标签 + 行内「签到」文字按钮，窄列也要能换行。 */
.signin-cell {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  flex-wrap: wrap;
}

/* 当日签到汇总条：一句人话 + 失败/待签/成功三组站点标签（点标签即按站名筛选）。 */
.signin-summary {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 14px;
  flex-shrink: 0;
  border: 1px solid var(--el-border-color-lighter);
  background: var(--el-fill-color-blank);
}

.summary-head {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.summary-title {
  font-weight: 600;
  font-size: 13px;
}

.summary-date {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.summary-text {
  font-size: 13px;
  color: var(--el-text-color-primary);
}

.summary-refresh {
  margin-left: auto;
}

.summary-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.summary-label {
  font-size: 12px;
  color: var(--el-text-color-secondary);
  min-width: 28px;
}

.summary-label.is-fail {
  color: var(--el-color-danger);
}

.summary-label.is-ok {
  color: var(--el-color-success);
}

.summary-tag {
  cursor: default;
}

.summary-tag.is-clickable {
  cursor: pointer;
}

.summary-more {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

/* 站点名即站点任务页入口（新窗口打开）：保持文字观感，hover 才出现下划线。 */
.site-detail-link {
  color: inherit;
  text-decoration: none;
  cursor: pointer;
}

.site-detail-link:hover {
  color: var(--el-color-primary);
  text-decoration: underline;
}

/* 站点没配域名时 href 为空，退化成纯文本，别给可点手型。 */
.site-detail-link:not([href]),
.site-detail-link:not([href]):hover {
  cursor: default;
  color: inherit;
  text-decoration: none;
}

.dialog-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.detail-entry {
  font-size: 12px;
  color: var(--el-color-primary);
  text-decoration: none;
}

.detail-entry:hover {
  text-decoration: underline;
}

.site-code {
  font-size: 11px;
  color: var(--el-text-color-secondary);
}

.running-icon {
  color: var(--el-color-primary);
}

.plan-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.plan-cell.is-center {
  align-items: center;
}

.plan-main {
  font-size: 12px;
}

.plan-sub {
  font-size: 11px;
  color: var(--el-text-color-secondary);
}

/* 重试状态用警示色：失败重试期间下次时间不在正常序列上，容易被误读成「计划跑偏」。 */
.plan-sub.is-retry,
.mobile-meta .is-retry {
  color: var(--el-color-warning);
}

.status-cell {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
}

.result-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.result-message {
  font-size: 11px;
  color: var(--el-text-color-secondary);
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.log-message {
  font-size: 12px;
  color: var(--el-text-color-regular);
}

/* ───────── 执行日志：按天配色 ─────────
   5 个色调轮换，相邻两天一定不同色。每个色调同时定义「行底色」与「圆点色」，
   行类与日期标签共用 log-day-tone-N 这个类名，所以只在这里维护一份色板。 */
:deep(.log-day-tone-0) {
  --log-day-bg: #e8f1ff;
  --log-day-color: #409eff;
}

:deep(.log-day-tone-1) {
  --log-day-bg: #e6f8ea;
  --log-day-color: #2fa84f;
}

:deep(.log-day-tone-2) {
  --log-day-bg: #ffeed6;
  --log-day-color: #d98b1c;
}

:deep(.log-day-tone-3) {
  --log-day-bg: #efe7ff;
  --log-day-color: #8b5cf6;
}

:deep(.log-day-tone-4) {
  --log-day-bg: #ddf5f4;
  --log-day-color: #10a8a4;
}

/* 表格行底色：挂在 td 上（EP 的斑马纹/悬停也是改 td 背景，挂 tr 会被盖掉）。 */
.log-table :deep(.el-table__row[class*='log-day-tone-'] > td.el-table__cell) {
  background-color: var(--log-day-bg);
}

/* 悬停时在同色系上加深一档，既保留当天的颜色，又能看出鼠标在哪一行。 */
.log-table :deep(.el-table__row[class*='log-day-tone-']:hover > td.el-table__cell) {
  background-color: color-mix(in srgb, var(--log-day-bg) 82%, var(--log-day-color));
}

/* 合并后的日期单元格：左侧一条同色竖线，把「这一天的分组」画出来。 */
.log-table :deep(.el-table__row[class*='log-day-tone-'] > td.el-table__cell:first-child) {
  border-left: 3px solid var(--log-day-color);
}

.log-day {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 600;
  color: var(--log-day-color, var(--el-text-color-primary));
  white-space: nowrap;
}

.log-day-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--log-day-color, var(--el-color-primary));
}

/* 移动端卡片：左侧同色竖条 + 日期圆点，滚动时也能看出换了一天。 */
.log-mobile-card {
  border-left: 3px solid var(--log-day-color, transparent);
}

.is-warn {
  color: var(--el-color-warning);
}

.muted {
  color: var(--el-text-color-secondary);
  font-size: 11px;
}

.time-text {
  font-size: 12px;
}

.dialog-summary {
  display: flex;
  align-items: center;
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 10px;
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.config-task-name {
  margin-bottom: 12px;
  padding: 8px 12px;
  border-radius: 8px;
  background: var(--el-fill-color-light);
  font-size: 13px;
  font-weight: 600;
}

.config-datetime {
  flex: 1;
}

.config-number {
  width: 130px;
}

/* 「失败重试」一行要塞两个数字框 + 三段说明，窄一点才不换行。 */
.config-number.is-retry {
  width: 96px;
  margin-left: 4px;
}

.retry-alert {
  margin-top: 8px;
}

.config-unit {
  width: 90px;
  margin-left: 8px;
}

.form-hint {
  font-size: 11px;
  color: var(--el-text-color-secondary);
}

.form-hint.inline {
  margin-left: 8px;
}

.preview-box {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  margin-bottom: 12px;
  border-radius: 8px;
  background: var(--el-fill-color-light);
}

.preview-title {
  font-size: 12px;
  font-weight: 600;
}

.preview-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.preview-item {
  font-size: 12px;
  color: var(--el-text-color-regular);
}

/* 「立即执行」占位：与后面三个时间区分开，避免被当成某一轮的具体时刻 */
.preview-item.is-immediate {
  color: var(--el-color-primary);
  font-weight: 600;
}

/* 开始时间一行：此刻开关 + 时间选择器 */
.start-time-row {
  display: flex;
  align-items: center;
  gap: 12px;
  width: 100%;
}

/* ───────────── 移动端卡片 ─────────────
   桌面是满屏表格（height:100%），手机上一列都看不全；
   ≤768px 改为自然文档流 + 卡片列表：字段竖排、长文本换行、操作按钮整行可点。 */
.mobile-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 2px;
}

.mobile-list.is-dialog {
  max-height: 62vh;
}

.mobile-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: 10px;
  background: var(--el-fill-color-blank);
}

.mobile-card-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.mobile-card-title {
  flex: 1 1 auto;
  min-width: 0;
  font-size: 13px;
  font-weight: 600;
  line-height: 1.4;
  word-break: break-word;
}

.mobile-meta {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.mobile-note {
  font-size: 12px;
  line-height: 1.5;
  color: var(--el-text-color-regular);
  word-break: break-word;
}

.mobile-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 2px;
}

.mobile-actions .el-button {
  flex: 1 1 0;
  margin-left: 0;
}

.mobile-actions.is-inline {
  justify-content: space-between;
  padding-top: 6px;
  border-top: 1px dashed var(--el-border-color-lighter);
}

/* 任务明细：站点原表头 → label/value 两列网格 */
.kv-grid {
  display: grid;
  grid-template-columns: minmax(72px, auto) minmax(0, 1fr);
  gap: 4px 10px;
  font-size: 12px;
  line-height: 1.5;
}

.kv-label {
  color: var(--el-text-color-secondary);
  white-space: nowrap;
}

.kv-value {
  color: var(--el-text-color-primary);
  word-break: break-word;
  white-space: pre-wrap;
}

@media (max-width: 768px) {
  .auto-task-view {
    /* 手机上让整页纵向滚动，而不是固定高度 + 表格内部滚动。
       flex: 0 0 auto 必须写：父级 .main-content 是 flex 容器，
       默认 flex-shrink:1 会把这块压回一屏高，溢出的卡片被裁掉、滚不到。 */
    flex: 0 0 auto;
    height: auto;
    min-height: 0;
    padding: 8px;
    gap: 8px;
  }

  .page-header {
    padding: 10px 12px;
  }

  .page-title {
    font-size: 16px;
  }

  /* Element Plus 的 .el-tabs__content 默认 flex:1 1 0 + overflow:hidden，
     在「页面高度 auto」的移动端布局里会把内容区算成 0 高并裁掉，
     所以这里连 flex / overflow 一起重置，让内容自然撑高、由外层滚动。 */
  .task-tabs,
  .task-tabs :deep(.el-tabs__content),
  .task-tabs :deep(.el-tab-pane),
  .tab-pane-body {
    flex: none;
    height: auto;
    min-height: 0;
  }

  .task-tabs :deep(.el-tabs__content) {
    overflow: visible;
  }

  .table-card {
    flex: 0 0 auto;
    padding: 6px;
  }

  .table-body {
    height: auto;
  }

  .mobile-list {
    flex: none;
    overflow: visible;
  }

  /* 工具栏：输入框/下拉/日期占满整行，按钮等分 */
  .tab-toolbar {
    flex-direction: column;
    align-items: stretch;
    gap: 8px;
  }

  .toolbar-left,
  .toolbar-right {
    width: 100%;
  }

  .search-input,
  .filter-select,
  .filter-select.narrow,
  .filter-datetime {
    width: 100%;
    max-width: none;
  }

  .toolbar-right .el-button {
    flex: 1 1 0;
  }

  .dialog-summary {
    gap: 8px;
  }

  /* 弹窗已 append-to-body，挂在 body 上，scoped 的 data-v 祖先匹配不到，
     这类针对弹窗内部的样式统一用 :global + 弹窗自身 class 限定。 */
  :global(.task-list-dialog .el-dialog__header),
  :global(.task-config-dialog .el-dialog__header) {
    /* 全屏弹窗的 .el-dialog 是 overflow:auto，头部会随内容滚出去；
       改成 sticky 固定在顶部，滚到哪儿关闭按钮都在 */
    position: sticky;
    top: 0;
    z-index: 3;
    margin-right: 0;
    padding: calc(10px + env(safe-area-inset-top, 0px)) 44px 10px 12px;
    background: var(--el-bg-color);
    border-bottom: 1px solid var(--el-border-color-lighter);
  }

  :global(.task-list-dialog .el-dialog__headerbtn),
  :global(.task-config-dialog .el-dialog__headerbtn) {
    /* 关闭按钮跟着 sticky 头部走，别被刘海/状态栏压住 */
    top: calc(10px + env(safe-area-inset-top, 0px));
    right: 8px;
    width: 32px;
    height: 32px;
  }

  :global(.task-list-dialog .el-dialog__body),
  :global(.task-config-dialog .el-dialog__body) {
    padding: 10px 12px calc(12px + env(safe-area-inset-bottom, 0px));
  }

  :global(.task-list-dialog .el-dialog__title),
  :global(.task-config-dialog .el-dialog__title) {
    font-size: 15px;
    line-height: 24px;
  }

  /* 全屏弹窗里让卡片跟着页面滚，避免内层再套一层滚动 */
  .mobile-list.is-dialog {
    max-height: none;
  }

  :global(.task-config-dialog .el-form-item__content) {
    flex-wrap: wrap;
    gap: 6px;
  }

  :global(.task-config-dialog .config-datetime),
  :global(.task-config-dialog .config-number),
  :global(.task-config-dialog .config-unit) {
    width: 100%;
    flex: 1 1 auto;
    margin-left: 0;
  }

  /* 「此刻」开关 + 时间选择器在窄屏改竖排 */
  :global(.task-config-dialog .start-time-row) {
    flex-wrap: wrap;
    width: 100%;
  }

  /* 移动端表单标签窄一点，给输入框留宽度 */
  :global(.task-config-dialog .el-form-item__label) {
    width: 72px !important;
  }
}
</style>
