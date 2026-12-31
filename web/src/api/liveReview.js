// Only loaded by the local review app while the new endpoints are undeployed.
import service from '@/utils/request'

export async function reviewApprovals(signal) {
  const read = (url, params) => service.get(url, { params, signal, quiet: true })
  const [datasets, models, transfers] = await Promise.all([
    read('/instance/datasetLibrary', { visibility: 'public' }),
    read('/models/reviews'),
    read('/instance/transfers')
  ])
  if ([datasets, models, transfers].some(result => result.code !== 0)) return { code: 7 }
  const pending = (datasets.data.reviews || []).filter(row => ['pending', 'failed'].includes(row.status))
  const labels = new Map()
  if (pending.length) {
    const catalog = await read('/instance/datasetLibrary', { visibility: 'private' })
    if (catalog.code === 0) {
      for (const item of catalog.data.datasets || []) labels.set(item.id, item.ownerLabel)
    }
  }
  const items = []
  for (const [kind, rows] of [['dataset', pending], ['model', models.data]]) {
    for (const row of rows || []) {
      if (!['pending', 'failed'].includes(row.status)) continue
      items.push({ kind, id: row.id, resourceId: kind === 'dataset' ? row.datasetId : row.modelId, name: row.name,
        version: kind === 'dataset' ? 'v' + row.number : row.version, status: row.status,
        owner: row.ownerLabel || row.owner || (kind === 'dataset' && labels.get(row.datasetId)) || '申请账号暂不可见',
        submitted: row.createdAt })
    }
  }
  for (const job of transfers.data.jobs || []) {
    if (job.state === 'pending') items.push({ kind: 'transfer', id: job.id, name: job.name, version: job.version,
      owner: job.owner || '#' + job.ownerId, status: job.state, submitted: job.submitted })
  }
  return { code: 0, data: items.sort((a, b) => Date.parse(a.submitted) - Date.parse(b.submitted)) }
}

export async function reviewMembers() {
  // The older quota report omits grantEligible. Use the intersection of active
  // personal accounts and enabled members, excluding administrators.
  const owners = await service.get('/instance/resourceOwners', { quiet: true })
  if (owners.code !== 0) return null
  const active = new Set(owners.data.map(row => row.id))
  const members = new Set()
  for (let page = 1; ; page++) {
    const result = await service.post('/user/getUserList', { page, pageSize: 100 }, { quiet: true })
    if (result.code !== 0) return null
    const { list, total } = result.data
    for (const row of list) {
      if (active.has(row.ID) && row.enable === 1 && row.authorityId === 9002) members.add(row.ID)
    }
    if (!list.length || page * 100 >= total) return members
  }
}
