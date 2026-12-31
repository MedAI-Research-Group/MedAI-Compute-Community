// Drive the built web app against the real packaged compute service.
// Route just as the deployment proxy does: serve web assets and strip /api.
import { chromium, expect } from '@playwright/test'
import { resolve, sep } from 'node:path'
import { readFileSync } from 'node:fs'

const { origin, code, password, owner, role } = JSON.parse(readFileSync(0, 'utf8'))
const root = resolve(process.env.PLAYWRIGHT_WEB_ROOT)
const browser = await chromium.launch()
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(12000)
  await page.route('**/*', async route => {
    const url = new URL(route.request().url())
    if (url.origin !== origin) return route.abort()
    if (url.pathname.startsWith('/api/')) {
      url.pathname = url.pathname.slice(4)
      return route.fulfill({ response: await route.fetch({ url: url.href }) })
    }
    const file = resolve(root, '.' + (url.pathname === '/' ? '/index.html' : url.pathname))
    if (!file.startsWith(root + sep)) return route.abort()
    return route.fulfill({ path: file })
  })
  if (code) {
    await page.goto(origin + '/#/sso?code=' + code)
  } else {
    await page.goto(origin + '/#/login')
    await page.getByLabel('账号', { exact: true }).fill('offline-test')
    await page.getByLabel('密码', { exact: true }).fill(password)
    await page.getByRole('button', { name: '登录工作台' }).click()
  }
  await expect(page).toHaveURL(/#\/layout\/dashboard$/)
  await expect(page.getByRole('heading', { level: 1, name: /^工作台/ })).toBeVisible()
  const current = await page.evaluate(async () => {
    const res = await fetch('/api/user/getUserInfo')
    const { data } = await res.json()
    return data.userInfo
  })
  expect(current.userName).toBe('offline-test')
  expect(current.computeRole).toBe(role)
  if (role === 'admin') {
    await page.getByRole('navigation', { name: '快捷导航' }).getByRole('link', { name: '用户与权限' }).click()
    const row = page.getByRole('row').filter({ hasText: 'offline-test' })
    await expect(row.getByRole('combobox')).toBeVisible()
    await expect(row).toContainText('管理员')
  } else {
    expect(current.canManageInstances).toBe(true)
  }
  expect(current.ID).toBeGreaterThan(0)
  if (owner) expect(current.ID).toBe(owner)
  if (!owner) {
    await page.getByRole('button', { name: '打开个人菜单' }).first().click()
    await page.getByRole('menuitem', { name: '算力登录密码' }).click()
    const dialog = page.getByRole('dialog', { name: '算力登录密码' })
    await expect(dialog).toContainText('offline-test')
    await dialog.getByLabel('新密码', { exact: true }).fill(password)
    await dialog.getByLabel('确认新密码').fill(password)
    await dialog.getByRole('button', { name: '设置密码' }).click()
    await expect(dialog).toBeHidden()
  }
  process.stdout.write(JSON.stringify(current.ID))
} finally {
  await browser.close()
}
