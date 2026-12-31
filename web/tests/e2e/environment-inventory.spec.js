import { expect, signIn, test } from './fixtures.js'

for (const width of [390, 1440]) test('environment inventory links package list, comparison, storage and tools at ' + width, async ({page}) => {
  await page.setViewportSize({width, height:900})
  const digest = 'sha256:' + 'a'.repeat(64)
  await page.route('**/api/instance/environmentInventory*', route => {
    const detail = new URL(route.request().url()).searchParams.has('ID')
    const data = detail ? {
      digest, writable:2048, personal:1024, packages:[{name:'numpy',version:'2.0',source:'workspace',location:'/data/.venv'}]
    } : {
      images:[{digest,name:'Training',indexed:true,published:true,bytes:20480,packages:[{name:'numpy',version:'1.26',source:'image'}]}],
      instances:[{digest,id:7,name:'lab-demo',running:width === 1440}]
    }
    return route.fulfill({json:{code:0,data}})
  })
  await page.route('**/api/hostSystem/devComponents', route => route.fulfill({json:{code:0,data:{enabled:true,versions:[],limit:6}}}))
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button',{name:'环境管理',exact:true}).click()
  const section = page.getByRole('region',{name:'环境管理',exact:true})
  const tabs = section.getByRole('tab')
  const categories = section.getByRole('group',{name:'清单分类'})
  await expect(tabs.locator('svg path')).toHaveCount(3)
  await expect(categories.locator('button svg path')).toHaveCount(3)
  await expect(section.locator('.logo svg')).toBeVisible()
  await expect(section.locator('.el-input__prefix svg')).toBeVisible()
  if (width === 1440) await expect(section.locator('aside button svg')).toBeVisible()
  const blue = /^(rgb\(37, 99, 235\)|rgb\(147, 197, 253\))$/
  await expect(tabs.first()).toHaveCSS('color',blue)
  await expect(categories.getByRole('button',{name:/公共环境库/})).toHaveCSS('color',blue)
  await expect(section.locator('.tag.image')).toHaveCSS('color',blue)
  const instance = section.getByRole('button',{name:'lab-demo',exact:true})
  await expect(instance).toHaveAttribute('title',width === 1440 ? '运行中' : '已停止')
  await expect(instance.locator('.dot')).toBeVisible()
  await instance.click()
  await expect(section.getByText('/data/.venv')).toBeVisible()
  await section.getByRole('tab',{name:'版本对照'}).click()
  await section.getByLabel('筛选软件包').selectOption('different')
  await expect(section.locator('tbody')).toContainText('2.0')
  await section.getByRole('tab',{name:'存储空间'}).click()
  await expect(section.getByText('3.0 KB',{exact:true})).toBeVisible()
  await expect.poll(() => section.locator('.bar span').evaluateAll(parts =>
    new Set(parts.map(part => getComputedStyle(part).backgroundColor)).size)).toBe(3)
  await section.getByRole('tab',{name:'环境清单'}).click()
  await section.getByRole('button',{name:'工具缓存'}).click()
  await expect(section.getByText('VS Code Server',{exact:true})).toBeVisible()
  await expect(section.locator('.slots span')).toHaveCount(6)
})
