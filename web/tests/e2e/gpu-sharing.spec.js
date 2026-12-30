import { expect, signIn, test } from './fixtures.js'

const cards = Array.from({ length: 8 }, (_, index) => ({
  nodeId: 3, index, uuid: 'GPU-' + index, ownerId: 0, state: 'public'
}))
const ok = (route, data) => route.fulfill({ json: { code: 0, data } })

test('按 UUID 批量配置贡献卡，先核对占用冲突，再确认完整分组', async ({ page }) => {
  const changes = []
  await page.route('**/api/instance/gpuSharing', route => {
    if (route.request().method() === 'GET') return ok(route, {
      admin: true, cards, accounts: [{ id: 42, name: '贡献者甲' }],
      events: [{ actor: 1, uuid: 'GPU-3', action: 'release', result: 'success' }]
    })
    changes.push(route.request().postDataJSON())
    return ok(route, changes.length === 1 ? { conflicts: ['实例 #8 占用'] } : { token: 'review' })
  })
  await signIn(page)
  await page.goto('/#/layout/computeNode')
  await page.getByRole('button', { name: '显卡归属' }).click()
  const panel = page.getByRole('dialog', { name: '显卡归属' })
  await expect(panel).toContainText('解除预留')
  await expect(panel).toContainText('成功')
  for (const index of [4, 5, 6, 7]) await panel.getByLabel('选择 ' + index + ' 号卡').check()
  await panel.getByLabel('批量设置归属').selectOption({ label: '贡献者甲 (#42)' })
  await panel.getByText('应用到所选').click()
  await expect(panel.getByRole('row').filter({ has: page.getByRole('checkbox') }).filter({ hasText: 'GPU-3' })).toContainText('公共卡')
  await panel.getByText('检查配置').click()
  await expect(panel).toContainText('实例 #8 占用')
  await expect(panel.getByText('确认生效')).toHaveCount(0)
  await panel.getByText('检查配置').click()
  await panel.getByText('确认生效').click()
  await expect.poll(() => changes.length).toBe(3)
  expect(changes[2]).toEqual({ action: 'confirm', token: 'review', nodeId: 3,
    cards: cards.map(({ uuid, index }) => ({ uuid, ownerId: index < 4 ? 0 : 42 })) })
})

test.describe('成员', () => {
  test.use({ role: 'member' })

  test('收回前核对整机影响，可取消，分实例展示结果并可提前解除预留', async ({ page }) => {
    const mine = cards.slice(4, 6).map((card, i) => ({
      ...card, ownerId: 1, state: 'borrowed', borrowerName: '成员乙', instanceId: 12 + i,
      startedAt: new Date(Date.now() - 3600000).toISOString()
    }))
    const posts = []
    await page.route('**/api/instance/gpuSharing', route => ok(route, { contributor: true, managed: true, cards: mine }))
    await page.route('**/api/instance/gpuRecall', route => {
      const data = route.request().postDataJSON()
      posts.push(data)
      const instances = [
        { instanceId: 12, borrowerName: '成员乙', devices: ['GPU-1', 'GPU-4'], selected: ['GPU-4'] },
        { instanceId: 13, borrowerName: '成员乙', devices: ['GPU-5'], selected: ['GPU-5'] }
      ]
      if (data.action === 'confirm') {
        Object.assign(mine[0], { state: 'held', expiresAt: new Date(Date.now() + 900000).toISOString() })
        mine[1].state = 'pending'
        instances[0].result = '已预留'
        instances[1].result = '关机超时，待核实'
      }
      if (data.action === 'release') mine[0].state = 'free'
      return ok(route, { token: 'run', instances })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: '我的显卡' }).click()
    const panel = page.getByRole('dialog', { name: '我的显卡' })
    await expect(panel).toContainText('借用 1 小时')
    for (const index of [4, 5]) await panel.getByLabel('选择 ' + index + ' 号卡').check()
    await panel.getByText('预览收回').click()
    const confirm = page.getByRole('dialog', { name: '确认收回显卡' })
    await expect(confirm).toContainText('整机关闭')
    await expect(confirm).toContainText('GPU-1、GPU-4')
    await confirm.getByRole('button', { name: '取消' }).click()
    await panel.getByText('预览收回').click()
    await confirm.getByText('确认关机并收回').click()
    await expect(panel).toContainText('实例 #13 · 关机超时，待核实')
    await expect(panel).toContainText(/剩余 14:5\d/)
    await panel.getByText('解除预留', { exact: true }).click()
    await expect(panel).toContainText('空闲')
    expect(posts.map(item => item.action)).toEqual(['preview', 'preview', 'confirm', 'release'])
    expect(posts[2]).toEqual({ action: 'confirm', nodeId: 3, devices: ['GPU-4', 'GPU-5'], token: 'run' })
    expect(posts[3]).toEqual({ action: 'release', nodeId: 3, devices: ['GPU-4'] })
  })
})

test.describe('借用选择', () => {
  test.use({ role: 'member' })

  test('排队默认只用公共卡，可同意借用，扩大申请范围后重新选择', async ({ page }) => {
    await page.route('**/api/instance/gpuSharing', route => ok(route, { managed: true }))
    const posts = []
    await page.route('**/api/instance/gpuQueue*', route => {
      if (route.request().method() === 'POST') posts.push(route.request().postDataJSON())
      return ok(route, { requests: [] })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: 'GPU 排队与预约' }).click()
    const panel = page.getByRole('dialog', { name: 'GPU 排队与预约' })
    await expect(page.getByRole('button', { name: '我的显卡' })).toHaveCount(0)
    await panel.getByLabel('目标实例').selectOption('7')
    const choice = panel.getByLabel(/同意借用/)
    await expect(choice).not.toBeChecked()
    await expect(panel).toContainText('未保存的训练进度可能丢失')
    await choice.check()
    await panel.getByLabel('申请卡数').selectOption('2')
    await expect(choice).not.toBeChecked()
    await choice.check()
    await panel.getByText('加入队列').click()
    await expect.poll(() => posts[0]).toMatchObject({ action: 'join', allowBorrow: true, gpus: 2 })
  })
})

test.describe('手动申请', () => {
  test.use({ role: 'member' })
  async function acceptLoan(dialog) {
    const consent = dialog.getByRole('checkbox', { name: /同意借用/ })
    await expect(consent).not.toBeChecked()
    await dialog.getByText('同意借用贡献卡，收回时实例将立即关机', { exact: true }).click()
    await expect(consent).toBeChecked()
  }

  test('运行中独立修改 CPU、内存和卡号，借卡需确认，不能选择外部占用卡', async ({ page }) => {
    const row = { ID: 7, name: '训练机', userId: 1, containerId: 'running', containerStatus: 'running',
      spec: { cpuCores: 24, memoryGb: 48, gpuCount: 0 } }
    await page.route('**/api/instance/gpuSharing', route => ok(route, { managed: true }))
    await page.route('**/api/instance/getInstanceList*', route => ok(route, { list: [row], total: 1 }))
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    await page.route('**/api/instance/gpuOptions?instanceId=7', route => ok(route, [
      { index: 0, key: 'zero', kind: 'public', state: 'occupied', external: true },
      { index: 2, key: 'two', kind: 'borrow', state: 'available' }
    ]))
    const actions = []
    await page.route('**/api/instance/switchProgress?ID=7', route => ok(route, null))
    await page.route('**/api/instance/switchSpec*', route => {
      actions.push(route.request().postDataJSON())
      return ok(route, { token: 'pin', expires: new Date(Date.now() + 60000), running: true,
        publicGPUs: 0, borrowedGPUs: 1, delta: { cpu: -15, memoryGiB: -29, gpu: 1 } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('row', { name: /训练机/ }).getByRole('button', { name: '切换规格' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    const target = dialog.getByRole('button', { name: /GPU 2/ })
    const preview = dialog.getByRole('button', { name: '检查资源' })
    await expect(dialog.getByRole('button', { name: /GPU 0.*外部占用/ })).toBeDisabled()
    await expect(dialog.getByLabel('CPU 核数', { exact: true })).toHaveValue('24')
    await expect(dialog.getByLabel('内存 GiB', { exact: true })).toHaveValue('48')
    await expect(preview).toBeDisabled()
    await dialog.getByLabel('CPU 核数', { exact: true }).fill('9')
    await dialog.getByLabel('内存 GiB', { exact: true }).fill('19')
    await target.click()
    await dialog.getByRole('button', { name: /无卡.*仅使用/ }).click()
    await expect(target).toHaveAttribute('aria-pressed', 'false')
    await target.click()
    await preview.click()
    await expect(dialog).toContainText('9 核 · 19 GiB · GPU 2')
    const confirm = dialog.getByRole('button', { name: '已保存，确认切换' })
    await expect(confirm).toBeDisabled()
    await acceptLoan(dialog)
    await confirm.click()
    await expect(dialog).toBeHidden()
    const plan = { cpuCores: 9, memoryGb: 19, switchRunning: true, gpus: 1,
      allowBorrow: true, gpuChoices: [{ index: 2, key: 'two' }] }
    expect(actions).toMatchObject([{ action: 'preview', ...plan }, { action: 'confirm', token: 'pin', ...plan }])
  })

  for (const mode of ['公共卡', '借用', '等待公共卡', '缺卡']) test('启动实例 · ' + mode, async ({ page }) => {
    const count = mode === '缺卡' ? 2 : 1
    const row = { ID: 7, name: 'taixin', userId: 1, containerId: 'stopped', containerStatus: 'exited',
      spec: { gpuCount: count, gpuModel: 'NVIDIA L20' } }
    const starts = []
    const posts = []
    await page.setViewportSize({ width: mode === '借用' ? 390 : 1280, height: 900 })
    await page.route('**/api/instance/gpuSharing', route => ok(route, { managed: true }))
    await page.route('**/api/instance/getInstanceList*', route => ok(route, { list: [row], total: 1 }))
    await page.route('**/api/instance/gpuQueue*', route => {
      if (route.request().method() === 'POST') posts.push(route.request().postDataJSON())
      return ok(route, { requests: [] })
    })
    await page.route('**/api/instance/gpuOptions*', route => ok(route, [
      { index: 3, key: 'three', state: 'occupied', kind: 'borrow' },
      { index: 4, key: 'four', state: 'available', kind: 'borrow' }
    ]))
    await page.route('**/api/instance/startContainer*', route => {
      const params = Object.fromEntries(new URL(route.request().url()).searchParams)
      if (params.preview !== 'true') {
        starts.push(params)
        return ok(route, {})
      }
      if (mode === '缺卡') return route.fulfill({ json: { code: 7, msg: '显卡不足', data: { gpuShortage: true } } })
      return ok(route, { publicGPUs: mode === '公共卡' ? 1 : 0, borrowedGPUs: mode === '公共卡' ? 0 : 1, borrowToken: 'preview' })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('row', { name: /taixin/ }).getByRole('button', { name: '启动', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '启动 taixin' })
    await expect(dialog).toContainText('NVIDIA L20 × ' + count)
    await expect(dialog.getByRole('checkbox')).toHaveCount(0)
    expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    if (mode === '公共卡') {
      await expect(dialog).not.toContainText('借用')
      await dialog.getByRole('button', { name: '确认启动' }).click()
      await expect.poll(() => starts).toEqual([{ ID: '7', allowBorrow: 'false' }])
    } else if (mode === '借用') {
      await expect(dialog).toContainText('整台实例会立即关机')
      await dialog.getByLabel('显卡分配方式').selectOption({ label: '指定显卡' })
      const start = dialog.getByRole('button', { name: '同意借用并启动' })
      await expect(start).toBeDisabled()
      await expect(dialog.getByLabel('选择 3 号卡')).toBeDisabled()
      await dialog.getByLabel('选择 4 号卡').check()
      await start.click()
      await expect.poll(() => starts).toEqual([{ ID: '7', allowBorrow: 'true', borrowToken: 'preview',
        gpuChoices: JSON.stringify([{ index: 4, key: 'four' }]) }])
    } else {
      await dialog.getByRole('button', { name: /去排队/ }).click()
      const queue = page.getByRole('dialog', { name: 'GPU 排队与预约' })
      await expect(queue.getByLabel('目标实例')).toHaveValue('7')
      await expect(queue.getByLabel('申请卡数')).toHaveValue(String(count))
      await expect(queue.getByLabel(/同意借用/)).not.toBeChecked()
      expect(starts).toEqual([])
      expect(posts).toEqual([])
    }
  })

  test('双卡换配先核对公共卡和借用数，重启和启动时重新确认', async ({ page }) => {
    await page.route('**/api/instance/gpuOptions?instanceId=7', route => ok(route, [
      { index: 0, key: 'zero', kind: 'public', state: 'available' },
      { index: 2, key: 'two', kind: 'borrow', state: 'available' }
    ]))
    await page.route('**/api/instance/gpuSharing', route => ok(route, { managed: true }))
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    const row = { ID: 7, name: '训练机', userId: 1, containerId: 'running', containerStatus: 'running', spec: { gpuCount: 0 } }
    await page.route('**/api/instance/getInstanceList*', route => ok(route, { list: [row], total: 1 }))
    const actions = []
    await page.route('**/api/instance/switchProgress?ID=7', route => ok(route, null))
    await page.route('**/api/instance/switchSpec*', route => {
      const data = route.request().postDataJSON()
      actions.push(data)
      if (data.action === 'confirm') row.spec.gpuCount = 2
      return ok(route, { token: 'hold', expires: new Date(Date.now() + 60000), running: true,
        publicGPUs: 1, borrowedGPUs: 1, delta: { cpu: 20, memoryGiB: 40, gpu: 2 } })
    })
    const starts = []
    for (const path of ['restartContainer', 'startContainer']) {
      await page.route('**/api/instance/' + path + '*', route => {
        const params = Object.fromEntries(new URL(route.request().url()).searchParams)
        if (params.preview === 'true') return ok(route, { publicGPUs: 1, borrowedGPUs: 1, borrowToken: 'preview-' + path })
        starts.push(params)
        row.containerStatus = 'exited'
        return ok(route, {})
      })
    }
    await signIn(page)
    await page.goto('/#/layout/instance')
    const card = page.getByRole('row', { name: /训练机/ })
    await card.getByRole('button', { name: '切换规格' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    await dialog.getByRole('button', { name: '24 核 / 48 GiB' }).click()
    await expect(dialog.getByRole('button', { name: /GPU 2/ })).toBeDisabled()
    await dialog.getByRole('button', { name: /GPU 0/ }).click()
    await dialog.getByRole('button', { name: /GPU 2/ }).click()
    await dialog.getByRole('button', { name: '检查资源' }).click()
    await expect(dialog).toContainText('公共卡 1 张 · 借用贡献卡 1 张')
    await acceptLoan(dialog)
    await dialog.getByText('已保存，确认切换').click()
    await expect(dialog).toBeHidden()
    expect(actions).toMatchObject([{ action: 'preview', allowBorrow: true }, { action: 'confirm', allowBorrow: true }])
    for (const operation of ['重启', '启动']) {
      if (operation === '重启') await card.getByRole('button', { name: '更多操作', exact: true }).click()
      await card.getByRole('button', { name: operation, exact: true }).click()
      const confirm = page.getByRole('dialog', { name: operation + ' 训练机' })
      await expect(confirm).toContainText('公共卡 1 张 · 贡献卡 1 张')
      if (operation === '重启') await expect(confirm).toContainText('重启会中断正在运行的任务')
      await confirm.getByRole('button', { name: '同意借用并' + operation }).click()
    }
    await expect.poll(() => starts).toEqual([{ ID: '7', allowBorrow: 'true', borrowToken: 'preview-restartContainer' }, { ID: '7', allowBorrow: 'true', borrowToken: 'preview-startContainer' }])
  })
})

test.describe('恢复', () => {
  test.use({ role: 'member' })
  test('恢复为新实例时按借用选择查询节点并提交', async ({ page }) => {
    await page.route('**/api/instance/gpuSharing', route => ok(route, { managed: true }))
    await page.route('**/api/instance/snapshots*', route => ok(route, [{ id: 'saved', imageId: 1, source: '训练机' }]))
    await page.route('**/api/instance/getInstanceDataSource*', route => ok(route, {
      imageId: [{ value: 1, label: 'PyTorch' }], gpuNodes: [{ model: 'L20' }],
      specId: [{ value: 3, name: '一张显卡', gpu_count: 1, cpu_cores: 4, memory_gb: 8, system_disk_gb: 1 }],
      systemDiskQuota: [{ configured: true, supported: true, limitGiB: 4, remainingGiB: 4 }]
    }))
    await page.route('**/api/workDirectories/list*', route => ok(route, { directories: [] }))
    await page.route('**/api/instance/computeQuota*', route => ok(route, {
      accounts: [{ used: {}, reserved: {}, limit: { gpu: 2 }, available: { gpu: 1 } }]
    }))
    await page.route('**/api/instance/getAvailableNodes*', route => ok(route,
      new URL(route.request().url()).searchParams.get('allowBorrow') === 'true'
        ? [{ id: 9, name: '训练节点', availableGpu: 1, publicGPUs: 0, borrowedGPUs: 1, borrowToken: 'create-plan' }] : []))
    await page.route('**/api/instance/createInstance', route => route.fulfill({ json: { code: 7, msg: '测试拒绝' } }))
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByText('我的快照').click()
    await page.getByText('恢复为新实例').click()
    const form = page.getByRole('dialog', { name: '新建实例' })
    await form.getByText('预设规格', { exact: true }).click()
    await form.getByText('一张显卡', { exact: true }).click()
    await form.getByLabel(/同意借用/).check()
    await expect(form.getByText('已自动选择')).toBeVisible()
    await expect(form).toContainText('公共卡 0 张 · 借用贡献卡 1 张')
    await form.getByPlaceholder(/请输入实例名称/).fill('restore')
    const request = page.waitForRequest('**/api/instance/createInstance')
    await form.getByRole('button', { name: '创建实例' }).click()
    expect((await request).postDataJSON()).toMatchObject({ nodeId: 9, snapshotId: 'saved', allowBorrow: true, borrowToken: 'create-plan' })
  })
})

test.describe('启动和新建共用资源选择', () => {
  test.use({ role: 'member' })
  const options = [
    { index: 1, key: 'external', kind: 'public', state: 'occupied', external: true },
    { index: 4, key: 'four', kind: 'borrow', state: 'available', previous: true }
  ]
  for (const reuse of [true, false]) test(reuse ? '沿用上次配置并明确确认借卡' : '改 CPU 和内存后无卡启动', async ({ page }) => {
    const row = { ID: 7, name: 'taixin', userId: 1, containerId: 'stopped', containerStatus: 'exited',
      spec: { cpuCores: 12, memoryGb: 24, gpuCount: 1, gpuModel: 'L20' } }
    const actions = []
    await page.setViewportSize({ width: 390, height: 844 })
    await page.route('**/api/instance/getInstanceList*', route => ok(route, { list: [row], total: 1 }))
    await page.route('**/api/instance/gpuOptions?instanceId=7', route => ok(route, options))
    await page.route('**/api/instance/switchProgress?ID=7', route => ok(route, null))
    await page.route('**/api/instance/switchSpec*', route => {
      actions.push(route.request().postDataJSON())
      return ok(route, { token: 'checked', running: false, borrowedGPUs: 0,
        target: { cpuCores: 7, memoryGb: 15, gpuCount: 0 } })
    })
    await page.route('**/api/instance/startContainer*', route => {
      actions.push(Object.fromEntries(new URL(route.request().url()).searchParams))
      return ok(route, { borrowedGPUs: 1, borrowToken: 'checked' })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('row', { name: /taixin/ }).getByRole('button', { name: '启动', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '启动 taixin' })
    await expect(dialog.getByRole('button', { name: /GPU 1.*外部占用/ })).toBeDisabled()
    await expect(dialog.getByRole('button', { name: /无卡.*仅使用/ })).toHaveAttribute('aria-pressed', 'true')
    expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await dialog.getByRole('button', { name: '沿用上次配置' }).click()
    await expect(dialog.getByLabel('CPU 核数', { exact: true })).toHaveValue('12')
    await expect(dialog).toContainText('整台实例会立即关机')
    if (reuse) {
      await dialog.getByRole('button', { name: '同意借用并启动' }).click()
      const gpuChoices = JSON.stringify([{ index: 4, key: 'four' }])
      await expect.poll(() => actions).toEqual([
        { ID: '7', gpuChoices, allowBorrow: 'true', preview: 'true' },
        { ID: '7', gpuChoices, allowBorrow: 'true', borrowToken: 'checked' }
      ])
    } else {
      await dialog.getByRole('button', { name: /无卡.*仅使用/ }).click()
      await expect(dialog).not.toContainText('整台实例会立即关机')
      await dialog.getByLabel('CPU 核数', { exact: true }).fill('7')
      await dialog.getByLabel('内存 GiB', { exact: true }).fill('15')
      await dialog.getByRole('button', { name: '无卡启动' }).click()
      const plan = { instanceId: 7, cpuCores: 7, memoryGb: 15, gpus: 0, allowBorrow: false }
      await expect.poll(() => actions).toEqual([
        { ...plan, action: 'preview' }, { ...plan, action: 'confirm', token: 'checked' }
      ])
    }
    await expect(dialog).toBeHidden()
  })

  for (const gpu of [true, false]) test(gpu ? '新建实例指定贡献卡' : '新建实例取消选卡后无卡创建', async ({ page }) => {
    await page.route('**/api/instance/getInstanceDataSource*', route => ok(route, {
      imageId: [{ value: 1, label: 'PyTorch' }], gpuNodes: [{ id: 9, model: 'L20' }], specId: [],
      systemDiskQuota: [{ configured: true, supported: true, limitGiB: 40, remainingGiB: 40 }]
    }))
    await page.route('**/api/workDirectories/list*', route => ok(route, { directories: [] }))
    await page.route('**/api/instance/computeQuota*', route => ok(route, {
      accounts: [{ used: {}, reserved: {}, limit: { gpu: 2 }, available: { gpu: 1 } }]
    }))
    await page.route('**/api/instance/gpuOptions?nodeId=9', route => ok(route, options))
    await page.route('**/api/instance/getAvailableNodes*', route => {
      const borrow = new URL(route.request().url()).searchParams.get('allowBorrow') === 'true'
      return ok(route, [{ id: 9, name: '训练节点', availableGpu: 1, publicGPUs: 0,
        borrowedGPUs: borrow ? 1 : 0, borrowToken: borrow ? 'create-plan' : undefined }])
    })
    await page.route('**/api/instance/createInstance', route => route.fulfill({ json: { code: 7, msg: '测试拒绝' } }))
    await signIn(page)
    await page.getByRole('link', { name: /新建实例/ }).first().click()
    const form = page.getByRole('dialog', { name: '新建实例' })
    await form.getByRole('combobox').first().click()
    await page.getByRole('option', { name: 'PyTorch' }).click()
    await form.getByRole('button', { name: '12 核 / 24 GiB' }).click()
    await form.getByLabel('内存 GiB', { exact: true }).fill('19')
    await form.getByRole('button', { name: /GPU 4/ }).click()
    await expect(form).toContainText('整台实例会立即关机')
    if (!gpu) await form.getByRole('button', { name: /无卡.*仅使用/ }).click()
    await form.getByPlaceholder(/请输入实例名称/).fill('create-test')
    const request = page.waitForRequest('**/api/instance/createInstance')
    await form.getByRole('button', { name: gpu ? '同意借用并创建实例' : '创建实例', exact: true }).click()
    const data = (await request).postDataJSON()
    expect(data).toMatchObject({ nodeId: 9, specMode: 'custom', customCpuCores: 12, customMemoryGb: 19,
      customGpuCount: gpu ? 1 : 0, allowBorrow: gpu })
    if (gpu) expect(data).toMatchObject({ gpuChoices: [{ index: 4, key: 'four' }], borrowToken: 'create-plan' })
    else {
      expect(data).not.toHaveProperty('gpuChoices')
      expect(data).not.toHaveProperty('borrowToken')
    }
  })
})
