// Tests the choice between the two sizes of a site clip
// (site/assets/js/lib/clip-source.mjs).

import { describe, expect, it } from 'bun:test'
import { chooseClipSource, LARGE_CLIP_THRESHOLD } from '../site/assets/js/lib/clip-source.mjs'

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

  it('gives a screen of ordinary density the small clip, also when the element is wide', () => {
    expect(choose(1216, 1)).toBe(SMALL)
    expect(choose(1280, 1)).toBe(SMALL)
    expect(choose(1500, 1)).toBe(SMALL)
  })

  it('gives a phone the small clip', () => {
    expect(choose(342, 3)).toBe(SMALL)
    expect(choose(390, 3)).toBe(SMALL)
    expect(choose(412, 2.625)).toBe(SMALL)
  })

  it('gives a small slot of a dense screen the small clip', () => {
    // The clip beside the text of a landing page section: 640 CSS pixels at a ratio of 2.
    expect(choose(640, 2)).toBe(SMALL)
  })

  it('changes to the large clip only above the threshold', () => {
    const limit = 1280 * LARGE_CLIP_THRESHOLD
    expect(choose(limit, 1)).toBe(SMALL)
    expect(choose(limit + 1, 1)).toBe(LARGE)
    expect(choose(limit / 2, 2)).toBe(SMALL)
    expect(choose(limit / 2 + 1, 2)).toBe(LARGE)
  })

  it('follows the width of the small clip', () => {
    expect(choose(700, 2, 640)).toBe(LARGE)
    expect(choose(700, 2, 1280)).toBe(SMALL)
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
