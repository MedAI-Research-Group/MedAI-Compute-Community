import { test, expect } from './fixtures.js'

test.use({ role: 'member', trace: 'off' })

test('account menu shows the compute login and only offers first setup when eligible', async ({ page }) => {
  let saved = false
  await page.route('**/api/user/localPassword', async route => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON()
      saved = body.username === 'mp_admin' && body.password === 'fixture-password'
      return route.fulfill({ json: { code: saved ? 0 : 7 } })
    }
    return route.fulfill({ json: { code: 0, data: { username: 'mp_admin', canSet: !saved, hasPassword: saved } } })
  })
  await page.goto('/#/sso?code=' + 't'.repeat(43))
  const open = async () => {
    await page.getByRole('button', { name: '打开个人菜单' }).first().click()
    await page.getByRole('menuitem', { name: '算力登录密码' }).click()
  }
  await open()
  const dialog = page.getByRole('dialog', { name: '算力登录密码' })
  await expect(dialog).toContainText('mp_admin')
  await dialog.getByLabel('新密码', { exact: true }).fill('fixture-password')
  await dialog.getByLabel('确认新密码').fill('different')
  await dialog.getByRole('button', { name: '设置密码' }).click()
  await expect(page.getByText('两次输入的密码不一致')).toBeVisible()
  expect(saved).toBe(false)
  await dialog.getByLabel('确认新密码').fill('fixture-password')
  await dialog.getByRole('button', { name: '设置密码' }).click()
  await expect(dialog).toBeHidden()
  await open()
  await expect(dialog).toContainText('已设置算力登录密码')
  await expect(dialog.locator('input')).toHaveCount(0)
})
