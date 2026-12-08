import type { Locator } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  buildConcatManifest,
  buildEncodeArgs,
  buildVideoFilterGraph,
  buildZoompanExpressions,
  computeTargetCameraFrame,
  DEFAULT_ZOOM_SETTLE_MS,
  DEFAULT_ZOOM_TRANSITION_MS,
  evaluateCameraAt,
  fullCameraFrame,
  mergeWaitCuts,
  resolveZoomWaitMs,
  retimeAfterWaitCuts,
  retimeCapturedFrames,
  SiteVideoRecorder,
} from './siteVideoRecorder'

const VIEWPORT = { width: 1280, height: 800 }

describe('SiteVideoRecorder clickLocator', () => {
  it('scrolls before the glide and sends the click after the cursor arrives', async () => {
    const calls: string[] = []
    const locator = {
      scrollIntoViewIfNeeded: async () => { calls.push('scroll') },
      boundingBox: async () => ({
        x: 700,
        y: 100,
        width: 80,
        height: 40,
      }),
      click: async (options?: { trial?: boolean }) => { calls.push(options?.trial ? 'trial' : 'click') },
    } as Locator
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), {
      shortenWait: async (_keepMs: number, waitForReady: () => Promise<void>) => waitForReady(),
      movePointer: async (x: number, y: number) => { calls.push(`glide ${x},${y}`) },
      wait: async () => { calls.push('pause') },
    })

    await recorder.clickLocator(locator)

    expect(calls).toEqual([
      'scroll',
      'glide 740,120',
      'pause',
      'click',
    ])
  })
})

describe('retimeAfterWaitCuts', () => {
  it('shortens passive waits and preserves the timing of later input', () => {
    const cuts = [
      { startMs: 500, endMs: 4500 },
      { startMs: 5500, endMs: 6500 },
    ]
    const captureTimes = [
      -50,
      0,
      500,
      3000,
      4500,
      5000,
      5500,
      6500,
      6750,
      8000,
    ]
    expect(captureTimes.map(tMs => retimeAfterWaitCuts(tMs, cuts))).toEqual([
      -50,
      0,
      500,
      500,
      500,
      1000,
      1500,
      1500,
      1750,
      3000,
    ])
  })

  it('merges overlapping and out-of-order cuts without double-subtracting their overlap', () => {
    // Nested shortenWait pushes the inner cut [400, 1800] before the outer cut [200, 2600].
    const nested = [
      { startMs: 400, endMs: 1800 },
      { startMs: 200, endMs: 2600 },
    ]
    expect(retimeAfterWaitCuts(100, nested)).toBe(100)
    expect(retimeAfterWaitCuts(1000, nested)).toBe(200)
    expect(retimeAfterWaitCuts(3000, nested)).toBe(600)

    const partialOverlap = [
      { startMs: 1000, endMs: 2500 },
      { startMs: 500, endMs: 1500 },
    ]
    expect(retimeAfterWaitCuts(3000, partialOverlap)).toBe(1000)
  })
})

describe('SiteVideoRecorder nested shortenWait and writeQueue error isolation', () => {
  it('merges nested shortenWait intervals so waitCuts stay sorted and disjoint', async () => {
    let clock = 0
    const recorder: SiteVideoRecorder = Object.assign(Object.create(SiteVideoRecorder.prototype), {
      nowMs: () => clock,
      waitCuts: [],
    })

    await recorder.shortenWait(400, async () => {
      clock = 500
      await recorder.shortenWait(200, async () => {
        clock = 1500
      })
      clock = 2400
    })

    const waitCuts = (recorder as unknown as { waitCuts: Array<{ startMs: number, endMs: number }> }).waitCuts
    // Outer cut is [200, 2200], inner cut is [600, 1400]: merged must be a single [200, 2200] cut.
    expect(waitCuts).toEqual([
      { startMs: 200, endMs: 2200 },
    ])
    expect(retimeAfterWaitCuts(3000, waitCuts)).toBe(1000)
  })

  it('continues ACKing screencast frames after a write failure and surfaces the error on finish', async () => {
    const acked: number[] = []
    let frameHandler: ((event: { sessionId: number, data: string }) => void) | undefined
    const cdp = {
      on: (event: string, handler: (payload: { sessionId: number, data: string }) => void) => {
        if (event === 'Page.screencastFrame')
          frameHandler = handler
      },
      send: async (method: string, params?: { sessionId?: number }) => {
        if (method === 'Page.screencastFrameAck' && params?.sessionId !== undefined)
          acked.push(params.sessionId)
      },
      detach: async () => {},
    }
    const validPng = Buffer.alloc(32)
    validPng.writeUInt32BE(2560, 16)
    validPng.writeUInt32BE(1600, 20)
    const page = {
      context: () => ({
        newCDPSession: async () => cdp,
      }),
      screenshot: async () => validPng,
      mouse: {
        move: async () => {},
      },
    }
    const tmpRoot = resolve(fileURLToPath(new URL('../../.tmp', import.meta.url)))
    mkdirSync(tmpRoot, { recursive: true })
    const workDir = mkdtempSync(join(tmpRoot, 'recorder-test-'))
    try {
      const recorder = await SiteVideoRecorder.start(page as never, {
        workDir,
        viewport: VIEWPORT,
        scaleFactor: 2,
        showCursor: false,
        loopCrossfadeMs: 0,
      })

      let writes = 0
      ;(recorder as unknown as { recordPngAsync: () => Promise<void> }).recordPngAsync = async () => {
        writes++
        if (writes === 1)
          throw new Error('disk full')
      }

      frameHandler!({
        sessionId: 1,
        data: validPng.toString('base64'),
      })
      frameHandler!({
        sessionId: 2,
        data: validPng.toString('base64'),
      })
      frameHandler!({
        sessionId: 3,
        data: validPng.toString('base64'),
      })

      await expect(recorder.finish({
        largeVideo: join(workDir, 'large.mp4'),
        smallVideo: join(workDir, 'small.mp4'),
        poster: join(workDir, 'poster.png'),
      })).rejects.toThrow('disk full')

      expect(acked).toEqual([1, 2, 3])
      expect(mergeWaitCuts([
        { startMs: 400, endMs: 400 },
        { startMs: 500, endMs: 900 },
        { startMs: 200, endMs: 500 },
      ])).toEqual([
        { startMs: 200, endMs: 900 },
      ])
    }
    finally {
      rmSync(workDir, { recursive: true, force: true })
    }
  })
})

describe('retimeCapturedFrames', () => {
  it('exports the latest screen at the cut and holds the final screen at its new time', () => {
    const frames = [
      { path: 'initial.png', tMs: 0 },
      { path: 'waiting.png', tMs: 700 },
      { path: 'ready.png', tMs: 4200 },
      { path: 'clicked.png', tMs: 6000 },
    ]
    expect(retimeCapturedFrames(frames, [
      { startMs: 500, endMs: 4500 },
    ])).toEqual([
      { path: 'initial.png', tMs: 0 },
      { path: 'ready.png', tMs: 500 },
      { path: 'clicked.png', tMs: 2000 },
    ])
    expect(retimeCapturedFrames(frames, [])).toEqual(frames)
  })
})

describe('computeTargetCameraFrame', () => {
  it('centers on an interior target and preserves exact aspect ratio', () => {
    const frame = computeTargetCameraFrame(
      VIEWPORT,
      {
        x: 540,
        y: 300,
        width: 200,
        height: 120,
      },
      { padding: 40, maxZoom: 2.0 },
    )
    expect(frame.width / frame.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 6)
    // Fit zoom is min(1280/280, 800/200) = 4.0, capped to maxZoom 2.0.
    expect(frame.width).toBeCloseTo(640, 4)
    expect(frame.height).toBeCloseTo(400, 4)
    expect(frame.x).toBeCloseTo(640 - 320, 4)
    expect(frame.y).toBeCloseTo(360 - 200, 4)
  })

  it('clamps corner targets inside the viewport without distorting aspect ratio', () => {
    const topLeft = computeTargetCameraFrame(
      VIEWPORT,
      { x: 10, y: 8, width: 120, height: 40 },
      { padding: 32, maxZoom: 1.8 },
    )
    expect(topLeft.x).toBe(0)
    expect(topLeft.y).toBe(0)
    expect(topLeft.width / topLeft.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 6)

    const bottomRight = computeTargetCameraFrame(
      VIEWPORT,
      {
        x: 1180,
        y: 740,
        width: 90,
        height: 50,
      },
      { padding: 32, maxZoom: 1.8 },
    )
    expect(bottomRight.x + bottomRight.width).toBeCloseTo(VIEWPORT.width, 4)
    expect(bottomRight.y + bottomRight.height).toBeCloseTo(VIEWPORT.height, 4)
    expect(bottomRight.width / bottomRight.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 6)
  })

  it('falls back to full viewport when the target exceeds viewport dimensions', () => {
    const frame = computeTargetCameraFrame(
      VIEWPORT,
      { x: 0, y: 0, width: 1400, height: 900 },
      { padding: 40, maxZoom: 2.0 },
    )
    expect(frame).toEqual(fullCameraFrame(VIEWPORT))
  })
})

describe('evaluateCameraAt', () => {
  it('interpolates smoothly between keyframes while keeping every frame inside the viewport', () => {
    const full = fullCameraFrame(VIEWPORT)
    const zoomed = computeTargetCameraFrame(
      VIEWPORT,
      {
        x: 960,
        y: 60,
        width: 220,
        height: 180,
      },
      { padding: 48, maxZoom: 1.8 },
    )
    const keyframes = [
      { tMs: 0, frame: full },
      { tMs: 500, frame: full },
      { tMs: 1000, frame: zoomed },
      { tMs: 1500, frame: zoomed },
    ]

    expect(evaluateCameraAt(keyframes, VIEWPORT, -100)).toEqual(full)
    expect(evaluateCameraAt(keyframes, VIEWPORT, 250)).toEqual(full)
    expect(evaluateCameraAt(keyframes, VIEWPORT, 1200)).toEqual(zoomed)
    expect(evaluateCameraAt(keyframes, VIEWPORT, 3000)).toEqual(zoomed)

    // Smoothstep at midpoint u = 0.5 evaluates to exactly 0.5.
    const mid = evaluateCameraAt(keyframes, VIEWPORT, 750)
    expect(mid.x).toBeCloseTo((full.x + zoomed.x) / 2, 5)
    expect(mid.y).toBeCloseTo((full.y + zoomed.y) / 2, 5)
    expect(mid.width).toBeCloseTo((full.width + zoomed.width) / 2, 5)
    expect(mid.height).toBeCloseTo((full.height + zoomed.height) / 2, 5)

    for (let t = 500; t <= 1000; t += 25) {
      const f = evaluateCameraAt(keyframes, VIEWPORT, t)
      expect(f.x).toBeGreaterThanOrEqual(-1e-6)
      expect(f.y).toBeGreaterThanOrEqual(-1e-6)
      expect(f.x + f.width).toBeLessThanOrEqual(VIEWPORT.width + 1e-6)
      expect(f.y + f.height).toBeLessThanOrEqual(VIEWPORT.height + 1e-6)
      expect(f.width / f.height).toBeCloseTo(VIEWPORT.width / VIEWPORT.height, 5)
    }
  })
})

describe('buildZoompanExpressions', () => {
  it('emits constant identity expressions when the camera stays static at 1x', () => {
    const full = fullCameraFrame(VIEWPORT)
    const exprs = buildZoompanExpressions(
      [
        { tMs: 0, frame: full },
        { tMs: 3000, frame: full },
      ],
      VIEWPORT,
      2,
      30,
    )
    expect(exprs).toEqual({ z: '1', x: '0', y: '0' })
  })

  it('emits piecewise smoothstep expressions scaled by deviceScaleFactor', () => {
    const full = fullCameraFrame(VIEWPORT)
    const zoomed = {
      x: 320,
      y: 200,
      width: 640,
      height: 400,
    }
    const exprs = buildZoompanExpressions(
      [
        { tMs: 0, frame: full },
        { tMs: 500, frame: full },
        { tMs: 1000, frame: zoomed },
        { tMs: 2000, frame: zoomed },
      ],
      VIEWPORT,
      2,
      30,
    )
    expect(exprs.z).toContain('2560/')
    expect(exprs.z).toContain('if(lt(n,15),2560,if(lt(n,30),')
    expect(exprs.x).toContain('if(lt(n,15),0,if(lt(n,30),')
    expect(exprs.x).toContain('640')
    expect(exprs.y).toContain('400')
  })
})

describe('buildConcatManifest', () => {
  it('writes monotonic frame durations and escapes single quotes in paths', () => {
    const manifest = buildConcatManifest(
      [
        { path: '/tmp/a\'b/frame_00000.png', tMs: 0 },
        { path: '/tmp/a\'b/frame_00001.png', tMs: 400 },
        { path: '/tmp/a\'b/frame_00002.png', tMs: 1200 },
      ],
      1800,
    )
    expect(manifest).toBe([
      'file \'/tmp/a\'\\\'\'b/frame_00000.png\'',
      'duration 0.400000',
      'file \'/tmp/a\'\\\'\'b/frame_00001.png\'',
      'duration 0.800000',
      'file \'/tmp/a\'\\\'\'b/frame_00002.png\'',
      'duration 0.600000',
      'file \'/tmp/a\'\\\'\'b/frame_00002.png\'',
      '',
    ].join('\n'))
  })

  it('rejects an empty frame list', () => {
    expect(() => buildConcatManifest([], 1000)).toThrow(/without captured frames/i)
  })
})

describe('buildVideoFilterGraph', () => {
  it('rejects an empty output list', () => {
    expect(() => buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [],
      durationSec: 5,
      loopCrossfadeSec: 0,
      zoompan: { z: '1', x: '0', y: '0' },
    })).toThrow(/without outputs/i)
  })

  it('composites frame-indexed sprites once before splitting 2x and 1x branches', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
        { width: 1280, height: 800 },
      ],
      durationSec: 9.5,
      loopCrossfadeSec: 1,
      zoompan: { z: '1.5', x: '0', y: '0' },
      pointer: {
        spriteSize: 144,
        layers: [
          { x: 'if(lt(n,2),2,4)', y: '20' },
          { x: '15', y: '30' },
        ],
      },
    })
    expect(graph.outputMaps).toEqual(['[v0]', '[v1]'])
    expect(graph.totalOutputSec).toBeCloseTo(10.5, 5)
    expect(graph.filterComplex).toContain('[0:v]fps=30[screen0];[1:v]split=2')
    expect(graph.filterComplex).toContain('[screen0][sprite0]overlay=x=\'if(lt(n,2),2,4)\':y=\'20\':eval=frame:format=rgb[screen1]')
    expect(graph.filterComplex).toContain('[screen1][sprite1]overlay=x=\'15\':y=\'30\':eval=frame:format=rgb,format=gbrp,split=2[src0][src1]')
    expect(graph.filterComplex).toContain('[2:v]format=rgb24,fps=30,trim=duration=1.000,setpts=PTS-STARTPTS,split=2[firstSrc0][firstSrc1]')
    expect(graph.filterComplex).toContain('[src0]scale=w=\'max(2560,round(2560*1.5))\'')
    expect(graph.filterComplex).toContain('[src1]scale=w=\'max(1280,round(1280*1.5))\'')
    expect(graph.filterComplex).toContain('[main0][firstSrc0]xfade=transition=fade:duration=1.000:offset=9.500')
    expect(graph.filterComplex).toContain('[firstSrc1]scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int[first1]')
    expect(graph.filterComplex).toContain('[main1][first1]xfade=transition=fade:duration=1.000:offset=9.500')
  })

  it('maps the static 2x branch directly and scales only the 1x branch when splitting', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
        { width: 1280, height: 800 },
      ],
      durationSec: 9.5,
      loopCrossfadeSec: 1,
      zoompan: { z: '1', x: '0', y: '0' },
    })
    expect(graph.outputMaps).toEqual(['[v0]', '[v1]'])
    expect(graph.totalOutputSec).toBeCloseTo(10.5, 5)
    expect(graph.filterComplex).toContain('[0:v]fps=30,format=gbrp,split=2[src0][src1]')
    expect(graph.filterComplex).toContain('[src0]trim=duration=9.500,setpts=PTS-STARTPTS,format=rgb24,tpad=stop_mode=clone:stop_duration=1.000[main0]')
    expect(graph.filterComplex).toContain('[src1]scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int,trim=duration=9.500')
    expect(graph.filterComplex).not.toContain('scale=2560:1600')
    expect(graph.filterComplex).not.toContain('zoompan=')
    expect(graph.filterComplex).toContain('scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v0]')
    expect(graph.filterComplex).toContain('scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v1]')
  })

  it('omits the xfade branch for multi-output clips when loopCrossfadeSec is zero', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
        { width: 1280, height: 800 },
      ],
      durationSec: 8,
      loopCrossfadeSec: 0,
      zoompan: { z: '1', x: '0', y: '0' },
    })
    expect(graph.outputMaps).toEqual(['[v0]', '[v1]'])
    expect(graph.totalOutputSec).toBeCloseTo(8, 5)
    expect(graph.filterComplex).not.toContain('xfade')
    expect(graph.filterComplex).toContain('[0:v]fps=30,format=gbrp,split=2[src0][src1]')
    expect(graph.filterComplex).toContain('[src0]trim=duration=8.000,setpts=PTS-STARTPTS,scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v0]')
    expect(graph.filterComplex).toContain('[src1]scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int,trim=duration=8.000,setpts=PTS-STARTPTS,scale=out_color_matrix=bt709:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p[v1]')
  })

  it('omits split when encoding a single output', () => {
    const graph = buildVideoFilterGraph({
      fps: 30,
      sourceWidth: 2560,
      sourceHeight: 1600,
      outputs: [
        { width: 2560, height: 1600 },
      ],
      durationSec: 8,
      loopCrossfadeSec: 0,
      zoompan: { z: '1', x: '0', y: '0' },
    })
    expect(graph.outputMaps).toEqual(['[v0]'])
    expect(graph.filterComplex).not.toContain('split=')
    expect(graph.filterComplex).toContain('format=yuv420p[v0]')
  })
})

describe('buildEncodeArgs', () => {
  const options = {
    manifestPath: '/work/concat.txt',
    firstFramePath: '/work/frame_00000.png',
    fps: 30,
    sourceWidth: 2560,
    sourceHeight: 1600,
    durationSec: 9.5,
    loopCrossfadeSec: 1,
    zoompan: { z: '1', x: '0', y: '0' },
    crf: 12,
    preset: 'veryslow',
    outputs: [
      { width: 2560, height: 1600, outPath: '/out/clip-dark-2x.mp4' },
      { width: 1280, height: 800, outPath: '/out/clip-dark.mp4' },
    ],
  }
  const valueAfter = (args: string[], flag: string) => args[args.indexOf(flag) + 1]
  const valuesAfter = (args: string[], flag: string) => args.flatMap((arg, index) => (arg === flag
    ? [args[index + 1]!]
    : []))

  it('encodes both 2x and 1x outputs in one ffmpeg invocation with shared inputs', () => {
    const args = buildEncodeArgs(options)
    expect(args.slice(0, 7)).toEqual([
      '-y',
      '-f',
      'concat',
      '-safe',
      '0',
      '-i',
      '/work/concat.txt',
    ])
    expect(args.filter(arg => arg === '-i')).toHaveLength(2)
    expect(args).toContain('/work/frame_00000.png')
    expect(valuesAfter(args, '-map')).toEqual(['[v0]', '[v1]'])
    expect(valuesAfter(args, '-crf')).toEqual(['12', '12'])
    expect(valuesAfter(args, '-preset')).toEqual(['veryslow', 'veryslow'])
    expect(valuesAfter(args, '-x264-params')).toEqual(['deblock=-2,-2:aq-mode=2', 'deblock=-2,-2:aq-mode=2'])
    expect(valuesAfter(args, '-t')).toEqual(['1.000', '10.500', '10.500'])
    expect(valueAfter(args, '-filter_complex')).toContain('split=2[src0][src1]')
    expect(valueAfter(args, '-filter_complex')).toContain('scale=1280:800:flags=lanczos+accurate_rnd+full_chroma_int')
    expect(args).toContain('/out/clip-dark-2x.mp4')
    expect(args.at(-1)).toBe('/out/clip-dark.mp4')
    expect(args.filter(arg => arg === '-an')).toHaveLength(2)
  })

  it('uses per-frame Lanczos scale and crop for zoomed clips across both output branches', () => {
    const zoompan = { z: '(2560/if(lt(n,30),2560,1280))', x: 'if(lt(n,30),0,640)', y: '0' }
    const filterComplex = valueAfter(buildEncodeArgs({ ...options, zoompan }), '-filter_complex')!
    // Source dimensions stay 2560x1600 so camera pixel coordinates map identically at both output sizes.
    expect(filterComplex).toContain(`[src0]scale=w='max(2560,round(2560*${zoompan.z}))':h='max(1600,round(1600*${zoompan.z}))':eval=frame:flags=lanczos+accurate_rnd+full_chroma_int`)
    expect(filterComplex).toContain(`crop=w=2560:h=1600:x='min(iw-ow,max(0,(${zoompan.x})*(iw/2560)))':y='min(ih-oh,max(0,(0)*(ih/1600)))'`)
    expect(filterComplex).toContain(`[src1]scale=w='max(1280,round(1280*${zoompan.z}))':h='max(800,round(800*${zoompan.z}))':eval=frame:flags=lanczos+accurate_rnd+full_chroma_int`)
    expect(filterComplex).toContain(`crop=w=1280:h=800:x='min(iw-ow,max(0,(${zoompan.x})*(iw/2560)))':y='min(ih-oh,max(0,(0)*(ih/1600)))'`)
  })

  it('reads no second input when the clip has no loop crossfade', () => {
    const args = buildEncodeArgs({ ...options, loopCrossfadeSec: 0 })
    expect(args.filter(arg => arg === '-i')).toHaveLength(1)
    expect(args).not.toContain('/work/frame_00000.png')
    expect(args).not.toContain('-loop')
    expect(valuesAfter(args, '-t')).toEqual(['9.500', '9.500'])
  })
})

describe('resolveZoomWaitMs', () => {
  it('adds the default settle pause after the camera transition', () => {
    expect(resolveZoomWaitMs()).toEqual({
      transitionMs: DEFAULT_ZOOM_TRANSITION_MS,
      waitMs: DEFAULT_ZOOM_TRANSITION_MS + DEFAULT_ZOOM_SETTLE_MS,
    })
  })

  it('honors explicit transitionMs and settleMs, clamping negative values to zero', () => {
    expect(resolveZoomWaitMs({ transitionMs: 600, settleMs: 0 })).toEqual({
      transitionMs: 600,
      waitMs: 600,
    })
    expect(resolveZoomWaitMs({ transitionMs: -100, settleMs: -50 })).toEqual({
      transitionMs: 0,
      waitMs: 0,
    })
  })

  it('returns zero waitMs when waitForTransition is false', () => {
    expect(resolveZoomWaitMs({ transitionMs: 500, settleMs: 400, waitForTransition: false })).toEqual({
      transitionMs: 500,
      waitMs: 0,
    })
  })
})
