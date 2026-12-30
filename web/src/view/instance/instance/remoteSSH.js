export function gatewayAddress(info) {
  if (typeof info?.host !== 'string' || !/^[a-zA-Z0-9:][a-zA-Z0-9.:-]*$/.test(info.host) ||
    !Number.isInteger(info.port) || info.port < 1 || info.port > 65535) return ''
  const host = info.host.includes(':') ? `[${info.host}]` : info.host
  return `${host}:${info.port}`
}

export function validTarget(row, info) {
  return !!gatewayAddress(info) && info.ownerId === row.userId && info.instanceId === row.ID &&
    typeof info.username === 'string' && /^inst-[1-9]\d*-[a-f0-9]{32}$/.test(info.username) &&
    info.username.startsWith('inst-' + row.ID + '-')
}

export function vscodeURI(row, info, mobile) {
  if (mobile || row.containerStatus !== 'running' || !row.hasWorkspace ||
    !validTarget(row, info) || info.ready !== true || !info.fingerprint) return ''

  // Remote-SSH HostInfo.toAuthorityString encodes the UTF-8 JSON as hex.
  const target = JSON.stringify({ hostName: info.host, user: info.username, port: info.port })
  const authority = Array.from(new TextEncoder().encode(target), byte => byte.toString(16).padStart(2, '0')).join('')
  return 'vscode://vscode-remote/ssh-remote+' + authority + '/data'
}
