import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  downloadResolvedSvgBlob,
  downloadResolvedSvgMarkupBlob,
  resolveSvgCssVariables,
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
    const capturedBlobs: Blob[] = []
    const createUrlSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
      capturedBlobs.push(blob as Blob)
      return 'blob:mermaid-test-1'
    })
    const revokeUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const clicked: Array<{ href: string, download: string, rel: string }> = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      clicked.push({
        href: this.href,
        download: this.download,
        rel: this.rel,
      })
    })

    host.style.setProperty('--pele-bg', '#fafafa')
    host.innerHTML = '<svg viewBox="0 0 64 32"><rect x="0" y="0" width="64" height="32" fill="var(--pele-bg)"/></svg>'
    const svgEl = host.querySelector('svg') as SVGSVGElement

    downloadResolvedSvgBlob(svgEl, 'arch.svg')

    expect(createUrlSpy).toHaveBeenCalledTimes(1)
    expect(capturedBlobs).toHaveLength(1)
    expect(capturedBlobs[0]!.type).toBe('image/svg+xml;charset=utf-8')
    expect(await capturedBlobs[0]!.text()).toContain('<rect x="0" y="0" width="64" height="32" fill="#fafafa"')
    expect(clicked).toEqual([
      {
        href: 'blob:mermaid-test-1',
        download: 'arch.svg',
        rel: 'noopener',
      },
    ])
    expect(revokeUrlSpy).not.toHaveBeenCalled()

    vi.advanceTimersByTime(1000)
    expect(revokeUrlSpy).toHaveBeenCalledWith('blob:mermaid-test-1')
  })

  it('stages off-screen SVG markup inside hostParent or document.body and cleans up the host element', async () => {
    vi.useFakeTimers()
    const capturedBlobs: Blob[] = []
    vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
      capturedBlobs.push(blob as Blob)
      return `blob:markup-${capturedBlobs.length}`
    })
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    const markup = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 40"><rect x="0" y="0" width="80" height="40" fill="var(--pele-fg)"/></svg>'

    // With explicit hostParent carrying scoped CSS custom properties
    host.style.setProperty('--pele-bg', '#09090b')
    host.style.setProperty('--pele-fg', '#f4f4f5')
    const initialHostChildren = host.childElementCount

    downloadResolvedSvgMarkupBlob(markup, host, 'scoped.svg')
    expect(host.childElementCount).toBe(initialHostChildren)
    expect(capturedBlobs).toHaveLength(1)
    const scopedText = await capturedBlobs[0]!.text()
    expect(scopedText).toContain('fill="#09090b"')
    expect(scopedText).toContain('fill="#f4f4f5"')

    // With undefined hostParent (falls back to document.body)
    document.body.style.setProperty('--lm-theme-card', '#202024')
    const initialBodyChildren = document.body.childElementCount
    downloadResolvedSvgMarkupBlob(markup, undefined, 'body.svg')
    expect(document.body.childElementCount).toBe(initialBodyChildren)
    expect(capturedBlobs).toHaveLength(2)
    expect(await capturedBlobs[1]!.text()).toContain('fill="#202024"')
    document.body.style.removeProperty('--lm-theme-card')
  })

  it('removes the off-screen host and skips download when markup contains no <svg>', () => {
    const createUrlSpy = vi.spyOn(URL, 'createObjectURL')
    const initialHostChildren = host.childElementCount

    expect(resolveSvgMarkupCssVariables('<div>not an svg</div>', host)).toBeNull()
    downloadResolvedSvgMarkupBlob('<div>still not an svg</div>', host)

    expect(host.childElementCount).toBe(initialHostChildren)
    expect(createUrlSpy).not.toHaveBeenCalled()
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

    expect(() => downloadResolvedSvgBlob(svgEl, 'err.svg')).toThrow('click blocked')
    vi.advanceTimersByTime(1000)
    expect(revokeUrlSpy).toHaveBeenCalledWith('blob:mermaid-throw-1')
  })
})
