export const gpuStates = {
  available: '可分配', paused: '已暂停申请', allocated: '已分配', reserved: '临时保留',
  external: '外部占用', unknown: '待核', unhealthy: '异常', isolated: '已隔离', checking: '复验中',
  passed: '已通过', expired: '已过期', failed: '复验失败', unverified: '待验证'
}

export function gpuRows(nodes, sharing) {
  const owners = new Map((sharing?.cards || []).map(c => [[c.nodeId, c.uuid].join(':'), c]))
  return nodes.flatMap(node => (node.cards || []).map(card => {
    const key = [node.id, card.uuid].join(':')
    const owner = owners.get(key)
    const state = card.isolated ? 'isolated' : node.reason && card.state === 'available' ? 'paused' : card.state
    const attention = !!node.reason || ['unknown', 'unhealthy', 'isolated', 'expired', 'failed', 'unverified'].includes(state) ||
      ['expired', 'failed'].includes(card.probe || card.verification)
    return { ...card, key, state, nodeId: node.id, nodeName: node.name, owner, attention,
      notice: card.isolationReason || card.reason || node.reason || card.proof?.reason,
      ownerLabel: !owner ? '归属未核对' : owner.ownerId ? owner.ownerName || '账号 #' + owner.ownerId : '公共卡' }
  }))
}

export function quotaRows(compute, storage, system) {
  const accounts = new Map()
  for (const [source, report] of [['compute', compute], ['storage', storage], ['system', system]]) {
    for (const item of report?.accounts || []) {
      if (!item.ownerId) continue
      if (!accounts.has(item.ownerId)) accounts.set(item.ownerId, { id: item.ownerId })
      accounts.get(item.ownerId)[source] = item
    }
  }
  return [...accounts.values()].map(row => {
    const { compute: c, storage: s, system: d } = row
    const systemLimit = system?.configured || d?.override ? d?.limitGiB : undefined
    const volumes = [s?.workspace, s?.private]
    return { ...row, systemLimit, username: c?.username || s?.username || d?.username || '#' + row.id, nickName: c?.nickName || s?.nickName,
      override: Boolean(c?.override || d?.override || volumes.some(v => v?.override)),
      attention: !!c?.unverified || !!d?.unverified || d?.reservedGiB > systemLimit || volumes.some(v => v?.unknown || (v?.enforced && !v.unlimited && v.remainingBytes === 0)) }
  })
}

export function matches(query, ...fields) {
  const term = query.trim().toLowerCase()
  return !term || fields.some(field => field != null && String(field).toLowerCase().includes(term))
}

export function diskUsage(disk, includeReserved = false) {
  if (!disk || disk.unavailable) return { mount: disk?.mount, unavailable: true }
  const allocation = includeReserved ? undefined : disk.allocation
  return { ...disk, allocation, percent: allocation?.actualUsedPercent ?? disk.usedPercent,
    used: allocation?.actualUsedBytes ?? disk.usedBytes }
}

export function hostWarnings(metrics) {
  if (!metrics) return []
  const items = []
  if (metrics.gpuGuard && metrics.gpuGuard.state !== 'healthy') {
    items.push({ name: 'gpuAdmin', title: 'GPU 新分配已暂停', text: metrics.gpuGuard.reason || '请检查维护状态与设备核验结果' })
  }
  for (const disk of metrics.disks || []) {
    const usage = diskUsage(disk)
    if (usage.unavailable) items.push({ name: 'hostDisk', title: disk.mount + ' 不可用', text: '请检查挂载状态' })
    else if (usage.percent >= 90) items.push({ name: 'hostDisk', title: disk.mount + ' 空间紧张', text: '已使用 ' + usage.percent.toFixed(1) + '%' })
  }
  for (const [key, label] of [['cpu', 'CPU'], ['memory', '内存']]) {
    const used = metrics[key]?.usedPercent
    if (used >= 90) items.push({ name: 'hostProcesses', title: label + ' 占用较高', text: '本次采样 ' + used.toFixed(1) + '%' })
  }
  return items
}

export function specDraft(row) {
  const draft = { name: row.name + ' 副本', isOnShelf: false }
  for (const field of ['gpuModel', 'gpuCount', 'memoryCapacity', 'cpuCores', 'memoryGb', 'systemDiskGb', 'dataDiskGb', 'supportMemorySplit', 'remark']) {
    draft[field] = row[field]
  }
  return draft
}

export function imageVersion(address) {
  if (!address) return '未标记'
  const leaf = address.split('/').at(-1)
  if (leaf.includes('@')) return leaf.split('@').at(-1).slice(0, 19) + '…'
  if (leaf.startsWith('sha256:')) return leaf.slice(0, 19) + '…'
  return leaf.includes(':') ? leaf.split(':').at(-1) : '未标记'
}

export function imageDraft(row) {
  return { name: row.name + ' 新版本', address: '', description: row.description || '', source: row.source || '',
    supportMemorySplit: !!row.supportMemorySplit, remark: '', isOnShelf: false }
}
