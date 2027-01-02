import { describe, expect, it } from 'vitest'
import { SIDE_CHAT_MAX_HEIGHT_PX, sideChatSpot } from './sideChatPlacement'

const viewport = { left: 0, top: 0, right: 1400, bottom: 900 }
const size = { width: 430, height: 200 }
/** A message of a chat between two sidebars, and the words that the user selected in it. */
const message = (top: number, height: number) => new DOMRect(250, top, 900, height)
const words = (top: number) => new DOMRect(300, top, 120, 20)
const COMPOSER_TOP = 800

describe('sideChatSpot', () => {
  it('opens above the whole message, and keeps its bottom edge there', () => {
    expect(sideChatSpot({ selection: words(560), content: message(500, 120), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, bottom: 492, maxHeight: 484 })
  })

  it('limits the height also with a lot of space', () => {
    expect(sideChatSpot({ selection: words(850) }, size, viewport)).toMatchObject({ bottom: 842, maxHeight: SIDE_CHAT_MAX_HEIGHT_PX })
  })

  it('opens above whenever a fully grown card fits there', () => {
    // The card needs its own height, and a gap at each of its ends.
    const exact = SIDE_CHAT_MAX_HEIGHT_PX + 16
    const tall = { ...viewport, bottom: 2000 }
    expect(sideChatSpot({ selection: words(exact) }, size, tall)).toEqual({ left: 300, bottom: exact - 8, maxHeight: SIDE_CHAT_MAX_HEIGHT_PX })
    expect(sideChatSpot({ selection: words(exact - 1) }, size, tall)).toEqual({ left: 300, top: exact + 27, maxHeight: SIDE_CHAT_MAX_HEIGHT_PX })
  })

  it('opens on the side with more room when a fully grown card does not fit above', () => {
    // The words are 20 px high, so both sides are equal at 440.
    expect(sideChatSpot({ selection: words(440) }, size, viewport)).toEqual({ left: 300, bottom: 432, maxHeight: 424 })
    expect(sideChatSpot({ selection: words(441) }, size, viewport)).toEqual({ left: 300, bottom: 433, maxHeight: 425 })
    expect(sideChatSpot({ selection: words(439) }, size, viewport)).toEqual({ left: 300, top: 467, maxHeight: 425 })
  })

  it('compares the space above a message with the space down to the composer', () => {
    // The whole viewport below has more room, and the card would cover the composer there.
    expect(sideChatSpot({ selection: words(400), content: message(380, 60), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, bottom: 372, maxHeight: 364 })
    expect(sideChatSpot({ selection: words(340), content: message(320, 60), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, top: 388, maxHeight: 404 })
  })

  it('opens between the message and the composer without room above', () => {
    expect(sideChatSpot({ selection: words(100), content: message(80, 120), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, top: 208, maxHeight: 560 })
    expect(sideChatSpot({ selection: words(100), content: message(80, 220), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, top: 308, maxHeight: COMPOSER_TOP - 300 - 16 })
  })

  it('covers the composer only when the space above it is too small', () => {
    expect(sideChatSpot({ selection: words(100), content: message(80, 520), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, top: 608, maxHeight: 284 })
  })

  it('goes to the side with the most space without room above and below', () => {
    expect(sideChatSpot({ selection: new DOMRect(500, 100, 300, 700) }, size, viewport)).toEqual({ left: 808, top: 100, maxHeight: 560 })
    expect(sideChatSpot({ selection: new DOMRect(700, 100, 300, 700) }, size, viewport)).toEqual({ left: 262, top: 100, maxHeight: 560 })
  })

  it('leaves the selected words free when the message fills the view', () => {
    expect(sideChatSpot({ selection: words(500), content: message(40, 760), bottomLimit: COMPOSER_TOP }, size, viewport))
      .toEqual({ left: 300, bottom: 492, maxHeight: 484 })
  })

  it('stays usable and in the viewport when nothing has room', () => {
    const narrow = { left: 0, top: 0, right: 700, bottom: 400 }
    expect(sideChatSpot({ selection: new DOMRect(0, 100, 700, 280) }, size, narrow)).toEqual({ left: 8, top: 8, maxHeight: 240 })
    expect(sideChatSpot({ selection: new DOMRect(0, 20, 700, 280) }, size, narrow)).toEqual({ left: 8, bottom: 392, maxHeight: 240 })
  })

  it('keeps the card inside the left and the right edge', () => {
    expect(sideChatSpot({ selection: new DOMRect(1390, 500, 10, 10) }, size, viewport).left).toBe(962)
    expect(sideChatSpot({ selection: new DOMRect(-20, 500, 10, 10) }, size, viewport).left).toBe(8)
  })

  it('needs room for the present height of a tall card', () => {
    expect(sideChatSpot({ selection: words(300) }, { width: 430, height: 400 }, viewport)).toMatchObject({ top: 328 })
  })
})
