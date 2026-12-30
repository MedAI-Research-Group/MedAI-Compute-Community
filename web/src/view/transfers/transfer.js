import { createSHA256 } from 'hash-wasm'
import service from '@/utils/request'

export const endpoint = '/instance/transfers'
// Pass local File objects to this account's task once, without storing them on disk.
let handoff
export function handOffSelection(job, selection) {
  handoff = { id: job.id, owner: job.ownerId, selection }
  const pending = handoff
  setTimeout(() => { if (handoff === pending) handoff = undefined }, 30000)
}

export function takeSelection(id, owner) {
  const pending = handoff
  handoff = undefined
  if (pending && pending.id === id && pending.owner === owner) return pending.selection
}
export async function request(action, fields = {}) {
  const result = action
    ? await service.post(endpoint, { ...fields, action }, { quiet: true, timeout: 600000 })
    : await service.get(endpoint, { params: fields, quiet: true })
  if (result.code !== 0) throw new Error(result.msg || '无法读取传输信息')
  return result.data
}

export async function scan(files, progress, signal) {
  const hasher = await createSHA256()
  const block = 2 ** 20
  const manifest = []
  let bytes = 0
  for (const file of files) {
    const path = file.webkitRelativePath?.split('/').slice(1).join('/') || file.name
    hasher.init()
    for (let offset = 0; offset < file.size; offset += block) {
      signal.throwIfAborted()
      const buffer = await file.slice(offset, offset + block).arrayBuffer()
      hasher.update(new Uint8Array(buffer))
      progress(bytes += buffer.byteLength)
    }
    manifest.push({ path, size: file.size, sha256: hasher.digest() })
  }
  signal.throwIfAborted()
  return manifest
}
export const progressValue = job => job.state === 'done' ? 1 : (job.received || 0) / (job.size || 1)
export const publicationRoute = item => item.kind === 'dataset' ? '私有数据集 → 公开数据集' : '私有模型库 → 公开模型库'
export const kinds = { dataset: '数据集', model: '模型库', workspace: '工作目录' }
export const sources = { local: '本地上传', ssh: 'SSH 直传', workspace: '工作目录', server: '服务器目录', remote: '远程服务器' }
export const states = { preparing: '等待清单', pending: '待审批', rejected: '已驳回', withdrawn: '已撤回', waiting: '待开始', running: '传输中',
  paused: '已暂停', failed: '失败', verifying: '校验中', done: '已完成', cancelled: '已取消', expired: '已到期' }

export function spaceMessage(overview, kind) {
  return ({
    disabled: '硬配额未生效，请联系管理员',
    unset: '尚未设置存储额度，请联系管理员',
    reservations: '暂时无法读取预留空间，请刷新重试',
    unavailable: '暂时无法核实存储与配额，请刷新重试'
  })[overview.spaceReasons?.[kind]] || '暂时无法核实可用空间，请刷新重试'
}
