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

/**
 * Collect DOM `Range` objects for every match of `matcher` inside `root`,
 * skipping any element matching `excludeSelector` (for example `[data-chat-premeasure-root]`).
 */
export function collectTextRangesInRoot(
  root: Node,
  matcher: (text: string) => readonly { start: number, end: number }[],
  excludeSelector?: string,
  maxRanges = 2000,
): Range[] {
  const doc = root.ownerDocument ?? (root.nodeType === Node.DOCUMENT_NODE ? (root as Document) : document)
  const ranges: Range[] = []

  const walk = (node: Node): void => {
    if (ranges.length >= maxRanges)
      return
    if (node.nodeType === Node.ELEMENT_NODE && excludeSelector) {
      if ((node as Element).matches(excludeSelector))
        return
    }
    if (node.nodeType === Node.TEXT_NODE) {
      const value = node.nodeValue ?? ''
      if (value.length > 0) {
        const hits = matcher(value)
        for (const hit of hits) {
          if (ranges.length >= maxRanges)
            return
          if (hit.start < 0 || hit.end <= hit.start || hit.end > value.length)
            continue
          const r = doc.createRange()
          r.setStart(node, hit.start)
          r.setEnd(node, hit.end)
          ranges.push(r)
        }
      }
      return
    }
    // Walk shadowRoot if present (e.g., Pierre `<diffs-container>`).
    if (node.nodeType === Node.ELEMENT_NODE) {
      const sr = (node as HTMLElement).shadowRoot
      if (sr) {
        for (let c = sr.firstChild; c; c = c.nextSibling) {
          walk(c)
          if (ranges.length >= maxRanges)
            return
        }
      }
    }
    for (let c = node.firstChild; c; c = c.nextSibling) {
      walk(c)
      if (ranges.length >= maxRanges)
        return
    }
  }

  walk(root)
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
        re.lastIndex++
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
