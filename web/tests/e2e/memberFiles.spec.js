import { expect, signIn, test } from './fixtures.js'

const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const transferQuery = page => Object.fromEntries(new URLSearchParams(new URL(page.url()).hash.split('?')[1]))

for (const role of ['member', 'legacy', 'old-server']) test.describe(role, () => {
  test.use({ role })
  for (const mobile of [false, true]) test('manage files in ' + (mobile ? 'idle directory on phone' : 'stopped instance'), async ({ page }) => {
    const group = mobile ? 'workDirectories' : 'instance'
    const id = mobile ? 12 : 7
    await page.route('**/api/instance/transfers**', route => ok(route, { jobs: [], directories: [] }))
    const entries = []
    await page.route('**/api/instance/getInstanceList**', route => ok(route, {
      list: [{ ID: id, userId: 1, name: 'stopped', containerStatus: 'exited', hasWorkspace: true }], total: 1
    }))
    await page.route('**/api/workDirectories/list**', route => ok(route, {
      directories: [{ ID: 12, ownerId: 1, name: 'idle', instances: mobile ? [] : [{ id }] }], diskBytes: 0
    }))
    await page.route('**/api/' + group + '/files/**', route => {
      const url = new URL(route.request().url())
      if (url.searchParams.get('id') !== String(id)) return route.fallback()
      if (url.pathname.endsWith('/list')) return ok(route, { writable: true, path: '', entries })
      if (url.pathname.endsWith('/upload')) {
        expect(route.request().postDataBuffer().toString()).toContain('filename="input.txt"')
        entries.push({ name: 'input.txt', path: 'input.txt', size: 5 })
        return ok(route, {})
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
    await expect(manager.locator('input[type=file]')).toHaveCount(1)
    await manager.getByRole('button', { name: 'train.py 操作' }).click()
    await expect(page.getByRole('menuitem', { name: '重命名 / 移动' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: '下载' })).toBeVisible()
    await page.getByRole('menuitem', { name: '删除' }).click()
    await page.getByRole('dialog', { name: '删除确认' }).getByRole('button', { name: '确定' }).click()
    await expect(manager.getByText('目录为空')).toBeVisible()
    const chooser = page.waitForEvent('filechooser')
    await manager.getByRole('button', { name: '上传', exact: true }).click()
    await (await chooser).setFiles({ name: 'input.txt', mimeType: 'text/plain', buffer: Buffer.from('hello') })
    await expect(manager.getByRole('button', { name: 'input.txt', exact: true })).toBeVisible()
    await manager.getByRole('button', { name: '大文件或文件夹' }).click()
    await expect(page).toHaveURL(/#\/layout\/transfers\?/)
    expect(transferQuery(page)).toMatchObject({ kind: 'workspace', directoryId: '12', parent: '' })
  })
})

test.describe('工作目录传输', () => {
  test.use({ role: 'member' })
  const path = '结果 #1/100%+&'
  const name = '训练 #2.pt'
  test.beforeEach(async ({ page }) => {
    await page.route('**/api/instance/transfers**', route => ok(route, { jobs: [], directories: [] }))
    await page.route('**/api/workDirectories/list**', route => ok(route, {
      directories: [{ ID: 12, ownerId: 1, name: 'idle', instances: [] }], diskBytes: 0
    }))
    await page.route('**/api/workDirectories/files/list**', route => {
      const params = new URL(route.request().url()).searchParams
      if (params.get('id') !== '12' || params.get('path') !== path) return route.fallback()
      return ok(route, { writable: true, path, entries: [{ name, path: path + '/' + name }] })
    })
    await signIn(page)
    await page.goto('/#/layout/workDirectories?directoryId=12&path=' + encodeURIComponent(path))
    await expect(page.getByRole('button', { name, exact: true })).toBeVisible()
  })

  test('拖入单个文件直接上传到当前工作目录', async ({ page }) => {
    await page.route('**/api/workDirectories/files/upload**', route => {
      const params = new URL(route.request().url()).searchParams
      expect(params.get('id')).toBe('12')
      expect(params.get('path')).toBe(path)
      return ok(route, {})
    })
    await page.getByRole('region', { name: '在线文件管理器' }).evaluate((manager, filename) => {
      const dataTransfer = new DataTransfer()
      dataTransfer.items.add(new File(['x'], filename))
      manager.dispatchEvent(new DragEvent('drop', { dataTransfer }))
    }, 'notes.txt')
    await expect(page.getByText('已上传 1 个文件')).toBeVisible()
    await expect(page).toHaveURL(/#\/layout\/workDirectories\?/)
  })

  test('选择工作目录文件作为导入来源', async ({ page }) => {
    await page.getByRole('button', { name: name + ' 操作' }).click()
    await page.getByRole('menuitem', { name: '作为来源导入' }).click()
    await expect(page).toHaveURL(/#\/layout\/transfers\?/)
    expect(transferQuery(page)).toMatchObject({ source: 'workspace', sourceId: '12', sourcePath: path + '/' + name })
  })
})
