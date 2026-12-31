import { existsSync } from 'node:fs'
import { resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test as base } from '@playwright/test'

const dist = resolve(process.env.PLAYWRIGHT_WEB_ROOT || fileURLToPath(new URL('../../dist/', import.meta.url)))
const GiB = 1024 ** 3
const timestamp = '2026-01-01T08:00:00.000Z'
const networkPoint = { timestamp, txBytesPerSec: 67000, rxBytesPerSec: 1644000, byInterface: {} }
const diskPoint = { timestamp, readBytesPerSec: 430000, writeBytesPerSec: 790000 }
export const metrics = {
  load: { load1: 1.82, load5: 1.66, load15: 1.59, loadPercent: 15.2, cpuCores: 12 },
  cpu: {
    usedPercent: 31.8, cores: 12, physicalCores: 6, logicalCores: 12,
    modelName: 'CPU 测试节点', mhz: 3300, userPercent: 20, systemPercent: 11.8, idlePercent: 68.2, iowaitPercent: 0
  },
  memory: {
    usedPercent: 48.4, usedBytes: 31 * GiB, totalBytes: 64 * GiB,
    freeBytes: 33 * GiB, availableBytes: 33 * GiB, sharedBytes: 0, cachedBytes: 0, buffersBytes: 0,
    swapTotalBytes: 0, swapUsedBytes: 0, swapFreeBytes: 0
  },
  disks: [
    { mount: '/', usedPercent: 14.2, usedBytes: 142 * GiB, totalBytes: 1000 * GiB },
    {
      mount: '/data', usedPercent: 56, usedBytes: 1120 * GiB, totalBytes: 2000 * GiB, availBytes: 880 * GiB,
      allocation: {
        actualUsedBytes: 136 * GiB, actualUsedPercent: 6.8,
        volumeBytes: 1000 * GiB, volumeUsedBytes: 16 * GiB, volumeAvailBytes: 984 * GiB
      }
    }
  ],
  gpus: [],
  host: { hostname: 'compute-test', os: 'Linux', arch: 'amd64', kernel: '6.8', ip: '127.0.0.1', uptimeSeconds: 92623 },
  instances: { runningCount: 0, totalCount: 0, recent: [] },
  jumpbox: { host: 'compute.test', port: '2222' },
  network: { history: [networkPoint], all: networkPoint, byInterface: {}, interfaces: [] },
  diskIo: { ...diskPoint, history: [diskPoint] },
  topProcesses: { cpu: [], memory: [] }
}

const menuItem = (name, title, icon, children = []) => ({ name, meta: { title, icon }, children })
const memberMenu = [
  menuItem('dashboard', '仪表盘', 'Odometer'),
  menuItem('instance', '实例管理', 'Box'),
  menuItem('workDirectories', '工作目录', 'FolderOpened'),
  menuItem('transfers', '传输中心', 'Sort'),
  menuItem('datasets', '数据集', 'Folder'),
  menuItem('models', '模型库', 'Box')
]
const adminMenu = [
  ...memberMenu,
  menuItem('productSpec', '产品规格', 'Grid'),
  menuItem('imageRegistry', '镜像库', 'Box'),
  menuItem('computeNode', '算力节点', 'Cpu'),
  menuItem('usersAccess', '用户与权限', 'User'),
  menuItem('hostSystem', '系统', 'Setting', [
    menuItem('hostMonitor', '主机监控', 'Monitor'),
    menuItem('hostFiles', '文件', 'FolderOpened'), menuItem('hostAudit', '操作审计', 'Document'),
    menuItem('portForward', '端口转发', 'Connection')
  ])
]

function apiResponse(url, role) {
  const admin = role === 'admin'
  const user = {
    ID: 1, uuid: 'fixture-account', userName: 'ui-test',
    nickName: admin ? '算力管理员' : '课题组成员', authorityId: admin ? 888 : role === 'legacy' ? 9001 : 9002,
    computeRole: ['member', 'pre-lifecycle'].includes(role) ? 'member' : undefined,
    canManageInstances: role === 'member',
    canCreateInstances: role === 'member'
  }
  const privateDataset = url.searchParams.get('visibility') === 'private'
  const dataset = privateDataset ? 'private-ecg' : 'public-ecg'
  const path = url.searchParams.get('path') || ''

  switch (url.pathname) {
    case '/api/base/sso/exchange':
    case '/api/base/login': return { user }
    case '/api/user/getUserInfo': return { userInfo: user }
    case '/api/menu/getMenu': return { menus: admin ? adminMenu : memberMenu.filter(item => role !== 'legacy' || item.name !== 'transfers') }
    case '/api/system/hostMetrics': return metrics
    case '/api/system/getJumpboxConfig': return { enabled: true, ...metrics.jumpbox }
    case '/api/hostSystem/audit': return admin ? {
      total: 1, pageSize: 30, list: [{
        time: timestamp, action: 'instance.stop', actorId: 1, ownerId: 27, actorKind: 'admin',
        target: 'instance/7', instanceId: 7, result: 'success', requestId: 'audit-request-7'
      }]
    } : undefined
    case '/api/computeNode/getComputeNodeList': return admin ? { list: [], total: 0, page: 1, pageSize: 10 } : undefined
    case '/api/hostSystem/memberContainers': return admin ? [] : undefined
    case '/api/hostSystem/files/list': return admin ? { path, parent: '/', writable: false, entries: [] } : undefined
    case '/api/instance/sshKeys': return [{ id: 1, fingerprint: 'SHA256:test-personal-key' }]
    case '/api/instance/resetPassword': return { id: 7, initialSshPassword: 'OneTimePassword83', canRevealSshPassword: true, sshCommand: 'ssh -p 2222 inst-7@compute.test' }
    case '/api/instance/getInstanceList': {
      const list = admin ? [] : [{
        ID: 7, containerId: 'fixture', name: 'existing-container', userId: user.ID, containerStatus: 'running',
        hasSshPassword: true, canRevealSshPassword: role === 'member', mountedDatasets: ['public:public-ecg']
      }]
      return { list, page: 1, pageSize: 10, total: list.length }
    }
    case '/api/instance/getInstanceDataSource': return {
      imageId: [{ value: 1, label: 'PyTorch 2.5' }],
      specId: [{ value: 1, name: '基础 CPU', cpu_cores: 4, memory_gb: 8, system_disk_gb: 1 }],
      systemDiskQuota: [{ configured: true, supported: true, limitGiB: 4, remainingGiB: 4 }],
      nodeId: [], userId: [], allNodes: []
    }
    case '/api/instance/gpuSharing': return { admin, managed: false, contributor: false, cards: [] }
    case '/api/instance/idle': return { instances: [] }
    case '/api/instance/systemDisk': return admin ? { accounts: [], nodes: [], configured: false } : undefined
    case '/api/instance/gpuInventory': return admin ? [] : undefined
    case '/api/instance/storageQuota': return { accounts: [] }
    case '/api/instance/computeQuota': return { accounts: [{ used: {}, reserved: {} }] }
    case '/api/instance/getAvailableNodes': return []
    case '/api/models': return []
    case '/api/instance/resourceMoves': return []
    case '/api/instance/resourceApprovals': return admin ? [] : undefined
    case '/api/instance/gpuGrant': return { actor: user.ID, admin, rows: [], targets: [] }
    case '/api/instance/transfers': return { jobs: [], directories: [] }
    case '/api/instance/gpuQueue': return { requests: [], capacity: { available: 0, states: [] } }
    case '/api/instance/resourceOwners': return [{ id: 2, username: 'member', nickName: '成员' }]
    case '/api/models/quota': return { private: {}, public: {} }
    case '/api/models/reviews': return []
    case '/api/instance/datasetLibrary': return {
      datasets: [], tasks: [], reviews: [], quota: { total: GiB, used: 0, reserved: 0, remaining: GiB }
    }
    case '/api/datasets/tree': return {
      path, parent: '', folders: [{ path: dataset, name: dataset, hasChildren: false }], nextOffset: null
    }
    case '/api/datasets/files/list': return {
      path, parent: '', writable: admin || privateDataset,
      entries: [{ path: dataset, name: dataset, isDir: true, readable: true }]
    }
  }
}

export const test = base.extend({
  role: ['admin', { option: true }],
  app: [async ({ page, baseURL, role }, use) => {
    if (!existsSync(resolve(dist, 'index.html'))) {
      throw new Error(`No index.html at ${dist}. Build the web app or set PLAYWRIGHT_WEB_ROOT to the extracted release web directory.`)
    }

    const pageErrors = []
    const unexpectedRequests = []
    page.on('pageerror', (error) => pageErrors.push(error.message))
    await page.route('**/*', (route) => {
      const url = new URL(route.request().url())
      if (url.origin === baseURL) {
        if (url.pathname.startsWith('/api/')) {
          if (role === 'disabled' && url.pathname === '/api/base/sso/exchange') {
            return route.fulfill({ status: 401, json: { code: 7, msg: '账号已停用' } })
          }
          const data = apiResponse(url, role)
          if (data !== undefined) return route.fulfill({ json: { code: 0, data, msg: '' } })
        } else {
          const asset = resolve(dist, '.' + (url.pathname === '/' ? '/index.html' : url.pathname))
          if (asset.startsWith(dist + sep) && existsSync(asset)) return route.fulfill({ path: asset })
        }
      }
      unexpectedRequests.push(`${route.request().method()} ${url.origin}${url.pathname}`)
      return route.abort()
    })

    await use()

    expect(unexpectedRequests, 'Only requests covered by the isolated fixture should be sent').toEqual([])
    expect(pageErrors, 'No uncaught browser errors').toEqual([])
  }, { auto: true }]
})

export { expect }

export async function signIn(page) {
  await page.goto('/#/login')
  await page.getByRole('heading', { name: '登录算力工作空间' }).waitFor()
  await page.getByLabel('账号', { exact: true }).fill('ui-test')
  await page.getByLabel('密码', { exact: true }).fill('fixture-password')
  await page.getByRole('button', { name: '登录工作台' }).click()
  await expect(page.getByRole('heading', { name: /工作台/ })).toBeVisible()
}
