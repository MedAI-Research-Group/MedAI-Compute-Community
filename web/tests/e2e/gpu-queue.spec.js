import { expect, metrics, signIn, test } from './fixtures.js'

const queued = { id: 31, version: 2, instanceId: 7, gpus: 1, status: 'queued', position: 3, ahead: 2, reason: '节点暂时缺卡' }

async function openQueue(page, requests = [], respond = () => ({ code: 0 }), admin = false) {
  const posts = []
  await page.route('**/api/instance/gpuQueue', route => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON()
      posts.push(body)
      return route.fulfill({ json: respond(body) })
    }
    return route.fulfill({ json: { code: 0, data: {
      requests, admin, policy: { fairHours: 24, starveMinutes: 90, maxCards: 2 }
    } } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
  await page.getByRole('button', { name: 'GPU 排队与预约' }).click()
  const drawer = page.getByRole('dialog', { name: 'GPU 排队与预约' })
  return { drawer, posts }
}

test.describe('成员', () => {
  test.use({ role: 'member' })

  for (const width of [1440, 390]) test('从闲置公共卡申请同节点实例并在刷新后管理队列 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const posts = []
    const requests = []
    const gpus = [{ index: 3, name: 'L20', utilizationPercent: 0, memoryUsedMiB: 0, memoryTotalMiB: 46068 }]
    const idleHint = '验证已过期，可先申请，归还后自动复验'
    const gpuStatus = { 3: { state: 'idle', nodeId: 9, idleCandidate: 'opaque-3', idleHint } }
    await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
    const list = [
      { ID: 6, name: '异机', nodeId: 8, userId: 1 },
      { ID: 7, name: '训练', nodeId: 9, userId: 1, containerStatus: 'stopped' },
      { ID: 8, name: '他人', nodeId: 9, userId: 2 }
    ]
    await page.route('**/api/instance/getInstanceList*', route => route.fulfill({ json: { code: 0, data: { list } } }))
    await page.route('**/api/instance/gpuQueue', route => {
      if (route.request().method() === 'POST') {
        const body = route.request().postDataJSON()
        posts.push(body)
        if (body.action === 'join') {
          if (width === 1440 && posts.length === 1) return route.abort()
          requests.push({ ...queued, gpus: 2 })
          gpuStatus[3] = { state: 'occupied' }
        } else requests.pop()
        return route.fulfill({ json: { code: 0 } })
      }
      return route.fulfill({ json: { code: 0, data: { requests } } })
    })
    await signIn(page)
    const card = page.getByRole('article', { name: 'GPU 3' })
    await expect(card).toContainText(idleHint)
    await card.getByRole('button', { name: '申请使用' }).click()
    const drawer = page.getByRole('dialog', { name: 'GPU 排队与预约' })
    await expect(drawer).toContainText('优先分配空闲卡')
    await expect(drawer).toContainText('复核 GPU 3')
    await expect(drawer).toContainText('无需原使用者确认')
    await expect(drawer).toContainText('归还后自动复验，通过后才能分配')
    await expect(drawer.getByLabel('预约时段')).toHaveCount(0)
    const target = drawer.getByLabel('目标实例')
    await expect(target.locator('option')).toHaveText(['请选择实例', '训练 (#7)'])
    await target.selectOption('7')
    await drawer.getByLabel('申请卡数').selectOption('2')
    if (width === 1440) {
      await drawer.getByRole('button', { name: '加入队列' }).click()
      await expect(drawer.getByRole('alert')).toContainText('请求失败')
      await expect(drawer.getByRole('button', { name: '加入队列' })).toBeEnabled()
    }
    await drawer.getByRole('button', { name: '加入队列' }).evaluate(button => {
      button.click()
      button.click()
    })
    await expect(drawer).toContainText('训练 · 2 卡 · 排队中')
    expect(posts).toHaveLength(width === 1440 ? 2 : 1)
    expect(posts[0]).toMatchObject({ action: 'join', instanceId: 7, gpus: 2, idleCandidate: 'opaque-3' })
    expect(posts[0].requestId).toBeTruthy()
    if (width === 1440) expect(posts[1]).toEqual(posts[0])
    await expect(page.getByRole('button', { name: '申请使用' })).toHaveCount(0)
    await page.reload()
    await page.getByRole('button', { name: 'GPU 排队与预约' }).click()
    await expect(drawer).toContainText('第 3 位')
    if (width === 390) {
      Object.assign(requests[0], { status: 'held', deadline: new Date(Date.now() + 600000).toISOString() })
      await drawer.getByRole('button', { name: '刷新队列' }).click()
      await drawer.getByRole('button', { name: '领取并启动' }).click()
    } else await drawer.getByRole('button', { name: '取消排队' }).click()
    await expect(drawer.getByLabel('目标实例')).toBeVisible()
    expect(posts.at(-1)).toMatchObject({ action: width === 390 ? 'claim' : 'cancel', id: 31 })
    expect(posts.at(-1)).not.toHaveProperty('idleCandidate')
  })

  test('借用中的闲置贡献卡需要同意借用，外部占用没有申请入口', async ({ page }) => {
    const gpus = [2, 3].map(index => ({ index, name: 'L20', utilizationPercent: 0, memoryUsedMiB: 0, memoryTotalMiB: 46068 }))
    const gpuStatus = {
      2: { state: 'idle', contributed: true, owner: '同组成员', nodeId: 9, idleCandidate: 'loan-2' },
      3: { state: 'external', contributed: true }
    }
    const list = [{ ID: 7, name: '训练', nodeId: 9, userId: 1, containerStatus: 'stopped' }]
    const posts = []
    await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
    await page.route('**/api/instance/getInstanceList*', route => route.fulfill({ json: { code: 0, data: { list } } }))
    await page.route('**/api/instance/gpuSharing', route => route.fulfill({ json: { code: 0, data: { managed: true, contributor: false } } }))
    await page.route('**/api/instance/gpuQueue*', route => {
      if (route.request().method() === 'POST') posts.push(route.request().postDataJSON())
      return route.fulfill({ json: { code: 0, data: { requests: posts.length ? [queued] : [] } } })
    })
    await signIn(page)
    const external = page.getByRole('article', { name: 'GPU 3' })
    await expect(external).toContainText('外部占用期间不可申请')
    await expect(external.getByRole('button', { name: '申请使用' })).toHaveCount(0)
    await page.getByRole('article', { name: 'GPU 2' }).getByRole('button', { name: '申请使用' }).click()
    const drawer = page.getByRole('dialog', { name: 'GPU 排队与预约' })
    await drawer.getByLabel('目标实例').selectOption('7')
    const join = drawer.getByRole('button', { name: '加入队列' })
    await expect(join).toBeDisabled()
    await expect(drawer.getByLabel('指定显卡')).toBeDisabled()
    await drawer.getByLabel(/同意借用最多/).check()
    await join.click()
    await expect(drawer).toContainText('训练 · 1 卡 · 排队中')
    expect(posts).toEqual([expect.objectContaining({ action: 'join', instanceId: 7, allowBorrow: true, idleCandidate: 'loan-2' })])
  })

  test('训练保留由平台领取，不能单独修改开机许可', async ({ page }) => {
    const { drawer } = await openQueue(page, [{ ...queued, trainingRunId: 15, autoStart: true, allowSwitch: true }])
    await expect(drawer).toContainText('训练 #15')
    await expect(drawer.getByText('修改申请')).toHaveCount(0)
    await expect(drawer.getByText('撤销自动开机')).toHaveCount(0)
    await expect(drawer.getByRole('button', { name: '取消排队' })).toBeVisible()
  })

  test('排队默认手动领取，显示位置并可取消', async ({ page }) => {
    const requests = []
    const { drawer, posts } = await openQueue(page, requests, body => {
      if (body.action === 'join') requests.push(queued)
      else requests.pop()
      return { code: 0 }
    })
    await drawer.getByLabel('目标实例').selectOption('7')
    await drawer.getByRole('button', { name: '加入队列' }).click()
    await expect(drawer).toContainText('第 3 位，前方 2 个账号')
    await expect(drawer).toContainText('节点暂时缺卡')
    await expect(drawer.getByText('保存策略')).toHaveCount(0)
    await drawer.getByText('取消排队').click()
    await expect(drawer.getByText('加入队列')).toBeVisible()
    expect(posts).toMatchObject([
      { action: 'join', instanceId: 7, gpus: 1, autoStart: false, allowSwitch: false },
      { action: 'cancel', id: 31, version: 2 }
    ])
    expect(posts[0].requestId).toBeTruthy()
    expect(posts[0]).not.toHaveProperty('idleCandidate')
    expect(posts[1].requestId).not.toBe(posts[0].requestId)
  })
})

test.describe('预约与领取', () => {
  test.use({ role: 'member', timezoneId: 'Asia/Shanghai' })

  test('短任务只有明确同意时才提交关机时间', async ({ page }) => {
    const { drawer, posts } = await openQueue(page)
    await drawer.getByLabel('目标实例').selectOption('7')
    await expect(drawer.getByLabel(/短任务，允许/)).not.toBeChecked()
    await drawer.getByLabel(/短任务，允许/).check()
    await drawer.getByLabel('短任务关机时间').fill('2032-01-02T23:00')
    await drawer.getByRole('button', { name: '加入队列' }).click()
    await expect.poll(() => posts[0]).toMatchObject({ action: 'join', shortJob: true, endsAt: '2032-01-02T15:00:00.000Z' })
  })

  test('跨日预约、显式同意切换、改期冲突保留原预约并可撤销自动开机', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 900 })
    const requests = []
    const { drawer, posts } = await openQueue(page, requests, body => {
      if (body.action === 'book') requests.push({ ...body, id: 8, status: 'booked', version: 1 })
      if (body.action === 'update' && body.autoStart) return { code: 7, msg: '时段冲突，建议次日 08:00' }
      if (body.action === 'update') Object.assign(requests[0], body)
      return { code: 0 }
    })
    await drawer.getByLabel('目标实例').selectOption('7')
    await drawer.getByLabel('申请卡数').selectOption('2')
    await drawer.getByLabel('预约时段').check()
    await expect(drawer.getByLabel(/时段冲突时加入候补/)).not.toBeChecked()
    await drawer.getByLabel(/时段冲突时加入候补/).check()
    await expect(drawer).toContainText('Asia/Shanghai')
    await drawer.getByLabel('开始时间').fill('2032-01-02T23:00')
    await drawer.getByLabel('结束时间').fill('2032-01-03T01:00')
    await drawer.getByLabel('到号自动开机').check()
    await drawer.getByLabel(/允许自动中断/).check()
    await drawer.getByText('提交预约').click()
    await expect(drawer).toContainText('预约已确认')
    expect(posts[0]).toMatchObject({ action: 'book', waitlist: true, gpus: 2, autoStart: true, allowSwitch: true,
      startsAt: '2032-01-02T15:00:00.000Z', endsAt: '2032-01-02T17:00:00.000Z' })
    await drawer.getByText('修改申请').click()
    await drawer.getByLabel('结束时间').fill('2032-01-03T02:00')
    await drawer.getByText('保存修改').click()
    await expect(drawer.getByRole('alert')).toContainText('时段冲突')
    await expect(drawer).toContainText('01:00')
    await drawer.getByText('放弃修改').click()
    await drawer.getByText('撤销自动开机').click()
    await expect.poll(() => posts[2]).toMatchObject({ action: 'update', id: 8, gpus: 2, autoStart: false,
      allowSwitch: false, endsAt: '2032-01-02T17:00:00.000Z' })
  })

  test('到号显示剩余时间，运行中领取需另行同意', async ({ page }) => {
    const requests = [{ ...queued, status: 'held', deadline: new Date(Date.now() + 600000).toISOString() }]
    const { drawer, posts } = await openQueue(page, requests, () => {
      requests[0].status = 'started'
      return { code: 0 }
    })
    await expect(drawer).toContainText(/剩余 0?9:|剩余 10:00/)
    const claim = drawer.getByText('领取并启动')
    await expect(claim).toBeDisabled()
    await drawer.getByLabel(/同意中断当前会话/).check()
    await claim.click()
    await expect(drawer).toContainText('已启动')
    expect(posts).toMatchObject([{ action: 'claim', id: 31, version: 2, allowSwitch: true }])
  })
})

test('管理员从总览为本人实例申请闲置卡，不能提高自己的优先级', async ({ page }) => {
  const posts = []
  const requests = [{ ...queued, id: 30, instanceId: 8, mine: false }]
  const gpus = [{ index: 3, name: 'L20', utilizationPercent: 0, memoryUsedMiB: 0, memoryTotalMiB: 46068 }]
  const gpuStatus = { 3: { state: 'idle', nodeId: 9, idleCandidate: 'public-3' } }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
  await page.route('**/api/instance/getInstanceList*', route => {
    const mine = new URL(route.request().url()).searchParams.get('mine') === 'true'
    const list = mine ? [
      { ID: 6, name: '异机', nodeId: 8, userId: 1 },
      { ID: 7, name: '个人开发', nodeId: 9, userId: 1 },
      { ID: 8, name: '其他成员', nodeId: 9, userId: 2 }
    ] : []
    return route.fulfill({ json: { code: 0, data: { list } } })
  })
  await page.route('**/api/instance/gpuQueue', route => {
    if (route.request().method() === 'POST') {
      posts.push(route.request().postDataJSON())
      requests.push({ ...queued, mine: true, position: 2, ahead: 1 })
      return route.fulfill({ json: { code: 0 } })
    }
    return route.fulfill({ json: { code: 0, data: { admin: true, requests } } })
  })
  await signIn(page)
  await page.getByRole('article', { name: 'GPU 3' }).getByRole('button', { name: '申请使用' }).click()
  const drawer = page.getByRole('dialog', { name: 'GPU 排队与预约' })
  const target = drawer.getByLabel('目标实例')
  await expect(target.locator('option')).toHaveText(['请选择实例', '个人开发 (#7)'])
  await target.selectOption('7')
  await drawer.getByRole('button', { name: '加入队列' }).click()
  const mine = drawer.getByRole('article').filter({ hasText: '个人开发' })
  await expect(mine).toContainText('前方 1 个账号')
  await expect(mine.getByText('优先调度')).toHaveCount(0)
  await expect(drawer.getByText('优先调度')).toHaveCount(1)
  expect(posts).toHaveLength(1)
  expect(posts[0]).toMatchObject({ action: 'join', instanceId: 7, gpus: 1, idleCandidate: 'public-3' })
})

test('管理员设置公平策略并填写调整原因', async ({ page }) => {
  const { drawer, posts } = await openQueue(page, [{ ...queued, mine: false }], undefined, true)
  await drawer.getByLabel('多卡等待阈值（分钟）').fill('45')
  await drawer.getByText('保存策略').click()
  await expect.poll(() => posts[0]).toMatchObject({ action: 'policy', policy: { fairHours: 24, starveMinutes: 45, maxCards: 2 } })
  await drawer.getByText('优先调度').click()
  expect(posts).toHaveLength(1)
  await drawer.getByLabel('调整原因').fill('节点故障恢复')
  await drawer.getByText('优先调度').click()
  await expect.poll(() => posts[1]).toMatchObject({ action: 'prioritize', id: 31, version: 2, reason: '节点故障恢复' })
})

test.describe('异常与恢复', () => {
  test.use({ role: 'member' })

  test('加载失败可重试，改变卡数明确提示重新排队', async ({ page }) => {
    await page.route('**/api/instance/gpuQueue', route => route.fulfill({ json: { code: 7, msg: '队列暂不可用' } }), { times: 1 })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: 'GPU 排队与预约' }).click()
    const drawer = page.getByRole('dialog', { name: 'GPU 排队与预约' })
    await expect(drawer.getByRole('alert')).toContainText('队列暂不可用')
    const posts = []
    await page.route('**/api/instance/gpuQueue', route => {
      if (route.request().method() === 'POST') posts.push(route.request().postDataJSON())
      return route.fulfill({ json: { code: 0, data: { requests: [queued] } } })
    })
    await drawer.getByText('刷新队列').click()
    await drawer.getByText('修改申请').click()
    await drawer.getByLabel('申请卡数').selectOption('2')
    await expect(drawer).toContainText('修改卡数将重新排队')
    await drawer.getByLabel('到号自动开机').check()
    await drawer.getByText('保存修改').click()
    await expect.poll(() => posts[0]).toMatchObject({ action: 'update', id: 31, version: 2, gpus: 2, autoStart: true, allowSwitch: false })
  })

  test('停止实例可直接领取，无需授权中断会话', async ({ page }) => {
    await page.route('**/api/instance/getInstanceList*', route => route.fulfill({ json: {
      code: 0, data: { list: [{ ID: 7, userId: 1, name: 'stopped', containerStatus: 'exited' }], total: 1, page: 1, pageSize: 10 }
    } }))
    const { drawer, posts } = await openQueue(page, [{ ...queued, status: 'held', deadline: new Date(Date.now() + 600000).toISOString() }])
    await drawer.getByText('领取并启动').click()
    await expect.poll(() => posts[0]).toMatchObject({ action: 'claim', allowSwitch: false })
  })

  test('截止后即使尚未收到下一次状态更新也无法领取', async ({ page }) => {
    const { drawer, posts } = await openQueue(page, [{ ...queued, status: 'held', deadline: new Date(Date.now() - 1000).toISOString() }])
    await drawer.getByLabel(/同意中断当前会话/).check()
    await expect(drawer.getByText('领取并启动')).toBeDisabled()
    expect(posts).toHaveLength(0)
  })
})
