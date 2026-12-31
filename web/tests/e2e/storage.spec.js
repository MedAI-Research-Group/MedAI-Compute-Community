import { expect, signIn, test } from './fixtures.js'

test('按版本显示硬盘、拦截已挂载和超额移动、提交空闲版本', async ({ page }) => {
  const versions = [
    { id: 12, number: 3, fileCount: 2, size: 120, storage: 'hdd', inPlace: true, mounts: [{ id: 3, name: '训练实例', status: 'running' }] },
    { id: 11, number: 2, fileCount: 1, size: 2 ** 40, storage: 'hdd' },
    { id: 10, number: 1, fileCount: 1, size: 260, storage: 'hdd' }
  ]
  const ssd = { total: 2 ** 40, available: 2 ** 39, private: 2 ** 39 }
  const requests = []
  await page.route('**/api/instance/datasetLibrary?visibility=public', route =>
    route.fulfill({ json: { code: 0, data: { ssd, datasets: [{ id: 8, name: '训练样本', versions }] } } }))
  await page.route('**/api/instance/datasetLibrary', route => {
    requests.push(route.request().postDataJSON())
    return route.fulfill({ json: { code: 0 } })
  })
  await signIn(page)
  await page.getByRole('link', { name: '资源库' }).click()
  const card = page.getByRole('article', { name: '训练样本' })
  await expect(card).toContainText('HDD 机械')
  await card.getByRole('button', { name: '移动存储' }).click()
  const dialog = page.getByRole('dialog', { name: '移动数据集' })
  const submit = dialog.getByRole('button', { name: '确认移至 SSD' })
  await expect(dialog).toContainText('训练实例')
  await expect(submit).toBeDisabled()
  await dialog.getByRole('combobox').selectOption('11')
  await expect(submit).toBeDisabled()
  await dialog.getByRole('combobox').selectOption('10')
  await submit.click()
  await expect(dialog).toHaveCount(0)
  expect(requests).toEqual([{ id: 8, action: 'storage', versionId: 10, storage: 'ssd' }])
  await page.getByRole('button', { name: '数据集', exact: true }).click()
  await page.getByRole('button', { name: '上传数据集' }).click()
  const disk = page.getByRole('button', { name: 'SSD 固态' })
  await disk.click()
  await expect(disk).toHaveAttribute('aria-pressed', 'true')
})
