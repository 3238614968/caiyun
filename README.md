# 移动云盘管理系统

[![CI](https://github.com/3238614968/caiyun/actions/workflows/ci.yml/badge.svg)](https://github.com/3238614968/caiyun/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/3238614968/caiyun)](https://github.com/3238614968/caiyun/releases/latest)
[![Packages](https://img.shields.io/badge/GHCR-backend%20%2B%20frontend-blue?logo=docker)](https://github.com/3238614968/caiyun/packages)

[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white)](./backend/go.mod)
[![Vue](https://img.shields.io/badge/Vue-3-42B883?logo=vuedotjs&logoColor=white)](./frontend/package.json)
[![MySQL](https://img.shields.io/badge/MySQL-8.0+-4479A1?logo=mysql&logoColor=white)](./docker-compose.yml)
[![Redis](https://img.shields.io/badge/Redis-7.0+-DC382D?logo=redis&logoColor=white)](./docker-compose.yml)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

面向移动云盘账号运营场景的全栈自动化平台。系统提供多账号托管、活动任务执行、账号邮件互发与互助、商品同步、定时抢兑、待领奖品展示、云朵趋势和实时状态推送，并具备队列调度、数据迁移、健康检查及多种部署能力。

生产环境采用统一后端制品 `caiyun-linux`。API、Worker 和数据库迁移通过独立子命令运行，并作为不同进程部署，以确保职责隔离和发布过程可控。

本文发布说明已于 **2026-12-29** 核对。**v1.1.4 已作为 Latest 正式版发布**，包含年度/限时非兑换任务、许愿与福袋适配、同用户新版邀请和状态确认修正；变更、资源消耗及已知边界见[更新日志](./CHANGELOG.md)与[v1.1.4 发布说明](./docs/releases/v1.1.4.md)。[正式 Release](https://github.com/3238614968/caiyun/releases/tag/v1.1.4) 提供34个附件，前后端镜像指向同一发布提交 `9eae499`；发布不等于生产部署，不保证全部账号完成活动。v1.1.3 仍保留，上游抢兑客户端版本继续为13.4.3，与系统发布号不同。已有账号的旧版加密凭据可选择兼容读取，具体设置见[旧版凭据兼容](#旧版凭据兼容)。

## 目录

- [核心能力](#核心能力)
  - [活动任务与多账号](#活动任务与多账号)
  - [纯 HTTP 抢兑配置](#纯-http-抢兑配置)
  - [如何更新与邀请任务](#如何更新与邀请任务)
- [系统架构](#系统架构)
- [技术栈](#技术栈)
- [一键部署](#一键部署)
- [快速开始](#快速开始)
  - [Android Termux 部署（免 Docker、免 root）](#android-termux-部署免-docker免-root)
- [配置管理](#配置管理)
  - [旧版凭据兼容](#旧版凭据兼容)
- [开发与质量验证](#开发与质量验证)
- [构建与发布](#构建与发布)
- [版本镜像与 Release 附件](#版本镜像与-release-附件)
- [可观测性与运维](#可观测性与运维)
- [项目结构](#项目结构)
- [相关文档](#相关文档)
- [安全与贡献](#安全与贡献)

## 核心能力

| 领域 | 说明 |
| --- | --- |
| 身份与会话 | 注册、登录、Cookie/JWT 会话、刷新令牌、邮箱找回和会话版本失效 |
| 账号管理 | 多账号托管、到期自动刷新 Token、连续刷新失败后的暂停、更新凭据及手动恢复 |
| 自动任务 | 签到、任务中心、AI 活动、备份奖励、139 邮箱互发和活动互助；按账号隔离配置 |
| 兑换中心 | 商品同步、多账号抢兑、每日多个时间点、单次/长期抢兑与失败重试 |
| 领奖专区 | 按账号展示全部待领奖品，支持搜索、到期筛选、分页、刷新和领取指引 |
| 云朵统计 | 当前余额、今日任务收益、全局排名和历史趋势；缺失或覆盖不全的数据保留断点 |
| 异步处理 | Redis Streams/List 队列、并发控制、分布式锁、Outbox、幂等和死信处理 |
| 实时推送 | SSE 优先，保留 WebSocket；支持重连、消息序列和离线补偿 |
| 数据治理 | 版本化 SQL 迁移、敏感字段加密和密钥轮换 |
| 运行保障 | 健康探针、结构化日志、指标监控、回滚脚本和制品校验 |

### 活动任务与多账号

可在管理页面配置任务，按账号执行或由 Worker 批量调度。主要任务组如下，完整覆盖范围和上游条件见[任务覆盖文档](./backend/docs/TASK_COVERAGE.md)。

| 任务组 | 主要能力 |
| --- | --- |
| 日常任务 | 每日签到、微信签到/抽奖、备份及云朵翻倍、任务中心巡检、消息奖励和云朵统计 |
| AI 与活动任务 | 算力大作战、许愿活动、趣玩 AI、校园海报、AI 图像/扫描/写真及限时任务 |
| 新版年度活动 | `annual26`：年度报告、新版趣玩 AI 限时活动；接入视频创作、MClaw、工位识别、扫描、真实照片备份、抽奖与AI豆/清零盘点；默认所有账号执行，由管理员统一控制 |
| 多账号协作 | `mail_mutual`：139 邮箱账号互发；`mutual_assist`：许愿、算力、趣玩 AI 及新版年度/限时活动互助 |
| 奖励与权益 | `prize_center`、`hidden_rewards`、`upgrade_gift`、`student_perks`、`mcloud_day` |
| 扩展活动 | `fun_ai_mail`、`family_circle`、`meitu_backup`、`red_invite`、`unloading_1t`、`rafflecode`、`ai_store` |
| 新增与恢复活动 | `lantern`：猜灯谜得红包；`liveflower`：直播首次赠花；`cloudphone`：云手机红包派对；`shake`：新版全网抽抽乐 |
| 设备状态 | `notice_switch`、`album_backup_report`：按账号配置真实通知与备份状态 |
| 中国移动 CoC 活动 | `coc3` 权益市场、`coc_web6` 7 日打卡与网龄成长、`coc3_scan` 活动目录只读扫描（默认关闭） |
| 咪咕音乐 | 登录即送、每日签到、新人礼、社区/移动APP任务、饭点/晚安打卡、听歌档位领奖和金币/音符统计 |

- 邮件互发和活动互助仅在**同一网站用户名下的活跃云盘账号**之间执行，至少需要两个账号。
- 邮件按有向账号对去重：A 发给 B 与 B 发给 A 分别计算，每对每自然月最多一次。单次执行最多发信 `CAIYUN_MAIL_MUTUAL_MAX_SENDS_PER_RUN` 封，默认 20；账号较多时由后续批次继续处理。
- 139 邮箱互发使用云盘账号对应的邮箱授权。网站密码找回邮件使用单独的 SMTP 配置。
- 云盘凭据到期时优先刷新；单纯到期不会停用账号。连续 3 次刷新/获取 JWT 失败后暂停，更新凭据或手动启用可重置错误计数。
- 任务完成以服务端状态为准；短信验证码、学生资格、设备真实状态、库存和活动开放条件会影响可执行范围。AI 豆兑换等默认关闭的操作需要主动启用或单独执行。
- 猜灯谜使用本地已知谜底，每次执行最多抽奖 4 次，服务端返回每日限额即停止；抽抽乐默认抽奖 3 次。直播仅领取首次参与赠花，红包派对仅执行已确认可发币的 `MONTHLY_5`、`INSTALL_1`，并区分任务登记与余额到账。云币、红花和活动奖品不计入云朵收益。
- 升级后使用新版后端执行 `migrate` 同步任务定义，再重启 API、Worker；原有任务的启用状态会保留。旧版默认关闭的 `cloudphone`、`shake` 需在管理页面主动启用，新增 `lantern`、`liveflower` 默认加入批次。

领奖专区位于「兑换中心 → 领奖专区」。普通用户查询自己的账号，管理员可选择托管账号；查询接口为 `GET /api/v1/exchange/prizes?account_id=账号ID`，附加 `refresh=1` 可强制刷新。

咪咕音乐复用账号已有云盘凭据自动换票，新增 9 个任务项，保留原有任务配置、日志与通知格式。饭点、晚安分别有独立定时，从北京时间 12:00、22:00 开始，窗口内每 20 分钟补查派发并按当天账号去重，兼容 Worker 中途重启；听歌默认按参考项目协议补报至 30 分钟后领取已达标奖励，可设为仅领奖。金币和 AI 音符不计入云朵收益。升级后运行 `caiyun migrate` 同步任务定义；配置、接口边界和验证说明见 [咪咕音乐任务接入](./backend/docs/MIGU_MUSIC.md)。

云朵奖励按 `infoV3.receiveList` 的实际 `recordId` 逐项通过 `receiveV3` 领取，并复查记录与余额；日志统计实际到账。抢兑使用 `exchangeV3` 的 POST/JSON 请求及设备标识。抓包对照、验证与边界见 [V3 领取和兑换报告](./backend/docs/2026-09-30_protocol-云盘领取与抢兑-report.md)。

日常批次先执行活动，再领取新增云朵、更新统计和清理资源；重复批次跳过当天已成功的动作，继续未完成项。多账号批量操作有并发上限，同账号保持任务顺序；抢兑提前准备设备与会话。性能和失败状态说明见 [任务流程优化](./backend/docs/TASK_EXECUTION_PERFORMANCE.md)。

任务日志中的常见异常（[issue #2](https://github.com/3238614968/caiyun/issues/2)）应按服务端状态判断，不能将红色失败统一忽略或改成成功：

| 现象 | 当前处理方式 |
| --- | --- |
| 签到 `614 / 活动太火爆啦` | 只提交一次签到，再查询今日签到状态；复查明确已签到才算成功，否则保留原始错误，不自动重放签到 |
| 云朵大战 `json: cannot unmarshal…` | 兼容数字和字符串形式的状态码、整数计数；缺失令牌、剩余次数或非零业务码仍报错，单局失败立即停止并返回真实原因 |
| 复活卡奖励 `500 / 2025年…` | 明确未持卡时不发起领取，已领取提示按已领处理；其他 500 保留失败，即使同时带有 `success: true` 也不误报成功 |
| 云手机红包空 `retCode / desc` | 使用 `header.status / errMsg / data` 响应结构；任务登记不等于云币到账，真实设备前置条件未满足时保留待确认 |
| 领取云朵、邀请好友“访问资源不存在” | 云朵按实际记录通过 `receiveV3` 领取并确认；邀请好友只核对分享奖励记录，不调用旧版统一领取接口 |
| 任务列表某分组查询失败（如 `cloudEmail`） | 继续处理其他已查询成功的分组和奖励，同时保留失败分组及“不能确认完成”，不会把不完整列表记为全部完成 |

以上兼容与状态确认由模拟响应回归测试验证，不保证上游活动始终开放。升级后重启同版本 API、Worker 并重新执行任务查看新日志；历史失败日志不会被改写。

移除云盘账号会停用并清除登录凭据，保留原账号 ID、日志、统计和兑换历史；同一用户重新添加相同手机号可恢复仍存在的记录。旧版本已经物理清除的数据需从数据库备份恢复。账号恢复和凭据问题按[生产故障排查](./deploy/TROUBLESHOOTING.md)处理；私有审计材料不作为公开部署依赖。

首页「今日获得」统计任务收益，云朵趋势统计余额净变化；兑换支出会影响余额。历史缺失或账号覆盖不全时显示断点，新增账号的初始余额不会当作任务收益。

### 纯 HTTP 抢兑配置

v1.1.3 支持无需浏览器的 template 模式。把以下配置合并到实际运行 API/Worker 的私有环境，模板由管理员单独提供：

```dotenv
CAIYUN_EXCHANGE_SESSION_MODE=template
CAIYUN_EXCHANGE_DEVICE_TEMPLATE_FILE=/etc/caiyun/private/exchange-device-template.json
CAIYUN_EXCHANGE_SLIDE_SOLVER=builtin
```

- 路径是占位示例，需替换为自己的绝对路径。模板是含字符串 smid、最多 64 KiB 的已处理 SDK 字段 JSON，不是账号配置或完整抓包。
- 真实模板、账号授权和私有环境不会包含在 GitHub、Release 或镜像中；默认镜像不含浏览器，不会自动采集或生成缺失模板。
- Compose 使用 `CAIYUN_EXCHANGE_DEVICE_TEMPLATE_HOST_FILE` 和 [纯 HTTP 覆盖文件](./docker-compose.exchange-template.yml)只读挂载，不能把宿主机路径直接当成容器路径。
- `auto` 有模板路径时选择 template，否则选择 browser；browser 仅作为可选的隔离有头浏览器/CDP 初始化路径。初始化失败停止，不自动回退。
- 保留月度保护、提交边界与未知结果不重提。614 不自动重新签发后重试；缺业务码、缺订单或网络中断需先核对领奖记录。

完整配置、容器权限、升级和失败排查见[纯 HTTP 部署指南](./deploy/EXCHANGE_HTTP.md)与[13.4.3 修复说明](./backend/docs/2026-12-28_exchange_1343_repair.md)。CI 只验证代码与模拟/隔离环境，不代表真实账号或库存已验收，不保证抢兑成功率。

### 怎么设置抢兑时间？

1. 到「兑换中心 → 商品中心」选择「定时抢兑」或「预定」。库存是同步时的快照，不代表此刻有货。「立即兑换」只在管理员开启后显示，确认后直接提交，不会等到开抢。
2. 选择账号，按活动页核对**北京时间**。新任务优先填入商品同步时提供的参考场次；未提供时才使用旧默认值（饮品券 10:30，其他 10:00）。例如活动 16:00 开抢，就填 16:00，不要填预热时间 15:59。输入新时间后点「添加时间」，删除不需要的时间标签。
3. 看清「预计下次」。关闭长期抢兑时只执行最近一场，**不是每个时间点都试一次**；开启后每天按所选时间执行，成功后仍会继续，可能再次消耗云朵。会员商品保留本月同系列已兑换保护。
4. 在「抢兑任务」核对计划和最近结果。商品更新不会改写已有任务的时间；任务有独立时间时，修改账号规则不会覆盖它。老任务配置的工作日或休息日策略仍然生效。若新场次不在计划中，先核对旧任务状态，再按需重新建任务，避免重复兑换。

升级时先执行 `caiyun migrate`、`caiyun migrate --validate-only`，更新 API、Worker 和前端后，在「管理员面板 → 抢兑配置」选择有效账号，点击「更新商品数据」。迁移 026 只新增商品参考时间字段，不修改任务或历史记录。

明确失败的任务可通过“立即抢兑”手动重试，重新取得执行权并重置本轮重试次数，历史统计保留；运行中、已完成或结果待确认时仍会拦截。冲突日志显示当前任务状态，避免把历史 GK 当作新请求失败。说明见 [抢兑问题排查](./backend/docs/EXCHANGE_UI_TROUBLESHOOTING.md)。

抢兑统一提前 **1 分钟**预热：10:00 场次从 09:59:00 开始，16:00 从 15:59:00 开始，自定义时间同样适用。预热期间每 15 秒补查新增任务，Worker 在预热窗口内重启会立即补热；到点按日期、场次和任务 ID 去重派发，避免精确定时器与兜底重复执行。

### 如何更新与邀请任务

针对 [issue #3](https://github.com/3238614968/caiyun/issues/3) 的两个常见问题说明如下（早期“只替换 Go 文件”的做法已不适用于当前版本）：

#### 如何更新？

当前系统为前后端分离、API/Worker 独立进程与版本化 SQL 迁移架构，更新时**不要只替换单个 Go 文件或二进制**。标准顺序为：

1. 备份 MySQL、Redis、私有 `.env`（含数据加密密钥）和当前版本制品。
2. 校验新版本发布包或镜像版本（见[版本镜像与 Release 附件](#版本镜像与-release-附件)）。
3. 使用新版本后端执行 `migrate` 与 `migrate --validate-only`（从 v1.1.2 升级包含迁移 026，也会同步新增任务定义并保留管理员原有启停设置）。
4. 同步更新同一版本的 API、Worker 和前端静态资源；不要使用 `docker compose down -v`。
5. 核对 `./caiyun-linux version`、`curl -sS http://127.0.0.1:8080/livez` 及任务运行日志。

不同部署方式的完整步骤与回滚命令见：

- Docker Compose / GHCR 镜像：[`deploy/UPGRADE_ROLLBACK.md`](./deploy/UPGRADE_ROLLBACK.md#3-docker-compose-升级) 与 [GHCR 镜像覆盖](./docker-compose.ghcr.yml)
- Linux 单机（systemd）：`scripts/deploy-linux.sh` / `scripts/rollback-linux.sh`，详见 [`deploy/UPGRADE_ROLLBACK.md`](./deploy/UPGRADE_ROLLBACK.md#4-linux-单机升级)
- Kubernetes：[`deploy/UPGRADE_ROLLBACK.md`](./deploy/UPGRADE_ROLLBACK.md#5-kubernetes-升级)
- 源码构建与 Release 顺序：见下文[构建与发布](#构建与发布)和[发布说明](./docs/releases/v1.1.4.md)
- Android Termux：见[Android Termux 部署](#android-termux-部署免-docker免-root)

#### 可做邀请任务了吗？

目前已有三项邀请/互助相关任务接入代码，但是否能线上完成取决于账号数量、配置和上游风控/资格限制：

| 任务 | 默认状态 | 说明与边界 |
| --- | --- | --- |
| `invitefriends`（邀请好友看电影） | 默认启用并加入批次 | 按月最多 20 次分享上报，通过 `fxnrplus5` 奖励流水复查确认；待领云朵由领取任务统一处理 |
| `mutual_assist`（多账号活动互助） | 默认启用并加入批次 | 仅在**同一网站用户名下的其他活跃账号**之间轮换助力（至少 2 个账号），覆盖许愿 `SHARE_ACTIVITY`（使用运行时任务 ID）、算力大作战 `7`、趣玩 AI `taskSign=1`、欢乐透 `shareInvite` 及新版年度/趣玩 AI 限时活动邀请，最终以服务端状态和助力方资格为准 |
| `red_invite`（红包邀请 `National_Invitingtask`） | 默认关闭、不加入批次 | 已接入额度查询、风控检查、生成邀请码和接受邀请接口，需管理员按需启用。作为被邀请方时必须按手机号配置 `CAIYUN_REDINVITE_CODE_<手机号>`（不回退全局环境变量）。若活动侧 `risk` 未放行或返回 `3008`/`3009`/`3010`（异常行为、30 天内登录过 App、风控闸门等），任务不会绕过风控，而是如实记录原因并标记为 `pending` |

上述任务流程由单元测试与模拟 HTTP 响应验证；受上游风控、活动开放状态与账号资格约束，不保证线上一定能完成红包邀请或获得奖励。

## 系统架构

```mermaid
flowchart LR
  Browser[浏览器] -->|HTTPS / SSE| Edge[CDN / Nginx]
  Edge --> Frontend[Vue 3 前端]
  Edge --> API[Go API]
  API --> MySQL[(MySQL 8)]
  API <--> Redis[(Redis 7)]
  API --> Upstream
  Worker[Go Worker] <--> Redis
  Worker --> MySQL
  Worker --> Upstream[移动云盘上游接口]
  Redis -->|跨实例事件| API
  API -->|/events 或 /ws| Browser
```

| 运行单元 | 主要职责 |
| --- | --- |
| API | HTTP 接口、认证授权、业务管理、SSE/WebSocket 连接和事件投递 |
| Worker | 队列消费、自动任务、兑换执行、结果持久化和通知发布 |
| MySQL | 业务数据、任务状态、兑换记录、Outbox 和迁移版本 |
| Redis | 队列、缓存、分布式锁、限流和跨实例事件总线 |
| Nginx/CDN | 静态资源分发、反向代理和 SSE 长连接透传 |

## 技术栈

| 层级 | 组件 |
| --- | --- |
| 后端 | Go 1.27.5、Gin、GORM |
| 前端 | Vue 3、TypeScript、Vite |
| 数据 | MySQL 8、Redis 7 |
| 测试 | Go testing、Vitest、Playwright |
| 运维 | Docker Compose、Kubernetes、systemd、Nginx、Prometheus、Grafana |

## 一键部署

在仓库根目录执行以下命令，即可自动完成配置生成、镜像构建、数据库迁移、管理员初始化、服务启动和健康检查：

```bash
bash scripts/deploy-compose.sh --local
```

生产环境需要配置 HTTPS 域名：

```bash
PUBLIC_ORIGIN=https://cloud.example.com bash scripts/deploy-compose.sh --production
```

如果已经准备好有效的 `.env`，后续启动或更新也可以直接使用更短的纯 Compose 命令：

```bash
docker compose up --build -d
```

该命令会按照 Compose 依赖顺序执行数据库迁移和管理员初始化；全新环境首次部署仍建议使用上面的部署脚本，以自动生成安全配置并完成健康检查。

## 快速开始

### 环境要求

- Docker Engine 与 Docker Compose v2（Docker 部署）
- 推荐 Go `1.27.5`（与 CI/镜像发布构建一致）；最低兼容 `1.26.12`，旧工具链不启用 MySQL 直接列扫描优化
- Node.js `20.19+（20.x）` 或 `22.12+` 与 npm（前端源码开发，需满足 Vite 的 engines 要求）
- 可通过 `python` 命令调用的 Python 3（用于生成本地接口契约）
- MySQL `8.0+`、Redis `7.0+`（仅源码开发或外部依赖部署）

### 使用 Docker Compose

```bash
bash scripts/deploy-compose.sh
```

Windows PowerShell：

```powershell
.\scripts\deploy-compose.ps1
```

默认访问地址：

| 服务 | 地址 |
| --- | --- |
| Web 前端 | 脚本输出的 `CAIYUN_HTTP_PORT` 地址 |
| API 就绪探针 | 脚本输出的 `CAIYUN_API_PORT/readyz` 地址 |
| Worker 就绪探针 | 脚本输出的 `CAIYUN_WORKER_PORT/readyz` 地址 |

部署脚本会在首次运行时生成 `.env`、构建镜像、等待 MySQL/Redis 就绪、执行 `backend-migrate`、幂等创建初始管理员、启动 API/Worker/前端并执行健康检查。脚本不会覆盖已有 `.env`，也不会删除数据卷。

生产环境需要先准备 HTTPS 反向代理，并使用：

```bash
PUBLIC_ORIGIN=https://cloud.example.com bash scripts/deploy-compose.sh --production
```

如果只需要本地 HTTP 演示，可以显式使用：

```bash
bash scripts/deploy-compose.sh --local
```

### 本地源码运行

准备可用的 MySQL、Redis 和后端环境变量。以下命令从仓库根目录执行：先执行迁移，再在不同终端启动 API、Worker 和前端。

```bash
# 数据库迁移
(cd backend && go run ./cmd/caiyun migrate)

# API
(cd backend && go run ./cmd/caiyun api)

# Worker
(cd backend && go run ./cmd/caiyun worker)

# 前端开发服务器
cd frontend
cp .env.example .env.local
npm ci
npm run dev
```

### Android Termux 部署（免 Docker、免 root）

在没有 Docker 的 Android 手机上（如旧机型、vivo/小米等限制 Docker 的 ROM），可以用 [Termux](https://termux.dev/) 原生部署全栈。与 Docker 部署的差异点：

- **Go 二进制必须 CGO 编译**：Android 没有 `/etc/resolv.conf`，`CGO_ENABLED=0` 的纯静态二进制内置 DNS 解析器会回退查询 `127.0.0.1:53`（无监听）导致所有域名解析失败，表现为任务批量报 `upstream circuit is open`。正确做法是在 Termux 本机编译：

  ```bash
  pkg install -y golang clang git
  git clone https://github.com/<your>/caiyun && cd caiyun/backend
  CGO_ENABLED=1 GOOS=android GOARCH=arm64 CC=clang \
    go build -trimpath -ldflags="-s -w" -o caiyun-linux ./cmd/caiyun
  ```

- **前端在 PC 构建**：Termux 中 rollup 原生模块因 bionic libc 不兼容会失败，`npm run build` 后把 `dist/` 打包上传到手机 `~/caiyun/dist`。
- **数据库用 MariaDB 10.11+**（Termux 官方包，兼容 MySQL 协议；更新驱动前先用 `mariadbd --version` 确认版本），Redis/nginx 均有原生包。

部署步骤（全部脚本位于 [`deploy/termux/`](./deploy/termux)）：

```bash
# 1. 安装依赖
bash deploy/termux/install_deps.sh

# 2. 初始化 Redis + MariaDB（随机生成全部密钥到 ~/caiyun/secrets.env，勿提交）
bash deploy/termux/deploy_infra.sh

# 3. 生成 .env、执行迁移、启动 API(:8080) 与 Worker(:8081)
#    二进制放 ~/caiyun/caiyun-arm64.new；经 nginx 访问时先 export CAIYUN_ORIGIN=http://<手机IP>:5701
bash deploy/termux/deploy_app.sh

# 4. nginx 静态托管 + 反代，监听 :5701
bash deploy/termux/deploy_nginx.sh

# 5. 注册管理员（密码 ≥8 位含字母数字）
CAIYUN_ADMIN_USER=admin CAIYUN_ADMIN_PASS='yourpass' bash deploy/termux/create_admin.sh
```

**开机自启**：安装 Termux:Boot 后执行（脚本头部注释含国产 ROM 白名单注意事项）：

```bash
mkdir -p ~/.termux/boot
echo 'bash $HOME/caiyun/start_all.sh >> $HOME/caiyun/logs/boot.log 2>&1' \
  > ~/.termux/boot/00-caiyun.sh && chmod +x ~/.termux/boot/00-caiyun.sh
```

日常恢复/重启全部服务：`bash ~/caiyun/start_all.sh`（幂等）。

## 配置管理

### 后端配置

根目录 [`.env.example`](./.env.example) 是 Compose 和后端配置模板。生产环境至少应配置：

```dotenv
APP_ENV=production
DB_AUTO_MIGRATE=false
MYSQL_PASSWORD=<strong-password>
REDIS_PASSWORD=<strong-password>
JWT_SECRET=<random-value-at-least-32-characters>
DATA_ENCRYPTION_KEYS=v1=<32-byte-key>
DATA_ENCRYPTION_CURRENT_VERSION=v1
WORKER_MONITOR_TOKEN=<random-value>
TRUSTED_PROXIES=<proxy-ip-or-cidr>
```

敏感值应通过部署平台的 Secret 或环境变量注入。生产环境应显式关闭自动迁移，并在发布阶段单独执行 `caiyun-linux migrate`。

日常任务与账号协作的常用配置：

| 配置 | 默认值 | 作用 |
| --- | --- | --- |
| `TASK_SCHEDULE` | `0 8 * * *` | Worker 每日批次的 Cron 时间 |
| `TASK_CONCURRENCY` | 以部署模板为准 | 同时执行的账号任务数量 |
| `CAIYUN_MAIL_MUTUAL_MAX_SENDS_PER_RUN` | `20` | 单次邮箱互发任务的最大发信数 |
| `CAIYUN_TASK_SHAKE_TIMES` | `3` | 单次全网抽抽乐任务的抽奖次数，设为 0 可跳过 |
| `CAIYUN_TASK_SHAKE_DELAY_MS` | `1500` | 全网抽抽乐两次抽奖之间的间隔（毫秒） |
| `FIELD_CRYPTO_ALLOW_LEGACY_NO_AAD` | `false` | 是否读取历史无 AAD 的加密凭据 |

活动验证码、奖品 OID 和设备状态按账号配置，配置键追加 `_手机号`，具体键名和前置条件见[实现核对说明](./backend/docs/IMPLEMENTATION_RECHECK.md)。Docker 部署需将这些配置显式传入 Worker 的 `environment` 或 `env_file`。

### 旧版凭据兼容

数据库中的 `auth/token/jwt_token` 使用 AES-GCM 加密。新格式包含 AAD 校验上下文；历史无 AAD 密文可以选择继续兼容读取：

```dotenv
FIELD_CRYPTO_ALLOW_LEGACY_NO_AAD=true
```

API 和 Worker 使用相同配置，修改后重启两个进程。**保留历史密文对应的原始密钥与版本**；开启兼容后支持读取新旧密文，新写入凭据仍使用新格式，此模式无需执行 `reencrypt`。

也可以备份数据库后将旧数据转换为新格式。在加载现有数据库和加密配置的目录执行：

```bash
# 只读扫描，确认历史数据可解密
./caiyun-linux reencrypt

# 扫描成功、数据库备份完成后执行
./caiyun-linux reencrypt --apply
```

迁移完成后可将兼容开关设为 `false` 并重启 API、Worker。密钥不匹配或密文损坏时，开启兼容也无法恢复凭据；领奖接口会返回 409 和具体处理提示。完整排查步骤见[部署凭据修复说明](./backend/docs/DEPLOYMENT_CREDENTIAL_HOTFIX.md)。

### 前端配置

前端配置模板位于 [`frontend/.env.example`](./frontend/.env.example)。所有 `VITE_*` 变量均在构建阶段写入静态产物，配置变更后需要重新构建。

```dotenv
VITE_API_BASE_URL=
VITE_PUSH_TRANSPORT=sse
VITE_SSE_URL=/events
# VITE_WS_URL=/ws
```

| 推送模式 | 配置值 | 使用场景 |
| --- | --- | --- |
| SSE | `sse` | 默认生产配置，适用于不支持 WebSocket Upgrade 的 CDN |
| WebSocket | `ws` | 直连源站或已确认支持 WS/WSS 的网络 |
| 自动选择 | `auto` | 同一前端产物需要兼容多种网络环境 |

SSE 支持同源 Cookie 会话、`Last-Event-ID` 重放、可配置心跳和 Nginx 禁缓冲。部署要求与验证方法参见 [`deploy/CDN_SSE.md`](./deploy/CDN_SSE.md)。

## 开发与质量验证

依赖安装应使用锁文件：前端执行 `npm ci`，后端保持 `go.mod` 与 `go.sum` 同步。

| 命令 | 作用 |
| --- | --- |
| `make test` | 执行后端单元测试和前端 Vitest 测试 |
| `make vet` | 执行 Go 静态检查 |
| `make redis-integration` | 执行 Redis 队列集成测试 |
| `make frontend-e2e` | 执行 Playwright 端到端测试 |
| `make openapi-check` | 生成并校验本地 OpenAPI 路由清单 |
| `cd frontend && npm run typecheck` | 校验 Vue/TypeScript 类型 |
| `cd frontend && npm run lint` | 执行 ESLint |
| `cd frontend && npm run bundle:budget` | 校验前端产物体积预算 |

后端测试文件与实现代码同目录，命名为 `*_test.go`；前端单元测试命名为 `*.test.ts`，端到端测试命名为 `*.spec.ts`。CI 还会执行 Go race detector、MySQL/Redis 集成测试、漏洞扫描、构建验证和部署脚本检查。

n8n 测试汇总工作流、导入说明和脱敏测试摘要见 [`scripts/n8n/README.md`](./scripts/n8n/README.md)。工作流接收本地测试结果并校验汇总，不替代实际测试或 CI。

## 构建与发布

### 构建制品

```bash
make build
```

默认后端构建目标为 **Linux AMD64（x86_64）**，`CGO_ENABLED=0`，输出 ELF 静态可执行程序。Android/Termux 使用上文的专用构建方式。

Windows PowerShell 可使用仓库脚本构建和打包；前端构建前需安装可通过 `python` 命令调用的 Python 3：

```powershell
.\scripts\build-linux.ps1
Push-Location frontend
npm ci
npm run build
Pop-Location
.\scripts\package-release.ps1 -BuildId (Get-Date -Format "yyyyMMdd-HHmmss")
```

主要输出：

- `backend/caiyun-linux`
- `backend/SHA256SUMS`
- `frontend/dist/`

统一后端制品支持以下命令：

```bash
./caiyun-linux api
./caiyun-linux worker
./caiyun-linux migrate
./caiyun-linux migrate --validate-only
./caiyun-linux reencrypt --table all --batch-size 200
./caiyun-linux version
```

### 发布顺序

1. 备份数据库和当前运行制品。
2. 部署新版本 `caiyun-linux`。
3. 执行 `caiyun-linux migrate` 和 `migrate --validate-only`。
4. 使用同一版本分别重启 API 与 Worker。
5. 构建并发布 `frontend/dist/`。
6. 验证 Nginx 配置并重新加载服务。
7. 检查健康探针、Worker 指标和 `/events` 长连接。

确认磁盘制品与运行中的 API 都已更新，默认 API 端口为 8080：

```bash
./caiyun-linux version
curl -sS http://127.0.0.1:8080/livez
```

对比两处 `version` 与 `build_time`。磁盘文件已替换但进程未重启时，接口仍会运行旧版本。抢兑调度、领奖接口和界面修改需同步更新 API、Worker、前端。

systemd、Kubernetes、制品打包和回滚流程参见 [`deploy/README.md`](./deploy/README.md)。

## 版本镜像与 Release 附件

正式版附件从 [Releases](https://github.com/3238614968/caiyun/releases/latest) 获取，前后端版本镜像见 [GitHub Packages](https://github.com/3238614968/caiyun/packages)。当前发布目标为 **Linux AMD64**；Android/Termux 仍需使用上文的本机 CGO 构建方式。

```sh
docker pull ghcr.io/3238614968/caiyun/caiyun-backend:v1.1.4
docker pull ghcr.io/3238614968/caiyun/caiyun-frontend:v1.1.4
```

已有完整私有配置时，可使用 [GHCR 覆盖文件](./docker-compose.ghcr.yml)固定前后端版本，API、Worker、迁移和管理员初始化使用相同后端镜像：

```sh
# 先校验配置并拉取版本镜像，不自动覆盖私有环境
CAIYUN_IMAGE_TAG=v1.1.4 docker compose -f docker-compose.yml -f docker-compose.ghcr.yml config --quiet
CAIYUN_IMAGE_TAG=v1.1.4 docker compose -f docker-compose.yml -f docker-compose.ghcr.yml pull
# 已备份且获得部署授权后再启动；如启用纯 HTTP，三个命令均追加纯 HTTP 覆盖文件
CAIYUN_IMAGE_TAG=v1.1.4 docker compose -f docker-compose.yml -f docker-compose.ghcr.yml up -d --no-build
```

启用纯 HTTP 时，在每次 Compose 命令中同时追加 `-f docker-compose.exchange-template.yml`，并提供真实模板的私有宿主机路径。优先固定版本或镜像 digest，不覆盖旧版本标签，也不依赖浮动 latest。

注意：v1.1.4 标签及已签名 Release 附件保留发布快照，附件中的 GHCR 覆盖文件默认仍为 v1.1.3。使用附件升级时须在每条命令中显式提供上面的 `CAIYUN_IMAGE_TAG=v1.1.4`；源码默认值的后续同步不会改写原始附件。

Release 提供统一后端、前端静态包、迁移/运维附件、Compose 覆盖文件、纯 HTTP 配置示例、升级指南、SBOM、SHA256SUMS 及签名。下载后先验证校验和与签名；私有模板和环境配置始终由部署者单独保管。从 v1.1.2 升级包含迁移 026，必须执行全部迁移与结构验证，不只替换二进制。

## 可观测性与运维

### 健康探针

| 端点 | 语义 |
| --- | --- |
| `/livez` | 进程存活状态 |
| `/readyz` | MySQL、Redis、队列等依赖就绪状态 |
| `/startupz` | 应用初始化状态 |

```bash
bash scripts/health-check.sh
PUBLIC_URL=https://example.com/readyz bash scripts/health-check.sh
```

### 常用诊断

```bash
# 校验数据库结构
./caiyun-linux migrate --validate-only

# 验证 SSE 连接
curl -N --http1.1 \
  -H 'Cookie: auth_token=<token>' \
  https://example.com/events

# 查看 Compose 服务日志
docker compose logs -f backend-api backend-worker
```

Prometheus 告警规则和 Grafana 仪表盘位于 `deploy/monitoring/`。应用日志采用结构化输出，并通过请求 ID 关联 API 请求、队列任务和后台执行结果。

## 项目结构

```text
.
├── backend/
│   ├── cmd/caiyun/              # 统一后端入口
│   ├── internal/                # 业务、仓储、队列、认证和监控实现
│   ├── migrations/              # 版本化 SQL 迁移
│   ├── docs/                    # 后端运维与迁移文档
│   └── configs/                 # 运行和监控配置
├── frontend/
│   ├── src/                     # Vue 应用源码
│   ├── e2e/                     # Playwright 测试
│   └── public/                  # 静态资源
├── deploy/                      # systemd、CDN 和监控配置
├── k8s/                         # Kubernetes 清单
├── scripts/                     # 构建、发布、回滚和验证脚本
├── docker-compose.yml           # 本地及单机部署编排
└── Makefile                     # 统一工程命令
```

## 相关文档

### 部署与运维

- [`deploy/README.md`](./deploy/README.md)：部署方式选择与生产配置基线
- [`deploy/DOCKER_COMPOSE.md`](./deploy/DOCKER_COMPOSE.md)：Docker Compose 整套部署
- [`deploy/DOCKER_STANDALONE.md`](./deploy/DOCKER_STANDALONE.md)：独立 Docker 容器部署
- [`deploy/SINGLE_HOST.md`](./deploy/SINGLE_HOST.md)：Linux 单机与 systemd 部署
- [`deploy/SOURCE_DEPLOYMENT.md`](./deploy/SOURCE_DEPLOYMENT.md)：源码开发与构建部署
- [`deploy/KUBERNETES.md`](./deploy/KUBERNETES.md)：Kubernetes 集群部署
- [`deploy/NGINX_TLS.md`](./deploy/NGINX_TLS.md)：Nginx、HTTPS、SSE 与 WebSocket
- [`deploy/UPGRADE_ROLLBACK.md`](./deploy/UPGRADE_ROLLBACK.md)：版本升级、发布验证与回滚
- [`deploy/BACKUP_RESTORE.md`](./deploy/BACKUP_RESTORE.md)：MySQL、Redis、配置备份与灾难恢复
- [`deploy/TROUBLESHOOTING.md`](./deploy/TROUBLESHOOTING.md)：生产故障定位与处理
- [`deploy/monitoring/README.md`](./deploy/monitoring/README.md)：Prometheus、Grafana 与告警接入
- [`deploy/CDN_SSE.md`](./deploy/CDN_SSE.md)：SSE/CDN 配置与验证
- [`deploy/BAIDU_CDN_WEBSOCKET.md`](./deploy/BAIDU_CDN_WEBSOCKET.md)：WebSocket/CDN 配置

### 后端专项

- [`backend/docs/TASK_COVERAGE.md`](./backend/docs/TASK_COVERAGE.md)：任务覆盖、多账号协作与上游条件
- [`backend/docs/ACTIVITY_COVERAGE_COMPLETION.md`](./backend/docs/ACTIVITY_COVERAGE_COMPLETION.md)：新增活动接口与任务实现
- [`backend/docs/IMPLEMENTATION_RECHECK.md`](./backend/docs/IMPLEMENTATION_RECHECK.md)：协议、账号配置及实现二次核对
- [`backend/docs/EXCHANGE_UI_TROUBLESHOOTING.md`](./backend/docs/EXCHANGE_UI_TROUBLESHOOTING.md)：抢兑时间、滑块、领奖与趋势说明
- [`backend/docs/DEPLOYMENT_CREDENTIAL_HOTFIX.md`](./backend/docs/DEPLOYMENT_CREDENTIAL_HOTFIX.md)：历史凭据兼容、409/500 与部署恢复
- [`backend/docs/OPERATIONS_CHECKLIST.md`](./backend/docs/OPERATIONS_CHECKLIST.md)：生产运维检查表
- [`backend/docs/ENCRYPTION_ROTATION.md`](./backend/docs/ENCRYPTION_ROTATION.md)：敏感字段密钥轮换
- [`backend/docs/REDIS_STREAMS_QUEUE_MIGRATION.md`](./backend/docs/REDIS_STREAMS_QUEUE_MIGRATION.md)：队列迁移说明

## 安全与贡献

- 仓库中不得提交 `.env`、Cookie、Token、账号信息、生产日志或真实业务数据。
- SQL 变更应同步维护 `backend/migrations/` 和 `backend/internal/dbmigrate/sql/`。
- 功能变更应附带相应测试，并通过后端测试、前端类型检查、单元测试和构建验证。
- 发布相关变更应说明数据库迁移、配置兼容性和回滚方案。
- 提交应保持变更范围清晰，并在说明中列出验证命令；项目许可证参见 [`LICENSE`](./LICENSE)。
