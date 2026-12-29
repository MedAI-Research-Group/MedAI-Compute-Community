import { expect, signIn, test } from './fixtures.js'

const from = '2026-02-01T00:00:00+08:00'
const to = '2026-02-01T01:30:00+08:00'
const metrics = { cardHours: 3, sampleHours: 0, coverage: 0, utilization: null, memory: null, lowHours: 0, idleHours: 0, waitMinutes: 0, holdMinutes: 3 }

async function openUsage(page, admin) {
  const gets = []
  const posts = []
  await page.route('**/api/instance/gpuUsage*', route => {
    if (route.request().method() === 'POST') {
      posts.push(route.request().postDataJSON())
      return route.fulfill({ json: { code: 0 } })
    }
    const params = Object.fromEntries(new URL(route.request().url()).searchParams)
    gets.push(params)
    if (params.export) return route.fulfill({ contentType: 'text/csv', body: '合计,3' })
    return route.fulfill({ json: { code: 0, data: {
      admin, from, to, ...metrics,
      rows: [{ ...metrics, start: from, end: to, ownerId: 1, instanceId: 7, nodeId: 2, device: 'GPU-123', kind: '分配', status: '待核' }]
    } } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
  await page.getByRole('button', { name: 'GPU 用量报表' }).click()
  const panel = page.getByRole('dialog', { name: 'GPU 用量报表' })
  await expect(panel).toContainText('待核')
  return { panel, gets, posts }
}

test.describe('成员用量', () => {
  test.use({ role: 'member' })
  test('缺样显示未知，筛选后导出同一范围', async ({ page }) => {
    const { panel, gets } = await openUsage(page, false)
    await expect(panel.locator('dl')).toContainText('有效利用率未知')
    await expect(panel.locator('dl')).toContainText('累计卡时3.00')
    await expect(panel.getByText('教师查看权限')).toHaveCount(0)
    await panel.getByText('本月', { exact: true }).click()
    await panel.getByLabel('设备', { exact: true }).fill('GPU-123')
    const button = panel.getByRole('button', { name: '导出 CSV' })
    await expect(button).toBeDisabled()
    await panel.getByRole('button', { name: '查询' }).click()
    await Promise.all([page.waitForEvent('download'), button.click()])
    expect(gets).toEqual([{ period: 'week' }, { period: 'month', device: 'GPU-123' }, { period: 'month', device: 'GPU-123', export: 'true' }])
  })
})

test.describe('教师授权', () => {
  test.use({ role: 'admin' })
  test('管理员可授予单个成员的查看权限', async ({ page }) => {
    const { panel, posts } = await openUsage(page, true)
    await panel.getByText('教师查看权限').click()
    const form = panel.locator('details')
    await form.getByLabel('教师 ID').fill('2')
    await form.getByLabel('成员 ID').fill('3')
    await form.getByRole('button', { name: '授权查看' }).click()
    await expect.poll(() => posts).toEqual([{ viewerId: 2, ownerId: 3, grant: true }])
  })
})

test.describe('导师用量大屏', () => {
  test.use({ role: 'member', viewport: { width: 375, height: 812 } })
  test('按成员与设备核对双卡，缺样与真实零分开显示，撤权清除详情', async ({ page }) => {
    let revoked = false
    await page.route('**/api/instance/gpuUsage*', route => {
      if (revoked) return route.fulfill({ json: { code: 7, msg: '权限已撤销' } })
      const rows = ['GPU-A', 'GPU-B'].map((device, i) => ({
        ...metrics, cardHours: 0.5, start: from, end: to, ownerId: 42, nodeId: 2, device, kind: '分配',
        ...(i ? {} : { utilization: 0, coverage: 100, sampleHours: 0.5, idleHours: 0.5, lowHours: 0.5 })
      }))
      return route.fulfill({ json: { code: 0, data: {
        ...metrics, from, to, owners: [42, 1], viewerId: 1, rows, cardHours: 1,
        utilization: 0, sampleHours: 0.5, coverage: 50, lowHours: 0.5, idleHours: 0.5
      } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: 'GPU 用量报表' }).click()
    const panel = page.getByRole('dialog', { name: 'GPU 用量报表' })
    await expect(panel.getByRole('heading', { name: '导师用量大屏' })).toBeVisible()
    await expect(panel.getByRole('button', { name: /成员 #42/ })).toContainText('1.00 卡时')
    await panel.getByRole('button', { name: '按设备' }).click()
    await expect(panel.getByRole('button', { name: /GPU-A/ })).toContainText('利用率 0.00%')
    await expect(panel.getByRole('button', { name: /GPU-B/ })).toContainText('缺样')
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    revoked = true
    await panel.getByRole('button', { name: /GPU-A/ }).click()
    await expect(panel.getByRole('alert')).toHaveText('权限已撤销')
    await expect(panel).not.toContainText('GPU-A')
    await expect(panel.getByRole('button', { name: '导出 CSV' })).toBeDisabled()
  })
})

test.describe('独立权限', () => {
  test.use({ role: 'admin' })
  test('实验摘要授权不修改报表和审批权限', async ({ page }) => {
    const { panel, posts } = await openUsage(page, true)
    await panel.getByText('教师查看权限').click()
    const form = panel.locator('details')
    await form.getByLabel('教师 ID').fill('2')
    await form.getByLabel('成员 ID').fill('3')
    await form.getByLabel('授权范围').selectOption('experiment')
    await form.getByRole('button', { name: '授权查看' }).click()
    await expect.poll(() => posts).toEqual([{ viewerId: 2, ownerId: 3, scope: 'experiment', grant: true }])
  })
})

test.describe('工作区入口', () => {
  test.use({ role: 'member' })
  test('从 Pulse 打开时查询和下载均携带当前工作区', async ({ page }) => {
    const requests = []
    await page.route('**/api/instance/gpuUsage*', route => {
      const query = new URL(route.request().url()).searchParams
      requests.push(query.get('workspaceId'))
      return query.has('export')
        ? route.fulfill({ contentType: 'text/csv', body: '合计,0' })
        : route.fulfill({ json: { code: 0, data: { ...metrics, from, to, owners: [2, 1], rows: [] } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance?usageWorkspace=8')
    await page.getByRole('button', { name: '导出 CSV' }).click()
    await expect.poll(() => requests).toEqual(['8', '8'])
  })
})

test.describe('贡献者用量', () => {
  test.use({ role: 'member' })
  test('按设备查询时单列收回预留分钟，保留期间不增加卡时', async ({ page }) => {
    await page.route('**/api/instance/gpuUsage*', route => route.fulfill({ json: { code: 0, data: {
      ...metrics, from, to, cardHours: 0, holdMinutes: 12,
      rows: [{ ...metrics, cardHours: 0, holdMinutes: 12, start: from, end: '2026-02-01T00:12:00+08:00',
        ownerId: 1, nodeId: 3, device: 'GPU-4', kind: '收回预留', status: 'released' }]
    } } }))
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: 'GPU 用量报表' }).click()
    const panel = page.getByRole('dialog', { name: 'GPU 用量报表' })
    await panel.getByLabel('设备', { exact: true }).fill('GPU-4')
    await panel.getByRole('button', { name: '查询' }).click()
    await expect(panel.locator('dl')).toContainText('收回预留分钟12.00')
    await expect(panel.locator('dl')).toContainText('累计卡时0.00')
    await expect(panel).toContainText('已解除预留')
  })
})
