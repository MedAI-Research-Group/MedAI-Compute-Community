import service from '@/utils/request'

export const listModels = (signal) => service.get('/models', { signal })
export const getModelQuota = () => service.get('/models/quota')
export const deleteModel = (modelId, versionId, versionIds) => service.delete('/models', { data: { modelId, versionId, versionIds, confirm: true } })
export const applyForPublication = data => service.post('/models/reviews', data)
export const listModelReviews = () => service.get('/models/reviews')
export const decideModelReview = data => service.post('/models/reviews/decision', data, { timeout: 0 })
export const reviewFileUrl = (id, path) => service.getUri({ url: '/models/reviews/file', params: { id, path } })
