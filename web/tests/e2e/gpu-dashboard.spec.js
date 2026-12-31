import { expect, metrics, signIn, test } from './fixtures.js'

test('GPU 版本冲突显示等待条件，管理员只能安排窗口和请求自检', async ({ page }) => {
  const gpuGuard = {
    state:'mismatch', reason:'GPU 驱动版本不匹配', driver:'620.70.06', library:'620.70.10',
    count:5, expected:5, hour:3, idle:0, scheduled:true, blocker:'等待 4 个活动容器退出',
    containers:[
      {instanceId:1,name:'lab-one',owner:'成员甲',status:'running',sessions:1,training:0,assigned:1},
      {instanceId:2,name:'lab-two',owner:'成员甲',status:'running',sessions:0,training:1,assigned:2},
      {instanceId:3,name:'cpu',owner:'成员乙',status:'paused',sessions:0,training:0,assigned:0},
      {name:'宿主机容器 · 123456abcdef',owner:'归属待核实',status:'running'}
    ],
    history:[{at:1798000000,message:'首次发现版本异常'}]
  }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({json:{code:0,data:{...metrics,gpus:[],gpuGuard}}}))
  const actions = []
  await page.route('**/api/hostSystem/gpuMaintenance', route => {
    actions.push(route.request().postDataJSON().action)
    return route.fulfill({json:{code:0}})
  })
  await signIn(page)
  await expect(page.getByText('等待 4 个活动容器退出')).toBeVisible()
  const blocked = page.getByRole('table',{name:'影响维护的活动容器'})
  await expect(blocked.getByRole('rowheader',{name:'成员甲'})).toHaveCount(2)
  await expect(blocked.getByRole('link',{name:/lab-one/})).toHaveAttribute('href',/name=lab-one/)
  await expect(blocked.getByRole('row').filter({hasText:'lab-two'})).toContainText('2 张')
  await expect(blocked.getByText('归属待核实')).toBeVisible()
  await page.getByRole('button',{name:'立即重启',exact:true}).click()
  await page.getByLabel('请输入“确认重启”').fill('确认重启')
  await expect(page.getByRole('button',{name:'确认重启服务器'})).toBeDisabled()
  await page.getByRole('dialog').getByRole('button',{name:'取消'}).click()
  await expect(page.getByText('硬件数据实时')).toHaveCount(0)
  await expect(page.getByText('内核驱动 620.70.06')).toBeVisible()
  await page.getByRole('button',{name:'立即检测',exact:true}).click()
  await expect.poll(() => actions.length).toBe(1)
  await page.getByRole('button',{name:'安排维护',exact:true}).click()
  await page.getByRole('button',{name:'确认安排'}).click()
  await expect.poll(() => actions).toEqual(['check','schedule3'])
  await page.getByRole('button',{name:'故障记录',exact:true}).click()
  await expect(page.getByText('首次发现版本异常',{exact:false})).toBeVisible()
})

test('立即重启需明确确认，复核失败后清空确认并显示具体原因', async ({page}) => {
  const gpuGuard = {state:'mismatch',reason:'驱动版本不匹配',rebootOnly:true,scheduled:true,hour:3,idle:0,
    blocker:'等待平台任务、网页会话或预留结束'}
  await page.route('**/api/system/hostMetrics', route => route.fulfill({json:{code:0,data:{...metrics,gpus:[],gpuGuard}}}))
  const requests = []
  await page.route('**/api/hostSystem/gpuMaintenance', route => {
    requests.push(route.request().postDataJSON())
    return route.fulfill({json:requests.length===1 ? {code:7,msg:'未重启：等待 SSH 连接关闭'} : {code:0}})
  })
  await signIn(page)
  await page.getByRole('button',{name:'立即重启',exact:true}).click()
  const submit = page.getByRole('button',{name:'确认重启服务器'})
  await expect(submit).toBeDisabled()
  expect(requests).toHaveLength(0)
  await page.getByLabel('请输入“确认重启”').fill('确认重启')
  await submit.click()
  await expect(page.getByText('未重启：等待 SSH 连接关闭')).toBeVisible()
  await expect(submit).toBeDisabled()
  expect(requests).toEqual([{action:'restartNow',confirmation:'确认重启'}])
  await page.getByLabel('请输入“确认重启”').fill('确认重启')
  await submit.click()
  await expect(page.getByRole('button',{name:'立即重启',exact:true})).toBeDisabled()
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

test('立即重启被拦截时可查看访问账号并定向发送站内提醒', async ({ page }) => {
  const gpuGuard = { state: 'healthy' }
  const visitor = { userId: 8, name: '成员丙', action: '仪表盘刷新', remaining: 42 }
  const requests = []
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpuGuard } } }))
  await page.route('**/api/hostSystem/gpuMaintenance', route => {
    const data = route.request().postDataJSON()
    requests.push(data)
    if (data.action === 'restartNow') {
      gpuGuard.visitors = [visitor, { userId: 1, name: '管理', action: '文件传输', self: true, active: true }]
      return route.fulfill({ json: { code: 7, msg: '还有平台访问', data: { visitors: gpuGuard.visitors } } })
    }
    visitor.reminded = true
    return route.fulfill({ json: { code: 0 } })
  })
  await signIn(page)
  await page.getByRole('button', { name: '立即重启', exact: true }).click()
  await page.getByLabel('请输入“确认重启”').fill('确认重启')
  await page.getByRole('button', { name: '确认重启服务器' }).click()
  const list = page.getByRole('dialog').getByRole('region', { name: '影响立即重启的平台访问' })
  await expect(list).toContainText('成员丙')
  await expect(list).toContainText(/仪表盘刷新 · 还需等待 \d+ 秒/)
  await expect(list).toContainText('文件传输 · 进行中')
  await list.getByRole('button', { name: '发送站内提醒' }).click()
  await expect(list.getByRole('button', { name: '已提醒' })).toBeDisabled()
  expect(requests).toEqual([{ action: 'restartNow', confirmation: '确认重启' }, { action: 'remind', userId: 8 }])
})

test('管理员逐卡暂停及恢复申请，保留占用者和闲置时间', async ({ page }) => {
  const controlKey = 'a'.repeat(64)
  const gpus = [0, 1].map(index => ({ index, name: 'NVIDIA L20', memoryUsedMiB: 0, memoryTotalMiB: 46068, utilizationPercent: 0 }))
  const gpuStatus = {
    0: { state: 'idle', owner: '成员甲', idleSeconds: 2100, idleCandidate: 'test', nodeId: 1, controlNode: 1, controlKey, requestsPaused: false },
    1: { state: 'free', controlNode: 1, controlKey: 'b'.repeat(64) }
  }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
  await page.route('**/api/instance/gpuInventory', route => {
    const request = route.request().postDataJSON()
    expect(request).toMatchObject({ nodeId: 1, controlKey, action: gpuStatus[0].requestsPaused ? 'resume' : 'pause' })
    gpuStatus[0].requestsPaused = request.action === 'pause'
    return route.fulfill({ json: { code: 0 } })
  })
  await signIn(page)
  const first = page.getByRole('article', { name: 'GPU 0' })
  const toggle = first.getByRole('switch', { name: 'GPU 0 允许申请' })
  await expect(toggle).toBeChecked()
  await toggle.click()
  await expect(toggle).not.toBeChecked()
  await expect(first).toContainText('已暂停申请')
  await expect(first).toContainText('成员甲')
  await expect(first).toContainText('已闲置 35 分钟')
  await expect(first.getByRole('button', { name: '申请使用' })).toHaveCount(0)
  await expect(page.getByRole('switch', { name: 'GPU 1 允许申请' })).toBeChecked()
  await toggle.click()
  await expect(toggle).toBeChecked()
  await expect(first.getByRole('button', { name: '申请使用' })).toBeVisible()
})

test('管理员直接复验暂停申请的 GPU，失败可重试，通过后保留暂停状态', async ({ page }) => {
  const controlKey = 'c'.repeat(64)
  const gpus = [2, 3].map(index => ({ index, name: 'NVIDIA L20', memoryUsedMiB: 0, memoryTotalMiB: 46068, utilizationPercent: 0 }))
  const control = { controlNode: 7, controlKey, requestsPaused: true }
  const gpuStatus = {
    2: { state: 'unavailable', unavailableHint: '设备已隔离', controlNode: 7, controlKey: 'b'.repeat(64) },
    3: { ...control, state: 'unavailable', unavailableHint: '等待设备验证', canVerify: true }
  }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
  const requests = []
  let finish
  const pending = new Promise(resolve => { finish = resolve })
  await page.route('**/api/instance/gpuInventory', async route => {
    requests.push(route.request().postDataJSON())
    if (requests.length === 1) {
      await pending
      gpuStatus[3] = { ...control, state: 'failed', canVerify: true }
      return route.fulfill({ json: { code: 7, msg: '探针超时' } })
    }
    gpuStatus[3] = { ...control, state: 'paused' }
    return route.fulfill({ json: { code: 0 } })
  })
  await signIn(page)
  const card = page.getByRole('article', { name: 'GPU 3' })
  const verify = card.getByRole('button', { name: '手动复验' })
  await expect(page.getByRole('article', { name: 'GPU 2' }).getByRole('button', { name: '手动复验' })).toHaveCount(0)
  await verify.click()
  await expect(card.getByRole('button', { name: '复验中' })).toBeDisabled()
  finish()
  await expect(page.getByText('探针超时')).toBeVisible()
  await expect(card).toContainText('复验失败')
  await verify.click()
  await expect(page.getByText('GPU 3 复验通过')).toBeVisible()
  await expect(card).toContainText('管理员已暂停申请')
  await expect(card.getByRole('switch')).not.toBeChecked()
  await expect(verify).toHaveCount(0)
  expect(requests).toHaveLength(2)
  for (const request of requests) {
    expect(request).toEqual({ nodeId: 7, controlKey, action: 'verify', reason: expect.stringMatching(/\S/) })
  }
})

test.describe('成员视图', () => {
  test.use({ role: 'member' })
  test('成员收到维护弹窗且看不到访问名单', async ({ page }) => {
    const gpuGuard = { state: 'mismatch', reason: '驱动冲突', visitors: [{ userId: 8, name: '成员丙', active: true }] }
    await page.route('**/api/system/hostMetrics', route => route.fulfill({
      headers: { 'X-MedAI-Maintenance': '123' }, json: { code: 0, data: { ...metrics, gpuGuard } }
    }))
    await signIn(page)
    await expect(page.getByText('服务器维护提醒')).toBeVisible()
    await expect(page.getByText(/管理员准备重启算力服务器/)).toBeVisible()
    await expect(page.getByText('成员丙')).toHaveCount(0)
    await expect(page.getByRole('button', { name: '发送站内提醒' })).toHaveCount(0)
  })
  test('已暂停的卡不显示申请入口或管理开关', async ({ page }) => {
    const gpus = [{ index: 0, name: 'NVIDIA L20', utilizationPercent: 0, memoryUsedMiB: 0 }]
    const gpuStatus = { 0: { state: 'paused', requestsPaused: true } }
    await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
    await signIn(page)
    const card = page.getByRole('article', { name: 'GPU 0' })
    await expect(card).toContainText('管理员已暂停申请')
    await expect(card.getByRole('switch')).toHaveCount(0)
    await expect(card.getByRole('button')).toHaveCount(0)
  })
})

test('分配和闲置分别计时，倒计时不提前开放申请', async ({ page }) => {
  const gpus = [0, 1].map(index => ({ index, name: 'NVIDIA L20', memoryUsedMiB: 0,
    memoryTotalMiB: 46068, utilizationPercent: 0, temperatureC: 31 }))
  const gpuStatus = {
    0: { state: 'occupied', owner: '成员甲', seconds: 7200, idleSeconds: 1080, idleWait: 720 },
    1: { state: 'idle', owner: '成员乙', seconds: 10800, idleSeconds: 2100, idleCandidate: 'test', nodeId: 1 }
  }
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
  await signIn(page)
  const first = page.getByRole('article', { name: 'GPU 0' })
  await expect(first).toContainText('已分配 2 小时')
  await expect(first).toContainText('已闲置 18 分钟')
  await expect(first).toContainText('距可申请约')
  await expect(first.getByRole('button')).toHaveCount(0)
  const second = page.getByRole('article', { name: 'GPU 1' })
  await expect(second).toContainText('已闲置 35 分钟')
  await expect(second).not.toContainText('自动归还')
  await expect(second.getByRole('button', { name: '申请使用' })).toBeVisible()
})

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
