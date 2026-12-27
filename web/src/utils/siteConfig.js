// Read only the browser-visible settings applied by the trusted deployer.
const meta = document.head.querySelector('meta[name="medai-site"]')
const site = meta ? JSON.parse(meta.content) : {}

export const computeOrigin = site.computeOrigin ?? import.meta.env.VITE_MEDAI_COMPUTE_ORIGIN
export const pulseURL = site.pulseUrl ?? import.meta.env.VITE_MEDAI_PULSE_URL
export const sshTarget = site.sshTarget ?? import.meta.env.VITE_HOST_FILES_SSH_TARGET?.trim()
