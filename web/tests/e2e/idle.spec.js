import { expect, signIn, test } from './fixtures.js'

const instance = { instanceId: 7, name: '实验环境', ownerId: 1, round: 'round1', reason: '持续低使用率', sessions: 0,
  history: [{ at: '2026-01-01T12:00:00Z', cpu: 0.1, gpuState: 'none' }, { at: '2026-01-01T12:00:30Z', cpu: null, gpuState: 'missing' }] }

test.describe('member idle notice', () => {
  test.use({ role: 'member', viewport: { width: 390, height: 844 } })
  test('returns GPU without requesting a whole-instance stop', async ({ page }) => {
    let choice
    await page.route('**/api/instance/idle*', route => {
      if (route.request().method() === 'POST') {
        choice = route.request().postDataJSON()
        return route.fulfill({ json: { code: 0, data: { status: 'released', reason: '已切回无卡' } } })
      }
      return route.fulfill({ json: { code: 0, data: { instances: choice ? [] : [{ ...instance, hasGPU: true, release: true, stopAt: '2026-01-01T12:00:00Z' }] } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await expect(page.getByText(/预计复核并归还 GPU/)).toBeVisible()
    await page.getByRole('button', { name: '归还 GPU，切回无卡' }).click()
    await page.getByRole('button', { name: '确认释放' }).click()
    await expect.poll(() => choice).toEqual({ round: 'round1', action: 'release' })
  })

  test('confirms a specific reminder', async ({ page }) => {
    let confirmation
    await page.route('**/api/instance/idle*', route => {
      if (route.request().method() === 'POST') confirmation = route.request().postDataJSON()
      return route.fulfill({ json: { code: 0, data: { instances: confirmation ? [] : [instance] } } })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await expect(page.getByText(/仅提醒/)).toBeVisible()
    await page.getByRole('button', { name: '继续使用' }).click()
    await expect(page.getByText(/持续低使用率/)).toHaveCount(0)
    expect(confirmation).toEqual({ round: 'round1' })
  })
})

test('admin explicitly enables automatic stops and reviews a selected round', async ({ page }) => {
  let policy = { windowMinutes: 1, idleMinutes: 1, graceMinutes: 1, exemptIds: [], autoStop: false }
  let batch
  await page.route('**/api/instance/idle*', route => {
    if (route.request().method() === 'PUT') policy = route.request().postDataJSON()
    if (route.request().method() === 'POST') {
      batch = route.request().postDataJSON()
      return route.fulfill({ json: { code: 0, data: [{ instanceId: 7, status: 'skipped', reason: '发现训练任务' }] } })
    }
    return route.fulfill({ json: { code: 0, data: { instances: [instance], policy } } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('tab', { name: '全部实例' }).click()
  await page.getByRole('button', { name: '使用历史与闲置提醒' }).click()
  await page.getByText('提醒期满自动停机').click()
  await page.getByRole('button', { name: '保存策略' }).click()
  await expect.poll(() => policy.autoStop).toBe(true)
  await expect(page.getByRole('checkbox', { name: '选择停机候选' })).toBeEnabled()
  await page.getByText('选择停机候选', { exact: true }).click()
  await page.getByRole('button', { name: /复核并停止/ }).click()
  await page.getByRole('button', { name: '确认停机' }).click()
  await expect(page.getByText(/跳过.*发现训练任务/)).toBeVisible()
  expect(batch).toEqual([{ instanceId: 7, round: 'round1' }])
})

test('admin reviews history and exempts instance', async ({ page }) => {
  let policy = { windowMinutes: 60, idleMinutes: 1440, graceMinutes: 120, exemptIds: [] }
  await page.route('**/api/instance/idle*', route => {
    if (route.request().method() === 'PUT') policy = route.request().postDataJSON()
    return route.fulfill({ json: { code: 0, data: { instances: [instance], policy } } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('tab', { name: '全部实例' }).click()
  await page.getByRole('button', { name: '使用历史与闲置提醒' }).click()
  await page.getByText('查看采样').click()
  await expect(page.getByText('无设备')).toBeVisible()
  await expect(page.getByText('缺样', { exact: true }).first()).toBeVisible()
  await page.getByText('豁免此实例').click()
  await page.getByRole('button', { name: '保存策略' }).click()
  await expect.poll(() => policy.exemptIds).toEqual([7])
})
