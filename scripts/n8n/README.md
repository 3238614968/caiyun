# n8n 测试汇总

将本地测试结果提交给 n8n，校验检查项、退出码和测试数量，再返回汇总。仓库工作流默认停用，不包含原实例地址、密钥、凭据引用、原 Webhook 路径或执行记录。

## 文件

| 文件 | 用途 |
| --- | --- |
| [project-test-summary.workflow.json](./project-test-summary.workflow.json) | 可导入的三节点工作流 |
| [reports/2026-11-30-summary.json](./reports/2026-11-30-summary.json) | 脱敏的机器可读测试结果，也可用作提交示例 |
| [reports/2026-11-30-summary.md](./reports/2026-11-30-summary.md) | 测试结果、覆盖限制和执行环境说明 |

## 导入并提交报告

1. 在自己的 n8n 中从文件导入 `project-test-summary.workflow.json`。导入后保持停用，先检查三个节点：接收报告、校验汇总、返回结果。
2. 为 Webhook 配置请求认证和对应的 n8n 凭据，并将默认路径 `caiyun-project-test-report` 改为自己的路径。凭据只在 n8n 中配置，不写入工作流文件或 Git。
3. 启用工作流，从 Webhook 节点复制接收地址。在当前终端设置 `N8N_REPORT_URL` 为该地址、`N8N_REPORT_AUTH_HEADER` 为与认证配置一致的完整请求头。不要把真实值保存到仓库。
4. 在仓库根目录执行下面的 Bash 命令。示例会提交归档的历史结果；提交新结果时，应先完成测试并替换报告文件、日期和运行标识。

```bash
: "${N8N_REPORT_URL:?请先设置 Webhook 接收地址}"
: "${N8N_REPORT_AUTH_HEADER:?请先设置与 Webhook 认证配置一致的请求头}"
curl --fail-with-body --request POST "$N8N_REPORT_URL" \
  --header 'Content-Type: application/json' \
  --header "$N8N_REPORT_AUTH_HEADER" \
  --data-binary @scripts/n8n/reports/2026-11-30-summary.json
```

5. 在 n8n 中核对执行状态和返回的检查数量。测试结束后停用工作流，并确认原接收地址已不可用。按需保留工作流和执行记录；不要把含请求头或实例信息的执行导出提交到 Git。

## 输入和返回值

输入沿用归档 JSON 的结构：

- `schema_version` 固定为 `1`，`project` 固定为 `移动云盘`。
- `run_id` 和 `observed_at` 标识本次结果；归档版本仅保留公开的日期标识。
- `checks` 必须包含工作流列出的 13 个检查 ID，每项包含状态和整数退出码。`passed` 对应退出码 `0`；非通过状态对应非零退出码。
- 有测试数量时，`total` 必须等于 `passed + failed + skipped`。通过的检查必须至少有一项通过测试，且没有失败测试。
- `limitations` 记录未覆盖场景。归档中的 `n8n_verification` 是历史核验摘要，不参与输入判定；它不会因重新提交报告而自动更新。

工作流只接收和校验调用方提供的统计，不会下载项目、运行本地命令或直接访问本机服务。缺失检查、重复 ID、非法状态或数量不一致会让校验节点失败。

| `overall` | 含义 | 正常汇总响应 |
| --- | --- | --- |
| `passed` | 13 项检查通过，且没有覆盖限制 | HTTP 200 |
| `partial` | 存在跳过、阻塞或覆盖限制 | HTTP 200 |
| `failed` | 至少有一项检查失败 | HTTP 422 |

`overall=partial` 与 n8n 的执行状态是两个维度：n8n 可以成功生成一份覆盖不完整的测试汇总。

## 归档边界

仓库仅保存可复用工作流和脱敏统计，不保存 API 密钥、认证请求头、Cookie、账号、实例域名、原 Webhook 路径、工作流实例 ID、执行 ID、完整请求或原始日志。工作流节点代码中的 `$execution.id` 是运行时表达式，不是原实例的执行标识。
