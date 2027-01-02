// @vitest-environment jsdom
import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserFrameDelivery } from './browserStream'
import type { BrowserViewportGeometry, BrowserViewportProps } from './BrowserViewport'
import type { BrowserInputEvent, BrowserMediaFrame } from '~/generated/proto/leapmux/v1/browser_pb'
import type { MediaDecoderFeedback, MediaStreamDecoder } from '~/lib/media/offscreenDecoderHost'
import type { BrowserFrameInfo } from '~/stores/browser.store'
import type { StubCanvasContext, StubImageBitmap } from '~/test-support/browserCanvas'
import type { FakeMediaRuntimeOptions, OffscreenDecoderFixture } from '~/test-support/mediaMocks'
import { create, toBinary } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, mergeProps } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BrowserKeyAction, BrowserMediaFrameSchema, BrowserMouseAction } from '~/generated/proto/leapmux/v1/browser_pb'
import { MediaCodec, MediaPacketSchema } from '~/generated/proto/leapmux/v1/media_pb'
import * as platform from '~/lib/shortcuts/platform'
import { browserFrameSeq } from '~/stores/browser.store'
import { deferred, flush, settle } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { ANNEX_B_START_CODE, inProcessDecoderClientModule, installOffscreenDecoder } from '~/test-support/mediaMocks'
import { CDP_MODIFIER } from './browserInputEvents'
import { BrowserViewport } from './BrowserViewport'

vi.mock('~/lib/media/mediaDecoderClient', async importOriginal => inProcessDecoderClientModule(await importOriginal()))

/** The bitmaps that `createImageBitmap` handed out, so a test can see each one closed. */
let bitmaps: StubImageBitmap[]
let context: StubCanvasContext

beforeEach(() => {
  ;({ bitmaps, context } = installBrowserCanvasStubs())
  // A 640x800 pane at the top-left corner of the screen.
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    x: 0,
    y: 0,
    left: 0,
    top: 0,
    right: 640,
    bottom: 800,
    width: 640,
    height: 800,
    toJSON: () => ({}),
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

/** A 1280x800 page frame: drawn at 640x400, from y=200, in the 640x800 pane. */
function frame(seq: bigint, overrides: MessageInitShape<typeof BrowserMediaFrameSchema> = {}): BrowserMediaFrame {
  return create(BrowserMediaFrameSchema, {
    pageId: 'p1',
    packet: create(MediaPacketSchema, {
      packet: {
        case: 'video',
        value: {
          seq,
          codec: MediaCodec.JPEG,
          keyframe: true,
          data: new Uint8Array([0xFF, 0xD8, 0xFF]),
        },
      },
    }),
    deviceWidth: 1280,
    deviceHeight: 800,
    pageScaleFactor: 1,
    ...overrides,
  })
}

const activeAttempt = () => true
function deliver(frame: BrowserMediaFrame, attemptId = 1): BrowserFrameDelivery {
  return {
    frame,
    seq: browserFrameSeq(frame),
    attemptId,
    isCurrent: activeAttempt,
    acknowledge: vi.fn(),
  }
}

const testPage = { pageId: 'p1', url: 'https://example.com/' }

function renderViewport(overrides: Partial<BrowserViewportProps> = {}) {
  let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
  const inputs: BrowserInputEvent[] = []
  const defaults: BrowserViewportProps = {
    active: true,
    previewKey: 'test-preview',
    streamPaused: false,
    fitToPane: false,
    inputEnabled: true,
    picking: false,
    frameRef: (fn) => {
      draw = fn
    },
    onFrameDone: vi.fn<(frame: BrowserFrameInfo, painted: boolean) => void>(),
    onViewSize: vi.fn(),
    onInput: event => inputs.push(event),
    page: testPage,
    textInputAt: vi.fn().mockResolvedValue(false),
    onPressWhileLocked: vi.fn(),
    onCopy: vi.fn(),
  }
  const props = mergeProps(defaults, overrides)
  const result = render(() => <BrowserViewport {...props} />)
  const viewport = screen.getByTestId('browser-viewport')
  return {
    props,
    inputs,
    viewport,
    result,
    draw: (f: BrowserMediaFrame) => {
      if (!draw)
        throw new Error('the viewport took no draw function')
      draw(deliver(f))
    },
  }
}

/**
 * A ResizeObserver that the test fires by hand. `createRafResizeObserver`
 * runs its callback in the next animation frame, which the test setup runs
 * at once.
 */
class FakeResizeObserver {
  static instances: FakeResizeObserver[] = []
  readonly callback: ResizeObserverCallback
  target: Element | undefined
  disconnected = false

  constructor(callback: ResizeObserverCallback) {
    this.callback = callback
    FakeResizeObserver.instances.push(this)
  }

  observe(target: Element) {
    this.target = target
  }

  unobserve() {}

  disconnect() {
    this.disconnected = true
  }

  fire() {
    this.callback([
      { target: this.target } as ResizeObserverEntry,
    ], this as unknown as ResizeObserver)
  }
}

/** Make the pane's bounding box `width` x `height` at (`left`, `top`) from now on. */
function paneAt(width: number, height: number, left = 0, top = 0) {
  vi.mocked(HTMLElement.prototype.getBoundingClientRect).mockReturnValue({
    x: left,
    y: top,
    left,
    top,
    right: left + width,
    bottom: top + height,
    width,
    height,
    toJSON: () => ({}),
  })
}

function mouseEvents(inputs: BrowserInputEvent[]) {
  return inputs.flatMap(event => event.event.case === 'mouse'
    ? [event.event.value]
    : [])
}

describe('BrowserViewport', () => {
  describe('with a decoder worker', () => {
    let decoder: OffscreenDecoderFixture | undefined
    const ports: MessagePort[] = []

    afterEach(() => {
      for (const port of ports.splice(0))
        port.close()
      decoder?.restore()
      decoder = undefined
    })

    function renderOffscreen(options: FakeMediaRuntimeOptions = {}, overrides: Partial<BrowserViewportProps> = {}) {
      const fixture = installOffscreenDecoder(options)
      decoder = fixture
      let handOver: ((delivery: BrowserFrameDelivery) => void) | undefined
      let streamDecoder: MediaStreamDecoder | undefined
      const onMediaFeedback = vi.fn<(feedback: MediaDecoderFeedback) => void>()
      const onDecoderRestart = vi.fn()
      const rendered = renderViewport(mergeProps({
        frameRef: (fn: typeof handOver) => { handOver = fn },
        mediaDecoderRef: (fn: MediaStreamDecoder | undefined) => { streamDecoder = fn },
        onMediaFeedback,
        onDecoderRestart,
      }, overrides))
      /** The media port of a stream, whose first half the session worker holds. */
      const openStream = (attemptId: number) => {
        const port = streamDecoder?.openPort(attemptId)
        if (port === undefined)
          throw new Error('the viewport gave no media port')
        ports.push(port)
        return port
      }
      const video = (seq: bigint, fields: { codec?: MediaCodec, keyframe?: boolean, width?: number, height?: number } = {}) => ({
        seq,
        codec: fields.codec ?? MediaCodec.JPEG,
        keyframe: fields.keyframe ?? true,
        encodedWidth: fields.width ?? 1280,
        encodedHeight: fields.height ?? 800,
      })
      /** The image goes to the worker over the media port. */
      const postImage = (port: MessagePort, attemptId: number, ...frame: Parameters<typeof video>) => {
        const packet = create(MediaPacketSchema, {
          packet: { case: 'video', value: { ...video(...frame), data: Uint8Array.of(...ANNEX_B_START_CODE, 0x65) } },
        })
        port.postMessage({ type: 'packet', streamEpoch: attemptId, packetBytes: toBinary(MediaPacketSchema, packet) })
      }
      /** The rest of the frame goes to the page over the stream. */
      const postMetadata = (attemptId: number, overrides: MessageInitShape<typeof BrowserMediaFrameSchema>, ...fields: Parameters<typeof video>) => {
        const delivery = deliver(frame(fields[0], {
          packet: create(MediaPacketSchema, { packet: { case: 'video', value: video(...fields) } }),
          ...overrides,
        }), attemptId)
        handOver!(delivery)
        return delivery
      }
      return {
        ...rendered,
        ...fixture,
        canvasElement: () => rendered.viewport.querySelector('canvas')!,
        decoder: () => streamDecoder!,
        openStream,
        postImage,
        postMetadata,
        onMediaFeedback,
        onDecoderRestart,
      }
    }

    const press = (viewport: HTMLElement) =>
      fireEvent.pointerDown(viewport, { pointerId: 1, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })

    it('acknowledges a frame when the worker takes it, and not when its metadata arrives', async () => {
      const { media, openStream, postImage, postMetadata, onMediaFeedback, canvases } = renderOffscreen({ deferBitmaps: true })
      const port = openStream(1)
      const delivery = postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(media.imageDecodes).toBe(1))
      expect(delivery.acknowledge).not.toHaveBeenCalled()
      expect(onMediaFeedback).not.toHaveBeenCalled()

      media.flushPendingBitmaps()
      await vi.waitFor(() => expect(onMediaFeedback).toHaveBeenCalledExactlyOnceWith({
        streamEpoch: 1,
        lastDecodedSeq: 1n,
        decodeQueueDepth: 0,
        requestKeyframe: false,
      }))
      expect(delivery.acknowledge).not.toHaveBeenCalled()
      expect(canvases[0]!.ctx.drawCalls).toHaveLength(1)
      media.assertAllClosed()
    })

    it('recovers from a decoding failure on the open stream, and gives up a codec that fails again', async () => {
      const { decoder: streamDecoder, openStream, postImage, onMediaFeedback, onDecoderRestart } = renderOffscreen({
        failsCodec: codec => codec.startsWith('avc1'),
      })
      const port = openStream(1)
      const requests = () => onMediaFeedback.mock.calls.filter(([feedback]) => feedback.requestKeyframe)
      postImage(port, 1, 1n, { codec: MediaCodec.H264 })
      postImage(port, 1, 2n, { codec: MediaCodec.H264, keyframe: false })
      await vi.waitFor(() => expect(requests()).toHaveLength(1))
      expect(streamDecoder().acceptsCodec(MediaCodec.H264)).toBe(true)

      postImage(port, 1, 3n, { codec: MediaCodec.H264 })
      await vi.waitFor(() => expect(requests()).toHaveLength(2))
      expect(streamDecoder().acceptsCodec(MediaCodec.H264)).toBe(false)
      expect(onDecoderRestart).not.toHaveBeenCalled()
    })

    it('states a frame and unlocks the input only when the worker drew it', async () => {
      const [streamPaused, setStreamPaused] = createSignal(false)
      const { media, viewport, inputs, props, openStream, postImage, postMetadata } = renderOffscreen({ deferBitmaps: true }, {
        get streamPaused() {
          return streamPaused()
        },
      })
      const port = openStream(1)
      postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(media.imageDecodes).toBe(1))
      media.flushPendingBitmaps()
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))

      setStreamPaused(true)
      setStreamPaused(false)
      postMetadata(1, {}, 2n)
      postImage(port, 1, 2n)
      await vi.waitFor(() => expect(media.imageDecodes).toBe(2))
      press(viewport)
      expect(inputs).toEqual([])
      expect(viewport).toHaveAttribute('data-frame-seq', '1')

      media.flushPendingBitmaps()
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '2'))
      press(viewport)
      expect(mouseEvents(inputs)).toHaveLength(1)
      expect(vi.mocked(props.onFrameDone!).mock.calls.map(([info, painted]) => [info.seq, painted])).toEqual([[1n, true], [2n, true]])
    })

    it('keeps the input locked for a frame that was on its way before the pause', async () => {
      const [streamPaused, setStreamPaused] = createSignal(false)
      const { media, viewport, inputs, openStream, postImage, postMetadata } = renderOffscreen({ deferBitmaps: true }, {
        get streamPaused() {
          return streamPaused()
        },
      })
      const port = openStream(1)
      postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(media.imageDecodes).toBe(1))
      setStreamPaused(true)
      setStreamPaused(false)
      media.flushPendingBitmaps()
      // The canvas shows the frame, so its place and its number must match.
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      press(viewport)
      expect(inputs).toEqual([])
    })

    it('maps the input with the frame on the canvas while a decoder holds newer ones', async () => {
      const { viewport, inputs, openStream, postImage, postMetadata } = renderOffscreen({ heldOutputs: 1 })
      const port = openStream(1)
      for (const [seq, scrollOffsetX] of [[1n, 0], [2n, 500]] as const) {
        postMetadata(1, { scrollOffsetX, offsetTop: Number(seq) * 10 }, seq, { codec: MediaCodec.H264, keyframe: seq === 1n })
        postImage(port, 1, seq, { codec: MediaCodec.H264, keyframe: seq === 1n })
      }
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      await settle()
      press(viewport)
      const held = mouseEvents(inputs).at(-1)!

      postMetadata(1, { offsetTop: 30 }, 3n, { codec: MediaCodec.H264, keyframe: false })
      postImage(port, 1, 3n, { codec: MediaCodec.H264, keyframe: false })
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '2'))
      press(viewport)
      // The page is 10 px lower in frame 2, so the same place is a higher point.
      expect(mouseEvents(inputs).at(-1)!.y).toBe(held.y - 10)
    })

    it('states a frame that the worker drew before its metadata arrived', async () => {
      const { viewport, openStream, postImage, postMetadata, onMediaFeedback } = renderOffscreen()
      const port = openStream(1)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(onMediaFeedback).toHaveBeenCalled())
      expect(viewport).not.toHaveAttribute('data-frame-seq')
      postMetadata(1, {}, 1n)
      expect(viewport).toHaveAttribute('data-frame-seq', '1')
      expect(viewport).toHaveAttribute('data-frame-aspect', '1.6')
    })

    it('reports a frame that a newer one replaced as not painted', async () => {
      const { media, viewport, props, openStream, postImage, postMetadata } = renderOffscreen({ deferBitmaps: true })
      const port = openStream(1)
      for (const seq of [1n, 2n, 3n]) {
        postMetadata(1, {}, seq)
        postImage(port, 1, seq)
      }
      await vi.waitFor(() => expect(media.imageDecodes).toBe(1))
      media.flushPendingBitmaps()
      await vi.waitFor(() => expect(media.imageDecodes).toBe(2))
      media.flushPendingBitmaps()
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '3'))
      expect(vi.mocked(props.onFrameDone!).mock.calls.map(([info, painted]) => [info.seq, painted])).toEqual([[1n, true], [2n, false], [3n, true]])
    })

    it('keeps the picture of a pane that passes through 0x0', async () => {
      FakeResizeObserver.instances = []
      vi.stubGlobal('ResizeObserver', FakeResizeObserver)
      const { viewport, canvases, canvasElement, inputs, openStream, postImage, postMetadata } = renderOffscreen()
      const port = openStream(1)
      postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))

      paneAt(0, 0)
      FakeResizeObserver.instances[0]!.fire()
      await settle()
      expect(viewport).not.toHaveAttribute('data-frame-seq')
      expect(canvasElement()).toHaveStyle({ visibility: 'hidden' })
      press(viewport)
      expect(mouseEvents(inputs)).toEqual([])

      paneAt(640, 800)
      FakeResizeObserver.instances[0]!.fire()
      await settle()
      expect(viewport).toHaveAttribute('data-frame-seq', '1')
      expect(canvasElement()).toHaveStyle({ width: '640px', height: '400px', top: '200px' })
      expect(canvasElement().style.visibility).toBe('')
      expect(canvases[0]!.ctx.showsPicture).toBe(true)
      expect(canvases[0]!.ctx.clearCalls).toEqual([])
    })

    it('returns the credit of each frame while the pane has no size', async () => {
      paneAt(0, 0)
      const { media, openStream, postImage, postMetadata, onMediaFeedback } = renderOffscreen({ deferBitmaps: true })
      const port = openStream(1)
      for (const seq of [1n, 2n]) {
        postMetadata(1, {}, seq)
        postImage(port, 1, seq)
      }
      for (const decodes of [1, 2]) {
        await vi.waitFor(() => expect(media.imageDecodes).toBe(decodes))
        media.flushPendingBitmaps()
      }
      await vi.waitFor(() => expect(onMediaFeedback).toHaveBeenLastCalledWith(expect.objectContaining({ lastDecodedSeq: 2n })))
    })

    it('keeps the preview when the stream ends, and clears it when the preview key changes', async () => {
      const [previewKey, setPreviewKey] = createSignal('session-1')
      const { viewport, canvases, openStream, postImage, postMetadata } = renderOffscreen({}, {
        get previewKey() {
          return previewKey()
        },
      })
      const port = openStream(1)
      postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))

      // The session worker posts this at the end of each stream.
      port.postMessage({ type: 'clearFrame', minStreamEpoch: 2 })
      await settle()
      await settle()
      expect(canvases[0]!.ctx.showsPicture).toBe(true)
      expect(viewport).toHaveAttribute('data-frame-seq', '1')

      setPreviewKey('session-2')
      await vi.waitFor(() => expect(canvases[0]!.ctx.showsPicture).toBe(false))
      expect(viewport).not.toHaveAttribute('data-frame-seq')
    })

    it('states no frame that the worker drew just before a clear', async () => {
      const [previewKey, setPreviewKey] = createSignal('session-1')
      const { viewport, canvases, openStream, postImage, postMetadata } = renderOffscreen({}, {
        get previewKey() {
          return previewKey()
        },
      })
      const port = openStream(1)
      const { ctx } = canvases[0]!
      const drawImage = ctx.drawImage.bind(ctx)
      // The preview changes while the report of the picture is on its way.
      vi.spyOn(ctx, 'drawImage').mockImplementation((...args) => {
        drawImage(...args)
        queueMicrotask(() => setPreviewKey('session-2'))
      })
      postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(ctx.clearCalls).toHaveLength(1))
      await settle()
      expect(canvases[0]!.ctx.showsPicture).toBe(false)
      expect(viewport).not.toHaveAttribute('data-frame-seq')
    })

    it('mounts a new canvas and asks for the stream again when the worker fails', async () => {
      const { viewport, worker, canvases, canvasElement, openStream, postImage, postMetadata, onDecoderRestart } = renderOffscreen()
      const port = openStream(1)
      postMetadata(1, {}, 1n)
      postImage(port, 1, 1n)
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      const failed = canvasElement()

      worker.simulateCrash('The GPU process ended.')
      expect(onDecoderRestart).toHaveBeenCalledOnce()
      expect(canvasElement()).not.toBe(failed)
      expect(viewport).not.toHaveAttribute('data-frame-seq')

      const next = openStream(2)
      postMetadata(2, {}, 1n)
      postImage(next, 2, 1n)
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      expect(canvases).toHaveLength(2)
    })

    it('draws the frames on the page after the worker fails to start 3 times', async () => {
      const { worker, viewport, decoder: streamDecoder, openStream, postMetadata, onDecoderRestart } = renderOffscreen()
      for (const attemptId of [1, 2, 3]) {
        openStream(attemptId)
        worker.simulateCrash('The worker script did not load.')
      }
      expect(onDecoderRestart).toHaveBeenCalledTimes(3)
      expect(streamDecoder().openPort(4)).toBeUndefined()
      const delivery = postMetadata(4, { packet: frame(1n).packet! }, 1n)
      await vi.waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      expect(delivery.acknowledge).toHaveBeenCalledOnce()
      expect(context.drawImage).toHaveBeenCalledOnce()
    })
  })

  it('marks itself for the browserFocused shortcut context', () => {
    const { viewport } = renderViewport()
    expect(viewport).toHaveAttribute('data-browser-viewport')
  })

  it('reports its size when it mounts', () => {
    const { props } = renderViewport()
    expect(props.onViewSize).toHaveBeenCalledWith({ width: 640, height: 800, devicePixelRatio: 1 })
  })

  it('draws a frame scaled to fit, closes its bitmap, and reports it painted', async () => {
    const { draw, viewport, props } = renderViewport()
    draw(frame(1n))
    await flush()
    await flush()

    expect(context.drawImage).toHaveBeenCalledWith(bitmaps[0], 0, 200, 640, 400)
    expect(bitmaps[0]!.close).toHaveBeenCalledOnce()
    expect(viewport).toHaveAttribute('data-frame-seq', '1')
    expect(props.onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 1n, deviceWidth: 1280 }), true)
    // The pane records metadata; the bytes stay out of it.
    expect(vi.mocked(props.onFrameDone!).mock.calls[0]![0]).not.toHaveProperty('jpeg')
  })

  it('draws frames in the order they arrive, and closes every bitmap', async () => {
    const { draw, viewport, props } = renderViewport()
    draw(frame(1n))
    draw(frame(2n))
    await flush()
    await flush()
    await flush()

    expect(bitmaps).toHaveLength(2)
    for (const bitmap of bitmaps)
      expect(bitmap.close).toHaveBeenCalledOnce()
    expect(vi.mocked(props.onFrameDone!).mock.calls.map(call => call[0].seq)).toEqual([1n, 2n])
    expect(viewport).toHaveAttribute('data-frame-seq', '2')
  })

  it('serializes frames with the same attemptId even when each delivery wraps isCurrent in a distinct closure', async () => {
    const firstDecode = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    const secondDecode = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    vi.mocked(createImageBitmap)
      .mockReturnValueOnce(firstDecode.promise as unknown as Promise<ImageBitmap>)
      .mockReturnValueOnce(secondDecode.promise as unknown as Promise<ImageBitmap>)

    let pushDelivery: ((delivery: BrowserFrameDelivery) => void) | undefined
    const { viewport, props } = renderViewport({
      frameRef: (fn) => {
        pushDelivery = fn
      },
    })

    const firstAck = vi.fn()
    const secondAck = vi.fn()
    pushDelivery!({
      frame: frame(1n),
      seq: 1n,
      attemptId: 42,
      isCurrent: () => true,
      acknowledge: firstAck,
    })
    pushDelivery!({
      frame: frame(2n),
      seq: 2n,
      attemptId: 42,
      isCurrent: () => true,
      acknowledge: secondAck,
    })
    await flush()

    // The second frame must wait for the first decode instead of starting a new attempt.
    expect(createImageBitmap).toHaveBeenCalledTimes(1)

    const firstBitmap = {
      width: 1280,
      height: 800,
      close: vi.fn(),
    }
    firstDecode.resolve(firstBitmap)
    await flush()
    await flush()

    expect(createImageBitmap).toHaveBeenCalledTimes(2)
    expect(viewport).toHaveAttribute('data-frame-seq', '1')
    expect(props.onFrameDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ seq: 1n }), true)
    expect(firstAck).toHaveBeenCalledOnce()

    const secondBitmap = {
      width: 1280,
      height: 800,
      close: vi.fn(),
    }
    secondDecode.resolve(secondBitmap)
    await flush()
    await flush()

    expect(viewport).toHaveAttribute('data-frame-seq', '2')
    expect(vi.mocked(props.onFrameDone!).mock.calls.map(([info, painted]) => [info.seq, painted])).toEqual([
      [1n, true],
      [2n, true],
    ])
    expect(secondAck).toHaveBeenCalledOnce()
    expect(firstBitmap.close).toHaveBeenCalledOnce()
    expect(secondBitmap.close).toHaveBeenCalledOnce()
  })

  it('starts a new paint chain when a delivery arrives with a new attemptId', async () => {
    const firstDecode = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    vi.mocked(createImageBitmap).mockReturnValueOnce(firstDecode.promise as unknown as Promise<ImageBitmap>)

    let pushDelivery: ((delivery: BrowserFrameDelivery) => void) | undefined
    const { viewport, props } = renderViewport({
      frameRef: (fn) => {
        pushDelivery = fn
      },
    })

    let firstCurrent = true
    pushDelivery!({
      frame: frame(1n),
      seq: 1n,
      attemptId: 100,
      isCurrent: () => firstCurrent,
      acknowledge: vi.fn(),
    })
    await flush()
    expect(createImageBitmap).toHaveBeenCalledTimes(1)

    firstCurrent = false
    pushDelivery!({
      frame: frame(1n),
      seq: 1n,
      attemptId: 101,
      isCurrent: () => true,
      acknowledge: vi.fn(),
    })
    await flush()
    await flush()

    // The new attempt paints without waiting for the stalled decode from the old attempt.
    expect(viewport).toHaveAttribute('data-frame-seq', '1')
    expect(props.onFrameDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ seq: 1n }), true)

    const staleBitmap = {
      width: 1280,
      height: 800,
      close: vi.fn(),
    }
    firstDecode.resolve(staleBitmap)
    await flush()
    expect(staleBitmap.close).toHaveBeenCalledOnce()
    expect(props.onFrameDone).toHaveBeenCalledOnce()
  })

  // Not painted, but answered: the Worker sends no more frames than two that
  // wait for an answer.
  it('reports a frame that did not decode as done and not painted', async () => {
    vi.mocked(createImageBitmap).mockRejectedValueOnce(new Error('bad jpeg'))
    const { draw, viewport, props } = renderViewport()
    draw(frame(1n))
    await flush()
    await flush()
    expect(props.onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 1n }), false)
    expect(viewport).not.toHaveAttribute('data-frame-seq')
  })

  it('acknowledges a frame without recording a paint when the pane is collapsed', async () => {
    paneAt(0, 0)
    const { draw, viewport, props } = renderViewport()

    draw(frame(1n))
    await flush()

    expect(context.drawImage).not.toHaveBeenCalled()
    expect(viewport).not.toHaveAttribute('data-frame-seq')
    expect(props.onFrameDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ seq: 1n }), false)
  })

  it('acknowledges a frame without recording a paint when the canvas has no context', async () => {
    vi.mocked(HTMLCanvasElement.prototype.getContext).mockReturnValue(null)
    const { draw, viewport, props } = renderViewport()

    draw(frame(1n))
    await flush()

    expect(viewport).not.toHaveAttribute('data-frame-seq')
    expect(props.onFrameDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ seq: 1n }), false)
  })

  it('decodes nothing while not active, and answers each frame', async () => {
    const { draw, props } = renderViewport({ active: false })
    draw(frame(1n))
    await flush()
    expect(createImageBitmap).not.toHaveBeenCalled()
    expect(props.onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 1n }), false)
  })

  it('retains a read-only preview while paused, blocks all input until a live frame paints, and clears on previewKey change', async () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const [active, setActive] = createSignal(true)
    const [streamPaused, setStreamPaused] = createSignal(false)
    const [previewKey, setPreviewKey] = createSignal('session-1')
    const [inputEnabled, setInputEnabled] = createSignal(true)
    let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
    const inputs: BrowserInputEvent[] = []
    const onPressWhileLocked = vi.fn()
    const onCopy = vi.fn()
    const textInputAt = vi.fn().mockResolvedValue(true)
    render(() => (
      <BrowserViewport
        active={active()}
        previewKey={previewKey()}
        streamPaused={streamPaused()}
        fitToPane={false}
        inputEnabled={inputEnabled()}
        picking={false}
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={() => {}}
        onViewSize={() => {}}
        onInput={event => inputs.push(event)}
        page={testPage}
        textInputAt={textInputAt}
        onPressWhileLocked={onPressWhileLocked}
        onCopy={onCopy}
      />
    ))
    draw!(deliver(frame(1n)))
    await flush()
    await flush()
    const viewport = screen.getByTestId('browser-viewport')
    const keyboard = screen.getByTestId('browser-keyboard')
    const canvas = viewport.querySelector('canvas')!
    expect(viewport).toHaveAttribute('data-frame-seq', '1')
    expect(canvas.width).toBeGreaterThan(0)

    // Pausing keeps the canvas pixels as a read-only preview and suppresses
    // onPressWhileLocked while streamPaused is true.
    setActive(false)
    setStreamPaused(true)
    expect(viewport).toHaveAttribute('data-frame-seq', '1')
    expect(canvas.width).toBeGreaterThan(0)
    setInputEnabled(false)
    fireEvent.pointerDown(viewport, { pointerId: 9, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(onPressWhileLocked).not.toHaveBeenCalled()
    setInputEnabled(true)

    // Reactivating before a live frame arrives keeps remote page input locked,
    // while still allowing local onPressWhileLocked focus hints when inputEnabled is false.
    setActive(true)
    setStreamPaused(false)
    // Redrawing on resize must NOT clear previewStale.
    FakeResizeObserver.instances[0]!.fire()
    await flush()
    await flush()

    fireEvent.pointerDown(viewport, { pointerId: 1, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    fireEvent.pointerMove(viewport, { pointerId: 1, pointerType: 'mouse', button: 0, buttons: 1, clientX: 120, clientY: 260 })
    fireEvent.pointerUp(viewport, { pointerId: 1, pointerType: 'mouse', button: 0, buttons: 0, clientX: 120, clientY: 260 })
    fireEvent.wheel(viewport, { clientX: 100, clientY: 250, deltaY: 120 })
    fireEvent.keyDown(keyboard, { key: 'a', code: 'KeyA' })
    keyboard.dispatchEvent(new CompositionEvent('compositionstart', { data: '' }))
    keyboard.dispatchEvent(new CompositionEvent('compositionupdate', { data: 'ㅎ' }))
    keyboard.dispatchEvent(new CompositionEvent('compositionend', { data: '한' }))
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
    Object.defineProperty(paste, 'clipboardData', {
      value: {
        getData: (type: string) => (type === 'text/plain'
          ? 'pasted'
          : ''),
      },
    })
    keyboard.dispatchEvent(paste)
    fireEvent.keyDown(keyboard, { key: 'c', code: 'KeyC', ctrlKey: true, metaKey: true })
    fireEvent.pointerDown(viewport, { pointerId: 7, pointerType: 'touch', clientX: 100, clientY: 250 })
    fireEvent.pointerUp(viewport, { pointerId: 7, pointerType: 'touch', clientX: 100, clientY: 250 })
    expect(inputs).toHaveLength(0)
    expect(onCopy).not.toHaveBeenCalled()
    expect(textInputAt).not.toHaveBeenCalled()

    setInputEnabled(false)
    fireEvent.pointerDown(viewport, { pointerId: 2, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(onPressWhileLocked).toHaveBeenCalledTimes(1)
    setInputEnabled(true)

    // First live authoritative frame clears previewStale and restores input.
    draw!(deliver(frame(2n)))
    await flush()
    await flush()
    expect(viewport).toHaveAttribute('data-frame-seq', '2')
    fireEvent.pointerDown(viewport, { pointerId: 3, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(inputs.length).toBeGreaterThan(0)

    // Changing previewKey clears the retained preview immediately.
    setPreviewKey('session-2')
    expect(viewport).not.toHaveAttribute('data-frame-seq')
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)
  })

  it('does not mark the preview stale when active toggles while streamPaused stays false (recording overlay)', async () => {
    const [active, setActive] = createSignal(true)
    let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
    const inputs: BrowserInputEvent[] = []
    render(() => (
      <BrowserViewport
        active={active()}
        previewKey="session-1"
        streamPaused={false}
        fitToPane={false}
        inputEnabled
        picking={false}
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={() => {}}
        onViewSize={() => {}}
        onInput={event => inputs.push(event)}
        page={testPage}
        textInputAt={vi.fn().mockResolvedValue(false)}
        onPressWhileLocked={() => {}}
        onCopy={() => {}}
      />
    ))
    draw!(deliver(frame(1n)))
    await flush()
    await flush()

    setActive(false)
    setActive(true)
    const viewport = screen.getByTestId('browser-viewport')
    fireEvent.pointerDown(viewport, { pointerId: 1, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(inputs.length).toBeGreaterThan(0)
  })

  it('drops frames arriving or finishing decode during streamPaused while active stays true and keeps input locked until a post-resume live frame', async () => {
    const [streamPaused, setStreamPaused] = createSignal(false)
    let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
    const inputs: BrowserInputEvent[] = []
    const onFrameDone = vi.fn<(frame: BrowserFrameInfo, painted: boolean) => void>()
    render(() => (
      <BrowserViewport
        active
        previewKey="session-1"
        streamPaused={streamPaused()}
        fitToPane={false}
        inputEnabled
        picking={false}
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={onFrameDone}
        onViewSize={() => {}}
        onInput={event => inputs.push(event)}
        page={testPage}
        textInputAt={vi.fn().mockResolvedValue(false)}
        onPressWhileLocked={() => {}}
        onCopy={() => {}}
      />
    ))
    const viewport = screen.getByTestId('browser-viewport')
    draw!(deliver(frame(1n)))
    await flush()
    await flush()
    expect(viewport).toHaveAttribute('data-frame-seq', '1')

    // Start decoding frame 2 before pausing, then pause while active stays true.
    const inFlightDecode = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    vi.mocked(createImageBitmap).mockReturnValueOnce(inFlightDecode.promise as unknown as Promise<ImageBitmap>)
    const inFlightDelivery = deliver(frame(2n))
    draw!(inFlightDelivery)
    await flush()

    setStreamPaused(true)

    // A frame arriving while streamPaused is true must not paint or clear previewStale.
    const pausedDelivery = deliver(frame(3n))
    draw!(pausedDelivery)

    // Resume before the pre-pause decode settles; neither frame 2 nor frame 3 may unlock input.
    setStreamPaused(false)
    const staleBitmap = { width: 1280, height: 800, close: vi.fn() }
    inFlightDecode.resolve(staleBitmap)
    await flush()
    await flush()

    expect(staleBitmap.close).toHaveBeenCalledOnce()
    expect(inFlightDelivery.acknowledge).toHaveBeenCalledOnce()
    expect(pausedDelivery.acknowledge).toHaveBeenCalledOnce()
    expect(onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 2n }), false)
    expect(onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 3n }), false)
    expect(viewport).toHaveAttribute('data-frame-seq', '1')

    fireEvent.pointerDown(viewport, { pointerId: 1, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(inputs).toHaveLength(0)

    // Also verify a frame arriving while streamPaused with an idle decode queue is dropped and acked.
    setStreamPaused(true)
    const idlePausedDelivery = deliver(frame(4n))
    draw!(idlePausedDelivery)
    await flush()
    await flush()
    expect(idlePausedDelivery.acknowledge).toHaveBeenCalledOnce()
    expect(onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 4n }), false)
    expect(viewport).toHaveAttribute('data-frame-seq', '1')

    setStreamPaused(false)
    fireEvent.pointerDown(viewport, { pointerId: 2, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(inputs).toHaveLength(0)

    // A post-resume live frame paints and unlocks input.
    draw!(deliver(frame(5n)))
    await flush()
    await flush()
    expect(viewport).toHaveAttribute('data-frame-seq', '5')
    fireEvent.pointerDown(viewport, { pointerId: 3, pointerType: 'mouse', button: 0, buttons: 1, clientX: 100, clientY: 250 })
    expect(inputs.length).toBeGreaterThan(0)
  })

  it('blocks Use This Element tap action while the retained preview is stale until a live frame paints', async () => {
    const [streamPaused, setStreamPaused] = createSignal(false)
    let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
    const inputs: BrowserInputEvent[] = []
    render(() => (
      <BrowserViewport
        active
        previewKey="session-1"
        streamPaused={streamPaused()}
        fitToPane={false}
        inputEnabled
        picking
        pickerActivationId="activation-1"
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={() => {}}
        onViewSize={() => {}}
        onInput={event => inputs.push(event)}
        page={testPage}
        textInputAt={vi.fn().mockResolvedValue(false)}
        onPressWhileLocked={() => {}}
        onCopy={() => {}}
      />
    ))
    const viewport = screen.getByTestId('browser-viewport')
    draw!(deliver(frame(1n)))
    await flush()
    await flush()

    // Tap to stage the touch picker action button.
    fireEvent.pointerDown(viewport, { pointerId: 7, pointerType: 'touch', clientX: 320, clientY: 400 })
    fireEvent.pointerUp(viewport, { pointerId: 7, pointerType: 'touch', clientX: 320, clientY: 400 })
    expect(screen.getByTestId('browser-use-element')).toBeVisible()
    inputs.length = 0

    // Pause and resume stream while active stays true: previewStale locks runTapAction.
    setStreamPaused(true)
    setStreamPaused(false)
    fireEvent.click(screen.getByTestId('browser-use-element'))
    expect(inputs).toHaveLength(0)
    expect(screen.getByTestId('browser-use-element')).toBeVisible()

    // A post-resume live frame clears previewStale and lets runTapAction fire.
    draw!(deliver(frame(2n)))
    await flush()
    await flush()
    fireEvent.click(screen.getByTestId('browser-use-element'))
    expect(inputs).toHaveLength(3)
    expect(screen.queryByTestId('browser-use-element')).toBeNull()
  })

  describe('the device pixel ratio', () => {
    it('sizes the canvas and the drawing in device pixels', async () => {
      vi.stubGlobal('devicePixelRatio', 2)
      const { draw, props, viewport } = renderViewport()
      expect(props.onViewSize).toHaveBeenCalledWith({ width: 640, height: 800, devicePixelRatio: 2 })
      draw(frame(1n))
      await flush()
      await flush()
      const canvas = viewport.querySelector('canvas')!
      expect(canvas.width).toBe(1280)
      expect(canvas.height).toBe(1600)
      expect(context.drawImage).toHaveBeenCalledWith(bitmaps[0], 0, 400, 1280, 800)
      expect(context.imageSmoothingQuality).toBe('high')
    })

    it('fits the decoded pixels and maps input across the full page', async () => {
      vi.stubGlobal('devicePixelRatio', 2)
      const bitmap = {
        width: 640,
        height: 400,
        close: vi.fn(),
      }
      vi.mocked(createImageBitmap).mockResolvedValueOnce(bitmap as ImageBitmap)
      const { draw, viewport, inputs } = renderViewport()
      draw(frame(1n))
      await flush()

      expect(context.drawImage).toHaveBeenCalledExactlyOnceWith(bitmap, 320, 600, 640, 400)
      fireEvent.pointerMove(viewport, { pointerType: 'mouse', clientX: 240, clientY: 350 })
      expect(mouseEvents(inputs)).toEqual([
        expect.objectContaining({ x: 320, y: 200 }),
      ])
    })

    it('redraws at pane size when Fit is selected and maps input across the enlarged image', async () => {
      vi.stubGlobal('devicePixelRatio', 2)
      vi.mocked(createImageBitmap).mockImplementation(async () => ({
        width: 640,
        height: 400,
        close: vi.fn(),
      } as unknown as ImageBitmap))
      const [fitToPane, setFitToPane] = createSignal(false)
      const { draw, viewport, inputs, props } = renderViewport({
        get fitToPane() {
          return fitToPane()
        },
      })
      draw(frame(1n))
      await settle()
      expect(context.drawImage).toHaveBeenLastCalledWith(expect.anything(), 320, 600, 640, 400)

      setFitToPane(true)
      await settle()
      expect(context.drawImage).toHaveBeenLastCalledWith(expect.anything(), 0, 400, 1280, 800)
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        clientX: 80,
        clientY: 250,
      })
      expect(mouseEvents(inputs)).toEqual([
        expect.objectContaining({ x: 160, y: 100 }),
      ])

      setFitToPane(false)
      await settle()
      expect(context.drawImage).toHaveBeenLastCalledWith(expect.anything(), 320, 600, 640, 400)
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        clientX: 80,
        clientY: 250,
      })
      expect(mouseEvents(inputs)).toHaveLength(1)
      expect(props.onFrameDone).toHaveBeenCalledOnce()
    })

    it.each([0, Number.POSITIVE_INFINITY, Number.NaN])('reads an invalid device pixel ratio of %s as 1', (ratio) => {
      vi.stubGlobal('devicePixelRatio', ratio)
      const { props } = renderViewport()
      expect(props.onViewSize).toHaveBeenCalledWith({ width: 640, height: 800, devicePixelRatio: 1 })
    })
  })

  // A resize redraws what the pane shows at once, from the frame's bytes,
  // instead of waiting for the Worker's next frame.
  it('reports a new size and redraws the last frame at it, which it reports to nobody', async () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const { draw, props } = renderViewport()
    draw(frame(1n))
    await flush()
    await flush()
    expect(FakeResizeObserver.instances).toHaveLength(1)

    paneAt(320, 400)
    FakeResizeObserver.instances[0]!.fire()
    await flush()
    await flush()
    expect(props.onViewSize).toHaveBeenLastCalledWith({ width: 320, height: 400, devicePixelRatio: 1 })
    expect(bitmaps).toHaveLength(2)
    expect(context.drawImage).toHaveBeenLastCalledWith(bitmaps[1], 0, 100, 320, 200)
    expect(bitmaps[1]!.close).toHaveBeenCalledOnce()
    // The Worker hears of each frame once, or it would count one frame twice.
    expect(props.onFrameDone).toHaveBeenCalledOnce()
  })

  it('reports a new size and draws nothing when no frame was painted yet', () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const { props } = renderViewport()
    paneAt(320, 400)
    FakeResizeObserver.instances[0]!.fire()
    expect(props.onViewSize).toHaveBeenLastCalledWith({ width: 320, height: 400, devicePixelRatio: 1 })
    expect(createImageBitmap).not.toHaveBeenCalled()
  })

  it('stops observing, drawing and reporting once unmounted', async () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const decoding = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    const frameRef = vi.fn<BrowserViewportProps['frameRef']>()
    const { props, result, viewport } = renderViewport({ frameRef })
    const draw = frameRef.mock.calls[0]![0]!
    draw(deliver(frame(1n)))
    await flush()
    await flush()
    vi.mocked(createImageBitmap).mockReturnValueOnce(decoding.promise as unknown as Promise<ImageBitmap>)
    draw(deliver(frame(2n)))
    await flush()

    const canvas = viewport.querySelector('canvas')!
    result.unmount()
    expect(frameRef).toHaveBeenLastCalledWith(undefined)
    expect(FakeResizeObserver.instances[0]!.disconnected).toBe(true)
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)

    const late = {
      width: 1280,
      height: 800,
      close: vi.fn(),
    }
    decoding.resolve(late)
    await flush()
    await flush()
    expect(late.close).toHaveBeenCalledOnce()
    expect(context.drawImage).toHaveBeenCalledOnce()
    expect(vi.mocked(props.onFrameDone!).mock.calls.map(call => call[0].seq)).toEqual([1n])
  })

  // The bitmap that finished decoding after the tab left the screen is not
  // drawn, but its frame is answered, so the Worker keeps sending.
  it('drops a frame that finishes decoding after it stops being active, and answers it', async () => {
    const [active, setActive] = createSignal(true)
    const decoding = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    vi.mocked(createImageBitmap).mockReturnValueOnce(decoding.promise as unknown as Promise<ImageBitmap>)
    let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
    const onFrameDone = vi.fn<(frame: BrowserFrameInfo, painted: boolean) => void>()
    render(() => (
      <BrowserViewport
        active={active()}
        previewKey="test-preview"
        streamPaused={false}
        fitToPane={false}
        inputEnabled
        picking={false}
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={onFrameDone}
        onViewSize={() => {}}
        onInput={() => {}}
        page={testPage}
        textInputAt={vi.fn().mockResolvedValue(false)}
        onPressWhileLocked={() => {}}
        onCopy={() => {}}
      />
    ))
    draw!(deliver(frame(1n)))
    await flush()
    setActive(false)
    const late = {
      width: 1280,
      height: 800,
      close: vi.fn(),
    }
    decoding.resolve(late)
    await flush()
    await flush()
    expect(context.drawImage).not.toHaveBeenCalled()
    expect(late.close).toHaveBeenCalledOnce()
    expect(onFrameDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ seq: 1n }), false)
    expect(screen.getByTestId('browser-viewport')).not.toHaveAttribute('data-frame-seq')
  })

  it('hands out where the frame is drawn, and nothing before the first frame', async () => {
    paneAt(640, 800, 30, 50)
    let read: (() => BrowserViewportGeometry) | undefined
    const { draw } = renderViewport({
      geometryRef: (fn) => {
        read = fn
      },
    })
    expect(read!()).toEqual({
      paneOnScreen: { left: 30, top: 50 },
      drawn: null,
      metrics: undefined,
    })
    draw(frame(1n))
    await flush()
    await flush()
    const geometry = read!()
    expect(geometry.paneOnScreen).toEqual({ left: 30, top: 50 })
    expect(geometry.drawn).toEqual({
      x: 0,
      y: 200,
      width: 640,
      height: 400,
    })
    expect(geometry.metrics).toMatchObject({ deviceWidth: 1280, deviceHeight: 800, pageScaleFactor: 1 })
  })

  describe('input', () => {
    async function paintedViewport(overrides: Partial<BrowserViewportProps> = {}) {
      const viewport = renderViewport(overrides)
      viewport.draw(frame(1n))
      await flush()
      await flush()
      return viewport
    }

    it('sends a press and its release at the page point, with one click count', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        detail: 1,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        detail: 1,
        clientX: 320,
        clientY: 400,
      })

      expect(inputs.map(event => event.event.case === 'mouse' && [
        event.event.value.action,
        event.event.value.x,
        event.event.value.y,
        event.event.value.clickCount,
      ]))
        .toEqual([
          [BrowserMouseAction.DOWN, 640, 400, 1],
          [BrowserMouseAction.UP, 640, 400, 1],
        ])
    })

    it('sends nothing for a press in the letterbox, nor for its release', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 100,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 320,
        clientY: 400,
      })
      expect(inputs).toEqual([])
    })

    it('moves the pointer, and releases a drag that left the frame at its edge', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        buttons: 0,
        clientX: 100,
        clientY: 300,
      })
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 100,
        clientY: 300,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 100,
        clientY: 700,
      })
      const up = inputs.at(-1)
      expect(up?.event.case === 'mouse' && up.event.value.action).toBe(BrowserMouseAction.UP)
      expect(up?.event.case === 'mouse' && up.event.value.y).toBeCloseTo(800, 1)
      expect(inputs[0]?.event.case === 'mouse' && inputs[0].event.value.action).toBe(BrowserMouseAction.MOVE)
    })

    it('scrolls the page by the wheel, in page px', async () => {
      const { viewport, inputs } = await paintedViewport()
      const wheel = new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 10,
        deltaMode: 0,
        clientX: 320,
        clientY: 400,
      })
      viewport.dispatchEvent(wheel)
      expect(wheel.defaultPrevented).toBe(true)
      expect(inputs.map(event => event.event.case === 'wheel' && [event.event.value.x, event.event.value.y, event.event.value.deltaY]))
        .toEqual([
          [640, 400, 20],
        ])
    })

    it('sends keys from its keyboard sink', async () => {
      const { inputs } = await paintedViewport()
      const sink = screen.getByTestId('browser-keyboard')
      fireEvent.keyDown(sink, { key: 'a', code: 'KeyA' })
      expect(inputs.map(event => event.event.case === 'key' && event.event.value.action)).toEqual([BrowserKeyAction.DOWN])
    })

    it('hands the copy chord to the pane', async () => {
      const { props } = await paintedViewport()
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), {
        key: 'c',
        code: 'KeyC',
        ctrlKey: true,
        metaKey: true,
      })
      expect(props.onCopy).toHaveBeenCalledOnce()
    })

    // While an agent controls, the page takes no input from the pane; a press
    // points the user at Take control instead.
    it('forwards nothing while an agent controls, and points a press at Take control', async () => {
      const { viewport, inputs, props } = await paintedViewport({ inputEnabled: false })
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 320,
        clientY: 400,
      })
      viewport.dispatchEvent(new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 10,
        clientX: 320,
        clientY: 400,
      }))
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'a', code: 'KeyA' })
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), {
        key: 'c',
        code: 'KeyC',
        ctrlKey: true,
        metaKey: true,
      })
      expect(inputs).toEqual([])
      expect(props.onCopy).not.toHaveBeenCalled()
      expect(props.onPressWhileLocked).toHaveBeenCalledOnce()
    })

    it('scrolls without opening the keyboard when a swipe starts over a field', async () => {
      const { viewport, inputs } = await paintedViewport({
        textInputAt: async () => true,
      })
      fireEvent.pointerDown(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX: 320,
        clientY: 500,
      })
      await flush()
      for (const clientY of [460, 420, 380]) {
        fireEvent.pointerMove(viewport, {
          pointerType: 'touch',
          pointerId: 7,
          clientX: 320,
          clientY,
        })
      }
      fireEvent.pointerUp(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX: 320,
        clientY: 380,
      })
      const wheels = inputs.flatMap(event => event.event.case === 'wheel'
        ? [event.event.value.deltaY]
        : [])
      expect(wheels.length).toBeGreaterThan(0)
      expect(wheels.every(deltaY => deltaY > 0), 'a finger that moves up scrolls the page down').toBe(true)
      expect(inputs.some(event => event.event.case === 'mouse'), 'a swipe clicks nothing').toBe(false)
      expect(screen.getByTestId('browser-keyboard')).not.toHaveFocus()
    })

    const finger = {
      pointerType: 'touch',
      pointerId: 7,
      clientX: 320,
      clientY: 400,
    }

    it('clicks ordinary content without opening the keyboard and still forwards hardware keys', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerUp(viewport, finger)
      await flush()
      expect(inputs.map(event => event.event.case === 'mouse' && event.event.value.action))
        .toEqual([BrowserMouseAction.MOVE, BrowserMouseAction.DOWN, BrowserMouseAction.UP])
      expect(viewport).toHaveFocus()
      fireEvent.keyDown(viewport, { key: 'ArrowDown' })
      fireEvent.keyUp(viewport, { key: 'ArrowDown' })
      expect(inputs.slice(3).map(event => event.event.case)).toEqual(['key', 'key'])
    })

    it('focuses the keyboard during a tap on a text field and sends its text after the click', async () => {
      const textInputAt = vi.fn().mockResolvedValue(true)
      const { viewport, inputs } = await paintedViewport({ textInputAt })
      const sink = screen.getByTestId('browser-keyboard')
      fireEvent.pointerDown(viewport, finger)
      await flush()
      expect(textInputAt).toHaveBeenCalledWith('p1', { x: 640, y: 400 })
      expect(sink).not.toHaveFocus()
      fireEvent.pointerUp(viewport, finger)
      expect(sink).toHaveFocus()
      fireEvent.input(document.activeElement!, {
        target: { value: 'hello' },
        inputType: 'insertText',
        data: 'hello',
      })
      expect(inputs.map(event => event.event.case)).toEqual([
        'mouse',
        'mouse',
        'mouse',
        'insertText',
      ])
      expect(inputs.at(-1)?.event.value).toBe('hello')
    })

    it('keeps a field tap through a state update for the same page', async () => {
      const [page, publish] = createSignal(testPage)
      const textInputAt = vi.fn().mockResolvedValue(true)
      const { viewport, inputs } = await paintedViewport({
        get page() {
          return page()
        },
        textInputAt,
      })
      fireEvent.pointerDown(viewport, finger)
      await flush()
      publish({ ...testPage })
      fireEvent.pointerUp(viewport, finger)
      expect(screen.getByTestId('browser-keyboard')).toHaveFocus()
      expect(textInputAt).toHaveBeenCalledOnce()
      expect(mouseEvents(inputs)).toHaveLength(3)
    })

    it('clears Show Keyboard when the active page changes at the same URL', async () => {
      vi.spyOn(platform, 'isMac').mockReturnValue(true)
      const [page, publish] = createSignal(testPage)
      const { viewport } = await paintedViewport({
        get page() {
          return page()
        },
        textInputAt: async () => true,
      })
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerUp(viewport, finger)
      await flush()
      expect(screen.getByTestId('browser-show-keyboard')).toBeVisible()
      publish({ ...testPage, pageId: 'p2' })
      expect(screen.queryByTestId('browser-show-keyboard')).toBeNull()
      expect(viewport).toHaveFocus()
    })

    it('does not click or open the keyboard for a cancelled field tap', async () => {
      const { viewport, inputs } = await paintedViewport({
        textInputAt: async () => true,
      })
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerCancel(viewport, finger)
      await flush()
      fireEvent.pointerUp(viewport, finger)
      expect(inputs).toHaveLength(0)
      expect(screen.getByTestId('browser-keyboard')).not.toHaveFocus()
      expect(screen.queryByTestId('browser-show-keyboard')).toBeNull()
    })

    it('uses a late answer for a fast tap without delaying the click', async () => {
      vi.spyOn(platform, 'isMac').mockReturnValue(false)
      const result = deferred<boolean>()
      const { viewport, inputs } = await paintedViewport({
        textInputAt: () => result.promise,
      })
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerUp(viewport, finger)
      expect(inputs).toHaveLength(3)
      expect(viewport).toHaveFocus()
      result.resolve(true)
      await flush()
      expect(screen.getByTestId('browser-keyboard')).toHaveFocus()
    })

    it('offers a fresh keyboard gesture on Apple devices when the answer arrives late', async () => {
      vi.spyOn(platform, 'isMac').mockReturnValue(true)
      const { viewport, inputs } = await paintedViewport({
        textInputAt: async () => true,
      })
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerUp(viewport, finger)
      await flush()
      expect(viewport).toHaveFocus()
      const button = screen.getByRole('button', { name: 'Show Keyboard' })
      expect(fireEvent.keyDown(button, { key: 'Enter' })).toBe(true)
      fireEvent.click(button)
      expect(screen.getByTestId('browser-keyboard')).toHaveFocus()
      expect(inputs).toHaveLength(3)
      expect(button).not.toBeInTheDocument()
    })

    it('checks the release point when a finger leaves a field within the tap tolerance', async () => {
      const textInputAt = vi.fn().mockResolvedValueOnce(true).mockResolvedValueOnce(false)
      const { viewport } = await paintedViewport({ textInputAt })
      fireEvent.pointerDown(viewport, finger)
      await flush()
      fireEvent.pointerUp(viewport, { ...finger, clientX: 323 })
      expect(viewport).toHaveFocus()
      await flush()
      expect(textInputAt).toHaveBeenLastCalledWith('p1', { x: 646, y: 400 })
      expect(viewport).toHaveFocus()
    })

    it('ignores an older answer after a second tap even if the second check fails', async () => {
      const first = deferred<boolean>()
      const textInputAt = vi.fn().mockReturnValueOnce(first.promise).mockRejectedValueOnce(new Error('offline'))
      const { viewport, inputs } = await paintedViewport({ textInputAt })
      for (const clientX of [320, 160]) {
        fireEvent.pointerDown(viewport, { ...finger, clientX })
        fireEvent.pointerUp(viewport, { ...finger, clientX })
      }
      first.resolve(true)
      await flush()
      expect(inputs).toHaveLength(6)
      expect(viewport).toHaveFocus()
      expect(screen.queryByTestId('browser-show-keyboard')).toBeNull()
    })

    it('leaves focus alone after moving away and back before the answer', async () => {
      const { viewport } = await paintedViewport({
        textInputAt: async () => true,
      })
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerUp(viewport, finger)
      viewport.blur()
      viewport.focus()
      await flush()
      expect(viewport).toHaveFocus()
      expect(screen.queryByTestId('browser-show-keyboard')).toBeNull()
    })

    it('discards an answer when control changes before it arrives', async () => {
      const [enabled, setEnabled] = createSignal(true)
      const { viewport } = await paintedViewport({
        textInputAt: async () => true,
        get inputEnabled() {
          return enabled()
        },
      })
      fireEvent.pointerDown(viewport, finger)
      fireEvent.pointerUp(viewport, finger)
      setEnabled(false)
      setEnabled(true)
      await flush()
      expect(screen.getByTestId('browser-keyboard')).not.toHaveFocus()
      expect(screen.queryByTestId('browser-show-keyboard')).toBeNull()
    })

    it('uses the touch start when the release reports no coordinates', async () => {
      const { viewport, inputs } = await paintedViewport({
        textInputAt: async () => true,
      })
      const touch = { pointerType: 'touch', pointerId: 7 }
      fireEvent.pointerDown(viewport, { ...touch, clientX: 320, clientY: 400 })
      await flush()
      fireEvent.pointerUp(viewport, { ...touch, clientX: 0, clientY: 0 })

      expect(screen.getByTestId('browser-keyboard')).toHaveFocus()
      expect(mouseEvents(inputs)).toEqual([
        expect.objectContaining({ action: BrowserMouseAction.MOVE, x: 640, y: 400 }),
        expect.objectContaining({ action: BrowserMouseAction.DOWN, x: 640, y: 400 }),
        expect.objectContaining({ action: BrowserMouseAction.UP, x: 640, y: 400 }),
      ])
    })

    it('moves the keyboard focus to its sink on a press', async () => {
      const { viewport } = await paintedViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      expect(screen.getByTestId('browser-keyboard')).toHaveFocus()
    })

    it('sends nothing for a press, a move or a wheel before the first frame, and leaves the wheel to the host', () => {
      const { viewport, inputs } = renderViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        buttons: 1,
        clientX: 330,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 330,
        clientY: 400,
      })
      const wheel = new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 10,
        clientX: 320,
        clientY: 400,
      })
      viewport.dispatchEvent(wheel)
      expect(inputs).toEqual([])
      expect(wheel.defaultPrevented).toBe(false)
    })

    // The page area owns the wheel: a wheel over the letterbox must not
    // scroll the host either.
    it('keeps a wheel over the letterbox from the host, and sends it nowhere', async () => {
      const { viewport, inputs } = await paintedViewport()
      const wheel = new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 10,
        clientX: 320,
        clientY: 100,
      })
      viewport.dispatchEvent(wheel)
      expect(wheel.defaultPrevented).toBe(true)
      expect(inputs).toEqual([])
    })

    it('scrolls by the page height for a wheel in page mode, with the held modifiers', async () => {
      const { viewport, inputs } = await paintedViewport()
      viewport.dispatchEvent(new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 1,
        deltaMode: 2,
        shiftKey: true,
        clientX: 320,
        clientY: 400,
      }))
      expect(inputs.map(event => event.event.case === 'wheel' && [event.event.value.deltaY, event.event.value.modifiers]))
        .toEqual([
          [800, CDP_MODIFIER.shift],
        ])
    })

    it('leaves the wheel to the host while an agent controls', async () => {
      const { viewport } = await paintedViewport({ inputEnabled: false })
      const wheel = new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 10,
        clientX: 320,
        clientY: 400,
      })
      viewport.dispatchEvent(wheel)
      expect(wheel.defaultPrevented).toBe(false)
    })

    // A double click's release carries the count of its press, whatever the
    // release event states, so the page sees one double click.
    it('sends a release with the click count of its press', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        detail: 2,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        detail: 0,
        clientX: 320,
        clientY: 400,
      })
      expect(mouseEvents(inputs).map(event => [event.action, event.clickCount])).toEqual([
        [BrowserMouseAction.DOWN, 2],
        [BrowserMouseAction.UP, 2],
      ])
    })

    it('releases a drag at the content edge when the pointer leaves above the image', async () => {
      const { viewport, inputs, draw } = renderViewport()
      const image = frame(1n)
      image.offsetTop = 100
      draw(image)
      await flush()
      await flush()
      const pointer = {
        pointerType: 'mouse',
        pointerId: 1,
        clientX: 320,
        button: 0,
      }
      fireEvent.pointerDown(viewport, { ...pointer, clientY: 400, buttons: 1 })
      fireEvent.pointerUp(viewport, { ...pointer, clientY: 100, buttons: 0 })
      expect(mouseEvents(inputs)).toMatchObject([
        { action: BrowserMouseAction.DOWN, x: 640, y: 300 },
        { action: BrowserMouseAction.UP, x: 640, y: 0 },
      ])
    })

    it('releases a cancelled press once at its last point', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerCancel(viewport, { pointerType: 'mouse', pointerId: 1 })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 320,
        clientY: 400,
      })
      expect(mouseEvents(inputs)).toMatchObject([
        { action: BrowserMouseAction.DOWN, x: 640, y: 400 },
        {
          action: BrowserMouseAction.UP,
          x: 640,
          y: 400,
          clickCount: 1,
        },
      ])
    })

    it('sends no hover over the letterbox, but moves a drag that leaves the frame along its edge', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        buttons: 0,
        clientX: 100,
        clientY: 700,
      })
      expect(inputs).toEqual([])

      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 100,
        clientY: 300,
      })
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        buttons: 1,
        clientX: 100,
        clientY: 700,
      })
      const drag = mouseEvents(inputs).at(-1)!
      expect(drag.action).toBe(BrowserMouseAction.MOVE)
      expect(drag.buttons).toBe(1)
      expect(drag.x).toBe(200)
      expect(drag.y).toBeCloseTo(800, 1)
      expect(drag.y).toBeLessThan(800)
    })

    it('keeps its keyboard sink in the tab order only while the user controls', () => {
      const { result } = renderViewport()
      expect(screen.getByTestId('browser-keyboard')).toHaveAttribute('tabindex', '0')
      result.unmount()
      renderViewport({ inputEnabled: false })
      expect(screen.getByTestId('browser-keyboard')).toHaveAttribute('tabindex', '-1')
    })

    it('keeps the host\'s context menu away only while the user controls', async () => {
      const { viewport, result } = await paintedViewport()
      expect(fireEvent.contextMenu(viewport)).toBe(false)
      result.unmount()
      const locked = await paintedViewport({ inputEnabled: false })
      expect(fireEvent.contextMenu(locked.viewport)).toBe(true)
    })

    // The pane decides where focus goes, so a press neither moves it nor
    // starts a selection of the host's text.
    it('keeps a mouse press from moving the focus or selecting the host\'s text', () => {
      const { viewport } = renderViewport()
      expect(fireEvent.mouseDown(viewport)).toBe(false)
    })

    it('points a tap at Take control while an agent controls, and sends nothing', async () => {
      const { viewport, inputs, props } = await paintedViewport({ inputEnabled: false })
      fireEvent.pointerDown(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX: 320,
        clientY: 400,
      })
      expect(props.onPressWhileLocked).toHaveBeenCalledOnce()
      expect(props.textInputAt).not.toHaveBeenCalled()
      expect(inputs).toEqual([])
    })

    it('sends what an input method composes from its keyboard sink', async () => {
      const { inputs } = await paintedViewport()
      const sink = screen.getByTestId('browser-keyboard')
      sink.dispatchEvent(new CompositionEvent('compositionstart', { data: '' }))
      sink.dispatchEvent(new CompositionEvent('compositionupdate', { data: 'ㅎ' }))
      sink.dispatchEvent(new CompositionEvent('compositionend', { data: '한' }))
      expect(inputs.map(event => event.event.case)).toEqual(['composition', 'insertText'])
    })
  })

  describe('the element picker', () => {
    it('keeps the same touch choice when the stream republishes the active picker', async () => {
      const [state, publish] = createSignal({ activation: 'active', enabled: true })
      const { draw, viewport, inputs } = renderViewport({
        get picking() {
          return state().activation !== ''
        },
        get pickerActivationId() {
          return state().activation
        },
        get inputEnabled() {
          return state().enabled
        },
      })
      draw(frame(1n))
      await flush()
      tap(viewport, 320, 400)
      const button = screen.getByTestId('browser-use-element')
      publish(current => ({ ...current }))
      await flush()
      expect(screen.getByTestId('browser-use-element')).toBe(button)
      fireEvent.click(button)
      expect(mouseActions(inputs).slice(-2)).toEqual([
        [BrowserMouseAction.DOWN, 640, 400],
        [BrowserMouseAction.UP, 640, 400],
      ])
    })

    it('drops a touch choice when a new picker activation replaces it', async () => {
      const [activationId, setActivationId] = createSignal('activation-1')
      const { draw, viewport, inputs } = renderViewport({
        picking: true,
        get pickerActivationId() {
          return activationId()
        },
      })
      draw(frame(1n))
      await flush()
      const touch = {
        pointerType: 'touch',
        pointerId: 7,
        clientX: 320,
        clientY: 400,
      }
      fireEvent.pointerDown(viewport, touch)
      fireEvent.pointerUp(viewport, touch)
      expect(screen.getByTestId('browser-use-element')).toBeVisible()

      setActivationId('activation-2')
      await flush()
      expect(screen.queryByTestId('browser-use-element')).not.toBeInTheDocument()
      expect(mouseEvents(inputs).map(event => event.action)).toEqual([BrowserMouseAction.MOVE])
    })

    /** A painted viewport whose picker runs while `picking` holds. */
    async function pickingViewport(painted: BrowserMediaFrame = frame(1n)) {
      const [picking, setPicking] = createSignal(true)
      const [active, setActive] = createSignal(true)
      const [inputEnabled, setInputEnabled] = createSignal(true)
      let draw: ((delivery: BrowserFrameDelivery) => void) | undefined
      const inputs: BrowserInputEvent[] = []
      render(() => (
        <BrowserViewport
          active={active()}
          previewKey="test-preview"
          streamPaused={false}
          fitToPane={false}
          inputEnabled={inputEnabled()}
          picking={picking()}
          pickerActivationId="activation-1"
          frameRef={(fn) => {
            draw = fn
          }}
          onFrameDone={vi.fn()}
          onViewSize={vi.fn()}
          onInput={event => inputs.push(event)}
          page={testPage}
          textInputAt={vi.fn().mockResolvedValue(false)}
          onPressWhileLocked={vi.fn()}
          onCopy={vi.fn()}
        />
      ))
      draw?.(deliver(painted))
      await flush()
      await flush()
      return {
        viewport: screen.getByTestId('browser-viewport'),
        inputs,
        setPicking,
        setActive,
        setInputEnabled,
      }
    }

    function tap(viewport: HTMLElement, clientX: number, clientY: number) {
      fireEvent.pointerDown(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX,
        clientY,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX,
        clientY,
      })
    }

    function mouseActions(inputs: BrowserInputEvent[]) {
      return inputs.map(event => event.event.case === 'mouse' && [
        event.event.value.action,
        event.event.value.x,
        event.event.value.y,
      ])
    }

    it('clears the picker hover once when the mouse moves into the letterbox', async () => {
      const { viewport, inputs } = await pickingViewport()
      const mouse = { pointerType: 'mouse', pointerId: 1, clientX: 320 }
      fireEvent.pointerMove(viewport, { ...mouse, clientY: 400 })
      fireEvent.pointerMove(viewport, { ...mouse, clientY: 100 })
      fireEvent.pointerMove(viewport, { ...mouse, clientY: 90 })
      fireEvent.pointerLeave(viewport, { ...mouse, clientY: -1 })
      fireEvent.pointerMove(viewport, { ...mouse, clientY: 400 })
      expect(inputs.map(input => input.event.case)).toEqual(['mouse', 'pickerPointerLeave', 'mouse'])
      expect(inputs[1]?.event).toEqual({ case: 'pickerPointerLeave', value: 'activation-1' })
    })

    it('clears the picker hover on a direct viewport exit', async () => {
      const { viewport, inputs } = await pickingViewport()
      const mouse = { pointerType: 'mouse', pointerId: 1 }
      fireEvent.pointerMove(viewport, { ...mouse, clientX: 320, clientY: 400 })
      fireEvent.pointerLeave(viewport, { ...mouse, clientX: -1, clientY: 400 })
      fireEvent.pointerLeave(viewport, { ...mouse, clientX: -2, clientY: 400 })
      expect(inputs.map(input => input.event.case)).toEqual(['mouse', 'pickerPointerLeave'])
    })

    it('keeps the touch choice when the mouse pointer leaves', async () => {
      const { viewport, inputs } = await pickingViewport()
      const mouse = { pointerType: 'mouse', pointerId: 1 }
      fireEvent.pointerMove(viewport, { ...mouse, clientX: 320, clientY: 400 })
      tap(viewport, 160, 300)
      fireEvent.pointerLeave(viewport, { ...mouse, clientX: -1, clientY: 400 })
      expect(inputs.map(input => input.event.case)).toEqual(['mouse', 'mouse'])
      expect(screen.getByTestId('browser-use-element')).toBeInTheDocument()
    })

    it('sends only a move for a tap, and shows Use this element at it', async () => {
      const { viewport, inputs } = await pickingViewport()
      tap(viewport, 320, 400)
      expect(mouseActions(inputs)).toEqual([
        [BrowserMouseAction.MOVE, 640, 400],
      ])
      const button = screen.getByTestId('browser-use-element')
      expect(button).toHaveTextContent('Use This Element')
      // Above the finger, centered on it.
      expect(button.style.left).toBe('320px')
      expect(button.style.top).toBe('352px')
    })

    it('clicks the tapped element when Use this element is pressed, then hides it', async () => {
      const { viewport, inputs } = await pickingViewport()
      tap(viewport, 320, 400)
      tap(viewport, 160, 300)
      inputs.length = 0
      fireEvent.click(screen.getByTestId('browser-use-element'))
      // The second tap chose the element: (160, 300) in the pane is (320, 200) in the page.
      expect(mouseActions(inputs)).toEqual([
        [BrowserMouseAction.MOVE, 320, 200],
        [BrowserMouseAction.DOWN, 320, 200],
        [BrowserMouseAction.UP, 320, 200],
      ])
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
    })

    it('keeps a press on Use this element away from the page', async () => {
      const { viewport, inputs } = await pickingViewport()
      tap(viewport, 320, 400)
      inputs.length = 0
      const button = screen.getByTestId('browser-use-element')
      fireEvent.pointerDown(button, {
        pointerType: 'touch',
        pointerId: 8,
        clientX: 320,
        clientY: 352,
      })
      fireEvent.pointerUp(button, {
        pointerType: 'touch',
        pointerId: 8,
        clientX: 320,
        clientY: 352,
      })
      expect(inputs).toEqual([])
    })

    it('keeps Use this element inside the pane at its side', async () => {
      const { viewport } = await pickingViewport()
      tap(viewport, 630, 250)
      const button = screen.getByTestId('browser-use-element')
      expect(button.style.left).toBe('568px')
      expect(button.style.top).toBe('202px')
    })

    it('shows Use this element below a tap at the top edge', async () => {
      // A 640x800 page fills the 640x800 pane, so its top row is the pane's.
      vi.mocked(createImageBitmap).mockResolvedValueOnce({
        width: 640,
        height: 800,
        close: vi.fn(),
      } as ImageBitmap)
      const { viewport } = await pickingViewport(frame(1n, {
        deviceWidth: 640,
        deviceHeight: 800,
        pageScaleFactor: 1,
      }))
      tap(viewport, 30, 40)
      const button = screen.getByTestId('browser-use-element')
      expect(button.style.left).toBe('72px')
      expect(button.style.top).toBe('88px')
    })

    // The tapped element is a choice on the page that the user controls now.
    it('hides Use this element when an agent takes control, and keeps it hidden after the user takes it back', async () => {
      const { viewport, inputs, setInputEnabled } = await pickingViewport()
      tap(viewport, 320, 400)
      setInputEnabled(false)
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
      setInputEnabled(true)
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
      expect(mouseActions(inputs)).toEqual([
        [BrowserMouseAction.MOVE, 640, 400],
      ])
    })

    it('hides Use this element when the tab leaves the screen', async () => {
      const { viewport, setActive } = await pickingViewport()
      tap(viewport, 320, 400)
      setActive(false)
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
    })

    it('moves Use this element to the newest tap', async () => {
      const { viewport } = await pickingViewport()
      tap(viewport, 320, 400)
      tap(viewport, 200, 500)
      const buttons = screen.getAllByTestId('browser-use-element')
      expect(buttons).toHaveLength(1)
      expect(buttons[0]!.style.left).toBe('200px')
      expect(buttons[0]!.style.top).toBe('452px')
    })

    it('keeps Use this element inside the pane at its left side', async () => {
      const { viewport } = await pickingViewport()
      tap(viewport, 10, 300)
      expect(screen.getByTestId('browser-use-element').style.left).toBe('72px')
    })

    it('sends nothing for a tap in the letterbox while picking, and shows no Use this element', async () => {
      const { viewport, inputs } = await pickingViewport()
      tap(viewport, 320, 100)
      expect(inputs).toEqual([])
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
    })

    // A mouse can hover, so the picker takes its click as Chromium's inspect
    // mode does; only a finger needs Use this element.
    it('sends a mouse click while picking, and shows no Use this element', async () => {
      const { viewport, inputs } = await pickingViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 320,
        clientY: 400,
      })
      expect(mouseActions(inputs)).toEqual([
        [BrowserMouseAction.DOWN, 640, 400],
        [BrowserMouseAction.UP, 640, 400],
      ])
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
    })

    it('hides Use this element when the picker stops, and clicks a tap again', async () => {
      const { viewport, inputs, setPicking } = await pickingViewport()
      tap(viewport, 320, 400)
      setPicking(false)
      expect(screen.queryByTestId('browser-use-element')).toBeNull()
      inputs.length = 0
      tap(viewport, 320, 400)
      expect(mouseActions(inputs)).toEqual([
        [BrowserMouseAction.MOVE, 640, 400],
        [BrowserMouseAction.DOWN, 640, 400],
        [BrowserMouseAction.UP, 640, 400],
      ])
    })
  })

  it('scales page-mode wheel deltas by CSS page height accounting for zoom and offsetTop', async () => {
    const { draw, inputs, viewport } = renderViewport()
    draw(frame(1n, {
      deviceWidth: 1280,
      deviceHeight: 840,
      pageScaleFactor: 2,
      offsetTop: 40,
    }))
    await flush()
    await flush()
    const wheel = new WheelEvent('wheel', {
      bubbles: true,
      cancelable: true,
      clientX: 320,
      clientY: 400,
      deltaX: 0,
      deltaY: 1,
      deltaMode: 2,
    })
    viewport.dispatchEvent(wheel)
    expect(inputs).toHaveLength(1)
    const sent = inputs[0]!
    expect(sent.event.case).toBe('wheel')
    if (sent.event.case === 'wheel')
      expect(sent.event.value.deltaY).toBe(400)
  })

  it('clears geometryRef and painted geometry on unmount', async () => {
    const geometryRef = vi.fn()
    const { draw, result } = renderViewport({ geometryRef })
    draw(frame(1n))
    await flush()
    await flush()
    const reader = geometryRef.mock.calls[0]![0] as () => { drawn: unknown, metrics: unknown }
    expect(reader().drawn).not.toBeNull()
    expect(reader().metrics).toBeDefined()

    result.unmount()
    expect(geometryRef).toHaveBeenLastCalledWith(undefined)
    expect(reader().drawn).toBeNull()
    expect(reader().metrics).toBeUndefined()
  })

  it('resets the WKWebView IME buffer when clicking another field without blurring the textarea', async () => {
    const { draw, inputs, viewport } = renderViewport()
    draw(frame(1n))
    await flush()
    await flush()
    const textarea = screen.getByTestId('browser-keyboard') as HTMLTextAreaElement
    textarea.focus()
    textarea.value = 'old'
    textarea.dispatchEvent(new InputEvent('input', { bubbles: true }))
    inputs.length = 0

    // Click a different remote field while textarea remains focused.
    fireEvent.pointerDown(viewport, {
      pointerType: 'mouse',
      pointerId: 1,
      button: 0,
      buttons: 1,
      clientX: 320,
      clientY: 400,
    })
    inputs.length = 0

    textarea.value = 'new'
    textarea.dispatchEvent(new InputEvent('input', { bubbles: true }))
    const sentCases = inputs.map(ev => ev.event.case)
    expect(sentCases).toEqual(['insertText'])
  })

  it('does not call getBoundingClientRect synchronously on every pointer move', async () => {
    const { draw, viewport } = renderViewport()
    draw(frame(1n))
    await flush()
    await flush()
    const getRect = vi.mocked(HTMLElement.prototype.getBoundingClientRect)
    getRect.mockClear()

    for (let i = 0; i < 10; i++) {
      fireEvent.pointerMove(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        clientX: 200 + i,
        clientY: 400,
      })
    }
    expect(getRect).toHaveBeenCalledTimes(0)
  })

  it('clears picker hover state when streamPaused activates during picking', async () => {
    const [streamPaused, setStreamPaused] = createSignal(false)
    const { draw, inputs, viewport } = renderViewport({
      picking: true,
      pickerActivationId: 'act-1',
      get streamPaused() {
        return streamPaused()
      },
    })
    draw(frame(1n))
    await flush()
    await flush()
    fireEvent.pointerMove(viewport, {
      pointerType: 'mouse',
      pointerId: 1,
      clientX: 320,
      clientY: 400,
    })
    inputs.length = 0

    // Pausing the stream must clear activePicker (and pickerHover), so a subsequent
    // live frame + pointerLeave does not emit a stale hover-leave for the pre-pause hover.
    setStreamPaused(true)
    await flush()
    setStreamPaused(false)
    draw(frame(2n))
    await flush()
    await flush()
    fireEvent.pointerLeave(viewport, {
      pointerType: 'mouse',
      pointerId: 1,
    })
    expect(inputs).toHaveLength(0)
  })

  it('ignores mouse side buttons 3 and 4 on pointerdown and pointerup without capturing pointer, focusing keyboard, or emitting input', async () => {
    const { draw, inputs, viewport } = renderViewport()
    draw(frame(1n))
    await flush()
    await flush()
    inputs.length = 0

    const outside = document.createElement('button')
    outside.textContent = 'Outside control'
    document.body.append(outside)
    try {
      outside.focus()
      expect(document.activeElement).toBe(outside)

      const setPointerCapture = vi.fn()
      viewport.setPointerCapture = setPointerCapture

      for (const button of [3, 4]) {
        fireEvent.pointerDown(viewport, {
          pointerType: 'mouse',
          pointerId: 1,
          button,
          clientX: 320,
          clientY: 400,
        })
        fireEvent.pointerUp(viewport, {
          pointerType: 'mouse',
          pointerId: 1,
          button,
          clientX: 320,
          clientY: 400,
        })
      }

      expect(setPointerCapture).not.toHaveBeenCalled()
      expect(document.activeElement).not.toBe(screen.getByTestId('browser-keyboard'))
      expect(document.activeElement).toBe(outside)
      expect(inputs).toHaveLength(0)
    }
    finally {
      outside.remove()
    }
  })
})
