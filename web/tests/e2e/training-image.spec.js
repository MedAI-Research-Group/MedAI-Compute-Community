import { expect, signIn, test } from './fixtures.js'

test('镜像库展示独立验证范围、摘要、失败原因和基础镜像', async ({ page }) => {
  const digest = 'sha256:' + 'a'.repeat(64)
  const list = [
    { ID: 1, name: 'CPU', address: 'medai/python:3.12-slim', verification: { status: 'legacy', reason: '基础镜像，未验证训练环境' } },
    { ID: 2, name: '训练版本', address: digest, verification: {
      digest, status: 'passed', python: '3.11.10', cuda: '12.4', pytorch: '2.5.1+cu124', monai: '1.4.0', nodeId: 2, checkedAt: '2026-01-01T00:00:00Z'
    } },
    { ID: 3, name: '验证异常', verification: { status: 'failed', reason: 'MONAI 导入失败' } }
  ]
  await page.route('**/api/menu/getMenu', route => route.fulfill({ json: { code: 0, data: { menus: [
    { name: 'dashboard', meta: { title: '仪表盘' } }, { name: 'imageRegistry', meta: { title: '镜像库' } }
  ] } } }))
  await page.route('**/api/imageRegistry/getImageRegistryList*', route => route.fulfill({ json: { code: 0, data: { list, total: 3 } } }))
  await signIn(page)
  await page.goto('/#/layout/imageRegistry')
  const row = page.getByRole('row').filter({ hasText: '训练版本' })
  for (const item of ['Python 3.11.10', 'CUDA 12.4', 'PyTorch 2.5.1+cu124', 'MONAI 1.4.0', '节点 #2', digest, '2026', '合成数据']) {
    await expect(row).toContainText(item)
  }
  await expect(page.getByText('MONAI 导入失败')).toBeVisible()
  await expect(page.getByText('基础镜像，未验证训练环境')).toBeVisible()
})

test.describe('成员选择', () => {
  test.use({ role: 'member' })

  test('创建前查看已上架环境及适用节点', async ({ page }) => {
    const digest = 'sha256:' + 'b'.repeat(64)
    await page.route('**/api/instance/getInstanceDataSource*', route => route.fulfill({ json: { code: 0, data: {
      imageId: [{ value: 42, label: '预处理环境', verification: {
        digest, status: 'passed', python: '3.11.10', cuda: '12.4', pytorch: '2.5.1+cu124', monai: '1.4.0', nodeId: 7
      } }],
      specId: [], nodeId: [], userId: [], allNodes: []
    } } }))
    await signIn(page)
    await page.getByRole('link', { name: /新建容器/ }).first().click()
    const dialog = page.getByRole('dialog', { name: '新建容器' })
    await dialog.getByRole('combobox').first().click()
    await page.getByRole('option', { name: '预处理环境' }).click()
    await expect(dialog).toContainText('MONAI 1.4.0')
    await expect(dialog).toContainText('节点 #7')
    await expect(dialog).toContainText(digest)
  })
})
