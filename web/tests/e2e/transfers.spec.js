import { createHash } from 'node:crypto'
import { test, expect, signIn } from './fixtures.js'

const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const overview = {
  ssh: { running: true, host: 'upload.example.org', port: 2022, fingerprint: 'SHA256:' + 'A'.repeat(43) },
  directories: [{ id: 12, name: '闲置训练目录' }],
  space: { private: 2 ** 30, workspace: 2 ** 29 }, chunkSize: 3,
  sources: [
    { id: 2, ownerId: 1, label: '历史资料', source: 'server' },
    { id: 3, ownerId: 1, label: '远程归档', source: 'remote' }
  ]
}
const button = (page, name) => page.getByRole('button', { name, exact: true })
async function delayRefresh(page) {
  const gate = Promise.withResolvers()
  await page.route('**/api/instance/transfers**', async route => {
    if (route.request().method() === 'GET') await gate.promise
    return route.fallback()
  })
  return gate.resolve
}
async function open(page, jobs, handle) {
  await page.route('**/api/instance/transfers**', route => {
    const request = route.request()
    const params = new URL(request.url()).searchParams
    if (request.method() === 'GET') {
      return ok(route, params.has('id') ? jobs.find(job => job.id === Number(params.get('id'))) : { ...overview, jobs })
    }
    return handle(route, request.method() === 'POST' ? request.postDataJSON() : null, params)
  })
  await signIn(page)
  await page.goto('/#/layout/transfers')
}
const local = { name: 'weights.bin', mimeType: 'application/octet-stream', buffer: Buffer.from('abcdefg') }
const manifest = { path: local.name, size: 7, sha256: createHash('sha256').update(local.buffer).digest('hex') }

test('公开发布和原始导入分开计数，详情随后台进度更新', async ({ page }) => {
  const model = { id: 'model-1', kind: 'model', name: '模型甲', version: '1', state: 'running', stage: 'copying',
    ownerId: 1, size: 100, received: 60, speed: 10 }
  const dataset = { id: 'dataset-1', kind: 'dataset', name: '样本乙', version: 'v1', state: 'verifying',
    stage: 'verifying', size: 200, received: 200, ownerId: 1 }
  const original = { id: 1, kind: 'model', name: model.name, source: 'workspace', version: '1', ownerId: 1,
    state: 'done', size: 100, received: 100 }
  await page.route('**/api/instance/transfers**', route => {
    expect(route.request().method()).toBe('GET')
    expect(new URL(route.request().url()).searchParams.has('id')).toBe(false)
    return ok(route, { ...overview, jobs: [original], publications: [model, dataset] })
  })
  await signIn(page)
  await page.goto('/#/layout/transfers')
  const active = page.getByText('正在传输或校验', { exact: true }).locator('..')
  await expect(active).toContainText('2 项')
  await expect(page.getByRole('article')).toHaveCount(3)
  const copy = page.getByRole('article').filter({ hasText: '私有模型库 → 公开模型库' })
  await expect(copy).toContainText('60%')
  await expect(copy).toContainText('10 B/s')
  await expect(copy).toContainText('复制预计还需 4 秒')
  await expect(page.getByText(/私有数据集 → 公开数据集/)).toBeVisible()
  await expect(page.getByText(/工作目录 → 模型库/)).toBeVisible()
  await button(copy, '详情').click()
  await expect(page).toHaveURL(/publication=model-1/)
  await expect(page.getByRole('button', { name: /暂停|取消传输|继续传输/ })).toHaveCount(0)
  Object.assign(model, { state: 'done', stage: '', received: 100, result: '/layout/models?versionId=10' })
  Object.assign(dataset, { state: 'failed', stage: '', message: '公开库容量不足' })
  await expect(page.getByRole('link', { name: '打开结果' })).toHaveAttribute('href', '#/layout/models?versionId=10', { timeout: 12000 })
  await button(page, '返回列表').click()
  await expect(active).toContainText('0 项')
  await page.getByLabel('按状态筛选').selectOption('failed')
  await expect(page.getByRole('article')).toHaveCount(1)
  await expect(page.getByRole('alert')).toContainText('公开库容量不足')
})

test.describe('成员传输', () => {
  test.use({ role: 'member' })
  test('本地分片上传到本人工作目录，无需申请即可开始', async ({ page }) => {
    const jobs = []
    await open(page, jobs, (route, data) => {
      expect(data).toMatchObject({ action: 'submit', kind: 'workspace', source: 'local', directoryId: 12,
        destination: local.name, confirmed: false, reason: '', files: [manifest] })
      jobs.push({ ...data, id: 13, ownerId: 1, state: 'waiting', size: 7 })
      return ok(route, jobs[0])
    })
    await button(page, '新建传输').click()
    await page.getByLabel('目标类型').selectOption('workspace')
    await page.getByLabel('目标工作目录').selectOption('12')
    await page.getByLabel('选择文件', { exact: true }).setInputFiles(local)
    await expect(page.getByLabel('相对落点')).toHaveValue(local.name)
    await expect(page.getByLabel('申请用途')).toHaveCount(0)
    await expect(page.getByLabel(/已取得授权/)).toHaveCount(0)
    await page.getByLabel('目标类型').selectOption('model')
    await expect(button(page, '提交申请')).toBeDisabled()
    await expect(page.getByLabel('申请用途')).toBeVisible()
    await page.getByLabel('目标类型').selectOption('workspace')
    await button(page, '创建传输').click()
    await expect(button(page, '开始上传')).toBeEnabled()
  })
  test('本地申请只登记摘要，待审可撤回', async ({ page }) => {
    const jobs = []
    const actions = []
    const submitted = Promise.withResolvers()
    await open(page, jobs, async (route, data) => {
      actions.push(data)
      if (data?.action === 'submit') {
        await submitted.promise
        jobs.push({ ...data, id: 11, ownerId: 1, state: 'pending', size: 7 })
      }
      if (data?.action === 'withdraw') jobs[0].state = 'withdrawn'
      return ok(route, jobs[0])
    })
    await button(page, '新建传输').click()
    await page.getByLabel('选择文件', { exact: true }).setInputFiles(local)
    await page.getByLabel('资源名称').fill('影像样本')
    await page.getByLabel('申请用途').fill('复现实验')
    await page.getByLabel(/已取得授权/).check()
    const resume = await delayRefresh(page)
    try {
      await button(page, '提交申请').click()
      await expect(button(page, '提交中…')).toBeDisabled()
      await expect(page.getByText('正在提交申请，请勿重复提交。')).toBeVisible()
      await expect(button(page, '返回')).toBeDisabled()
      await expect(page.getByText(/传输申请 #11 已提交/)).toHaveCount(0)
      submitted.resolve()
      await expect(page.getByText('传输申请 #11 已提交，等待管理员审批')).toBeVisible()
      await expect(page.getByText('尚未传输')).toBeVisible()
    } finally {
      submitted.resolve()
      resume()
    }
    expect(actions).toEqual([expect.objectContaining({ action: 'submit', kind: 'dataset', confirmed: true, files: [manifest] })])
    await button(page, '撤回').click()
    await expect(page.getByRole('article').getByText('已撤回', { exact: true })).toBeVisible()
  })
})

test.describe('SSH 直传', () => {
  test.use({ role: 'member', viewport: { width: 390, height: 844 } })
  test('已有数据集保留预填版本，版本格式错误时禁止提交', async ({ page }) => {
    await open(page, [], () => { throw new Error('不应提交传输') })
    await page.goto('/#/layout/transfers?kind=dataset&source=ssh&resourceId=8&name=MIMIC-ECHO&version=5')
    const version = page.getByLabel('拟用版本')
    const submit = button(page, '创建 SSH 任务')
    await expect(version).toHaveValue('5')
    await page.getByLabel('申请用途').fill('复现实验')
    await page.getByLabel(/已取得授权/).check()
    await expect(submit).toBeEnabled()
    for (const value of ['1.0.1', '0', '2147483648']) {
      await version.fill(value)
      await expect(page.getByRole('alert')).toContainText('数据集平台版本')
      await expect(submit).toBeDisabled()
    }
    await version.fill('v5')
    await expect(submit).toBeEnabled()
  })

  test('不选本地文件即可创建，命令和上传码分开复制，刷新后可重置或撤回', async ({ page }) => {
    const jobs = []
    const actions = []
    await page.addInitScript(() => {
      Object.defineProperty(navigator, 'clipboard', { value: { writeText: async text => { window.copied = text } } })
    })
    await open(page, jobs, (route, data) => {
      actions.push(data)
      if (data.action === 'submit') {
        jobs.push({ ...data, id: 41, ownerId: 1, state: 'preparing' })
        return ok(route, { ...jobs[0], sshCode: 'first-code' })
      }
      if (data.action === 'sshCode') return ok(route, { sshCode: 'second-code' })
      if (data.action === 'withdraw') jobs[0].state = 'withdrawn'
      return ok(route, jobs[0])
    })
    await button(page, '新建传输').click()
    await page.getByLabel('目标类型').selectOption('model')
    await page.getByLabel('拟用版本').fill('1.0.1')
    await page.getByLabel('目标类型').selectOption('workspace')
    await button(page, '使用 SSH 直传').click()
    await expect(page.getByLabel('目标类型')).toHaveValue('dataset')
    await expect(page.getByLabel('目标类型')).toBeDisabled()
    await expect(page.getByLabel('拟用版本')).toHaveCount(0)
    await expect(page.getByText('平台版本 1', { exact: true })).toBeVisible()
    const description = '2026年8月25日 · 版本 1.0.1'
    await page.getByLabel('简介').fill(description)
    await expect(page.getByLabel('来源范围')).toHaveCount(0)
    await expect(page.getByLabel('选择文件', { exact: true })).toHaveCount(0)
    await page.getByLabel('资源名称').fill('远端影像')
    await page.getByLabel('申请用途').fill('复现实验')
    await expect(button(page, '创建 SSH 任务')).toBeDisabled()
    await page.getByLabel(/已取得授权/).check()
    await button(page, '创建 SSH 任务').click()
    await expect(page.getByRole('heading', { name: '远端影像 · #41' })).toBeVisible()
    expect(actions).toEqual([expect.objectContaining({ action: 'submit', kind: 'dataset', source: 'ssh',
      version: '1', description, visibility: 'private', confirmed: true, extract: false, files: [] })])
    await expect(page.getByText('等待清单', { exact: true })).toBeVisible()
    await expect(page.getByText('upload-41', { exact: true })).toBeVisible()
    await expect(page.getByText('first-code', { exact: true })).toBeVisible()
    await button(page, '复制命令').click()
    await expect(page.getByText('命令已复制')).toBeVisible()
    const command = await page.evaluate(() => window.copied)
    expect(command).toContain(overview.ssh.host)
    expect(command).toContain(overview.ssh.fingerprint)
    expect(command).toContain('2022')
    expect(command).not.toContain('first-code')
    await button(page, '复制上传码').click()
    await expect(page.getByText('上传码已复制')).toBeVisible()
    expect(await page.evaluate(() => window.copied)).toBe('first-code')
    expect(await page.evaluate(() => document.body.scrollWidth)).toBe(390)
    await page.reload()
    await expect(button(page, '重置上传码')).toBeVisible()
    await expect(page.getByText('first-code')).toHaveCount(0)
    await button(page, '重置上传码').click()
    await button(page, '确定').click()
    await expect(page.getByText('second-code')).toBeVisible()
    expect(actions[1]).toEqual({ action: 'sshCode', id: 41 })
    await button(page, '撤回').click()
    await expect(page.getByText('已撤回', { exact: true })).toBeVisible()
    await expect(button(page, '重置上传码')).toHaveCount(0)
  })
})

test.describe('本地断点', () => {
  test.use({ role: 'member', viewport: { width: 390, height: 844 } })
  test('刷新后核对原件，从已收到的字节续传并打开结果', async ({ page }) => {
    const job = { id: 14, ownerId: 1, name: '模型', source: 'local', kind: 'model', state: 'waiting',
      size: 7, version: 'v1', files: [{ ...manifest, received: 0 }] }
    const calls = []
    await open(page, [job], (route, data, params) => {
      if (data) {
        calls.push(data.action)
        job.state = data.action === 'finish' ? 'done' : 'running'
        if (job.state === 'done') job.result = '/layout/models?versionId=22'
        return ok(route, job)
      }
      calls.push([params.get('offset'), route.request().postDataBuffer().toString()])
      if (calls.length === 3) return route.abort()
      job.received = job.files[0].received += route.request().postDataBuffer().length
      return ok(route, { received: job.received })
    })
    await button(page, '详情').click()
    const input = page.getByLabel('选择文件', { exact: true })
    await input.setInputFiles({ ...local, buffer: Buffer.from('1234567') })
    await expect(page.getByText(/与文件清单不符/)).toBeVisible()
    expect(calls).toEqual([])
    await input.setInputFiles(local)
    await button(page, '开始上传').click()
    await expect(page.getByText(/上传中断/)).toBeVisible()
    await page.reload()
    await expect(page.getByRole('heading', { name: '模型 · #14' })).toBeVisible()
    await input.setInputFiles(local)
    await button(page, '继续上传').click()
    await expect(page.getByRole('link', { name: '打开结果' })).toHaveAttribute('href', '#/layout/models?versionId=22')
    expect(calls).toEqual(['start', ['0', 'abc'], ['3', 'def'], ['3', 'def'], ['6', 'g'], 'finish'])
    expect(await page.evaluate(() => document.body.scrollWidth)).toBe(390)
  })
})

test.describe('服务器来源', () => {
  test.use({ role: 'member' })
  for (const [source, id, kind] of [['remote', 3, 'workspace'], ['server', 2, 'dataset'], ['workspace', 12, 'model']]) {
    test(source + ' 选择授权来源并核对清单', async ({ page }) => {
      const jobs = []
      const actions = []
      await open(page, jobs, (route, data) => {
        actions.push(data)
        if (data.action === 'browse') return ok(route, { entries: [{ name: 'sample.zip', size: 7, isDir: false }] })
        if (data.action === 'inspect') return ok(route, { files: [{ ...manifest, path: 'sample.zip' }], folder: false })
        jobs.push({ ...data, id: 2, state: 'pending', size: 7, ownerId: 1 })
        return ok(route, jobs[0])
      })
      const target = new URLSearchParams({ kind, source, name: 'sample', version: '3' })
      if (kind === 'dataset') target.set('resourceId', '8')
      await page.goto('/#/layout/transfers?' + target)
      await expect(page.getByLabel('目标类型')).toHaveValue(kind)
      await page.getByLabel('来源范围').selectOption(String(id))
      await button(page, '浏览目录').click()
      await button(page, 'sample.zip').click()
      await button(page, '核对清单').click()
      if (kind === 'workspace') {
        await page.getByLabel('目标工作目录').selectOption('12')
        await page.getByLabel('相对落点').fill('archive/sample.zip')
      }
      if (kind === 'dataset') {
        await page.getByLabel('解压入库').check()
        await page.getByLabel('解压上限').fill('100')
      }
      await page.getByLabel('申请用途').fill('验证模型')
      await page.getByLabel(/已取得授权/).check()
      await button(page, '提交申请').click()
      await expect(page.getByText('尚未传输')).toBeVisible()
      expect(actions.map(a => a.action)).toEqual(['browse', 'inspect', 'submit'])
      expect(actions[2]).toMatchObject({ source, sourceId: id, sourcePath: 'sample.zip', kind,
        ...(kind === 'workspace' ? { directoryId: 12, destination: 'archive/sample.zip' } : { version: '3' }),
        ...(kind === 'dataset' ? { resourceId: '8', extract: true, expandedSize: 100 } : {}) })
    })
  }
})

test.describe('审批和来源授权', () => {
  test.use({ role: 'admin' })
  test('审批失败可重试，成功后无需等列表刷新即可确认结果', async ({ page }) => {
    const job = { id: 23, ownerId: 44, name: '测试模型', state: 'pending', kind: 'model', source: 'local', size: 7 }
    const approved = Promise.withResolvers()
    let attempts = 0
    await open(page, [job], async route => {
      if (++attempts === 1) return route.fulfill({ json: { code: 7, msg: '暂时无法核实配额' } })
      await approved.promise
      job.state = 'waiting'
      return ok(route, job)
    })
    await button(page, '详情').click()
    await button(page, '批准').click()
    await expect(page.getByRole('alert').filter({ hasText: '暂时无法核实配额' })).toBeVisible()
    await expect(button(page, '批准')).toBeEnabled()
    const resume = await delayRefresh(page)
    try {
      await button(page, '批准').click()
      await expect(button(page, '批准中…')).toBeDisabled()
      await expect(page.getByText('正在核对申请和可用空间，请稍候。')).toBeVisible()
      await expect(page.getByText('传输申请 #23 已批准')).toHaveCount(0)
      approved.resolve()
      await expect(page.getByText('传输申请 #23 已批准')).toBeVisible()
      await expect(page.getByText('待开始', { exact: true })).toBeVisible()
      await button(page, '返回列表').click()
      await expect(page.getByText('已批准，等待申请人上传')).toBeVisible()
      expect(attempts).toBe(2)
    } finally {
      approved.resolve()
      resume()
    }
  })
  test('管理员仅在收到清单后审批，不能查看其他申请人的连接信息', async ({ page }) => {
    const job = { id: 42, ownerId: 44, name: '远端影像', state: 'preparing', kind: 'dataset', source: 'ssh' }
    await open(page, [job], (route, data) => {
      if (data.action === 'approve') job.state = 'waiting'
      return ok(route, job)
    })
    await button(page, '详情').click()
    await expect(page.getByRole('heading', { name: '远端影像 · #42' })).toBeVisible()
    await expect(page.getByText('等待清单', { exact: true })).toBeVisible()
    await expect(button(page, '批准')).toHaveCount(0)
    await expect(button(page, '撤回')).toHaveCount(0)
    await expect(button(page, '重置上传码')).toHaveCount(0)
    Object.assign(job, { state: 'pending', size: 7, fileCount: 1 })
    await button(page, '刷新').click()
    await expect(page.getByText('1 个文件')).toBeVisible()
    await button(page, '批准').click()
    await expect(page.getByText('待开始', { exact: true })).toBeVisible()
    await expect(button(page, '复制命令')).toHaveCount(0)
    await expect(page.getByText(overview.ssh.host)).toHaveCount(0)
  })
  test('驳回需要原因，批准后服务器进入后台传输', async ({ page }) => {
    const jobs = ['待补资料', '历史权重'].map((name, i) => ({
      id: i + 7, owner: 'member', ownerId: 44, name, state: 'pending', kind: 'model', version: '1',
      reason: '对照实验', confirmed: true, source: 'server', size: 7, visibility: 'private',
      fileCount: 3, manifestRef: '0123456789abcdef', sourceRef: '1123456789abcdef', destinationRef: '2123456789abcdef'
    }))
    const decisions = []
    await open(page, jobs, (route, data) => {
      decisions.push(data)
      const item = jobs.find(j => j.id === data.id)
      item.state = data.action === 'approve' ? 'running' : 'rejected'
      item.rejection = data.reason
      return ok(route, item)
    })
    await button(page, '详情').first().click()
    await expect(page.getByText('3 个文件')).toBeVisible()
    for (const ref of [jobs[0].manifestRef, jobs[0].sourceRef, jobs[0].destinationRef]) {
      await expect(page.getByText(ref, { exact: true })).toBeVisible()
    }
    await expect(button(page, '驳回')).toBeDisabled()
    await page.getByLabel('驳回原因').fill('请补充脱敏说明')
    await button(page, '驳回').click()
    await expect(page.getByText(/驳回原因.*请补充脱敏说明/)).toBeVisible()
    await button(page, '返回列表').click()
    await page.getByLabel('审批视图').selectOption('pending')
    await expect(page.getByRole('article')).toHaveCount(1)
    await button(page, '详情').click()
    await button(page, '批准').click()
    await expect(page.getByText('传输中', { exact: true })).toBeVisible()
    expect(decisions.map(d => [d.id, d.action, d.reason])).toEqual([[7, 'reject', '请补充脱敏说明'], [8, 'approve', '']])
  })
  test('配置别名登记及撤销，表单不要求主机密码', async ({ page }) => {
    const actions = []
    await open(page, [], (route, data) => { actions.push(data); return ok(route, {}) })
    await button(page, '来源授权').click()
    await page.getByLabel('成员账号 ID').fill('24')
    await page.getByLabel('来源类型').selectOption('remote')
    await page.getByLabel('显示名称').fill('课题组存档')
    await page.getByLabel('配置别名').fill('archive')
    await page.getByLabel('允许的相对目录').fill('export')
    await button(page, '登记来源').click()
    await expect.poll(() => actions.length).toBe(1)
    expect(actions[0]).toEqual({ action: 'grant', source: 'remote', ownerId: 24, profile: 'archive', label: '课题组存档', path: 'export' })
    await button(page, '撤销授权').first().click()
    await button(page, '确定').click()
    await expect.poll(() => actions[1]).toEqual({ action: 'revoke', id: 2 })
  })
})

test.describe('重提和取消', () => {
  test.use({ role: 'member' })
  test('驳回后创建关联申请并保留原任务', async ({ page }) => {
    const jobs = [{ id: 15, ownerId: 1, state: 'rejected', rejection: '请补充用途', name: '样本', version: '2',
      resourceId: '67', kind: 'dataset', source: 'local', reason: '实验', files: [manifest] }]
    await open(page, jobs, (route, data) => {
      jobs.push({ ...data, id: 16, ownerId: 1, state: 'pending' })
      return ok(route, jobs[1])
    })
    await button(page, '详情').click()
    await button(page, '修改并重新申请').click()
    await expect(page.getByLabel('资源名称')).toHaveValue('样本')
    await page.getByLabel('选择文件', { exact: true }).setInputFiles(local)
    await page.getByLabel('申请用途').fill('模型复现与对照')
    await page.getByLabel(/已取得授权/).check()
    await button(page, '提交申请').click()
    await expect(page.getByRole('article')).toHaveCount(2)
    expect(jobs[1]).toMatchObject({ priorId: 15, kind: 'dataset', resourceId: '67', version: '2', reason: '模型复现与对照' })
    expect(jobs[0].state).toBe('rejected')
  })
  test('暂停和继续同一服务器任务，取消需要确认', async ({ page }) => {
    await page.clock.install()
    const job = { id: 66, ownerId: 1, state: 'running', name: '迁移', source: 'remote', kind: 'dataset', size: 70000, received: 30000 }
    const actions = []
    await open(page, [job], (route, data) => {
      actions.push(data.action)
      job.state = { pause: 'paused', retry: 'running', cancel: 'cancelled' }[data.action]
      return ok(route, job)
    })
    await expect(page.getByRole('article')).toContainText('正在测算传输速度')
    job.received += 10000
    await page.clock.fastForward(5100)
    await expect(page.getByRole('article')).toContainText(/KB\/s · 预计剩余 \d+ 秒/)
    await button(page, '详情').click()
    await expect(page.locator('.transfers .panel')).toContainText(/KB\/s · 预计剩余 \d+ 秒/)
    await button(page, '暂停').click()
    await expect(page.getByText('已暂停', { exact: true })).toBeVisible()
    await expect(page.getByText(/预计剩余/)).toHaveCount(0)
    await button(page, '继续传输').click()
    await expect(page.getByText(/正在测算传输速度/)).toBeVisible()
    await expect(button(page, '暂停')).toBeVisible()
    await button(page, '取消传输').click()
    await button(page, '确定').click()
    await expect(page.getByText('已取消', { exact: true })).toBeVisible()
    expect(actions).toEqual(['pause', 'retry', 'cancel'])
  })
})

test('慢轮询不覆盖在途请求，存储错误与硬配额停用分别提示', async ({ page }) => {
  await signIn(page)
  await page.clock.install()
  let calls = 0
  let release
  const delayed = new Promise(resolve => { release = resolve })
  await page.route('**/api/instance/transfers**', async route => {
    const n = ++calls
    if (n === 2) await delayed
    return ok(route, {
      ...overview,
      space: { private: -1, workspace: -1 },
      spaceReasons: { private: 'unavailable', workspace: 'disabled' },
      jobs: [{ id: 7, kind: 'dataset', source: 'local', name: '慢速样本', state: n === 1 ? 'pending' : 'done', size: 7 }]
    })
  })
  await page.goto('/#/layout/transfers')
  await expect(page.getByText('尚未传输')).toBeVisible()
  await expect(page.getByText('暂时无法核实存储与配额，请刷新重试')).toBeVisible()
  await expect(page.getByText('硬配额未生效，请联系管理员')).toBeVisible()
  await page.clock.fastForward(5100)
  await expect.poll(() => calls).toBe(2)
  await page.clock.fastForward(5100)
  release()
  await expect(page.getByRole('article').getByText('已完成')).toBeVisible()
  expect(calls).toBe(2)
})
