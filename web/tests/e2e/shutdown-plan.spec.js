import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })
test('sets, edits and cancels only the displayed run and revision', async ({ page }) => {
  let plan = { status: 'none', runKey: 'first', revision: '' }
  const changes = []
  await page.route('**/api/instance/shutdownPlan*', route => {
    expect(new URL(route.request().url()).searchParams.get('ID')).toBe('7')
    if (route.request().method() === 'POST') {
      const change = route.request().postDataJSON()
      changes.push(change)
      plan = { ...change, status: change.cancel ? 'cancelled' : 'pending', revision: String(changes.length) }
    }
    return route.fulfill({ json: { code: 0, data: plan } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  const button = name => page.getByRole('button', { name, exact: true }).first()
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await button('定时关机').click()
  await expect(page.getByText(/暂无生效计划/)).toBeVisible()
  await button('设置计划').click()
  await expect.poll(() => changes.length).toBe(1)
  expect(changes[0]).toMatchObject({ runKey: 'first', revision: '', interrupt: false })
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await button('定时关机').click()
  await page.getByText(/即使有活跃任务/).click()
  await button('修改计划').click()
  await page.locator('.el-message-box .el-button--primary').click()
  await expect.poll(() => changes.length).toBe(2)
  expect(changes[1]).toMatchObject({ revision: '1', interrupt: true })
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await button('定时关机').click()
  await button('取消计划').click()
  await expect.poll(() => changes.length).toBe(3)
  expect(changes[2]).toMatchObject({ revision: '2', cancel: true })
})
