import { expect, signIn, test } from './fixtures.js'

for (const width of [375, 1440]) {
  test.describe(`存储趋势 ${width}`, () => {
    test.use({ role: 'member', viewport: { width, height: 900 } })
    test('核对每日增长、清理、缺样和撤权', async ({ page }) => {
      let revoked = false
      const gib = 2 ** 30
      const days = ['history', 1, 3, 0, 'missing'].map((value, i) => ({
        day: `2025-01-0${i + 1}`,
        workspace: typeof value === 'string' ? { status: value } : {
          status: 'ok', usedBytes: value * gib, idleBytes: value * gib, limitGiB: 8,
          deltaBytes: [null, null, 2 * gib, -3 * gib][i]
        },
        private: { status: 'missing' }, public: { status: 'ok', usedBytes: gib }
      }))
      await page.route('**/api/instance/gpuUsage*', route => route.fulfill({ json: revoked
        ? { code: 7, msg: '权限已撤销' }
        : { code: 0, data: { owners: [42, 1], from: days[0].day, to: days[4].day,
          cardHours: 0, waitMinutes: 0, holdMinutes: 0,
          rows: [], storage: { earliest: { workspace: '2025-01-02' }, days } } } }))
      await signIn(page)
      await page.goto('/#/layout/instance')
      await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
      await page.getByRole('button', { name: 'GPU 用量报表' }).click()
      const trend = page.getByRole('region', { name: '存储增长趋势' })
      for (const label of ['最早可用 2025-01-02', '历史不足', '采集缺失', '+2 GiB', '-3 GiB', '闲置 0 B', '8 GiB']) {
        await expect(trend).toContainText(label)
      }
      await trend.getByRole('button', { name: '公开数据集' }).click()
      await expect(trend).toContainText('1 GiB')
      await expect(trend).not.toContainText('+2 GiB')
      expect(await trend.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      revoked = true
      const panel = page.getByRole('dialog', { name: 'GPU 用量报表' })
      await panel.getByRole('button', { name: '查询', exact: true }).click()
      await expect(trend).toHaveCount(0)
      await expect(panel.getByRole('alert')).toHaveText('权限已撤销')
    })
  })
}
