import { test, expect, signIn, metrics } from './fixtures.js'

test('磁盘卡片扣除平台空闲预留，详情保留两种可用量', async ({ page }) => {
  await signIn(page)
  const data = page.getByRole('button', { name: '数据盘 /data 详情' })
  await expect(data.locator('strong')).toHaveText('6.8%')
  await expect(data.locator('small')).toHaveText('实际已用 136.0 GB / 2.0 TB')
  await data.hover()
  const details = page.getByRole('tooltip').filter({ has: page.getByRole('heading', { name: '数据盘 /data', exact: true }) })
  await expect(details).toContainText('平台可用984.0 GB')
  await expect(details).toContainText('主机可用880.0 GB')
  await expect(details).toContainText('主机使用率56.0%')
  const system = page.getByRole('button', { name: '系统盘 / 详情' })
  await expect(system.locator('strong')).toHaveText('14.2%')
  await expect(system.locator('small')).toHaveText('主机已用 142.0 GB / 1000.0 GB')
  await page.getByRole('button', { name: '含预留', exact: true }).click()
  await expect(data.locator('strong')).toHaveText('56.0%')
  await expect(data.locator('.ring-arc')).toHaveAttribute('stroke-dasharray', '56 100')
  await expect(data.locator('small')).toHaveText('主机已用 1.1 TB / 2.0 TB')
  await expect(system.locator('strong')).toHaveText('14.2%')
  await page.getByRole('button', { name: '磁盘实际用量' }).click()
  await expect(data.locator('.ring-arc')).toHaveAttribute('stroke-dasharray', '6.8 100')
})

for (const width of [1440, 1024, 390]) {
  test(`${width}px 资源圆环保持正圆，空值与零占用不显示彩色弧线`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const data = structuredClone(metrics)
    data.cpu.usedPercent = 0
    data.load.loadPercent = 125
    data.disks[0].unavailable = '无法读取'
    await page.route('**/api/system/hostMetrics*', route => route.fulfill({ json: { code: 0, data } }))
    await signIn(page)
    const grid = page.getByRole('region', { name: '主机资源用量' })
    await expect(grid.locator('.resource-ring')).toHaveCount(5)
    await expect(grid.getByRole('button', { name: 'CPU 详情' }).locator('.ring-arc')).toHaveAttribute('opacity', '0')
    await expect(grid.getByRole('button', { name: '系统盘 / 详情' }).locator('strong')).toHaveText('—')
    await expect(grid.getByRole('button', { name: '负载 详情' }).locator('.ring-arc')).toHaveAttribute('stroke-dasharray', '100 100')
    const layout = await grid.locator('.resource-ring').evaluateAll(rings => rings.map(ring => {
      const box = ring.getBoundingClientRect()
      const text = ring.querySelector('strong').getBoundingClientRect()
      return { width: box.width, height: box.height, top: box.top, right: box.right, text: text.width }
    }))
    expect(new Set(layout.map(box => Math.round(box.top))).size).toBe(width === 390 ? 3 : 1)
    for (const box of layout) {
      expect(box.width).toBeGreaterThan(80)
      expect(Math.abs(box.height - box.width)).toBeLessThan(1)
      expect(box.right).toBeLessThanOrEqual(width)
      expect(box.text).toBeLessThan(box.width * 0.8)
    }
  })
}
