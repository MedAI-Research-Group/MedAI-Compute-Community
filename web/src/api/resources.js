import service from '@/utils/request'

export const getResourceOwners = () => service.get('/instance/resourceOwners', { quiet: true })
export const getResourceMoves = signal => service.get('/instance/resourceMoves', { signal, quiet: true })
export const updateResource = (kind, data) =>
  service.put(kind === 'datasets' ? '/instance/datasetLibrary' : '/models', data, { quiet: true })
