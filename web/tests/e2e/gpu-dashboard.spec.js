import { expect, metrics, signIn, test } from './fixtures.js'

test('宿主机预留显示原因和剩余时间，训练时不倒计时', async ({ page }) => {
  const gpus = [0, 1, 2].map(index => ({ index, name: 'NVIDIA L20', memoryUsedMiB: 0,
    memoryTotalMiB: 46068, utilizationPercent: 0, temperatureC: 31.5 }))
  const gpuStatus = {
    0: { state: 'reserved', hostReason: '显卡已归还 · 等待优先使用', hostSeconds: 7180 },
    1: { state: 'reserved', hostReason: '优先用户训练中 · 暂不倒计时' },
    2: { state: 'reserved', hostReason: '训练已结束 · 闲置保留', hostSeconds: 3550 }
  }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
  await signIn(page)
  const card = index => page.getByRole('article', { name: 'GPU ' + index })
  await expect(card(0)).toContainText('等待优先使用')
  await expect(card(0)).toContainText('剩余 119 分')
  await expect(card(1)).toContainText('暂不倒计时')
  await expect(card(1)).not.toContainText('剩余 119 分')
  await expect(card(2)).toContainText('闲置保留')
  await expect(card(2)).toContainText('剩余 59 分')
})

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
