/** Leftmost DNS label that routes to a preview (see internal/preview). */
export const previewHostLabel = (id: string) => `p-${id}`

function isIPAddress(hostname: string): boolean {
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(hostname) || hostname.includes(':') || hostname.startsWith('[')
}

/**
 * Builds the address of a preview from the address the console is reached
 * at: the leftmost label is replaced with p-<id>, so the same code works for
 * soloqueue.example.com, a renamed domain, or a local loopback address
 * (127.0.0.1 and localhost become p-<id>.localhost).
 */
export function previewURL(id: string, consoleOrigin: string): string {
  let url: URL
  try {
    url = new URL(consoleOrigin)
  } catch {
    return ''
  }
  const label = previewHostLabel(id)
  const host = url.hostname
  if (host === 'localhost' || isIPAddress(host)) {
    url.hostname = `${label}.localhost`
  } else {
    const dot = host.indexOf('.')
    url.hostname = dot === -1 ? `${label}.${host}` : `${label}${host.slice(dot)}`
  }
  url.pathname = '/'
  url.search = ''
  url.hash = ''
  return url.toString()
}

/** Whether a preview was started by the given console session id (l1, l2:<id>). */
export function previewBelongsTo(ownerId: string | undefined, sessionId: string | undefined): boolean {
  if (!ownerId || !sessionId) return false
  return ownerId === sessionId || ownerId === sessionId.replace(/^l2:/, '')
}
