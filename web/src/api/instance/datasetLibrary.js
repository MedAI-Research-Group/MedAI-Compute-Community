import service from '@/utils/request'

const library = '/instance/datasetLibrary'
const review = '/instance/datasetReview'

export const getDatasetLibrary = (visibility, signal) =>
  service.get(library, { params: { visibility }, signal, quiet: true })
export const getDatasetImpact = params => service.get('/instance/datasetImpact', { params })
export const deleteDataset = data => service.delete(library, { data })
export const requestPublication = data => service.post(review, data)
export const decidePublication = data => service.put(review, data)
