import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })
for (const width of [390, 1440]) {
  test('实验曲线按批次增量刷新并保留缺样 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const run = 'run-one'
    const time = Date.now()
    await page.route('**/api/instance/training?archive=1*', route => route.fulfill({ json: {
      code: 0, data: [{ id: 7, run, experiment: '测试', status: 'running', cards: 2 }]
    } }))
    await page.route('**/api/instance/training?series=*', route => {
      const q = new URL(route.request().url()).searchParams
      expect(q.get('series')).toBe(run)
      const delta = q.get('cursor') === 'next'
      const points = [{ metric: 'loss', split: 'train', step: 1, time, value: delta ? 0.125 : 0.25 }]
      return route.fulfill({ json: { code: 0, data: {
        run, checkedAt: time, points, gpu: [[{ time, value: 41 }], null], warnings: [], cursor: 'next', gapMs: 55000
      } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '实验档案' }).click()
    const drawer = page.getByRole('dialog', { name: '实验档案' })
    await drawer.getByRole('button', { name: '查看曲线' }).click()
    await expect(drawer).toContainText('训练集 · 1 个样本 · 最新 0.25')
    await expect(drawer).toContainText('GPU 2 · 无有效采样')
    await expect(drawer).toContainText('GPU 1 · 1 个样本 · 最新 41%')
    await drawer.getByRole('button', { name: '增量刷新' }).click()
    await expect(drawer).toContainText('训练集 · 1 个样本 · 最新 0.125')
    await drawer.getByLabel('横坐标').selectOption('epoch')
    await expect(drawer).toContainText('缺少同一步的轮次')
    await drawer.getByLabel('训练指标').selectOption('dice')
    await expect(drawer).toContainText('验证集 · 无对应标签')
    await page.route('**/api/instance/training?best=*', route => {
      expect(route.request().postDataJSON()).toEqual({ metric: 'dice', split: 'val', direction: 'max', source: 'net' })
      return route.fulfill({ json: { code: 0, data: {
        run, verified: true, duplicates: true, warning: '磁盘空间不足',
        best: { metric: 'dice', split: 'val', direction: 'max', source: 'net', step: 7, epoch: 2, value: 0.8, path: 'previous.safetensors', sha256: 'a'.repeat(64) }
      } } })
    })
    await drawer.getByLabel('模型来源').fill('net')
    await drawer.getByLabel('优化方向').selectOption('max')
    await drawer.getByRole('button', { name: '校验并保存最佳模型' }).click()
    await expect(drawer).toContainText('磁盘空间不足')
    await expect(drawer).toContainText('已校验副本')
    await expect(drawer).toContainText('/data/previous.safetensors')
    let removed = false
    await page.route('**/api/instance/training?artifact=*', route => {
      const params = new URL(route.request().url()).searchParams
      expect(params.get('artifact')).toBe(run)
      expect(params.get('sha256')).toBe('a'.repeat(64))
      return removed ? route.fulfill({ json: { code: 7 } }) : route.fulfill({ contentType: 'application/octet-stream', body: 'synthetic' })
    })
    const download = drawer.getByRole('button', { name: '下载最佳模型' })
    const pending = page.waitForEvent('download')
    await download.click()
    expect((await pending).suggestedFilename()).toBe('best-run-one.safetensors')
    removed = true
    await download.click()
    await expect(drawer).toContainText('副本不可用，仅保留索引')
    await expect(download).toHaveCount(0)
    expect(await drawer.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  })
}
