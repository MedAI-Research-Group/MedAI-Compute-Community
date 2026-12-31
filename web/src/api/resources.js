import service from '@/utils/request'

export const getResourceOwners = () => service.get('/instance/resourceOwners', { quiet: true })
export const getResourceMoves = signal => service.get('/instance/resourceMoves', { signal, quiet: true })
export const getDuplicateReport = signal => service.get('/instance/datasetDuplicates', { signal, quiet: true })
export const requestDuplicateTask = data => service.post('/instance/datasetDuplicates', data, { quiet: true })
export const getResourceApprovals = signal => import.meta.env.DEV && import.meta.env.MODE === 'review'
  ? import('./liveReview').then(api => api.reviewApprovals(signal))
  : service.get('/instance/resourceApprovals', { signal, quiet: true })
export const updateResource = (kind, data) =>
  service.put(kind === 'datasets' ? '/instance/datasetLibrary' : '/models', data, { quiet: true })
