import service from '@/utils/request'

export const monitorHost = (range, signal) => service.get('/hostSystem/monitor', { params: { range }, signal, quiet: true })
export const listHostProcesses = (params, signal) => service.get('/hostSystem/processes', { params, signal })
export const getHostProcess = (pid) => service.get('/hostSystem/processes/' + pid)
export const killHostProcess = ({ pid, startTicks }) => service.post('/hostSystem/processes/' + pid + '/kill', { startTicks })
export const getHostSSH = () => service.get('/hostSystem/ssh/overview')
export const getHostDisk = () => service.get('/hostSystem/disk/overview', { timeout: 35_000 })
export const pruneHostDisk = () => service.post('/hostSystem/disk/prune', { confirm: true }, { timeout: 80_000 })

export const listComputeAudit = (params, signal) => service.get('/hostSystem/audit', { params, signal, quiet: true })
