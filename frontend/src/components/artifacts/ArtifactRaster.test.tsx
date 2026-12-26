import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { ArtifactKind, ArtifactRepresentation, ArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { animatedPng, pngBytes } from '~/test-support/imageBytes'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { stubBoundingRect } from '~/test-support/pointer'
import { stubRasterPoster } from '~/test-support/rasterPoster'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { ArtifactDocument, readArtifactDocument } from './ArtifactDocument'
import { ArtifactRaster } from './ArtifactRaster'
import { inspectArtifactRaster } from './artifactRasterSource'
import { artifactFamilyViewState, artifactViewState } from './artifactViewState'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('ArtifactRaster', () => {
  it.each([
    { format: 'IMAGE', kind: ArtifactKind.IMAGE, mediaType: 'image/png' },
    { format: 'SVG', kind: ArtifactKind.SVG, mediaType: 'image/svg+xml' },
  ])('preserves $format preview pan and zoom across revisions and visibility', async ({ kind, mediaType }) => {
    const original = globalThis.ResizeObserver
    installControllableResizeObserver()
    onTestFinished(() => {
      globalThis.ResizeObserver = original
    })
    const familyId = `preview-${kind}`
    const family = artifactFamilyViewState('worker', familyId)
    const image = kind === ArtifactKind.IMAGE
    if (image)
      stubRasterPoster()
    const makeBody = (revisionId: string) => ({
      bytes: image
        ? animatedPng(revisionId === 'first'
            ? 2
            : 3)
        : new TextEncoder().encode(`<svg xmlns="http://www.w3.org/2000/svg" width="600" height="500"><title>${revisionId}</title></svg>`),
      origin: undefined,
      representation: ArtifactRepresentation.PREVIEW,
      revision: create(ArtifactRevisionSchema, {
        ref: { artifactId: familyId, revisionId },
        title: revisionId,
        kind,
        mediaType,
      }),
    })
    const [body, setBody] = createSignal(makeBody('first'))
    const [visible, show] = createSignal(true)
    const view = render(() => <ArtifactDocument workerId="worker" document={readArtifactDocument(body())} body={body()} visible={visible()} />)
    const measure = async (title: string) => {
      const imageEl = await screen.findByRole('img', { name: title })
      const surface = imageEl.closest<HTMLElement>('[data-panzoom-surface]')!
      const viewport = surface.closest<HTMLElement>('[tabindex="0"]')!
      stubBoundingRect(viewport, 640, 480)
      await triggerResizeObserverFor(viewport)
      await flushAnimationFrames()
      return { viewport, surface, imageEl }
    }

    family.comparePan.point = { x: 13, y: 9 }
    const first = await measure('first')
    if (!image)
      fireEvent.load(first.imageEl)
    fireEvent.click(screen.getByRole('button', { name: 'Actual Size (100%)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    fireEvent.wheel(first.viewport, { deltaX: 40, deltaY: 20 })
    await flushAnimationFrames()
    const before = parseTransform(first.surface)
    expect(before).toEqual({ scale: 1.25, x: -32, y: -16 })
    if (image) {
      fireEvent.click(screen.getByRole('button', { name: 'Play' }))
      expect(screen.getByRole('button', { name: 'Pause' })).toBeEnabled()
    }

    setBody(makeBody('second'))
    if (!image) {
      const pending = [
        ...view.container.querySelectorAll('img'),
      ].find(element => element.hidden)!
      fireEvent.load(pending)
    }
    const next = await measure('second')
    expect(parseTransform(next.surface)).toEqual(before)
    expect(next.imageEl).not.toBe(first.imageEl)
    if (image)
      expect(screen.getByRole('button', { name: 'Play' })).toBeEnabled()

    stubBoundingRect(next.viewport, 0, 0)
    await triggerResizeObserverFor(next.viewport)
    await flushAnimationFrames()
    expect(parseTransform(next.surface)).toEqual(before)
    show(false)
    if (image) {
      expect(view.container.querySelector('[data-panzoom-surface]')).toBeNull()
      expect(family.previewPan.point).toEqual({ x: before.x, y: before.y })
    }
    expect(family.state.rasterZoom).toBe(1.25)
    show(true)
    const restored = await measure('second')
    expect(parseTransform(restored.surface)).toEqual(before)
    expect(family.comparePan.point).toEqual({ x: 13, y: 9 })
  })

  it('refuses an over-limit header before creating a URL or decoding pixels', () => {
    const createUrl = vi.spyOn(URL, 'createObjectURL')
    const bitmap = vi.fn()
    vi.stubGlobal('createImageBitmap', bitmap)
    const source = inspectArtifactRaster(Uint8Array.from(pngBytes(8193, 1)), 'image/png')
    render(() => <ArtifactRaster source={source} title="Large" visible />)

    expect(screen.getByRole('status')).toHaveTextContent('Image preview is unavailable')
    expect(screen.queryByRole('img')).toBeNull()
    expect(screen.queryByText('100%')).toBeNull()
    expect(createUrl).not.toHaveBeenCalled()
    expect(bitmap).not.toHaveBeenCalled()
  })

  it('shows a still poster for APNG until play and revokes the animation when hidden', async () => {
    const animated = animatedPng(2)
    const createUrl = vi.spyOn(URL, 'createObjectURL')
      .mockReturnValueOnce('blob:poster')
      .mockReturnValueOnce('blob:playing')
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL')
    const { bitmaps } = stubRasterPoster()
    const [visible, setVisible] = createSignal(true)
    const mediaQuery = new class extends EventTarget {
      matches = false
    }()
    vi.stubGlobal('matchMedia', () => mediaQuery)
    const source = inspectArtifactRaster(animated, 'image/png')
    render(() => <ArtifactRaster source={source} title="Preview" visible={visible()} />)

    await waitFor(() => expect(screen.getByRole('img', { name: 'Preview' })).toHaveAttribute('src', 'blob:poster'))
    expect(createUrl.mock.calls[0]?.[0]).toHaveProperty('size', 1)
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    expect(screen.getByRole('img', { name: 'Preview' })).toHaveAttribute('src', 'blob:playing')
    expect(createUrl.mock.calls[1]?.[0]).toHaveProperty('size', animated.length)
    expect(revokeUrl).toHaveBeenCalledWith('blob:poster')
    mediaQuery.matches = true
    mediaQuery.dispatchEvent(new Event('change'))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Play' })).toBeDisabled())
    expect(revokeUrl).toHaveBeenCalledWith('blob:playing')
    mediaQuery.matches = false
    mediaQuery.dispatchEvent(new Event('change'))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Play' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    setVisible(false)
    expect(screen.queryByRole('img')).toBeNull()
    expect(revokeUrl).toHaveBeenCalledWith('blob:playing')
    expect(bitmaps).toHaveLength(2)
    for (const bitmap of bitmaps)
      expect(bitmap.close).toHaveBeenCalledOnce()
  })

  it('keeps playing the same inline revision when its viewport position changes', async () => {
    const bytes = animatedPng(2)
    const body = {
      revision: create(ArtifactRevisionSchema, {
        ref: { revisionId: 'inline-animation', artifactId: 'animation' },
        kind: ArtifactKind.IMAGE,
        mediaType: 'image/png',
        title: 'Inline animation',
      }),
      origin: undefined,
      bytes,
      representation: ArtifactRepresentation.SOURCE,
    }
    const createUrl = vi.spyOn(URL, 'createObjectURL')
    const [position, setPosition] = createSignal(1)
    stubRasterPoster()
    render(() => (
      <ArtifactDocument
        body={body}
        document={readArtifactDocument(body)}
        workerId="worker"
        visible={position() >= 0}
        inline
      />
    ))
    fireEvent.click(await screen.findByRole('button', { name: 'Play' }))
    const url = screen.getByRole('img').getAttribute('src')
    setPosition(20)
    expect(screen.getByRole('button', { name: 'Pause' })).toBeEnabled()
    expect(screen.getByRole('img')).toHaveAttribute('src', url)
    expect(createUrl).toHaveBeenCalledTimes(2)
    setPosition(-1)
    expect(screen.queryByRole('img')).toBeNull()
    setPosition(1)
    expect(await screen.findByRole('button', { name: 'Play' })).toBeEnabled()
  })

  it('retains the zoom and gives playback to one view of a revision', async () => {
    const animated = animatedPng(2)
    const source = inspectArtifactRaster(animated, 'image/png')
    const view = artifactViewState('test-worker', 'shared-raster')
    stubRasterPoster()
    const first = render(() => <ArtifactRaster source={source} title="Inline" visible inline view={view} />)
    await screen.findByRole('img', { name: 'Inline' })
    expect(screen.getByRole('button', { name: 'Fit to View' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Actual Size (100%)' })).toBeInTheDocument()
    expect(view.state.rasterZoom).toBe('fit')
    fireEvent.click(screen.getByRole('button', { name: 'Actual Size (100%)' }))
    expect(view.state.rasterZoom).toBe('actual')
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    expect(typeof view.state.rasterZoom).toBe('number')
    const zoomed = view.state.rasterZoom
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    await screen.findByRole('button', { name: 'Pause' })
    render(() => <ArtifactRaster source={source} title="Expanded" visible view={view} />)
    await screen.findByRole('img', { name: 'Expanded' })
    expect(view.state.rasterZoom).toBe(zoomed)
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    expect(screen.getAllByRole('button', { name: 'Pause' })).toHaveLength(1)
    first.unmount()
    expect(screen.getByRole('button', { name: 'Pause' })).toBeEnabled()
  })

  it('shows only a poster for an inconsistent APNG frame count', async () => {
    const animated = animatedPng(2, 100_000)
    const source = inspectArtifactRaster(animated, 'image/png')
    const createUrl = vi.spyOn(URL, 'createObjectURL')
    stubRasterPoster()
    render(() => <ArtifactRaster source={source} title="Large animation" visible />)
    await screen.findByRole('img', { name: 'Large animation' })
    expect(screen.getByRole('button', { name: 'Play' })).toBeDisabled()
    expect(screen.getByRole('status')).toHaveTextContent('Animation data is invalid or incomplete')
    expect(createUrl.mock.calls.map(([blob]) => blob instanceof Blob
      ? blob.size
      : undefined)).toEqual([1])
  })

  it('preserves pan position across visibility toggles when using its local view state', async () => {
    const original = globalThis.ResizeObserver
    installControllableResizeObserver()
    onTestFinished(() => {
      globalThis.ResizeObserver = original
    })
    const source = inspectArtifactRaster(animatedPng(2), 'image/png')
    stubRasterPoster()
    const [visible, setVisible] = createSignal(true)
    render(() => <ArtifactRaster source={source} title="Local Inline" visible={visible()} inline />)

    const measure = async () => {
      const imageEl = await screen.findByRole('img', { name: 'Local Inline' })
      const surface = imageEl.closest<HTMLElement>('[data-panzoom-surface]')!
      const viewport = surface.closest<HTMLElement>('[tabindex="0"]')!
      stubBoundingRect(viewport, 400, 300)
      await triggerResizeObserverFor(viewport)
      await flushAnimationFrames()
      return { viewport, surface }
    }

    const first = await measure()
    fireEvent.click(screen.getByRole('button', { name: 'Actual Size (100%)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    fireEvent.keyDown(first.viewport, { key: 'ArrowRight' })
    fireEvent.keyDown(first.viewport, { key: 'ArrowDown' })
    await flushAnimationFrames()
    const panned = parseTransform(first.surface)
    expect(panned.x).not.toBe(0)
    expect(panned.y).not.toBe(0)

    setVisible(false)
    expect(screen.queryByRole('img', { name: 'Local Inline' })).toBeNull()

    setVisible(true)
    const after = await measure()
    expect(parseTransform(after.surface)).toEqual(panned)
  })
})
