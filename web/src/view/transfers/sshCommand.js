import client from './sshUpload.py?raw'

function validHost(host) {
  if (typeof host !== 'string' || !host || host.length > 253) return false
  if (host.includes(':')) {
    if (!/^[0-9a-fA-F:.]+$/.test(host)) return false
    try {
      return Boolean(new URL(`http://[${host}]/`).hostname)
    } catch {
      return false
    }
  }
  return host.split('.').every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label))
}

export function sshCommand(config, id) {
  const { host, port, fingerprint } = config || {}
  if (!validHost(host) || !Number.isInteger(port) || port < 1 || port > 65535 ||
    !Number.isSafeInteger(id) || id <= 0 || typeof fingerprint !== 'string' ||
    !/^SHA256:[A-Za-z0-9+/]{43}$/.test(fingerprint)) return ''
  return `python3 -I - '${host}' ${port} ${id} '${fingerprint}' <<'MEDAI_UPLOAD'
${client.trimEnd()}
MEDAI_UPLOAD`
}
