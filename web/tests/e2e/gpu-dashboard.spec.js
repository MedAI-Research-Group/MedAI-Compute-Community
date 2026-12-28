import { expect, metrics, signIn, test } from './fixtures.js'

test('换卡只标记交接设备，历史状态不显示为可申请，刷新后恢复', async ({ page }) => {
  const gpus = Array.from({ length: 5 }, (_, index) => ({
    index, name: 'NVIDIA L20', memoryUsedMiB: 0, memoryTotalMiB: 46068,
    utilizationPercent: 0, temperatureC: 31.5
  }))
  let gpuStatus = {
    0: { state: 'switching' },
    1: { state: 'updating', previous: 'free' },
    2: { state: 'updating', previous: 'occupied' },
    3: { state: 'updating', previous: 'reserved' },
    4: { state: 'updating' }
  }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
  await signIn(page)
  const panel = page.getByRole('region', { name: 'GPU 状态' })
  await expect(panel).toContainText('切换中 1 张')
  await expect(panel).toContainText('更新中 4 张')
  await expect(panel.getByRole('article', { name: 'GPU 0' })).toContainText('切换中')
  await expect(panel.getByRole('article', { name: 'GPU 1' })).toContainText('上次空闲')
  await expect(panel.getByRole('article', { name: 'GPU 2' })).toContainText('上次使用中')
  await expect(panel.getByText('分配状态正在更新')).toHaveCount(4)
  await expect(panel.getByText('可申请', { exact: true })).toHaveCount(0)
  await expect(panel.getByRole('button', { name: '申请使用' })).toHaveCount(0)
  gpuStatus = { 0: { state: 'occupied' }, 1: { state: 'free' }, 2: { state: 'occupied' }, 3: { state: 'reserved' }, 4: { state: 'free' } }
  await expect(panel.getByText('空闲 2 张')).toBeVisible({ timeout: 12000 })
  await expect(panel.getByText('可申请', { exact: true })).toHaveCount(2)
  await expect(panel).not.toContainText('切换中')
  await expect(panel).not.toContainText('上次')
})
