import service from '@/utils/request'

export const uploadLimit = 100 * 1024 ** 2

export function getDatasetFolders(visibility, path, q, offset, signal) {
  return service.get('/datasets/tree', {
    params: { visibility, browse: true, path, q, offset }, signal, quiet: true
  })
}

export function fileManagerClient({ instanceId, workDirectoryId, datasets, datasetVisibility, versionId, reviewId }) {
  let scope = '/hostSystem/files'
  if (datasets) scope = '/datasets/files'
  else if (workDirectoryId != null) scope = '/workDirectories/files'
  else if (instanceId != null) scope = '/instance/files'
  const id = workDirectoryId ?? instanceId
  const identity = {}
  if (id != null) identity.id = id
  if (datasets && datasetVisibility) identity.visibility = datasetVisibility
  if (datasets && versionId) identity.versionId = versionId
  if (datasets && reviewId) identity.reviewId = reviewId
  const query = (path, fields = {}) => ({ ...identity, path, ...fields })
  return {
    list: (path, showHidden, signal) =>
      service.get(scope + '/list', { params: query(path, { showHidden }), signal, quiet: true }),
    content: (path, preview, signal) =>
      service.get(scope + '/content', { params: query(path, { preview }), signal, quiet: true }),
    save: (path, content, expectedModTime) =>
      service.put(scope + '/content', content, {
        params: query(path, { expectedModTime }),
        headers: { 'Content-Type': 'text/plain; charset=UTF-8' },
        quiet: true
      }),
    create: (path, directory) =>
      service.post(scope + (directory ? '/mkdir' : '/create'), { path }, { params: identity }),
    rename: (path, target) =>
      service.post(scope + '/rename', { path, target }, { params: identity }),
    remove: (path) =>
      service.delete(scope + '/delete', { params: identity, data: { path } }),
    upload(path, file, signal) {
      const data = new FormData()
      data.append('file', file)
      return service.post(scope + '/upload', data, { params: query(path), signal, timeout: 0 })
    },
    rawURL(path, download = false) {
      const base = (import.meta.env.VITE_BASE_API || '/api').replace(/\/$/, '')
      return base + scope + '/raw?' + new URLSearchParams(query(path, { download }))
    }
  }
}
