import { expect, test, type Locator, type Page } from '@playwright/test'
import path from 'node:path'
import fs from 'node:fs'
import { authenticateAsAdmin, mockBackend } from './helpers/mockApi'

test.beforeEach(async ({ page }) => {
  await mockBackend(page)
  await authenticateAsAdmin(page)
})

async function openTaskDialog(page: Page) {
  await page.goto('/exchange')
  await page.getByRole('tab', { name: '抢兑任务' }).click()
  await page.getByRole('button', { name: '新建抢兑任务' }).click()
  return page.getByRole('dialog', { name: '创建抢兑任务' })
}

async function addTime(dialog: Locator, time: string) {
  await dialog.getByLabel('新增抢兑时间').fill(time)
  await dialog.getByLabel('新增抢兑时间').press('Tab')
  await dialog.getByRole('button', { name: '添加时间' }).click()
}

test('优先填入同步场次，切换商品不覆盖手动设置，未添加的时间不能静默丢失', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2026-12-27T07:58:00Z'))
  await page.route('**/api/v1/products/search**', route => route.fulfill({ json: { code: 0, message: 'success', data: { products: [
    { id: 101, prize_name: '月卡', category: '会员', p_order: 100, stock_status: 'available', daily_remainder_count: 8, restock_time: '09:30' },
    { id: 102, prize_name: '饮品券', category: '饮品', p_order: 200, stock_status: 'sold_out', daily_remainder_count: 0, restock_time: '16:05' }
  ] } } }))
  await page.route('**/api/v1/admin/exchange/rules**', route => route.fulfill({
    json: { code: 0, message: 'success', data: { rules: [{ id: 11, remark: '抢兑主账号', is_active: true, account: { cloud_count: 150 } }] } }
  }))
  await page.route('**/api/v1/exchange/config', route => route.fulfill({ json: { code: 0, message: 'success', data: { enabled: true, immediate_exchange_enabled: true } } }))
  await page.goto('/exchange')
  await expect(page.getByRole('button', { name: '立即兑换：月卡' })).toBeVisible()
  await page.getByRole('button', { name: '定时抢兑：月卡' }).click()
  const fixedDialog = page.getByRole('dialog', { name: '创建抢兑任务' })
  await expect(fixedDialog.locator('.task-plan-preview')).toContainText('单次 · 预计下次：明天 09:30')
  await fixedDialog.getByRole('button', { name: '取消', exact: true }).click()
  await expect(fixedDialog).not.toBeVisible()
  await expect(page.getByText('参考场次 16:05', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '预定：饮品券' }).click()
  const dialog = page.getByRole('dialog', { name: '创建抢兑任务' })
  const submit = dialog.getByRole('button', { name: '确定', exact: true })
  const slots = dialog.locator('.selected-times .el-tag')
  await expect(slots).toHaveText(['16:05'])
  await expect(dialog.getByText(/不足 200 云朵/)).toBeVisible()
  await expect(submit).toBeEnabled()
  await expect(dialog.locator('.task-plan-preview')).toContainText('今天 16:05')
  const artifacts = path.resolve(process.cwd(), '../.local/review')
  fs.mkdirSync(artifacts, { recursive: true })
  await page.locator('.el-dialog:visible').screenshot({ path: path.join(artifacts, 'exchange-reference-slot.png'), animations: 'disabled' })
  await dialog.locator('.el-select').first().click()
  await page.getByRole('option', { name: /月卡/ }).click()
  await expect(slots).toHaveText(['09:30'])
  await expect(dialog.locator('.balance-hint')).toHaveCount(0)
  await expect(dialog.locator('.task-plan-preview')).toContainText('明天 09:30')
  await dialog.locator('.selected-times .el-tag__close').click()
  await dialog.getByLabel('新增抢兑时间').fill('17:51')
  await expect(submit).toBeDisabled()
  await dialog.getByRole('button', { name: '添加时间' }).click()
  await dialog.locator('.el-select').first().click()
  await page.getByRole('option', { name: /饮品券/ }).click()
  await expect(slots).toHaveText(['17:51'])
  await dialog.getByRole('button', { name: '加入此场次' }).click()
  await expect(slots).toHaveText(['16:05', '17:51'])
  await dialog.getByLabel('新增抢兑时间').fill('18:30')
  await expect(dialog.getByText(/18:30 尚未加入计划/)).toBeVisible()
  await expect(submit).toBeDisabled()
  await dialog.getByLabel('新增抢兑时间').fill('')
  const submitted = page.waitForRequest(request => new URL(request.url()).pathname === '/api/v1/exchange/tasks' && request.method() === 'POST')
  await submit.click()
  expect((await submitted).postDataJSON()).toMatchObject({ product_id: 102, restock_times: ['16:05:00', '17:51:00'] })
})

test('已有任务保留原计划，并在桌面和手机上提示缺少的商品场次', async ({ page }) => {
  const task = {
    id: 301, user_id: 1, prize_name: '月卡', task_type: 'long_term', status: 'pending',
    restock_times: '10:00:00', product: { restock_time: '16:05' }, next_run_at: '2026-12-27T02:00:00Z'
  }
  await page.route('**/api/v1/admin/exchange/tasks**', route => route.fulfill({
    json: { code: 0, message: 'success', data: { tasks: [task], total: 1 } }
  }))
  await page.goto('/exchange')
  await page.getByRole('tab', { name: '抢兑任务' }).click()
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 844 })
    await expect(page.getByText('计划未包含商品参考场次 16:05')).toBeVisible()
    await expect(page.getByText(/10:00 · 每天/)).toBeVisible()
    await expect(page.getByText(/12\/27 10:00/)).toBeVisible()
  }
})

test('全局抢兑暂停时不把保存任务误报为将会执行', async ({ page }) => {
  await page.route('**/api/v1/exchange/config', route => route.fulfill({ json: { code: 0, message: 'success', data: { enabled: false, immediate_exchange_enabled: true } } }))
  const dialog = await openTaskDialog(page)
  await expect(dialog.locator('.task-plan-preview')).toContainText('抢兑已暂停')
  await expect(dialog.getByText(/未提供场次/)).toBeVisible()
  await dialog.getByRole('button', { name: '确定', exact: true }).click()
  const row = page.getByRole('row').filter({ hasText: 'E2E月卡' }).first()
  await expect(row).toContainText('10:00 · 仅一次')
  await expect(row).toContainText('下次：抢兑已暂停')
  await expect(row.getByRole('button', { name: '立即抢兑' })).toBeDisabled()
})

test('简化表单支持多账号、多时间与长期抢兑', async ({ page }) => {
  const dialog = await openTaskDialog(page)
  for (const label of ['自定义 Cron', '日历策略', '节假日覆盖', '调休工作日', '补货周期', '最大次数', '指定抢兑时间']) {
    await expect(dialog.getByText(label, { exact: true })).toHaveCount(0)
  }
  await dialog.getByRole('button', { name: '全选可用规则' }).click()
  await addTime(dialog, '17:51')
  await addTime(dialog, '16:00')
  await addTime(dialog, '10:00')
  await expect(dialog.locator('.selected-times .el-tag')).toHaveCount(3)
  await dialog.locator('.long-term-option .el-switch').click()
  await expect(dialog.getByRole('switch', { name: '长期抢兑' })).toBeChecked()
  const artifacts = path.resolve(process.cwd(), '../.local/review')
  fs.mkdirSync(artifacts, { recursive: true })
  await dialog.screenshot({ path: path.join(artifacts, 'exchange-task-simple-desktop.png') })
  const submitted = page.waitForRequest(request => new URL(request.url()).pathname === '/api/v1/exchange/tasks' && request.method() === 'POST')
  await dialog.getByRole('button', { name: '确定', exact: true }).click()
  const payload = (await submitted).postDataJSON()
  expect(payload.exchange_rule_ids).toEqual([11, 12])
  expect(payload.task_type).toBe('long_term')
  expect(payload.restock_times).toEqual(['10:00:00', '16:00:00', '17:51:00'])
  expect(payload.scheduled_exchange_time).toBeUndefined()
  expect(payload.restock_cycle).toBe('daily')
  expect(payload.calendar_policy).toBe('all')
  for (const key of ['custom_cron', 'restock_weekday', 'restock_day_of_month', 'holiday_dates', 'workday_dates']) {
    expect(payload).not.toHaveProperty(key)
  }
})

test('手机端可增删时间，单次任务支持多个候选时间', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const dialog = await openTaskDialog(page)
  await expect(dialog.getByRole('switch', { name: '长期抢兑' })).not.toBeChecked()
  await dialog.locator('.selected-times .el-tag__close').click()
  await expect(dialog.getByRole('button', { name: '确定', exact: true })).toBeDisabled()
  await addTime(dialog, '00:00')
  await addTime(dialog, '16:00')
  await expect(dialog.locator('.selected-times .el-tag')).toHaveCount(2)
  await expect(dialog.getByRole('button', { name: '确定', exact: true })).toBeInViewport()
  await expect(dialog.locator('.task-plan-preview')).toBeInViewport({ ratio: 1 })
  expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  const artifacts = path.resolve(process.cwd(), '../.local/review')
  fs.mkdirSync(artifacts, { recursive: true })
  await dialog.screenshot({ path: path.join(artifacts, 'exchange-task-simple-mobile.png') })
  const submitted = page.waitForRequest(request => new URL(request.url()).pathname === '/api/v1/exchange/tasks' && request.method() === 'POST')
  await dialog.getByRole('button', { name: '确定', exact: true }).click()
  const payload = (await submitted).postDataJSON()
  expect(payload.task_type).toBe('fixed')
  expect(payload.max_attempts).toBe(1)
  expect(payload.restock_times).toEqual(['00:00:00', '16:00:00'])
})
