import type { BrowserViewportGeometry, BrowserViewportProps } from './BrowserViewport'
import type { BrowserFrame, BrowserInputEvent } from '~/generated/proto/leapmux/v1/browser_pb'
import type { BrowserFrameInfo } from '~/stores/browser.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BrowserFrameSchema, BrowserKeyAction, BrowserMouseAction } from '~/generated/proto/leapmux/v1/browser_pb'
import { deferred, flush } from '~/test-support/async'
import { CDP_MODIFIER } from './browserInput'
import { BrowserViewport } from './BrowserViewport'

/** The bitmaps that `createImageBitmap` handed out, so a test can see each one closed. */
let bitmaps: Array<{ close: ReturnType<typeof vi.fn> }>
let context: { clearRect: ReturnType<typeof vi.fn>, drawImage: ReturnType<typeof vi.fn>, imageSmoothingQuality: string }

beforeEach(() => {
  bitmaps = []
  vi.stubGlobal('createImageBitmap', vi.fn(async () => {
    const bitmap = {
      width: 1280,
      height: 800,
      close: vi.fn(),
    }
    bitmaps.push(bitmap)
    return bitmap
  }))
  context = {
    clearRect: vi.fn(),
    drawImage: vi.fn(),
    imageSmoothingQuality: 'low',
  }
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as unknown as CanvasRenderingContext2D)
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
function frame(seq: bigint): BrowserFrame {
  return create(BrowserFrameSchema, {
    seq,
    pageId: 'p1',
    jpeg: new Uint8Array([0xFF, 0xD8, 0xFF]),
    deviceWidth: 1280,
    deviceHeight: 800,
    pageScaleFactor: 1,
  })
}

function renderViewport(overrides: Partial<BrowserViewportProps> = {}) {
  let draw: ((frame: BrowserFrame) => void) | undefined
  const inputs: BrowserInputEvent[] = []
  const props: BrowserViewportProps = {
    active: true,
    inputEnabled: true,
    picking: false,
    frameRef: (fn) => {
      draw = fn
    },
    onFrameDone: vi.fn<(frame: BrowserFrameInfo, painted: boolean) => void>(),
    onViewSize: vi.fn(),
    onInput: event => inputs.push(event),
    onPressWhileLocked: vi.fn(),
    onCopy: vi.fn(),
    ...overrides,
  }
  const result = render(() => <BrowserViewport {...props} />)
  const viewport = screen.getByTestId('browser-viewport')
  return {
    props,
    inputs,
    viewport,
    result,
    draw: (f: BrowserFrame) => {
      if (!draw)
        throw new Error('the viewport took no draw function')
      draw(f)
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
    expect(vi.mocked(props.onFrameDone).mock.calls[0]![0]).not.toHaveProperty('jpeg')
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
    expect(vi.mocked(props.onFrameDone).mock.calls.map(call => call[0].seq)).toEqual([1n, 2n])
    expect(viewport).toHaveAttribute('data-frame-seq', '2')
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

  it('decodes nothing while not active, and answers each frame', async () => {
    const { draw, props } = renderViewport({ active: false })
    draw(frame(1n))
    await flush()
    expect(createImageBitmap).not.toHaveBeenCalled()
    expect(props.onFrameDone).toHaveBeenCalledWith(expect.objectContaining({ seq: 1n }), false)
  })

  it('keeps no frame and no pixels once it stops being active', async () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const [active, setActive] = createSignal(true)
    let draw: ((frame: BrowserFrame) => void) | undefined
    render(() => (
      <BrowserViewport
        active={active()}
        inputEnabled
        picking={false}
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={() => {}}
        onViewSize={() => {}}
        onInput={() => {}}
        onPressWhileLocked={() => {}}
        onCopy={() => {}}
      />
    ))
    draw!(frame(1n))
    await flush()
    await flush()
    const viewport = screen.getByTestId('browser-viewport')
    expect(viewport).toHaveAttribute('data-frame-seq', '1')

    setActive(false)
    expect(viewport).not.toHaveAttribute('data-frame-seq')
    const canvas = viewport.querySelector('canvas')!
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)

    // No bytes stayed to draw again: a resize after it shows again decodes nothing.
    setActive(true)
    FakeResizeObserver.instances[0]!.fire()
    await flush()
    await flush()
    expect(createImageBitmap).toHaveBeenCalledOnce()
    expect(viewport).not.toHaveAttribute('data-frame-seq')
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

    it('reads a device pixel ratio of 0 as 1', () => {
      vi.stubGlobal('devicePixelRatio', 0)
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
    draw(frame(1n))
    await flush()
    await flush()
    vi.mocked(createImageBitmap).mockReturnValueOnce(decoding.promise as unknown as Promise<ImageBitmap>)
    draw(frame(2n))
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
    expect(vi.mocked(props.onFrameDone).mock.calls.map(call => call[0].seq)).toEqual([1n])
  })

  // The bitmap that finished decoding after the tab left the screen is not
  // drawn, but its frame is answered, so the Worker keeps sending.
  it('drops a frame that finishes decoding after it stops being active, and answers it', async () => {
    const [active, setActive] = createSignal(true)
    const decoding = deferred<{ width: number, height: number, close: ReturnType<typeof vi.fn> }>()
    vi.mocked(createImageBitmap).mockReturnValueOnce(decoding.promise as unknown as Promise<ImageBitmap>)
    let draw: ((frame: BrowserFrame) => void) | undefined
    const onFrameDone = vi.fn<(frame: BrowserFrameInfo, painted: boolean) => void>()
    render(() => (
      <BrowserViewport
        active={active()}
        inputEnabled
        picking={false}
        frameRef={(fn) => {
          draw = fn
        }}
        onFrameDone={onFrameDone}
        onViewSize={() => {}}
        onInput={() => {}}
        onPressWhileLocked={() => {}}
        onCopy={() => {}}
      />
    ))
    draw!(frame(1n))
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

    it('turns a one-finger swipe into wheel input that scrolls with the finger', async () => {
      const { viewport, inputs } = await paintedViewport()
      fireEvent.pointerDown(viewport, {
        pointerType: 'touch',
        pointerId: 7,
        clientX: 320,
        clientY: 500,
      })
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
    })

    it('turns a tap into a click', async () => {
      const { viewport, inputs } = await paintedViewport()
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
      expect(inputs.map(event => event.event.case === 'mouse' && event.event.value.action))
        .toEqual([BrowserMouseAction.MOVE, BrowserMouseAction.DOWN, BrowserMouseAction.UP])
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

    it('sends no release after the pointer is cancelled', async () => {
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
      expect(mouseEvents(inputs).map(event => event.action)).toEqual([BrowserMouseAction.DOWN])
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

  describe('the touch picker', () => {
    /** A painted viewport whose picker runs while `picking` holds. */
    async function pickingViewport(painted: BrowserFrame = frame(1n)) {
      const [picking, setPicking] = createSignal(true)
      const [active, setActive] = createSignal(true)
      const [inputEnabled, setInputEnabled] = createSignal(true)
      let draw: ((frame: BrowserFrame) => void) | undefined
      const inputs: BrowserInputEvent[] = []
      render(() => (
        <BrowserViewport
          active={active()}
          inputEnabled={inputEnabled()}
          picking={picking()}
          frameRef={(fn) => {
            draw = fn
          }}
          onFrameDone={vi.fn()}
          onViewSize={vi.fn()}
          onInput={event => inputs.push(event)}
          onPressWhileLocked={vi.fn()}
          onCopy={vi.fn()}
        />
      ))
      draw?.(painted)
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

    it('sends only a move for a tap, and shows Use this element at it', async () => {
      const { viewport, inputs } = await pickingViewport()
      tap(viewport, 320, 400)
      expect(mouseActions(inputs)).toEqual([
        [BrowserMouseAction.MOVE, 640, 400],
      ])
      const button = screen.getByTestId('browser-use-element')
      expect(button).toHaveTextContent('Use this element')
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
      const { viewport } = await pickingViewport(create(BrowserFrameSchema, {
        seq: 1n,
        pageId: 'p1',
        jpeg: new Uint8Array([0xFF, 0xD8, 0xFF]),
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
})
