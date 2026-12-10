// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as fileDownload from '~/lib/fileDownload'
import { resolveSvgForExport, SVG_MIME_TYPE } from '~/lib/mermaidSvgExport'
import { downloadMermaidSvg } from './mermaidExport'

describe('downloadMermaidSvg', () => {
  let host: HTMLDivElement

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
  })

  afterEach(() => {
    host.remove()
    document.body.innerHTML = ''
    vi.restoreAllMocks()
  })

  it('encodes a live svgEl as UTF-8 bytes and passes the default filename and SVG MIME type to saveBytesFile', () => {
    const saveSpy = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(null)
    host.style.setProperty('--pele-bg', '#102030')
    host.style.setProperty('--pele-fg', '#aabbcc')
    host.innerHTML = '<svg viewBox="0 0 120 60"><text fill="var(--pele-fg)">Diagram — 日本語</text></svg>'
    const svgEl = host.querySelector('svg') as SVGSVGElement

    const expectedSvg = resolveSvgForExport({ svgEl })
    expect(expectedSvg).not.toBeNull()

    downloadMermaidSvg({ svgEl })

    expect(saveSpy).toHaveBeenCalledTimes(1)
    const [bytes, filename, mimeType] = saveSpy.mock.calls[0]!
    expect(ArrayBuffer.isView(bytes)).toBe(true)
    expect(bytes).toEqual(new TextEncoder().encode(expectedSvg!))
    expect(new TextDecoder().decode(bytes)).toBe(expectedSvg)
    expect(filename).toBe('diagram.svg')
    expect(mimeType).toBe(SVG_MIME_TYPE)
  })

  it('resolves off-screen svgMarkup inside hostParent and forwards a custom filename', () => {
    const saveSpy = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue('/tmp/architecture.svg')
    host.style.setProperty('--pele-bg', '#18181b')
    host.style.setProperty('--pele-fg', '#f4f4f5')
    const svgMarkup = '<svg viewBox="0 0 80 40"><rect width="80" height="40" fill="var(--pele-fg)"/></svg>'

    downloadMermaidSvg({ svgMarkup, hostParent: host }, 'architecture.svg')

    expect(saveSpy).toHaveBeenCalledTimes(1)
    const [bytes, filename, mimeType] = saveSpy.mock.calls[0]!
    const decoded = new TextDecoder().decode(bytes)
    expect(decoded).toContain('<rect x="0" y="0" width="80" height="40" fill="#18181b"')
    expect(decoded).toContain('fill="#f4f4f5"')
    expect(filename).toBe('architecture.svg')
    expect(mimeType).toBe(SVG_MIME_TYPE)
  })

  it('no-ops without calling saveBytesFile when the source resolves to null', () => {
    const saveSpy = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(null)

    downloadMermaidSvg({ svgEl: null, svgMarkup: undefined })
    downloadMermaidSvg({ svgMarkup: '<div>not an svg</div>', hostParent: host })

    expect(saveSpy).not.toHaveBeenCalled()
  })

  it('swallows a rejected saveBytesFile promise without an unhandled rejection', async () => {
    const saveSpy = vi.spyOn(fileDownload, 'saveBytesFile').mockRejectedValue(new Error('disk full'))
    host.innerHTML = '<svg viewBox="0 0 40 20"><rect width="40" height="20" fill="#000000"/></svg>'
    const svgEl = host.querySelector('svg') as SVGSVGElement

    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      expect(() => downloadMermaidSvg({ svgEl }, 'failed.svg')).not.toThrow()
      expect(saveSpy).toHaveBeenCalledTimes(1)
      await new Promise(resolve => setTimeout(resolve, 0))
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })
})
