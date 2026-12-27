import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const read = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')

test('传输专用代理允许完整清单和上传分块，其他接口仍有单独限制', () => {
  const nginx = read('deploy/medai-tianqi/nginx.conf')
  const route = nginx.match(/location\s+=\s+\/api\/instance\/transfers\s*\{([^}]+)\}/)?.[1]
  assert.match(route, /proxy_pass\s+http:\/\/127\.0\.0\.1:18880\/instance\/transfers;/)
  const limit = Number(route.match(/client_max_body_size\s+(\d+)m;/i)?.[1])
  const manifest = Number(read('server/api/v1/instance/transfers.go').match(/MaxBytesReader\(c.Writer, c.Request.Body, (\d+)\s*<<\s*20\)/)?.[1])
  const chunk = Number(read('server/service/transfer/types.go').match(/const ChunkSize = (\d+)\s*<<\s*20/)?.[1])
  assert.equal(limit, Math.max(manifest, chunk))
  assert.match(nginx, /client_max_body_size\s+4m;/)
})
