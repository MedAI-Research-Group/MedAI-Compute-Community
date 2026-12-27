import { expect, signIn, test } from './fixtures.js'

for (const width of [1440, 390]) {
  test(`admin can retry a stopped container after a capacity rejection at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    let running = false
    await page.route('**/api/hostSystem/memberContainers', route => route.fulfill({ json: {
      code: 0, data: [{
        id: 11, name: '训练任务', userId: 2, username: 'researcher', canControl: true,
        status: running ? 'running' : 'exited',
        reservation: { cpuCores: running ? 16 : 0, memoryGiB: running ? 64 : 0, gpuCount: 0 }
      }]
    } }))
    let attempts = 0
    await page.route('**/api/instance/startContainer?ID=11', route => {
      running = ++attempts > 1
      return route.fulfill({ json: running ? { code: 0 } : { code: 7, msg: '节点资源不足：内存缺少 1 GiB，请稍后重试' } })
    })
    await signIn(page)
    const board = page.getByRole('region', { name: '成员算力看板' })
    await expect(board.getByText('预留 0 核').first()).toBeVisible()
    const start = board.getByRole('button', { name: '启动 训练任务' })
    await start.click()
    await expect(board.getByText(/内存缺少 1 GiB/)).toBeVisible()
    await start.click()
    await expect(board.getByText('预留 16 核').first()).toBeVisible()
    await expect(board.getByText(/内存缺少 1 GiB/)).toHaveCount(0)
  })
}
