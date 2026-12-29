import { expect, signIn, test } from './fixtures.js'

test('admin can inspect SSH-only usage and filter signal requests', async ({ page }) => {
  const now = 1800000000
  const ok = data => ({ json: { code: 0, data } })
  await page.route('**/api/menu/getMenu*', route => route.fulfill(ok({ menus: [
    { name: 'dashboard', meta: { title: '仪表盘', icon: 'Odometer' }, children: [] },
    { name: 'hostSystem', meta: { title: '系统', icon: 'Setting' }, children: [
      { name: 'hostSsh', meta: { title: 'SSH 管理', icon: 'Connection' }, children: [] }
    ] }
  ] })))
  await page.route('**/api/hostSystem/ssh/overview', route => route.fulfill(ok({
    sshd: { running: true, ports: [22], sessions: [] }, jumpbox: {}, instances: []
  })))
  await page.route('**/api/hostSystem/ssh/account', route => route.fulfill(ok({
    available: true, account: 'scj', now,
    metrics: { at: now, cpu: 1.25, gpuAt: now, since: now - 3600, gpuSeconds: 120,
      sessions: ['192.0.2.10'], issues: [], memory: 1024, disk: 2048 },
    jobs: [{ card: 1, pid: 111, mib: 256, since: now - 120 }],
    holds: [{ card: '2', reason: '等待优先使用', until: now + 7200 }],
    events: [{ at: now - 1, kind: 'kill', pid: 42, cards: '2', uid: 1000027, owner: '示例成员' },
      { at: now - 5, kind: 'login', ip: '192.0.2.10' }]
  })))
  await page.route('**/api/hostSystem/ssh/account?account=ddf', route => route.fulfill(ok({
    available: true, account: 'ddf', now,
    metrics: { at: now, cpu: 0, gpuAt: now, since: now, gpuSeconds: 0, sessions: [], issues: [] },
    jobs: [], holds: [{ card: '4', reason: '训练已结束', until: now + 3600 }], events: []
  })))
  await signIn(page)
  await page.goto('/#/layout/hostSsh')
  await expect(page.getByText('SSH 在线', { exact: true })).toBeVisible()
  await expect(page.getByText('PID 111')).toBeVisible()
  await expect(page.getByText('等待优先使用')).toBeVisible()
  await page.getByText(/近期操作记录/).click()
  await expect(page.getByText('SSH 登录', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '结束请求', exact: true }).click()
  await expect(page.getByText('SSH 登录', { exact: true })).toHaveCount(0)
  await expect(page.getByText('示例成员')).toBeVisible()
  await expect(page.getByText('已发送强制结束信号')).toBeVisible()
  await page.getByRole('button', { name: 'ddf', exact: true }).click()
  await expect(page.getByText('训练已结束')).toBeVisible()
  await expect(page.getByText('PID 111')).toHaveCount(0)
  await expect(page.getByText('示例成员')).toHaveCount(0)
  await page.getByRole('button', { name: 'scj', exact: true }).click()
  await expect(page.getByText('PID 111')).toBeVisible()
})

test.describe('member', () => {
  test.use({ role: 'member' })
  test('SSH account monitoring stays admin only', async ({ page }) => {
    await signIn(page)
    await page.goto('/#/layout/hostSsh')
    await expect(page).toHaveURL(/dashboard/)
    await expect(page.getByText(/服务器账号监控/)).toHaveCount(0)
  })
})
