import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

async function openCreation(page, reference) {
  await page.route('**/api/models', route => route.fulfill({ json: { code: 0, data: [
    { id: 1, name: '分割基线', visibility: 'public', versions: [{ id: 66, version: 'v4', size: 100, mountPath: '/models/public/1/v4' }] }
  ] } }))
  await page.route('**/api/instance/computeQuota?mine=true', route => route.fulfill({ json: { code: 0,
    data: { accounts: [{ used: {}, reserved: {}, limit: { cpu: 8 }, available: { cpu: 6 } }] } } }))
  await page.route('**/api/instance/datasetLibrary?*', route => {
    const visibility = new URL(route.request().url()).searchParams.get('visibility')
    const datasets = visibility === 'private'
      ? [{ id: 7, name: '分割', visibility, versions: [
          { id: 124, number: 2, reference: 'private:@v/124', target: '/datasets/private/7/v2' },
          { id: 123, number: 1, reference: 'private:@v/123', target: '/datasets/private/7/v1' }
        ] }]
      : [{ id: 8, name: '对照', visibility, versions: [
          { id: 125, number: 3, reference: 'public:@v/125', target: '/datasets/public/8/v3' }
        ] }]
    return route.fulfill({ json: { code: 0, data: { datasets, tasks: [], reviews: [],
      quota: { total: 1024, used: 100, reserved: 0, remaining: 924 } } } })
  })
  await page.route('**/api/instance/getAvailableNodes*', route => route.fulfill({ json: { code: 0,
    data: [{ id: 9, name: 'CPU-09', availableCpu: 12, availableMemory: 24, availableSystemDisk: 8 }] } }))
  await page.route('**/api/workDirectories/list', route => route.fulfill({ json: { code: 0, data: { directories: [] } } }))
  await signIn(page)
  if (reference) {
    await page.goto('/#/layout/instance?create=1&datasetReference=' + encodeURIComponent(reference))
  } else {
    await page.goto('/#/layout/datasets')
    await page.getByRole('tab', { name: '私有数据集' }).click()
    await page.getByRole('button', { name: '分割', exact: true }).click()
    await page.getByLabel('选择版本').selectOption({ label: 'v1' })
    await page.getByRole('button', { name: '创建实例', exact: true }).click()
  }
  const dialog = page.getByRole('dialog', { name: '新建实例' })
  await dialog.getByRole('combobox').first().click()
  await page.getByRole('option', { name: 'PyTorch 2.5' }).click()
  await dialog.getByText('预设规格', { exact: true }).click()
  await dialog.getByText('基础 CPU', { exact: true }).click()
  await dialog.getByPlaceholder(/请输入实例名称/).fill('dataset-test')
  await expect(dialog.getByText('已自动选择')).toBeVisible()
  return dialog
}

for (const width of [1440, 390]) {
  test('预选私有历史版本并同时挂载公开版本和旧目录 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await page.route('**/api/instance/createInstance', route => route.fulfill({ json: { code: 7, msg: '测试拒绝' } }))
    const dialog = await openCreation(page)
    const mounts = dialog.getByRole('list', { name: '容器挂载路径' })
    await expect(mounts).toContainText('/datasets/private/7/v1')
    await expect(dialog.getByRole('checkbox', { name: '挂载 分割 v1' })).toBeChecked()
    await expect(dialog.getByRole('checkbox', { name: '挂载 分割 v2' })).not.toBeChecked()
    await dialog.getByText('公开数据集', { exact: true }).click()
    await dialog.getByRole('checkbox', { name: '挂载 对照 v3' }).check()
    await dialog.locator('label').filter({ has: page.getByRole('checkbox', { name: '挂载 public-ecg' }) }).click()
    await expect(mounts).toContainText('/datasets/public/8/v3')
    await expect(mounts).toContainText('版本未知')
    await dialog.getByText('分割基线 · 公开', { exact: true }).click()
    const request = page.waitForRequest('**/api/instance/createInstance')
    await dialog.getByRole('button', { name: '创建实例' }).click()
    const payload = (await request).postDataJSON()
    expect(payload.mountedDatasets.sort()).toEqual(['private:@v/123', 'public:@v/125', 'public:public-ecg'])
    expect(payload.modelVersionIds).toEqual([66])
  })
}

test('预选失效后禁止提交，直到主动移除', async ({ page }) => {
  const dialog = await openCreation(page, 'private:@v/999')
  const mounts = dialog.getByRole('list', { name: '容器挂载路径' })
  await expect(mounts).toContainText('预选数据集版本不可用')
  const submit = dialog.getByRole('button', { name: '创建实例' })
  await expect(submit).toBeDisabled()
  await mounts.getByRole('button', { name: '移除' }).click()
  await expect(submit).toBeEnabled()
})

test('实例详情按原绑定显示历史版本、实际路径及旧目录', async ({ page }) => {
  await page.route('**/api/instance/findInstance?ID=7', route => route.fulfill({ json: {
    code: 0, data: {
      ID: 7, userId: 1, name: 'existing-container', containerId: 'fixture', containerStatus: 'exited',
      mountedDatasets: ['private:@v/123', 'public:public-ecg'],
      datasetBindings: [{ reference: 'private:@v/123', target: '/datasets/private/7/v1', version: 'v1' }]
    }
  } }))
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('row', { name: /existing-container/ }).getByRole('button', { name: '更多操作', exact: true }).first().click()
  await page.getByRole('row', { name: /existing-container/ }).getByRole('button', { name: '查看' }).click()
  const detail = page.getByRole('dialog', { name: '查看' })
  await expect(detail).toContainText('/datasets/private/7/v1 · v1 · 只读')
  await expect(detail).toContainText('/datasets/public/public-ecg · 版本未知 · 只读')
})
