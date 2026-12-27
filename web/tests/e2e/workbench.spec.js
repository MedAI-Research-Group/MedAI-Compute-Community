import { expect, signIn, test } from './fixtures.js'

const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const sample = {
  ID: 7, userId: 1, name: 'liver-seg', containerId: 'run-a', containerStatus: 'running', hasWorkspace: true,
  spec: { cpuCores: 12, memoryGb: 24, gpuCount: 1, gpuModel: 'L20' },
  cpuUsagePercent: 25, memoryUsagePercent: 0, gpuMemoryUsageRate: 48, UpdatedAt: '2026-01-01T08:00:00Z'
}
async function enter(page, row = sample) {
  await page.route('**/api/instance/getInstanceList*', route => ok(route, { list: [row], total: 1, page: 1, pageSize: 10 }))
  await page.route('**/api/instance/computeQuota*', route => ok(route, { accounts: [{
    ownerId: 1, limit: { gpu: 2 }, used: { gpu: 1 }, reserved: { gpu: 0 }, available: { gpu: 1 }
  }] }))
  await page.route('**/api/workDirectories/list*', route => ok(route, { directories: [
    { ownerId: 1, instances: [{ id: 7 }], diskBytes: 3 * 1024 ** 3, measuredAt: '2026-01-02T08:00:00Z' }
  ] }))
  await signIn(page)
  await page.goto('/#/layout/instance')
  return page.getByRole('row', { name: /liver-seg/ })
}

test('administrator must acknowledge the exact busy preview before interrupting processes', async ({ page }) => {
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
    await dialog.getByRole('button', { name: '检查资源' }).click()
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

test.describe('training protection', () => {
  test.use({ role: 'member' })
  test('member sees blockers without a force option', async ({ page }) => {
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    await page.route('**/api/instance/switchSpec?ID=7', route => route.fulfill({ json: {
      code: 7, msg: '请先保存检查点', data: { idleShells: 1, processes: [{ name: 'python3', count: 1 }] }
    } }))
    const card = await enter(page)
    await card.getByRole('button', { name: '释放显卡' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    await dialog.getByRole('button', { name: '检查资源' }).click()
    await expect(dialog).toContainText('python3 × 1')
    await expect(dialog.getByRole('button', { name: /强制|确认切换/ })).toHaveCount(0)
  })
  test('identifies unfinished training before a blocked switch', async ({ page }) => {
    await page.route('**/api/instance/training?ID=7', route => ok(route, [
      { id: 81, status: 'running' }, { id: 73, status: 'success', finishedAt: '2026-01-01T08:00:00Z' }
    ]))
    await page.route('**/api/instance/switchSpec?ID=7', route => route.fulfill({ json: { code: 7, msg: '发现运行任务或无法核实活动' } }))
    const card = await enter(page)
    await card.getByRole('button', { name: '释放显卡' }).click()
    const dialog = page.getByRole('dialog', { name: '切换规格并开机' })
    await expect(dialog).toContainText('训练 #81')
    await expect(dialog).not.toContainText('训练 #73')
    await dialog.getByRole('button', { name: '检查资源' }).click()
    await expect(dialog).toContainText('发现运行任务')
    await expect(dialog.getByRole('button', { name: /确认切换/ })).toHaveCount(0)
  })
})

for (const width of [1440, 390]) test.describe('workbench ' + width, () => {
  test.use({ role: 'member', viewport: { width, height: 844 }, isMobile: width === 390 })
  test('stopped instance keeps file and training access and explains how to recover', async ({ page }) => {
    const row = { ...sample, containerStatus: 'exited' }
    await page.route('**/api/instance/findInstance?ID=7', route => ok(route, row))
    await page.route('**/api/instance/training?ID=7', route => ok(route, []))
    await page.route('**/api/instance/training?ID=7&preview=1', route => ok(route, { blocked: '请先启动本人单卡实例' }))
    const card = await enter(page, row)
    await expect(card).toContainText('启动后可使用网页终端')
    await expect(card).not.toContainText('25%')
    await expect(card.getByRole('button', { name: '文件' })).toBeEnabled()
    await card.getByRole('button', { name: '查看' }).click()
    const drawer = page.getByRole('dialog', { name: '查看' })
    await expect(drawer).toContainText('3.0 GB')
    await drawer.getByRole('button', { name: '训练日志' }).click()
    await expect(page.getByText('尚未登记训练')).toBeVisible()
    await expect(page.getByText('请先启动本人单卡实例')).toBeVisible()
    await expect(page.getByRole('button', { name: '提交训练' })).toHaveCount(0)
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
    await expect(drawer).toBeHidden()
  })
  test('separates live samples, persistent disk and account capacity', async ({ page }) => {
    const card = await enter(page)
    await expect(page.getByRole('heading', { name: '我的开发环境' })).toBeVisible()
    for (const text of ['运行中', '12 核', '25%', '24 GiB', '0%', 'L20 × 1', '48%', '3.0 GB', '2026/1/2']) {
      await expect(card).toContainText(text)
    }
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
      await card.getByRole('button', { name: '释放显卡' }).click()
      await dialog.getByRole('button', { name: '检查资源' }).click()
      await expect(dialog).toContainText('网页终端 2')
      await expect(dialog).toContainText('SSH 会话 1')
      await expect(dialog).toContainText('工作目录')
      await dialog.getByRole('button', { name: action }).click()
      await expect(dialog).toBeHidden()
    }
    await expect(card).toContainText('无卡开发')
    await expect(card).toContainText('3.0 GB')
    expect(actions).toEqual([['preview', 0, undefined], ['cancel', 0, 'hold'], ['preview', 0, undefined], ['confirm', 0, 'hold']])
    await card.getByRole('button', { name: '申请双卡' }).click()
    await expect(page.getByLabel('申请实例')).toHaveValue('7')
  })
})

for (const role of ['member', 'legacy']) test.describe(role + ' access', () => {
  test.use({ role })
  for (const width of [1440, 390]) test('read-only boundaries at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const card = await enter(page, { ...sample, userId: role === 'member' ? 2 : 1 })
    await expect(card).toContainText(role === 'member' ? '非本人实例' : '历史账号只读')
    await expect(card.getByRole('button', { name: /终端|SSH|VS Code|训练|显卡|双卡|定时|启动|切换/ })).toHaveCount(0)
    await expect(card.getByRole('button', { name: '文件' })).toHaveCount(role === 'member' ? 0 : 1)
  })
})
