import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

test('双卡训练可查看缺口、申请额度并预约，不把预估时间当成关机承诺', async ({ page }) => {
  const posts = []
  await page.route('**/api/instance/gpuGrant*', route => route.fulfill({ json: { code: 0, data: { targets: [{ id: 7, name: 'demo' }], rows: [] } } }))
  await page.route('**/api/instance/training*', route => {
    const req = route.request()
    if (req.method() === 'POST') posts.push(req.postDataJSON())
    const data = req.url().includes('preview=') ? { boot: 'cpu', queue: true, dual: { cpu: 12, memory: 24, gpu: 1 } } : []
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await drawer.getByLabel('显卡张数').selectOption({ label: '2（双卡）' })
  await expect(drawer).toContainText('缺 12 核、24 GiB、1 张 GPU')
  await drawer.getByText('申请双卡或查看审批').click()
  const grant = page.getByRole('dialog', { name: '多卡额度' })
  await expect(grant.getByLabel('申请实例')).toHaveValue('7')
  await page.keyboard.press('Escape')
  await drawer.getByLabel('实验名称').fill('合成')
  await drawer.getByLabel('训练命令').fill('echo fixture')
  await drawer.getByLabel('调度方式').selectOption('book')
  await drawer.getByLabel('预约开始').fill('2035-01-01T10:00')
  await drawer.getByLabel('预约结束').fill('2035-01-01T12:00')
  await drawer.getByLabel(/同意.*中断当前会话/).check()
  await drawer.getByRole('button', { name: '提交训练' }).click()
  await expect.poll(() => posts.length).toBe(1)
  expect(posts[0]).toMatchObject({ cards: 2, startsAt: new Date('2035-01-01T10:00').toISOString(), endsAt: new Date('2035-01-01T12:00').toISOString(), action: 'cpu' })
  expect(posts[0].shortJob).toBeFalsy()
})

test('训练改期只提交原预约版本与新时段', async ({ page }) => {
  const changes = []
  await page.route('**/api/instance/training*', route => route.fulfill({ json: { code: 0, data: route.request().url().includes('preview=') ? { blocked: '已有训练' } : [
    { id: 22, run: 'booked-run', status: 'queued', cards: 2, queue: { id: 8, version: 4, status: 'booked', startsAt: '2035-01-01T00:00:00Z', endsAt: '2035-01-01T01:00:00Z', reason: '预约已确认' } }
  ] } }))
  await page.route('**/api/instance/gpuQueue*', route => {
    if (route.request().method() === 'POST') changes.push(route.request().postDataJSON())
    return route.fulfill({ json: { code: 0, data: { requests: [] } } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await drawer.getByText('调整预约').click()
  await drawer.getByLabel('新的开始时间').fill('2035-02-01T10:00')
  await drawer.getByLabel('新的结束时间').fill('2035-02-01T12:00')
  await drawer.getByText('确认改期').click()
  await expect.poll(() => changes.length).toBe(1)
  expect(changes[0]).toMatchObject({ action: 'reschedule', id: 8, version: 4, startsAt: new Date('2035-02-01T10:00').toISOString() })
  expect(changes[0]).not.toHaveProperty('command')
})
