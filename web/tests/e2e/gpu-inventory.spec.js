import { expect, signIn, test } from './fixtures.js'

test('管理员可同时核对占用、逐卡验证与到期时间', async ({ page }) => {
  const card = {
    nextCheckAt: '2026-01-02T10:30:00Z', consecutiveFailures: 2, probeFailure: '探针超时',
    index: 1, uuid: 'GPU-12345678-aaaa-aaaa-aaaa-123456789abc', state: 'allocated', reason: '实例运行中',
    verification: 'expired', proof: { passedAt: '2026-01-01T10:00:00Z', expiresAt: '2026-01-02T10:00:00Z',
      generation: 'generation-B', driver: '580.1', runtime: '1.2.3', policy: 'v1', image: 'sha256:' + 'a'.repeat(64) }
  }
  await page.route('**/api/instance/gpuInventory', route => route.fulfill({ json: {
    code: 0, data: [{ id: 1, name: 'L20', available: 1, count: 2, cards: [card] }]
  } }))
  await signIn(page)
  await page.goto('/#/layout/computeNode')
  await page.getByRole('button', { name: 'GPU 核验' }).click()
  const drawer = page.getByRole('dialog', { name: '本地 GPU 核验' })
  await expect(drawer).toContainText('可分配 1 / 2 张')
  await expect(drawer).toContainText('已分配')
  await expect(drawer).toContainText('已过期')
  await expect(drawer).toContainText(card.proof.passedAt)
  await expect(drawer).toContainText(card.proof.expiresAt)
  await expect(drawer).toContainText('下次检查 ' + card.nextCheckAt)
  await expect(drawer).toContainText('连续失败 2 次')
  await expect(drawer).toContainText('探针超时')
  await expect(drawer).toContainText('generation-B')
})

test.describe('成员', () => {
  test.use({ role: 'member' })
  test('可区分局部过期和节点暂停', async ({ page }) => {
    const capacity = { available: 1, states: ['已过期'], paused: false }
    await page.route('**/api/instance/gpuQueue', route => route.fulfill({ json: {
      code: 0, data: { requests: [], capacity }
    } }))
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: 'GPU 排队与预约' }).click()
    const drawer = page.getByRole('dialog', { name: 'GPU 排队与预约' })
    await expect(drawer).toContainText('可分配 1 张')
    await expect(drawer).toContainText('已过期')
    Object.assign(capacity, { available: 0, states: [], paused: true })
    await drawer.getByRole('button', { name: /刷新/ }).click()
    await expect(drawer).toContainText('节点暂停新增 GPU 分配')
    await expect(drawer).toContainText('联系管理员')
  })
})

test('手动隔离后需复验并确认解除', async ({ page }) => {
  const card = { index: 1, uuid: 'GPU-12345678-aaaa-aaaa-aaaa-123456789abc', state: 'available', verification: 'passed' }
  const actions = []
  await page.route('**/api/instance/gpuInventory', route => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON()
      actions.push(body)
      if (body.action === 'isolate') Object.assign(card, { state: 'isolated', isolated: true, isolationReason: body.reason })
      if (body.action === 'verify') card.canRelease = true
      if (body.action === 'release') Object.assign(card, { state: 'available', isolated: false, isolationReason: '' })
      return route.fulfill({ json: { code: 0 } })
    }
    return route.fulfill({ json: { code: 0, data: [{ id: 2, count: 1, name: '测试节点', available: Number(!card.isolated), cards: [card] }] } })
  })
  await signIn(page)
  await page.goto('/#/layout/computeNode')
  await page.getByRole('button', { name: 'GPU 核验' }).click()
  const drawer = page.getByRole('dialog', { name: '本地 GPU 核验' })
  for (const label of ['隔离设备', '单卡复验', '解除隔离']) {
    await drawer.getByRole('button', { name: label }).click()
    const prompt = page.getByRole('dialog', { name: label, exact: true })
    await prompt.getByRole('textbox').fill('维修核对')
    await prompt.getByRole('button', { name: '确认', exact: true }).click()
    if (label === '隔离设备') {
      await expect(drawer).toContainText('维修核对')
      await expect(drawer.getByRole('button', { name: '解除隔离' })).toBeDisabled()
    }
  }
  await expect(drawer).toContainText('可分配 1 / 1 张')
  expect(actions.map(a => a.action)).toEqual(['isolate', 'verify', 'release'])
  expect(actions[2]).toMatchObject({ nodeId: 2, uuid: card.uuid, confirm: true, reason: '维修核对' })
})
