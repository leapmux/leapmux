import { safeDecodeURIComponent } from './paths'

/** Attribute marking a fragment-only (`#...`) hyperlink span emitted by the Markdown worker. */
export const FRAGMENT_LINK_ATTRIBUTE = 'data-fragment-link'
/** Attribute storing a document-scoped anchor identifier on rendered Markdown headings and footnotes. */
export const MARKDOWN_ANCHOR_ATTRIBUTE = 'data-md-anchor'
/** Attribute storing the 1-based inclusive starting source line on opt-in rendered Markdown blocks. */
export const MARKDOWN_LINE_START_ATTRIBUTE = 'data-md-line-start'
/** Attribute storing the 1-based inclusive ending source line on opt-in rendered Markdown blocks. */
export const MARKDOWN_LINE_END_ATTRIBUTE = 'data-md-line-end'
/** Attribute scoping anchor and line-block lookups to one Markdown document root (including carousel slides). */
export const MARKDOWN_DOCUMENT_ATTRIBUTE = 'data-markdown-document'
/** Attribute marking the currently targeted rendered Markdown anchor element. */
export const MARKDOWN_ANCHOR_TARGET_ATTRIBUTE = 'data-md-anchor-target'
/** Attribute marking rendered Markdown blocks overlapping the active source line selection. */
export const MARKDOWN_LINE_SELECTED_ATTRIBUTE = 'data-md-line-selected'

/** 1-based inclusive line range with `startLine <= endLine`. */
export interface LineRange {
  startLine: number
  endLine: number
}

/** Navigation intent targeting an anchor fragment and/or line range inside a file viewer. */
export interface FileNavigationRequest {
  /** Decoded fragment without leading `#`. */
  fragment?: string | undefined
  lineRange?: LineRange | undefined
}

/** Client-local navigation target with a strictly monotonic nonce so repeat clicks re-trigger jumps. */
export interface FileNavigationTarget extends FileNavigationRequest {
  nonce: number
}

// GitHub-compatible heading slugger stripping: keep Unicode letters, combining marks,
// digits, whitespace, underscores, and hyphens (`github-slugger/regex.js`).
const HEADING_SLUG_STRIP_RE = /[^\p{L}\p{M}\p{N}\s_-]/gu
const WHITESPACE_CHAR_RE = /\s/g

// Unambiguous line-number / line-range fragment patterns (case-insensitive keywords).
// Explicitly excludes comma lists (`123,125`, `line=123,125`), non-`L` single-letter
// prefixes (`n123`, `p1`, `s2`), and filename-prefixed anchors (`foo-29`).
const LINE_FRAGMENT_PATTERNS: readonly RegExp[] = [
  /^L(\d+)(?:(?:C|:)\d+)?(?:-L?(\d+)(?:(?:C|:)\d+)?)?$/i,
  /^lines-(\d+)(?:[-:](\d+))?$/i,
  /^line(\d+)(?:-(?:line)?(\d+))?$/i,
  /^line-(\d+)(?:-(?:line-)?(\d+))?$/i,
  /^line=(\d+)(?:-(\d+))?$/i,
  /^l=(\d+)(?:-(\d+))?$/i,
  /^(\d+)(?:-(\d+))?$/,
]

const COLON_LINE_SUFFIX_RE = /^:(\d+)(?::\d+)?(?:-(\d+)(?::\d+)?)?$/

function hasAsciiControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code <= 0x1F || code === 0x7F)
      return true
  }
  return false
}

function parsePositiveSafeLine(raw: string | undefined): number | null {
  if (raw === undefined || raw.length === 0)
    return null
  const trimmedLeadingZeros = raw.replace(/^0+/, '')
  if (trimmedLeadingZeros.length === 0)
    return null
  const value = Number(trimmedLeadingZeros)
  if (!Number.isSafeInteger(value) || value < 1 || String(value) !== trimmedLeadingZeros)
    return null
  return value
}

function normalizeLinePair(first: string | undefined, second: string | undefined): LineRange | null {
  const start = parsePositiveSafeLine(first)
  if (start === null)
    return null
  if (second === undefined)
    return { startLine: start, endLine: start }
  const end = parsePositiveSafeLine(second)
  if (end === null)
    return null
  return start <= end
    ? { startLine: start, endLine: end }
    : { startLine: end, endLine: start }
}

/** True iff trimmed `rawHref` starts with `#`, has length `> 1`, and contains no raw or percent-encoded ASCII control chars. */
export function isFragmentOnlyHref(rawHref: string): boolean {
  const trimmed = rawHref.trim()
  if (trimmed.length <= 1 || !trimmed.startsWith('#'))
    return false
  if (hasAsciiControlChar(trimmed))
    return false
  const decoded = decodeFragment(trimmed)
  return decoded.length > 0 && !hasAsciiControlChar(decoded)
}

/** Strip one leading `#` if present and percent-decode safely without throwing on malformed escapes. */
export function decodeFragment(rawFragmentWithOrWithoutHash: string): string {
  const withoutHash = rawFragmentWithOrWithoutHash.startsWith('#')
    ? rawFragmentWithOrWithoutHash.slice(1)
    : rawFragmentWithOrWithoutHash
  return safeDecodeURIComponent(withoutHash)
}

/**
 * Create a per-document GitHub-compatible heading slugger.
 *
 * Normalizes NFC, lowercases, preserves underscores and Unicode combining marks,
 * replaces whitespace with `-`, and deduplicates collisions as `foo`, `foo-1`, `foo-2`.
 */
export function createHeadingSlugger(): { slug: (text: string) => string } {
  const seen = new Set<string>()
  return {
    slug(text: string): string {
      const stripped = text
        .normalize('NFC')
        .toLowerCase()
        .replace(HEADING_SLUG_STRIP_RE, '')
      if (stripped.trim() === '')
        return ''
      const base = stripped.replace(WHITESPACE_CHAR_RE, '-')
      if (!seen.has(base)) {
        seen.add(base)
        return base
      }
      let suffix = 1
      while (seen.has(`${base}-${suffix}`))
        suffix++
      const unique = `${base}-${suffix}`
      seen.add(unique)
      return unique
    },
  }
}

/**
 * Parse an unambiguous line-number or line-range fragment (with or without leading `#`)
 * into a normalized 1-based inclusive `LineRange`, or `null` when unrecognized or invalid.
 */
export function parseLineFragment(fragment: string): LineRange | null {
  const raw = fragment.startsWith('#')
    ? fragment.slice(1)
    : fragment
  if (raw.length === 0)
    return null
  for (const pattern of LINE_FRAGMENT_PATTERNS) {
    const match = pattern.exec(raw)
    if (match)
      return normalizeLinePair(match[1], match[2])
  }
  return null
}

/**
 * Parse a trailing colon line/column/range suffix (`:42`, `:10:5`, `:10-20`, `:10:5-20:8`)
 * into a normalized 1-based inclusive `LineRange`, or `null` when invalid.
 */
export function parseColonLineSuffix(suffix: string): LineRange | null {
  const match = COLON_LINE_SUFFIX_RE.exec(suffix)
  if (!match)
    return null
  return normalizeLinePair(match[1], match[2])
}

/**
 * Return ordered, deduplicated, non-empty candidate anchor keys for `rawFragment`:
 * exact decoded fragment, lowercased decoded fragment, `user-content-<lower>`, and
 * GitHub-slugged form.
 */
export function markdownAnchorLookupKeys(rawFragment: string): string[] {
  const decoded = decodeFragment(rawFragment)
  if (decoded === '')
    return []
  const keys: string[] = []
  const seen = new Set<string>()
  const push = (value: string) => {
    if (value !== '' && !seen.has(value)) {
      seen.add(value)
      keys.push(value)
    }
  }
  push(decoded)
  const lower = decoded.toLowerCase()
  push(lower)
  if (!lower.startsWith('user-content-'))
    push(`user-content-${lower}`)
  push(createHeadingSlugger().slug(decoded))
  return keys
}

/** Escape a string for safe interpolation inside a CSS identifier or double-quoted attribute selector. */
export function escapeCssSelector(value: string): string {
  if (typeof CSS !== 'undefined' && typeof CSS.escape === 'function')
    return CSS.escape(value)
  let out = ''
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code === 0x00) {
      out += '\uFFFD'
      continue
    }
    if (
      (code >= 0x01 && code <= 0x1F)
      || code === 0x7F
      || (i === 0 && code >= 0x30 && code <= 0x39)
      || (i === 1 && code >= 0x30 && code <= 0x39 && value.charCodeAt(0) === 0x2D)
    ) {
      out += `\\${code.toString(16)} `
      continue
    }
    if (i === 0 && value.length === 1 && code === 0x2D) {
      out += '\\-'
      continue
    }
    if (
      code >= 0x80
      || code === 0x2D
      || code === 0x5F
      || (code >= 0x30 && code <= 0x39)
      || (code >= 0x41 && code <= 0x5A)
      || (code >= 0x61 && code <= 0x7A)
    ) {
      out += value.charAt(i)
      continue
    }
    out += `\\${value.charAt(i)}`
  }
  return out
}

function isInsideNestedDocument(root: Element, candidate: Element, rootIsDocument: boolean): boolean {
  const owningDoc = candidate.closest(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)
  if (rootIsDocument)
    return owningDoc !== root
  return owningDoc !== null && owningDoc !== root && root.contains(owningDoc)
}

/**
 * Find the first element in `root` matching `rawFragment` via `data-md-anchor` in
 * `markdownAnchorLookupKeys` precedence order, excluding candidates inside nested
 * `[data-markdown-document]` subtrees (such as carousel slides).
 */
export function findMarkdownAnchorElement(root: Element, rawFragment: string): HTMLElement | null {
  const keys = markdownAnchorLookupKeys(rawFragment)
  if (keys.length === 0)
    return null
  const rootIsDoc = root.hasAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE)
  for (const key of keys) {
    const matches = root.querySelectorAll<HTMLElement>(
      `[${MARKDOWN_ANCHOR_ATTRIBUTE}="${escapeCssSelector(key)}"]`,
    )
    for (const candidate of matches) {
      if (!isInsideNestedDocument(root, candidate, rootIsDoc))
        return candidate
    }
  }
  return null
}

/**
 * Resolve the 1-based source line of `rawFragment` from a worker-emitted `anchors` map
 * in `markdownAnchorLookupKeys` precedence order, rejecting prototype keys.
 */
export function findMarkdownAnchorLine(
  anchors: Readonly<Record<string, number>> | undefined,
  rawFragment: string,
): number | null {
  if (!anchors)
    return null
  for (const key of markdownAnchorLookupKeys(rawFragment)) {
    if (!Object.hasOwn(anchors, key))
      continue
    const line = anchors[key]
    if (typeof line === 'number' && Number.isSafeInteger(line) && line >= 1)
      return line
  }
  return null
}

/**
 * Find the deepest rendered Markdown elements inside `root` whose `[data-md-line-start, data-md-line-end]`
 * range overlaps `[range.startLine, range.endLine]`.
 */
export function findSourceLineBlocks(root: Element, range: LineRange): HTMLElement[] {
  const rootIsDoc = root.hasAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE)
  const candidates = root.querySelectorAll<HTMLElement>(
    `[${MARKDOWN_LINE_START_ATTRIBUTE}][${MARKDOWN_LINE_END_ATTRIBUTE}]`,
  )
  const overlapping: HTMLElement[] = []
  for (const el of candidates) {
    if (isInsideNestedDocument(root, el, rootIsDoc))
      continue
    const start = Number(el.getAttribute(MARKDOWN_LINE_START_ATTRIBUTE))
    const end = Number(el.getAttribute(MARKDOWN_LINE_END_ATTRIBUTE))
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 1 || end < start)
      continue
    if (start <= range.endLine && end >= range.startLine)
      overlapping.push(el)
  }
  if (overlapping.length <= 1)
    return overlapping
  return overlapping.filter(el => !overlapping.some(other => other !== el && el.contains(other)))
}

/**
 * Walk upward from `el` (crossing ShadowRoot boundaries via `root.host`) to find the
 * nearest vertically scrollable ancestor (`overflowY` in `auto|scroll|overlay` and
 * `scrollHeight > clientHeight + 1`).
 */
export function findScrollableAncestor(el: Element): HTMLElement | null {
  let current: Element | null = el
  while (current !== null) {
    const parent: HTMLElement | null = current.parentElement
    if (parent !== null) {
      current = parent
    }
    else {
      const rootNode = current.getRootNode()
      current = typeof ShadowRoot !== 'undefined' && rootNode instanceof ShadowRoot
        ? rootNode.host
        : null
    }
    if (current === null || !(current instanceof HTMLElement))
      continue
    const overflowY = getComputedStyle(current).overflowY
    if (
      (overflowY === 'auto' || overflowY === 'scroll' || overflowY === 'overlay')
      && current.scrollHeight > current.clientHeight + 1
    ) {
      return current
    }
  }
  return null
}

/**
 * Scroll the nearest vertically scrollable ancestor (crossing ShadowRoot boundaries)
 * so `el` sits comfortably below `clearancePx` from the container's top edge.
 */
export function scrollElementIntoViewWithClearance(el: Element, clearancePx = 0): void {
  const container = findScrollableAncestor(el)
  if (container !== null) {
    const containerRect = container.getBoundingClientRect()
    const targetRect = el.getBoundingClientRect()
    container.scrollTop = Math.max(0, container.scrollTop + (targetRect.top - containerRect.top) - clearancePx)
    return
  }
  if (typeof el.scrollIntoView === 'function')
    el.scrollIntoView({ block: 'nearest' })
}
