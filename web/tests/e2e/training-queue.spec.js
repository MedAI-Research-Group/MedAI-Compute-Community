import { expect, signIn, test } from './fixtures.js'

test.use({ role: 'member' })

test('无卡训练单独确认切换，重新打开可见排位并能撤回', async ({ page }) => {
  await page.route('**/api/instance/gpuSharing', route => route.fulfill({ json: { code: 0, data: { managed: true } } }))
  const posts = []
  const rows = []
  await page.route('**/api/instance/training*', route => {
    const req = route.request()
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      posts.push(body)
      if (body.op === 'submit') rows.push({ id: 12, run: 'queued-run', status: 'queued', queue: { position: 3, reason: '等待预约释放' } })
      else rows.length = 0
    }
    const data = req.url().includes('preview=') ? { boot: 'cpu', queue: true } : rows
    return route.fulfill({ json: { code: 0, data } })
  })
  await signIn(page)
  const open = async () => {
    await page.goto('/#/layout/instance')
    await page.getByRole('button', { name: '更多操作', exact: true }).first().click()
    await page.getByRole('button', { name: '训练', exact: true }).first().click()
  }
  await open()
  const drawer = page.getByRole('dialog', { name: /训练跟踪/ })
  await drawer.getByLabel('实验名称').fill('合成')
  await drawer.getByLabel('训练命令').fill('echo demo')
  const button = drawer.getByRole('button', { name: '提交训练' })
  await expect(button).toBeDisabled()
  await drawer.getByLabel(/同意.*中断当前会话/).check()
  await expect(drawer.getByLabel(/同意借用/)).not.toBeChecked()
  await drawer.getByLabel(/同意借用/).check()
  await button.click()
  await expect(drawer).toContainText('第 3 位')
  await expect(drawer.getByLabel(/同意借用/)).not.toBeChecked()
  expect(posts).toMatchObject([{ op: 'submit', allowSwitch: true, allowBorrow: true, boot: 'cpu' }])
  await page.reload()
  await open()
  await expect(drawer).toContainText('等待预约释放')
  await expect(drawer).not.toContainText('.start')
  await drawer.getByText('撤回排队').click()
  await expect(drawer.locator('article')).toHaveCount(0)
  expect(posts[1]).toEqual({ ID: 7, op: 'cancel', run: 'queued-run' })
})
