import { expect, signIn, test } from './fixtures.js'

test('missing route bundle lets the user stay or reload into the requested page', async ({ page }) => {
  await page.route('**/api/workDirectories/list**', route => route.fulfill({
    json: { code: 0, data: { directories: [], diskBytes: 0 } }
  }))
  await page.route('**/api/workDirectories/copies', route => route.fulfill({ json: { code: 0, data: [] } }))
  await signIn(page)
  await page.getByRole('link', { name: '算力节点' }).click()
  await expect(page.getByRole('heading', { name: '算力节点' })).toBeVisible()

  let missing = true
  await page.route('**/assets/workDirectories-*.js', route => missing
    ? route.fulfill({ status: 404, contentType: 'text/plain', body: 'missing' })
    : route.fallback())
  const link = page.getByRole('link', { name: '工作目录' })
  const prompt = page.getByRole('dialog', { name: '页面资源加载失败' })
  await link.click()
  await expect(prompt).toBeVisible()
  await prompt.getByRole('button', { name: '暂不刷新' }).click()
  await expect(page).toHaveURL(/#\/layout\/computeNode$/)
  await link.click()
  await expect(prompt).toBeVisible()
  missing = false
  await prompt.getByRole('button', { name: '刷新并打开' }).click()
  await expect(page.getByRole('heading', { name: '工作目录' })).toBeVisible()
  await expect(page).toHaveURL(/#\/layout\/workDirectories$/)
})
