import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import {
  activeHighlightOwnerCount,
  buildFindMatcher,
  clearPaneHighlights,
  collectTextRangesInRoot,
  SEARCH_ACTIVE_HIGHLIGHT_NAME,
  SEARCH_HIGHLIGHT_NAME,
  setPaneHighlights,
} from './documentHighlights'

class FakeHighlight {
  readonly ranges: AbstractRange[]
  constructor(...ranges: AbstractRange[]) {
    this.ranges = ranges
  }
}

describe('documentHighlights', () => {
  const origCssDesc = Object.getOwnPropertyDescriptor(globalThis, 'CSS')
  const origHighlightDesc = Object.getOwnPropertyDescriptor(globalThis, 'Highlight')
  let registry: Map<string, FakeHighlight>

  beforeEach(() => {
    registry = new Map()
    Object.defineProperty(globalThis, 'CSS', {
      configurable: true,
      writable: true,
      value: { highlights: registry },
    })
    Object.defineProperty(globalThis, 'Highlight', {
      configurable: true,
      writable: true,
      value: FakeHighlight,
    })
  })

  afterEach(() => {
    clearPaneHighlights('pane-a')
    clearPaneHighlights('pane-b')
    if (origCssDesc)
      Object.defineProperty(globalThis, 'CSS', origCssDesc)
    else
      delete (globalThis as Record<string, unknown>).CSS
    if (origHighlightDesc)
      Object.defineProperty(globalThis, 'Highlight', origHighlightDesc)
    else
      delete (globalThis as Record<string, unknown>).Highlight
  })

  it('merges highlights across multiple split panes without overwriting each other', () => {
    const divA = document.createElement('div')
    divA.textContent = 'alpha beta alpha'
    const divB = document.createElement('div')
    divB.textContent = 'gamma alpha'

    const matcher = buildFindMatcher('alpha')!
    const rangesA = collectTextRangesInRoot(divA, matcher)
    const rangesB = collectTextRangesInRoot(divB, matcher)
    expect(rangesA).toHaveLength(2)
    expect(rangesB).toHaveLength(1)

    setPaneHighlights('pane-a', rangesA, [rangesA[0]!])
    setPaneHighlights('pane-b', rangesB, [rangesB[0]!])

    expect(registry.get(SEARCH_HIGHLIGHT_NAME)?.ranges).toHaveLength(3)
    expect(registry.get(SEARCH_ACTIVE_HIGHLIGHT_NAME)?.ranges).toHaveLength(2)
    expect(activeHighlightOwnerCount()).toBe(2)

    // Clearing pane-a preserves pane-b's highlights.
    clearPaneHighlights('pane-a')
    expect(registry.get(SEARCH_HIGHLIGHT_NAME)?.ranges).toHaveLength(1)
    expect(registry.get(SEARCH_ACTIVE_HIGHLIGHT_NAME)?.ranges).toHaveLength(1)
    expect(activeHighlightOwnerCount()).toBe(1)

    // Clearing pane-b removes global entries completely.
    clearPaneHighlights('pane-b')
    expect(registry.has(SEARCH_HIGHLIGHT_NAME)).toBe(false)
    expect(registry.has(SEARCH_ACTIVE_HIGHLIGHT_NAME)).toBe(false)
  })

  it('excludes subtrees matching excludeSelector and supports whole-word and regex modes', () => {
    const root = document.createElement('div')
    root.innerHTML = '<div>retry retrying</div><div data-chat-premeasure-root="true">retry</div>'

    const wholeWord = buildFindMatcher('retry', { wholeWord: true })!
    const ranges = collectTextRangesInRoot(root, wholeWord, '[data-chat-premeasure-root]')
    expect(ranges).toHaveLength(1)
    expect(ranges[0]!.toString()).toBe('retry')

    expect(buildFindMatcher('[invalid', { regex: true })).toBeNull()
    expect(buildFindMatcher('')).toBeNull()
    expect(buildFindMatcher('   ')).not.toBeNull()
  })

  it('handles case-sensitive literal matching and astral Unicode characters without skipping code units', () => {
    const sensitive = buildFindMatcher('Alpha', { caseSensitive: true })!
    expect(sensitive('alpha Alpha ALPHA')).toEqual([{ start: 6, end: 11 }])

    const emoji = buildFindMatcher('🚀')!
    expect(emoji('a🚀b🚀')).toEqual([
      { start: 1, end: 3 },
      { start: 4, end: 6 },
    ])
  })
})
