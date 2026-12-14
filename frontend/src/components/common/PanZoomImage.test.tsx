import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PanZoomImage } from './PanZoomImage'
import * as panZoomStyles from './PanZoomViewport.css'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('PanZoomImage', () => {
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
