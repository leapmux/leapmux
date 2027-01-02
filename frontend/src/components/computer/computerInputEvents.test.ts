import type { ComputerInputEvent, KeyPress } from './computerInputEvents'
import { describe, expect, it } from 'vitest'
import { ComputerModifier, ComputerMouseButton } from '~/generated/proto/leapmux/v1/computer_pb'
import { flatInput } from '~/test-support/computerInput'
import { createComputerTouch, createTwoFingerScroll, keyInput, modifiersOf, mouseButtonOf } from './computerInputEvents'

const { CONTROL, ALT, SHIFT, META } = ComputerModifier

function press(key: string, overrides: Partial<KeyPress> = {}): KeyPress {
  return { key, code: '', keyCode: 0, altKey: false, ctrlKey: false, metaKey: false, shiftKey: false, ...overrides }
}

describe('mouseButtonOf', () => {
  it('knows three buttons, and leaves every other button to the browser', () => {
    expect([0, 1, 2].map(mouseButtonOf)).toEqual([ComputerMouseButton.LEFT, ComputerMouseButton.MIDDLE, ComputerMouseButton.RIGHT])
    expect([-1, 3, 4, 5].map(mouseButtonOf)).toEqual([undefined, undefined, undefined, undefined])
  })
})

describe('modifiersOf', () => {
  it('gives each modifier that is down', () => {
    expect(modifiersOf({ ctrlKey: true, altKey: true, shiftKey: true, metaKey: true })).toEqual([CONTROL, ALT, SHIFT, META])
    expect(modifiersOf({ ctrlKey: false, altKey: false, shiftKey: false, metaKey: false })).toEqual([])
  })
})

describe('keyInput', () => {
  it('sends a character as text, and a named key or a chord as a press', () => {
    expect(keyInput(press('A', { shiftKey: true }), false)).toEqual({ case: 'type', value: 'A' })
    expect(keyInput(press(' '), false)).toEqual({ case: 'type', value: ' ' })
    expect(keyInput(press('Enter', { shiftKey: true }), false)).toEqual({ case: 'press', value: { key: 'Enter', modifiers: [SHIFT] } })
    expect(keyInput(press('c', { ctrlKey: true }), false)).toEqual({ case: 'press', value: { key: 'c', modifiers: [CONTROL] } })
    expect(keyInput(press('x', { altKey: true }), false)).toEqual({ case: 'press', value: { key: 'x', modifiers: [ALT] } })
  })

  it('sends a character outside of the basic plane as text', () => {
    expect(keyInput(press('𞤢'), false)).toEqual({ case: 'type', value: '𞤢' })
  })

  it('sends the character of Option on macOS as text, and keeps Option in a chord', () => {
    expect(keyInput(press('@', { altKey: true, code: 'KeyL' }), true)).toEqual({ case: 'type', value: '@' })
    expect(keyInput(press('ArrowLeft', { altKey: true }), true)).toEqual({ case: 'press', value: { key: 'ArrowLeft', modifiers: [ALT] } })
  })

  // The keyCode of a key does not change with Option, and it follows the layout of the user. The code does not.
  it.each([
    ['F of a US layout', 'ƒ', 'KeyF', 70, 'f'],
    ['a dead key', 'Dead', 'KeyE', 69, 'e'],
    ['A of a French layout, at the position of Q', 'æ', 'KeyQ', 65, 'a'],
    ['Z of a French layout, at the position of W', 'Â', 'KeyW', 90, 'z'],
    ['Z of a German layout, at the position of Y', 'Ω', 'KeyY', 90, 'z'],
    ['M of a French layout, at the position of the semicolon', 'µ', 'Semicolon', 77, 'm'],
    ['the comma of a French layout, at the position of M', '∞', 'KeyM', 188, ','],
    ['a letter key of a Russian layout', 'ƒ', 'KeyA', 65, 'a'],
    ['a digit', '¡', 'Digit1', 49, '1'],
    ['a digit of a German layout whose Option character is a bracket', '[', 'Digit5', 219, '5'],
    ['the hyphen of a US layout', '–', 'Minus', 189, '-'],
    ['the hyphen of a German layout, at the position of the slash', '–', 'Slash', 189, '-'],
    ['the hyphen in Firefox', '–', 'Minus', 173, '-'],
    ['the equals sign in Firefox', '≠', 'Equal', 61, '='],
    ['the semicolon in Firefox', '…', 'Semicolon', 59, ';'],
    ['a bracket', '“', 'BracketLeft', 219, '['],
    ['a named key', 'ArrowLeft', 'ArrowLeft', 37, 'ArrowLeft'],
    ['a key that the browser does not know', '§', '', 0, '§'],
  ])('presses the key itself for a chord with Option on macOS: %s', (_name, key, code, keyCode, expected) => {
    expect(keyInput(press(key, { altKey: true, metaKey: true, code, keyCode }), true)).toEqual({ case: 'press', value: { key: expected, modifiers: [ALT, META] } })
    expect(keyInput(press(key, { altKey: true, ctrlKey: true, code, keyCode }), true)).toEqual({ case: 'press', value: { key: expected, modifiers: [CONTROL, ALT] } })
  })

  it('keeps the character of a chord without Option, and of every chord on another system', () => {
    expect(keyInput(press('a', { metaKey: true, code: 'KeyQ', keyCode: 65 }), true)).toEqual({ case: 'press', value: { key: 'a', modifiers: [META] } })
    expect(keyInput(press('–', { altKey: true, ctrlKey: true, code: 'Minus', keyCode: 189 }), false)).toEqual({ case: 'press', value: { key: '–', modifiers: [CONTROL, ALT] } })
  })

  it.each(['Shift', 'Control', 'Alt', 'Meta', 'AltGraph', 'CapsLock', 'NumLock', 'Dead', 'Process', 'Unidentified'])('sends nothing for %s', (key) => {
    expect(keyInput(press(key), false)).toBeUndefined()
    expect(keyInput(press(key), true)).toBeUndefined()
  })
})

describe('createComputerTouch', () => {
  function touchPane() {
    const sent: ComputerInputEvent[] = []
    let taps = 0
    const touch = createComputerTouch({
      push: event => sent.push(event),
      toDesktop: point => point.x < 0 ? null : { x: point.x * 2, y: point.y * 2 },
      unitsPerPanePx: () => 2,
      onTap: () => taps++,
    })
    return { sent, touch, taps: () => taps }
  }

  it('clicks when the finger lifts, and not when it lands', () => {
    const { sent, taps, touch } = touchPane()
    touch.down({ pointerId: 1, x: 50, y: 60 })
    expect(sent).toEqual([])
    touch.up({ pointerId: 1, x: 51, y: 60 })
    expect(sent.map(flatInput)).toEqual([
      ['mouseDown', 102, 120, 'left'],
      ['mouseUp', 102, 120, 'left'],
    ])
    expect(taps()).toBe(1)
  })

  it('scrolls at the start of a swipe, in the direction that the content follows the finger', () => {
    const { sent, taps, touch } = touchPane()
    touch.down({ pointerId: 1, x: 50, y: 60 })
    touch.move({ pointerId: 1, x: 50, y: 40 })
    touch.move({ pointerId: 1, x: 45, y: 30 })
    touch.up({ pointerId: 1, x: 45, y: 30 })
    const target = { target: { case: 'desktop', value: { x: 100, y: 120 } } }
    expect(sent).toEqual([
      { case: 'scroll', value: { target, deltaX: 0, deltaY: 40, modifiers: [] } },
      { case: 'scroll', value: { target, deltaX: 10, deltaY: 20, modifiers: [] } },
    ])
    expect(taps()).toBe(0)
  })

  it('sends nothing for two fingers, for a cancelled finger, and beside the picture', () => {
    const { sent, touch } = touchPane()
    touch.down({ pointerId: 1, x: 50, y: 60 })
    touch.down({ pointerId: 2, x: 90, y: 60 })
    touch.move({ pointerId: 1, x: 10, y: 60 })
    touch.up({ pointerId: 2, x: 90, y: 60 })
    touch.up({ pointerId: 1, x: 10, y: 60 })
    touch.down({ pointerId: 3, x: 50, y: 60 })
    touch.cancel({ pointerId: 3, x: 50, y: 60 })
    touch.up({ pointerId: 3, x: 50, y: 60 })
    touch.down({ pointerId: 4, x: -5, y: 60 })
    touch.up({ pointerId: 4, x: -5, y: 60 })
    expect(sent).toEqual([])
  })
})

describe('createTwoFingerScroll', () => {
  /** Content that a browser scrolls to whole pixels only. */
  function scrolledContent() {
    let position = { x: 100, y: 200 }
    const gesture = createTwoFingerScroll({
      position: () => position,
      scrollTo: ({ x, y }) => {
        position = { x: Math.floor(x), y: Math.floor(y) }
      },
    })
    return { gesture, position: () => position }
  }

  it('moves the content with the middle of two fingers, without a loss in small steps', () => {
    const { gesture, position } = scrolledContent()
    expect(gesture.down({ pointerId: 1, x: 50, y: 50 })).toBe(false)
    expect(gesture.move({ pointerId: 1, x: 60, y: 50 })).toBe(false)
    expect(gesture.down({ pointerId: 2, x: 150, y: 50 })).toBe(true)
    for (let step = 1; step <= 20; step++)
      expect(gesture.move({ pointerId: 1, x: 60 - step, y: 50 + step })).toBe(true)
    expect(position()).toEqual({ x: 110, y: 190 })
  })

  it('ends with the lift of one finger, and starts again where the content is then', () => {
    const { gesture, position } = scrolledContent()
    gesture.down({ pointerId: 1, x: 50, y: 50 })
    gesture.down({ pointerId: 2, x: 150, y: 50 })
    gesture.move({ pointerId: 2, x: 130, y: 50 })
    gesture.up(2)
    expect(gesture.move({ pointerId: 1, x: 0, y: 0 })).toBe(false)
    expect(position()).toEqual({ x: 110, y: 200 })
    expect(gesture.down({ pointerId: 3, x: 150, y: 50 })).toBe(true)
    gesture.move({ pointerId: 3, x: 130, y: 50 })
    expect(position()).toEqual({ x: 120, y: 200 })
  })

  it('does nothing with three fingers, and for a pointer that is not down', () => {
    const { gesture, position } = scrolledContent()
    for (const pointerId of [1, 2, 3])
      gesture.down({ pointerId, x: 50 * pointerId, y: 50 })
    expect(gesture.move({ pointerId: 1, x: 0, y: 0 })).toBe(false)
    gesture.up(3)
    expect(gesture.move({ pointerId: 9, x: 0, y: 0 })).toBe(false)
    expect(position()).toEqual({ x: 100, y: 200 })
  })
})
