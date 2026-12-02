import { describe, expect, it } from 'vitest'
import { MERMAID_CARD_ICONS } from './mermaidIcons'

const EXPECTED_ICON_KEYS = [
  'check',
  'close',
  'copy',
  'download',
  'expand',
  'fit',
  'zoomIn',
  'zoomOut',
] as const

const SVG_SHAPE_SELECTOR = 'path, rect, circle, ellipse, line, polyline, polygon'

describe('MERMAID_CARD_ICONS', () => {
  it('exposes the expected eight icon keys with expand aliasing fit', () => {
    expect(Object.keys(MERMAID_CARD_ICONS).sort()).toEqual([...EXPECTED_ICON_KEYS])
    expect(MERMAID_CARD_ICONS.expand).toBe(MERMAID_CARD_ICONS.fit)
  })

  it.each(EXPECTED_ICON_KEYS)('renders %s as a safe 16x16 aria-hidden SVG with shape children', (key) => {
    const markup = MERMAID_CARD_ICONS[key]
    const doc = new DOMParser().parseFromString(markup, 'image/svg+xml')
    expect(doc.querySelector('parsererror')).toBeNull()

    const svg = doc.documentElement
    expect(svg.tagName.toLowerCase()).toBe('svg')
    expect(svg.getAttribute('width')).toBe('16')
    expect(svg.getAttribute('height')).toBe('16')
    expect(svg.getAttribute('viewBox')).toBe('0 0 24 24')
    expect(svg.getAttribute('aria-hidden')).toBe('true')

    expect(svg.querySelectorAll(SVG_SHAPE_SELECTOR).length).toBeGreaterThanOrEqual(1)
    expect(doc.querySelectorAll('script')).toHaveLength(0)

    const allElements = [
      svg,
      ...Array.from(svg.querySelectorAll('*')),
    ]
    for (const el of allElements) {
      const eventAttrs = Array.from(el.attributes)
        .map(attr => attr.name)
        .filter(name => name.toLowerCase().startsWith('on'))
      expect(eventAttrs).toEqual([])
    }
  })
})
