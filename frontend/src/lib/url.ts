import { BROWSER_OFFLINE_DOCUMENT_RESERVED_HOST_SUFFIXES } from '~/generated/contracts/browser-documents'

const WWW_PREFIX_RE = /^www\./

/**
 * Best-effort hostname extraction. Returns the URL hostname with a leading
 * `www.` stripped, or the original string when the URL fails to parse.
 */
export function extractDomain(url: string): string {
  try {
    return new URL(url).hostname.replace(WWW_PREFIX_RE, '')
  }
  catch {
    return url
  }
}

/**
 * Best-effort `host` (`hostname[:port]`) extraction from a URL string.
 * Returns `''` when the input is empty or fails to parse.
 */
export function extractUrlHost(url: string | undefined): string {
  if (!url)
    return ''
  try {
    return new URL(url).host
  }
  catch {
    return ''
  }
}

/**
 * Whether `host` is a synthetic offline Browser document host reserved by
 * `contracts/browser-documents.json` (which has no routable external address).
 */
export function isReservedOfflineDocumentHost(host: string): boolean {
  const normalized = host.trim().replace(/^\[|\]$/g, '').replace(/\.+$/, '').toLowerCase()
  if (!normalized)
    return false
  return BROWSER_OFFLINE_DOCUMENT_RESERVED_HOST_SUFFIXES.some((suffix) => {
    const bare = suffix.startsWith('.')
      ? suffix.slice(1)
      : suffix
    return normalized === bare || normalized.endsWith(suffix)
  })
}

/**
 * The host of a Browser tab's URL, with its port: `localhost:5173`.
 *
 * Empty for `about:blank`, for synthetic offline document hosts
 * (`.doc.leapmux.invalid` / `.doc.leapmux.internal`), for a tab whose payload
 * has not arrived, and for a string that does not parse.
 */
export function browserUrlHost(url: string | undefined): string {
  const host = extractUrlHost(url)
  if (!host)
    return ''
  const hostname = host.startsWith('[')
    ? host.slice(1, host.indexOf(']'))
    : host.replace(/:\d+$/, '')
  return isReservedOfflineDocumentHost(hostname)
    ? ''
    : host
}
