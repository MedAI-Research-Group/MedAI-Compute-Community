import { expect, signIn, test } from './fixtures.js'

const reply = (route, data) => route.fulfill({ json: { code: 0, data } })
const button = (scope, name) => scope.getByRole('button', { name, exact: true })
const quota = { modelUsed: 768, datasetUsed: 128, used: 1024, reserved: 512, limit: 4096 }
const files = [{ path: 'weights/net.pt', size: 256, sha256: 'a'.repeat(64) }]
const previous = {
  id: 31, version: 'v1', source: 'workspace', readyAt: '2026-01-01T00:00:00Z',
  files, size: 256, mountPath: '/models/private/8/31',
  instances: [{ id: 7, name: '已停止的实验' }]
}
const latest = {
  id: 32, version: 'v2', source: 'local', readyAt: '2026-02-01T00:00:00Z',
  files: [{ path: 'new.pt', size: 512 }], size: 512, mountPath: '/models/private/8/32'
}
const personal = { id: 8, name: '分割网络', visibility: 'private', versions: [latest, previous] }
const shared = {
  id: 9, name: '公开基线', visibility: 'public',
  versions: [{ ...latest, id: 43, version: 'stable', mountPath: '/models/public/9/43' }]
}
const application = { source: '自行训练', license: 'MIT', purpose: '复现实验', restrictions: '无' }

async function transferDestination(page, trigger, expected) {
  await page.route('**/api/instance/transfers**', route => reply(route, {
    jobs: [], sources: [], directories: [{ id: 12, name: '训练目录' }], space: { private: 4096 }
  }))
  await trigger.click()
  await expect(page).toHaveURL(/#\/layout\/transfers\?/)
  const params = new URLSearchParams(new URL(page.url()).hash.split('?')[1])
  expect(Object.fromEntries(params)).toMatchObject({ kind: 'model', visibility: 'private', ...expected })
  if (!expected.resourceId) expect(params.has('resourceId')).toBe(false)
}

async function openLibrary(page, models = [personal, shared], publicQuota = { ...quota, modelUsed: 512, datasetUsed: 256 }) {
  await page.route('**/api/models', route => reply(route, models))
  await page.route('**/api/models/quota', route => reply(route, { private: quota, public: publicQuota }))
  await signIn(page)
  await page.goto('/#/layout/models')
  await expect(page.getByRole('heading', { name: '模型库', exact: true })).toBeVisible()
  const tabs = page.getByRole('tab', { name: /^(公开|私有)模型$/ })
  await expect(tabs).toHaveText(['公开模型', '私有模型'])
  await expect(tabs.first()).toHaveAttribute('aria-selected', 'true')
}

async function openPrivateLibrary(page, models) {
  await openLibrary(page, models)
  await page.getByRole('tab', { name: '私有模型' }).click()
}

async function historyDetail(page) {
  await button(page, '查看详情').click()
  const detail = page.getByRole('dialog', { name: '模型详情' })
  await detail.getByLabel('切换版本').press('Enter')
  await page.getByRole('option', { name: 'v1', exact: true }).click()
  await expect(detail).toContainText(previous.mountPath)
  return detail
}

test.describe('只读成员模型库', () => {
  test.use({ role: 'legacy' })

  test('可浏览公开模型且不开放传输和实例创建', async ({ page }) => {
    await openLibrary(page, [shared])
    await expect(page.getByRole('heading', { name: shared.name })).toBeVisible()
    await expect(button(page, '传输中心')).toHaveCount(0)
    await expect(button(page, '上传公开模型')).toHaveCount(0)
    await expect(button(page, '挂载')).toHaveCount(0)
    await button(page, '查看详情').click()
    await expect(page.getByRole('dialog', { name: '模型详情' })).toContainText(shared.versions[0].mountPath)
  })
})

for (const width of [1440, 390]) {
  test.describe('成员模型库 ' + width, () => {
    test.use({ role: 'member', viewport: { width, height: 900 } })

    test('公开库只有数据集时模型用量为零', async ({ page }) => {
      const GiB = 1024 ** 3
      await openLibrary(page, [personal], { modelUsed: 0, datasetUsed: 90 * GiB, used: 98 * GiB, reserved: 0, limit: 1024 * GiB })
      await expect(page.getByText('暂无就绪模型')).toBeVisible()
      await expect(page.getByText('模型文件 0 B', { exact: true })).toBeVisible()
      await expect(page.getByText('数据集文件 90.0 GB', { exact: true })).toBeVisible()
      await expect(page.getByText('共享磁盘已用 98.0 GB')).toBeVisible()
      expect(await page.evaluate(() => document.body.scrollWidth)).toBe(width)
    })

    test('搜索历史版本并核对文件和已停止实例的删除保护', async ({ page }) => {
      await openLibrary(page)
      await expect(page.getByRole('heading', { name: shared.name })).toBeVisible()
      await expect(page.getByRole('heading', { name: personal.name })).toHaveCount(0)
      await page.getByRole('tab', { name: '私有模型' }).click()
      await expect(page.getByRole('heading', { name: personal.name })).toBeVisible()
      await expect(page.getByRole('heading', { name: shared.name })).toHaveCount(0)
      for (const text of ['模型文件 768 B', '数据集文件 128 B', '共享磁盘已用 1.0 KB', '上限 4.0 KB', '预留 512 B', '剩余 2.5 KB']) {
        await expect(page.getByText(text, { exact: true })).toBeVisible()
      }
      const search = page.getByLabel('搜索模型名称')
      await search.fill('不存在')
      await expect(page.getByText('没有匹配的模型')).toBeVisible()
      await expect(page.getByText('模型文件 768 B')).toBeVisible()
      await search.fill('分割')
      await expect(page.getByRole('heading', { name: personal.name })).toBeVisible()
      const detail = await historyDetail(page)
      await detail.getByText(/文件清单/).click()
      await expect(detail.getByText('weights/net.pt')).toBeVisible()
      await expect(detail).not.toContainText('new.pt')
      await expect(detail).toContainText('已停止的实验')
      await expect(button(detail, '删除此版本')).toBeDisabled()
      await expect(button(detail, '删除整个模型')).toBeDisabled()
      expect(await page.evaluate(() => document.body.scrollWidth)).toBe(width)
    })

    test('从历史版本创建实例，同时提交公开模型与数据集', async ({ page }) => {
      await page.route('**/api/instance/computeQuota?mine=true', route => reply(route, {
        accounts: [{ used: {}, reserved: {}, limit: { cpu: 8 }, available: { cpu: 6 } }]
      }))
      await page.route('**/api/instance/getAvailableNodes*', route => reply(route, [
        { id: 9, name: 'CPU-09', availableCpu: 12, availableMemory: 24, availableSystemDisk: 8 }
      ]))
      await page.route('**/api/workDirectories/list', route => reply(route, { directories: [] }))
      await page.route('**/api/instance/datasetLibrary?*', route => {
        const visibility = new URL(route.request().url()).searchParams.get('visibility')
        return reply(route, { datasets: visibility === 'public' ? [{
          id: 11, name: '对照样本', visibility,
          versions: [{ id: 125, number: 3, reference: 'public:@v/125', target: '/datasets/public/11/v3' }]
        }] : [] })
      })
      await page.route('**/api/instance/createInstance', route => route.fulfill({ json: { code: 7, msg: '测试拒绝' } }))
      await openPrivateLibrary(page)
      const detail = await historyDetail(page)
      await button(detail, '创建实例').click()
      const dialog = page.getByRole('dialog', { name: '新建容器' })
      await expect(dialog.getByRole('checkbox', { name: /分割网络/ })).toBeChecked()
      await expect(dialog).toContainText(previous.mountPath)
      await expect(dialog).not.toContainText(latest.mountPath)
      await dialog.getByRole('combobox').first().click()
      await page.getByRole('option', { name: 'PyTorch 2.5' }).click()
      await dialog.getByText('基础 CPU', { exact: true }).click()
      await dialog.getByPlaceholder(/请输入实例名称/).fill('model-test')
      await expect(dialog.getByText('已自动选择')).toBeVisible()
      await dialog.getByText('公开数据集', { exact: true }).click()
      await dialog.getByRole('checkbox', { name: '挂载 对照样本 v3' }).check()
      await dialog.getByText('公开基线 · 公开').click()
      await expect(dialog).toContainText('/models/public/9/43')
      const request = page.waitForRequest('**/api/instance/createInstance')
      await button(dialog, '创建实例').click()
      const data = (await request).postDataJSON()
      expect(data.modelVersionIds.sort()).toEqual([31, 43])
      expect(data.mountedDatasets).toEqual(['public:@v/125'])
    })

    test('从卡片选择要公开的版本，核对文件并排除已申请的版本', async ({ page }) => {
      const requests = []
      await page.route('**/api/models/reviews', route => {
        requests.push(route.request().postDataJSON())
        return reply(route, { id: 51, status: 'pending' })
      })
      await openPrivateLibrary(page)
      const card = page.getByRole('article')
      await button(card, '申请公开').click()
      const form = page.getByRole('dialog', { name: '申请公开' })
      await expect(form).toContainText('分割网络 · v2')
      await form.getByLabel('申请公开的版本').press('Enter')
      await page.getByRole('option', { name: 'v1', exact: true }).click()
      await form.getByText(/文件清单/).click()
      await expect(form).toContainText('weights/net.pt')
      await expect(form).not.toContainText('new.pt')
      await expect(form.getByRole('textbox')).toHaveCount(0)
      await button(form, '提交审核').click()
      await expect(form).toHaveCount(0)
      expect(requests).toEqual([{ versionId: 31 }])
      await button(card, '申请公开').click()
      await expect(form).toContainText('分割网络 · v2')
      await expect(form.getByLabel('申请公开的版本')).toHaveCount(0)
      await expect(form.getByRole('textbox')).toHaveCount(0)
    })

    test('单版本卡片一键申请，提交期间禁止重复申请，失败可重试', async ({ page }) => {
      const requests = []
      const pending = Promise.withResolvers()
      await page.route('**/api/models/reviews', async route => {
        requests.push(route.request().postDataJSON())
        if (requests.length === 1) {
          await pending.promise
          return route.fulfill({ json: { code: 7, msg: '暂时无法提交' } })
        }
        return reply(route, { id: 51, status: 'pending' })
      })
      await openPrivateLibrary(page, [{ ...personal, versions: [latest] }])
      const card = page.getByRole('article')
      const apply = button(card, '申请公开')
      try {
        await apply.click()
        await expect(apply).toBeDisabled()
        await expect(page.getByRole('dialog', { name: '申请公开' })).toHaveCount(0)
      } finally {
        pending.resolve()
      }
      await expect(page.getByText('暂时无法提交')).toBeVisible()
      await apply.click()
      await expect(card).toContainText('公开待审核')
      await expect(apply).toHaveCount(0)
      expect(requests).toEqual([{ versionId: 32 }, { versionId: 32 }])
    })

    test('审核中和已公开的版本不再提供申请入口', async ({ page }) => {
      await openPrivateLibrary(page, [{ ...personal, versions: [
        { ...latest, reviewStatus: 'pending', reviewActive: true },
        { ...previous, reviewStatus: 'published' }
      ] }])
      await expect(page.getByRole('article')).toContainText('公开待审核')
      await expect(page.getByRole('button', { name: /申请公开/ })).toHaveCount(0)
    })

    test('详情中一键申请公开当前历史版本，提交后锁定申请', async ({ page }) => {
      const item = structuredClone(personal)
      await page.route('**/api/models/reviews', route => {
        item.versions[1].reviewStatus = 'pending'
        item.versions[1].reviewActive = true
        return reply(route, { id: 51 })
      })
      await openPrivateLibrary(page, [item])
      const detail = await historyDetail(page)
      const request = page.waitForRequest('**/api/models/reviews')
      await button(detail, '申请公开').click()
      expect((await request).postDataJSON()).toEqual({ versionId: 31 })
      await expect(page.getByRole('dialog', { name: '申请公开' })).toHaveCount(0)
      await expect(detail).toContainText('公开待审核')
      await expect(button(detail, '申请公开')).toHaveCount(0)
    })

    test('普通成员只能查看和挂载公开副本', async ({ page }) => {
      await openLibrary(page, [shared])
      await expect(page.getByRole('heading', { name: shared.name })).toBeVisible()
      await page.getByRole('tab', { name: '私有模型' }).click()
      await expect(page.getByText('暂无就绪模型')).toBeVisible()
      await page.getByRole('tab', { name: '公开模型' }).click()
      await expect(button(page, '审核公开申请')).toHaveCount(0)
      await expect(button(page, '上传公开模型')).toHaveCount(0)
      await expect(button(page, '申请公开')).toHaveCount(0)
      await button(page, '查看详情').click()
      const detail = page.getByRole('dialog', { name: '模型详情' })
      await expect(detail).toContainText('/models/public/9/43')
      await expect(button(detail, '创建实例')).toBeVisible()
      await expect(detail.getByRole('button', { name: /删除|上传|导入|申请公开/ })).toHaveCount(0)
      await expect(detail.getByText('训练来源')).toHaveCount(0)
    })

    for (const [label, source] of [['上传模型', 'local'], ['从工作目录导入', 'workspace']]) {
      test(label + '预选传输来源与私有模型目标', async ({ page }) => {
        await openPrivateLibrary(page)
        await transferDestination(page, button(page, label), { source })
      })
    }

    test('上传新版本预选已有模型', async ({ page }) => {
      await openPrivateLibrary(page)
      const detail = await historyDetail(page)
      await transferDestination(page, button(detail, '上传新版本'), {
        source: 'local', resourceId: '8', name: personal.name
      })
    })

    test('实验档案只允许已校验的最佳模型预选工作目录和摘要', async ({ page }) => {
      const run = 'run-one'
      const best = {
        metric: 'loss', split: 'val', direction: 'min', source: 'weights', step: 7,
        value: 0.25, path: 'best.safetensors', size: 256, sha256: 'b'.repeat(64)
      }
      await page.route('**/api/instance/training?archive=1*', route => reply(route, [
        { id: 7, run, experiment: '分割实验', status: 'running', cards: 1 }
      ]))
      await page.route('**/api/instance/training?series=*', route => reply(route, {
        run, checkedAt: Date.now(), points: [], gpu: [], warnings: [], cursor: 'next', gapMs: 55000
      }))
      let verified = false
      await page.route('**/api/instance/training?best=*', route => reply(route, { run, best, verified, directoryId: 12 }))
      await signIn(page)
      await page.goto('/#/layout/instance')
      await button(page, '实验档案').click()
      const archive = page.getByRole('dialog', { name: '实验档案' })
      await button(archive, '查看曲线').click()
      await button(archive, '复核已存副本').click()
      await expect(archive).toContainText('副本不可用')
      const save = button(archive, '保存到模型库')
      await expect(save).toHaveCount(0)
      verified = true
      await button(archive, '复核已存副本').click()
      await transferDestination(page, save, {
        source: 'workspace', sourceId: '12', run, digest: best.sha256, name: 'weights', version: 'step-7'
      })
    })
  })

  test.describe('管理员模型库 ' + width, () => {
    test.use({ role: 'admin', viewport: { width, height: 900 } })

    test('审核指定版本后收回核验链接，发布失败可重试', async ({ page }) => {
      const review = { id: 51, name: personal.name, version: 'v1', files, fileCount: 1, size: 256, status: 'pending', ...application }
      await page.route('**/api/models/reviews', route => reply(route, [review]))
      await page.route('**/api/models/reviews/decision', route => {
        delete review.files
        if (review.status === 'pending') {
          Object.assign(review, { status: 'failed', reason: '公开库配额不足' })
        } else {
          Object.assign(review, { status: 'publishing', reason: '', stage: 'copying', copied: 128 })
        }
        return reply(route, review)
      })
      await openLibrary(page, [shared])
      await button(page, '审核公开申请').click()
      const queue = page.getByRole('dialog', { name: '审核公开申请' })
      await expect(queue).toContainText('分割网络 · v1')
      await expect(queue).toContainText('MIT')
      await queue.getByText(/文件清单/).click()
      const link = queue.getByRole('link', { name: 'weights/net.pt' })
      await expect(link).toBeVisible()
      const url = new URL(await link.getAttribute('href'), page.url())
      expect(url.pathname).toBe('/api/models/reviews/file')
      expect(Object.fromEntries(url.searchParams)).toEqual({ id: '51', path: 'weights/net.pt' })
      for (const [label, action] of [['批准公开', 'approve'], ['重试发布', 'retry']]) {
        await button(queue, label).click()
        const request = page.waitForRequest('**/api/models/reviews/decision')
        await button(page, '确认发布').click()
        expect((await request).postDataJSON()).toMatchObject({ id: 51, action, background: true })
        await expect(link).toHaveCount(0)
        await expect(queue).toContainText('1 个文件')
        if (action === 'approve') await expect(queue).toContainText('公开库配额不足')
      }
      await expect(queue).toContainText('已复制 128 B / 256 B')
      await expect(queue.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '50')
      await expect(button(queue, '重试发布')).toHaveCount(0)
      await page.reload()
      await button(page, '审核公开申请').click()
      await expect(queue).toContainText('正在复制模型')
      review.status = 'published'
      await expect(queue).toContainText('已公开', { timeout: 10000 })
      await expect(button(queue, '重试发布')).toHaveCount(0)
    })

    test('管理员直接上传预选公开模型目标', async ({ page }) => {
      await openLibrary(page, [shared])
      await transferDestination(page, button(page, '上传公开模型'), { source: 'local', visibility: 'public' })
    })
  })
}
