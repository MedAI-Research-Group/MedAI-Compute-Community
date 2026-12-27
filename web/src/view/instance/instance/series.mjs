export const metrics = {
  loss: 'Loss', dice: 'Dice', iou: 'IoU', accuracy: 'Accuracy', lr: '学习率'
}

export function mergeSeries(previous, page) {
  const byStep = new Map()
  function put(point) {
    const key = [point.metric, point.split, point.step].join('/')
    if (!byStep.has(key) || byStep.get(key).time <= point.time) byStep.set(key, point)
  }
  if (!page.reset) previous.forEach(put)
  page.points.forEach(put)
  return [...byStep.values()].sort((a, b) => a.step - b.step)
}

export function coordinates(rows, metric, split, axis) {
  const epochs = new Map()
  if (axis === 'epoch') {
    for (const p of rows) {
      if (p.metric === 'epoch' && p.value >= 0 && Number.isInteger(p.value)) {
        epochs.set(p.split + p.step, p.value)
      }
    }
  }
  const result = []
  for (const p of rows) {
    if (p.metric !== metric || p.split !== split) continue
    const x = axis === 'epoch' ? epochs.get(split + p.step) ?? epochs.get('train' + p.step) : p[axis]
    if (x != null) result.push([x, p.value])
  }
  return result.sort((a, b) => a[0] - b[0])
}

export function memorySamples(samples, gapMs) {
  const data = []
  for (const p of samples || []) {
    const previous = data.at(-1)?.[0]
    if (p.time - previous > gapMs) data.push([(previous + p.time) / 2, null])
    data.push([p.time, p.value])
  }
  return data
}
