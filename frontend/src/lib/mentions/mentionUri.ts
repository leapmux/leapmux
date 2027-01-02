import type { MentionKind } from '~/generated/contracts/mentions'
import { MENTION_ALLOWED_PARAMS, MENTION_KINDS, MENTION_MAX_LABEL_LENGTH, MENTION_MAX_URI_LENGTH, MENTION_NEUTRALIZED_LABEL_CHARS, MENTION_PARAM_SEPARATOR, MENTION_PATH_BEARING_KINDS, MENTION_SCHEME } from '~/generated/contracts/mentions'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { detectFlavor, toPosixSeparators } from '~/lib/paths'

export type { MentionKind }

/** Class applied to rendered `leapmux:` mention chips in chat Markdown. */
export const MENTION_CHIP_CLASS = 'leapmux-mention-chip'
/** Data attribute carrying the validated mention kind on a rendered chip. */
export const MENTION_CHIP_ATTRIBUTE = 'data-leapmux-mention'
/** Data attribute carrying the canonical `leapmux:` URI on a rendered chip. */
export const MENTION_HREF_ATTRIBUTE = 'data-mention-href'
/** Data attribute marking a rendered chip whose target is currently closed, deleted, or offline. */
export const MENTION_UNAVAILABLE_ATTRIBUTE = 'data-mention-unavailable'
/** Custom MIME type used when dragging sidebar files, directories, or artifacts into an editor. */
export const MENTION_DRAG_MIME = 'application/x-leapmux-mention'

export interface BareMentionMatch {
  start: number
  end: number
  raw: string
  canonical: string
  parsed: ParsedMentionHref
}

const BARE_MENTION_RE = /(?:^|[\s([{"'—–-])(leapmux:[a-z0-9-]+\/[^\s<>()[\]"'`]+)/g
const TRAILING_SENTENCE_PUNCT_RE = /[.,;:!?]+$/

/**
 * Find validated bare `leapmux:` mention URIs inside plain prose text.
 * Trims trailing sentence punctuation before validating so `"Check leapmux:agent/ag_1."`
 * matches `leapmux:agent/ag_1` and leaves `.` as ordinary prose.
 */
export function scanBareMentionUris(text: string): BareMentionMatch[] {
  if (!text.includes(MENTION_SCHEME))
    return []
  const matches: BareMentionMatch[] = []
  BARE_MENTION_RE.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = BARE_MENTION_RE.exec(text)) !== null) {
    const full = m[0]
    const rawToken = m[1]!
    const start = m.index + (full.length - rawToken.length)
    const candidate = rawToken.replace(TRAILING_SENTENCE_PUNCT_RE, '')
    if (!candidate)
      continue
    const parsed = parseLeapMuxMentionHref(candidate)
    if (!parsed)
      continue
    let canonical: string
    try {
      canonical = formatLeapMuxMentionHref(parsed.kind, parsed.id, parsed.params)
    }
    catch {
      continue
    }
    matches.push({
      start,
      end: start + candidate.length,
      raw: candidate,
      canonical,
      parsed,
    })
  }
  return matches
}

export interface ParsedMentionHref {
  kind: MentionKind
  id: string
  params: Record<string, string>
}

export interface MentionMarkdownOptions {
  /** When true, emit a bare relative path (for files/dirs) or bare `leapmux:` URI instead of Markdown `[label](uri)`. */
  inCommandArgs?: boolean
}

const VALID_KINDS = new Set<string>(MENTION_KINDS)
const PATH_BEARING_KINDS = new Set<string>(MENTION_PATH_BEARING_KINDS)
const ALLOWED_PARAM_SETS = new Map<MentionKind, Set<string>>(
  (Object.entries(MENTION_ALLOWED_PARAMS) as [MentionKind, readonly string[]][]).map(
    ([kind, params]) => [kind, new Set(params)],
  ),
)

// oxlint-disable-next-line no-control-regex -- explicitly rejects ASCII control characters in raw URIs
const FORBIDDEN_RAW_URI_CHARS = /[\x00-\x20\x7F?#<>()[\]"'\\]/
const BIDI_CONTROL_RE = /[\u061C\u200E\u200F\u202A-\u202E\u2066-\u2069]/
// oxlint-disable-next-line no-control-regex -- explicitly rejects ASCII control characters in mention labels/params
const ASCII_CONTROL_RE = /[\x00-\x1F\x7F]/
const utf8Encoder = new TextEncoder()

export function isMentionKind(kind: string): kind is MentionKind {
  return VALID_KINDS.has(kind)
}

const TAB_MENTION_KINDS = ['agent', 'terminal', 'browser', 'computer', 'tab'] as const satisfies readonly MentionKind[]
/** The kinds of a mention that points at a tab. */
export type TabMentionKind = typeof TAB_MENTION_KINDS[number]

export function isTabMentionKind(kind: MentionKind): kind is TabMentionKind {
  return (TAB_MENTION_KINDS as readonly MentionKind[]).includes(kind)
}

/** The kind of a mention of a tab. `tab` is for the types that have no kind of their own. */
export function tabMentionKind(type: TabType): TabMentionKind {
  switch (type) {
    case TabType.AGENT:
      return 'agent'
    case TabType.TERMINAL:
      return 'terminal'
    case TabType.BROWSER:
      return 'browser'
    case TabType.COMPUTER:
      return 'computer'
    default:
      return 'tab'
  }
}

export function isPathBearingMentionKind(kind: MentionKind): boolean {
  return PATH_BEARING_KINDS.has(kind)
}

function isPathBearingParam(key: string): boolean {
  return key === 'dir' || key === 'path' || key === 'branch'
}

function isSafePathValue(val: string): boolean {
  if (val.includes('\\'))
    return false
  for (const seg of val.split('/')) {
    if (seg === '..')
      return false
  }
  return true
}

function hasDangerousChars(val: string): boolean {
  return ASCII_CONTROL_RE.test(val) || BIDI_CONTROL_RE.test(val)
}

function isValidMentionId(kind: MentionKind, id: string): boolean {
  if (!id || hasDangerousChars(id))
    return false
  if (!isPathBearingMentionKind(kind)) {
    return !id.includes('/') && !id.includes('\\')
  }
  if (kind === 'file' || kind === 'dir') {
    return isSafePathValue(id)
  }
  return !id.includes('\\')
}

function isValidMentionParam(key: string, val: string): boolean {
  if (!val || hasDangerousChars(val))
    return false
  if (key === 'dir' || key === 'path') {
    return isSafePathValue(val)
  }
  if (key === 'branch' && val.includes('\\')) {
    return false
  }
  return true
}

function shouldKeepRawByte(b: number, preserveSlash: boolean): boolean {
  if (b === 0x2F)
    return preserveSlash
  if ((b >= 0x41 && b <= 0x5A) || (b >= 0x61 && b <= 0x7A) || (b >= 0x30 && b <= 0x39))
    return true
  // '-', '_', '.', '~', ':', '@', '+'
  return b === 0x2D || b === 0x5F || b === 0x2E || b === 0x7E || b === 0x3A || b === 0x40 || b === 0x2B
}

function percentEncode(value: string, preserveSlash: boolean): string {
  const bytes = utf8Encoder.encode(value)
  let out = ''
  for (let i = 0; i < bytes.length; i++) {
    const b = bytes[i]!
    if (shouldKeepRawByte(b, preserveSlash)) {
      out += String.fromCharCode(b)
    }
    else {
      out += `%${b.toString(16).toUpperCase().padStart(2, '0')}`
    }
  }
  return out
}

function percentDecodeStrict(encoded: string): string | null {
  try {
    return decodeURIComponent(encoded)
  }
  catch {
    return null
  }
}

/**
 * Strictly parses and validates a `leapmux:<kind>/<encoded-id>[,k=v...]` URI.
 * Returns `null` for any invalid, malformed, or out-of-contract URI.
 */
export function parseLeapMuxMentionHref(raw: string): ParsedMentionHref | null {
  if (!raw || !raw.startsWith(MENTION_SCHEME))
    return null
  if (utf8Encoder.encode(raw).length > MENTION_MAX_URI_LENGTH)
    return null
  if (FORBIDDEN_RAW_URI_CHARS.test(raw))
    return null

  const rest = raw.slice(MENTION_SCHEME.length)
  const segments = rest.split(MENTION_PARAM_SEPARATOR)
  const head = segments[0] ?? ''
  const slashIdx = head.indexOf('/')
  if (slashIdx <= 0 || slashIdx === head.length - 1)
    return null

  const kind = head.slice(0, slashIdx)
  if (!isMentionKind(kind))
    return null

  const encodedId = head.slice(slashIdx + 1)
  const id = percentDecodeStrict(encodedId)
  if (id === null || !isValidMentionId(kind, id))
    return null

  const params: Record<string, string> = {}
  const allowed = ALLOWED_PARAM_SETS.get(kind)!
  for (let i = 1; i < segments.length; i++) {
    const seg = segments[i]!
    const eqIdx = seg.indexOf('=')
    if (eqIdx <= 0 || eqIdx === seg.length - 1)
      return null
    const key = seg.slice(0, eqIdx)
    const encodedVal = seg.slice(eqIdx + 1)
    if (!allowed.has(key) || Object.hasOwn(params, key))
      return null
    const decodedVal = percentDecodeStrict(encodedVal)
    if (decodedVal === null || !isValidMentionParam(key, decodedVal))
      return null
    params[key] = decodedVal
  }

  // A short raw Unicode address can exceed the byte limit after encoding.
  try {
    formatLeapMuxMentionHref(kind, id, params)
  }
  catch {
    return null
  }
  return { kind, id, params }
}

/**
 * Formats a validated mention descriptor into its canonical `leapmux:` URI
 * using the canonical parameter order from `contracts/mentions.json`.
 * Throws if any field violates the contract.
 */
export function formatLeapMuxMentionHref(
  kind: MentionKind,
  id: string,
  params?: Record<string, string | undefined>,
): string {
  if (!isMentionKind(kind))
    throw new Error(`Unsupported mention kind: ${String(kind)}`)
  if (!isValidMentionId(kind, id))
    throw new Error(`Invalid mention id for kind ${kind}`)

  let out = `${MENTION_SCHEME}${kind}/${percentEncode(id, isPathBearingMentionKind(kind))}`
  const allowedOrder = MENTION_ALLOWED_PARAMS[kind]
  const allowedSet = ALLOWED_PARAM_SETS.get(kind)!

  if (params) {
    for (const [key, val] of Object.entries(params)) {
      if (val === undefined || val === '')
        continue
      if (!allowedSet.has(key))
        throw new Error(`Parameter "${key}" is not allowed for mention kind "${kind}"`)
    }
    for (const key of allowedOrder) {
      const val = params[key]
      if (val === undefined || val === '')
        continue
      if (!isValidMentionParam(key, val))
        throw new Error(`Invalid value for parameter "${key}"`)
      out += `${MENTION_PARAM_SEPARATOR}${key}=${percentEncode(val, isPathBearingParam(key))}`
    }
  }

  // Keep punctuation that belongs to a bare address distinct from prose.
  out = out.replace(/[.:]$/, ch => ch === '.' ? '%2E' : '%3A')
  if (out.length > MENTION_MAX_URI_LENGTH)
    throw new Error(`Mention URI exceeds ${MENTION_MAX_URI_LENGTH} bytes`)
  return out
}

/**
 * Sanitizes an untrusted mention label: strips ASCII control and Unicode bidi
 * control characters, collapses whitespace to single spaces, neutralizes trigger
 * characters (`@`, `$`, `` ` ``, and word-leading `/`), and caps length at `MENTION_MAX_LABEL_LENGTH` code points.
 */
export function mentionDisplayLabel(raw: string): string {
  let out = ''
  let prevSpace = true
  for (const ch of raw) {
    const code = ch.codePointAt(0)!
    if (code < 0x20 || code === 0x7F || BIDI_CONTROL_RE.test(ch)) {
      if ((ch === '\n' || ch === '\r' || ch === '\t') && out.length > 0 && !prevSpace) {
        out += ' '
        prevSpace = true
      }
      continue
    }
    if (/\s/.test(ch)) {
      if (out.length > 0 && !prevSpace) {
        out += ' '
        prevSpace = true
      }
      continue
    }
    if (ch === '/') {
      out += prevSpace ? (MENTION_NEUTRALIZED_LABEL_CHARS['/'] ?? '／') : '/'
      prevSpace = false
      continue
    }
    prevSpace = false
    const neutralized = MENTION_NEUTRALIZED_LABEL_CHARS[ch]
    if (neutralized !== undefined) {
      out += neutralized
      continue
    }
    out += ch
  }

  const trimmed = out.trim()
  const codePoints = Array.from(trimmed)
  if (codePoints.length <= MENTION_MAX_LABEL_LENGTH)
    return trimmed
  if (MENTION_MAX_LABEL_LENGTH <= 1)
    return codePoints.slice(0, MENTION_MAX_LABEL_LENGTH).join('')
  return `${codePoints.slice(0, MENTION_MAX_LABEL_LENGTH - 1).join('')}…`
}

export function sanitizeMentionLabel(raw: string): string {
  return mentionDisplayLabel(raw).replace(/[\\[\]]/g, '\\$&')
}

/**
 * Formats a mention for insertion into Markdown or slash-command arguments.
 * Always emits `[sanitizedLabel](leapmux:<kind>/<encodedId>[,k=v...])` in normal
 * prose (with directory labels ending in `/`), and emits a bare relative path or
 * bare `leapmux:` URI when `options.inCommandArgs` is true.
 */
export function formatMentionMarkdown(
  kind: MentionKind,
  id: string,
  label: string,
  params?: Record<string, string | undefined>,
  options?: MentionMarkdownOptions,
): string {
  const uri = formatLeapMuxMentionHref(kind, id, params)
  if (options?.inCommandArgs) {
    if (kind === 'file' || kind === 'dir') {
      const normalized = kind === 'dir' && !id.endsWith('/') ? `${id}/` : id
      return /\s/.test(normalized) ? JSON.stringify(normalized) : normalized
    }
    return uri
  }
  const rawLabel = kind === 'dir' && label && !label.endsWith('/') ? `${label}/` : label
  const safeLabel = sanitizeMentionLabel(rawLabel) || sanitizeMentionLabel(id) || kind
  return `[${safeLabel}](${uri})`
}

/**
 * Format a file or directory mention link, falling back to `absolutePath` in
 * the URI whenever `displayPath` contains `..` traversal segments (e.g., a
 * sibling checkout formatted relative to another agent's working directory).
 */
export function formatPathMentionMarkdown(
  kind: 'file' | 'dir',
  displayPath: string,
  absolutePath: string,
  params?: Record<string, string | undefined>,
): string {
  const windows = detectFlavor(absolutePath) === 'win32'
  const normalizedDisplay = windows ? toPosixSeparators(displayPath) : displayPath
  const normalizedAbs = windows ? toPosixSeparators(absolutePath) : absolutePath
  const uriPath = normalizedDisplay.split('/').includes('..') ? normalizedAbs : normalizedDisplay
  try {
    return formatMentionMarkdown(kind, uriPath, displayPath, params)
  }
  catch {
    // Some valid filenames cannot fit the URI grammar. Keep the literal path.
    return `@${displayPath}`
  }
}
