import { describe, expect, it } from 'vitest'
import { samplePointerFrames } from './siteVideoPointer'

describe('samplePointerFrames', () => {
  it('eases the cursor on every output frame even when input events are sparse', () => {
    const frames = samplePointerFrames([
      {
        kind: 'move',
        x: 20,
        y: 40,
        tMs: 0,
        glide: 1,
      },
      {
        kind: 'move',
        x: 48,
        y: 82,
        tMs: 100,
        glide: 1,
      },
      {
        kind: 'move',
        x: 80,
        y: 130,
        tMs: 200,
        glide: 1,
      },
      {
        kind: 'click',
        x: 100,
        y: 130,
        tMs: 300,
        glide: 0,
      },
    ], 320, 30)
    const xPositions = frames.slice(0, 7).map(frame => frame.cursor!.x)
    expect(xPositions).toEqual([
      ...new Set(xPositions),
    ].sort((a, b) => a - b))
    expect(frames[0]?.cursor).toEqual({ x: 20, y: 40 })
    expect(frames[3]?.cursor).toEqual({ x: 50, y: 85 })
    expect(frames[6]?.cursor).toEqual({ x: 80, y: 130 })
    expect(xPositions[6]! - xPositions[5]!).toBeLessThan(xPositions[5]! - xPositions[4]!)
    expect(frames[8]?.cursor).toEqual({ x: 80, y: 130 })
    expect(frames[9]?.cursor).toEqual({ x: 100, y: 130 })
    expect(frames[9]?.ripples).toEqual([
      {
        kind: 'click',
        x: 100,
        y: 130,
        progress: 0,
      },
    ])
  })

  it('advances overlapping click and wheel ripples on each frame and ends them independently', () => {
    const frames = samplePointerFrames([
      {
        kind: 'click',
        x: 20,
        y: 30,
        tMs: 0,
        glide: 0,
      },
      {
        kind: 'wheel',
        x: 40,
        y: 50,
        tMs: 100,
        glide: 0,
      },
    ], 500, 30)
    for (let index = 1; index < 11; ++index)
      expect(frames[index]!.ripples[0]!.progress).toBeGreaterThan(frames[index - 1]!.ripples[0]!.progress)
    for (let index = 4; index < 11; ++index)
      expect(frames[index]!.ripples[1]!.progress).toBeGreaterThan(frames[index - 1]!.ripples[1]!.progress)
    expect(frames[11]?.ripples.map(ripple => ripple.kind)).toEqual(['wheel'])
    expect(frames[12]?.ripples).toEqual([])
    expect(frames[12]?.cursor).toEqual({ x: 20, y: 30 })
  })

  it('keeps the first frame unmarked until the first input and preserves an explicit initial position', () => {
    expect(samplePointerFrames([], 100, 30)).toEqual(Array.from({ length: 3 }, () => ({ cursor: undefined, ripples: [] })))
    const initial = {
      kind: 'move' as const,
      x: 0,
      y: 12,
      tMs: -1,
      glide: 0,
    }
    expect(samplePointerFrames([initial], 100, 30)[0]?.cursor).toEqual({ x: 0, y: 12 })
  })
})
