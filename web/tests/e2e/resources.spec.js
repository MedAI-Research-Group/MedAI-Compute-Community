import { expect, signIn, test } from './fixtures.js'

for (const role of ['member', 'legacy']) test.describe(role, () => {
  test.use({ role })
  test('combined library respects the role on desktop and mobile', async ({ page }) => {
    const version = { id: 91, number: 1, reference: 'public:@v/91', fileCount: 20, size: 1024 }
    await page.route('**/api/instance/datasetLibrary?visibility=public', route => route.fulfill({
      json: { code: 0, data: { datasets: [{ id: 5, name: '影像样本', versions: [version] }] } }
    }))
    await page.route('**/api/models', route => route.fulfill({
      json: { code: 0, data: [{ id: 5, name: '分割网络', visibility: 'private', versions: [{ id: 31, version: 'v3' }] }] }
    }))
    await signIn(page)
    await page.getByRole('link', { name: '资源库' }).click()
    const cards = page.getByRole('region', { name: '资源库' })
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
    await expect(categoryLink).toHaveAttribute('href', '#/layout/datasets')
    await cards.getByRole('button', { name: '模型', exact: true }).click()
    await expect(categoryLink).toHaveAttribute('href', '#/layout/models')
    await cards.getByRole('button', { name: '刷新资源' }).click()
    await expect(cards.getByRole('article')).toHaveCount(1)
    await expect(cards.getByRole('link', { name: '分割网络' })).toBeVisible()
    expect(await page.evaluate(() => document.body.scrollWidth)).toBe(390)
  })
})

test('空资源库也可从分类进入对应的私有管理页', async ({ page }) => {
  await signIn(page)
  await page.getByRole('link', { name: '资源库' }).click()
  const library = page.getByRole('region', { name: '资源库' })
  await expect(library.getByRole('status')).toHaveText('暂无就绪版本')
  await library.getByRole('button', { name: '数据集', exact: true }).click()
  await library.locator('.el-select').filter({ has: page.getByRole('combobox', { name: '可见范围' }) }).click()
  await page.getByRole('option', { name: '私有', exact: true }).click()
  await expect(library.getByRole('link', { name: '管理数据集' })).toHaveAttribute('href', '#/layout/datasets?visibility=private')
  await library.getByRole('button', { name: '模型', exact: true }).click()
  await library.getByRole('link', { name: '管理模型' }).click()
  await expect(page.getByRole('tab', { name: '私有模型' })).toHaveAttribute('aria-selected', 'true')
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
