import test from 'node:test'
import assert from 'node:assert/strict'
import { duration, sampleRate, transferTiming } from '../src/view/transfers/transferRate.js'

const mb = 1024 ** 2
const job = { state: 'running', size: 200 * mb, received: 60 * mb }

test('续传只计算新增字节，分片发送期间不改变已确认进度', () => {
  const start = sampleRate(null, job.received, 0)
  assert.match(transferTiming(job, start), /正在测算/)
  const sent = sampleRate(start, 65 * mb, 2500)
  assert.equal(transferTiming(job, sent), '2.0 MB/s · 预计剩余 1 分钟 8 秒')
  const confirmed = sampleRate(sent, 65 * mb, 5000)
  assert.equal(confirmed.speed, mb)
  assert.equal(job.received, 60 * mb)
  assert.equal(transferTiming(job, sampleRate(confirmed, job.size, 5100)), '等待服务器确认')
})

test('平滑分片速度，停滞后停止估算，进度回退或长时间离开后重新测速', () => {
  let sample = sampleRate(null, 0, 0)
  sample = sampleRate(sample, 10 * mb, 5000)
  sample = sampleRate(sample, 10 * mb, 10000)
  assert.equal(sample.speed, mb)
  sample = sampleRate(sample, 10 * mb, 20000)
  assert.equal(transferTiming(job, sample), '0 B/s · 等待传输进度更新')
  sample = sampleRate(sample, 25 * mb, 25000)
  assert.equal(sample.speed, mb)
  assert.equal(sampleRate(sample, 0, 26000).speed, undefined)
  assert.equal(sampleRate(sample, 30 * mb, 45000).speed, undefined)
})

test('暂停、校验和传输完毕时不再显示剩余时间', () => {
  const sample = sampleRate(sampleRate(null, 0, 0), mb, 1000)
  for (const state of ['paused', 'waiting', 'verifying', 'done', 'failed', 'cancelled']) {
    assert.equal(transferTiming({ ...job, state }, sample), '')
  }
  assert.equal(transferTiming({ ...job, received: job.size }, sample), '')
  assert.equal(duration(4), '4 秒')
  assert.equal(duration(60), '1 分钟')
  assert.equal(duration(3720), '1 小时 2 分钟')
})
