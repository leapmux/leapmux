import { describe, expect, it } from 'vitest'
import { resolveTextQuote } from './textQuoteMatcher'

function stubRangeRects(): () => void {
  const origRangeClientRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
  const origElRect = Element.prototype.getBoundingClientRect
  Object.defineProperty(Range.prototype, 'getClientRects', {
    configurable: true,
    value: () => [new DOMRect(10, 20, 100, 18)],
  })
  Element.prototype.getBoundingClientRect = () => new DOMRect(10, 20, 120, 24)
  return () => {
    if (origRangeClientRects)
      Object.defineProperty(Range.prototype, 'getClientRects', origRangeClientRects)
    else
      Reflect.deleteProperty(Range.prototype, 'getClientRects')
    Element.prototype.getBoundingClientRect = origElRect
  }
}

describe('resolveTextQuote', () => {
  it('disambiguates duplicate phrases using prefix and suffix without mutating DOM', () => {
    const restore = stubRangeRects()
    try {
      const root = document.createElement('div')
      root.innerHTML = '<p>Alpha shared phrase one.</p><p>Beta shared phrase two.</p>'
      const htmlBefore = root.innerHTML

      const first = resolveTextQuote(root, {
        quoteExact: 'shared phrase',
        quotePrefix: 'Alpha ',
        quoteSuffix: ' one.',
      })
      expect(first).not.toBeNull()
      expect(first!.kind).toBe('range')
      expect(first!.inShadowRoot).toBe(false)
      expect(first!.ranges).toHaveLength(1)
      expect(first!.ranges[0]!.toString()).toBe('shared phrase')
      expect(first!.ranges[0]!.startContainer.textContent).toContain('Alpha')

      const second = resolveTextQuote(root, {
        quoteExact: 'shared phrase',
        quotePrefix: 'Beta ',
        quoteSuffix: ' two.',
      })
      expect(second).not.toBeNull()
      expect(second!.ranges[0]!.startContainer.textContent).toContain('Beta')

      // DOM stays untouched.
      expect(root.innerHTML).toBe(htmlBefore)
    }
    finally {
      restore()
    }
  })

  it('resolves text quotes inside an open ShadowRoot and marks inShadowRoot true', () => {
    const restore = stubRangeRects()
    try {
      const container = document.createElement('div')
      const host = document.createElement('div')
      container.appendChild(host)
      const shadow = host.attachShadow({ mode: 'open' })
      shadow.innerHTML = '<section><p>Shadow DOM quote target here.</p></section>'

      const resolved = resolveTextQuote(container, {
        quoteExact: 'quote target',
        quotePrefix: 'Shadow DOM ',
        quoteSuffix: ' here.',
      })
      expect(resolved).not.toBeNull()
      expect(resolved!.kind).toBe('range')
      expect(resolved!.inShadowRoot).toBe(true)
      expect(resolved!.ranges).toHaveLength(1)
      expect(resolved!.ranges[0]!.toString()).toBe('quote target')
      expect(resolved!.rects.length).toBeGreaterThan(0)
    }
    finally {
      restore()
    }
  })

  it('resolves data-artifact-element-id in Light DOM and ShadowRoot', () => {
    const restore = stubRangeRects()
    try {
      const container = document.createElement('div')
      const host = document.createElement('div')
      container.appendChild(host)
      const shadow = host.attachShadow({ mode: 'open' })
      shadow.innerHTML = '<div data-artifact-element-id="chart-1">Bar Chart</div>'

      const resolved = resolveTextQuote(container, { elementId: 'chart-1' })
      expect(resolved).not.toBeNull()
      expect(resolved!.kind).toBe('element')
      expect(resolved!.inShadowRoot).toBe(true)
      expect(resolved!.element?.getAttribute('data-artifact-element-id')).toBe('chart-1')
    }
    finally {
      restore()
    }
  })

  it('falls back to data-md-line-start/data-md-line-end when quote text changed', () => {
    const restore = stubRangeRects()
    try {
      const container = document.createElement('div')
      container.innerHTML = `
        <p data-md-line-start="1" data-md-line-end="2">First</p>
        <p data-md-line-start="4" data-md-line-end="6">Rewritten paragraph</p>
      `

      const resolved = resolveTextQuote(container, {
        quoteExact: 'deleted original wording',
        startLine: 5,
        endLine: 5,
      })
      expect(resolved).not.toBeNull()
      expect(resolved!.kind).toBe('element')
      expect(resolved!.element?.textContent).toBe('Rewritten paragraph')
    }
    finally {
      restore()
    }
  })

  it('skips elements marked with data-inline-comment-overlay or data-selection-skip', () => {
    const restore = stubRangeRects()
    try {
      const container = document.createElement('div')
      container.innerHTML = `
        <div data-inline-comment-overlay="">target text</div>
        <div data-selection-skip="">target text</div>
      `
      expect(resolveTextQuote(container, { quoteExact: 'target text' })).toBeNull()
    }
    finally {
      restore()
    }
  })

  it('returns null cleanly when anchor no longer matches mutated document', () => {
    const container = document.createElement('div')
    container.innerHTML = '<p>Completely different text</p>'
    expect(resolveTextQuote(container, { quoteExact: 'missing phrase' })).toBeNull()
  })
})
