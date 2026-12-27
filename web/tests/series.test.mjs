import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mergeSeries, coordinates, memorySamples } from '../src/view/instance/instance/series.mjs'

test('incremental corrections, sparse epochs and GPU gaps', () => {
  const point = (step, time, value, metric = 'loss', split = 'train') => ({ step, time, value, metric, split })
  const initial = mergeSeries([], { points: [point(3, 20, 2), point(1, 10, 3)] })
  const rows = mergeSeries(initial, { points: [
    point(3, 30, 1), point(3, 15, 4), point(3, 31, 4, 'epoch'), point(3, 32, 0, 'loss', 'val')
  ] })
  assert.deepEqual(coordinates(rows, 'loss', 'train', 'step'), [[1, 3], [3, 1]])
  assert.deepEqual(coordinates(rows, 'loss', 'val', 'epoch'), [[4, 0]])
  assert.deepEqual(coordinates(rows, 'loss', 'train', 'time'), [[10, 3], [30, 1]])
  assert.deepEqual(mergeSeries(rows, { reset: true, points: [] }), [])
  assert.deepEqual(memorySamples([{ time: 1, value: 0 }, { time: 100, value: 5 }], 55), [[1, 0], [50.5, null], [100, 5]])
})
