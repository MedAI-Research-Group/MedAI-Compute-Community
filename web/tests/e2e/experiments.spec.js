import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

test('手工登记选择本人已有实验，直接提交新实验并记录允许的参数', async ({ page }) => {
  const posts = []
  await page.route('**/api/instance/training*', route => {
    const req = route.request()
    if (req.method() === 'POST') posts.push(req.postDataJSON())
    const q = new URL(req.url()).searchParams
    const data = q.has('preview') ? { boot: 'boot', experiments: ['分割'] } : []
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await drawer.getByLabel('已有实验').selectOption('分割')
  await drawer.getByLabel('学习率').fill('0.001')
  await drawer.getByText('登记训练', { exact: true }).click()
  await expect.poll(() => posts[0]).toMatchObject({ op: 'register', experiment: '分割', parameters: { learningRate: 0.001 } })
  await drawer.getByLabel('实验名称').fill('消融')
  await drawer.getByLabel('训练命令').fill('echo demo')
  await drawer.getByLabel('轮次').fill('12')
  await drawer.getByText('提交训练', { exact: true }).click()
  await expect.poll(() => posts[1]).toMatchObject({ op: 'submit', experiment: '消融', parameters: { epochs: 12 } })
})

for (const width of [1440, 390]) {
  test('实验档案保留重试前后的版本与来源 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await page.route('**/api/instance/training?archive=1*', route => route.fulfill({ json: { code: 0, data: [
      { id: 10, run: 'retry', experiment: '分割', source: 'submit', accountId: 8, instanceId: 7, status: 'success', result: '已释放', image: 'sha256:abc', metadata: { commit: 'abcdef1', dirty: false, parameters: { epochs: 20 }, datasets: [{ visibility: 'private', reference: 'liver' }, { visibility: 'public', reference: '@v/123', version: 'v1' }] } },
      { id: 9, run: 'original', experiment: '分割', source: 'manual', accountId: 8, instanceId: 2, status: 'failed', metadata: { commit: 'abcdef0', dirty: true } },
      { id: 8, run: 'other', experiment: '对照', status: 'failed' }
    ] } }))
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '实验档案' }).click()
    const archive = page.getByRole('dialog', { name: '实验档案' })
    await archive.getByLabel('筛选实验').selectOption('分割')
    await expect(archive.locator('article')).toHaveCount(2)
    await page.route('**/api/instance/training?export=*', route => {
      expect(route.request().postDataJSON()).toEqual(['retry', 'original'])
      const csv = route.request().url().endsWith('=csv')
      return route.fulfill({ contentType: csv ? 'text/csv' : 'application/json', body: csv ? 'run,value\nretry,0.5' : '[{"run":"retry"},{"run":"original"}]' })
    })
    for (const format of ['CSV', 'JSON']) {
      const pending = page.waitForEvent('download')
      await archive.getByRole('button', { name: '导出 ' + format }).click()
      expect((await pending).suggestedFilename()).toBe('experiments.' + format.toLowerCase())
    }
    await page.route('**/api/instance/training?export=json', route => route.fulfill({ json: { code: 7 } }))
    await archive.getByRole('button', { name: '导出 JSON' }).click()
    await expect(archive).toContainText('导出失败')
    for (const label of ['手工登记', 'abcdef0', '有未提交修改', 'abcdef1', 'epochs', '私有 · liver · 版本未知', '公开 · @v/123 · v1', '未归类', '已释放', 'sha256:abc']) await expect(archive).toContainText(label)
    expect(await archive.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  })
}
