import { describe, expect, it } from 'vitest'
import { pickPopoverPlace } from './PickPopover'

describe('pickPopoverPlace', () => {
  const popover = { width: 300, height: 200 }
  const area = { width: 800, height: 600 }

  it('goes below the element when it fits there', () => {
    expect(pickPopoverPlace({ x: 100, y: 50, width: 96, height: 32 }, popover, area)).toEqual({ left: 100, top: 90 })
  })

  it('goes above the element when only that side fits', () => {
    expect(pickPopoverPlace({
      x: 100,
      y: 500,
      width: 96,
      height: 32,
    }, popover, area)).toEqual({ left: 100, top: 292 })
  })

  it('goes as low as it fits when neither side fits', () => {
    expect(pickPopoverPlace({
      x: 100,
      y: 150,
      width: 96,
      height: 400,
    }, popover, area)).toEqual({ left: 100, top: 392 })
  })

  it('stays inside the area across', () => {
    expect(pickPopoverPlace({ x: 700, y: 50, width: 96, height: 32 }, popover, area).left).toBe(492)
    expect(pickPopoverPlace({ x: -40, y: 50, width: 96, height: 32 }, popover, area).left).toBe(8)
  })

  it('goes to the top, centered, with no element box', () => {
    expect(pickPopoverPlace(null, popover, area)).toEqual({ left: 250, top: 8 })
  })

  // Exactly the room it needs, with the gap on both sides, is room enough.
  it('goes below the element when the room below fits it exactly', () => {
    // 50 + 32 + 8 = 90; 90 + 200 + 8 = 298, the area's height.
    expect(pickPopoverPlace({ x: 100, y: 50, width: 96, height: 32 }, popover, { width: 800, height: 298 })).toEqual({ left: 100, top: 90 })
    expect(pickPopoverPlace({ x: 100, y: 50, width: 96, height: 32 }, popover, { width: 800, height: 297 }).top).not.toBe(90)
  })

  it('goes above the element when the room above fits it exactly', () => {
    // 216 - 8 - 200 = 8, the gap at the top; below, 216 + 400 + 8 passes the area.
    expect(pickPopoverPlace({
      x: 100,
      y: 216,
      width: 96,
      height: 400,
    }, popover, area)).toEqual({ left: 100, top: 8 })
    expect(pickPopoverPlace({
      x: 100,
      y: 215,
      width: 96,
      height: 400,
    }, popover, area).top).toBe(392)
  })

  // A popover taller than the area keeps its top inside it.
  it('keeps its top at the gap in an area shorter than itself', () => {
    expect(pickPopoverPlace({ x: 100, y: 20, width: 96, height: 32 }, popover, { width: 800, height: 120 })).toEqual({ left: 100, top: 8 })
  })

  it('keeps to the start edge in an area narrower than itself', () => {
    expect(pickPopoverPlace({ x: 100, y: 0, width: 10, height: 10 }, popover, { width: 200, height: 100 })).toEqual({ left: 8, top: 8 })
  })
})
