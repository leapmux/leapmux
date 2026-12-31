import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { SEARCH_ACTIVE_HIGHLIGHT_NAME, SEARCH_HIGHLIGHT_NAME } from '~/lib/search/documentHighlights'
import { applyChatSearchHighlights, clearChatSearchHighlights } from './chatSearchHighlight'

class FakeHighlight {
  readonly ranges: AbstractRange[]
  constructor(...ranges: AbstractRange[]) {
    this.ranges = ranges
  }
}

describe('chatSearchHighlight', () => {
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
    clearChatSearchHighlights('chat-1', undefined)
    if (origCssDesc)
      Object.defineProperty(globalThis, 'CSS', origCssDesc)
    else
      delete (globalThis as Record<string, unknown>).CSS
    if (origHighlightDesc)
      Object.defineProperty(globalThis, 'Highlight', origHighlightDesc)
    else
      delete (globalThis as Record<string, unknown>).Highlight
  })

  it('highlights matches only inside scroll container and skips hidden premeasure root', () => {
    const host = document.createElement('div')
    host.innerHTML = `
      <div data-chat-scroll-container="true">
        <div data-message-seq="10">retry backoff</div>
        <div data-message-seq="11">retry again</div>
      </div>
      <div data-chat-premeasure-root="true">
        <div data-message-seq="10">retry backoff</div>
      </div>
    `

    const res = applyChatSearchHighlights('chat-1', host, {
      query: 'retry',
      activeSeq: 11n,
    })

    expect(res.totalRanges).toBe(2)
    expect(res.activeRanges).toBe(1)
    expect(res.usedFallback).toBe(false)
    expect(registry.get(SEARCH_HIGHLIGHT_NAME)?.ranges).toHaveLength(2)
    expect(registry.get(SEARCH_ACTIVE_HIGHLIGHT_NAME)?.ranges).toHaveLength(1)

    clearChatSearchHighlights('chat-1', host)
    expect(registry.has(SEARCH_HIGHLIGHT_NAME)).toBe(false)
  })

  it('falls back to row attribute when CSS.highlights is unavailable or match is source-only', () => {
    Object.defineProperty(globalThis, 'CSS', {
      configurable: true,
      writable: true,
      value: undefined,
    })
    const host = document.createElement('div')
    host.innerHTML = `
      <div data-chat-scroll-container="true">
        <div data-message-seq="5">rendered text</div>
      </div>
    `

    const res = applyChatSearchHighlights('chat-1', host, {
      query: 'markdown_source_only',
      activeSeq: 5n,
    })
    expect(res.usedFallback).toBe(true)
    expect(host.querySelector('[data-message-seq="5"]')?.getAttribute('data-search-match-fallback')).toBe('true')

    clearChatSearchHighlights('chat-1', host)
    expect(host.querySelector('[data-search-match-fallback]')).toBeNull()
  })
})
