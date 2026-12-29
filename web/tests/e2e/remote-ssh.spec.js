import { expect, signIn, test } from './fixtures.js'

const row = { ID: 7, userId: 1, name: 'liver-seg', containerId: 'run-a', containerStatus: 'running', hasWorkspace: true }
const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const target = {
  host: 'gateway.test', port: 2222, fingerprint: 'SHA256:example', ownerId: 1, instanceId: 7,
  username: 'inst-7-0123456789abcdef0123456789abcdef', ready: true
}

async function enter(page, info = target, instance = row) {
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
    await expect(dialog.getByLabel('SSH 配置')).toHaveValue(/PreferredAuthentications password/)
    await expect(dialog.getByRole('link', { name: '打开 VS Code' })).toHaveAttribute('href',
      `vscode://vscode-remote/ssh-remote+medai-${target.username}/data`)
  })

  test('cannot request SSH settings for another owner', async ({ page }) => {
    await enter(page, target, { ...row, userId: 2 })
    await page.getByRole('tab', { name: '全部实例' }).click()
    const other = page.getByRole('row', { name: /liver-seg/ })
    await expect(other).toBeVisible()
    await expect(other.getByRole('button', { name: /SSH连接|VS Code/ })).toHaveCount(0)
  })
})

test('configure Remote-SSH and open only the authorized workspace', async ({ page }) => {
  const open = await enter(page)
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
  await expect(dialog).toContainText('个人 SSH 公钥')
  await expect(dialog).toContainText('实例密码')
  await expect(dialog).toContainText('SHA256:example')
  const config = dialog.getByLabel('SSH 配置')
  await expect(config).toHaveValue(/Host medai-inst-7-0123456789abcdef0123456789abcdef\s+HostName gateway.test\s+Port 2222\s+User inst-7-0123456789abcdef0123456789abcdef\s+IdentityFile ~\/.ssh\/id_ed25519/)
  const launch = dialog.getByRole('link', { name: '打开 VS Code' })
  await expect(launch).toHaveAttribute('href', 'vscode://vscode-remote/ssh-remote+medai-inst-7-0123456789abcdef0123456789abcdef/data')
  await expect(dialog.getByRole('button', { name: '网页文件' })).toBeEnabled()
})

test('a changed run cancels launch and replaces the configuration', async ({ page }) => {
  const info = { ...target }
  const open = await enter(page, info)
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const launch = page.getByRole('link', { name: '打开 VS Code' })
  await expect(launch).toBeVisible()
  info.username = 'inst-7-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
  // Block the browser default independently of the app. No desktop handler is started.
  await launch.evaluate(link => link.addEventListener('click', event => event.preventDefault()))
  await launch.click()
  await expect(page.getByRole('dialog')).toContainText('配置已变化')
  await expect(launch).toHaveAttribute('href', /aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\/data$/)
})

test('an invalid gateway cannot inject SSH options into a copied profile', async ({ page }) => {
  const open = await enter(page, { ...target, host: 'gateway.test\n    ProxyCommand unexpected' })
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByLabel('SSH 配置')).toHaveCount(0)
  await expect(dialog.getByRole('link', { name: '打开 VS Code' })).toHaveCount(0)
  await expect(dialog.getByLabel('连接信息')).not.toHaveValue(/ProxyCommand/)
})

test('remembered setup rechecks key availability on reopening and can be cleared', async ({ page }) => {
  const info = { ...target }
  const open = await enter(page, info)
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  const remember = page.getByRole('checkbox', { name: /已配置/ })
  await remember.check()
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  info.ready = false
  info.reason = '请先登记个人 SSH 公钥，再重新打开。'
  await page.reload()
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await open.click()
  await expect(page.getByRole('dialog')).toContainText(info.reason)
  await expect(page.getByRole('link', { name: '打开 VS Code' })).toHaveCount(0)
  await expect(remember).toBeChecked()
  await remember.uncheck()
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
    Object.assign(info, target, { reason: '' })
    Object.assign(state, row)
    await page.reload()
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    await expect(dialog.getByLabel('SSH 配置')).toHaveValue(/Host medai-inst-7-/)
    await expect(dialog.getByRole('link', { name: '打开 VS Code' })).toHaveCount(0)
    await expect(dialog.getByRole('button', { name: '复制配置' })).toBeEnabled()
  })
})

for (const sshAuthMode of ['password', 'key']) {
  test('Remote-SSH honors ' + sshAuthMode + ' authentication from the latest response', async ({ page }) => {
    const open = await enter(page, { ...target, sshAuthMode })
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    const dialog = page.getByRole('dialog', { name: 'VS Code Remote-SSH' })
    const config = dialog.getByLabel('SSH 配置')
    if (sshAuthMode === 'password') {
      await expect(config).toHaveValue(/PubkeyAuthentication no\s+PreferredAuthentications password/)
      await expect(config).not.toHaveValue(/IdentityFile/)
      await expect(dialog).toContainText('无需登记公钥')
    } else {
      await expect(config).toHaveValue(/IdentityFile.*\s+IdentitiesOnly yes\s+PreferredAuthentications publickey\s/)
      await expect(dialog).not.toContainText('实例密码')
    }
    await expect(dialog.getByRole('link', { name: '打开 VS Code' })).toBeVisible()
  })
}
