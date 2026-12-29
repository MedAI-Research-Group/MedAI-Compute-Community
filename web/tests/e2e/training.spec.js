import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

test('启动回执丢失时可查看日志，取消前须确认', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const runs = [{ id: 74, run: 'lost', status: 'unknown', action: 'keep', createdAt: new Date().toISOString() }]
  await page.route('**/api/instance/training*', route => {
    const request = route.request()
    expect(request.method()).toBe('GET')
    const data = new URL(request.url()).searchParams.has('run') ? 'checkpoint saved' : runs
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const run = page.getByRole('dialog', { name: /训练跟踪/ }).locator('article')
  await expect(run).toContainText('待核对')
  await run.getByText('查看日志').click()
  await expect(run.locator('pre')).toHaveText('checkpoint saved')
  await run.getByText('取消训练').click()
  await page.locator('.el-message-box').getByRole('button', { name: '取消', exact: true }).click()
})

test('训练结束动作与私有日志', async ({ page }) => {
  const runs = [{ id: 1, instanceId: 7, run: 'demo', status: 'running', action: 'keep', startedAt: new Date().toISOString() }]
  const posts = []
  await page.route('**/api/instance/training*', route => {
    const req = route.request()
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      posts.push(body)
      runs[0].action = body.action
      return route.fulfill({ json: { code: 0 } })
    }
    const query = new URL(req.url()).searchParams
    expect(query.get('ID')).toBe('7')
    const data = query.has('run') ? '<img src=x> private' : runs
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await expect(drawer.getByRole('button', { name: '登记训练' })).toHaveCount(0)
  const plan = drawer.getByLabel('训练 #1 成功后')
  for (const action of ['cpu', 'stop', 'keep']) {
    await plan.selectOption(action)
    await expect.poll(() => posts.at(-1)).toEqual({ ID: 7, op: 'plan', run: 'demo', action })
    await expect(plan).toBeEnabled()
  }
  Object.assign(runs[0], { status: 'failed', startedAt: new Date().toISOString(), finishedAt: new Date().toISOString(), result: '保留实例' })
  await drawer.getByText('刷新记录').click()
  await expect(drawer).toContainText('失败')
  await expect(plan).toHaveCount(0)
  await drawer.getByText('查看日志').click()
  await expect(drawer.locator('pre')).toHaveText('<img src=x> private')
  await expect(drawer.locator('img')).toHaveCount(0)
})



test('失联批次禁止自动动作，新批次可独立取消', async ({ page }) => {
  const runs = [
    { id: 2, run: 'new', status: 'running', action: 'cpu', startedAt: new Date().toISOString() },
    { id: 1, run: 'old', status: 'unknown', action: 'keep', startedAt: new Date().toISOString() }
  ]
  const posts = []
  await page.route('**/api/instance/training*', route => {
    const request = route.request()
    if (request.method() === 'POST') {
      posts.push(request.postDataJSON())
      Object.assign(runs[0], { action: 'keep', cancelRequested: true })
    }
    return route.fulfill({ json: { code: 0, data: runs } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await expect(drawer).toContainText('状态未知')
  await expect(drawer.getByLabel('训练 #1 成功后')).toHaveCount(0)
  await drawer.locator('article').filter({ hasText: '训练 #2' }).getByText('取消训练').click()
  await page.locator('.el-message-box').getByRole('button', { name: '确定' }).click()
  await expect(drawer).toContainText('已请求取消')
  expect(posts).toEqual([{ ID: 7, op: 'cancel', run: 'new', confirmed: true }])
})
test('单卡训练直接提交，重复点击和刷新网页后可查同一批次', async ({ page }) => {
  const runs = []
  const posts = []
  await page.route('**/api/instance/training*', async route => {
    const req = route.request()
    const query = new URL(req.url()).searchParams
    let data = runs
    if (query.has('preview')) data = { boot: 'generation', image: 'verified-image', cpu: 4, memory: 16, gpuLimit: 1, mounts: ['/datasets/liver'], feishu: false }
    if (query.has('run')) data = 'epoch 5\n[medai] exit 9'
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      posts.push(body)
      data = { id: 12, run: 'batch', status: 'running', startedAt: new Date().toISOString(), ...body }
      runs.unshift(data)
    }
    await route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  const open = page.getByRole('button', { name: '训练', exact: true }).first()
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await open.click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await expect(drawer).toContainText('verified-image')
  await expect(drawer).toContainText('/datasets/liver')
  await expect(drawer).toContainText('不会自动关机')
  await drawer.getByLabel('实验名称').fill('肝脏分割')
  await drawer.getByLabel('项目目录').fill('/data/liver')
  await drawer.getByLabel('训练命令').fill('python train.py')
  await drawer.getByRole('button', { name: '提交训练' }).dblclick()
  await expect(drawer).toContainText('训练 #12')
  expect(posts).toEqual([{ ID: 7, op: 'submit', experiment: '肝脏分割', project: '/data/liver', command: 'python train.py', cards: 1, minutes: 60, action: 'cpu', notification: 'local', boot: 'generation', key: expect.stringMatching(/^[a-f0-9]{32}$/) }])
  Object.assign(runs[0], { status: 'failed', finishedAt: new Date().toISOString(), result: '命令执行失败' })
  await page.reload()
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await open.click()
  await expect(drawer.locator('article')).toContainText('命令执行失败')
  await drawer.getByText('查看日志').click()
  await expect(drawer.locator('pre')).toContainText('exit 9')
})

test('提交回执丢失时复用幂等键，保留站内和飞书偏好', async ({ page }) => {
  const posts = []
  await page.route('**/api/instance/training*', route => {
    const req = route.request()
    if (req.method() === 'POST') {
      posts.push(req.postDataJSON())
      if (posts.length === 1) return route.abort()
    }
    const data = new URL(req.url()).searchParams.has('preview')
      ? { boot: 'same', image: 'verified-image', feishu: true, mounts: [] }
      : posts.length === 2 ? [{ id: 8, run: 'same-run', status: 'success', finishedAt: new Date().toISOString() }] : []
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await drawer.getByLabel('实验名称').fill('重连')
  await drawer.getByLabel('训练命令').fill('echo ok')
  await drawer.getByLabel('通知', { exact: true }).selectOption('feishu')
  const submit = drawer.getByRole('button', { name: '提交训练' })
  await submit.click()
  await expect(drawer.getByRole('alert')).toBeVisible()
  await submit.click()
  await expect(drawer).toContainText('训练 #8 · 成功')
  expect(posts).toHaveLength(2)
  expect(posts[1]).toEqual(posts[0])
  expect(posts[1].notification).toBe('feishu')
})

test('从已取消批次重试，重新确认命令和切换，保留原记录', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const posts = []
  const runs = [{
    id: 42, run: 'original', status: 'cancelled', action: 'keep', submittedAction: 'cpu',
    experiment: '合成', project: '/data/demo', minutes: 90, cards: 1, notification: 'local',
    metadata: { parameters: { epochs: 5 } }, finishedAt: new Date().toISOString(), result: '成员确认取消'
  }]
  await page.route('**/api/instance/training*', route => {
    const req = route.request()
    if (req.method() === 'POST') {
      posts.push(req.postDataJSON())
      if (posts.length === 1) return route.abort()
      runs.unshift({ id: 43, run: 'retry', status: 'queued', retryOf: 42 })
    }
    const data = req.url().includes('preview=') ? { boot: 'fresh', queue: true } : runs
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('button', { name: '训练', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await drawer.getByLabel('训练命令').fill('unrelated')
  await drawer.getByText('按原配置重试').click()
  await expect(drawer.getByLabel('训练命令')).toHaveValue('')
  await expect(drawer.getByLabel('项目目录')).toHaveValue('/data/demo')
  await drawer.getByLabel('训练命令').fill('echo demo')
  const submit = drawer.getByRole('button', { name: '提交重试' })
  await expect(submit).toBeDisabled()
  await drawer.getByLabel(/同意.*中断当前会话/).check()
  await submit.click()
  await expect(drawer.getByRole('alert')).toBeVisible()
  await submit.click()
  await expect(drawer.locator('article').first()).toContainText('重试自训练 #42')
  await expect(drawer.locator('article').last()).toContainText('成员确认取消')
  expect(posts).toHaveLength(2)
  expect(posts[0]).toMatchObject({ op: 'submit', retryOf: 42, boot: 'fresh', command: 'echo demo', action: 'cpu', allowSwitch: true, parameters: { epochs: 5 }, minutes: 90 })
  expect(posts[1]).toEqual(posts[0])
})
