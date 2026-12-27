import { expect, signIn, test } from './fixtures.js'

for (const role of ['member', 'admin']) {
  test.describe(role, () => {
    test.use({ role })
    test('storage quota distinguishes hard limits from estimates', async ({ page }) => {
      const workspace = { limitGiB: 2, enforced: true, activeBytes: 1024, idleBytes: 2048, usedBytes: 3072, remainingBytes: 2147480576 }
      const estimate = { limitGiB: 3, enforced: false, reason: '未启用项目配额', usedBytes: 123 }
      const data = { accounts: [{ ownerId: 1, username: 'ui-test', workspace, private: estimate }], defaults: { workspace: 2, private: 3 }, public: estimate }
      const saved = []
      await page.route('**/api/workDirectories/**', route => route.fulfill({ json: {
        code: 0, data: route.request().url().includes('/copies') ? [] : { directories: [], members: [], diskBytes: 0 }
      } }))
      await page.route('**/api/instance/storageQuota', route => {
        if (route.request().method() === 'PUT') saved.push(route.request().postDataJSON())
        return route.fulfill({ json: { code: 0, data } })
      })
      await signIn(page)
      await page.getByRole('link', { name: '工作目录', exact: true }).click()
      if (role === 'member') await page.setViewportSize({ width: 390, height: 844 })
      await page.getByRole('button', { name: '存储配额' }).click()
      const panel = page.getByRole('dialog', { name: '持久存储配额' })
      await expect(panel.getByText('硬配额生效')).toBeVisible()
      await expect(panel.getByText('仅统计')).toHaveCount(2)
      await expect(panel.getByText(/活动 1.0 KB · 闲置 2.0 KB/)).toBeVisible()
      const save = panel.getByRole('button', { name: '保存个人额度' })
      if (role === 'admin') {
        await save.first().click()
        await expect.poll(() => saved).toEqual([{ kind: 'workspace', ownerId: 1, limitGiB: 2 }])
      } else {
        await expect(save).toHaveCount(0)
      }
    })
  })
}
