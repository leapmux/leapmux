import { describe, expect, it } from 'vitest'
import { pointerEvent } from './pointer'

describe('pointerEvent', () => {
  it('defaults bubbles to false for pointerenter and pointerleave and true for other pointer events', () => {
    expect(pointerEvent('pointerenter').bubbles).toBe(false)
    expect(pointerEvent('pointerleave').bubbles).toBe(false)
    expect(pointerEvent('pointerdown').bubbles).toBe(true)
    expect(pointerEvent('pointermove').bubbles).toBe(true)
    expect(pointerEvent('pointerup').bubbles).toBe(true)
  })

  it('respects explicit bubbles overrides', () => {
    expect(pointerEvent('pointerenter', { bubbles: true }).bubbles).toBe(true)
    expect(pointerEvent('pointerleave', { bubbles: true }).bubbles).toBe(true)
    expect(pointerEvent('pointerdown', { bubbles: false }).bubbles).toBe(false)
  })
})
