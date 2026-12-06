import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PanZoomImage } from './PanZoomImage'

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
})
