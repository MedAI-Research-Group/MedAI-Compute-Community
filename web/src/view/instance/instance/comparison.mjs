import { coordinates, memorySamples } from './series.mjs'

export const ratios = ['dice', 'accuracy', 'iou']

export function compareSeries(runs, metric, split, axis) {
  const warnings = []
  const lines = runs.flatMap(({ id, points, gpu, gapMs }) => {
    const name = '#' + id
    if (metric === 'gpu') {
      if (!gpu.length) warnings.push(name + ' 显存缺样')
      return gpu.map((samples, i) => {
        const device = name + ' GPU ' + (i + 1)
        const data = memorySamples(samples, gapMs)
        if (!data.length || data.some(([, y]) => y == null)) warnings.push(device + ' 显存缺样')
        return { id, name: device, data }
      })
    }
    const matching = points.filter(p => p.metric === metric && p.split === split)
    if (ratios.includes(metric) && matching.some(p => p.value < 0 || p.value > 1)) {
      warnings.push(name + ' 超出 0–1，单位可能不一致，未叠加')
      return { id, name, data: [] }
    }
    const data = coordinates(points, metric, split, axis).filter(([, y]) => Number.isFinite(y))
    if (!matching.length && points.some(p => p.metric === metric)) {
      warnings.push(name + ' 数据划分不同，所选划分无样本')
    } else if (!matching.length || matching.some(p => !Number.isFinite(p.value))) {
      warnings.push(name + ' 指标缺样')
    }
    if (axis === 'epoch' && matching.filter(p => Number.isFinite(p.value)).length > data.length) {
      warnings.push(name + ' 部分样本缺少轮次，已略过')
    }
    return { id, name, data }
  })
  const intervals = new Set()
  const xs = new Set()
  for (const { data } of lines) {
    let previous
    for (const [x, y] of data) {
      if (y == null) continue
      if (axis !== 'time') xs.add(x)
      if (previous != null && intervals.size < 2) intervals.add(x - previous)
      previous = x
    }
  }
  if (intervals.size > 1) warnings.push('采样频率不一致，按实际坐标显示')
  if (axis !== 'time' && lines.some(l => new Set(l.data.map(([x]) => x)).size < xs.size)) {
    warnings.push('部分坐标缺样，不补零')
  }
  return { lines, warnings }
}
export function configuration(runs) {
  function field(label, read) {
    const values = runs.map(r => read(r.metadata || {}, r) ?? '未知')
    return { label, values, changed: new Set(values).size > 1 }
  }
  const keys = new Set(runs.flatMap(r => Object.keys(r.metadata?.parameters || {})))
  const visibility = { public: '公开', private: '私有' }
  return [
    ...[...keys].sort().map(key => field(key, m => m.parameters?.[key])),
    field('Git', m => m.commit),
    field('工作区', m => m.dirty == null ? null : m.dirty ? '有未提交修改' : '干净'),
    field('镜像', (_, r) => r.image || null),
    field('数据集', m => m.datasets == null ? null : m.datasets.map(d =>
      [visibility[d.visibility] || '范围未知', d.reference, d.version || '版本未知'].join(' · ')
    ).sort().join('\n') || '未挂载')
  ]
}
