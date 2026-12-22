import { mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import { samplePointerFrames, writePointerOverlay } from './siteVideoPointer'

type RenderArgs = ConstructorParameters<typeof import('@resvg/resvg-js').Resvg>
const renders = vi.hoisted(() => [] as RenderArgs[])

vi.mock(import('@resvg/resvg-js'), async (importOriginal) => {
  const original = await importOriginal()
  return {
    ...original,
    Resvg: class extends original.Resvg {
      constructor(...args: RenderArgs) {
        super(...args)
        renders.push(args)
      }
    },
  }
})

describe('writePointerOverlay', () => {
  it('renders the same cursor and ripple pixels without scanning system fonts', async () => {
    const root = resolve(import.meta.dirname, '../../.tmp')
    mkdirSync(root, { recursive: true })
    const dir = mkdtempSync(join(root, 'pointer-'))
    const { Resvg } = await vi.importActual<typeof import('@resvg/resvg-js')>('@resvg/resvg-js')
    try {
      const frames = samplePointerFrames([
        {
          kind: 'move',
          x: 15,
          y: 30,
          tMs: 0,
          glide: 0,
        },
        {
          kind: 'click',
          x: 18,
          y: 30,
          tMs: 100,
          glide: 0,
        },
        {
          kind: 'wheel',
          x: 18,
          y: 31,
          tMs: 200,
          glide: 0,
        },
      ], 300, 10)
      const overlay = writePointerOverlay(dir, frames, 2)
      expect(renders).toHaveLength(3)
      for (const [index, [svg, options]] of renders.entries()) {
        expect(options?.font?.loadSystemFonts).toBe(false)
        const path = overlay.sequencePath.replace('%06d', String(index).padStart(6, '0'))
        expect(readFileSync(path).equals(new Resvg(svg).render().asPng())).toBe(true)
      }
    }
    finally {
      renders.length = 0
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('draws no cursor in the touch style, and draws each tap as a fingertip with a click ripple', () => {
    const root = resolve(import.meta.dirname, '../../.tmp')
    mkdirSync(root, { recursive: true })
    const dir = mkdtempSync(join(root, 'pointer-touch-'))
    try {
      const events = [
        {
          kind: 'move' as const,
          x: 40,
          y: 60,
          tMs: 0,
          glide: 0,
        },
        {
          kind: 'click' as const,
          x: 40,
          y: 60,
          tMs: 100,
          glide: 0,
        },
      ]
      const cursor = writePointerOverlay(dir, samplePointerFrames(events, 1000, 10), 2)
      const cursorSvgs = renders.splice(0).map(([svg]) => String(svg))
      const touch = writePointerOverlay(dir, samplePointerFrames(events, 1000, 10, 'touch'), 2, 'touch')
      const touchSvgs = renders.splice(0).map(([svg]) => String(svg))

      // The cursor style places its arrow on the page. The touch style keeps layer 0 off the page.
      expect(cursor.layers[0]!.x).not.toBe(String(-cursor.spriteSize))
      expect(touch.layers[0]!.x).toBe(String(-touch.spriteSize))
      expect(cursorSvgs.some(svg => svg.includes('<path'))).toBe(true)
      expect(touchSvgs.some(svg => svg.includes('<path'))).toBe(false)
      expect(cursorSvgs.some(svg => svg.includes('fill="#475569"'))).toBe(false)
      // The tap starts as a fingertip with the blue click ripple around it...
      const fingertip = (svg: string) => svg.includes('fill="#475569"')
      const ripple = (svg: string) => svg.includes('#2563eb')
      expect(touchSvgs.some(svg => fingertip(svg) && ripple(svg))).toBe(true)
      // ...and the fingertip stays after the ripple has ended.
      expect(touchSvgs.some(svg => fingertip(svg) && !ripple(svg))).toBe(true)
    }
    finally {
      renders.length = 0
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

describe('samplePointerFrames', () => {
  it('fades the cursor out at a key press, keeps it hidden while typing, and fades it in at the next move', () => {
    const at = (tMs: number, kind: 'move' | 'click' | 'key', x = 40) => ({ kind, x, y: 60, tMs, glide: 0 })
    const frames = samplePointerFrames([
      at(0, 'move'),
      at(100, 'key'),
      at(150, 'key'),
      at(1000, 'move', 41),
    ], 1300, 10)
    const opacityAt = (tMs: number) => {
      const frame = frames[tMs / 100]!
      return frame.cursor === undefined
        ? 0
        : frame.cursorOpacity ?? 1
    }
    expect(opacityAt(0)).toBe(1)
    expect(opacityAt(100)).toBe(1)
    // 100 ms into the 220 ms fade-out.
    expect(opacityAt(200)).toBe(0.55)
    expect(opacityAt(400)).toBe(0)
    expect(opacityAt(900)).toBe(0)
    // The move at 1000 ms starts the 160 ms fade-in from zero.
    expect(opacityAt(1000)).toBe(0)
    expect(opacityAt(1100)).toBe(0.63)
    expect(opacityAt(1200)).toBe(1)
    // A key press draws no ripple.
    expect(frames.every(frame => frame.ripples.length === 0)).toBe(true)
  })

  it('fades the cursor in from where its fade-out stopped when a click comes early', () => {
    const at = (tMs: number, kind: 'move' | 'click' | 'key') => ({ kind, x: 40, y: 60, tMs, glide: 0 })
    const frames = samplePointerFrames([
      at(0, 'move'),
      at(100, 'key'),
      at(200, 'click'),
    ], 400, 10)
    // At 200 ms the cursor has 0.545 left, and 100 ms of fade-in add 0.625.
    expect(frames[3]!.cursorOpacity).toBeUndefined()
    expect(frames[3]!.cursor).toEqual({ x: 40, y: 60 })
    expect(frames[2]!.cursorOpacity).toBe(0.55)
  })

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
    expect(frames[8]?.cursor?.x).toBeGreaterThan(80)
    expect(frames[8]?.cursor?.x).toBeLessThan(100)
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

  // A phone has no cursor that leads the eye to a tap, so a tap stays longer than a click.
  it('keeps a tap of the touch style on screen longer than a click', () => {
    const events = [
      {
        kind: 'click' as const,
        x: 20,
        y: 30,
        tMs: 0,
        glide: 0,
      },
    ]
    const click = samplePointerFrames(events, 1000, 10)
    expect(click[3]?.ripples).toHaveLength(1)
    expect(click[4]?.ripples).toEqual([])

    const tap = samplePointerFrames(events, 1000, 10, 'touch')
    expect(tap[7]?.ripples).toHaveLength(1)
    expect(tap[7]!.ripples[0]!.progress).toBeCloseTo(700 / 800)
    expect(tap[8]?.ripples).toEqual([])
  })

  it('keeps a wheel step as short in the touch style as in the cursor style', () => {
    const events = [
      {
        kind: 'wheel' as const,
        x: 20,
        y: 30,
        tMs: 0,
        glide: 0,
      },
    ]
    expect(samplePointerFrames(events, 1000, 10, 'touch')).toEqual(samplePointerFrames(events, 1000, 10))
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

  it('glides to an unmarked click without moving its ripple earlier', () => {
    const frames = samplePointerFrames([
      {
        kind: 'move',
        x: 20,
        y: 40,
        tMs: 0,
        glide: 0,
      },
      {
        kind: 'move',
        x: 220,
        y: 440,
        tMs: 1000,
        glide: 0,
      },
      {
        kind: 'click',
        x: 220,
        y: 440,
        tMs: 1000,
        glide: 0,
      },
    ], 1100, 20)
    expect(frames[14]?.cursor).toEqual({ x: 20, y: 40 })
    expect(frames[17]?.cursor).toEqual({ x: 120, y: 240 })
    expect(frames[19]?.ripples).toEqual([])
    expect(frames[20]?.cursor).toEqual({ x: 220, y: 440 })
    expect(frames[20]?.ripples).toEqual([
      {
        kind: 'click',
        x: 220,
        y: 440,
        progress: 0,
      },
    ])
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

  it('keeps moving over successive frames when input jumps within one frame', () => {
    const frames = samplePointerFrames([
      {
        kind: 'move',
        x: 0,
        y: 100,
        tMs: 0,
        glide: 0,
      },
      {
        kind: 'move',
        x: 0,
        y: 100,
        tMs: 100,
        glide: 0,
      },
      {
        kind: 'move',
        x: 400,
        y: 100,
        tMs: 100,
        glide: 0,
      },
    ], 500, 30)
    expect(frames.slice(2, 8).map(frame => frame.cursor?.x)).toEqual([0, 100, 200, 300, 400, 400])
  })
})
