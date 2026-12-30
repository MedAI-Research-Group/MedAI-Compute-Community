import { expect, signIn, test } from './fixtures.js'

test('admins can warm and clean up a private editor package without exposing a download URL', async ({ page }) => {
  const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
  await page.route('**/api/menu/getMenu', route => ok(route, { menus: [
    { name: 'dashboard', meta: { title: '仪表盘' } },
    { name: 'hostMonitor', meta: { title: '监控' } }
  ] }))
  await page.route('**/api/hostSystem/monitor*', route => ok(route, { points: [] }))
  const versions = []
  const commit = 'a'.repeat(40)
  await page.route('**/api/hostSystem/devComponents', route => {
    const req = route.request()
    if (req.method() !== 'GET') expect(req.postDataJSON()).toEqual({ commit })
    if (req.method() === 'POST') versions.push({ commit, version: '1.151.1', state: 'ready', users: 2, active: 0, bytes: 209715200 })
    if (req.method() === 'DELETE') versions.pop()
    return ok(route, { enabled: true, limit: 6, versions })
  })
  await signIn(page)
  await page.goto('/#/layout/hostMonitor')
  await page.getByRole('button', { name: '开发环境组件' }).click()
  const panel = page.getByRole('dialog', { name: '开发环境组件' })
  await expect(panel).toContainText('暂无缓存')
  const input = panel.getByRole('textbox', { name: 'VS Code 提交 ID' })
  const submit = panel.getByRole('button', { name: '预缓存' })
  await input.fill('../invalid')
  await expect(submit).toBeDisabled()
  await input.fill(commit)
  await submit.click()
  await expect(panel).toContainText('1.151.1')
  await expect(panel).toContainText('2 人使用')
  await expect(panel.getByRole('link')).toHaveCount(0)
  await panel.getByRole('button', { name: '清理缓存' }).click()
  await page.getByRole('button', { name: '清理', exact: true }).click()
  await expect(panel).toContainText('暂无缓存')
})
