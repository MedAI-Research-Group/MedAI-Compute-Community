export function displayBytes(bytes, rate = false) {
  if (!Number.isFinite(bytes)) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  const power = bytes < 1024 ? 0 : Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1)
  return (bytes / 1024 ** power).toFixed(power ? 1 : 0) + ' ' + units[power] + (rate ? '/s' : '')
}

export function percentage(value) {
  return Number.isFinite(value) ? value.toFixed(1) + '%' : '—'
}

export function number(value) {
  return Number.isFinite(value) ? value.toLocaleString('zh-CN') : '—'
}

export function localDateTime(value) {
  return value && !value.startsWith('0001-') ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—'
}
