import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { PanZoomImage } from './PanZoomImage'
import * as panZoomStyles from './PanZoomViewport.css'

const originalResizeObserver = globalThis.ResizeObserver

afterEach(() => {
  globalThis.ResizeObserver = originalResizeObserver
  vi.restoreAllMocks()
})

describe('PanZoomImage', () => {
  it('leaves the caller’s blob URLs intact on replacement, load failure and unmount', () => {
    const revoke = vi.spyOn(URL, 'revokeObjectURL')
    const [src, setSrc] = createSignal('blob:preview')
    const view = render(() => <PanZoomImage src={src()} name="Preview" />)
    fireEvent.load(screen.getByRole('img'))
    setSrc('blob:broken')
    fireEvent.error(screen.getByRole('img'))
    expect(screen.getByRole('status')).toHaveTextContent('Image preview is unavailable.')
    setSrc('blob:replacement')
    expect(screen.getByRole('img')).toHaveAttribute('src', 'blob:replacement')
    view.unmount()
    expect(revoke).not.toHaveBeenCalled()
  })

  it('keeps decoded pixels until a current load and revokes each URL once', async () => {
    installControllableResizeObserver()
    let next = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:image-${++next}`)
    const revoke = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const [bytes, replace] = createSignal(new Uint8Array([1]))
    const panState = {}
    const view = render(() => <PanZoomImage name="test" mimeType="image/png" content={bytes()} panState={panState} />)
    const image = () => view.container.querySelectorAll('img')
    const viewport = view.container.firstElementChild as HTMLElement
    const surface = viewport.querySelector<HTMLElement>('[data-panzoom-surface]')!
    stubBoundingRect(viewport, 432, 460)
    triggerResizeObserverForSync(viewport)
    const load = (img: HTMLImageElement, size: number) => {
      Object.defineProperties(img, {
        naturalWidth: { value: size },
        naturalHeight: { value: size },
      })
      fireEvent.load(img)
    }
    const first = image()[0]!
    load(first, 800)
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(0.5)
    fireEvent.wheel(viewport, { deltaX: 15, deltaY: -25 })
    await flushAnimationFrames()
    const original = parseTransform(surface)
    expect(original.x).toBeCloseTo(-30)
    expect(original.y).toBeCloseTo(50)
    replace(new Uint8Array([2]))
    expect(first.src).toBe('blob:image-1')
    const obsolete = image()[1]!
    replace(new Uint8Array([3]))
    load(obsolete, 40)
    fireEvent.error(obsolete)
    await flushAnimationFrames()
    expect(image()[0]).toBe(first)
    expect(image()[0]).toHaveAttribute('src', 'blob:image-1')
    expect(parseTransform(surface)).toEqual(original)
    const current = image()[1]!
    load(current, 1600)
    await flushAnimationFrames()
    expect(image()[0]).toBe(current)
    expect(current).toHaveAttribute('src', 'blob:image-3')
    expect(current).toHaveStyle({ width: '1600px', height: '1600px' })
    expect(parseTransform(surface)).toEqual({ ...original, scale: original.scale / 2 })
    fireEvent.error(first)
    expect(image()).toHaveLength(1)
    replace(new Uint8Array([4]))
    fireEvent.error(image()[1]!)
    expect(screen.getByRole('status')).toBeVisible()
    replace(new Uint8Array([5]))
    fireEvent.load(image()[0]!)
    expect(screen.queryByRole('status')).toBeNull()
    view.unmount()
    expect(revoke.mock.calls.map(([url]) => url).sort()).toEqual(Array.from({ length: 5 }, (_, i) => `blob:image-${i + 1}`))
  })

  it('renders SVG bytes inside an img blob URL without inline svg elements and parses viewBox fallback', () => {
    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:svg-preview')
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 360"><rect width="640" height="360"/></svg>')

    const view = render(() => (
      <PanZoomImage
        content={svgBytes}
        mimeType="image/svg+xml"
        name="Architecture diagram"
        class="custom-panzoom-pane"
      />
    ))

    expect(createUrl).toHaveBeenCalledOnce()
    const img = screen.getByRole('img', { name: 'Architecture diagram' }) as HTMLImageElement
    expect(img).toHaveAttribute('src', 'blob:svg-preview')
    // Must never mount inline SVG content into the document (only toolbar icons are SVGs).
    expect(img.closest('[data-panzoom-surface]')?.querySelector('svg')).toBeNull()
    expect(view.container.querySelector('.custom-panzoom-pane')).not.toBeNull()
    // Checkerboard lives on the unscaled stage rather than on the scaled <img>;
    // the <img> keeps only a lightweight frame border.
    expect(view.container.querySelector('[data-panzoom-stage]')).toHaveClass(panZoomStyles.stageCheckerboard)
    expect(img).toHaveClass(panZoomStyles.imageFrame)
    expect(img).not.toHaveClass(panZoomStyles.stageCheckerboard)

    // Simulate WebKit/jsdom reporting zero natural dimensions for a viewBox-only SVG.
    Object.defineProperty(img, 'naturalWidth', { value: 0, configurable: true })
    Object.defineProperty(img, 'naturalHeight', { value: 0, configurable: true })
    fireEvent.load(img)

    expect(img).toHaveStyle({ width: '640px', height: '360px' })

    view.unmount()
    expect(revokeUrl).toHaveBeenCalledWith('blob:svg-preview')
  })

  it('displays an error status and invokes onError when image decoding fails', () => {
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:broken-image')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const onError = vi.fn()

    render(() => (
      <PanZoomImage
        content={new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"/>')}
        mimeType="image/svg+xml"
        name="Broken"
        onError={onError}
      />
    ))

    const img = screen.getByRole('img', { name: 'Broken' })
    fireEvent.error(img)

    expect(onError).toHaveBeenCalledOnce()
    expect(screen.getByRole('status')).toHaveTextContent('Image preview is unavailable.')
    expect(screen.queryByRole('img')).toBeNull()
  })

  it('parses SVG intrinsic size via XML DOMParser, preferring explicit CSS lengths and ignoring comments or hyphenated attrs', () => {
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:svg-attrs')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    const first = render(() => (
      <PanZoomImage
        content={new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" stroke-width="4" data-viewBox="0 0 99 99" width="120" height="80" viewBox="0 0 640 360"/>')}
        mimeType="image/svg+xml"
        name="Explicit size"
      />
    ))
    const img1 = screen.getByRole('img', { name: 'Explicit size' }) as HTMLImageElement
    Object.defineProperty(img1, 'naturalWidth', { value: 0, configurable: true })
    Object.defineProperty(img1, 'naturalHeight', { value: 0, configurable: true })
    fireEvent.load(img1)
    expect(img1).toHaveStyle({ width: '120px', height: '80px' })
    first.unmount()

    const second = render(() => (
      <PanZoomImage
        content={new TextEncoder().encode('<!-- <svg viewBox="0 0 1 1"> --><svg xmlns="http://www.w3.org/2000/svg" width="2in" height="72pt" data-label="a>b"/>')}
        mimeType="image/svg+xml"
        name="Physical units"
      />
    ))
    const img2 = screen.getByRole('img', { name: 'Physical units' }) as HTMLImageElement
    Object.defineProperty(img2, 'naturalWidth', { value: 0, configurable: true })
    Object.defineProperty(img2, 'naturalHeight', { value: 0, configurable: true })
    fireEvent.load(img2)
    expect(img2).toHaveStyle({ width: '192px', height: '96px' })
    second.unmount()
  })
})
