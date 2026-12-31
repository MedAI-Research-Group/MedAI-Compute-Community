// These are installation records, not proof of which interpreter imports a package.
export const origins = { image: '共享镜像', layer: '容器可写层', workspace: '工作目录' }
export const keyOf = p => p.name + '==' + p.version

export function packageRows(image, report) {
  const packages = image?.packages || []
  const removed = new Set(report?.removed || [])
  const installed = report?.packages || []
  const base = new Map()
  for (const p of packages) {
    if (!base.has(p.name)) base.set(p.name, new Set())
    base.get(p.name).add(p.version)
  }
  return [
    ...installed.map(p => {
      const versions = base.get(p.name)
      const status = versions?.has(p.version) ? 'same' : versions ? 'different' : image?.indexed ? 'extra' : 'unknown'
      return { ...p, status, baseline: [...versions || []].join(' / ') }
    }),
    ...packages.filter(p => !removed.has(keyOf(p)))
  ]
}

export function compareRows(image, group, reports) {
  const rows = new Map()
  const rowFor = name => {
    if (!rows.has(name)) rows.set(name, { name, base: [], cells: new Map(), versions: new Set(), count: 0 })
    return rows.get(name)
  }
  function remember(row, p) {
    row.versions.add(p.version)
    row.count++
  }
  for (const p of image.packages) {
    const row = rowFor(p.name)
    row.base.push(p)
    remember(row, p)
  }
  for (const instance of group) {
    const report = reports[instance.id]
    if (!report) continue
    for (const p of packageRows(image, report)) {
      const row = rowFor(p.name)
      if (!row.cells.has(instance.id)) row.cells.set(instance.id, [])
      row.cells.get(instance.id).push(p)
      // An inherited row is not another install of the same package.
      if (p.source !== 'image') remember(row, p)
    }
  }
  return Array.from(rows.values(), row => ({
    ...row, different: row.versions.size > 1, repeat: row.count > row.versions.size, personal: row.count > row.base.length
  })).sort((a,b) => Number(b.different) - Number(a.different) || Number(b.personal) - Number(a.personal) || a.name.localeCompare(b.name))
}

export function ownSize(report) {
  return Number.isFinite(report?.writable) && Number.isFinite(report?.personal) ? report.writable + report.personal : null
}
