export const outcomes = { success: '成功', failed: '失败', interrupted: '中断', cancelled: '已取消' }
export const archiveStates = { starting: '启动中', waiting: '等待启动', running: '运行中', unknown: '状态未知', ...outcomes }
export const progressLabels = { running: archiveStates.running, ...outcomes, cancelled: '取消', unknown: '待核对' }
