import { expect, signIn, test } from './fixtures.js'

test('work directory measurements distinguish stale, failed and zero usage and recover on refresh', async ({ page }) => {
  const measuredAt = '2026-01-02T08:00:00Z'
  const lastSuccessAt = '2026-01-02T07:50:00Z'
  const cached = { ID: 1, name: 'cached', instances: [], measuredAt, lastSuccessAt, diskBytes: 1024 ** 3, measurementError: '扫描超时' }
  await page.route('**/api/workDirectories/copies', route => route.fulfill({ json: { code: 0, data: [] } }))
  await page.route('**/api/workDirectories/list**', route => route.fulfill({ json: { code: 0, data: {
    diskBytes: cached.diskBytes, unmeasured: 1, directories: [
      cached,
      { ID: 2, name: 'missing', instances: [], measuredAt, diskBytes: null, measurementError: '访问受限' },
      { ID: 3, name: 'empty', instances: [], measuredAt, diskBytes: 0 }
    ]
  } } }))
  await signIn(page)
  await page.goto('/#/layout/workDirectories')
  const row = page.getByRole('row').filter({ hasText: 'cached' })
  await expect(row).toContainText('1.0 GB')
  await expect(row).toContainText('扫描超时，沿用上次结果')
  await expect(row).toContainText('上次成功')
  await expect(page.getByText('其中 1 个目录使用上次成功的结果')).toBeVisible()
  await expect(page.getByRole('row').filter({ hasText: 'missing' })).toContainText('访问受限')
  await expect(page.getByRole('row').filter({ hasText: 'empty' })).toContainText('0 B')
  cached.diskBytes *= 2
  delete cached.measurementError
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(row).toContainText('2.0 GB')
  await expect(row).not.toContainText('扫描超时')
  await expect(page.getByText('其中 1 个目录使用上次成功的结果')).toHaveCount(0)
})
