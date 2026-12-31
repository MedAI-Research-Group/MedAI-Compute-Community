import { expect, signIn, test } from './fixtures.js'

async function open(page, admin = false, extra = {}) {
  const posts = []
  const data = {
    accounts: admin ? [{ ownerId: 2, username: 'teacher', grantEligible: true }, { ownerId: 9, username: 'learner', grantEligible: true }] : [],
    actor: 1, admin, targets: [{ id: 7, name: '实验' }], rows: [],
    defaults: admin ? {
      current: { gpu: 0, cpu: 16, memoryGiB: 32, instances: 5, running: 2 },
      proposed: { gpu: 1, cpu: 12, memoryGiB: 24, instances: 5, running: 2 },
      overrides: [{ ownerId: 9, gpu: 0 }], version: 'test', existing: [], add: []
    } : undefined,
    ...extra
  }
  await page.route('**/api/instance/gpuGrant', route => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON()
      posts.push(body)
      if (body.action === 'grantReviewer') data.reviewers = [{ teacherId: body.teacherId, memberId: body.memberId }]
      if (body.action === 'revokeReviewer') data.reviewers = []
      if (body.action === 'submit') data.rows.push({ ...body, ownerId: 1, id: 4, status: 'pending' })
      if (body.action === 'withdraw') data.rows[0].status = 'withdrawn'
    }
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
  await page.getByRole('button', { name: '多卡额度' }).click()
  return { drawer: page.getByRole('dialog', { name: '多卡额度' }), posts }
}

test.describe('多卡审批', () => {
  test.use({ role: 'member' })
  test('教师可查看授权成员的用量和资源影响，仅可审批他人', async ({ page }) => {
    const row = { name: '实验', status: 'pending', gpu: 2, startsAt: new Date(), endsAt: new Date(Date.now() + 3600000) }
    const { drawer, posts } = await open(page, false, {
      rows: [{ ...row, id: 5, ownerId: 1 }, { ...row, id: 6, ownerId: 9 }],
      accounts: [{ ownerId: 9, username: '研究员', used: {}, reserved: {}, available: { gpu: 1 } }],
      hours: { 9: 3.5 }
    })
    await expect(drawer).toContainText('研究员 · 近 30 天 3.50 卡时')
    await expect(drawer).toContainText('缺口 1')
    await expect(drawer.getByText('教师审批权限')).toHaveCount(0)
    await expect(drawer.getByLabel('审批理由')).toHaveCount(1)
    await drawer.getByLabel('审批理由').fill('资源充足')
    await drawer.getByRole('button', { name: '批准', exact: true }).click()
    await expect.poll(() => posts[0]).toEqual({ action: 'approve', id: 6, reason: '资源充足' })
  })
  test('成员申请换配并撤回', async ({ page }) => {
    const { drawer, posts } = await open(page)
    await drawer.getByLabel('申请实例').selectOption('7')
    await drawer.getByLabel('实验用途').fill('训练')
    await drawer.getByRole('button', { name: '提交申请' }).click()
    await expect(drawer).toContainText('待审批')
    expect(posts[0]).toMatchObject({ instanceId: 7, gpu: 2, cpu: 24, memoryGiB: 48, purpose: '训练' })
    await expect(drawer.getByText('批准', { exact: true })).toHaveCount(0)
    await drawer.getByRole('button', { name: '撤回' }).click()
    await expect(drawer).toContainText('已撤回')
  })
})

test.describe('额度配置', () => {
  test.use({ role: 'admin' })
  test('管理员按成员授予及收回审批权', async ({ page }) => {
    const { drawer, posts } = await open(page, true)
    await drawer.getByText('教师审批权限').click()
    await drawer.getByRole('combobox', { name: '教师账号' }).fill('teacher')
    await page.getByRole('option', { name: /teacher/ }).click()
    const grant = drawer.getByRole('button', { name: '授予审批权' })
    await expect(grant).toBeDisabled()
    await drawer.getByRole('combobox', { name: '成员账号' }).fill('learner')
    await page.getByRole('option', { name: /learner/ }).click()
    await grant.click()
    await drawer.getByRole('button', { name: '收回审批权' }).click()
    await expect.poll(() => posts).toEqual([
      { action: 'grantReviewer', teacherId: 2, memberId: 9 },
      { action: 'revokeReviewer', teacherId: 2, memberId: 9 }
    ])
  })
  test('管理员预览保留零卡覆盖，确认后才生效', async ({ page }) => {
    const { drawer, posts } = await open(page, true)
    await drawer.getByText('预览默认配置').click()
    await expect(drawer).toContainText('#9 · GPU 禁用')
    expect(posts).toHaveLength(0)
    await drawer.getByRole('button', { name: '启用以上配置' }).click()
    await page.getByRole('button', { name: '确认启用' }).click()
    await expect.poll(() => posts.length).toBe(1)
    expect(posts[0]).toEqual({ action: 'defaults', preview: 'test', workspaceGiB: 500 })
  })
})
