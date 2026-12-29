import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

for (const width of [1440, 390]) {
  test('按批次打开 TensorBoard，重试、刷新、切换和停止 ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const runs = ['alpha', 'beta'].map((run, id) => ({
      id: id + 1, run, instanceId: 7, experiment: run, project: '/data/p'
    }))
    await page.route('**/api/instance/training?archive=1*', route =>
      route.fulfill({ json: { code: 0, data: runs } }))
    const requests = []
    await page.route('**/api/instance/tensorboard', route => {
      const body = route.request().postDataJSON()
      requests.push(body)
      const json = requests.length === 1 ? { code: 7, msg: '事件为空，请检查目录' }
        : { code: 0, data: { origin: 'https://' + body.run + '.tools.test', ticket: 'private-ticket' } }
      return route.fulfill({ json })
    })
    await page.context().route('https://*.tools.test/**', route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.pathname === '/_enter') {
        expect(req.method()).toBe('POST')
        expect(req.headers().origin).toBe('http://compute.test')
        expect(req.postData()).toBe('ticket=private-ticket')
        // Match the gateway's top-level navigation before it uses the Strict cookie.
        return route.fulfill({
          contentType: 'text/html; charset=utf-8',
          headers: { 'set-cookie': '__Host-medai-tool=' + url.hostname + '; Path=/; Secure; HttpOnly; SameSite=Strict' },
          body: '<!doctype html><meta http-equiv="refresh" content="0;url=/"><a href="/">打开工具</a>'
        })
      }
      expect(req.method()).toBe('GET')
      expect(url.pathname + url.search).toBe('/')
      return route.fulfill({ body: url.hostname === 'alpha.tools.test' ? 'loss 0.25' : 'loss 0.75' })
    })
    await signIn(page)
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '资源与工具', exact: true }).first().click()
    await page.getByRole('button', { name: '实验档案' }).click()
    for (const { run } of runs) {
      const row = page.locator('article').filter({ hasText: run })
      await expect(row.getByLabel('事件目录')).toHaveValue('/data/medai-' + run + '.events')
      await row.getByLabel('事件目录').fill('/data/p/' + run)
      const open = row.getByRole('button', { name: '打开或重连 TensorBoard' })
      if (run === 'alpha') {
        await open.click()
        await expect(row).toContainText('事件为空，请检查目录')
      }
      const popup = page.waitForEvent('popup')
      await open.click()
      const board = await popup
      await expect(board).toHaveURL('https://' + run + '.tools.test/')
      await expect(board.locator('body')).toHaveText(run === 'alpha' ? 'loss 0.25' : 'loss 0.75')
      expect(await page.context().cookies(board.url())).toContainEqual(expect.objectContaining({
        name: '__Host-medai-tool', value: run + '.tools.test', secure: true, httpOnly: true, sameSite: 'Strict'
      }))
      await board.reload()
      await expect(board.locator('body')).toHaveText(run === 'alpha' ? 'loss 0.25' : 'loss 0.75')
      await board.close()
      expect(requests.at(-1)).toEqual({ ID: 7, run, directory: '/data/p/' + run, op: 'open' })
      if (run === 'beta') {
        await row.getByRole('button', { name: '停止 TensorBoard' }).click()
        await expect(row).toContainText('已停止')
        expect(requests.at(-1).op).toBe('stop')
      }
    }
  })
}
