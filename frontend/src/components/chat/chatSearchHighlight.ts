/**
 * Highlight coordinator for in-chat Find and Global Search chat reveals.
 *
 * Strictly scans inside `[data-chat-scroll-container="true"]`, excludes
 * `[data-chat-premeasure-root]`, registers ranges through the shared
 * `documentHighlights.ts` coordinator so split chats never overwrite each
 * other, and falls back to a row-level `data-search-match-fallback` attribute
 * when `CSS.highlights` is unavailable or the match exists only in raw
 * Markdown source.
 */

import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import {
  buildFindMatcher,
  clearPaneHighlights,
  collectTextRangesInRoot,
  isCssHighlightsSupported,
  setPaneHighlights,
} from '~/lib/search/documentHighlights'

export interface ChatHighlightState {
  readonly query: string
  readonly options?: FindMatcherOptions | undefined
  readonly activeSeq?: bigint | undefined
}

export interface ChatHighlightResult {
  readonly totalRanges: number
  readonly activeRanges: number
  readonly usedFallback: boolean
}

const PREMEASURE_SELECTOR = '[data-chat-premeasure-root]'
const FALLBACK_ATTR = 'data-search-match-fallback'

const cachedRangesByOwner = new Map<string, readonly Range[]>()

export function clearChatSearchHighlights(ownerId: string, container: HTMLElement | undefined): void {
  cachedRangesByOwner.delete(ownerId)
  clearPaneHighlights(ownerId)
  if (!container)
    return
  const marked = container.querySelectorAll<HTMLElement>(`[${FALLBACK_ATTR}]`)
  for (const el of marked) {
    el.removeAttribute(FALLBACK_ATTR)
  }
}

function isNodeWithinRow(rowEl: HTMLElement, node: Node): boolean {
  let current: Node | null = node
  while (current) {
    if (current === rowEl || rowEl.contains(current))
      return true
    const root = current.getRootNode()
    if (root && 'host' in root && (root as ShadowRoot).host) {
      current = (root as ShadowRoot).host
      continue
    }
    break
  }
  return false
}

function applyActiveSeqToRanges(
  ownerId: string,
  scrollRoot: HTMLElement,
  ranges: readonly Range[],
  activeSeq: bigint | undefined,
): ChatHighlightResult {
  const marked = scrollRoot.querySelectorAll<HTMLElement>(`[${FALLBACK_ATTR}]`)
  for (const el of marked) {
    el.removeAttribute(FALLBACK_ATTR)
  }
  const activeRanges: Range[] = []
  let activeRowEl: HTMLElement | null = null
  if (activeSeq !== undefined) {
    const seqStr = activeSeq.toString()
    activeRowEl = scrollRoot.querySelector<HTMLElement>(`[data-message-seq="${seqStr}"]`)
      ?? scrollRoot.querySelector<HTMLElement>(`[data-seq="${seqStr}"]`)
    if (activeRowEl) {
      for (const r of ranges) {
        if (isNodeWithinRow(activeRowEl, r.commonAncestorContainer)) {
          activeRanges.push(r)
        }
      }
    }
  }

  if (isCssHighlightsSupported() && ranges.length > 0) {
    setPaneHighlights(ownerId, ranges, activeRanges)
    if (activeRowEl && activeRanges.length === 0) {
      // Match was in Markdown source or collapsed detail not rendered as matching text node.
      activeRowEl.setAttribute(FALLBACK_ATTR, 'true')
      return { totalRanges: ranges.length, activeRanges: 0, usedFallback: true }
    }
    return { totalRanges: ranges.length, activeRanges: activeRanges.length, usedFallback: false }
  }

  // Fallback when CSS.highlights is unavailable or match is source-only.
  if (activeRowEl) {
    activeRowEl.setAttribute(FALLBACK_ATTR, 'true')
    return { totalRanges: ranges.length, activeRanges: 0, usedFallback: true }
  }
  return { totalRanges: 0, activeRanges: 0, usedFallback: false }
}

/**
 * Re-target only the active match highlight from cached DOM ranges when the
 * user steps between matches without changing query, options, or rendered rows.
 */
export function updateActiveChatSearchHighlight(
  ownerId: string,
  container: HTMLElement | undefined,
  activeSeq: bigint | undefined,
): ChatHighlightResult | null {
  const cached = cachedRangesByOwner.get(ownerId)
  if (!cached || !container)
    return null
  const scrollRoot = container.matches('[data-chat-scroll-container="true"]')
    ? container
    : container.querySelector<HTMLElement>('[data-chat-scroll-container="true"]') ?? container
  return applyActiveSeqToRanges(ownerId, scrollRoot, cached, activeSeq)
}

export function applyChatSearchHighlights(
  ownerId: string,
  container: HTMLElement | undefined,
  state: ChatHighlightState,
): ChatHighlightResult {
  clearChatSearchHighlights(ownerId, container)
  if (!container || !state.query) {
    return { totalRanges: 0, activeRanges: 0, usedFallback: false }
  }

  const scrollRoot = container.matches('[data-chat-scroll-container="true"]')
    ? container
    : container.querySelector<HTMLElement>('[data-chat-scroll-container="true"]') ?? container

  const matcher = buildFindMatcher(state.query, state.options)
  const ranges = matcher
    ? collectTextRangesInRoot(scrollRoot, matcher, PREMEASURE_SELECTOR)
    : []
  cachedRangesByOwner.set(ownerId, ranges)
  return applyActiveSeqToRanges(ownerId, scrollRoot, ranges, state.activeSeq)
}
