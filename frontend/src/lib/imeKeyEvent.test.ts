import { describe, expect, it } from 'vitest'
import { isImeKeyEvent } from './imeKeyEvent'

/** The fields of a key event that the check reads. */
function keyEvent(fields: { isComposing: boolean, keyCode: number }): KeyboardEvent {
  return fields as KeyboardEvent
}

describe('isImeKeyEvent', () => {
  it('accepts a keystroke inside a composition', () => {
    expect(isImeKeyEvent(keyEvent({ isComposing: true, keyCode: 65 }))).toBe(true)
  })

  it('accepts the Enter that commits a composition in WebKit, which no longer composes', () => {
    expect(isImeKeyEvent(keyEvent({ isComposing: false, keyCode: 229 }))).toBe(true)
  })

  it('rejects an ordinary Enter', () => {
    expect(isImeKeyEvent(keyEvent({ isComposing: false, keyCode: 13 }))).toBe(false)
  })

  it('rejects an event with no key code', () => {
    expect(isImeKeyEvent(keyEvent({ isComposing: false, keyCode: 0 }))).toBe(false)
  })
})
