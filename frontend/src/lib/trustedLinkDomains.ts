import {
  MAX_TRUSTED_LINK_DOMAIN_LENGTH,
  MAX_TRUSTED_LINK_DOMAINS,
  TRUSTED_LINK_DISALLOWED_WILDCARD_SUFFIXES,
} from '~/generated/contracts/trusted-links'

const DISALLOWED_WILDCARD_SUFFIXES: ReadonlySet<string> = new Set(TRUSTED_LINK_DISALLOWED_WILDCARD_SUFFIXES)

const IPV4_PATTERN = /^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/
const DNS_LABEL_PATTERN = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const ALL_DIGITS_PATTERN = /^\d+$/

/** Suggested trust targets derived from the URL of an untrusted-link dialog. */
export interface TrustedLinkCandidates {
  /** Canonical exact host (e.g. `review.acme.example`, `github.com`, `192.168.1.10`, `[::1]`). */
  readonly exactHost: string
  /** Display label for the wildcard option, or null when no wildcard suggestion applies. */
  readonly wildcardLabel: string | null
  /** Domain patterns added when the user chooses the wildcard option. */
  readonly wildcardPatterns: readonly string[]
}

function isCanonicalIPv4(value: string): boolean {
  if (!IPV4_PATTERN.test(value))
    return false
  return value.split('.').every(octet => Number(octet) <= 255)
}

function isCanonicalBracketedIPv6(value: string): boolean {
  if (!value.startsWith('[') || !value.endsWith(']') || value.includes('%'))
    return false
  try {
    const parsed = new URL(`https://${value}/`)
    return parsed.hostname === value && parsed.hostname.startsWith('[') && parsed.hostname.endsWith(']')
  }
  catch {
    return false
  }
}

function validateDNSName(name: string, requireMultiLabel: boolean): string | null {
  if (name === '' || name.startsWith('.') || name.endsWith('.'))
    return 'Domain must not start or end with a dot.'
  const labels = name.split('.')
  if (requireMultiLabel && labels.length < 2)
    return 'Wildcard domain must have at least two labels (for example, *.example.com).'
  for (const label of labels) {
    if (!DNS_LABEL_PATTERN.test(label))
      return 'Each label must be 1–63 lowercase letters, digits, or interior hyphens.'
  }
  const lastLabel = labels[labels.length - 1]
  if (labels.length >= 2 && lastLabel !== undefined && ALL_DIGITS_PATTERN.test(lastLabel))
    return 'Top-level label must not be all digits.'
  return null
}

/**
 * Normalize user-entered domain input (including pasted URLs or uppercase /
 * Unicode hostnames) into canonical lowercase ASCII / punycode form.
 *
 * Invalid inputs are returned trimmed and lowercased so `validateTrustedDomainPattern`
 * can report the exact validation error instead of silently discarding text.
 */
export function normalizeTrustedDomainInput(raw: string): string {
  const trimmed = raw.trim()
  if (trimmed === '')
    return ''

  // Pasted full http(s) URL -> extract its canonical hostname.
  if (/^https?:\/\//i.test(trimmed)) {
    try {
      const parsed = new URL(trimmed)
      return parsed.hostname.replace(/\.+$/, '').toLowerCase()
    }
    catch {
      return trimmed.toLowerCase()
    }
  }

  const isWildcard = trimmed.startsWith('*.')
  const rawHost = (isWildcard
    ? trimmed.slice(2)
    : trimmed).replace(/\.+$/, '')

  if (rawHost === '' || /[\s/?#\\@]/.test(rawHost))
    return trimmed.toLowerCase()

  // Convert Unicode / mixed-case hostnames to canonical lowercase punycode
  // when URL parsing succeeds without changing ports/paths.
  if (!rawHost.includes('*') && (!rawHost.includes(':') || (rawHost.startsWith('[') && rawHost.endsWith(']')))) {
    try {
      const parsed = new URL(`https://${rawHost}/`)
      const canonical = parsed.hostname.replace(/\.+$/, '').toLowerCase()
      if (canonical !== '') {
        return isWildcard
          ? `*.${canonical}`
          : canonical
      }
    }
    catch {
      // Fall through to lowercased raw form so the validator produces a specific message.
    }
  }

  const lowerHost = rawHost.toLowerCase()
  return isWildcard
    ? `*.${lowerHost}`
    : lowerHost
}

/**
 * Validate a canonical trusted-link domain pattern, matching Go's
 * `usersettings.ValidateTrustedLinkDomain` rule for rule.
 *
 * Returns `null` when valid, or a user-facing error message when invalid.
 */
export function validateTrustedDomainPattern(pattern: string): string | null {
  if (pattern === '')
    return 'Enter a domain such as example.com or *.example.com.'
  if (pattern.length > MAX_TRUSTED_LINK_DOMAIN_LENGTH)
    return `Domain pattern must be at most ${MAX_TRUSTED_LINK_DOMAIN_LENGTH} characters.`
  if (/[\s/?#\\@]/.test(pattern))
    return 'Enter a bare hostname or *.domain pattern without a scheme, path, or spaces.'
  for (let i = 0; i < pattern.length; i++) {
    const code = pattern.charCodeAt(i)
    if (code < 0x21 || code > 0x7E)
      return 'Domain pattern must use ASCII characters only.'
    if (code >= 0x41 && code <= 0x5A)
      return 'Domain pattern must be lowercase.'
  }

  if (pattern.startsWith('*.')) {
    const base = pattern.slice(2)
    if (base.includes('*'))
      return 'Wildcard is allowed only as a leading *. prefix.'
    if (isCanonicalIPv4(base) || base.startsWith('[') || base.endsWith(']'))
      return 'Wildcards cannot be used with IP addresses.'
    const dnsErr = validateDNSName(base, true)
    if (dnsErr !== null)
      return dnsErr
    if (DISALLOWED_WILDCARD_SUFFIXES.has(base))
      return `Wildcard *.${base} is too broad. Trust a specific subdomain instead.`
    return null
  }

  if (pattern.includes('*'))
    return 'Wildcard is allowed only as a leading *. prefix.'

  if (pattern.startsWith('[') || pattern.endsWith(']')) {
    if (!isCanonicalBracketedIPv6(pattern))
      return 'Enter a valid canonical IPv6 address in brackets (for example, [::1]).'
    return null
  }

  if (isCanonicalIPv4(pattern))
    return null

  if (pattern.includes(':'))
    return 'Enter a bare hostname without a port number.'

  return validateDNSName(pattern, false)
}

/**
 * Parse an untrusted stored or wire trusted-domain list.
 *
 * Returns a fresh array when every entry is valid and unique within the cap,
 * or `undefined` when the value is malformed so the caller falls back cleanly.
 */
export function parseTrustedDomainList(raw: unknown): string[] | undefined {
  if (!Array.isArray(raw) || raw.length > MAX_TRUSTED_LINK_DOMAINS)
    return undefined
  const seen = new Set<string>()
  const out: string[] = []
  for (const item of raw) {
    if (typeof item !== 'string')
      return undefined
    if (validateTrustedDomainPattern(item) !== null)
      return undefined
    if (seen.has(item))
      return undefined
    seen.add(item)
    out.push(item)
  }
  return out
}

/**
 * Whether `hostname` matches any entry in `trustedDomains`.
 *
 * Exact entries match only that host; wildcard entries (`*.foo.com`) match
 * subdomains at any depth (`a.foo.com`, `a.b.foo.com`) and never the apex
 * `foo.com` itself.
 */
export function isTrustedLinkHost(hostname: string, trustedDomains: readonly string[]): boolean {
  const normalized = hostname.trim().replace(/\.+$/, '').toLowerCase()
  if (normalized === '' || trustedDomains.length === 0)
    return false
  for (const entry of trustedDomains) {
    if (entry.startsWith('*.')) {
      const suffix = entry.slice(1) // ".foo.com"
      if (normalized.length > suffix.length && normalized.endsWith(suffix))
        return true
      continue
    }
    if (normalized === entry)
      return true
  }
  return false
}

/**
 * Derive the exact-host and wildcard trust options for the untrusted-link
 * dialog from a target URL.
 *
 * - For a subdomain whose parent is a valid wildcard base (e.g.
 *   `review.acme.example` -> `*.acme.example`), suggests that parent wildcard.
 * - For an apex domain (e.g. `acme.example`) or a tenant root under a
 *   disallowed wildcard suffix (e.g. `example.co.uk`, `myuser.github.io`),
 *   suggests adding both the exact host and its subdomains (`acme.example` and
 *   `*.acme.example`) so the clicked link is also trusted under strict wildcard
 *   matching.
 * - For IP literals and single-label hosts (`intranet`), omits the wildcard
 *   option.
 */
export function suggestTrustedLinkCandidates(uri: string): TrustedLinkCandidates | null {
  let parsed: URL
  try {
    parsed = new URL(uri)
  }
  catch {
    return null
  }
  const exactHost = parsed.hostname.replace(/\.+$/, '').toLowerCase()
  if (exactHost === '' || validateTrustedDomainPattern(exactHost) !== null)
    return null

  if (isCanonicalIPv4(exactHost) || isCanonicalBracketedIPv6(exactHost)) {
    return { exactHost, wildcardLabel: null, wildcardPatterns: [] }
  }

  const labels = exactHost.split('.')
  if (labels.length < 2) {
    return { exactHost, wildcardLabel: null, wildcardPatterns: [] }
  }

  const parent = labels.slice(1).join('.')
  if (validateTrustedDomainPattern(`*.${parent}`) === null) {
    const wildcard = `*.${parent}`
    return {
      exactHost,
      wildcardLabel: wildcard,
      wildcardPatterns: [wildcard],
    }
  }

  // Apex domain (e.g. github.com) or tenant root under a disallowed suffix
  // (e.g. example.co.uk, myuser.github.io): strict *.exactHost does not match
  // exactHost itself, so offer adding both together.
  if (validateTrustedDomainPattern(`*.${exactHost}`) === null) {
    const wildcard = `*.${exactHost}`
    return {
      exactHost,
      wildcardLabel: `${exactHost} and ${wildcard}`,
      wildcardPatterns: [exactHost, wildcard],
    }
  }

  return { exactHost, wildcardLabel: null, wildcardPatterns: [] }
}

/** Whether two domain lists contain the same entries in the same order. */
export function areDomainListsEqual(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i])
      return false
  }
  return true
}
