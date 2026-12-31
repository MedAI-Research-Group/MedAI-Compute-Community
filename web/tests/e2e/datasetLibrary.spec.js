import { test, expect, signIn } from './fixtures.js'

const GiB = 1024 ** 3
const versions = [2, 1].map(number => ({
  id: number + 10, number, size: number * GiB, fileCount: 2,
  digest: 'synthetic-' + number, readyAt: '2026-01-0' + number + 'T08:00:00Z',
  reference: 'private:synthetic@' + number, target: '/datasets/private/synthetic-v' + number,
  mounts: number === 1 ? [{ id: 7, name: '旧实验', status: 'stopped' }] : []
}))
const dataset = { id: 8, name: '影像样本', description: '合成图像', visibility: 'private', versions }
const registered = {
  id: 18, name: 'MIMIC-IV-ECG v1.0', visibility: 'public',
  versions: [{ ...versions[1], id: 91, inPlace: true, target: '/datasets/public/18/v1', reference: 'public:@v/91', mounts: [] }]
}
const quota = { total: 11 * GiB, used: 4 * GiB, datasetUsed: 3 * GiB, modelUsed: GiB, reserved: GiB, remaining: 6 * GiB }
const reply = (route, data) => route.fulfill({ json: { code: 0, data } })

async function openLibrary(page, library = {}, scope = 'public') {
  await page.route('**/api/instance/datasetLibrary?*', route => {
    const visibility = new URL(route.request().url()).searchParams.get('visibility')
    return reply(route, { datasets: visibility === 'private' ? [dataset] : [registered], tasks: [], reviews: [], quota,
      ...(visibility === scope ? library : {}) })
  })
  await signIn(page)
  await page.goto('/#/layout/datasets')
  await expect(page.getByRole('heading', { name: '数据集库' })).toBeVisible()
  const tabs = page.getByRole('tab', { name: /^(公开|私有)数据集$/ })
  await expect(tabs).toHaveText(['公开数据集', '私有数据集'])
  await expect(tabs.first()).toHaveAttribute('aria-selected', 'true')
}

async function openPrivateLibrary(page, library) {
  await openLibrary(page, library, 'private')
  await page.getByRole('tab', { name: '私有数据集' }).click()
}

test('私有数据集不再按固定容量显示剩余额度', async ({ page }) => {
  await openPrivateLibrary(page, { quota: { ...quota, unlimited: true, total: 0, enforced: true } })
  await expect(page.getByText(/资源库不设固定上限/)).toBeVisible()
  await expect(page.getByText('共享磁盘已用 4.0 GB')).toBeVisible()
  await expect(page.getByText('上限 未配置')).toHaveCount(0)
  await expect(page.getByText('剩余 —')).toHaveCount(0)
})

for (const width of [1440, 390]) {
  test.describe('成员数据集库 ' + width, () => {
    test.use({ role: 'member', viewport: { width, height: 900 } })

    test('筛选并浏览指定历史版本，保留已停止实例的引用', async ({ page }) => {
      await openLibrary(page)
      await expect(button(page, registered.name)).toBeVisible()
      await expect(button(page, dataset.name)).toHaveCount(0)
      await page.getByRole('tab', { name: '私有数据集' }).click()
      await expect(button(page, dataset.name)).toBeVisible()
      await expect(button(page, registered.name)).toHaveCount(0)
      await expect(page.getByText('剩余 6.0 GB')).toBeVisible()
      await expect(page.getByText('数据集文件 3.0 GB', { exact: true })).toBeVisible()
      await expect(page.getByText('模型文件 1.0 GB', { exact: true })).toBeVisible()
      await expect(page.getByText('共享磁盘已用 4.0 GB')).toBeVisible()
      const search = page.getByLabel('搜索数据集')
      await search.fill('不存在')
      const sample = page.getByRole('button', { name: '影像样本', exact: true })
      await expect(sample).toHaveCount(0)
      await expect(page.getByText('数据集文件 3.0 GB')).toBeVisible()
      await search.clear()
      await sample.click()
      await page.getByLabel('选择版本').selectOption({ label: 'v1' })
      await expect(page.getByText('旧实验 · 已停止')).toBeVisible()
      await expect(page.getByText('/datasets/private/synthetic-v1', { exact: true })).toBeVisible()
      await expect(page.getByRole('button', { name: '上传', exact: true })).toHaveCount(0)
      expect(await page.evaluate(() => document.body.scrollWidth)).toBe(width)
    })
  })
}

const button = (page, name) => page.getByRole('button', { name, exact: true })
const review = {
  id: 19, versionId: 11, datasetId: 8, name: dataset.name, number: 1,
  source: '合成生成', license: '允许共享', purpose: '复现', restrictions: '课题组内', status: 'pending'
}

async function files(page) {
  await page.route('**/api/datasets/files/**', route => {
    const url = new URL(route.request().url())
    const path = url.searchParams.get('path')
    if (url.pathname.endsWith('/content')) {
      return reply(route, { content: '合成标注 ' + url.searchParams.get('versionId'), previewKind: 'markdown', writable: true })
    }
    const entries = path
      ? [{ path: path + '/labels.md', name: 'labels.md', readable: true }]
      : [{ path: 'train', name: 'train', isDir: true, readable: true }]
    return reply(route, { path, entries, writable: true })
  })
}

for (const width of [1440, 390]) {
  test.describe('数据集操作 ' + width, () => {
    test.use({ role: 'member', viewport: { width, height: 900 } })

    test('回库后浏览指定版本的多层目录，删除前展示保护与影响', async ({ page }) => {
      await files(page)
      await page.route('**/api/instance/datasetImpact?*', route => {
        const id = new URL(route.request().url()).searchParams.get('versionId')
        return reply(route, { size: id ? GiB : 3 * GiB, versions: id ? 1 : 2, mounts: id === '12' ? 0 : 1,
          transfers: 0, reviews: 0, confirmation: 'fresh-' + id })
      })
      let removed
      await page.route('**/api/instance/datasetLibrary', route => {
        removed = route.request().postDataJSON()
        return reply(route, {})
      })
      await openLibrary(page)
      await page.goto('/#/layout/datasets?versionId=11')
      await expect(page.getByRole('tab', { name: '私有数据集' })).toHaveAttribute('aria-selected', 'true')
      await button(page, 'train').click()
      await button(page, 'labels.md').click()
      await expect(page.getByText('合成标注 11')).toBeVisible()
      await expect(page.getByRole('link', { name: '下载文件' })).toHaveAttribute('href', /versionId=11.*train%2Flabels.md/)
      await expect(button(page, '保存')).toHaveCount(0)
      await button(page, '删除数据集').click()
      await expect(page.getByText(/2 个版本，共 3.0 GB/)).toBeVisible()
      await expect(button(page, '永久删除')).toBeDisabled()
      await button(page, '取消').click()
      await page.getByLabel('选择版本').selectOption({ label: 'v2' })
      await button(page, '删除此版本').click()
      await expect(button(page, '永久删除')).toBeEnabled()
      expect(removed).toBeUndefined()
      await button(page, '永久删除').click()
      await expect.poll(() => removed).toEqual({ datasetId: 8, versionId: 12, confirmation: 'fresh-12' })
    })

    test('待审批任务仅可跳转，导入同名数据集会预选下一版本', async ({ page }) => {
      await page.route('**/api/instance/transfers**', route => reply(route, {
        directories: [], sources: [], space: {}, jobs: []
      }))
      await openPrivateLibrary(page, { datasets: [{ ...dataset, lastNumber: 4 }],
        tasks: [{ id: 31, name: '待审样本', number: 1, status: 'pending' }] })
      await page.getByLabel('按状态筛选').selectOption({ label: '待审批' })
      await expect(button(page, '影像样本')).toHaveCount(0)
      await expect(button(page, '查看任务')).toBeVisible()
      await expect(button(page, '创建实例')).toHaveCount(0)
      await button(page, '从工作目录导入').click()
      await page.getByLabel('数据集名称').fill(dataset.name)
      await button(page, '追加版本').click()
      await expect(page).toHaveURL(/#\/layout\/transfers\?/)
      expect(Object.fromEntries(new URLSearchParams(page.url().split('?')[1]))).toMatchObject({
        kind: 'dataset', visibility: 'private', resourceId: '8', versionId: '12', version: '5', source: 'workspace', name: dataset.name
      })
    })

    test('公开库回跳定位指定版本，成员只能使用，不能维护', async ({ page }) => {
      await files(page)
      await openLibrary(page)
      await page.route('**/api/instance/datasetLibrary?visibility=public', route => reply(route, {
        datasets: [registered], reviews: [], tasks: []
      }))
      await page.goto('/#/layout/datasets?versionId=91')
      await expect(page.getByText('/datasets/public/18/v1', { exact: true })).toBeVisible()
      await expect(page.getByText('原地登记', { exact: true })).toBeVisible()
      await expect(button(page, '创建实例')).toBeVisible()
      await expect(button(page, '删除数据集')).toHaveCount(0)
      await expect(button(page, '上传新版本')).toHaveCount(0)
      await expect(button(page, '申请公开')).toHaveCount(0)
      await button(page, 'train').click()
      await button(page, 'labels.md').click()
      await expect(page.getByText('合成标注 91')).toBeVisible()
      await expect(button(page, '保存')).toHaveCount(0)
    })

    test('查看驳回原因并仅为指定历史版本重新申请公开', async ({ page }) => {
      let submission
      await page.route('**/api/instance/datasetReview', route => {
        submission = route.request().postDataJSON()
        return reply(route, {})
      })
      await openPrivateLibrary(page, { reviews: [{ ...review, status: 'rejected', reason: '请补充授权' }] })
      await expect(page.getByText('请补充授权')).toBeVisible()
      await button(page, dataset.name).click()
      await page.getByLabel('选择版本').selectOption({ label: 'v1' })
      await button(page, '申请公开').click()
      await expect(page.getByRole('dialog', { name: '申请公开' })).toContainText('发布成功后会移除该版本的私有原件')
      expect(submission).toBeUndefined()
      await page.getByLabel('使用授权').fill('已补充授权')
      await button(page, '提交申请').click()
      await expect.poll(() => submission).toEqual({
        versionId: 11, source: review.source, license: '已补充授权', purpose: review.purpose, restrictions: review.restrictions
      })
    })
  })
}

test('原地登记的公开数据集仅可浏览，管理员也不能删除或同名追加', async ({ page }) => {
  await openPrivateLibrary(page)
  await page.route('**/api/instance/datasetLibrary?visibility=public', route => reply(route, {
    datasets: [registered], reviews: [], tasks: [],
    quota: { ...quota, datasetUsed: GiB, modelUsed: 0, used: GiB, remaining: 9 * GiB }
  }))
  await expect(button(page, '旧目录（版本未知）')).toBeVisible()
  await page.getByRole('tab', { name: '公开数据集' }).click()
  await expect(page.getByText('原地登记 · 只读')).toBeVisible()
  await expect(page.getByText('数据集文件 1.0 GB')).toBeVisible()
  await expect(page.getByText('模型文件 0 B')).toBeVisible()
  await expect(button(page, '旧目录（版本未知）')).toHaveCount(0)
  await button(page, '从工作目录导入').click()
  await page.getByLabel('数据集名称', { exact: true }).fill(registered.name)
  await expect(page.getByText(/同名数据集已原地登记/)).toBeVisible()
  await expect(button(page, '追加版本')).toHaveCount(0)
  await expect(button(page, '前往传输中心')).toBeDisabled()
  await page.keyboard.press('Escape')
  await button(page, registered.name).click()
  await expect(page.getByText('原地登记', { exact: true })).toBeVisible()
  for (const name of ['上传新版本', '删除此版本', '删除数据集', '上传']) {
    await expect(button(page, name)).toHaveCount(0)
  }
})

test('管理员只核验申请版本并批准公开', async ({ page }) => {
  await files(page)
  let decision
  const reviews = [review]
  await page.route('**/api/instance/datasetReview', route => {
    decision = route.request().postDataJSON()
    reviews[0] = { ...review, status: 'publishing' }
    return reply(route, reviews[0])
  })
  await openLibrary(page, { reviews })
  await button(page, '审核公开申请').click()
  await button(page, '核验申请').click()
  await button(page, 'train').click()
  const request = page.waitForRequest('**/api/datasets/files/content?*')
  await button(page, 'labels.md').click()
  expect(Object.fromEntries(new URL((await request).url()).searchParams)).toMatchObject({
    visibility: 'private', versionId: '11', reviewId: '19'
  })
  await expect(page.getByText('合成标注 11')).toBeVisible()
  await expect(page.getByRole('link', { name: '下载文件' })).toHaveCount(0)
  await button(page, '批准并发布').click()
  await expect.poll(() => decision).toEqual({ id: 19, action: 'approve', reason: '', background: true })
  await expect(page.getByText(/后台发布中，可关闭页面/)).toBeVisible()
  await expect(button(page, '核验申请')).toHaveCount(0)
})

test('管理员可重试发布，核验权限已收回', async ({ page }) => {
  let decision
  await page.route('**/api/instance/datasetReview', route => {
    decision = route.request().postDataJSON()
    return reply(route, {})
  })
  await openLibrary(page, { reviews: [{ ...review, status: 'failed', reason: '容量不足' }] })
  await button(page, '审核公开申请').click()
  await button(page, '处理发布失败').click()
  await expect(page.getByRole('region', { name: '在线文件管理器' })).toHaveCount(0)
  await button(page, '重试发布').click()
  await expect.poll(() => decision).toEqual({ id: 19, action: 'retry', reason: '', background: true })
})
