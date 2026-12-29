import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createModifierDoubleTap, TAP_GAP_MS, TAP_MS } from './doubleTapShift'

const onDoubleTap = vi.fn()
let stop: () => void
let now: number

beforeEach(() => {
  onDoubleTap.mockClear()
  now = 1000
  stop = createModifierDoubleTap(onDoubleTap)
})
afterEach(() => stop())

function send(event: Event) {
  // The browser stamps an event when the key moves, which a test cannot set.
  Object.defineProperty(event, 'timeStamp', { value: now })
  window.dispatchEvent(event)
}

function key(type: 'keydown' | 'keyup', init: KeyboardEventInit = {}) {
  send(new KeyboardEvent(type, { key: 'Shift', code: 'ShiftLeft', ...init }))
}

/** Press Shift for `held` ms, and then wait for `gap` ms. */
function tap({ code = 'ShiftLeft', held = 50, gap = 100 } = {}) {
  key('keydown', { code })
  now += held
  key('keyup', { code })
  now += gap
}

describe('createModifierDoubleTap', () => {
  it.each(['ShiftLeft', 'ShiftRight'])('calls back at the release of the second tap of %s', (code) => {
    tap({ code })
    key('keydown', { code })
    expect(onDoubleTap).not.toHaveBeenCalled()
    key('keyup', { code })
    expect(onDoubleTap).toHaveBeenCalledOnce()
  })

  it('accepts taps and a pause of the longest length, and no longer ones', () => {
    tap({ held: TAP_MS, gap: TAP_GAP_MS })
    tap({ held: TAP_MS })
    expect(onDoubleTap).toHaveBeenCalledOnce()
    tap({ gap: TAP_GAP_MS + 1 })
    tap()
    expect(onDoubleTap).toHaveBeenCalledOnce()
    // The late tap is the first one of the next pair.
    tap()
    expect(onDoubleTap).toHaveBeenCalledTimes(2)
  })

  it('needs four taps for two calls', () => {
    tap()
    tap()
    tap()
    expect(onDoubleTap).toHaveBeenCalledOnce()
    tap()
    expect(onDoubleTap).toHaveBeenCalledTimes(2)
  })

  it('ignores a long press, before and after a tap', () => {
    tap({ held: TAP_MS + 1 })
    tap()
    expect(onDoubleTap).not.toHaveBeenCalled()
    tap({ held: TAP_MS + 1 })
    expect(onDoubleTap).not.toHaveBeenCalled()
  })

  it('ignores the left key and then the right one', () => {
    tap({ code: 'ShiftLeft' })
    tap({ code: 'ShiftRight' })
    expect(onDoubleTap).not.toHaveBeenCalled()
    tap({ code: 'ShiftRight' })
    expect(onDoubleTap).toHaveBeenCalledOnce()
  })

  it('ignores both keys at once', () => {
    key('keydown', { code: 'ShiftLeft' })
    key('keydown', { code: 'ShiftRight' })
    key('keyup', { code: 'ShiftRight' })
    key('keyup', { code: 'ShiftLeft' })
    tap()
    expect(onDoubleTap).not.toHaveBeenCalled()
  })

  it('ignores Shift with a letter', () => {
    tap()
    key('keydown')
    key('keydown', { key: 'A', code: 'KeyA', shiftKey: true })
    key('keyup', { key: 'A', code: 'KeyA', shiftKey: true })
    key('keyup')
    expect(onDoubleTap).not.toHaveBeenCalled()
    tap()
    expect(onDoubleTap).not.toHaveBeenCalled()
  })

  it.each([
    ['another key', () => new KeyboardEvent('keydown', { key: 'x', code: 'KeyX' })],
    ['a click', () => new Event('pointerdown')],
    ['the wheel', () => new Event('wheel')],
    ['the start of a composition', () => new Event('compositionstart')],
    ['a window that loses the focus', () => new Event('blur')],
  ])('ignores two taps with %s between them', (_, event) => {
    tap()
    send(event())
    tap()
    expect(onDoubleTap).not.toHaveBeenCalled()
  })

  it.each([
    ['a repeated key', { repeat: true }],
    ['a composition', { isComposing: true }],
    ['Control', { ctrlKey: true }],
    ['Alt', { altKey: true }],
    ['the Meta key', { metaKey: true }],
  ])('ignores a tap with %s', (_, init) => {
    tap()
    key('keydown', init)
    key('keyup', init)
    expect(onDoubleTap).not.toHaveBeenCalled()
  })

  it('prevents no event, and stops', () => {
    const event = new KeyboardEvent('keydown', { key: 'Shift', code: 'ShiftLeft', cancelable: true })
    window.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(false)
    stop()
    tap()
    tap()
    expect(onDoubleTap).not.toHaveBeenCalled()
  })
})
