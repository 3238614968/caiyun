# 节假日表导入说明

每日抢兑调度支持 `calendar_dates` 表，并按任务的 `calendar_policy` 判断是否执行：

- `all`（默认）：每天按配置的抢兑时间执行，不受工作日限制。
- `workday`：工作日执行，节假日跳过。
- `holiday`：节假日/休息日执行，工作日跳过。
- 任务的 `workday_dates`、`holiday_dates` 可作为单任务日期例外；未命中任务例外时读取 `calendar_dates`，再未命中时按周六、周日为休息日回退。
- 每日调度的 `restock_cycle`、历史 Cron 字段仍按每日时间点兼容处理，不会重新启用旧周期语义。

导入方式：

```bash
DB_HOST=127.0.0.1 DB_PORT=3306 DB_USER=caiyun_app DB_PASSWORD='***' DB_NAME=caiyun \\
  bash scripts/import-calendar.sh deploy/calendar/zh-cn-2026.csv
```

`deploy/calendar/zh-cn-2026.csv` 内置的是 2026 法定节日兜底种子；生产建议按国务院办公厅当年正式放假通知补齐完整连休和调休工作日后再导入。导入后，只有 `calendar_policy=workday` 或 `holiday` 的任务会受日历影响；`all` 策略不会被节假日暂停。
