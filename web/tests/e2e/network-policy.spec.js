import { expect, signIn, test } from './fixtures.js'

test('administrator can inspect, grant and revoke a research service exception', async ({ page }) => {
  await page.route('**/api/menu/getMenu', route => route.fulfill({ json: { code: 0, data: { menus: [
    { name: 'dashboard', meta: { title: '仪表盘' } },
    { name: 'hostMonitor', meta: { title: '监控' } }
  ] } } }))
  await page.route('**/api/hostSystem/monitor*', route => route.fulfill({ json: { code: 0, data: { points: [] } } }))
  const target = { ip: '192.0.2.10', port: 8443 }
  const changes = []
  await page.route('**/api/hostSystem/networkPolicy', async route => {
    const request = route.request()
    if (request.method() !== 'GET') changes.push([request.method(), request.postDataJSON()])
    await route.fulfill({ json: { code: 0, data: {
      ready: true, dns: '192.0.2.53', mirror: '192.0.2.80',
      exceptions: changes.length === 1 ? [target] : null
    } } })
  })
  await signIn(page)
  await page.goto('/#/layout/hostMonitor')
  await expect(page.getByRole('heading', { name: '宿主机监控' })).toBeVisible()
  await page.getByRole('button', { name: '实例网络策略' }).click()
  const dialog = page.getByRole('dialog', { name: '实例网络策略' })
  await expect(dialog.getByText(/192\.0\.2\.53/)).toBeVisible()
  await dialog.getByRole('textbox', { name: '服务 IPv4' }).fill(target.ip)
  await dialog.getByRole('spinbutton', { name: 'TCP 端口' }).fill('8443')
  await dialog.getByRole('button', { name: '添加例外' }).click()
  await expect(dialog.getByText('192.0.2.10:8443')).toBeVisible()
  await dialog.getByRole('button', { name: '撤回' }).click()
  await expect(dialog.getByText('暂无科研服务例外')).toBeVisible()
  expect(changes).toEqual([['POST', target], ['DELETE', target]])
})
