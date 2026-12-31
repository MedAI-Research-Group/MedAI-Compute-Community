import test from 'node:test'
import assert from 'node:assert/strict'
import { displayMenu, findPages, menuSections, workspaceMenu } from '../src/router/menu.js'
import { approvalItems, grantItems, notificationLink, publicationItems, taskKey, transferItems } from '../src/view/workbench/tasks.js'

test('工作空间按权限生成，训练和实验仍指向开发环境，搜索审批可直达待办', () => {
  const base = ['dashboard', 'instance', 'datasets', 'models', 'workDirectories', 'transfers'].map(name => ({ name, meta: { title: name } }))
  const pages = displayMenu(workspaceMenu(base, true))
  assert.deepEqual(menuSections(pages)[0].items.map(i => i.name), ['dashboard', 'instance', 'workDirectories', 'resources', 'transfers', 'capacity'])
  assert.deepEqual(findPages(pages, '审批').map(i => i.name), ['inbox'])
  for (const q of ['实验', '训练', '开发环境']) assert.equal(findPages(pages, q)[0].name, 'instance')
  assert.equal(workspaceMenu(base, false).some(i => ['capacity', 'inbox'].includes(i.name)), false)
  assert.deepEqual(workspaceMenu([], true), [])
})

test('多卡审批禁止自批，按教师授权筛选，排除过期申请和已处理的他人记录', () => {
  const rows = [1, 2, 3, 4, 5].map(ownerId => ({ ownerId, id: ownerId, status: 'pending', endsAt: '2030-01-01' }))
  rows[3].endsAt = '2025-01-01'
  rows[4].status = 'approved'
  const report = { actor: 1, rows, accounts: [{ ownerId: 2, username: 'alice' }] }
  const list = () => grantItems(report, 1, Date.parse('2026-01-01')).map(taskKey)
  assert.deepEqual(list(), ['mine:grant:1', 'review:grant:2'])
  report.admin = true
  assert.deepEqual(list(), ['mine:grant:1', 'review:grant:2', 'review:grant:3'])
  assert.throws(() => grantItems(report, 2))
})

test('后台发布无需审批，失败单和本人可续传任务需要操作', () => {
  const items = ['pending', 'failed', 'publishing', 'approved'].map(status => ({ kind: 'dataset', status }))
  assert.deepEqual(approvalItems(items).map(i => i.group), ['review', 'action'])
  const jobs = ['waiting', 'pending', 'paused', 'done'].map(state => ({ state, source: 'local', ownerId: 1 }))
  jobs.push({ state: 'paused', ownerId: 2 })
  assert.deepEqual(transferItems(jobs, 1, true).map(i => i.group), ['action', 'action', 'mine'])
  assert.equal(transferItems(jobs, 1, false)[1].state, '待审批')
})

test('个人申请跟踪公开后的版本，忽略没有申请的模型', () => {
  const reviews = [{ id: 10, versionId: 2, status: 'approved', moveOnPublish: true, publicVersionId: 8 }]
  assert.equal(publicationItems('dataset', { reviews })[0].versionId, 8)
  const versions = [{ id: 7, version: 'v1', reviewStatus: 'pending' }, { id: 9 }]
  const list = publicationItems('model', [{ visibility: 'private', versions }, { visibility: 'public', versions }])
  assert.deepEqual(list.map(taskKey), ['mine:model:7'])
})

test('训练通知保留原记录，队列和审批按业务类型打开', () => {
  assert.deepEqual(notificationLink({ kind: 'training', trainingId: 10 }), { name: 'instance', query: { training: '10' } })
  assert.deepEqual(notificationLink({ kind: 'queue' }), { name: 'capacity', query: { tool: 'queue' } })
  assert.deepEqual(notificationLink({ kind: 'approval' }), { name: 'inbox', query: { tab: 'mine' } })
})
