import { describe, expect, it } from 'vitest'
import {
  APP_MERMAID_LINK_SCHEMES,
  buildAppPeleRenderOptions,
  buildSitePeleRenderOptions,
  MERMAID_MAX_EDGES,
  MERMAID_OUTPUT_LIMIT,
  MERMAID_SOURCE_LIMIT,
  SITE_MERMAID_LINK_SCHEMES,
} from '~/lib/mermaidRenderOptions'

describe('mermaidRenderOptions', () => {
  it('configures safe defaults and shared ceilings for site diagram renders', () => {
    const opts = buildSitePeleRenderOptions({
      fontFamily: 'Inter, sans-serif',
      fontFamilyMono: 'JetBrains Mono, monospace',
    })

    expect(opts.images).toBe(false)
    expect(opts.imageSchemes).toEqual([])
    expect(opts.links).toBe(true)
    expect(opts.linkSchemes).toEqual(['https', 'http'])
    expect(opts.linkSchemes).toEqual([...SITE_MERMAID_LINK_SCHEMES])
    expect(opts.linkRel).toBe('noopener noreferrer')
    expect(opts.responsive).toBe(true)
    expect(opts.limit).toBe(MERMAID_SOURCE_LIMIT)
    expect(opts.maxEdges).toBe(MERMAID_MAX_EDGES)
    expect(opts.outputLimit).toBe(MERMAID_OUTPUT_LIMIT)
    expect(opts.fontFamily).toBe('Inter, sans-serif')
    expect(opts.fontFamilyMono).toBe('JetBrains Mono, monospace')

    // Mutating the returned array must not mutate the shared constant.
    opts.linkSchemes?.push('javascript')
    expect(SITE_MERMAID_LINK_SCHEMES).toEqual(['https', 'http'])
  })

  it('configures workspace schemes and optional clock for app worker renders', () => {
    const withoutClock = buildAppPeleRenderOptions({
      fontFamily: 'sans-serif',
      fontFamilyMono: 'monospace',
    })
    expect(withoutClock.images).toBe(false)
    expect(withoutClock.imageSchemes).toEqual([])
    expect(withoutClock.linkSchemes).toEqual([...APP_MERMAID_LINK_SCHEMES])
    expect(withoutClock.linkSchemes).toContain('file')
    expect(withoutClock.linkSchemes).toContain('c')
    expect(withoutClock.linkRel).toBe('noopener noreferrer nofollow')
    expect(withoutClock.limit).toBe(MERMAID_SOURCE_LIMIT)
    expect(withoutClock.maxEdges).toBe(MERMAID_MAX_EDGES)
    expect(withoutClock.outputLimit).toBe(MERMAID_OUTPUT_LIMIT)
    expect('now' in withoutClock).toBe(false)

    const withClock = buildAppPeleRenderOptions({
      fontFamily: 'sans-serif',
      fontFamilyMono: 'monospace',
      nowMs: 1_700_000_000_000,
    })
    expect(withClock.now).toBe(1_700_000_000_000)

    const withZeroClock = buildAppPeleRenderOptions({ nowMs: 0 })
    expect(withZeroClock.now).toBe(0)
  })

  it('omits optional fontFamily and fontFamilyMono keys when absent', () => {
    const siteOpts = buildSitePeleRenderOptions({})
    expect('fontFamily' in siteOpts).toBe(false)
    expect('fontFamilyMono' in siteOpts).toBe(false)

    const appOpts = buildAppPeleRenderOptions({})
    expect('fontFamily' in appOpts).toBe(false)
    expect('fontFamilyMono' in appOpts).toBe(false)
  })
})
