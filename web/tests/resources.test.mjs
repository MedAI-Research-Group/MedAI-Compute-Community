import test from 'node:test'
import assert from 'node:assert/strict'
import { workspaceMenu } from '../src/router/menu.js'
import { resourceCards } from '../src/view/resources/cards.js'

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
