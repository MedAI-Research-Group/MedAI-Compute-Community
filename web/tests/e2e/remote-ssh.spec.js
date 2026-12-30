import { expect, signIn, test } from './fixtures.js'

const row = { ID: 7, userId: 1, name: 'liver-seg', containerId: 'run-a', containerStatus: 'running', hasWorkspace: true }
const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const target = {
  host: 'gateway.test', port: 2222, fingerprint: 'SHA256:example', ownerId: 1, instanceId: 7,
  username: 'inst-7-0123456789abcdef0123456789abcdef', ready: true
}

function expectedURI({ host, username, port }) {
  const authority = Buffer.from(JSON.stringify({ hostName: username + '@' + host, port })).toString('hex')
  return `vscode://vscode-remote/ssh-remote+${authority}/data`
}
const launches = page => page.evaluate(() => window.vscodeLaunches)

async function enter(page, info = target, instance = row) {
  await page.addInitScript(() => {
    // Capture the actual launch before the browser hands off to a desktop app.
    window.vscodeLaunches = []
    const click = HTMLAnchorElement.prototype.click
    HTMLAnchorElement.prototype.click = function () {
      if (this.protocol === 'vscode:') window.vscodeLaunches.push(this.href)
      else click.call(this)
    }
  })
  await page.route('**/api/workDirectories/list*', route => ok(route, { directories: [] }))
  await page.route('**/api/instance/getInstanceList*', route => ok(route, { list: [instance], total: 1 }))
  await page.route('**/api/instance/remoteSSH?ID=7', route => ok(route, info))
  await signIn(page)
  await page.goto('/#/layout/instance')
  return page.getByRole('row', { name: /liver-seg/ }).getByRole('button', { name: 'VS Code', exact: true })
}

test.use({ role: 'member' })
test.describe('administrator', () => {
  test.use({ role: 'admin' })
  test('opens VS Code from the SSH dialog for an owned instance', async ({ page }) => {
    await enter(page, { ...target, sshAuthMode: 'password' }, { ...row, sshAuthMode: 'password' })
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await page.getByRole('row', { name: /liver-seg/ }).getByRole('button', { name: 'SSH连接' }).click()
    await page.getByRole('dialog', { name: 'SSH连接' }).getByRole('button', { name: 'VS Code' }).click()
    const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
    await expect(dialog).toBeVisible()
    expect(await launches(page)).toEqual([expectedURI(target)])
    await dialog.locator('summary').click()
    await expect(dialog.getByLabel('SSH 配置')).toHaveValue(/PreferredAuthentications password/)
  })

  test('cannot request SSH settings for another owner', async ({ page }) => {
    await enter(page, target, { ...row, userId: 2 })
    await page.getByRole('tab', { name: '全部实例' }).click()
    const other = page.getByRole('row', { name: /liver-seg/ })
    await expect(other).toBeVisible()
    await expect(other.getByRole('button', { name: /SSH连接|VS Code/ })).toHaveCount(0)
  })
})

test('first click opens the authorized workspace without a local SSH alias', async ({ page }) => {
  const open = await enter(page)
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
  await expect(dialog.getByText('liver-seg', { exact: true })).toBeVisible()
  await expect(dialog.getByText('/data', { exact: true })).toBeVisible()
  await expect(dialog.getByText('请在 VS Code 中使用 SSH 密钥并输入实例密码')).toBeVisible()
  await expect(dialog).toContainText('SHA256:example')
  expect(await launches(page)).toEqual([expectedURI(target)])
  await expect(dialog.getByRole('checkbox')).toHaveCount(0)
  await expect(dialog.getByLabel('SSH 配置')).toBeHidden()
  await dialog.locator('summary').click()
  const config = dialog.getByLabel('SSH 配置')
  await expect(config).toHaveValue(/Host medai-inst-7-0123456789abcdef0123456789abcdef\s+HostName gateway.test\s+Port 2222\s+User inst-7-0123456789abcdef0123456789abcdef\s+IdentityFile ~\/.ssh\/id_ed25519/)
  await expect(dialog.getByRole('button', { name: '网页文件' })).toBeEnabled()
})

test('a changed run cancels launch and replaces the configuration', async ({ page }) => {
  const info = { ...target }
  const open = await enter(page, info)
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const launch = page.getByRole('button', { name: '重新打开 VS Code' })
  await expect(launch).toBeVisible()
  info.username = 'inst-7-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
  await launch.click()
  await expect(page.getByRole('dialog')).toContainText('配置已变化')
  expect(await launches(page)).toEqual([expectedURI(target)])
  await launch.click()
  await expect.poll(() => launches(page)).toEqual([expectedURI(target), expectedURI(info)])
})

test('an invalid gateway cannot inject SSH options into a copied profile', async ({ page }) => {
  const open = await enter(page, { ...target, host: 'gateway.test\n    ProxyCommand unexpected' })
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByLabel('SSH 配置')).toHaveCount(0)
  expect(await launches(page)).toEqual([])
  await expect(dialog.getByLabel('连接信息')).not.toHaveValue(/ProxyCommand/)
})

test('every click rechecks key availability and uses the latest run', async ({ page }) => {
  const info = { ...target }
  const open = await enter(page, info)
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  await expect.poll(() => launches(page)).toEqual([expectedURI(target)])
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  info.ready = false
  info.reason = '请先登记个人 SSH 公钥，再重新打开。'
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  await expect(page.getByRole('dialog')).toContainText(info.reason)
  expect(await launches(page)).toEqual([expectedURI(target)])
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  Object.assign(info, { ready: true, reason: '', username: 'inst-7-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb' })
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  await expect.poll(() => launches(page)).toEqual([expectedURI(target), expectedURI(info)])
})

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true })
  test('copy gateway details without launching an app while stopped and after startup', async ({ page }) => {
    const state = { ...row, containerStatus: 'exited' }
    const info = { ...target, username: '', ready: false, reason: '请先启动实例' }
    const open = await enter(page, info, state)
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
    await expect(dialog).toContainText('请先启动实例')
    await expect(dialog.getByLabel('连接信息')).toHaveValue(/gateway.test:2222.*\/data/)
    await expect(dialog.getByRole('button', { name: '网页文件' })).toBeEnabled()
    await expect(dialog.getByRole('button', { name: '网页终端' })).toBeDisabled()
    expect(await launches(page)).toEqual([])
    Object.assign(info, target, { reason: '' })
    Object.assign(state, row)
    await page.reload()
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    await expect(dialog.getByLabel('SSH 配置')).toHaveValue(/Host medai-inst-7-/)
    expect(await launches(page)).toEqual([])
    await expect(dialog.getByRole('button', { name: '复制配置' })).toBeEnabled()
  })
})

for (const sshAuthMode of ['password', 'key']) {
  test('Remote-SSH honors ' + sshAuthMode + ' authentication from the latest response', async ({ page }) => {
    const open = await enter(page, { ...target, sshAuthMode })
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
    const prompt = sshAuthMode === 'password' ? '请在 VS Code 中输入实例密码' : '请在 VS Code 中使用本机 SSH 密钥登录'
    await expect(dialog.getByText(prompt, { exact: true })).toBeVisible()
    await expect(dialog.getByText('打不开 VS Code？')).toBeVisible()
    await expect(dialog.getByRole('button', { name: '复制配置' })).toBeHidden()
    await dialog.locator('summary').click()
    const config = dialog.getByLabel('SSH 配置')
    if (sshAuthMode === 'password') {
      await expect(config).toHaveValue(/PubkeyAuthentication no\s+PreferredAuthentications password/)
      await expect(config).not.toHaveValue(/IdentityFile/)
      await expect(dialog).toContainText('无需登记公钥')
    } else {
      await expect(config).toHaveValue(/IdentityFile.*\s+IdentitiesOnly yes\s+PreferredAuthentications publickey\s/)
      await expect(dialog).not.toContainText('实例密码')
    }
    expect(await launches(page)).toEqual([expectedURI(target)])
  })
}
