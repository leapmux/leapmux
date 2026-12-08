import type { FrameMetrics } from './browserGeometry'
import { describe, expect, it } from 'vitest'
import { fitFrame, pagePxPerPanePx, pageToPane, paneToPage } from './browserGeometry'

const PAGE_1280: FrameMetrics = {
  deviceWidth: 1280,
  deviceHeight: 800,
  pageScaleFactor: 1,
  offsetTop: 0,
}

describe('fitFrame', () => {
  it('scales a 1280x800 frame into a 640x800 pane at 640x400, centered', () => {
    expect(fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })).toEqual({
      x: 0,
      y: 200,
      width: 640,
      height: 400,
    })
  })

  it('letterboxes the sides of a pane that is wider than the frame', () => {
    expect(fitFrame({ width: 1000, height: 400 }, { width: 1280, height: 800 })).toEqual({
      x: 180,
      y: 0,
      width: 640,
      height: 400,
    })
  })

  // A small page viewport keeps its real size instead of blowing up its pixels.
  it('never draws a frame larger than its own size', () => {
    expect(fitFrame({ width: 2000, height: 1600 }, { width: 390, height: 844 })).toEqual({
      x: 805,
      y: 378,
      width: 390,
      height: 844,
    })
  })

  it('enlarges the frame while preserving its aspect when the caller allows it', () => {
    expect(fitFrame({ width: 1000, height: 800 }, { width: 400, height: 200 }, true)).toEqual({
      x: 0,
      y: 150,
      width: 1000,
      height: 500,
    })
  })

  it('draws nothing in a pane of 0x0', () => {
    expect(fitFrame({ width: 0, height: 0 }, { width: 1280, height: 800 })).toBeNull()
  })

  it('draws nothing for a frame of no size, or a negative size', () => {
    expect(fitFrame({ width: 640, height: 480 }, { width: 0, height: 800 })).toBeNull()
    expect(fitFrame({ width: -1, height: 480 }, { width: 1280, height: 800 })).toBeNull()
  })

  // A size that a layout read could not state reads as NaN, which no
  // comparison holds.
  it('draws nothing for a size that is not a number', () => {
    expect(fitFrame({ width: Number.NaN, height: 480 }, { width: 1280, height: 800 })).toBeNull()
    expect(fitFrame({ width: 640, height: 480 }, { width: 1280, height: Number.NaN })).toBeNull()
  })

  it('draws a frame that matches the pane exactly at its full size, with no letterbox', () => {
    expect(fitFrame({ width: 1280, height: 800 }, { width: 1280, height: 800 })).toEqual({
      x: 0,
      y: 0,
      width: 1280,
      height: 800,
    })
  })
})

describe('paneToPage', () => {
  const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })

  it('maps the drawn center to the page center', () => {
    expect(paneToPage({ x: 320, y: 400 }, drawn, PAGE_1280)).toEqual({ x: 640, y: 400 })
  })

  it('maps the drawn top-left corner to the page origin', () => {
    expect(paneToPage({ x: 0, y: 200 }, drawn, PAGE_1280)).toEqual({ x: 0, y: 0 })
  })

  it('returns null for a point in the letterbox', () => {
    expect(paneToPage({ x: 320, y: 100 }, drawn, PAGE_1280)).toBeNull()
    expect(paneToPage({ x: 320, y: 700 }, drawn, PAGE_1280)).toBeNull()
  })

  it('returns null on the far edges, which belong to the letterbox', () => {
    expect(paneToPage({ x: 640, y: 400 }, drawn, PAGE_1280)).toBeNull()
    expect(paneToPage({ x: 320, y: 600 }, drawn, PAGE_1280)).toBeNull()
  })

  it('returns null for every point when nothing is drawn', () => {
    const none = fitFrame({ width: 0, height: 0 }, { width: 1280, height: 800 })
    expect(paneToPage({ x: 0, y: 0 }, none, PAGE_1280)).toBeNull()
    expect(paneToPage({ x: 320, y: 400 }, none, PAGE_1280)).toBeNull()
  })

  it('returns null for metadata of no size', () => {
    expect(paneToPage({ x: 320, y: 400 }, drawn, { ...PAGE_1280, deviceWidth: 0 })).toBeNull()
    expect(paneToPage({ x: 320, y: 400 }, drawn, { ...PAGE_1280, deviceHeight: 0 })).toBeNull()
  })

  it('returns null for a point left of the drawn frame or above it', () => {
    const letterboxed = fitFrame({ width: 1000, height: 400 }, { width: 1280, height: 800 })
    expect(paneToPage({ x: 179.5, y: 200 }, letterboxed, PAGE_1280)).toBeNull()
    expect(paneToPage({ x: 500, y: -1 }, letterboxed, PAGE_1280)).toBeNull()
    // The near edges belong to the frame.
    expect(paneToPage({ x: 180, y: 0 }, letterboxed, PAGE_1280)).toEqual({ x: 0, y: 0 })
  })

  // A page zoomed by 2 shows 2 DIP per page px, and its content starts 56 DIP
  // below the frame's top edge.
  it('takes the page scale factor and the top offset into account', () => {
    const metrics: FrameMetrics = {
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 2,
      offsetTop: 56,
    }
    // 1 pane px = 2 DIP here, so (100, 228) in the pane is (200, 56) in the
    // frame: the content's top-left corner.
    expect(paneToPage({ x: 100, y: 228 }, drawn, metrics)).toEqual({ x: 100, y: 0 })
    expect(paneToPage({ x: 320, y: 400 }, drawn, metrics)).toEqual({ x: 320, y: 172 })
  })

  it('returns null for a point above the content\'s top edge', () => {
    const metrics: FrameMetrics = {
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 1,
      offsetTop: 56,
    }
    expect(paneToPage({ x: 100, y: 210 }, drawn, metrics)).toBeNull()
  })

  it('reads an unset page scale factor as none', () => {
    expect(paneToPage({ x: 320, y: 400 }, drawn, { ...PAGE_1280, pageScaleFactor: 0 })).toEqual({ x: 640, y: 400 })
  })
})

describe('pageToPane', () => {
  const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })

  it('maps a page box into the drawn frame', () => {
    expect(pageToPane({
      x: 640,
      y: 400,
      width: 200,
      height: 40,
    }, drawn, PAGE_1280)).toEqual({
      x: 320,
      y: 400,
      width: 100,
      height: 20,
    })
  })

  it('returns null when nothing is drawn', () => {
    expect(pageToPane({ x: 0, y: 0, width: 10, height: 10 }, null, PAGE_1280)).toBeNull()
  })

  it('returns null for metadata of no size', () => {
    const box = { x: 0, y: 0, width: 10, height: 10 }
    expect(pageToPane(box, drawn, { ...PAGE_1280, deviceWidth: 0 })).toBeNull()
    expect(pageToPane(box, drawn, { ...PAGE_1280, deviceHeight: 0 })).toBeNull()
  })

  // A box that the page scrolled partly out of view is where the element is;
  // the popover points there, not at the frame's edge.
  it('maps a box partly above the page viewport partly above the drawn frame, unclipped', () => {
    expect(pageToPane({
      x: 100,
      y: -40,
      width: 200,
      height: 80,
    }, drawn, PAGE_1280)).toEqual({
      x: 50,
      y: 180,
      width: 100,
      height: 40,
    })
  })

  it('reads an unset page scale factor as none', () => {
    expect(pageToPane({
      x: 640,
      y: 400,
      width: 200,
      height: 40,
    }, drawn, { ...PAGE_1280, pageScaleFactor: 0 })).toEqual({
      x: 320,
      y: 400,
      width: 100,
      height: 20,
    })
  })

  for (const metrics of [
    PAGE_1280,
    {
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 2,
      offsetTop: 56,
    },
    {
      deviceWidth: 390,
      deviceHeight: 844,
      pageScaleFactor: 1.5,
      offsetTop: 0,
    },
  ]) {
    it(`inverts paneToPage at scale ${metrics.pageScaleFactor} and offset ${metrics.offsetTop}`, () => {
      const frameDrawn = fitFrame({ width: 640, height: 800 }, { width: metrics.deviceWidth, height: metrics.deviceHeight })!
      const inside = (fx: number, fy: number) => ({ x: frameDrawn.x + frameDrawn.width * fx, y: frameDrawn.y + frameDrawn.height * fy })
      for (const point of [
        inside(0.3, 0.7),
        inside(0.8, 0.4),
      ]) {
        const page = paneToPage(point, frameDrawn, metrics)
        expect(page).not.toBeNull()
        const back = pageToPane({
          x: page!.x,
          y: page!.y,
          width: 0,
          height: 0,
        }, frameDrawn, metrics)
        expect(back!.x).toBeCloseTo(point.x, 9)
        expect(back!.y).toBeCloseTo(point.y, 9)
      }
    })
  }
})

describe('pagePxPerPanePx', () => {
  it('is the page width over the drawn width', () => {
    const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })
    expect(pagePxPerPanePx(drawn, PAGE_1280)).toBe(2)
    expect(pagePxPerPanePx(drawn, { ...PAGE_1280, pageScaleFactor: 2 })).toBe(1)
  })

  it('is 1 when nothing is drawn', () => {
    expect(pagePxPerPanePx(null, PAGE_1280)).toBe(1)
  })

  it('is 1 for a drawn frame of no width, or metadata of no width', () => {
    expect(pagePxPerPanePx({ x: 0, y: 0, width: 0, height: 400 }, PAGE_1280)).toBe(1)
    const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })
    expect(pagePxPerPanePx(drawn, { ...PAGE_1280, deviceWidth: 0 })).toBe(1)
  })

  it('reads an unset page scale factor as none', () => {
    const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })
    expect(pagePxPerPanePx(drawn, { ...PAGE_1280, pageScaleFactor: 0 })).toBe(2)
  })

  // A small page viewport drawn at its own size spans one page px per pane px.
  it('is 1 for a frame drawn at its own size', () => {
    const metrics: FrameMetrics = {
      deviceWidth: 390,
      deviceHeight: 844,
      pageScaleFactor: 1,
      offsetTop: 0,
    }
    const drawn = fitFrame({ width: 2000, height: 1600 }, { width: 390, height: 844 })
    expect(pagePxPerPanePx(drawn, metrics)).toBe(1)
  })
})
