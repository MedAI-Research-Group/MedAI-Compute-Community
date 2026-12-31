import test from 'node:test'
import assert from 'node:assert/strict'
import { compareRows, packageRows, ownSize } from '../src/view/instance/instance/environmentInventory.js'

const image = { indexed: true, packages: [{ name:'torch', version:'2.5', source:'image' }] }
const group = [{id:1}, {id:2}]
const report = {packages:[], writable:2, personal:0}
test('a shared package counts once, even with several instances', () => {
  const [row] = compareRows(image, group, {1:report,2:report})
  assert.equal(row.repeat,false)
  assert.equal(row.cells.size,2)
  assert.equal(ownSize(report),2)
  assert.equal(ownSize({...report, personal:null}),null)
})
test('preserve multiple installed versions, removals and unknown baselines', () => {
  const packages = ['2.5','2.6'].map(version => ({name:'torch',version,source:'workspace'}))
  const individual = {packages,removed:['torch==2.5']}
  const [row] = compareRows(image, group, {1:individual})
  assert.ok(row.repeat && row.different)
  assert.equal(row.cells.get(1).length,2)
  assert.equal(row.cells.has(2),false)
  assert.deepEqual(packageRows(image,individual).map(p => p.status),['same','different'])
  assert.equal(packageRows({packages:[]},individual)[0].status,'unknown')
})
