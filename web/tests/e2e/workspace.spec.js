import { expect, metrics, signIn, test } from './fixtures.js'

test('dashboard shows all eight GPUs and fractional temperatures', async ({ page }) => {
  const gpus = Array.from({ length: 8 }, (_, index) => ({
    index, name: 'NVIDIA L20', memoryUsedMiB: 256, memoryTotalMiB: 46068,
    utilizationPercent: 12, temperatureC: 25.25 + index
  }))
  await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus } } }))
  await signIn(page)
  await expect(page.getByText('8 张 GPU', { exact: true })).toBeVisible()
  const status = page.getByRole('region', { name: 'GPU 状态' })
  await expect(status.getByText(/NVIDIA L20/)).toHaveCount(8)
  await expect(status.getByText('7 · NVIDIA L20')).toBeVisible()
  const last = status.getByRole('article', { name: 'GPU 7' })
  await expect(last).toContainText('32.25 °C')
  await expect(last).toContainText('44.7 / 45.0 GiB')
  await expect(status.getByText('待核实 8 张')).toBeVisible()
  await expect(status.getByText('可申请', { exact: true })).toHaveCount(0)
})

test.describe('group GPU dashboard', () => {
  test.use({ role: 'member' })
  for (const width of [1440, 390]) test('shows allocation, idle and available cards at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const gpus = Array.from({ length: 8 }, (_, index) => ({
      index, name: 'NVIDIA L20', memoryUsedMiB: index === 0 ? 1024 : 0, memoryTotalMiB: 46068,
      utilizationPercent: index === 0 ? 87 : 0, temperatureC: 32.25
    }))
    const gpuStatus = {
      0: { state: 'occupied', owner: '张三', seconds: 12360 }, 1: { state: 'idle', owner: '李四', seconds: 3600 },
      2: { state: 'free' }, 3: { state: 'reserved' }, 4: { state: 'unavailable' }, 5: { state: 'checking' },
      6: { state: 'external' }, 7: { state: 'failed' }
    }
    await page.route('**/api/system/hostMetrics', route => route.fulfill({ json: { code: 0, data: { ...metrics, gpus, gpuStatus } } }))
    await signIn(page)
    const panel = page.getByRole('region', { name: 'GPU 状态' })
    await expect(page.locator('details.system-details')).toHaveJSProperty('open', false)
    await expect(panel).toBeVisible()
    for (const text of ['共 8 张', '空闲 1 张', '占用 3 张', '已预留 1 张', '复验中 1 张', '复验失败 1 张', '不可用 1 张']) {
      await expect(panel.getByText(text, { exact: true })).toBeVisible()
    }
    const first = panel.getByRole('article', { name: 'GPU 0' })
    await expect(first).toContainText('张三')
    await expect(first).toContainText('3 小时 26 分钟')
    await expect(first).toContainText('44.0 / 45.0 GiB')
    const idle = panel.getByRole('article', { name: 'GPU 1' })
    await expect(idle).toContainText('李四')
    await expect(idle).toContainText('占用但闲置')
    await expect(idle).toContainText('不符合闲置公共卡申请条件')
    await expect(panel).toContainText('连续 30 分钟')
    await expect(first).toContainText('已分配 3 小时 26 分钟')
    await expect(idle).toContainText('已闲置至少 30 分钟')
    await expect(panel.getByRole('button', { name: '申请使用' })).toHaveCount(0)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(panel.getByRole('article', { name: 'GPU 5' })).toContainText('复验中')
    await expect(panel.getByRole('article', { name: 'GPU 7' })).toContainText('复验失败')
    await expect(panel.getByText('可申请', { exact: true })).toHaveCount(1)
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  })
})

test('dashboard loads the monitoring chart when it comes into view', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 360 })
  await signIn(page)
  const monitoring = page.locator('details.system-details')
  await expect(monitoring).toHaveJSProperty('open', true)
  const chart = page.getByRole('img', { name: '实时网络流量' })
  await expect(chart).toHaveAttribute('data-points', '1')
  const gauges = await monitoring.getByRole('region', { name: '主机资源用量' }).boundingBox()
  const gpu = await monitoring.getByRole('region', { name: 'GPU 状态' }).boundingBox()
  expect(gauges.y + gauges.height).toBeLessThanOrEqual(gpu.y)
  for (const name of ['系统信息', '监控']) {
    const section = await monitoring.getByRole('region', { name, exact: true }).boundingBox()
    expect(gpu.y + gpu.height).toBeLessThanOrEqual(section.y)
  }
  await expect(chart.locator('canvas')).toHaveCount(0)

  await chart.scrollIntoViewIfNeeded()
  await expect(chart.locator('canvas').first()).toBeVisible()
  await page.getByRole('button', { name: '磁盘 IO', exact: true }).click()
  const disks = page.getByRole('img', { name: '实时磁盘读写' })
  await expect(disks).toHaveAttribute('data-points', '1')
  await expect(disks.locator('canvas').first()).toBeVisible()
})

test('desktop shortcuts stay on the left and remain accessible when collapsed', async ({ page }) => {
  await signIn(page)
  const nav = page.getByRole('navigation', { name: '快捷导航' })
  const links = nav.locator('section').first().getByRole('link')
  await expect(links).toHaveText(['工作台', '开发环境', '工作目录', '资源库', '传输中心', '算力与配额'])
  await expect(nav.getByRole('button')).toHaveText(['系统运维'])
  const expanded = await nav.boundingBox()
  expect(expanded.x + expanded.width).toBeLessThanOrEqual((await page.getByRole('main').boundingBox()).x)
  expect((await links.nth(1).boundingBox()).y).toBeGreaterThan((await links.first().boundingBox()).y)
  await page.getByRole('button', { name: '收起侧栏' }).click()
  await expect(page.getByRole('button', { name: '展开侧栏' })).toBeVisible()
  expect((await nav.boundingBox()).width).toBeLessThan(expanded.width)
  await nav.getByRole('link', { name: '资源库' }).click()
  await expect(page.getByRole('region', { name: '资源库' })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('button', { name: '展开侧栏' })).toBeVisible()
})

test('administrator can navigate and keep the selected theme', async ({ page }) => {
  await signIn(page)
  await expect(page.getByRole('heading', { name: '成员算力看板' })).toBeVisible()
  await expect(page.getByRole('link', { name: '工作台', exact: true })).toHaveAttribute('aria-current', 'page')

  const cpu = page.getByRole('button', { name: 'CPU 详情', exact: true })
  await cpu.hover()
  await expect(page.getByText('CPU 测试节点', { exact: true })).toBeVisible()
  await page.getByRole('heading', { name: '工作台' }).hover()
  await expect(page.getByText('CPU 测试节点', { exact: true })).toBeHidden()

  const menu = page.getByRole('button', { name: '搜索页面' })
  await menu.click()
  await expect(menu).toHaveAttribute('aria-expanded', 'true')
  await expect(page.getByRole('dialog').getByRole('link', { name: '工作台' }).locator('svg')).toBeVisible()
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '切换深浅主题' }).click()
  await expect(page.locator('html')).toHaveClass(/\bdark\b/)
  await expect(menu).toHaveAttribute('aria-expanded', 'false')
  await expect(page.getByRole('dialog', { name: '搜索页面' })).toBeHidden()
  await page.keyboard.press('Control+k')
  const search = page.getByRole('dialog', { name: '搜索页面' })
  await search.getByRole('textbox', { name: '页面名称' }).fill('数据集')
  await search.getByRole('link', { name: '数据集' }).click()
  await expect(page.getByRole('heading', { name: '数据集库' })).toBeVisible()
  await page.getByRole('tab', { name: '私有数据集' }).click()
  await page.getByRole('button', { name: '旧目录（版本未知）' }).click()
  await expect(page.getByRole('button', { name: 'private-ecg', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'public-ecg', exact: true })).toBeHidden()
  await page.reload()
  await expect(page.getByRole('heading', { name: '数据集库' })).toBeVisible()
  await expect(page.locator('html')).toHaveClass(/\bdark\b/)
})

test('port forwarding is a single link inside the system menu', async ({ page }) => {
  await page.route('**/api/portForward/getServerIP', route => route.fulfill({ json: { code: 0, data: { ips: ['127.0.0.1'] } } }))
  await page.route('**/api/portForward/getPortForwardList*', route => route.fulfill({ json: { code: 0, data: { list: [], total: 0 } } }))
  await page.route('**/api/portForward/getAllForwarderStatus', route => route.fulfill({ json: { code: 0, data: { running_ids: [] } } }))
  await signIn(page)
  const nav = page.getByRole('navigation', { name: '快捷导航' })
  const group = page.getByRole('button', { name: '系统运维', exact: true })
  await group.click()
  const link = nav.getByRole('link', { name: '网络与端口' })
  await expect(link).toHaveCount(1)
  await group.click()
  await expect(link).toHaveCount(0)
  await group.click()
  await link.click()
  await expect(page).toHaveURL(/#\/layout\/portForward$/)
  await expect(page.getByRole('heading', { name: '网络与端口' })).toBeVisible()
})

test('administrator can open host file management and configure a container', async ({ page }) => {
  await signIn(page)
  await page.getByRole('button', { name: '系统运维', exact: true }).click()
  await page.getByRole('link', { name: '主机文件', exact: true }).click()
  await page.getByRole('button', { name: '整机文件管理' }).click()
  const files = page.getByRole('dialog', { name: '整机文件管理' })
  await expect(files.getByRole('link', { name: '打开整机文件' })).toHaveAttribute('href', 'http://127.0.0.1:19090/files')
  await page.keyboard.press('Escape')

  await page.getByRole('link', { name: '工作台', exact: true }).click()
  await page.getByRole('link', { name: /新建实例/ }).click()
  const container = page.getByRole('dialog', { name: '新建实例' })
  await expect(container.getByText('选择镜像', { exact: true })).toBeVisible()
  await container.getByRole('combobox').first().click()
  await page.getByRole('option', { name: 'PyTorch 2.5' }).click()
  await container.getByText('预设规格', { exact: true }).click()
  await expect(container.getByText('基础 CPU', { exact: true })).toBeVisible()
  await container.getByText('自定义规格', { exact: true }).click()
  await expect(container.getByRole('spinbutton', { name: 'CPU 核数' })).toBeVisible()

  await container.locator('label').filter({ has: page.getByRole('checkbox', { name: '挂载 public-ecg' }) }).click()
  const mounts = container.getByRole('list', { name: '容器挂载路径' })
  await expect(mounts.getByText('/datasets/public/public-ecg', { exact: true })).toBeVisible()
  await container.getByText('私有数据集', { exact: true }).click()
  await container.locator('label').filter({ has: page.getByRole('checkbox', { name: '挂载 private-ecg' }) }).click()
  await expect(mounts.getByText('/datasets/private/private-ecg', { exact: true })).toBeVisible()
  await expect(container.getByText('原有数据集', { exact: true })).toHaveCount(0)
  await container.getByRole('button', { name: '取消', exact: true }).click()
  await expect(container).toBeHidden()
})

const ssoLink = '/#/sso?code=' + 't'.repeat(43)

test.describe('disabled account', () => {
  test.use({ role: 'disabled' })
  test('cannot exchange its link or open a protected page', async ({ page }) => {
    await page.goto(ssoLink)
    await expect(page.getByRole('alert')).toContainText('账号已停用')
    await page.goto('/#/layout/instance?create=1')
    await expect(page).toHaveURL(/#\/login$/)
  })
})

for (const role of ['member', 'legacy', 'old-server', 'pre-lifecycle']) test.describe(role, () => {
  test.use({ role })

  test('limits SSH credentials to explicitly granted owners', async ({ page }) => {
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toContainText(['member', 'pre-lifecycle'].includes(role) ? '自助成员' : '只读成员')
    await expect(page.getByRole('link', { name: /新建实例/ })).toHaveCount(role === 'member' ? 1 : 0)

    await page.goto('/#/layout/instance?create=1')
    await expect(page).toHaveURL(/#\/layout\/instance$/)
    await expect(page.getByRole('button', { name: '新建实例' })).toHaveCount(role === 'member' ? 1 : 0)
    if (role === 'member') {
      await expect(page.getByRole('dialog', { name: '新建实例' })).toBeVisible()
      await page.keyboard.press('Escape')
    }
    await expect(page.getByRole('dialog', { name: '新建实例' })).toBeHidden()

    const instance = page.getByRole('row', { name: /existing-container/ })
    await expect(instance.getByRole('button', { name: '停止' })).toHaveCount(role === 'member' ? 1 : 0)
    if (!['member', 'pre-lifecycle'].includes(role)) {
      await expect(instance.getByRole('button', { name: 'SSH连接' })).toHaveCount(0)
      return
    }
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await instance.getByRole('button', { name: 'SSH连接' }).click()
    const connection = page.getByRole('dialog', { name: 'SSH连接' })
    await expect(connection.getByLabel('容器直连 SSH 命令')).toHaveValue('ssh -p 2222 inst-7@compute.test')
    await expect(connection.getByText('SHA256:test-personal-key')).toBeHidden()
    if (role === 'pre-lifecycle') {
      await expect(connection.getByText(/当前密码无法查看/)).toBeVisible()
      await expect(connection.getByText(/旧版自定义密码超过 72 个 UTF-8 字节/)).toBeVisible()
      await expect(connection.getByRole('button', { name: '显示密码' })).toHaveCount(0)
      await expect(connection.getByRole('button', { name: '复制命令和密码' })).toHaveCount(0)
    }
    await connection.getByRole('button', { name: '重置容器密码' }).click()
    await page.getByRole('button', { name: '保存密码' }).click()
    const credentials = page.getByRole('dialog', { name: '容器 SSH 凭据' })
    await expect(credentials.locator('input').last()).toHaveValue('OneTimePassword83')
    await expect(credentials.getByText(/以后可在/)).toBeVisible()
    await credentials.getByRole('button', { name: '完成' }).click()
    await expect(page.locator('input[value="OneTimePassword83"]')).toHaveCount(0)
  })
})

test.describe('saved SSH password', () => {
  test.use({ role: 'member' })

  test('legacy instances require both factors until the owner switches without rotating the password', async ({ page }) => {
    const requests = []
    await page.route('**/api/instance/resetPassword', route => {
      const data = route.request().postDataJSON()
      requests.push(data)
      return route.fulfill({ json: { code: 0, data: { id: 7, sshAuthMode: data.sshAuthMode } } })
    })
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await page.getByRole('button', { name: 'SSH连接' }).click()
    const dialog = page.getByRole('dialog', { name: 'SSH连接' })
    const advanced = dialog.getByRole('button', { name: '高级设置' })
    await expect(advanced).toHaveAttribute('aria-expanded', 'false')
    await expect(dialog.getByRole('radiogroup', { name: 'SSH 认证方式' })).toBeHidden()
    await expect(dialog.getByText('公钥 + 密码', { exact: true }).filter({ visible: true })).toBeVisible()
    await advanced.click()
    await expect(dialog.getByRole('radio', { name: '公钥 + 密码' })).toBeChecked()
    await expect(dialog.getByRole('table')).toHaveCount(0)
    await expect(dialog.getByLabel('容器直连 SSH 命令')).toHaveValue('ssh -p 2222 inst-7@compute.test')
    await dialog.getByText('仅公钥', { exact: true }).click()
    await advanced.click()
    await expect(dialog.getByText('未保存 · 仅公钥')).toBeVisible()
    expect(requests).toEqual([])
    await advanced.click()
    await dialog.getByRole('button', { name: '保存认证方式' }).click()
    await expect(dialog.getByRole('button', { name: '显示密码' })).toHaveCount(0)
    await expect(dialog.getByRole('button', { name: '复制命令和密码' })).toHaveCount(0)
    await expect(dialog.getByText('SHA256:test-personal-key')).toBeVisible()
    await dialog.getByText('仅密码', { exact: true }).click()
    await dialog.getByRole('button', { name: '保存认证方式' }).click()
    await expect(dialog.getByRole('button', { name: '显示密码' })).toBeVisible()
    await expect(dialog.getByText('SHA256:test-personal-key')).toHaveCount(0)
    expect(requests).toEqual(['key', 'password'].map(sshAuthMode => ({ ID: 7, sshAuthMode, modeOnly: true })))
  })

  test('retrieves only on click, copies, hides and retrieves again after reopening', async ({ page }) => {
    const requests = []
    await page.route('**/api/instance/revealPassword', route => {
      requests.push(route.request().postDataJSON())
      return route.fulfill({ json: { code: 0, data: { sshPassword: 'SavedPassword83' } } })
    })
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async text => { window.copied = text } }
    }))
    const connection = page.getByRole('dialog', { name: 'SSH连接' })
    const open = page.getByRole('button', { name: 'SSH连接' })
    const password = connection.getByLabel('容器 SSH 密码', { exact: true })
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    await expect(password).toHaveValue(/^•+$/)
    await connection.getByRole('button', { name: '复制命令', exact: true }).click()
    await expect.poll(() => page.evaluate(() => window.copied)).toBe('ssh -p 2222 inst-7@compute.test')
    expect(requests).toEqual([])
    const copyBoth = connection.getByRole('button', { name: '复制命令和密码' })
    const combined = 'SSH 命令：ssh -p 2222 inst-7@compute.test\n密码：SavedPassword83'
    await copyBoth.click()
    await expect.poll(() => page.evaluate(() => window.copied)).toBe(combined)
    await expect(password).toHaveValue(/^•+$/)
    expect(requests.splice(0)).toEqual([{ id: 7 }])
    await connection.getByRole('button', { name: '复制密码' }).click()
    await expect.poll(() => page.evaluate(() => window.copied)).toBe('SavedPassword83')
    await expect(password).toHaveValue(/^•+$/)
    expect(requests.splice(0)).toEqual([{ id: 7 }])
    await connection.getByRole('button', { name: '显示密码' }).click()
    await expect(password).toHaveValue('SavedPassword83')
    await copyBoth.click()
    await expect.poll(() => page.evaluate(() => window.copied)).toBe(combined)
    expect(requests).toEqual([{ id: 7 }])
    await connection.getByRole('button', { name: '复制密码' }).click()
    expect(await page.evaluate(() => window.copied)).toBe('SavedPassword83')
    await connection.getByRole('button', { name: '隐藏密码' }).click()
    await expect(password).toHaveValue(/^•+$/)
    await connection.getByRole('button', { name: '显示密码' }).click()
    await expect(password).toHaveValue('SavedPassword83')
    await page.keyboard.press('Escape')
    await expect(connection).toBeHidden()
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await open.click()
    await expect(password).toHaveValue(/^•+$/)
    expect(requests).toEqual([{ id: 7 }, { id: 7 }])
    await connection.getByRole('button', { name: '显示密码' }).click()
    await expect(password).toHaveValue('SavedPassword83')
    expect(requests).toHaveLength(3)
    expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toContain('SavedPassword83')
  })
})

test.describe('member on a phone', () => {
  test.use({ role: 'member', viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })

  test('registers and revokes a personal SSH key without selecting an instance', async ({ page }) => {
    const keys = []
    await page.route('**/api/instance/sshKeys', (route) => {
      const request = route.request()
      if (request.method() === 'POST' && request.postDataJSON().publicKey === 'ssh-ed25519 fixture') {
        keys.push({ id: 5, fingerprint: 'SHA256:phone-test' })
      }
      if (request.method() === 'DELETE' && request.postDataJSON().id === 5) keys.pop()
      return route.fulfill({ json: { code: 0, data: keys } })
    })
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: '个人 SSH 公钥' }).click()
    const dialog = page.getByRole('dialog', { name: '管理 SSH 公钥' })
    await dialog.getByLabel('OpenSSH 公钥').fill('ssh-ed25519 fixture')
    await dialog.getByRole('button', { name: '登记公钥' }).click()
    await expect(dialog.getByText('SHA256:phone-test')).toBeVisible()
    await dialog.getByRole('button', { name: '撤销' }).click()
    await page.locator('.el-popconfirm').getByRole('button', { name: '撤销' }).click()
    await expect(dialog.getByText('SHA256:phone-test')).toHaveCount(0)
  })

  test('can navigate and manage private datasets but cannot open admin pages', async ({ page }) => {
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toContainText('自助成员')
    expect(await page.locator('body').evaluate((body) => body.scrollWidth)).toBe(390)
    const nav = page.getByRole('navigation', { name: '快捷导航' })
    const toggleMenu = page.getByRole('button', { name: '打开主导航' })
    await toggleMenu.click()
    await expect(nav).toBeVisible()
    await expect(page.getByRole('button', { name: '系统运维', exact: true })).toHaveCount(0)
    await expect(nav.getByRole('link', { name: '网络与端口' })).toHaveCount(0)
    await nav.getByRole('link', { name: '资源库' }).click()
    await page.getByRole('button', { name: '数据集', exact: true }).click()
    await expect(page.getByRole('link', { name: '管理数据集', exact: true })).toHaveCount(0)
    await expect(toggleMenu).toHaveAttribute('aria-expanded', 'false')
    await page.goto('/#/layout/datasets')
    await expect(page.getByRole('heading', { name: '数据集库' })).toBeVisible()
    await expect(toggleMenu).toHaveAttribute('aria-expanded', 'false')
    await page.getByRole('tab', { name: '私有数据集' }).click()
    await page.getByRole('button', { name: '旧目录（版本未知）' }).click()
    await expect(page.getByRole('button', { name: 'private-ecg', exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: '上传', exact: true })).toHaveCount(0)

    await page.getByRole('tab', { name: '公开数据集' }).click()
    await expect(page.getByRole('button', { name: '旧目录（版本未知）' })).toHaveCount(0)
    await expect(page.getByRole('region', { name: '在线文件管理器' })).toHaveCount(0)
    await expect(page.getByRole('button', { name: '上传', exact: true })).toHaveCount(0)
    await page.goto('/#/layout/hostFiles')
    await expect(page).toHaveURL(/#\/layout\/dashboard$/)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
  })
})

test.describe('member lifecycle', () => {
  test.use({ role: 'member' })
  for (const width of [1440, 390]) test(`exports dependencies and opens a clean restore form at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const snapshot = { id: 'saved', imageId: 1, source: 'existing-container', bytes: 2048, created: '2026-01-01', digest: 'sha256:123abc' }
    await page.route('**/api/instance/dependencies?ID=7', route => route.fulfill({ json: { code: 0, data: 'probe==1.0' } }))
    await page.route('**/api/instance/snapshots*', route => route.fulfill({ json: { code: 0, data: route.request().method() === 'POST' ? snapshot : [snapshot] } }))
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    const row = page.getByRole('row', { name: /existing-container/ })
    await row.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await row.getByRole('button', { name: '保存环境' }).click()
    const dialog = page.getByRole('dialog', { name: '保存环境' })
    await expect(dialog).toContainText('删除')
    const download = page.waitForEvent('download')
    await dialog.getByRole('button', { name: '导出依赖清单' }).click()
    expect((await download).suggestedFilename()).toBe('requirements-7.txt')
    await dialog.getByRole('button', { name: '保存环境快照' }).click()
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: '我的快照' }).click()
    await page.getByRole('button', { name: '恢复为新实例' }).click()
    const form = page.getByRole('dialog', { name: '新建实例' })
    await expect(form).toContainText('来自 existing-container')
    await expect(form.getByPlaceholder(/请输入实例名称/)).toHaveValue('')
    await page.route('**/api/workDirectories/list', route => route.fulfill({ json: { code: 0, data: { directories: [] } } }))
    await page.route('**/api/instance/computeQuota?mine=true', route => route.fulfill({ json: { code: 0,
      data: { accounts: [{ used: {}, reserved: {}, limit: { cpu: 8 }, available: { cpu: 6 } }] } } }))
    await page.route('**/api/instance/getAvailableNodes*', route => route.fulfill({ json: { code: 0,
      data: [{ id: 9, name: 'CPU-09', availableCpu: 12, availableMemory: 24, availableSystemDisk: 8 }] } }))
    await page.route('**/api/instance/createInstance', route => route.fulfill({ json: { code: 7, msg: '测试拒绝' } }))
    await form.getByText('预设规格', { exact: true }).click()
    await form.getByText('基础 CPU', { exact: true }).click()
    await expect(form.getByText('已自动选择')).toBeVisible()
    await form.getByPlaceholder(/请输入实例名称/).fill('restore')
    const request = page.waitForRequest('**/api/instance/createInstance')
    await form.getByRole('button', { name: '创建实例' }).click()
    expect((await request).postDataJSON()).toMatchObject({ nodeId: 9, snapshotId: snapshot.id, creationRequestId: expect.stringMatching(/^[a-f0-9]{32}$/) })
  })

  test('shows the capacity shortfall when starting from details', async ({ page }) => {
    await page.route('**/api/instance/findInstance?ID=7', route => route.fulfill({ json: {
      code: 0, data: { ID: 7, userId: 1, name: 'existing-container', containerId: 'fixture', containerStatus: 'exited' }
    } }))
    await page.route('**/api/instance/startContainer?ID=7', route => route.fulfill({ json: {
      code: 7, msg: '节点资源不足：内存缺少 1 GiB，请稍后重试'
    } }))
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    await page.getByRole('row', { name: /existing-container/ }).getByRole('button', { name: '更多操作', exact: true }).first().click()
    await page.getByRole('row', { name: /existing-container/ }).getByRole('button', { name: '查看' }).click()
    await page.getByRole('dialog', { name: '查看' }).getByRole('button', { name: '启动' }).click()
    await expect(page.getByRole('dialog', { name: '启动失败' })).toContainText('内存缺少 1 GiB')
  })

  for (const width of [1440, 390]) test(`stop and review deletion at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await page.route('**/api/instance/stopContainer?ID=7', route => route.fulfill({ json: { code: 0 } }))
    await page.goto(ssoLink)
    await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
    await page.goto('/#/layout/instance')
    const row = page.getByRole('row', { name: /existing-container/ })
    await row.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await expect(row.getByRole('button', { name: '重启' })).toBeEnabled()
    await page.keyboard.press('Escape')
    await row.getByRole('button', { name: '停止' }).click()
    await page.getByRole('button', { name: '确定' }).click()
    await expect(page.getByText('停止成功')).toBeVisible()
    await row.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await row.getByRole('button', { name: '删除' }).click()
    const warning = page.getByRole('dialog', { name: '删除实例' })
    await expect(warning).toContainText(/依赖清单.*环境快照.*独立备份/)
    await expect(warning).toContainText(/可写层.*丢失/)
    await expect(warning).toContainText(/工作目录.*数据集.*保留/)
    await warning.getByRole('button', { name: '取消' }).click()
  })
})

test.describe('host availability during creation', () => {
  test.use({ role: 'member' })

  test('only a single eligible host is selected automatically', async ({ page }) => {
    const first = { id: 9, name: 'CPU-09', availableCpu: 12, availableMemory: 24, availableSystemDisk: 8 }
    const second = { ...first, id: 10, name: 'CPU-10' }
    let nodes = [first]
    await page.route('**/api/instance/getAvailableNodes*', route => route.fulfill({ json: { code: 0, data: nodes } }))
    await page.route('**/api/instance/computeQuota?mine=true', route => route.fulfill({ json: { code: 0,
      data: { accounts: [{ used: {}, reserved: {}, limit: { cpu: 8 }, available: { cpu: 6 } }] } } }))
    await page.route('**/api/workDirectories/list', route => route.fulfill({ json: { code: 0, data: { directories: [] } } }))
    await signIn(page)
    await page.getByRole('link', { name: /新建实例/ }).first().click()
    const dialog = page.getByRole('dialog', { name: '新建实例' })
    const create = dialog.getByRole('button', { name: '创建实例' })
    const refresh = dialog.getByRole('button', { name: '刷新', exact: true })
    await dialog.getByRole('combobox').first().click()
    await page.getByRole('option', { name: 'PyTorch 2.5' }).click()
    await dialog.getByText('预设规格', { exact: true }).click()
    await dialog.getByText('基础 CPU', { exact: true }).click()
    await dialog.getByPlaceholder(/请输入实例名称/).fill('host-test')
    await expect(create).toBeEnabled()

    nodes = [first, second]
    await dialog.getByText('自定义规格', { exact: true }).click()
    await expect(dialog.getByText('选择主机', { exact: true })).toBeVisible()
    await expect(create).toBeDisabled()
    await dialog.getByText('CPU-10', { exact: true }).click()
    await expect(create).toBeEnabled()

    nodes = []
    await refresh.click()
    await expect(dialog.getByText(/暂无满足条件的可用节点/)).toBeVisible()
    await expect(create).toBeDisabled()
    nodes = [first]
    await refresh.click()
    await expect(dialog.getByText('已自动选择')).toBeVisible()
    await expect(create).toBeEnabled()
  })
})

for (const width of [1440, 390]) test.describe('member creation at ' + width, () => {
  test.use({ role: 'member', viewport: { width, height: 844 }, isMobile: width === 390, hasTouch: width === 390 })
  test('creates with personal quota and displays credentials once', async ({ page }) => {
    const requests = []
    await page.route('**/api/workDirectories/list', route => route.fulfill({ json: { code: 0, data: { directories: [
      { ID: 12, nodeId: 9, name: '旧实验', reusable: true },
      { ID: 13, nodeId: 8, name: '其他节点', reusable: true },
      { ID: 14, nodeId: 9, name: '无法使用', reusable: false }
    ] } } }))
    await page.route('**/api/instance/getAvailableNodes*', route => route.fulfill({ json: { code: 0,
      data: [{ id: 9, name: 'CPU-09', availableCpu: 12, availableMemory: 24, availableSystemDisk: 8 }] } }))
    await page.route('**/api/instance/computeQuota?mine=true', route => route.fulfill({ json: { code: 0,
      data: { accounts: [{ used: {}, reserved: {}, limit: { cpu: 8 }, available: { cpu: 6 } }] } } }))
    await page.route('**/api/instance/createInstance', route => {
      requests.push(route.request().postDataJSON())
      return route.fulfill({ json: requests.length === 1 ? { code: 7, msg: '网络隔离服务不可用' } :
        { code: 0, data: { id: 8, sshCommand: 'ssh inst-8@test', initialSshPassword: 'CreatedPassword8' } } })
    })
    await page.goto(ssoLink)
    await expect(page.getByRole('region', { name: '个人计算配额' })).toContainText('可用 6')
    await page.getByRole('link', { name: /新建实例/ }).first().click()
    const dialog = page.getByRole('dialog', { name: '新建实例' })
    await dialog.getByRole('combobox').first().click()
    await page.getByRole('option', { name: 'PyTorch 2.5' }).click()
    await dialog.getByText('预设规格', { exact: true }).click()
    await dialog.getByText('基础 CPU', { exact: true }).click()
    await expect(dialog.getByText('CPU 核数').locator('..')).toContainText('可用 6')
    await expect(dialog.getByText('已自动选择')).toBeVisible()
    await expect(dialog.getByText('CPU-09')).toBeVisible()
    await dialog.getByText('新建工作目录', { exact: true }).click()
    await expect(page.getByRole('option', { name: /其他节点|无法使用/ })).toHaveCount(0)
    await page.getByRole('option', { name: /旧实验/ }).click()
    await dialog.getByPlaceholder(/请输入实例名称/).fill('member-job')
    const advanced = dialog.getByRole('button', { name: '高级设置' })
    await expect(advanced).toHaveAttribute('aria-expanded', 'false')
    await expect(dialog.getByText('仅公钥', { exact: true })).toBeHidden()
    await advanced.click()
    await expect(dialog.getByRole('radio', { name: '仅密码' })).toBeChecked()
    await dialog.getByText('仅公钥', { exact: true }).click()
    await expect(dialog.getByPlaceholder('留空时自动生成')).toBeHidden()
    await expect(dialog.getByText('SHA256:test-personal-key')).toBeVisible()
    await dialog.getByText('仅密码', { exact: true }).click()
    await expect(dialog.getByPlaceholder('留空时自动生成')).toBeVisible()
    await advanced.click()
    const create = dialog.getByRole('button', { name: '创建实例' })
    await create.click()
    expect(requests[0].sshAuthMode).toBe('password')
    expect(requests[0].workDirectoryId).toBe(12)
    await expect(dialog.getByRole('alert').filter({ hasText: '网络隔离服务不可用' })).toBeVisible()
    await expect(dialog.getByText('已自动选择')).toBeVisible()
    await create.click()
    const credentials = page.getByRole('dialog', { name: '容器 SSH 凭据' })
    await expect(credentials.locator('input').last()).toHaveValue('CreatedPassword8')
    expect(requests[0].creationRequestId).toMatch(/^[a-f0-9]{32}$/)
    expect(requests[1]).toMatchObject({ nodeId: 9, imageId: 1, specId: 1, mountedDatasets: [], creationRequestId: requests[0].creationRequestId })
    expect(requests[1]).not.toHaveProperty('userId')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: '新建实例' }).click()
    await expect(dialog.getByPlaceholder(/请输入实例名称/)).toHaveValue('')
    await expect(credentials).toBeHidden()
  })
})

test('登录后返回原页面并保留查询参数', async ({ page }) => {
  await page.goto('/#/layout/datasets?source=workspace')
  await expect(page).toHaveURL(/#\/login$/)
  await page.getByLabel('账号', { exact: true }).fill('ui-test')
  await page.getByLabel('密码', { exact: true }).fill('fixture-password')
  await page.getByRole('button', { name: '登录工作台' }).click()
  await expect(page).toHaveURL(/#\/layout\/datasets\?source=workspace$/)
  await expect(page.getByRole('heading', { name: '数据集库' })).toBeVisible()
})

test('临时菜单故障保留共享会话并允许原地重试', async ({ page }) => {
  await signIn(page)
  const marker = () => page.evaluate(() => localStorage.getItem('medai-tianqi-session'))
  const before = await marker()
  expect(before).toBeTruthy()
  await page.route('**/api/menu/getMenu', route => route.fulfill({ status: 503, json: { code: 7 } }), { times: 1 })
  await page.goto('/#/layout/datasets')
  await page.reload()
  const retry = page.getByRole('button', { name: '重试恢复' })
  await expect(retry).toBeVisible()
  expect(await marker()).toBe(before)
  await retry.click()
  await expect(page.getByRole('heading', { name: '数据集库' })).toBeVisible()
})

test.describe('只读成员数据集', () => {
  test.use({ role: 'legacy' })
  test('默认浏览公开库，私有库没有写入和传输入口', async ({ page }) => {
    await signIn(page)
    await page.goto('/#/layout/datasets')
    await expect(page.getByRole('tab', { name: '公开数据集' })).toHaveAttribute('aria-selected', 'true')
    await page.getByRole('tab', { name: '私有数据集' }).click()
    await expect(page.getByRole('button', { name: /创建数据集|从工作目录导入|传输中心|查看任务/ })).toHaveCount(0)
  })
})
