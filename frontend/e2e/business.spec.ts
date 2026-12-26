import { expect, test } from '@playwright/test'
import { authenticateAsAdmin, mockBackend } from './helpers/mockApi'

test.beforeEach(async ({ page }) => {
  await mockBackend(page)
  await authenticateAsAdmin(page)
})

test('账号管理支持创建、编辑和删除账号', async ({ page }) => {
  await page.goto('/accounts')

  await expect(page.getByText('账号管理')).toBeVisible()
  await expect(page.getByText('主账号')).toBeVisible()

  await page.getByRole('button', { name: '添加账号' }).click()
  const addDialog = page.getByRole('dialog', { name: '添加账号' })
  await addDialog.getByPlaceholder('请输入手机号').fill('13900009999')
  await addDialog.getByPlaceholder('请输入Auth').fill('AUTH=e2e-created')
  await addDialog.getByPlaceholder('请输入备注').first().fill('E2E新增账号')
  await addDialog.getByRole('button', { name: '确定' }).click()

  await expect(page.getByText('E2E新增账号')).toBeVisible()

  const createdRow = page.getByRole('row', { name: /13900009999/ })
  await createdRow.getByRole('button', { name: '编辑' }).click()
  const editDialog = page.getByRole('dialog', { name: '编辑账号' })
  await editDialog.getByPlaceholder('请输入备注').fill('E2E编辑账号')
  await editDialog.getByRole('button', { name: '确定' }).click()

  await expect(page.getByText('E2E编辑账号')).toBeVisible()

  const editedRow = page.getByRole('row', { name: /E2E编辑账号/ })
  await editedRow.getByRole('button', { name: '删除' }).click()
  const removeDialog = page.getByRole('dialog', { name: '移除账号' })
  await expect(removeDialog).toContainText('历史日志和统计保留')
  await removeDialog.getByRole('button', { name: '确定' }).click()

  await expect(page.getByText('E2E编辑账号')).toBeHidden()
})

test('兑换中心可批量选择账号创建抢兑任务', async ({ page }) => {
  await page.goto('/exchange')

  await expect(page.getByText('商品中心')).toBeVisible()
  await expect(page.getByText('E2E月卡')).toBeVisible()

  // “立即抢兑” is a separate immediate-command path. Task creation lives on
  // the task tab and must retain its own form coverage.
  await page.getByRole('tab', { name: '抢兑任务' }).click()
  await page.getByRole('button', { name: '新建抢兑任务' }).click()

  const taskDialog = page.getByRole('dialog', { name: '创建抢兑任务' })
  await expect(taskDialog.getByText('E2E月卡', { exact: true })).toBeVisible()
  await taskDialog.getByRole('button', { name: '全选可用规则' }).click()
  await expect(taskDialog.getByText('已选择 2 个抢兑规则')).toBeVisible()
  await taskDialog.getByRole('button', { name: '确定' }).click()

  const table = page.getByRole('table')
  await expect(table.filter({ hasText: 'E2E月卡' })).toBeVisible()
  await expect(table.filter({ hasText: '抢兑主账号' })).toBeVisible()
  await expect(table.filter({ hasText: '抢兑备用账号' })).toBeVisible()
})

test('兑换中心预定商品按每天所选时间执行', async ({ page }) => {
  await page.goto('/exchange')

  const soldOutCard = page.locator('.product-card').filter({ hasText: 'E2E售罄券' })
  await expect(soldOutCard).toBeVisible()
  await soldOutCard.getByRole('button', { name: '预定' }).click()

  const taskDialog = page.getByRole('dialog', { name: '创建抢兑任务' })
  await expect(taskDialog.getByText('E2E售罄券', { exact: true })).toBeVisible()
  await expect(taskDialog.locator('.selected-times')).toContainText('10:30')
  await expect(taskDialog.getByRole('switch', { name: '长期抢兑' })).toBeChecked()
  await expect(taskDialog.getByText('补货周期')).toHaveCount(0)
  await taskDialog.getByRole('button', { name: '确定' }).click()

  await page.getByRole('tab', { name: '抢兑任务' }).click()
  await expect(page.getByRole('table').filter({ hasText: 'E2E售罄券' })).toBeVisible()
  await expect(page.getByRole('table').filter({ hasText: '10:30 · 每天' })).toBeVisible()
})

test('抢兑规则使用分钟输入且保留明确选择的午夜', async ({ page }) => {
  await page.goto('/exchange')
  await page.getByRole('tab', { name: '抢兑规则' }).click()
  await page.getByRole('row').filter({ hasText: '抢兑主账号' }).getByRole('button', { name: '编辑' }).click()
  const dialog = page.getByRole('dialog', { name: '编辑抢兑规则' })
  const first = dialog.getByLabel('第一次抢兑', { exact: true })
  const submit = dialog.getByRole('button', { name: '确定', exact: true })
  await expect(first).toHaveValue('10:00')
  await first.fill('')
  await expect(submit).toBeDisabled()
  await first.fill('00:00')
  await dialog.getByLabel('第二次抢兑', { exact: true }).fill('16:05')
  await dialog.locator('.el-select').nth(1).click()
  await page.getByRole('option', { name: /E2E月卡/ }).click()
  const saved = page.waitForRequest(req => req.method() === 'PUT' && new URL(req.url()).pathname === '/api/v1/exchange/rules/11')
  await submit.click()
  expect((await saved).postDataJSON()).toMatchObject({ exchange_time_1: '00:00:00', exchange_time_2: '16:05:00' })
})

test('管理员可保存抢兑配置并切换任务配置', async ({ page }) => {
  await page.goto('/admin')

  await expect(page.getByText('管理员面板')).toBeVisible()

  await page.getByRole('tab', { name: '抢兑配置' }).click()
  await expect(page.getByText('抢兑并发数')).toBeVisible()

  await page.locator('.el-input-number input').first().fill('7')
  await page.getByLabel('自动兑换时间', { exact: true }).fill('00:05')
  const configRequest = page.waitForRequest(req => req.method() === 'PUT' && new URL(req.url()).pathname === '/api/v1/admin/exchange/config')
  await page.getByRole('button', { name: '保存配置' }).first().click()
  expect((await configRequest).postDataJSON()).toMatchObject({ exchange_time: '00:05', concurrency: 7 })
  await expect(page.getByText('保存配置成功')).toBeVisible()

  await page.getByRole('tab', { name: '任务管理' }).click()
  await expect(page.getByText('每日签到')).toBeVisible()
  await page.locator('.task-status-cell .el-switch').first().click()
  await expect(page.getByText('任务已下架')).toBeVisible()
})
