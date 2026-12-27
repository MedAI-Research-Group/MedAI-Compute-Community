import { expect, test } from './fixtures.js'

const compute = process.env.VITE_MEDAI_COMPUTE_ORIGIN
const pulse = process.env.VITE_MEDAI_PULSE_URL
test.describe('configured weekly login', () => {
  test.skip(!compute || !pulse, 'Only configured releases offer weekly credentials')
  test.use({ baseURL: compute || 'http://compute.test', role: 'member' })

  test('only Pulse receives the password and Compute exchanges a single code', async ({ page }) => {
    const calls = []
    await page.route('**/api/compute-platform/login', route => {
      calls.push([route.request().url(), route.request().postDataJSON()])
      return route.fulfill({ headers: { 'Access-Control-Allow-Origin': compute }, json: { code: 'w'.repeat(43) } })
    })
    page.on('request', req => {
      if (req.url().endsWith('/api/base/sso/exchange') || req.url().endsWith('/api/base/login')) {
        calls.push([req.url(), req.postDataJSON()])
      }
    })
    await page.goto('/#/login')
    await expect(page.getByRole('button', { name: '周报账号' })).toHaveAttribute('aria-pressed', 'true')
    await page.getByLabel('账号', { exact: true }).fill('ui-test')
    await page.getByLabel('密码', { exact: true }).fill('weekly-test')
    await page.getByRole('button', { name: '登录工作台' }).click()
    await expect(page).toHaveURL(/#\/layout\/dashboard$/)
    expect(calls).toEqual([
      [new URL('/api/compute-platform/login', pulse).href, { username: 'ui-test', password: 'weekly-test' }],
      [compute + '/api/base/sso/exchange', { code: 'w'.repeat(43) }]
    ])
  })

  test('failed weekly login never falls through to the local account', async ({ page }) => {
    let local = 0
    let weekly = 0
    page.on('request', req => { if (req.url().endsWith('/api/base/login')) local++ })
    await page.route('**/api/compute-platform/login', route => {
      weekly++
      return route.fulfill({ status: 401, headers: { 'Access-Control-Allow-Origin': compute }, json: {} })
    })
    await page.goto('/#/login')
    const name = page.getByLabel('账号', { exact: true })
    const password = page.getByLabel('密码', { exact: true })
    await name.fill('ui-test')
    await password.fill('weekly-test')
    await page.getByRole('button', { name: '登录工作台' }).click()
    await expect(page.getByRole('alert')).toContainText('周报账号或密码错误')
    expect(local).toBe(0)
    await password.fill('must-clear')
    await page.getByRole('button', { name: '独立账号' }).click()
    await expect(password).toHaveValue('')
    await expect(name).toHaveValue('')
    await name.fill('ui-test')
    await password.fill('local-test')
    await page.getByRole('button', { name: '登录工作台' }).click()
    await expect(page).toHaveURL(/#\/layout\/dashboard$/)
    expect(local).toBe(1)
    expect(weekly).toBe(1)
  })
})
