import type { ReviewCommentAnchor, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { isSkippedQuoteElement } from '~/lib/quoteUtils'
import { collectShadowRoots } from '~/lib/shadowDomSelection'

export interface TextQuoteAnchor {
  quoteExact?: string | undefined
  quotePrefix?: string | undefined
  quoteSuffix?: string | undefined
  elementId?: string | undefined
  startLine?: number | undefined
  endLine?: number | undefined
}

export interface ResolvedQuoteAnchor {
  kind: 'range' | 'element'
  ranges: Range[]
  element?: Element | undefined
  rects: DOMRect[]
  inShadowRoot: boolean
}

interface TextSegment {
  node: Text
  start: number
  end: number
  root: Node
}

function escapeAttrValue(value: string): string {
  if (typeof CSS !== 'undefined' && typeof CSS.escape === 'function')
    return CSS.escape(value)
  return value.replace(/["\\]/g, '\\$&')
}

function collectElementRoots(container: Element): (Element | ShadowRoot)[] {
  return [container, ...collectShadowRoots(container)]
}

function collectTextSegments(container: Element): { text: string, segments: TextSegment[] } {
  const segments: TextSegment[] = []
  let text = ''
  let lastRoot: Node | undefined

  const walk = (node: Node, root: Node): void => {
    if (node.nodeType === Node.TEXT_NODE) {
      const value = node.nodeValue ?? ''
      if (value.length > 0) {
        if (lastRoot !== undefined && lastRoot !== root)
          text += '\n'
        const start = text.length
        text += value
        segments.push({ node: node as Text, start, end: text.length, root })
        lastRoot = root
      }
      return
    }
    if (node instanceof Element) {
      if (node !== container && isSkippedQuoteElement(node))
        return
      if (node.shadowRoot) {
        for (let child = node.shadowRoot.firstChild; child; child = child.nextSibling)
          walk(child, node.shadowRoot)
        return
      }
    }
    for (let child = node.firstChild; child; child = child.nextSibling)
      walk(child, root)
  }

  walk(container, container.getRootNode())
  return { text, segments }
}

function findExactMatches(haystack: string, needle: string): { start: number, end: number }[] {
  const matches: { start: number, end: number }[] = []
  if (!needle)
    return matches
  let idx = haystack.indexOf(needle, 0)
  while (idx !== -1) {
    matches.push({ start: idx, end: idx + needle.length })
    idx = haystack.indexOf(needle, idx + 1)
  }
  return matches
}

function normalizeWithMap(input: string): { norm: string, origIndices: number[] } {
  let norm = ''
  const origIndices: number[] = []
  let inSpace = false
  for (let i = 0; i < input.length; i++) {
    const ch = input[i]!
    if (/\s/.test(ch)) {
      if (norm.length > 0 && !inSpace) {
        norm += ' '
        origIndices.push(i)
        inSpace = true
      }
    }
    else {
      norm += ch
      origIndices.push(i)
      inSpace = false
    }
  }
  if (norm.endsWith(' ')) {
    norm = norm.slice(0, -1)
    origIndices.pop()
  }
  return { norm, origIndices }
}

function findNormalizedMatches(haystack: string, needle: string): { start: number, end: number }[] {
  const normNeedle = needle.trim().replace(/\s+/g, ' ')
  if (!normNeedle)
    return []
  const { norm, origIndices } = normalizeWithMap(haystack)
  if (!norm)
    return []
  const matches: { start: number, end: number }[] = []
  let idx = norm.indexOf(normNeedle, 0)
  while (idx !== -1) {
    const startOrig = origIndices[idx]!
    const endLastNorm = idx + normNeedle.length - 1
    const endOrig = (origIndices[endLastNorm] ?? startOrig) + 1
    matches.push({ start: startOrig, end: endOrig })
    idx = norm.indexOf(normNeedle, idx + 1)
  }
  return matches
}

function commonSuffixLength(a: string, b: string): number {
  let len = 0
  let i = a.length - 1
  let j = b.length - 1
  while (i >= 0 && j >= 0 && a[i] === b[j]) {
    len++
    i--
    j--
  }
  return len
}

function commonPrefixLength(a: string, b: string): number {
  let len = 0
  const max = Math.min(a.length, b.length)
  while (len < max && a[len] === b[len])
    len++
  return len
}

function pickBestMatch(
  haystack: string,
  candidates: readonly { start: number, end: number }[],
  prefix: string | undefined,
  suffix: string | undefined,
): { start: number, end: number } | undefined {
  if (candidates.length === 0)
    return undefined
  if (candidates.length === 1 || (!prefix && !suffix))
    return candidates[0]

  const wantPrefix = prefix ?? ''
  const wantSuffix = suffix ?? ''
  let best = candidates[0]!
  let bestScore = -1
  for (const cand of candidates) {
    const before = haystack.slice(Math.max(0, cand.start - Math.max(wantPrefix.length, 64)), cand.start)
    const after = haystack.slice(cand.end, cand.end + Math.max(wantSuffix.length, 64))
    const score = (wantPrefix ? commonSuffixLength(before, wantPrefix) : 0)
      + (wantSuffix ? commonPrefixLength(after, wantSuffix) : 0)
    if (score > bestScore) {
      bestScore = score
      best = cand
    }
  }
  return best
}

function rectsFromRange(range: Range): DOMRect[] {
  const result: DOMRect[] = []
  if (typeof range.getClientRects === 'function') {
    for (const rect of Array.from(range.getClientRects())) {
      if (rect.width > 0 || rect.height > 0)
        result.push(rect)
    }
  }
  if (result.length === 0 && typeof range.getBoundingClientRect === 'function') {
    const box = range.getBoundingClientRect()
    if (box.width > 0 || box.height > 0)
      result.push(box)
  }
  return result
}

function rectsFromElement(el: Element): DOMRect[] {
  if (typeof el.getBoundingClientRect === 'function') {
    const box = el.getBoundingClientRect()
    if (box.width > 0 || box.height > 0)
      return [box]
  }
  return []
}

/**
 * Builds a reusable per-pass quote resolver for `container` that lazily collects
 * text segments and shadow roots at most once across all anchors resolved in
 * the same layout pass (`O(N + C)` instead of `O(C * N)`).
 */
export function createTextQuoteResolver(container: Element): (anchor: TextQuoteAnchor) => ResolvedQuoteAnchor | null {
  let cachedRoots: (Element | ShadowRoot)[] | undefined
  let cachedText: { text: string, segments: TextSegment[] } | undefined
  const getRoots = () => cachedRoots ??= collectElementRoots(container)
  const getText = () => cachedText ??= collectTextSegments(container)

  return (anchor: TextQuoteAnchor): ResolvedQuoteAnchor | null => {
    // 1. Explicit artifact element ID.
    if (anchor.elementId) {
      const selector = `[data-artifact-element-id="${escapeAttrValue(anchor.elementId)}"]`
      for (const root of getRoots()) {
        const match = root.querySelector(selector)
        if (match) {
          return {
            kind: 'element',
            ranges: [],
            element: match,
            rects: rectsFromElement(match),
            inShadowRoot: match.getRootNode() instanceof ShadowRoot,
          }
        }
      }
    }

    // 2. Exact / normalized text quote disambiguated by prefix and suffix.
    const exact = anchor.quoteExact
    if (exact && exact.trim().length > 0) {
      const { text, segments } = getText()
      let candidates = findExactMatches(text, exact)
      if (candidates.length === 0)
        candidates = findNormalizedMatches(text, exact)
      const best = pickBestMatch(text, candidates, anchor.quotePrefix, anchor.quoteSuffix)
      if (best) {
        const overlapping = segments.filter(seg => seg.end > best.start && seg.start < best.end)
        if (overlapping.length > 0) {
          const ranges: Range[] = []
          const rects: DOMRect[] = []
          let inShadowRoot = false
          const doc = container.ownerDocument ?? document

          let groupStart = 0
          while (groupStart < overlapping.length) {
            const groupRoot = overlapping[groupStart]!.root
            if (groupRoot instanceof ShadowRoot)
              inShadowRoot = true
            let groupEnd = groupStart
            while (groupEnd + 1 < overlapping.length && overlapping[groupEnd + 1]!.root === groupRoot)
              groupEnd++

            const firstSeg = overlapping[groupStart]!
            const lastSeg = overlapping[groupEnd]!
            const startOffset = Math.max(0, best.start - firstSeg.start)
            const endOffset = Math.min(lastSeg.node.nodeValue?.length ?? 0, best.end - lastSeg.start)
            try {
              const range = doc.createRange()
              range.setStart(firstSeg.node, startOffset)
              range.setEnd(lastSeg.node, endOffset)
              ranges.push(range)
              rects.push(...rectsFromRange(range))
            }
            catch {
              // Skip detached or unaddressable nodes cleanly.
            }
            groupStart = groupEnd + 1
          }

          if (ranges.length > 0) {
            return {
              kind: 'range',
              ranges,
              rects,
              inShadowRoot,
            }
          }
        }
      }
    }

    // 3. Markdown source line fallback.
    if (anchor.startLine && anchor.startLine >= 1) {
      const wantStart = anchor.startLine
      const wantEnd = anchor.endLine && anchor.endLine >= wantStart ? anchor.endLine : wantStart
      const matchedBlocks: Element[] = []
      for (const root of getRoots()) {
        for (const block of root.querySelectorAll('[data-md-line-start]')) {
          const s = Number.parseInt(block.getAttribute('data-md-line-start') ?? '', 10)
          const e = Number.parseInt(block.getAttribute('data-md-line-end') ?? '', 10)
          if (!Number.isSafeInteger(s) || s < 1)
            continue
          const blockEnd = Number.isSafeInteger(e) && e >= s ? e : s
          if (s <= wantEnd && blockEnd >= wantStart)
            matchedBlocks.push(block)
        }
      }
      if (matchedBlocks.length > 0) {
        const rects = matchedBlocks.flatMap(rectsFromElement)
        return {
          kind: 'element',
          ranges: [],
          element: matchedBlocks[0],
          rects,
          inShadowRoot: matchedBlocks[0]!.getRootNode() instanceof ShadowRoot,
        }
      }
    }

    return null
  }
}

/**
 * Resolve a draft comment's text quote, artifact element ID, or Markdown source
 * line anchor inside `container` (traversing Light DOM and open ShadowRoots)
 * without mutating any DOM nodes.
 */
export function resolveTextQuote(container: Element, anchor: TextQuoteAnchor): ResolvedQuoteAnchor | null {
  return createTextQuoteResolver(container)(anchor)
}

/** Extract a `TextQuoteAnchor` from any floating-overlay `ReviewDraftComment` anchor. */
/** Converts a proto `ReviewCommentAnchor` into a `TextQuoteAnchor` for quote-based comment kinds. */
export function anchorFromReviewCommentAnchor(anchor: ReviewCommentAnchor | undefined): TextQuoteAnchor | null {
  const target = anchor?.target
  if (!target)
    return null
  switch (target.case) {
    case 'fileQuote':
      return {
        quoteExact: target.value.quoteExact,
        quotePrefix: target.value.quotePrefix,
        quoteSuffix: target.value.quoteSuffix,
        startLine: target.value.startLine || undefined,
        endLine: target.value.endLine || undefined,
      }
    case 'artifact':
      return {
        elementId: target.value.elementId || undefined,
        quoteExact: target.value.quoteExact || undefined,
        quotePrefix: target.value.quotePrefix || undefined,
        quoteSuffix: target.value.quoteSuffix || undefined,
      }
    case 'chatMessage':
      return {
        quoteExact: target.value.quoteExact || undefined,
        quotePrefix: target.value.quotePrefix || undefined,
        quoteSuffix: target.value.quoteSuffix || undefined,
      }
    default:
      return null
  }
}

/** Converts a `ReviewDraftComment` into a `TextQuoteAnchor` for quote-based comment kinds. */
export function anchorFromDraftComment(comment: ReviewDraftComment): TextQuoteAnchor | null {
  return anchorFromReviewCommentAnchor(comment.anchor)
}
