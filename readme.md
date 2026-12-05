# 感谢三清大佬的源码
# 源码地址： https://github.com/weishouxian/PTNexus
# PT Nexus - PT 种子聚合管理平台

> [!IMPORTANT]
> **分支说明（Go 主线）**：本分支（`go`）为当前默认开发主线，后续功能迭代仅在本分支进行。
> Python 旧实现已迁移到 `python` 分支用于归档。

**PT Nexus** 是一款支持 Docker 容器化部署、兼容多下载器与多数据库的 **PT 种子聚合管理平台**，可自动提取标准化种子参数、解析标题组件，智能纠错补充 MediaInfo/截图/简介等内容、适配不同站点发布规范，支持批量转种与自动推送下载器做种，还具备禁转检测、已存在种子智能匹配等机制，搭配本地文件检索、IYUU API 查漏种等辅助功能，大幅简化跨站点转种流程，显著提升 PT 转种与管理效率。

[//]: # (- Wiki：https://ptn-wiki.sqing33.dpdns.org)
- Github：https://github.com/weishouxian/PTNexus
- DockerHub：https://hub.docker.com/r/sqing33/pt-nexus
- QQ交流群：1057366817

## 手动触发 Release

如需在推送代码后通过命令手动触发 GitHub Release，可直接使用仓库里的发布脚本。

前置条件：

- 已安装并登录 GitHub CLI：`gh auth login`
- 已将待发布代码与 `CHANGELOG.json` 推送到目标分支

推荐在仓库根目录执行，常用命令：

```bash
./scripts/release-manual-dispatch.sh
./scripts/release-manual-dispatch.sh --dry-run
./scripts/release-manual-dispatch.sh --all
./scripts/release-manual-dispatch.sh --ref go --no-desktop
```

说明：

- 不显式传入构建开关时，脚本会逐项以 Y/N 询问是否构建在线更新文件、Windows 桌面安装包、盒子端代理、Docker 镜像
- 传入 `--all` 时，会跳过交互并直接启用全部四项发布
- 命令会先执行 `git push origin <branch>`，成功后再触发 `.github/workflows/release-manual.yml`
- 默认优先使用 `go` 分支；若仓库不存在 `go`，则回退到远端默认分支
- 版本号与 Release 文案仍以 `CHANGELOG.json` 最新一条为准
- 这是仓库级脚本，不需要进入 `webui/`，也不依赖 `npm` / `pnpm`
- 若未安装 `gh`，脚本会先询问是否尝试自动安装 GitHub CLI

## 2026 年 1 月 1 日起规范转种功能限制

> 转种限制方案由多位站点管理人员共同制定，转种限制代码使用 Go 编写编译且暂不开源，其他功能均在 Python 代码里实现，感谢各位站点管理人员的支持与配合。
> 代码仅供学习参考使用，严禁用于商业用途。

1. **带有禁转标签一律不可转种。**
2. **带有限转一律标签不可转种，不会自动检测源站是否取消限转，续后续自行确认后重新获取种子消息。**
3. **带有分集一律标签不可转种，因为目前有几个站点不允许转分集，且大多数用户下载分集都是在源站下的，大部分源站点在完结后还会删除分集，断种率也高。**

### 一、核心转种功能

1. 种源管控：仅允许从有自动种审/人工种审的站点转出种子，保障合规性；
2. 智能参数处理：自动解析种子标题（主标题、季集、年份等），统一不同站点参数格式，便于跨站转种；
3. 多站点适配：为每个目标站点单独适配发布格式，不支持的参数自动降级；
4. 自动推送做种：转种成功后自动下载种子并推送至下载器，qBittorrent 支持跳过校验；
5. 智能种子检测：识别目标站点已存在的种子并自动补种，检测到禁转标签则屏蔽转种；
6. 批量操作：支持批量获取、检查、转种种子，实时监控进度并记录详情。

### 二、错误参数修正相关功能

1. 自动纠错：修正标题错误、简介错误、截图丢失等问题，解决参数位置错乱（如色深 10bit 与 HDR 参数）；
2. 内容增强：自动补充缺失的 MediaInfo、截图、简介，获取豆瓣海报并转存图床；
3. 参数识别优化：修正音频编码（如 TrueHD 7.1 Atmos）、格式标签（如 UHD BluRay Remux）等识别错误；
4. 质量校验：转种前检测参数错误/缺失，提供修正建议，确保符合目标站点规范。

### Docker 部署

#### 环境变量

| 分类       | 参数              | 说明                                         | 示例                      |
| ---------- | ----------------- | -------------------------------------------- | ------------------------- |
| **通用**   | TZ                | 设置容器时区，确保时间与日志准确。           | Asia/Shanghai             |
|            | http_proxy        | 设置容器代理，确保能正常访问站点与各种服务。 | http://192.168.1.100:7890 |
|            | https_proxy       | 设置容器代理，确保能正常访问站点与各种服务。 | http://192.168.1.100:7890 |
| **数据库** | DB_TYPE           | 选择数据库类型。sqlite、mysql 或 postgres。  | sqlite                    |
|            | MYSQL_HOST        | **(MySQL 专用)** 数据库主机地址。            | 192.168.1.100             |
|            | MYSQL_PORT        | **(MySQL 专用)** 数据库端口。                | 3306                      |
|            | MYSQL_DATABASE    | **(MySQL 专用)** 数据库名称。                | pt-nexus                  |
|            | MYSQL_USER        | **(MySQL 专用)** 数据库用户名。              | root                      |
|            | MYSQL_PASSWORD    | **(MySQL 专用)** 数据库密码。                | your_password             |
|            | POSTGRES_HOST     | **(PostgreSQL 专用)** 数据库主机地址。       | 192.168.1.100             |
|            | POSTGRES_PORT     | **(PostgreSQL 专用)** 数据库端口。           | 5432                      |
|            | POSTGRES_DATABASE | **(PostgreSQL 专用)** 数据库名称。           | pt-nexus                  |
|            | POSTGRES_USER     | **(PostgreSQL 专用)** 数据库用户名。         | root                      |
|            | POSTGRES_PASSWORD | **(PostgreSQL 专用)** 数据库密码。           | your_password             |

#### Docker Compose 示例

> **注：** 旧版本更新到 v3.0.0 版本因为数据库有很大变化，需要删除原来的数据库的所有表，然后代码会重新创建新的表，可以使用`docker run -p 8080:8080 adminer`进行修改。

1. 创建 `docker-compose.yml` 文件

> **ISO 自动挂载说明：** 若要在**原生 Linux Docker** 中直接读取 `.iso`，需要为 `pt-nexus` 服务额外补充以下配置：
>
> ```yaml
> environment:
>   - PTNEXUS_ISO_MOUNT_ROOT=/app/data/tmp/iso-mounts
> cap_add:
>   - SYS_ADMIN
> devices:
>   - /dev/loop-control:/dev/loop-control
>   - /dev/loop0:/dev/loop0
>   - /dev/loop1:/dev/loop1
>   - /dev/loop2:/dev/loop2
>   - /dev/loop3:/dev/loop3
> ```
>
> 宿主机需提前具备可用的 `loop` 设备；若设备数量不足，可继续映射更多 `/dev/loopN`。该能力仅保证原生 Linux Docker，不适用于 Docker Desktop / WSL。

##### 无需额外部署数据库，开箱即用

```yaml
services:
  pt-nexus:
    image: fenglaile/ptnexus:latest
    container_name: pt-nexus
    ports:
      - 5274:5274
    volumes:
      - ./data:/app/data
      - /vol3/1000/pt:/pt # 视频文件存放路径
      # 如要使用转种上盒功能，tr需要种子文件存放路径，qb使用api无需设置
      # 设置页面第一个tr映射到/data/tr_torrents/tr1，第二个tr映射到/data/tr_torrents/tr2
      - /vol1/1000/Docker/transmission/torrents:/data/tr_torrents/tr1
      - /vol1/1000/Docker/transmission2/torrents:/data/tr_torrents/tr2
    environment:
      - TZ=Asia/Shanghai
      - DB_TYPE=sqlite
      - PTNEXUS_ISO_MOUNT_ROOT=/app/data/tmp/iso-mounts
    cap_add:
      - SYS_ADMIN
    security_opt:
      - apparmor:unconfined
    devices:
      - /dev/loop-control:/dev/loop-control
      - /dev/loop0:/dev/loop0
      - /dev/loop1:/dev/loop1
      - /dev/loop2:/dev/loop2
      - /dev/loop3:/dev/loop3
```

##### 使用 MySQL 数据库

```yaml
services:
  pt-nexus:
    image: fenglaile/ptnexus:latest
    container_name: pt-nexus
    ports:
      - 5274:5274
    volumes:
      - ./data:/app/data
      - /vol3/1000/pt:/pt # 视频文件存放路径
      # 如要使用转种上盒功能，tr需要种子文件存放路径，qb使用api无需设置
      # 设置页面第一个tr映射到/data/tr_torrents/tr1，第二个tr映射到/data/tr_torrents/tr2
      - /vol1/1000/Docker/transmission/torrents:/data/tr_torrents/tr1
      - /vol1/1000/Docker/transmission2/torrents:/data/tr_torrents/tr2
    environment:
      - TZ=Asia/Shanghai
      - DB_TYPE=mysql
      - MYSQL_HOST=192.168.1.100
      - MYSQL_PORT=3306
      - MYSQL_DATABASE=pt_nexus
      - MYSQL_USER=root
      - MYSQL_PASSWORD=your_password
      - PTNEXUS_ISO_MOUNT_ROOT=/app/data/tmp/iso-mounts
    cap_add:
      - SYS_ADMIN
    security_opt:
      - apparmor:unconfined
    devices:
      - /dev/loop-control:/dev/loop-control
      - /dev/loop0:/dev/loop0
      - /dev/loop1:/dev/loop1
      - /dev/loop2:/dev/loop2
      - /dev/loop3:/dev/loop3
```

##### 使用 PostgreSQL 数据库

```yaml
services:
  pt-nexus:
    image: fenglaile/ptnexus:latest
    container_name: pt-nexus
    ports:
      - 5274:5274
    volumes:
      - ./data:/app/data
      - /vol3/1000/pt:/pt # 视频文件存放路径
      # 如要使用转种上盒功能，tr需要种子文件存放路径，qb使用api无需设置
      # 设置页面第一个tr映射到/data/tr_torrents/tr1，第二个tr映射到/data/tr_torrents/tr2
      - /vol1/1000/Docker/transmission/torrents:/data/tr_torrents/tr1
      - /vol1/1000/Docker/transmission2/torrents:/data/tr_torrents/tr2
    environment:
      - TZ=Asia/Shanghai
      - DB_TYPE=postgresql
      - POSTGRES_HOST=192.168.1.100
      - POSTGRES_PORT=5433
      - POSTGRES_DATABASE=pt-nexus
      - POSTGRES_USER=root
      - POSTGRES_PASSWORD=your_password
      - PTNEXUS_ISO_MOUNT_ROOT=/app/data/tmp/iso-mounts
    cap_add:
      - SYS_ADMIN
    security_opt:
      - apparmor:unconfined
    devices:
      - /dev/loop-control:/dev/loop-control
      - /dev/loop0:/dev/loop0
      - /dev/loop1:/dev/loop1
      - /dev/loop2:/dev/loop2
      - /dev/loop3:/dev/loop3
```

2.  在与 `docker-compose.yml` 相同的目录下，运行以下命令启动服务：
    `docker-compose up -d`

3.  服务启动后，通过 `http://<你的服务器IP>:5274` 访问 PT Nexus 界面。

# 盒子

> 用于解决在 NAS 部署 ptn 无法获取到盒子上的视频信息，如截图与 mediainfo 等，使用`go`语言编写。

1. **安装**
   使用`ssh`连接到盒子上，然后执行如下命令，会自动安装所需的依赖

```bash
# 使用 curl
curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash
# 或使用 wget
wget -O - https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash
```

2. **设置端口**  
   在安装过程中，脚本会提示您输入代理服务需要监听的端口（默认为  9090），您可以直接回车使用默认值，或输入自定义端口后回车。

- **安装目录**：`/opt/pt-nexus-proxy`
- **启动服务**：`cd /opt/pt-nexus-proxy && sudo ./start.sh`
- **停止服务**：`cd /opt/pt-nexus-proxy && sudo ./stop.sh`
- **查看日志**：`tail -f /var/run/pt-nexus-box-proxy.log`

# 更新

> 通过 Docker 部署的 PT Nexus 支持在线更新：updater 会读取 `UPDATE_MANIFEST.json`，下载对应平台的构建产物（artifact），完成校验后原子切换并重启服务。整个流程不依赖 git 拉取源码。

> **提示：** 若使用“在线更新”把新代码同步进旧镜像，可能会出现依赖缺失（例如 `supervisord`、`libicu`）导致无法启动。新版启动脚本会在启动时自动检测并尝试安装缺失的系统依赖（需要容器以 root 运行且可联网）。如需关闭：
>
> - `AUTO_INSTALL_SYSTEM_DEPS=false`（不自动安装系统依赖）

![更新](https://img1.pixhost.to/images/10201/661470654_79517501-6fc3-4d37-9f44-440ef15b7ac7.png)

# 更新日志

### v4.0.24（2026.12.05）

- 新增：信息页「站点发布数」标签页 —— 按站点汇总发布成功 / 已存在 / 失败条数，支持按日期区间查看（原流量统计同页切换）
- 新增：自动领取任务页顶部「今日任务执行情况」—— 今日任务数、已成功、已失败、待执行与下次执行时间
- 新增：自动发种日志 —— 按阶段与状态筛选、关键字搜索、一键清空
- 新增：辅种标签可自定义（「设置 → 转种设置」，默认「辅种」，留空则不打标签）
- 新增：站点「允许官种回传」开关（默认关闭，官组资源不再自动回传本站）
- 新增：樱花（yinghuapt）站点支持
- 优化：短剧统一按「电视剧 + 短剧」标签发布，目标站有短剧分类时按标签归入该类
- 优化：华语区资源自动补「国语 / 中字」兜底标签（MediaInfo 未标注音轨语种时）
- 优化：发布队列「失败原因」列自动剥离 HTML 与冗余前缀，只保留站点原话
- 修复：桌面端包内缺少 CHANGELOG.json，导致版本号显示 unknown

### v4.0.23（2026.12.02）

- 优化：获取简介信息和海报的功能，增加错误提醒
- 建议：在「设置 → 转种设置」里配置豆影 PTGen API Key，并在「PTGen 检测」中开启「豆影 PTGen」

### v4.0.22（2026.11.29）

- 新增：自动领取任务（侧边栏「自动领取任务」）—— 按站点抓取任务页的任务清单，逐条展示状态（未领取 / 已领取 / 已完成 / 已过期）与指标，勾选后可设置执行计划自动领取：开始时间即第 1 次执行时间，间隔支持天 / 小时 / 周 / 月（按自然月推进，月末自动夹取当月最后一天），可叠加每轮延后；领取成功后才按间隔排下一次，失败（站点报错、Cookie 失效、限流，已领取 / 进行中不算失败）按可配置的重试间隔与次数重试，用尽后回到正常轮次。支持立即执行、启用 / 暂停、执行日志，点站点名新窗口打开站点自己的任务页

### v4.0.21（2026.11.25）

- 新增：站点数据信息

### v4.0.20（2026.11.24）

- 新增：IYUU 指定站点辅种（侧边栏「辅种」）—— 选定目标站点后，把本地已做种的资源在目标站重新做种：IYUU 反查命中即下载站点种子并加入下载器，支持按保存路径/下载器/指定种子限定范围、预演模式、跳过校验、并发上限与实时进度；结果按「新增做种 / 已存在 / 目标站已有做种 / 校验不一致 / 凭据失效 / 失败」分类落库，可在记录列表按站点、状态、时间筛选
- 新增：辅种目标站只列已配置 Cookie / Passkey 的站点，IYUU 未收录的站点灰显并给出原因；启动前再校验一次凭据，避免无凭据站点被送进执行器逐条失败。种子下载返回登录页或 Passkey 错误时单独统计为「凭据失效」，并在任务结论里点名该更新哪个站点的哪项凭据
- 新增：辅种可选单个种子试跑（弹框内按页面右上角全局下载器筛选种子）并自定义写入下载器的标签；勾选「按目标站名打标签」时写入「站点/站名」，与设置中心标签分类里「站点名称」占位符的标签同一口径，便于统一筛选
- 新增：一种多站列表的操作列新增「辅种」按钮 —— 一键把该行的种子向所有可辅种站点发起辅种，按钮保持 loading 直到任务结束，完成后弹出结果汇总并自动刷新列表
- 新增：一种多站展开行的站点标签右上角新增 ×，确认后删除该站点连接（只清除该站点在该种子上的详情链接，做种记录、发种记录与下载器任务均不受影响）
- 修复：站点鉴权失败常以 HTTP 200 的登录页/错误页返回，原先只报「内容不是 torrent」—— 现从正文识别 Passkey 无效、Cookie 失效（登录页）、帐号无权下载，直接提示该去更新哪项配置，转种与辅种的失败原因都可读
- 优化：IYUU 站点列表与跨站查询客户端、站点缓存抽成公共包，转种的 IYUU 批量查询与辅种共用同一套限流与缓存（按站点集合分条目缓存，两套站点集合不再互相踢缓存）

### v4.0.19（2026.11.23）

- 新增：站点设置页新增「发种方式」（正式发种 / 候选申请），落库 sites.publish_mode，站点导出、导入与备份合并全链路都带上；候选模式不提交种子文件，走 TTG 的 offer.php → takeoffer.php 五字段表单，提交后按名称在候选区回查候选链接。权限是按账号的，开关按站点记录维护，站点 YAML 只描述候选表单长什么样
- 新增：彩虹岛（CHDBits）候选发种 —— 该站候选表就是 upload.php 去掉种子文件，字段名完全一致（分类/媒介/编码/音频/分辨率/地区/制作组/6 个独立 checkbox 标签），配 copy_upload_fields: true 即可整套复用发种映射，不需要为站点写代码
- 修复：候选发布成功却提示失败 —— 候选没有种子文件，却仍走进「加下载器」这一步，报「缺少必要参数 (url, downloaderId)」把成功当失败；现候选路径在加下载器之前就跳过，发布结果标记 offer_mode，前端下载器列显示「候选申请」而不是失败
- 修复：候选链接可能串到别人 —— 站点提交后的响应常常就是候选区列表页（页面上几十条别人的候选），原逻辑从正文扫第一个链接；现按 Location → 正文唯一链接 → 按名称回查列表的顺序解析，只认自己那条。同时候选不再被当作正式发种改写链接（候选 id 与种子 id 不同序列，拿它拼详情页或直链会指向别人的种子）
- 修复：候选被前置门禁误拦 —— 禁转站点限制与禁转/限转/分集标签门禁只约束正式发种，候选是申请性质，现跳过这些拦截，否则正常的候选申请会被直接挡回
- 修复：彩虹岛候选海报报「图片必须是jpg, gif 或png格式。」—— 实测该站海报校验只认 http:// 前缀、且不回源看图（同一张 jpg 换 http 就过），而候选海报栏留空本来就能通过；现按站点配置 omit_fields 直接不提交海报字段，从根上避开这条与图片格式无关的误报
- 修复：TTG 发种按旧版表单实现 —— 标题里的点被替换成 {@}、副标题拼进名称后超 55 字被站点截断；现标题原样提交，副标题落独立 subtitle 栏（按字符截断），禁转/独占改为跟随标签勾选 nodistr
- 修复：TTG 源站标题把「[中文片名 / 港译名 | 类型: …]」当成标题的一部分 —— 方括号别名会污染主标题、做种命名与目标站标题；现剥到副标题（中文别名仍用于豆瓣/PTGen 检索），纯英文方括号如 [Extended Cut] 保持原样
- 修复：官组致谢对未匹配到的制作组不写声明 —— team.other 只是「没匹配上」的占位，现用标题解析出的原始制作组名兜底，生成「XX作品，感谢原制作者发布。」；模板去掉「官组」二字，并补关键词检测，避免重复抓取时声明叠加
- 修复：标题点分隔导致制作组与维度整段误判 —— 如「都市古仙医.The.Immortal.Doctor.S01E231.2024.2160p.WEB-DL.H265.AAC-ADWeb」会把「DL.H265.AAC-ADWeb」当成制作组、媒介与编码全为空；现解析前统一「点转空格（保留 H.264、5.1 这类编码点与声道点）并在中英片名并存时剥离中文前缀」
- 修复：批量获取/聚合列表解析源站种子 ID 只认 NexusPHP —— 好学 /torrent/{id}、可乐与肉丝 /torrents/{id}、TTG /t/{id}/、M-Team /detail/{id} 以及 UUID 详情页现都能解析；解析不出时不再拿 40 位 infohash 当 ID（站点会报「种子 ID 无效」，批量获取每个种子都失败）
- 修复：拉取下载器种子没有上限导致抓取流程挂住（界面一直「进行中」、日志停在截图阶段）—— 现加 5 分钟硬超时，qB 逐条回填 comment 加 30 秒预算；截图与媒体路径回填改走 10 分钟短期快照缓存，盒子代理模式下一次全量 1125 条要 110s+，同一流程里原来会重复问两三次
- 修复：海报转存图床偶发「不支持的文件类型」—— 临时文件扩展名原来用 mime.ExtensionsByType（返回顺序不定，可能取到 .jpe / .jfif），现固定 Content-Type → 扩展名映射，声明缺失或与实际不符时按文件头嗅探
- 修复：简介冗余段截断补两类标记 —— 正文出现「Quote:」（含全角冒号）或「★★★★★ General Information ★★★★★」时截到结尾（TTG 等站把发布参数接在简介后）；另：声明缺 [quote] 包裹时自动补齐，避免掉格式或被正文段落判定吞并

### v4.0.18（2026.11.21）

- 新增：好学（hxpt）发种适配站点改版后的 JSON API——站点已从 NexusPHP 换成 Next.js + REST，原 upload.php/takeupload.php 表单流程全部失效，现走 POST /api/v1/torrents（multipart），鉴权需在 Cookie 之外补请求头 x-csrf-token（值取 Cookie 里的 flux_csrf），缺这个头站点固定返回 403 无权限，极易被误判成 Cookie 失效
- 优化：好学 yaml 里的媒介/编码/来源/制作组/标签改为填站点字典「名称」而非 id，发布时按名称实时解析，站点以后增删字典项不用改配置；同时放开原先「只能发纪录片」的限制，按资源类型映射电影/电视剧/综艺/纪录片/动漫/体育/音乐七个分区，未识别类型直接拒绝而不猜分类
- 修复：好学「检测 Cookie」误报已失效——站点改版后 /index.php 会 301 到 /login 的 SPA 壳，旧判定（抓首页找登录态）必然失败；现改为调 /api/v1/me，并区分「Cookie 里缺 flux_token」与「flux_token 已过期」两种失效原因
- 修复：好学发布成功后无法自动加入下载器，报「从详情页下载种子失败: 详情页中未找到可用下载链接」——详情页 /torrent/{id} 是前端渲染，HTML 里没有下载链接；现发布结果直接给出直链 /api/v1/torrents/{id}/download，并让下载链路把好学识别为 SPA 站点，历史记录重试也能换算
- 修复：发到好学/肉丝的种子加入下载器被静默忽略——这两站原样保存上传的 .torrent、只替换 announce、不改 info，导致站点种子与源站种子 infohash 完全相同，下载器里已有同 hash 任务就会拒收；现发种前写入 info.source 做 hash 隔离（可配置 info_source_tag），并补上 qBittorrent 返回 Fails. 时的明确报错（原来 HTTP 200 被当成成功）
- 优化：多站发布的执行顺序统一按「站点管理」里的排序序号（sort_order）执行，与勾选先后无关；sort_order=0 视为未排序排末尾，站点选择页与站点状态列表同步修正排序，并加了一行说明提示
- 优化：站点管理页工具栏重排为两行——排序/批量打标签/导入/导出/检测间隔/一键检测 Cookie 固定在首行，站点搜索与标签筛选合并到次行

### v4.0.17（2026.11.19）

- 优化：肉丝发种抓截图改为「最多 3 张候选、拿到即停」——原来会把简介里的图全量拉一遍，碰上慢图床单站发布能被拖到超时；现在除封面外最多 3 张，已拿到就不再多轮等待，整段预取设 200 秒预算，到点放弃未完成的请求、已下载的照常压缩上传
- 修复：截图来自防盗链图床时被 401/403 拒绝——下载 Referer 改为按档尝试「简介包裹页 → 源站详情页（仅同域/子域时使用）→ 图片域名根 → 不带 Referer」，只在 401/403/451 换下一档；404 与超时直接返回，不浪费重试
- 修复：mteam 剧集 Remux 归类错误——影剧大类下没有 Remux 档位，BluRay(438) 表达的是蓝光原盘，剧集 Remux 现落「影剧/综艺/HD」
- 新增：下载器流量按日结算入库——新表 traffic_stats_daily 记录每个下载器每日上传/下载量及首末累计基线；「本月」改为日表当月累加 + 当天实时量，「今日」改为「当前累计 − 昨日末值」，不再每次扫描当月全部采样；后台启动时与每小时自动补齐漏算日期，重启、跨月、数据库抖动都能自愈，首次启动自动回填当月历史
- 修复：首页「今日上传/下载」偏小——旧算法只取当天首末采样之差，服务当天启动前的量被整段丢弃；改用昨日末值作零点基线后数字会变大，属口径修正。另：累计上传/下载改取原始表与小时表的较大值，原始采样 48 小时后被聚合清理也不会掉数

### v4.0.16（2026.11.15）

- 新增：转种到肉丝等目标站时可让种子与源站「各自独立」——发种前在种子 info 里写入来源标记（站点配置 info_source_tag，肉丝取 ROUSI，与站内一致），infohash 随之变化，下载器里是独立任务、独立统计，不再与源站共用一个任务；只新增 info 字典里的 source 键，pieces/文件/private 原字节保留，校验后即可直接做种、无需重下；留空则恢复为同 hash 共用任务
- 修复：Transmission 里转种发布后源站种子的标签被目标站覆盖——torrent-set 的 labels 是整体替换语义，现改为先读现有标签、去重合并后再写回，结果为「源站标签 + 目标站标签」；qBittorrent 走追加接口不受影响
- 修复：肉丝发种只上传了封面、视频截图为空——截图改为并发预取（4 路）后统一压缩，单张下载超时 60s→180s 并自动重试一次，简介里的纯 URL 图片也能被识别；失败原因会写进发布日志（形如 #2(img3.pixhost.to): timeout），一眼看出是超时、403 还是压缩未达标
- 修复：简介截图来自 img.seedvault.cn 等图床时仍只传上封面——这些图床的长响应会在几十 KB 处被对端断流（HTTP/2 流重置或 HTTP/1.1 unexpected EOF），现图片下载固定走 HTTP/1.1 并在整段失败时回退 Range 分片续传（1 MiB 一片、断点续传、单片最多 5 次退避重试），3.8MB 级大图可完整拉回
- 修复：肉丝发种返回 500 时其实已经落库却记为失败——5xx 与网络错误自动重试 2 次（沿用同一 Idempotency-Key，站点侧不会重复投稿），并在每次尝试后按 infohash 回查站点详情，命中即按成功返回并给出详情页链接
- 优化：肉丝发种日志补充 request_id 与提交摘要（分类/维度数目/截图数/种子字节数/简介与 MediaInfo 长度），报给站方或自查都有依据；遇到 409 与 5xx 会额外提示到站点「我的发布」核对，避免重复投稿
- 修复：桌面端内置的肉丝站点配置仍是旧 NexusPHP 版，已同步为 PeerGo 版（与主程序一致）

### v4.0.15（2026.11.15）

- 新增：肉丝（rousi.pro）全面适配 PeerGo 平台——站点已从 NexusPHP 迁到 React Router SPA + 自研 API，发种改走会话 Cookie + CSRF + multipart（category_id / facet_selections / screenshots / torrent_file），支持 movies/tv/documentary/anime/music/variety/sports/software/ebooks/9kg 分类与 genre/region/resolution 等维度自动映射，提交后状态为待审核
- 新增：肉丝上传图片按站点规则排序——第一张为封面（优先取海报），其余为截图，单张压进 2 MiB 以内、总数含封面最多 6 张；压缩链为原图直传 → ffmpeg → 纯 Go 降采样兜底，无 ffmpeg 环境也能压到上限内
- 新增：肉丝站点设置改为填会话 Cookie（__Host-peergo_session）并可一键检验，Passkey 不再需要；Cookie 失效会明确提示重新复制
- 修复：按 ID 或链接添加肉丝下载任务报「详情页中未找到可用下载链接」——新版下载直链为 /api/v1/torrents/{id}/download，兼容裸数字 ID、详情页链接与直链三种形态
- 修复：发布队列新入队任务抢在待发布任务之前执行——队尾查询不再在 MySQL DATETIME 列上比较空串，队尾时间兼容 RFC3339 / 空格 / 毫秒多格式，并把「立即发布」待执行记录计入队尾
- 修复：重启回收「发布中」任务加 24 小时时效门限，避免僵尸任务在新版本启动后被重新发到站点
- 修复：种子详情读取时兜底重解析历史坏 audio_tracks，避免多音轨信息丢失
- 优化：发布队列按下载器拆分，选择站点步骤直接展示种子参数；server 编译层加 BUILD_STAMP 强制失效，规避 NAS BuildKit 缓存误判
- 更新：杜比（HDDolby）站点域名改为 www.uhddolby.com——站点基础域名与简介过滤图片路径同步更新，旧域名 hddolby.com 仍保留在过滤列表中

### v4.0.14（2026.11.03）

- 新增：站点 Cookie/令牌健康检测与失效提醒——新增 sitehealth 定时检测服务与 site_alerts 提醒表，按间隔检测已填凭据且参与发种/转种（migration>0）的站点，失效后汇总提醒；全局头部栏新增提醒铃铛（SiteAlertsBell），站点管理支持检测间隔设置、一键检测、单站「检测 Cookie」开关
- 新增：Cookie 校验按站点分流——M-Team（令牌）、YemaPT、朱雀（TNode API）各走正确鉴权通道，非 NexusPHP 站点接入用户信息提取避免误判失效；登录页判定采样窗口 8KB→64KB，修复猫站等无效 Cookie 误判有效
- 新增：站点管理「基础URL」字段明确为「域名」，并新增 Cookie 有效性校验（带 Cookie 访问站点首页判断登录态，不落库）
- 新增：种子列表最左侧新增「转种」列快速发起转种；列显隐弹窗支持 ↑↓ 调整显示顺序，隐藏列保留原位不跳末尾
- 新增：pixhost 海报/截图增加缩略图显示（原图下方，加载更快、点击看原图），复用 imageUrl 工具
- 修复：HDR 截图色调映射候选链 zscale 优先于 libplacebo（CPU-only 机器软件 Vulkan 会产绿屏/花屏，zscale 纯 CPU 稳定处理 HDR10/HLG，libplacebo 仅兜底 DV P5）；HEVC 蓝光原盘快速 seek 加 -accurate_seek 对齐关键帧
- 修复：install 脚本 stop_running_proxy 加 pkill 兜底，避免手动部署后重跑卡 Text file busy
- 修复：hdsky 抓取侧「剧集(合集)」映射到标准键 category.tv_series，避免季集推断/完结判断/发布分类识别不到
- 修复：多音轨预生成标题对 TrueHD 漏判——MediaInfo 把 TrueHD 的 Format 写作 MLP FBA，真实编码在 Commercial name/Codec ID，单看 Format 会漏判且大码率千位分隔空格（3 223 kb/s）被抓成 3，导致「码率最高/规格最高」策略错选 DD 5.1；同时修正 Atmos 展示顺序为「编码+声道+Atmos」（TrueHD 7.1 Atmos）

### v4.0.13（2026.11.01）

- 新增：馒头（M-Team）源站 API 对接——用 x-api-key 读取种子详情（绕开网页端 JWT 与签名），正确抓取标题/译名/简介/MediaInfo/标签/外链，前端支持 /detail/<数字> 路径提取源站 ID
- 优化：获取资源信息时若无法判断是否有中文字幕，先重新获取 MediaInfo 再判定，据此决定人工选图还是自动截图；蓝光 BDInfo 完成后也按文本判中文字幕
- 修复：带「限转」标签的种子不再短路抓取修复——限转是限时约束（到期可转），提前备好截图/简介；仅「禁转」与「分集」参与修复短路
- 修复：站点类型原文 tv_pack（剧集合集）归一化为 category.tv_series，避免后续按电视剧判别的逻辑识别不到

### v4.0.12（2026.11.01）

- 修复：HDR10/HLG 源截图过曝发白——无 GPU 环境下 mpv 截图只做 YUV→RGB 直转不做色调映射。现 HDR 源（含 HDR10/HLG/DV）统一走 ffmpeg libplacebo 直截（补全 hwupload/hwdownload 链、用 hwcontext 显式创建 Vulkan 设备以兼容 lavapipe 软件渲染）
- 修复：杜比视界（DV）源截图白屏/糊图——mpv 0.35 不识别 DV P5 色彩空间，现 DV 源一律改用 ffmpeg libplacebo 从源视频直截（含预览候选图），不再退回 mpv 带字幕渲染
- 修复：截图模糊——mpv 截图改为软件渲染缩放（--screenshot-sw）并提升 PNG 压缩比，避免硬件缩放产生的模糊/锯齿
- 依赖：Docker 镜像内置静态 ffmpeg 9.0（替换 Debian 源 5.1，含 libplacebo + lavapipe 软件 Vulkan）。旧版 5.1 对 HEVC m2ts 快速 seek 会报 Could not find ref with POC 产出花帧，9.0 能跳过无效 NALU 正确出图；盒子端代理可通过 PTNEXUS_FFMPEG_PATH / PTNEXUS_FFPROBE_PATH 指向静态 ffmpeg 9.0

### v4.0.11（2026.11.01）

- 新增：下载器中已做种种子的「更改保存位置」——调用下载器接口把任务文件移动到新目录并自动恢复做种，支持 qBittorrent 与 Transmission
- 新增：同一资源跨站点/跨下载器的种子改位置时一并移动（按 infohash 反查归属下载器分组处理），移动成功后回写本地保存路径
- 新增：下载器设置支持「常用路径」预设，改位置弹窗可下拉选择预设路径，也可手动输入任意路径

### v4.0.10（2026.10.30）

- 修复：HDR（含杜比视界）视频截图发灰发暗——根因是 mpv 已把 HDR 色调映射为 SDR 后，ffmpeg 又按残留的 HDR 色彩标签二次映射了一遍。现改为 mpv 关闭色彩标签写入并只做 PNG 压缩（HDR10/HLG），杜比视界单独走 ffmpeg libplacebo 从源视频直截，彻底消除双重映射
- 修复：转种到不可说站点时校验截图必须为 PNG，非 PNG 直接判定发布失败（返回预检查错误，不会无限重试）
- 优化：截图是否需人工选图改为先取 MediaInfo/BDInfo 文本，判定字幕轨 Language 为 Chinese/中文/中字即确认有中文字幕、跳过人工选择（此前仅靠 ffprobe 字幕流标题关键词，易误入人工流程）

### v4.0.9（2026.10.23）

- 修复：发种返回 HTTP 401/403 时给出可执行提示（检查站点 Cookie 是否失效或账号是否具备发种权限），不再把整页 HTML / Cloudflare 人机校验页当作错误详情
- 修复：下载器「测试连接」在密码留空时沿用已保存的密码，不再因空密码认证失败
- 优化：转种发布结果的站点卡片直接显示失败原因，发布记录列表新增「失败原因」列，不必再点开整段日志找原因
- 修复：「一种多站」发布记录的失败原因改为取日志尾部（此前取头部，长日志只剩「站点响应摘要」这类过程行，看不到真正的失败结论）；同时把站点返回的整页 HTML 截断后再写入日志
- 修复：发布日志的种子 hash 在队列执行阶段可能被写成空值，导致该次发布不出现在「一种多站」发布记录里（现按队列上下文与库内记录兜底补齐，且不再用空值覆盖已有 hash）

### v4.0.8（2026.10.17）

- 优化：内部处理流程与稳定性改进

### v4.0.7（2026.10.14）

- 新增：一种多站「选择源站点」弹窗中已缓存的站点支持一键删除缓存数据，删除后该站点回到未缓存状态可重新抓取
- 修复：在线更新健康检查等待时间由 30 秒延长到 120 秒，大库启动较慢时不再被误判为失败并回滚
- 优化：发种失败时自动提取站点返回的错误提示，发种日志更简洁直观
- 修复：盒子端代理安装脚本补齐 BDInfo 相关文件下载，并优先从 Release 附件获取
- 维护：仓库不再跟踪本地开发配置与记忆目录

### v4.0.6（2026.10.11）

- 新增：发布目标站点「他吹吹风」(TCCF / et8.org)，仅限纪录片，MediaInfo 内联进简介
- 新增：发布目标站点「好学」(HXPT / www.hxpt.org)，仅限纪录片，MediaInfo 走独立字段
- 优化：定时发种的目标站列表只保留「可发种 + 目标站 + 已配 Cookie/Passkey」的站点，并对不满足条件的已选站点给出提示
- 修复：Element Plus 表格固定列在玻璃态样式下透出下层内容（两列重叠）
- 修复：表格滚动条在非悬停时不可见、容易漏看，改为常显并提高不透明度
- 修复：站点设置弹窗高度不受控，改为内容区独立滚动、表头表尾固定

### v4.0.5（2026.10.11）

- 修复：在线更新在 btrfs / fuse-overlayfs 等文件系统上报「invalid cross-device link」导致安装失败
- 修复：容器启动时运行时恢复失败会中断启动，现降级为镜像内运行时并打印原因
- 优化：在线更新遇到 /app/server 被挂载时给出明确的部署提示，不再只抛底层报错

### v4.0.4（2026.10.11）

- 新增：转种目标站点-聆音（pt.soulvoice.club），MediaInfo 内联进简介
- 优化：音频编码统一以媒体主音轨重建（编码 + 声道 + Atmos + 音轨数）
- 优化：桌面端内置站点配置与主程序保持一致
- 修复：MediaInfo 声道解析正则退化导致多声道被识别为 2.0
- 修复：DTS-HD MA（DTS XLL）被误判为 DTS:X，补齐 BDInfo 音轨解析
- 修复：Gitee 发布脚本改用 Authorization 头鉴权

### v4.0.3（2026.10.10）

- 新增：接入馒头、CHD、家园、爱玲、我的PT、柠檬不甜、修道院、HDvideo、dstudio、novahd、TTG、野马等源站与目标站
- 新增：自动发种支持定时发种与一种多站发布，进度页可对单站任务立即发布或取消
- 新增：dupe 查重按 6 类媒介归组匹配，支持自定义尺寸容差与规则
- 新增：碟结构媒介纠偏与 DIY 标签同步
- 新增：发种日志支持「重新添加到下载器」
- 新增：截图数量可配置，非 HDR 种子自动重新获取截图
- 优化：首页加载速度与 Mediainfo 信息展示
- 修复：音频编码 DTS XLL 被误判为 DTS:X，补齐 BDInfo 音轨解析
- 修复：发布进度时间显示为 UTC 等时区相关问题
- 修复：远程下载器路径映射无效

### v4.0.2（2026.03.21）

- 修改：盒子端脚本下载地址
- 修复：藏宝阁站点区分动画/动漫分类
- 修复：windows 版无法正确发布种子
- 修复：补全部分站点特殊上传器
- 修复：移动端导航菜单被遮挡

### v4.0.1（2026.03.19）

- 修复：视频类别（电影、电视剧）识别错误

### v4.0.0（2026.03.19）

> **宇宙坍缩，重启了一个新的宇宙，版本号从 v4.0.0 开始计数，已重构后端为 GO 语言，需要重新下载镜像进行更新，数据会自动迁移。**

- 新增：种子编辑功能
- 新增：通过浏览器插件一键获取 cookie
- 新增：发种队列与发种日志
- 新增：适配 windows 版本
- 新增：支持 ISO 挂载识别、提取 MediaInfo 与 BDInfo 截图
- 新增：分集标签判定，并在命中禁转、限转、分集时跳过后续自动修复
- 新增：截图候选预览与手动选择流程，并补齐批量获取截图待确认状态与确认流程
- 新增：转种目标站点-唐门
- 重构：批量转种记录合并到发种日志，一站多种批量转种改为批量入队并统一队列预检查
- 重构：在线更新切换为 Artifact 流程，支持双源探测、回滚控制与产物回退下载
- 修改：下载器设置新增颜色字段并统一标签配色，并修复下载器残留显示
- 修复：多盘结构误判为普通媒体文件目录
- 修复：下载器连接测试改为真实握手，解决 Win QB 无法连接
- 修复：更新 proxy 安装脚本下载路径
- 修复：补回 PTerClub 上传描述的 MediaInfo/BDInfo 标签，并按 Base64 限制肉丝图片上传大小
- 修复：统一刷新媒体信息与标题重解析的标准参数，忽略媒体信息 Description 字段并统一前后端校验
- 修复：补全肉丝站点发布标签映射

### v3.6.4（2026.02.21）

> **v3.6.1 版本更新需要重新下载 Docker 镜像**

- 修复：末日无法添加种子到下载器

### v3.6.3（2026.02.20）

> **v3.6.1 版本更新需要重新下载 Docker 镜像**

- 新增：站点设置页面表格排序功能

### v3.6.2（2026.02.19）

- 新增：转种目标站点-红豆饭
- 优化：推送种子至下载器时的状态显示

### v3.6.1（2026.02.10）

> **注：Win 版本正在测试ing...
盒子端需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 新增：转种目标站点-爱萝莉
- 新增：出种限速功能
- 新增：当种子存在于目标站点的时候，可以选择是否添加到下载器
- 优化：一种多站页面获取种子数据的速度
- 优化：从盒子获取种子的体积大小
- 优化：部分站点多 Tracker 的判定（例如岛）
- 优化：720p、480p、SD 判定
- 优化：杜比高帧率、高码率标签
- 修复：从盒子转移种子到其他下载器时无法获取做种人数

### v3.6.0（2026.01.29）

> **注：(可选)盒子端修改获取截图和 MediaInfo 和 BDInfo 的超时时间需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 新增：修改了下载进度的计算逻辑，对于拆包下载作种的种子添加了一个‘部分做种’的状态
- 新增：基于媒介（medium）规范视频编码 AVC / HEVC、H.264 / H.265、x264/x265
- 优化：种子数据处理逻辑，包括增量同步、跨下载器去重和聚合重建清理
- 修改：后端获取截图和 MediaInfo 和 BDInfo 的超时时间
- 修复：杜比作为源站点时参数的提取
- 修复：MA 无法识别为片源平台

### v3.5.9（2026.01.27）

> **注：盒子端修复截图上传功能需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 修复：pixhost 图床更换 img1 直链为 img2 导致新发图片无法显示

### v3.5.8（2026.01.20）

- 修复：肉丝新架构不需要填写 cookie

### v3.5.7（2026.01.19）

- 优化：一站多种修改为多线程模式
- 修复：arm 架构在线更新报错
- 优化：豆瓣 ptgen 简介获取失败时改用 TMDB 兜底
- 优化：iyuu 查询逻辑

### v3.5.6（2026.01.16）

- 修复：肉丝新架构发种参数报错
- 修复：一站多种转种缺少必要参数: save_path

### v3.5.5（2026.01.15）

- 修复：肉丝新架构发种类型报错

### v3.5.4（2026.01.15）

> **由于肉丝站点新老架构的二级域名相同，过滤之后只会显示一个肉丝站点，同一个种子要转往肉丝新架构，需要删除老架构对应的做种，则就会显示种子已在做种。**

- 修复：主标题重复解析到年份
- 优化：支持站点显示效果
- 新增：转种目标站点-学校、肉丝新架构

### v3.5.3（2026.01.13）

> **注：盒子端新增自动选择中文字幕流功能需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 新增：禁转规则-空官组禁转至 ub
- 新增：自动选择中文字幕流，盒子端需要一同更新
- 修复：影视名称被错误提取成为片源平台
- 修复：标题 DD+ 被识别为 DD

### v3.5.2（2026.01.11）

- 修复：标题出现“剩余时间”等文字无法正确清除
- 修复：一站多种页面各种获取功能报错“缺少必要参数:seed_id或save_path”
- 新增：简介字段有效性校验

### v3.5.1（2026.01.10）

- 修复：猫站作为源站无法在获取种子过程中进行截图、获取 mediainfo 与获取制作组

### v3.5.0（2026.01.10）

- 新增：ptgen-tmdb，解决部分影片豆瓣词条被删除而无法获取简介内容的问题（ptgen-tmdb 代码来自于星陨阁，迁移为 python 版本）
- 优化：盒子与本地同时做种的时候获取种子信息与添加下载器的逻辑
- 优化：标题音频编码选择逻辑

### v3.4.8（2026.01.09）

- 修复：剪辑版本部分参数拼接错误

### v3.4.7（2026.01.08）

> **注：修改 Github 仓库地址为 'https://github.com/weishouxian/PTNexus'，因为 'pt-nexus' 缺失横杠无法搜索到，以至于有人在安装的时候安装到了 'nexusphp'。
结算画面： 'https://img1.pixhost.to/images/11481/682419724_4ba3b6c6-d528-471d-b898-c05c88ea4332.png' 
新的盒子端安装地址为 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash**

- 修改：从 mediainfo 与 bdinfo 获取音频编码的选择
- 修改：Github 仓库地址为 'https://github.com/weishouxian/PTNexus'

### v3.4.6（2026.01.05）

- 新增：添加种子到下载器设置默认的标签与分类
- 修复：做种检索页面路径下拉框出现已删除的路径

### v3.4.5（2026.01.03）

- 修复：部分正确的 mediainfo 和 bdinfo 无法通过格式校验

### v3.4.4（2026.01.02）

- 修复：13City 的 音频编码 DD/AC3 错误映射到 DDP/EAC3

### v3.4.3（2026.01.02）

> **注：使用 mediainfo 提取音频编码参数后发现之前格式化的 Atmos 位置错误，如果是之前版本获取的种子需要重新获取种子信息以修正音频编码参数位置。**

- 修复：longpt 发种部分音频编码丢失或错误
- 新增：mediainfo 过滤 bbcode 与 ★. 等无效字段

### v3.4.2（2026.01.02）

- 修复：蟹黄堡的 h264、h265 映射错误

### v3.4.1（2026.01.02）

- 修复：一站多种里获取的种子记录无法随着种子位置移动而改变

### v3.4.0（2025.12.31）

> **2025年最后一次更新，拜拜了您嘞！**

- 新增：转种目标站点-猫站、包子
- 新增：从 mediainfo 提取音频编码参数与 HDR 参数
- 修改：禁止转发分集

### v3.3.5（2025.12.26）

- 修复：选择 HDR10+ 标签报错或者无法提取到 HDR10+ 标签

### v3.3.4（2025.12.25）

> **注：修复盒子端获取原盘的截图有概率会报错失败的问题需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 新增：转种目标站点-劳改所
- 修复：部分站点丢失 HDR 标签
- 修复：当文件标题有[ ]括号时批量获取种子无法生成截图
- 修复：不可说作为源站点时部分素材声明内容丢失
- 修复：盒子端获取原盘的截图有概率会报错失败

### v3.3.3（2025.12.17）

- 修改：longpt龙宝发种有问题，暂时屏蔽（有空修）

### v3.3.2（2025.12.17）

> **注：优化在线升级脚本，需更新 docker 镜像，且删除 data 目录下的 updates 文件夹，防止后续更新失败，请尽快更新。**

- 修复：主标题里的色深 10bit 与 hdr 参数位置错误，音频参数提取错误，青蛙标题多余 10bit 错误
- 优化：在线升级脚本（需更新 docker 镜像，且删除 data 目录下的 updates 文件夹。）

### v3.3.1（2025.12.16）

- 修复：UHD BluRay Remux无法识别为Remux、TrueHD 7.1 Atmos无法识别为TrueHD Atmos的问题

### v3.3.0（2025.12.15）

> **注:若报错“ModuleNotFoundError: No module named 'PIL'”则需要重新下载镜像进行更新，如仍然报错则删除 data 目录下的 updates 文件夹。
13City限速12.5MB/s，代码不会修改非0的限速，需要手动修改。
盒子获取 bdinfo 需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 修复：“ModuleNotFoundError: No module named 'PIL'”报错
- 修复：青蛙、三月传媒主标题出现重复制作组的问题
- 新增：bdinfo 提取（盒子需更新脚本）
- 新增：bdinfo 提取队列与历史记录（在一站多种的日志里）

### v3.2.5（2025.12.11）

- 修复：藏宝阁标题丢失的问题

### v3.2.4（2025.12.11）

> **注：盒子优化截图速度需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 优化：截图速度，截图名称用时间点命名
- 新增：转种目标站点-PTSkit

### v3.2.3（2025.12.11）

> **注：（需要更新 docker 镜像）新增环境变量 UPDATE_SOURCE，可选值 github 或 gitee，默认为 gitee，用于选择更新的源。
盒子截图 png 需要重新执行 curl -sL https://github.com/weishouxian/PTNexus/releases/latest/download/install-pt-nexus-box-proxy.sh | sudo bash 以更新盒子端脚本。**

- 修复：数据库迁移错误
- 修复：标题参数 DTS 无法正确识别
- 修复：杜比、朱雀发种报错
- 修改：截图图片使用 png 格式上传
- 优化：使用中转优化 pixhost 上传图片与 tmdb 链接获取
- 优化：种子数据获取与写入数据库的性能
- 优化：cf worker 新增备用 url 解决无法访问的问题
- 新增：当种子是原盘时修正标题为 Blu-ray

### v3.2.2（2025.12.01）

> **注：此功能目前在测试中，DTS-HD MA 可以正确获取映射，有无法映射或映射错误请及时反馈**

- 优化：优先使用标题解析的参数作为种子信息，源站点信息作为后备隐藏能源

### v3.2.1（2025.11.30）

- 修复：刷新下载器获取的种子数据出现异常长时间等待的问题
- 修复：主标题拼接时地区码出现['']包裹的问题

### v3.2.0（2025.11.30）

> **注：QB下载器使用api现成的方法推送种子到下载器，TR下载器需要映射本地种子目录
下载器设置里从左到右排序，在docker compose映射第一个tr到/data/tr_torrents/tr1，第二个映射到/data/tr_torrents/tr2
例：- /vol1/1000/Docker/transmission/torrents:/data/tr_torrents/tr1**

- 新增：暂停本地种子，然添加到盒子进行下载，用于多站转种。（一站多种-转种-上盒）

### v3.1.6（2025.11.29）

> **注：杜比发种需要获取 rsskey，在设置-站点管理填写
杜比作为源站点有时候会因为 2fa 的问题而获取失败，需要浏览器打开站点过一遍 2fa 再尝试（玄学）**

- 新增：转种目标站点-杜比
- 优化：通过 passkey 获取 HDtime 的种子推送到下载器

### v3.1.5（2025.11.27）

> **注：月月、彩虹岛、天空种子详情页没有禁转/限转的提示，目前使用的方案是使用搜索功能准确获取种子列表页面提取禁转/限转标签，每个种子会出现至少2次请求。
因为我堡的每小时请求次数有严格限制，目前仅可作为一种多站的源站点（获取信息后不影响批量转种）**

- 修复：ptgen 查询到错误影片，更换了 ptgen 后端
- 修复：憨憨、家园提取参数错误，补充映射参数
- 优化：一种多站在获取种子信息的时候出现错误的提示
（遇到问题找我请携带错误信息截图或者 Docker 日志截图）
- 新增：转种源站点-月月、彩虹岛、天空、我堡
- 新增：转种目标站点-朱雀

### v3.1.4（2025.11.19）

- 修复：解决 luckpt(幸运) 站点英语标签与国语标签冲突的问题

### v3.1.3（2025.11.17）

- 修复：织梦作为源站点提取纪录片类型出错的问题
- 新增：一站多种获取种子信息可以筛选有无源站点
- 新增：一种多站获取失败的时候自动重试2次
- 新增：一站多种获取种子的时候如果第一优先级站点获取错误则自动尝试后续站点

### v3.1.2（2025.11.17）

> **注：v3.1.2 之前的版本需要重新拉取镜像以应用 gitee 更新的功能**

- 修改：使用 gitee 与 github 仓库共同进行更新

### v3.1.1（2025.11.16）

- 修复：一种多站点击转种按钮没有反应的问题

### v3.1.0（2025.11.16）

- 新增：在线更新功能
- 新增：财神 PTGen API
- 新增：从副标题提取音轨、字幕，批量转种停止按钮

### v3.0.2（2025.11.14）

- 新增转种目标站点
- 修复：检索官种缺少一部分并且检索出很多孤种的问题
- 优化：所有海报全部重新获取并转存到 pixhost
- 修复：无法从 mediainfo 提取国语、粤语标签，无法获取制作组，标题 V2 无法识别为发布版本的问题
- 新增：自定义是否匿名上传
- 新增：一站多种种子状态筛选

### v3.0.1（2025.11.08）

- 新增转种目标站点
- 修复：无法自动创建 tmp 目录的问题
- 修复：获取种子信息时报错未授权而卡在获取种子页面的问题
- 修复：盒子端脚本报错字体依赖不存在的问题
- 优化：豆瓣海报获取方案并转存到 pixhost 图床
- 新增：从副标题提取特效标签

### v3.0.0（2025.11.01）

> **注：旧版本更新到 v3.0.0 版本因为数据库有很大变化，需要删除原来的数据库的所有表，然后代码会重新创建新的表，可以使用 docker run -p 8080:8080 adminer 进行修改。**

- 新增转种源站点，转种目标站点
- 重构：整个转种流程更改为源站点-标准参数-目标站点三层架构，提高转种准确性
- 重构：使用数据库存储每个转过的种子参数，避免再次转种的时候重复获取
- 新增：批量发种，可以设置源站点优先级，批量获取种子详情，检查正确后可批量发种
- 新增：禁转标签检查，不可说往 ub 转种的禁转检查
- 新增：PostgreSQL 支持
- 新增：自定义背景设置
- 新增：盒子端代理用于获取盒子上视频的信息录截图和 mediainfo 等信息，具体用法查看安装教程
- 新增：本地文件与下载器文件对比，检索未做种文件

### v2.2 转种测试版（2025.09.07）

- 新增转种目标站点
- 新增：weiui 登录认证
- 新增：做种信息页面站点筛选
- 新增：每个站点单独设置代理
- 新增：pixhost 图床设置代理
- 新增：转种完成后自动添加种子到下载器保种
- 新增：默认下载器设置，可选择源种子所在的下载器或者指定下载器
- 新增：种子信息中声明部分内容的过滤
- 新增：从 mediainfo 中提取信息映射标签
- 修复：4.6.x 版本 qb 无法提取种子详情页 url 的问题
- 重构：将转种功能从单独页面移动至种子查询页面内
- 新增：种子在站点已存在则直接下载种子推送至下载器做种
- 新增：前端首页显示下载器信息

### v2.1 转种测试版（2025.09.02）

- 新增转种源站点
- 修复：种子筛选页面 UI 问题
- 修复：先打开转种页面，再到种子页面转种时无法获取种子信息的问题
- 修复：cookiecloud 无法保存配置的问题
- 修复：同时上传下载时，速率图表查看仅上传的显示问题
- 新增：发种自动添加种子到 qb 跳过校验
- 新增：种子页面排序和筛选参数保存到配置文件
- 新增：转种添加源站选择
- 修改：转种页面添加支持站点提示与参数提示

### v2.0 转种测试版（2025.09.01）

- 新增：转种功能 demo，支持转种至财神、星陨阁、幸运
- 新增：MediaInfo 自动判断与提取
- 新增：主标题提取与格式修改
- 新增：视频截图获取与上传图床
- 新增：转种功能多站点发布
- 新增：设置中的站点管理页面
- 重构：项目后端结构

### v1.2.1（2025.08.25）

- 适配更多站点的种子查询
- 修复：种子页面总上传量始终为 0 的问题
- 修复：站点信息页面 UI 问题

### v1.2（2025.08.25）

- 适配更多站点的种子查询
- 修改：种子查询页面为站点名称首字母排序
- 修改：站点筛选和路径筛选的 UI
- 新增：下载器实时速率开关，关闭则 1 分钟更新一次上传下载量（开启为每秒一次）
- 新增：下载器图表上传下载显示切换开关，可单独查看上传数据或下载数据
- 修复：速率图表图例数值显示不完全的问题
- 修复：站点信息页面表格在窗口变窄的情况下数据展示不完全的问题

### v1.1.1（2025.08.23）

- 适配：mysql

### v1.1（2025.08.23）

- 新增：设置页面，实现多下载器支持。

### v1.0（2025.08.19）

- 完成：下载统计、种子查询、站点信息查询功能。
