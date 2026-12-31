export function flattenMenu(items) {
  return items.flatMap((item) => item.hidden ? [] : [item, ...flattenMenu(item.children || [])])
}

// The combined view inherits access from the individual libraries.
export function workspaceMenu(items, personal = false, admin = false) {
  const visible = items.filter(item => !item.hidden)
  const names = new Set(flattenMenu(visible).map(item => item.name))
  if (!names.has('resources') && (names.has('datasets') || names.has('models'))) {
    visible.push({ name: 'resources', meta: { title: '资源库', icon: 'Box' } })
  }
  if (personal && names.has('instance')) {
    if (!names.has('capacity')) visible.push({ name: 'capacity', meta: { title: '算力与配额', icon: 'Cpu' } })
    if (!names.has('inbox')) visible.push({ name: 'inbox', meta: { title: '待办中心', icon: 'Checked' } })
  }
  if (admin && names.has('computeNode')) {
    if (!names.has('gpuAdmin')) visible.push({ name: 'gpuAdmin', meta: { title: 'GPU 管理', icon: 'Grid' } })
    if (!names.has('quotaAdmin')) visible.push({ name: 'quotaAdmin', meta: { title: '配额管理', icon: 'Coin' } })
  }
  if (admin && names.has('hostMonitor') && !names.has('opsOverview')) {
    return visible.map(item => item.name === 'hostSystem'
      ? { ...item, children: [{ name: 'opsOverview', meta: { title: '运维总览', icon: 'Odometer' } }, ...(item.children || [])] }
      : item)
  }
  return visible
}

const group = ['dashboard', 'instance', 'workDirectories', 'resources', 'transfers', 'capacity']
const management = ['usersAccess', 'computeNode', 'gpuAdmin', 'productSpec', 'imageRegistry', 'quotaAdmin']
const operations = ['opsOverview', 'hostMonitor', 'hostProcesses', 'hostDisk', 'hostFiles', 'hostSsh', 'portForward', 'hostAudit']
const titles = { dashboard: '工作台', instance: '开发环境', hostSystem: '系统运维', hostFiles: '主机文件', hostSsh: 'SSH 管理', hostMonitor: '主机监控', hostDisk: '存储管理', portForward: '网络与端口' }
function ordered(items, keys) {
  const rank = name => keys.includes(name) ? keys.indexOf(name) : keys.length
  return [...items].sort((a, b) => rank(a.name) - rank(b.name))
}
export function displayMenu(items) {
  return items.filter(item => !item.hidden).map(item => ({
    ...item, meta: { ...item.meta, title: titles[item.name] || item.meta.title },
    children: displayMenu(item.name === 'hostSystem' ? ordered(item.children || [], operations) : item.children || [])
  })).filter(item => item.name !== 'hostSystem' || item.children.length)
}

export function menuSections(items) {
  const pick = names => names.map(name => items.find(item => item.name === name)).filter(Boolean)
  const hidden = [...group, 'datasets', 'models', 'hostSystem', 'inbox']
  return [
    { title: '工作空间', items: pick(group) },
    { title: '平台管理', items: ordered(items.filter(item => !hidden.includes(item.name)), management) },
    { title: '', items: pick(['hostSystem']) }
  ].filter(section => section.items.length)
}

const aliases = {
  dashboard: '仪表盘 算力总览', instance: '实例管理 连接 终端 快照 实验档案 训练', capacity: 'GPU 显卡 配额',
  inbox: '待办 审批 审核 公开申请 多卡申请 我的申请', resources: '资源库', transfers: '上传 传输 续传',
  gpuAdmin: '显卡管理 GPU 核验 显卡归属 设备隔离 借用 GPU 用量报表', quotaAdmin: '计算配额 存储配额 系统盘 多卡额度 教师审批',
  opsOverview: '运维 健康 异常', hostDisk: '磁盘管理', portForward: '端口转发 网络策略',
  usersAccess: '账号 成员 角色 授权', hostSsh: '主机 SSH', hostFiles: '文件', hostMonitor: '监控 网络策略'
}
export function findPages(items, term) {
  const q = term.trim().toLowerCase()
  const pages = flattenMenu(items).filter(item => !item.children?.length)
  return pages.filter(item => (item.meta.title + ' ' + (aliases[item.name] || '')).toLowerCase().includes(q))
    .sort((a, b) => Number(b.meta.title.toLowerCase().includes(q)) - Number(a.meta.title.toLowerCase().includes(q)))
}
