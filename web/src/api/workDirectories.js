import service from '@/utils/request'

export const getWorkDirectories = params => service.get('/workDirectories/list', { params, quiet: true })
export const getWorkDirectoryCopies = () => service.get('/workDirectories/copies', { quiet: true })
export const assignWorkDirectory = (id, ownerId) => service.put('/workDirectories/owner', { id, ownerId }, { quiet: true })
export const copyWorkDirectory = (id, name) => service.post('/workDirectories/copy', { id, name }, { quiet: true })
export const deleteWorkDirectory = (id, name, ownerId) => service.delete('/workDirectories/delete', {
  data: { id, name, ownerId, confirm: true }
})
