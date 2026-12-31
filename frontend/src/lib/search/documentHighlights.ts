/**
 * Shared window-level CSS Custom Highlight API coordinator.
 *
 * `CSS.highlights` is a single document-wide registry, so split panes must not
 * overwrite each other's highlight sets directly. Each pane registers its match
 * and active ranges under a unique `ownerId`, and this coordinator rebuilds
 * `'leapmux-search'` and `'leapmux-search-active'` from the union of all owners.
 */

export const SEARCH_HIGHLIGHT_NAME = 'leapmux-search'
export const SEARCH_ACTIVE_HIGHLIGHT_NAME = 'leapmux-search-active'

interface PaneHighlightEntry {
  readonly matches: readonly AbstractRange[]
  readonly active: readonly AbstractRange[]
}

const paneEntries = new Map<string, PaneHighlightEntry>()

export function isCssHighlightsSupported(): boolean {
  return (
    typeof globalThis.CSS !== 'undefined'
    && 'highlights' in globalThis.CSS
    && typeof globalThis.Highlight === 'function'
  )
}

function syncDocumentHighlights(): void {
  if (!isCssHighlightsSupported())
    return
  const registry = globalThis.CSS.highlights
  const allMatches: AbstractRange[] = []
  const allActive: AbstractRange[] = []

  for (const entry of paneEntries.values()) {
    for (const r of entry.matches) allMatches.push(r)
    for (const r of entry.active) allActive.push(r)
  }

  if (allMatches.length > 0) {
    registry.set(SEARCH_HIGHLIGHT_NAME, new globalThis.Highlight(...allMatches))
  }
  else {
    registry.delete(SEARCH_HIGHLIGHT_NAME)
  }

  if (allActive.length > 0) {
    registry.set(SEARCH_ACTIVE_HIGHLIGHT_NAME, new globalThis.Highlight(...allActive))
  }
  else {
    registry.delete(SEARCH_ACTIVE_HIGHLIGHT_NAME)
  }
}

/**
 * Set (or replace) the match and active highlight ranges owned by `ownerId`.
 * Other panes' highlights remain intact.
 */
export function setPaneHighlights(
  ownerId: string,
  matches: readonly AbstractRange[],
  active: readonly AbstractRange[] = [],
): void {
  if (matches.length === 0 && active.length === 0) {
    paneEntries.delete(ownerId)
  }
  else {
    paneEntries.set(ownerId, { matches: [...matches], active: [...active] })
  }
  syncDocumentHighlights()
}

/**
 * Remove all highlights owned by `ownerId` and recompute the document union.
 */
export function clearPaneHighlights(ownerId: string): void {
  if (!paneEntries.has(ownerId))
    return
  paneEntries.delete(ownerId)
  syncDocumentHighlights()
}

const BLOCK_BREAK_TAGS = new Set([
  'ADDRESS',
  'ARTICLE',
  'ASIDE',
  'BLOCKQUOTE',
  'BR',
  'DD',
  'DETAILS',
  'DIALOG',
  'DIV',
  'DL',
  'DT',
  'FIELDSET',
  'FIGCAPTION',
  'FIGURE',
  'FOOTER',
  'FORM',
  'H1',
  'H2',
  'H3',
  'H4',
  'H5',
  'H6',
  'HEADER',
  'HR',
  'LI',
  'MAIN',
  'NAV',
  'OL',
  'P',
  'PRE',
  'SECTION',
  'SUMMARY',
  'TABLE',
  'TBODY',
  'TD',
  'TFOOT',
  'TH',
  'THEAD',
  'TR',
  'UL',
])

interface TextSegment {
  readonly node: Text
  readonly start: number
  readonly end: number
}

function locateSegment(segments: readonly TextSegment[], offset: number, isEnd: boolean): { node: Text, offset: number } | null {
  let lo = 0
  let hi = segments.length - 1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    const seg = segments[mid]!
    if (isEnd) {
      if (offset <= seg.start) {
        hi = mid - 1
      }
      else if (offset > seg.end) {
        lo = mid + 1
      }
      else {
        return { node: seg.node, offset: offset - seg.start }
      }
    }
    else {
      if (offset < seg.start) {
        hi = mid - 1
      }
      else if (offset >= seg.end) {
        lo = mid + 1
      }
      else {
        return { node: seg.node, offset: offset - seg.start }
      }
    }
  }
  return null
}

/**
 * Collect DOM `Range` objects for every match of `matcher` inside `root`,
 * skipping any element matching `excludeSelector` (for example `[data-chat-premeasure-root]`).
 * Contiguous inline `Text` nodes inside the same block/shadow container are matched
 * together so queries spanning adjacent syntax-highlighted or formatted `<span>` elements match.
 */
export function collectTextRangesInRoot(
  root: Node,
  matcher: (text: string) => readonly { start: number, end: number }[],
  excludeSelector?: string,
  maxRanges = 2000,
): Range[] {
  const doc = root.ownerDocument ?? (root.nodeType === Node.DOCUMENT_NODE ? (root as Document) : document)
  const ranges: Range[] = []
  let segments: TextSegment[] = []
  let combined = ''

  const flush = (): void => {
    if (segments.length === 0 || ranges.length >= maxRanges) {
      segments = []
      combined = ''
      return
    }
    const hits = matcher(combined)
    for (const hit of hits) {
      if (ranges.length >= maxRanges)
        break
      if (hit.start < 0 || hit.end <= hit.start || hit.end > combined.length)
        continue
      const s = locateSegment(segments, hit.start, false)
      const e = locateSegment(segments, hit.end, true)
      if (!s || !e)
        continue
      const r = doc.createRange()
      r.setStart(s.node, s.offset)
      r.setEnd(e.node, e.offset)
      ranges.push(r)
    }
    segments = []
    combined = ''
  }

  const walk = (node: Node): void => {
    if (ranges.length >= maxRanges)
      return
    if (node.nodeType === Node.ELEMENT_NODE) {
      const el = node as Element
      if (excludeSelector && el.matches(excludeSelector)) {
        flush()
        return
      }
      const isBlock = BLOCK_BREAK_TAGS.has(el.tagName)
      if (isBlock)
        flush()

      // Walk shadowRoot if present (e.g., Pierre `<diffs-container>`).
      // Flush before and after because a DOM Range cannot cross a ShadowRoot boundary.
      const sr = (el as HTMLElement).shadowRoot
      if (sr) {
        flush()
        for (let c = sr.firstChild; c; c = c.nextSibling) {
          walk(c)
          if (ranges.length >= maxRanges)
            return
        }
        flush()
      }

      for (let c = el.firstChild; c; c = c.nextSibling) {
        walk(c)
        if (ranges.length >= maxRanges)
          return
      }
      if (isBlock)
        flush()
      return
    }
    if (node.nodeType === Node.TEXT_NODE) {
      const value = node.nodeValue ?? ''
      if (value.length > 0) {
        const start = combined.length
        combined += value
        segments.push({ node: node as Text, start, end: combined.length })
      }
      return
    }
    for (let c = node.firstChild; c; c = c.nextSibling) {
      walk(c)
      if (ranges.length >= maxRanges)
        return
    }
  }

  walk(root)
  flush()
  return ranges
}

export interface FindMatcherOptions {
  readonly caseSensitive?: boolean | undefined
  readonly wholeWord?: boolean | undefined
  readonly regex?: boolean | undefined
}

/**
 * Compile a safe inline text matcher for contextual Find bars.
 * Returns `null` for empty queries or invalid regex patterns.
 */
export function buildFindMatcher(
  query: string,
  opts: FindMatcherOptions = {},
): ((text: string) => { start: number, end: number }[]) | null {
  if (!query)
    return null
  const flags = opts.caseSensitive ? 'gu' : 'giu'
  let pattern = opts.regex
    ? query
    : query.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  if (opts.wholeWord) {
    pattern = `(?<![\\p{L}\\p{N}_])(?:${pattern})(?![\\p{L}\\p{N}_])`
  }
  let re: RegExp
  try {
    re = new RegExp(pattern, flags)
  }
  catch {
    return null
  }
  return (text: string) => {
    const out: { start: number, end: number }[] = []
    re.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = re.exec(text)) !== null) {
      const matched = m[0]
      if (matched.length === 0) {
        // Under the 'u' flag, advance past a full Unicode code point (2 UTF-16 units
        // for astral surrogate pairs) so zero-width regexes never stall in an infinite loop.
        if (re.lastIndex >= text.length)
          break
        const cp = text.codePointAt(re.lastIndex)
        re.lastIndex += cp !== undefined && cp > 0xFFFF ? 2 : 1
        continue
      }
      out.push({ start: m.index, end: m.index + matched.length })
    }
    return out
  }
}

/** Test helper: inspect currently registered pane owners. */
export function activeHighlightOwnerCount(): number {
  return paneEntries.size
}
