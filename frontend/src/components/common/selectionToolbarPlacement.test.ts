// @vitest-environment jsdom
import type { ToolbarBox } from './selectionToolbarPlacement'
import { afterEach, describe, expect, it } from 'vitest'
import { boxesIntersect, placeSelectionToolbar, PLATFORM_MENU_BAND_PX, platformMenuBand, visibleBand } from './selectionToolbarPlacement'

const VIEWPORT: ToolbarBox = {
  top: 0,
  left: 0,
  bottom: 800,
  right: 400,
}
const SIZE = { width: 120, height: 30 }

function line(top: number, left = 20, right = 300): ToolbarBox {
  return { top, left, bottom: top + 20, right }
}

function boxAt(position: { top: number, left: number }): ToolbarBox {
  return {
    top: position.top,
    left: position.left,
    bottom: position.top + SIZE.height,
    right: position.left + SIZE.width,
  }
}

describe('boxesIntersect', () => {
  it('reports an overlap', () => {
    expect(boxesIntersect(line(100), line(110))).toBe(true)
  })

  // A toolbar that sits exactly on the edge of a line covers none of it.
  it('reports no overlap for boxes that only touch', () => {
    expect(boxesIntersect(line(100), line(120))).toBe(false)
  })

  it('reports no overlap for boxes side by side', () => {
    expect(boxesIntersect(line(100, 0, 100), line(100, 100, 200))).toBe(false)
  })
})

describe('placeSelectionToolbar', () => {
  describe('with a mouse', () => {
    it('sits above the anchor, at its right end', () => {
      const anchor = line(300)
      expect(placeSelectionToolbar({
        anchor,
        targetRects: [anchor],
        size: SIZE,
        viewport: VIEWPORT,
        coarse: false,
        nativeSelection: false,
      }))
        .toEqual({ top: 300 - 30 - 4, left: 280 })
    })

    // A click reaches a toolbar over the selection, so the mouse keeps the toolbar next to the
    // pointer even when the line above is selected too.
    it('may cover the selection', () => {
      const anchor = line(300)
      const placed = placeSelectionToolbar({
        anchor,
        targetRects: [
          line(280),
          anchor,
        ],
        size: SIZE,
        viewport: VIEWPORT,
        coarse: false,
        nativeSelection: false,
      })
      expect(boxesIntersect(boxAt(placed), line(280))).toBe(true)
    })

    it('goes below the anchor when there is no room above', () => {
      const anchor = line(10)
      expect(placeSelectionToolbar({
        anchor,
        targetRects: [anchor],
        size: SIZE,
        viewport: VIEWPORT,
        coarse: false,
        nativeSelection: false,
      }).top)
        .toBe(30 + 4)
    })

    it('clamps into the viewport', () => {
      const anchor = line(300, 20, 390)
      expect(placeSelectionToolbar({
        anchor,
        targetRects: [anchor],
        size: SIZE,
        viewport: VIEWPORT,
        coarse: false,
        nativeSelection: false,
      }).left)
        .toBe(400 - 120)
    })
  })

  describe('with a finger', () => {
    it('sits below the anchor', () => {
      const anchor = line(300)
      expect(placeSelectionToolbar({
        anchor,
        targetRects: [
          line(280),
          anchor,
        ],
        size: SIZE,
        viewport: VIEWPORT,
        coarse: true,
        nativeSelection: false,
      }))
        .toEqual({ top: 320 + 4, left: 280 })
    })

    // Below the anchor leaves the viewport, and clamping it back would put it on the last lines.
    it('goes above the first line when there is no room below', () => {
      const rects = [
        line(720, 40),
        line(740),
        line(760),
      ]
      const placed = placeSelectionToolbar({
        anchor: rects[2]!,
        targetRects: rects,
        size: SIZE,
        viewport: VIEWPORT,
        coarse: true,
        nativeSelection: false,
      })
      expect(placed).toEqual({ top: 720 - 30 - 4, left: 40 })
      for (const rect of rects)
        expect(boxesIntersect(boxAt(placed), rect)).toBe(false)
    })

    // The selection's rects are not always in order, as across a table or a float.
    it('does not go below the anchor onto a rect that lies below it', () => {
      const anchor = line(300)
      const rects = [
        line(320, 0, 400),
        anchor,
      ]
      const placed = placeSelectionToolbar({
        anchor,
        targetRects: rects,
        size: SIZE,
        viewport: VIEWPORT,
        coarse: true,
        nativeSelection: false,
      })
      for (const rect of rects)
        expect(boxesIntersect(boxAt(placed), rect)).toBe(false)
    })

    it('goes beside the anchor when the selection is taller than the room above and below', () => {
      const rects = [
        line(10, 20, 380),
        line(380, 20, 380),
        line(770, 20, 200),
      ]
      const placed = placeSelectionToolbar({
        anchor: rects[2]!,
        targetRects: rects,
        size: SIZE,
        viewport: VIEWPORT,
        coarse: true,
        nativeSelection: false,
      })
      expect(placed).toEqual({ top: 770 + (20 - 30) / 2, left: 200 + 4 })
      for (const rect of rects)
        expect(boxesIntersect(boxAt(placed), rect)).toBe(false)
    })

    it('falls back below the anchor, clamped, when the selection leaves no free place', () => {
      const rects = [
        line(0, 0, 400),
        line(390, 0, 400),
        line(780, 0, 400),
      ]
      expect(placeSelectionToolbar({
        anchor: rects[2]!,
        targetRects: rects,
        size: SIZE,
        viewport: VIEWPORT,
        coarse: true,
        nativeSelection: false,
      }))
        .toEqual({ top: 800 - 30, left: 280 })
    })

    it('places a toolbar of no measured size', () => {
      const anchor = line(300)
      expect(placeSelectionToolbar({
        anchor,
        targetRects: [anchor],
        size: { width: 0, height: 0 },
        viewport: VIEWPORT,
        coarse: true,
        nativeSelection: false,
      }))
        .toEqual({ top: 324, left: 300 })
    })
  })
})

/**
 * A touch platform shows its own selection menu for a native selection, outside the page, where
 * nothing can be stacked over it. The toolbar keeps out of the band where it goes.
 */
describe('the platform selection menu', () => {
  function placeNative(rects: ToolbarBox[], native = true) {
    return placeSelectionToolbar({
      anchor: rects.at(-1)!,
      targetRects: rects,
      size: SIZE,
      viewport: VIEWPORT,
      coarse: true,
      nativeSelection: native,
    })
  }

  it('goes above the selection when there is room', () => {
    expect(platformMenuBand([
      line(300),
      line(320),
    ], VIEWPORT))
      .toEqual({
        top: 300 - PLATFORM_MENU_BAND_PX,
        bottom: 300,
        left: 0,
        right: 400,
      })
  })

  it('goes below the selection when there is no room above', () => {
    expect(platformMenuBand([
      line(30),
      line(50),
    ], VIEWPORT))
      .toEqual({
        top: 70,
        bottom: 70 + PLATFORM_MENU_BAND_PX,
        left: 0,
        right: 400,
      })
  })

  it('leaves the toolbar below the selection when the menu goes above it', () => {
    const rects = [
      line(300),
      line(320),
    ]
    const placed = placeNative(rects)
    expect(placed).toEqual({ top: 340 + 4, left: 280 })
    expect(boxesIntersect(boxAt(placed), platformMenuBand(rects, VIEWPORT))).toBe(false)
  })

  // Near the top, the platform puts its menu below the selection, where the toolbar would go.
  it('puts the toolbar below the menu when the menu goes below the selection', () => {
    const rects = [
      line(30),
      line(50),
    ]
    const placed = placeNative(rects)
    expect(placed).toEqual({ top: 70 + PLATFORM_MENU_BAND_PX + 4, left: 280 })
    expect(boxesIntersect(boxAt(placed), platformMenuBand(rects, VIEWPORT))).toBe(false)
  })

  // Near the bottom, below is out of the viewport, and above is the menu's band.
  it('keeps the toolbar out of the band above the selection', () => {
    const rects = [
      line(740, 20, 200),
      line(760, 20, 200),
    ]
    const placed = placeNative(rects)
    expect(boxesIntersect(boxAt(placed), platformMenuBand(rects, VIEWPORT))).toBe(false)
    for (const rect of rects)
      expect(boxesIntersect(boxAt(placed), rect)).toBe(false)
  })

  // A line range of a code view is no browser selection, so the platform shows no menu for it.
  it('reserves nothing for a selection that is not native', () => {
    expect(placeNative([
      line(30),
      line(50),
    ], false)).toEqual({ top: 70 + 4, left: 280 })
  })

  // A mouse gets no platform menu over the page, so its toolbar keeps its place above the anchor,
  // inside the band that a touch toolbar leaves free.
  it('reserves nothing for a mouse', () => {
    const rects = [
      line(300),
      line(320),
    ]
    const placed = placeSelectionToolbar({
      anchor: rects[1]!,
      targetRects: rects,
      size: SIZE,
      viewport: VIEWPORT,
      coarse: false,
      nativeSelection: true,
    })
    expect(placed).toEqual({ top: 320 - 30 - 4, left: 280 })
    expect(boxesIntersect(boxAt(placed), platformMenuBand(rects, VIEWPORT))).toBe(true)
  })

  // Near the bottom, below is out of the viewport, the band above is the menu's, and the place
  // beside the anchor covers a longer line. The toolbar goes above the menu's band.
  it('goes above the menu when nothing else is free', () => {
    const rects = [
      line(720, 40),
      line(740),
      line(760, 20, 200),
    ]
    const placed = placeNative(rects)
    expect(placed).toEqual({ top: 720 - PLATFORM_MENU_BAND_PX - 30 - 4, left: 40 })
  })
})

describe('visibleBand', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  function stubRect(el: Element, rect: ToolbarBox) {
    el.getBoundingClientRect = () => ({
      ...rect,
      x: rect.left,
      y: rect.top,
      width: rect.right - rect.left,
      height: rect.bottom - rect.top,
      toJSON: () => ({}),
    })
  }

  it('cuts the viewport by an ancestor that scrolls', () => {
    const scroller = document.createElement('div')
    scroller.style.overflowY = 'auto'
    stubRect(scroller, {
      top: 60,
      left: 10,
      bottom: 700,
      right: 390,
    })
    const text = document.createElement('p')
    scroller.append(text)
    document.body.append(scroller)
    expect(visibleBand(text, VIEWPORT)).toEqual({
      top: 60,
      left: 10,
      bottom: 700,
      right: 390,
    })
  })

  it('cuts the viewport by the element itself when it clips', () => {
    const scroller = document.createElement('div')
    scroller.style.overflow = 'hidden'
    stubRect(scroller, {
      top: 100,
      left: 0,
      bottom: 300,
      right: 400,
    })
    document.body.append(scroller)
    expect(visibleBand(scroller, VIEWPORT)).toEqual({
      top: 100,
      left: 0,
      bottom: 300,
      right: 400,
    })
  })

  it('ignores an ancestor that does not clip', () => {
    const wrapper = document.createElement('div')
    stubRect(wrapper, {
      top: 100,
      left: 0,
      bottom: 300,
      right: 400,
    })
    const text = document.createElement('p')
    wrapper.append(text)
    document.body.append(wrapper)
    expect(visibleBand(text, VIEWPORT)).toEqual(VIEWPORT)
  })

  it('keeps the tightest edge of nested clipping ancestors', () => {
    const outer = document.createElement('div')
    outer.style.overflow = 'auto'
    stubRect(outer, {
      top: 50,
      left: 0,
      bottom: 600,
      right: 400,
    })
    const inner = document.createElement('div')
    inner.style.overflowX = 'scroll'
    stubRect(inner, {
      top: 0,
      left: 30,
      bottom: 650,
      right: 370,
    })
    const text = document.createElement('p')
    inner.append(text)
    outer.append(inner)
    document.body.append(outer)
    expect(visibleBand(text, VIEWPORT)).toEqual({
      top: 50,
      left: 30,
      bottom: 600,
      right: 370,
    })
  })

  // Code blocks render inside a shadow root, and the transcript that scrolls them is outside it.
  it('crosses a shadow root to its host', () => {
    const scroller = document.createElement('div')
    scroller.style.overflow = 'auto'
    stubRect(scroller, {
      top: 80,
      left: 0,
      bottom: 500,
      right: 400,
    })
    const host = document.createElement('div')
    const shadow = host.attachShadow({ mode: 'open' })
    const line = document.createElement('div')
    shadow.append(line)
    scroller.append(host)
    document.body.append(scroller)
    expect(visibleBand(line, VIEWPORT)).toEqual({
      top: 80,
      left: 0,
      bottom: 500,
      right: 400,
    })
  })
})
