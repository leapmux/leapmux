import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ComponentProps } from 'solid-js'
import type { ComputerViewportImperative } from './ComputerViewport'
import type { MediaCursorUpdateSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createMemo, createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ComputerBlockedReason, ComputerDisplaySchema, ComputerModifier } from '~/generated/proto/leapmux/v1/computer_pb'
import { MediaCodec, MediaPacketSchema, StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'
import * as platform from '~/lib/shortcuts/platform'
import { deferred, flush, settle } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { flatInput } from '~/test-support/computerInput'
import * as styles from './ComputerPane.css'
import { ComputerViewport } from './ComputerViewport'

vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  showWarnToast: vi.fn(),
}))

afterEach(() => {
  vi.clearAllMocks()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

type ViewportOverrides = Partial<Pick<ComponentProps<typeof ComputerViewport>, 'agentControls' | 'cleared' | 'displays' | 'hoverPick' | 'inputEnabled' | 'interruption' | 'scaleMode'>>

const MAIN_DISPLAY = create(ComputerDisplaySchema, { displayId: 'main', logicalWidth: 800, logicalHeight: 600 })

async function mountViewport(mode: 'viewer' | 'locked' | 'picker', dpr = 1, captureShortcuts = false, initial: ViewportOverrides = {}) {
  vi.stubGlobal('devicePixelRatio', dpr)
  const { context } = installBrowserCanvasStubs({ width: 800 * dpr, height: 600 * dpr })
  const [active, setActive] = createSignal(true)
  const [overrides, setOverrides] = createStore<ViewportOverrides>(initial)
  const bounds = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 800, 600))
  let api: ComputerViewportImperative | undefined
  const input = vi.fn()
  const wake = vi.fn()
  const release = vi.fn()
  const takeover = vi.fn()
  const hover = vi.fn()
  const pick = vi.fn()
  const feedback = vi.fn()
  const telemetry = vi.fn()
  const bubble = vi.fn()
  render(() => {
    const pickerScope = createMemo(() => active() && mode === 'picker' ? {} : undefined)
    return (
      <div onPointerDown={bubble} onPointerUp={bubble} onPointerMove={bubble}>
        <ComputerViewport
          active={active()}
          cleared={overrides.cleared ?? false}
          clearedMessage={undefined}
          interruption={overrides.interruption}
          privateEntry={false}
          agentControls={overrides.agentControls ?? true}
          scaleMode={overrides.scaleMode ?? 'fit'}
          displays={overrides.displays ?? [MAIN_DISPLAY]}
          inputEnabled={overrides.inputEnabled ?? mode === 'viewer'}
          picking={mode === 'picker'}
          pickerScope={pickerScope()}
          hoverPick={overrides.hoverPick}
          captureShortcuts={captureShortcuts}
          keycapHudEnabled={false}
          viewportRef={(value) => { api = value }}
          onViewSize={vi.fn()}
          onMediaFeedback={feedback}
          onTelemetry={telemetry}
          onInput={input}
          onWake={wake}
          onPressWhileLocked={takeover}
          onPickerHover={hover}
          onPickerHoverLeave={vi.fn()}
          onPickPoint={pick}
          onPickRegion={pick}
          onReleaseShortcutCapture={release}
        />
      </div>
    )
  })
  const pane = screen.getByTestId('computer-viewport')
  const capture = vi.fn()
  pane.setPointerCapture = capture
  type Packet = NonNullable<MessageInitShape<typeof MediaPacketSchema>['packet']>
  const deliver = async (packet: Packet, streamEpoch = 1) => {
    api!.handleMedia({ isCurrent: () => true, streamEpoch, packet: create(MediaPacketSchema, { packet }) })
    await flush()
  }
  const drawFrame = (value: Extract<Packet, { case: 'video' }>['value'], streamEpoch = 1) => deliver({ case: 'video', value: {
    logicalWidth: 800,
    logicalHeight: 600,
    displayId: 'main',
    codec: MediaCodec.JPEG,
    data: new Uint8Array([1]),
    ...value,
  } }, streamEpoch)
  await drawFrame({ seq: 1n })
  context.drawImage.mockClear()
  feedback.mockClear()
  function pointer(type: string, button: number, buttons: number, x = 100, init: PointerEventInit = {}) {
    return pane.dispatchEvent(new PointerEvent(type, {
      button,
      buttons,
      clientX: x,
      clientY: 100,
      pointerId: 1,
      bubbles: true,
      cancelable: true,
      ...init,
    }))
  }
  /** What the viewport sent, without the parts that every action repeats. */
  const actions = () => input.mock.calls.map(([event]) => flatInput(event))
  return { actions, api: api!, bounds, deliver, drawFrame, input, wake, release, setOverrides, takeover, hover, pick, bubble, capture, pointer, feedback, telemetry, context, pane, setActive }
}

describe('ComputerViewport', () => {
  it('measures the frame rate between pictures and excludes the wait for the first one', async () => {
    vi.spyOn(performance, 'now').mockReturnValue(0)
    const { api, drawFrame, telemetry } = await mountViewport('viewer')
    expect(telemetry).toHaveBeenLastCalledWith(expect.objectContaining({ fps: 0 }))
    vi.mocked(performance.now).mockReturnValue(500)
    await drawFrame({ seq: 2n })
    vi.mocked(performance.now).mockReturnValue(1000)
    await drawFrame({ seq: 3n })
    expect(telemetry).toHaveBeenLastCalledWith(expect.objectContaining({ fps: 2 }))

    api.handleClearFrame({ sessionGeneration: 2n, reason: ComputerBlockedReason.LOCAL_KILL_SWITCH, message: '', streamEnded: false })
    vi.mocked(performance.now).mockReturnValue(9000)
    await drawFrame({ seq: 4n, sessionGeneration: 2n })
    expect(telemetry).toHaveBeenLastCalledWith(expect.objectContaining({ fps: 0 }))
  })

  it('forwards one press per captured history chord and keeps the release chord local', async () => {
    const { input, release } = await mountViewport('viewer', 1, true)
    const sink = screen.getByLabelText('Remote desktop keyboard input')
    const press = (key: string, mods: KeyboardEventInit) => sink.dispatchEvent(new KeyboardEvent('keydown', {
      key,
      ...mods,
      bubbles: true,
      cancelable: true,
    }))
    press('Meta', { metaKey: true })
    expect(press('[', { metaKey: true })).toBe(false)
    press('Alt', { altKey: true })
    expect(press('ArrowRight', { altKey: true })).toBe(false)
    press('Control', { ctrlKey: true })
    press('Alt', { ctrlKey: true, altKey: true })
    const releaseMods = { ctrlKey: true, altKey: true, shiftKey: true }
    press('Shift', releaseMods)
    expect(press('Escape', releaseMods)).toBe(false)
    expect(release).toHaveBeenCalledOnce()
    expect(input.mock.calls).toEqual([
      [{ case: 'press', value: { key: '[', modifiers: [ComputerModifier.META] } }],
      [{ case: 'press', value: { key: 'ArrowRight', modifiers: [ComputerModifier.ALT] } }],
    ])
  })

  it.each(['video', 'stillPatch'] as const)('discards a pending inline %s across a same-generation clear and resume', async (kind) => {
    const { api, pane, context, feedback } = await mountViewport('viewer')
    const stale = deferred<ImageBitmap>()
    const staleClose = vi.fn()
    const freshClose = vi.fn()
    vi.stubGlobal('createImageBitmap', vi.fn()
      .mockImplementationOnce(() => stale.promise)
      .mockResolvedValueOnce({ width: 800, height: 600, close: freshClose }))
    api.handleMedia({
      isCurrent: () => true,
      streamEpoch: 1,
      packet: create(MediaPacketSchema, {
        packet: kind === 'video'
          ? { case: 'video', value: { seq: 2n, sessionGeneration: 2n, codec: MediaCodec.JPEG, data: new Uint8Array([1]) } }
          : { case: 'stillPatch', value: { seq: 2n, sessionGeneration: 2n, format: StillImageFormat.PNG, image: new Uint8Array([1]) } },
      }),
    })
    api.handleClearFrame({
      sessionGeneration: 2n,
      reason: ComputerBlockedReason.LOCAL_KILL_SWITCH,
      message: 'Stopped',
      streamEnded: false,
    })
    api.handleMedia({
      isCurrent: () => true,
      streamEpoch: 1,
      packet: create(MediaPacketSchema, {
        packet: { case: 'video', value: { seq: 3n, sessionGeneration: 2n, codec: MediaCodec.JPEG, data: new Uint8Array([2]) } },
      }),
    })
    await flush()
    stale.resolve({ width: 800, height: 600, close: staleClose } as ImageBitmap)
    await flush()
    expect(context.drawImage).toHaveBeenCalledOnce()
    expect(pane).toHaveAttribute('data-frame-seq', '3')
    expect(feedback.mock.calls).toEqual([[expect.objectContaining({ lastDecodedSeq: 3n })]])
    expect(staleClose).toHaveBeenCalledOnce()
    expect(freshClose).toHaveBeenCalledOnce()
  })

  it('maps a clipped drag through the drawn rectangle to canvas pixels', async () => {
    const { context, pick } = await mountViewport('picker', 2)
    const canvas = screen.getByTestId('computer-canvas') as HTMLCanvasElement
    const png = new Uint8Array([0x89, 0x50])
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((callback) => {
      callback(new Blob([png], { type: 'image/png' }))
    })
    const pane = screen.getByTestId('computer-viewport')
    for (const [type, x, y] of [['pointerdown', -100, 100], ['pointerup', 300, 250]] as const) {
      pane.dispatchEvent(new PointerEvent(type, {
        button: 0,
        clientX: x,
        clientY: y,
        bubbles: true,
        cancelable: true,
      }))
    }
    await settle()
    expect(context.drawImage).toHaveBeenLastCalledWith(canvas, 0, 200, 600, 300, 0, 0, 600, 300)
    expect(pick).toHaveBeenCalledOnce()
    expect(pick).toHaveBeenCalledWith({ x: 0, y: 100, width: 300, height: 150 }, png, 'main')
  })

  it('discards a completed region crop after the pane loses visibility', async () => {
    const { pane, setActive, pick } = await mountViewport('picker')
    let complete: BlobCallback | undefined
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((callback) => {
      complete = callback
    })
    for (const [type, x, y] of [['pointerdown', 100, 100], ['pointerup', 300, 250]] as const) {
      pane.dispatchEvent(new PointerEvent(type, {
        button: 0,
        clientX: x,
        clientY: y,
        bubbles: true,
        cancelable: true,
      }))
    }
    expect(complete).toBeDefined()
    setActive(false)
    setActive(true)
    complete?.(new Blob([new Uint8Array([1])], { type: 'image/png' }))
    await settle()
    expect(pick).not.toHaveBeenCalled()
  })

  it.each([
    ['one warning for a region that the browser cannot encode', 100, 300, 1, false],
    ['no warning for a region beside the picture', -10, -400, 0, false],
    ['no warning when the pane left the screen during the capture', 100, 300, 0, true],
  ])('gives %s', async (_name, startX, endX, warnings, leaves) => {
    const { showWarnToast } = await import('~/components/common/Toast')
    const { pick, pointer, setActive } = await mountViewport('picker')
    let complete: BlobCallback | undefined
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((callback) => {
      complete = callback
    })
    pointer('pointerdown', 0, 1, startX)
    pointer('pointerup', 0, 0, endX, { clientY: 250 })
    if (leaves)
      setActive(false)
    complete?.(null)
    await settle()
    expect(showWarnToast).toHaveBeenCalledTimes(warnings)
    expect(pick).not.toHaveBeenCalled()
  })

  it.each([3, 4])('leaves history button %i to local navigation in every input mode', async (button) => {
    const mask = 1 << button
    for (const mode of ['viewer', 'locked', 'picker'] as const) {
      const { actions, input, takeover, hover, pick, bubble, capture, pointer } = await mountViewport(mode)
      const focus = document.activeElement
      expect(pointer('pointerdown', button, mask)).toBe(true)
      expect(pointer('pointermove', -1, mask)).toBe(true)
      expect(pointer('pointerup', button, 0)).toBe(true)
      expect(input).not.toHaveBeenCalled()
      expect(takeover).not.toHaveBeenCalled()
      expect(hover).not.toHaveBeenCalled()
      expect(pick).not.toHaveBeenCalled()
      expect(capture).not.toHaveBeenCalled()
      expect(document.activeElement).toBe(focus)
      expect(bubble).toHaveBeenCalledTimes(3)

      pointer('pointerdown', 0, 1)
      if (mode === 'picker') {
        pointer('pointerup', button, 1)
        expect(pick).not.toHaveBeenCalled()
      }
      pointer('pointerup', 0, 0)
      if (mode === 'viewer')
        expect(actions()).toEqual([['mouseDown', 100, 100, 'left'], ['mouseUp', 100, 100, 'left']])
      else if (mode === 'locked')
        expect(takeover).toHaveBeenCalledOnce()
      else
        expect(pick).toHaveBeenCalledOnce()
      cleanup()
    }
  })

  it('preserves ordinary hover, mixed drags and auxiliary and secondary clicks', async () => {
    const { actions, pointer } = await mountViewport('viewer')
    pointer('pointermove', -1, 24)
    pointer('pointermove', -1, 0)
    pointer('pointermove', -1, 9)
    pointer('pointerdown', 1, 4)
    pointer('pointerup', 1, 0)
    pointer('pointerdown', 2, 2, 200)
    pointer('pointerup', 2, 0, 200)
    expect(actions().map(([event, , , button]) => [event, button])).toEqual([
      ['move', undefined],
      ['move', undefined],
      ['mouseDown', 'middle'],
      ['mouseUp', 'middle'],
      ['mouseDown', 'right'],
      ['mouseUp', 'right'],
    ])
  })

  it('sends no click for a button that the desktop does not know', async () => {
    const { capture, input, pointer } = await mountViewport('viewer')
    expect(pointer('pointerdown', 5, 32)).toBe(true)
    pointer('pointerup', 5, 0)
    expect(input).not.toHaveBeenCalled()
    expect(capture).not.toHaveBeenCalled()
  })

  // The desktop knows which buttons are down, so a move does not repeat them.
  it('drags with a pressed button, and releases it on the picture', async () => {
    const { actions, pointer } = await mountViewport('viewer')
    pointer('pointerdown', 0, 1)
    pointer('pointermove', -1, 1, 300)
    pointer('pointermove', -1, 1, 900)
    pointer('pointerup', 0, 0, 900)
    expect(actions()).toEqual([
      ['mouseDown', 100, 100, 'left'],
      ['move', 300, 100, undefined],
      ['move', 799, 100, undefined],
      ['mouseUp', 799, 100, 'left'],
    ])
  })

  it('presses and releases a second button that the browser reports as a move', async () => {
    const { actions, pointer } = await mountViewport('viewer')
    pointer('pointerdown', 0, 1)
    pointer('pointermove', 2, 3)
    pointer('pointermove', 0, 2)
    pointer('pointerup', 2, 0)
    expect(actions().map(([kind, , , button]) => [kind, button])).toEqual([
      ['mouseDown', 'left'],
      ['mouseDown', 'right'],
      ['move', undefined],
      ['mouseUp', 'left'],
      ['move', undefined],
      ['mouseUp', 'right'],
    ])
  })

  it('releases a button whose release the browser never reported', async () => {
    const { actions, pointer } = await mountViewport('viewer')
    pointer('pointerdown', 0, 1)
    pointer('pointermove', -1, 0, 200)
    expect(actions()).toEqual([
      ['mouseDown', 100, 100, 'left'],
      ['mouseUp', 200, 100, 'left'],
      ['move', 200, 100, undefined],
    ])
  })

  it('keeps a drag alive while Back is pressed and released beside it', async () => {
    const { actions, pointer } = await mountViewport('viewer')
    pointer('pointerdown', 0, 1)
    pointer('pointermove', 3, 9)
    pointer('pointermove', 0, 8)
    pointer('pointerup', 3, 0)
    expect(actions()).toEqual([['mouseDown', 100, 100, 'left'], ['mouseUp', 100, 100, 'left']])
  })

  it.each([
    ['a cancelled pointer', ({ pointer }) => pointer('pointercancel', 0, 0)],
    ['a lost capture', ({ pointer }) => pointer('lostpointercapture', 0, 0)],
    ['a window that loses the focus', () => window.dispatchEvent(new Event('blur'))],
    ['the end of the control', ({ setOverrides }) => setOverrides('inputEnabled', false)],
    ['a pause', ({ setOverrides }) => setOverrides('cleared', true)],
    ['an interruption of the system', ({ setOverrides }) => setOverrides('interruption', 'The display sleeps.')],
    ['a pane that leaves the screen', ({ setActive }) => setActive(false)],
    ['a frame that the Worker cleared', ({ api }) => api.handleClearFrame({ sessionGeneration: 2n, reason: ComputerBlockedReason.LOCAL_KILL_SWITCH, message: '', streamEnded: false })],
  ] satisfies Array<[string, (viewport: Awaited<ReturnType<typeof mountViewport>>) => unknown]>)('releases a held button for %s', async (_name, end) => {
    const viewport = await mountViewport('viewer')
    viewport.pointer('pointerdown', 0, 1)
    viewport.pointer('pointermove', -1, 1, 300)
    end(viewport)
    expect(viewport.actions().at(-1)).toEqual(['mouseUp', 300, 100, 'left'])
    viewport.input.mockClear()
    viewport.pointer('pointerup', 0, 0, 300)
    expect(viewport.input).not.toHaveBeenCalled()
  })

  it('scrolls for a swipe, clicks for a tap, and does nothing for two fingers', async () => {
    const { actions, input, pointer } = await mountViewport('viewer')
    const touch = (type: string, x: number, pointerId = 1) => pointer(type, 0, type === 'pointerup' ? 0 : 1, x, { pointerType: 'touch', pointerId })
    touch('pointerdown', 100)
    touch('pointermove', 140)
    touch('pointermove', 160)
    touch('pointerup', 160)
    expect(actions().map(([kind]) => kind)).toEqual(['scroll', 'scroll'])
    input.mockClear()
    touch('pointerdown', 100)
    expect(input).not.toHaveBeenCalled()
    touch('pointerup', 100)
    expect(actions()).toEqual([['mouseDown', 100, 100, 'left'], ['mouseUp', 100, 100, 'left']])
    input.mockClear()
    touch('pointerdown', 100, 1)
    touch('pointerdown', 200, 2)
    touch('pointermove', 50, 1)
    touch('pointerup', 200, 2)
    touch('pointerup', 50, 1)
    expect(input).not.toHaveBeenCalled()
  })

  it('keeps the keyboard with the desktop after a press, and leaves the press of Back to the browser', async () => {
    const { pane, pointer } = await mountViewport('viewer')
    pointer('pointerdown', 0, 1)
    const press = (button: number) => pane.dispatchEvent(new MouseEvent('mousedown', { button, bubbles: true, cancelable: true }))
    expect(press(0)).toBe(false)
    expect(document.activeElement).toBe(screen.getByLabelText('Remote desktop keyboard input'))
    expect(press(3)).toBe(true)
  })

  it('ends the shortcut capture from its button without a click or a key on the desktop', async () => {
    const { input, release, capture } = await mountViewport('viewer', 1, true)
    const button = screen.getByTestId('computer-shortcut-grab-release')
    for (const type of ['pointerdown', 'pointerup'])
      button.dispatchEvent(new PointerEvent(type, { button: 0, bubbles: true, cancelable: true }))
    expect(fireEvent.keyDown(button, { key: 'Enter' })).toBe(true)
    fireEvent.click(button)
    expect(release).toHaveBeenCalledOnce()
    expect(input).not.toHaveBeenCalled()
    expect(capture).not.toHaveBeenCalled()
  })

  it.each([
    [true, '⌃⌥⇧Esc'],
    [false, 'Ctrl+Alt+Shift+Esc'],
  ])('says where the shortcuts of LeapMux go, with the release chord of the user (macOS: %s)', async (mac, chord) => {
    vi.spyOn(platform, 'isMac').mockReturnValue(mac)
    await mountViewport('viewer', 1, true)
    expect(screen.getByTestId('computer-shortcut-grab-pill').firstChild).toHaveTextContent(`LeapMux shortcuts go to the desktop · Release: ${chord}`)
  })

  it('maps each point and each box through the display of the picture', async () => {
    // A display to the left of the main one, and higher.
    const left = create(ComputerDisplaySchema, { displayId: 'left', originX: -1600, originY: -300, logicalWidth: 1600, logicalHeight: 1200 })
    const { actions, api, deliver, drawFrame, pointer, setOverrides } = await mountViewport('viewer', 1, false, { displays: [MAIN_DISPLAY, left] })
    await drawFrame({ seq: 2n, displayId: 'left', logicalWidth: 1600, logicalHeight: 1200 })
    pointer('pointermove', -1, 0)
    expect(actions()).toEqual([['move', -1400, -100, undefined]])
    expect(api.desktopRectToPane({ x: -1400, y: -100, width: 200, height: 100 })).toEqual({ x: 100, y: 100, width: 100, height: 50 })
    await deliver({ case: 'cursor', value: { visible: true, x: -1400, y: -100 } })
    expect(screen.getByTestId('computer-remote-cursor')).toHaveStyle({ left: '100px', top: '100px' })
    // The pointer is on the main display now, which this picture does not show.
    await deliver({ case: 'cursor', value: { visible: true, x: 100, y: 100 } })
    expect(screen.queryByTestId('computer-remote-cursor')).toBeNull()
    // The session lost the display of the picture.
    setOverrides('displays', [MAIN_DISPLAY])
    pointer('pointermove', -1, 0)
    expect(actions()).toHaveLength(1)
  })

  it('sends no point from a picture that gives no display', async () => {
    const { drawFrame, hover, input, pointer } = await mountViewport('viewer')
    await drawFrame({ seq: 2n, displayId: '' })
    pointer('pointerdown', 0, 1)
    pointer('pointerup', 0, 0)
    expect(input).not.toHaveBeenCalled()
    expect(hover).not.toHaveBeenCalled()
  })

  it('follows a resize and the scale mode without a new frame', async () => {
    let notify: ((entries: Array<{ target: Element }>) => void) | undefined
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: typeof notify) { notify = callback }
      observe() {}
      disconnect() {}
    })
    vi.stubGlobal('requestAnimationFrame', (callback: () => void) => {
      callback()
      return 1
    })
    const { actions, bounds, context, pane, pointer, setOverrides } = await mountViewport('viewer')
    const canvas = screen.getByTestId('computer-canvas')
    const resize = (width: number, height: number) => {
      bounds.mockReturnValue(new DOMRect(0, 0, width, height))
      notify?.([{ target: pane }])
    }
    resize(400, 300)
    expect(canvas).toHaveStyle({ width: '400px', height: '300px' })
    pointer('pointermove', -1, 0, 200)
    expect(actions()).toEqual([['move', 400, 200, undefined]])

    resize(1000, 700)
    setOverrides('scaleMode', 'actual')
    expect(canvas).toHaveStyle({ left: '100px', top: '50px', width: '800px', height: '600px' })
    expect(context.drawImage).not.toHaveBeenCalled()
  })

  describe('in real size', () => {
    const DESKTOP = create(ComputerDisplaySchema, { displayId: 'main', logicalWidth: 1920, logicalHeight: 1080 })

    /** A desktop of 1920x1080 in its real size, in a pane of 800x600. */
    async function mountRealSize(mode: Parameters<typeof mountViewport>[0]) {
      const viewport = await mountViewport(mode, 1, false, { scaleMode: 'actual', displays: [DESKTOP] })
      await viewport.drawFrame({ seq: 2n, logicalWidth: 1920, logicalHeight: 1080 })
      const scroller = screen.getByTestId('computer-viewport-scroller')
      const scrollTo = (left: number, top: number) => {
        scroller.scrollLeft = left
        scroller.scrollTop = top
        fireEvent.scroll(scroller)
      }
      const scrolledTo = () => [scroller.scrollLeft, scroller.scrollTop]
      return { ...viewport, canvas: screen.getByTestId('computer-canvas'), range: () => screen.queryByTestId('computer-viewport-scroll-range'), scrollTo, scrolledTo }
    }

    it('shows one unit of the desktop on one pixel, and a click after a scroll lands on what the user sees', async () => {
      const { actions, api, canvas, pointer, range, scrollTo, setOverrides } = await mountRealSize('viewer')
      expect(canvas).toHaveStyle({ left: '0px', top: '0px', width: '1920px', height: '1080px' })
      expect(range()).toHaveStyle({ width: '1920px', height: '1080px' })
      scrollTo(300, 50)
      expect(canvas).toHaveStyle({ left: '-300px', top: '-50px', width: '1920px', height: '1080px' })
      pointer('pointerdown', 0, 1)
      pointer('pointerup', 0, 0)
      expect(actions()).toEqual([['mouseDown', 400, 150, 'left'], ['mouseUp', 400, 150, 'left']])
      expect(api.desktopRectToPane({ x: 400, y: 150, width: 20, height: 10 })).toEqual({ x: 100, y: 100, width: 20, height: 10 })

      setOverrides('scaleMode', 'fit')
      expect(canvas).toHaveStyle({ left: '0px', top: '75px', width: '800px', height: '450px' })
      expect(range()).toBeNull()
    })

    it('keeps the place of the user while the picture is gone for a moment', async () => {
      const { canvas, drawFrame, range, scrollTo, setOverrides } = await mountRealSize('viewer')
      scrollTo(300, 50)
      setOverrides('cleared', true)
      expect(canvas).toHaveStyle({ visibility: 'hidden' })
      // A smaller range would move the scroll position.
      expect(range()).toHaveStyle({ width: '1920px', height: '1080px' })
      setOverrides('cleared', false)
      await drawFrame({ seq: 3n, logicalWidth: 1920, logicalHeight: 1080 })
      expect(canvas).toHaveStyle({ left: '-300px', top: '-50px' })
    })

    it('leaves the wheel to the picture while the user only watches, and gives it to the desktop under control', async () => {
      const { input, pane, setOverrides } = await mountRealSize('viewer')
      const wheel = () => pane.dispatchEvent(new WheelEvent('wheel', { deltaY: 40, clientX: 100, clientY: 100, bubbles: true, cancelable: true }))
      expect(wheel()).toBe(false)
      expect(input).toHaveBeenCalledOnce()
      setOverrides('inputEnabled', false)
      expect(wheel()).toBe(true)
      expect(input).toHaveBeenCalledOnce()
    })

    it('takes a tap after the browser took an earlier finger away', async () => {
      const { actions, pointer } = await mountRealSize('viewer')
      const touch = (type: string, pointerId: number) => pointer(type, 0, type === 'pointerdown' ? 1 : 0, 200, { pointerType: 'touch', pointerId })
      touch('pointerdown', 1)
      touch('pointercancel', 1)
      touch('pointerdown', 2)
      touch('pointerup', 2)
      expect(actions().map(([kind]) => kind)).toEqual(['mouseDown', 'mouseUp'])
    })

    it('gives one finger to the browser while the user only watches', async () => {
      const { pane, setOverrides } = await mountRealSize('viewer')
      expect(pane).not.toHaveClass(styles.viewportScrollsByTouch)
      setOverrides('inputEnabled', false)
      expect(pane).toHaveClass(styles.viewportScrollsByTouch)
    })

    it('scrolls with two fingers under control, and sends nothing of them to the desktop', async () => {
      const { input, pointer, scrollTo, scrolledTo } = await mountRealSize('viewer')
      scrollTo(300, 50)
      const touch = (type: string, pointerId: number, x: number) => pointer(type, 0, type === 'pointerup' ? 0 : 1, x, { pointerType: 'touch', pointerId })
      touch('pointerdown', 1, 200)
      touch('pointerdown', 2, 400)
      touch('pointermove', 1, 100)
      touch('pointermove', 2, 300)
      expect(scrolledTo()).toEqual([400, 50])
      touch('pointerup', 2, 300)
      touch('pointermove', 1, 50)
      touch('pointerup', 1, 50)
      expect(scrolledTo()).toEqual([400, 50])
      expect(input).not.toHaveBeenCalled()
    })

    it('selects a region with one finger, and scrolls with two', async () => {
      const { pick, pointer, scrolledTo } = await mountRealSize('picker')
      const touch = (type: string, pointerId: number, x: number) => pointer(type, 0, type === 'pointerup' ? 0 : 1, x, { pointerType: 'touch', pointerId })
      touch('pointerdown', 1, 400)
      touch('pointermove', 1, 300)
      expect(screen.getByTestId('computer-region-drag-box')).toBeInTheDocument()
      touch('pointerdown', 2, 500)
      expect(screen.queryByTestId('computer-region-drag-box')).toBeNull()
      touch('pointermove', 2, 400)
      expect(scrolledTo()).toEqual([50, 0])
      touch('pointerup', 2, 400)
      touch('pointerup', 1, 300)
      await settle()
      expect(pick).not.toHaveBeenCalled()
    })

    it('ends a region at the edge of the pane, and starts it where the user pressed before a scroll', async () => {
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(new Blob([new Uint8Array([1])], { type: 'image/png' })))
      const { pick, pointer, scrollTo } = await mountRealSize('picker')
      pointer('pointerdown', 0, 1, 500)
      scrollTo(200, 0)
      pointer('pointermove', -1, 1, 900, { clientY: 300 })
      expect(screen.getByTestId('computer-region-drag-box')).toHaveAttribute('x', '300')
      pointer('pointerup', 0, 0, 900, { clientY: 300 })
      await settle()
      expect(pick).toHaveBeenCalledExactlyOnceWith({ x: 500, y: 100, width: 500, height: 200 }, expect.any(Uint8Array), 'main')
    })
  })

  describe('during an interruption of the system', () => {
    const MESSAGE = 'The display of this Mac sleeps. LeapMux continues when it wakes.'

    it('says why over the last picture, takes no input, and continues by itself', async () => {
      const { actions, canvas, pointer, setOverrides, sink, pane } = await mountViewport('viewer').then(viewport => ({
        ...viewport,
        canvas: screen.getByTestId('computer-canvas'),
        sink: screen.getByLabelText('Remote desktop keyboard input'),
      }))
      sink.focus()
      setOverrides('interruption', MESSAGE)
      const message = screen.getByTestId('computer-interruption')
      expect(message).toHaveTextContent(MESSAGE)
      expect(message.closest('[role="status"]')).not.toBeNull()
      expect(message.querySelector('button')).toBeNull()
      expect(canvas).not.toHaveStyle({ visibility: 'hidden' })
      expect(pane).toHaveAttribute('data-frame-seq', '1')
      pointer('pointerdown', 0, 1)
      pointer('pointerup', 0, 0)
      fireEvent.keyDown(pane, { key: 'a' })
      expect(actions()).toEqual([])

      setOverrides('interruption', undefined)
      expect(screen.queryByTestId('computer-interruption')).toBeNull()
      expect(document.activeElement).toBe(sink)
      pointer('pointerdown', 0, 1)
      expect(actions()).toEqual([['mouseDown', 100, 100, 'left']])
    })

    it('asks to wake the desktop at the place of a press, and where the pointer of the desktop is for a key', async () => {
      const { deliver, input, pane, pointer, setOverrides, wake } = await mountViewport('viewer')
      await deliver({ case: 'cursor', value: { visible: true, x: 640, y: 480 } })
      setOverrides('interruption', MESSAGE)
      pointer('pointermove', -1, 0, 300)
      expect(wake).not.toHaveBeenCalled()
      pointer('pointerdown', 0, 1, 300)
      pointer('pointerup', 0, 0, 300)
      // Back belongs to the history of LeapMux.
      pointer('pointerdown', 3, 8, 300)
      fireEvent.keyDown(pane, { key: 'Shift' })
      expect(wake.mock.calls).toEqual([[{ x: 300, y: 100 }], [{ x: 640, y: 480 }]])
      expect(input).not.toHaveBeenCalled()

      setOverrides('interruption', undefined)
      wake.mockClear()
      pointer('pointerdown', 0, 1, 300)
      fireEvent.keyDown(pane, { key: 'a' })
      expect(wake).not.toHaveBeenCalled()
    })

    it('asks for the middle of the display when the pane has no picture, as after another tab was in front', async () => {
      const { pane, pointer, setActive, setOverrides, wake } = await mountViewport('viewer')
      setOverrides('interruption', MESSAGE)
      setActive(false)
      pointer('pointerdown', 0, 1)
      expect(wake, 'the pane is off screen').not.toHaveBeenCalled()
      setActive(true)
      expect(pane).not.toHaveAttribute('data-frame-seq')
      pointer('pointerdown', 0, 1)
      fireEvent.keyDown(pane, { key: 'a' })
      expect(wake.mock.calls).toEqual([[{ x: 400, y: 300 }], [{ x: 400, y: 300 }]])
      setOverrides('displays', [])
      pointer('pointerdown', 0, 1)
      expect(wake).toHaveBeenCalledTimes(2)
    })

    it('selects nothing of the picture below the message', async () => {
      const { api, hover, pick, pointer, setOverrides } = await mountViewport('picker')
      pointer('pointerdown', 0, 1)
      setOverrides('interruption', MESSAGE)
      pointer('pointermove', -1, 1, 300)
      pointer('pointerup', 0, 0, 300, { clientY: 250 })
      pointer('pointermove', -1, 0)
      await settle()
      expect(pick).not.toHaveBeenCalled()
      expect(hover).not.toHaveBeenCalled()
      expect(await api.captureDesktopRect({ x: 10, y: 10, width: 20, height: 20 }, 'main')).toBeUndefined()
    })

    it('shows the reason of a pause before the one of an interruption', async () => {
      const { pane, pointer, setOverrides, wake } = await mountViewport('viewer')
      setOverrides({ cleared: true, interruption: MESSAGE })
      expect(screen.getByTestId('computer-cleared-curtain')).toBeInTheDocument()
      expect(screen.queryByTestId('computer-interruption')).toBeNull()
      pointer('pointerdown', 0, 1)
      fireEvent.keyDown(pane, { key: 'a' })
      expect(wake).not.toHaveBeenCalled()
    })
  })

  describe('the picture of a box of the desktop', () => {
    const PNG = new Uint8Array([0x89, 0x50])

    it('has the pixels of the drawn picture, and ends at its edge', async () => {
      const { api, context } = await mountViewport('picker', 2)
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(new Blob([PNG], { type: 'image/png' })))
      expect(await api.captureDesktopRect({ x: 700, y: 50, width: 200, height: 30 }, 'main')).toEqual(PNG)
      expect(context.drawImage).toHaveBeenLastCalledWith(screen.getByTestId('computer-canvas'), 1400, 100, 200, 60, 0, 0, 200, 60)
    })

    it('does not exist for another display, and for a box beside the picture', async () => {
      const { api, context } = await mountViewport('picker')
      expect(await api.captureDesktopRect({ x: 10, y: 10, width: 20, height: 20 }, 'second')).toBeUndefined()
      expect(await api.captureDesktopRect({ x: 900, y: 10, width: 20, height: 20 }, 'main')).toBeUndefined()
      expect(context.drawImage).not.toHaveBeenCalled()
    })

    it('is dropped when the Worker clears the picture before the image is complete', async () => {
      const { api } = await mountViewport('picker')
      let complete: BlobCallback | undefined
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((callback) => {
        complete = callback
      })
      const capture = api.captureDesktopRect({ x: 10, y: 10, width: 20, height: 20 }, 'main')
      api.handleClearFrame({ sessionGeneration: 2n, reason: ComputerBlockedReason.POLICY_DISABLED, message: '', streamEnded: false })
      complete?.(new Blob([PNG], { type: 'image/png' }))
      expect(await capture).toBeUndefined()
    })
  })

  it('shows a Worker that starts again and counts its generations from 1', async () => {
    const { api, drawFrame, pane } = await mountViewport('viewer')
    api.handleClearFrame({ sessionGeneration: 7n, reason: ComputerBlockedReason.LOCAL_KILL_SWITCH, message: '', streamEnded: false })
    await drawFrame({ seq: 2n, sessionGeneration: 6n })
    expect(pane).not.toHaveAttribute('data-frame-seq')
    api.handleClearFrame({ sessionGeneration: 0n, reason: ComputerBlockedReason.COMPANION_DISCONNECTED, message: '', streamEnded: true, nextMinStreamEpoch: 2 })
    await drawFrame({ seq: 9n, sessionGeneration: 7n }, 1)
    expect(pane).not.toHaveAttribute('data-frame-seq')
    await drawFrame({ seq: 1n, sessionGeneration: 2n }, 2)
    expect(pane).toHaveAttribute('data-frame-seq', '1')
  })

  it('hides the canvas and takes no input after the Worker clears the frame, until a new frame is drawn', async () => {
    const { actions, api, drawFrame, pointer } = await mountViewport('viewer')
    const canvas = screen.getByTestId('computer-canvas')
    expect(canvas).not.toHaveStyle({ visibility: 'hidden' })
    api.handleClearFrame({ sessionGeneration: 2n, reason: ComputerBlockedReason.PRIVATE_ENTRY, message: '', streamEnded: false })
    expect(canvas).toHaveStyle({ visibility: 'hidden' })
    pointer('pointerdown', 0, 1)
    pointer('pointerup', 0, 0)
    fireEvent.keyDown(screen.getByLabelText('Remote desktop keyboard input'), { key: 'a' })
    expect(actions()).toEqual([])
    await drawFrame({ seq: 2n, sessionGeneration: 2n })
    pointer('pointermove', -1, 0)
    expect(actions()).toEqual([['move', 100, 100, undefined]])
  })

  it('accepts no input for a still patch that arrives without its picture', async () => {
    const { actions, deliver, feedback, pointer, setActive } = await mountViewport('viewer')
    setActive(false)
    setActive(true)
    await deliver({ case: 'stillPatch', value: { seq: 2n, format: StillImageFormat.PNG, image: new Uint8Array([1]) } })
    pointer('pointermove', -1, 0)
    expect(actions()).toEqual([])
    expect(feedback).not.toHaveBeenCalled()
  })

  it('asks one time for a new image when a JPEG does not decode, and then says so', async () => {
    const { drawFrame, feedback, pane } = await mountViewport('viewer')
    vi.stubGlobal('createImageBitmap', vi.fn(async () => {
      throw new Error('damaged')
    }))
    await drawFrame({ seq: 2n })
    const reports = () => feedback.mock.calls.map(([report]) => [report.lastDecodedSeq, report.requestKeyframe])
    // The Worker drops a report whose number it does not expect, so the request carries none.
    expect(reports()).toEqual([[2n, false], [0n, true]])
    expect(pane).toHaveAttribute('data-frame-seq', '1')
    await drawFrame({ seq: 3n })
    await drawFrame({ seq: 4n })
    expect(reports().slice(2)).toEqual([[3n, false], [4n, false]])
    expect(pane).not.toHaveAttribute('data-frame-seq')
    expect(screen.getByTestId('computer-decode-failure')).toBeInTheDocument()
    installBrowserCanvasStubs()
    await drawFrame({ seq: 5n })
    expect(pane).toHaveAttribute('data-frame-seq', '5')
    expect(screen.queryByTestId('computer-decode-failure')).toBeNull()
  })

  it('keeps the display of a picture whose still patch decodes first', async () => {
    const second = create(ComputerDisplaySchema, { displayId: 'second', originX: 800, logicalWidth: 800, logicalHeight: 600 })
    const { actions, deliver, drawFrame, pane, pointer } = await mountViewport('viewer', 1, false, { displays: [MAIN_DISPLAY, second] })
    const picture = deferred<ImageBitmap>()
    vi.stubGlobal('createImageBitmap', vi.fn()
      .mockImplementationOnce(() => picture.promise)
      .mockResolvedValueOnce({ width: 800, height: 600, close: vi.fn() }))
    await drawFrame({ seq: 2n, displayId: 'second' })
    await deliver({ case: 'stillPatch', value: { seq: 3n, baseVideoSeq: 2n, format: StillImageFormat.PNG, image: new Uint8Array([1]) } })
    // The canvas still shows the first display, so the pointer is there.
    pointer('pointermove', -1, 0)
    picture.resolve({ width: 800, height: 600, close: vi.fn() } as unknown as ImageBitmap)
    await flush()
    pointer('pointermove', -1, 0)
    expect(actions()).toEqual([['move', 100, 100, undefined], ['move', 900, 100, undefined]])
    expect(pane).toHaveAttribute('data-frame-seq', '2')
  })

  it('draws a still patch over the picture that it belongs to', async () => {
    const { context, deliver, feedback, pane } = await mountViewport('viewer')
    await deliver({ case: 'stillPatch', value: { seq: 2n, baseVideoSeq: 1n, x: 10, y: 20, width: 30, height: 40, frameWidth: 800, frameHeight: 600, format: StillImageFormat.PNG, image: new Uint8Array([1]) } })
    expect(context.drawImage).toHaveBeenCalledExactlyOnceWith(expect.anything(), 10, 20, 30, 40)
    expect(pane).toHaveAttribute('data-frame-seq', '2')
    expect(feedback.mock.calls).toEqual([[expect.objectContaining({ lastDecodedSeq: 2n })]])
  })

  it('picks the element under a tap whose release has no coordinates', async () => {
    const { pick, pointer } = await mountViewport('picker')
    pointer('pointerdown', 0, 1, 340, { clientY: 330, pointerType: 'touch' })
    pointer('pointerup', 0, 0, 0, { clientY: 0, pointerType: 'touch' })
    await settle()
    expect(pick).toHaveBeenCalledExactlyOnceWith({ x: 340, y: 330 }, 'main')
  })

  it('ends a region at the last move of a finger whose release has no coordinates', async () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(new Blob([new Uint8Array([1])], { type: 'image/png' })))
    const { pick, pointer } = await mountViewport('picker')
    pointer('pointerdown', 0, 1, 340, { clientY: 330, pointerType: 'touch' })
    pointer('pointermove', -1, 1, 440, { clientY: 380, pointerType: 'touch' })
    pointer('pointerup', 0, 0, 0, { clientY: 0, pointerType: 'touch' })
    await settle()
    expect(pick).toHaveBeenCalledExactlyOnceWith({ x: 340, y: 330, width: 100, height: 50 }, expect.any(Uint8Array), 'main')
  })

  it('ends the region box when the browser takes the pointer away', async () => {
    const { hover, pick, pointer } = await mountViewport('picker')
    pointer('pointerdown', 0, 1)
    pointer('pointermove', -1, 1, 300)
    expect(screen.getByTestId('computer-region-drag-box')).toBeInTheDocument()
    pointer('pointercancel', 0, 0, 300)
    expect(screen.queryByTestId('computer-region-drag-box')).toBeNull()
    pointer('pointermove', -1, 0, 300)
    expect(hover).toHaveBeenCalledWith({ x: 300, y: 100 }, 'main')
    expect(pick).not.toHaveBeenCalled()
  })

  describe('pointer of the desktop', () => {
    const image = { width: 32, height: 32, hotspotX: 8, hotspotY: 4, imageScale: 2, rgba: new Uint8Array(32 * 32 * 4) }

    async function mountCursor() {
      vi.stubGlobal('ImageData', class {
        constructor(readonly data: Uint8ClampedArray, readonly width: number, readonly height: number) {}
      })
      const viewport = await mountViewport('viewer')
      const putImageData = vi.fn()
      Object.assign(viewport.context, { putImageData })
      // The picture shows 1600 units of the desktop in 800 pixels of the pane.
      viewport.setOverrides('displays', [create(ComputerDisplaySchema, { displayId: 'main', logicalWidth: 1600, logicalHeight: 1200 })])
      await viewport.drawFrame({ seq: 2n, logicalWidth: 1600, logicalHeight: 1200 })
      return { ...viewport, cursor: (value: MessageInitShape<typeof MediaCursorUpdateSchema>) => viewport.deliver({ case: 'cursor', value }), putImageData }
    }

    it('draws the shape at its hotspot in the scale of the picture, and keeps it for later updates', async () => {
      const { cursor, putImageData } = await mountCursor()
      await cursor({ visible: true, x: 400, y: 200, cursorId: 'beam', ...image })
      const shape = screen.getByTestId('computer-cursor-shape')
      expect(putImageData).toHaveBeenCalledOnce()
      expect(shape).toHaveStyle({ 'width': '8px', 'height': '8px', 'margin-left': '-2px', 'margin-top': '-1px' })
      expect(shape).toHaveAttribute('width', '32')
      await cursor({ visible: true, x: 600, y: 200, cursorId: 'beam' })
      expect(screen.getByTestId('computer-cursor-shape')).toBe(shape)
      expect(screen.getByTestId('computer-remote-cursor')).toHaveStyle({ left: '300px', top: '100px' })
      await cursor({ visible: true, x: 600, y: 200, cursorId: 'unknown' })
      expect(screen.queryByTestId('computer-cursor-shape')).toBeNull()
      expect(screen.getByTestId('computer-remote-cursor')).toBeInTheDocument()
      await cursor({ visible: false, x: 600, y: 200, cursorId: 'beam' })
      expect(screen.queryByTestId('computer-remote-cursor')).toBeNull()
    })

    it('shows the pointer of the agent beside the one of the desktop, with a ripple for a click only', async () => {
      const { cursor } = await mountCursor()
      await cursor({ visible: true, x: 400, y: 200 })
      await cursor({ visible: true, x: 800, y: 400, agentCursor: true, agentLabel: 'Claude' })
      expect(screen.getByTestId('computer-remote-cursor')).toHaveStyle({ left: '200px', top: '100px' })
      expect(screen.getByTestId('computer-ghost-cursor')).toHaveStyle({ left: '400px', top: '200px' })
      expect(screen.getByTestId('computer-ghost-cursor')).toHaveTextContent('Claude')
      expect(screen.queryByTestId('computer-click-ripple')).toBeNull()
      await cursor({ visible: true, x: 800, y: 400, agentCursor: true, agentClick: true })
      expect(screen.getAllByTestId('computer-click-ripple')).toHaveLength(1)
      await cursor({ visible: false, agentCursor: true })
      expect(screen.queryByTestId('computer-ghost-cursor')).toBeNull()
      expect(screen.getByTestId('computer-remote-cursor')).toBeInTheDocument()
    })

    it('hides the pointer of the agent while the agent has no control', async () => {
      const { cursor, setOverrides } = await mountCursor()
      await cursor({ visible: true, x: 400, y: 200 })
      await cursor({ visible: true, x: 800, y: 400, agentCursor: true, agentLabel: 'Claude' })
      setOverrides('agentControls', false)
      expect(screen.queryByTestId('computer-ghost-cursor')).toBeNull()
      expect(screen.getByTestId('computer-remote-cursor')).toBeInTheDocument()
      // The point of an action can arrive before the state that gives the agent control.
      await cursor({ visible: true, x: 600, y: 200, agentCursor: true, agentLabel: 'Claude' })
      expect(screen.queryByTestId('computer-ghost-cursor')).toBeNull()
      setOverrides('agentControls', true)
      expect(screen.getByTestId('computer-ghost-cursor')).toHaveStyle({ left: '300px', top: '100px' })
    })

    it('keeps a shape that arrives while the pane is hidden, because the stream sends its image once', async () => {
      const { cursor, drawFrame, setActive } = await mountCursor()
      setActive(false)
      await cursor({ visible: true, x: 400, y: 200, cursorId: 'beam', ...image })
      expect(screen.queryByTestId('computer-remote-cursor')).toBeNull()
      setActive(true)
      await drawFrame({ seq: 3n, logicalWidth: 1600, logicalHeight: 1200 })
      expect(screen.queryByTestId('computer-remote-cursor')).toBeNull()
      await cursor({ visible: true, x: 600, y: 200, cursorId: 'beam' })
      expect(screen.getByTestId('computer-cursor-shape')).toHaveAttribute('width', '32')
    })

    it('removes both pointers with the picture', async () => {
      const { cursor, setActive } = await mountCursor()
      await cursor({ visible: true, x: 400, y: 200 })
      await cursor({ visible: true, x: 800, y: 400, agentCursor: true })
      setActive(false)
      expect(screen.queryByTestId('computer-remote-cursor')).toBeNull()
      expect(screen.queryByTestId('computer-ghost-cursor')).toBeNull()
    })
  })
})
