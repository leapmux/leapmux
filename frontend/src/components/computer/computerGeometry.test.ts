import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ComputerDisplaySchema } from '~/generated/proto/leapmux/v1/computer_pb'
import {
  clipToPicture,
  desktopRectToPane,
  desktopToPane,
  desktopUnitsPerPanePx,
  isOnPicture,
  paneRectToDesktop,
  paneToDesktop,
  pictureMapping,
  placeAtRealSize,
} from './computerGeometry'

function display(displayId: string, originX: number, originY: number, logicalWidth = 1600, logicalHeight = 900) {
  return create(ComputerDisplaySchema, { displayId, originX, originY, logicalWidth, logicalHeight, scaleFactor: 1.5 })
}

// A picture of 800x450 in the middle of a pane of 800x600.
const drawn = { x: 0, y: 75, width: 800, height: 450 }
const displays = [display('main', 0, 0), display('left', -1600, -200)]
const main = pictureMapping('main', displays, drawn)!
const left = pictureMapping('left', displays, drawn)!

describe('pictureMapping', () => {
  it('has no mapping for a picture without a known display', () => {
    expect(pictureMapping('', displays, drawn)).toBeUndefined()
    expect(pictureMapping(undefined, displays, drawn)).toBeUndefined()
    expect(pictureMapping('unplugged', displays, drawn)).toBeUndefined()
    expect(pictureMapping('main', displays, null)).toBeUndefined()
    expect(pictureMapping('empty', [display('empty', 0, 0, 0, 0)], drawn)).toBeUndefined()
  })
})

describe('placeAtRealSize', () => {
  const pane = { width: 801, height: 600 }

  it('centers a picture that fits on whole pixels, whatever the scroll position says', () => {
    expect(placeAtRealSize(pane, { width: 640, height: 480 }, { x: 30, y: 40 })).toEqual({ x: 80, y: 60, width: 640, height: 480 })
    expect(placeAtRealSize(pane, { width: 801, height: 600 }, { x: 30, y: 40 })).toEqual({ x: 0, y: 0, width: 801, height: 600 })
  })

  it('follows the scroll position along each axis that has no room', () => {
    expect(placeAtRealSize(pane, { width: 1920, height: 1080 }, { x: 300, y: 50 })).toEqual({ x: -300, y: -50, width: 1920, height: 1080 })
    expect(placeAtRealSize(pane, { width: 1920, height: 400 }, { x: 300, y: 0 })).toEqual({ x: -300, y: 100, width: 1920, height: 400 })
  })

  it('draws nothing in a pane in the middle of a layout, and for an empty picture', () => {
    expect(placeAtRealSize({ width: 0, height: 0 }, { width: 640, height: 480 }, { x: 0, y: 0 })).toBeNull()
    expect(placeAtRealSize(pane, { width: 0, height: 480 }, { x: 0, y: 0 })).toBeNull()
  })
})

describe('paneToDesktop', () => {
  it('adds the origin of the display that the picture shows, also a negative one', () => {
    expect(paneToDesktop({ x: 400, y: 300 }, main)).toEqual({ x: 800, y: 450 })
    expect(paneToDesktop({ x: 400, y: 300 }, left)).toEqual({ x: -800, y: 250 })
  })

  it('rejects a point beside the picture, and the edge that belongs to the neighbor', () => {
    expect(paneToDesktop({ x: 400, y: 74 }, main)).toBeNull()
    expect(paneToDesktop({ x: -1, y: 300 }, main)).toBeNull()
    expect(paneToDesktop({ x: 800, y: 300 }, main)).toBeNull()
    expect(paneToDesktop({ x: 0, y: 75 }, main)).toEqual({ x: 0, y: 0 })
  })

  it('keeps a drag that leaves the picture on its display', () => {
    expect(paneToDesktop({ x: 5000, y: 5000 }, main, 'clamp')).toEqual({ x: 1599, y: 899 })
    expect(paneToDesktop({ x: -10, y: 0 }, left, 'clamp')).toEqual({ x: -1600, y: -200 })
  })
})

describe('desktopToPane', () => {
  it('inverts paneToDesktop', () => {
    for (const mapping of [main, left])
      expect(desktopToPane(paneToDesktop({ x: 100, y: 200 }, mapping)!, mapping)).toEqual({ x: 100, y: 200 })
  })

  it('places a point of another display outside of the picture', () => {
    expect(isOnPicture(desktopToPane({ x: -10, y: 10 }, main), drawn)).toBe(false)
    expect(isOnPicture(desktopToPane({ x: 10, y: 10 }, main), drawn)).toBe(true)
  })
})

describe('desktopRectToPane', () => {
  it('inverts paneRectToDesktop', () => {
    const rect = { x: 100, y: 100, width: 200, height: 50 }
    expect(paneRectToDesktop(rect, left)).toEqual({ x: -1400, y: -150, width: 400, height: 100 })
    expect(desktopRectToPane(paneRectToDesktop(rect, left), left)).toEqual(rect)
  })
})

describe('clipToPicture', () => {
  it('keeps the part of a rectangle that lies on the picture', () => {
    expect(clipToPicture({ x: -50, y: 0, width: 150, height: 200 }, drawn)).toEqual({ x: 0, y: 75, width: 100, height: 125 })
    expect(clipToPicture({ x: 0, y: 0, width: 800, height: 75 }, drawn)).toBeNull()
  })
})

describe('desktopUnitsPerPanePx', () => {
  it('converts a distance in the pane to units of the desktop', () => {
    expect(desktopUnitsPerPanePx(main)).toBe(2)
  })
})
