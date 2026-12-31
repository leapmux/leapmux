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
  /** `'history'` suppresses warning toasts and Hub display-mode switches on stale restores. */
  origin?: 'user' | 'history' | undefined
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
const TRAILING_COLON_LINE_SUFFIX_RE = /:(\d+)(?::\d+)?(?:-(\d+)(?::\d+)?)?$/

/** True when `value` contains NUL or any ASCII control character (0x00-0x1F, 0x7F). */
export function hasAsciiControlChar(value: string): boolean {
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
  const nextSuffix = new Map<string, number>()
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
      let suffix = nextSuffix.get(base) ?? 1
      while (seen.has(`${base}-${suffix}`))
        suffix++
      nextSuffix.set(base, suffix + 1)
      const unique = `${base}-${suffix}`
      seen.add(unique)
      return unique
    },
  }
}

/**
 * Parse an already-decoded unambiguous line-number or line-range fragment (without
 * stripping any leading `#`) into a normalized 1-based inclusive `LineRange`, or
 * `null` when unrecognized or invalid.
 */
export function parseLineFragment(decodedFragment: string): LineRange | null {
  if (decodedFragment.length === 0)
    return null
  for (const pattern of LINE_FRAGMENT_PATTERNS) {
    const match = pattern.exec(decodedFragment)
    if (match)
      return normalizeLinePair(match[1], match[2])
  }
  return null
}

/** Resolve the effective 1-based line range of a navigation request (`lineRange` or decoded line `fragment`). */
export function resolveNavigationLineRange(target: FileNavigationRequest): LineRange | null {
  return target.lineRange ?? (target.fragment
    ? parseLineFragment(target.fragment)
    : null)
}

/** Format the standard missing-anchor warning toast message for a decoded fragment. */
export function formatAnchorNotFoundMessage(fragment: string | undefined): string {
  return `Anchor "#${fragment ?? ''}" not found`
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
 * Split a valid trailing colon line/column/range suffix off `path`, returning `null`
 * when no suffix is present, the suffix starts at index 0, or the line numbers are invalid
 * (e.g. `:0` or unsafe integers).
 */
export function splitTrailingColonLineSuffix(path: string): {
  pathWithoutSuffix: string
  suffix: string
  range: LineRange
} | null {
  const match = TRAILING_COLON_LINE_SUFFIX_RE.exec(path)
  if (!match || match.index === 0)
    return null
  const range = normalizeLinePair(match[1], match[2])
  if (range === null)
    return null
  return {
    pathWithoutSuffix: path.slice(0, match.index),
    suffix: match[0],
    range,
  }
}

/**
 * Return ordered, deduplicated, non-empty candidate anchor keys for an already-decoded
 * fragment: exact decoded fragment, lowercased fragment, `user-content-<lower>`, and
 * GitHub-slugged form.
 */
export function markdownAnchorLookupKeys(decodedFragment: string): string[] {
  if (decodedFragment === '')
    return []
  const keys: string[] = []
  const seen = new Set<string>()
  const push = (value: string) => {
    if (value !== '' && !seen.has(value)) {
      seen.add(value)
      keys.push(value)
    }
  }
  push(decodedFragment)
  const lower = decodedFragment.toLowerCase()
  push(lower)
  if (!lower.startsWith('user-content-'))
    push(`user-content-${lower}`)
  push(createHeadingSlugger().slug(decodedFragment))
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
 * Remove `attribute` from elements owned by `docRoot`, skipping elements inside
 * nested `[data-markdown-document]` subtrees (such as carousel slides).
 */
export function clearMarkdownDocumentAttribute(docRoot: Element | null, attribute: string): void {
  if (!docRoot)
    return
  const rootIsDoc = docRoot.hasAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE)
  for (const prev of docRoot.querySelectorAll(`[${attribute}]`)) {
    if (isInsideNestedDocument(docRoot, prev, rootIsDoc))
      continue
    prev.removeAttribute(attribute)
  }
}

/**
 * Find the first element in `root` matching an already-decoded `decodedFragment` via
 * `data-md-anchor` in `markdownAnchorLookupKeys` precedence order, excluding candidates
 * inside nested `[data-markdown-document]` subtrees (such as carousel slides).
 */
export function findMarkdownAnchorElement(root: Element, decodedFragment: string): HTMLElement | null {
  const keys = markdownAnchorLookupKeys(decodedFragment)
  if (keys.length === 0)
    return null
  const rootIsDoc = root.hasAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE)
  const selector = keys
    .map(key => `[${MARKDOWN_ANCHOR_ATTRIBUTE}="${escapeCssSelector(key)}"]`)
    .join(', ')
  const matches = root.querySelectorAll<HTMLElement>(selector)
  if (matches.length === 0)
    return null
  const keyRank = new Map<string, number>()
  for (let i = 0; i < keys.length; i++)
    keyRank.set(keys[i]!, i)
  let best: HTMLElement | null = null
  let bestRank = Number.POSITIVE_INFINITY
  for (const candidate of matches) {
    const anchorValue = candidate.getAttribute(MARKDOWN_ANCHOR_ATTRIBUTE)
    if (anchorValue === null)
      continue
    const rank = keyRank.get(anchorValue)
    if (rank === undefined || rank >= bestRank)
      continue
    if (isInsideNestedDocument(root, candidate, rootIsDoc))
      continue
    best = candidate
    bestRank = rank
    if (bestRank === 0)
      break
  }
  return best
}

/**
 * Resolve the 1-based source line of an already-decoded `decodedFragment` from a
 * worker-emitted `anchors` map in `markdownAnchorLookupKeys` precedence order,
 * rejecting prototype keys.
 */
export function findMarkdownAnchorLine(
  anchors: Readonly<Record<string, number>> | undefined,
  decodedFragment: string,
): number | null {
  if (!anchors)
    return null
  for (const key of markdownAnchorLookupKeys(decodedFragment)) {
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
    const start = Number(el.getAttribute(MARKDOWN_LINE_START_ATTRIBUTE))
    const end = Number(el.getAttribute(MARKDOWN_LINE_END_ATTRIBUTE))
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 1 || end < start)
      continue
    if (start > range.endLine || end < range.startLine)
      continue
    if (isInsideNestedDocument(root, el, rootIsDoc))
      continue
    overlapping.push(el)
  }
  if (overlapping.length <= 1)
    return overlapping
  // `querySelectorAll` returns nodes in document pre-order, so `overlapping[i]` contains
  // another overlapping element iff it contains its immediate successor `overlapping[i + 1]`.
  const deepest: HTMLElement[] = []
  for (let i = 0; i < overlapping.length; i++) {
    const el = overlapping[i]!
    const next = overlapping[i + 1]
    if (next !== undefined && el.contains(next))
      continue
    deepest.push(el)
  }
  return deepest
}

function walkAncestors(el: Element): {
  scrollable: HTMLElement | null
  firstPotential: HTMLElement | null
  hasFittedVerticalBox: boolean
} {
  let current: Element | null = el
  let firstPotential: HTMLElement | null = null
  let hasFittedVerticalBox = false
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
    if (overflowY === 'auto' || overflowY === 'scroll' || overflowY === 'overlay') {
      if (current.scrollHeight > current.clientHeight + 1)
        return { scrollable: current, firstPotential: firstPotential ?? current, hasFittedVerticalBox }
      if (firstPotential === null)
        firstPotential = current
      if (current.clientHeight > 0)
        hasFittedVerticalBox = true
    }
  }
  return { scrollable: null, firstPotential, hasFittedVerticalBox }
}

/**
 * Walk upward from `el` (crossing ShadowRoot boundaries via `root.host`) to find the
 * nearest vertically scrollable ancestor (`overflowY` in `auto|scroll|overlay` and
 * `scrollHeight > clientHeight + 1`).
 */
export function findScrollableAncestor(el: Element): HTMLElement | null {
  return walkAncestors(el).scrollable
}

/**
 * Walk upward from `el` (crossing ShadowRoot boundaries via `root.host`) to find the
 * nearest vertically scrollable ancestor, falling back to the nearest potential
 * vertical scroll container (`overflowY` in `auto|scroll|overlay`) even before it
 * overflows vertically.
 */
export function findScrollContainerAncestor(el: Element): HTMLElement | null {
  const { scrollable, firstPotential } = walkAncestors(el)
  return scrollable ?? firstPotential
}

function forEachClosedHidingDetails(
  el: Element,
  visit: (details: HTMLDetailsElement) => boolean | void,
): void {
  let prev: Element = el
  let current: Element | null = el.parentElement
  while (current !== null) {
    if (
      current.tagName === 'DETAILS'
      && !(prev.tagName === 'SUMMARY' && prev.parentElement === current)
    ) {
      const details = current as HTMLDetailsElement
      if (!details.open && visit(details) === true)
        return
    }
    prev = current
    current = current.parentElement
  }
}

/**
 * Return `true` when `el` sits inside a closed ancestor `<details>` (outside
 * that `<details>` element's direct `<summary>` child, which stays visible).
 */
export function isHiddenByClosedDetails(el: Element): boolean {
  let hidden = false
  forEachClosedHidingDetails(el, () => {
    hidden = true
    return true
  })
  return hidden
}

/**
 * Expand every closed ancestor `<details>` that hides `el` (skipping a
 * `<details>` when `el` sits inside its direct `<summary>` child, which is
 * already visible while closed). Returns `true` when at least one `<details>`
 * was opened.
 */
export function openAncestorDetails(el: Element): boolean {
  let opened = false
  forEachClosedHidingDetails(el, (details) => {
    details.open = true
    opened = true
  })
  return opened
}

/**
 * Highlight `targetEl` as the active Markdown anchor across `docRoots`, run
 * `beforeScroll` before any scroll mutation (so split-pane scroll sync or
 * pending scroll restores can pause cleanly), and scroll `targetEl` into view
 * with `clearancePx`.
 */
export function activateMarkdownAnchorTarget(
  targetEl: Element,
  options: {
    docRoots: readonly (Element | null)[]
    clearancePx?: number | undefined
    beforeScroll?: (() => void) | undefined
  },
): void {
  for (const root of options.docRoots) {
    clearMarkdownDocumentAttribute(root, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
    clearMarkdownDocumentAttribute(root, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
  }
  targetEl.setAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE, '')
  options.beforeScroll?.()
  scrollElementIntoViewWithClearance(targetEl, options.clearancePx ?? 0)
}

/**
 * Scroll the nearest vertically scrollable ancestor (crossing ShadowRoot boundaries)
 * so `el` sits comfortably below `clearancePx` from the container's top edge.
 */
export function scrollElementIntoViewWithClearance(el: Element, clearancePx = 0): void {
  openAncestorDetails(el)
  const { scrollable, hasFittedVerticalBox } = walkAncestors(el)
  if (scrollable !== null) {
    const containerRect = scrollable.getBoundingClientRect()
    const targetRect = el.getBoundingClientRect()
    scrollable.scrollTop = Math.max(0, scrollable.scrollTop + (targetRect.top - containerRect.top) - clearancePx)
    return
  }
  // If `el` already sits inside a real-sized non-overflowing vertical scroll box with
  // no scrollable ancestor outside it, skip native `scrollIntoView` so it cannot shift
  // an unrelated horizontal scroll container such as a carousel track.
  if (hasFittedVerticalBox)
    return
  if (typeof el.scrollIntoView === 'function')
    el.scrollIntoView({ block: 'nearest' })
}
