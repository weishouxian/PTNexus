# PTNexus 签到功能测试清单（静态清单版）

> 覆盖范围：签到入口静态清单（`signin_targets.go`）、签到执行（页面模式 / AJAX 模式 / JWT API 模式）、状态落库（`site_signin_caps` + `site_task_states.signin_*`）、一键建每日计划、当日签到汇总，以及「签到」独立页签的交互。
> 记录时间：2026-12-01（第二次改动）　基线：v4.0.22 工作区改动，未发版
> 状态图例：✅ 本地已执行通过　⬜ 待执行（需真实站点/人工确认）　⚠️ 已知问题

**与上一版（探测版）的关键差异**：签到能力不再探测。站点 → 签到页/接口的映射由用户指定、维护在 `server/internal/service/sitetask/signin_targets.go` 里，代码只负责「打开这个页面 → 找到签到动作 → 提交」。因此：

- `POST /api/sites/tasks/signin/probe`、`GET /api/sites/tasks/signin/caps` 两个接口**已删除**；`ProbeSignin` / `SigninCaps` / `probeSigninPage` / `signinPathCandidates` / `overlaySigninCaps` 等实现一并移除。
- 能力只有两档：`attendance`（清单里有）/ `none`（清单里没有），不再有 `task`（签到在任务中心）与 `unknown`（未探测）。
- 前端「签到」页签去掉探测按钮，筛选档位改为「只看可签到 / 未配置签到页 / 全部站点」。

---

## 一、本地已执行的自动化验证

| 命令 | 范围 | 结果 |
|---|---|---|
| `cd server && go build ./...` | 全后端编译 | ✅ 通过 |
| `cd server && go vet ./...` | 全后端静态检查 | ✅ 通过 |
| `cd server && go test ./internal/service/sitetask/ ./internal/repository/` | 签到清单/执行/汇总/计划 + 能力表仓储 + 删站联动清理 | ✅ 全通过（签到相关 35 例 + 仓储 5 例） |
| `cd webui && pnpm run type-check` | 前端类型 | ✅ 通过 |
| `cd webui && pnpm exec eslint src/views/AutoTaskView.vue src/utils/siteTask.ts` | 改动文件 lint | ✅ 0 问题 |
| `cd webui && pnpm exec prettier --check src/views/AutoTaskView.vue src/utils/siteTask.ts` | 改动文件格式 | ✅ 通过 |

一键复跑：

```bash
cd server && go build ./... && go vet ./... \
  && go test ./internal/service/sitetask/ ./internal/repository/ -v \
     -run 'Signin|ParseSignin|ExecuteSignin|LoadSignin|BuildSpec|ResolveSignin|InterpretSignin|IsSignin|DeleteSite'
cd webui && pnpm run type-check && pnpm exec eslint src/views/AutoTaskView.vue src/utils/siteTask.ts
```

---

## 二、自动化用例逐条清单

### A. 静态清单查询 —— `signinSpecFor` / `signinSupportOf` / `signinSpecPath`（signin_targets.go）

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-01 | `TestSigninSpecForNormalizesCode` | 站点代码大小写、首尾空格都不敏感（`zmpt` / ` ZMPT ` / `ZmPt` 都能查到）；空串与不存在的代码返回 `ok=false` | ✅ |
| S-02 | `TestSigninSpecForEveryEntryHasURL` | 清单至少 30 条；每条 `URL` 非空（空 URL 等于没配置）；`Method` 只允许空 / GET / POST；清单 key 必须是「小写去空格」形式，否则运行时永远查不到 | ✅ |
| S-03 | `TestSigninSupportOf` | 清单里有的站 → `attendance`；没有 → `none`（不再有第三档） | ✅ |
| S-04 | `TestSigninSpecPath` | `https://zmpt.cc/attendance.php` → `/attendance.php`；SPA hash `/#/user/growth` → `/#/user/growth`；裸域名 → `/` | ✅ |
| S-05 | `TestSigninSpecsForSpecialSites` | 好大：`POST` + `action=sign_in` + `X-Requested-With: XMLHttpRequest` + 不走 JWT 分支；sunnypt：`POST` + `TokenFromCredential=true` + URL 为 `api.sunnypt.top/api/v1/attendance/check-in` | ✅ |

### B. 状态快照口径 —— `signinSnapshotFor` / `signinLabel` / `signinSnapshotOf`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-06 | `TestSigninSnapshotForUsesSpec` | ① 已移出清单的站，即使旧行残留 `attendance`+`signed`，也要归成 `none` 且状态清空；② 清单里有 + 能力表有记录 → 状态取能力表，`path` 缺省时用清单补齐，`last_sign_at` 带上；③ 清单里有但从没执行过 → 「可签到」（**不能**再出现「未探测」） | ✅ |
| S-07 | `TestSigninLabelAndSnapshot` | 文案映射：已签→「今日已签到」、可签/未知→「可签到」、none/空→「无签到」；能力为 `none` 时残留的 `signed` 必须被抹成 `unknown`（否则显示「无签到 / 今日已签到」自相矛盾） | ✅ |
| S-08 | `TestSigninTaskRowFromSnapshotHiddenWhenNoSupport` | 只有 `attendance` 才生成 `builtin:signin` 任务行且 `StatusText=可签到`；`none` / 空快照不生成 | ✅ |
| S-09 | `TestIsSigninPlan` | `builtin:signin` 大小写与空格都能识别；`builtin:scratch`（刮刮乐）不得被当成签到 | ✅ |

### C. 页面解析 —— `parseSigninPage`（signin.go）

| 编号 | 用例 | 输入样本 | 断言要点 | 结果 |
|---|---|---|---|---|
| S-10 | `TestParseSigninPageSigned` | 已签到的 `attendance.php`（只有文案、无按钮） | `status=signed` | ✅ |
| S-11 | `TestParseSigninPageForm` | POST 表单 + `action`/`csrf_token` 隐藏域 | `status=unsigned`、`method=POST`、隐藏域值完整；**无名提交按钮的 `btn` 不得进表单数据** | ✅ |
| S-12 | `TestParseSigninPageLink` | `<a href="attendance.php?action=sign">立即签到</a>` | `method=GET`、URL 带 `action=sign` | ✅ |
| S-13 | `TestParseSigninPageNoSignin` | 只有种子/论坛导航 + 搜索表单 | `Action=nil`（搜索按钮不能误判成签到按钮） | ✅ |
| S-14 | `TestParseSigninPageNavLinkOnly` | 页面仅一条导航「签到」链接 | 判 `attendance`，且**不得**判成 `signed` | ✅ |

### D. 打开签到页 —— `loadSigninPage`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-15 | `TestLoadSigninPageParsesForm` | 本地 `httptest` 服务收包：`Cookie` 原样带上；解析出 `csrf_token`；`path`/`page_url` 回填 | ✅ |
| S-16 | `TestLoadSigninPageKeepsSupportWithoutAction` | 页面打开了但没有签到入口 → 仍为 `attendance`（能力来自清单，不因解析失败降级），`Action=nil` | ✅ |
| S-17 | `TestLoadSigninPageErrors` | HTTP 404 → 报错；返回登录页 → 报错且文案含「登录态已失效」 | ✅ |

### E. 动作提交 —— `executeSigninAction` / `buildSpecSigninAction` / `resolveSigninToken`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-18 | `TestExecuteSigninActionPostsHiddenFields` | `Cookie` 透传、`Referer=签到页`、`Content-Type=urlencoded`、请求体含隐藏域；页面返回「签到成功」判 `signed` | ✅ |
| S-19 | `TestExecuteSigninActionRejectsCrossHost` | 表单指向外域（`evil.test`）直接报错，**绝不带 Cookie** | ✅ |
| S-20 | `TestExecuteSigninActionOmitsCookieForJWT` | `omitCookie=true` 时不发 `Cookie` 头，只发 `Authorization: Bearer …`；JSON 响应判 `signed` | ✅ |
| S-21 | `TestBuildSpecSigninActionForHDArea` | 好大：`POST`、`form.action=sign_in`、`X-Requested-With` 在、`omitCookie=false`（仍走 Cookie） | ✅ |
| S-22 | `TestBuildSpecSigninActionForSunnyJWT` | sunnypt：`Authorization: Bearer <JWT>`、`omitCookie=true`；凭据为空时报「缺少签到令牌」而不是发空头 | ✅ |
| S-23 | `TestResolveSigninToken` | 三种填法都能取出 JWT：裸 JWT / `Authorization: Bearer xxx` / Cookie 串里的 `token`·`access_token`；纯 Cookie（`uid=1`）返回空 | ✅ |

### F. JSON 响应判定 —— `interpretSigninJSON`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-24 | `TestInterpretSigninJSON` | `success=true/false`、`ret=0/1`、`code=0`、`errno=1`、`status=ok/fail` 各归各位；只有文案时按关键字判（「签到成功」→ signed）；无法判定的 JSON 归 `unsigned` 并带说明；非 JSON / 坏 JSON 返回 `ok=false` 交给 HTML 解析 | ✅ |

### G. 执行入口 —— `signinOnce`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-25 | `TestSigninOnceSkipsUnconfiguredSite` | 清单里没有的站 → `skip`（**不是 fail**，标红只会让人以为工具坏了），能力表落 `none` + `last_result=skip` | ✅ |

### H. 状态落库 —— `saveSigninState` / `site_signin_caps`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-26 | `TestSaveSigninStateTracksCounts` | 只打开页面不累计 `sign_count`；真签成才 +1 并写 `last_sign_at`/`last_result=success`；同一秒重复写入不重复计数；能力降级 `none` 时清空 `path`/`method`、状态归 `unknown`，审计时间（`probed_at`/`created_at`）不变 | ✅ |
| S-27 | `TestSaveSigninCapUpsertKeepsProbedAt`（repository） | 按 `site_code` upsert：二次写入是更新同一行（ID 不变）；`probed_at`/`created_at` 不被覆盖；全表仍只有一行 | ✅ |
| S-28 | `TestListSigninCapsOrdersByNickname`（repository） | 清单按昵称升序 | ✅ |
| S-29 | `TestDeleteSigninCap`（repository） | 删除后 `GetBySiteCode` 返回空结构（不留脏行） | ✅ |
| S-30 | `TestDeleteSiteClearsSigninCap`（repository） | 删除站点后该站能力行消失，**其他站的行与累计统计不受影响** | ✅ |
| S-31 | `TestDeleteSiteMissingIDKeepsCaps`（repository） | 删不存在的 id：`deleted=false` 且不报错，不误删任何能力行 | ✅ |

### I. 当日汇总 —— `buildSigninDaySummary` / `signinSummaryText`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-32 | `TestBuildSigninDaySummaryCounts` | 3 个 attendance 站 + 2 个非 attendance 站（`none` 与空值）→ `total=3, success=1, failed=1, pending=1`；文案精确等于「签到成功 1 个站，失败 1 个站（星陨阁），待签到 1 个站」 | ✅ |
| S-33 | `TestBuildSigninDaySummaryLatestLogWins` | 同日 08:01 失败 + 08:06 成功 → 判成功（以最后一条日志为准） | ✅ |
| S-34 | `TestBuildSigninDaySummarySkipSignedCountsAsSuccess` | `skip` 且文案含「已签」→ 算成功，不刷失败 | ✅ |
| S-35 | `TestBuildSigninDaySummaryFromStateWhenNoLog` | 无当天日志时回落 `signin_last_at`；跨天不误判 | ✅ |
| S-36 | `TestSigninSummaryTextEmpty` | 无可签到站点时兜底文案指向 `signin_targets.go`（不再引导「去探测」） | ✅ |
| S-37 | `TestSigninSummaryTextTruncatesNames` | 失败 10 站时名字截断为「等 10 站」，不撑爆横条 | ✅ |

### J. 一键建计划 —— `nextSigninRunTime` / `normalizeSigninBatchInput` / `signinBatchMessage`

| 编号 | 用例 | 断言要点 | 结果 |
|---|---|---|---|
| S-38 | `TestNextSigninRunTime` | 07:00 → 当天 08:00~08:10；09:00（基准已过）→ 次日 08:00~08:10；`jitter=0` 严格 08:00:00 | ✅ |
| S-39 | `TestNormalizeSigninBatchInputDefaults` | 空 body → 08:00 / jitter 10 / enabled；显式传 `0:00` 与 `0` 延后**必须生效**（`*int` 指针语义：nil 才是「没传」） | ✅ |
| S-40 | `TestSigninBatchMessage` | 提示语含「已设置 3 个签到计划」「08:00–08:10 随机」「保留 2 个已有计划」「跳过 5 个未配置签到页的站点」 | ✅ |

---

## 三、手工验证清单（真实站点，本地无 Cookie 未执行）

前置：站点管理中目标站已配好 Cookie（sunnypt 例外，见 H-06）；浏览器打开「站点任务」页 →「签到」页签。

### 清单覆盖与筛选

| 编号 | 步骤 | 预期 | 失败时抓什么 |
|---|---|---|---|
| H-01 | 打开「签到」页签（默认筛选「只看可签到」） | 只列出清单里的站点；每行标签为「可签到」或「今日已签到」；**不应出现「未探测」** | 若某站显示「无签到」但你确认它在清单里 → 核对 `sites.site` 与 `signin_targets.go` 的 key（昵称≠代码：屌丝=`ds`、星陨阁=`xingyunge`、柠檬不甜=`lemon`） |
| H-02 | 切到「未配置签到页」 | 列出清单外的站点，标签「无签到」，操作列显示「—」 | — |
| H-03 | 点顶部「今日签到」横条里的失败站名标签 | 关键字被填入并切到「全部站点」，列表按该站名过滤 | — |

### 执行（页面模式）

| 编号 | 步骤 | 预期 | 失败时抓什么 |
|---|---|---|---|
| H-04 | 行内点「签到」（当日未签的站，如 zmpt） | 状态转「今日已签到」，`site_task_logs` 里 `status=success`，站点魔力/积分实际增加 | 报「签到页上没有识别到签到入口」→ 把该页 HTML 片段发出来（按钮文案要补关键字） |
| H-05 | 对已签到的站再点一次 | `skip`，文案含「已签」，**不记失败** | — |
| H-06 | 对 sunnypt 执行签到（站点 Cookie 字段填登录 JWT，形如 `eyJ...`） | `Authorization: Bearer` 请求成功；若填的是 `uid=1` 这种 Cookie → 报「缺少签到令牌」 | 抓 `签到成功 site=... url=https://api.sunnypt.top/...` 日志与接口原始响应 |
| H-07 | 对好大（hdarea）执行签到 | `POST https://hdarea.club/sign_in.php`，body `action=sign_in`，带 `X-Requested-With` | 返回 HTML 而非 JSON 时看 `签到结果无法确认：...` 里的响应片段 |
| H-08 | 故意把某站 Cookie 改错后点「签到」 | 失败文案含「登录态已失效」，标签保持「可签到」（不降级成「无签到」） | 若显示「无签到」→ 回归 S-06 逻辑 |
| H-09 | 勾选 3 个站 → 点「立即签到（3）」 | 提示「已开始签到 3 个站点」；只有这 3 站变 `running` | `started` 为 0 时的 400 文案（站点锁/并发槽占满） |

### 一键建计划

| 编号 | 步骤 | 预期 | 失败时抓什么 |
|---|---|---|---|
| H-10 | 点「设置自动签到」→ 范围「全部可签到站点」→ 不改参数确认 | 提示「已设置 N 个签到计划（每天 08:00–08:10 随机执行）」；`no_support` = 清单外站数 | 返回体 `data` 全字段 |
| H-11 | 只勾选 2 个站 → 范围「勾选的站点」→ 确认 | 只给这 2 站建计划，其余站计划不变 | 是否误动其他站（`sites` 过滤失效） |
| H-12 | 查 `site_task_configs` 里 `task_id=builtin:signin` 的行 | `interval_unit=day`、`delay_minutes=0`、各站 `first_run_at` 落在 08:00~08:10 且互不相同 | ⚠️ 若 `delay_minutes≠0` → 随机延后被算成「每轮累计」，一个月后会漂到下午 |
| H-13 | 再点一次（不开「已有计划」开关） | 提示「保留 N 个已有计划」，计划时间不变 | — |
| H-14 | 开「已有计划」再建 | `updated=N`，时间重新按今天排期 | — |
| H-15 | 自定义 20:00 / 延后 0 分钟 | 所有站同一时刻 20:00:00 执行 | 传 0 被当成默认 08:00 → 指针语义被破坏 |

### 到点与汇总

| 编号 | 步骤 | 预期 | 失败时抓什么 |
|---|---|---|---|
| H-16 | 把某站计划 `first_run_at` 改到 1~2 分钟后，等待 | 到点自动执行，写 `site_task_logs`，`signin_last_at` 更新 | 调度日志、24h 回收门限 |
| H-17 | 刷新页面看「今日签到」横条 | 「签到成功 X 个站，失败 Y 个站（站名…），待签到 Z 个站」，三组标签可点 | 实际签上却被判失败 → 发 tooltip 里那句 message |
| H-18 | `GET /api/sites/tasks/signin/summary?date=<昨天>` | 返回昨日数据；非法日期（如 `2026-13-01`）返回 400 | — |
| H-19 | 确认 `POST /api/sites/tasks/signin/probe`、`GET /api/sites/tasks/signin/caps` 已 404 | 两个旧接口不再存在（前端也不再调用） | 若仍 200 → 后端没更新到含本次改动的版本 |

### 执行历史表（site_signin_caps）

| 编号 | 步骤 | 预期 | 失败时抓什么 |
|---|---|---|---|
| H-20 | 执行若干次后查 `SELECT site_code,support,path,status,probe_count,sign_count,last_result,last_sign_at FROM site_signin_caps ORDER BY nickname` | 每个执行过的站一行；`support` 与页面标签一致；`probe_count` 每次执行 +1；`probed_at` 只在首次写入时落定 | 执行了但表里没行 → 看 `写入签到能力失败 site=... err=...` |
| H-21 | 手动签到成功后再查该行 | `sign_count` +1、`last_result=success`；同日重复签到（skip）不增加 `sign_count` | `sign_count` 涨得比实际次数快 → 同秒去重失效 |
| H-22 | 在站点管理删掉一个有签到记录的站 | `site_signin_caps` 里该站行消失，其他站不变 | 看 `清理站点签到能力记录失败 site=... err=...`（只告警不阻断删除） |

---

## 四、相邻链路回归

| 编号 | 回归点 | 为什么会被碰到 | 预期 |
|---|---|---|---|
| R-01 | 站点任务列表 | `List` 的 `signin` 字段改为「清单为准 + 能力表补历史」 | 原有任务行、`plan_count`、`claimable_count` 不变；无签到站不多出空行 |
| R-02 | 普通任务领取 | `runTaskPlans` 分派顺序 scratch → draw → signin → rest 未变 | 普通任务仍能抓 `task.php` 并领取 |
| R-03 | 刮刮乐 / 幸运大转盘 | 同一处分派 | 两个内置动作仍能执行，日志 task_id 不串 |
| R-04 | 任务抓取落库 | `saveSiteSnapshot` 「先重读再合并」 | `tasks_json`、`tasks_fetched_at` 正常更新，不覆盖签到列 |
| R-05 | 任务计划保存 | `validateSigninPlan` 改为查 `signinSpecFor` | 非 `builtin:signin` 计划行为不变；对清单外站点建签到计划被拒，提示「该站点未配置签到页…」 |
| R-06 | 老库升级 | `site_task_states` 的 `signin_*` 列与 `site_signin_caps` 表仍在 | 启动不报错；老数据里 `task`/`unknown` 历史值被归一成 `none`/`unknown`，页面不出现「未探测」 |
| R-07 | 执行日志分页与清空 | 仓储 `ListLogsBetween`（汇总专用） | 分页、清空仍正常 |
| R-08 | 删除站点 | `DeleteSite` 联动清理能力表 | 删除仍返回「站点已成功删除」；删除不存在的 id 仍返回失败提示而不报错 |

---

## 五、已知问题与未覆盖项

- **P-01** 真实站点验证未执行（本地无 Cookie），第二节全部为离屏样本 / 本地 `httptest`。
- **P-02** 野马（`yemapt`）签到接口未定位：站点是 umi SPA，页面里没有可提交表单，`/api/user/checkIn` 等猜测接口在无鉴权时统一返回 `{"success":false,"showType":0}`，无法确认。清单里已登记 URL 并加 `Note`，待补 `Method/Body/Headers` 后才能签到（当前执行会报「签到页上没有识别到签到入口」）。
- **P-03** 猪猪（`piggo`）签到在 `/calendar` 日历页，依赖页面解析；若日历页是前端渲染（无服务端表单），同样需要补接口。
- **P-04** 52pt 的签到页是 `bakatestfinal.php`（非标准入口），已按用户口径登记；若该页改版需同步改 URL。
- **P-05** 不支持需要验证码 / Cloudflare 盾 / 雷池挑战的站点 —— 只处理纯表单、链接与已声明的接口。
- **P-06** 判定「签到成功」仍依赖响应文案关键字（HTML 场景），未命中的站会报「站点未确认签到」（失败但可能实际已签）。JSON 场景已按字段判定（S-24），建议优先给接口型站点补 `Method/Body`。
- **P-07** 计划时间依赖 `Asia/Shanghai`（`taskLocation()`，取不到时回落固定 UTC+8）；容器时区异常会导致到点偏差。
- **P-08** 前端只做了 `type-check` + lint，没有 UI 自动化用例；签到页签、批量操作、建计划弹窗靠 H-01~H-19 人工确认。
- **P-09 ⚠️ 既有失败（与本次改动无关）**：`server/internal/service/settings` 的 `TestMenuVisibilityDefaultsAndSave` 稳定失败（`menu_visibility.go:98` 实现与测试口径冲突）。
- **P-10 ⚠️ 既有失败（与本次改动无关）**：`TestPublishTTGOfferFields` 期望 `seeding_env = "7x24小时在线"`，实际 `"24小时在线"`（`publish/publisher/sites/ttg_test.go:233`）。
- **P-11** `server/docs/PROJECT_STRUCTURE.md` 最后更新于 2026-02-15，未覆盖 `internal/service/sitetask` 等较新模块，本次未一并整理。
