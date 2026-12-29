import { expect, signIn, test } from './fixtures.js'

test.use({ viewport: { width: 1720, height: 1000 } })

async function openUsers(page) {
  const student = { ID: 27, userName: 'student', nickName: '学生', enable: 1, pulseLinked: true, authorityId: 9002 }
  const authorities = [{ authorityId: 888, authorityName: '系统管理员' }, { authorityId: 9528, authorityName: '测试角色' }]
  const local = { ID: 28, userName: 'local', nickName: '独立账号', enable: 1, pulseLinked: false, authorityId: 888, authorities }
  const member = { ID: 29, userName: 'historical', nickName: '旧成员', enable: 1, pulseLinked: false, authorityId: 9002,
    authorities: [{ authorityId: 9002, authorityName: '自助成员' }], localSelfService: false }
  const writes = []
  await page.route('**/api/authority/getAuthorityList', route => route.fulfill({
    json: { code: 0, data: [...authorities, ...member.authorities] }
  }))
  await page.route('**/api/user/getUserList', route => route.fulfill({
    json: { code: 0, data: { list: [student, local, member], total: 3, page: 1, pageSize: 10 } }
  }))
  await page.route('**/api/user/{setUserAuthorities,setUserInfo}', route => {
    const body = route.request().postDataJSON()
    writes.push({ path: new URL(route.request().url()).pathname, body })
    const account = [student, local, member].find(item => item.ID === body.ID)
    if (typeof body.localSelfService === 'boolean') account.localSelfService = body.localSelfService
    if (body.authorityIds) account.authorityId = body.authorityIds[0]
    if (body.nickName) account.nickName = body.nickName
    if (body.enable) account.enable = body.enable
    return route.fulfill({ json: { code: 0 } })
  })
  await signIn(page)
  await page.getByRole('navigation', { name: '快捷导航' }).getByRole('link', { name: '用户与权限' }).click()
  const row = page.getByRole('row').filter({ hasText: 'student' })
  await expect(row).toContainText('自助成员')
  return { writes, row, student, drawer: page.getByRole('dialog') }
}

test('本地成员单独开通和撤销自助权限，取消确认不修改账号', async ({ page }) => {
  const { writes, row } = await openUsers(page)
  const member = page.getByRole('row').filter({ hasText: 'historical' })
  await expect(member).toContainText('当前只读')
  await expect(member).not.toContainText('自助成员')
  await expect(row.getByRole('button', { name: '开通自助' })).toHaveCount(0)
  const grant = member.getByRole('button', { name: '开通自助' })
  await grant.click()
  await page.getByRole('button', { name: '取消', exact: true }).click()
  expect(writes).toHaveLength(0)
  await grant.click()
  await page.getByRole('button', { name: '确认开通' }).click()
  await expect(member).toContainText('自助成员')
  await page.reload()
  await member.getByRole('button', { name: '撤销自助' }).click()
  await page.getByRole('button', { name: '确认撤销' }).click()
  await expect(member).toContainText('当前只读')
  expect(writes.map(w => w.body)).toEqual([{ ID: 29, localSelfService: true }, { ID: 29, localSelfService: false }])
})

async function openRoleOptions(page, container) {
  // Element Plus displays the selected label over its readonly input.
  await container.locator('.el-select').filter({ has: page.getByRole('combobox') }).click()
  await expect(page.getByRole('option')).toHaveText(['管理员', '自助成员', '只读成员'])
}

async function chooseRole(page, container, name) {
  await openRoleOptions(page, container)
  await page.getByRole('option', { name, exact: true }).click()
}

test('列表改选一次替换绑定账号的唯一角色，刷新后仍生效', async ({ page }) => {
  const { writes, row } = await openUsers(page)
  await openRoleOptions(page, row)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('option')).toHaveCount(0)
  expect(writes).toEqual([])
  await chooseRole(page, row, '管理员')
  await expect(row).toContainText('管理员')
  await expect(page.getByText('角色设置成功')).toBeVisible()
  expect(writes).toEqual([{ path: '/api/user/setUserAuthorities', body: { ID: 27, authorityIds: [888] } }])
  await page.reload()
  await expect(row).toContainText('管理员')
  await row.getByRole('button', { name: '编辑' }).click()
  await expect(page.getByRole('dialog')).toContainText('管理员')
})

test('列表按服务端复查结果显示角色，未生效时不提示成功', async ({ page }) => {
  const { row } = await openUsers(page)
  let request
  await page.route('**/api/user/setUserAuthorities', route => {
    request = route.request().postDataJSON()
    return route.fulfill({ json: { code: 0 } })
  })
  await chooseRole(page, row, '只读成员')
  await expect(page.getByText('角色变更未生效，请核对当前角色')).toBeVisible()
  expect(request).toEqual({ ID: 27, authorityIds: [9001] })
  await expect(row).toContainText('自助成员')
  await expect(page.getByText('角色设置成功')).toHaveCount(0)
})

test('切换绑定账号的启用状态不提交角色', async ({ page }) => {
  const { row, writes } = await openUsers(page)
  await row.getByRole('switch').press('Space')
  await expect(page.getByText('禁用成功')).toBeVisible()
  expect(writes).toHaveLength(1)
  expect(writes[0]).toMatchObject({ path: '/api/user/setUserInfo', body: { ID: 27, enable: 2 } })
  expect(writes[0].body).not.toHaveProperty('authorityIds')
})

test('独立账号编辑资料时保留多角色', async ({ page }) => {
  const { writes, drawer } = await openUsers(page)
  const row = page.getByRole('row').filter({ hasText: 'local' })
  await row.getByRole('button', { name: '编辑' }).click()
  await expect(drawer).toContainText('系统管理员')
  await expect(drawer).toContainText('测试角色')
  await drawer.getByLabel('昵称').fill('独立账号甲')
  await drawer.getByRole('button', { name: /确\s*定/ }).click()
  await expect(drawer).toBeHidden()
  await expect(row).toContainText('独立账号甲')
  expect(writes).toHaveLength(1)
  expect(writes[0]).toMatchObject({ path: '/api/user/setUserInfo', body: { ID: 28, nickName: '独立账号甲', authorityIds: [888, 9528] } })
})

test('编辑回显列表角色，取消和仅改昵称不提交角色，确认后才任命', async ({ page }) => {
  const { writes, row, drawer, student } = await openUsers(page)
  const edit = row.getByRole('button', { name: '编辑' })
  const save = drawer.getByRole('button', { name: /确\s*定/ })
  await edit.click()
  await expect(drawer).toContainText('自助成员')
  await chooseRole(page, drawer, '管理员')
  await drawer.getByRole('button', { name: /取\s*消/ }).click()
  await expect(drawer).toBeHidden()
  expect(writes).toEqual([])

  await edit.click()
  await expect(drawer).toContainText('自助成员')
  await drawer.getByLabel('昵称').fill('学生甲')
  await save.click()
  await expect(drawer).toBeHidden()
  expect(writes).toHaveLength(1)
  expect(writes[0]).toMatchObject({ path: '/api/user/setUserInfo', body: { ID: 27, nickName: '学生甲' } })
  expect(writes[0].body).not.toHaveProperty('authorityIds')
  expect(writes[0].body).not.toHaveProperty('enable')

  await edit.click()
  await chooseRole(page, drawer, '管理员')
  student.enable = 2 // Another administrator disabled the account while the editor was open.
  expect(writes).toHaveLength(1)
  await save.click()
  await expect(drawer).toBeHidden()
  expect(writes).toHaveLength(2)
  expect(writes[1]).toMatchObject({ path: '/api/user/setUserInfo', body: { ID: 27, authorityIds: [888] } })
  expect(writes[1].body).not.toHaveProperty('enable')
  await expect(row).toContainText('管理员')
  await expect(row.getByRole('switch')).not.toBeChecked()
  await page.reload()
  await edit.click()
  await expect(drawer).toContainText('管理员')
  await drawer.getByRole('switch').press('Space')
  await save.click()
  await expect(drawer).toBeHidden()
  expect(writes[2].body.enable).toBe(1)
  expect(writes[2].body).not.toHaveProperty('authorityIds')
  await expect(row.getByRole('switch')).toBeChecked()
})

for (const entry of ['列表', '编辑']) {
  for (const failure of ['后端拒绝', '网络中断']) {
    test(entry + '遇到' + failure + '时提示原因并保留原角色', async ({ page }) => {
      const { row, drawer } = await openUsers(page)
      const editing = entry === '编辑'
      const endpoint = editing ? 'setUserInfo' : 'setUserAuthorities'
      const message = failure === '后端拒绝' ? '无权分配该角色' : '请求失败，请重试'
      await page.route('**/api/user/' + endpoint, route => failure === '后端拒绝'
        ? route.fulfill({ json: { code: 7, msg: message } })
        : route.abort('failed'))
      if (editing) await row.getByRole('button', { name: '编辑' }).click()
      await chooseRole(page, editing ? drawer : row, '只读成员')
      if (editing) await drawer.getByRole('button', { name: /确\s*定/ }).click()
      await expect(page.getByText(message)).toBeVisible()
      await expect(row).toContainText('自助成员')
      if (editing) await expect(drawer).toContainText('自助成员')
      await expect(page.getByText(/角色设置成功|编辑成功/)).toHaveCount(0)
    })
  }
}

test('禁用失败不会把启用中的账号显示为已禁用', async ({ page }) => {
  const { row } = await openUsers(page)
  await page.route('**/api/user/setUserInfo', route => route.fulfill({ json: { code: 7, msg: '未能禁用账号' } }))
  await row.locator('.el-switch').click()
  await expect(page.getByText('未能禁用账号')).toBeVisible()
  await expect(row.getByRole('switch')).toBeChecked()
})

test('窄屏取消固定操作列，恢复桌面宽度后重新固定', async ({ page }) => {
  const { row } = await openUsers(page)
  const cell = row.locator('td').last()
  await expect(cell).toHaveCSS('position', 'sticky')
  for (const width of [360, 390, 430]) {
    await page.setViewportSize({ width, height: 844 })
    await expect(cell).not.toHaveCSS('position', 'sticky')
    await expect(row).toContainText('student')
  }
  await page.setViewportSize({ width: 1720, height: 1000 })
  await expect(cell).toHaveCSS('position', 'sticky')
})
