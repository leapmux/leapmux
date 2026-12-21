import type { ArtifactBody } from './artifactData'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import {
  ArtifactKind,
  ArtifactRepresentation,
  ArtifactRevisionSchema,
  ArtifactRevisionViewSchema,
  GetArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { animatedPng } from '~/test-support/imageBytes'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { stubBoundingRect } from '~/test-support/pointer'
import { stubRasterPoster } from '~/test-support/rasterPoster'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { ArtifactRasterCompare } from './ArtifactRasterCompare'
import { artifactFamilyViewState } from './artifactViewState'

function pngWithSize(width: number, height: number): Uint8Array<ArrayBuffer> {
  const bytes = new Uint8Array(45)
  bytes.set([
    0x89,
    0x50,
    0x4E,
    0x47,
    0x0D,
    0x0A,
    0x1A,
    0x0A,
  ], 0)
  const view = new DataView(bytes.buffer)
  view.setUint32(8, 13)
  bytes.set([0x49, 0x48, 0x44, 0x52], 12) // IHDR
  view.setUint32(16, width)
  view.setUint32(20, height)
  // Minimal IDAT chunk at offset 33 (8 sig + 4 len + 4 tag + 13 data + 4 crc) so pngFrameCount sees a 1-frame static PNG.
  view.setUint32(33, 0)
  bytes.set([0x49, 0x44, 0x41, 0x54], 37)
  return bytes
}

function makeView(revId: string, ordinal: bigint, kind: ArtifactKind, mediaType: string, size: number, artifactId = 'shot-1', title = 'Settings') {
  return create(ArtifactRevisionViewSchema, {
    source: {
      reference: { case: 'library', value: true },
    },
    revision: create(ArtifactRevisionSchema, {
      ref: { artifactId, revisionId: revId },
      ordinal,
      kind,
      mediaType,
      title,
      sourceSize: BigInt(size),
    }),
  })
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('ArtifactRasterCompare', () => {
  it('keeps the default base when a newer revision arrives', async () => {
    const bytes = pngWithSize(400, 600)
    const make = (n: number) => makeView(String(n), BigInt(n), ArtifactKind.IMAGE, 'image/png', bytes.length, 'default-base')
    const [one, two, three] = [
      make(1),
      make(2),
      make(3),
    ] as const
    const [versions, setVersions] = createSignal([two, one])
    const get = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: two,
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const body = {
      revision: one.revision!,
      origin: undefined,
      bytes,
      representation: ArtifactRepresentation.SOURCE,
    }
    render(() => <ArtifactRasterCompare workerId="default" body={body} versions={versions()} visible />)
    await screen.findByTestId('artifact-compare-swipe')
    const base = screen.getByTestId('artifact-compare-base-select')
    expect(base).toHaveTextContent('v2')
    setVersions([three, two, one])
    expect(base).toHaveTextContent('v2')
    expect(get).toHaveBeenCalledOnce()
  })

  it('compares two IMAGE revisions across Swipe, Overlay, and Split modes and revokes blob URLs on unmount', async () => {
    const v1Bytes = pngWithSize(1280, 800)
    const v2Bytes = pngWithSize(1280, 840)
    const v1View = makeView('rev-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length)
    const v2View = makeView('rev-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length)

    let urlSeq = 0
    const createdUrls: string[] = []
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => {
      const next = `blob:compare-${++urlSeq}`
      createdUrls.push(next)
      return next
    })
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const currentBody: ArtifactBody = {
      revision: v2View.revision!,
      origin: undefined,
      bytes: v2Bytes,
      representation: ArtifactRepresentation.SOURCE,
    }

    const { unmount } = render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={currentBody}
        versions={[v2View, v1View]}
        visible
      />
    ))

    await screen.findByTestId('artifact-compare-swipe')
    expect(screen.getByTestId('artifact-compare-delta')).toHaveTextContent('(1280×800 → 1280×840)')
    expect(screen.getByTestId('artifact-compare-divider')).toHaveAttribute('aria-valuenow', '50')

    fireEvent.keyDown(screen.getByTestId('artifact-compare-divider'), { key: 'ArrowRight' })
    expect(screen.getByTestId('artifact-compare-divider')).toHaveAttribute('aria-valuenow', '55')

    fireEvent.click(screen.getByRole('radio', { name: 'Overlay' }))
    expect(screen.getByTestId('artifact-compare-overlay')).toBeVisible()
    fireEvent.input(screen.getByTestId('artifact-compare-opacity'), {
      target: { value: '75' },
    })
    expect(screen.getByText('75%')).toBeVisible()

    fireEvent.click(screen.getByRole('radio', { name: 'Split' }))
    expect(screen.getByTestId('artifact-compare-split')).toBeVisible()

    expect(createObjectURL).toHaveBeenCalledTimes(2)
    unmount()
    for (const url of createdUrls)
      expect(revokeObjectURL).toHaveBeenCalledWith(url)
  })

  it('renders SVG comparisons via blob URLs without inline svg DOM elements', async () => {
    const svgV1 = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="100" height="50"></svg>')
    const svgV2 = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"></svg>')
    const v1View = makeView('rev-1', 1n, ArtifactKind.SVG, 'image/svg+xml', svgV1.length)
    const v2View = makeView('rev-2', 2n, ArtifactKind.SVG, 'image/svg+xml', svgV2.length)

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:svg-compare')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: svgV1,
      totalSize: BigInt(svgV1.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const currentBody: ArtifactBody = {
      revision: v2View.revision!,
      origin: undefined,
      bytes: svgV2,
      representation: ArtifactRepresentation.SOURCE,
    }

    const { container } = render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={currentBody}
        versions={[v2View, v1View]}
        visible
      />
    ))

    await waitFor(() => expect(screen.getByTestId('artifact-compare-swipe')).toBeVisible())
    const images = container.querySelectorAll('img[src="blob:svg-compare"]')
    expect(images.length).toBe(2)
  })

  it('restores comparison pan only after the larger SVG has loaded', async ({ onTestFinished }) => {
    const observer = globalThis.ResizeObserver
    installControllableResizeObserver()
    onTestFinished(() => {
      globalThis.ResizeObserver = observer
    })
    const bytes = new TextEncoder().encode('<svg/>')
    const first = makeView('small', 1n, ArtifactKind.SVG, 'image/svg+xml', bytes.length, 'sizes')
    const second = makeView('large', 2n, ArtifactKind.SVG, 'image/svg+xml', bytes.length, 'sizes')
    const family = artifactFamilyViewState('svg-worker', 'sizes')
    family.setState('compareZoom', 'actual')
    family.comparePan.point = { x: 500, y: 0 }
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: first,
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const body = {
      revision: second.revision!,
      origin: undefined,
      bytes,
      representation: ArtifactRepresentation.SOURCE,
    }
    render(() => <ArtifactRasterCompare workerId="svg-worker" body={body} versions={[second, first]} visible />)
    const small = await screen.findByRole('img', { name: 'v1 Settings' })
    const surface = small.closest<HTMLElement>('[data-panzoom-surface]')!
    const viewport = surface.closest<HTMLElement>('[tabindex="0"]')!
    stubBoundingRect(viewport, 640, 480)
    await triggerResizeObserverFor(viewport)
    for (const [image, width] of [
      [small, 120],
      [
        screen.getByRole('img', { name: 'v2 Settings' }),
        1024,
      ],
    ] as const) {
      Object.defineProperties(image, {
        naturalWidth: { value: width },
        naturalHeight: { value: 600 },
      })
      fireEvent.load(image)
      await flushAnimationFrames()
    }
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 500, y: 0 })
  })

  it.each(['load', 'error', 'hide'] as const)('waits for both SVG dimensions and releases readiness on %s', async (settle) => {
    const bytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"/>')
    const first = makeView('svg-first', 1n, ArtifactKind.SVG, 'image/svg+xml', bytes.length, 'compare-readiness')
    const second = makeView('svg-second', 2n, ArtifactKind.SVG, 'image/svg+xml', bytes.length, 'compare-readiness')
    const current: ArtifactBody = {
      revision: second.revision!,
      origin: undefined,
      bytes,
      representation: ArtifactRepresentation.SOURCE,
    }
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: first,
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const [visible, setVisible] = createSignal(true)
    let measurable!: () => boolean
    render(() => {
      const scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
      measurable = scope.measurable
      return <ArtifactRasterCompare workerId="svg-readiness" body={current} versions={[second, first]} visible={visible()} readiness={scope} />
    })
    const baseImage = await screen.findByRole<HTMLImageElement>('img', { name: 'v1 Settings' })
    const currentImage = screen.getByRole<HTMLImageElement>('img', { name: 'v2 Settings' })
    expect(measurable()).toBe(false)
    for (const image of [baseImage, currentImage]) {
      Object.defineProperties(image, {
        naturalWidth: { value: 120 },
        naturalHeight: { value: 60 },
      })
    }
    fireEvent.load(baseImage)
    expect(measurable()).toBe(false)
    if (settle === 'load') {
      fireEvent.load(currentImage)
      expect(screen.getByTestId('artifact-compare-delta')).toHaveTextContent('(120×60)')
    }
    else if (settle === 'error') {
      fireEvent.error(currentImage)
      expect(screen.getByRole('status')).toHaveTextContent('This revision cannot be displayed for comparison.')
    }
    else {
      setVisible(false)
    }
    expect(measurable()).toBe(true)
  })

  it('shows a status message without rendering a compare viewport when loading the base revision fails', async () => {
    const v1View = makeView('rev-err-1', 1n, ArtifactKind.IMAGE, 'image/png', 24, 'shot-err')
    const v2Bytes = pngWithSize(1280, 840)
    const v2View = makeView('rev-err-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-err')

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:current-only')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('storage offline'))

    const currentBody: ArtifactBody = {
      revision: v2View.revision!,
      origin: undefined,
      bytes: v2Bytes,
      representation: ArtifactRepresentation.SOURCE,
    }

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={currentBody}
        versions={[v2View, v1View]}
        visible
      />
    ))

    expect(await screen.findByText('Could not load the base revision for comparison.')).toBeVisible()
    expect(screen.queryByTestId('artifact-compare-swipe')).toBeNull()
    expect(screen.queryByTestId('artifact-compare-overlay')).toBeNull()
    expect(screen.queryByTestId('artifact-compare-split')).toBeNull()
  })

  it('keeps a paged base and its compare controls through history changes, hiding, and revision switches', async ({ onTestFinished }) => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    onTestFinished(() => {
      globalThis.ResizeObserver = originalObserver
    })
    const bytes = pngWithSize(1024, 768)
    const make = (n: number) => makeView(String(n), BigInt(n), ArtifactKind.IMAGE, 'image/png', bytes.length, 'paged-base', `Revision ${n}`)
    const views = [
      make(1),
      make(2),
      make(3),
      make(4),
    ] as const
    const [first, second, third, fourth] = views
    const [versions, setVersions] = createSignal([third, second])
    const [revision, setRevision] = createSignal(third.revision!)
    const [visible, setVisible] = createSignal(true)
    const getArtifact = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, req) => create(GetArtifactResponseSchema, {
      view: views.find(item => item.revision?.ref?.revisionId === req.address?.ref?.revisionId)!,
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const { container } = render(() => (
      <ArtifactRasterCompare
        workerId="paged-base-worker"
        body={{
          revision: revision(),
          origin: undefined,
          bytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={versions()}
        visible={visible()}
      />
    ))

    await screen.findByRole('img', { name: 'v2 Revision 2' })
    const trigger = screen.getByTestId('artifact-compare-base-select')
    expect(trigger.tagName).toBe('BUTTON')
    expect(container.querySelector('select')).toBeNull()
    expect(trigger).toHaveTextContent('v2 · Revision 2')
    setVersions([third, second, first])
    fireEvent.click(trigger)
    expect(screen.getByRole('menuitemradio', { name: 'v2 · Revision 2' })).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'v1 · Revision 1' }))
    const measure = async (alt: string) => {
      const image = await screen.findByRole('img', { name: alt })
      const surface = image.closest<HTMLElement>('[data-panzoom-surface]')!
      const viewport = surface.closest<HTMLElement>('[tabindex="0"]')!
      stubBoundingRect(viewport, 640, 480)
      await triggerResizeObserverFor(viewport)
      await flushAnimationFrames()
      return { image, surface, viewport }
    }
    const initial = await measure('v1 Revision 1')
    fireEvent.click(screen.getByRole('button', { name: 'Actual size (100%)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom in' }))
    fireEvent.wheel(initial.viewport, { deltaX: 40, deltaY: 20 })
    await flushAnimationFrames()
    const beforeDivider = parseTransform(initial.surface)
    const divider = screen.getByTestId('artifact-compare-divider')
    divider.focus()
    fireEvent.keyDown(divider, { key: 'ArrowRight' })
    await flushAnimationFrames()
    expect(divider).toHaveAttribute('aria-valuenow', '55')
    expect(parseTransform(initial.surface)).toEqual(beforeDivider)
    initial.viewport.focus()
    fireEvent.keyDown(initial.viewport, { key: 'ArrowRight' })
    await flushAnimationFrames()
    const transform = parseTransform(initial.surface)
    expect(transform.x).toBeLessThan(beforeDivider.x)
    expect(transform.scale).toBe(1.25)
    expect(transform.x).not.toBe(0)
    expect(transform.y).not.toBe(0)
    const initialUrl = initial.image.getAttribute('src')

    setVersions([fourth, third, second, first])
    expect(trigger).toHaveTextContent('v1 · Revision 1')
    expect(screen.getByRole('img', { name: 'v1 Revision 1' })).toBe(initial.image)
    expect(initial.image).toHaveAttribute('src', initialUrl)
    expect(getArtifact).toHaveBeenCalledTimes(2)

    fireEvent.click(screen.getByRole('radio', { name: 'Overlay' }))
    fireEvent.input(screen.getByRole('slider', { name: 'Overlay opacity' }), {
      target: { value: '70' },
    })
    setVisible(false)
    expect(screen.queryByRole('img')).toBeNull()
    setVisible(true)
    const restored = await measure('v1 Revision 1')
    expect(restored.image).not.toBe(initial.image)
    expect(parseTransform(restored.surface)).toEqual(transform)
    expect(screen.getByRole('radio', { name: 'Overlay' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('slider', { name: 'Overlay opacity' })).toHaveValue('70')

    setRevision(fourth.revision!)
    expect(await screen.findByRole('img', { name: 'v4 Revision 4' })).toBeVisible()
    expect(trigger).toHaveTextContent('v1 · Revision 1')
    expect(parseTransform(restored.surface)).toEqual(transform)
    fireEvent.click(screen.getByRole('radio', { name: 'Swipe' }))
    expect(screen.getByTestId('artifact-compare-divider')).toHaveAttribute('aria-valuenow', '55')

    setRevision(first.revision!)
    expect(await screen.findByRole('img', { name: 'v4 Revision 4' })).toBeVisible()
    expect(trigger).toHaveTextContent('v4 · Revision 4')
    expect(getArtifact.mock.calls.map(([, req]) => req.address?.ref?.revisionId)).toEqual(['2', '1', '4'])
  })

  it('shows a status message when a raster revision is corrupt or over the dimension limit', async () => {
    const corruptBytes = new TextEncoder().encode('not-a-valid-png')
    const validBytes = pngWithSize(1280, 840)
    const v1View = makeView('rev-bad-1', 1n, ArtifactKind.IMAGE, 'image/png', corruptBytes.length, 'shot-corrupt')
    const v2View = makeView('rev-bad-2', 2n, ArtifactKind.IMAGE, 'image/png', validBytes.length, 'shot-corrupt')

    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:valid-only')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: corruptBytes,
      totalSize: BigInt(corruptBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const currentBody: ArtifactBody = {
      revision: v2View.revision!,
      origin: undefined,
      bytes: validBytes,
      representation: ArtifactRepresentation.SOURCE,
    }

    const first = render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={currentBody}
        versions={[v2View, v1View]}
        visible
      />
    ))

    expect(await screen.findByText('This revision cannot be displayed for comparison.')).toHaveAttribute('role', 'status')
    expect(screen.queryByTestId('artifact-compare-swipe')).toBeNull()
    expect(createUrl).toHaveBeenCalledTimes(1)
    first.unmount()

    // Over-limit current revision (> 8192 px) also displays the fallback status without creating a URL for it.
    createUrl.mockClear()
    const oversizedBytes = pngWithSize(8193, 1)
    const v1OkView = makeView('rev-over-1', 1n, ArtifactKind.IMAGE, 'image/png', validBytes.length, 'shot-over')
    const v2OverView = makeView('rev-over-2', 2n, ArtifactKind.IMAGE, 'image/png', oversizedBytes.length, 'shot-over')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1OkView,
      chunk: validBytes,
      totalSize: BigInt(validBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2OverView.revision!,
          origin: undefined,
          bytes: oversizedBytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2OverView, v1OkView]}
        visible
      />
    ))

    expect(await screen.findByText('This revision cannot be displayed for comparison.')).toHaveAttribute('role', 'status')
    expect(screen.queryByTestId('artifact-compare-swipe')).toBeNull()
    expect(createUrl).toHaveBeenCalledTimes(1)
  })

  it('plays both revisions only on request and resets when the base or visibility changes', async () => {
    const bytes = animatedPng(121)
    const views = ['current', 'previous', 'oldest'].map((id, i) => makeView(id, BigInt(3 - i), ArtifactKind.IMAGE, 'image/png', bytes.length, 'animation', id))
    const body: ArtifactBody = {
      revision: views[0]!.revision!,
      origin: undefined,
      bytes,
      representation: ArtifactRepresentation.SOURCE,
    }
    const [visible, setVisible] = createSignal(true)
    const [versions, setVersions] = createSignal(views)
    const createUrl = vi.spyOn(URL, 'createObjectURL')
    const revoke = vi.spyOn(URL, 'revokeObjectURL')
    stubRasterPoster()
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_worker, req) => create(GetArtifactResponseSchema, {
      view: views.find(v => v.revision?.ref?.revisionId === req.address?.ref?.revisionId)!,
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    render(() => <ArtifactRasterCompare workerId="w" body={body} versions={versions()} visible={visible()} />)
    const play = () => screen.getByRole('button', { name: 'Play' })
    const rawUrls = () => createUrl.mock.calls.flatMap(([blob], i) => blob instanceof Blob && blob.size === bytes.length
      ? [createUrl.mock.results[i]!.value]
      : [])
    await screen.findByTestId('artifact-compare-swipe')
    expect(rawUrls()).toHaveLength(0)
    fireEvent.click(play())
    expect(rawUrls()).toHaveLength(2)
    const playingImages = screen.getAllByRole('img')
    const playingUrls = playingImages.map(image => image.getAttribute('src'))
    const latest = makeView('latest', 4n, ArtifactKind.IMAGE, 'image/png', bytes.length, 'animation', 'Latest')
    setVersions([latest, ...views])
    expect(screen.getByRole('button', { name: 'Pause' })).toBeEnabled()
    expect(screen.getAllByRole('img')).toEqual(playingImages)
    expect(playingImages.map(image => image.getAttribute('src'))).toEqual(playingUrls)
    expect(rawUrls()).toHaveLength(2)
    fireEvent.click(screen.getByRole('button', { name: 'Pause' }))
    await screen.findByTestId('artifact-compare-swipe')
    for (const url of rawUrls())
      expect(revoke).toHaveBeenCalledWith(url)
    fireEvent.click(play())
    fireEvent.click(screen.getByTestId('artifact-compare-base-select'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'v1 · oldest' }))
    await screen.findByRole('img', { name: 'v1 oldest' })
    expect(play()).toBeEnabled()
    expect(rawUrls()).toHaveLength(4)
    fireEvent.click(play())
    setVisible(false)
    expect(screen.queryByRole('img')).toBeNull()
    setVisible(true)
    await screen.findByTestId('artifact-compare-swipe')
    expect(play()).toBeEnabled()
    expect(rawUrls()).toHaveLength(6)
  })

  it('draws a static poster instead of raw bytes for an inconsistent APNG frame count', async () => {
    const inconsistentApng = animatedPng(2, 100_000)
    const staticBytes = pngWithSize(2, 1)
    const v1View = makeView('rev-anim-1', 1n, ArtifactKind.IMAGE, 'image/png', inconsistentApng.length, 'shot-anim')
    const v2View = makeView('rev-anim-2', 2n, ArtifactKind.IMAGE, 'image/png', staticBytes.length, 'shot-anim')

    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:poster-compare')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const { bitmaps } = stubRasterPoster()
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: inconsistentApng,
      totalSize: BigInt(inconsistentApng.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: staticBytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible
      />
    ))

    await screen.findByTestId('artifact-compare-swipe')
    expect(screen.getByRole('status')).toHaveTextContent('Animation data is invalid or incomplete.')
    // Raw animated bytes must never be turned into an object URL; only the static v2 and 1-byte poster may be.
    const sizes = createUrl.mock.calls.map(([blob]) => blob instanceof Blob
      ? blob.size
      : undefined)
    expect(sizes).not.toContain(inconsistentApng.length)
    expect(sizes).toContain(1)
    expect(bitmaps).toHaveLength(1)
    expect(bitmaps[0]!.close).toHaveBeenCalledOnce()
  })

  it('reports invalid frames without rendering raw animated bytes when poster decoding is unavailable', async () => {
    const inconsistentApng = animatedPng(2, 100_000)
    const staticBytes = pngWithSize(2, 1)
    const v1View = makeView('rev-anim-fail-1', 1n, ArtifactKind.IMAGE, 'image/png', inconsistentApng.length, 'shot-anim-fail')
    const v2View = makeView('rev-anim-fail-2', 2n, ArtifactKind.IMAGE, 'image/png', staticBytes.length, 'shot-anim-fail')

    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:static-only')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.stubGlobal('createImageBitmap', undefined)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: inconsistentApng,
      totalSize: BigInt(inconsistentApng.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: staticBytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible
      />
    ))

    expect(await screen.findByText('Animation data is invalid or incomplete.')).toHaveAttribute('role', 'status')
    expect(screen.queryByTestId('artifact-compare-swipe')).toBeNull()
    const sizes = createUrl.mock.calls.map(([blob]) => blob instanceof Blob
      ? blob.size
      : undefined)
    expect(sizes).not.toContain(inconsistentApng.length)
  })

  it('ignores pointermove drags that did not start on the swipe divider and caches frame rect during drags', async () => {
    const v1Bytes = pngWithSize(800, 600)
    const v2Bytes = pngWithSize(800, 600)
    const v1View = makeView('rev-drag-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length, 'shot-drag')
    const v2View = makeView('rev-drag-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-drag')

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:drag-compare')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: v2Bytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible
      />
    ))

    const frame = await screen.findByTestId('artifact-compare-swipe')
    const divider = screen.getByTestId('artifact-compare-divider')
    const rectSpy = vi.spyOn(frame, 'getBoundingClientRect').mockReturnValue({
      left: 0,
      top: 0,
      right: 200,
      bottom: 100,
      width: 200,
      height: 100,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })

    // Passing over the divider while dragging from outside (buttons === 1, no pointerdown on divider)
    // must neither move the split nor swallow propagation.
    const parentMove = vi.fn()
    frame.addEventListener('pointermove', parentMove)
    fireEvent(divider, new MouseEvent('pointermove', { bubbles: true, buttons: 1, clientX: 20 }))
    expect(divider).toHaveAttribute('aria-valuenow', '50')
    expect(parentMove).toHaveBeenCalledOnce()

    // Starting a drag on the divider caches frame rect on pointerdown and updates split on pointermove.
    rectSpy.mockClear()
    fireEvent(divider, new MouseEvent('pointerdown', { bubbles: true, buttons: 1, clientX: 50 }))
    fireEvent(divider, new MouseEvent('pointermove', { bubbles: true, buttons: 1, clientX: 150 }))
    fireEvent(divider, new MouseEvent('pointermove', { bubbles: true, buttons: 1, clientX: 180 }))
    expect(divider).toHaveAttribute('aria-valuenow', '90')
    expect(rectSpy).toHaveBeenCalledTimes(1)
  })

  it('ignores stale SVG load events and avoids overwriting inspected raster dimensions on load', async () => {
    const v1Bytes = pngWithSize(800, 600)
    const v2Bytes = pngWithSize(1024, 768)
    const v1View = makeView('rev-dim-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length, 'shot-dim')
    const v2View = makeView('rev-dim-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-dim')

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:raster-dim')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const { container, unmount } = render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: v2Bytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible
      />
    ))

    await screen.findByTestId('artifact-compare-swipe')
    const rasterImg = container.querySelector('img')!
    Object.defineProperty(rasterImg, 'naturalWidth', { value: 999, configurable: true })
    Object.defineProperty(rasterImg, 'naturalHeight', { value: 999, configurable: true })
    fireEvent.load(rasterImg)
    expect(screen.getByTestId('artifact-compare-delta')).toHaveTextContent('(800×600 → 1024×768)')
    unmount()

    // SVG load whose src no longer matches the current blob URL must be ignored.
    const svgV1 = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"></svg>')
    const svgV2 = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"></svg>')
    const svg1View = makeView('rev-svg-1', 1n, ArtifactKind.SVG, 'image/svg+xml', svgV1.length, 'shot-svg-stale')
    const svg2View = makeView('rev-svg-2', 2n, ArtifactKind.SVG, 'image/svg+xml', svgV2.length, 'shot-svg-stale')
    let seq = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:svg-stale-${++seq}`)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: svg1View,
      chunk: svgV1,
      totalSize: BigInt(svgV1.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const svgRender = render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: svg2View.revision!,
          origin: undefined,
          bytes: svgV2,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[svg2View, svg1View]}
        visible
      />
    ))
    await screen.findByTestId('artifact-compare-swipe')
    const svgImgs = svgRender.container.querySelectorAll('img')
    Object.defineProperty(svgImgs[0]!, 'naturalWidth', { value: 120, configurable: true })
    Object.defineProperty(svgImgs[0]!, 'naturalHeight', { value: 60, configurable: true })
    fireEvent.load(svgImgs[0]!)
    Object.defineProperty(svgImgs[1]!, 'naturalWidth', { value: 100, configurable: true })
    Object.defineProperty(svgImgs[1]!, 'naturalHeight', { value: 50, configurable: true })
    fireEvent.load(svgImgs[1]!)
    expect(screen.getByTestId('artifact-compare-delta')).toHaveTextContent('(100×50 → 120×60)')

    // Simulate a stale load event carrying an old src URL.
    const staleImg = svgImgs[1]!
    staleImg.setAttribute('src', 'blob:old-rev')
    Object.defineProperty(staleImg, 'naturalWidth', { value: 333, configurable: true })
    Object.defineProperty(staleImg, 'naturalHeight', { value: 222, configurable: true })
    fireEvent.load(staleImg)
    expect(screen.getByTestId('artifact-compare-delta')).toHaveTextContent('(100×50 → 120×60)')
  })

  it('defers currentVisual object URL allocation while hidden', () => {
    const v1Bytes = pngWithSize(800, 600)
    const v2Bytes = pngWithSize(800, 600)
    const v1View = makeView('rev-hid-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length, 'shot-hid')
    const v2View = makeView('rev-hid-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-hid')

    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:hidden-check')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: v2Bytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible={false}
      />
    ))

    expect(createUrl).not.toHaveBeenCalled()
  })

  it('requests the base revision with preview representation', async () => {
    const v1Bytes = pngWithSize(640, 480)
    const v2Bytes = pngWithSize(640, 480)
    const v1View = makeView('rev-prev-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length, 'shot-prev')
    const v2View = makeView('rev-prev-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-prev')

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:preview-rep')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const getArtifact = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: v2Bytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible
      />
    ))

    await screen.findByTestId('artifact-compare-swipe')
    expect(getArtifact).toHaveBeenCalledWith(
      'w-1',
      expect.objectContaining({
        representation: ArtifactRepresentation.PREVIEW,
      }),
      expect.anything(),
    )
  })

  it('keeps a valid animation on its poster when reduced motion is active', async () => {
    const playableApng = animatedPng(2)
    const staticBytes = pngWithSize(2, 1)
    const v1View = makeView('rev-rm-1', 1n, ArtifactKind.IMAGE, 'image/png', playableApng.length, 'shot-rm')
    const v2View = makeView('rev-rm-2', 2n, ArtifactKind.IMAGE, 'image/png', staticBytes.length, 'shot-rm')

    const mediaQuery = new class extends EventTarget {
      matches = true
    }()
    vi.stubGlobal('matchMedia', () => mediaQuery)

    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:reduced-poster')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const { bitmaps } = stubRasterPoster()
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: playableApng,
      totalSize: BigInt(playableApng.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactRasterCompare
        workerId="w-1"
        body={{
          revision: v2View.revision!,
          origin: undefined,
          bytes: staticBytes,
          representation: ArtifactRepresentation.SOURCE,
        }}
        versions={[v2View, v1View]}
        visible
      />
    ))

    await screen.findByTestId('artifact-compare-swipe')
    expect(screen.getByRole('button', { name: 'Play' })).toBeDisabled()
    expect(screen.queryByText('Animation data is invalid or incomplete.')).toBeNull()
    const sizes = createUrl.mock.calls.map(([blob]) => blob instanceof Blob
      ? blob.size
      : undefined)
    expect(sizes).not.toContain(playableApng.length)
    expect(sizes).toContain(1)
    expect(bitmaps).toHaveLength(1)
    expect(bitmaps[0]!.close).toHaveBeenCalledOnce()
    mediaQuery.matches = false
    mediaQuery.dispatchEvent(new Event('change'))
    const play = screen.getByRole('button', { name: 'Play' })
    expect(play).toBeEnabled()
    expect(createUrl).toHaveBeenCalledTimes(2)
    fireEvent.click(play)
    expect(createUrl).toHaveBeenCalledTimes(3)
    expect(createUrl.mock.lastCall?.[0]).toHaveProperty('size', playableApng.length)
    mediaQuery.matches = true
    mediaQuery.dispatchEvent(new Event('change'))
    expect(await screen.findByRole('button', { name: 'Play' })).toBeDisabled()
    expect(createUrl.mock.lastCall?.[0]).toHaveProperty('size', 1)
  })

  it('revokes object URLs when the document becomes hidden and restores them when visible again', async () => {
    const v1Bytes = pngWithSize(640, 480)
    const v2Bytes = pngWithSize(640, 480)
    const v1View = makeView('rev-docvis-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length, 'shot-docvis')
    const v2View = makeView('rev-docvis-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-docvis')

    let seq = 0
    const createdUrls: string[] = []
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => {
      const next = `blob:docvis-${++seq}`
      createdUrls.push(next)
      return next
    })
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const setVisibility = (value: DocumentVisibilityState) => {
      Object.defineProperty(document, 'visibilityState', { value, configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
    }

    try {
      setVisibility('visible')
      render(() => (
        <ArtifactRasterCompare
          workerId="w-1"
          body={{
            revision: v2View.revision!,
            origin: undefined,
            bytes: v2Bytes,
            representation: ArtifactRepresentation.SOURCE,
          }}
          versions={[v2View, v1View]}
          visible
        />
      ))

      await screen.findByTestId('artifact-compare-swipe')
      expect(createdUrls).toHaveLength(2)

      setVisibility('hidden')
      await waitFor(() => {
        for (const url of createdUrls)
          expect(revokeUrl).toHaveBeenCalledWith(url)
      })
      expect(screen.queryByTestId('artifact-compare-swipe')).toBeNull()

      setVisibility('visible')
      await screen.findByTestId('artifact-compare-swipe')
      expect(createdUrls.length).toBeGreaterThan(2)
    }
    finally {
      setVisibility('visible')
    }
  })

  it('caps zoom tighter for stacked dual-layer swipe/overlay modes than for a single image on high-DPI displays', async () => {
    const originalDpr = window.devicePixelRatio
    Object.defineProperty(window, 'devicePixelRatio', { value: 3, configurable: true })
    const v1Bytes = pngWithSize(2000, 1500)
    const v2Bytes = pngWithSize(2000, 1500)
    const v1View = makeView('rev-cap-1', 1n, ArtifactKind.IMAGE, 'image/png', v1Bytes.length, 'shot-cap')
    const v2View = makeView('rev-cap-2', 2n, ArtifactKind.IMAGE, 'image/png', v2Bytes.length, 'shot-cap')

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:cap-compare')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: v1View,
      chunk: v1Bytes,
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    try {
      render(() => (
        <ArtifactRasterCompare
          workerId="w-1"
          body={{
            revision: v2View.revision!,
            origin: undefined,
            bytes: v2Bytes,
            representation: ArtifactRepresentation.SOURCE,
          }}
          versions={[v2View, v1View]}
          visible
        />
      ))

      await screen.findByTestId('artifact-compare-swipe')
      // Click "Actual size (100%)" — for 2 stacked 2000x1500 layers at 3x DPR,
      // the dual-layer max is sqrt(25e6 / 2 / 2000 / 1500) / 3 ≈ 0.680 (68%),
      // whereas a single layer would allow 96%.
      fireEvent.click(screen.getByRole('button', { name: 'Actual size (100%)' }))
      expect(screen.getByTestId('panzoom-label')).toHaveTextContent('68%')
    }
    finally {
      Object.defineProperty(window, 'devicePixelRatio', { value: originalDpr, configurable: true })
    }
  })
})
