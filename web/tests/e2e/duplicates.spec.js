import { expect, signIn, test } from './fixtures.js'

test('检测报告仅允许逐项核对已验证的副本', async ({ page }) => {
  const requests = []
  const item = { id: 'one', name: '旧心电图', kind: 'history', disk: 'hdd', keep: '心电图 · v1', keepDisk: 'ssd', allocated: 2 ** 30, files: 22 }
  const report = { next: '2027-01-02T19:00:00Z', history: true, checked: 3, skipped: 0 }
  await page.route('**/api/instance/datasetDuplicates', route => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON()
      requests.push(body)
      if (body.action === 'scan') Object.assign(report, {
        scannedAt: '2027-01-01T09:00:00Z', duplicateBytes: 2 ** 31, reclaimable: 2 ** 30,
        candidates: [item, { ...item, id: 'two', name: '不可清理', blocked: '存在实例挂载' }]
      })
      else Object.assign(report, { candidates: report.candidates.slice(1), reclaimable: 0, duplicateBytes: 2 ** 30, notice: '已清理旧心电图' })
    }
    return route.fulfill({ json: { code: 0, data: report } })
  })
  await signIn(page)
  await page.getByRole('link', { name: '资源库' }).click()
  await page.getByRole('button', { name: '重复数据检测' }).click()
  const dialog = page.getByRole('dialog', { name: '重复数据检测' })
  await dialog.getByRole('button', { name: '立即检测' }).click()
  await expect(dialog).toContainText('2.0 GB')
  await expect(dialog).toContainText('1.0 GB')
  await expect(dialog).toContainText('存在实例挂载')
  await dialog.getByRole('button', { name: '核对清理' }).click()
  const confirm = dialog.getByRole('button', { name: '确认永久清理' })
  await expect(confirm).toBeDisabled()
  await dialog.getByRole('textbox').fill(item.name)
  await expect(confirm).toBeDisabled()
  await dialog.getByRole('checkbox', { name: '已确认平台外没有程序使用或写入此目录' }).check()
  await expect(confirm).toBeEnabled()
  await confirm.click()
  await expect(dialog).toContainText('已清理旧心电图')
  expect(requests).toEqual([{ action: 'scan' }, { action: 'clean', id: item.id, confirmation: item.name, offline: true }])
})
