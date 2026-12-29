import { test, expect } from './fixtures.js'

test('Escape closes the terminal before its first render frame', async ({ page }) => {
  await page.clock.install()
  const list = [{ ID: 8, name: 'training-a', userId: 1, containerId: 'a', containerStatus: 'running' }]
  await page.route('**/api/instance/getInstanceList*', route => route.fulfill({ json: { code: 0, data: { list, total: 1 } } }))
  let socketState = 'idle'
  await page.routeWebSocket('**/instance/terminal*', ws => {
    socketState = 'opened'
    ws.onClose(() => { socketState = 'closed' })
  })
  await page.goto('/#/sso?code=' + 't'.repeat(43))
  await expect(page.getByRole('heading', { name: /算力总览/ })).toBeVisible()
  await page.goto('/#/layout/instance')
  await page.getByRole('row', { name: /training-a/ }).getByRole('button', { name: '连接', exact: true }).first().click()
  const open = page.getByRole('row', { name: /training-a/ }).getByRole('button', { name: '终端' })
  await expect(open).toBeEnabled()

  // Hold viewport timers and animation frames until Escape has torn down the session.
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1000))
  await open.dispatchEvent('click')
  await expect.poll(() => socketState).toBe('opened')
  await page.keyboard.press('Escape')
  await expect.poll(() => socketState).toBe('closed')
  await page.clock.runFor(32)
  await page.clock.resume()
  await expect(page.getByRole('dialog', { name: '容器终端' })).toBeHidden()
})

for (const role of ['member', 'second member', 'admin', 'legacy']) test.describe(role, () => {
  const second = role === 'second member'
  test.use(second ? { role: 'member', viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } : { role })
  test('container access respects ownership and private data', async ({ page }) => {
    const list = [
      { ID: 8, name: 'training-a', userId: 1, containerId: 'a', containerStatus: 'running' },
      { ID: 9, name: 'training-b', userId: 2, containerId: 'b', containerStatus: 'running', hasPrivateDatasets: true },
      { ID: 10, name: 'training-c', userId: 1, containerId: 'c', containerStatus: 'exited' }
    ]
    if (second) {
      const user = { ID: 2, uuid: 'second-account', authorityId: 9002, computeRole: 'member', userName: 'second' }
      await page.route('**/api/base/sso/exchange', route => route.fulfill({ json: { code: 0, data: { user } } }))
      await page.route('**/api/user/getUserInfo', route => route.fulfill({ json: { code: 0, data: { userInfo: user } } }))
    }
    await page.route('**/api/instance/getInstanceList*', route => route.fulfill({ json: { code: 0, data: { list, total: 3 } } }))
    await page.route('**/api/instance/getContainerLogs*', route => route.fulfill({ json: {
      code: 0, data: new URL(route.request().url()).searchParams.get('ID') === '8' ? 'training output' : 'wrong container'
    } }))
    let target
    await page.routeWebSocket('**/instance/terminal*', ws => { target = new URL(ws.url()).searchParams.get('ID') })
    await page.goto('/#/sso?code=' + 't'.repeat(43))
    await expect(page.getByRole('heading', { name: /算力总览/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    if (role === 'admin') await page.getByRole('tab', { name: '全部实例' }).click()
    const row = name => page.getByRole('row', { name })
    await expect(row(/training-b/)).toBeVisible()
    if (second) {
      await expect(row(/training-a/).getByRole('button', { name: /日志|终端/ })).toHaveCount(0)
      await row(/training-b/).getByRole('button', { name: '连接', exact: true }).first().click()
      await row(/training-b/).getByRole('button', { name: '终端' }).click()
      await expect.poll(() => target).toBe('9')
      return
    }
    await expect(row(/training-b/).getByRole('button', { name: /日志|终端/ })).toHaveCount(0)
    if (role === 'legacy') {
      await expect(page.getByRole('button', { name: /日志|终端/ })).toHaveCount(0)
      return
    }
    if (role !== 'admin') await row(/training-c/).getByRole('button', { name: '连接', exact: true }).first().click()
    await expect(row(/training-c/).getByRole('button', { name: '终端' })).toBeDisabled()
    if (role !== 'admin') await row(/training-a/).getByRole('button', { name: '更多操作', exact: true }).first().click()
    await row(/training-a/).getByRole('button', { name: '日志' }).click()
    await expect(page.getByText('training output')).toBeVisible()
    await page.keyboard.press('Escape')
    if (role !== 'admin') await row(/training-a/).getByRole('button', { name: '连接', exact: true }).first().click()
    await row(/training-a/).getByRole('button', { name: '终端' }).click()
    await expect.poll(() => target).toBe('8')
    await page.keyboard.press('Escape')
  })
})

test('自动刷新失败时保留已有日志，重新打开开关后恢复', async ({ page }) => {
  const list = [{ ID: 8, name: 'training-a', userId: 1, containerId: 'a', containerStatus: 'running' }]
  await page.route('**/api/instance/getInstanceList*', route => route.fulfill({ json: { code: 0, data: { list, total: 1 } } }))
  let count = 0
  await page.route('**/api/instance/getContainerLogs*', route => {
    count++
    return route.fulfill({ json: count === 2 ? { code: 7, msg: '读取中断' } : { code: 0, data: count === 1 ? '第一行' : '第二行' } })
  })
  await page.goto('/#/sso?code=' + 't'.repeat(43))
  await expect(page.getByRole('heading', { name: /算力总览/ })).toBeVisible()
  await page.goto('/#/layout/instance')
  await page.getByRole('row', { name: /training-a/ }).getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('row', { name: /training-a/ }).getByRole('button', { name: '日志' }).click()
  const dialog = page.getByRole('dialog', { name: '容器日志' })
  await expect(dialog).toContainText('重新开启自动刷新')
  await expect(dialog).toContainText('第一行')
  await expect(dialog.getByRole('switch')).not.toBeChecked()
  await dialog.locator('.el-switch__core').click()
  await expect(dialog).toContainText('第二行')
  await expect(dialog.getByRole('switch')).toBeChecked()
})
