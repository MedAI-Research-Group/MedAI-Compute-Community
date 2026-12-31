import { expect, signIn, test } from './fixtures.js'

const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const progressUrl = '**/api/instance/switchProgress?ID=7'
const sample = {
  ID: 7, userId: 1, name: 'liver-seg', containerId: 'run-a', containerStatus: 'running', hasWorkspace: true,
  spec: { cpuCores: 12, memoryGb: 24, gpuCount: 1, gpuModel: 'L20' },
  cpuUsagePercent: 25, memoryUsagePercent: 0, gpuMemoryUsageRate: 48, UpdatedAt: '2026-01-01T08:00:00Z'
}
async function checkCpuOnly(dialog) {
  await dialog.getByRole('button', { name: '4 核 / 8 GiB' }).click()
  await dialog.getByRole('button', { name: /无卡.*仅使用/ }).click()
  await dialog.getByRole('button', { name: '检查资源' }).click()
}

async function enter(page, row = sample, { otherRows = [], limitGiB = 10 } = {}) {
  const list = [row, ...otherRows]
  await page.route('**/api/instance/gpuOptions?instanceId=7', route => ok(route, [
    { index: 1, key: 'one', kind: 'public', state: 'available', current: true }
  ]))
  await page.route(progressUrl, route => ok(route, { stage: 'preflight', entries: 0, totalEntries: 0, scannedBytes: 0 }))
  await page.route('**/api/instance/getInstanceList*', route => ok(route, { list, total: list.length, page: 1, pageSize: 10 }))
  await page.route('**/api/instance/computeQuota*', route => ok(route, { accounts: [{
    ownerId: 1, limit: { gpu: 2 }, used: { gpu: 1 }, reserved: { gpu: 0 }, available: { gpu: 1 }
  }] }))
  await page.route('**/api/instance/storageQuota', route => ok(route, { accounts: [{ ownerId: 1, workspace: { limitGiB } }] }))
  await page.route('**/api/workDirectories/list*', route => ok(route, { directories: [
    { ownerId: 1, instances: [{ id: 7 }], diskBytes: 3 * 1024 ** 3, measuredAt: '2026-01-02T08:00:00Z' }
  ] }))
  await signIn(page)
  await page.goto('/#/layout/instance')
  return page.getByRole('row', { name: /liver-seg/ })
}

test('管理员默认操作本人实例，切换到全部实例后保留运维权限', async ({ page }) => {
  const other = { ...sample, ID: 8, userId: 2, name: 'other-project', userName: 'other', hasPrivateModels: true }
  const scopes = []
  await page.route('**/api/instance/getInstanceList*', route => {
    const params = new URL(route.request().url()).searchParams
    const mine = params.get('mine') === 'true'
    scopes.push([mine, params.get('page')])
    const list = mine ? [sample] : [sample, other]
    return ok(route, { list, total: list.length, page: 1, pageSize: 10 })
  })
  await page.route('**/api/workDirectories/list?mine=true', route => ok(route, { directories: [] }))
  await signIn(page)
  await page.goto('/#/layout/instance')
  const mine = page.getByRole('tab', { name: '我的实例' })
  const all = page.getByRole('tab', { name: '全部实例' })
  const own = page.getByRole('row', { name: /liver-seg/ })
  const foreign = page.getByRole('row', { name: /other-project/ })
  await expect(mine).toHaveAttribute('aria-selected', 'true')
  for (const tab of [mine, all]) {
    const [left, right] = await tab.evaluate(el => {
      const style = getComputedStyle(el)
      return [parseFloat(style.paddingLeft), parseFloat(style.paddingRight)]
    })
    expect(left).toBeGreaterThan(0)
    expect(right).toBe(left)
  }
  await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
  await expect(page.getByRole('button', { name: '实验档案' })).toBeVisible()
  await expect(own).toContainText('L20 × 1')
  await page.keyboard.press('Escape')
  await own.getByRole('button', { name: '连接', exact: true }).first().click()
  const menu = own.getByRole('group', { name: '连接', exact: true })
  await expect(menu.getByRole('button')).toHaveText([
    'SSH连接', 'VS Code', '网页终端', '打开 JupyterLab', '打开 TensorBoard', 'JupyterLab 设置'
  ])
  await expect(menu).toContainText('HTTP 明文连接，仅限可信网络使用')
  await page.keyboard.press('Escape')
  await own.getByRole('button', { name: '更多操作', exact: true }).first().click()
  for (const name of ['训练', '定时关机']) {
    await expect(own.getByRole('button', { name, exact: true })).toBeVisible()
  }
  await expect(foreign).toHaveCount(0)
  await all.click()
  await expect(page.getByText('创建用户', { exact: true })).toBeVisible()
  await expect(foreign.getByRole('button', { name: '停止' })).toBeEnabled()
  await expect(foreign.getByRole('button', { name: /训练|JupyterLab|TensorBoard|定时关机|SSH连接|终端|日志/ })).toHaveCount(0)
  await foreign.locator('.el-checkbox').click()
  const batch = page.locator('.gva-btn-list').getByRole('button', { name: '删除' })
  await expect(batch).toBeEnabled()
  await mine.click()
  await own.getByRole('button', { name: '更多操作', exact: true }).first().click()
  await expect(own.getByRole('button', { name: '训练', exact: true })).toBeVisible()
  await expect(batch).toHaveCount(0)
  await expect(foreign).toHaveCount(0)
  expect(scopes).toEqual([[true, '1'], [false, '1'], [true, '1']])
})

test('只改内存时保留原卡，修改配置会释放预留', async ({ page }) => {
  const actions = []
  await page.route('**/api/instance/training?ID=7', route => ok(route, []))
  await page.route('**/api/instance/switchSpec?ID=7', route => {
    actions.push(route.request().postDataJSON())
    return ok(route, { token: 'memory-hold', expires: new Date(Date.now() + 60000), running: true,
      publicGPUs: 1, borrowedGPUs: 0, delta: { cpu: 0, memoryGiB: 6, gpu: 0 } })
  })
  const card = await enter(page)
  await card.getByRole('button', { name: '切换规格' }).click()
  const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
  const current = dialog.getByRole('button', { name: /GPU 1.*当前使用/ })
  await expect(current).toHaveAttribute('aria-pressed', 'true')
  const check = dialog.getByRole('button', { name: '检查资源' })
  await expect(check).toBeDisabled()
  await dialog.getByLabel('内存 GiB', { exact: true }).fill('30')
  await check.click()
  await expect(dialog).toContainText('12 核 · 30 GiB · GPU 1')
  await dialog.getByRole('button', { name: '修改配置' }).click()
  await expect(current).toHaveAttribute('aria-pressed', 'true')
  await expect(dialog.getByLabel('内存 GiB', { exact: true })).toHaveValue('30')
  const plan = { instanceId: 7, switchRunning: true, cpuCores: 12, memoryGb: 30,
    gpus: 1, gpuChoices: [{ index: 1, key: 'one' }], allowBorrow: false }
  await expect.poll(() => actions).toEqual([{ action: 'preview', ...plan }, { action: 'cancel', token: 'memory-hold', ...plan }])
})

test('administrator must acknowledge the exact busy preview before interrupting processes', async ({ page }) => {
  await page.route('**/api/instance/training?ID=7', route => ok(route, []))
  const requests = []
  await page.route('**/api/instance/switchSpec?ID=7', route => {
    requests.push(route.request().postDataJSON())
    return ok(route, { token: 'busy-hold', expires: new Date(Date.now() + 60000), running: true,
      forceRequired: true, processes: [{ name: 'python3', count: 2 }], idleShells: 5,
      terminals: 2, sshSessions: 1, delta: { cpu: -8, memoryGiB: -16, gpu: -1 } })
  })
  const card = await enter(page)
  const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
  for (const cancel of [true, false]) {
    await card.getByRole('button', { name: '切换规格' }).click()
    await checkCpuOnly(dialog)
    await expect(dialog).toContainText('python3 × 2')
    await expect(dialog).toContainText('5 个空闲终端')
    const force = dialog.getByRole('button', { name: '强制切换并开机' })
    await expect(force).toBeDisabled()
    await dialog.getByText('我已核对进程，确认可以中断任务').click()
    await expect(dialog.getByRole('checkbox', { name: /确认可以中断任务/ })).toBeChecked()
    await expect(force).toBeEnabled()
    if (cancel) await dialog.getByRole('button', { name: '取消' }).click()
    else await force.click()
    await expect(dialog).toBeHidden()
  }
  expect(requests.map(({ action, force }) => [action, force])).toEqual([
    ['preview', undefined], ['cancel', undefined], ['preview', undefined], ['confirm', true]
  ])
  expect(requests.at(-1).token).toBe('busy-hold')
})

for (const rollback of [false, true]) test(
  rollback ? 'switch rollback restores resource checks and stops polling' : 'switch progress recovers from a missed poll and stops on success',
  async ({ page }) => {
    await page.clock.install()
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    const preview = { token: 'migration-7', running: true, expires: new Date(Date.now() + 60000),
      delta: { cpu: -8, memoryGiB: -16, gpu: -1 } }
    const confirmation = Promise.withResolvers()
    await page.route('**/api/instance/switchSpec?ID=7', async route => {
      const request = route.request()
      expect(request.method()).toBe('POST')
      const body = request.postDataJSON()
      if (body.action === 'preview') return ok(route, preview)
      expect(body).toMatchObject({ action: 'confirm', token: preview.token })
      await confirmation.promise
      return rollback ? route.fulfill({ json: { code: 7, msg: '切换失败，已恢复原实例' } }) : ok(route, {})
    })
    const card = await enter(page)
    let polls = 0
    let stage = rollback ? 'rollback' : 'preflight'
    await page.route(progressUrl, route => {
      const request = route.request()
      expect(request.method()).toBe('GET')
      expect(request.headers()['x-switch-token']).toBe(preview.token)
      polls++
      if (stage === 'preflight' && polls > 1) return route.abort()
      return ok(route, { stage, entries: 37, totalEntries: 100, scannedBytes: 2 * 1024 ** 3 })
    })
    await card.getByRole('button', { name: '切换规格' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    const progress = dialog.getByRole('region', { name: '迁移进度' })
    await checkCpuOnly(dialog)
    try {
      await dialog.getByRole('button', { name: '已保存，确认切换' }).click()
      await expect(progress).toContainText(rollback ? '回滚' : '系统盘预检')
      if (!rollback) {
        await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 1500))
        await expect(progress).toContainText('正在重试')
        await expect(progress).toContainText(/已用 0 分 [1-9]\d* 秒/)
        for (const [next, label] of [['copying', '迁移系统盘'], ['verifying', '校验系统盘'], ['starting', '启动新实例']]) {
          stage = next
          await page.clock.fastForward(1200)
          await expect(progress).toContainText(label)
          if (next === 'copying') {
            await expect(progress).not.toContainText('正在重试')
            await expect(progress).toContainText(/37.*100/)
            await expect(progress).toContainText('2 GiB')
          }
        }
        await page.clock.resume()
      }
    } finally {
      confirmation.resolve()
    }
    if (rollback) {
      await expect(dialog).toContainText('切换失败，已恢复原实例')
      await expect(dialog.getByRole('button', { name: '检查资源' })).toBeEnabled()
      await expect(progress).toBeHidden()
      await dialog.getByRole('button', { name: '取消' }).click()
    }
    await expect(dialog).toBeHidden()
    const completed = polls
    await page.clock.runFor(3000)
    expect(polls).toBe(completed)
  }
)

test.describe('training protection', () => {
  test.use({ role: 'member' })
  test('member sees blockers without a force option', async ({ page }) => {
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    await page.route('**/api/instance/switchSpec?ID=7', route => route.fulfill({ json: {
      code: 7, msg: '请先保存检查点', data: { idleShells: 1, processes: [{ name: 'python3', count: 1 }] }
    } }))
    const card = await enter(page)
    await card.getByRole('button', { name: '切换规格' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    await checkCpuOnly(dialog)
    await expect(dialog).toContainText('python3 × 1')
    await expect(dialog.getByRole('button', { name: /强制|确认切换/ })).toHaveCount(0)
  })
  test('identifies unfinished training before a blocked switch', async ({ page }) => {
    await page.route('**/api/instance/training?ID=7', route => ok(route, [
      { id: 81, status: 'running' }, { id: 73, status: 'success', finishedAt: '2026-01-01T08:00:00Z' }
    ]))
    await page.route('**/api/instance/switchSpec?ID=7', route => route.fulfill({ json: { code: 7, msg: '发现运行任务或无法核实活动' } }))
    const card = await enter(page)
    await card.getByRole('button', { name: '切换规格' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    await expect(dialog).toContainText('训练 #81')
    await expect(dialog).not.toContainText('训练 #73')
    await checkCpuOnly(dialog)
    await expect(dialog).toContainText('发现运行任务')
    await expect(dialog.getByRole('button', { name: /确认切换/ })).toHaveCount(0)
  })
})

for (const width of [1440, 390]) test.describe('workbench ' + width, () => {
  test.use({ role: 'member', viewport: { width, height: 844 }, isMobile: width === 390 })
  test('忽略旧列表偏好，始终以卡片展示并支持按状态筛选', async ({ page }) => {
    await page.addInitScript(() => {
      localStorage.setItem('medai-environment-layout', 'list')
    })
    const other = { ...sample, ID: 8, name: 'lung-seg', containerStatus: 'exited' }
    const card = await enter(page, sample, { otherRows: [other] })
    const layout = page.getByRole('group', { name: '实例布局' })
    const rows = page.getByRole('table', { name: '开发环境' }).getByRole('row')
    await expect(rows).toHaveCount(2)
    await expect(card.locator('.track')).toHaveCount(4)
    await expect(rows.getByRole('button', { name: '切换规格' })).toHaveCount(2)
    await expect(layout).toHaveCount(0)
    await card.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await expect(card.getByRole('button', { name: '释放显卡' })).toHaveCount(0)
    await page.getByRole('button', { name: '资源与工具' }).click()
    await expect(page.getByRole('button', { name: '批量选择' })).toHaveCount(0)
    await page.getByRole('button', { name: '筛选', exact: true }).click()
    await expect(page.getByPlaceholder('搜索实例名称')).toBeVisible()
    await expect(page.getByPlaceholder('搜索容器 ID')).toHaveCount(0)
    await expect(page.locator('.gva-search-box').getByRole('button', { name: '展开' })).toHaveCount(0)
    if (width === 1440) {
      const stopped = rows.filter({ hasText: 'lung-seg' })
      await expect(stopped).toContainText('启动后可使用网页终端')
      const start = await stopped.getByRole('button', { name: '启动', exact: true }).boundingBox()
      const connect = await card.getByRole('button', { name: '连接', exact: true }).boundingBox()
      expect(Math.abs(start.y - connect.y)).toBeLessThan(1)
    }
    await expect(card.getByRole('button', { name: '切换规格' })).toBeEnabled()
    await page.getByRole('button', { name: '已停机 1' }).click()
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText('lung-seg')
    await page.getByRole('button', { name: '全部 2' }).click()
    await expect(rows).toHaveCount(2)
    await page.reload()
    await expect(layout).toHaveCount(0)
    await expect(rows).toHaveCount(2)
    await expect(card.locator('.track')).toHaveCount(4)
  })
  test('未配置目录配额时只显示实测用量', async ({ page }) => {
    const card = await enter(page, sample, { limitGiB: null })
    const disk = card.locator('.metric').filter({ hasText: '工作目录' })
    await expect(disk).toContainText('3.0 GB')
    await expect(disk).not.toContainText('%')
    await expect(disk.locator('.track i')).toHaveCount(0)
  })
  test('stopped instance keeps file and training access and explains how to recover', async ({ page }) => {
    const row = { ...sample, containerStatus: 'exited' }
    await page.route('**/api/instance/findInstance?ID=7', route => ok(route, row))
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    await page.route('**/api/instance/training?ID=7&preview=1', route => ok(route, { blocked: '请先启动本人单卡实例' }))
    const card = await enter(page, row)
    await expect(card).toContainText('启动后可使用网页终端')
    await expect(card).not.toContainText('25%')
    await expect(card.getByRole('button', { name: '文件' })).toBeEnabled()
    await card.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await card.getByRole('button', { name: '查看' }).click()
    const drawer = page.getByRole('dialog', { name: '查看' })
    await expect(drawer).toContainText('3.0 GB')
    await drawer.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await drawer.getByRole('button', { name: '训练日志' }).click()
    await expect(page.getByText('暂无训练记录')).toBeVisible()
    await expect(page.getByText('请先启动本人单卡实例')).toBeVisible()
    await expect(page.getByRole('button', { name: '提交训练' })).toHaveCount(0)
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
    await expect(drawer).toBeHidden()
  })
  test('separates live samples, persistent disk and account capacity', async ({ page }) => {
    const card = await enter(page)
    await expect(page.getByRole('heading', { name: '开发环境' })).toBeVisible()
    for (const text of ['运行中', '12 核', '25%', '24 GiB', '0%', 'L20 × 1', '48%', '3.0 GB']) {
      await expect(card).toContainText(text)
    }
    await expect(card.locator('.track i').last()).toHaveAttribute('style', /width: 30%/)
    await expect(card).toContainText('30%')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: '账号总额度' }).click()
    await expect(page.getByRole('region', { name: '账号总额度' })).toContainText(/GPU 张数.*上限 2.*已用 1.*可用 1/)
    expect(await card.evaluate(el => el.getBoundingClientRect().right)).toBeLessThanOrEqual(width)
  })
  test('review sessions, cancel, then release and request two GPUs for the same instance', async ({ page }) => {
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    const row = { ...sample }
    const actions = []
    await page.route('**/api/instance/gpuGrant', route => ok(route, { actor: 1, targets: [{ id: 7, name: row.name }], rows: [] }))
    await page.route('**/api/instance/switchSpec?ID=7', route => {
      const body = route.request().postDataJSON()
      actions.push([body.action, body.gpus, body.token])
      if (body.action === 'confirm') row.spec = { cpuCores: 4, memoryGb: 8, gpuCount: 0 }
      return ok(route, { token: 'hold', expires: new Date(Date.now() + 60000), running: true,
        terminals: 2, sshSessions: 1, delta: { cpu: -8, memoryGiB: -16, gpu: -1 } })
    })
    const card = await enter(page, row)
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    for (const action of ['取消', '已保存，确认切换']) {
      await card.getByRole('button', { name: '切换规格' }).click()
      await checkCpuOnly(dialog)
      await expect(dialog).toContainText('网页终端 2')
      await expect(dialog).toContainText('SSH 会话 1')
      await expect(dialog).toContainText('工作目录')
      await dialog.getByRole('button', { name: action }).click()
      await expect(dialog).toBeHidden()
    }
    await expect(card).toContainText('无卡开发')
    await expect(card).toContainText('3.0 GB')
    expect(actions).toEqual([['preview', 0, undefined], ['cancel', 0, 'hold'], ['preview', 0, undefined], ['confirm', 0, 'hold']])
    await card.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await card.getByRole('button', { name: '申请双卡' }).click()
    await expect(page.getByLabel('申请实例')).toHaveValue('7')
  })
})

for (const role of ['member', 'legacy']) test.describe(role + ' access', () => {
  test.use({ role })
  for (const width of [1440, 390]) test('read-only boundaries at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const card = await enter(page, { ...sample, userId: role === 'member' ? 2 : 1 })
    await expect(page.getByRole('tab', { name: '全部实例' })).toHaveCount(0)
    await expect(card).toContainText(role === 'member' ? '非本人实例' : '历史账号只读')
    await expect(card.getByRole('button', { name: /终端|SSH|VS Code|训练|显卡|双卡|定时|启动|切换/ })).toHaveCount(0)
    await expect(card.getByRole('button', { name: '文件' })).toHaveCount(role === 'member' ? 0 : 1)
  })
})
