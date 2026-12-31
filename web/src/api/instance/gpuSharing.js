import service from '@/utils/request'

export const cardStates = {
  public: '公共卡', free: '空闲', self: '自用', borrowed: '借出',
  pending: '收回中 · 待核实', held: '专属预留', unavailable: '不可用 · 请核对设备'
}

export const getSharing = signal => service.get('/instance/gpuSharing', { signal, quiet: true, dontShowLoading: true })
export const updateSharing = data => service.post('/instance/gpuSharing', data, { quiet: true })
export const recallGPUs = data => service.post('/instance/gpuRecall', data, { quiet: true, timeout: 600000 })
