import test from 'node:test'
import assert from 'node:assert/strict'
import { workspaceMenu } from '../src/router/menu.js'
import { managementOptions, resourceCards, resourceChange, withApprovals, withMoveStatus } from '../src/view/resources/cards.js'

test('only the matching private resource links to its oldest outstanding publication request', () => {
  const cards = ['datasets:private:8', 'datasets:public:8', 'models:private:8', 'datasets:private:9'].map(key => ({ key }))
  const requests = [
    { kind: 'transfer', resourceId: 8, id: 1 },
    { kind: 'dataset', resourceId: 8, id: 2, version: 'v1' },
    { kind: 'dataset', resourceId: 8, id: 3, version: 'v3' },
    { kind: 'model', resourceId: 8, id: 2, version: 'v2' }
  ]
  assert.deepEqual(withApprovals(cards, requests).map(card => card.approval),
    [requests[1], undefined, requests[3], undefined])
  assert.equal(withApprovals(cards, requests.slice(2))[0].approval.version, 'v3')
  assert.equal(withApprovals(cards, [])[0].approval, undefined)
})

test('only visible library permissions add a single resource page', () => {
  const hidden = [{ name: 'datasets', hidden: true }, { hidden: true, children: [{ name: 'models' }] }]
  assert.deepEqual(workspaceMenu(hidden), [])
  for (const names of [['models'], ['datasets'], ['models', 'datasets']]) {
    const menu = names.map(name => ({ name }))
    assert.deepEqual(workspaceMenu(menu).map(item => item.name), [...names, 'resources'])
    assert.equal(menu.length, names.length)
  }
})

test('dataset cards preserve in-place references and ignore unready datasets', () => {
  const version = { id: 16, number: 3, reference: 'public:@v/16', fileCount: 10, mounts: [{ id: 1 }] }
  const cards = resourceCards('datasets', { datasets: [
    { id: 11, versions: [version, { id: 12 }] }, { id: 14, versions: [] }
  ] }, 'public')
  assert.equal(cards.length, 1)
  assert.equal(cards[0].version, 'v3')
  assert.equal(cards[0].files, 10)
  assert.equal(cards[0].nextVersion, 'v4')
  assert.equal(cards[0].versionId, 16)
  assert.equal(cards[0].resourceId, '11')
  assert.equal(cards[0].mounts, 1)
  assert.deepEqual(cards[0].details, { name: 'datasets', query: { versionId: 16 } })
  assert.deepEqual(cards[0].mount, { name: 'instance', query: { create: '1', datasetReference: 'public:@v/16' } })
})

test('admins can inspect other accounts’ private dataset versions without mounting or managing them', () => {
  const item = { id: 6, ownerLabel: 'member1', otherOwner: true,
    versions: [{ id: 7, number: 2, fileCount: 3, reference: 'private:@v/7' }] }
  const [card] = resourceCards('datasets', { datasets: [item] }, 'private')
  assert.equal(card.ownerLabel, 'member1')
  assert.equal(card.versions[0].fileCount, 3)
  assert.deepEqual(card.details, { name: 'datasets', query: { versionId: 7 } })
  assert.ok(!card.mount)
  assert.equal(managementOptions(card, { isAdmin: true }).manage, false)
  assert.equal(managementOptions({ ...card, otherOwner: false }, { isAdmin: true }).manage, true)
})

test('model cards use the same version for details and mounting', () => {
  const latest = { id: 21, version: 'stable', files: [{}], instances: [{}, {}] }
  const [card] = resourceCards('models', [{ id: 11, visibility: 'private', versions: [latest, { id: 5 }] }])
  assert.equal(card.visibility, 'private')
  assert.equal(card.version, 'stable')
  assert.equal(card.nextVersion, '')
  assert.equal(card.files, 1)
  assert.equal(card.mounts, 2)
  assert.deepEqual(card.details, { name: 'models', query: { versionId: 21 } })
  assert.deepEqual(card.mount, { name: 'instance', query: { create: '1', modelVersionId: 21 } })
})

test('public management is admin-only, private management follows the owner role', () => {
  const member = { isSelfServiceMember: true }
  const admin = { isAdmin: true }
  const [card] = resourceCards('datasets', { datasets: [{ id: 1, versions: [{ id: 2, number: 1 }] }] }, 'public')
  assert.equal(card.files, 0)
  assert.equal(managementOptions(card, member).manage, false)
  assert.deepEqual(managementOptions(card, admin), { manage: true, blocked: '' })
  const personal = { ...card, visibility: 'private' }
  assert.equal(managementOptions(personal, member).manage, true)
  assert.equal(managementOptions(personal, { isSelfServiceMember: false }).manage, false)
})

test('whole-resource actions check earlier versions without changing the latest mount count', () => {
  const [dataset] = resourceCards('datasets', {
    datasets: [{ id: 1, versions: [{ id: 2, number: 2 }, { id: 1, number: 1, inPlace: true, mounts: [{ status: 'stopped' }] }] }]
  }, 'public')
  assert.equal(dataset.mounts, 0)
  assert.deepEqual(dataset.versions.map(v => v.label), ['v2', 'v1'])
  assert.equal(managementOptions(dataset, { isAdmin: true }).blocked, '原地登记、仍有实例挂载')
  const [model] = resourceCards('models', [{ id: 3, visibility: 'public', versions: [{ id: 4 }, { id: 3, instances: [{ id: 5 }] }] }])
  assert.equal(managementOptions(model, { isAdmin: true }).blocked, '仍有实例挂载')
})

test('pending publication protects both kinds of resources', () => {
  const [dataset] = resourceCards('datasets', {
    datasets: [{ id: 1, versions: [{ id: 2, number: 1 }] }],
    reviews: [{ versionId: 2, status: 'pending' }]
  }, 'private')
  const [model] = resourceCards('models', [{ id: 3, visibility: 'private', versions: [{ id: 4, reviewActive: true }] }])
  for (const card of [dataset, model]) {
    assert.equal(managementOptions(card, { isSelfServiceMember: true }).blocked, '公开申请处理中')
  }
})

test('edits carry the original metadata and moves require a chosen owner and all version IDs', () => {
  const [card] = resourceCards('datasets', { datasets: [
    { id: 5, name: '样本', description: '原简介', versions: [{ id: 6, number: 2 }, { id: 3, number: 1 }] }
  ] }, 'public')
  const original = { id: 5, visibility: 'public', originalName: '样本', originalDescription: '原简介' }
  assert.deepEqual(resourceChange(card, 'edit', { name: ' 改名 ', description: ' ', ownerId: 2 }),
    { ...original, action: 'edit', name: '改名', description: '' })
  assert.throws(() => resourceChange(card, 'private', {}))
  assert.deepEqual(resourceChange(card, 'private', { ownerId: 2 }),
    { ...original, action: 'private', ownerId: 2, versionIds: [6, 3] })
})

test('move status is scoped by kind, visibility and ID, failed moves can be retried', () => {
  const [card] = resourceCards('models', [{ id: 7, visibility: 'public', versions: [{ id: 1 }] }])
  const job = { resourceId: 7, kind: 'model', status: 'copying' }
  const [copy, other, privateCard] = withMoveStatus([card, { ...card, kind: 'datasets' }, { ...card, visibility: 'private' }], [job])
  assert.equal(managementOptions(copy, { isAdmin: true }).blocked, '正在转为私有')
  assert.equal(other.moving, undefined)
  assert.equal(privateCard.moving, undefined)
  const [retry] = withMoveStatus([card], [{ ...job, status: 'failed', reason: '空间不足' }])
  assert.equal(retry.moveError, '空间不足')
  assert.equal(retry.moving, false)
})
