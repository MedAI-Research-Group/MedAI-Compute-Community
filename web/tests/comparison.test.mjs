import { test } from 'node:test'
import assert from 'node:assert/strict'
import { compareSeries } from '../src/view/instance/instance/comparison.mjs'

const point = (step, value, split = 'train', metric = 'loss') => ({ step, value, split, metric, time: step * 1000 })
const runs = [
  { id: 9, points: [point(1, 0), point(2, null), point(3, 0.5), point(3, 2, 'train', 'epoch'), point(3, 0.4, 'val')] },
  { id: 8, points: [point(1, 1), point(2, 0.6)] }
]

test('overlay keeps zero, splits and per-run coordinates separate and explains missing observations', () => {
  const steps = compareSeries(runs, 'loss', 'train', 'step')
  assert.deepEqual(steps.lines.map(l => l.data), [[[1, 0], [3, 0.5]], [[1, 1], [2, 0.6]]])
  assert.match(steps.warnings.join(), /缺样/)
  assert.match(steps.warnings.join(), /频率/)
  const epochs = compareSeries(runs, 'loss', 'val', 'epoch')
  assert.deepEqual(epochs.lines.map(l => l.data), [[[2, 0.4]], []])
  assert.match(epochs.warnings.join(), /#8.*划分/)
  assert.deepEqual(compareSeries(runs, 'loss', 'train', 'time').lines[1].data, [[1000, 1], [2000, 0.6]])
  assert.match(compareSeries(runs, 'loss', 'train', 'epoch').warnings.join(), /缺少轮次/)
})

test('out-of-range ratios cannot share a scale, GPU gaps stay per device', () => {
  const result = compareSeries([
    { id: 1, points: [point(1, 0.8, 'train', 'dice')] },
    { id: 2, points: [point(1, 80, 'train', 'dice')] }
  ], 'dice', 'train', 'step')
  assert.match(result.warnings.join(), /#2.*单位/)
  assert.deepEqual(result.lines[1].data, [])
  const gpu = compareSeries([{ id: 3, gpu: [[{ time: 1, value: 0 }, { time: 99, value: 45 }], null], gapMs: 50 }], 'gpu', 'train', 'time')
  assert.deepEqual(gpu.lines[0].data, [[1, 0], [50, null], [99, 45]])
  assert.match(gpu.warnings.join(), /#3 GPU 2.*缺样/)
})

test('compare configuration by parameter and version regardless of dataset order', async () => {
  const { configuration } = await import('../src/view/instance/instance/comparison.mjs')
  const a = { visibility: 'public', reference: 'a', version: 'v1' }
  const b = { visibility: 'private', reference: 'b' }
  const rows = configuration([
    { image: 'img', metadata: { parameters: { seed: 0 }, commit: 'abc', dirty: false, datasets: [a, b] } },
    { metadata: { commit: 'abc', dirty: true, datasets: [b, a] } }
  ])
  assert.deepEqual(rows.filter(r => r.changed).map(r => r.label), ['seed', '工作区', '镜像'])
  assert.deepEqual(rows[0].values, [0, '未知'])
  assert.match(rows.at(-1).values[0], /私有.*b.*版本未知/)
})
