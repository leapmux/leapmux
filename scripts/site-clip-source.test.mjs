// Tests the choice between the two sizes of a site clip
// (site/assets/js/lib/clip-source.mjs).

import { describe, expect, it } from 'bun:test'
import { chooseClipSource } from '../site/assets/js/lib/clip-source.mjs'

const SMALL = '/videos/docs/agent-fleet-dark.mp4'
const LARGE = '/videos/docs/agent-fleet-dark-2x.mp4'
function choose(cssWidth, devicePixelRatio, smallWidth = 1280) {
  return chooseClipSource({
    small: SMALL,
    large: LARGE,
    smallWidth,
    cssWidth,
    devicePixelRatio,
  })
}

describe('chooseClipSource', () => {
  it('gives a dense wide screen the large clip', () => {
    // The scenes of the landing page on a MacBook: 1216 CSS pixels at a ratio of 2.
    expect(choose(1216, 2)).toBe(LARGE)
    expect(choose(960, 2)).toBe(LARGE)
    expect(choose(1216, 3)).toBe(LARGE)
  })

  it('gives a clip of the manual on a dense screen the large clip', () => {
    // 720 CSS pixels at a ratio of 2 are 1440 device pixels. The small clip would be enlarged
    // there, and the text of its panes would look blurred.
    expect(choose(720, 2)).toBe(LARGE)
    expect(choose(768, 2)).toBe(LARGE)
    expect(choose(900, 1.5)).toBe(LARGE)
  })

  it('gives a plain screen the small clip while the element is at most as wide as that clip', () => {
    expect(choose(720, 1)).toBe(SMALL)
    expect(choose(1216, 1)).toBe(SMALL)
    expect(choose(1280, 1)).toBe(SMALL)
  })

  it('gives a plain screen the large clip when the element is wider than the small clip', () => {
    expect(choose(1500, 1)).toBe(LARGE)
    expect(choose(2560, 1)).toBe(LARGE)
  })

  it('gives a phone the small clip', () => {
    expect(choose(342, 3)).toBe(SMALL)
    expect(choose(390, 3)).toBe(SMALL)
    expect(choose(412, 2.625)).toBe(SMALL)
  })

  it('gives a slot of a dense screen the small clip when the slot shows exactly that clip', () => {
    // The clip beside the text of a landing page section: 640 CSS pixels at a ratio of 2.
    expect(choose(640, 2)).toBe(SMALL)
    expect(choose(480, 2)).toBe(SMALL)
  })

  it('changes to the large clip at the first whole device pixel beyond the small clip', () => {
    expect(choose(1280, 1)).toBe(SMALL)
    expect(choose(1281, 1)).toBe(LARGE)
    expect(choose(640, 2)).toBe(SMALL)
    expect(choose(640.5, 2)).toBe(LARGE)
    // A part of a device pixel does not count: a layout width is seldom a whole number.
    expect(choose(1280.9, 1)).toBe(SMALL)
    expect(choose(640.4, 2)).toBe(SMALL)
  })

  it('follows the width of the small clip', () => {
    expect(choose(600, 2, 640)).toBe(LARGE)
    expect(choose(600, 2, 1280)).toBe(SMALL)
    expect(choose(600, 2, 1200)).toBe(SMALL)
    expect(choose(600, 2, 1199)).toBe(LARGE)
  })

  it('gives the small clip when a value is absent, zero, negative, or no number', () => {
    for (const [cssWidth, ratio, smallWidth] of [
      [0, 2, 1280],
      [-1216, 2, 1280],
      [Number.NaN, 2, 1280],
      [undefined, 2, 1280],
      [1216, 2, 0],
      [1216, 2, null],
      [1216, 2, 'wide'],
      [1216, -2, 1280],
      [0.4, 2, 1280],
    ])
      expect(choose(cssWidth, ratio, smallWidth), JSON.stringify([cssWidth, ratio, smallWidth])).toBe(SMALL)
  })

  it('gives the small clip when the element states no width', () => {
    // The helper above gives an absent width its default, so this case calls the function itself.
    expect(chooseClipSource({
      small: SMALL,
      large: LARGE,
      cssWidth: 1216,
      devicePixelRatio: 2,
    })).toBe(SMALL)
  })

  it('treats an absent pixel ratio as 1, and reads numbers that arrive as text', () => {
    expect(choose(1600, undefined)).toBe(LARGE)
    expect(choose(1216, undefined)).toBe(SMALL)
    expect(choose(1216, 0)).toBe(SMALL)
    expect(chooseClipSource({
      small: SMALL,
      large: LARGE,
      smallWidth: '1280',
      cssWidth: '1216',
      devicePixelRatio: '2',
    })).toBe(LARGE)
  })

  it('gives the small clip when the element states no large clip', () => {
    for (const large of [undefined, '', null]) {
      expect(chooseClipSource({
        small: SMALL,
        large,
        smallWidth: 1280,
        cssWidth: 1216,
        devicePixelRatio: 2,
      })).toBe(SMALL)
    }
  })
})
