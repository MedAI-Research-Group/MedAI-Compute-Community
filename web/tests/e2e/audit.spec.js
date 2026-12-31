import { expect, signIn, test } from './fixtures.js'

test('admin traces a delegated operation by account and instance', async ({ page }) => {
  await signIn(page)
  await page.getByRole('button', { name: '系统运维', exact: true }).click()
  await page.getByRole('link', { name: '操作审计' }).click()
  await expect(page.getByText('管理员代操作')).toBeVisible()
  const action = page.getByLabel('动作')
  await expect(action.locator('option[value="directory.bind"]')).toHaveText('绑定工作目录')
  await expect(action.locator('option[value="network.allow"]')).toHaveText('添加网络例外')
  await expect(action.locator('option[value="network.revoke"]')).toHaveText('撤销网络例外')
  await expect(action.locator('option[value="snapshot.restore"]')).toHaveText('恢复环境快照')
  await expect(action.locator('option[value="instance.logs"]')).toHaveText('查看日志')
  await expect(action.locator('option[value="terminal.disconnect"]')).toHaveText('断开终端')
  await page.getByLabel('账号 ID').fill('27')
  await page.getByLabel('实例 ID').fill('7')
  const query = page.waitForRequest(r => r.url().includes('/hostSystem/audit?') && r.url().includes('account=27') && r.url().includes('instanceId=7'))
  await page.getByRole('button', { name: '查询', exact: true }).click()
  await query
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByText('audit-request-7')).toBeVisible()
})

test.describe('member', () => {
  test.use({ role: 'member' })
  test('cannot open global audit', async ({ page }) => {
    await signIn(page)
    await page.goto('/#/layout/hostAudit')
    await expect(page).toHaveURL(/dashboard/)
    await page.getByRole('button', { name: '搜索页面' }).click()
    await expect(page.getByRole('link', { name: '操作审计' })).toHaveCount(0)
  })
})
