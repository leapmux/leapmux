// @vitest-environment jsdom
import type { ComputerViewportImperative } from './ComputerViewport'
import { create } from '@bufbuild/protobuf'
import { render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ComputerDisplaySchema, ComputerModifier } from '~/generated/proto/leapmux/v1/computer_pb'
import { MediaCodec, MediaPacketSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { flush } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { ComputerViewport } from './ComputerViewport'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

/** A viewport of 800x600 whose viewer controls a desktop of 1600x1200. */
async function mountViewer() {
  installBrowserCanvasStubs()
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 800, 600))
  const input = vi.fn()
  let api: ComputerViewportImperative | undefined
  render(() => (
    <ComputerViewport
      active
      cleared={false}
      clearedMessage={undefined}
      interruption={undefined}
      privateEntry={false}
      agentControls={false}
      scaleMode="fit"
      displays={[create(ComputerDisplaySchema, { displayId: 'main', logicalWidth: 1600, logicalHeight: 1200 })]}
      inputEnabled
      picking={false}
      pickerScope={undefined}
      hoverPick={undefined}
      captureShortcuts={false}
      keycapHudEnabled={false}
      viewportRef={(value) => { api = value }}
      onViewSize={vi.fn()}
      onInput={input}
      onWake={vi.fn()}
      onPressWhileLocked={vi.fn()}
      onPickerHover={vi.fn()}
      onPickerHoverLeave={vi.fn()}
      onPickPoint={vi.fn()}
      onPickRegion={vi.fn()}
      onReleaseShortcutCapture={vi.fn()}
    />
  ))
  api!.handleMedia({
    isCurrent: () => true,
    streamEpoch: 1,
    packet: create(MediaPacketSchema, { packet: { case: 'video', value: {
      seq: 1n,
      displayId: 'main',
      logicalWidth: 1600,
      logicalHeight: 1200,
      codec: MediaCodec.JPEG,
      data: new Uint8Array([1]),
    } } }),
  })
  await flush()
  return { input, sent: () => input.mock.calls.map(([action]) => action), sink: screen.getByLabelText<HTMLTextAreaElement>('Remote desktop keyboard input'), viewport: screen.getByTestId('computer-viewport') }
}

describe('ComputerViewport input events', () => {
  it('sends composed text, pasted text and AltGr characters as text, and no key of theirs', async () => {
    const { sent, sink } = await mountViewer()
    const press = (key: string, init: KeyboardEventInit = {}) => sink.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }))
    press('Process', { keyCode: 229 })
    sink.dispatchEvent(new CompositionEvent('compositionstart'))
    sink.dispatchEvent(new CompositionEvent('compositionend', { data: '한글' }))
    press('Dead')
    press('CapsLock')
    press('AltGraph')
    press('@')
    press('v', { ctrlKey: true })
    const paste = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(paste, 'clipboardData', { value: { getData: () => 'pasted' } })
    sink.dispatchEvent(paste)
    expect(sent()).toEqual([
      { case: 'type', value: '한글' },
      { case: 'type', value: '@' },
      { case: 'type', value: 'pasted' },
    ])
    expect(sink.value).toBe('')
  })

  it('sends the modifier keys with the press and the release of a click', async () => {
    const { sent, viewport } = await mountViewer()
    const at = { pointerId: 1, pointerType: 'mouse', clientX: 100, clientY: 100, button: 0, bubbles: true, cancelable: true }
    viewport.dispatchEvent(new PointerEvent('pointerdown', { ...at, buttons: 1, ctrlKey: true, shiftKey: true }))
    viewport.dispatchEvent(new PointerEvent('pointerup', { ...at, buttons: 0, shiftKey: true }))
    expect(sent().map(event => [event.case, event.case === 'mouseDown' || event.case === 'mouseUp' ? event.value.modifiers : undefined])).toEqual([
      ['mouseDown', [ComputerModifier.CONTROL, ComputerModifier.SHIFT]],
      ['mouseUp', [ComputerModifier.SHIFT]],
    ])
  })

  it.each([
    ['pixels, in the scale of the picture', WheelEvent.DOM_DELTA_PIXEL, 50, 100],
    ['lines', WheelEvent.DOM_DELTA_LINE, 3, 120],
    ['pages, by the height of the desktop', WheelEvent.DOM_DELTA_PAGE, 1, 1200],
  ])('scrolls by a wheel that counts in %s', async (_name, deltaMode, deltaY, expected) => {
    const { sent, viewport } = await mountViewer()
    const wheel = new WheelEvent('wheel', { deltaMode, deltaY, shiftKey: true, clientX: 100, clientY: 100, bubbles: true, cancelable: true })
    expect(viewport.dispatchEvent(wheel)).toBe(false)
    expect(sent()).toEqual([{
      case: 'scroll',
      value: { target: { target: { case: 'desktop', value: { x: 200, y: 200 } } }, deltaX: 0, deltaY: expected, modifiers: [ComputerModifier.SHIFT] },
    }])
  })
})
