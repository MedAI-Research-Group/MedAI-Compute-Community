import { expect, signIn, test } from './fixtures.js'

test('资源审批汇总三类待办，卡片可直接审批指定数据集，处理后更新数量', async ({ page }) => {
  const reply = (route, data) => route.fulfill({ json: { code: 0, data } })
  const common = { id: 19, owner: 'member1', status: 'pending', submitted: '2026-01-02T00:00:00Z' }
  const items = [
    { ...common, kind: 'dataset', resourceId: 8, name: '影像样本', version: 'v1' },
    { ...common, kind: 'model', resourceId: 9, name: '分割模型', version: 'v2' },
    { ...common, kind: 'transfer', name: '上传标注' }
  ]
  const dataset = { id: 8, name: '影像样本', otherOwner: true, ownerLabel: 'member1', versions: [{ id: 11, number: 1 }] }
  const review = { ...items[0], datasetId: 8, versionId: 11, number: 1 }
  await page.route('**/api/instance/resourceApprovals', route => reply(route, items))
  await page.route('**/api/instance/datasetLibrary?visibility=private', route => reply(route, { datasets: [dataset] }))
  await page.route('**/api/instance/datasetLibrary?visibility=public', route => reply(route, { datasets: [], reviews: [review] }))
  await page.route('**/api/models/reviews', route => reply(route, [items.find(item => item.kind === 'model'),
    { ...common, id: 29, name: '其他模型', version: 'v3' }]))
  await page.route('**/api/instance/transfers*', route => {
    const job = { ...common, kind: 'dataset', state: 'pending', name: '上传标注', version: '1', source: 'local' }
    return reply(route, new URL(route.request().url()).searchParams.has('id') ? job : { jobs: [job] })
  })
  let decision
  await page.route('**/api/instance/datasetReview', route => {
    decision = route.request().postDataJSON()
    items.shift()
    review.status = 'publishing'
    return reply(route, review)
  })
  await signIn(page)
  await expect(page.getByRole('button', { name: '去审批 影像样本' })).toBeVisible()
  await page.getByRole('link', { name: '待办中心' }).click()
  await expect(page.getByRole('button', { name: /待我审批/ })).toContainText('3')
  await page.getByRole('button', { name: '去审批 影像样本' }).click()
  const approval = page.getByRole('dialog', { name: '公开审核' })
  await expect(approval).toContainText('影像样本')
  await page.keyboard.press('Escape')
  await expect(approval).toBeHidden()
  await page.getByRole('link', { name: '资源库' }).click()
  const inbox = page.getByRole('button', { name: /资源审批/ })
  await expect(inbox).toContainText('3')
  await page.getByRole('button', { name: '审批公开 v1' }).click()
  const dialog = page.getByRole('dialog', { name: '公开审核' })
  await expect(dialog).toContainText('影像样本 v1')
  await dialog.getByRole('button', { name: '批准并发布' }).click()
  await expect.poll(() => decision).toMatchObject({ id: 19, action: 'approve', background: true })
  await expect(inbox).toContainText('2')
  await expect(page.getByRole('button', { name: '审批公开 v1' })).toHaveCount(0)
  await inbox.click()
  const queue = page.getByRole('dialog', { name: '资源审批' })
  await queue.getByRole('button', { name: '模型公开' }).click()
  await queue.getByRole('button', { name: '去审批' }).click()
  const model = page.getByRole('dialog', { name: '审核公开申请' })
  await expect(model).toContainText('分割模型')
  await expect(model).not.toContainText('其他模型')
  await page.keyboard.press('Escape')
  await expect(model).toHaveCount(0)
  await queue.getByRole('button', { name: '上传与传输' }).click()
  await queue.getByRole('button', { name: '去审批' }).click()
  await expect(page.getByRole('button', { name: '批准', exact: true })).toBeVisible()
  await page.getByRole('button', { name: '返回资源审批' }).click()
  await expect(queue).toContainText('上传标注')
})

test('没有待办时仍保留审批入口，读取失败时可以重试', async ({ page }) => {
  let failed = true
  await page.route('**/api/instance/resourceApprovals', route =>
    route.fulfill({ json: failed ? { code: 7 } : { code: 0, data: [] } }))
  await signIn(page)
  await page.getByRole('link', { name: '资源库' }).click()
  await page.getByRole('button', { name: /资源审批/ }).click()
  const queue = page.getByRole('dialog', { name: '资源审批' })
  await expect(queue.getByRole('alert')).toContainText('审批列表读取失败')
  failed = false
  await queue.getByRole('button', { name: '刷新审批' }).click()
  await expect(queue).toContainText('暂无待处理的申请')
})

test.describe('资源归属', () => {
  test.use({ role: 'admin' })
  test('管理员可按账号查看他人的私有数据集及历史版本，无法操作文件', async ({ page }) => {
    const item = {
      id: 8, name: '影像样本', description: '合成图像', visibility: 'private', ownerLabel: 'member1', otherOwner: true,
      versions: [2, 1].map(number => ({ id: number + 10, number, fileCount: number, size: number * 1024, readyAt: '2026-01-01T00:00:00Z' }))
    }
    await page.route('**/api/instance/datasetLibrary?visibility=private', route =>
      route.fulfill({ json: { code: 0, data: { datasets: [item] } } }))
    await signIn(page)
    await page.getByRole('link', { name: '资源库' }).click()
    await page.getByLabel('搜索资源').fill('member1')
    const card = page.getByRole('article', { name: item.name })
    await expect(card).toContainText('归属账号 member1')
    await expect(card).toContainText('2 个文件')
    await expect(card.getByText(/追加文件|挂载创建/)).toHaveCount(0)
    await card.getByRole('link', { name: '查看详情' }).click()
    const detail = page.getByRole('dialog')
    await expect(detail).toContainText('归属账号 member1')
    await expect(detail).toContainText('合成图像')
    await detail.getByLabel('选择版本').selectOption({ label: 'v1' })
    await expect(detail).toContainText('1 个文件')
    await expect(detail.getByText(/挂载|上传新版本|创建实例|申请公开|删除|下载/)).toHaveCount(0)
  })

  test('修改简介后须明确选择接收账号才能提交整个数据集', async ({ page }) => {
    const item = { id: 5, name: '标注集', description: '旧简介', versions: [{ id: 12, number: 2, size: 50 }, { id: 10, number: 1, size: 20 }] }
    const changes = []
    await page.route('**/api/instance/datasetLibrary?visibility=public', route =>
      route.fulfill({ json: { code: 0, data: { datasets: [item] } } }))
    await page.route('**/api/instance/datasetLibrary', route => {
      const change = route.request().postDataJSON()
      changes.push(change)
      if (change.action === 'edit') item.description = change.description
      return route.fulfill({ json: { code: 0, data: { moveId: 1 } } })
    })
    await signIn(page)
    await page.getByRole('link', { name: '资源库' }).click()
    const more = page.getByRole('button', { name: '标注集 更多操作' })
    await more.click()
    await page.getByRole('menuitem', { name: '编辑信息' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.locator('textarea').fill('新简介')
    await dialog.getByRole('button', { name: '保存修改' }).click()
    await expect(page.getByRole('article')).toContainText('新简介')
    await more.click()
    await page.getByRole('menuitem', { name: '转为私有' }).click()
    const submit = dialog.getByRole('button', { name: '确认转为私有' })
    await expect(submit).toBeDisabled()
    await dialog.getByRole('combobox').click()
    await page.getByRole('option', { name: /member/ }).click()
    await submit.click()
    await expect(dialog).toHaveCount(0)
    expect(changes[0]).toMatchObject({ action: 'edit', originalDescription: '旧简介', description: '新简介' })
    expect(changes[1]).toMatchObject({ action: 'private', originalDescription: '新简介', ownerId: 2, versionIds: [12, 10] })
  })
})

for (const role of ['member', 'legacy']) test.describe(role, () => {
  test.use({ role })
  test('combined library respects the role on desktop and mobile', async ({ page }) => {
    const version = { id: 91, number: 1, reference: 'public:@v/91', fileCount: 20, size: 1024 }
    await page.route('**/api/instance/datasetLibrary?visibility=public', route => route.fulfill({
      json: { code: 0, data: { datasets: [{ id: 5, name: '影像样本', versions: [version] }] } }
    }))
    await page.route('**/api/models', route => route.fulfill({
      json: { code: 0, data: [{ id: 5, name: '分割网络', visibility: 'private', versions: [{ id: 31, version: 'v3', files: [], instances: [], size: 0 }] }] }
    }))
    await signIn(page)
    await page.getByRole('link', { name: '资源库' }).click()
    const cards = page.getByRole('region', { name: '资源库' })
    await expect(cards.getByRole('button', { name: /资源审批/ })).toHaveCount(0)
    await expect(cards.getByRole('article')).toHaveCount(2)
    await expect(cards.getByRole('link', { name: '影像样本' })).toHaveAttribute('href', '#/layout/datasets?versionId=91')
    await expect(cards.getByRole('link', { name: '分割网络' })).toHaveAttribute('href', '#/layout/models?versionId=31')
    const create = cards.getByRole('link', { name: '挂载创建' })
    if (role === 'member') {
      await expect(create.first()).toHaveAttribute('href', /datasetReference=public:(%40|@)v(%2F|\/)91/)
      await expect(create.last()).toHaveAttribute('href', /modelVersionId=31/)
    } else {
      await expect(create).toHaveCount(0)
      await expect(cards.getByRole('link', { name: '查看详情' })).toHaveCount(2)
    }
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(cards.getByRole('article').last()).toBeVisible()
    await expect(cards.getByRole('navigation', { name: '资源管理' })).toHaveCount(0)
    const action = role === 'member' ? '管理' : '浏览'
    const categoryLink = cards.getByRole('link', { name: new RegExp('^' + action + '(数据集|模型)$') })
    await expect(categoryLink).toHaveCount(0)
    await cards.getByRole('button', { name: '数据集', exact: true }).click()
    await expect(categoryLink).toHaveCount(0)
    await expect(cards.getByRole('button', { name: '上传数据集' })).toHaveCount(role === 'member' ? 1 : 0)
    await expect(cards.getByRole('button', { name: '追加文件' })).toHaveCount(role === 'member' ? 1 : 0)
    await cards.getByRole('button', { name: '模型', exact: true }).click()
    await expect(categoryLink).toHaveCount(0)
    await expect(cards.getByRole('button', { name: '追加文件' })).toHaveCount(role === 'member' ? 1 : 0)
    await cards.getByRole('button', { name: '刷新资源' }).click()
    await expect(cards.getByRole('article')).toHaveCount(1)
    await expect(cards.getByRole('link', { name: '分割网络' })).toBeVisible()
    await cards.getByRole('link', { name: '分割网络' }).click()
    const details = page.getByRole('dialog', { name: '模型详情' })
    await expect(details).toContainText('分割网络')
    await page.keyboard.press('Escape')
    await expect(details).toBeHidden()
    await expect(page).toHaveURL(/#\/layout\/resources$/)
    await expect(cards.getByRole('article')).toHaveCount(1)
    await expect(cards.getByRole('link', { name: '分割网络' })).toBeVisible()
    expect(await page.evaluate(() => document.body.scrollWidth)).toBe(390)
  })
})

test('资源范围常驻，空资源库可以直接发起公开或私有上传', async ({ page }) => {
  await signIn(page)
  await page.getByRole('link', { name: '资源库' }).click()
  const library = page.getByRole('region', { name: '资源库' })
  await expect(library.getByRole('status')).toHaveText('暂无就绪版本')
  await library.getByRole('button', { name: '数据集', exact: true }).click()
  await library.getByRole('button', { name: '公开', exact: true }).click()
  await library.getByRole('button', { name: '上传数据集' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('button', { name: '公开', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await dialog.getByRole('button', { name: '私有', exact: true }).click()
  await expect(dialog).toContainText('管理员可查看数据集基本信息')
  await dialog.getByRole('button', { name: '取消' }).click()
  await library.getByRole('button', { name: '模型', exact: true }).click()
  await expect(library.getByRole('button', { name: '上传模型' })).toBeVisible()
})

test.describe('成员追加文件', () => {
  test.use({ role: 'member' })
  test('只提交增量文件，完整新版不携带原版本', async ({ page }) => {
    await page.route('**/api/instance/datasetLibrary?visibility=private', route => route.fulfill({
      json: { code: 0, data: { datasets: [{ id: 8, name: '样本', lastNumber: 4, versions: [{ id: 91, number: 3, fileCount: 20, size: 1024 }] }] } }
    }))
    const submissions = []
    await page.route('**/api/instance/transfers', async route => {
      if (route.request().method() === 'GET') return route.fulfill({ json: { code: 0, data: { jobs: [] } } })
      submissions.push(route.request().postDataJSON())
      await route.fulfill({ json: { code: 7, msg: '测试保留表单' } })
    })
    await signIn(page)
    await page.getByRole('link', { name: '资源库' }).click()
    await page.getByRole('button', { name: '追加文件' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.locator('input[type=file]').first().setInputFiles({ name: 'new.csv', mimeType: 'text/csv', buffer: Buffer.from('abc') })
    await expect(dialog).toContainText('新版共 21 个文件')
    await dialog.locator('textarea').fill('研究')
    for (const append of [true, false]) {
      if (!append) await dialog.getByRole('button', { name: '上传完整新版' }).click()
      await dialog.getByRole('checkbox').check()
      await dialog.getByRole('button', { name: '提交申请' }).click()
      await expect(dialog.getByRole('alert')).toContainText('测试保留表单')
      await expect.poll(() => submissions.length).toBe(append ? 1 : 2)
      const last = submissions.at(-1)
      expect(last.baseVersionId).toBe(append ? 91 : undefined)
      expect(last.version).toBe('v5')
      expect(last.files.map(f => f.path)).toEqual(['new.csv'])
    }
  })
})

for (const role of ['member', 'admin']) test.describe('公开追加 ' + role, () => {
  test.use({ role })
  test('按新增清单提交，大型原地数据集保留原版本，管理员直接上传', async ({ page }) => {
    const version = { id: 91, number: 1, inPlace: true, reference: 'public:@v/91', fileCount: 1601077, size: 97017195666, mounts: [{ id: 16 }, { id: 25 }] }
    await page.route('**/api/instance/datasetLibrary?visibility=public', route => route.fulfill({
      json: { code: 0, data: { datasets: [{ id: 5, name: '公开样本', versions: [version] }] } }
    }))
    const ops = []
    let job
    await page.route('**/api/instance/transfers*', async route => {
      const req = route.request()
      const ok = data => route.fulfill({ json: { code: 0, data } })
      if (req.method() === 'GET') return ok(new URL(req.url()).searchParams.has('id') ? job : { jobs: [job], chunkSize: 1024 })
      if (req.method() === 'PUT') {
        ops.push('put')
        return ok({ received: 3 })
      }
      const body = req.postDataJSON()
      ops.push(body.action)
      if (body.action === 'submit') job = { ...body, id: 42, ownerId: 1, size: 3, received: 0, baseCount: version.fileCount, baseSize: version.size, state: role === 'admin' ? 'waiting' : 'pending' }
      if (body.action === 'start') job.state = 'running'
      if (body.action === 'finish') job.state = 'done'
      return ok(job)
    })
    await signIn(page)
    await page.getByRole('link', { name: '资源库' }).click()
    await page.getByRole('article').filter({ hasText: '公开样本' }).getByRole('button', { name: '追加文件' }).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toContainText('2 个实例自动同步')
    await expect(dialog.getByRole('button', { name: '上传完整新版' })).toHaveCount(0)
    await dialog.locator('input[type=file]').first().setInputFiles({ name: 'new.csv', mimeType: 'text/csv', buffer: Buffer.from('abc') })
    await expect(dialog).toContainText('追加后共 1601078 个文件')
    await dialog.locator('textarea').fill('公开共享研究')
    await dialog.getByRole('checkbox').check()
    await dialog.getByRole('button', { name: role === 'admin' ? '直接追加并上传' : '申请追加文件' }).click()
    await expect(page.getByRole('heading', { name: '传输中心', exact: true })).toBeVisible()
    await expect.poll(() => ops).toEqual(role === 'admin' ? ['submit', 'start', 'put', 'finish'] : ['submit'])
    expect(job).toMatchObject({ publicRequest: true, visibility: 'public', resourceId: '5', baseVersionId: 91, version: 'v1' })
    expect(job.files.map(f => f.path)).toEqual(['new.csv'])
  })
})

test('one unavailable library does not hide the other results', async ({ page }) => {
  await page.route('**/api/instance/datasetLibrary?visibility=private', route => route.fulfill({ json: { code: 7 } }))
  await page.route('**/api/models', route => route.fulfill({
    json: { code: 0, data: [{ id: 3, name: '公开基线', visibility: 'public', versions: [{ id: 7, version: 'v1' }] }] }
  }))
  await signIn(page)
  await page.getByRole('link', { name: '资源库' }).click()
  await expect(page.getByRole('alert')).toContainText('私有数据集读取失败')
  await expect(page.getByRole('link', { name: '公开基线' })).toBeVisible()
})
