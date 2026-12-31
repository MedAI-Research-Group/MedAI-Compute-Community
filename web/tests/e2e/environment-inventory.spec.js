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
      instances:[{digest,id:7,name:'lab-demo',running:false}]
    }
    return route.fulfill({json:{code:0,data}})
  })
  await page.route('**/api/hostSystem/devComponents', route => route.fulfill({json:{code:0,data:{enabled:true,versions:[],limit:6}}}))
  await signIn(page)
  await page.goto('/#/layout/instance')
  await page.getByRole('button',{name:'环境管理',exact:true}).click()
  const section = page.getByRole('region',{name:'环境管理',exact:true})
  await section.getByRole('button',{name:'lab-demo',exact:true}).click()
  await expect(section.getByText('/data/.venv')).toBeVisible()
  await section.getByRole('tab',{name:'版本对照'}).click()
  await section.getByLabel('筛选软件包').selectOption('different')
  await expect(section.locator('tbody')).toContainText('2.0')
  await section.getByRole('tab',{name:'存储空间'}).click()
  await expect(section.getByText('3.0 KB',{exact:true})).toBeVisible()
  await section.getByRole('tab',{name:'环境清单'}).click()
  await section.getByRole('button',{name:'工具缓存'}).click()
  await expect(section.getByText('VS Code Server',{exact:true})).toBeVisible()
})
