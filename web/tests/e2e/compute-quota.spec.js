import { expect, signIn, test } from './fixtures.js'

for (const width of [1440, 390]) {
  test(`admin manages account limits and previews CPU requests at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const limit = { instances: 5, running: 2, cpu: 16, memoryGiB: 32, gpu: 0 }
    const used = { instances: 1, running: 1, cpu: 8, memoryGiB: 16, gpu: 0 }
    const reserved = { instances: 0, running: 0, cpu: 0, memoryGiB: 0, gpu: 0 }
    const changes = []
    await page.route('**/api/instance/computeQuota*', route => {
      if (route.request().method() === 'PUT') changes.push(route.request().postDataJSON())
      const override = changes.at(-1)?.limit
      const account = { ownerId: 1, username: 'researcher', nickName: '研究员', used, reserved, limit: override || limit,
        override: Boolean(override), available: { instances: 4, running: 1, cpu: 8, memoryGiB: 16, gpu: 0 } }
      const fallback = { ...account, ownerId: 2, username: 'member', nickName: '  ', override: false, limit }
      return route.fulfill({ json: { code: 0, data: { default: limit, hasGPU: false, accounts: [account, fallback] } } })
    })
    await signIn(page)
    await page.goto('/#/layout/computeNode')
    await page.getByRole('button', { name: '计算配额' }).click()
    const drawer = page.getByRole('dialog', { name: '账号计算配额' })
    const names = drawer.locator('section strong[title]')
    await expect(names).toHaveText(['研究员', 'member'])
    const search = drawer.getByPlaceholder('按昵称、账号或 ID 筛选')
    await search.fill('2')
    await expect(names).toHaveText(['member'])
    for (const query of ['researcher', '研究']) {
      await search.fill(query)
      await expect(names).toHaveText(['研究员'])
    }
    await expect(drawer.getByText(/GPU/)).toHaveCount(0)
    await drawer.getByRole('button', { name: '设置个人额度' }).click()
    await expect(drawer.getByRole('heading', { name: '研究员 #1 的个人额度' })).toBeVisible()
    await drawer.getByRole('spinbutton', { name: 'CPU 核数' }).fill('6')
    await drawer.getByRole('button', { name: '保存个人额度' }).click()
    await expect(drawer.getByText('超额', { exact: true })).toBeVisible()
    await drawer.getByRole('button', { name: '恢复默认' }).click()
    await expect.poll(() => changes).toEqual([{ ownerId: 1, limit: { ...limit, cpu: 6 } }, { ownerId: 1, limit: null }])
    await page.goto('/#/layout/dashboard')
    await page.getByRole('link', { name: /新建实例/ }).click()
    const dialog = page.getByRole('dialog', { name: '新建实例' })
    await dialog.getByRole('combobox').first().click()
    await page.getByRole('option', { name: 'PyTorch 2.5' }).click()
    await dialog.getByText('预设规格', { exact: true }).click()
    await dialog.getByText('基础 CPU', { exact: true }).click()
    await expect(dialog.getByText('CPU 核数').locator('..')).toContainText('申请 4')
    await expect(dialog.getByText('CPU 核数').locator('..')).toContainText('可用 8')
  })
}
