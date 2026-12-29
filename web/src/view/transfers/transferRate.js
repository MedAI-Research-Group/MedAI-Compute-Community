import { displayBytes } from '../../utils/hostFormat.js'

const windowMs = 15000

// Keep one sample across the window boundary so a slow chunk still counts.
export function sampleRate(previous, bytes, now = performance.now()) {
  if (!previous || bytes < previous.bytes || now - previous.time > windowMs) {
    return { bytes, time: now, history: [{ bytes, time: now }] }
  }
  if (now - previous.time < 500) return bytes === previous.bytes ? previous : { ...previous, bytes }
  const history = previous.history.slice()
  while (history.length > 1 && history[1].time <= now - windowMs) history.shift()
  const first = history[0]
  const elapsed = now - first.time
  const speed = bytes > first.bytes || elapsed >= windowMs ? (bytes - first.bytes) * 1000 / elapsed : undefined
  history.push({ bytes, time: now })
  return { bytes, time: now, history, speed }
}

export function duration(seconds) {
  if (seconds < 60) return seconds + ' 秒'
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds % 3600 / 60)
  if (hours) return hours + ' 小时' + (minutes ? ' ' + minutes + ' 分钟' : '')
  return minutes + ' 分钟' + (seconds % 60 ? ' ' + seconds % 60 + ' 秒' : '')
}

export function transferTiming(item, sample) {
  if (item.state !== 'running' || !item.size || item.received >= item.size) return ''
  if (sample?.bytes >= item.size) return '等待服务器确认'
  if (sample?.speed === undefined) return '正在测算传输速度…'
  if (!sample.speed) return '0 B/s · 等待传输进度更新'
  const seconds = Math.ceil((item.size - sample.bytes) / sample.speed)
  return displayBytes(sample.speed, true) + ' · 预计剩余 ' + duration(seconds)
}
