import test from 'node:test'
import assert from 'node:assert/strict'
import { vscodeURI } from '../src/view/instance/instance/remoteSSH.js'

const row = { ID: 16, userId: 1, containerStatus: 'running', hasWorkspace: true }
const target = {
  host: '192.0.2.10', port: 2026, ownerId: 1, instanceId: 16, fingerprint: 'SHA256:example',
  username: 'inst-16-0123456789abcdef0123456789abcdef', ready: true
}

test('Remote-SSH authority contains only the gateway, current user and numeric port', () => {
  for (const host of [target.host, 'gateway.test', '2001:db8::1']) {
    const info = { ...target, host, password: 'excluded', path: '/other' }
    const uri = vscodeURI(row, info, false)
    const match = /^vscode:\/\/vscode-remote\/ssh-remote\+([0-9a-f]+)\/data$/.exec(uri)
    assert.ok(match)
    assert.deepEqual(JSON.parse(Buffer.from(match[1], 'hex').toString('utf8')), {
      hostName: target.username + '@' + host, port: 2026
    })
  }
})

test('a local HostName entry for the gateway cannot take over the Remote-SSH port', () => {
  const uri = vscodeURI(row, target, false)
  const authority = uri.split('+')[1].split('/')[0]
  const { hostName, port } = JSON.parse(Buffer.from(authority, 'hex').toString('utf8'))
  // Remote-SSH checks these three names before building the ssh/scp command.
  const lookups = [authority, hostName + ':' + port, hostName]
  assert.ok(!lookups.includes(target.host))
  assert.ok(!lookups.includes(target.host + ':22'))
  assert.equal(hostName, target.username + '@' + target.host)
  assert.equal(port, 2026)
})

test('do not launch stale, unready, mismatched or malformed targets', () => {
  assert.equal(vscodeURI(row, undefined, false), '')
  assert.equal(vscodeURI(row, target, true), '')
  assert.equal(vscodeURI({ ...row, containerStatus: 'exited' }, target, false), '')
  assert.equal(vscodeURI({ ...row, hasWorkspace: false }, target, false), '')
  for (const invalid of [
    { ownerId: 2 }, { instanceId: 1 }, { username: target.username.replace('16-', '1-') },
    { username: target.username + '@other' }, { ready: false }, { fingerprint: '' },
    { host: '-option' }, { host: 'user@gateway.test' }, { host: 'gateway.test\n    ProxyCommand unexpected' },
    { port: 0 }, { port: 65536 }, { port: '2026' }
  ]) {
    assert.equal(vscodeURI(row, { ...target, ...invalid }, false), '')
  }
})
