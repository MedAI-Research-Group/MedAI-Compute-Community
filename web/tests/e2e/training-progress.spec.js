import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })
for (const width of [375, 1440]) {
  test(`训练进展按方向查询和导出，撤权后清空 ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 850 })
    const requests = []
    await page.route('**/api/instance/gpuUsage*', route => {
      const params = new URL(route.request().url()).searchParams
      requests.push(Object.fromEntries(params))
      if (params.has('export')) return route.fulfill({ json: { code: 7, msg: '权限已撤销' } })
      return route.fulfill({ json: { code: 0, data: {
        cardHours: 0, sampleHours: 0, waitMinutes: 0, holdMinutes: 0, owners: [42, 1], rows: [], from: '2026-02-01', to: '2026-02-02',
        training: { total: { running: 1, failed: 2, cardHours: 1 }, groups: [{ direction: '影像', running: 1, failed: 2, cardHours: 1 }],
          runs: [{ run: 'batch-123', direction: '影像', ownerId: 42, status: '运行中', devices: ['GPU-A'] }] }
      } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: 'GPU 用量报表' }).click()
    const panel = page.getByRole('dialog', { name: 'GPU 用量报表' })
    await expect(panel.getByRole('heading', { name: '训练进展' })).toBeVisible()
    await expect(panel).toContainText('失败 2')
    await expect(panel).toContainText('batch-123')
    await panel.getByLabel('训练方向').fill('影像')
    await panel.getByRole('button', { name: '查询', exact: true }).click()
    await expect.poll(() => requests.at(-1).direction).toBe('影像')
    await panel.getByRole('button', { name: '导出 CSV' }).click()
    await expect.poll(() => requests.at(-1)).toMatchObject({ direction: '影像', export: 'true' })
    await expect(panel).not.toContainText('batch-123')
  })
}
