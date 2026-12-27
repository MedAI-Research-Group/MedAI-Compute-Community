import { expect, signIn, test } from './fixtures.js'

for (const role of ['member', 'legacy', 'old-server']) test.describe(role, () => {
  test.use({ role })
  for (const mobile of [false, true]) test('manage files in ' + (mobile ? 'idle directory on phone' : 'stopped instance'), async ({ page }) => {
    const group = mobile ? 'workDirectories' : 'instance'
    const id = mobile ? 12 : 7
    const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
    const entries = []
    await page.route('**/api/instance/getInstanceList**', route => ok(route, {
      list: [{ ID: id, userId: 1, name: 'stopped', containerStatus: 'exited', hasWorkspace: true }], total: 1
    }))
    await page.route('**/api/workDirectories/list**', route => ok(route, {
      directories: [{ ID: id, ownerId: 1, name: 'idle', instances: [] }], diskBytes: 0
    }))
    await page.route('**/api/' + group + '/files/**', route => {
      const url = new URL(route.request().url())
      if (url.searchParams.get('id') !== String(id)) return route.fallback()
      if (url.pathname.endsWith('/list')) return ok(route, { writable: true, path: '', entries })
      if (url.pathname.endsWith('/upload')) {
        return route.fulfill({ json: { code: 7, msg: '已达到存储硬配额，请先下载或清理文件再重试' } })
      }
      if (url.pathname.endsWith('/delete') && route.request().postDataJSON().path === 'train.py') {
        entries.pop()
        return ok(route, {})
      }
      if (url.pathname.endsWith('/create')) {
        const { path } = route.request().postDataJSON()
        entries.push({ name: path, path, size: 0 })
        return ok(route, {})
      }
      return route.fallback()
    })
    await signIn(page)
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/#/layout/' + group)
    await page.getByRole('button', { name: mobile ? 'idle' : '文件', exact: true }).click()
    const manager = page.getByRole('region', { name: '在线文件管理器' })
    const create = manager.getByRole('button', { name: '新建文件', exact: true })
    if (role !== 'member') {
      await expect(manager.getByText('只读权限')).toBeVisible()
      await expect(create).toHaveCount(0)
      return
    }
    await expect(create).toBeVisible()
    await create.click()
    const prompt = page.getByRole('dialog', { name: '新建文件' })
    await prompt.getByRole('textbox').fill('train.py')
    await prompt.getByRole('button', { name: '确定' }).click()
    await expect(manager.getByRole('button', { name: 'train.py 操作' })).toBeVisible()
    await manager.locator('input[type=file]').setInputFiles({ name: 'more.txt', mimeType: 'text/plain', buffer: Buffer.from('x') })
    await expect(page.getByText(/已达到存储硬配额，请先下载或清理文件再重试/)).toBeVisible()
    await manager.getByRole('button', { name: 'train.py 操作' }).click()
    await expect(page.getByRole('menuitem', { name: '重命名 / 移动' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: '下载' })).toBeVisible()
    await page.getByRole('menuitem', { name: '删除' }).click()
    await page.getByRole('dialog', { name: '删除确认' }).getByRole('button', { name: '确定' }).click()
    await expect(manager.getByText('目录为空')).toBeVisible()
  })
})
