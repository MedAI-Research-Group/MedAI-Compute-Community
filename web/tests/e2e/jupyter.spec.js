import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

test('从本人实例直接打开两个独立 HTTP 工具', async ({ page }) => {
  const origin = 'http://' + 'a'.repeat(48) + '.tools.test'
  await page.context().route(origin + '/**', async route => {
    const req = route.request()
    expect(req.url()).toBe(origin + '/_enter')
    expect(req.headers().origin).toBe('http://compute.test')
    expect(req.postData()).toBe('ticket=one-use')
    await route.fulfill({ body: 'tool ready' })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  for (const [name, endpoint, data] of [
    ['JupyterLab', 'jupyter', { directory: '/data' }],
    ['TensorBoard', 'tensorboard', { run: 'latest' }]
  ]) {
    await page.route('**/api/instance/' + endpoint, route => {
      expect(route.request().postDataJSON()).toEqual({ ID: 7, op: 'open', ...data })
      return route.fulfill({ json: { code: 0, data: { origin, ticket: 'one-use' } } })
    })
    const popup = page.waitForEvent('popup')
    await page.getByRole('button', { name: '连接', exact: true }).first().click()
    await page.getByRole('button', { name: '打开 ' + name, exact: true }).first().click()
    const tool = await popup
    await expect(tool.locator('body')).toHaveText('tool ready')
    await tool.close()
  }
})

test('JupyterLab 选择目录、失败重试、重连与停止', async ({ page }) => {
  const requests = []
  await page.route('**/api/instance/jupyter', route => {
    requests.push(route.request().postDataJSON())
    const json = requests.length === 1 ? { code: 7, msg: '端口不可用' }
      : { code: 0, data: { origin: 'https://lab.tools.test', ticket: 'private-ticket' } }
    return route.fulfill({ json })
  })
  await page.context().route('https://lab.tools.test/**', route => {
    expect(route.request().url()).toBe('https://lab.tools.test/_enter')
    expect(route.request().postData()).toBe('ticket=private-ticket')
    expect(route.request().headers().origin).toBe('http://compute.test')
    return route.fulfill({ body: 'fixture lab' })
  })
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button', { name: '连接', exact: true }).first().click()
  await page.getByRole('button', { name: 'JupyterLab 设置', exact: true }).first().click()
  const dialog = page.getByRole('dialog', { name: /^JupyterLab ·/ })
  await dialog.getByLabel('笔记本目录').fill('/data/project')
  await dialog.getByText('打开或重连').click()
  await expect(dialog).toContainText('端口不可用')
  for (let i = 0; i < 2; i++) {
    const popup = page.waitForEvent('popup')
    await dialog.getByText('打开或重连').click()
    const lab = await popup
    await expect(lab.locator('body')).toContainText('fixture lab')
    await lab.close()
  }
  await dialog.getByRole('button', { name: '停止服务' }).click()
  await page.locator('.el-message-box').getByText('确定').click()
  await expect(dialog).toContainText('已停止')
  expect(requests.map(r => r.op)).toEqual(['open', 'open', 'open', 'stop'])
  expect(requests[0]).toEqual({ ID: 7, directory: '/data/project', op: 'open' })
})
