import { describe, expect, it } from 'vitest'
import { createDrawnFrames } from './drawnFrames'

describe('createDrawnFrames', () => {
  it('returns the metadata of a frame when both halves arrived, in either order', () => {
    const frames = createDrawnFrames<string>()
    expect(frames.received(1n, 'one', false)).toBeUndefined()
    expect(frames.drawn(1n)).toBe('one')
    expect(frames.drawn(2n)).toBeUndefined()
    expect(frames.received(2n, 'two', false)).toBe('two')
  })

  it('returns nothing for a frame that the decoder skipped', () => {
    const frames = createDrawnFrames<string>()
    frames.received(1n, 'one', false)
    frames.received(2n, 'two', false)
    expect(frames.drawn(2n)).toBe('two')
    expect(frames.drawn(1n)).toBeUndefined()
    expect(frames.received(1n, 'one again', false)).toBeUndefined()
  })

  it('forgets both halves with a new stream', () => {
    const frames = createDrawnFrames<string>()
    frames.received(9n, 'old', false)
    frames.drawn(8n)
    frames.reset()
    expect(frames.drawn(9n)).toBeUndefined()
    frames.reset()
    frames.received(1n, 'new', false)
    expect(frames.drawn(1n)).toBe('new')
  })

  it('keeps a limited number of frames that the decoder never draws', () => {
    const frames = createDrawnFrames<string>()
    for (let seq = 0n; seq < 100n; seq++)
      frames.received(seq, `frame ${seq}`, false)
    expect(frames.drawn(50n)).toBeUndefined()
    expect(frames.drawn(99n)).toBe('frame 99')
  })

  it('reports an image that the decoder took and did not draw, whichever half is first', () => {
    const frames = createDrawnFrames<string>()
    frames.received(1n, 'one', true)
    expect(frames.newestLostImage()).toBeUndefined()
    frames.consumed(1n)
    expect(frames.newestLostImage()).toBe(1n)
    frames.consumed(2n)
    frames.received(2n, 'two', true)
    expect(frames.newestLostImage()).toBe(2n)
  })

  it('reports no loss for an image that a newer one replaced or that is on the canvas', () => {
    const frames = createDrawnFrames<string>()
    frames.received(1n, 'one', true)
    frames.received(2n, 'two', true)
    frames.consumed(1n)
    expect(frames.newestLostImage()).toBeUndefined()
    frames.drawn(2n)
    frames.consumed(2n)
    expect(frames.newestLostImage()).toBeUndefined()
  })

  it('reports no loss for a video frame that the decoder holds back', () => {
    const frames = createDrawnFrames<string>()
    frames.received(1n, 'one', false)
    frames.consumed(1n)
    expect(frames.newestLostImage()).toBeUndefined()
  })
})
