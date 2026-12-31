// Local review uses the regular Vue app and the platform's published web origins.
// Keep live credentials and data out of the fixtures and the production build.
import project from './vite.config.js'

const local = 'localhost:5174'
const origin = 'http://' + local
const weekly = '/api/compute-platform/login'
const posts = new Set([weekly, '/api/base/login', '/api/base/sso/exchange', '/api/jwt/jsonInBlacklist',
  '/api/menu/getMenu', '/api/menu/getMenuList', '/api/menu/getBaseMenuTree', '/api/menu/getMenuAuthority',
  '/api/menu/getBaseMenuById', '/api/user/getUserList', '/api/authority/getAuthorityList',
  '/api/authorityBtn/getAuthorityBtn', '/api/casbin/getPolicyPathByAuthorityId', '/api/api/getAllApis', '/api/api/getApiList'])
const reads = new Set([
  'user/getUserInfo', 'system/hostMetrics', 'system/getJumpboxConfig', 'models', 'models/quota', 'models/reviews',
  'models/reviews/file', 'workDirectories/list', 'workDirectories/copies',
  'computeNode/getComputeNodeList', 'computeNode/findComputeNode', 'productSpec/getProductSpecList',
  'productSpec/findProductSpec', 'imageRegistry/getImageRegistryList', 'imageRegistry/findImageRegistry',
  'portForward/getPortForwardList', 'portForward/findPortForward', 'portForward/getServerIP',
  'portForward/getAllForwarderStatus', 'portForward/getForwarderStatus',
  ...['datasetLibrary', 'datasetImpact', 'resourceOwners', 'resourceMoves', 'resourceApprovals', 'transfers',
    'gpuInventory', 'gpuSharing', 'gpuQueue', 'gpuOptions', 'gpuGrant', 'gpuUsage', 'computeQuota', 'storageQuota',
    'systemDisk', 'specCapacity', 'getInstanceList', 'getInstanceDataSource', 'findInstance', 'idle', 'sshKeys',
    'notices', 'training', 'environmentInventory', 'shutdownPlan', 'getContainerLogs', 'switchProgress']
    .map(key => 'instance/' + key),
  ...['memberContainers', 'audit', 'processes', 'monitor', 'ssh/overview', 'disk/overview', 'networkPolicy',
    'devComponents', 'ssh/account'].map(key => 'hostSystem/' + key)
])

function permitted(method, path) {
  if (method === 'POST') return posts.has(path)
  if (method !== 'GET' || !path.startsWith('/api/')) return false
  const route = path.slice(5)
  return reads.has(route) || /^hostSystem\/processes\/\d+$/.test(route) ||
    /^(datasets|instance|models|workDirectories|hostSystem)\/files\/(list|content|download)$/.test(route) ||
    /^(datasets|models)\/tree$/.test(route)
}

const guard = {
  name: 'review-only',
  configureServer(server) {
    server.middlewares.use((req, res, next) => {
      const path = req.url.split('?')[0]
      const sameSite = req.headers.host === local && (!req.headers.origin || req.headers.origin === origin) &&
        (!path.startsWith('/api') || !req.headers['sec-fetch-site'] || req.headers['sec-fetch-site'] === 'same-origin')
      if (sameSite && (!path.startsWith('/api') || permitted(req.method, path))) return next()
      res.writeHead(403, { 'Content-Type': 'application/json; charset=utf-8' })
      res.end(JSON.stringify({ code: 7, msg: '本地审阅模式下不执行此操作，线上数据未修改。' }))
    })
  }
}

export default ({ mode }) => {
  const host = process.env.MEDAI_REVIEW_HOST
  if (mode !== 'review' || !host || !/^[a-z0-9.-]+$/i.test(host)) throw new Error('请设置审阅主机并使用 review 模式')
  process.env.VITE_BASE_API = '/api'
  process.env.VITE_MEDAI_COMPUTE_ORIGIN = origin
  process.env.VITE_MEDAI_PULSE_URL = origin
  function forward(pulse = false) {
    return {
      target: 'http://' + host + (pulse ? ':8765' : ''), changeOrigin: true, ws: false, followRedirects: false,
      configure(proxy) {
        proxy.on('proxyReq', (out, req) => {
          if (req.headers.origin) out.setHeader('origin', 'http://' + host)
          out.setHeader('referer', 'http://' + host + '/')
          if (pulse) out.removeHeader('cookie')
        })
        proxy.on('proxyRes', response => {
          if (pulse) delete response.headers['set-cookie']
          response.headers['cache-control'] = 'no-store'
        })
      }
    }
  }
  return {
    ...project, plugins: [guard, ...project.plugins],
    server: { open: false, host: '127.0.0.1', port: 5174, strictPort: true, cors: false,
      proxy: { [weekly]: forward(true), '/api/': forward() } }
  }
}
