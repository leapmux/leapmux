import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { FileDisplayMode } from '~/stores/tab.types'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { pngBytes } from '~/test-support/imageBytes'
import { queryComposed } from '~/test-support/shadowDomQueries'

const showWarnToastMock = vi.fn()
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => showWarnToastMock(...args),
}))

const { ImageFileView } = await import('./ImageFileView')

describe('ImageFileView', () => {
  let createObjectUrlSpy: ReturnType<typeof vi.spyOn>
  let revokeObjectUrlSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    let seq = 0
    createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:test-image-${++seq}`)
    revokeObjectUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
    showWarnToastMock.mockReset()
    resetPierreWorkerPoolForTests()
  })

  it('retains zoom through SVG Source and split changes', () => {
    const [mode, change] = createSignal<FileDisplayMode>('render')
    const [zoom, setZoom] = createSignal<'actual' | 'fit' | number>(1.25)
    const content = new TextEncoder().encode('<svg width="100" height="100"/>')
    const view = render(() => <ImageFileView imageViewport={{ zoom, setZoom, panState: {} }} mode={mode()} filePath="/x.svg" content={content} />)
    change('source')
    change('split')
    expect(view.getByTestId('panzoom-label')).toHaveTextContent('125%')
  })

  it('uses sniffed magic-byte MIME type for extensionless and misnamed raster images', () => {
    const png = new Uint8Array(pngBytes(16, 16))
    const first = render(() => (
      <ImageFileView
        content={png}
        filePath="/repo/diagram"
        mode="render"
      />
    ))
    const firstBlob = createObjectUrlSpy.mock.calls[0]?.[0] as Blob | undefined
    expect(firstBlob).toBeInstanceOf(Blob)
    expect(firstBlob?.type).toBe('image/png')
    expect(first.container.querySelector('[role="toolbar"][aria-label="Zoom controls"]')).not.toBeNull()
    expect(first.container.querySelector('[data-panzoom-surface]')).not.toBeNull()
    first.unmount()

    const second = render(() => (
      <ImageFileView
        content={png}
        filePath="/repo/misnamed.jpg"
        mode="render"
      />
    ))
    const secondBlob = createObjectUrlSpy.mock.calls[1]?.[0] as Blob | undefined
    expect(secondBlob).toBeInstanceOf(Blob)
    expect(secondBlob?.type).toBe('image/png')
    second.unmount()
    expect(revokeObjectUrlSpy).toHaveBeenCalledTimes(2)
  })

  it('falls back to the file extension for SVG images and renders them inside an img element via PanZoomImage', () => {
    const svg = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>')
    const rendered = render(() => (
      <ImageFileView
        content={svg}
        filePath="/repo/icon.svg"
        mode="render"
      />
    ))
    const blob = createObjectUrlSpy.mock.calls[0]?.[0] as Blob | undefined
    expect(blob).toBeInstanceOf(Blob)
    expect(blob?.type).toBe('image/svg+xml')
    const img = rendered.container.querySelector('[data-panzoom-surface] img')
    expect(img).not.toBeNull()
    expect(img?.getAttribute('src')).toBe('blob:test-image-1')
    // Untrusted disk SVG stays inside <img>, never inline in the panzoom surface.
    expect(rendered.container.querySelector('[data-panzoom-surface] svg')).toBeNull()
    expect(rendered.container.querySelector('[role="toolbar"][aria-label="Zoom controls"]')).not.toBeNull()
    rendered.unmount()
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:test-image-1')
  })

  it('switches SVG render mode to source on line targets without premature consume, warns on non-line fragments, and highlights in source/split', async () => {
    const svg = new TextEncoder().encode([
      '<svg xmlns="http://www.w3.org/2000/svg">',
      '  <rect width="10" height="10" />',
      '  <circle r="4" />',
      '</svg>',
    ].join('\n'))
    const [mode, setMode] = createSignal<FileDisplayMode>('render')
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L3', nonce: 1 })
    const onRequestDisplayMode = vi.fn((next: FileDisplayMode) => setMode(next))
    const onConsumed = vi.fn((_nonce: number) => setTarget(undefined))

    const view = render(() => (
      <ImageFileView
        content={svg}
        filePath="/repo/icon.svg"
        totalSize={svg.length}
        mode={mode()}
        navigationTarget={target()}
        onRequestDisplayMode={onRequestDisplayMode}
        onNavigationConsumed={onConsumed}
      />
    ))

    // Render mode requests switch to `'source'` and TextFileView consumes & selects line 3.
    expect(onRequestDisplayMode).toHaveBeenCalledWith('source')
    await settleWorkerReplies()
    await waitFor(() => {
      expect(onConsumed).toHaveBeenCalledWith(1)
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('3')
    })

    // Non-line fragment in render mode warns and consumes without switching mode.
    setMode('render')
    onRequestDisplayMode.mockClear()
    setTarget({ fragment: 'missing', nonce: 2 })
    expect(showWarnToastMock).toHaveBeenCalledWith('Anchor "#missing" not found')
    expect(onConsumed).toHaveBeenCalledWith(2)
    expect(onRequestDisplayMode).not.toHaveBeenCalled()

    // Split mode forwards directly to TextFileView.
    setMode('split')
    setTarget({ fragment: 'L2', nonce: 3 })
    await settleWorkerReplies()
    await waitFor(() => {
      expect(onConsumed).toHaveBeenCalledWith(3)
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('2')
    })
    view.unmount()
  })
})
