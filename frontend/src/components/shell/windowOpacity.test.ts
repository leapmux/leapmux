import { describe, expect, it } from 'vitest'
import { clampWindowOpacity, opacityWheelStep } from './windowOpacity'

describe('the opacity of a floating surface', () => {
  it('goes down with the wheel, up against it, and ignores a horizontal scroll', () => {
    expect(opacityWheelStep(new WheelEvent('wheel', { deltaY: 120 }))).toBe(-0.05)
    expect(opacityWheelStep(new WheelEvent('wheel', { deltaY: -3 }))).toBe(0.05)
    expect(opacityWheelStep(new WheelEvent('wheel', { deltaX: 50 }))).toBe(0)
  })

  it('stays between 20% and 100%', () => {
    expect([-1, 0.1, 0.2, 0.6, 1, 1.05].map(clampWindowOpacity)).toEqual([0.2, 0.2, 0.2, 0.6, 1, 1])
  })
})
