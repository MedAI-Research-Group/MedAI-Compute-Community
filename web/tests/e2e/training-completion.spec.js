import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

for (const width of [1440, 390]) {
  test('训练结果、资源动作与飞书投递独立显示 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 850 })
    const rows = [
      { id: 9, run: 'safe', status: 'success', action: 'cpu', actionOutcome: 'skipped', result: '仍有活动会话', delivery: 'retry', attempts: 1 },
      { id: 8, run: 'previous', status: 'failed', action: 'stop', actionOutcome: 'retained', delivery: 'local' }
    ].map(row => ({ ...row, createdAt: new Date().toISOString(), finishedAt: new Date().toISOString() }))
    await page.route('**/api/instance/training*', route => route.fulfill({ json: {
      code: 0, data: route.request().url().includes('preview') ? { boot: 'boot', feishu: false } : rows
    } }))
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await page.getByRole('button', { name: '训练', exact: true }).first().click()
    const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
    const latest = drawer.locator('article').first()
    await expect(latest).toContainText('训练 #9 · 成功')
    await expect(latest).toContainText('结束动作 · 已跳过')
    await expect(latest).toContainText('仍有活动会话')
    await expect(latest).toContainText('飞书待重试')
    await expect(drawer.locator('article').last()).toContainText('结束动作 · 未变更资源')
    rows[0].delivery = 'failed'
    await drawer.getByText('刷新记录').click()
    await expect(latest).toContainText('飞书投递失败')
    await expect(latest).toContainText('训练 #9 · 成功')
    await expect(drawer).toContainText('飞书不可用')
  })
}

test('通知回链只显示当前账号获准的训练结果', async ({ page }) => {
  await page.route('**/api/instance/training*', route => {
    const id = new URL(route.request().url()).searchParams.get('result')
    return route.fulfill({ json: id === '9'
      ? { code: 0, data: { id: 9, instanceId: 7, status: 'success', actionOutcome: 'cpu', delivery: 'sent' } }
      : { code: 7 } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance?training=9')
  await expect(page.getByRole('region', { name: '训练结果' })).toContainText('结束动作 · 已转无卡')
  await page.goto('/#/layout/instance?training=10')
  await expect(page.getByRole('region', { name: '训练结果' })).toContainText('无法读取')
  await expect(page.getByText('结束动作 · 已转无卡')).toHaveCount(0)
})

test('预计时长与明确允许中断的本次关机计划分开展示', async ({ page }) => {
  await page.route('**/api/instance/training*', route => route.fulfill({ json: {
    code: 0, data: route.request().url().includes('preview')
      ? { boot: 'boot', shutdownAt: '2027-01-01T08:00:00Z', interrupt: true } : []
  } }))
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await expect(drawer).toContainText('不会自动关机')
  await expect(drawer).toContainText('已允许到点中断训练')
  await expect(drawer).toContainText('2027')
})

test('站内通知直接打开已授权的训练结果', async ({ page }) => {
  await page.route('**/api/instance/notices*', route => route.fulfill({ json: { code: 0, data: {
    kinds: [], rows: [{ id: 1, kind: 'training', trainingId: 8, status: 'local', message: '训练 #8 失败', createdAt: new Date().toISOString() }]
  } } }))
  await page.route('**/api/instance/training?result=8', route => route.fulfill({ json: {
    code: 0, data: { id: 8, instanceId: 7, status: 'failed', actionOutcome: 'retained' }
  } }))
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
  await page.getByRole('button', { name: '通知中心' }).click()
  await page.getByRole('button', { name: '查看训练结果' }).click()
  await expect(page.getByRole('region', { name: '训练结果' })).toContainText('训练 #8 · 失败')
})
