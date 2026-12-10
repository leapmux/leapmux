// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { spyOnBlobDownloads } from '~/test-support/blobDownload'
import {
  downloadResolvedSvgBlob,
  resolveSvgCssVariables,
  resolveSvgForExport,
  resolveSvgMarkupCssVariables,
} from './mermaidSvgExport'

describe('mermaidSvgExport', () => {
  let host: HTMLDivElement

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
  })

  afterEach(() => {
    host.remove()
    document.body.innerHTML = ''
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('resolves CSS custom properties, adds a backdrop rect and single xmlns, and preserves <a href> containing var(', () => {
    host.style.setProperty('--pele-bg', '#112233')
    host.style.setProperty('--pele-fg', '#ddeeff')
    host.innerHTML = [
      '<svg viewBox="0 0 240 120" width="240" height="120" role="graphics-document document" style="--_fg:var(--pele-fg);color:var(--_fg)">',
      '<a href="https://example.com/?q=var(--pele-bg)" target="_blank" rel="noopener noreferrer">',
      '<rect x="10" y="10" width="80" height="30" fill="var(--pele-fg)" stroke="var(--_fg)"/>',
      '</a>',
      '</svg>',
    ].join('')

    const svgEl = host.querySelector('svg') as SVGSVGElement
    const serialized = resolveSvgCssVariables(svgEl)

    expect(serialized.match(/xmlns="http:\/\/www\.w3\.org\/2000\/svg"/g)).toHaveLength(1)
    expect(serialized).toContain('role="graphics-document document"')
    expect(serialized).toContain('<rect x="0" y="0" width="240" height="120" fill="#112233"')
    expect(serialized).toContain('fill="#ddeeff"')
    expect(serialized).toContain('stroke="#ddeeff"')
    expect(serialized).toContain('color:#ddeeff')
    expect(serialized).not.toContain('--_fg:')
    expect(serialized).toContain('href="https://example.com/?q=var(--pele-bg)"')
    expect(serialized).toContain('target="_blank"')
    expect(serialized).toContain('rel="noopener noreferrer"')
  })

  it('falls back to --lm-theme-card for dark-theme backdrop when --pele-bg is absent', () => {
    host.style.setProperty('--lm-theme-card', '#18181b')
    host.innerHTML = '<svg viewBox="0 0 100 50"><rect x="0" y="0" width="10" height="10" fill="#ffffff"/></svg>'

    const svgEl = host.querySelector('svg') as SVGSVGElement
    const serialized = resolveSvgCssVariables(svgEl)
    expect(serialized).toContain('<rect x="0" y="0" width="100" height="50" fill="#18181b"')
  })

  it('triggers Blob download with image/svg+xml MIME type and revokes object URL after 1 second', async () => {
    vi.useFakeTimers()
    const spy = spyOnBlobDownloads('blob:mermaid-test-')

    host.style.setProperty('--pele-bg', '#fafafa')
    host.innerHTML = '<svg viewBox="0 0 64 32"><rect x="0" y="0" width="64" height="32" fill="var(--pele-bg)"/></svg>'
    const svgEl = host.querySelector('svg') as SVGSVGElement

    downloadResolvedSvgBlob({ svgEl }, 'arch.svg')

    expect(spy.createObjectURL).toHaveBeenCalledTimes(1)
    expect(spy.blobs).toHaveLength(1)
    expect(spy.blobs[0]!.type).toBe('image/svg+xml;charset=utf-8')
    expect(await spy.blobs[0]!.text()).toContain('<rect x="0" y="0" width="64" height="32" fill="#fafafa"')
    expect(spy.clicked).toEqual([
      {
        href: 'blob:mermaid-test-1',
        download: 'arch.svg',
        rel: 'noopener',
      },
    ])
    expect(spy.revokeObjectURL).not.toHaveBeenCalled()

    vi.advanceTimersByTime(1000)
    expect(spy.revokeObjectURL).toHaveBeenCalledWith('blob:mermaid-test-1')
  })

  it('stages off-screen SVG markup inside hostParent or document.body and cleans up the host element', async () => {
    vi.useFakeTimers()
    const spy = spyOnBlobDownloads('blob:markup-')

    const markup = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 40"><rect x="0" y="0" width="80" height="40" fill="var(--pele-fg)"/></svg>'

    // With explicit hostParent carrying scoped CSS custom properties
    host.style.setProperty('--pele-bg', '#09090b')
    host.style.setProperty('--pele-fg', '#f4f4f5')
    const initialHostChildren = host.childElementCount

    downloadResolvedSvgBlob({ svgMarkup: markup, hostParent: host }, 'scoped.svg')
    expect(host.childElementCount).toBe(initialHostChildren)
    expect(spy.blobs).toHaveLength(1)
    const scopedText = await spy.blobs[0]!.text()
    expect(scopedText).toContain('fill="#09090b"')
    expect(scopedText).toContain('fill="#f4f4f5"')

    // With undefined hostParent (falls back to document.body)
    document.body.style.setProperty('--lm-theme-card', '#202024')
    const initialBodyChildren = document.body.childElementCount
    downloadResolvedSvgBlob({ svgMarkup: markup, hostParent: undefined }, 'body.svg')
    expect(document.body.childElementCount).toBe(initialBodyChildren)
    expect(spy.blobs).toHaveLength(2)
    expect(await spy.blobs[1]!.text()).toContain('fill="#202024"')
    document.body.style.removeProperty('--lm-theme-card')
  })

  it('prefers live svgEl over svgMarkup in resolveSvgForExport and removes the off-screen host when markup contains no <svg>', () => {
    const createUrlSpy = vi.spyOn(URL, 'createObjectURL')
    const initialHostChildren = host.childElementCount

    expect(resolveSvgMarkupCssVariables('<div>not an svg</div>', host)).toBeNull()
    downloadResolvedSvgBlob({ svgMarkup: '<div>still not an svg</div>', hostParent: host })

    expect(host.childElementCount).toBe(initialHostChildren)
    expect(createUrlSpy).not.toHaveBeenCalled()

    host.innerHTML = '<svg viewBox="0 0 20 20"><circle cx="10" cy="10" r="5"/></svg>'
    const liveSvg = host.querySelector('svg') as SVGSVGElement
    const resolved = resolveSvgForExport({
      svgEl: liveSvg,
      svgMarkup: '<svg viewBox="0 0 99 99"><rect width="99" height="99"/></svg>',
      hostParent: host,
    })
    expect(resolved).toContain('viewBox="0 0 20 20"')
  })

  it('falls back to width/height attributes when viewBox is absent and omits backdrop when dimensions are zero or missing', () => {
    host.style.setProperty('--pele-bg', '#101014')
    host.innerHTML = '<svg width="120" height="60"><circle cx="30" cy="30" r="10"/></svg>'
    const sizedSvg = host.querySelector('svg') as SVGSVGElement
    expect(resolveSvgCssVariables(sizedSvg)).toContain('<rect x="0" y="0" width="120" height="60" fill="#101014"')

    host.innerHTML = '<svg viewBox="0 0 0 0"><circle cx="10" cy="10" r="5"/></svg>'
    const zeroSvg = host.querySelector('svg') as SVGSVGElement
    expect(resolveSvgCssVariables(zeroSvg)).not.toContain('<rect')
  })

  it('still schedules URL.revokeObjectURL in finally when anchor.click throws', () => {
    vi.useFakeTimers()
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mermaid-throw-1')
    const revokeUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {
      throw new Error('click blocked')
    })

    host.style.setProperty('--pele-bg', '#fafafa')
    host.innerHTML = '<svg viewBox="0 0 40 20"><rect x="0" y="0" width="40" height="20" fill="#000000"/></svg>'
    const svgEl = host.querySelector('svg') as SVGSVGElement

    expect(() => downloadResolvedSvgBlob({ svgEl }, 'err.svg')).toThrow('click blocked')
    expect(document.body.querySelector('a[download="err.svg"]')).toBeNull()
    vi.advanceTimersByTime(1000)
    expect(revokeUrlSpy).toHaveBeenCalledWith('blob:mermaid-throw-1')
  })

  it('resolves uppercase VAR(--pele-*) expressions, preserves inner semantic roles while stripping data-diagram-link-active, rejects percentage width/height fallback, and avoids transparent svg background-color for color-mix backdrop', () => {
    host.style.setProperty('--pele-bg', 'color-mix(in oklab, #112233 50%, #445566)')
    host.style.setProperty('--pele-accent', '#22aa88')
    host.innerHTML = [
      '<svg viewBox="0 0 120 60" style="background-color: rgba(0, 0, 0, 0)">',
      '<g role="group" aria-label="Cluster">',
      '<rect x="0" y="0" width="20" height="20" fill="VAR(--pele-accent)" style="stroke:VAR(--pele-accent)"/>',
      '</g>',
      '<g data-diagram-link="https://example.com" data-diagram-link-active="" role="link" tabindex="0">',
      '<rect x="30" y="0" width="20" height="20" fill="#000000"/>',
      '</g>',
      '</svg>',
    ].join('')
    const svgEl = host.querySelector('svg') as SVGSVGElement
    const serialized = resolveSvgCssVariables(svgEl)

    // TRAPS-8: uppercase VAR(...) resolved in both attributes and style declarations.
    expect(serialized).toContain('fill="#22aa88"')
    expect(serialized).toContain('stroke:#22aa88')
    expect(serialized).not.toMatch(/var\(/i)

    // ALTITUDE-6: inner non-link role="group" preserved while diagram-link attrs + data-diagram-link-active stripped.
    expect(serialized).toContain('role="group"')
    expect(serialized).not.toContain('role="link"')
    expect(serialized).not.toContain('tabindex="0"')
    expect(serialized).not.toContain('data-diagram-link-active')

    // TRAPS-7: synthetic backdrop resolves color-mix via container probe instead of <svg>'s transparent background-color.
    expect(serialized).not.toContain('fill="rgba(0, 0, 0, 0)"')
    expect(serialized).toContain('<rect x="0" y="0" width="120" height="60" fill="#2a3b4c"')
    expect(serialized).not.toContain('color-mix(')
    expect(host.querySelector('span')).toBeNull()

    // TRAPS-9: percentage width/height without viewBox must not fabricate a 100x100 backdrop rect.
    host.innerHTML = '<svg width="100%" height="100%"><circle cx="10" cy="10" r="5"/></svg>'
    const pctSvg = host.querySelector('svg') as SVGSVGElement
    expect(resolveSvgCssVariables(pctSvg)).not.toContain('<rect')
  })

  it('inherits color-scheme in probeColorInContainer for light-dark() backdrops without leaking a probe span', () => {
    host.style.colorScheme = 'dark'
    host.style.setProperty('--pele-bg', 'light-dark(#111111, #eeeeee)')
    host.innerHTML = '<svg viewBox="0 0 100 50"><circle cx="25" cy="25" r="10"/></svg>'
    const svgEl = host.querySelector('svg') as SVGSVGElement

    const serialized = resolveSvgCssVariables(svgEl)
    expect(serialized).toContain('<rect x="0" y="0" width="100" height="50" fill="rgb(238, 238, 238)"')
    expect(host.querySelector('span')).toBeNull()
  })

  it('handles detached svgEl fallback to document.body and invalid color-mix probes without leaking spans', () => {
    const detachedSvg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    detachedSvg.setAttribute('viewBox', '0 0 80 40')
    expect(detachedSvg.parentElement).toBeNull()

    // jsdom returns empty computed custom properties on disconnected nodes, so stub
    // getComputedStyle for detachedSvg only while letting the body-mounted probe span
    // resolve color-mix() through real jsdom computed styles.
    const origGetComputedStyle = window.getComputedStyle
    const computedSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation((el: Element) => {
      const style = origGetComputedStyle.call(window, el)
      if (el === detachedSvg) {
        return {
          getPropertyValue: (prop: string) => (prop === '--pele-bg'
            ? 'color-mix(in oklab, #112233 50%, #445566)'
            : style.getPropertyValue(prop)),
        } as CSSStyleDeclaration
      }
      return style
    })
    const bodyAppendSpy = vi.spyOn(document.body, 'appendChild')

    const detachedSerialized = resolveSvgCssVariables(detachedSvg)
    computedSpy.mockRestore()
    expect(detachedSerialized).toContain('<rect x="0" y="0" width="80" height="40" fill="#2a3b4c"')
    expect(bodyAppendSpy).toHaveBeenCalledWith(expect.objectContaining({ tagName: 'SPAN' }))
    expect(document.body.querySelector('span')).toBeNull()

    host.style.setProperty('--pele-bg', 'color-mix(invalid)')
    host.innerHTML = '<svg viewBox="0 0 80 40"><circle cx="20" cy="20" r="5"/></svg>'
    const invalidSvg = host.querySelector('svg') as SVGSVGElement
    const hostAppendSpy = vi.spyOn(host, 'appendChild')

    const invalidSerialized = resolveSvgCssVariables(invalidSvg)
    expect(invalidSerialized).toContain('<rect x="0" y="0" width="80" height="40" fill="color-mix(invalid)"')
    expect(hostAppendSpy).not.toHaveBeenCalled()
    expect(host.querySelector('span')).toBeNull()
  })

  it('accepts decimal and leading-dot px/PX lengths for backdrop fallback and rejects relative, zero, or negative lengths', () => {
    host.style.setProperty('--pele-bg', '#101014')

    host.innerHTML = '<svg width="120.5px" height=".5PX"><circle cx="10" cy="10" r="5"/></svg>'
    expect(resolveSvgCssVariables(host.querySelector('svg') as SVGSVGElement))
      .toContain('<rect x="0" y="0" width="120.5" height="0.5" fill="#101014"')

    for (const attrs of [
      'width="10em" height="5em"',
      'width="50vw" height="50vh"',
      'width="0" height="60"',
      'width="60" height="0px"',
      'width="-20" height="60"',
      'width="60" height="-10px"',
    ]) {
      host.innerHTML = `<svg ${attrs}><circle cx="10" cy="10" r="5"/></svg>`
      expect(resolveSvgCssVariables(host.querySelector('svg') as SVGSVGElement), attrs).not.toContain('<rect')
    }
  })

  it('handles null or empty export sources cleanly and falls back to off-screen svgMarkup with hostParent', () => {
    const createUrlSpy = vi.spyOn(URL, 'createObjectURL')

    expect(resolveSvgForExport({ svgEl: null })).toBeNull()
    expect(resolveSvgForExport({ svgEl: undefined, svgMarkup: undefined })).toBeNull()
    expect(resolveSvgForExport({ svgEl: null, svgMarkup: '' })).toBeNull()

    downloadResolvedSvgBlob({ svgEl: null })
    downloadResolvedSvgBlob({ svgEl: undefined, svgMarkup: undefined })
    expect(createUrlSpy).not.toHaveBeenCalled()

    host.style.setProperty('--pele-bg', '#14151a')
    host.style.setProperty('--pele-fg', '#e2e8f0')
    const initialHostChildren = host.childElementCount
    const fallbackResolved = resolveSvgForExport({
      svgEl: null,
      svgMarkup: '<svg viewBox="0 0 30 15"><rect width="30" height="15" fill="var(--pele-fg)"/></svg>',
      hostParent: host,
    })
    expect(fallbackResolved).toContain('<rect x="0" y="0" width="30" height="15" fill="#14151a"')
    expect(fallbackResolved).toContain('fill="#e2e8f0"')
    expect(host.childElementCount).toBe(initialHostChildren)
  })

  it('preserves role and tabindex on non-link groups and keeps root svg role when stripping root link attributes', () => {
    host.style.setProperty('--pele-bg', '#ffffff')
    host.innerHTML = [
      '<svg viewBox="0 0 100 50" data-diagram-link="https://example.com" data-diagram-link-active="" role="graphics-document document" tabindex="0">',
      '<g role="group" tabindex="0"><rect width="10" height="10" fill="#000000"/></g>',
      '</svg>',
    ].join('')
    const svgEl = host.querySelector('svg') as SVGSVGElement

    const serialized = resolveSvgCssVariables(svgEl)
    const parsed = new DOMParser().parseFromString(serialized, 'image/svg+xml')
    const root = parsed.documentElement
    const group = root.querySelector('g')!

    expect(root.getAttribute('role')).toBe('graphics-document document')
    expect(root.hasAttribute('data-diagram-link')).toBe(false)
    expect(root.hasAttribute('data-diagram-link-active')).toBe(false)
    expect(root.hasAttribute('tabindex')).toBe(false)

    expect(group.getAttribute('role')).toBe('group')
    expect(group.getAttribute('tabindex')).toBe('0')
  })

  it('resolves multiple and nested mixed-case Var() and VAR() occurrences in a single attribute value', () => {
    host.style.setProperty('--pele-dash-a', '6')
    host.style.setProperty('--pele-dash-b', '4')
    host.style.setProperty('--pele-fallback', '#336699')
    host.innerHTML = [
      '<svg viewBox="0 0 100 50">',
      '<path d="M0,0L50,50" stroke-dasharray="Var(--pele-dash-a) VAR(--pele-dash-b)" stroke="Var(--pele-missing, VAR(--pele-also-missing, Var(--pele-fallback)))"/>',
      '</svg>',
    ].join('')
    const svgEl = host.querySelector('svg') as SVGSVGElement

    const serialized = resolveSvgCssVariables(svgEl)
    expect(serialized).toContain('stroke-dasharray="6 4"')
    expect(serialized).toContain('stroke="#336699"')
    expect(serialized).not.toMatch(/var\(/i)
  })
})
