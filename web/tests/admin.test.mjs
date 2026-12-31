import test from 'node:test'
import assert from 'node:assert/strict'
import { displayMenu, findPages, flattenMenu, menuSections, workspaceMenu } from '../src/router/menu.js'
import { gpuRows, quotaRows, diskUsage, hostWarnings, specDraft, imageVersion, imageDraft, matches } from '../src/view/admin/management.js'

const menu = (name, children = []) => ({ name, meta: { title: name }, children })
const source = [menu('computeNode'), menu('usersAccess'), menu('hostSystem', [menu('hostAudit'), menu('portForward'), menu('hostMonitor')])]
test('派生管理入口同时要求管理员身份与来源菜单，原菜单不变', () => {
  const pages = (items, admin) => flattenMenu(workspaceMenu(items, true, admin)).map(p => p.name)
  assert.ok(!pages(source, false).includes('gpuAdmin'))
  assert.ok(!pages(source, false).includes('opsOverview'))
  assert.ok(!pages([menu('dashboard')], true).includes('quotaAdmin'))
  assert.ok(!pages([menu('hostSystem', [{ ...menu('hostMonitor'), hidden: true }])], true).includes('opsOverview'))
  const full = workspaceMenu(source, true, true)
  const displayed = displayMenu(full)
  assert.deepEqual(menuSections(displayed)[0].items.map(p => p.name), ['usersAccess', 'computeNode', 'gpuAdmin', 'quotaAdmin'])
  assert.deepEqual(displayed.find(p => p.name === 'hostSystem').children.map(p => p.name), ['opsOverview', 'hostMonitor', 'portForward', 'hostAudit'])
  assert.equal(findPages(displayed, '端口转发')[0].name, 'portForward')
  assert.equal(findPages(displayed, '显卡归属')[0].name, 'gpuAdmin')
  assert.deepEqual(workspaceMenu(full, true, true), full)
  assert.equal(source[2].children.length, 3)
})

test('设备按节点和 UUID 匹配，未读取的归属不能推断为公共卡', () => {
  const card = { index: 0, uuid: 'gpu-111', state: 'available' }
  const nodes = [{ id: 1, cards: [card] }, { id: 2, reason: '维护', cards: [card] }, { id: 3, cards: [{ ...card, isolated: true }] }]
  const rows = gpuRows(nodes, { cards: [{ nodeId: 2, uuid: card.uuid, ownerId: 18, ownerName: 'Lily' }] })
  assert.equal(rows[0].ownerLabel, '归属未核对')
  assert.equal(rows[1].ownerLabel, 'Lily')
  assert.equal(rows[1].state, 'paused')
  assert.ok(rows[1].attention)
  assert.equal(rows[2].state, 'isolated')
  assert.ok(matches(' lily ', rows[1].ownerLabel))
})

test('账号配额按 ID 合并，单项来源缺失、硬限制已满及无限制分别展示', () => {
  const compute = { accounts: [{ ownerId: 22, override: true }, { ownerId: 23, unverified: true }] }
  const storage = { accounts: [{ ownerId: 24, private: { enforced: true, unlimited: true, remainingBytes: 0 } },
    { ownerId: 22, workspace: { enforced: true, remainingBytes: 0 } }] }
  const rows = quotaRows(compute, storage)
  assert.deepEqual(rows.map(r => [r.id, r.attention, r.override]), [[22, true, true], [23, true, false], [24, false, false]])
  assert.equal(quotaRows(undefined, storage).length, 2)
  assert.equal(rows[1].storage, undefined)
})

test('运维提醒基于本次采样和维护标记，阈值包含 90%', () => {
  const metrics = { gpuGuard: { state: 'maintenance' }, disks: [{ mount: '/', usedPercent: 90 }], cpu: { usedPercent: 89.9 }, memory: { usedPercent: 91 } }
  assert.deepEqual(hostWarnings(metrics).map(w => w.name), ['gpuAdmin', 'hostDisk', 'hostProcesses'])
  assert.deepEqual(hostWarnings(null), [])
})

test('含预留使用率不触发实际占用告警，挂载异常单独提醒', () => {
  const disk = { mount: '/data', usedBytes: 98, usedPercent: 98, allocation: { actualUsedBytes: 0, actualUsedPercent: 0 } }
  assert.equal(diskUsage(disk).used, 0)
  assert.equal(diskUsage(disk).percent, 0)
  assert.equal(diskUsage(disk, true).percent, 98)
  assert.deepEqual(hostWarnings({ disks: [disk] }), [])
  disk.allocation.actualUsedPercent = 90
  assert.equal(hostWarnings({ disks: [disk] })[0].text, '已使用 90.0%')
  disk.unavailable = true
  assert.equal(diskUsage(disk).percent, undefined)
  assert.deepEqual(hostWarnings({ disks: [disk] }).map(w => w.title), ['/data 不可用'])
})

test('未配置系统盘上限、个人零额度和未核实用量分别处理', () => {
  const system = { configured: false, accounts: [
    { ownerId: 5, username: 'five', limitGiB: 0, reservedGiB: 1 },
    { ownerId: 6, override: true, limitGiB: 0, reservedGiB: 1 },
    { ownerId: 7, limitGiB: 100, unverified: 1 }
  ] }
  const rows = quotaRows(undefined, undefined, system)
  assert.equal(rows[0].username, 'five')
  assert.deepEqual(rows.map(a => [a.systemLimit, a.attention]), [[undefined, false], [0, true], [undefined, true]])
  assert.equal(quotaRows(null, null, { ...system, configured: true })[2].systemLimit, 100)
})

test('复制规格丢弃 ID 和上架状态，保留配置，镜像地址区分仓库端口和标签', () => {
  const original = { ID: 7, name: '单卡', isOnShelf: true, gpuCount: 1, supportMemorySplit: false }
  const copy = specDraft(original)
  assert.equal(copy.ID, undefined)
  assert.equal(copy.isOnShelf, false)
  assert.equal(copy.gpuCount, 1)
  assert.equal(original.isOnShelf, true)
  assert.equal(imageVersion('registry:5000/torch'), '未标记')
  assert.equal(imageVersion('registry:5000/torch:2.5'), '2.5')
})

test('登记新镜像不会沿用原地址、上架状态和旧的验证结论', () => {
  const draft = imageDraft({ ID: 17, name: 'PyTorch', address: 'old', verification: { status: 'passed' }, isOnShelf: true })
  assert.equal(draft.address, '')
  assert.equal(draft.isOnShelf, false)
  assert.equal(draft.verification, undefined)
  assert.equal(draft.ID, undefined)
})
