# 抢兑纯 HTTP 部署与升级

适用于 v1.1.3 及之后版本。抢兑协议客户端版本为 13.4.3，与本系统的发布版本不是同一编号。

## 前置条件

- API、Worker 和前端使用同一发布版本，保留现有数据库、Redis、网站密钥及数据加密配置。
- 管理员提供已有的私有设备模板：单个、非空、最多 64 KiB 的已处理 SDK 字段 JSON，含字符串 smid。不是账号文件、原始设备属性、完整抓包或加密请求外层。
- 将真实模板保存在源码、发布目录和 Web 静态目录之外。模板不随仓库、镜像或 Release 分发，不写入日志、环境变量内容或外部识别服务。
- 模板必须对实际运行 API/Worker 的用户可读；容器以非 root 用户运行，使用最小必要的文件读取权限，不使用宽泛的写入权限或特权容器。

## 原生 Go、systemd 与 Termux

将随附的 `exchange.env.example` 中配置合并到现有私有环境文件，**不要用它替换完整配置**：

```dotenv
CAIYUN_EXCHANGE_SESSION_MODE=template
CAIYUN_EXCHANGE_DEVICE_TEMPLATE_FILE=/etc/caiyun/private/exchange-device-template.json
CAIYUN_EXCHANGE_SLIDE_SOLVER=builtin
CAIYUN_EXCHANGE_SLIDE_MIN_CONFIDENCE=0.75
```

示例路径仅为部署占位，必须替换为自己的实际文件；Windows 可使用带盘符的绝对路径，Termux 使用其本地绝对路径。启动器从工作目录或制品目录加载 `.env`，已有进程环境优先；systemd 也可用 `EnvironmentFile` 注入。API 和 Worker 必须收到相同配置。

标准 Release 后端是 Linux AMD64，不是 Android/Termux 制品；Termux 必须按主 README 在本机使用 CGO 构建，不能直接运行 Linux AMD64 附件。

## Docker Compose

在现有完整私有 `.env` 中配置：

```dotenv
CAIYUN_EXCHANGE_SESSION_MODE=template
CAIYUN_EXCHANGE_DEVICE_TEMPLATE_HOST_FILE=/etc/caiyun/private/exchange-device-template.json
CAIYUN_EXCHANGE_SLIDE_SOLVER=builtin
```

使用基础 Compose 与纯 HTTP 覆盖文件：

```sh
# 先求值和验证，不启动服务
docker compose -f docker-compose.yml -f docker-compose.exchange-template.yml config --quiet
# 在已备份且获得部署授权的环境中更新服务
docker compose -f docker-compose.yml -f docker-compose.exchange-template.yml up -d --build
```

覆盖文件将宿主机模板只读挂载到 API/Worker 的固定容器路径，并设置 template/builtin。不会把 Windows 宿主机路径当作 Linux 文件名，也不会自动创建缺失的宿主机路径。单独使用基础 Compose 不会自动挂载模板。

版本镜像可从 GitHub Packages/GHCR 获取，API、Worker、迁移任务使用相同的后端镜像。选择预构建镜像时还需按主 README 提供前后端镜像覆盖配置，并使用 `--no-build`；不要将示例中的本地源码构建命令误认为镜像已更新。

## 验证和失败处理

1. 备份现有制品、数据库、配置及加密密钥，验证 SHA256SUMS 和签名。
2. 从旧版本整体升级时执行新制品的 `migrate`、`migrate --validate-only`；本次协议修复本身不新增迁移，但从 v1.1.2 升级仍包含迁移 026。
3. 更新同版本 API、Worker 和前端，确认 `/readyz` 与 `/livez` 的版本和构建信息；避免仅替换磁盘文件而不更新运行进程。
4. 检查设备模板的路径、可读性、格式与所选模式。格式检查不是脱敏工具，不保证模板可被官方设备服务接受。
5. 核对北京时区、任务预计下次时间和预热结果；不要用真实兑换作为部署健康检查，不开启高频探针或提高请求并发。

配置错误、模板错误或初始化失败会停止，不自动切换通道。614 不会自动重新签发设备并重提；缺业务码、缺订单、重定向或网络中断等保留为未知结果。先核对领奖专区与历史记录，未知结果不要再次提交。

## 可选浏览器模式

`CAIYUN_EXCHANGE_SESSION_MODE=browser` 使用独立的有头 Chromium 或受信任 CDP，只负责初始化，不继承个人 profile 或业务 Cookie。浏览器不会自动下载，默认 Go 镜像不含浏览器。`auto` 设置模板路径时选 template，否则选 browser；失败不自动回退。纯 HTTP 部署无需配置浏览器。

详细实现、离线验证和边界见主仓库的 `backend/docs/2026-12-28_exchange_1343_repair.md`。CI 通过不等于真实账号或上游兑换效果已经验收，也不保证库存或抢兑成功率。
