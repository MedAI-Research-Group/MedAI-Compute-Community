import { expect, signIn, test } from './fixtures.js'

const reply = (route, data) => route.fulfill({ json: { code: 0, data } })

test('管理页按 UUID 定位设备，按账号定位配额', async ({ page }) => {
  const devices = ['GPU-abc', 'GPU-xyz'].map((uuid, index) => ({ uuid, index, name: 'L20', state: index ? 'available' : 'reserved', utilization: 0 }))
  await page.route('**/api/instance/gpuInventory', route => reply(route, [{ id: 5, name: 'gpu-01', cards: devices, available: 2, count: 2 }]))
  await page.route('**/api/instance/computeQuota*', route => reply(route, { hasGPU: true, accounts: [
    { ownerId: 1, username: 'one', used: {}, available: {}, reserved: {} },
    { ownerId: 2, username: 'two', used: {}, available: {}, reserved: {} }
  ] }))
  await page.route('**/api/instance/systemDisk', route => reply(route, { configured: true, accounts: [{ ownerId: 2, reservedGiB: 15, limitGiB: 100 }] }))
  await page.route('**/api/instance/storageQuota', route => reply(route, { accounts: [{ ownerId: 2, workspace: { usedBytes: 0, limitGiB: 500 }, private: { usedBytes: 0, unlimited: true } }] }))
  await signIn(page)
  await page.getByRole('link', { name: 'GPU 管理' }).click()
  const states = page.getByRole('group', { name: '设备状态' })
  await states.getByRole('button', { name: '临时保留' }).click()
  await expect(page.locator('article.device')).toContainText('GPU-abc')
  await expect(page.locator('article.device')).toContainText('0%')
  await states.getByRole('button', { name: '全部' }).click()
  await page.getByRole('textbox', { name: '搜索 GPU' }).fill('xyz')
  await page.getByRole('button', { name: '核验与隔离' }).click()
  const drawer = page.getByRole('dialog', { name: '本地 GPU 核验' })
  await expect(drawer).toContainText('GPU-xyz')
  await expect(drawer).not.toContainText('GPU-abc')
  await page.keyboard.press('Escape')
  await expect(drawer).toBeHidden()
  await page.getByRole('link', { name: '配额管理' }).click()
  await page.getByRole('button', { name: '修改默认额度' }).click()
  await expect(page.getByRole('heading', { name: '默认额度', exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: '账号计算配额' })).toBeHidden()
  await page.getByRole('textbox', { name: '搜索账号' }).fill('two')
  const account = page.getByRole('main').locator('.accounts .account')
  await expect(account).toHaveCount(1)
  await expect(account).toContainText('two #2')
  await expect(account).toContainText('15 GiB / 100 GiB')
  await expect(account).toContainText('500 GiB')
  await expect(account).toContainText('无上限')
  await account.getByRole('button', { name: '计算', exact: true }).click()
  const quota = page.getByRole('dialog', { name: '账号计算配额' })
  await expect(quota).toContainText('two')
  await expect(quota).not.toContainText('one')
  await expect(quota.getByRole('button', { name: '设置默认额度' })).toHaveCount(0)
})

test('从工作台进入运维总览，追踪审计时同步浏览器历史', async ({ page }) => {
  await signIn(page)
  await page.getByRole('button', { name: '运维总览', exact: true }).click()
  await page.getByRole('link', { name: /关联事件/ }).click()
  await expect(page.getByLabel('请求 ID')).toHaveValue('audit-request-7')
  const request = page.waitForRequest(r => r.url().includes('/hostSystem/audit?') && r.url().includes('account=27'))
  await page.goto('/#/layout/hostAudit?account=27')
  await request
  await expect(page.getByLabel('账号 ID')).toHaveValue('27')
  await expect(page.getByLabel('动作')).toHaveValue('')
  await expect(page.getByLabel('结果')).toHaveValue('')
  await page.goBack()
  await expect(page.getByLabel('请求 ID')).toHaveValue('audit-request-7')
})

test('规格检查仅查询容量，完整表格保留复制、关联和镜像新版本', async ({ page }) => {
  const list = row => ({ list: [row], page: 1, pageSize: 10, total: 1 })
  await page.route('**/api/productSpec/getProductSpecList*', route => reply(route, list({
    ID: 4, name: '单卡开发', cpuCores: 8, memoryGb: 16, systemDiskGb: 50, gpuCount: 1, isOnShelf: true
  })))
  await page.route('**/api/imageRegistry/getImageRegistryList*', route => reply(route, list({
    ID: 5, name: '基础环境', address: 'local/env:1', isOnShelf: true
  })))
  await page.route('**/api/instance/specCapacity?specId=4', route => reply(route, [
    { id: 1, name: 'gpu-01', availableCpu: 12, availableGpu: 0, gpuCount: 4, availableMemory: 16, availableSystemDisk: 40, reason: '显卡不足' }
  ]))
  await signIn(page)
  const admissions = []
  page.on('request', r => { if (r.url().includes('getAvailableNodes')) admissions.push(r.url()) })
  await page.getByRole('link', { name: '产品规格' }).click()
  for (const table of [false, true]) {
    if (table) await page.getByRole('button', { name: '完整表格与批量操作' }).click()
    await page.getByRole('button', { name: '可用性检查' }).click()
    const dialog = page.getByRole('dialog', { name: '规格可用性检查' })
    await expect(dialog).toContainText('显卡不足')
    await expect(dialog).toContainText('GPU 0 / 4 张 · CPU 12 核 · 内存 16 GiB · 系统盘 40 GiB')
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
  }
  expect(admissions).toEqual([])
  await expect(page.getByRole('button', { name: '关联实例' })).toBeVisible()
  await page.getByRole('button', { name: '复制为新规格' }).click()
  await expect(page.getByRole('dialog').getByPlaceholder('请输入名称')).toHaveValue('单卡开发 副本')
  await page.goto('/#/layout/imageRegistry')
  await page.getByRole('button', { name: '完整表格与批量操作' }).click()
  await page.getByRole('button', { name: '登记新版本' }).click()
  await expect(page.getByRole('dialog').getByPlaceholder('请输入名字')).toHaveValue('基础环境 新版本')
})

test('账号详情展示审批关系，授权面板独立打开', async ({ page }) => {
  await page.route('**/api/user/getUserList*', route => reply(route, { list: [
    { ID: 9, userName: 'learner', authorityId: 9002, enable: 1, localSelfService: true, authorities: [] }
  ], total: 1, page: 1, pageSize: 10 }))
  await page.route('**/api/authority/getAuthorityList*', route => reply(route, []))
  await page.route('**/api/instance/gpuGrant', route => reply(route, {
    admin: true, rows: [], reviewers: [{ teacherId: 2, memberId: 9 }],
    accounts: [{ ownerId: 2, username: 'teacher', grantEligible: true }, { ownerId: 9, username: 'learner', grantEligible: true }]
  }))
  await signIn(page)
  await page.getByRole('link', { name: '用户与权限' }).click()
  await page.getByRole('button', { name: 'learner' }).click()
  const details = page.getByRole('dialog', { name: '账号详情' })
  await expect(details).toContainText('审批教师 · teacher')
  await details.getByRole('button', { name: '教师审批授权' }).click()
  await expect(details).toBeHidden()
  const grant = page.getByRole('dialog', { name: '教师审批授权' })
  await expect(grant.getByRole('combobox', { name: '教师账号' })).toBeVisible()
  await expect(grant.getByText('申请限时额度')).toHaveCount(0)
})

test.describe('普通成员', () => {
  test.use({ role: 'member' })
  test('不得通过导航或直达路由访问管理页面', async ({ page }) => {
    await signIn(page)
    await expect(page.getByRole('link', { name: 'GPU 管理' })).toHaveCount(0)
    for (const name of ['gpuAdmin', 'quotaAdmin', 'opsOverview']) {
      await page.goto('/#/layout/' + name)
      await expect(page).toHaveURL(/#\/layout\/dashboard$/)
    }
  })
})
