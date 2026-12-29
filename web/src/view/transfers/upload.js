import service from '@/utils/request'
import { endpoint, request } from './transfer'

export function match(job, selection) {
  if (!selection || !job.files?.length || job.files.length !== selection.files.length) return
  const index = new Map(selection.files.map((file, i) => [file.path, i]))
  const ordered = []
  for (const file of job.files) {
    const i = index.get(file.path)
    const check = selection.files[i]
    if (!check || check.size !== file.size || check.sha256 !== file.sha256) return
    ordered.push(selection.local[i])
    index.delete(file.path)
  }
  return ordered
}

export async function upload(job, local, chunkSize, signal, progress) {
  if (!Number.isSafeInteger(chunkSize) || chunkSize <= 0) throw new Error('分片大小无效，请刷新')
  const { id, files } = job
  let total = files.reduce((sum, item) => sum + (item.received || 0), 0)
  for (const [file, entry] of files.entries()) {
    let offset = entry.received || 0
    while (offset < entry.size) {
      signal.throwIfAborted()
      const blob = local[file].slice(offset, offset + chunkSize)
      const confirmed = total
      const result = await service.put(endpoint, blob, {
        params: { id, file, offset }, headers: { 'Content-Type': 'application/octet-stream' },
        onUploadProgress: ({ loaded }) => {
          if (total === confirmed) progress(confirmed, confirmed + loaded)
        },
        signal, quiet: true, timeout: 600000
      })
      if (result.code !== 0) throw new Error(result.msg || '分片未确认')
      const received = result.data?.received
      if (!Number.isSafeInteger(received) || received <= offset || received > entry.size) throw new Error('断点无效，请刷新任务')
      total += received - offset
      offset = received
      progress(total)
    }
  }
  signal.throwIfAborted()
  await request('finish', { id })
}
