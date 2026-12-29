import { expect, signIn, test } from './fixtures.js'

for (const width of [390, 1440]) {
  test.describe(`预约窗口 ${width}`, () => {
    test.use({ role: 'member', viewport: { width, height: 900 }, timezoneId: 'America/New_York' })
    test('上海时间跨周双卡预约，刷新后显示未知原因，撤权清除详情', async ({ page }) => {
      let state = 'booked'
      await page.route('**/api/instance/gpuUsage*', route => {
        if (state === 'revoked') return route.fulfill({ json: { code: 7, msg: '权限已撤销' } })
        const from = '2026-02-01T15:00:00Z'
        const to = '2026-02-08T15:00:00Z'
        const slot = {
          nodeId: 2, from, to: '2026-02-01T17:00:00Z', confirmed: 2, waiting: 1, available: 0,
          members: [{ ownerId: 42, cards: 2, waiting: false }]
        }
        if (state === 'unknown') Object.assign(slot, { available: null, reason: '引擎未核实' })
        return route.fulfill({ json: { code: 0, data: {
          from, to, owners: [42, 1], rows: [], cardHours: 0, sampleHours: 0, coverage: 0, waitMinutes: 0, holdMinutes: 0,
          reservations: { from, to, slots: [slot] }
        } } })
      })
      await signIn(page)
      await page.goto('/#/layout/instance')
      await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
      await page.getByRole('button', { name: 'GPU 用量报表' }).click()
      const schedule = page.getByRole('region', { name: '未来七天预约' })
      await expect(schedule).toContainText('02/01 23:00 至 02/02 01:00')
      await expect(schedule).toContainText('更新于 02/01 23:00')
      await expect(schedule).toContainText('02/08 23:00')
      for (const text of ['确认 2 卡', '候补 1 卡', '可用 0 卡', '成员 #42']) await expect(schedule).toContainText(text)
      expect(await schedule.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      state = 'unknown'
      await schedule.getByRole('button', { name: '刷新预约' }).click()
      await expect(schedule).toContainText('可用未知')
      await expect(schedule).toContainText('引擎未核实')
      state = 'revoked'
      await schedule.getByRole('button', { name: '刷新预约' }).click()
      await expect(page.getByRole('alert')).toContainText('权限已撤销')
      await expect(schedule).toHaveCount(0)
    })
  })
}
