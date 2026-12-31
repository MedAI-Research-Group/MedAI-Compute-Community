export const kinds = { dataset: '数据集公开', model: '模型公开', transfer: '上传与传输', grant: '多卡额度' }
export const tabs = { review: '待我审批', action: '待我操作', mine: '我的申请' }

export function canReviewGrant(report, row) {
  return !!report?.actor && row.ownerId !== report.actor &&
    (report.admin === true || !!report.accounts?.some(account => account.ownerId === row.ownerId))
}

export function grantItems(report, actor, now = Date.now()) {
  if (report.actor !== actor || !Array.isArray(report.rows)) throw new Error('账号或额度记录不匹配')
  const statusNames = { pending: '待审批', approved: '已批准', rejected: '已驳回', revoked: '已撤销', withdrawn: '已撤回' }
  return report.rows.flatMap(row => {
    const mine = row.ownerId === actor
    const expired = ['pending', 'approved'].includes(row.status) && Date.parse(row.endsAt) <= now
    if (!mine && (expired || row.status !== 'pending' || !canReviewGrant(report, row))) return []
    const owner = report.accounts?.find(a => a.ownerId === row.ownerId)?.username || '账号 #' + row.ownerId
    return [{ kind: 'grant', id: row.id, group: mine ? 'mine' : 'review', submitted: row.createdAt,
      name: row.name || (row.instanceId ? '实例 #' + row.instanceId : '新建实例'),
      owner: mine ? '我' : owner, version: row.gpu + ' 张 GPU', state: expired ? '已过期' : statusNames[row.status],
      action: mine ? '查看额度' : '去审批' }]
  })
}

export function approvalItems(items) {
  return items.filter(item => ['dataset', 'model', 'transfer'].includes(item.kind) &&
    ['pending', 'failed'].includes(item.status)).map(item => item.status === 'failed'
    ? { ...item, group: 'action', state: '发布失败', action: '处理失败' }
    : { ...item, group: 'review', state: '待审批', action: '去审批' })
}

export function publicationItems(kind, data) {
  const states = { pending: '待审批', publishing: '发布中', approved: '已公开', published: '已公开',
    rejected: '已驳回', failed: '发布失败', cancelled: '已终止', terminated: '已终止', removed: '已下架' }
  const reviews = kind === 'dataset' ? data.reviews || [] : data.filter(m => m.visibility === 'private')
    .flatMap(m => (m.versions || []).filter(v => v.reviewStatus).map(v => ({
      id: v.id, versionId: v.id, name: m.name, version: v.version, status: v.reviewStatus
    })))
  return reviews.map(r => ({
    kind, id: r.id, name: r.name, group: 'mine', owner: '我', submitted: r.createdAt,
    version: r.version || 'v' + r.number, versionId: r.status === 'approved' && r.moveOnPublish ? r.publicVersionId : r.versionId,
    state: states[r.status] || r.status, action: '查看详情'
  }))
}

export function transferItems(jobs, actor, admin) {
  const labels = { preparing: '等待提交清单', pending: '待审批', waiting: '待开始', running: '传输中', paused: '已暂停',
    verifying: '校验中', rejected: '已驳回', done: '已完成', failed: '失败', cancelled: '已取消', withdrawn: '已撤回', expired: '已到期' }
  return jobs.flatMap(job => {
    if (!job || job.ownerId !== actor || (admin && job.state === 'pending')) return []
    let action
    if (job.state === 'preparing') action = '查看上传命令'
    if (job.state === 'waiting' && job.source === 'local') action = '开始上传'
    if (job.state === 'paused' || (job.state === 'failed' && job.expiresAt)) action = '继续传输'
    return [{ kind: 'transfer', id: job.id, group: action ? 'action' : 'mine', name: job.name,
      submitted: job.submitted, owner: '我', version: job.version, state: labels[job.state] || job.state, action: action || '查看任务' }]
  })
}

export function notificationLink(item) {
  if (item.kind === 'training' && item.trainingId) return { name: 'instance', query: { training: String(item.trainingId) } }
  if (['reservation', 'queue'].includes(item.kind)) return { name: 'capacity', query: { tool: 'queue' } }
  if (item.kind === 'approval') return { name: 'inbox', query: { tab: 'mine' } }
  if (item.kind === 'expiry') return { name: 'capacity', query: { tool: 'grant' } }
  return { name: 'instance' }
}

export function taskKey(item) {
  return [item.group, item.kind, item.id].join(':')
}
