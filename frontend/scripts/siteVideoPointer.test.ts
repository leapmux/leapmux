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
})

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
