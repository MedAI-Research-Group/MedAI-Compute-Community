import { mkdir, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { test, expect, signIn } from './fixtures.js'

const ok = (route, data) => route.fulfill({ json: { code: 0, data } })
const button = (page, name) => page.getByRole('button', { name, exact: true })

async function prepare(page, training) {
  const actions = []
  const jobs = []
  await page.route('**/api/instance/transfers**', route => {
    const req = route.request()
    if (req.method() === 'GET') {
      const id = new URL(req.url()).searchParams.get('id')
      return ok(route, id ? jobs.find(j => j.id === Number(id)) : { jobs, space: { private: 4096 } })
    }
    const data = req.postDataJSON()
    actions.push(data)
    if (data.action === 'inspect') return ok(route, {
      training, folder: false, files: [{ path: 'best.safetensors', size: training.size, sha256: data.digest }]
    })
    const job = { ...data, id: 101, ownerId: 1, state: 'pending', size: data.files.reduce((total, file) => total + file.size, 0) }
    jobs.push(job)
    return ok(route, job)
  })
  await signIn(page)
  return actions
}

async function submit(page) {
  await page.getByLabel('申请用途').fill('实验复现')
  await page.getByLabel(/已取得授权/).check()
  await button(page, '提交申请').click()
  await expect(page.getByText('尚未传输')).toBeVisible()
  await button(page, '详情').click()
  await expect(button(page, '开始上传')).toHaveCount(0)
}

for (const width of [1440, 390]) {
  test.describe('模型入库申请 ' + width, () => {
    test.use({ role: 'member', viewport: { width, height: 920 } })

    test('本地模型保留目录结构，批准前只提交文件清单', async ({ page }, testInfo) => {
      const actions = await prepare(page)
      await page.goto('/#/layout/models')
      await page.getByRole('tab', { name: '私有模型' }).click()
      await button(page, '上传模型').click()
      const folder = testInfo.outputPath('classifier')
      await mkdir(join(folder, 'nested'), { recursive: true })
      await writeFile(join(folder, 'nested', 'weights.pth'), 'abc')
      await writeFile(join(folder, 'config.json'), '{}')
      await page.getByLabel('选择文件夹', { exact: true }).setInputFiles(folder)
      await page.getByText('2 个文件 · 5 B').click()
      await expect(page.getByText(/nested\/weights\.pth/)).toBeVisible()
      await page.getByLabel('资源名称').fill('分类器')
      await submit(page)
      expect(actions).toHaveLength(1)
      expect(actions[0]).toMatchObject({ action: 'submit', source: 'local', kind: 'model', visibility: 'private', folder: true })
      expect(actions[0].files.map(f => f.path).sort()).toEqual(['config.json', 'nested/weights.pth'])
      expect(actions[0].files.find(f => f.path.endsWith('.pth')).sha256).toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')
    })

    test('历史模型展示核验后的训练信息，按原索引提交', async ({ page }) => {
      const training = { run: 'example-run', split: 'val', metric: 'loss', value: 0.25, step: 7, size: 256 }
      const actions = await prepare(page, training)
      const origin = { source: 'workspace', run: training.run, digest: 'b'.repeat(64), indexHash: 'c'.repeat(64) }
      const query = new URLSearchParams({ ...origin, kind: 'model', sourceId: '12', name: 'weights', version: 'step-7' })
      await page.goto('/#/layout/transfers?' + query)
      await expect(page.getByText(/实验批次.*example-run/)).toBeVisible()
      await expect(page.getByText(/val \/ loss.*0\.25.*步数 7.*256 B/)).toBeVisible()
      await submit(page)
      expect(actions.map(a => a.action)).toEqual(['inspect', 'submit'])
      expect(actions[1]).toMatchObject({ ...origin, kind: 'model', visibility: 'private', sourceId: 12, version: 'step-7' })
    })
  })
}
