import { isLocalhostName, isLocalOrPrivateIP, normalizeBindAddr, parseIPv4, parseIPv6 } from '~/lib/ipAddress'

/** Whether `host` identifies this machine or the local network, which a dev server serves over plain http. */
function isLocalHost(host: string): boolean {
  const withoutPort = host.replace(/:\d+$/, '')
  const name = normalizeBindAddr(withoutPort).toLowerCase().replace(/\.$/, '')
  if (!name)
    return false
  if (isLocalhostName(name) || isLocalOrPrivateIP(name))
    return true
  // Public IPv4 and IPv6 literals default to https:// rather than plain http://.
  if (parseIPv4(name) !== null || parseIPv6(name) !== null)
    return false
  return !name.includes('.')
}

/** Whether `raw` parses as a URL. */
function parses(raw: string): boolean {
  try {
    void new URL(raw)
    return true
  }
  catch {
    return false
  }
}

/**
 * The URL that the URL field's text asks for, or null when the text specifies
 * none.
 *
 * - A port alone, such as `5173`, opens `http://localhost:5173`: the dev server
 *   of an agent on the same Worker. A number out of the port range specifies
 *   nothing, whatever its length: a URL parser would read `123456` as the IPv4
 *   address 0.1.226.64.
 * - A URL with a scheme, and `about:blank`, stay as they are; the Worker
 *   refuses every scheme but http and https.
 * - A host, with a port or a path, gets `http://` when it identifies this machine
 *   or a local network (`localhost:5173/x`, `192.168.1.5`, `devbox`), and
 *   `https://` otherwise (`example.com`).
 */
export function browserUrlFromInput(text: string): string | null {
  const trimmed = text.trim()
  if (!trimmed || /\s/.test(trimmed))
    return null
  if (/^\d+$/.test(trimmed)) {
    const port = Number(trimmed)
    return port >= 1 && port <= 65535
      ? `http://localhost:${port}`
      : null
  }
  if (trimmed.toLowerCase() === 'about:blank')
    return 'about:blank'
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed)) {
    return parses(trimmed)
      ? trimmed
      : null
  }
  const host = trimmed.split(/[/?#]/, 1)[0] ?? ''
  const url = `${isLocalHost(host)
    ? 'http'
    : 'https'}://${trimmed}`
  return parses(url)
    ? url
    : null
}
