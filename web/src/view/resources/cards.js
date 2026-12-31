// Both libraries list ready versions newest first. Keep the displayed version
// and the mount target together, including for in-place dataset references.
export function resourceCards(kind, data, visibility) {
  const dataset = kind === 'datasets'
  const items = dataset ? data?.datasets : data
  const reviewing = new Set((data?.reviews || [])
    .filter(review => ['pending', 'publishing', 'failed'].includes(review.status))
    .map(review => review.versionId))
  return (items || []).filter(item => item.versions?.length).map(item => {
    const latest = item.versions[0]
    const otherOwner = dataset && !!item.otherOwner
    const target = dataset ? !otherOwner && latest.reference : latest.id
    const parameter = dataset ? 'datasetReference' : 'modelVersionId'
    const versions = item.versions.map(version => ({
      id: version.id,
      label: dataset ? 'v' + version.number : version.version,
      size: version.size,
      storage: dataset && version.storage === 'ssd' ? 'ssd' : 'hdd',
      storageMove: version.storageMove,
      storageError: version.storageError,
      copied: version.copied || 0,
      bindings: version.mounts || [],
      fileCount: version.fileCount,
      mounts: (dataset ? version.mounts : version.instances)?.length || 0,
      inPlace: !!version.inPlace,
      reviewing: dataset ? reviewing.has(version.id) : !!version.reviewActive
    }))
    return {
      key: [kind, visibility || item.visibility, item.id].join(':'),
      name: item.name,
      ownerLabel: item.ownerLabel,
      otherOwner,
      resourceId: String(item.id),
      versionId: latest.id,
      readyAt: Date.parse(latest.readyAt) || 0,
      nextVersion: dataset ? 'v' + ((item.lastNumber || latest.number) + 1)
        : /^v?\d+$/.test(latest.version) ? 'v' + (Number(latest.version.replace(/^v/, '')) + 1) : '',
      description: item.description,
      kind,
      label: dataset ? '数据集' : '模型权重',
      visibility: visibility || item.visibility,
      versions,
      version: versions[0].label,
      storage: versions[0].storage,
      relocating: versions.some(v => v.storageMove),
      size: latest.size,
      files: (dataset ? latest.fileCount : latest.files?.length) ?? 0,
      mounts: versions[0].mounts,
      details: { name: kind, query: { versionId: latest.id } },
      mount: target && { name: 'instance', query: { create: '1', [parameter]: target } }
    }
  })
}

export function managementOptions(card, user) {
  const manage = !card.otherOwner && (user.isAdmin || (card.visibility === 'private' && user.isSelfServiceMember))
  const reasons = []
  if (card.moving) reasons.push('正在转为私有')
  if (card.versions.some(v => v.inPlace)) reasons.push('原地登记')
  if (card.versions.some(v => v.mounts)) reasons.push('仍有实例挂载')
  if (card.versions.some(v => v.reviewing)) reasons.push('公开申请处理中')
  return { manage, blocked: reasons.join('、') }
}

// Each card links to its oldest unresolved version. The inbox lists every
// application, including multiple versions of the same resource.
export function withApprovals(cards, items) {
  const byResource = new Map()
  for (const item of items) {
    if (!item.resourceId || !['dataset', 'model'].includes(item.kind)) continue
    const key = item.kind + 's:private:' + item.resourceId
    if (!byResource.has(key)) byResource.set(key, item)
  }
  return cards.map(card => byResource.has(card.key) ? { ...card, approval: byResource.get(card.key) } : card)
}

export function resourceChange(card, action, fields) {
  const original = {
    id: Number(card.resourceId), visibility: card.visibility, action,
    originalName: card.name, originalDescription: card.description || ''
  }
  if (action === 'edit') return { ...original, name: fields.name.trim(), description: fields.description.trim() }
  if (action === 'private' && card.visibility === 'public' && fields.ownerId) {
    return { ...original, ownerId: fields.ownerId, versionIds: card.versions.map(v => v.id) }
  }
  throw new Error('请指定公开资源和接收账号')
}

export function withMoveStatus(cards, moves) {
  const byId = new Map(moves.map(move => [move.kind + 's:' + move.resourceId, move]))
  return cards.map(card => {
    const move = byId.get(card.kind + ':' + card.resourceId)
    if (!move || card.visibility !== 'public') return card
    return { ...card, moving: move.status !== 'failed', moveError: move.reason }
  })
}
