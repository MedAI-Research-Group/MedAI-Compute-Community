import { expect, signIn, test } from './fixtures.js'

const ssoLink = '/#/sso?code=' + 'a'.repeat(43)

test('an expired launch clears the previous account and allows password login', async ({ page, context }) => {
  await signIn(page)
  await context.addCookies([{
    name: 'medai_tianqi_session', value: 'previous', domain: 'compute.test', path: '/api', httpOnly: true
  }])
  await page.route('**/api/jwt/jsonInBlacklist', route => route.fulfill({
    headers: { 'Set-Cookie': 'medai_tianqi_session=; Max-Age=0; Path=/api; HttpOnly' },
    json: { code: 0 }
  }))
  await page.route('**/api/base/sso/exchange', route => route.fulfill({
    status: 401, json: { code: 7, msg: '免登链接已过期或已使用' }
  }))

  await page.goto(ssoLink)
  await expect(page.getByRole('alert')).toContainText('已过期')
  await expect(page).toHaveURL(/#\/sso$/)
  expect(await context.cookies()).toEqual([])
  await page.getByRole('link', { name: '普通登录' }).click()
  await expect(page).toHaveURL(/#\/login$/)
  await page.reload()
  await signIn(page)
})

test.describe('member launch', () => {
  test.use({ role: 'member' })

  for (const retry of [false, true]) test(retry
    ? 'a fresh link in the same tab replaces a rejected link'
    : 'a signed-in browser switches accounts and cannot replay the launch', async ({ page }) => {
    await signIn(page)
    await page.route('**/api/jwt/jsonInBlacklist', route => route.fulfill({ status: 401, json: { code: 7 } }))
    if (retry) {
      await page.goto('/#/sso?code=bad')
      await expect(page.getByRole('alert')).toContainText('无效')
      await expect(page).toHaveURL(/#\/sso$/)
    }

    const user = { ID: 2, uuid: 'new-account', nickName: '新成员', authorityId: 9002, computeRole: 'member' }
    await page.route('**/api/base/sso/exchange', route => route.fulfill({ json: { code: 0, data: { user } } }))
    await page.route('**/api/user/getUserInfo', route => route.fulfill({ json: { code: 0, data: { userInfo: user } } }))
    await page.goto(ssoLink)
    await expect(page).toHaveURL(/#\/layout\/dashboard$/)
    await expect(page.getByText('新成员', { exact: true })).toBeVisible()
    await expect(page.getByText('课题组成员', { exact: true })).toHaveCount(0)
    await page.reload()
    await expect(page.getByText('新成员', { exact: true })).toBeVisible()
    await page.route('**/api/base/sso/exchange', route => route.fulfill({
      status: 401, json: { code: 7, msg: '免登链接已使用' }
    }))
    await page.goto(ssoLink)
    await expect(page.getByRole('alert')).toContainText('已使用')
    await page.getByRole('link', { name: '普通登录' }).click()
    await expect(page.getByRole('heading', { name: '登录算力工作空间' })).toBeVisible()
  })
})

test('does not show a dashboard when the browser session belongs to another account', async ({ page }) => {
  await signIn(page)
  await page.route('**/api/jwt/jsonInBlacklist', route => route.fulfill({ json: { code: 0 } }))
  await page.route('**/api/base/sso/exchange', route => route.fulfill({
    json: { code: 0, data: { user: { ID: 2, uuid: 'different', nickName: '其他成员', authorityId: 9002 } } }
  }))
  await page.goto(ssoLink)
  await expect(page.getByRole('alert')).toContainText('账号')
  await page.goto('/#/layout/dashboard')
  await expect(page).toHaveURL(/#\/login$/)
})
