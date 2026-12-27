import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

for (const width of [390, 1440]) {
  test('跨实验对比、取消选择与撤权 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const rows = [
      { id: 9, run: 'first', experiment: '基线', image: 'img1', metadata: { parameters: { epochs: 4 }, commit: 'abcdef1' } },
      { id: 8, run: 'second', experiment: '消融', image: 'img2', metadata: { datasets: [{ visibility: 'public', reference: 'liver', version: 'v2' }] } }
    ]
    let denied = false
    await page.route('**/api/instance/training?archive=1*', route => route.fulfill({ json: { code: 0, data: rows } }))
    await page.route('**/api/instance/training?series=*', route => {
      const q = new URL(route.request().url()).searchParams
      const run = q.get('series')
      const first = run === 'first'
      if (!first && denied) return route.fulfill({ status: 403, json: { code: 7 } })
      const time = 1700000000000
      if (q.has('cursor')) expect(q.get('cursor')).toBe(run)
      const reset = first && q.has('cursor')
      const points = q.has('cursor') ? [] : [
        { time, step: 1, metric: 'loss', split: 'train', value: first ? 0 : 0.3 },
        { time, step: 1, metric: 'dice', split: first ? 'val' : 'train', value: 0.7 }
      ]
      return route.fulfill({ json: { code: 0, data: { run, checkedAt: time, points, gpu: [], cursor: run, reset, warnings: reset ? ['工作目录不可用'] : [] } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '实验档案' }).click()
    const drawer = page.getByRole('dialog', { name: '实验档案' })
    await drawer.getByLabel('对比批次 #9').check()
    await drawer.getByLabel('对比批次 #8').check()
    const panel = drawer.getByRole('region', { name: '运行对比' })
    for (const text of ['#9 · 1 个样本 · 末值 0', '#8 · 1 个样本 · 末值 0.3', 'epochs', 'abcdef1', 'img2', 'liver', 'v2', '差异']) {
      await expect(panel).toContainText(text)
    }
    await panel.getByLabel('对比指标').selectOption('dice')
    await panel.getByLabel('数据划分').selectOption('val')
    await expect(panel).toContainText('#8 数据划分不同')
    await panel.getByLabel('对比坐标').selectOption('epoch')
    await expect(panel).toContainText('缺少轮次')
    await panel.getByLabel('对比坐标').selectOption('time')
    await expect(panel).toContainText('末值 0.7')
    expect(await drawer.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await drawer.getByLabel('对比批次 #8').uncheck()
    await expect(panel).not.toContainText('img2')
    await drawer.getByLabel('对比批次 #8').check()
    await expect(panel).toContainText('末值 0.7')
    await panel.getByRole('button', { name: '刷新对比' }).click()
    await expect(panel).toContainText('工作目录不可用')
    await expect(panel).not.toContainText('末值 0.7')
    await panel.getByLabel('对比指标').selectOption('loss')
    await panel.getByLabel('数据划分').selectOption('train')
    await expect(panel).toContainText('末值 0.3')
    denied = true
    await panel.getByRole('button', { name: '刷新对比' }).click()
    await expect(panel.getByRole('alert')).toContainText('权限')
    await expect(panel).not.toContainText('末值')
    await expect(panel).not.toContainText('img2')
  })
}
